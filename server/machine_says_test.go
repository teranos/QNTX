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
