package async

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

type asksAnother struct {
	name string
	says error
	ran  int
}

func (h *asksAnother) Name() string { return h.name }
func (h *asksAnother) Execute(context.Context, *Job) error {
	h.ran++
	return h.says
}

// "i am disconnected"
//
// 「[Opus 5.5] A node that starts again costs another node none of its work: the jobs that ask it wait,」
// 「[Opus 5.5] one of them asks again, and the rest go on once it answered. What asks nobody goes on.」
func TestAJobWhoseAskIsNotAnsweredWaits(t *testing.T) {
	before := awayFor
	awayFor = 50 * time.Millisecond
	t.Cleanup(func() { awayFor = before })
	landing := &asksAnother{name: "landing", says: errors.Wrap(fmt.Errorf("it was not fetched: %w, without one: %w", errors.New("no credential"), Away(errors.New("q answered with 503"))), "the tree was not listed")}
	own := &asksAnother{name: "own"}
	registry := NewHandlerRegistry()
	registry.Register(landing)
	registry.Register(own)
	pool := NewWorkerPoolWithRegistry(context.Background(), qntxtest.CreateTestDB(t), createTestConfig(), DefaultWorkerPoolConfig(), zap.NewNop().Sugar(), registry, nil)
	put := func(handler string) string {
		job, err := NewJobWithPayload(handler, "", nil, 0)
		require.NoError(t, err)
		require.NoError(t, pool.GetQueue().Enqueue(job))
		time.Sleep(2 * time.Millisecond)
		return job.ID
	}
	statusOf := func(id string) JobStatus {
		job, err := pool.GetQueue().GetJob(id)
		require.NoError(t, err)
		return job.Status
	}
	first, second, beside := put("landing"), put("landing"), put("own")

	for range 4 {
		require.NoError(t, pool.processNextJob())
	}
	assert.Equal(t, 1, landing.ran, "one job asked, and the others of its handler wait")
	assert.Equal(t, JobStatusQueued, statusOf(first))
	assert.Equal(t, JobStatusQueued, statusOf(second))
	assert.Equal(t, JobStatusCompleted, statusOf(beside))

	landing.says = nil
	time.Sleep(awayFor)
	for range 2 {
		require.NoError(t, pool.processNextJob())
	}
	assert.Equal(t, JobStatusCompleted, statusOf(first))
	assert.Equal(t, JobStatusCompleted, statusOf(second))

	landing.says = errors.New("GitHub said no")
	refused := put("landing")
	require.NoError(t, pool.processNextJob())
	assert.Equal(t, JobStatusFailed, statusOf(refused), "an answer that refuses is an answer")
}
