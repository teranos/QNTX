package async

import (
	"context"
	"testing"
	"time"

	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// 「[Opus 5.5] One tick takes every queued job, not one: ten jobs queued before the first」
// 「[Opus 5.5] tick have all run before the second.」
func TestATickTakesEveryQueuedJob(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	registry := NewHandlerRegistry()
	registry.Register(&countingHandler{name: "data.drain"})
	every := 2 * time.Second
	pool := NewWorkerPoolWithRegistry(context.Background(), db, createTestConfig(),
		WorkerPoolConfig{WorkerStopTimeout: DefaultWorkerStopTimeout, MaxConsecutiveErrors: DefaultMaxConsecutiveErrors, MaxBackoff: DefaultMaxBackoff, Workers: 1, PollInterval: &every},
		createTestLogger(), registry, nil)

	const queued = 10
	for range queued {
		enqueue(t, pool, "data.drain")
	}
	pool.Start()
	defer pool.Stop()

	// 「[Opus 5.5] The first tick is when the first job completes; what completed by half」
	// 「[Opus 5.5] an interval after it is that tick's, whenever it came.」
	completed := func() []*Job {
		done, err := pool.queue.ListJobs(JobStatusCompleted, 100)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	for deadline := time.Now().Add(10 * every); len(completed()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no tick ran a job")
		}
	}
	time.Sleep(every / 2)
	done := completed()
	if len(done) != queued {
		t.Errorf("%d of %d queued jobs ran in one tick", len(done), queued)
	}
}

// 「[Opus 5.5] A job put back on the queue does not take the worker again in the same」
// 「[Opus 5.5] tick: a handler not registered yet is tried once per tick.」
func TestAJobPutBackWaitsForTheNextTick(t *testing.T) {
	pool := poolWith(t, &countingHandler{name: "data.drain"})
	job := enqueue(t, pool, "plugin.not-yet")

	ran, err := pool.takeNext(false)
	if err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Error("a job with no handler yet was said to have run")
	}
	again, err := pool.queue.GetJob(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != JobStatusQueued {
		t.Errorf("the job is %s, not queued again", again.Status)
	}
}
