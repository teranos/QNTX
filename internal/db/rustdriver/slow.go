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

	// "why wont you do you fucking job"
	//
	// 「[Opus 5.5] A transaction held l's write connection up to 86 s and q's 13 to 18 s, told」
	// 「[Opus 5.5] with no caller. It now says the code that began it, and how much of its hold」
	// 「[Opus 5.5] was its own statements; the rest it was held between them.」

	// BegunBy is, for a transaction, the code that began it: its function and
	// line, the first outside database/sql and this driver.
	BegunBy string
	// Statements is how many statements ran inside a transaction.
	Statements int
	// InStatements is the time those statements took.
	InStatements time.Duration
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
	w.tell(SlowCall{Conn: conn, Caller: caller, SQL: sql, Waited: waited, Ran: ran})
}

// timedTx tells of a transaction that held the write connection from
// tx.held to done.
func timedTx(caller, sql string, tx *txHold, done time.Time) {
	w := watching.Load()
	if w == nil {
		return
	}
	ran := done.Sub(tx.held)
	if ran < w.after {
		return
	}
	w.tell(SlowCall{Conn: "write", Caller: caller, SQL: sql, Ran: ran,
		BegunBy: tx.begunBy, Statements: tx.statements, InStatements: tx.inStatements})
}

// txHold is what a transaction is told with.
type txHold struct {
	held         time.Time
	begunBy      string
	statements   int
	inStatements time.Duration
}

// ran counts a statement that ran inside the transaction from held to done.
func (t *txHold) ran(held, done time.Time) {
	t.statements++
	t.inStatements += done.Sub(held)
}

// driverPackage is this package's function prefix, as the stack names it.
var driverPackage = func() string {
	name := runtime.FuncForPC(reflect.ValueOf(timed).Pointer()).Name()
	return strings.TrimSuffix(name, "timed")
}()

// begunBy is the first frame above it whose function is in none of inside:
// "function file:line".
func begunBy(inside ...string) string {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		ours := false
		for _, prefix := range inside {
			if strings.HasPrefix(f.Function, prefix) {
				ours = true
				break
			}
		}
		if !ours && f.Function != "" {
			return fmt.Sprintf("%s %s:%d", f.Function, filepath.Base(f.File), f.Line)
		}
		if !more {
			return ""
		}
	}
}
