package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/otlp"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

func spansServer(t *testing.T) *QNTXServer {
	otlp.TakeKept()
	return &QNTXServer{nodeDB: qntxtest.CreateTestDB(t), logger: zap.NewNop().Sugar()}
}

// 「[Opus 5.5] A tracer that hands its spans to the node's own processor and to nothing else: no endpoint, no Sentry.」
func keepingTracer(t *testing.T) trace.Tracer {
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(otlp.Keeping()))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	return provider.Tracer("spans_kept_test")
}

func readSpans(t *testing.T, s *QNTXServer, query string) []spanKept {
	listed := httptest.NewRecorder()
	s.HandleSpans(listed, httptest.NewRequest(http.MethodGet, spansPath+query, nil))
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	var read struct {
		Spans []spanKept `json:"spans"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	return read.Spans
}

// "just make it so we also keep spans for some time in qntx"
// 「[Opus 5.5] A span the node ends, with no endpoint and no Sentry, is read back from /api/spans:」
// 「[Opus 5.5] its trace, its parent, how long it took and how it ended.」
func TestASpanTheNodeEndedIsReadBackWithHowLongItTook(t *testing.T) {
	s := spansServer(t)
	tracer := keepingTracer(t)
	start := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	ctx, request := tracer.Start(context.Background(), "GET /api/errors",
		trace.WithSpanKind(trace.SpanKindServer), trace.WithTimestamp(start),
		trace.WithAttributes(attribute.Int("http.response.status_code", 200)))
	_, store := tracer.Start(ctx, "store.read", trace.WithTimestamp(start.Add(time.Millisecond)))
	store.SetStatus(codes.Error, "the store was slow")
	store.End(trace.WithTimestamp(start.Add(1201 * time.Millisecond)))
	request.End(trace.WithTimestamp(start.Add(1250 * time.Millisecond)))

	s.writeSpansOnce(context.Background(), start.Add(2*time.Second))
	spans := readSpans(t, s, "")
	require.Len(t, spans, 2)
	byName := map[string]spanKept{}
	for _, span := range spans {
		byName[span.Name] = span
	}
	served, read := byName["GET /api/errors"], byName["store.read"]
	assert.Equal(t, int64(1250*time.Millisecond), served.TookNs)
	assert.Equal(t, "server", served.Kind)
	assert.Equal(t, "", served.ParentSpanID)
	assert.JSONEq(t, `{"http.response.status_code": 200}`, string(served.Attributes))
	assert.Equal(t, int64(1200*time.Millisecond), read.TookNs)
	assert.Equal(t, served.SpanID, read.ParentSpanID)
	assert.Equal(t, served.TraceID, read.TraceID)
	assert.Equal(t, "Error", read.Status)
	assert.Equal(t, "the store was slow", read.StatusMessage)

	whole := readSpans(t, s, "?trace="+served.TraceID)
	require.Len(t, whole, 2)
	assert.Equal(t, "GET /api/errors", whole[0].Name, "a trace reads in the order its spans started")
}

// "for some time"
// 「[Opus 5.5] A row goes seven days after its span ended, and DELETE empties the table.」
func TestASpanGoesSevenDaysAfterItEndedAndDeleteEmptiesThem(t *testing.T) {
	s := spansServer(t)
	tracer := keepingTracer(t)
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()

	_, old := tracer.Start(ctx, "old", trace.WithTimestamp(at))
	old.End(trace.WithTimestamp(at.Add(time.Second)))
	s.writeSpansOnce(ctx, at.Add(time.Minute))
	_, recent := tracer.Start(ctx, "recent", trace.WithTimestamp(at.Add(spansKeptFor-time.Minute)))
	recent.End(trace.WithTimestamp(at.Add(spansKeptFor)))
	s.writeSpansOnce(ctx, at.Add(spansKeptFor))
	assert.Len(t, readSpans(t, s, ""), 2)

	s.writeSpansOnce(ctx, at.Add(spansKeptFor+2*time.Second))
	left := readSpans(t, s, "")
	require.Len(t, left, 1, "the one that ended over seven days ago is gone")
	assert.Equal(t, "recent", left[0].Name)

	emptied := httptest.NewRecorder()
	s.HandleSpans(emptied, httptest.NewRequest(http.MethodDelete, spansPath, nil))
	require.Equal(t, http.StatusOK, emptied.Code)
	assert.JSONEq(t, `{"deleted": 1}`, emptied.Body.String())
	assert.Empty(t, readSpans(t, s, ""))
}

// "make sure QNTX can boot under a minute"
// 「[Opus 5.6] A span is written to the file the spans have, not to the operational store. What that still」
// 「[Opus 5.6] holds is read with it, and goes when its seven days are over.」
func TestSpansStandInAFileOfTheirOwn(t *testing.T) {
	s := spansServer(t)
	at := time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
	span := func(id, name string, ended time.Time) otlp.Ended {
		return otlp.Ended{TraceID: "t", SpanID: id, Name: name, Started: ended.Add(-time.Second), Ended: ended}
	}
	require.NoError(t, writeSpans(context.Background(), s.nodeDB, []otlp.Ended{span("1", "before", at)}))

	file := &checkpointed{}
	s.SetSpansFile(&SpansFile{DB: qntxtest.CreateTestDB(t), WALCheckpointer: file, Close: func() error { file.closed = true; return nil }})
	require.NoError(t, writeSpans(context.Background(), s.spansIn(), []otlp.Ended{span("2", "after", at.Add(time.Minute))}))
	otlp.KeepOwn(span("", "the minute's", at.Add(2*time.Minute)))
	s.writeSpansOnce(context.Background(), at.Add(3*time.Minute))

	var inStore int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT count(*) FROM spans_kept`).Scan(&inStore))
	assert.Equal(t, 1, inStore, "the operational store got no span more")
	assert.Equal(t, 1, file.times, "the file's log is written in with each write")

	names := func(spans []spanKept) (names []string) {
		for _, span := range spans {
			names = append(names, span.Name)
		}
		return names
	}
	assert.Equal(t, []string{"the minute's", "after", "before"}, names(readSpans(t, s, "")), "the latest first")
	assert.Equal(t, []string{"before", "after"}, names(readSpans(t, s, "?trace=t")), "a trace as it went")

	require.NoError(t, writeSpans(context.Background(), s.nodeDB, []otlp.Ended{span("3", "before the file was open", at.Add(90*time.Second))}))
	assert.Equal(t, []string{"the minute's", "before the file was open", "after", "before"}, names(readSpans(t, s, "")), "wherever it stands")

	s.writeSpansOnce(context.Background(), at.Add(spansKeptFor+30*time.Second))
	assert.Equal(t, []string{"the minute's", "before the file was open", "after"}, names(readSpans(t, s, "")), "the store's goes once its time is over")

	s.closeSpans()
	assert.True(t, file.closed)
}

// 「[Opus 5.6] checkpointed counts how often the file's log was written in.」
type checkpointed struct {
	times  int
	closed bool
}

func (c *checkpointed) WALCheckpoint(int64) (busy, walPages, checkpointedPages int, err error) {
	c.times++
	return 0, 0, 0, nil
}

// "no, nothing matters in comparison to healhy k, to k up"
// 「[Opus 5.5] Each span is a save of its own: what was written before a span the store refuses stays written,」
// 「[Opus 5.5] as it would not in one transaction, and the error says which and after how many.」
func TestEachSpanIsASaveOfItsOwn(t *testing.T) {
	s := spansServer(t)
	_, err := s.nodeDB.Exec(`CREATE TRIGGER refuses BEFORE INSERT ON spans_kept WHEN NEW.name = 'refused' BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`)
	require.NoError(t, err)
	at := time.Date(2026, 12, 19, 0, 18, 50, 0, time.UTC)
	span := func(id, name string) otlp.Ended {
		return otlp.Ended{TraceID: "t", SpanID: id, Name: name, Started: at, Ended: at.Add(time.Second)}
	}

	err = writeSpans(context.Background(), s.nodeDB, []otlp.Ended{span("1", "first"), span("2", "refused")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "after 1 of 2 were written")
	left := readSpans(t, s, "")
	require.Len(t, left, 1)
	assert.Equal(t, "first", left[0].Name)
}
