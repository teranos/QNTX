package usage

import (
	"cmp"
	"math"
	"slices"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "what is google costing me per month, and the limit i set on it."
// 「[Opus 5.6] Google is what the node read of its costs there: the budgets as they are set, and every report of them.」
type Google struct {
	// 「[Opus 5.6] Called is what the billing account is called, and Max what it may cost.」
	Called string
	Max    Max
	// 「[Opus 5.6] PerDollar is what Google bills a dollar at, 0 not being read yet. Why is what of the account was not read.」
	PerDollar float64
	Why       string
	// 「[Opus 5.6] Budgets is nil until the node read them.」
	Budgets []GoogleBudget
	Reports []GoogleReport
	// 「[Opus 5.6] Projects is each project the node meters.」
	Projects []GoogleProject
}

// 「[Opus 5.6] GoogleBudget is one budget as it is set; Whole is that it counts all the account is billed.」
type GoogleBudget struct {
	ID, Currency, Period string
	Whole                bool
}

type GoogleReport struct {
	Budget, Name, Currency, Since string
	Cost                          float64
	Published                     time.Time
}

// 「[Opus 5.6] GoogleProject is one project billed to the account. No Budget is one nothing counts yet.」
type GoogleProject struct {
	Name, Budget string
	Max          Max
}

// 「[Opus 5.6] Max is what may be spent, in dollars, and which of the three ROOT pressed last.」
type Max struct {
	Of   Each
	Last string
}

// 「[Opus 5.6] usageGoogleNow is what the budget over the whole billing account last reported, against the limit.」
// 「[Opus 5.6] nil is a node whose costs at Google are not connected.」
func (s *Usage) usageGoogleNow(now time.Time) (*Cloud, error) {
	if s.node.Google == nil {
		return nil, nil
	}
	read, err := s.node.Google()
	if err != nil || read == nil {
		return nil, err
	}
	return read.month(now)
}

// "i think i just want to present to a user one currency, USD in this case"
func (g *Google) month(now time.Time) (*Cloud, error) {
	said := &Cloud{Projects: []CloudProject{}}
	if g.Budgets == nil {
		said.Why = "Google's budgets are not read yet"
		return said, nil
	}
	said.Name = g.Called
	whole := slices.IndexFunc(g.Budgets, func(one GoogleBudget) bool { return one.Whole && one.Period == "MONTH" })
	if whole < 0 {
		said.Why = "no budget at Google counts a month of everything billed there"
		return said, nil
	}
	if g.PerDollar <= 0 {
		said.Why = cmp.Or(g.Why, "what Google bills a dollar at is not read yet")
		return said, nil
	}
	said.Currency, said.Limit, said.Why = "USD", g.Max.Of.Month, g.Why
	reports := slices.Clone(g.Reports)
	slices.SortStableFunc(reports, func(a, b GoogleReport) int { return a.Published.Compare(b.Published) })
	month, reported, err := g.spent(reports, g.Budgets[whole].ID, now)
	if err != nil {
		return said, err
	}
	if !reported {
		said.Why, said.unsure = cmp.Or(g.Why, "Google has not reported what this month costs yet"), true
	}
	said.Cost, said.PerDay, said.Until = month.cost, month.perDay, month.until.Format(time.RFC3339)
	said.Rate = &Rate{Of: g.Max.Of, Took: month.took, Last: g.Max.Last}
	for _, project := range g.Projects {
		month, reported, err := g.spent(reports, project.Budget, now)
		if err != nil {
			return said, err
		}
		said.Projects = append(said.Projects, CloudProject{Name: project.Name, Cost: month.cost, Limit: project.Max.Of.Month, PerDay: month.perDay,
			CostUnknown: !reported, Rate: &Rate{Of: project.Max.Of, Took: month.took, Last: project.Max.Last}})
	}
	slices.SortStableFunc(said.Projects, func(a, b CloudProject) int { return cmp.Compare(b.Cost, a.Cost) })
	return said, nil
}

// 「[Opus 5.6] spent is the month of the budget of id in dollars, with what its day and its week took.」
func (g *Google) spent(reports []GoogleReport, id string, now time.Time) (googleMonth, bool, error) {
	month, reported, err := monthOf(reports, id, now)
	if err != nil || !reported {
		month.until = usageNextMonth(now)
		return month, false, err
	}
	month.took = Each{Day: SpentSince(reports, id, Began(Day, now)) / g.PerDollar, Week: SpentSince(reports, id, Began(Week, now)) / g.PerDollar, Month: month.cost / g.PerDollar}
	month.cost, month.perDay = month.cost/g.PerDollar, month.perDay/g.PerDollar
	return month, true, nil
}

// 「[Opus 5.6] SpentSince is what the budget of id counted since from, by its reports, the oldest first: what each of」
// 「[Opus 5.6] its periods last said, less what that said before from. Where a period that began earlier said nothing」
// 「[Opus 5.6] before from, there is nothing to count from but its first report.」
func SpentSince(reports []GoogleReport, id string, from time.Time) float64 {
	type period struct{ base, last float64 }
	periods := map[string]*period{}
	for _, report := range reports {
		if report.Budget != id {
			continue
		}
		one, known := periods[report.Since]
		if !known {
			one = &period{}
			periods[report.Since] = one
			began, err := time.Parse(time.RFC3339Nano, report.Since)
			if err != nil || began.Before(from) {
				one.base = report.Cost
			}
		}
		if report.Published.Before(from) {
			one.base = report.Cost
		}
		one.last = report.Cost
	}
	spent := 0.0
	for _, one := range periods {
		spent += max(0, one.last-one.base)
	}
	// 「[Opus 5.6] 5.80 less 5 is otherwise just under 0.80.」
	return math.Round(spent*1e6) / 1e6
}

// 「[Opus 5.6] googleMonth is a budget's month: what it cost, what of that in the last day, and when it begins again.」
type googleMonth struct {
	cost, perDay float64
	until        time.Time
	took         Each
}

// 「[Opus 5.6] monthOf is the month of the budget of id by its reports, the oldest first; false is that it reported none.」
func monthOf(reports []GoogleReport, id string, now time.Time) (googleMonth, bool, error) {
	var each []GoogleReport
	for _, report := range reports {
		if report.Budget == id {
			each = append(each, report)
		}
	}
	if len(each) == 0 {
		return googleMonth{}, false, nil
	}
	newest := each[len(each)-1]
	since, err := time.Parse(time.RFC3339Nano, newest.Since)
	if err != nil {
		return googleMonth{}, false, errors.Wrapf(err, "%s counts since %q, which is no time", newest.Name, newest.Since)
	}
	month := googleMonth{until: since.AddDate(0, 1, 0)}
	// 「[Opus 5.6] A report of last month says nothing of this one, which begins at nothing.」
	if !now.Before(month.until) {
		month.until = since.AddDate(0, 2, 0)
		return month, true, nil
	}
	month.cost = newest.Cost
	before := 0.0
	for _, report := range each {
		if report.Since == newest.Since && !report.Published.After(now.Add(-24*time.Hour)) {
			before = report.Cost
		}
	}
	month.perDay = max(0, newest.Cost-before)
	return month, true, nil
}

// "to me it seems like we can have the exact same thing for Azure and AWS"
// 「[Opus 5.6] Cloud is this month at a cloud against its limit, as the Usage element draws it.」
type Cloud struct {
	// 「[Opus 5.6] Name is who is billed, as the cloud calls it.」
	Name     string  `json:"name"`
	Cost     float64 `json:"cost"`
	Limit    float64 `json:"limit"`
	PerDay   float64 `json:"per_day"`
	Until    string  `json:"until"`
	Currency string  `json:"currency"`
	// 「[Opus 5.6] Projects is each project or account there whose cost is known.」
	Projects []CloudProject `json:"projects"`
	Rate     *Rate          `json:"rate,omitempty"`
	Why      string         `json:"why,omitempty"`
	// 「[Fable 5.2] Credit is what the cloud gave to spend, while it stands; Free is what it did not charge for.」
	Credit *Credit `json:"credit,omitempty"`
	Free   *Free   `json:"free,omitempty"`
	// 「[Opus 5.6] unsure is that Why is said of the amounts: they are those of an earlier reading, or not all there.」
	unsure bool
	// 「[Opus 5.6] unsureDays is that Why is said of the days alone: the month is as it was read now.」
	unsureDays bool
}

type CloudProject struct {
	Name   string  `json:"name"`
	Cost   float64 `json:"cost"`
	Limit  float64 `json:"limit"`
	PerDay float64 `json:"per_day"`
	// 「[Opus 5.6] CostUnknown is a project whose cost Google reports nowhere: its 0 is no cost of nothing.」
	CostUnknown bool  `json:"cost_unknown,omitempty"`
	Net         *Net  `json:"net,omitempty"`
	Rate        *Rate `json:"rate,omitempty"`
}
