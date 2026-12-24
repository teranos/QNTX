package server

import (
	"os"
	"strings"
	"testing"

	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// "so it should, based on Mycelia readings,"
//
// 「[Opus 5.5] Pulse holds its jobs on what the machine says, and only on that.」
func TestPulseHoldsJobsOnWhatTheMachineSays(t *testing.T) {
	var said machineSaid
	var unread error
	asked := ""
	holds := machineHoldsJobs("K", func(machine string) (machineSaid, error) { asked = machine; return said, unread }, zap.NewNop().Sugar())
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
		{unread: errors.New("etcd did not answer")},
	} {
		said, unread = one.said, one.unread
		if got := holds(); got != one.want || asked != "K" {
			t.Errorf("%+v, %v: held by %q, want %q", one.said, one.unread, got, one.want)
		}
	}
}

// "so, T could pick up work for L or K but it doenst have to ?"
//
// 「[Fable 5.2] The node names its machine as its mycelia does: by MYCELIA_NODE where it is named,」
// 「[Fable 5.2] else by the host name to its first dot. T's mycelia says itself at /machine/T.」
func TestTheNodeNamesItsMachineAsItsMyceliaDoes(t *testing.T) {
	t.Setenv(machineNamedBy, "T")
	if named := machineName(); named != "T" {
		t.Fatalf("with %s=T the machine is %q, and its mycelia says itself at /machine/T", machineNamedBy, named)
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
