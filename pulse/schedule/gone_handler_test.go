package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/logger"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/pulse/async"
)

func dueSchedule(t *testing.T, store *Store, id, handler string) {
	t.Helper()
	now := time.Now().Add(-time.Minute)
	require.NoError(t, store.CreateJob(&Job{
		MadeBy:          string(async.MadeByNoCaller),
		Id:              id,
		HandlerName:     handler,
		IntervalSeconds: 180,
		State:           StateActive,
		NextRunAt:       now.Format(time.RFC3339),
	}))
}

// 「[Opus 5.5] A schedule whose handler has not registered within the grace of the node」
// 「[Opus 5.5] starting is paused, and queues nothing.」
func TestAScheduleWhoseHandlerIsGoneIsPaused(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	store := NewStore(db)
	queue := async.NewQueue(db)
	ticker := NewTicker(store, queue, nil, &mockBroadcaster{}, DefaultTickerConfig(), logger.Logger)
	ticker.registered = func(string) bool { return false }
	ticker.startedAt = time.Now().Add(-async.HandlerGrace - time.Minute)
	dueSchedule(t, store, "SPJ_gone", "plugin.update")

	require.NoError(t, ticker.checkScheduledJobs(time.Now()))

	job, err := store.GetJob("SPJ_gone")
	require.NoError(t, err)
	assert.Equal(t, StatePaused, job.State)
	queued, err := queue.ListJobs(async.JobStatusQueued, 10)
	require.NoError(t, err)
	assert.Empty(t, queued)
}

// 「[Opus 5.5] Within the grace a handler may still be loading: the schedule runs as before.」
func TestAScheduleWaitsForAHandlerWithinTheGrace(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	store := NewStore(db)
	queue := async.NewQueue(db)
	ticker := NewTicker(store, queue, nil, &mockBroadcaster{}, DefaultTickerConfig(), logger.Logger)
	ticker.registered = func(string) bool { return false }
	dueSchedule(t, store, "SPJ_loading", "capy/capy.account")

	require.NoError(t, ticker.checkScheduledJobs(time.Now()))

	job, err := store.GetJob("SPJ_loading")
	require.NoError(t, err)
	assert.Equal(t, StateActive, job.State)
}
