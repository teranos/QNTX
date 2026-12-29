package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] slowGardens is gardens whose namespaces take until opened is closed to open.」
type slowGardens struct {
	gardens
	opened chan struct{}
}

func (g slowGardens) OpenNamespace(name string, record storage.NamespaceRecord) (*namespaces.Universe, error) {
	<-g.opened
	return g.gardens.OpenNamespace(name, record)
}

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.5] On q setupCIWatch opened five namespaces inside boot. A namespace that does」
// 「[Opus 5.5] not open does not hold boot: the re-arm runs after it.」
func TestCIWatchSetupDoesNotWaitOnANamespaceOpening(t *testing.T) {
	srv := rootKnowingServer(t)
	srv.ctx = context.Background()
	in := slowGardens{gardens: gardens{store: map[string]*handed{}, owner: map[string]string{}}, opened: make(chan struct{})}
	store, _ := createTestStore(t)
	in.store["garden"] = &handed{AttestationStore: store}
	srv.held.SetKnown(in)
	srv.held.SetOpener(in)
	defer close(in.opened)

	set := make(chan struct{})
	go func() { srv.setupCIWatch(); close(set) }()
	select {
	case <-set:
	case <-time.After(5 * time.Second):
		t.Fatal("setupCIWatch waited on a namespace opening")
	}
}

// 「[Opus 5.6] toldGardens says of each namespace it is asked to open whether it knew by then who the node is. It opens」
// 「[Opus 5.6] none: a whole node starts what it opens, and a stand-in has no database to start on.」
type toldGardens struct {
	gardens
	told   atomic.Bool
	opened chan bool
}

func (g *toldGardens) LogsInAs(namespaces.Node) { g.told.Store(true) }

func (g *toldGardens) OpenNamespace(name string, _ storage.NamespaceRecord) (*namespaces.Universe, error) {
	select {
	case g.opened <- g.told.Load():
	default:
	}
	return nil, errors.Newf("%s is not opened in this test", name)
}

// 「[Opus 5.6] After a restart, G doesn't pick up the CI runs it was following in firestore.」
// "these are real issues."
//
// 「[Opus 5.6] The re-arm opens each namespace while the node boots, and one kept at Google opens only for a node」
// 「[Opus 5.6] that is let in there. So the opener knows the node before the first of them opens.」
func TestTheNodeIsKnownBeforeItsBootOpensANamespace(t *testing.T) {
	served, db := createTestStore(t)
	in := &toldGardens{gardens: gardens{store: map[string]*handed{"garden": {AttestationStore: stubStore{}}}, owner: map[string]string{}},
		opened: make(chan bool, 1)}
	held := servingOne(db, served)
	held.SetKnown(in)
	held.SetOpener(in)

	srv, err := NewQNTXServer(db, held, ":memory:", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.cancel)

	select {
	case told := <-in.opened:
		if !told {
			t.Fatal("a namespace was opened before its opener knew the node")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the boot opened no namespace")
	}
}
