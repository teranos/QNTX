package usage

// "to me it seems like we can have the exact same thing for Azure and AWS"
// 「[Opus 5.6] What AWS and Azure cost a month, for the Usage element: asked every hour and kept, as the element asks」
// 「[Opus 5.6] the node every few seconds. Google's comes with its budgets' reports (google.go).」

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

// 「[Opus 5.6] WatchClouds asks each cloud the config names, at once and then every hour, until the node stops.」
func (s *Usage) WatchClouds(of am.UsageConfig) {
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
func (s *Usage) readUsageClouds(ctx context.Context, of am.UsageConfig, now time.Time) {
	keep := func(cloud string, said Cloud, err error) {
		s.cloudsMu.Lock()
		defer s.cloudsMu.Unlock()
		if err != nil {
			s.logger.Named("usage").Errorw("What a cloud costs was not read for the Usage element", "cloud", cloud, "error", err)
			said = s.clouds[cloud]
			said.Why = err.Error()
		}
		if s.clouds == nil {
			s.clouds = map[string]Cloud{}
		}
		if said.Projects == nil {
			said.Projects = []CloudProject{}
		}
		s.clouds[cloud] = said
	}
	if of.AWS.Budget != "" {
		s.cloudsMu.Lock()
		s.awsOf = of.AWS
		s.cloudsMu.Unlock()
		said, at, err := usageAWS(ctx, of.AWS, now)
		if err == nil {
			said, at = s.awsStands(said, at, now)
			// 「[Fable 5.2] A bucket that did not say its days leaves the month as the budget says it, and the days as they were, with why.」
			days, notRead := awsWeek(ctx, of.AWS, now)
			s.cloudsMu.Lock()
			s.awsAt = at
			if notRead == nil {
				s.awsDays = days
			}
			s.cloudsMu.Unlock()
			if notRead != nil {
				s.logger.Named("usage").Errorw("What a day and a week cost at AWS was not read for the Usage element", "error", notRead)
				said.Why = notRead.Error()
			}
		}
		keep("AWS", said, err)
	}
	if of.Azure.Subscription != "" {
		said, days, err := s.usageAzure(ctx, of.Azure, now)
		if err == nil {
			s.cloudsMu.Lock()
			s.azureDays = days
			s.cloudsMu.Unlock()
		}
		keep("Azure", said, err)
	}
}

// 「[Opus 5.6] cloudsNow is every cloud as it was last read, by its name.」
func (s *Usage) cloudsNow(ctx context.Context, now time.Time) map[string]Cloud {
	clouds := map[string]Cloud{}
	s.cloudsMu.Lock()
	for name, said := range s.clouds {
		clouds[name] = said
	}
	days, awsDays, awsAt := s.azureDays, s.awsDays, s.awsAt
	s.cloudsMu.Unlock()
	if azure, named := clouds["Azure"]; named {
		if err := s.azureInto(ctx, &azure, days, now); err != nil {
			s.logger.Named("usage").Errorw("The max at Azure was not read for the Usage element", "error", err)
			azure.Why = err.Error()
		}
		clouds["Azure"] = azure
	}
	if said, named := clouds["AWS"]; named {
		if err := s.awsInto(ctx, &said, awsDays, awsAt, now); err != nil {
			s.logger.Named("usage").Errorw("The max at AWS was not read for the Usage element", "error", err)
			said.Why = err.Error()
		}
		clouds["AWS"] = said
	}
	google, err := s.usageGoogleNow(now)
	if err != nil {
		s.logger.Named("usage").Errorw("What Google costs was not read for the Usage element", "error", err)
		google = &Cloud{Projects: []CloudProject{}, Why: err.Error()}
	}
	if google != nil {
		if err := s.netInto(ctx, google, now); err != nil {
			s.logger.Named("usage").Errorw("What goes over the net was not read for the Usage element", "error", err)
			google.Why = err.Error()
		}
		clouds["Google"] = *google
	}
	return clouds
}

func usageNextMonth(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
}

// 「[Opus 5.6] awsBudgetAsk asks AWS Budgets one operation, signed with the host's own credentials.」
func awsBudgetAsk(ctx context.Context, operation string, of, out any) error {
	asked, err := json.Marshal(of)
	if err != nil {
		return errors.Wrap(err, "what the node asks AWS did not encode")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, awsBudgets+"/", bytes.NewReader(asked))
	if err != nil {
		return errors.Wrapf(err, "the node could not ask %s", awsBudgets)
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AWSBudgetServiceGateway."+operation)
	signs, err := awsSigns(ctx)
	if err != nil {
		return errors.Wrap(err, "failed to load AWS credentials for the budget")
	}
	as, err := signs.Retrieve(ctx)
	if err != nil {
		return errors.Wrap(err, "the host has no AWS credentials for the budget")
	}
	sum := sha256.Sum256(asked)
	// 「[Opus 5.6] AWS Budgets is one service for every region, signed for as us-east-1.」
	if err := v4.NewSigner().SignHTTP(ctx, as, req, hex.EncodeToString(sum[:]), "budgets", "us-east-1", time.Now()); err != nil {
		return errors.Wrap(err, "what the node asks AWS was not signed")
	}
	return usageAsk(req, out)
}

// 「[Opus 5.6] usageAWS is the budget as AWS says it: spent, its limit, and per day what AWS forecasts of the days left.」
func usageAWS(ctx context.Context, of am.UsageAWSConfig, now time.Time) (Cloud, time.Time, error) {
	type spend struct {
		Amount string `json:"Amount"`
		Unit   string `json:"Unit"`
	}
	var said struct {
		Budget struct {
			TimeUnit string `json:"TimeUnit"`
			// 「[Opus 5.6] Counted is when AWS last counted, in seconds since 1970. AWS's docs call it the last time the」
			// 「[Opus 5.6] budget was updated, and it moves with no one touching the budget.」
			Counted float64 `json:"LastUpdatedTime"`
			Limit   spend   `json:"BudgetLimit"`
			Spent   struct {
				Actual   spend `json:"ActualSpend"`
				Forecast spend `json:"ForecastedSpend"`
			} `json:"CalculatedSpend"`
		} `json:"Budget"`
	}
	if err := awsBudgetAsk(ctx, "DescribeBudget", map[string]any{"AccountId": of.Account, "BudgetName": of.Budget}, &said); err != nil {
		return Cloud{}, time.Time{}, errors.Wrapf(err, "the budget %s of %s was not read", of.Budget, of.Account)
	}
	budget := said.Budget
	if budget.TimeUnit != "MONTHLY" {
		return Cloud{}, time.Time{}, errors.Newf("the budget %s of %s is %q, not of a month", of.Budget, of.Account, budget.TimeUnit)
	}
	if budget.Counted <= 0 {
		return Cloud{}, time.Time{}, errors.Newf("the budget %s of %s does not say when AWS last counted it", of.Budget, of.Account)
	}
	cost, err := strconv.ParseFloat(budget.Spent.Actual.Amount, 64)
	if err != nil {
		return Cloud{}, time.Time{}, errors.Wrapf(err, "AWS said %q was spent", budget.Spent.Actual.Amount)
	}
	limit, err := strconv.ParseFloat(budget.Limit.Amount, 64)
	if err != nil {
		return Cloud{}, time.Time{}, errors.Wrapf(err, "AWS said %q is the limit", budget.Limit.Amount)
	}
	until := usageNextMonth(now)
	perDay := 0.0
	// 「[Opus 5.6] A young account or month has no forecast.」
	if budget.Spent.Forecast.Amount != "" {
		forecast, err := strconv.ParseFloat(budget.Spent.Forecast.Amount, 64)
		if err != nil {
			return Cloud{}, time.Time{}, errors.Wrapf(err, "AWS forecast %q", budget.Spent.Forecast.Amount)
		}
		perDay = max(0, forecast-cost) / (until.Sub(now).Hours() / 24)
	}
	name := of.Name
	if name == "" {
		name = of.Account
	}
	return Cloud{Name: name, Cost: cost, Limit: limit, PerDay: perDay, Until: until.Format(time.RFC3339), Currency: budget.Spent.Actual.Unit,
		Projects: []CloudProject{{Name: of.Account, Cost: cost, Limit: limit, PerDay: perDay}}}, time.Unix(int64(budget.Counted), 0).UTC(), nil
}

// "i know i wont be paying a dime to Azure"
// 「[Fable 5.2] usageAzure is what Azure says of the subscription: each day's charges in dollars, whoever pays them, the credit they」
// 「[Fable 5.2] come out of while one stands, each resource group's part, and what was free. What is not read of the last three is said in Why.」
func (s *Usage) usageAzure(ctx context.Context, of am.UsageAzureConfig, now time.Time) (Cloud, map[time.Time]float64, error) {
	token, err := s.azureToken(ctx, of)
	if err != nil {
		return Cloud{}, nil, err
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
		Name string `json:"displayName"`
	}
	if err := ask(at+"?api-version=2022-12-01", &subscription); err != nil {
		return Cloud{}, nil, errors.Wrapf(err, "the subscription %s was not read", of.Subscription)
	}
	said := Cloud{Name: subscription.Name, Until: usageNextMonth(now).Format(time.RFC3339), Currency: "USD"}
	var why []string
	notRead := func(err error, what string) {
		s.logger.Named("usage").Errorw(what, "error", err)
		why = append(why, err.Error())
	}
	// 「[Fable 5.2] A group's part is counted since the credit began, and since the month began where no credit stands.」
	since, parts := azureSince(now), Began(Month, now)
	credit, began, err := azureCredit(ask, at, now)
	if err != nil {
		notRead(err, "The credit at Azure was not read for the Usage element")
	}
	if credit != nil {
		said.Credit, parts = credit, began
		if began.Before(since) {
			since = began
		}
	}
	var charges []azureCharge
	next := at + "/providers/Microsoft.Consumption/usageDetails?api-version=" + azureConsumptionAPI + "&startDate=" +
		since.Format(time.DateOnly) + "&endDate=" + now.UTC().Format(time.DateOnly)
	for next != "" {
		var page struct {
			Value []struct {
				Properties azureCharge `json:"properties"`
			} `json:"value"`
			Next string `json:"nextLink"`
		}
		if err := ask(next, &page); err != nil {
			return Cloud{}, nil, errors.Wrapf(err, "the charges of %s were not read", of.Subscription)
		}
		for _, one := range page.Value {
			charges = append(charges, one.Properties)
		}
		next = page.Next
		if next != "" && !strings.HasPrefix(next, azureManagement+"/") {
			return Cloud{}, nil, errors.Newf("Azure's next page of charges is at %s, which is not Azure's", next)
		}
	}
	days := map[time.Time]float64{}
	for _, one := range charges {
		dollars, err := one.dollars()
		if err != nil {
			return Cloud{}, nil, err
		}
		days[one.Date.UTC().Truncate(24*time.Hour)] += dollars
	}
	projects, free, last, err := azureParts(charges, parts, now)
	if err != nil {
		return Cloud{}, nil, err
	}
	said.Projects = projects
	said.Free, err = s.azureFreeWorth(ctx, free, last, now)
	if err != nil {
		notRead(err, "What was free at Azure was not priced for the Usage element")
	}
	said.Why = strings.Join(why, "; ")
	return said, days, nil
}

// 「[Opus 5.6] azureToken is the node at Azure: its identity token traded at the tenant that trusts its issuer.」
func (s *Usage) azureToken(ctx context.Context, of am.UsageAzureConfig) (string, error) {
	assertion, err := s.node.IdentityToken(azureAudience)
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
		return "", errors.Wrapf(err, "Azure did not trade the identity of %s", s.node.DID())
	}
	if traded.Token == "" {
		return "", errors.Newf("Azure gave no token for %s", s.node.DID())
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
