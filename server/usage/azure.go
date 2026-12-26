package usage

// 「[Opus 5.6] The max rate at Azure: kept on the node, against the charges Azure says of each day.」

import (
	"context"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] rateSaidAt is one length for every time, so the newest sorts last.」
const rateSaidAt = "2006-01-02T15:04:05.000000000Z"

// 「[Opus 5.6] azureCharge is what one meter cost on one day.」
type azureCharge struct {
	Date time.Time `json:"date"`
	// 「[Opus 5.6] A newer kind of account says its dollars, whatever it bills in; an older one says only cost.」
	InUSD    *float64 `json:"costInUSD"`
	Cost     float64  `json:"cost"`
	Currency string   `json:"billingCurrency"`
}

func (c azureCharge) dollars() (float64, error) {
	if c.InUSD != nil {
		return *c.InUSD, nil
	}
	if c.Currency != "USD" {
		return 0, errors.Newf("Azure says a charge of %s in %q, and not in dollars", c.Date.Format(time.DateOnly), c.Currency)
	}
	return c.Cost, nil
}

// 「[Opus 5.6] azureSince is the first day asked: a week can begin in the month before.」
func azureSince(now time.Time) time.Time {
	week, month := Began(Week, now), Began(Month, now)
	if week.Before(month) {
		return week
	}
	return month
}

// 「[Opus 5.6] azureTook is what the day, week and month now is in cost so far.」
func azureTook(days map[time.Time]float64, now time.Time) Each {
	since := func(per string) float64 {
		sum, began := 0.0, Began(per, now)
		for day, dollars := range days {
			if !day.Before(began) {
				sum += dollars
			}
		}
		return sum
	}
	return Each{Day: since(Day), Week: since(Week), Month: since(Month)}
}

// 「[Opus 5.6] azureInto puts what Azure cost so far beside what ROOT said it may.」
func (s *Usage) azureInto(ctx context.Context, azure *Cloud, days map[time.Time]float64, now time.Time) error {
	rate, err := s.rateSaid(ctx, "Azure", "")
	if err != nil {
		return err
	}
	rate.Took = azureTook(days, now)
	azure.Cost, azure.Limit, azure.PerDay = rate.Took.Month, rate.Of.Month, days[Began(Day, now).AddDate(0, 0, -1)]
	azure.Until = usageNextMonth(now).Format(time.RFC3339)
	azure.Rate = &rate
	return nil
}

// 「[Opus 5.6] rateSaid is what ROOT said of project at cloud, as this node keeps it.」
func (s *Usage) rateSaid(ctx context.Context, cloud, project string) (Rate, error) {
	rate := Rate{Last: Month}
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT per, amount FROM usage_rate_said WHERE cloud = ? AND project = ? ORDER BY at`, cloud, project)
	if err != nil {
		return rate, errors.Wrapf(err, "the max at %s was not read", cloud)
	}
	defer rows.Close()
	for rows.Next() {
		var per string
		var amount float64
		if err := rows.Scan(&per, &amount); err != nil {
			return rate, errors.Wrapf(err, "a max at %s was not readable", cloud)
		}
		switch per {
		case Day:
			rate.Of.Day = amount
		case Week:
			rate.Of.Week = amount
		case Month:
			rate.Of.Month = amount
		}
		rate.Last = per
	}
	return rate, errors.Wrapf(rows.Err(), "the max at %s was not read whole", cloud)
}

// 「[Opus 5.6] azureRate keeps a max of the subscription, the one thing billed at Azure.」
func (s *Usage) azureRate(ctx context.Context, project, per string, amount float64) (string, error) {
	s.cloudsMu.Lock()
	_, read := s.clouds["Azure"]
	s.cloudsMu.Unlock()
	if !read {
		return "am.toml's [usage.azure] names no subscription, or it was not asked yet", nil
	}
	if project != "" {
		return "Azure bills the subscription, and no project in it", nil
	}
	_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_rate_said (cloud, project, per, amount, at) VALUES ('Azure', '', ?, ?, ?)
		ON CONFLICT (cloud, project, per) DO UPDATE SET amount = excluded.amount, at = excluded.at`, per, amount, s.usageTime().UTC().Format(rateSaidAt))
	return "", errors.Wrapf(err, "the max a %s at Azure was not kept", per)
}
