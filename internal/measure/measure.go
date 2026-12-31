// Package measure is the node's numbers.
//
// A log says what happened once. A metric is a number watched over time: how
// many, how deep, how long. The two answer different questions and the second
// one cannot be reconstructed from the first without reading every line.
//
// Every number this node emits is named in this file. That is the point of the
// package — the whole set is one screen, rather than something found by
// grepping for a call.
//
// Nothing here needs a switch. Metrics ride the Sentry client that
// logger.AddSentryOutput starts, and with no client every call below is a
// method on a no-op that discards it. A node with no DSN pays nothing.
package measure

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/getsentry/sentry-go/attribute"
	otelattribute "go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// The numbers.
const (
	// AttestationsWritten is the node's job, counted. One per attestation it
	// accepted and stored.
	AttestationsWritten = "qntx.attestations.written"

	// AttestationsRepeated is one per POST of an id the store already held,
	// caught by the store after the handler's own check let it by. It is a
	// writer saying something twice, answered as exists, and never an error.
	AttestationsRepeated = "qntx.attestations.repeated"

	// AttestationWriteTook is how long a POST that stored one ran, from the
	// request arriving to the answer. Every write is here; only a slow one is
	// also a log line, which names the phase it spent it in.
	AttestationWriteTook = "qntx.attestations.write.took"

	// QueryTook and QueryReturned are the two halves of the attestation query:
	// how long it ran, and how much it answered with. A query that gets slower
	// while returning the same amount is a different problem from one that got
	// slower because it is answering with more.
	QueryTook     = "qntx.query.took"
	QueryReturned = "qntx.query.returned"

	// Admitted and Refused are the door. Both are counted here; the refused
	// caller still learns nothing — a refusal is the node's to know, not
	// theirs.
	Admitted = "qntx.admitted"
	Refused  = "qntx.refused"

	// RouteUnmatched is a request no line in the reach table names at all —
	// it never reaches the door Admitted and Refused are counted at.
	// HandleUnmatched's catch-all is where these land: a stray path, not a
	// caller turned away from somewhere real.
	RouteUnmatched = "qntx.route.unmatched"

	// A2ARefused is one per A2A request the node answered with an error past
	// the gate, sliced by its reason, its kind, the binding and version the
	// client spoke: what clients ask of A2A that the node does not answer, which
	// no other count sees. Every one is counted, written down or not.
	A2ARefused = "qntx.a2a.refused"

	// A2ARefusedUnwritten is one per refusal counted and not written down as a
	// log or an issue, because the refusals of its kind already written this
	// minute were as many as are written.
	A2ARefusedUnwritten = "qntx.a2a.refused.unwritten"

	// QueueDepth is what Pulse is holding right now, and WorkersActive is how
	// many are working it off. Either one alone says less than the pair: deep
	// and busy is a node under load, deep and idle is a node that is stuck.
	QueueDepth    = "qntx.pulse.queue.depth"
	WorkersActive = "qntx.pulse.workers.active"

	// Embedded is one per attestation given a vector, and Clustered is one per
	// vector placed, sliced by outcome: assigned to a cluster, or noise. Many
	// embedded and few assigned is a model that no longer fits its data.
	Embedded  = "qntx.embeddings.embedded"
	Clustered = "qntx.embeddings.clustered"

	// Woven is one per LLM call the node attested. It is the spend, counted.
	Woven = "qntx.llm.woven"

	// StaandArrivals is one per arrival a stand recorded (ADR-035), sliced by the
	// stand. The event and the page are caller-controlled and unbounded, so they
	// are not dimensions here — they live in the stand element's live fold instead.
	StaandArrivals = "qntx.staand.arrivals"

	// OpenedRefused is one per request a caller sent past the floor on a plugin
	// path a line opened to strangers, sliced by the route. A flood is this
	// number climbing, and what it cost is each one refused.
	OpenedRefused = "qntx.opened.refused"

	// BootSubsystemTook is how long each step of the boot ran, sliced by the
	// step. The store's floor is the store-proof step: one write against the
	// real location, taken on every start (ADR-024, The floor).
	BootSubsystemTook = "qntx.boot.subsystem.took"

	// StoreCompacted is how long a merge ran and StoreCompactedFiles is how
	// many files it replaced, both sliced by namespace. A merge rewrites what
	// the namespace holds, so these two are the price of a cheap read
	// (ADR-024, Compaction).
	StoreCompacted      = "qntx.store.compacted"
	StoreCompactedFiles = "qntx.store.compacted.files"

	// StoreCompactedBytes is how many bytes the file a merge wrote holds. The
	// merge rewrites the whole namespace, so this is what each one uploads.
	StoreCompactedBytes = "qntx.store.compacted.bytes"

	// StoreFiles is how many Parquet files a namespace's record holds, taken
	// after each send. ADR-024 names it as what a read of the record costs.
	StoreFiles = "qntx.store.files"

	// StoreRequests is what a namespace's record asked its location for,
	// sliced by namespace and by which request it was. ADR-024 prices a read
	// in files; S3 prices one in requests, and the node could say the first
	// number and not the second. A location on this filesystem asks for none.
	StoreRequests = "qntx.store.requests"

	// StoreUnsent is how many attestations a landing file holds that the
	// record does not yet have: what losing the host right now would lose
	// (ADR-037). It climbs between sends and falls when one lands.
	StoreUnsent = "qntx.store.unsent"

	// StoreTakenIn is how long opening a namespace spent reading its record
	// into the landing file, and StoreTakenInRows is how many attestations the
	// record answered with, sliced by namespace and by whether it was the
	// whole record. A whole take-in holds the namespace in memory at once.
	StoreTakenIn     = "qntx.store.taken_in"
	StoreTakenInRows = "qntx.store.taken_in.rows"

	// StoreSent is how long a send from a landing file to the record ran, and
	// StoreSentRows is how many attestations it carried, both sliced by
	// namespace. One sample per send that carried anything; a send writes one
	// file per 5000 rows, so below that their count is the files the record
	// was handed (ADR-037).
	StoreSent     = "qntx.store.sent"
	StoreSentRows = "qntx.store.sent.rows"

	// HostCPU, HostMemory and HostDisk are the machine under the node, each as
	// a percentage of what it has. Dilation reads the first two and throws
	// them away; nothing read the disk at all.
	HostCPU    = "qntx.host.cpu"
	HostMemory = "qntx.host.memory"
	HostDisk   = "qntx.host.disk"

	// 「[Opus 5.6] HostNetIn and HostNetOut are bytes a second over the machine's cards: what left it and」
	// 「[Opus 5.6] reached it, as its provider counts. The kernel counts from boot, and a total since boot」
	// 「[Opus 5.6] answers nothing.」
	HostNetIn  = "qntx.host.net.in"
	HostNetOut = "qntx.host.net.out"

	// 「[Opus 5.6] HostNetTunnelIn and HostNetTunnelOut are the bytes a second of those that went through a」
	// 「[Opus 5.6] tunnel, counted inside it: what the nodes say to each other. The cards' less these is what」
	// 「[Opus 5.6] went elsewhere, and the wrapping.」
	HostNetTunnelIn  = "qntx.host.net.tunnel.in"
	HostNetTunnelOut = "qntx.host.net.tunnel.out"

	// HostSwap is how much of swap is in use, HostSwapIn and HostSwapOut the
	// bytes a second through it. Swap full and still costs nothing; swap read
	// back is the machine out of memory.
	HostSwap    = "qntx.host.swap"
	HostSwapIn  = "qntx.host.swap.in"
	HostSwapOut = "qntx.host.swap.out"

	// PluginCalled is one per HTTP request the node carried to a plugin, and
	// PluginTook how long the plugin took to answer it, both sliced by the
	// plugin, the route it declared and the outcome. The same count draws that
	// plugin's own row on the statusline.
	PluginCalled = "qntx.plugin.called"
	PluginTook   = "qntx.plugin.took"

	// "STOPPING A PLUGIN DUE TO MEMORY PRESSUE IS NORMAL STATE OF AFFAIRS, ITS NOT WORTH AN ERROR"
	// 「[agent] PluginGaveWay is one per plugin that yields, stopped for memory pressure,」
	// 「[agent] sliced by the plugin and the outcome: stopped, or not stopped.」
	PluginGaveWay = "qntx.plugin.gave_way"

	// MCPToolTook is how long one MCP tool call ran, from its request arriving
	// to the MCP server being done with it, sliced by the tool and by how it
	// ended: answered, refused (a tool error), unwritten (answered, and nothing
	// was written back) or unanswered (the request ended first). Admitted counts
	// a call at the gate; this is the call at its end.
	MCPToolTook = "qntx.mcp.tool.took"

	// 「[Opus 5.5] HTTPTook is how long the node took to answer one request, from its arriving」
	// 「[Opus 5.5] at the access log to the handler returning, sliced by the route the mux」
	// 「[Opus 5.5] matched and the status it answered. What a person waited on the node for.」
	HTTPTook = "qntx.http.took"

	// 「[Opus 5.6] PeerAskedTook is how long this node waited on a peer it asked, sliced by the peer, the」
	// 「[Opus 5.6] way it was asked and how that ended: answered, refused or failed.」
	PeerAskedTook = "qntx.peer.asked.took"

	// 「[Opus 5.5] LinesServed is one per time the primary answered a peer asking for its」
	// 「[Opus 5.5] lines, sliced by the peer and by how it ended: served, or refused. A peer」
	// 「[Opus 5.5] asks every auth.LinesEvery, so a peer that stopped asking is this number」
	// 「[Opus 5.5] going flat, which no log line says.」
	//
	// "「[Opus 5.5] but like sentry and otel」"
	// "「[Opus 5.5] we have stuff for this」"
	LinesServed = "qntx.lines.served"

	// 「[Opus 5.5] LinesHeard is the same exchange from the peer: one per time it asked its」
	// 「[Opus 5.5] primary, sliced by how it ended: heard, or unanswered. Unanswered is also」
	// 「[Opus 5.5] the error line the node writes; heard was written nowhere.」
	LinesHeard = "qntx.lines.heard"
)

// The dimensions.
//
// A metric attribute is something you slice a number by, and every distinct
// value is its own series. A namespace or a level is few. An actor, a DID, a
// path or an ID is not, and each one costs. Nothing unbounded goes on this
// list, and the values a metric is sliced by are named here for the same
// reason the metrics are.
const (
	// AttrLevel is the rung the caller reached the node at: ROOT, SUPER, TOKEN,
	// ATTESTOR.
	AttrLevel = "level"

	// AttrOutcome is how it ended, in a word — a small closed set per metric,
	// never an error string.
	AttrOutcome = "outcome"

	// AttrStand is which stand an arrival landed on: its key, market/slug. Bounded
	// because ROOT names the stands.
	AttrStand = "stand"

	// AttrEvent is the stand event, staand:page_view and the like. The pixel side
	// names it, so it is bounded not by nature but by the caller: only a stand's
	// first several distinct events keep their name, the rest fold to "other"
	// before this is set (ADR-035), so an invented event cannot grow the series.
	AttrEvent = "event"

	// 「[Opus 5.5] AttrSubsystem is which boot step: the names in server/subsystem.go, twelve of them.」
	AttrSubsystem = "subsystem"

	// AttrRoute is the path a request was gated on, as the reach table names
	// it — server/reach/table.go's own quoted patterns, not r.URL.Path.
	// Bounded because the table is: a few dozen lines, not a caller-chosen
	// string.
	AttrRoute = "route"

	// AttrStore is which namespace's store: system, default, and the ones ROOT
	// creates. Bounded because a namespace is created, not arrived at.
	AttrStore = "store"

	// AttrRequest is which request a store made of its location: PUT, GET,
	// HEAD, LIST or DELETE. Bounded: the five an S3 client makes, named in
	// crates/ats-duckdb/src/objects.rs.
	AttrRequest = "request"

	// AttrOf is what the request was for, in the words make parity uses for
	// its rows: access_tokens, attestations, schedule_ticks, watchers. What a
	// count without it cannot say is which reader to go and fix.
	AttrOf = "of"

	// AttrMethod is the request's HTTP verb. Bounded: a handful of methods,
	// never a caller-chosen string.
	AttrMethod = "method"

	// 「[Opus 5.5] AttrStatus is the HTTP status a request was answered with, as a word: "200".」
	// 「[Opus 5.5] Bounded: the statuses net/http writes, never a caller-chosen string.」
	AttrStatus = "status"

	// AttrKind is what a refusal was: expected, a client asking what the node
	// does not answer, or a defect, the node failing what it should answer.
	AttrKind = "kind"

	// AttrBinding and AttrVersion are the A2A binding and version a client
	// spoke, each one of a few words.
	AttrBinding = "binding"
	AttrVersion = "version"

	// AttrWhole is whether a take-in read the whole record or from its mark
	// on: "true" or "false".
	AttrWhole = "whole"

	// AttrPlugin is which plugin: the ones enabled in their records on the node.
	AttrPlugin = "plugin"

	// AttrPluginRoute is a route as the plugin declared it at Initialize,
	// "POST /me/draft", or "undeclared" for every path it did not. Bounded by
	// the plugin's own table, never by the path a caller sent.
	AttrPluginRoute = "plugin_route"

	// AttrTool is which MCP tool: a sigil's, or a served route's. Bounded by
	// what the node serves, never by a name a caller sent: a call to a tool
	// the node does not have never reaches one.
	AttrTool = "tool"

	// 「[Opus 5.5] AttrPeer is which peer: its name in nodes.peers, or "undeclared" for an」
	// 「[Opus 5.5] asker no line there names. Bounded by the list ROOT writes.」
	AttrPeer = "peer"

	// 「[Opus 5.6] AttrWay is how a peer was asked: nats, http, or none when it was not.」
	AttrWay = "way"
)

// Attr is what a call site builds a dimension with. It is Sentry's own builder,
// re-exported so that a call site names one package and not two.
type Attr = attribute.Builder

// String builds a dimension. Dimensions are words, not numbers — a number
// belongs in the metric, not in what slices it.
func String(key, value string) Attr { return attribute.String(key, value) }

// meter is nil until Start, and holds a no-op when no Sentry client was bound.
// Either way the calls below cost an atomic load.
var meter atomic.Pointer[sentry.Meter]

// Start binds the meter to whatever Sentry client is running. Call it after
// logger.AddSentryOutput; before it, and with no DSN at all, every metric call
// goes nowhere.
//
// Calling it twice replaces the meter rather than doubling it.
func Start() {
	m := sentry.NewMeter(context.Background())
	meter.Store(&m)
}

// FIXME: every call below returns silently when no meter is bound. A number
// that was never recorded and a number that was zero read the same.

// Count adds to a running total: an attestation written, a caller refused.
func Count(name string, n int64, attrs ...Attr) {
	if o := otel.Load(); o != nil {
		o.count(name, n, attrs)
	}
	m := meter.Load()
	if m == nil {
		return
	}
	(*m).Count(name, n, sentry.WithAttributes(permitted(attrs)...))
}

// Gauge records what a number is right now: a queue depth, a lock held.
func Gauge(name string, value float64, attrs ...Attr) {
	if o := otel.Load(); o != nil {
		o.gauge(name, value, attrs)
	}
	m := meter.Load()
	if m == nil {
		return
	}
	(*m).Gauge(name, value, sentry.WithAttributes(permitted(attrs)...))
}

// Took records how long something ran. Duration is the distribution nearly
// every call site wants, and taking a time.Duration is what keeps the unit
// from ever disagreeing with the number.
func Took(name string, d time.Duration, attrs ...Attr) {
	if o := otel.Load(); o != nil {
		o.distribution(name, "ms", float64(d)/float64(time.Millisecond), attrs)
	}
	m := meter.Load()
	if m == nil {
		return
	}
	(*m).Distribution(name, float64(d)/float64(time.Millisecond),
		sentry.WithUnit(sentry.UnitMillisecond),
		sentry.WithAttributes(permitted(attrs)...))
}

// Sized records how big one occurrence was — rows returned by a query, jobs in
// a batch. Unitless on purpose: the name says what is being counted, and a
// wrong unit is worse than none.
func Sized(name string, n int, attrs ...Attr) {
	if o := otel.Load(); o != nil {
		o.distribution(name, "", float64(n), attrs)
	}
	m := meter.Load()
	if m == nil {
		return
	}
	(*m).Distribution(name, float64(n), sentry.WithAttributes(permitted(attrs)...))
}

// A dimension goes out as it was written. A call site that puts an address in
// one is the fault, and replacing it here would hide that from the one reader
// who would have shown it.
func permitted(attrs []Attr) []Attr {
	if len(attrs) == 0 {
		return nil
	}
	return attrs
}

// 「[Opus 5.5] otel is the second place the numbers go: an OpenTelemetry meter, when internal/otlp」
// 「[Opus 5.5] started one because the environment named where. Each number keeps its name, and」
// 「[Opus 5.5] each kind keeps its kind: a count is a counter, a gauge a gauge, a duration and a size」
// 「[Opus 5.5] a histogram. Nil is no meter, and every call above costs one atomic load for it.」
var otel atomic.Pointer[otelSink]

// 「[Opus 5.5] ExportTo sends every number from here on to m as well as to Sentry. Nil stops it.」
func ExportTo(m otelmetric.Meter) {
	if m == nil {
		otel.Store(nil)
		return
	}
	otel.Store(&otelSink{meter: m})
}

// 「[Opus 5.5] otelSink holds one instrument per name, made the first time the name is measured.」
type otelSink struct {
	meter       otelmetric.Meter
	instruments sync.Map
}

func (o *otelSink) count(name string, n int64, attrs []Attr) {
	made, err := o.instrument(name, func() (any, error) { return o.meter.Int64Counter(name) })
	if counter, isCounter := made.(otelmetric.Int64Counter); err == nil && isCounter {
		counter.Add(context.Background(), n, otelmetric.WithAttributes(otelAttributes(attrs)...))
	}
}

func (o *otelSink) gauge(name string, value float64, attrs []Attr) {
	made, err := o.instrument(name, func() (any, error) { return o.meter.Float64Gauge(name) })
	if gauge, isGauge := made.(otelmetric.Float64Gauge); err == nil && isGauge {
		gauge.Record(context.Background(), value, otelmetric.WithAttributes(otelAttributes(attrs)...))
	}
}

func (o *otelSink) distribution(name, unit string, value float64, attrs []Attr) {
	made, err := o.instrument(name, func() (any, error) {
		return o.meter.Float64Histogram(name, otelmetric.WithUnit(unit))
	})
	if histogram, isHistogram := made.(otelmetric.Float64Histogram); err == nil && isHistogram {
		histogram.Record(context.Background(), value, otelmetric.WithAttributes(otelAttributes(attrs)...))
	}
}

// 「[Opus 5.5] instrument is the one made for name, or makes it. A name measured as two kinds keeps the first.」
func (o *otelSink) instrument(name string, make func() (any, error)) (any, error) {
	if held, ok := o.instruments.Load(name); ok {
		return held, nil
	}
	made, err := make()
	if err != nil {
		return nil, err
	}
	held, _ := o.instruments.LoadOrStore(name, made)
	return held, nil
}

// 「[Opus 5.5] otelAttributes is the dimensions as OpenTelemetry's, key for key and value for value.」
func otelAttributes(attrs []Attr) []otelattribute.KeyValue {
	out := make([]otelattribute.KeyValue, 0, len(attrs))
	for _, attr := range attrs {
		if attr.Value.Type() == attribute.STRING {
			out = append(out, otelattribute.String(attr.Key, attr.Value.AsString()))
			continue
		}
		out = append(out, otelattribute.String(attr.Key, attr.Value.String()))
	}
	return out
}
