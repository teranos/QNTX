//go:build !quickdev

package rustdriver

import (
	"strings"
	"testing"
	"time"
)

// A call that waits for its connection, or runs, past the bound names its
// statement; one under it says nothing.
func TestASlowCallIsToldWithItsStatement(t *testing.T) {
	var told []SlowCall
	OnSlowCall(time.Second, func(c SlowCall) { told = append(told, c) })
	t.Cleanup(func() { watching.Store(nil) })

	at := time.Date(2026, 10, 10, 5, 19, 0, 0, time.UTC)
	timed("read", "", "SELECT 1", at, at.Add(10*time.Millisecond), at.Add(20*time.Millisecond))
	timed("read", "ops", "SELECT * FROM async_ix_jobs", at, at.Add(3*time.Second), at.Add(3*time.Second+time.Millisecond))
	timed("write", "ops", "a transaction, BEGIN to COMMIT", at, at, at.Add(4*time.Second))

	if len(told) != 2 {
		t.Fatalf("told %d calls, want the 2 past a second: %+v", len(told), told)
	}
	if told[0].SQL != "SELECT * FROM async_ix_jobs" || told[0].Waited != 3*time.Second || told[0].Caller != "ops" {
		t.Errorf("the call that waited is told as %+v", told[0])
	}
	if told[1].Conn != "write" || told[1].Ran != 4*time.Second {
		t.Errorf("the transaction that held is told as %+v", told[1])
	}
}

// The code that began a transaction is the first frame outside what is
// skipped; this driver's own frames are skipped by its package name.
func TestBegunByIsTheFirstFrameOutsideWhatIsSkipped(t *testing.T) {
	if driverPackage != "github.com/teranos/QNTX/internal/db/rustdriver." {
		t.Fatalf("this driver's frames are named %q", driverPackage)
	}
	here := begunBy()
	if !strings.Contains(here, "TestBegunByIsTheFirstFrameOutsideWhatIsSkipped") || !strings.Contains(here, "slow_test.go:") {
		t.Errorf("with nothing skipped, the frame named is %q", here)
	}
	if above := begunBy(driverPackage); !strings.HasPrefix(above, "testing.tRunner ") {
		t.Errorf("with this package skipped, the frame named is %q", above)
	}
}

// A transaction held past the bound is told with who began it and how much of
// its hold its statements took; one under the bound is not told.
func TestATransactionIsToldWithWhoBeganItAndItsStatements(t *testing.T) {
	var told []SlowCall
	OnSlowCall(time.Second, func(c SlowCall) { told = append(told, c) })
	t.Cleanup(func() { watching.Store(nil) })

	at := time.Date(2026, 12, 13, 18, 30, 0, 0, time.UTC)
	held := &txHold{held: at, begunBy: "github.com/teranos/QNTX/server.(*QNTXServer).keep keep.go:12"}
	held.ran(at, at.Add(200*time.Millisecond))
	held.ran(at.Add(time.Second), at.Add(1300*time.Millisecond))
	timedTx("", "a transaction, BEGIN to COMMIT", held, at.Add(86*time.Second))
	timedTx("", "a transaction, BEGIN to COMMIT", &txHold{held: at}, at.Add(time.Millisecond))

	if len(told) != 1 {
		t.Fatalf("told %d transactions, want the 1 past a second: %+v", len(told), told)
	}
	got := told[0]
	if got.BegunBy != held.begunBy || got.Statements != 2 || got.InStatements != 500*time.Millisecond || got.Ran != 86*time.Second {
		t.Errorf("the transaction is told as %+v", got)
	}
}
