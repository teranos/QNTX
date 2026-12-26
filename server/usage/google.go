package usage

import (
	"cmp"
	"slices"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "what is google costing me per month, and the limit i set on it."
// 「[Opus 5.6] Google is what the node read of its costs there: the budgets as they are set, and every report of them.」
type Google struct {
	// 「[Opus 5.6] Called is what the billing account is called, and Limit what google limit sets.」
	Called string
	Limit  float64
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

type GoogleProject struct {
	Name, Budget string
	Limit        float64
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

func (g *Google) month(now time.Time) (*Cloud, error) {
	said := &Cloud{Projects: []CloudProject{}, Limit: g.Limit}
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
	said.Currency = g.Budgets[whole].Currency
	reports := slices.Clone(g.Reports)
	slices.SortStableFunc(reports, func(a, b GoogleReport) int { return a.Published.Compare(b.Published) })
	month, reported, err := monthOf(reports, g.Budgets[whole].ID, now)
	if err != nil {
		return said, err
	}
	if !reported {
		said.Why = "Google has not reported what this month costs yet"
		return said, nil
	}
	said.Cost, said.PerDay, said.Until, said.Currency = month.cost, month.perDay, month.until.Format(time.RFC3339), month.currency
	for _, project := range g.Projects {
		month, reported, err := monthOf(reports, project.Budget, now)
		if err != nil {
			return said, err
		}
		if reported {
			said.Projects = append(said.Projects, CloudProject{Name: project.Name, Cost: month.cost, Limit: project.Limit, PerDay: month.perDay})
		}
	}
	slices.SortStableFunc(said.Projects, func(a, b CloudProject) int { return cmp.Compare(b.Cost, a.Cost) })
	return said, nil
}

// 「[Opus 5.6] googleMonth is a budget's month: what it cost, what of that in the last day, and when it begins again.」
type googleMonth struct {
	cost, perDay float64
	until        time.Time
	currency     string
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
	month := googleMonth{until: since.AddDate(0, 1, 0), currency: newest.Currency}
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
