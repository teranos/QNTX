package server

// "to me it seems like we can have the exact same thing for Azure and AWS"
// 「[Opus 5.6] What AWS and Azure cost a month, for the Usage element: asked every hour and kept, as the element asks」
// 「[Opus 5.6] the node every few seconds. Google's comes with its budgets' reports (usage_google.go).」

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"

	am "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Where AWS and Azure answer. Vars so a test points them at a stand-in.」
var (
	awsBudgets      = "https://budgets.amazonaws.com"
	azureLogin      = "https://login.microsoftonline.com"
	azureManagement = "https://management.azure.com"
	awsSigns        = func(ctx context.Context) (aws.CredentialsProvider, error) {
		cfg, err := awsconfig.LoadDefaultConfig(ctx)
		return cfg.Credentials, err
	}
	usageCloudCalls = &http.Client{Timeout: 20 * time.Second}
)

const (
	usageCloudsEvery = time.Hour
	azureAudience    = "api://AzureADTokenExchange"
)

// 「[Opus 5.6] watchUsageClouds asks each cloud the config names, at once and then every hour, until the node stops.」
func (s *QNTXServer) watchUsageClouds(of am.UsageConfig) {
	for {
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
		s.readUsageClouds(ctx, of, time.Now())
		cancel()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(usageCloudsEvery):
		}
	}
}

// 「[Opus 5.6] readUsageClouds keeps what each said; one that did not say it keeps what it said before, with why.」
func (s *QNTXServer) readUsageClouds(ctx context.Context, of am.UsageConfig, now time.Time) {
	keep := func(cloud string, said usageCloud, err error) {
		s.usageCloudsMu.Lock()
		defer s.usageCloudsMu.Unlock()
		if err != nil {
			s.logger.Named("usage").Errorw("What a cloud costs was not read for the Usage element", "cloud", cloud, "error", err)
			said = s.usageClouds[cloud]
			said.Why = err.Error()
		}
		if s.usageClouds == nil {
			s.usageClouds = map[string]usageCloud{}
		}
		if said.Projects == nil {
			said.Projects = []usageCloudProject{}
		}
		s.usageClouds[cloud] = said
	}
	if of.AWS.Budget != "" {
		said, err := usageAWS(ctx, of.AWS, now)
		keep("AWS", said, err)
	}
	if of.Azure.Subscription != "" {
		said, err := s.usageAzure(ctx, of.Azure, now)
		keep("Azure", said, err)
	}
}

// 「[Opus 5.6] cloudsNow is every cloud as it was last read, by its name.」
func (s *QNTXServer) cloudsNow(now time.Time) map[string]usageCloud {
	clouds := map[string]usageCloud{}
	s.usageCloudsMu.Lock()
	for name, said := range s.usageClouds {
		clouds[name] = said
	}
	s.usageCloudsMu.Unlock()
	google, err := s.usageGoogleNow(now)
	if err != nil {
		s.logger.Named("usage").Errorw("What Google costs was not read for the Usage element", "error", err)
		google = &usageCloud{Projects: []usageCloudProject{}, Why: err.Error()}
	}
	if google != nil {
		clouds["Google"] = *google
	}
	return clouds
}

func usageNextMonth(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
}

// 「[Opus 5.6] usageAWS is the budget as AWS says it: spent, its limit, and per day what AWS forecasts of the days left.」
func usageAWS(ctx context.Context, of am.UsageAWSConfig, now time.Time) (usageCloud, error) {
	asked, err := json.Marshal(map[string]string{"AccountId": of.Account, "BudgetName": of.Budget})
	if err != nil {
		return usageCloud{}, errors.Wrap(err, "what the node asks AWS did not encode")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, awsBudgets+"/", bytes.NewReader(asked))
	if err != nil {
		return usageCloud{}, errors.Wrapf(err, "the node could not ask %s", awsBudgets)
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AWSBudgetServiceGateway.DescribeBudget")
	signs, err := awsSigns(ctx)
	if err != nil {
		return usageCloud{}, errors.Wrap(err, "failed to load AWS credentials to read the budget")
	}
	as, err := signs.Retrieve(ctx)
	if err != nil {
		return usageCloud{}, errors.Wrap(err, "the host has no AWS credentials to read the budget with")
	}
	sum := sha256.Sum256(asked)
	// 「[Opus 5.6] AWS Budgets is one service for every region, signed for as us-east-1.」
	if err := v4.NewSigner().SignHTTP(ctx, as, req, hex.EncodeToString(sum[:]), "budgets", "us-east-1", time.Now()); err != nil {
		return usageCloud{}, errors.Wrap(err, "what the node asks AWS was not signed")
	}
	type spend struct {
		Amount string `json:"Amount"`
		Unit   string `json:"Unit"`
	}
	var said struct {
		Budget struct {
			TimeUnit string `json:"TimeUnit"`
			Limit    spend  `json:"BudgetLimit"`
			Spent    struct {
				Actual   spend `json:"ActualSpend"`
				Forecast spend `json:"ForecastedSpend"`
			} `json:"CalculatedSpend"`
		} `json:"Budget"`
	}
	if err := usageAsk(req, &said); err != nil {
		return usageCloud{}, errors.Wrapf(err, "the budget %s of %s was not read", of.Budget, of.Account)
	}
	budget := said.Budget
	if budget.TimeUnit != "MONTHLY" {
		return usageCloud{}, errors.Newf("the budget %s of %s is %q, not of a month", of.Budget, of.Account, budget.TimeUnit)
	}
	cost, err := strconv.ParseFloat(budget.Spent.Actual.Amount, 64)
	if err != nil {
		return usageCloud{}, errors.Wrapf(err, "AWS said %q was spent", budget.Spent.Actual.Amount)
	}
	limit, err := strconv.ParseFloat(budget.Limit.Amount, 64)
	if err != nil {
		return usageCloud{}, errors.Wrapf(err, "AWS said %q is the limit", budget.Limit.Amount)
	}
	until := usageNextMonth(now)
	perDay := 0.0
	// 「[Opus 5.6] A young account or month has no forecast.」
	if budget.Spent.Forecast.Amount != "" {
		forecast, err := strconv.ParseFloat(budget.Spent.Forecast.Amount, 64)
		if err != nil {
			return usageCloud{}, errors.Wrapf(err, "AWS forecast %q", budget.Spent.Forecast.Amount)
		}
		perDay = max(0, forecast-cost) / (until.Sub(now).Hours() / 24)
	}
	name := of.Name
	if name == "" {
		name = of.Account
	}
	return usageCloud{Name: name, Cost: cost, Limit: limit, PerDay: perDay, Until: until.Format(time.RFC3339), Currency: budget.Spent.Actual.Unit,
		Projects: []usageCloudProject{{Name: of.Account, Cost: cost, Limit: limit, PerDay: perDay}}}, nil
}

// "i know i wont be paying a dime to Azure"
// 「[Opus 5.6] usageAzure is what Azure bills the subscription. While its spending limit is on Azure takes only the」
// 「[Opus 5.6] free credit and bills nothing; once it is off, it is what the month's charges come to.」
func (s *QNTXServer) usageAzure(ctx context.Context, of am.UsageAzureConfig, now time.Time) (usageCloud, error) {
	token, err := s.azureToken(ctx, of)
	if err != nil {
		return usageCloud{}, err
	}
	at := azureManagement + "/subscriptions/" + url.PathEscape(of.Subscription)
	ask := func(at string, out any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
		if err != nil {
			return errors.Wrapf(err, "the node could not ask %s", at)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return usageAsk(req, out)
	}
	var subscription struct {
		Name     string `json:"displayName"`
		Policies struct {
			SpendingLimit string `json:"spendingLimit"`
		} `json:"subscriptionPolicies"`
	}
	if err := ask(at+"?api-version=2022-12-01", &subscription); err != nil {
		return usageCloud{}, errors.Wrapf(err, "the subscription %s was not read", of.Subscription)
	}
	said := usageCloud{Name: subscription.Name, Until: usageNextMonth(now).Format(time.RFC3339), Currency: "USD"}
	if subscription.Policies.SpendingLimit == "On" {
		return said, nil
	}
	next := at + "/providers/Microsoft.Consumption/usageDetails?api-version=2023-05-01"
	for next != "" {
		var page struct {
			Value []struct {
				Properties struct {
					// 「[Opus 5.6] An older kind of account says cost and billingCurrency, a newer one these.」
					Cost     float64 `json:"cost"`
					Currency string  `json:"billingCurrency"`
					InBilled float64 `json:"costInBillingCurrency"`
					Code     string  `json:"billingCurrencyCode"`
				} `json:"properties"`
			} `json:"value"`
			Next string `json:"nextLink"`
		}
		if err := ask(next, &page); err != nil {
			return usageCloud{}, errors.Wrapf(err, "the charges of %s were not read", of.Subscription)
		}
		for _, one := range page.Value {
			said.Cost += one.Properties.Cost + one.Properties.InBilled
			for _, currency := range []string{one.Properties.Currency, one.Properties.Code} {
				if currency != "" {
					said.Currency = currency
				}
			}
		}
		next = page.Next
		if next != "" && !strings.HasPrefix(next, azureManagement+"/") {
			return usageCloud{}, errors.Newf("Azure's next page of charges is at %s, which is not Azure's", next)
		}
	}
	return said, nil
}

// 「[Opus 5.6] azureToken is the node at Azure: its identity token traded at the tenant that trusts its issuer.」
func (s *QNTXServer) azureToken(ctx context.Context, of am.UsageAzureConfig) (string, error) {
	i, err := s.theIssuer()
	if err != nil {
		return "", err
	}
	assertion, err := i.identityTokenFor(s.nodeDID.DID, auth.NamespaceSystem, azureAudience)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {of.Client},
		"scope":                 {"https://management.azure.com/.default"},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, azureLogin+"/"+url.PathEscape(of.Tenant)+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.Wrapf(err, "the node could not ask %s", azureLogin)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var traded struct {
		Token string `json:"access_token"`
	}
	if err := usageAsk(req, &traded); err != nil {
		return "", errors.Wrapf(err, "Azure did not trade the identity of %s", s.nodeDID.DID)
	}
	if traded.Token == "" {
		return "", errors.Newf("Azure gave no token for %s", s.nodeDID.DID)
	}
	return traded.Token, nil
}

// 「[Opus 5.6] usageAsk carries req out and reads its answer into out; what is refused is said as it was answered.」
func usageAsk(req *http.Request, out any) error {
	answered, err := usageCloudCalls.Do(req)
	if err != nil {
		return errors.Wrapf(err, "%s was not reached", req.URL.Host)
	}
	defer answered.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(answered.Body, 8<<20))
	if err != nil {
		return errors.Wrapf(err, "the answer of %s broke off", req.URL.Host)
	}
	if answered.StatusCode != http.StatusOK {
		return errors.Newf("%s answered %d: %s", req.URL.Host, answered.StatusCode, strings.TrimSpace(string(raw)))
	}
	return errors.Wrapf(json.Unmarshal(raw, out), "the answer of %s was not readable", req.URL.Host)
}
