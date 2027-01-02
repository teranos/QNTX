package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appcfg "github.com/teranos/QNTX/internal/config"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

var keptBy = errors.From("qntx")

func madeHere(title string, code errors.Code) errors.Error {
	return keptBy.Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: title, Code: code})
}

// "The right thing is making the error immediately obvious to solve and not require deep investigation and for the error's to not lie"
// 「[Opus 5.5] An error said again is counted on its row; one that says anything else is a row of its own,」
// 「[Opus 5.5] from the same line or under the same code.」
func TestAnErrorIsARowByAllItSays(t *testing.T) {
	ledger := newErrorLedger(time.Now)
	failed := errors.Code{Domain: "qntx", Reason: "failed"}
	ledger.count(madeHere("GetABranch: GitHub GET /repos/o/r/branches/b answered 404: Branch not found", failed), "server.refusalEnvelope:120")
	ledger.count(madeHere("GetABranch: GitHub GET /repos/o/r/branches/b answered 404: Branch not found", failed), "server.refusalEnvelope:120")
	ledger.count(madeHere("CreateAReference: GitHub POST /repos/o/r/git/refs answered 403: Resource not accessible by integration", failed), "server.refusalEnvelope:120")
	seen, missed := ledger.take()
	assert.Zero(t, missed)
	require.Len(t, seen, 2)
	byTitle := map[string]int{}
	for _, one := range seen {
		byTitle[one.made.Title()] = one.count
	}
	assert.Equal(t, 2, byTitle["GetABranch: GitHub GET /repos/o/r/branches/b answered 404: Branch not found"])
	assert.Equal(t, 1, byTitle["CreateAReference: GitHub POST /repos/o/r/git/refs answered 403: Resource not accessible by integration"])
}

func TestPastWhatAWriteHoldsIsMissedAndSaid(t *testing.T) {
	ledger := newErrorLedger(time.Now)
	// 「[Opus 5.5] Each sender holds its share, so it takes errorsHeld / errorsHeldBySender of them to fill a write.」
	for i := range errorsHeld + 3 {
		sender := errors.From("sender" + time.Duration(i/errorsHeldBySender).String())
		ledger.count(sender.Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: "x"}), "line:"+time.Duration(i).String())
	}
	seen, missed := ledger.take()
	assert.Len(t, seen, errorsHeld)
	assert.Equal(t, 3, missed)
}

// 「[Opus 5.5] keptSentryConfig is the am.toml of a node kept in tests, its own each time: its errors in qntx-go,」
// 「[Opus 5.5] the island's in qntx-island and the page's in qntx-app, each DSN ending in the project's slug.」
func keptSentryConfig() appcfg.SentryConfig {
	return appcfg.SentryConfig{
		DSN: "https://k@o0.ingest.sentry.io/qntx-go", Project: "qntx-go",
		Projects: map[string]string{"island": "https://k@o0.ingest.sentry.io/qntx-island", "page": "https://k@o0.ingest.sentry.io/qntx-app"},
	}
}

// 「[Opus 5.6] keptSentryPlan is a pricing page on which the plan holds 2,000 errors: what the tests here count against is」
// 「[Opus 5.6] what the page says, and nothing in the node says 2000.」
func keptSentryPlan(context.Context) (string, error) {
	return "| Telemetry | Developer |\n|---|---|\n| Errors | 2,000 |\n| Spans | 5M |\n", nil
}

func keptServer(t *testing.T, now func() time.Time) *QNTXServer {
	return &QNTXServer{nodeDB: qntxtest.CreateTestDB(t), errorsSeen: newErrorLedger(now), logger: zap.NewNop().Sugar(),
		sentryConfig: keptSentryConfig(), sentryPlan: sentryPlanRead{page: keptSentryPlan}}
}

// 「[Opus 5.5] A row adds up across writes, and keeps the latest Error of it.」
func TestARowAddsUpAndKeepsTheLatestError(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()

	s.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")
	s.writeErrorsOnce(ctx)
	at = at.Add(time.Hour)
	s.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")
	third := madeHere("no session", errors.Code{})
	s.errorsSeen.count(third, "auth.reject:892")
	s.writeErrorsOnce(ctx)

	var count int
	var first, last, said string
	require.NoError(t, s.nodeDB.QueryRow(`SELECT count, first_seen, last_seen, error FROM errors_kept`).Scan(&count, &first, &last, &said))
	assert.Equal(t, 3, count)
	assert.Equal(t, "2026-12-04T09:00:00.000000000Z", first)
	assert.Equal(t, "2026-12-04T10:00:00.000000000Z", last)
	var latest errors.Error
	require.NoError(t, json.Unmarshal([]byte(said), &latest))
	assert.Equal(t, third.ID(), latest.ID())
}

// "this table should be able to empty"
func TestOneErrorIsDeletedAndTheTableEmpties(t *testing.T) {
	s := keptServer(t, time.Now)
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.errorsSeen.count(madeHere("b", errors.Code{}), "b.go:1")
	s.writeErrorsOnce(context.Background())

	listed := httptest.NewRecorder()
	s.HandleErrors(listed, httptest.NewRequest(http.MethodGet, errorsPath, nil))
	require.Equal(t, http.StatusOK, listed.Code)
	var read struct {
		Errors []errorKept `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	require.Len(t, read.Errors, 2)

	one := httptest.NewRecorder()
	s.HandleErrors(one, httptest.NewRequest(http.MethodDelete, errorsPath+"/"+read.Errors[0].Key, nil))
	assert.Equal(t, http.StatusOK, one.Code)
	assert.Equal(t, 1, keptRows(t, s))

	again := httptest.NewRecorder()
	s.HandleErrors(again, httptest.NewRequest(http.MethodDelete, errorsPath+"/"+read.Errors[0].Key, nil))
	assert.Equal(t, http.StatusNotFound, again.Code)

	all := httptest.NewRecorder()
	s.HandleErrors(all, httptest.NewRequest(http.MethodDelete, errorsPath, nil))
	assert.Equal(t, http.StatusOK, all.Code)
	assert.Zero(t, keptRows(t, s))
}

// 「[Opus 5.5] A deleted row is not put back by what was seen before the delete.」
func TestADeletedErrorIsNotWrittenBack(t *testing.T) {
	s := keptServer(t, time.Now)
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(context.Background())
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")

	all := httptest.NewRecorder()
	s.HandleErrors(all, httptest.NewRequest(http.MethodDelete, errorsPath, nil))
	require.Equal(t, http.StatusOK, all.Code)
	s.writeErrorsOnce(context.Background())
	assert.Zero(t, keptRows(t, s))
}

// "dleeting is about i want errors to go"
func TestAnErrorGoesSevenDaysAfterItWasLastSeen(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()

	s.errorsSeen.count(madeHere("old", errors.Code{}), "old.go:1")
	s.writeErrorsOnce(ctx)
	at = at.Add(errorsKeptFor - time.Minute)
	s.errorsSeen.count(madeHere("new", errors.Code{}), "new.go:1")
	s.writeErrorsOnce(ctx)
	assert.Equal(t, 2, keptRows(t, s))

	at = at.Add(2 * time.Minute)
	s.writeErrorsOnce(ctx)
	assert.Equal(t, 1, keptRows(t, s), "the one last seen over seven days ago is gone")
}

// 「[Opus 5.5] A write that fails gives back what it took, and the next one writes it.」
func TestAFailedWriteIsWrittenNextTime(t *testing.T) {
	s := keptServer(t, time.Now)
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.writeErrorsOnce(ctx)
	assert.Zero(t, keptRows(t, s))

	s.writeErrorsOnce(context.Background())
	assert.Equal(t, 1, keptRows(t, s))
}

func keptRows(t *testing.T, s *QNTXServer) int {
	var n int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_kept`).Scan(&n))
	return n
}

// 「[Opus 5.5] Words that move between fields are a different error, not the same one.」
func TestWordsMovedBetweenFieldsAreADifferentError(t *testing.T) {
	one := keptBy.Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: "a\x00b", Why: "c"})
	two := keptBy.Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: "a", Why: "b\x00c"})
	assert.NotEqual(t, sameError(one, "x.go:1"), sameError(two, "x.go:1"))
}

// "With rows of most frequently firing errors"
// 「[Opus 5.5] An error is counted on each UTC day it fired, a write across midnight split truly; the read says」
// 「[Opus 5.5] today's count beside the count since first seen, and a day goes with its error.」
func TestAnErrorIsCountedOnEachDayItFires(t *testing.T) {
	at := time.Date(2026, 12, 12, 23, 59, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()

	for range 3 {
		s.errorsSeen.count(madeHere("laye answered 429", errors.Code{}), "refusalEnvelope:120")
	}
	at = at.Add(2 * time.Minute)
	s.errorsSeen.count(madeHere("laye answered 429", errors.Code{}), "refusalEnvelope:120")
	s.errorsSeen.count(madeHere("once", errors.Code{}), "once.go:1")
	s.writeErrorsOnce(ctx)

	days := map[string]int{}
	rows, err := s.nodeDB.Query(`SELECT day, SUM(count) FROM errors_kept_days GROUP BY day`)
	require.NoError(t, err)
	for rows.Next() {
		var day string
		var n int
		require.NoError(t, rows.Scan(&day, &n))
		days[day] = n
	}
	require.NoError(t, rows.Err())
	rows.Close()
	assert.Equal(t, map[string]int{"2026-12-12": 3, "2026-12-13": 2}, days)

	listed := httptest.NewRecorder()
	s.HandleErrors(listed, httptest.NewRequest(http.MethodGet, errorsPath, nil))
	require.Equal(t, http.StatusOK, listed.Code)
	var read struct {
		Day    string      `json:"day"`
		Errors []errorKept `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	assert.Equal(t, "2026-12-13", read.Day)
	byCount := map[int]int{}
	for _, row := range read.Errors {
		byCount[row.Count] = row.Today
	}
	assert.Equal(t, map[int]int{4: 1, 1: 1}, byCount, "4 since first seen, 1 of them today; the other once, today")

	one := httptest.NewRecorder()
	s.HandleErrors(one, httptest.NewRequest(http.MethodDelete, errorsPath, nil))
	require.Equal(t, http.StatusOK, one.Code)
	var left int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_kept_days`).Scan(&left))
	assert.Zero(t, left)
}

// 「[Opus 5.5] A day older than errorsKeptFor goes, though its error is still kept.」
func TestADayOfAnErrorGoesAfterSevenDays(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(ctx)
	at = at.Add(errorsKeptFor + 24*time.Hour)
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(ctx)

	var days []string
	rows, err := s.nodeDB.Query(`SELECT day FROM errors_kept_days ORDER BY day`)
	require.NoError(t, err)
	for rows.Next() {
		var day string
		require.NoError(t, rows.Scan(&day))
		days = append(days, day)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	assert.Equal(t, []string{"2026-12-12"}, days)
}

// "The Error has one definition for every language"
// 「[Opus 5.5] An Error in the shape of error.proto says its source in its chain, not as a field of its」
// 「[Opus 5.5] own: the list names its project by the Error's source as the Error says it, in either shape.」
func TestARowIsListedUnderItsSourcesProjectInEitherShape(t *testing.T) {
	s := keptServer(t, time.Now)
	var defined errors.Error
	require.NoError(t, json.Unmarshal([]byte(`{"id":"island-1","severity":"SEVERITY_ERROR","at":"2026-12-20T14:54:08Z","title":"a press was not done","surface":"here","chain":[{"source":"island","location":"a.ts:1","message":"502"}]}`), &defined))
	require.Equal(t, "island", defined.Source())
	var before errors.Error
	require.NoError(t, json.Unmarshal([]byte(`{"id":"page-1","severity":"error","context":{"surface":"here"},"title":"a page was not drawn","why":"502","at":"2026-12-20T14:54:08Z","source":"page"}`), &before))
	s.errorsSeen.count(defined, "a.ts:1")
	s.errorsSeen.count(before, "b.ts:1")
	s.writeErrorsOnce(context.Background())

	listed := httptest.NewRecorder()
	s.HandleErrors(listed, httptest.NewRequest(http.MethodGet, errorsPath, nil))
	require.Equal(t, http.StatusOK, listed.Code)
	var read struct {
		Errors []errorKept `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	projects := map[string]string{}
	for _, row := range read.Errors {
		var id struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(row.Error, &id))
		projects[id.ID] = row.Project
	}
	assert.Equal(t, map[string]string{"island-1": "island", "page-1": "page"}, projects)
}

// 「[Opus 5.6] found is what GET /api/errors/{id} answers.」
func found(t *testing.T, s *QNTXServer, id string) (int, errorShown) {
	t.Helper()
	w := httptest.NewRecorder()
	s.HandleErrors(w, httptest.NewRequest(http.MethodGet, errorsPath+"/"+id, nil))
	var shown errorShown
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &shown))
	}
	return w.Code, shown
}

// "so it could be an id we later look up in QNTX Errors and sentry."
// 「[Opus 5.6] An error said again has another id: the first a person was shown finds it still, written or not.」
func TestAnErrorIsFoundByEveryIDItWasShownUnder(t *testing.T) {
	at := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	first, second := madeHere("no session", errors.Code{}), madeHere("no session", errors.Code{})
	require.NotEqual(t, first.ID(), second.ID())

	s.errorsSeen.count(first, "auth.reject:892")
	status, shown := found(t, s, first.ID())
	require.Equal(t, http.StatusOK, status, "what was seen since the last write is not found")
	assert.Equal(t, first.ID(), shown.ID)
	s.writeErrorsOnce(t.Context())
	at = at.Add(time.Hour)
	s.errorsSeen.count(second, "auth.reject:892")
	s.writeErrorsOnce(t.Context())

	for id, when := range map[string]string{first.ID(): "2027-01-01T09:00:00.000000000Z", second.ID(): "2027-01-01T10:00:00.000000000Z"} {
		status, shown := found(t, s, id)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, when, shown.At)
		assert.Equal(t, 2, shown.Count)
		assert.Contains(t, string(shown.Error), "no session")
	}
	status, _ = found(t, s, "nobody-was-shown-this")
	assert.Equal(t, http.StatusNotFound, status)

	gone := httptest.NewRecorder()
	s.HandleErrors(gone, httptest.NewRequest(http.MethodDelete, errorsPath, nil))
	require.Equal(t, http.StatusOK, gone.Code)
	status, _ = found(t, s, first.ID())
	assert.Equal(t, http.StatusNotFound, status, "an id outlived its error")
}

func TestPastTheIDsAWriteHoldsTheErrorIsCountedStill(t *testing.T) {
	ledger := newErrorLedger(time.Now)
	for range errorIDsHeld + 3 {
		ledger.count(madeHere("no session", errors.Code{}), "auth.reject:892")
	}
	seen, _ := ledger.take()
	require.Len(t, seen, 1)
	for _, one := range seen {
		assert.Equal(t, errorIDsHeld+3, one.count)
		assert.Len(t, one.ids, errorIDsHeld)
		assert.Equal(t, 3, one.idsMissed)
	}
}
