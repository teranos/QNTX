package server

import (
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
		{},
		{unread: errors.New("etcd did not answer")},
	} {
		said, unread = one.said, one.unread
		if got := holds(); got != one.want || asked != "K" {
			t.Errorf("%+v, %v: held by %q, want %q", one.said, one.unread, got, one.want)
		}
	}
}
