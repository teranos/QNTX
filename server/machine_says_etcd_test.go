//go:build cgo && rustetcd

package server

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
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
		put, err := keys.SwapFor(nil, map[string][]byte{machinePrefix + machine: []byte(said)}, nil, ttlSeconds)
		require.NoError(t, err)
		require.True(t, put)
	}
}

func straight(endpoint string) string { return endpoint }

// 「[Opus 5.6] Pulse looks at its machine at each job and each tick, and etcd is asked what the machine」
// 「[Opus 5.6] says once: each asking has etcd's leader ask every member before it is answered.」
func TestTheMachineIsAskedOfOnceHoweverOftenPulseLooks(t *testing.T) {
	endpoint, machine, puts := saysItself(t, straight)
	puts(`{"says":"I am ready for work"}`, 60)
	holds := machineHoldsJobs(machine, machineSaysOfNode(), zap.NewNop().Sugar())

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
	says := machineSaysOfNode()
	core, logged := observer.New(zapcore.ErrorLevel)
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
			w.open = append(w.open, in, out)
			w.mu.Unlock()
			go io.Copy(out, in)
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

// 「[Opus 5.6] A way to etcd that breaks is said once, and Pulse takes jobs without the machine until」
// 「[Opus 5.6] its next look, which has what the machine says by then.」
func TestTheMachineIsUnreadOnceWhenTheWayToEtcdBreaks(t *testing.T) {
	var way *wayTo
	_, machine, puts := saysItself(t, func(endpoint string) string {
		way = newWayTo(t, endpoint)
		return "http://" + way.listener.Addr().String()
	})
	core, logged := observer.New(zapcore.ErrorLevel)
	holds := machineHoldsJobs(machine, machineSaysOfNode(), zap.New(core).Sugar())

	puts(`{"says":"i am overloaded","why":"before"}`, 60)
	require.Equal(t, machine+" says i am overloaded: before", holds())
	way.cut()
	puts(`{"says":"i am overloaded","why":"after"}`, 60)

	require.Eventually(t, func() bool {
		held := holds()
		if logged.Len() > 0 {
			require.Empty(t, held, "what was not read holds nothing")
			return true
		}
		return false
	}, 10*time.Second, 20*time.Millisecond, "the way to etcd broke, and nothing said so")
	for range 10 {
		require.Equal(t, machine+" says i am overloaded: after", holds())
	}
	require.Equal(t, 1, logged.Len(), "it is said once: %v", logged.All())
	require.Equal(t, "What the machine says was not read, so Pulse takes jobs without it", logged.All()[0].Message)
}
