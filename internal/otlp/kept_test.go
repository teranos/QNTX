package otlp

import (
	"testing"
	"time"
)

// "at its current rate we will lose sentry again because of our usage of it,"
//
// 「[Opus 5.5] A span the node alone measured is kept with a trace of its own, and nothing else」
// 「[Opus 5.5] gets it: no provider was started here, so no processor could have.」
func TestASpanTheNodeMeasuredIsKeptWithATraceOfItsOwn(t *testing.T) {
	TakeKept()
	at := time.Date(2026, 12, 12, 20, 41, 17, 0, time.UTC)
	KeepOwn(Ended{Name: "store write", Kind: "internal", Started: at, Ended: at.Add(22 * time.Second), Status: "Unset",
		Attributes: map[string]any{"qntx.store.waited_ns": int64(22 * time.Second)}})
	KeepOwn(Ended{Name: "checkpoint PASSIVE", Kind: "internal", Started: at, Ended: at.Add(time.Second), Status: "Unset"})

	taken, missed := TakeKept()
	if missed != 0 || len(taken) != 2 {
		t.Fatalf("took %d with %d missed, want the 2 kept", len(taken), missed)
	}
	if len(taken[0].TraceID) != 32 || len(taken[0].SpanID) != 16 || taken[0].ParentSpanID != "" {
		t.Errorf("the span is kept as trace %q span %q parent %q", taken[0].TraceID, taken[0].SpanID, taken[0].ParentSpanID)
	}
	if taken[0].TraceID == taken[1].TraceID {
		t.Errorf("two spans the node measured share trace %s", taken[0].TraceID)
	}
	if took := taken[0].Ended.Sub(taken[0].Started); took != 22*time.Second {
		t.Errorf("the span is kept as taking %s, want 22s", took)
	}
}
