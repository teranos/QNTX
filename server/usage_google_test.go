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
	"github.com/teranos/QNTX/server/usage"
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
func TestUsageSaysWhatGoogleCosts(t *testing.T) {
	s, b, _ := wiredForCosts(t)
	googleLimitIs(t, s, "20")
	now := time.Now().UTC()
	meter, _ := meterOf(t, b, theProject.ProjectNumber)
	b.says(meter, "a0", now.Format(time.RFC3339), "qntx node", 0.01, 0, now.AddDate(0, 0, -1).Format(time.RFC3339))
	b.says("monthly", "a1", now.Format(time.RFC3339), "monthly", 0.01, 20, now.AddDate(0, 0, -1).Format(time.RFC3339))
	require.NoError(t, s.googleCostsTick(context.Background()))
	answered := httptest.NewRecorder()
	s.theUsage().Handle(answered, httptest.NewRequest(http.MethodGet, usage.Path, nil))
	var read struct {
		Clouds map[string]usage.Cloud `json:"clouds"`
	}
	require.NoError(t, json.Unmarshal(answered.Body.Bytes(), &read), answered.Body.String())
	assert.Equal(t, "the account", read.Clouds["Google"].Name)
	assert.InDelta(t, 0.01, read.Clouds["Google"].Cost, 0.0001)
	require.Len(t, read.Clouds["Google"].Projects, 1)
	assert.Equal(t, "the-project", read.Clouds["Google"].Projects[0].Name)
	assert.InDelta(t, 20, read.Clouds["Google"].Projects[0].Limit, 0.001)
	assert.InDelta(t, 20, read.Clouds["Google"].Limit, 0.001)
}
