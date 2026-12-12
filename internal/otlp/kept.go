package otlp

// "what i want is for qntx to be better owner of timing based metrics as well, spans"
// "just make it so we also keep spans for some time in qntx"
// "just like how we keep errors"
//
// 「[Opus 5.5] Keeping is the processor every span the node ends goes through to be kept by the node」
// 「[Opus 5.5] itself. It holds what ended until the node takes it (server/spans_kept.go). It is」
// 「[Opus 5.5] handed to Start beside any other, so the node has spans with no endpoint and no Sentry.」

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// 「[Opus 5.5] spansHeld is how many ended spans wait to be taken. Past it, one more is counted missed.」
const spansHeld = 8192

// 「[Opus 5.5] Ended is one span as the node keeps it, in OpenTelemetry's own words.」
type Ended struct {
	TraceID, SpanID, ParentSpanID string
	Name, Kind                    string
	Started, Ended                time.Time
	Status, StatusMessage         string
	Attributes                    map[string]any
}

// 「[Opus 5.5] keeping holds what ended since the last take.」
type keeping struct {
	mu     sync.Mutex
	ended  []Ended
	missed int
}

var kept = &keeping{}

// 「[Opus 5.5] Keeping is the node's own span processor.」
func Keeping() sdktrace.SpanProcessor { return kept }

// 「[Opus 5.5] TakeKept hands over what ended, and how many were missed, since the last take.」
func TakeKept() ([]Ended, int) {
	kept.mu.Lock()
	defer kept.mu.Unlock()
	taken, missed := kept.ended, kept.missed
	kept.ended, kept.missed = nil, 0
	return taken, missed
}

func (k *keeping) OnStart(context.Context, sdktrace.ReadWriteSpan) {}

func (k *keeping) OnEnd(s sdktrace.ReadOnlySpan) {
	said := s.SpanContext()
	attributes := make(map[string]any, len(s.Attributes()))
	for _, attr := range s.Attributes() {
		attributes[string(attr.Key)] = attr.Value.AsInterface()
	}
	var parent string
	if s.Parent().HasSpanID() {
		parent = s.Parent().SpanID().String()
	}
	ended := Ended{
		TraceID:       said.TraceID().String(),
		SpanID:        said.SpanID().String(),
		ParentSpanID:  parent,
		Name:          s.Name(),
		Kind:          s.SpanKind().String(),
		Started:       s.StartTime(),
		Ended:         s.EndTime(),
		Status:        s.Status().Code.String(),
		StatusMessage: s.Status().Description,
		Attributes:    attributes,
	}
	k.keep(ended)
}

func (k *keeping) keep(ended Ended) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.ended) >= spansHeld {
		k.missed++
		return
	}
	k.ended = append(k.ended, ended)
}

// "at its current rate we will lose sentry again because of our usage of it,"
//
// 「[Opus 5.5] KeepOwn keeps a span the node alone measured, with a trace of its own: it goes to」
// 「[Opus 5.5] no processor, so not to Sentry. Its TraceID and SpanID are made here.」
func KeepOwn(ended Ended) {
	ended.TraceID, ended.SpanID = randomHex(16), randomHex(8)
	kept.keep(ended)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (k *keeping) Shutdown(context.Context) error   { return nil }
func (k *keeping) ForceFlush(context.Context) error { return nil }
