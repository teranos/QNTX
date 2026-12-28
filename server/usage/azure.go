package usage

// 「[Opus 5.6] The max rate at Azure: kept on the node, against the charges Azure says of each day.」

import (
	"context"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] azureCharge is what one meter cost on one day.」
type azureCharge struct {
	Date time.Time `json:"date"`
	// 「[Opus 5.6] A newer kind of account says its dollars, whatever it bills in; an older one says only cost.」
	InUSD    *float64 `json:"costInUSD"`
	Cost     float64  `json:"cost"`
	Currency string   `json:"billingCurrency"`
	// 「[Fable 5.2] Where it was charged, and what was counted: on which meter of which product, in which region, how much, per what.」
	Group    string  `json:"resourceGroup"`
	Meter    string  `json:"meterName"`
	Product  string  `json:"meterSubCategory"`
	Location string  `json:"resourceLocation"`
	Quantity float64 `json:"quantity"`
	Unit     string  `json:"unitOfMeasure"`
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
// "its coming our of the 200E allowance they give you for a month"
// 「[Opus 5.6] What the credit paid is said with the credit, and of nothing else.」
func (s *Usage) azureInto(ctx context.Context, azure *Cloud, days, paid map[time.Time]float64, now time.Time) error {
	rate, err := s.rateSaid(ctx, "Azure", "")
	if err != nil {
		return err
	}
	billed := make(map[time.Time]float64, len(days))
	for day, dollars := range days {
		billed[day] = dollars - paid[day]
	}
	yesterday := Began(Day, now).AddDate(0, 0, -1)
	rate.Took = azureTook(billed, now)
	azure.Cost, azure.Limit, azure.PerDay = rate.Took.Month, rate.Of.Month, billed[yesterday]
	if azure.Credit != nil {
		// 「[Opus 5.6] A new one: the one azure came with is what the node keeps between two readings.」
		credit := *azure.Credit
		credit.Paid, credit.PerDay = azureTook(paid, now), paid[yesterday]
		azure.Credit = &credit
	}
	azure.Until = usageNextMonth(now).Format(time.RFC3339)
	azure.Rate = &rate
	return nil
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
	return "", s.sayRate(ctx, "Azure", "", per, amount)
}
