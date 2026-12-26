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
	read := &Google{Called: "the account", Limit: 15,
		Budgets: []GoogleBudget{{ID: "one", Currency: "EUR", Period: "MONTH"}, {ID: "all", Currency: "EUR", Period: "MONTH", Whole: true}},
		Reports: []GoogleReport{
			{Budget: "all", Currency: "EUR", Since: since, Cost: 3.5, Published: at("2026-11-20T00:00:00Z")},
			{Budget: "all", Currency: "EUR", Since: since, Cost: 3, Published: at("2026-11-18T00:00:00Z")},
			{Budget: "one", Currency: "EUR", Since: since, Cost: 1, Published: at("2026-11-20T00:00:00Z")}},
		Projects: []GoogleProject{{Name: "garden", Budget: "one", Limit: 15}, {Name: "shed", Budget: "never reported"}}}

	said, err := read.month(at("2026-11-20T01:00:00Z"))
	require.NoError(t, err)
	assert.Equal(t, &Cloud{Name: "the account", Cost: 3.5, Limit: 15, PerDay: 0.5, Until: "2026-12-01T08:00:00Z", Currency: "EUR",
		Projects: []CloudProject{{Name: "garden", Cost: 1, Limit: 15, PerDay: 1}}}, said, "all of the account, and the project under it")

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
		"not reported":        {Budgets: []GoogleBudget{{ID: "all", Period: "MONTH", Whole: true}}},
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
