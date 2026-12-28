package server

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/sentryread"
)

// "ADR-025 is DEAD ok?"
//
// "And the node gives Agents access to the MCP of Sentry"

// askedSentry is the Sentry MCP server as the report asks it: every call kept, each answered by answer.
type askedSentry struct {
	mu     sync.Mutex
	calls  []map[string]any
	tools  []string
	answer func(tool string, arguments map[string]any) string
}

func (a *askedSentry) call(_ context.Context, tool string, arguments map[string]any) (json.RawMessage, error) {
	a.mu.Lock()
	a.tools = append(a.tools, tool)
	a.calls = append(a.calls, arguments)
	a.mu.Unlock()
	return json.RawMessage(a.answer(tool, arguments)), nil
}

func sentryAt(t *testing.T, asked *askedSentry) sentryAsker {
	t.Helper()
	sentry, err := sentryOver(appcfg.SentryConfig{API: "https://de.sentry.io", Organization: "garden", Project: "qntx-go"}, asked.call)
	require.NoError(t, err)
	// 「[Fable 5.2] It is asked when the report's week ends, unless a test says another time.」
	sentryIsAskedAt(t, reportEnd)
	return sentry
}

// 「[Fable 5.2] sentryIsAskedAt sets the clock a period is counted back from, for one test.」
func sentryIsAskedAt(t *testing.T, now time.Time) {
	t.Helper()
	was := sentryNow
	sentryNow = func() time.Time { return now }
	t.Cleanup(func() { sentryNow = was })
}

// 「[Fable 5.2] seriesSaidAt is when seriesSaid was answered, and seriesSaidWeek the week that ended then.」
var (
	seriesSaidAt   = time.Date(2026, 12, 24, 12, 10, 0, 0, time.UTC)
	seriesSaidWeek = sentryread.Window{Start: seriesSaidAt.Add(-reportWeek), End: seriesSaidAt}
)

// A table is asked with its fields named exactly, of the node's organization, region and project, over the
// window back from now; the rows are what Sentry's search_metrics answered (as it did on 2026-11-13).
func TestATableIsAskedOfTheNodesSentryMCPWithItsFieldsExactly(t *testing.T) {
	asked := &askedSentry{answer: func(string, map[string]any) string {
		return `{"resultType":"aggregates","results":[{"values":{"avg(value,qntx.host.net.in,gauge,-)":122886.49952453635,"count(value,qntx.host.net.in,gauge,-)":9913},"links":{"traceUrl":null}}]}`
	}}
	avg, count := "avg(value,qntx.host.net.in,gauge,-)", "count(value,qntx.host.net.in,gauge,-)"
	rows, err := sentryAt(t, asked).Table(context.Background(), sentryread.TableQuery{
		Dataset: sentryread.DatasetMetrics, Fields: []string{avg, count}, Query: "metric.name:qntx.host.net.in",
		Window: sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd},
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 9913.0, rows[0][count])

	require.Equal(t, []string{"search_metrics"}, asked.tools)
	assert.Equal(t, map[string]any{
		"organizationSlug": "garden", "regionUrl": "https://de.sentry.io", "projectSlug": "qntx-go",
		"query": "metric.name:qntx.host.net.in", "fields": []string{avg, count}, "period": "168h",
	}, asked.calls[0])
}

// 「[Fable 5.2] Logs are asked of search_logs, ranked and cut as they are asked for.」
func TestLogsAreAskedOfSearchLogs(t *testing.T) {
	asked := &askedSentry{answer: func(string, map[string]any) string { return `{"results":[]}` }}
	_, err := sentryAt(t, asked).Table(context.Background(), sentryread.TableQuery{
		Dataset: sentryread.DatasetLogs, Fields: []string{"message", "count()"}, Query: "severity:error", Sort: "-count()", Limit: 3,
		Window: sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"search_logs"}, asked.tools)
	assert.Equal(t, "-count()", asked.calls[0]["sort"])
	assert.Equal(t, 3, asked.calls[0]["limit"])
}

// 「[Fable 5.2] The shape Sentry's search_metrics answered a time series of two axes in on 2026-12-24, with values made up: the」
// 「[Fable 5.2] first bucket cut by the period, the last still running, and one the node sent nothing in.」
const seriesSaid = `{"resultType":"timeSeries","results":[],"timeSeries":{"requestedInterval":"3h","series":[
{"yAxis":"avg(value,qntx.host.cpu,gauge,-)","intervalMs":10800000,"bucketCount":4,"buckets":[
{"time":"2026-12-24T03:00:00.000Z","value":25.5,"incomplete":true,"incompleteReason":"EXCEEDS_QUERY_RANGE"},
{"time":"2026-12-24T06:00:00.000Z","value":14.5,"incomplete":false},
{"time":"2026-12-24T09:00:00.000Z","value":null,"incomplete":false},
{"time":"2026-12-24T12:00:00.000Z","value":12.5,"incomplete":true,"incompleteReason":"NOT_ELAPSED"}]},
{"yAxis":"avg(value,qntx.host.net.in,gauge,-)","intervalMs":10800000,"bucketCount":4,"buckets":[
{"time":"2026-12-24T03:00:00.000Z","value":500000,"incomplete":true,"incompleteReason":"EXCEEDS_QUERY_RANGE"},
{"time":"2026-12-24T06:00:00.000Z","value":220000,"incomplete":false},
{"time":"2026-12-24T09:00:00.000Z","value":190000,"incomplete":false},
{"time":"2026-12-24T12:00:00.000Z","value":170000,"incomplete":true,"incompleteReason":"NOT_ELAPSED"}]}]}}`

// 「[Fable 5.2] A series is one question for every axis: the tool's own time series over the period back from now, at the bucket」
// 「[Fable 5.2] asked for. A bucket Sentry holds no value in is not a point, and one it does not hold whole says so.」
func TestASeriesIsOneQuestionForEveryAxis(t *testing.T) {
	asked := &askedSentry{answer: func(string, map[string]any) string { return seriesSaid }}
	cpu, netIn := "avg(value,qntx.host.cpu,gauge,-)", "avg(value,qntx.host.net.in,gauge,-)"
	sentry := sentryAt(t, asked)
	sentryIsAskedAt(t, seriesSaidAt)
	series, err := sentry.Series(context.Background(), sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics, YAxes: []string{cpu, netIn}, Query: "metric.type:gauge environment:production",
		Bucket: reportBucket, Window: seriesSaidWeek,
	})
	require.NoError(t, err)

	require.Equal(t, []string{"search_metrics"}, asked.tools)
	assert.Equal(t, map[string]any{
		"organizationSlug": "garden", "regionUrl": "https://de.sentry.io", "projectSlug": "qntx-go",
		"query": "metric.type:gauge environment:production", "period": "168h",
		"timeSeries": map[string]any{"axes": []map[string]any{{"yAxis": cpu}, {"yAxis": netIn}}, "interval": "3h"},
	}, asked.calls[0])

	require.Len(t, series[cpu], 3, "the three hours Sentry holds no value in are not a point")
	assert.True(t, series[cpu][0].At.Equal(time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)))
	assert.True(t, series[cpu][0].Partial)
	assert.Equal(t, 14.5, series[cpu][1].Value)
	assert.False(t, series[cpu][1].Partial)
	assert.True(t, series[cpu][2].Partial)
	require.Len(t, series[netIn], 4)
	assert.Equal(t, 190000.0, series[netIn][2].Value)
}

// 「[Fable 5.2] A week that ended before now is asked as far back as it began, and what Sentry answers of after its end is」
// 「[Fable 5.2] not of it: the report's week ends where its last whole three hours ended, up to three hours before it is made.」
func TestAWeekThatEndedBeforeNowIsAskedBackToWhereItBegan(t *testing.T) {
	asked := &askedSentry{answer: func(string, map[string]any) string { return seriesSaid }}
	cpu, netIn := "avg(value,qntx.host.cpu,gauge,-)", "avg(value,qntx.host.net.in,gauge,-)"
	sentry := sentryAt(t, asked)
	sentryIsAskedAt(t, seriesSaidAt)
	ended := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	series, err := sentry.Series(context.Background(), sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics, YAxes: []string{cpu, netIn}, Query: "metric.type:gauge environment:production",
		Bucket: reportBucket, Window: sentryread.Window{Start: ended.Add(-reportWeek), End: ended},
	})
	require.NoError(t, err)
	assert.Equal(t, "172h", asked.calls[0]["period"], "seven days and the three hours and ten minutes since, a part of an hour counted whole")
	require.Len(t, series[cpu], 2)
	assert.True(t, series[cpu][1].At.Equal(time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)), "the last three hours of the week")
	require.Len(t, series[netIn], 2, "09:00 and 12:00 began when the week had ended")
}

// 「[Fable 5.2] A bucket of half an hour is asked in minutes: Sentry's interval is whole.」
func TestAHalfHourIsAskedInMinutes(t *testing.T) {
	assert.Equal(t, "30m", intervalOf(reportUnread))
	assert.Equal(t, "3h", intervalOf(reportBucket))
}

// 「[Fable 5.2] Sentry answers the newest buckets of a series longer than a question holds, as it did on 2026-12-24 with 360 of」
// 「[Fable 5.2] 1010. A series it cut is not drawn as if it were whole: it is an error that says how much came back.」
func TestASeriesSentryCutIsNotTakenForWhole(t *testing.T) {
	asked := &askedSentry{answer: func(string, map[string]any) string {
		return `{"timeSeries":{"series":[{"yAxis":"count(value,qntx.host.cpu,gauge,-)","bucketCount":1010,"buckets":[
			{"time":"2026-12-24T12:00:00.000Z","value":10,"incomplete":false},{"time":"2026-12-24T12:10:00.000Z","value":0,"incomplete":true}]}]}}`
	}}
	_, err := sentryAt(t, asked).Series(context.Background(), sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics, YAxes: []string{"count(value,qntx.host.cpu,gauge,-)"}, Query: "metric.name:qntx.host.cpu",
		Bucket: 10 * time.Minute, Window: sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Sentry answered 2 of the 1010 buckets of count(value,qntx.host.cpu,gauge,-)")
}

// 「[Fable 5.2] An axis Sentry answered no series of is an error, and not a line with nothing on it.」
func TestAnAxisSentryDidNotAnswerIsSaid(t *testing.T) {
	asked := &askedSentry{answer: func(string, map[string]any) string { return `{"timeSeries":{"series":[]}}` }}
	_, err := sentryAt(t, asked).Series(context.Background(), sentryread.SeriesQuery{
		Dataset: sentryread.DatasetMetrics, YAxes: []string{"avg(value,qntx.host.cpu,gauge,-)"}, Query: "metric.type:gauge",
		Bucket: reportBucket, Window: sentryread.Window{Start: reportEnd.Add(-reportWeek), End: reportEnd},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "answered no series of avg(value,qntx.host.cpu,gauge,-)")
}

// 「[Fable 5.2] A tool that failed is said in its own words, once, where its chart would have been.」
func TestASentryToolThatFailedIsSaidInItsOwnWords(t *testing.T) {
	_, err := sentryAnswer("search_metrics", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "Organization garden not found"}}})
	require.Error(t, err)
	assert.Equal(t, "Sentry's search_metrics answered: Organization garden not found", err.Error())

	said, err := sentryAnswer("search_metrics", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"results":[]}`}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"results":[]}`, string(said))
}
