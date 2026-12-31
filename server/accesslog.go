package server

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// statusRecorder remembers what was written, because a 502 nobody recorded is
// a 502 found by hand.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
	start  time.Time
	said   bool
}

// 「[Opus 5.5] sayTook writes how long the node took before it began answering, once, while the」
// 「[Opus 5.5] headers can still be written: Server-Timing, which a browser's fetch can read.」
func (r *statusRecorder) sayTook() {
	if r.said {
		return
	}
	r.said = true
	r.ResponseWriter.Header().Set("Server-Timing", "node;dur="+strconv.FormatFloat(float64(time.Since(r.start))/float64(time.Millisecond), 'f', 1, 64))
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.sayTook()
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.sayTook()
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Hijack lets a WebSocket upgrade through. Without this the recorder is not a
// Hijacker and every upgrade fails, which is a loud way to learn about wrapping.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("the underlying ResponseWriter cannot be hijacked")
	}
	return hijacker.Hijack()
}

// Flush passes through for streaming handlers.
func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Paths a client is expected to poll hard and continuously. The version is
// asked for on purpose and often, and that is not a fault to be recorded.
var heartbeatPaths = map[string]bool{
	"/am/version":    true,
	"/api/plugins":   true,
	"/am/statusline": true,
}

// polled is whether this request is a poll, by what it asks and what it was
// told. A ground asks for its comet again and again until one is kept, and is
// told 404 each time; the path carries the comet's hash, so no fixed list names
// it. Only that answer is a poll: a 403 or a 429 on the same path is a refusal
// and is said every time, and a POST that builds one is never one.
func polled(r *http.Request, status int) bool {
	if heartbeatPaths[r.URL.Path] {
		return true
	}
	return asksForComet(r) && status == http.StatusNotFound
}

// 「[Sonnet 5.5, Opus 5.5] RoutineSpan is whether an ended span is routine, and so not sent: a poll a」
// 「[Sonnet 5.5, Opus 5.5] client asks for on purpose (the version, plugins and statusline, or a ground」
// 「[Sonnet 5.5, Opus 5.5] reading its comet), or a plugin update or a forward the worker ran, that」
// 「[Sonnet 5.5, Opus 5.5] ended well and within a second. Those were most of the spans the node」
// 「[Sonnet 5.5, Opus 5.5] shipped in a week. One that failed, or was slow, is sent: that is when」
// 「[Sonnet 5.5, Opus 5.5] someone asks Sentry about it. Only the reading is a poll: a POST to the same」
// 「[Sonnet 5.5, Opus 5.5] path, which adds a plugin or builds a comet, is a request.」
func RoutineSpan(s sdktrace.ReadOnlySpan) bool {
	if s.Status().Code == codes.Error || s.EndTime().Sub(s.StartTime()) >= routineWithin {
		return false
	}
	switch s.SpanKind() {
	case trace.SpanKindServer:
		var method, path string
		var status int64
		for _, kv := range s.Attributes() {
			switch kv.Key {
			case attrMethod:
				method = kv.Value.AsString()
			case attrPath:
				path = kv.Value.AsString()
			case attrStatus:
				status = kv.Value.AsInt64()
			}
		}
		if method == http.MethodPost && status == http.StatusOK && peerAsks[path] {
			return !oneInAThousand(s.SpanContext().TraceID())
		}
		if status >= http.StatusInternalServerError || (method != http.MethodGet && method != http.MethodHead) {
			return false
		}
		return heartbeatPaths[path] || polledReads[path] || strings.HasPrefix(path, "/comet/")
	case trace.SpanKindConsumer:
		return routineJobs[s.Name()]
	case trace.SpanKindClient:
		// 「[Opus 5.6] A peer asked for a poll's sake is as routine as the poll.」
		isRoutine := false
		for _, kv := range s.Attributes() {
			switch kv.Key {
			case attrPath:
				isRoutine = heartbeatPaths[kv.Value.AsString()]
			case attrStatus:
				if kv.Value.AsInt64() >= http.StatusInternalServerError {
					return false
				}
			}
		}
		return isRoutine
	}
	return false
}

// "Optimise efficiency, throughput, performance, stability, dependability."
//
// 「[Opus 5.5] polledReads are reads a client polls on purpose that still each get an access line: ramen」
// 「[Opus 5.5] asks /api/attestations every second and every two, and reads those lines for what took long.」
// 「[Opus 5.5] As spans, kept one save each, they were all of what T wrote at rest: 1,954 of its newest」
// 「[Opus 5.5] 2,000 spans, 4,016 KiB in 30 s (2026-12-22).」
var polledReads = map[string]bool{"/api/attestations": true}

// "isn't there something more intelligent we can do where we just do like a very low sampling?"
// "the refusals you want to keep, right? You don't want to lose the refusals."
// "a generous fixed bar plus alerting on the P95 metric where it drifts"
//
// 「[Opus 5.6] peerAsks are what every peer asks its primary by POST each 30 s, for its lines and for」
// 「[Opus 5.6] the roots (auth.LinesEvery, auth.RootsEvery): 44.7% of the spans Sentry was sent」
// 「[Opus 5.6] (2026-12-30). One answered 200 within routineWithin is routine, and one in a thousand of」
// 「[Opus 5.6] those is sent all the same. A refusal, a failure or a slow one is always sent.」
// 「[Opus 5.6] measure.HTTPTook counts every one, by route and status.」
var peerAsks = map[string]bool{"/auth/lines/served": true, "/laye/roots": true}

// 「[Opus 5.6] oneInAThousand is OpenTelemetry's own ratio sampler, asked once the span ended. It goes」
// 「[Opus 5.6] by the trace's id, so every processor says the same of one span.」
func oneInAThousand(id trace.TraceID) bool {
	return aThousandth.ShouldSample(sdktrace.SamplingParameters{ParentContext: context.Background(), TraceID: id}).Decision == sdktrace.RecordAndSample
}

var aThousandth = sdktrace.TraceIDRatioBased(0.001)

// 「[Sonnet 5.5, Opus 5.5] The attributes otelhttp names a server span's request and answer by.」
const (
	attrMethod attribute.Key = "http.request.method"
	attrPath   attribute.Key = "url.path"
	attrStatus attribute.Key = "http.response.status_code"
)

// 「[Sonnet 5.5, Opus 5.5] routineWithin is how long a routine span may take and still be routine.」
const routineWithin = time.Second

// 「[Sonnet 5.5, Opus 5.5] routineJobs are the jobs the worker runs most, by their span's name.」
var routineJobs = map[string]bool{"process plugin.update": true, "process github.forward": true}

// asksForComet is a GET or HEAD under /comet/: a ground reading, not a build.
func asksForComet(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/comet/") && (r.Method == http.MethodGet || r.Method == http.MethodHead)
}

// Whether this poll went well: it answered. How long it took is not the
// state; a quick endpoint crossing a latency line and back was a turn each way.

// Any status short of 400, not 200 alone: /am/statusline answers 303 every time,
// so pinning this to 200 quieted nothing and buried every other line.
func heartbeatWell(status int) bool {
	return status < http.StatusBadRequest
}

// How many lines one state is worth before it stops being news. Two and not
// one, because a single line is easy to miss and easy to lose to a restart.
const heartbeatSays = 2

// What a path last answered, and how much has been said about it.
type heartbeatState struct {
	well bool
	said int
}

// A state is not worth saying; a change is.

// A poll that succeeds carries nothing — the answer was known before it was
// asked, which is why it is asked. A poll failing for an hour is one fact and
// not three thousand. So each run says itself twice and then goes quiet.
type heartbeats struct {
	seen sync.Map // path -> heartbeatState
	mu   sync.Mutex
	held int
}

// How many paths are remembered. A comet's path carries whatever a caller
// writes, so the set is not the three fixed polls and cannot be left to grow.
// Past it a new path is said every time, as every path was before polls were
// remembered.
const heartbeatHolds = 1024

// How long a remembered path can be. The count above bounds the entries and
// this bounds each one, so the set cannot hold more than a few hundred
// kilobytes whatever a caller writes. A comet's path is a few dozen bytes.
const heartbeatPathMax = 256

// worthSaying reports whether this poll is a change worth a line.
// forget drops what was said about a path, so the next answer is news again.
// A comet answered otherwise than 404 has changed, and a 404 after that is said.
func (h *heartbeats) forget(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, seen := h.seen.LoadAndDelete(path); seen {
		h.held--
	}
}

func (h *heartbeats) worthSaying(path string, well bool) bool {
	// Read and write as one: two polls landing together would each see the
	// same count and each decide it was the one to speak.
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(path) > heartbeatPathMax {
		return true
	}
	state := heartbeatState{well: well}
	last, seen := h.seen.Load(path)
	if !seen && h.held >= heartbeatHolds {
		return true
	}
	if seen {
		// A different answer resets the count, which is what makes a change
		// always said and a state never.
		if was, ok := last.(heartbeatState); ok && was.well == well {
			state.said = was.said
		}
	}
	if state.said >= heartbeatSays {
		return false
	}
	state.said++
	if !seen {
		h.held++
	}
	// A path with nothing escaped in it is a slice of the request line, and held
	// as a key it keeps the whole line, query and all, alive. Stored again, an
	// equal key replaces the one held, so every store is of a copy.
	h.seen.Store(strings.Clone(path), state)
	return true
}

// accessLog records every request that reaches the node: who, what, the answer
// and how long it took. It runs outermost, so a refusal by any middleware below
// is recorded too — a 429 and a 403 are the two things worth seeing first.
func (s *QNTXServer) accessLog(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// 200 is what net/http writes when a handler never calls WriteHeader.
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK, start: start}

		// Middleware passes the admission down on a copy of the request, so the
		// one this layer holds never learns it. The sink is where it is written.
		ctx, seen := auth.WithAdmissionSink(r.Context())
		ctx, said := withRefusalSaid(ctx)
		ctx, held := answering.WithHeld(ctx)
		next(recorder, r.WithContext(withStarted(ctx, start)))

		took := time.Since(start)
		measure.Took(measure.HTTPTook, took,
			measure.String(measure.AttrRoute, r.Pattern),
			measure.String(measure.AttrStatus, strconv.Itoa(recorder.status)))
		// Counted before the heartbeat check, or the row would report only the
		// refusals that were also worth a log line.
		s.answers.note(recorder.status)
		if asksForComet(r) && recorder.status != http.StatusNotFound {
			s.heartbeats.forget(r.URL.Path)
		}

		// A refusal Sentry is told of is said there, bounded, and not again here.
		if said.Load() {
			return
		}

		// 「[Sonnet 5.5] A node asked for a credential it does not serve answers 404 each time」
		// 「[Sonnet 5.5] by design: that is the caller's fallback, not the node's fault.」
		if r.URL.Path == "/api/github/credential" && recorder.status == http.StatusNotFound {
			return
		}

		// A polled path says something when its answer turns, and nothing while
		// it stays the same.
		if polled(r, recorder.status) {
			if !s.heartbeats.worthSaying(r.URL.Path, heartbeatWell(recorder.status)) {
				return
			}
		} else if recorder.status < http.StatusBadRequest {
			// Every other path says only what went wrong. A request answered
			// well is the node working, which the count above already holds; as
			// a line it was most of what the node wrote and none of what anyone
			// read.
			return
		}

		// The method, path and status are the message, so identical requests
		// group into one line with a count in the log view rather than a wall of
		// "http". The same three stay as fields below, for filtering.
		//
		// The level and not the identity. Who was admitted is attested into the
		// system namespace (ADR-030), where it is one record of one admission —
		// not a provider account id on every request the node ever answers.
		fields := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"bytes", recorder.bytes,
			"took_ms", took.Milliseconds(),
			"ip", clientIP(r),
			"level", seen.LevelName(),
			"user_agent", r.UserAgent(),
		}
		// 「[Opus 5.5] Why the request was answered no is the Error the line that said no made, held」
		// 「[Opus 5.5] for this request (answering.Held): its title, its why, and its id in the node's」
		// 「[Opus 5.5] own record of its errors. Not where it was said: that is in the record by the id.」
		if made, any := held.Made(); any {
			fields = append(fields, "error", made.Title(), "why", made.Why(), "error_id", made.ID())
		}
		s.logger.Infow(fmt.Sprintf("http %s %s %d", r.Method, r.URL.Path, recorder.status), fields...)
	}
}
