package wasm

import (
	"context"
	"runtime"
	"testing"
	"time"
)

// 「[Opus 5.5] spins is a module with one export, spin(i64): a loop that counts its argument」
// 「[Opus 5.5] down to nothing, and rests by the node's function each time round.」
var spins = []byte{
	0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00,
	0x01, 0x08, 0x02, 0x60, 0x00, 0x00, 0x60, 0x01, 0x7e, 0x00, // types: () -> (), (i64) -> ()
	0x02, 0x0d, 0x01, 0x04, 'n', 'o', 'd', 'e', 0x04, 'r', 'e', 's', 't', 0x00, 0x00, // import node.rest
	0x03, 0x02, 0x01, 0x01, // one function, (i64) -> ()
	0x07, 0x08, 0x01, 0x04, 's', 'p', 'i', 'n', 0x00, 0x01, // export "spin"
	0x0a, 0x15, 0x01, 0x13, 0x00, // code
	0x03, 0x40, // loop
	0x10, 0x00, // call rest
	0x20, 0x00, 0x42, 0x01, 0x7d, 0x22, 0x00, // local.tee 0 (local.get 0 - 1)
	0x42, 0x00, 0x52, // != 0
	0x0d, 0x00, // br_if 0
	0x0b, 0x0b,
}

// "no, nothing matters in comparison to healhy k, to k up"
//
// 「[Opus 5.5] On k one call into a module stood the whole node still for 84 s on 2026-12-19:」
// 「[Opus 5.5] Go cannot interrupt a module's machine code, so a garbage collection waited for」
// 「[Opus 5.5] the call to end, and every goroutine waited for the collection.」
func TestTheNodeGoesOnWhileAModuleRuns(t *testing.T) {
	engine, err := NewEngine(spins, "spins")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	spin := engine.mod.ExportedFunction("spin")

	ran := func(times uint64) time.Duration {
		began := time.Now()
		if _, err := spin.Call(context.Background(), times); err != nil {
			t.Error(err)
		}
		return time.Since(began)
	}
	times := uint64(1 << 20)
	for ran(times) < 500*time.Millisecond {
		times *= 2
	}

	done := make(chan time.Duration, 1)
	go func() { done <- ran(times) }()
	time.Sleep(50 * time.Millisecond)
	began := time.Now()
	runtime.GC()
	collected := time.Since(began)
	select {
	case call := <-done:
		t.Fatalf("a collection asked for during a call of %s was only done after it, %s later", call, collected)
	default:
	}
	call := <-done
	t.Logf("a collection took %s in a call of %s", collected, call)
}
