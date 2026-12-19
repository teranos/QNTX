package server

import (
	"context"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/server/namespaces"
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
