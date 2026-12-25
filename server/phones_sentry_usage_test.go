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

	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// "Or I need to like actually do something now."
// 「[Opus 5.6] Nothing to do is no severity; the quota ending early warns, a full day is an error, and errors being」
// 「[Opus 5.6] lost is a panic.」
func TestTheUsageIsSeriousOnlyWhereSomethingIsToBeDone(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	full := []dayFull{{Project: "page", Took: 123, PerDay: 100}}
	assert.Empty(t, usageSeverity(false, nil, 0, 0, now), "Sentry takes nothing")
	assert.Equal(t, string(errors.Warn), usageSeverity(false, nil, logger.SentryPerMonth-1, 10, now), "it ends before the 11th")
	assert.Equal(t, string(errors.Err), usageSeverity(false, full, 0, 0, now))
	assert.Equal(t, string(errors.Panic), usageSeverity(false, nil, logger.SentryPerMonth, 0, now), "it is out")
	assert.Equal(t, string(errors.Panic), usageSeverity(true, nil, 0, 0, now), "Sentry refuses")
}

// 「[Opus 5.6] As many rows as the largest widget has at most, a full project's before the ones sending, and one that says so where none sends.」
func TestTheUsageHasARowASlot(t *testing.T) {
	assert.Equal(t, []string{"Sentry took no error in 6 hours"}, usageRows(nil, nil))
	sending := []projectSending{{Project: "a", PerHour: 3}, {Project: "b", PerHour: 2}}
	for range sentryUsageRows {
		sending = append(sending, projectSending{Project: "c", PerHour: 1})
	}
	rows := usageRows([]dayFull{{Project: "page", Took: 123, PerDay: 100}}, sending)
	require.Len(t, rows, sentryUsageRows)
	assert.Equal(t, "page took 123 of 100 today", rows[0])
	assert.Contains(t, rows[1], "a ")
	assert.Contains(t, rows[2], "b ")
}

// 「[Opus 5.6] The widget reads its keys, and what Sentry was not asked is an Error whole, never a zero.」
func TestTheUsageIsReadForTheWidget(t *testing.T) {
	now := time.Now()
	s, _ := dayServer(t, &now, map[string]int{"qntx-go": 37})
	w := httptest.NewRecorder()
	s.HandleSentryUsage(w, httptest.NewRequest(http.MethodGet, sentryUsagePath, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var said map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
	for _, key := range []string{"at", "severity", "head", "side", "rows", "link"} {
		assert.Contains(t, said, key)
	}
	assert.Equal(t, sentryDayLink, said["link"])

	lost, _ := dayServer(t, &now, nil)
	lost.sentryCall = func(context.Context, string, map[string]any) (json.RawMessage, error) {
		return nil, errors.New("Sentry was not reached")
	}
	w = httptest.NewRecorder()
	lost.HandleSentryUsage(w, httptest.NewRequest(http.MethodGet, sentryUsagePath, nil))
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Contains(t, w.Body.String(), "Sentry was not asked what it took")

	w = httptest.NewRecorder()
	s.HandleSentryUsage(w, httptest.NewRequest(http.MethodPost, sentryUsagePath, nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
