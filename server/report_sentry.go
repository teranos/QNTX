package server

// "ADR-025 is DEAD ok?"
//
// "And the node gives Agents access to the MCP of Sentry"
//
// The weekly report asks Sentry through the Sentry MCP server the node consumes, on the grant the node keeps for it
// (mcp connect), and holds no Sentry token of its own. Each question is one call of that server's tools, written
// down as every call of a consumed server is.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/sentryread"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// reportSentryServer is what the node calls the Sentry MCP server it consumes.
const reportSentryServer = "sentry"

// sentryTool calls one tool of the Sentry MCP server and answers what it said, as JSON.
type sentryTool func(ctx context.Context, tool string, arguments map[string]any) (json.RawMessage, error)

// mcpSentry answers the report's questions through the Sentry MCP server.
type mcpSentry struct {
	call         sentryTool
	region       string
	organization string
	project      string
}

// sentryReader is the Sentry MCP server the node consumes, as am.toml places the node in it, or why the report
// cannot ask it.
func (s *QNTXServer) sentryReader(ctx context.Context) (sentryAsker, error) {
	if _, _, err := s.grantOf(reportSentryServer); err != nil {
		return nil, err
	}
	return sentryOver(s.sentryConfig, s.sentryToolCall)
}

// sentryOver is the report's Sentry over call, where am.toml places the node: its region, organization and project.
func sentryOver(cfg appcfg.SentryConfig, call sentryTool) (sentryAsker, error) {
	var missing []string
	if cfg.API == "" {
		missing = append(missing, "sentry.api")
	}
	if cfg.Organization == "" {
		missing = append(missing, "sentry.organization")
	}
	if cfg.Project == "" {
		missing = append(missing, "sentry.project")
	}
	if len(missing) > 0 {
		return nil, errors.Newf("Sentry is not asked: %s not set in am.toml", strings.Join(missing, ", "))
	}
	return mcpSentry{call: call, region: cfg.API, organization: cfg.Organization, project: cfg.Project}, nil
}

// sentryToolCall calls one tool of the Sentry MCP server as the node itself, at ROOT.
func (s *QNTXServer) sentryToolCall(ctx context.Context, tool string, arguments map[string]any) (json.RawMessage, error) {
	body, err := json.Marshal(arguments)
	if err != nil {
		return nil, errors.Wrapf(err, "the arguments of %s did not marshal", tool)
	}
	admitted := auth.Admitted(auth.LevelRoot)
	admitted.Identity = s.nodeActor()
	return sentryAnswer(tool, s.consumedCall(ctx, admitted, reportSentryServer, tool, body))
}

// sentryAnswer is what a tool of the Sentry MCP server said, or the tool's own words when it failed.
func sentryAnswer(tool string, result *mcp.CallToolResult) (json.RawMessage, error) {
	var said strings.Builder
	for _, c := range result.Content {
		if text, ok := c.(*mcp.TextContent); ok {
			said.WriteString(text.Text)
		}
	}
	if result.IsError {
		return nil, errors.Newf("Sentry's %s answered: %s", tool, strings.TrimSpace(said.String()))
	}
	if result.StructuredContent != nil {
		if structured, err := json.Marshal(result.StructuredContent); err == nil {
			return structured, nil
		}
	}
	return json.RawMessage(said.String()), nil
}

// toolOf is the Sentry MCP tool that searches a dataset.
func toolOf(dataset string) (string, error) {
	switch dataset {
	case sentryread.DatasetMetrics:
		return "search_metrics", nil
	case sentryread.DatasetLogs:
		return "search_logs", nil
	case sentryread.DatasetSpans:
		return "search_traces", nil
	}
	return "", errors.Newf("no Sentry MCP tool searches the dataset %s", dataset)
}

// 「[Fable 5.2] sentryNow is the clock a period is counted back from.」
var sentryNow = time.Now

// 「[Fable 5.2] periodOf is a window as the Sentry MCP's tools take one: hours back from now to where the window begins, a」
// 「[Fable 5.2] part of an hour counted whole. A week that ended before now is asked as far back as it began; what Sentry」
// 「[Fable 5.2] answers past its end is left out by the one who asked.」
func periodOf(w sentryread.Window) string {
	return fmt.Sprintf("%dh", int(math.Ceil(sentryNow().Sub(w.Start).Hours())))
}

// Table asks for rows: the fields named exactly, so no field is left to the tool's own translation.
func (m mcpSentry) Table(ctx context.Context, q sentryread.TableQuery) ([]map[string]any, error) {
	tool, err := toolOf(q.Dataset)
	if err != nil {
		return nil, err
	}
	arguments := map[string]any{
		"organizationSlug": m.organization,
		"regionUrl":        m.region,
		"projectSlug":      m.project,
		"query":            q.Query,
		"fields":           q.Fields,
		"period":           periodOf(q.Window),
	}
	if q.Sort != "" {
		arguments["sort"] = q.Sort
	}
	if q.Limit > 0 {
		arguments["limit"] = q.Limit
	}
	said, err := m.call(ctx, tool, arguments)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Results []struct {
			Values map[string]any `json:"values"`
		} `json:"results"`
	}
	if err := json.Unmarshal(said, &answer); err != nil {
		return nil, errors.Wrapf(err, "Sentry's %s answer does not read: %.300s", tool, said)
	}
	rows := make([]map[string]any, 0, len(answer.Results))
	for _, r := range answer.Results {
		rows = append(rows, r.Values)
	}
	return rows, nil
}

// 「[Fable 5.2] intervalOf is a bucket as the Sentry MCP's tools take one: whole hours, or minutes.」
func intervalOf(bucket time.Duration) string {
	if bucket%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(bucket/time.Hour))
	}
	return fmt.Sprintf("%dm", int(bucket/time.Minute))
}

// 「[Fable 5.2] Series asks for every axis per bucket in one question: the tool's own time series, over the period back from now.」
// 「[Fable 5.2] A bucket Sentry holds no value for is not a point. Sentry answers the newest buckets of a series that is longer」
// 「[Fable 5.2] than a question holds, and a series it cut is an error that says so.」
func (m mcpSentry) Series(ctx context.Context, q sentryread.SeriesQuery) (map[string][]sentryread.Point, error) {
	if q.Bucket <= 0 {
		return nil, errors.Newf("a series of %s needs its bucket", strings.Join(q.YAxes, ", "))
	}
	tool, err := toolOf(q.Dataset)
	if err != nil {
		return nil, err
	}
	axes := make([]map[string]any, 0, len(q.YAxes))
	for _, y := range q.YAxes {
		axes = append(axes, map[string]any{"yAxis": y})
	}
	said, err := m.call(ctx, tool, map[string]any{
		"organizationSlug": m.organization,
		"regionUrl":        m.region,
		"projectSlug":      m.project,
		"query":            q.Query,
		"period":           periodOf(q.Window),
		"timeSeries":       map[string]any{"axes": axes, "interval": intervalOf(q.Bucket)},
	})
	if err != nil {
		return nil, err
	}
	var answer struct {
		TimeSeries struct {
			Series []struct {
				YAxis       string `json:"yAxis"`
				BucketCount int    `json:"bucketCount"`
				Buckets     []struct {
					Time       time.Time `json:"time"`
					Value      *float64  `json:"value"`
					Incomplete bool      `json:"incomplete"`
				} `json:"buckets"`
			} `json:"series"`
		} `json:"timeSeries"`
	}
	if err := json.Unmarshal(said, &answer); err != nil {
		return nil, errors.Wrapf(err, "Sentry's %s series does not read: %.300s", tool, said)
	}
	series := make(map[string][]sentryread.Point, len(answer.TimeSeries.Series))
	for _, axis := range answer.TimeSeries.Series {
		if len(axis.Buckets) < axis.BucketCount {
			return nil, errors.Newf("Sentry answered %d of the %d buckets of %s: the series is longer than a question holds",
				len(axis.Buckets), axis.BucketCount, axis.YAxis)
		}
		points := make([]sentryread.Point, 0, len(axis.Buckets))
		for _, b := range axis.Buckets {
			if b.Value == nil {
				continue
			}
			// 「[Fable 5.2] A bucket that holds nothing of the window is not of it: the period is counted back from now in」
			// 「[Fable 5.2] whole hours, so Sentry answers before a window's start and past the end of one that ended before now.」
			if !b.Time.Add(q.Bucket).After(q.Window.Start) || !b.Time.Before(q.Window.End) {
				continue
			}
			points = append(points, sentryread.Point{At: b.Time, Value: *b.Value, Partial: b.Incomplete})
		}
		series[axis.YAxis] = points
	}
	for _, y := range q.YAxes {
		if _, answered := series[y]; !answered {
			return nil, errors.Newf("Sentry's %s answered no series of %s: %.300s", tool, y, said)
		}
	}
	return series, nil
}
