package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/plugin"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/zap"
)

// 「[Opus 5.5] The phone waited 5987ms on who answers and the node kept no number of it: every」
// 「[Opus 5.5] request is timed by the access log, by the route the mux matched, and the answer says」
// 「[Opus 5.5] how long the node took before it began answering, where the phone can read it.」
func TestEveryAnswerIsTimedByItsRouteAndSaysSoToWhoAsked(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	measure.ExportTo(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	t.Cleanup(func() { measure.ExportTo(nil) })

	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.NewNop().Sugar()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/agent/session", s.accessLog(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/agent/session?harness=claude", nil))

	said := w.Header().Get("Server-Timing")
	if !strings.HasPrefix(said, "node;dur=") {
		t.Fatalf("the answer does not say how long the node took: Server-Timing %q", said)
	}

	var got metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	for _, scope := range got.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != measure.HTTPTook {
				continue
			}
			for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				route, _ := point.Attributes.Value("route")
				status, _ := point.Attributes.Value("status")
				if route.AsString() != "GET /api/agent/session" || status.AsString() != "200" {
					t.Fatalf("timed as route %q status %q, want the mux's pattern and 200", route.AsString(), status.AsString())
				}
				if point.Count != 1 || point.Sum < 20 {
					t.Fatalf("timed %d times, %vms in all; want once, at least the 20ms it slept", point.Count, point.Sum)
				}
				return
			}
		}
	}
	t.Fatalf("no %s was recorded", measure.HTTPTook)
}

// 「[Opus 5.5] The page is on another origin than the node: a header CORS does not expose is」
// 「[Opus 5.5] one the phone's fetch never sees.」
func TestTheNodesTimingIsReadableAcrossOrigins(t *testing.T) {
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), logger: zap.NewNop().Sugar()}
	w := httptest.NewRecorder()
	s.corsMiddleware(func(http.ResponseWriter, *http.Request) {})(w, httptest.NewRequest(http.MethodGet, "/api/agent", nil))
	if exposed := w.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(exposed, "Server-Timing") {
		t.Fatalf("Access-Control-Expose-Headers is %q: the phone cannot read Server-Timing", exposed)
	}
}
