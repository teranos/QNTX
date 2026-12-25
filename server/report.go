package server

import (
	"context"
	"slices"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/sentryread"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/subsystem"
	errors "github.com/teranos/sacred-error"
)

// The weekly report (ADR-042): what the node was over the last week, mailed to
// the ROOT User.
//
// "for a user that is one of the root identities, i want to receive a weekly report."
//
// "tallies dont say a lot you know ?"
//
// 「[Fable 5.2] What is gathered here is what the mail's three chronographs are drawn from」
// 「[Fable 5.2] (report_charts.go): when each thing happened, and never how many there were.」
//
// 「[Fable 5.2] Every part carries its own error. A source that did not answer is said under」
// 「[Fable 5.2] the chart it would have filled, and the rest of the report still goes out.」

const (
	reportWeek = 7 * 24 * time.Hour
	// 「[Fable 5.2] A point of a line is three hours: a week is 56 of them across a mail.」
	reportBucket = 3 * time.Hour
	// 「[Fable 5.2] Downtime is read a half hour at a time: a week of half hours is what one」
	// 「[Fable 5.2] question of Sentry holds.」
	reportUnread = 30 * time.Minute
	// 「[Fable 5.2] A query's mark is the slowest of a half hour, for the same reason.」
	reportSlowest = 30 * time.Minute
	// 「[Fable 5.2] A question of Sentry answers this many rows and no more.」
	sentryRows = 100
)

// sentryAsker is what the report asks of Sentry.
type sentryAsker interface {
	Table(ctx context.Context, q sentryread.TableQuery) ([]map[string]any, error)
	Series(ctx context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error)
}

// 「[Fable 5.2] Report is one week of the node, as the mail draws it.」
type Report struct {
	Node   string // its DID
	Name   string // what its mails call it
	Window sentryread.Window

	// "a restart is a line, a vertical line"
	Starts    []time.Time
	StartsErr string

	Made    []namespaceMade
	MadeErr string

	// What each linked subsystem said of the week (ADR-056).
	Linked []linkedPart

	// Why Sentry was not asked at all, when it was not.
	SentryErr string

	Load load

	Boots    []bootTook
	BootsErr string

	Queries    []queryTook
	QueriesErr string

	// "and downtime is an area"
	Down    []sentryread.Window
	DownErr string
}

// linkedPart is what one linked subsystem said of the week, or why it did not.
type linkedPart struct {
	Subsystem string
	Sections  []subsystem.ReportSection
	Err       string
}

// 「[Fable 5.2] namespaceMade is the attestations made in one namespace: how many in each」
// 「[Fable 5.2] three hours, by the second the three hours begin at.」
type namespaceMade struct {
	Namespace string
	Buckets   map[int64]int
	Err       string
}

// 「[Fable 5.2] load is the machine's readings, a point each three hours.」
type load struct {
	CPU, Memory, Swap []sentryread.Point // percent
	NetIn, NetOut     []sentryread.Point // bytes a second
	Err               string
}

// 「[Fable 5.2] bootTook is one boot: when it began, and how long its subsystems took together.」
type bootTook struct {
	At      time.Time
	Seconds float64
}

// 「[Fable 5.2] queryTook is the slowest query of a half hour: the middle of that half hour, and how」
// 「[Fable 5.2] long that query took.」
type queryTook struct {
	At time.Time
	Ms float64
}

// 「[Fable 5.2] weekEndingBy is where the week of a report made at now ends: where the last whole three」
// 「[Fable 5.2] hours ended. The lines are a point each three hours and a chronograph leaves out the one」
// 「[Fable 5.2] still running, so a week that ended at now was named to the minute and drawn up to three」
// 「[Fable 5.2] hours short: the first mail q made named 19:26 and ended at 18:00.」
func weekEndingBy(now time.Time) time.Time { return now.UTC().Truncate(reportBucket) }

// 「[Fable 5.2] gatherReport asks every source for the week ending at end, and says how long each took」
// 「[Fable 5.2] and how many questions Sentry was asked: a report that is slow to make is seen where.」
func (s *QNTXServer) gatherReport(ctx context.Context, end time.Time, sentry sentryAsker, sentryErr error) Report {
	r := Report{
		Node:   s.nodeActor(),
		Name:   s.nodeNamed(),
		Window: sentryread.Window{Start: end.Add(-reportWeek), End: end},
	}
	var took []any
	timed := func(part string, gather func()) {
		began := time.Now()
		gather()
		took = append(took, part+"_ms", time.Since(began).Milliseconds())
	}
	asked := &countedSentry{sentryAsker: sentry}
	defer func() {
		s.logger.Infow("The weekly report was gathered", append([]any{"sentry_questions", asked.questions}, took...)...)
	}()

	timed("starts", func() { r.Starts, r.StartsErr = s.startsIn(r.Window) })
	timed("made", func() { r.Made, r.MadeErr = s.attestationsPerNamespace(ctx, r.Window) })
	timed("linked", func() { r.Linked = linkedParts(ctx, r.Window) })

	if sentryErr != nil {
		r.SentryErr = sentryErr.Error()
		return r
	}
	machine, err := s.sentryConfig.Machine()
	if err != nil {
		r.SentryErr = err.Error()
		return r
	}
	from := sentFrom{environment: s.sentryEnvironment, machine: machine}
	timed("downtime", func() { r.Down, r.DownErr = unreadIn(ctx, asked, from, r.Window) })
	timed("load", func() { r.Load = loadIn(ctx, asked, from, r.Window, r.Down) })
	timed("boots", func() { r.Boots, r.BootsErr = bootsIn(ctx, asked, from, r.Window) })
	timed("queries", func() { r.Queries, r.QueriesErr = queriesIn(ctx, asked, from, r.Window) })
	return r
}

// 「[Fable 5.2] countedSentry counts what Sentry is asked for one report.」
type countedSentry struct {
	sentryAsker
	questions int
}

func (c *countedSentry) Table(ctx context.Context, q sentryread.TableQuery) ([]map[string]any, error) {
	c.questions++
	return c.sentryAsker.Table(ctx, q)
}

func (c *countedSentry) Series(ctx context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	c.questions++
	return c.sentryAsker.Series(ctx, q)
}

// ---------------------------------------------------------------------------
// What the node keeps itself
// ---------------------------------------------------------------------------

// "y attestations got created per namespace"
//
// "the tally cancer about attestations"
//
// "but dont fucking delete iyt"
//
// 「[Fable 5.2] When each was made, three hours a point, and not how many there were.」
func (s *QNTXServer) attestationsPerNamespace(ctx context.Context, w sentryread.Window) ([]namespaceMade, string) {
	if s.held == nil {
		return nil, "this node holds no stores"
	}
	names := []string{auth.NamespaceDefault()}
	if known := s.held.Known(); known != nil {
		listed, err := known.List()
		if err != nil {
			return nil, "the namespaces could not be listed: " + err.Error()
		}
		names = names[:0]
		for _, ns := range listed {
			// 「[Fable 5.2] A switched-off namespace is not opened to be read.」
			if ns.Definition != nil && !ns.Definition.Enabled {
				continue
			}
			names = append(names, ns.Name)
		}
	}
	made := make([]namespaceMade, 0, len(names))
	for _, name := range names {
		m := namespaceMade{Namespace: name}
		var counted bool
		var err error
		m.Buckets, counted, err = s.held.MadeIn(ctx, name, w.Start, w.End, reportBucket)
		if err == nil && !counted {
			m.Buckets = map[int64]int{}
			var store namespaces.Reading
			if store, err = s.held.Read(name); err == nil {
				err = attestationsMadeIn(store, w.Start, w.End, storage.MaxAttestationLimit, func(at time.Time) {
					m.Buckets[at.UTC().Truncate(reportBucket).Unix()]++
				})
			}
		}
		if err != nil {
			m.Err, m.Buckets = err.Error(), nil
		}
		made = append(made, m)
	}
	slices.SortFunc(made, func(a, b namespaceMade) int {
		if at, bt := a.total(), b.total(); at != bt {
			return bt - at
		}
		if a.Namespace < b.Namespace {
			return -1
		}
		return 1
	})
	return made, ""
}

// 「[Fable 5.2] total orders the lines of the chart, the busiest first. It is drawn nowhere.」
func (m namespaceMade) total() int {
	n := 0
	for _, count := range m.Buckets {
		n += count
	}
	return n
}

// 「[Fable 5.2] attestationsMadeIn hands each the time of every attestation made in」
// 「[Fable 5.2] [start, end]. No store reads by time alone, and no read pages past limit, so」
// 「[Fable 5.2] a window that fills a read is split in two and each half read.」
func attestationsMadeIn(store namespaces.Reading, start, end time.Time, limit int, each func(time.Time)) error {
	found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.BoundAt(start), TimeEnd: types.BoundAt(end), Limit: limit})
	if err != nil {
		return errors.Wrapf(err, "reading %s to %s", start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	// The window is checked here as well: not every backend honours it.
	var in []time.Time
	for _, as := range found {
		if !as.Timestamp.Before(start) && !as.Timestamp.After(end) {
			in = append(in, as.Timestamp)
		}
	}
	if len(found) < limit || end.Sub(start) <= time.Millisecond {
		for _, at := range in {
			each(at)
		}
		return nil
	}
	// A full read is only split when the store kept to the window. One that
	// handed back rows from outside it does not read by time, and halving the
	// window would never shrink what it hands back.
	if len(in) < len(found) {
		return errors.Newf("this store does not read by time, so the attestations made from %s to %s cannot be read",
			start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	mid := start.Add(end.Sub(start) / 2)
	if err := attestationsMadeIn(store, start, mid.Add(-time.Millisecond), limit, each); err != nil {
		return err
	}
	return attestationsMadeIn(store, mid, end, limit, each)
}

// "z node restarts"
//
// Every start writes node:started as its second step, and a start that cannot
// write it does not start.
func (s *QNTXServer) startsIn(w sentryread.Window) ([]time.Time, string) {
	if s.held == nil {
		return nil, "this node holds no stores"
	}
	var store namespaces.Reading = s.held.Served()
	if s.held.KeepsSystem() {
		system, err := s.held.Read(auth.NamespaceSystem)
		if err != nil {
			return nil, err.Error()
		}
		store = system
	}
	return startsOf(store, s.nodeActor(), w)
}

// 「[Fable 5.2] startsOf is when node started in the window, the earliest first.」
func startsOf(store namespaces.Reading, node string, w sentryread.Window) ([]time.Time, string) {
	found, err := store.GetAttestations(ats.AttestationFilter{
		Predicates: []string{PredicateStarted},
		Subjects:   []string{node},
		TimeStart:  types.BoundAt(w.Start),
		TimeEnd:    types.BoundAt(w.End),
		Limit:      ats.EveryRow,
	})
	if err != nil {
		return nil, "the starts could not be read: " + err.Error()
	}
	var starts []time.Time
	for _, as := range found {
		if slices.Contains(as.Predicates, PredicateStarted) && slices.Contains(as.Subjects, node) &&
			!as.Timestamp.Before(w.Start) && !as.Timestamp.After(w.End) {
			starts = append(starts, as.Timestamp)
		}
	}
	slices.SortFunc(starts, func(a, b time.Time) int { return a.Compare(b) })
	return starts, ""
}

// linkedParts asks every linked subsystem that has a part in the report
// (subsystem.Reported) for the week. QNTX names none of them and decides none
// of what they say.
func linkedParts(ctx context.Context, w sentryread.Window) []linkedPart {
	var parts []linkedPart
	for _, sub := range subsystem.Registered() {
		reporter, reports := sub.(subsystem.Reported)
		if !reports {
			continue
		}
		part := linkedPart{Subsystem: sub.Declare().GetName()}
		sections, err := reportedBy(ctx, reporter, w)
		if err != nil {
			part.Err = err.Error()
		}
		part.Sections = sections
		parts = append(parts, part)
	}
	return parts
}

// reportedBy is what one linked subsystem says of the week. One that panics
// is an error said under its name, as one that fails is: asked inline by the
// report's job, its panic would end the job and no report would go out.
func reportedBy(ctx context.Context, reporter subsystem.Reported, w sentryread.Window) (sections []subsystem.ReportSection, err error) {
	defer func() {
		if fell := recover(); fell != nil {
			sections, err = nil, errors.Newf("its part panicked: %v", fell)
		}
	}()
	return reporter.Reported(ctx, w.Start, w.End)
}

// ---------------------------------------------------------------------------
// What the node sent Sentry
// ---------------------------------------------------------------------------

// 「[Opus 5.6] sentFrom is who sent a number: more than one machine reports into one environment, and」
// 「[Opus 5.6] a node's report is of its own machine.」
type sentFrom struct{ environment, machine string }

// 「[Opus 5.6] only narrows a question to what this node sent.」
func (f sentFrom) only(query string) string {
	if f.environment != "" {
		query += " environment:" + f.environment
	}
	return query + " sentry.server.address:" + f.machine
}

func gauge(name string) string { return "avg(value," + name + ",gauge,-)" }

// "i am saying, CPU, MEM, SWAP are one chronograph"
//
// 「[Fable 5.2] The five gauges of the machine in one question, a point each three hours. A」
// 「[Fable 5.2] point in three hours the node sent no reading in is not a point: that time」
// 「[Fable 5.2] is downtime's to say.」
func loadIn(ctx context.Context, sentry sentryAsker, from sentFrom, w sentryread.Window, down []sentryread.Window) load {
	cpu, memory, swap := gauge("qntx.host.cpu"), gauge("qntx.host.memory"), gauge("qntx.host.swap")
	netIn, netOut := gauge("qntx.host.net.in"), gauge("qntx.host.net.out")
	series, err := sentry.Series(ctx, sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics,
		YAxes:   []string{cpu, memory, swap, netIn, netOut},
		Query:   from.only("metric.type:gauge"),
		Bucket:  reportBucket,
		Window:  w,
	})
	if err != nil {
		return load{Err: err.Error()}
	}
	read := func(points []sentryread.Point) []sentryread.Point {
		return slices.DeleteFunc(points, func(p sentryread.Point) bool {
			return slices.ContainsFunc(down, func(d sentryread.Window) bool {
				return !p.At.Before(d.Start) && !p.At.Add(reportBucket).After(d.End)
			})
		})
	}
	return load{CPU: read(series[cpu]), Memory: read(series[memory]), Swap: read(series[swap]), NetIn: read(series[netIn]), NetOut: read(series[netOut])}
}

// "downtime over last week"
//
// 「[Fable 5.2] The node sends a CPU reading a minute. Each half hour Sentry holds none of」
// 「[Fable 5.2] is time the node was down, and half hours that follow each other are one」
// 「[Fable 5.2] span. The half hours before the first reading Sentry holds are not down: no」
// 「[Fable 5.2] data yet is not downtime. A half hour Sentry does not hold whole is not read.」
func unreadIn(ctx context.Context, sentry sentryAsker, from sentFrom, w sentryread.Window) ([]sentryread.Window, string) {
	const name = "qntx.host.cpu"
	count := "count(value," + name + ",gauge,-)"
	series, err := sentry.Series(ctx, sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics,
		YAxes:   []string{count},
		Query:   from.only("metric.name:" + name + " metric.type:gauge"),
		Bucket:  reportUnread,
		Window:  w,
	})
	if err != nil {
		return nil, err.Error()
	}
	var down []sentryread.Window
	began := false
	for _, p := range series[count] {
		if p.Value > 0 {
			began = true
			continue
		}
		if !began || p.Partial {
			continue
		}
		if n := len(down); n > 0 && down[n-1].End.Equal(p.At) {
			down[n-1].End = p.At.Add(reportUnread)
			continue
		}
		down = append(down, sentryread.Window{Start: p.At, End: p.At.Add(reportUnread)})
	}
	if !began {
		return nil, "Sentry holds no CPU reading of this week, so downtime cannot be read"
	}
	return down, ""
}

// 「[Fable 5.2] everyRow asks a table of w, and of each half of w when Sentry answers as」
// 「[Fable 5.2] many rows as a question holds: a week can hold more than one question does.」
func everyRow(ctx context.Context, sentry sentryAsker, q sentryread.TableQuery, w sentryread.Window) ([]map[string]any, error) {
	from, to := w.Start.UTC().Truncate(time.Second), w.End.UTC().Truncate(time.Second)
	bounded := q
	bounded.Limit = sentryRows
	bounded.Query = q.Query + " timestamp:>=" + from.Format(time.RFC3339) + " timestamp:<" + to.Format(time.RFC3339)
	rows, err := sentry.Table(ctx, bounded)
	if err != nil {
		return nil, err
	}
	if len(rows) < sentryRows {
		return rows, nil
	}
	if to.Sub(from) <= time.Minute {
		return nil, errors.Newf("Sentry holds %d rows or more of %s from %s to %s, and a question answers no more",
			sentryRows, q.Query, from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	mid := from.Add(to.Sub(from) / 2).Truncate(time.Second)
	first, err := everyRow(ctx, sentry, q, sentryread.Window{Start: from, End: mid})
	if err != nil {
		return nil, err
	}
	second, err := everyRow(ctx, sentry, q, sentryread.Window{Start: mid, End: to})
	if err != nil {
		return nil, err
	}
	return append(first, second...), nil
}

// 「[Fable 5.2] upTo is w with its end a second on: everyRow asks for what is before a whole」
// 「[Fable 5.2] second, and the week ends inside one.」
func upTo(w sentryread.Window) sentryread.Window {
	return sentryread.Window{Start: w.Start, End: w.End.Add(time.Second)}
}

// "in my view the lines can be between yellow and purple, purple being a longer
// boot time restart than yellow, which is more normal ."
//
// 「[Fable 5.2] Each boot of the week: its subsystems' times together, and when the first of」
// 「[Fable 5.2] them was taken. A boot is one trace.」
func bootsIn(ctx context.Context, sentry sentryAsker, from sentFrom, w sentryread.Window) ([]bootTook, string) {
	const took, began = "sum(value)", "min(timestamp_precise)"
	rows, err := everyRow(ctx, sentry, sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics,
		Fields:  []string{"trace", took, began},
		Query:   from.only("metric.name:qntx.boot.subsystem.took"),
		Window:  w,
	}, upTo(w))
	if err != nil {
		return nil, err.Error()
	}
	boots := make([]bootTook, 0, len(rows))
	for _, row := range rows {
		// 「[Fable 5.2] Sentry answers the moment in nanoseconds and the times in milliseconds.」
		boots = append(boots, bootTook{At: time.Unix(0, int64(number(row[began]))).UTC(), Seconds: number(row[took]) / 1000})
	}
	slices.SortFunc(boots, func(a, b bootTook) int { return a.At.Compare(b.At) })
	return boots, ""
}

// "they become one chronograph over the week"
//
// 「[Fable 5.2] The slowest query of each half hour of the week, in one question. A node can time」
// 「[Fable 5.2] thousands of queries a week, as k does, and Sentry answers a hundred rows a question:」
// 「[Fable 5.2] every query as a row was a hundred questions and more for one mail. No query's text」
// 「[Fable 5.2] is recorded (ADR-042).」
func queriesIn(ctx context.Context, sentry sentryAsker, from sentFrom, w sentryread.Window) ([]queryTook, string) {
	const slowest = "max(value,qntx.query.took,distribution,millisecond)"
	series, err := sentry.Series(ctx, sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics,
		YAxes:   []string{slowest},
		Query:   from.only("metric.type:distribution"),
		Bucket:  reportSlowest,
		Window:  w,
	})
	if err != nil {
		return nil, err.Error()
	}
	var queries []queryTook
	for _, p := range series[slowest] {
		// 「[Fable 5.2] A half hour no query was timed in holds no slowest one.」
		if p.Value <= 0 {
			continue
		}
		// 「[Fable 5.2] The mark stands in the middle of its half hour, and inside the week.」
		at := p.At.Add(reportSlowest / 2)
		if at.Before(w.Start) {
			at = w.Start
		}
		if !at.Before(w.End) {
			at = w.End.Add(-time.Second)
		}
		queries = append(queries, queryTook{At: at, Ms: p.Value})
	}
	return queries, ""
}

// number reads a JSON number Sentry answered, or zero.
func number(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

// text reads a JSON string Sentry answered, or empty.
func text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
