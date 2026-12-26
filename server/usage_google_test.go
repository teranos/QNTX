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

	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

func googleLimitIs(t *testing.T, s *QNTXServer, amount string) {
	t.Helper()
	admitted := auth.Admitted(auth.LevelRoot)
	asked := httptest.NewRequest(http.MethodPost, "/api/google/limit", nil)
	asked = asked.WithContext(auth.WithAdmission(asked.Context(), admitted))
	_, refused := s.googleSignum().Answers["limit"](sigil.WithCaller(asked.Context(), asked), sigil.Sent{"amount": amount})
	require.Nil(t, refused)
}

// "what is google costing me per month, and the limit i set on it."
func TestAMonthAtGoogleIsSaidAgainstItsLimit(t *testing.T) {
	s, b, _ := wiredForCosts(t)
	meter, _ := meterOf(t, b, theProject.ProjectNumber)
	googleLimitIs(t, s, "15")
	b.says(meter, "a1", "2026-11-20T00:00:00Z", "qntx node", 1, 0, "2026-11-01T08:00:00Z")
	b.says("monthly", "a2", "2026-11-18T00:00:00Z", "monthly", 3, 20, "2026-11-01T08:00:00Z")
	b.says("monthly", "a3", "2026-11-20T00:00:00Z", "monthly", 3.5, 20, "2026-11-01T08:00:00Z")
	require.NoError(t, s.googleCostsTick(context.Background()))

	said, err := s.usageGoogleNow(time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.Equal(t, &usageCloud{Name: "the account", Cost: 3.5, Limit: 15, PerDay: 0.5, Until: "2026-12-01T08:00:00Z", Currency: "EUR",
		Projects: []usageCloudProject{{Name: "the-project", Cost: 1, Limit: 15, PerDay: 1}}}, said, "all of the account, and the node's project under it")

	said, err = s.usageGoogleNow(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.Zero(t, said.Cost, "a new month begins at nothing")
	assert.Equal(t, "2027-01-01T08:00:00Z", said.Until)
}

// 「[Opus 5.6] What is not known is said, and no 0.00 stands for it unexplained.」
func TestAMonthAtGoogleNotReportedSaysSo(t *testing.T) {
	s, _, _ := wiredForCosts(t)
	said, err := s.usageGoogleNow(time.Now())
	require.NoError(t, err)
	assert.Contains(t, said.Why, "not reported")

	s.googleBudgetsSet = []googleBudgetSet{{id: "one", period: "MONTH", projects: []string{"projects/1"}}}
	said, err = s.usageGoogleNow(time.Now())
	require.NoError(t, err)
	assert.Contains(t, said.Why, "no budget at Google")

	s.googleBudgetsSet = nil
	said, err = s.usageGoogleNow(time.Now())
	require.NoError(t, err)
	assert.Contains(t, said.Why, "not read yet")
}

func TestUsageSaysWhatGoogleCosts(t *testing.T) {
	s, b, _ := wiredForCosts(t)
	googleLimitIs(t, s, "20")
	now := time.Now().UTC()
	b.says("monthly", "a1", now.Format(time.RFC3339), "monthly", 0.01, 20, now.AddDate(0, 0, -1).Format(time.RFC3339))
	require.NoError(t, s.googleCostsTick(context.Background()))
	answered := httptest.NewRecorder()
	s.HandleUsage(answered, httptest.NewRequest(http.MethodGet, usagePath, nil))
	var read struct {
		Clouds map[string]usageCloud `json:"clouds"`
	}
	require.NoError(t, json.Unmarshal(answered.Body.Bytes(), &read), answered.Body.String())
	assert.InDelta(t, 0.01, read.Clouds["Google"].Cost, 0.0001)
	assert.InDelta(t, 20, read.Clouds["Google"].Limit, 0.001)
}

func TestANodeWithNoCostsAtGoogleSaysNoneInUsage(t *testing.T) {
	s, _ := connectedToGoogle(t)
	said, err := s.usageGoogleNow(time.Now())
	require.NoError(t, err)
	assert.Nil(t, said)
}
