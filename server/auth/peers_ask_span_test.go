package auth

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/overnats"
	errors "github.com/teranos/sacred-error"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// "what kind of observability do we have over NATS ?"
//
// "like spans or measures or anything"
//
// 「[Opus 5.6] Every ask of a peer is one span and one measure, which say the way it went: over NATS,」
// 「[Opus 5.6] over HTTP when the peer is not there, and failed when it broke. What the person asked is in」
// 「[Opus 5.6] neither.」
func TestAnAskOfAPeerSaysTheWayItWentAndHowItEnded(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(before) })
	reader := sdkmetric.NewManualReader()
	measure.ExportTo(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	t.Cleanup(func() { measure.ExportTo(nil) })

	primary, _, _ := anyPeer(t)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount
	ask := func() sdktrace.ReadOnlySpan {
		primary.AskPeerIn(context.Background(), admitted, primary.Peers()[0], NamespaceDefault(), "/api/notes?place=people", 20*time.Second, 1<<20)
		ended := recorder.Ended()
		return ended[len(ended)-1]
	}
	primary.SetOverNATS(natsThat{answer: overnats.Answer{Status: 200, Body: []byte("a note")}})
	over := ask()
	primary.SetOverNATS(natsThat{err: overnats.ErrNowhere})
	carried := ask()
	primary.SetOverNATS(natsThat{err: errors.New("it broke")})
	broke := ask()
	primary.SetOverNATS(natsThat{answer: overnats.Answer{Status: 200, Body: make([]byte, 1<<20+1)}})
	tooLong := ask()

	for span, way := range map[sdktrace.ReadOnlySpan]string{over: "nats", carried: "http", broke: "nats", tooLong: "nats"} {
		said := attribute.NewSet(span.Attributes()...)
		got, _ := said.Value("network.protocol.name")
		assert.Equal(t, way, got.AsString())
		path, _ := said.Value("url.path")
		assert.Equal(t, "/api/notes", path.AsString())
		assert.NotContains(t, span.Name(), "people")
		assert.NotContains(t, span.Status().Description, "people")
		assert.Equal(t, trace.SpanKindClient, span.SpanKind())
	}
	assert.Equal(t, codes.Error, broke.Status().Code)
	assert.Contains(t, tooLong.Status().Description, "/api/notes with more than")
	assert.NotEqual(t, codes.Error, over.Status().Code)

	var collected metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &collected))
	counted := map[string]uint64{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != measure.PeerAskedTook {
				continue
			}
			for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				way, _ := point.Attributes.Value(measure.AttrWay)
				outcome, _ := point.Attributes.Value(measure.AttrOutcome)
				counted[way.AsString()+" "+outcome.AsString()] += point.Count
			}
		}
	}
	assert.Equal(t, map[string]uint64{"nats answered": 1, "http refused": 1, "nats failed": 2}, counted)
}

type natsThat struct {
	answer overnats.Answer
	err    error
}

func (n natsThat) Ask(context.Context, string, string, string, int64) (overnats.Answer, error) {
	return n.answer, n.err
}
