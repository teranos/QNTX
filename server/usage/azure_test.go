package usage

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	am "github.com/teranos/QNTX/internal/config"
)

var orchard = am.UsageConfig{Azure: am.UsageAzureConfig{Tenant: "t-1", Client: "c-1", Subscription: "sub-1"}}

func azureSaying(limit string) map[string]string {
	return map[string]string{"token": `{"access_token":"traded"}`, "sub-1": `{"displayName":"Orchard","subscriptionPolicies":{"spendingLimit":"` + limit + `"}}`}
}

// 「[Opus 5.6] The 1st of December 2026 is a Tuesday, so its week began in November.」
func TestADayAWeekAndAMonthAtAzureAreItsChargesInDollars(t *testing.T) {
	answers := azureSaying("Off")
	answers["usageDetails"] = `{"value":[{"properties":{"date":"2026-11-30T00:00:00Z","costInUSD":4,"costInBillingCurrency":3.5,"billingCurrencyCode":"EUR"}},
		{"properties":{"date":"2026-12-01T00:00:00Z","costInUSD":2,"costInBillingCurrency":1.8,"billingCurrencyCode":"EUR"}}],"nextLink":"HERE/subscriptions/sub-1/usageDetails?page=2"}`
	answers["usageDetails2"] = `{"value":[{"properties":{"date":"2026-12-02T00:00:00Z","cost":1,"billingCurrency":"USD"}}]}`
	asked := cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), orchard, now)

	said := s.cloudsNow(t.Context(), now)["Azure"]
	assert.Equal(t, Each{Day: 1, Week: 7, Month: 3}, said.Rate.Took)
	assert.InDelta(t, 3, said.Cost, 0.001)
	assert.InDelta(t, 2, said.PerDay, 0.001, "the last whole day")
	assert.Equal(t, "USD", said.Currency)
	assert.Equal(t, "2026-11-30", (*asked)[2].URL.Query().Get("startDate"))
	assert.Equal(t, "2026-12-02", (*asked)[2].URL.Query().Get("endDate"))

	next := s.cloudsNow(t.Context(), at("2026-12-03T00:01:00Z"))["Azure"]
	assert.Equal(t, Each{Day: 0, Week: 7, Month: 3}, next.Rate.Took, "a new day begins at nothing before Azure is asked again")
}

func TestAChargeAzureSaysInNoDollarsIsNotTakenForThem(t *testing.T) {
	answers := azureSaying("Off")
	answers["usageDetails"] = `{"value":[{"properties":{"date":"2026-12-02T00:00:00Z","cost":1,"billingCurrency":"EUR"}}]}`
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), orchard, now)
	assert.Contains(t, s.cloudsNow(t.Context(), now)["Azure"].Why, "not in dollars")
}

func TestAMaxPressedAtAzureStands(t *testing.T) {
	cloudsStandingIn(t, azureSaying("On"))
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.bills.clock = func() (n time.Time) { now = now.Add(time.Second); return now }
	assert.Equal(t, http.StatusBadRequest, pressRate(s, `{"cloud":"Azure","project":"","per":"week","amount":7}`).Code, "Azure was not asked yet")

	s.readUsageClouds(t.Context(), orchard, now)
	assert.Equal(t, Rate{Last: Month}, *s.cloudsNow(t.Context(), now)["Azure"].Rate, "nothing said is no max")
	for _, body := range []string{`{"cloud":"Azure","project":"","per":"week","amount":7}`, `{"cloud":"Azure","project":"","per":"month","amount":20}`, `{"cloud":"Azure","project":"","per":"week","amount":5}`} {
		require.Equal(t, http.StatusOK, pressRate(s, body).Code)
	}
	said := s.cloudsNow(t.Context(), now)["Azure"]
	assert.Equal(t, Rate{Of: Each{Week: 5, Month: 20}, Last: Week}, *said.Rate)
	assert.InDelta(t, 20, said.Limit, 0.001)
	assert.Equal(t, http.StatusBadRequest, pressRate(s, `{"cloud":"Azure","project":"shed","per":"day","amount":1}`).Code)
}
