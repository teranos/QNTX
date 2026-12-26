package server

import (
	"cmp"
	"slices"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "what is google costing me per month, and the limit i set on it."
// 「[Opus 5.6] usageGoogleNow is what the budget over the whole billing account last reported, and the limit google」
// 「[Opus 5.6] limit sets. nil is a node whose costs at Google are not connected.」
func (s *QNTXServer) usageGoogleNow(now time.Time) (*usageCloud, error) {
	wired, err := s.googleCostsWired()
	if err != nil || !wired {
		return nil, err
	}
	said := &usageCloud{Projects: []usageCloudProject{}}
	if said.Limit, err = s.googleItemLimit(googleLimitLineSubject, googleNodeItem); err != nil {
		return said, err
	}
	s.googleHaltMu.Lock()
	set, called := s.googleBudgetsSet, s.googleAccountCalled
	s.googleHaltMu.Unlock()
	if set == nil {
		said.Why = "Google's budgets are not read yet"
		return said, nil
	}
	said.Name = called
	whole := slices.IndexFunc(set, func(one googleBudgetSet) bool { return len(one.projects) == 0 && one.period == "MONTH" })
	if whole < 0 {
		said.Why = "no budget at Google counts a month of everything billed there"
		return said, nil
	}
	said.Currency = set[whole].currency
	reports, err := s.googleEveryBudgetReport()
	if err != nil {
		return said, err
	}
	slices.SortStableFunc(reports, func(a, b googleBudgetReport) int { return a.published.Compare(b.published) })
	month, reported, err := monthOf(reports, set[whole].id, now)
	if err != nil {
		return said, err
	}
	if !reported {
		said.Why = "Google has not reported what this month costs yet"
		return said, nil
	}
	said.Cost, said.PerDay, said.Until, said.Currency = month.cost, month.perDay, month.until.Format(time.RFC3339), month.currency
	items, err := s.googleSpendItems()
	if err != nil {
		return said, err
	}
	for _, item := range items {
		if item.budget == "" {
			continue
		}
		month, reported, err := monthOf(reports, item.meter(), now)
		if err != nil {
			return said, err
		}
		if !reported {
			continue
		}
		one := usageCloudProject{Name: item.project.ProjectID, Cost: month.cost, PerDay: month.perDay}
		if one.Limit, err = s.googleItemLimit(googleLimitLineSubject, item.name); err != nil {
			return said, err
		}
		said.Projects = append(said.Projects, one)
	}
	slices.SortStableFunc(said.Projects, func(a, b usageCloudProject) int { return cmp.Compare(b.Cost, a.Cost) })
	return said, nil
}

// 「[Opus 5.6] googleMonth is a budget's month: what it cost, what of that in the last day, and when it begins again.」
type googleMonth struct {
	cost, perDay float64
	until        time.Time
	currency     string
}

// 「[Opus 5.6] monthOf is the month of the budget of id by its reports, the oldest first; false is that it reported none.」
func monthOf(reports []googleBudgetReport, id string, now time.Time) (googleMonth, bool, error) {
	var each []googleBudgetReport
	for _, report := range reports {
		if report.id == id {
			each = append(each, report)
		}
	}
	if len(each) == 0 {
		return googleMonth{}, false, nil
	}
	newest := each[len(each)-1]
	since, err := time.Parse(time.RFC3339Nano, newest.since)
	if err != nil {
		return googleMonth{}, false, errors.Wrapf(err, "%s counts since %q, which is no time", newest.name, newest.since)
	}
	month := googleMonth{until: since.AddDate(0, 1, 0), currency: newest.currency}
	// 「[Opus 5.6] A report of last month says nothing of this one, which begins at nothing.」
	if !now.Before(month.until) {
		month.until = since.AddDate(0, 2, 0)
		return month, true, nil
	}
	month.cost = newest.cost
	before := 0.0
	for _, report := range each {
		if report.since == newest.since && !report.published.After(now.Add(-24*time.Hour)) {
			before = report.cost
		}
	}
	month.perDay = max(0, newest.cost-before)
	return month, true, nil
}

// "to me it seems like we can have the exact same thing for Azure and AWS"
// 「[Opus 5.6] usageCloud is this month at a cloud against its limit, as the Usage element draws it.」
type usageCloud struct {
	// 「[Opus 5.6] Name is who is billed, as the cloud calls it.」
	Name     string  `json:"name"`
	Cost     float64 `json:"cost"`
	Limit    float64 `json:"limit"`
	PerDay   float64 `json:"per_day"`
	Until    string  `json:"until"`
	Currency string  `json:"currency"`
	// 「[Opus 5.6] Projects is each project or account there whose cost is known.」
	Projects []usageCloudProject `json:"projects"`
	Why      string              `json:"why,omitempty"`
}

type usageCloudProject struct {
	Name   string  `json:"name"`
	Cost   float64 `json:"cost"`
	Limit  float64 `json:"limit"`
	PerDay float64 `json:"per_day"`
}
