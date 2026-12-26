package server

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
	budgets, login, management, signs := awsBudgets, azureLogin, azureManagement, awsSigns
	awsBudgets, azureLogin, azureManagement = served.URL, served.URL, served.URL
	awsSigns = func(context.Context) (aws.CredentialsProvider, error) {
		return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "the-host", SecretAccessKey: "x"}, nil
		}), nil
	}
	t.Cleanup(func() {
		served.Close()
		awsBudgets, azureLogin, azureManagement, awsSigns = budgets, login, management, signs
	})
	return asked
}

const awsSaid = `{"Budget":{"BudgetName":"monthly","TimeUnit":"MONTHLY","BudgetLimit":{"Amount":"50.0","Unit":"USD"},
	"CalculatedSpend":{"ActualSpend":{"Amount":"39.0","Unit":"USD"},"ForecastedSpend":{"Amount":"45.0","Unit":"USD"}}}}`

// "to me it seems like we can have the exact same thing for Azure and AWS"
func TestAMonthAtAWSIsItsBudget(t *testing.T) {
	asked := cloudsStandingIn(t, map[string]string{"": awsSaid})
	s, _ := connectedToGoogle(t)
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	of := am.UsageConfig{AWS: am.UsageAWSConfig{Account: "123456789012", Budget: "monthly", Name: "garden"}}
	s.readUsageClouds(context.Background(), of, now)
	assert.Equal(t, map[string]usageCloud{"AWS": {Name: "garden", Cost: 39, Limit: 50, PerDay: 1, Until: "2027-01-01T00:00:00Z", Currency: "USD",
		Projects: []usageCloudProject{{Name: "123456789012", Cost: 39, Limit: 50, PerDay: 1}}}}, s.cloudsNow(now))
	require.Len(t, *asked, 1)
	assert.Contains(t, (*asked)[0].Header.Get("Authorization"), "/us-east-1/budgets/aws4_request")
}

// 「[Opus 5.6] What was read before stands, beside why it is not newer.」
func TestAMonthNotReadSaysWhyAndKeepsWhatItSaid(t *testing.T) {
	answers := map[string]string{"": awsSaid}
	cloudsStandingIn(t, answers)
	s, _ := connectedToGoogle(t)
	of := am.UsageConfig{AWS: am.UsageAWSConfig{Account: "123456789012", Budget: "monthly"}}
	s.readUsageClouds(context.Background(), of, time.Now())
	delete(answers, "")
	s.readUsageClouds(context.Background(), of, time.Now())
	said := s.cloudsNow(time.Now())["AWS"]
	assert.InDelta(t, 39, said.Cost, 0.001)
	assert.Contains(t, said.Why, "answered 403")
}

// "i know i wont be paying a dime to Azure"
func TestAzureWithItsSpendingLimitOnBillsNothing(t *testing.T) {
	asked := cloudsStandingIn(t, map[string]string{"token": `{"access_token":"traded"}`, "sub-1": `{"displayName":"the subscription","subscriptionPolicies":{"spendingLimit":"On"}}`})
	s, _ := connectedToGoogle(t)
	of := am.UsageConfig{Azure: am.UsageAzureConfig{Tenant: "t-1", Client: "c-1", Subscription: "sub-1"}}
	s.readUsageClouds(context.Background(), of, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
	assert.Equal(t, usageCloud{Name: "the subscription", Until: "2027-01-01T00:00:00Z", Currency: "USD", Projects: []usageCloudProject{}}, s.usageClouds["Azure"])
	require.Len(t, *asked, 2)
	assert.Equal(t, "c-1", (*asked)[0].Form.Get("client_id"))
	assert.NotEmpty(t, (*asked)[0].Form.Get("client_assertion"))
	assert.Equal(t, "Bearer traded", (*asked)[1].Header.Get("Authorization"))
}

func TestAzureWithoutASpendingLimitSaysItsCharges(t *testing.T) {
	cloudsStandingIn(t, map[string]string{"token": `{"access_token":"traded"}`, "sub-1": `{"displayName":"the subscription","subscriptionPolicies":{"spendingLimit":"Off"}}`,
		"usageDetails":  `{"value":[{"properties":{"costInBillingCurrency":1.25,"billingCurrencyCode":"EUR"}}],"nextLink":"HERE/subscriptions/sub-1/usageDetails?page=2"}`,
		"usageDetails2": `{"value":[{"properties":{"costInBillingCurrency":0.5,"billingCurrencyCode":"EUR"}}]}`})
	s, _ := connectedToGoogle(t)
	said, err := s.usageAzure(context.Background(), am.UsageAzureConfig{Tenant: "t-1", Client: "c-1", Subscription: "sub-1"}, time.Now())
	require.NoError(t, err)
	assert.InDelta(t, 1.75, said.Cost, 0.001)
	assert.Equal(t, "EUR", said.Currency)
}

// 「[Opus 5.6] A node that names no cloud says an empty list of them, which the element draws as nothing.」
func TestANodeThatNamesNoCloudSaysNone(t *testing.T) {
	s, _ := connectedToGoogle(t)
	s.readUsageClouds(context.Background(), am.UsageConfig{}, time.Now())
	said, err := json.Marshal(s.cloudsNow(time.Now()))
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(said))
}
