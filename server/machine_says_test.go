package server

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// "so it should, based on Mycelia readings,"
//
// 「[Opus 5.5] Pulse holds its jobs on what the machine says, and only on that.」
func TestPulseHoldsJobsOnWhatTheMachineSays(t *testing.T) {
	var said machineSaid
	var unread error
	holds := machineHoldsJobs("K", func() (machineSaid, error) { return said, unread }, zap.NewNop().Sugar())
	for _, one := range []struct {
		said   machineSaid
		unread error
		want   string
	}{
		{said: machineSaid{Says: "I am ready for work"}},
		// "and where we ideally want to be is at I'm almost overloaded for all machines most of the time"
		{said: machineSaid{Says: "idle"}},
		{said: machineSaid{Says: "calm"}},
		{said: machineSaid{Says: "I could pick up work"}},
		{said: machineSaid{Says: "I'm almost overloaded", Why: "memory waited 6% of the last ten seconds"}, want: "K says I'm almost overloaded: memory waited 6% of the last ten seconds"},
		{said: machineSaid{Says: "i am overloaded", Why: "work stands still for memory"}, want: "K says i am overloaded: work stands still for memory"},
		{said: machineSaid{Says: "i am not ready for work", Why: "i am low on battery"}, want: "K says i am not ready for work: i am low on battery"},
		{said: machineSaid{Says: "i am working", Why: "it builds"}, want: "K says i am working: it builds"},
		// "so QNTX is given 5m at least to do things before it get's killed again."
		{said: machineSaid{Says: "i am not ready for work", Why: "K has answered healthy for 21 s, and is let be until it has for 540 s", Itself: "I am ready for work"}},
		{said: machineSaid{Says: "i am not ready for work", Why: "K is let be; its person is using it", Itself: "i am not ready for work", ItselfWhy: "its person is using it"}, want: "K says i am not ready for work: its person is using it"},
		{},
		{unread: errors.New("mycelia did not answer")},
	} {
		said, unread = one.said, one.unread
		if got := holds(); got != one.want {
			t.Errorf("%+v, %v: held by %q, want %q", one.said, one.unread, got, one.want)
		}
	}
}

// "so, T could pick up work for L or K but it doenst have to ?"
//
// 「[Fable 5.2] The node names its machine as its mycelia does: by MYCELIA_NODE where it is named,」
// 「[Fable 5.2] else by the host name to its first dot.」
func TestTheNodeNamesItsMachineAsItsMyceliaDoes(t *testing.T) {
	t.Setenv(machineNamedBy, "T")
	if named := machineName(); named != "T" {
		t.Fatalf("with %s=T the machine is %q, and its mycelia names it T", machineNamedBy, named)
	}
	t.Setenv(machineNamedBy, "")
	host, err := os.Hostname()
	if err != nil || host == "" {
		t.Skipf("this machine says no host name: %v", err)
	}
	short, _, _ := strings.Cut(host, ".")
	if named := machineName(); named != short {
		t.Fatalf("with no %s the machine is %q, and its host name to the first dot is %q", machineNamedBy, named, short)
	}
}

// 「[Opus 5.6] atOnce is one failure two workers meet at the same moment: neither goes on from its words」
// 「[Opus 5.6] until the other has asked for them as often.」
type atOnce struct {
	mu    sync.Mutex
	asked int
}

func (a *atOnce) Error() string {
	a.mu.Lock()
	a.asked++
	until := a.asked + a.asked%2
	a.mu.Unlock()
	for waited := 0; waited < 200; waited++ {
		a.mu.Lock()
		both := a.asked >= until
		a.mu.Unlock()
		if both {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return "mycelia did not answer"
}

// 「[Opus 5.6] Each worker of Pulse asks before it takes a job. What none of them could read is said once.」
func TestWhatTwoWorkersDidNotReadIsSaidOnce(t *testing.T) {
	core, logged := observer.New(zapcore.ErrorLevel)
	unread := &atOnce{}
	holds := machineHoldsJobs("K", func() (machineSaid, error) { return machineSaid{}, unread }, zap.New(core).Sugar())
	var workers sync.WaitGroup
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			holds()
		}()
	}
	workers.Wait()
	if said := logged.Len(); said != 1 {
		t.Errorf("two workers met one failure, and it was said %d times, want 1", said)
	}
}

// "nodes ask their own mycelia, and mycelia stops writing its readings and their history to etcd"
//
// 「[Opus 5.6] Each look of Pulse has what the machine says then, from a mycelia that stands at its door.」
func TestTheMachineChangesWhatItSaysAndPulseHasIt(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ug")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	door := filepath.Join(dir, "says.sock")
	holds := machineHoldsJobs("T", machineSaysOf([]string{door}), zap.NewNop().Sugar())
	if why := holds(); why != "" {
		t.Errorf("a machine with no mycelia holds Pulse: %q", why)
	}

	listener, err := net.Listen("unix", door)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	says := make(chan string, 1)
	go func() {
		for said := range says {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("200\n" + said + "\n"))
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { close(says) })
	for _, one := range []struct{ said, want string }{
		{said: `{"says":"I am ready for work","at":7}`},
		{said: `{"says":"i am overloaded","why":"work stands still for memory","at":12}`, want: "T says i am overloaded: work stands still for memory"},
		{said: `{"says":"I am ready for work","at":17}`},
	} {
		says <- one.said
		if why := holds(); why != one.want {
			t.Errorf("the machine says %s, and Pulse is held by %q, want %q", one.said, why, one.want)
		}
	}
}
