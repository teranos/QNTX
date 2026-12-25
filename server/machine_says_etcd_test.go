//go:build cgo && rustetcd

package server

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/testing/etcdtest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// "regardless of policy, we are being terribly inefficient"

// 「[Opus 5.6] saysItself is a machine of its own for one test, whose mycelia puts what it says in the」
// 「[Opus 5.6] etcd at endpoint. The node is told that etcd as am.toml tells it, at, which may be a way to it.」
func saysItself(t *testing.T, at func(endpoint string) string) (endpoint, machine string, puts func(said string, ttlSeconds int64)) {
	t.Helper()
	endpoint = os.Getenv("QNTX_ETCD_ENDPOINT")
	require.NotEmpty(t, endpoint, "QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QNTX_ETCD_ENDPOINT", at(endpoint))
	appcfg.Reset()
	t.Cleanup(appcfg.Reset)

	keys, err := etcdcgo.OpenKeys(endpoint, machinePrefix)
	require.NoError(t, err)
	t.Cleanup(keys.Close)
	machine = fmt.Sprintf("test_%d_%d", os.Getpid(), time.Now().UnixNano())
	return endpoint, machine, func(said string, ttlSeconds int64) {
		t.Helper()
		put, err := keys.Swap(nil, map[string][]byte{machinePrefix + machine: []byte(said)}, nil, etcdcgo.For(time.Duration(ttlSeconds)*time.Second))
		require.NoError(t, err)
		require.True(t, put)
	}
}

// 「[Opus 5.6] watchesMachines is what the node asks of machines, until the test ends.」
func watchesMachines(t *testing.T, logger *zap.SugaredLogger) func(machine string) (machineSaid, error) {
	says, closes := machineSaysOfNode(logger)
	t.Cleanup(closes)
	return says
}

func straight(endpoint string) string { return endpoint }

// 「[Opus 5.6] Pulse looks at its machine at each job and each tick, and etcd is asked what the machine」
// 「[Opus 5.6] says once: each asking has etcd's leader ask every member before it is answered.」
func TestTheMachineIsAskedOfOnceHoweverOftenPulseLooks(t *testing.T) {
	endpoint, machine, puts := saysItself(t, straight)
	puts(`{"says":"I am ready for work"}`, 60)
	holds := machineHoldsJobs(machine, watchesMachines(t, zap.NewNop().Sugar()), zap.NewNop().Sugar())

	before := etcdtest.Requests(t, endpoint)
	for range 40 {
		require.Empty(t, holds())
	}
	if asked := etcdtest.Requests(t, endpoint) - before; asked != 1 {
		t.Errorf("Pulse looked 40 times, and etcd was asked %d times, want 1", asked)
	}
}

// "i am not ready for work"
//
// 「[Opus 5.6] What its mycelia puts reaches Pulse, and so does its saying nothing any more: etcd deletes」
// 「[Opus 5.6] the key once the lease it stands under ends.」
func TestTheMachineChangesWhatItSaysAndPulseHasIt(t *testing.T) {
	_, machine, puts := saysItself(t, straight)
	core, logged := observer.New(zapcore.ErrorLevel)
	says := watchesMachines(t, zap.New(core).Sugar())
	holds := machineHoldsJobs(machine, says, zap.New(core).Sugar())
	comesTo := func(want string) {
		t.Helper()
		require.Eventually(t, func() bool { return holds() == want }, 10*time.Second, 20*time.Millisecond, "want held by %q", want)
	}

	comesTo("")
	puts(`{"says":"i am not ready for work","why":"i am low on battery"}`, 60)
	comesTo(machine + " says i am not ready for work: i am low on battery")
	puts(`{"says":"I am ready for work"}`, 60)
	comesTo("")
	puts(`{"says":"i am overloaded","why":"work stands still for memory"}`, 2)
	comesTo(machine + " says i am overloaded: work stands still for memory")
	comesTo("")
	said, err := says(machine)
	require.NoError(t, err)
	require.Equal(t, machineSaid{}, said, "its lease ended, and it still says something")
	require.Zero(t, logged.Len(), "it says nothing, which is no failure to read it: %v", logged.All())
}

// 「[Opus 5.6] wayTo is a way to etcd that can be cut, as a restart of etcd cuts it.」
type wayTo struct {
	listener net.Listener
	mu       sync.Mutex
	open     []net.Conn
	shut     bool
	carried  atomic.Int32
}

func newWayTo(t *testing.T, endpoint string) *wayTo {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	w := &wayTo{listener: listener}
	t.Cleanup(func() {
		listener.Close()
		w.cut()
	})
	go func() {
		for {
			in, err := listener.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", strings.TrimPrefix(endpoint, "http://"))
			if err != nil {
				in.Close()
				continue
			}
			w.mu.Lock()
			shut := w.shut
			if !shut {
				w.open = append(w.open, in, out)
			}
			w.mu.Unlock()
			if shut {
				in.Close()
				out.Close()
				continue
			}
			w.carried.Add(1)
			go func() {
				defer w.carried.Add(-1)
				io.Copy(out, in)
			}()
			go io.Copy(in, out)
		}
	}()
	return w
}

func (w *wayTo) cut() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, conn := range w.open {
		conn.Close()
	}
	w.open = nil
}

// 「[Opus 5.6] shuts the way, or opens it: shut, it carries nobody.」
func (w *wayTo) shuts(shut bool) {
	w.mu.Lock()
	w.shut = shut
	w.mu.Unlock()
}

const (
	watchBroke    = "The watch of what the machine says broke, and it is read and watched again"
	takenAnyway   = "What the machine says was not read, so Pulse takes jobs without it"
	overloadedNow = `{"says":"i am overloaded","why":"work stands still for memory"}`
	overloadedToo = `{"says":"i am overloaded","why":"and it still does"}`
)

// "i am overloaded"
//
// 「[Opus 5.6] The watch is cut while the machine says no, and etcd is well: it is said, once, and no look」
// 「[Opus 5.6] of Pulse goes without the machine for it. The members lose their leader when a machine's」
// 「[Opus 5.6] work stands still, so a watch ends in the minute the machine is to be heard.」
func TestTheMachineHoldsPulseThroughABrokenWatch(t *testing.T) {
	var way *wayTo
	_, machine, puts := saysItself(t, func(endpoint string) string {
		way = newWayTo(t, endpoint)
		return "http://" + way.listener.Addr().String()
	})
	core, logged := observer.New(zapcore.ErrorLevel)
	logger := zap.New(core).Sugar()
	holds := machineHoldsJobs(machine, watchesMachines(t, logger), logger)

	puts(overloadedNow, 60)
	require.Equal(t, machine+" says i am overloaded: work stands still for memory", holds())
	for cut := 1; cut <= 3; cut++ {
		way.cut()
		for began := time.Now(); logged.Len() < cut; {
			require.Less(t, time.Since(began), 10*time.Second, "cut %d was not said", cut)
			require.Equal(t, machine+" says i am overloaded: work stands still for memory", holds(),
				"cut %d: a look went without the machine", cut)
		}
	}
	for range 40 {
		require.NotEmpty(t, holds())
	}
	require.Equal(t, 3, logged.FilterMessage(watchBroke).Len(), "three cuts, each said once: %v", logged.All())
	require.Equal(t, 3, logged.Len(), "and nothing else is said: %v", logged.All())

	puts(overloadedToo, 60)
	require.Eventually(t, func() bool { return holds() == machine+" says i am overloaded: and it still does" },
		10*time.Second, 20*time.Millisecond, "what it says after the cuts is not watched")
}

// 「[Opus 5.6] Only where etcd does not answer does Pulse go without the machine, as it did; and the look」
// 「[Opus 5.6] after etcd answers again has what the machine says by then.」
func TestTheMachineIsUnreadOnlyWhileEtcdDoesNotAnswer(t *testing.T) {
	var way *wayTo
	_, machine, puts := saysItself(t, func(endpoint string) string {
		way = newWayTo(t, endpoint)
		return "http://" + way.listener.Addr().String()
	})
	core, logged := observer.New(zapcore.ErrorLevel)
	logger := zap.New(core).Sugar()
	holds := machineHoldsJobs(machine, watchesMachines(t, logger), logger)

	puts(overloadedNow, 60)
	require.NotEmpty(t, holds())
	way.shuts(true)
	way.cut()
	require.Eventually(t, func() bool { return holds() == "" }, 30*time.Second, 20*time.Millisecond, "etcd does not answer, and Pulse still holds")
	require.Equal(t, 1, logged.FilterMessage(watchBroke).Len(), "%v", logged.All())
	require.Equal(t, 1, logged.FilterMessage(takenAnyway).Len(), "%v", logged.All())

	puts(overloadedToo, 60)
	way.shuts(false)
	require.Equal(t, machine+" says i am overloaded: and it still does", holds())
}

// 「[Opus 5.6] A node that stops lets go of what it watches, and does not begin again at a late look.」
func TestTheMachineIsNotWatchedOnceTheNodeStops(t *testing.T) {
	var way *wayTo
	_, machine, puts := saysItself(t, func(endpoint string) string {
		way = newWayTo(t, endpoint)
		return "http://" + way.listener.Addr().String()
	})
	says, closes := machineSaysOfNode(zap.NewNop().Sugar())
	puts(overloadedNow, 60)
	_, err := says(machine)
	require.NoError(t, err)
	require.NotZero(t, way.carried.Load())

	closes()
	require.Eventually(t, func() bool { return way.carried.Load() == 0 }, 10*time.Second, 20*time.Millisecond, "the node stopped, and its connections to etcd stand")
	_, err = says(machine)
	require.ErrorContains(t, err, "the node stops")
	require.Zero(t, way.carried.Load())
}
