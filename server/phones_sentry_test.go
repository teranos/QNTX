package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/logger"
)

// "right, so it should be visibly red."
// 「[Opus 5.5] The Live Activity of a refusal wears it whole, as the island reads a failure: red, a panic,」
// 「[Opus 5.5] what Sentry said, and nothing to press.」
func TestSentryRefusingIsWornWholeOnTheIsland(t *testing.T) {
	since := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	refused := logger.SentryRefusal{
		Since: since, Last: since.Add(time.Hour), Times: 3,
		Said: "usage_exceeded for the organization",
	}
	shown, failure := sentryShown(refused)
	assert.Empty(t, shown.Presses)
	assert.Equal(t, float64(refused.Until().Truncate(time.Hour).Unix()), shown.Due)

	again := refused
	again.Times++
	moved, _ := sentryShown(again)
	assert.Equal(t, shownAs(shown), shownAs(moved), "one more refused answer pushes nothing")

	raw, err := json.Marshal(islandShown{Waits: sentryWaits, Shown: shown, Failure: failure})
	require.NoError(t, err)
	var state struct {
		A2UI    []json.RawMessage `json:"a2ui"`
		Failure struct {
			Severity string `json:"severity"`
			Title    string `json:"title"`
			Why      string `json:"why"`
			Context  struct {
				Surface string `json:"surface"`
			} `json:"context"`
		} `json:"failure"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.NotEmpty(t, state.A2UI)
	assert.Equal(t, "panic", state.Failure.Severity)
	assert.Equal(t, "Sentry refuses this node's errors", state.Failure.Title)
	assert.Contains(t, state.Failure.Why, "usage_exceeded for the organization")
	assert.Equal(t, "sentry", state.Failure.Context.Surface)

	without, err := json.Marshal(islandShown{Waits: sentryWaits, Shown: shown})
	require.NoError(t, err)
	assert.NotContains(t, string(without), `"failure"`, "nothing worn, no failure in the state")
}

// "Apple is saying max 8 hours per activity, we dont care, we keep it going by cancelling beofre it ends and starting again."
func TestSentryRefusingIsRenewedBeforeApplesEightHours(t *testing.T) {
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	one := sentryStarted{since: at, at: at}
	assert.False(t, one.renews(at.Add(sentryRenews-time.Second)))
	assert.True(t, one.renews(at.Add(sentryRenews)))
	assert.Less(t, sentryRenews, 8*time.Hour)
}

// 「[Opus 5.5] Started once with a sound; canceled and started again at seven hours, without one.」
func TestSentryRefusingIsCanceledAndStartedAgain(t *testing.T) {
	srv, _ := namedOverA2A(t)
	apple := &told{}
	srv.shows = apple
	code, said := handsOver(t, srv, inROOTsSession(), naming(aPhone))
	require.Equal(t, http.StatusOK, code, said)
	sentryStartedOn.Clear()
	t.Cleanup(sentryStartedOn.Clear)

	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	refused := logger.SentryRefusal{Since: at, Last: at, Times: 1, Said: "usage_exceeded for the organization"}
	ctx := context.Background()

	require.NoError(t, srv.showSentryRefused(ctx, map[string]started{}, refused, at))
	require.Len(t, apple.sent, 1)
	assert.Equal(t, apns.ActivityStarts, apple.sent[0].Event)
	assert.Equal(t, "default", apple.sent[0].Sound)

	live := map[string]started{anActivity: {Waits: sentryWaits, Phone: aPhone}}
	require.NoError(t, srv.showSentryRefused(ctx, live, refused, at.Add(time.Hour)))
	assert.Len(t, apple.sent, 1, "it stands: nothing more is started")

	require.NoError(t, srv.showSentryRefused(ctx, live, refused, at.Add(sentryRenews)))
	require.Len(t, apple.sent, 3)
	assert.Equal(t, apns.ActivityEnds, apple.sent[1].Event)
	assert.Equal(t, anActivity, apple.sent[1].Token)
	assert.Equal(t, apns.ActivityStarts, apple.sent[2].Event)
	assert.Empty(t, apple.sent[2].Sound, "the same news is not sounded again")

	require.NoError(t, srv.showSentryRefused(ctx, map[string]started{}, refused, at.Add(sentryRenews+time.Minute)))
	assert.Len(t, apple.sent, 3, "its next seven hours count from the restart")
}
