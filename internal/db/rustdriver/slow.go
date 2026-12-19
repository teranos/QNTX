//go:build !quickdev

package rustdriver

import (
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

// The pool says how many connections are in use, never which statement holds
// the store they all go through. A call into Rust is timed where it is made.

// SlowCall is one call into Rust that waited for its connection's mutex, or ran,
// for longer than the bound it was watched with.
type SlowCall struct {
	// Conn is the connection the call went to: read or write.
	Conn string
	// Caller is the flight recorder tag of whoever opened the database.
	Caller string
	// SQL is the statement with its placeholders, never its values.
	SQL string
	// Waited is the time spent for the connection's mutex before the call.
	Waited time.Duration
	// Ran is the time spent inside Rust, or a transaction's whole hold.
	Ran time.Duration
	// 「[Opus 5.5] Asked is when the call asked for its connection's mutex, or when a」
	// 「[Opus 5.5] transaction took hold of it.」
	Asked time.Time

	// "why wont you do you fucking job"
	//
	// 「[Opus 5.5] A transaction held l's write connection up to 86 s and q's 13 to 18 s, told」
	// 「[Opus 5.5] with no caller. It now says the code that began it, and how much of its hold」
	// 「[Opus 5.5] was its own statements; the rest it was held between them.」

	// BegunBy is, for a transaction, the code that began it: the frames
	// outside database/sql and this driver, nearest first.
	BegunBy string
	// 「[Opus 5.5] Statements is how many statements ran inside a transaction.」
	Statements int
	// 「[Opus 5.5] InStatements is the time those statements took.」
	InStatements time.Duration

	// "the slow-call log doesn't say who called. seems problematic"
	//
	// 「[Opus 5.5] q's job listing ran 1.2 to 54 s, 446 times in a day, and nothing said」
	// 「[Opus 5.5] which code asked for it.」

	// CalledBy is, for a call outside a transaction's hold, the code that made
	// it: the frames outside database/sql and this driver, nearest first.
	CalledBy string
}

type slowWatch struct {
	after time.Duration
	tell  func(SlowCall)
}

var watching atomic.Pointer[slowWatch]

// OnSlowCall tells tell of every call that waits or runs past after, from now
// on. Until it is called nothing is told.
func OnSlowCall(after time.Duration, tell func(SlowCall)) {
	watching.Store(&slowWatch{after: after, tell: tell})
}

// timed tells of a call that was asked at asked, held its mutex from held, and
// was done at done.
func timed(conn, caller, sql string, asked, held, done time.Time) {
	w := watching.Load()
	if w == nil {
		return
	}
	waited, ran := held.Sub(asked), done.Sub(held)
	if waited < w.after && ran < w.after {
		return
	}
	w.tell(SlowCall{Conn: conn, Caller: caller, SQL: sql, Waited: waited, Ran: ran, Asked: asked,
		CalledBy: calledBy(outsideDriver())})
}

// 「[Opus 5.5] timedTx tells of a transaction that held the write connection from」
// 「[Opus 5.5] tx.held to done.」
func timedTx(caller, sql string, tx *txHold, done time.Time) {
	w := watching.Load()
	if w == nil {
		return
	}
	ran := done.Sub(tx.held)
	if ran < w.after {
		return
	}
	w.tell(SlowCall{Conn: "write", Caller: caller, SQL: sql, Ran: ran, Asked: tx.held,
		BegunBy: calledBy(tx.begunBy), Statements: tx.statements, InStatements: tx.inStatements})
}

// 「[Opus 5.5] txHold is what a transaction is told with.」
type txHold struct {
	held         time.Time
	begunBy      []uintptr
	statements   int
	inStatements time.Duration
}

// 「[Opus 5.5] ran counts a statement that ran inside the transaction from held to done.」
func (t *txHold) ran(held, done time.Time) {
	t.statements++
	t.inStatements += done.Sub(held)
}

// 「[Opus 5.5] driverPackage is this package's function prefix, as the stack names it.」
var driverPackage = func() string {
	name := runtime.FuncForPC(reflect.ValueOf(namesThisPackage).Pointer()).Name()
	return strings.TrimSuffix(name, "namesThisPackage")
}()

// namesThisPackage is a function of this package and nothing else.
func namesThisPackage() {}

// callerFrames is how many frames a caller is said with: a store's own helper
// is the nearest, and who called the helper is what is asked.
const callerFrames = 5

// outsideDriver is the stack of a call into this driver, as program counters:
// read cheaply, named only when the call is told.
func outsideDriver() []uintptr {
	var pcs [64]uintptr
	n := runtime.Callers(3, pcs[:])
	return append([]uintptr(nil), pcs[:n]...)
}

// calledBy names a stack outside database/sql and this driver: up to
// callerFrames of "function file:line", nearest first, joined by " < ".
func calledBy(pcs []uintptr) string {
	return framesOutside(pcs, "database/sql.", driverPackage)
}

// framesOutside names the frames of pcs whose function is in none of inside.
func framesOutside(pcs []uintptr, inside ...string) string {
	said := make([]string, 0, callerFrames)
	frames := runtime.CallersFrames(pcs)
	for len(said) < callerFrames {
		f, more := frames.Next()
		ours := f.Function == ""
		for _, prefix := range inside {
			if strings.HasPrefix(f.Function, prefix) {
				ours = true
				break
			}
		}
		if !ours {
			said = append(said, fmt.Sprintf("%s %s:%d", f.Function, filepath.Base(f.File), f.Line))
		}
		if !more {
			break
		}
	}
	return strings.Join(said, " < ")
}
