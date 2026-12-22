package storage

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/ats/types"
)

// recorder is an observer that remembers what it was handed.
type recorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *recorder) OnAttestationCreated(as *types.As) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, as.ID)
}

func (r *recorder) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

// TestNotifyObserversStaysInItsNamespace is the whole point of the registry:
// "A watcher in namespace A does not fire on an attestation in namespace B.
// They are not the same world." (ADR-026)
func TestNotifyObserversStaysInItsNamespace(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	inA := &recorder{}
	inB := &recorder{}
	RegisterObserver("a", inA)
	RegisterObserver("b", inB)

	NotifyObserversSync("a", &types.As{ID: "AS-in-a"})
	NotifyObserversSync("b", &types.As{ID: "AS-in-b"})

	assert.Equal(t, []string{"AS-in-a"}, inA.ids(), "the observer of a saw something written in b")
	assert.Equal(t, []string{"AS-in-b"}, inB.ids(), "the observer of b saw something written in a")
}

// TestNotifyObserversUnwatchedNamespaceIsSilent covers the store that names no
// namespace: it reaches nobody rather than reaching everybody.
func TestNotifyObserversUnwatchedNamespaceIsSilent(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	watching := &recorder{}
	RegisterObserver("a", watching)

	NotifyObserversSync("", &types.As{ID: "AS-nowhere"})
	NotifyObserversSync("c", &types.As{ID: "AS-in-c"})

	assert.Empty(t, watching.ids(), "an unwatched namespace reached an observer of another")
}

// TestUnregisterObserverLeavesOtherNamespaces: an observer registered for two
// universes and removed from one keeps the other.
func TestUnregisterObserverLeavesOtherNamespaces(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	both := &recorder{}
	RegisterObserver("a", both)
	RegisterObserver("b", both)

	UnregisterObserver("a", both)

	NotifyObserversSync("a", &types.As{ID: "AS-in-a"})
	NotifyObserversSync("b", &types.As{ID: "AS-in-b"})

	assert.Equal(t, []string{"AS-in-b"}, both.ids())
}

// TestAtsStoreNotifiesItsOwnNamespace is the seam the store side has to hold:
// the namespace an AtsStore was opened for is the one its writes notify.
func TestAtsStoreNotifiesItsOwnNamespace(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	inA := &recorder{}
	inB := &recorder{}
	RegisterObserver("a", inA)
	RegisterObserver("b", inB)

	storeB := NewAtsStore(&stubRaw{}, nil, "b")
	require.NoError(t, storeB.CreateAttestation(&types.As{ID: "AS-written-in-b"}))

	// A write notifies asynchronously, so the observer that should see it is
	// waited for and the one that should not is checked after that wait: by
	// then it has had at least as long to be wrongly notified.
	require.Eventually(t, func() bool {
		return len(inB.ids()) == 1
	}, 2*time.Second, 5*time.Millisecond, "the observer of b never saw a write in b")

	assert.Equal(t, []string{"AS-written-in-b"}, inB.ids())
	assert.Empty(t, inA.ids(), "a write in b notified the observer of a")
}

// 「[Opus 5.5] blocked is an observer that holds every row until it is let go.」
type blocked struct {
	recorder
	release chan struct{}
}

func (b *blocked) OnAttestationCreated(as *types.As) {
	<-b.release
	b.recorder.OnAttestationCreated(as)
}

// 「[Opus 5.5] many is a ManyObserver that remembers each batch it was handed.」
type many struct {
	mu      sync.Mutex
	batches [][]string
}

func (m *many) OnAttestationCreated(as *types.As) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.batches = append(m.batches, []string{"one at a time: " + as.ID})
}

func (m *many) OnAttestationsCreated(ases []*types.As) {
	ids := make([]string, len(ases))
	for i, as := range ases {
		ids[i] = as.ID
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.batches = append(m.batches, ids)
}

func (m *many) seen() [][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]string(nil), m.batches...)
}

func batchOf(n int) []*types.As {
	ases := make([]*types.As, n)
	for i := range ases {
		ases[i] = &types.As{ID: fmt.Sprintf("AS-%04d", i)}
	}
	return ases
}

// 「[Opus 5.5] A batch of 1000 rows starts one goroutine for an observer that waits, not 1000,」
// 「[Opus 5.5] and once it is let go, the observer is told of every row in the order written.」
func TestABatchReachesAnObserverFromOneGoroutineInOrder(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	held := &blocked{release: make(chan struct{})}
	RegisterObserver("a", held)

	ases := batchOf(1000)
	before := runtime.NumGoroutine()
	NotifyObserversMany("a", ases)
	started := runtime.NumGoroutine() - before
	close(held.release)

	assert.LessOrEqual(t, started, 2, "a batch of 1000 started %d goroutines for one observer", started)
	require.Eventually(t, func() bool { return len(held.ids()) == len(ases) }, 5*time.Second, 5*time.Millisecond)
	want := make([]string, len(ases))
	for i, as := range ases {
		want[i] = as.ID
	}
	assert.Equal(t, want, held.ids(), "the rows of a batch were told out of the order they were written")
}

// 「[Opus 5.5] A ManyObserver is handed the batch once, as it was written.」
func TestAManyObserverIsHandedTheBatchOnce(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	m := &many{}
	RegisterObserver("a", m)

	NotifyObserversMany("a", batchOf(3))

	require.Eventually(t, func() bool { return len(m.seen()) == 1 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, [][]string{{"AS-0000", "AS-0001", "AS-0002"}}, m.seen())
}

// 「[Opus 5.5] panics is an observer whose handler panics on one row.」
type panics struct {
	recorder
	on string
}

func (p *panics) OnAttestationCreated(as *types.As) {
	if as.ID == p.on {
		panic("a handler that breaks on " + as.ID)
	}
	p.recorder.OnAttestationCreated(as)
}

// 「[Opus 5.5] A row whose handler panics is said, and the rows after it are still told.」
func TestARowThatPanicsDoesNotStopTheRowsAfterIt(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	p := &panics{on: "AS-0001"}
	RegisterObserver("a", p)

	NotifyObserversMany("a", batchOf(3))

	require.Eventually(t, func() bool { return len(p.ids()) == 2 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"AS-0000", "AS-0002"}, p.ids())
}

// 「[Opus 5.5] A store's batch reaches a ManyObserver once, with only the rows that were written.」
func TestAtsStoreHandsItsBatchToAManyObserver(t *testing.T) {
	ClearObservers()
	t.Cleanup(ClearObservers)

	m := &many{}
	RegisterObserver("b", m)

	store := NewAtsStore(&stubRaw{}, nil, "b")
	answers, err := store.CreateAttestations(batchOf(3))
	require.NoError(t, err)
	for _, a := range answers {
		require.NoError(t, a)
	}

	require.Eventually(t, func() bool { return len(m.seen()) == 1 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, [][]string{{"AS-0000", "AS-0001", "AS-0002"}}, m.seen())
}
