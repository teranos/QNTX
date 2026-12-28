package watcher

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// "Software needs to be more lean, more based on what is actually happening."
//
// 「[Opus 5.6] A queue with nothing due is left alone until something is.」
func TestAQueueRestsUntilARowIsDue(t *testing.T) {
	q := NewQueueStore(qntxtest.CreateTestDB(t))
	now := time.Now()
	row := func(watcher string, at time.Time) {
		require.NoError(t, q.Enqueue(&QueueEntry{WatcherID: watcher, AttestationJSON: "{}", Reason: "retry", NotBefore: at}))
	}
	assert.False(t, q.quiet(now), "it rests before it was ever looked at")

	require.NoError(t, q.rest(now, nil))
	assert.True(t, q.quiet(now.Add(queueLooksAnyway-time.Second)))
	assert.False(t, q.quiet(now.Add(queueLooksAnyway)), "a row put in by another way is never found")

	row("later", now.Add(20*time.Second))
	assert.True(t, q.quiet(now.Add(19*time.Second)))
	assert.False(t, q.quiet(now.Add(21*time.Second)))

	row("waits", now.Add(-time.Second))
	assert.False(t, q.quiet(now), "a row due now is left lying")
	require.NoError(t, q.rest(now, []string{"waits"}))
	assert.True(t, q.quiet(now.Add(19*time.Second)), "a row that waits on a plugin keeps the queue awake")
	assert.False(t, q.quiet(now.Add(21*time.Second)))

	claimed, err := q.DequeueRoundRobin(now, 50, "waits")
	require.NoError(t, err)
	assert.Empty(t, claimed)
	claimed, err = q.DequeueRoundRobin(now, 50)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	assert.Equal(t, "waits", claimed[0].WatcherID)
}

// 「[Opus 5.6] onceLoaded is a plugin that comes up later, and counts what it ran.」
type onceLoaded struct {
	loaded atomic.Bool
	ran    atomic.Int32
}

func (p *onceLoaded) IsPluginLoaded(string) bool { return p.loaded.Load() }
func (p *onceLoaded) ExecutePluginJob(context.Context, string, string, []byte) ([]byte, error) {
	p.ran.Add(1)
	return nil, nil
}

// 「[Opus 5.6] What waited on a plugin runs once the plugin is loaded.」
func TestWhatWaitedOnAPluginRunsOnceItIsLoaded(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	require.NoError(t, storage.NewWatcherStore(db).Create(context.Background(), &storage.Watcher{
		ID: "waits-on-late", Name: "waits on late", ActionType: storage.ActionTypePluginExecute,
		ActionData: `{"plugin_name":"late","handler_name":"h"}`, MaxFiresPerSecond: 100, Enabled: true,
		Filter: types.AxFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{"late"}}}))
	engine := NewEngine(db, NewSQLReader(db), "http://unused", zap.NewNop().Sugar())
	plugin := &onceLoaded{}
	engine.SetPluginExecutor(plugin)
	require.NoError(t, engine.loadWatchers())
	require.NoError(t, engine.queueStore.Enqueue(&QueueEntry{WatcherID: "waits-on-late",
		AttestationJSON: `{"id":"AS-LATE"}`, Reason: "paused", Attempt: 1, NotBefore: time.Now().Add(-time.Second)}))

	engine.drainOnce()
	engine.drainOnce()
	assert.Zero(t, plugin.ran.Load())
	plugin.loaded.Store(true)
	engine.drainOnce()
	assert.EqualValues(t, 1, plugin.ran.Load())
}
