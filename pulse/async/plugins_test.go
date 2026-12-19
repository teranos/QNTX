package async

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

type pictures struct {
	waiting int
	run     func(ctx context.Context) error
}

func (h *pictures) Name() string                              { return "test.read" }
func (h *pictures) Plugin() string                            { return "gaze" }
func (h *pictures) Waits() (bool, error)                      { return h.waiting > 0, nil }
func (h *pictures) Execute(ctx context.Context, _ *Job) error { return h.run(ctx) }

type plugins struct {
	mu   sync.Mutex
	why  string
	fail error
	did  []string
}

func (p *plugins) Holds(string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.why
}
func (p *plugins) note(what string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.did = append(p.did, what)
}
func (p *plugins) Start(context.Context, string) error { p.note("start"); return p.fail }
func (p *plugins) Tend(string)                         {}
func (p *plugins) Stop(_ string, overloaded bool) error {
	if overloaded {
		p.note("gave way")
	} else {
		p.note("stop")
	}
	return nil
}

func readingPool(t *testing.T, h *pictures, p *plugins, overloaded func() string) (*WorkerPool, func() *Job) {
	t.Helper()
	before := pluginTended
	pluginTended = 5 * time.Millisecond
	t.Cleanup(func() { pluginTended = before })
	registry := NewHandlerRegistry()
	registry.Register(h)
	pool := NewWorkerPoolWithRegistry(context.Background(), qntxtest.CreateTestDB(t), createTestConfig(), DefaultWorkerPoolConfig(), zap.NewNop().Sugar(), registry, nil)
	pool.RunPlugins(p, overloaded)
	job, err := NewJobWithPayload("test.read", "test.read", json.RawMessage(`{}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.GetQueue().Enqueue(job); err != nil {
		t.Fatal(err)
	}
	return pool, func() *Job {
		kept, err := pool.GetQueue().GetJob(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		return kept
	}
}

func did(t *testing.T, p *plugins, want ...string) {
	t.Helper()
	if len(p.did) != len(want) {
		t.Fatalf("did %v, want %v", p.did, want)
	}
	for i := range want {
		if p.did[i] != want[i] {
			t.Fatalf("did %v, want %v", p.did, want)
		}
	}
}

// "like Pulse isnt really plugi start/stop aware"
//
// 「[Opus 5.5] The plugin runs for the job and no longer, and is not started where nothing waits.」
func TestAPluginRunsWhileItsJobDoes(t *testing.T) {
	p := &plugins{}
	h := &pictures{waiting: 1, run: func(context.Context) error { p.note("read"); return nil }}
	pool, job := readingPool(t, h, p, func() string { return "" })
	if ran, err := pool.takeNext(false); err != nil || !ran {
		t.Fatalf("ran %v, %v", ran, err)
	}
	did(t, p, "start", "read", "stop")
	if job().Status != JobStatusCompleted {
		t.Fatalf("the job is %s", job().Status)
	}

	p = &plugins{}
	pool, job = readingPool(t, &pictures{}, p, func() string { return "" })
	if ran, err := pool.takeNext(false); err != nil || !ran {
		t.Fatalf("nothing waits: ran %v, %v", ran, err)
	}
	did(t, p)
	if job().Status != JobStatusCompleted {
		t.Fatalf("nothing waits: the job is %s", job().Status)
	}
}

// 「[Opus 5.5] Overloaded halfway: the plugin stops and the job waits again, not failed.」
func TestAPluginGivesWayAndItsJobWaits(t *testing.T) {
	p := &plugins{}
	overloaded := make(chan struct{})
	h := &pictures{waiting: 20, run: func(ctx context.Context) error {
		close(overloaded)
		<-ctx.Done()
		return errors.Wrap(ctx.Err(), "the picture was not read")
	}}
	pool, job := readingPool(t, h, p, func() string {
		select {
		case <-overloaded:
			return "K says i am overloaded"
		default:
			return ""
		}
	})
	if ran, err := pool.takeNext(false); err != nil || ran {
		t.Fatalf("ran %v, %v", ran, err)
	}
	did(t, p, "start", "gave way")
	if kept := job(); kept.Status != JobStatusQueued || kept.Error != "" {
		t.Fatalf("the job is %s, %q", kept.Status, kept.Error)
	}
}

// 「[Opus 5.5] A job whose plugin cannot be started is not taken: its row is not touched, and the」
// 「[Opus 5.5] jobs behind it run.」
func TestAJobWhosePluginIsHeldIsNotTaken(t *testing.T) {
	p := &plugins{why: "it needs more than 4352 MB of memory, and 4100 MB is available"}
	h := &pictures{waiting: 1, run: func(context.Context) error { return nil }}
	pool, job := readingPool(t, h, p, func() string { return "" })
	before := job().UpdatedAt
	for range 3 {
		if ran, err := pool.takeNext(false); err != nil || ran {
			t.Fatalf("held: ran %v, %v", ran, err)
		}
	}
	did(t, p)
	if kept := job(); kept.Status != JobStatusQueued || !kept.UpdatedAt.Equal(before) {
		t.Fatalf("held: the job is %s, touched %s, before %s", kept.Status, kept.UpdatedAt, before)
	}
	p.mu.Lock()
	p.why = ""
	p.mu.Unlock()
	time.Sleep(2 * pluginTended)
	if ran, err := pool.takeNext(false); err != nil || !ran {
		t.Fatalf("it fits now: ran %v, %v", ran, err)
	}
	did(t, p, "start", "stop")
}

// 「[Opus 5.5] A plugin that does not start fails its job with why.」
func TestAPluginThatDoesNotStartFailsItsJob(t *testing.T) {
	p := &plugins{fail: errors.New("the binary is gone")}
	h := &pictures{waiting: 1, run: func(context.Context) error { t.Error("it ran"); return nil }}
	pool, job := readingPool(t, h, p, func() string { return "" })
	if _, err := pool.takeNext(false); err != nil {
		t.Fatal(err)
	}
	if kept := job(); kept.Status != JobStatusFailed {
		t.Fatalf("the job is %s", kept.Status)
	}
}
