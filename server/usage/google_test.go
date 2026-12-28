package usage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func at(said string) time.Time {
	when, err := time.Parse(time.RFC3339, said)
	if err != nil {
		panic(err)
	}
	return when
}

// "what is google costing me per month, and the limit i set on it."
func TestAMonthAtGoogleIsSaidAgainstItsLimit(t *testing.T) {
	since := "2026-11-01T08:00:00Z"
	read := &Google{Called: "the account", PerDollar: 0.5, Max: Max{Of: Each{Month: 30}, Last: Month},
		Budgets: []GoogleBudget{{ID: "one", Currency: "EUR", Period: "MONTH"}, {ID: "all", Currency: "EUR", Period: "MONTH", Whole: true}},
		Reports: []GoogleReport{
			{Budget: "all", Currency: "EUR", Since: since, Cost: 3.5, Published: at("2026-11-20T00:00:00Z")},
			{Budget: "all", Currency: "EUR", Since: since, Cost: 3, Published: at("2026-11-18T00:00:00Z")},
			{Budget: "one", Currency: "EUR", Since: since, Cost: 1, Published: at("2026-11-20T00:00:00Z")}},
		Projects: []GoogleProject{{Name: "shed", Budget: "never reported", Max: Max{Last: Month}}, {Name: "garden", Budget: "one", Max: Max{Of: Each{Day: 1}, Last: Day}}}}

	said, err := read.month(at("2026-11-20T01:00:00Z"))
	require.NoError(t, err)
	// 「[Opus 5.6] 20 November is a Friday. Nothing was said before that week began, so it is counted from its first report.」
	assert.Equal(t, &Cloud{Name: "the account", Cost: 7, Limit: 30, PerDay: 1, Until: "2026-12-01T08:00:00Z", Currency: "USD",
		Rate: &Rate{Of: Each{Month: 30}, Took: Each{Day: 1, Week: 1, Month: 7}, Last: Month},
		Projects: []CloudProject{
			{Name: "garden", Cost: 2, PerDay: 2, Rate: &Rate{Of: Each{Day: 1}, Took: Each{Month: 2}, Last: Day}},
			{Name: "shed", CostUnknown: true, Rate: &Rate{Last: Month}}}}, said, "in dollars, all of the account, and every project under it")

	said, err = read.month(at("2026-12-01T09:00:00Z"))
	require.NoError(t, err)
	assert.Zero(t, said.Cost, "a new month begins at nothing")
	assert.Equal(t, "2027-01-01T08:00:00Z", said.Until)
}

// 「[Opus 5.6] What is not known is said, and no 0.00 stands for it unexplained.」
func TestAMonthAtGoogleNotReportedSaysSo(t *testing.T) {
	for why, read := range map[string]*Google{
		"not read yet":        {},
		"no budget at Google": {Budgets: []GoogleBudget{{ID: "one", Period: "MONTH"}}},
		"not reported":        {PerDollar: 1, Budgets: []GoogleBudget{{ID: "all", Period: "MONTH", Whole: true}}},
		"a dollar":            {Budgets: []GoogleBudget{{ID: "all", Period: "MONTH", Whole: true}}},
	} {
		said, err := read.month(time.Now())
		require.NoError(t, err)
		assert.Contains(t, said.Why, why)
	}
}

func TestANodeWithNoCostsAtGoogleSaysNone(t *testing.T) {
	said, err := onANode(t, func(node *Node) { node.Google = func() (*Google, error) { return nil, nil } }).usageGoogleNow(time.Now())
	require.NoError(t, err)
	assert.Nil(t, said)
}

// 「[Opus 5.6] A week that a month ends in is of both months: what the old one still took, and what the new one did.」
func TestAWeekOverTwoMonthsCountsBoth(t *testing.T) {
	old, new := "2026-11-01T08:00:00Z", "2026-12-01T08:00:00Z"
	reports := []GoogleReport{
		{Budget: "one", Since: old, Cost: 5, Published: at("2026-11-29T23:00:00Z")},
		{Budget: "one", Since: old, Cost: 5.8, Published: at("2026-11-30T20:00:00Z")},
		{Budget: "other", Since: old, Cost: 90, Published: at("2026-11-30T21:00:00Z")},
		{Budget: "one", Since: new, Cost: 0.2, Published: at("2026-12-02T10:00:00Z")},
	}
	assert.InDelta(t, 1, SpentSince(reports, "one", at("2026-11-30T00:00:00Z")), 1e-9)
	assert.InDelta(t, 0.2, SpentSince(reports, "one", at("2026-12-01T00:00:00Z")), 1e-9)
	assert.Zero(t, SpentSince(reports, "one", at("2026-12-03T00:00:00Z")))
}
