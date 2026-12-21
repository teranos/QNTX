//go:build !quickdev

package rustdriver

import (
	"runtime"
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
	if told[0].SQL != "SELECT * FROM async_ix_jobs" || told[0].Waited != 3*time.Second || told[0].Caller != "ops" || !told[0].Asked.Equal(at) {
		t.Errorf("the call that waited is told as %+v", told[0])
	}
	if told[1].Conn != "write" || told[1].Ran != 4*time.Second {
		t.Errorf("the transaction that held is told as %+v", told[1])
	}
}

// "the slow-call log doesn't say who called. seems problematic"
//
// 「[Opus 5.5] A call is said with the frames outside what is skipped, nearest first: a」
// 「[Opus 5.5] store's helper, then who called the helper.」
func TestCalledByIsTheFramesOutsideWhatIsSkipped(t *testing.T) {
	if driverPackage != "github.com/teranos/QNTX/internal/db/rustdriver." {
		t.Fatalf("this driver's frames are named %q", driverPackage)
	}
	here := framesOutside(stackHere())
	if !strings.HasPrefix(here, "github.com/teranos/QNTX/internal/db/rustdriver.stackHere ") ||
		!strings.Contains(here, " < github.com/teranos/QNTX/internal/db/rustdriver.TestCalledByIsTheFramesOutsideWhatIsSkipped slow_test.go:") {
		t.Errorf("with nothing skipped, the frames named are %q", here)
	}
	if above := calledBy(stackHere()); !strings.HasPrefix(above, "testing.tRunner ") {
		t.Errorf("with this package skipped, the frames named are %q", above)
	}
}

func stackHere() []uintptr {
	var pcs [64]uintptr
	n := runtime.Callers(1, pcs[:])
	return pcs[:n]
}

// A slow call is said with the code that made it.
func TestASlowCallIsToldWithWhoCalledIt(t *testing.T) {
	var told []SlowCall
	OnSlowCall(time.Second, func(c SlowCall) { told = append(told, c) })
	t.Cleanup(func() { watching.Store(nil) })

	at := time.Date(2026, 12, 13, 23, 30, 0, 0, time.UTC)
	timed("read", "ops", "SELECT * FROM async_ix_jobs", at, at, at.Add(3*time.Second))

	if len(told) != 1 || !strings.HasPrefix(told[0].CalledBy, "testing.tRunner ") {
		t.Errorf("the slow call is told as %+v", told)
	}
}

// 「[Opus 5.5] A transaction held past the bound is told with who began it and how much of」
// 「[Opus 5.5] its hold its statements took; one under the bound is not told.」
func TestATransactionIsToldWithWhoBeganItAndItsStatements(t *testing.T) {
	var told []SlowCall
	OnSlowCall(time.Second, func(c SlowCall) { told = append(told, c) })
	t.Cleanup(func() { watching.Store(nil) })

	at := time.Date(2026, 12, 13, 18, 30, 0, 0, time.UTC)
	held := &txHold{held: at, begunBy: stackHere()}
	held.ran(at, at.Add(200*time.Millisecond))
	held.ran(at.Add(time.Second), at.Add(1300*time.Millisecond))
	timedTx("", "a transaction, BEGIN to COMMIT", held, at.Add(86*time.Second))
	timedTx("", "a transaction, BEGIN to COMMIT", &txHold{held: at}, at.Add(time.Millisecond))

	if len(told) != 1 {
		t.Fatalf("told %d transactions, want the 1 past a second: %+v", len(told), told)
	}
	got := told[0]
	if !strings.HasPrefix(got.BegunBy, "testing.tRunner ") || got.Statements != 2 || got.InStatements != 500*time.Millisecond || got.Ran != 86*time.Second {
		t.Errorf("the transaction is told as %+v", got)
	}
}
