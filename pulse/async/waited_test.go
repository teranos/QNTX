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

// "results streaming in real-time"
//
// 「[Opus 5.5] A job a person waits on is taken before every job nobody waits on, however」
// 「[Opus 5.5] long those were queued; among jobs nobody waits on the order is as it was.」
func TestAJobAPersonWaitsOnIsTakenBeforeOlderOnes(t *testing.T) {
	q := NewQueue(qntxtest.CreateTestDB(t))
	payload, _ := json.Marshal(map[string]string{"q": "words"})
	made := func(handler string, waited bool) *Job {
		job, err := NewJobWithPayload(handler, fmt.Sprintf("%s %d", handler, time.Now().UnixNano()), payload, 0)
		if err != nil {
			t.Fatal(err)
		}
		job.Waited = waited
		if err := q.Enqueue(job); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
		return job
	}
	first := made("test.background", false)
	second := made("test.background", false)
	searched := made("test.search", true)

	for _, want := range []*Job{searched, first, second} {
		got, err := q.Dequeue()
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != want.ID {
			t.Fatalf("the worker took %s (%s), want %s (%s)", got.ID, got.HandlerName, want.ID, want.HandlerName)
		}
	}
}

// 「[Opus 5.5] busyHandler holds the worker that took it until its context ends.」
type busyHandler struct{ started chan struct{} }

func (h *busyHandler) Name() string { return "test.busy" }

func (h *busyHandler) Execute(ctx context.Context, job *Job) error {
	close(h.started)
	<-ctx.Done()
	return ctx.Err()
}

// 「[Opus 5.5] doneHandler says when it ran.」
type doneHandler struct{ ran chan struct{} }

func (h *doneHandler) Name() string { return "test.searched" }

func (h *doneHandler) Execute(ctx context.Context, job *Job) error {
	close(h.ran)
	return nil
}

// "results streaming in real-time"
//
// 「[Opus 5.5] While every worker is held by a job nobody waits on, a job a person waits on」
// 「[Opus 5.5] still runs, on the worker kept for it.」
func TestAJobAPersonWaitsOnRunsWhileEveryWorkerIsBusy(t *testing.T) {
	poll := 20 * time.Millisecond
	wp := NewWorkerPoolWithContext(context.Background(), qntxtest.CreateTestDB(t), &config.Config{}, WorkerPoolConfig{
		WorkerStopTimeout: time.Second, MaxConsecutiveErrors: DefaultMaxConsecutiveErrors,
		MaxBackoff: DefaultMaxBackoff, Workers: 1, PollInterval: &poll,
	}, zap.NewNop().Sugar())
	busy := &busyHandler{started: make(chan struct{})}
	searched := &doneHandler{ran: make(chan struct{})}
	wp.Registry().Register(busy)
	wp.Registry().Register(searched)
	wp.Start()
	defer wp.Stop()

	payload, _ := json.Marshal(map[string]string{"q": "words"})
	held, err := NewJobWithPayload("test.busy", fmt.Sprintf("busy %d", time.Now().UnixNano()), payload, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := wp.queue.Enqueue(held); err != nil {
		t.Fatal(err)
	}
	select {
	case <-busy.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the job nobody waits on did not start")
	}

	search, err := NewJobWithPayload("test.searched", fmt.Sprintf("search %d", time.Now().UnixNano()), payload, 0)
	if err != nil {
		t.Fatal(err)
	}
	search.Waited = true
	if err := wp.queue.Enqueue(search); err != nil {
		t.Fatal(err)
	}
	select {
	case <-searched.ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the job a person waits on did not run while the worker was busy")
	}
}
