package usage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	am "github.com/teranos/QNTX/internal/config"
)

// 「[Opus 5.6] cloudsStandingIn answers as AWS and Azure do, by the last part of what is asked.」
func cloudsStandingIn(t *testing.T, answers map[string]string) *[]*http.Request {
	t.Helper()
	asked := &[]*http.Request{}
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		*asked = append(*asked, r)
		key := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] + r.URL.Query().Get("page")
		answer, known := answers[key]
		if !known {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("no " + key + " here"))
			return
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(answer, "HERE", "http://"+r.Host)))
	}))
	budgets, login, management, signs, prices := awsBudgets, azureLogin, azureManagement, awsSigns, azurePrices
	awsBudgets, azureLogin, azureManagement, azurePrices = served.URL, served.URL, served.URL, served.URL
	awsSigns = func(context.Context) (aws.CredentialsProvider, error) {
		return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "the-host", SecretAccessKey: "x"}, nil
		}), nil
	}
	t.Cleanup(func() {
		served.Close()
		awsBudgets, azureLogin, azureManagement, awsSigns, azurePrices = budgets, login, management, signs, prices
	})
	return asked
}

const awsSaid = `{"Budget":{"BudgetName":"monthly","TimeUnit":"MONTHLY","LastUpdatedTime":1798243200.5,"BudgetLimit":{"Amount":"50.0","Unit":"USD"},
	"CalculatedSpend":{"ActualSpend":{"Amount":"39.0","Unit":"USD"},"ForecastedSpend":{"Amount":"45.0","Unit":"USD"}}}}`

// "to me it seems like we can have the exact same thing for Azure and AWS"
func TestAMonthAtAWSIsItsBudget(t *testing.T) {
	asked := cloudsStandingIn(t, map[string]string{"": awsSaid})
	s := onANode(t, nil)
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	of := am.UsageConfig{AWS: am.UsageAWSConfig{Account: "123456789012", Budget: "monthly", Name: "garden"}}
	s.readUsageClouds(context.Background(), of, now)
	rate := &Rate{Of: Each{Month: 50}, Took: Each{Month: 39}, Last: Month}
	assert.Equal(t, map[string]Cloud{"AWS": {Name: "garden", Cost: 39, Limit: 50, PerDay: 1, Until: "2027-01-01T00:00:00Z", Currency: "USD", Rate: rate,
		Why: "am.toml's [usage.aws] names no bucket and region, so a day and a week at AWS are not counted", unsureDays: true,
		Projects: []CloudProject{{Name: "123456789012", Cost: 39, Limit: 50, PerDay: 1, Rate: rate}}}}, s.cloudsNow(t.Context(), now))
	require.Len(t, *asked, 1)
	assert.Contains(t, (*asked)[0].Header.Get("Authorization"), "/us-east-1/budgets/aws4_request")
}

// 「[Opus 5.6] What was read before stands, beside why it is not newer.」
func TestAMonthNotReadSaysWhyAndKeepsWhatItSaid(t *testing.T) {
	answers := map[string]string{"": awsSaid}
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	of := am.UsageConfig{AWS: am.UsageAWSConfig{Account: "123456789012", Budget: "monthly"}}
	now := at("2026-12-26T12:00:00Z")
	s.readUsageClouds(context.Background(), of, now)
	delete(answers, "")
	s.readUsageClouds(context.Background(), of, now)
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.InDelta(t, 39, said.Cost, 0.001)
	assert.Contains(t, said.Why, "answered 403")
}

// "i know i wont be paying a dime to Azure"
// 「[Fable 5.2] A spending limit that is on keeps nothing from being asked: who pays the subscription, and its charges, are asked too.」
func TestAzureWithItsSpendingLimitOnIsAskedItsChargesToo(t *testing.T) {
	asked := cloudsStandingIn(t, map[string]string{"token": `{"access_token":"traded"}`, "sub-1": `{"displayName":"the subscription","subscriptionPolicies":{"spendingLimit":"On"}}`,
		"default": `{"properties":{}}`, "usageDetails": `{"value":[]}`})
	s := onANode(t, nil)
	of := am.UsageConfig{Azure: am.UsageAzureConfig{Tenant: "t-1", Client: "c-1", Subscription: "sub-1"}}
	s.readUsageClouds(context.Background(), of, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
	assert.Equal(t, Cloud{Name: "the subscription", Until: "2027-01-01T00:00:00Z", Currency: "USD", Projects: []CloudProject{}}, s.clouds["Azure"])
	require.Len(t, *asked, 4)
	assert.Equal(t, "c-1", (*asked)[0].Form.Get("client_id"))
	assert.NotEmpty(t, (*asked)[0].Form.Get("client_assertion"))
	assert.Equal(t, "Bearer traded", (*asked)[1].Header.Get("Authorization"))
	assert.Contains(t, (*asked)[2].URL.Path, "/providers/Microsoft.Billing/billingProperty/default")
	assert.Contains(t, (*asked)[3].URL.Path, "/providers/Microsoft.Consumption/usageDetails")
}

// 「[Opus 5.6] A node that names no cloud says an empty list of them, which the element draws as nothing.」
func TestANodeThatNamesNoCloudSaysNone(t *testing.T) {
	s := onANode(t, nil)
	s.readUsageClouds(context.Background(), am.UsageConfig{}, time.Now())
	said, err := json.Marshal(s.cloudsNow(t.Context(), time.Now()))
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(said))
}
