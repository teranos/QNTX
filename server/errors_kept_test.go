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

func keptServer(t *testing.T, now func() time.Time) *QNTXServer {
	return &QNTXServer{nodeDB: qntxtest.CreateTestDB(t), errorsSeen: newErrorLedger(now), logger: zap.NewNop().Sugar()}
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
