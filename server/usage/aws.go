package usage

// "max rate: X day | Y week | Z month"
// 「[Fable 5.2] The max rate at AWS: kept on the node. A month is what the budget there says, and its max the budget's limit.」
// 「[Fable 5.2] A day and a week are summed from the day files teranos/aws-cost-monitoring-service writes to a bucket.」

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awscostv1 "github.com/teranos/aws-cost-monitoring-service/awscost/v1"
	"google.golang.org/protobuf/encoding/protojson"

	am "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] Where a bucket of day files answers. A var so a test points it at a stand-in.」
var awsCosts = func(bucket, region string) string {
	return "https://" + bucket + ".s3." + region + ".amazonaws.com"
}

// 「[Fable 5.2] awsDay is what the day that began at day cost at AWS, as its file in the bucket says: a Day of」
// 「[Fable 5.2] teranos/aws-cost-monitoring-service's proto/awscost. A day with no file there was not written.」
func awsDay(ctx context.Context, of am.UsageAWSConfig, day time.Time) (dollars float64, written bool, err error) {
	at := awsCosts(of.Bucket, of.Region) + "/" + day.UTC().Format("2006/01/02") + ".json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return 0, false, errors.Wrapf(err, "the node could not ask %s", at)
	}
	signs, err := awsSigns(ctx)
	if err != nil {
		return 0, false, errors.Wrap(err, "failed to load AWS credentials for the bucket of costs")
	}
	as, err := signs.Retrieve(ctx)
	if err != nil {
		return 0, false, errors.Wrap(err, "the host has no AWS credentials for the bucket of costs")
	}
	nothing := sha256.Sum256(nil)
	req.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(nothing[:]))
	if err := v4.NewSigner().SignHTTP(ctx, as, req, hex.EncodeToString(nothing[:]), "s3", of.Region, time.Now()); err != nil {
		return 0, false, errors.Wrapf(err, "what the node asks %s was not signed", at)
	}
	answered, err := usageCloudCalls.Do(req)
	if err != nil {
		return 0, false, errors.Wrapf(err, "%s was not reached", req.URL.Host)
	}
	defer answered.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(answered.Body, 8<<20))
	if err != nil {
		return 0, false, errors.Wrapf(err, "the answer of %s broke off", at)
	}
	if answered.StatusCode == http.StatusNotFound {
		return 0, false, nil
	}
	if answered.StatusCode != http.StatusOK {
		return 0, false, errors.Newf("%s answered %d: %s", at, answered.StatusCode, strings.TrimSpace(string(raw)))
	}
	var file awscostv1.Day
	// 「[Fable 5.2] A field a newer lambda added is no break of the contract, so it is read past.」
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &file); err != nil {
		return 0, false, errors.Wrapf(err, "%s is not a Day of proto/awscost", at)
	}
	for _, hour := range file.GetHours() {
		for _, row := range hour.GetRows() {
			cost, err := strconv.ParseFloat(row.GetCostUsd(), 64)
			if err != nil {
				return 0, false, errors.Wrapf(err, "%s says %s of %s cost %q", at, row.GetUsageType(), row.GetService(), row.GetCostUsd())
			}
			dollars += cost
		}
	}
	return dollars, true, nil
}

// 「[Fable 5.2] awsWeek is what each day cost at AWS since the week now is in began, of the days the bucket has.」
func awsWeek(ctx context.Context, of am.UsageAWSConfig, now time.Time) (map[time.Time]float64, error) {
	if of.Bucket == "" || of.Region == "" {
		return nil, errors.New("am.toml's [usage.aws] names no bucket and region, so a day and a week at AWS are not counted")
	}
	days := map[time.Time]float64{}
	for day := Began(Week, now); !day.After(Began(Day, now)); day = day.AddDate(0, 0, 1) {
		dollars, written, err := awsDay(ctx, of, day)
		if err != nil {
			return nil, err
		}
		if written {
			days[day] = dollars
		}
	}
	return days, nil
}

// 「[Fable 5.2] awsStands is said as the node keeps it. AWS's docs say that once a budget is updated its calculatedSpend」
// "drops to zero until Amazon Web Services has new usage data"
// 「[Fable 5.2] so after a max was set there, a month's cost lower than the one that stood is AWS not having counted again:」
// 「[Fable 5.2] the one that stood is kept, with when it was counted, until AWS says one no lower or the month is over.」
func (s *Usage) awsStands(said Cloud, at, now time.Time) (Cloud, time.Time) {
	s.cloudsMu.Lock()
	defer s.cloudsMu.Unlock()
	stood := s.clouds["AWS"]
	if !s.awsSet || said.Cost >= stood.Cost || s.awsAt.Before(Began(Month, now)) || len(said.Projects) == 0 {
		s.awsSet = false
		return said, at
	}
	said.Cost, said.PerDay = stood.Cost, stood.PerDay
	said.Projects[0].Cost, said.Projects[0].PerDay = stood.Cost, stood.PerDay
	return said, s.awsAt
}

// 「[Fable 5.2] awsInto puts what AWS cost so far beside what ROOT said it may, on who is billed and on the account.」
// 「[Fable 5.2] at is when AWS last counted: a month it did not count yet has cost nothing so far.」
func (s *Usage) awsInto(ctx context.Context, said *Cloud, days map[time.Time]float64, at, now time.Time) error {
	if at.IsZero() || len(said.Projects) == 0 {
		return nil
	}
	account := said.Projects[0]
	if at.Before(Began(Month, now)) {
		account.Cost, account.PerDay = 0, 0
		said.Until = usageNextMonth(now).Format(time.RFC3339)
	}
	took := azureTook(days, now)
	// 「[Fable 5.2] A month is what the budget says: the bucket has the days of this week alone.」
	took.Month = account.Cost
	budget := account.Limit
	rate := func(project string) (*Rate, error) {
		rate, err := s.rateSaid(ctx, "AWS", project)
		if err != nil {
			return nil, err
		}
		// 「[Opus 5.6] A month's max is the budget's own limit, wherever it was set.」
		rate.Of.Month = budget
		rate.Took = took
		return &rate, nil
	}
	whole, err := rate("")
	if err != nil {
		return err
	}
	if account.Rate, err = rate(account.Name); err != nil {
		return err
	}
	account.Limit = account.Rate.Of.Month
	said.Cost, said.PerDay, said.Limit, said.Rate = account.Cost, account.PerDay, whole.Of.Month, whole
	// 「[Opus 5.6] A new list: the one said came with is what the node keeps between two readings.」
	said.Projects = []CloudProject{account}
	return nil
}

// "yes the aws limit, i want to be able to chaneg it at will"
// 「[Opus 5.6] awsRate sets a max of who is billed at AWS, or of the account the budget is in: a month's is the limit of the」
// 「[Opus 5.6] one budget there, so both have it; a day's and a week's AWS has no place for, and the node keeps them.」
func (s *Usage) awsRate(ctx context.Context, project, per string, amount float64) (string, error) {
	s.cloudsMu.Lock()
	said, of := s.clouds["AWS"], s.awsOf
	s.cloudsMu.Unlock()
	if len(said.Projects) == 0 {
		return "am.toml's [usage.aws] names no budget, or it was not read yet", nil
	}
	if account := said.Projects[0].Name; project != "" && project != account {
		return "the budget at AWS counts " + account + ", and not " + project, nil
	}
	if per == Month {
		if err := s.awsLimit(ctx, of, amount); err != nil {
			return "", err
		}
	}
	return "", s.sayRate(ctx, "AWS", project, per, amount)
}

// 「[Opus 5.6] awsLimit sets the limit of the budget at AWS. AWS takes a budget whole, so all it says of it goes back as it」
// 「[Opus 5.6] was, but the limit and what AWS alone writes.」
func (s *Usage) awsLimit(ctx context.Context, of am.UsageAWSConfig, amount float64) error {
	var said struct {
		Budget map[string]json.RawMessage `json:"Budget"`
	}
	if err := awsBudgetAsk(ctx, "DescribeBudget", map[string]any{"AccountId": of.Account, "BudgetName": of.Budget}, &said); err != nil {
		return errors.Wrapf(err, "the budget %s of %s was not read, so its limit was not set", of.Budget, of.Account)
	}
	var stood struct {
		Unit string `json:"Unit"`
	}
	if err := json.Unmarshal(said.Budget["BudgetLimit"], &stood); err != nil {
		return errors.Wrapf(err, "the limit of the budget %s was not readable, so it was not set", of.Budget)
	}
	if stood.Unit != "USD" {
		return errors.Newf("the budget %s is in %q, and a max is in dollars", of.Budget, stood.Unit)
	}
	limit, err := json.Marshal(map[string]string{"Amount": strconv.FormatFloat(amount, 'f', -1, 64), "Unit": stood.Unit})
	if err != nil {
		return errors.Wrap(err, "the limit for AWS did not encode")
	}
	for _, written := range []string{"CalculatedSpend", "HealthStatus", "LastUpdatedTime", "CreatedAt"} {
		delete(said.Budget, written)
	}
	said.Budget["BudgetLimit"] = limit
	var done struct{}
	if err := awsBudgetAsk(ctx, "UpdateBudget", map[string]any{"AccountId": of.Account, "NewBudget": said.Budget}, &done); err != nil {
		return errors.Wrapf(err, "AWS did not set the limit of the budget %s to $%v", of.Budget, amount)
	}
	s.cloudsMu.Lock()
	defer s.cloudsMu.Unlock()
	s.awsSet = true
	stands := s.clouds["AWS"]
	stands.Limit = amount
	stands.Projects = slices.Clone(stands.Projects)
	for i := range stands.Projects {
		stands.Projects[i].Limit = amount
	}
	s.clouds["AWS"] = stands
	return nil
}
