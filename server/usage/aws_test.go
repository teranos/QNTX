package usage

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	am "github.com/teranos/QNTX/internal/config"
)

var beds = am.UsageConfig{AWS: am.UsageAWSConfig{Account: "123456789012", Budget: "monthly", Bucket: "costs", Region: "eu-central-1"}}

// 「[Opus 5.6] awsCounted is the budget as AWS last counted it at counted.」
func awsCounted(counted, cost string) string {
	return fmt.Sprintf(`{"Budget":{"TimeUnit":"MONTHLY","LastUpdatedTime":%d,"BudgetLimit":{"Amount":"50.0","Unit":"USD"},"CalculatedSpend":{"ActualSpend":{"Amount":"%s","Unit":"USD"}}}}`, at(counted).Unix(), cost)
}

// 「[Fable 5.2] awsDayFile is a day as the lambda writes it: each cost its own hour of one row.」
func awsDayFile(costs ...string) string {
	hours := make([]string, len(costs))
	for i, cost := range costs {
		hours[i] = fmt.Sprintf(`{"period_start":"2026-12-01T%02d:00:00Z","period_end":"2026-12-01T%02d:00:00Z","granularity":"HOURLY","estimated":true,
			"rows":[{"service":"Amazon Simple Storage Service","usage_type":"EUC1-Requests-Tier1","cost_usd":"%s","quantity":"1","unit":"Requests"}]}`, i, i+1, cost)
	}
	return `{"hours":[` + strings.Join(hours, ",") + `]}`
}

// 「[Fable 5.2] bucketStandingIn answers for the bucket of costs: a day by its key, and 404 for a day not written.」
func bucketStandingIn(t *testing.T, days map[string]string) *[]*http.Request {
	t.Helper()
	asked := &[]*http.Request{}
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r)
		day, written := days[r.URL.Path]
		if !written {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `<Error><Code>NoSuchKey</Code></Error>`)
			return
		}
		if day == "refused" {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<Error><Code>AccessDenied</Code></Error>`)
			return
		}
		fmt.Fprint(w, day)
	}))
	costs := awsCosts
	awsCosts = func(bucket, region string) string { return served.URL }
	t.Cleanup(func() {
		served.Close()
		awsCosts = costs
	})
	return asked
}

// "so we keep hourly reading right"
// 「[Fable 5.2] The 2nd of December 2026 is a Wednesday, so its week began on Monday the 30th of November.」
func TestADayAndAWeekAtAWSAreWhatTheBucketSays(t *testing.T) {
	cloudsStandingIn(t, map[string]string{"": awsCounted("2026-12-02T09:00:00Z", "3.5")})
	asked := bucketStandingIn(t, map[string]string{
		"/2026/11/29.json": awsDayFile("70"),
		"/2026/11/30.json": awsDayFile("1", "1"),
		"/2026/12/02.json": awsDayFile("0.5", "0.25", "0.75"),
	})
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), beds, now)
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.Equal(t, Each{Day: 1.5, Week: 3.5, Month: 3.5}, said.Rate.Took, "the 1st has no file, and the 29th is of the week before")
	assert.Equal(t, said.Rate.Took, said.Projects[0].Rate.Took)
	assert.Empty(t, said.Why)
	require.Len(t, *asked, 3, "Monday, Tuesday and Wednesday")
	assert.Equal(t, "/2026/11/30.json", (*asked)[0].URL.Path)
	assert.Contains(t, (*asked)[0].Header.Get("Authorization"), "/eu-central-1/s3/aws4_request")
	assert.Equal(t, Each{Week: 3.5, Month: 3.5}, s.cloudsNow(t.Context(), at("2026-12-03T00:01:00Z"))["AWS"].Rate.Took, "a new day has cost nothing until its file says so")
}

func TestABucketThatDidNotSayItsDaysLeavesTheMonthWithWhy(t *testing.T) {
	cloudsStandingIn(t, map[string]string{"": awsCounted("2026-12-02T09:00:00Z", "3.5")})
	days := map[string]string{"/2026/12/02.json": awsDayFile("1.5")}
	bucketStandingIn(t, days)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), beds, now)
	days["/2026/12/01.json"] = "refused"
	s.readUsageClouds(t.Context(), beds, now)
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.Contains(t, said.Why, "answered 403")
	assert.Contains(t, said.Why, "AccessDenied")
	assert.Equal(t, Each{Day: 1.5, Week: 1.5, Month: 3.5}, said.Rate.Took, "the days read before stand")

	days["/2026/12/01.json"] = `{"hours":[{"rows":[{"cost_usd":"a lot"}]}]}`
	s.readUsageClouds(t.Context(), beds, now)
	assert.Contains(t, s.cloudsNow(t.Context(), now)["AWS"].Why, `cost "a lot"`)

	days["/2026/12/01.json"] = `[{"period_start":"2026-12-01T00:00:00Z"}]`
	s.readUsageClouds(t.Context(), beds, now)
	assert.Contains(t, s.cloudsNow(t.Context(), now)["AWS"].Why, "is not a Day of proto/awscost")
}

func TestAMonthAWSDidNotCountYetTakesNothingOfTheOneBefore(t *testing.T) {
	answers := map[string]string{"": awsCounted("2026-11-30T20:00:00Z", "74")}
	cloudsStandingIn(t, answers)
	bucketStandingIn(t, nil)
	s := onANode(t, nil)
	now := at("2026-12-01T03:00:00Z")
	s.readUsageClouds(t.Context(), beds, now)
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.Equal(t, Each{}, said.Rate.Took)
	assert.Zero(t, said.Cost)
}

// "yes the aws limit, i want to be able to chaneg it at will"
func TestAMonthsMaxPressedAtAWSIsTheLimitOfTheBudgetThere(t *testing.T) {
	cloudsStandingIn(t, nil)
	var limit, updated string
	refuses := false
	limit = `{"Amount":"50.0","Unit":"USD"}`
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Target") == "AWSBudgetServiceGateway.DescribeBudget" {
			fmt.Fprintf(w, `{"Budget":{"BudgetName":"monthly","BudgetType":"COST","TimeUnit":"MONTHLY","CostTypes":{"IncludeTax":true},"TimePeriod":{"End":3.7064736E9,"Start":1.782864E9},
				"CreatedAt":1.7E9,"LastUpdatedTime":%d,"HealthStatus":{"Status":"HEALTHY"},"BudgetLimit":%s,"CalculatedSpend":{"ActualSpend":{"Amount":"3","Unit":"USD"}}}}`, at("2026-12-02T09:00:00Z").Unix(), limit)
			return
		}
		assert.Equal(t, "AWSBudgetServiceGateway.UpdateBudget", r.Header.Get("X-Amz-Target"))
		if refuses {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"__type":"AccessDeniedException"}`)
			return
		}
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		updated = string(body)
		var asked struct {
			NewBudget struct{ BudgetLimit json.RawMessage }
		}
		assert.NoError(t, json.Unmarshal(body, &asked))
		limit = string(asked.NewBudget.BudgetLimit)
		fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(served.Close)
	awsBudgets = served.URL
	bucketStandingIn(t, nil)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	assert.Equal(t, http.StatusBadRequest, pressRate(s, `{"cloud":"AWS","project":"","per":"month","amount":60}`).Code, "AWS was not asked yet")
	s.readUsageClouds(t.Context(), beds, now)

	require.Equal(t, http.StatusOK, pressRate(s, `{"cloud":"AWS","project":"123456789012","per":"month","amount":61.5}`).Code)
	assert.JSONEq(t, `{"AccountId":"123456789012","NewBudget":{"BudgetName":"monthly","BudgetType":"COST","TimeUnit":"MONTHLY","CostTypes":{"IncludeTax":true},
		"TimePeriod":{"End":3.7064736E9,"Start":1.782864E9},"BudgetLimit":{"Amount":"61.5","Unit":"USD"}}}`, updated)
	stands := func() {
		t.Helper()
		said := s.cloudsNow(t.Context(), now)["AWS"]
		assert.Equal(t, []float64{61.5, 61.5, 61.5, 61.5}, []float64{said.Limit, said.Rate.Of.Month, said.Projects[0].Limit, said.Projects[0].Rate.Of.Month})
	}
	stands()
	s.readUsageClouds(t.Context(), beds, now)
	stands()

	refuses = true
	refused := pressRate(s, `{"cloud":"AWS","project":"","per":"month","amount":70}`)
	assert.Equal(t, http.StatusInternalServerError, refused.Code)
	assert.Contains(t, refused.Body.String(), "AccessDeniedException")
	stands()

	updated = ""
	require.Equal(t, http.StatusOK, pressRate(s, `{"cloud":"AWS","project":"123456789012","per":"week","amount":7}`).Code)
	assert.Empty(t, updated, "a week is not the budget's")
	assert.InDelta(t, 7, s.cloudsNow(t.Context(), now)["AWS"].Projects[0].Rate.Of.Week, 0.001)
	assert.Equal(t, http.StatusBadRequest, pressRate(s, `{"cloud":"AWS","project":"shed","per":"day","amount":1}`).Code)
}

// "drops to zero until Amazon Web Services has new usage data"
func TestAMonthsCostThatDroppedAfterAMaxWasSetIsNotTaken(t *testing.T) {
	answers := map[string]string{"": awsCounted("2026-12-02T09:00:00Z", "3")}
	cloudsStandingIn(t, answers)
	bucketStandingIn(t, nil)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	cost := func() float64 {
		s.readUsageClouds(t.Context(), beds, now)
		said := s.cloudsNow(t.Context(), now)["AWS"]
		assert.Equal(t, said.Cost, said.Projects[0].Cost)
		return said.Cost
	}
	assert.InDelta(t, 3, cost(), 0.001)
	answers[""] = awsCounted("2026-12-02T10:00:00Z", "2.5")
	assert.InDelta(t, 2.5, cost(), 0.001, "no max was set, so a lower cost is AWS's own")

	s.cloudsMu.Lock()
	s.awsSet = true
	s.cloudsMu.Unlock()
	answers[""] = awsCounted("2026-12-02T11:00:00Z", "0")
	assert.InDelta(t, 2.5, cost(), 0.001, "the cost that stood is kept")
	answers[""] = awsCounted("2026-12-02T11:30:00Z", "2.75")
	assert.InDelta(t, 2.75, cost(), 0.001)
	answers[""] = awsCounted("2026-12-02T11:45:00Z", "0")
	assert.Zero(t, cost(), "AWS counted since the max was set, so this is its own again")
}

func TestABudgetThatDoesNotSayWhenItWasCountedIsNotRead(t *testing.T) {
	cloudsStandingIn(t, map[string]string{"": `{"Budget":{"TimeUnit":"MONTHLY"}}`})
	bucketStandingIn(t, nil)
	s := onANode(t, nil)
	s.readUsageClouds(t.Context(), beds, at("2026-12-02T12:00:00Z"))
	assert.Contains(t, s.cloudsNow(t.Context(), at("2026-12-02T12:00:00Z"))["AWS"].Why, "does not say when")
}
