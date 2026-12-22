package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/server/namespaces"
	"go.uber.org/zap"
)

type recordingBuiltins struct {
	mu    sync.Mutex
	calls []string
	last  *types.As
}

func (r *recordingBuiltins) ExecuteBuiltin(_ context.Context, name string, as *types.As) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, name)
	r.last = as
	return nil
}

// "What every namespace watches before anybody makes a watcher." The ground
// token attests in the Ground namespace; the engine watches default. Five
// pushes went through and the standing row saw none of them. The standing
// observer is what a namespace registers when it starts, whichever it is.
func TestStandingObserverReachesTheBuiltInForAnyNamespace(t *testing.T) {
	rec := &recordingBuiltins{}
	o := &standingObserver{
		ctx:      context.Background(),
		builtins: func() watcher.BuiltinExecutor { return rec },
		logger:   zap.NewNop().Sugar(),
	}

	o.OnAttestationCreated(&types.As{
		ID:         "ci-status-in-ground",
		Predicates: []string{watcher.CIPushedPredicate},
		Contexts:   []string{"session:s"},
		Attributes: map[string]any{"repo": "teranos/ground", "branch": "main", "sha": "abc"},
	})

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.calls) != 1 || rec.calls[0] != watcher.CIWatchHandlerName {
		t.Fatalf("standing row reached %v; wanted one call to %s", rec.calls, watcher.CIWatchHandlerName)
	}
	if rec.last == nil || rec.last.ID != "ci-status-in-ground" {
		t.Fatalf("handed over %+v", rec.last)
	}
}

// A row a standing filter does not name reaches nothing.
func TestStandingObserverIgnoresWhatNoStandingRowWatches(t *testing.T) {
	rec := &recordingBuiltins{}
	o := &standingObserver{ctx: context.Background(), builtins: func() watcher.BuiltinExecutor { return rec }, logger: zap.NewNop().Sugar()}
	o.OnAttestationCreated(&types.As{ID: "x", Predicates: []string{"something-else"}})
	if len(rec.calls) != 0 {
		t.Fatalf("reached %v for a row nothing standing watches", rec.calls)
	}
}

// Before the built-ins are wired, a row is refused out loud, not dropped: the
// executor is looked up at fire time so a namespace started early still fires
// once the executor exists.
func TestStandingObserverWithNoExecutorFiresNothing(t *testing.T) {
	o := &standingObserver{ctx: context.Background(), builtins: func() watcher.BuiltinExecutor { return nil }, logger: zap.NewNop().Sugar()}
	o.OnAttestationCreated(&types.As{ID: "x", Predicates: []string{watcher.CIPushedPredicate}})
}

// fakeBuiltins records the namespace each built-in was run in.
type fakeBuiltins struct{ namespaces []string }

func (f *fakeBuiltins) ExecuteBuiltin(ctx context.Context, name string, as *types.As) error {
	f.namespaces = append(f.namespaces, namespaces.NamespaceOf(ctx))
	return nil
}

func TestStandingObserverNamesItsNamespace(t *testing.T) {
	f := &fakeBuiltins{}
	o := &standingObserver{
		ctx:       context.Background(),
		builtins:  func() watcher.BuiltinExecutor { return f },
		namespace: "ground",
		logger:    zap.NewNop().Sugar(),
	}
	o.OnAttestationCreated(&types.As{ID: "c", Predicates: []string{watcher.CIPushedPredicate}})
	if len(f.namespaces) != 1 || f.namespaces[0] != "ground" {
		t.Errorf("the built-in ran in %v, not in the namespace the row landed in", f.namespaces)
	}
}

// 「[Opus 5.5] waitingBuiltins holds every built-in until let go, and says how many wait at once.」
type waitingBuiltins struct {
	release chan struct{}
	mu      sync.Mutex
	waiting int
}

func (w *waitingBuiltins) ExecuteBuiltin(context.Context, string, *types.As) error {
	w.mu.Lock()
	w.waiting++
	w.mu.Unlock()
	<-w.release
	return nil
}

func (w *waitingBuiltins) now() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waiting
}

// 「[Opus 5.5] Two CI pushes in one batch are watched at once: the first push's watch, which」
// 「[Opus 5.5] waits up to ciWatchCeiling, does not hold the second. A row no standing filter」
// 「[Opus 5.5] names starts nothing.」
func TestABatchRunsEachStandingBuiltInOnItsOwn(t *testing.T) {
	w := &waitingBuiltins{release: make(chan struct{})}
	defer close(w.release)
	o := &standingObserver{ctx: context.Background(), builtins: func() watcher.BuiltinExecutor { return w }, logger: zap.NewNop().Sugar()}

	o.OnAttestationsCreated([]*types.As{
		{ID: "push-1", Predicates: []string{watcher.CIPushedPredicate}},
		{ID: "nothing-watches-this", Predicates: []string{"something-else"}},
		{ID: "push-2", Predicates: []string{watcher.CIPushedPredicate}},
	})

	deadline := time.Now().Add(2 * time.Second)
	for w.now() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := w.now(); got != 2 {
		t.Fatalf("%d built-ins waited at once; wanted both pushes watched together", got)
	}
}
