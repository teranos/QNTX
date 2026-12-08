package async

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/teranos/QNTX/internal/config"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"go.uber.org/zap"
)

// 「[Opus 5.5] waitingHandler runs until its context ends, and says so on stopped.」
type waitingHandler struct {
	started chan struct{}
	stopped chan error
}

func (h *waitingHandler) Name() string { return "test.waits" }

func (h *waitingHandler) Execute(ctx context.Context, job *Job) error {
	close(h.started)
	<-ctx.Done()
	h.stopped <- ctx.Err()
	return ctx.Err()
}

// "[esc] cancelling it"
//
// 「[Opus 5.5] A job cancelled while it runs has its handler's context ended, and is kept」
// 「[Opus 5.5] as cancelled, not failed by what its handler answers then.」
func TestAJobCancelledWhileItRunsEndsItsHandlerAndStaysCancelled(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	poll := 20 * time.Millisecond
	wp := NewWorkerPoolWithContext(context.Background(), db, &config.Config{}, WorkerPoolConfig{
		WorkerStopTimeout: DefaultWorkerStopTimeout, MaxConsecutiveErrors: DefaultMaxConsecutiveErrors,
		MaxBackoff: DefaultMaxBackoff, Workers: 1, PollInterval: &poll,
	}, zap.NewNop().Sugar())
	handler := &waitingHandler{started: make(chan struct{}), stopped: make(chan error, 1)}
	wp.Registry().Register(handler)
	wp.Start()
	defer wp.Stop()

	payload, _ := json.Marshal(map[string]string{"q": "words"})
	job, err := NewJobWithPayload("test.waits", fmt.Sprintf("cancel test %d", time.Now().UnixNano()), payload, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := wp.queue.Enqueue(job); err != nil {
		t.Fatal(err)
	}
	select {
	case <-handler.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not start running")
	}

	if err := wp.queue.CancelJob(job.ID, "the person pressed esc"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-handler.stopped:
		if got != context.Canceled {
			t.Errorf("the handler's context ended with %v, want %v", got, context.Canceled)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler's context did not end")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		kept, err := wp.queue.GetJob(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		_, still := func() (context.CancelFunc, bool) {
			wp.queue.running.mu.Lock()
			defer wp.queue.running.mu.Unlock()
			c, ok := wp.queue.running.cancel[job.ID]
			return c, ok
		}()
		if !still {
			if kept.Status != JobStatusCancelled || kept.Error != "the person pressed esc" {
				t.Fatalf("the job is kept as %s (%q), want cancelled (%q)", kept.Status, kept.Error, "the person pressed esc")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker did not let the job go")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := wp.queue.CancelJob(job.ID, "again"); err == nil {
		t.Error("a job that already ended was cancelled again")
	}
}
