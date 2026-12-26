package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/usage"
)

// 「[Opus 5.6] accountOf is a node that reads the costs of an account with a project besides its own, garden-1, and the」
// 「[Opus 5.6] id of the budget that counts garden-1. A dollar is billed at half a euro.」
func accountOf(t *testing.T) (*QNTXServer, *standInBilling, chan services.NodeMail, string) {
	t.Helper()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	googleNow = func() time.Time { return now }
	t.Cleanup(func() { googleNow = time.Now })
	s, b, mailed := wiredForCosts(t)
	k := keysStandingIn(t)
	k.projects["garden-1"] = map[string]any{"projectId": "garden-1"}
	b.billed = []string{theProject.ProjectID, "garden-1"}
	s.googleOutcome = func(m services.NodeMail) {}
	said, err := s.connectGoogleCosts(context.Background(), "root-token-3", "google:root-sub")
	require.NoError(t, err)
	assert.Contains(t, said, "from 3 budgets", "monthly, the node's, and garden-1's")
	s.googleOutcome = func(m services.NodeMail) {
		if !strings.Contains(m.Subject, "reads what") {
			mailed <- m
		}
	}
	require.NoError(t, s.googleCostsTick(context.Background()))
	require.NoError(t, s.readGoogleAccount(context.Background()))
	items, err := s.googleProjectItems()
	require.NoError(t, err)
	require.Len(t, items, 1, "the node's own project keeps the one budget it has")
	return s, b, mailed, items[0].meter()
}

func pressMax(t *testing.T, s *QNTXServer, project, per string, amount float64) *httptest.ResponseRecorder {
	t.Helper()
	admitted := auth.Admitted(auth.LevelRoot)
	admitted.Identity = "google:root-sub"
	asked := httptest.NewRequest(http.MethodPost, usage.RatePath, strings.NewReader(
		`{"cloud":"Google","project":"`+project+`","per":"`+per+`","amount":`+strconv.FormatFloat(amount, 'f', 2, 64)+`}`))
	answered := httptest.NewRecorder()
	s.theUsage().HandleRate(answered, asked.WithContext(auth.WithAdmission(asked.Context(), admitted)))
	return answered
}

func maxesOf(t *testing.T, s *QNTXServer) (usage.Max, map[string]usage.Max) {
	t.Helper()
	read, err := s.usageGoogle()
	require.NoError(t, err)
	of := map[string]usage.Max{}
	for _, one := range read.Projects {
		of[one.Name] = one.Max
	}
	return read.Max, of
}

// "why cant i set the budget per project"
func TestEachProjectHasAMaxOfItsOwn(t *testing.T) {
	s, _, _, _ := accountOf(t)
	require.Equal(t, http.StatusOK, pressMax(t, s, "garden-1", "month", 15).Code)
	require.Equal(t, http.StatusOK, pressMax(t, s, "garden-1", "week", 5).Code)
	require.Equal(t, http.StatusOK, pressMax(t, s, theProject.ProjectID, "day", 1).Code)
	account, of := maxesOf(t, s)
	assert.Equal(t, usage.Max{Of: usage.Each{Week: 5, Month: 15}, Last: "week"}, of["garden-1"])
	assert.Equal(t, usage.Max{Of: usage.Each{Day: 1}, Last: "day"}, of[theProject.ProjectID])
	assert.Equal(t, usage.Max{Of: usage.Each{Month: 40}, Last: "month"}, account, "the 20 euro budget at Google")

	require.Equal(t, http.StatusOK, pressMax(t, s, "", "month", 30).Code)
	account, _ = maxesOf(t, s)
	assert.InDelta(t, 30, account.Of.Month, 0.001)
}

// 「[Opus 5.6] A limit set in euros before is the same limit in dollars, and what a max in dollars is stays what was pressed.」
func TestALimitInEurosIsShownInDollars(t *testing.T) {
	s, _, _, _ := accountOf(t)
	googleLimitIs(t, s, "20")
	_, of := maxesOf(t, s)
	assert.InDelta(t, 40, of[theProject.ProjectID].Of.Month, 0.001)
	require.Equal(t, http.StatusOK, pressMax(t, s, theProject.ProjectID, "month", 41).Code)
	assert.InDelta(t, 20.5, rootAsksGoogle(t, s).GetLimit(), 0.001, "the Google Cloud element says it in what Google bills")
}

func TestAProjectNothingCountsTakesNoMax(t *testing.T) {
	s, b, _, _ := accountOf(t)
	b.billed = append(b.billed, "shed-1")
	require.NoError(t, s.readGoogleAccount(context.Background()))
	_, of := maxesOf(t, s)
	assert.Contains(t, of, "shed-1", "it is there")
	refused := pressMax(t, s, "shed-1", "day", 1)
	assert.Equal(t, http.StatusBadRequest, refused.Code)
	assert.Contains(t, refused.Body.String(), "Connect costs")
}

// 「[Opus 5.6] What the node spends halts on a week as it does on a day, and on the account's max as on its own.」
func TestWhatTheNodeSpendsHaltsOnEveryMax(t *testing.T) {
	s, b, mailed, _ := accountOf(t)
	meter, _ := meterOf(t, b, theProject.ProjectNumber)
	since := "2026-11-01T00:00:00Z"
	b.says(meter, "a1", "2026-11-15T23:00:00Z", "qntx node", 5, 0, since)
	b.says(meter, "a2", "2026-11-18T06:00:00Z", "qntx node", 6, 0, since)
	b.says("monthly", "a3", "2026-11-18T06:00:00Z", "monthly", 6, 20, since)
	require.NoError(t, s.googleCostsTick(context.Background()))
	halted, why := s.googleItemHalted(googleNodeItem)
	require.False(t, halted, why)

	require.Equal(t, http.StatusOK, pressMax(t, s, theProject.ProjectID, "week", 2.5).Code)
	halted, why = s.googleItemHalted(googleNodeItem)
	assert.True(t, halted, "1 euro this week is 2 dollars, which is 80% of 2.50")
	assert.Contains(t, why, "until Monday")
	assert.Contains(t, (<-mailed).Subject, "halted")
	require.Equal(t, http.StatusOK, pressMax(t, s, theProject.ProjectID, "week", 3).Code)
	assert.Contains(t, (<-mailed).Subject, "resumed")

	require.Equal(t, http.StatusOK, pressMax(t, s, "", "month", 14).Code)
	halted, why = s.googleItemHalted(googleNodeItem)
	assert.True(t, halted, "6 euros is 12 dollars of 14")
	assert.Contains(t, why, "the billing account")
	require.Equal(t, http.StatusOK, pressMax(t, s, "", "month", 16).Code)
	halted, why = s.googleItemHalted(googleNodeItem)
	assert.False(t, halted, why)
}

// 「[Opus 5.6] What runs in another project the node cannot stop: ROOT is told, once, and told that.」
func TestAProjectNearItsMaxIsMailed(t *testing.T) {
	s, b, mailed, garden := accountOf(t)
	require.Equal(t, http.StatusOK, pressMax(t, s, "garden-1", "month", 10).Code)
	b.says(garden, "a1", "2026-11-19T06:00:00Z", "qntx garden-1", 4, 0, "2026-11-01T00:00:00Z")
	require.NoError(t, s.googleCostsTick(context.Background()))
	require.Len(t, mailed, 1)
	assert.Contains(t, (<-mailed).Subject, "garden-1")
	require.NoError(t, s.googleCostsTick(context.Background()))
	assert.Empty(t, mailed, "told once")
	halted, _ := s.googleItemHalted(googleNodeItem)
	assert.False(t, halted, "the node spends in a project of its own")
}
