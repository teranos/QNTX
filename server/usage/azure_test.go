package usage

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	am "github.com/teranos/QNTX/internal/config"
)

var orchard = am.UsageConfig{Azure: am.UsageAzureConfig{Tenant: "t-1", Client: "c-1", Subscription: "sub-1"}}

func azureSaying(limit string) map[string]string {
	return map[string]string{"token": `{"access_token":"traded"}`, "sub-1": `{"displayName":"Orchard","subscriptionPolicies":{"spendingLimit":"` + limit + `"}}`,
		"default": `{"properties":{}}`, "usageDetails": `{"value":[]}`}
}

// 「[Fable 5.2] The request of asked that went for the charges.」
func chargesAsked(t *testing.T, asked []*http.Request) *http.Request {
	t.Helper()
	for _, one := range asked {
		if strings.HasSuffix(one.URL.Path, "/usageDetails") && one.URL.Query().Get("page") == "" {
			return one
		}
	}
	require.Fail(t, "the charges were not asked")
	return nil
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
	assert.Equal(t, "2026-11-30", chargesAsked(t, *asked).URL.Query().Get("startDate"))
	assert.Equal(t, "2026-12-02", chargesAsked(t, *asked).URL.Query().Get("endDate"))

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

const (
	orchardPays    = `{"properties":{"billingProfileId":"/providers/Microsoft.Billing/billingAccounts/acct/billingProfiles/prof"}}`
	orchardCredit  = `{"value":[{"properties":{"originalAmount":{"currency":"USD","value":200},"startDate":"2026-11-25T23:23:22.0000000Z","expirationDate":"2026-12-25T23:23:22.0000000Z"}}]}`
	orchardCharges = `{"value":[
		{"properties":{"date":"2026-11-26T00:00:00Z","costInUSD":30,"resourceGroup":"Genome","meterName":"FX4ms v2","quantity":24,"unitOfMeasure":"1 Hour"}},
		{"properties":{"date":"2026-12-01T00:00:00Z","costInUSD":8,"resourceGroup":"genome","meterName":"FX4ms v2","quantity":6,"unitOfMeasure":"1 Hour"}},
		{"properties":{"date":"2026-12-01T00:00:00Z","costInUSD":0.5,"resourceGroup":"Z","meterName":"S4 LRS Disk","quantity":0.3,"unitOfMeasure":"1/Month"}},
		{"properties":{"date":"2026-11-30T00:00:00Z","costInUSD":0,"resourceGroup":"Z","meterName":"B2ats v2 - Free","meterSubCategory":"Virtual Machines Basv2 Series","resourceLocation":"swedencentral","quantity":12,"unitOfMeasure":"1 Hour"}},
		{"properties":{"date":"2026-12-01T00:00:00Z","costInUSD":0,"resourceGroup":"z","meterName":"B2ats v2 - Free","meterSubCategory":"Virtual Machines Basv2 Series","resourceLocation":"swedencentral","quantity":24,"unitOfMeasure":"1 Hour"}}]}`
)

// "Free services until 27 Dec  NN $"
// "NN being the amount we got for free in total out of this"
// "and tapping it, shows you what services and how much each"
func TestACreditAtAzureIsReadWithEachGroupsPartAndWhatWasFree(t *testing.T) {
	answers := azureSaying("On")
	answers["default"], answers["lots"], answers["usageDetails"] = orchardPays, orchardCredit, orchardCharges
	answers["balanceSummary"] = `{"properties":{"balanceSummary":{"currentBalance":{"currency":"USD","value":200},"estimatedBalance":{"currency":"USD","value":161.5}}}}`
	answers["prices"] = `{"Items":[{"retailPrice":0.5,"tierMinimumUnits":100,"unitOfMeasure":"1 Hour","currencyCode":"USD"},{"retailPrice":0.01,"tierMinimumUnits":0,"unitOfMeasure":"1 Hour","currencyCode":"USD"}]}`
	asked := cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), orchard, now)

	said := s.cloudsNow(t.Context(), now)["Azure"]
	assert.Empty(t, said.Why)
	assert.Equal(t, &Credit{Of: 200, Left: 161.5, Ends: "2026-12-25T23:23:22Z", Paid: Each{Week: 8.5, Month: 8.5}, PerDay: 8.5}, said.Credit)
	assert.Equal(t, []CloudProject{{Name: "genome", Cost: 38, PerDay: 8}, {Name: "z", Cost: 0.5, PerDay: 0.5}}, said.Projects, "since the credit began, Z and z as one")
	assert.Equal(t, Each{}, said.Rate.Took, "the credit paid them all")
	assert.Zero(t, said.Cost)
	assert.Zero(t, said.PerDay)
	assert.Zero(t, s.clouds["Azure"].Credit.Paid, "what the node keeps is as Azure said it")
	assert.Equal(t, "2026-11-25", chargesAsked(t, *asked).URL.Query().Get("startDate"), "from the day the credit began")

	require.NotNil(t, said.Free)
	assert.Equal(t, "2026-12-01T00:00:00Z", said.Free.Until)
	assert.InDelta(t, 0.36, said.Free.Worth, 0.0001, "36 hours at the first tier")
	require.Len(t, said.Free.Services, 1)
	assert.Equal(t, "B2ats v2", said.Free.Services[0].Name)
	priced := (*asked)[len(*asked)-1].URL.Query().Get("$filter")
	assert.Equal(t, "priceType eq 'Consumption' and armRegionName eq 'swedencentral' and productName eq 'Virtual Machines Basv2 Series' and meterName eq 'B2ats v2'", priced)

	before := len(*asked)
	s.readUsageClouds(t.Context(), orchard, now.Add(time.Hour))
	for _, one := range (*asked)[before:] {
		assert.NotContains(t, one.URL.Path, "/api/retail/prices", "a price stands for a day")
	}
}

// "its coming our of the 200E allowance they give you for a month"
func TestOnlyWhatTheCreditDidNotPayCountsTowardsTheMax(t *testing.T) {
	day := func(said string) time.Time { return at(said + "T00:00:00Z") }
	days := map[time.Time]float64{day("2026-12-20"): 3, day("2026-12-21"): 30, day("2026-12-22"): 8, day("2026-12-25"): 1, day("2026-12-26"): 2}
	lot := azureLot{of: 200, began: at("2026-12-21T23:23:22Z"), ends: at("2026-12-25T23:23:22Z")}

	assert.Equal(t, map[time.Time]float64{day("2026-12-21"): 30, day("2026-12-22"): 8, day("2026-12-25"): 1}, azurePaid(days, []azureLot{lot}),
		"from the day it began to the day it ended")
	lot.of = 32
	assert.Equal(t, map[time.Time]float64{day("2026-12-21"): 30, day("2026-12-22"): 2}, azurePaid(days, []azureLot{lot}), "until it is used up")
	later := azureLot{of: 5, began: at("2026-12-22T00:00:00Z"), ends: at("2027-01-22T00:00:00Z")}
	assert.Equal(t, map[time.Time]float64{day("2026-12-21"): 30, day("2026-12-22"): 7}, azurePaid(days, []azureLot{later, lot}), "and then the next one")
	assert.Empty(t, azurePaid(days, nil))
}

func TestWhatACreditPaidBeforeItEndedTheNextOneDidNot(t *testing.T) {
	day := func(said string) time.Time { return at(said + "T00:00:00Z") }
	ended := azureLot{of: 100, began: day("2026-11-01"), ends: day("2026-12-01")}
	stands := azureLot{of: 100, began: day("2026-11-15"), ends: day("2027-01-01")}
	longGone := azureLot{of: 100, began: day("2026-09-01"), ends: day("2026-10-01")}

	lots := azureLotsSince([]azureLot{longGone, ended, stands}, day("2026-12-01"))
	assert.Equal(t, []azureLot{ended, stands}, lots)
	assert.Equal(t, 100.0, azurePaid(map[time.Time]float64{day("2026-11-20"): 100, day("2026-12-01"): 100}, lots)[day("2026-12-01")])
	assert.Empty(t, azureLotsSince([]azureLot{longGone, ended}, day("2026-12-01")))
}

func TestACreditThatEndedThisMonthPaidItsDaysAllTheSame(t *testing.T) {
	answers := azureSaying("Off")
	answers["default"], answers["usageDetails"] = orchardPays, `{"value":[
		{"properties":{"date":"2026-12-24T00:00:00Z","costInUSD":6,"resourceGroup":"genome"}},
		{"properties":{"date":"2026-12-26T00:00:00Z","costInUSD":1.5,"resourceGroup":"genome"}}]}`
	answers["lots"] = orchardCredit
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-26T12:00:00Z")
	s.readUsageClouds(t.Context(), orchard, now)

	said := s.cloudsNow(t.Context(), now)["Azure"]
	assert.Empty(t, said.Why)
	assert.Nil(t, said.Credit, "it stands no more")
	assert.Equal(t, Each{Day: 1.5, Week: 1.5, Month: 1.5}, said.Rate.Took)
}

func TestACreditAzureDoesNotSayLeavesTheChargesReadAndSaysWhy(t *testing.T) {
	answers := azureSaying("On")
	answers["default"], answers["usageDetails"] = orchardPays, orchardCharges
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), orchard, now)

	said := s.cloudsNow(t.Context(), now)["Azure"]
	assert.Nil(t, said.Credit)
	assert.Contains(t, said.Why, "the credit Azure gave was not read")
	assert.Contains(t, said.Why, "no lots here", "as Azure answered it")
	assert.Contains(t, said.Why, "the price of B2ats v2 in swedencentral was not read")
	assert.InDelta(t, 8.5, said.Rate.Took.Month, 0.0001)
	assert.Equal(t, []CloudProject{{Name: "genome", Cost: 8, PerDay: 8}, {Name: "z", Cost: 0.5, PerDay: 0.5}}, said.Projects, "since the month began, with no credit")
	require.NotNil(t, said.Free)
	assert.Empty(t, said.Free.Services, "a service with no price is left out, and why is said")
}

func TestAFreeServiceAzureListsNoPriceForIsSaid(t *testing.T) {
	answers := azureSaying("On")
	answers["usageDetails"] = orchardCharges
	answers["prices"] = `{"Items":[{"retailPrice":0.01,"tierMinimumUnits":0,"unitOfMeasure":"1 Hour","currencyCode":"USD"},{"retailPrice":0.02,"tierMinimumUnits":0,"unitOfMeasure":"1 Hour","currencyCode":"USD"}]}`
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), orchard, now)
	assert.Contains(t, s.cloudsNow(t.Context(), now)["Azure"].Why, "at 0.01 and at 0.02")
}
