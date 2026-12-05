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
	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

var keptBy = errors.From("qntx")

func madeHere(title string, code errors.Code) errors.Error {
	return keptBy.Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: title, Code: code})
}

// 「[Opus 5.5] Two Errors are one error when the same line said no, whatever their words.」
func TestTheSameLineIsTheSameError(t *testing.T) {
	ledger := newErrorLedger(time.Now)
	ledger.count(madeHere("no session for 10.0.0.1", errors.Code{}), "auth.reject:892")
	ledger.count(madeHere("no session for 10.0.0.2", errors.Code{}), "auth.reject:892")
	ledger.count(madeHere("no session for 10.0.0.1", errors.Code{}), "auth.reject:900")
	seen, missed := ledger.take()
	assert.Zero(t, missed)
	require.Len(t, seen, 2)
	counts := []int{}
	for _, one := range seen {
		counts = append(counts, one.count)
	}
	assert.ElementsMatch(t, []int{2, 1}, counts)
}

// 「[Opus 5.5] An Error with a code is the same error wherever it was said.」
func TestTheSameCodeIsTheSameError(t *testing.T) {
	code := errors.Code{Domain: "qntx", Reason: "NOT_YOURS"}
	assert.Equal(t,
		sameError(madeHere("a", code), "one.go:1"),
		sameError(madeHere("b", code), "two.go:2"))
}

func TestPastWhatAWriteHoldsIsMissedAndSaid(t *testing.T) {
	ledger := newErrorLedger(time.Now)
	for i := range errorsHeld + 3 {
		ledger.count(madeHere("x", errors.Code{}), "line:"+time.Duration(i).String())
	}
	seen, missed := ledger.take()
	assert.Len(t, seen, errorsHeld)
	assert.Equal(t, 3, missed)
}

func keptServer(t *testing.T, now func() time.Time) *QNTXServer {
	return &QNTXServer{nodeDB: qntxtest.CreateTestDB(t), errorsSeen: newErrorLedger(now), logger: zap.NewNop().Sugar()}
}

// 「[Opus 5.5] A row adds up across writes, and keeps the latest Error of it.」
func TestARowAddsUpAndKeepsTheLatestError(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()

	s.errorsSeen.count(madeHere("first", errors.Code{}), "auth.reject:892")
	s.writeErrorsOnce(ctx)
	at = at.Add(time.Hour)
	s.errorsSeen.count(madeHere("second", errors.Code{}), "auth.reject:892")
	s.errorsSeen.count(madeHere("third", errors.Code{}), "auth.reject:892")
	s.writeErrorsOnce(ctx)

	var count int
	var first, last, said string
	require.NoError(t, s.nodeDB.QueryRow(`SELECT count, first_seen, last_seen, error FROM errors_kept`).Scan(&count, &first, &last, &said))
	assert.Equal(t, 3, count)
	assert.Equal(t, "2026-12-04T09:00:00.000000000Z", first)
	assert.Equal(t, "2026-12-04T10:00:00.000000000Z", last)
	var latest errors.Error
	require.NoError(t, json.Unmarshal([]byte(said), &latest))
	assert.Equal(t, "third", latest.Title())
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

// "when opened i want to see the event timeline (as a wide sparkline)"
func TestAnErrorIsCountedByTheHourAndTheHoursGoWithIt(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 10, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()

	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(ctx)
	at = at.Add(2 * time.Hour)
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(ctx)

	listed := httptest.NewRecorder()
	s.HandleErrors(listed, httptest.NewRequest(http.MethodGet, errorsPath, nil))
	var read struct {
		Errors []errorKept `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	require.Len(t, read.Errors, 1)
	assert.Equal(t, map[string]int{"2026-12-04T09": 2, "2026-12-04T11": 1}, read.Errors[0].Hours)

	gone := httptest.NewRecorder()
	s.HandleErrors(gone, httptest.NewRequest(http.MethodDelete, errorsPath+"/"+read.Errors[0].Key, nil))
	require.Equal(t, http.StatusOK, gone.Code)
	var hours int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_kept_hours`).Scan(&hours))
	assert.Zero(t, hours, "an error's hours go with it")
}

// "when opened i want to see the event timeline (as a wide sparkline)"
func TestAnErrorIsCountedByTheHour(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 10, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()

	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(ctx)
	at = at.Add(time.Hour)
	s.errorsSeen.count(madeHere("a", errors.Code{}), "a.go:1")
	s.writeErrorsOnce(ctx)

	listed := httptest.NewRecorder()
	s.HandleErrors(listed, httptest.NewRequest(http.MethodGet, errorsPath, nil))
	var read struct {
		Errors []errorKept `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	require.Len(t, read.Errors, 1)
	assert.Equal(t, map[string]int{"2026-12-04T09": 2, "2026-12-04T10": 1}, read.Errors[0].Hours)

	gone := httptest.NewRecorder()
	s.HandleErrors(gone, httptest.NewRequest(http.MethodDelete, errorsPath+"/"+read.Errors[0].Key, nil))
	require.Equal(t, http.StatusOK, gone.Code)
	var hours int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_kept_hours`).Scan(&hours))
	assert.Zero(t, hours, "an error's hours go with it")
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
