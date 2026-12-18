package server

import (
	"context"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/sentryread"
	"github.com/teranos/QNTX/pulse/async"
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
// Every section carries its own error. A source that did not answer is said in
// the section it would have filled, and the rest of the report still goes out.

const (
	reportWeek       = 7 * 24 * time.Hour
	reportThreeWeeks = 21 * 24 * time.Hour
	// A series is a day a bucket: Sentry's MCP answers a period back from now, so each bucket is one more question
	// (report_sentry.go), and a day is seven of them a week.
	reportBucket = 24 * time.Hour
	// The ranked sections: "top 3 4xx, top 3 5xx", "top 3 handler failures".
	reportTop = 3
)

// sentryAsker is what the report asks of Sentry.
type sentryAsker interface {
	Table(ctx context.Context, q sentryread.TableQuery) ([]map[string]any, error)
	Series(ctx context.Context, q sentryread.SeriesQuery) ([]sentryread.Point, error)
	Outcomes(ctx context.Context, category string, w sentryread.Window) ([]sentryread.Outcome, error)
}

// Report is one week of the node, as the mail says it.
type Report struct {
	Node   string
	Window sentryread.Window

	Attestations     []namespaceCount
	AttestationsErr  string
	Registrations    []namespaceCount
	RegistrationsErr string
	Restarts         int
	RestartsErr      string
	Failures         []async.HandlerFailures
	FailuresErr      string

	// What each linked subsystem said of the week (ADR-056).
	Linked []linkedPart

	// Why Sentry was not asked at all, when it was not.
	SentryErr string

	CPU, Memory, Swap series

	NetIn, NetOut total

	Boot    []bootStep
	BootErr string

	Query    queryTimes
	QueryErr string

	Status4xx, Status5xx statusRanks

	// What became of the error events the node sent, and the error lines it
	// logged most.
	ErrorEvents errorEvents
	ErrorLines  errorLines

	Downtime downtime
}

// linkedPart is what one linked subsystem said of the week, or why it did not.
type linkedPart struct {
	Subsystem string
	Sections  []subsystem.ReportSection
	Err       string
}

type namespaceCount struct {
	Namespace string
	Count     int
	Err       string
}

type series struct {
	Points []sentryread.Point
	Err    string
}

type total struct {
	Bytes float64
	Err   string
}

type bootStep struct {
	Subsystem string
	AvgMs     float64
	MaxMs     float64
	Samples   int
}

type queryTimes struct {
	P50Ms, P95Ms, MaxMs float64
	Samples             int
}

type statusRank struct {
	Path   string
	Status int
	Count  int
}

type statusRanks struct {
	Ranks []statusRank
	Err   string
}

// errorEvents is what Sentry did with the error events the node sent: how
// many it took, and how many were dropped, by Sentry's own outcome and reason.
type errorEvents struct {
	Outcomes []sentryread.Outcome
	Err      string
}

type errorLine struct {
	Message string
	Count   int
}

type errorLines struct {
	Lines []errorLine
	Err   string
}

// downtime is minutes without a CPU sample: the node's own view of being down,
// sampled once a minute. Counted from Since, the first hour Sentry holds a
// sample for, when that is inside the window.
type downtime struct {
	WeekMinutes       int
	ThreeWeeksMinutes int
	Since             time.Time
	Err               string
}

// gatherReport asks every source for the week ending at end.
func (s *QNTXServer) gatherReport(ctx context.Context, end time.Time, sentry sentryAsker, sentryErr error) Report {
	r := Report{
		Node:   s.nodeActor(),
		Window: sentryread.Window{Start: end.Add(-reportWeek), End: end},
	}

	r.Attestations, r.AttestationsErr = s.attestationsPerNamespace(r.Window)
	r.Registrations, r.RegistrationsErr = s.registrationsPerNamespace(r.Window)
	r.Restarts, r.RestartsErr = s.restartsIn(r.Window)
	r.Failures, r.FailuresErr = s.failedHandlers(r.Window)
	r.Linked = linkedParts(ctx, r.Window)

	if sentryErr != nil {
		r.SentryErr = sentryErr.Error()
		return r
	}
	env := s.sentryEnvironment
	r.CPU = gaugeSeries(ctx, sentry, "qntx.host.cpu", env, r.Window)
	r.Memory = gaugeSeries(ctx, sentry, "qntx.host.memory", env, r.Window)
	r.Swap = gaugeSeries(ctx, sentry, "qntx.host.swap", env, r.Window)
	r.NetIn = netTotal(ctx, sentry, "qntx.host.net.in", env, r.Window)
	r.NetOut = netTotal(ctx, sentry, "qntx.host.net.out", env, r.Window)
	r.Boot, r.BootErr = bootSteps(ctx, sentry, env, r.Window)
	r.Query, r.QueryErr = queryTook(ctx, sentry, env, r.Window)
	r.Status4xx = statusesIn(ctx, sentry, env, r.Window, 400, 500)
	r.Status5xx = statusesIn(ctx, sentry, env, r.Window, 500, 600)
	r.ErrorEvents = errorEventsIn(ctx, sentry, r.Window)
	r.ErrorLines = errorLinesIn(ctx, sentry, env, r.Window)
	r.Downtime = downtimeUpTo(ctx, sentry, env, end)
	return r
}

// ---------------------------------------------------------------------------
// What the node keeps itself
// ---------------------------------------------------------------------------

// "y attestations got created per namespace"
func (s *QNTXServer) attestationsPerNamespace(w sentryread.Window) ([]namespaceCount, string) {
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
			// A switched-off namespace is not opened to be counted.
			if ns.Definition != nil && !ns.Definition.Enabled {
				continue
			}
			names = append(names, ns.Name)
		}
	}
	counts := make([]namespaceCount, 0, len(names))
	for _, name := range names {
		c := namespaceCount{Namespace: name}
		store, err := s.held.Read(name)
		if err != nil {
			c.Err = err.Error()
		} else if n, err := attestationsMadeIn(store, w.Start, w.End, storage.MaxAttestationLimit); err != nil {
			c.Err = err.Error()
		} else {
			c.Count = n
		}
		counts = append(counts, c)
	}
	slices.SortFunc(counts, func(a, b namespaceCount) int { return b.Count - a.Count })
	return counts, ""
}

// attestationsMadeIn counts the attestations made in [start, end]. No store
// counts by time, and no read pages past limit, so a window that fills a read
// is split in two and each half counted.
func attestationsMadeIn(store namespaces.Reading, start, end time.Time, limit int) (int, error) {
	found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.BoundAt(start), TimeEnd: types.BoundAt(end), Limit: limit})
	if err != nil {
		return 0, errors.Wrapf(err, "reading %s to %s", start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	// The window is checked here as well: not every backend honours it.
	n := 0
	for _, as := range found {
		if !as.Timestamp.Before(start) && !as.Timestamp.After(end) {
			n++
		}
	}
	if len(found) < limit {
		return n, nil
	}
	// A full read is only split when the store kept to the window. One that
	// handed back rows from outside it does not read by time, and halving the
	// window would never shrink what it hands back.
	if n < len(found) {
		return 0, errors.Newf("this store does not read by time, so the attestations made from %s to %s cannot be counted",
			start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	if end.Sub(start) <= time.Millisecond {
		return n, nil
	}
	mid := start.Add(end.Sub(start) / 2)
	first, err := attestationsMadeIn(store, start, mid.Add(-time.Millisecond), limit)
	if err != nil {
		return 0, err
	}
	second, err := attestationsMadeIn(store, mid, end, limit)
	if err != nil {
		return 0, err
	}
	return first + second, nil
}

// "x users registered per namespace"
//
// A User that registered is one that arrived at a door: its Namespace is the
// door, and CreatedAt is when (ADR-031).
func (s *QNTXServer) registrationsPerNamespace(w sentryread.Window) ([]namespaceCount, string) {
	users, err := s.authHandler.Users()
	if err != nil {
		return nil, err.Error()
	}
	return registrationsIn(users, w), ""
}

func registrationsIn(users []auth.User, w sentryread.Window) []namespaceCount {
	byDoor := map[string]int{}
	for _, u := range users {
		if u.Level != auth.LevelPublicRegistration {
			continue
		}
		at := time.UnixMilli(u.CreatedAt)
		if at.Before(w.Start) || at.After(w.End) {
			continue
		}
		byDoor[u.Namespace]++
	}
	counts := make([]namespaceCount, 0, len(byDoor))
	for door, n := range byDoor {
		counts = append(counts, namespaceCount{Namespace: door, Count: n})
	}
	slices.SortFunc(counts, func(a, b namespaceCount) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		if a.Namespace < b.Namespace {
			return -1
		}
		return 1
	})
	return counts
}

// "z node restarts"
//
// Every start writes node:started as its second step, and a start that cannot
// write it does not start.
func (s *QNTXServer) restartsIn(w sentryread.Window) (int, string) {
	if s.held == nil {
		return 0, "this node holds no stores"
	}
	var store namespaces.Reading = s.held.Served()
	if s.held.KeepsSystem() {
		system, err := s.held.Read(auth.NamespaceSystem)
		if err != nil {
			return 0, err.Error()
		}
		store = system
	}
	return startsOf(store, s.nodeActor(), w)
}

func startsOf(store namespaces.Reading, node string, w sentryread.Window) (int, string) {
	found, err := store.GetAttestations(ats.AttestationFilter{
		Predicates: []string{PredicateStarted},
		Subjects:   []string{node},
		TimeStart:  types.BoundAt(w.Start),
		TimeEnd:    types.BoundAt(w.End),
		Limit:      ats.EveryRow,
	})
	if err != nil {
		return 0, "the starts could not be read: " + err.Error()
	}
	n := 0
	for _, as := range found {
		if slices.Contains(as.Predicates, PredicateStarted) && slices.Contains(as.Subjects, node) &&
			!as.Timestamp.Before(w.Start) && !as.Timestamp.After(w.End) {
			n++
		}
	}
	return n, ""
}

// "top 3 handler failures"
func (s *QNTXServer) failedHandlers(w sentryread.Window) ([]async.HandlerFailures, string) {
	if s.daemon.GetQueue() == nil {
		return nil, "this node runs no Pulse queue"
	}
	failed, err := s.daemon.GetQueue().FailedHandlersSince(w.Start, reportTop)
	if err != nil {
		return nil, err.Error()
	}
	return failed, ""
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

// metricQuery narrows a question to one metric of this node's environment.
func metricQuery(name, kind, env string) string {
	q := "metric.name:" + name + " metric.type:" + kind
	if env != "" {
		q += " environment:" + env
	}
	return q
}

// "CPU over 7 days graph", "MEM over 7 days graph", "host swap over 7d graph"
func gaugeSeries(ctx context.Context, sentry sentryAsker, name, env string, w sentryread.Window) series {
	points, err := sentry.Series(ctx, sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics,
		YAxis:   "avg(value," + name + ",gauge,-)",
		Query:   metricQuery(name, "gauge", env),
		Bucket:  reportBucket,
		Window:  w,
	})
	if err != nil {
		return series{Err: err.Error()}
	}
	return series{Points: points}
}

// "7d total host.net.in", "7d total host.net.out"
//
// The gauge is bytes per second over the minute before each sample, so the
// week's bytes are every sample times its minute: the mean, times how many,
// times sixty.
func netTotal(ctx context.Context, sentry sentryAsker, name, env string, w sentryread.Window) total {
	avg, count := "avg(value,"+name+",gauge,-)", "count(value,"+name+",gauge,-)"
	rows, err := sentry.Table(ctx, sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics,
		Fields:  []string{avg, count},
		Query:   metricQuery(name, "gauge", env),
		Window:  w,
	})
	if err != nil {
		return total{Err: err.Error()}
	}
	if len(rows) == 0 {
		return total{}
	}
	return total{Bytes: number(rows[0][avg]) * number(rows[0][count]) * 60}
}

// "boot.subsystem.took over 7 days"
func bootSteps(ctx context.Context, sentry sentryAsker, env string, w sentryread.Window) ([]bootStep, string) {
	const name = "qntx.boot.subsystem.took"
	avg, maxOf, count := "avg(value,"+name+",distribution,-)", "max(value,"+name+",distribution,-)", "count(value,"+name+",distribution,-)"
	rows, err := sentry.Table(ctx, sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics,
		Fields:  []string{"subsystem", avg, maxOf, count},
		Query:   metricQuery(name, "distribution", env),
		Sort:    "-" + maxOf,
		Limit:   50,
		Window:  w,
	})
	if err != nil {
		return nil, err.Error()
	}
	steps := make([]bootStep, 0, len(rows))
	for _, row := range rows {
		steps = append(steps, bootStep{
			Subsystem: text(row["subsystem"]),
			AvgMs:     number(row[avg]),
			MaxMs:     number(row[maxOf]),
			Samples:   int(number(row[count])),
		})
	}
	return steps, ""
}

// "query took over 7d, top three slowest query"
//
// Only the times: no query's text is recorded, so the slowest are named by how
// long they took and not by what they asked (ADR-042).
func queryTook(ctx context.Context, sentry sentryAsker, env string, w sentryread.Window) (queryTimes, string) {
	const name = "qntx.query.took"
	p50, p95 := "p50(value,"+name+",distribution,millisecond)", "p95(value,"+name+",distribution,millisecond)"
	maxOf, count := "max(value,"+name+",distribution,millisecond)", "count(value,"+name+",distribution,millisecond)"
	rows, err := sentry.Table(ctx, sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics,
		Fields:  []string{p50, p95, maxOf, count},
		Query:   metricQuery(name, "distribution", env),
		Window:  w,
	})
	if err != nil {
		return queryTimes{}, err.Error()
	}
	if len(rows) == 0 {
		return queryTimes{}, ""
	}
	return queryTimes{
		P50Ms:   number(rows[0][p50]),
		P95Ms:   number(rows[0][p95]),
		MaxMs:   number(rows[0][maxOf]),
		Samples: int(number(rows[0][count])),
	}, ""
}

// "top 3 4xx, top 3 5xx"
//
// Every request answered 400 or above is logged as "http METHOD PATH STATUS"
// with its path and status (accesslog.go).
func statusesIn(ctx context.Context, sentry sentryAsker, env string, w sentryread.Window, from, below int) statusRanks {
	const status = "tags[status,number]"
	query := `message:"http *" AND ` + status + `:>=` + strconv.Itoa(from) + ` AND ` + status + `:<` + strconv.Itoa(below)
	if env != "" {
		query += " AND environment:" + env
	}
	rows, err := sentry.Table(ctx, sentryread.TableQuery{
		Dataset: sentryread.DatasetLogs,
		Fields:  []string{"path", status, "count()"},
		Query:   query,
		Sort:    "-count()",
		Limit:   reportTop,
		Window:  w,
	})
	if err != nil {
		return statusRanks{Err: err.Error()}
	}
	ranks := make([]statusRank, 0, len(rows))
	for _, row := range rows {
		ranks = append(ranks, statusRank{Path: text(row["path"]), Status: int(number(row[status])), Count: int(number(row["count()"]))})
	}
	return statusRanks{Ranks: ranks}
}

// "Sentry Error ingest still dead."
//
// "its not clear that sentry isnt healthy"
//
// What Sentry did with the error events of the week, from Sentry's own count
// of what it took and what it dropped: an event it dropped is in none of the
// other sections. Counted in whole hours, as Sentry counts them, and of the
// whole project, since an outcome carries no environment.
func errorEventsIn(ctx context.Context, sentry sentryAsker, w sentryread.Window) errorEvents {
	hours := sentryread.Window{Start: w.Start.UTC().Truncate(time.Hour), End: w.End.UTC().Truncate(time.Hour)}
	outcomes, err := sentry.Outcomes(ctx, sentryread.CategoryError, hours)
	if err != nil {
		return errorEvents{Err: err.Error()}
	}
	// What was taken first, then what was dropped most.
	slices.SortStableFunc(outcomes, func(a, b sentryread.Outcome) int {
		if (a.Outcome == outcomeAccepted) != (b.Outcome == outcomeAccepted) {
			if a.Outcome == outcomeAccepted {
				return -1
			}
			return 1
		}
		return int(b.Count - a.Count)
	})
	return errorEvents{Outcomes: outcomes}
}

// outcomeAccepted is Sentry's outcome for an event it took.
const outcomeAccepted = "accepted"

// "weekly cybernetic loop is missing"
//
// The three error lines the node logged most in the week, with how often: a
// flush that fails every five seconds or a node that refuses a connection is
// a line here in the week it happens.
func errorLinesIn(ctx context.Context, sentry sentryAsker, env string, w sentryread.Window) errorLines {
	query := "severity:error"
	if env != "" {
		query += " AND environment:" + env
	}
	rows, err := sentry.Table(ctx, sentryread.TableQuery{
		Dataset: sentryread.DatasetLogs,
		Fields:  []string{"message", "count()"},
		Query:   query,
		Sort:    "-count()",
		Limit:   reportTop,
		Window:  w,
	})
	if err != nil {
		return errorLines{Err: err.Error()}
	}
	lines := make([]errorLine, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, errorLine{Message: text(row["message"]), Count: int(number(row["count()"]))})
	}
	return errorLines{Lines: lines}
}

// "downtime over last week", "downtime over last 3 weeks"
//
// Minutes without a CPU sample, counted a whole day at a time back from now, the
// day Sentry's samples begin counted from its first sample.
func downtimeUpTo(ctx context.Context, sentry sentryAsker, env string, now time.Time) downtime {
	end := now.UTC()
	w := sentryread.Window{Start: end.Add(-reportThreeWeeks), End: end}
	query := metricQuery("qntx.host.cpu", "gauge", env)
	points, err := sentry.Series(ctx, sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics,
		YAxis:   "count(value,qntx.host.cpu,gauge,-)",
		Query:   query,
		Bucket:  reportBucket,
		Window:  w,
	})
	if err != nil {
		return downtime{Err: err.Error()}
	}
	// The first sample Sentry holds in the window: the day it falls in was not
	// down before it.
	rows, err := sentry.Table(ctx, sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics,
		Fields:  []string{"timestamp"},
		Query:   query,
		Sort:    "timestamp",
		Limit:   1,
		Window:  w,
	})
	if err != nil {
		return downtime{Err: err.Error()}
	}
	var first time.Time
	if len(rows) > 0 {
		if at, err := time.Parse(time.RFC3339, text(rows[0]["timestamp"])); err == nil {
			first = at.UTC()
		}
	}
	return downtimeFrom(points, end, reportBucket, first)
}

// downtimeFrom reads a sample count per bucket. A bucket holds a sample a minute
// when the node was up all of it. Buckets before the first sample Sentry holds
// are not counted: no data yet is not down. When first is known, the bucket it
// falls in is counted from it.
func downtimeFrom(points []sentryread.Point, end time.Time, bucket time.Duration, first time.Time) downtime {
	var d downtime
	weekStart := end.Add(-reportWeek)
	started := false
	for _, p := range points {
		if !p.At.Before(end) {
			continue
		}
		minutes := int(bucket / time.Minute)
		if !started {
			if p.Value <= 0 {
				continue
			}
			started = true
			d.Since = p.At
			if !first.IsZero() && !first.Before(p.At) && first.Before(p.At.Add(bucket)) {
				d.Since = first
				minutes = int(math.Round(p.At.Add(bucket).Sub(first).Minutes()))
			}
		}
		missing := minutes - int(math.Round(p.Value))
		if missing < 0 {
			missing = 0
		}
		d.ThreeWeeksMinutes += missing
		if !p.At.Before(weekStart) {
			d.WeekMinutes += missing
		}
	}
	if !started {
		d.Err = "Sentry holds no CPU sample in the last three weeks"
	}
	return d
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
