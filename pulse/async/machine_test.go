package async

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	qntxtest "github.com/teranos/QNTX/internal/testing"
	"go.uber.org/zap"
)

type ranHandler struct {
	name string
	ran  *atomic.Int32
}

func (h ranHandler) Name() string { return h.name }

func (h ranHandler) Execute(context.Context, *Job) error {
	h.ran.Add(1)
	return nil
}

// "leveraging the resource aware part of Pulse?"
//
// 「[Opus 5.5] While the machine is not ready for work a job stays queued, as it was; one a person」
// 「[Opus 5.5] waits on is taken all the same, by every worker; and once it is ready the job runs.」
func TestAJobWaitsUntilTheMachineIsReadyForWork(t *testing.T) {
	var background, searched atomic.Int32
	registry := NewHandlerRegistry()
	registry.Register(ranHandler{"test.background", &background})
	registry.Register(ranHandler{"test.search", &searched})
	pool := NewWorkerPoolWithRegistry(context.Background(), qntxtest.CreateTestDB(t), createTestConfig(), DefaultWorkerPoolConfig(), zap.NewNop().Sugar(), registry, nil)
	why := "K says i am not ready for work"
	pool.AskMachine(func() string { return why })
	// 「[Opus 5.5] A job that rests between its parts hears the same.」
	if held := pool.WorkHeld(); held != why {
		t.Fatalf("what holds work reads as %q", held)
	}
	queued := func(handler string, waited bool) *Job {
		job, err := NewJobWithPayload(handler, handler, json.RawMessage(`{}`), 0)
		if err != nil {
			t.Fatal(err)
		}
		job.Waited = waited
		if err := pool.GetQueue().Enqueue(job); err != nil {
			t.Fatal(err)
		}
		return job
	}
	job := queued("test.background", false)
	if ran, err := pool.takeNext(false); err != nil || ran || background.Load() != 0 {
		t.Fatalf("not ready: ran %v %d times, %v", ran, background.Load(), err)
	}
	if kept, err := pool.GetQueue().GetJob(job.ID); err != nil || kept.Status != JobStatusQueued {
		t.Fatalf("the job that waits is %+v, %v", kept, err)
	}
	queued("test.search", true)
	if ran, err := pool.takeNext(false); err != nil || !ran || searched.Load() != 1 || background.Load() != 0 {
		t.Fatalf("what a person waits on: ran %v, %v", ran, err)
	}
	why = ""
	if held := pool.WorkHeld(); held != "" {
		t.Fatalf("a machine that is ready holds work: %q", held)
	}
	if ran, err := pool.takeNext(false); err != nil || !ran || background.Load() != 1 {
		t.Fatalf("ready: ran %v %d times, %v", ran, background.Load(), err)
	}
}
