package usage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/ats"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] quotas is a Sentry that says each quota as it is here, and one that is not here is not read.」
type quotas struct {
	Sentry
	each map[string]SentryQuota
}

func (q quotas) Period(time.Time) (from, to time.Time) {
	return at("2026-12-11T00:00:00Z"), at("2027-01-11T00:00:00Z")
}

func (q quotas) All(_ context.Context, of string, _ time.Time) (SentryQuota, error) {
	quota, said := q.each[of]
	if !said {
		return quota, errors.Newf("Sentry was not asked of its %s", of)
	}
	return quota, nil
}

func amsterdam(t *testing.T, now string) widgetReads {
	t.Helper()
	zone, err := time.LoadLocation("Europe/Amsterdam")
	require.NoError(t, err)
	return widgetReads{now: at(now), zone: zone}
}

func assertRow(t *testing.T, want, said WidgetRow) {
	t.Helper()
	assert.InDelta(t, want.Share, said.Share, 0.001, want.Name+", what was used")
	assert.InDelta(t, want.Heading, said.Heading, 0.001, want.Name+", where it is heading")
	want.Share, want.Heading = said.Share, said.Heading
	assert.Equal(t, want, said)
}

// "in our case we already hit the spans limit or are very close to it"
func TestAQuotaAtSentrySaysWhenItRunsOutAndWhenItIsBack(t *testing.T) {
	r := amsterdam(t, "2026-12-28T12:00:00Z")
	for says, quota := range map[string]struct {
		SentryQuota
		row WidgetRow
	}{
		"it runs out": {SentryQuota{Took: 3_300_000, Of: 4_000_000, PerDay: 140_000},
			WidgetRow{Used: "3.3M", Of: "4M", Says: "runs out 2 Jan, back 11 Jan", Share: 0.825, Heading: 1}},
		"within a day it is a time": {SentryQuota{Took: 1490, Of: 1500, PerDay: 48},
			WidgetRow{Used: "1490", Of: "1500", Says: "runs out 18:00, back 11 Jan", Share: 0.9933, Heading: 1}},
		"it lasts": {SentryQuota{Took: 100, Of: 2000, PerDay: 10},
			WidgetRow{Used: "100", Of: "2000", Says: "235 by 11 Jan", Share: 0.05, Heading: 0.1175}},
		"nothing is taken": {SentryQuota{Took: 100, Of: 2000},
			WidgetRow{Used: "100", Of: "2000", Says: "until 11 Jan", Share: 0.05, Heading: 0.05}},
		"Sentry refuses, whatever it counted": {SentryQuota{Took: 3_999_999, Of: 4_000_000, Refused: true},
			WidgetRow{Used: "3.9M", Of: "4M", Says: "out, back 11 Jan", Share: 1, Heading: 1}},
		"past what it is held to, and Sentry takes them still": {SentryQuota{Took: 2962, Of: 2000, PerDay: 100},
			WidgetRow{Used: "2962", Of: "2000", Says: "4312 by 11 Jan", Share: 1, Heading: 1}},
		"past it, and nothing is taken": {SentryQuota{Took: 2962, Of: 2000},
			WidgetRow{Used: "2962", Of: "2000", Says: "until 11 Jan", Share: 1, Heading: 1}},
	} {
		t.Run(says, func(t *testing.T) {
			s := onANode(t, func(node *Node) { node.Sentry = quotas{each: map[string]SentryQuota{SentrySpans: quota.SentryQuota}} })
			quota.row.Name = "Sentry Spans"
			assertRow(t, quota.row, s.widgetSentry(t.Context(), "Sentry Spans", SentrySpans, r))
		})
	}
	s := onANode(t, func(node *Node) { node.Sentry = quotas{} })
	assert.Equal(t, WidgetRow{Name: "Sentry Errors", Why: "Sentry was not asked of its errors"},
		s.widgetSentry(t.Context(), "Sentry Errors", SentryErrors, r))
}

func TestACloudIsDrawnAgainstTheMaxThatWasPressedLast(t *testing.T) {
	r := amsterdam(t, "2026-12-28T12:00:00Z")
	month := "2027-01-01T00:00:00Z"
	for says, one := range map[string]struct {
		cloud Cloud
		row   WidgetRow
	}{
		"a credit pays it": {Cloud{Currency: "USD", Until: month, Rate: &Rate{Of: Each{Day: 2}, Last: Day}, Credit: &Credit{Of: 100, Left: 80, Paid: Each{Day: 1.5}}},
			WidgetRow{Used: "$0", Of: "$2", Says: "$1.50 today from credit, $80 left", Keys: &WidgetKeys{"+$1", "max $2 a day", "\u2212$1"}}},
		"a month": {Cloud{Currency: "USD", Until: month, PerDay: 1, Rate: &Rate{Of: Each{Month: 30}, Took: Each{Month: 24}, Last: Month}},
			WidgetRow{Used: "$24", Of: "$30", Says: "$27.50 by 1 Jan", Share: 0.8, Heading: 0.9167, Keys: &WidgetKeys{"+$1", "max $30 a month", "\u2212$1"}}},
		"a week": {Cloud{Currency: "USD", Until: month, Rate: &Rate{Of: Each{Week: 4, Month: 30}, Took: Each{Week: 1.25, Month: 24}, Last: Week}},
			WidgetRow{Used: "$1.25", Of: "$4", Says: "until Mon 01:00", Share: 0.3125, Heading: 0.3125, Keys: &WidgetKeys{"+$1", "max $4 a week", "\u2212$1"}}},
		"a day": {Cloud{Currency: "USD", Until: month, PerDay: 1, Rate: &Rate{Of: Each{Day: 2}, Took: Each{Day: 0.5}, Last: Day}},
			WidgetRow{Used: "$0.50", Of: "$2", Says: "$1 by 01:00", Share: 0.25, Heading: 0.5, Keys: &WidgetKeys{"+$1", "max $2 a day", "\u2212$1"}}},
		"no max": {Cloud{Currency: "EUR", Cost: 3.1, Until: month, Rate: &Rate{Took: Each{Month: 3.1}, Last: Month}},
			WidgetRow{Used: "€3.10", Says: "until 1 Jan", Keys: &WidgetKeys{More: "+$1", Says: "no max a month"}}},
		"one of an earlier reading says why": {Cloud{Currency: "USD", Cost: 3, Limit: 30, Until: month, Why: "AWS answered 403", unsure: true},
			WidgetRow{Used: "$3", Of: "$30", Says: "until 1 Jan", Share: 0.1, Heading: 0.1, Why: "AWS answered 403"}},
		"why something else was not read is the page's": {Cloud{Currency: "USD", Cost: 3, Limit: 30, Until: month, Why: "no price of a disk"},
			WidgetRow{Used: "$3", Of: "$30", Says: "until 1 Jan", Share: 0.1, Heading: 0.1}},
		"days not read are not of a month": {Cloud{Currency: "USD", Until: month, Why: "no such bucket", unsureDays: true, Rate: &Rate{Of: Each{Month: 30}, Took: Each{Month: 3}, Last: Month}},
			WidgetRow{Used: "$3", Of: "$30", Says: "until 1 Jan", Share: 0.1, Heading: 0.1, Keys: &WidgetKeys{"+$1", "max $30 a month", "\u2212$1"}}},
		"and are of a week": {Cloud{Currency: "USD", Until: month, Why: "no such bucket", unsureDays: true, Rate: &Rate{Of: Each{Week: 4}, Took: Each{Week: 1}, Last: Week}},
			WidgetRow{Used: "$1", Of: "$4", Says: "until Mon 01:00", Share: 0.25, Heading: 0.25, Why: "no such bucket", Keys: &WidgetKeys{"+$1", "max $4 a week", "\u2212$1"}}},
		"one never read says only why": {Cloud{Why: "AWS answered 403", unsure: true}, WidgetRow{Why: "AWS answered 403"}},
	} {
		t.Run(says, func(t *testing.T) {
			one.row.Name = "AWS"
			assertRow(t, one.row, r.widgetCloud("AWS", one.cloud))
		})
	}
}

func TestTheRowOfGitHubIsTheOrganizationFurthestAlongItsMax(t *testing.T) {
	r := amsterdam(t, "2026-12-28T12:00:00Z")
	most := func(n float64) *float64 { return &n }
	owner := func(name string, billed float64, max *float64) usageOwner {
		return usageOwner{Name: name, Billed: billed, Max: max, Until: "2027-01-01T00:00:00Z", ReadAt: "2026-12-28T11:00:00Z"}
	}
	said := usageGitHubSaid{Owners: []usageOwner{owner("none", 9, nil), owner("off", 0, most(0)), owner("pond", 1, most(10)), owner("garden", 4, most(10))}}
	assertRow(t, WidgetRow{Name: "GitHub", Used: "$4", Of: "$10", Says: "until 1 Jan", Share: 0.4, Heading: 0.4, Keys: &WidgetKeys{"+$1", "max $10 a month", "\u2212$1"}},
		r.widgetGitHub(said))
	assert.Equal(t, WidgetRow{Name: "GitHub", Why: "not the App"}, r.widgetGitHub(usageGitHubSaid{Why: "not the App"}))
	said.Owners = []usageOwner{{Name: "garden", Max: most(10), Why: "GitHub answered 500"}}
	assert.Equal(t, WidgetRow{Name: "GitHub", Why: "GitHub answered 500"}, r.widgetGitHub(said), "one never read has no amount")
}

func TestTheRowOfClaudeIsItsWeek(t *testing.T) {
	r := amsterdam(t, "2026-12-28T12:00:00Z")
	week := func(used, perDay float64, until string) []usageWindow {
		return []usageWindow{{Name: "Fable", Used: 1}, {Name: "All models", Used: used, PerDay: perDay, Until: until}}
	}
	ends := "2026-12-30T19:00:00Z"
	assertRow(t, WidgetRow{Name: "Claude", Used: "60%", Says: "86% by Wed 20:00", Share: 0.6, Heading: 0.86, PaidBefore: true}, r.widgetClaude(week(60, 11.35, ends), ""))
	assertRow(t, WidgetRow{Name: "Claude", Used: "60%", Says: "runs out Tue 21:00, back Wed 20:00", Share: 0.6, Heading: 1, PaidBefore: true},
		r.widgetClaude(week(60, 30, ends), ""))
	assertRow(t, WidgetRow{Name: "Claude", Used: "100%", Says: "out, back Wed 20:00", Share: 1, Heading: 1, PaidBefore: true}, r.widgetClaude(week(100, 0, ends), ""))
	assert.Equal(t, WidgetRow{Name: "Claude", PaidBefore: true, Why: "Claude Code said nothing since its week began again on Mon 28 Dec 12:00"},
		r.widgetClaude(week(60, 11, "2026-12-28T11:00:00Z"), ""), "what was used before says nothing of the week now")
	assert.Equal(t, WidgetRow{Name: "Claude", PaidBefore: true, Why: "Claude Code said nothing of its week in the last 48 hours"}, r.widgetClaude(nil, ""))
	assert.Equal(t, WidgetRow{Name: "Claude", PaidBefore: true, Why: "the store is closed"}, r.widgetClaude(nil, "the store is closed"))
}

func onTheWidget(t *testing.T, s *Usage, method, query, body string) (int, []WidgetRow, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.HandleWidget(w, httptest.NewRequest(method, WidgetPath+query, strings.NewReader(body)))
	var said struct {
		Rows []WidgetRow `json:"rows"`
	}
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
	}
	return w.Code, said.Rows, w.Body.String()
}

// 「[Opus 5.6] The rows whole, as the phone reads them, and Azure's max pressed on the phone.」
func TestTheWidgetReadsItsRowsAndAPressStepsAMax(t *testing.T) {
	answers := azureSaying("On")
	answers["default"], answers["lots"], answers["usageDetails"] = orchardPays, orchardCredit, orchardCharges
	answers["balanceSummary"] = `{"properties":{"balanceSummary":{"estimatedBalance":{"currency":"USD","value":161.5}}}}`
	answers["prices"] = `{"Items":[{"retailPrice":0.01,"tierMinimumUnits":0,"unitOfMeasure":"1 Hour","currencyCode":"USD"}]}`
	cloudsStandingIn(t, answers)
	store, _ := qntxtest.CreateTestStore(t)
	gh := newBilled("2026-12-17")
	s := onANode(t, func(node *Node) {
		node.GitHub = func() (Asker, bool) { return gh, true }
		node.Sentry = quotas{each: map[string]SentryQuota{SentrySpans: {Took: 3_300_000, Of: 4_000_000, PerDay: 100}}}
		node.StoreFor = func(*http.Request) (ats.AttestationStore, error) { return store, nil }
	})
	now := aThursday
	s.bills.clock = func() time.Time { now = now.Add(time.Second); return now }
	require.NoError(t, s.readUsage(t.Context(), gh, now))
	gh.took()
	s.readUsageClouds(t.Context(), orchard, now)

	code, rows, _ := onTheWidget(t, s, http.MethodGet, "?zone=Europe/Amsterdam", "")
	require.Equal(t, http.StatusOK, code)
	names := []string{}
	for _, row := range rows {
		names = append(names, row.Name)
	}
	require.Equal(t, []string{"Sentry Spans", "Sentry Errors", "Azure", "Claude", "GitHub"}, names, "as they were locked in; this node reads no AWS and no Google")
	assert.Equal(t, "Sentry was not asked of its errors", rows[1].Why)
	assert.Equal(t, "$0 today from credit, $161.50 left", rows[2].Says)

	press := func(row, by string) WidgetRow {
		code, rows, said := onTheWidget(t, s, http.MethodPost, "", `{"row":"`+row+`","by":`+by+`}`)
		require.Equal(t, http.StatusOK, code, said)
		for _, one := range rows {
			if one.Name == row {
				return one
			}
		}
		require.Fail(t, "the row that was pressed is not among them")
		return WidgetRow{}
	}
	require.NoError(t, s.sayRate(t.Context(), "Azure", "", Day, 1))
	assert.Equal(t, &WidgetKeys{"+$1", "max $2 a day", "\u2212$1"}, press("Azure", "1").Keys)
	press("Azure", "-1")
	off := press("Azure", "-1")
	assert.Equal(t, &WidgetKeys{More: "+$1", Says: "no max a day"}, off.Keys, "as on the page")
	assert.Empty(t, off.Of)
	assert.Equal(t, "$1", press("Azure", "1").Of)

	assert.Equal(t, "$21", press("GitHub", "1").Of)
	assert.Equal(t, []string{"change a 21 as system"}, gh.took())

	for _, body := range []string{``, `{"by":1}`, `{"row":"Azure"}`, `{"row":"Azure","by":2}`, `{"row":"Claude","by":1}`, `{"row":"AWS","by":1}`} {
		code, _, _ := onTheWidget(t, s, http.MethodPost, "", body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	code, _, said := onTheWidget(t, s, http.MethodGet, "?zone=Atlantis", "")
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, said, "Atlantis")
	code, _, _ = onTheWidget(t, s, http.MethodDelete, "", "")
	assert.Equal(t, http.StatusMethodNotAllowed, code)
}

func TestTheLastDollarOfAnOrganizationStays(t *testing.T) {
	gh := newBilled("2026-12-17")
	gh.budgets[1].BudgetAmount = 1
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(t.Context(), gh, aThursday))
	gh.took()
	refused, err := s.widgetMonth(t.Context(), -1)
	require.NoError(t, err)
	assert.Contains(t, refused, "at its last dollar")
	assert.Empty(t, gh.took())
	said, err := s.usageGitHubNow(t.Context(), aThursday)
	require.NoError(t, err)
	assert.Empty(t, widgetReads{now: aThursday, zone: time.UTC}.widgetGitHub(said).Keys.Less)
}

func TestAPressStepsWhatStandsAtGitHubAndNotWhatWasRead(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(t.Context(), gh, aThursday))
	gh.budgets[1].BudgetAmount = 21
	refused, err := s.widgetMonth(t.Context(), 1)
	require.NoError(t, err)
	assert.Empty(t, refused)
	assert.EqualValues(t, 22, gh.budgets[1].BudgetAmount)

	gh.budgets[1].BudgetAmount = usageMonthMaxMost
	refused, err = s.widgetMonth(t.Context(), 1)
	require.NoError(t, err)
	assert.Contains(t, refused, "at the most")
	assert.EqualValues(t, usageMonthMaxMost, gh.budgets[1].BudgetAmount)
}

func TestACountIsCutAndNotRounded(t *testing.T) {
	for n, says := range map[int]string{0: "0", 1613: "1613", 9999: "9999", 10_000: "10k", 45_678: "45.6k", 999_999: "999.9k", 4_999_999: "4.9M", 5_000_000: "5M"} {
		assert.Equal(t, says, widgetCount(n))
	}
}

func (q quotas) Capped() []string { return nil }
func (q quotas) RaisedBy() int    { return 10 }

// 「[Opus 5.6] The element is answered each quota as the widget reads it, its spans too, and one not read says why alone. What」
// 「[Opus 5.6] it reads today, took, of, until and why, is of its errors, as before.」
func TestTheElementIsAnsweredTheQuotasTheWidgetReads(t *testing.T) {
	answered := func(each map[string]SentryQuota) map[string]any {
		s := onANode(t, func(node *Node) { node.Sentry = quotas{each: each} })
		w := httptest.NewRecorder()
		s.HandleSentry(w, httptest.NewRequest(http.MethodGet, SentryPath, nil))
		require.Equal(t, http.StatusOK, w.Code)
		said := map[string]any{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
		return said
	}
	whole := "2027-01-11T00:00:00Z"
	failures := SentryQuota{Took: 2962, Of: 2000, PerDay: 1269}

	said := answered(map[string]SentryQuota{SentryErrors: failures, SentrySpans: {Took: 5_000_294, Of: 5_000_000, PerDay: 132_526, Refused: true}})
	assert.Equal(t, []any{
		map[string]any{"name": "errors", "took": 2962.0, "of": 2000.0, "per_day": 1269.0, "refused": false, "until": whole},
		map[string]any{"name": "spans", "took": 5_000_294.0, "of": 5_000_000.0, "per_day": 132_526.0, "refused": true, "until": whole},
	}, said["quotas"])
	assert.Equal(t, []any{2962.0, 2000.0, whole, ""}, []any{said["took"], said["of"], said["until"], said["why"]})

	said = answered(map[string]SentryQuota{SentryErrors: failures})
	assert.Equal(t, "Sentry was not asked of its spans", said["quotas"].([]any)[1].(map[string]any)["why"])
	assert.Empty(t, said["why"], "the errors were read")
}
