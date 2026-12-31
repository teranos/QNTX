package server

import (
	"context"
	"fmt"
	"github.com/teranos/QNTX/plugin"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The log line is what says who a request turned out to be. Middleware hands
// the caller down on a copy of the request, so reading the outer one found
// nothing and every line the branch added to make refusals readable was blank.
func TestAccessLogSeesTheAdmission(t *testing.T) {
	ctx, seen := auth.WithAdmissionSink(httptest.NewRequest(http.MethodGet, "/api/x", nil).Context())

	admitted := auth.Admitted(auth.LevelSuper, auth.NamespaceDefault())
	admitted.Identity = "https://mastodon.example/@tim"

	inner := func(_ http.ResponseWriter, r *http.Request) {
		auth.WithAdmission(r.Context(), admitted)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/x", nil).WithContext(ctx)
	inner(httptest.NewRecorder(), req)

	if seen.Identity != "https://mastodon.example/@tim" {
		t.Fatalf("the sink did not learn the identity: %q", seen.Identity)
	}
	if seen.LevelName() != string(auth.LevelSuper) {
		t.Fatalf("the sink did not learn the level: %q", seen.LevelName())
	}
}

// The sink learns who, and the line says only what level they were. An account
// id on every request reaches every sink the logger has, forever, for nothing.
func TestTheAccessLogNeverCarriesTheIdentity(t *testing.T) {
	core, written := observer.New(zapcore.InfoLevel)
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.New(core).Sugar()}

	admitted := auth.Admitted(auth.LevelSuper)
	admitted.Identity = "google:110106507016968762213"

	// A refusal, because that is the line that gets written, and the one where
	// naming the refused would be the most tempting.
	handler := s.accessLog(func(w http.ResponseWriter, r *http.Request) {
		auth.WithAdmission(r.Context(), admitted)
		w.WriteHeader(http.StatusForbidden)
	})
	handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/x", nil))

	if written.Len() == 0 {
		t.Fatal("the request wrote no line at all")
	}
	// The level has to be there, or this test would pass on a line it never read.
	if got := written.All()[0].ContextMap()["level"]; got != string(auth.LevelSuper) {
		t.Fatalf("level = %v, want %q — the line was not read", got, auth.LevelSuper)
	}
	for _, line := range written.All() {
		for key, value := range line.ContextMap() {
			if key == "identity" {
				t.Errorf("the line carries an identity field: %v", value)
			}
			if said, ok := value.(string); ok && strings.Contains(said, "110106507016968762213") {
				t.Errorf("the account id reached the log under %q: %q", key, said)
			}
		}
	}
}

// A request that never reaches auth has no caller, and the sink says so by
// staying empty rather than by inventing one.
func TestAccessLogSinkIsEmptyWithoutAuth(t *testing.T) {
	_, seen := auth.WithAdmissionSink(httptest.NewRequest(http.MethodGet, "/health", nil).Context())

	if seen.Identity != "" || seen.LevelName() != "" {
		t.Fatalf("an unauthenticated request produced identity=%q level=%q", seen.Identity, seen.LevelName())
	}
}

// A poll that answers 303 every second went well. Pinning this to 200 meant
// /am/statusline wrote a line a second and buried everything else.
func TestAPollWentWellWhateverItAnswers(t *testing.T) {
	if !heartbeatWell(http.StatusSeeOther) {
		t.Fatal("a 303 went well")
	}
	if !heartbeatWell(http.StatusOK) {
		t.Fatal("a 200 went well")
	}
	if heartbeatWell(http.StatusUnauthorized) {
		t.Fatal("a refusal did not go well")
	}
	if heartbeatWell(http.StatusInternalServerError) {
		t.Fatal("a failure did not go well")
	}
}

// A successful poll carries nothing: the answer was known before it was asked.
// So it says itself twice, and then says nothing however long it runs.
func TestASucceedingPollGoesQuietAndStaysQuiet(t *testing.T) {
	var beats heartbeats

	for i := range heartbeatSays {
		if !beats.worthSaying("/am/statusline", true) {
			t.Fatalf("poll %d should have spoken", i+1)
		}
	}
	for i := range 10000 {
		if beats.worthSaying("/am/statusline", true) {
			t.Fatalf("poll %d spoke while nothing had changed", i+heartbeatSays+1)
		}
	}
}

// A poll failing for an hour is one fact, not three thousand. Whatever the
// state, it says itself twice and then holds.
func TestAFailingPollAlsoGoesQuiet(t *testing.T) {
	var beats heartbeats

	for i := range heartbeatSays {
		if !beats.worthSaying("/am/statusline", false) {
			t.Fatalf("failure %d should have spoken", i+1)
		}
	}
	for i := range 10000 {
		if beats.worthSaying("/am/statusline", false) {
			t.Fatalf("failure %d spoke while nothing had changed", i+heartbeatSays+1)
		}
	}
}

// The turn is the news. Breaking speaks, and so does coming back.
func TestATurnAlwaysSpeaks(t *testing.T) {
	var beats heartbeats

	for range 100 {
		beats.worthSaying("/am/statusline", true)
	}
	if !beats.worthSaying("/am/statusline", false) {
		t.Fatal("going from well to failing is worth a line")
	}
	for range 100 {
		beats.worthSaying("/am/statusline", false)
	}
	if !beats.worthSaying("/am/statusline", true) {
		t.Fatal("coming back is worth a line")
	}
}

// One path going quiet does not quiet another.
func TestHeartbeatsAreHeldPerPath(t *testing.T) {
	var beats heartbeats

	for range heartbeatSays {
		beats.worthSaying("/am/statusline", true)
	}
	if beats.worthSaying("/am/statusline", true) {
		t.Fatal("/am/statusline should have gone quiet")
	}
	if !beats.worthSaying("/am/version", true) {
		t.Fatal("a different path has its own count")
	}
}

// A path nobody polls is not thinned at all — the caller checks the list, and
// everything outside it says every request.
func TestOnlyPolledPathsAreThinned(t *testing.T) {
	if !heartbeatPaths["/am/statusline"] {
		t.Fatal("/am/statusline is polled")
	}
	if heartbeatPaths["/auth/user/arrive"] {
		t.Fatal("arriving is not a poll, and is always worth a line")
	}
}

// A ground asks for a comet nobody has built, every few minutes, and is told the
// same each time. That is a state: said twice, and again only when the answer
// changes. A POST that builds one is never a poll.
func TestAGroundAskingForAnUnbuiltCometIsSaidTwiceAndThenQuiet(t *testing.T) {
	core, written := observer.New(zapcore.InfoLevel)
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.New(core).Sugar()}
	status := http.StatusNotFound
	handler := s.accessLog(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })

	ask := func(method, path string) {
		handler(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
	}
	for range 6 {
		ask(http.MethodGet, "/comet/teranos/QNTX/aarch64-darwin/1")
	}
	if got := written.Len(); got != 2 {
		t.Fatalf("six identical refusals wrote %d lines, want 2", got)
	}

	ask(http.MethodGet, "/comet/teranos/QNTX/aarch64-darwin/2")
	if got := written.Len(); got != 3 {
		t.Fatalf("another comet's refusal wrote %d lines in all, want 3", got)
	}

	for range 3 {
		ask(http.MethodPost, "/comet/teranos/QNTX/aarch64-darwin")
	}
	if got := written.Len(); got != 6 {
		t.Fatalf("three refused builds wrote %d lines in all, want 6", got)
	}

	// The same path refused for who is asking is not a ground waiting on a
	// build: it is said every time.
	status = http.StatusForbidden
	for range 3 {
		ask(http.MethodGet, "/comet/teranos/QNTX/aarch64-darwin/1")
	}
	if got := written.Len(); got != 9 {
		t.Fatalf("three 403s on a comet path wrote %d lines in all, want 9", got)
	}
}

// A caller who writes a new comet path every time cannot make the node
// remember each one. Past what is held, a new path is said every time, and the
// ones already held stay quiet.
func TestTheSetOfPollsTheAccessLogHoldsDoesNotGrowWithoutEnd(t *testing.T) {
	var beats heartbeats
	for i := range heartbeatHolds {
		beats.worthSaying(fmt.Sprintf("/comet/o/r/p/%d", i), false)
	}
	for range 3 {
		if !beats.worthSaying("/comet/o/r/p/new", false) {
			t.Fatal("a path past the held set was not said")
		}
	}
	if beats.held != heartbeatHolds {
		t.Fatalf("held %d paths, want %d", beats.held, heartbeatHolds)
	}
	beats.worthSaying("/comet/o/r/p/0", false)
	if beats.worthSaying("/comet/o/r/p/0", false) {
		t.Fatal("a held path that was said twice spoke a third time")
	}
}

// A comet that was refused for who asked, or kept, has changed its answer: a
// 404 after that is said again, however many were said before.
func TestACometAnsweredOtherwiseIsSaidAgainWhenItGoes404Again(t *testing.T) {
	core, written := observer.New(zapcore.InfoLevel)
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.New(core).Sugar()}
	var status int
	handler := s.accessLog(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })

	for i, answer := range []int{http.StatusNotFound, http.StatusNotFound, http.StatusForbidden, http.StatusNotFound, http.StatusNotFound, http.StatusNotFound} {
		status = answer
		handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/comet/teranos/QNTX/aarch64-darwin/1", nil))
		// 404, 404 | 403 | 404, 404 | the sixth is quiet again.
		want := []int{1, 2, 3, 4, 5, 5}[i]
		if got := written.Len(); got != want {
			t.Fatalf("after answer %d (%d) the log holds %d lines, want %d", i+1, answer, got, want)
		}
	}
}

// A path longer than a comet's can be is said every time and not remembered, so
// what the log holds is bounded in bytes as well as in entries.
func TestAPathTooLongToBeAPollIsSaidEveryTimeAndNotHeld(t *testing.T) {
	var beats heartbeats
	long := "/comet/" + strings.Repeat("a", heartbeatPathMax)
	for range 3 {
		if !beats.worthSaying(long, false) {
			t.Fatal("a path too long to be held was not said")
		}
	}
	if beats.held != 0 {
		t.Fatalf("held %d paths, want none", beats.held)
	}
}

// The path of a request is a slice of its request line. What is held must be a
// copy, or one short path keeps the whole line, and its query, in memory.
func TestAHeldPathDoesNotKeepTheRequestLineItCameFrom(t *testing.T) {
	var beats heartbeats
	line := "/comet/o/r/p/1?pad=" + strings.Repeat("x", 4096)
	path := line[:len("/comet/o/r/p/1")]
	beats.worthSaying(path, false)

	beats.seen.Range(func(key, _ any) bool {
		if unsafe.StringData(key.(string)) == unsafe.StringData(path) {
			t.Fatal("the held path shares its bytes with the request line")
		}
		return true
	})
}

// The second poll of a path is backed by another request line. Storing it again
// must not leave that line as the key.
func TestASecondPollOfAHeldPathDoesNotKeepItsRequestLineEither(t *testing.T) {
	var beats heartbeats
	first := "/comet/o/r/p/1?pad=" + strings.Repeat("x", 4096)
	second := "/comet/o/r/p/1?pad=" + strings.Repeat("y", 4096)
	path := first[:len("/comet/o/r/p/1")]
	again := second[:len("/comet/o/r/p/1")]
	beats.worthSaying(path, false)
	beats.worthSaying(again, false)

	beats.seen.Range(func(key, _ any) bool {
		if unsafe.StringData(key.(string)) == unsafe.StringData(again) {
			t.Fatal("the held path is the second request's slice of its request line")
		}
		return true
	})
}

// "Where is all of our spans usage going towards?"
// 「[Sonnet 5.5, Opus 5.5] A poll or a routine job that ended well and quickly is not sent; one that」
// 「[Sonnet 5.5, Opus 5.5] failed or was slow is, and so is every other request, a POST to a polled path among them.」
func TestARoutineSpanIsNotSentAndAFailedOrSlowOneIs(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	tracer := provider.Tracer("test")
	served := func(method, path string, status int, took time.Duration, failed bool) sdktrace.ReadOnlySpan {
		start := time.Now()
		_, span := tracer.Start(context.Background(), method+" "+path, trace.WithSpanKind(trace.SpanKindServer), trace.WithTimestamp(start),
			trace.WithAttributes(attrMethod.String(method), attrPath.String(path), attrStatus.Int(status)))
		if failed {
			span.SetStatus(codes.Error, "failed")
		}
		span.End(trace.WithTimestamp(start.Add(took)))
		ended := recorder.Ended()
		return ended[len(ended)-1]
	}
	peerAsked := func(path string, status int, took time.Duration, failed bool) sdktrace.ReadOnlySpan {
		start := time.Now()
		_, span := tracer.Start(context.Background(), "ask K "+path, trace.WithSpanKind(trace.SpanKindClient), trace.WithTimestamp(start),
			trace.WithAttributes(attrPath.String(path), attrStatus.Int(status)))
		if failed {
			span.SetStatus(codes.Error, "failed")
		}
		span.End(trace.WithTimestamp(start.Add(took)))
		ended := recorder.Ended()
		return ended[len(ended)-1]
	}
	job := func(name string, took time.Duration, failed bool) sdktrace.ReadOnlySpan {
		start := time.Now()
		_, span := tracer.Start(context.Background(), name, trace.WithSpanKind(trace.SpanKindConsumer), trace.WithTimestamp(start))
		if failed {
			span.SetStatus(codes.Error, "failed")
		}
		span.End(trace.WithTimestamp(start.Add(took)))
		ended := recorder.Ended()
		return ended[len(ended)-1]
	}

	for _, routine := range []sdktrace.ReadOnlySpan{
		served(http.MethodGet, "/am/statusline", 200, 20*time.Millisecond, false),
		served(http.MethodGet, "/am/version", 200, time.Millisecond, false),
		served(http.MethodGet, "/api/plugins", 200, time.Millisecond, false),
		served(http.MethodGet, "/api/attestations", 200, time.Millisecond, false),
		served(http.MethodGet, "/comet/teranos/QNTX/aarch64-darwin/1", 404, time.Millisecond, false),
		served(http.MethodHead, "/comet/teranos/QNTX/aarch64-darwin/1", 200, time.Millisecond, false),
		job("process plugin.update", 300*time.Millisecond, false),
		job("process github.forward", 50*time.Millisecond, false),
		peerAsked("/am/statusline", 200, 20*time.Millisecond, false),
	} {
		assert.True(t, RoutineSpan(routine), "%s was sent", routine.Name())
	}
	for _, sent := range []sdktrace.ReadOnlySpan{
		served(http.MethodGet, "/am/statusline", 500, 20*time.Millisecond, true),
		served(http.MethodGet, "/am/statusline", 200, 3*time.Second, false),
		served(http.MethodGet, "/api/collected", 200, time.Millisecond, false),
		served(http.MethodGet, "/api/attestations", 200, 2*time.Second, false),
		served(http.MethodGet, "/api/attestations", 500, time.Millisecond, true),
		served(http.MethodPost, "/comet/teranos/QNTX/aarch64-darwin", 200, time.Millisecond, false),
		served(http.MethodPost, "/api/plugins", 200, time.Millisecond, false),
		job("process plugin.update", 300*time.Millisecond, true),
		job("process github.forward", 2*time.Second, false),
		job("process vault.sync", time.Millisecond, false),
		peerAsked("/am/statusline", 0, 20*time.Millisecond, true),
		peerAsked("/am/statusline", 500, 20*time.Millisecond, false),
		peerAsked("/api/notes", 200, 20*time.Millisecond, false),
	} {
		assert.False(t, RoutineSpan(sent), "%s was dropped", sent.Name())
	}
}

// "isn't there something more intelligent we can do where we just do like a very low sampling?"
// "the refusals you want to keep, right? You don't want to lose the refusals."
// 「[Opus 5.6] A peer's ask for its lines or its roots, answered well and quickly, is sent once in a」
// 「[Opus 5.6] thousand. One refused, failed or slow is sent whatever its trace is.」
func TestAPeersStandingAskIsSentOnceInAThousandUnlessItWentWrong(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test")
	asked := func(method, path string, status int, took time.Duration, failed bool) sdktrace.ReadOnlySpan {
		start := time.Now()
		_, span := tracer.Start(context.Background(), method+" "+path, trace.WithSpanKind(trace.SpanKindServer), trace.WithTimestamp(start),
			trace.WithAttributes(attrMethod.String(method), attrPath.String(path), attrStatus.Int(status)))
		if failed {
			span.SetStatus(codes.Error, "failed")
		}
		span.End(trace.WithTimestamp(start.Add(took)))
		ended := recorder.Ended()
		recorder.Reset()
		return ended[len(ended)-1]
	}

	const asks = 50_000
	for _, path := range []string{"/auth/lines/served", "/laye/roots"} {
		sent := 0
		for range asks {
			if !RoutineSpan(asked(http.MethodPost, path, 200, time.Millisecond, false)) {
				sent++
			}
		}
		// 「[Opus 5.6] 50 are expected of 50,000; either bound is over five standard deviations away.」
		assert.Greater(t, sent, 10, path)
		assert.Less(t, sent, 100, path)

		// 「[Opus 5.6] 200 of each: a rule that let the share decide would drop nearly all of them.」
		for range 200 {
			assert.False(t, RoutineSpan(asked(http.MethodPost, path, 401, time.Millisecond, false)), "%s refused was dropped", path)
			assert.False(t, RoutineSpan(asked(http.MethodPost, path, 404, time.Millisecond, false)), "%s not found was dropped", path)
			assert.False(t, RoutineSpan(asked(http.MethodPost, path, 500, time.Millisecond, true)), "%s failed was dropped", path)
			assert.False(t, RoutineSpan(asked(http.MethodPost, path, 200, routineWithin, false)), "%s slow was dropped", path)
			assert.False(t, RoutineSpan(asked(http.MethodGet, path, 405, time.Millisecond, false)), "%s by GET was dropped", path)
		}
	}
}

// "for this logline we aren't really saying anything"
// 「[Opus 5.5] A refusal is one line: the access line, with the request, and with the why the」
// 「[Opus 5.5] line that said no made of it. Not where it was said: the record has that, by id.」
func TestARefusalIsSaidOnceWithItsRequestAndItsWhy(t *testing.T) {
	core, written := observer.New(zapcore.DebugLevel)
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.New(core).Sugar()}

	made := answering.With("peer", errors.WithDetail(errors.New("K did not answer"), "dial tcp 10.88.0.2:8770: connect: connection refused"), http.StatusBadGateway)
	handler := s.accessLog(func(w http.ResponseWriter, r *http.Request) {
		answering.Hold(r.Context(), made)
		w.WriteHeader(http.StatusBadGateway)
	})
	handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/n/K/api/files/", nil))

	if written.Len() != 1 {
		t.Fatalf("a refusal wrote %d lines, want 1: %v", written.Len(), written.All())
	}
	line := written.All()[0]
	assert.Equal(t, "http GET /n/K/api/files/ 502", line.Message)
	said := line.ContextMap()
	assert.Equal(t, "K did not answer", said["error"])
	assert.Equal(t, "dial tcp 10.88.0.2:8770: connect: connection refused", said["why"])
	assert.Equal(t, made.ID(), said["error_id"])
	assert.NotContains(t, said, "location")
}

// 「[Opus 5.5] A refusal nothing held says what the access line always said, and nothing more.」
func TestARefusalNothingHeldSaysNoWhy(t *testing.T) {
	core, written := observer.New(zapcore.DebugLevel)
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.New(core).Sugar()}
	handler := s.accessLog(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/x", nil))

	if written.Len() != 1 {
		t.Fatalf("wrote %d lines, want 1", written.Len())
	}
	for _, key := range []string{"error", "why", "error_id"} {
		assert.NotContains(t, written.All()[0].ContextMap(), key)
	}
}
