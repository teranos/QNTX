package server

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/statusline"
)

// "That's not an error, I disabled them, the node still bitches"

// 「[Opus 5.5] switchedOff is the markets a node holds, with the one named off switched off by ROOT.」
type switchedOff struct {
	markets
	off string
}

func (n switchedOff) List() ([]storage.Namespace, error) {
	listed, err := n.markets.List()
	for i := range listed {
		listed[i].Definition = &storage.NamespaceDefinition{Enabled: listed[i].Name != n.off}
	}
	return listed, err
}
func (n switchedOff) OpenNamespace(name string, r storage.NamespaceRecord) (*namespaces.Universe, error) {
	if name == n.off {
		return nil, fmt.Errorf("the test opened %q, which is switched off", name)
	}
	return n.markets.OpenNamespace(name, r)
}

// 「[Opus 5.5] standServerWithOneOff is standServer with off switched off, and what it logs from here.」
func standServerWithOneOff(t *testing.T, off string, names ...string) (*QNTXServer, ats.AttestationStore, *observer.ObservedLogs) {
	t.Helper()
	s, sys, stores := standServer(t, names...)
	held := switchedOff{markets: markets{store: stores}, off: off}
	s.held.SetKnown(held)
	s.held.SetOpener(held)
	core, written := observer.New(zapcore.DebugLevel)
	s.logger = zap.New(core).Sugar()
	return s, sys, written
}

// 「[Opus 5.5] A namespace ROOT disabled holds no push being waited on. The re-arm at boot」
// 「[Opus 5.5] does not ask it and says nothing about it. Before, every boot said」
// "ci.watch could not re-arm" with "pond is disabled" and put it on the row.
func TestTheReArmAtBootSaysNothingOfANamespaceRootDisabled(t *testing.T) {
	s, _, written := standServerWithOneOff(t, "pond", "orchard", "pond")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.ctx = ctx
	s.daemon = async.NewWorkerPool(s.nodeDB, &appcfg.Config{}, async.DefaultWorkerPoolConfig(), zap.NewNop().Sugar())
	s.handlerFailures = statusline.NewHandlerFailureLog()

	s.setupCIWatch()
	s.wg.Wait() // 「[Opus 5.5] The re-arm runs after boot, a namespace at a time apart.」

	assert.Zero(t, written.FilterMessage("ci.watch could not re-arm").Len(),
		"a disabled namespace was said as a re-arm that failed")
	assert.Empty(t, s.handlerFailures.Since(time.Hour), "a disabled namespace was put on the row as a failing handler")
}

// 「[Opus 5.5] A pixel hit for a market ROOT disabled is not kept, as ROOT chose. The node」
// 「[Opus 5.5] failed at nothing, so nothing is said as an error.」
func TestAnArrivalAtADisabledMarketIsNoError(t *testing.T) {
	s, sys, written := standServerWithOneOff(t, "pond", "pond")
	define(t, sys, "pond", "boutique", time.Now().Add(-time.Minute))

	fire(s, "/s/pond/boutique", "")

	assert.Zero(t, written.FilterLevelExact(zapcore.ErrorLevel).Len(), "an arrival at a disabled market was said as an error")
	assert.Equal(t, 1, written.FilterMessage("Stand arrival not kept: its market is disabled").Len(),
		"the arrival that was not kept was not said at all")

	assert.Empty(t, s.staandActivity("pond", types.Unbounded(), types.Unbounded()), "a disabled market showed activity")
	assert.Zero(t, written.FilterLevelExact(zapcore.ErrorLevel).Len(), "reading a disabled market's activity was said as an error")
}
