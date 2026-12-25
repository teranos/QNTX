package server

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/sentryread"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// "for a user that is one of the root identities, i want to receive a weekly report."

var reportEnd = time.Date(2026, 9, 25, 10, 0, 0, 0, time.UTC)

func madeAt(t *testing.T, store ats.AttestationStore, id string, at time.Time, predicate, subject string) {
	t.Helper()
	require.NoError(t, store.CreateAttestation(&types.As{
		ID: id, Subjects: []string{subject}, Predicates: []string{predicate}, Contexts: []string{"garden"},
		Actors: []string{"did:key:z6Mkgarden"}, Timestamp: at, CreatedAt: at, Source: "test",
	}))
}

// "y attestations got created per namespace"
//
// 「[Fable 5.2] No store reads by time alone and no read pages past its limit, so a week」
// 「[Fable 5.2] that fills a read is split and read in halves. The store is the one」
// 「[Fable 5.2] production reads through, because the split depends on the store reading by」
// 「[Fable 5.2] time.」
func TestAWeekOfAttestationsIsReadPastTheReadLimit(t *testing.T) {
	store, err := storage.NewStore(":memory:", zap.NewNop().Sugar(), auth.NamespaceDefault())
	require.NoError(t, err)
	start := reportEnd.Add(-reportWeek)
	for i := range 7 {
		madeAt(t, store, "AS-IN-"+string(rune('A'+i)), start.Add(time.Duration(i+1)*time.Hour), "said", "tim")
	}
	madeAt(t, store, "AS-BEFORE", start.Add(-time.Hour), "said", "tim")
	madeAt(t, store, "AS-AFTER", reportEnd.Add(time.Hour), "said", "tim")

	var seen []time.Time
	require.NoError(t, attestationsMadeIn(store, start, reportEnd, 3, func(at time.Time) { seen = append(seen, at) }))
	require.Len(t, seen, 7)
	for _, at := range seen {
		assert.False(t, at.Before(start) || at.After(reportEnd), "%s is outside the week", at)
	}
}

// timelessStore reads every row whatever window it is asked for: the store
// this test is about, since the test store now reads by time as the node's does.
type timelessStore struct{ ats.AttestationStore }

func (s timelessStore) GetAttestations(filter ats.AttestationFilter) ([]*types.As, error) {
	filter.TimeStart, filter.TimeEnd = types.Unbounded(), types.Unbounded()
	return s.AttestationStore.GetAttestations(filter)
}

// 「[Fable 5.2] A store that does not read by time cannot be read by splitting the week, and」
// 「[Fable 5.2] says so rather than splitting forever or drawing a wrong line.」
func TestAStoreThatDoesNotReadByTimeIsNotRead(t *testing.T) {
	reading, _ := createTestStore(t)
	store := timelessStore{reading}
	start := reportEnd.Add(-reportWeek)
	madeAt(t, store, "AS-IN", start.Add(time.Hour), "said", "tim")
	for i := range 3 {
		madeAt(t, store, "AS-BEFORE-"+string(rune('A'+i)), start.Add(-time.Duration(i+1)*time.Hour), "said", "tim")
	}

	err := attestationsMadeIn(store, start, reportEnd, 3, func(time.Time) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not read by time")
}

// "a restart is a line, a vertical line"
//
// 「[Fable 5.2] The starts are when this node started in the week, the earliest first: a」
// 「[Fable 5.2] line is drawn at each, so the times are kept and not how many there were.」
func TestTheStartsAreWhenThisNodeStartedInTheWeek(t *testing.T) {
	store, _ := createTestStore(t)
	w := sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd}
	madeAt(t, store, "AS-S2", reportEnd.Add(-2*time.Hour), PredicateStarted, "did:key:z6Mkgarden")
	madeAt(t, store, "AS-S1", reportEnd.Add(-48*time.Hour), PredicateStarted, "did:key:z6Mkgarden")
	madeAt(t, store, "AS-OTHER", reportEnd.Add(-2*time.Hour), PredicateStarted, "did:key:z6Mkorchard")
	madeAt(t, store, "AS-OLD", reportEnd.Add(-10*24*time.Hour), PredicateStarted, "did:key:z6Mkgarden")

	starts, said := startsOf(store, "did:key:z6Mkgarden", w)
	assert.Empty(t, said)
	require.Len(t, starts, 2)
	assert.True(t, starts[0].Equal(reportEnd.Add(-48*time.Hour)), "%s", starts[0])
	assert.True(t, starts[1].Equal(reportEnd.Add(-2*time.Hour)), "%s", starts[1])
}

// 「[Opus 5.6] ofQ is q's machine, one of those that report into production.」
var ofQ = sentFrom{environment: "production", machine: "q-api-box"}

// 「[Opus 5.6] keepsQuestions answers as answeringSentry does, and keeps what each question was narrowed to.」
type keepsQuestions struct {
	answeringSentry
	queries []string
}

func (k *keepsQuestions) Series(ctx context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	k.queries = append(k.queries, q.Query)
	return k.answeringSentry.Series(ctx, q)
}

func (k *keepsQuestions) Table(ctx context.Context, q sentryread.TableQuery) ([]map[string]any, error) {
	k.queries = append(k.queries, q.Query)
	return k.answeringSentry.Table(ctx, q)
}

// 「[Opus 5.6] q and k report into one environment: every question of a node's report names its own machine,」
// 「[Opus 5.6] by the name Sentry was started with, or the hostname where am.toml says none.」
func TestAReportIsOfItsOwnMachine(t *testing.T) {
	hostname, err := os.Hostname()
	require.NoError(t, err)
	for said, machine := range map[string]string{"q-api-box": "q-api-box", "": hostname} {
		s := rootKnowingServer(t)
		s.sentryEnvironment = "production"
		s.sentryConfig.ServerName = said
		asked := &keepsQuestions{}
		r := s.gatherReport(context.Background(), reportEnd, asked, nil)
		require.Empty(t, r.SentryErr)
		require.NotEmpty(t, asked.queries)
		for _, query := range asked.queries {
			assert.Contains(t, strings.Fields(query), "environment:production")
			assert.Contains(t, strings.Fields(query), "sentry.server.address:"+machine)
		}
	}
}

// 「[Fable 5.2] seriesOf is a Sentry that answers every series with what it holds, and no table.」
type seriesOf map[string][]sentryread.Point

func (s seriesOf) Series(_ context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	return s, nil
}

func (seriesOf) Table(_ context.Context, q sentryread.TableQuery) ([]map[string]any, error) {
	return nil, errors.Newf("no table of %v is held here", q.Fields)
}

// "and downtime is an area"
//
// 「[Fable 5.2] Each half hour Sentry holds no CPU reading of is downtime, and half hours」
// 「[Fable 5.2] that follow each other are one area. The half hours before the first reading」
// 「[Fable 5.2] are not down, and a half hour Sentry does not hold whole is not read.」
func TestDowntimeIsEachHalfHourWithNoReading(t *testing.T) {
	const count = "count(value,qntx.host.cpu,gauge,-)"
	start := reportEnd.Add(-reportWeek)
	at := func(halfHours int) time.Time { return start.Add(time.Duration(halfHours) * reportUnread) }
	held := seriesOf{count: {
		{At: at(0), Value: 0}, {At: at(1), Value: 0}, // before Sentry held anything
		{At: at(2), Value: 30},
		{At: at(3), Value: 0}, {At: at(4), Value: 0}, // down an hour
		{At: at(5), Value: 29}, // a restart: a reading short, and not an area
		{At: at(6), Value: 0},  // down half an hour
		{At: at(7), Value: 30},
		{At: at(8), Value: 0, Partial: true}, // still being taken in
	}}

	down, said := unreadIn(context.Background(), held, ofQ, sentryread.Window{Start: start, End: reportEnd})
	assert.Empty(t, said)
	require.Len(t, down, 2)
	assert.True(t, down[0].Start.Equal(at(3)) && down[0].End.Equal(at(5)), "%v", down[0])
	assert.True(t, down[1].Start.Equal(at(6)) && down[1].End.Equal(at(7)), "%v", down[1])

	_, said = unreadIn(context.Background(), seriesOf{count: {{At: at(0), Value: 0}}}, ofQ, sentryread.Window{Start: start, End: reportEnd})
	assert.Contains(t, said, "Sentry holds no CPU reading of this week")
}

// 「[Fable 5.2] rowsOf is a Sentry whose table answers a full question for any window longer」
// 「[Fable 5.2] than full, and one row for a shorter one. It keeps what it was asked.」
type rowsOf struct {
	full  time.Duration
	asked *[]sentryread.TableQuery
}

func (rowsOf) Series(context.Context, sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	return nil, errors.New("no series is held here")
}

func (r rowsOf) Table(_ context.Context, q sentryread.TableQuery) ([]map[string]any, error) {
	*r.asked = append(*r.asked, q)
	var from, to time.Time
	for _, word := range strings.Fields(q.Query) {
		if rest, found := strings.CutPrefix(word, "timestamp:>="); found {
			from, _ = time.Parse(time.RFC3339, rest)
		} else if rest, found := strings.CutPrefix(word, "timestamp:<"); found {
			to, _ = time.Parse(time.RFC3339, rest)
		}
	}
	if to.Sub(from) > r.full {
		return make([]map[string]any, sentryRows), nil
	}
	return []map[string]any{{"timestamp": from.Format(time.RFC3339), "value": 12.5}}, nil
}

// 「[Fable 5.2] A question of Sentry answers a hundred rows. A week that holds more is asked」
// 「[Fable 5.2] in halves, each bounded in the question itself, so no restart and no query」
// 「[Fable 5.2] of the week is left out of its chart.」
func TestAWeekOfMoreRowsThanAQuestionHoldsIsAskedInHalves(t *testing.T) {
	w := sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd}
	var asked []sentryread.TableQuery
	rows, err := everyRow(context.Background(), rowsOf{full: 48 * time.Hour, asked: &asked}, sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics, Fields: []string{"timestamp", "value"}, Query: "metric.name:qntx.query.took", Window: w,
	}, w)
	require.NoError(t, err)
	// 「[Fable 5.2] The week and its two halves are each a full question; the four quarters each answer their row.」
	assert.Len(t, rows, 4)
	require.Len(t, asked, 7)
	assert.Equal(t, "metric.name:qntx.query.took timestamp:>=2026-09-18T10:00:00Z timestamp:<2026-09-25T10:00:00Z", asked[0].Query)
	for _, q := range asked {
		assert.Equal(t, sentryRows, q.Limit)
		assert.Equal(t, w, q.Window, "every half is asked over the period the week is")
	}

	// 「[Fable 5.2] A minute that still fills a question is said, and not drawn short.」
	asked = nil
	_, err = everyRow(context.Background(), rowsOf{full: 0, asked: &asked}, sentryread.TableQuery{Query: "metric.name:qntx.query.took", Window: w}, w)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a question answers no more")
}

// 「[Fable 5.2] A Sentry that answers, for the report's questions: every line a steady 40,」
// 「[Fable 5.2] a reading a minute but for one hour two days before the week ends, one boot」
// 「[Fable 5.2] of four seconds and one query.」
type answeringSentry struct{}

func (answeringSentry) Series(_ context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	series := map[string][]sentryread.Point{}
	down := q.Window.End.Add(-48 * time.Hour)
	for _, y := range q.YAxes {
		for at := q.Window.Start.Truncate(q.Bucket); at.Before(q.Window.End); at = at.Add(q.Bucket) {
			p := sentryread.Point{At: at, Value: 40, Partial: at.Before(q.Window.Start) || at.Add(q.Bucket).After(q.Window.End)}
			if strings.HasPrefix(y, "count(") {
				p.Value = q.Bucket.Minutes()
				if !at.Before(down) && at.Before(down.Add(time.Hour)) {
					p.Value = 0
				}
			}
			// 「[Fable 5.2] The one half hour a query was timed in is the one an hour before the week ends.」
			if strings.HasPrefix(y, "max(") {
				p.Value = 0
				if at.Equal(q.Window.End.Add(-time.Hour)) {
					p.Value = 12.5
				}
			}
			series[y] = append(series[y], p)
		}
	}
	return series, nil
}

func (answeringSentry) Table(_ context.Context, q sentryread.TableQuery) ([]map[string]any, error) {
	switch q.Fields[0] {
	case "trace":
		return []map[string]any{{"trace": "012ddd478bad4888afee412ee5a58f68", "sum(value)": 4000.0,
			"min(timestamp_precise)": float64(q.Window.End.Add(-24 * time.Hour).UnixNano())}}, nil
	}
	return nil, errors.Newf("the report asked Sentry for a table of %v, which this test holds none of", q.Fields)
}

// 「[Fable 5.2] What Sentry holds of the week is gathered as when each thing happened: a」
// 「[Fable 5.2] point each three hours, each boot, each query, each span of downtime.」
func TestTheWeekIsGatheredAsWhenEachThingHappened(t *testing.T) {
	s := rootKnowingServer(t)
	r := s.gatherReport(context.Background(), reportEnd, answeringSentry{}, nil)
	for _, said := range []string{r.SentryErr, r.Load.Err, r.BootsErr, r.QueriesErr, r.DownErr, r.StartsErr, r.MadeErr} {
		assert.Empty(t, said)
	}
	// 「[Fable 5.2] The week begins an hour into a three-hour bin: 57 bins hold a part of it.」
	for _, line := range [][]sentryread.Point{r.Load.CPU, r.Load.Memory, r.Load.Swap, r.Load.NetIn, r.Load.NetOut} {
		assert.Len(t, line, 57)
	}
	require.Len(t, r.Boots, 1)
	assert.InDelta(t, 4, r.Boots[0].Seconds, 1e-9, "Sentry holds milliseconds")
	assert.WithinDuration(t, reportEnd.Add(-24*time.Hour), r.Boots[0].At, time.Millisecond)
	require.Len(t, r.Queries, 1)
	assert.Equal(t, 12.5, r.Queries[0].Ms)
	assert.True(t, r.Queries[0].At.Equal(reportEnd.Add(-time.Hour).Add(15*time.Minute)), "the middle of its half hour: %v", r.Queries[0].At)
	require.Len(t, r.Down, 1)
	assert.True(t, r.Down[0].Start.Equal(reportEnd.Add(-48*time.Hour)) && r.Down[0].End.Equal(reportEnd.Add(-47*time.Hour)), "%v", r.Down[0])
}

// 「[Fable 5.2] The week a report names ends where the last whole three hours ended, so its header and」
// 「[Fable 5.2] its charts name the same week.」
func TestTheWeekEndsWhereTheLastWholeThreeHoursEnded(t *testing.T) {
	assert.True(t, weekEndingBy(time.Date(2026, 12, 24, 19, 50, 41, 0, time.UTC)).Equal(time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)))
	assert.True(t, weekEndingBy(time.Date(2026, 12, 25, 1, 13, 0, 0, time.UTC)).Equal(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)))
	assert.True(t, weekEndingBy(time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC)).Equal(time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC)))
	// 「[Fable 5.2] A report made on another clock ends on UTC's three hours, as Sentry's buckets and the charts do.」
	assert.True(t, weekEndingBy(time.Date(2026, 12, 24, 20, 50, 0, 0, time.FixedZone("CET", 3600))).Equal(time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)))
}

// 「[Fable 5.2] A node can time thousands of queries a week and Sentry answers a hundred rows a question:」
// 「[Fable 5.2] the report asks one question for the slowest of each half hour, and never a row.」
func TestTheQueriesOfAWeekAreOneQuestion(t *testing.T) {
	asked := &countingSentry{}
	w := sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd}
	queries, said := queriesIn(context.Background(), asked, ofQ, w)
	require.Empty(t, said)
	assert.Equal(t, 1, asked.series)
	assert.Zero(t, asked.tables)
	assert.Equal(t, []string{"max(value,qntx.query.took,distribution,millisecond)"}, asked.last.YAxes)
	assert.Equal(t, 30*time.Minute, asked.last.Bucket)
	assert.Equal(t, "metric.type:distribution environment:production sentry.server.address:q-api-box", asked.last.Query)
	// 「[Fable 5.2] A half hour nothing was timed in holds no mark, and the first one stands inside the week.」
	require.Len(t, queries, 2)
	assert.True(t, queries[0].At.Equal(w.Start), "%v", queries[0].At)
	assert.Equal(t, 62369.3, queries[1].Ms)
	assert.True(t, queries[1].At.Equal(reportEnd.Add(-45*time.Minute)), "%v", queries[1].At)
}

// 「[Fable 5.2] countingSentry answers the slowest query of three half hours: the one the week begins」
// 「[Fable 5.2] in the middle of, one nothing was timed in, and the one an hour before the week ends.」
type countingSentry struct {
	series, tables int
	last           sentryread.SeriesQuery
}

func (c *countingSentry) Series(_ context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	c.series, c.last = c.series+1, q
	return map[string][]sentryread.Point{q.YAxes[0]: {
		{At: q.Window.Start.Add(-20 * time.Minute), Value: 8, Partial: true},
		{At: q.Window.Start.Add(10 * time.Minute), Value: 0},
		{At: q.Window.End.Add(-time.Hour), Value: 62369.3},
	}}, nil
}

func (c *countingSentry) Table(context.Context, sentryread.TableQuery) ([]map[string]any, error) {
	c.tables++
	return nil, nil
}

// 「[Fable 5.2] weekOf is a week of a node as the report gathers it: two restarts, one of」
// 「[Fable 5.2] which Sentry holds the boot of, an hour down, a namespace that was read and」
// 「[Fable 5.2] one that was not, and one query.」
func weekOf() Report {
	start := reportEnd.Add(-reportWeek)
	line := func(value float64) []sentryread.Point {
		var points []sentryread.Point
		for at := start.Truncate(reportBucket); at.Before(reportEnd); at = at.Add(reportBucket) {
			points = append(points, sentryread.Point{At: at, Value: value})
		}
		return points
	}
	return Report{
		Node:   "did:key:z6Mkgardennode",
		Name:   "garden.test",
		Window: sentryread.Window{Start: start, End: reportEnd},
		Starts: []time.Time{start.Add(24 * time.Hour), start.Add(48 * time.Hour)},
		Boots:  []bootTook{{At: start.Add(24*time.Hour + 2*time.Second), Seconds: 4}},
		Made: []namespaceMade{
			{Namespace: "default", Buckets: map[int64]int{start.Add(30 * time.Hour).Truncate(reportBucket).Unix(): 12}},
			{Namespace: "orchard", Err: "reading it took longer than 40 seconds"},
		},
		Load:    load{CPU: line(40), Memory: line(60), Swap: line(5), NetIn: line(120000), NetOut: line(80000)},
		Queries: []queryTook{{At: reportEnd.Add(-time.Hour), Ms: 12.5}},
		Down:    []sentryread.Window{{Start: start.Add(72 * time.Hour), End: start.Add(73 * time.Hour)}},
	}
}

// 「[Fable 5.2] aPicture is a PNG twice as wide as the mail shows a chart, as chronopy draws one.」
func aPicture() []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 2*chartWidth, 800))); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func drawsAPicture(context.Context, map[string]any) ([]byte, error) { return aPicture(), nil }

// 「[Fable 5.2] drawn keeps every chart the report asked to have drawn, and answers each with a picture.」
type drawn struct{ charts []map[string]any }

func (d *drawn) draw(_ context.Context, chart map[string]any) ([]byte, error) {
	d.charts = append(d.charts, chart)
	return aPicture(), nil
}

// "per QNTX, no clusterwide combined view, just show each one."
//
// 「[Fable 5.2] The mail is the node under its own name and DID, then its week as three」
// 「[Fable 5.2] chronographs, each a picture the html shows inline. What was called useless」
// 「[Fable 5.2] is not in it.」
func TestTheReportIsTheNodeAndItsThreeChronographs(t *testing.T) {
	d := &drawn{}
	mail, err := renderReport(context.Background(), weekOf(), d.draw)
	require.NoError(t, err)
	html, text := nodeBody(t, mail, services.MailHTML), nodeBody(t, mail, services.MailText)

	assert.Equal(t, reportHandlerName, mail.Name)
	require.Len(t, mail.Inline, 3)
	require.Len(t, d.charts, 3)
	for i, want := range []struct{ id, title string }{{"load", loadTitle}, {"made", madeTitle}, {"net", netTitle}} {
		assert.Equal(t, want.id, mail.Inline[i].ContentID)
		assert.Equal(t, want.title, d.charts[i]["title"])
		// 「[Fable 5.2] The picture is shown at the mail's width, as tall as that makes it.」
		assert.Contains(t, html, `<img src="cid:`+want.id+`" width="600" height="400"`)
		assert.Contains(t, text, want.title+"\n  A chart, in this mail's html.\n")
		_, err := png.Decode(bytes.NewReader(mail.Inline[i].Data))
		require.NoError(t, err, want.id)
	}
	for _, body := range []string{html, text} {
		assert.Contains(t, body, "garden.test")
		assert.Contains(t, body, "did:key:z6Mkgardennode")
		assert.Contains(t, body, "orchard is not in this chart: reading it took longer than 40 seconds")
		for _, gone := range []string{"Restarts", "Downtime last", "Users registered", "Top 3", "Error events", "boot.subsystem.took", "Mean:", "p50"} {
			assert.NotContains(t, body, gone)
		}
	}
}

// 「[Fable 5.2] Every chart is the week in the zone the mail names, three hours a bin, at」
// 「[Fable 5.2] the mail's width.」
func TestEveryChartIsTheWeekTheMailNames(t *testing.T) {
	for _, c := range weekOf().charts("#242427") {
		require.NotNil(t, c.chart, c.title)
		assert.Equal(t, reportEnd.Add(-reportWeek).Unix(), c.chart["t0"], c.title)
		assert.Equal(t, reportEnd.Unix(), c.chart["t1"], c.title)
		assert.Equal(t, 10800, c.chart["size"], c.title)
		assert.Equal(t, "UTC", c.chart["tz"], c.title)
		assert.Equal(t, true, c.chart["together"], c.title)
		assert.Equal(t, "#242427", c.chart["background"], c.title)
		assert.Equal(t, chartWidth, c.chart["width"], c.title)
	}
}

// "in my view the lines can be between yellow and purple, purple being a longer
// boot time restart than yellow, which is more normal ."
//
// 「[Fable 5.2] A restart is a band a second wide at its start. The one Sentry holds the」
// 「[Fable 5.2] boot of carries how long the boot took, which chronopy colours on the run;」
// 「[Fable 5.2] the one it holds none of is grey, and the legend says both.」
func TestARestartIsALineColouredByHowLongItsBootTook(t *testing.T) {
	r := weekOf()
	c := r.loadChart("#242427")
	require.NotNil(t, c.chart)
	bands := c.chart["bands"].([][]any)
	require.Len(t, bands, 3)
	first, second := r.Starts[0].Unix(), r.Starts[1].Unix()
	assert.Equal(t, []any{first, first + 1, "", 4.0}, bands[0])
	assert.Equal(t, []any{second, second + 1, "", chartGrey}, bands[1])
	assert.Equal(t, map[string]any{"low": 4.0, "high": 4.0, "colours": []string{chartYellow, chartPurple}}, c.chart["run"])
	assert.Equal(t, []any{
		[]any{[]string{chartYellow, chartPurple}, "restart, by how long the boot took", "4 s", "4 s"},
		[]any{chartGrey, "restart, boot time not recorded"},
		[]any{chartRed, "downtime: half an hour with no reading"},
	}, c.chart["legend"])
	assert.Equal(t, "percent of what garden.test has", c.chart["unit"])
	assert.Equal(t, []string{"CPU", "memory", "swap"}, c.chart["order"])
}

// 「[Fable 5.2] A boot is one start's: the nearest within a minute. Two starts a few seconds」
// 「[Fable 5.2] apart do not share one, and a boot an hour away is no start's.」
func TestABootIsTheStartsItIsNearest(t *testing.T) {
	at := reportEnd.Add(-24 * time.Hour)
	starts := []time.Time{at, at.Add(10 * time.Second), at.Add(time.Hour)}
	boots := []bootTook{{At: at.Add(-time.Second), Seconds: 80}, {At: at.Add(9 * time.Second), Seconds: 3}, {At: at.Add(2 * time.Hour), Seconds: 2}}
	took := bootsOf(starts, boots)
	require.Len(t, took, 3)
	require.NotNil(t, took[0])
	require.NotNil(t, took[1])
	assert.Equal(t, 80.0, *took[0])
	assert.Equal(t, 3.0, *took[1])
	assert.Nil(t, took[2])
}

// "and downtime is an area"
func TestDowntimeIsARedArea(t *testing.T) {
	r := weekOf()
	bands := r.loadChart("#242427").chart["bands"].([][]any)
	assert.Equal(t, []any{r.Down[0].Start.Unix(), r.Down[0].End.Unix(), "", chartRed}, bands[2])
}

// "the tally cancer about attestations"
//
// "but dont fucking delete iyt"
//
// 「[Fable 5.2] A line a namespace, three hours a point. A namespace that was not read is」
// 「[Fable 5.2] said under the chart and is not a line in it.」
func TestAttestationsAreALineANamespace(t *testing.T) {
	r := weekOf()
	c := r.madeChart("#242427")
	require.NotNil(t, c.chart)
	bin := reportEnd.Add(-reportWeek).Add(30 * time.Hour).Truncate(reportBucket).Unix()
	assert.Equal(t, [][]any{{bin, "default", 12}}, c.chart["events"])
	assert.Equal(t, []string{"default"}, c.chart["order"])
	assert.Equal(t, "attestations per 3 hours", c.chart["unit"])
	assert.Equal(t, []string{"orchard is not in this chart: reading it took longer than 40 seconds"}, c.said)

	r.Made = nil
	c = r.madeChart("#242427")
	assert.Nil(t, c.chart)
	assert.Equal(t, []string{"No attestation was made on garden.test in this week."}, c.said)
}

// "they become one chronograph over the week"
//
// 「[Fable 5.2] The network is two lines in kB a second, and each query is a mark in a panel」
// 「[Fable 5.2] of its own under them, in milliseconds. A week no query was timed in says so」
// 「[Fable 5.2] and has no such panel.」
func TestTheNetworkAndTheQueriesAreOneChronograph(t *testing.T) {
	r := weekOf()
	c := r.netChart("#242427")
	require.NotNil(t, c.chart)
	events := c.chart["events"].([][]any)
	assert.Contains(t, events, []any{r.Load.NetIn[0].At.Unix(), "net in", 120.0})
	assert.Contains(t, events, []any{r.Load.NetOut[0].At.Unix(), "net out", 80.0})
	assert.Contains(t, events, []any{reportEnd.Add(-time.Hour).Unix(), "query", 12.5})
	assert.Equal(t, map[string]string{"query": "milliseconds the slowest query of each half hour took"}, c.chart["apart"])
	assert.Equal(t, []string{"query"}, c.chart["points"])
	assert.Equal(t, "kB per second", c.chart["unit"])
	assert.Empty(t, c.said)

	r.Queries = nil
	c = r.netChart("#242427")
	require.NotNil(t, c.chart)
	assert.NotContains(t, c.chart, "apart")
	assert.NotContains(t, c.chart, "points")
	assert.Equal(t, []string{"No query was timed on garden.test in this week."}, c.said)
}

// 「[Fable 5.2] A chart that is not drawn says why where it would have stood, and the mail」
// 「[Fable 5.2] still goes out with the rest.」
func TestAChartThatIsNotDrawnSaysWhy(t *testing.T) {
	why := "the plugin chronopy, which draws it, is not on this node"
	mail, err := renderReport(context.Background(), weekOf(), func(context.Context, map[string]any) ([]byte, error) {
		return nil, errors.New(why)
	})
	require.NoError(t, err)
	assert.Empty(t, mail.Inline)
	for _, kind := range []services.MailBodyKind{services.MailHTML, services.MailText} {
		body := nodeBody(t, mail, kind)
		assert.Equal(t, 3, strings.Count(body, "This chart is not drawn: "+why), body)
		assert.NotContains(t, body, "cid:")
		assert.NotContains(t, body, "A chart, in this mail's html.")
		for _, title := range []string{loadTitle, madeTitle, netTitle} {
			assert.Contains(t, body, title)
		}
	}
}

// 「[Fable 5.2] What chronopy answered is read as the PNG it has to be: anything else is not」
// 「[Fable 5.2] put in the mail as a picture.」
func TestWhatIsDrawnHasToBeAPicture(t *testing.T) {
	mail, err := renderReport(context.Background(), weekOf(), func(context.Context, map[string]any) ([]byte, error) {
		return []byte("<svg/>"), nil
	})
	require.NoError(t, err)
	assert.Empty(t, mail.Inline)
	assert.Contains(t, nodeBody(t, mail, services.MailText), "what was drawn is 6 bytes that are not a PNG")
}

// "can you do it please to the degree that is feasible given sentry access?"
//
// 「[Fable 5.2] Without Sentry the report still goes out: the restarts the node keeps」
// 「[Fable 5.2] itself are drawn, each grey, and why Sentry was not asked is said once.」
func TestAReportWithoutSentrySaysWhyOnce(t *testing.T) {
	_, why := sentryOver(appcfg.SentryConfig{API: "https://sentry.example"}, nil)
	require.Error(t, why)

	r := weekOf()
	r.SentryErr, r.Load, r.Boots, r.Queries, r.Down = why.Error(), load{}, nil, nil, nil
	d := &drawn{}
	mail, err := renderReport(context.Background(), r, d.draw)
	require.NoError(t, err)
	require.Len(t, mail.Inline, 2, "the restarts and the attestations are the node's own")
	bands := d.charts[0]["bands"].([][]any)
	require.Len(t, bands, 2)
	for _, band := range bands {
		assert.Equal(t, chartGrey, band[3])
	}
	assert.Equal(t, []any{[]any{chartGrey, "restart, boot time not recorded"}}, d.charts[0]["legend"])
	assert.NotContains(t, d.charts[0], "run")
	for _, kind := range []services.MailBodyKind{services.MailHTML, services.MailText} {
		body := nodeBody(t, mail, kind)
		assert.Equal(t, 1, strings.Count(body, "sentry.organization"), body)
		assert.NotContains(t, body, netTitle)
	}

	// 「[Fable 5.2] A node that keeps no start and no attestation of the week, and was not asked of Sentry, draws nothing.」
	s := rootKnowingServer(t)
	mail, err = renderReport(context.Background(), s.gatherReport(context.Background(), reportEnd, nil, why), drawsAPicture)
	require.NoError(t, err)
	assert.Empty(t, mail.Inline)
	assert.Equal(t, 1, strings.Count(nodeBody(t, mail, services.MailText), "sentry.organization"))
}

// "ADR-025 is DEAD ok?"
//
// "And the node gives Agents access to the MCP of Sentry"
//
// A node that consumes no Sentry MCP server is not asked through a token: the report says it consumes none.
func TestTheReportAsksSentryOnlyThroughTheNodesSentryMCP(t *testing.T) {
	s := rootKnowingServer(t)
	s.sentryConfig = appcfg.SentryConfig{API: "https://de.sentry.io", Organization: "garden", Project: "qntx-go"}
	_, why := s.sentryReader(context.Background())
	require.Error(t, why)
	assert.Contains(t, why.Error(), "the node consumes no MCP server sentry")
}

// The report goes to the ROOT User's primary address, as the node's own mail.
func TestTheReportIsMailedToTheRootUser(t *testing.T) {
	s := rootKnowingServer(t)
	users, _, err := auth.OpenUserTable(s.nodeDB, nil)
	require.NoError(t, err)
	require.NoError(t, users.Put(auth.User{ID: "USroot", Level: auth.LevelRoot, EmailAddresses: []string{"root@garden.test"}}))
	s.authHandler, err = auth.New(nil, "localhost", nil, 8770, 8820, 24, zap.NewNop().Sugar(),
		func(next http.HandlerFunc) http.HandlerFunc { return next },
		nil, users, false, []string{rootAccount}, nil)
	require.NoError(t, err)

	box := &kept{}
	mail := services.NewMailServer("token", zap.NewNop().Sugar())
	mail.Wire(services.MailWiring{From: services.MailFrom("Garden <mail@garden.test>"), Transport: services.Having[services.MailTransport](box),
		Recipients: services.Having[services.MailRecipients](s.mailRecipient), Records: s.mailRecords, Actor: services.MailActor("did:key:z6Mkgardennode")})
	s.nodeMailer = mail

	// 「[Fable 5.2] Sentry is not set up here and chronopy is not on this node; the report says both and goes.」
	s.sentryConfig = appcfg.SentryConfig{}
	sent, err := s.sendReport(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "root@garden.test", sent.GetTo())
	require.Len(t, box.mails, 1)
	assert.Equal(t, "root@garden.test", box.mails[0].To)
	assert.NotEmpty(t, sent.GetAttestationId())
}

// A ROOT User without an address gets no report, and the refusal says so.
func TestNoReportGoesToARootUserWithoutAnAddress(t *testing.T) {
	s := rootKnowingServer(t)
	users, _, err := auth.OpenUserTable(s.nodeDB, nil)
	require.NoError(t, err)
	require.NoError(t, users.Put(auth.User{ID: "USroot", Level: auth.LevelRoot}))
	s.authHandler, err = auth.New(nil, "localhost", nil, 8770, 8820, 24, zap.NewNop().Sugar(),
		func(next http.HandlerFunc) http.HandlerFunc { return next },
		nil, users, false, []string{rootAccount}, nil)
	require.NoError(t, err)

	box := &kept{}
	mail := services.NewMailServer("token", zap.NewNop().Sugar())
	mail.Wire(services.MailWiring{From: services.MailFrom("Garden <mail@garden.test>"), Transport: services.Having[services.MailTransport](box),
		Recipients: services.Having[services.MailRecipients](s.mailRecipient), Records: s.mailRecords, Actor: services.MailActor("did:key:z6Mkgardennode")})
	s.nodeMailer = mail
	s.sentryConfig = appcfg.SentryConfig{}

	_, err = s.sendReport(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no email address")
	assert.Empty(t, box.mails)
}

// nodeBody is the body of a kind a node mail is sent in.
func nodeBody(t *testing.T, m services.NodeMail, kind services.MailBodyKind) string {
	t.Helper()
	body, err := services.BodyOf(m.Bodies, kind)
	require.NoError(t, err)
	return body
}
