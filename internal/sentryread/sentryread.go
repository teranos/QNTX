// Package sentryread is what the node asks Sentry about what it sent it (ADR-042), and what comes back.
//
// "can you do it please to the degree that is feasible given sentry access?"
//
// "ADR-025 is DEAD ok?"
//
// "And the node gives Agents access to the MCP of Sentry"
//
// Two questions and no more: a table of rows, and series of buckets. Who
// answers them is the caller's: the node asks them of the Sentry MCP server it
// consumes (server/report_sentry.go), and holds no token of its own for Sentry.
package sentryread

import "time"

// The datasets a question is asked of, as the Sentry API names them.
const (
	DatasetLogs    = "ourlogs"
	DatasetSpans   = "spans"
	DatasetMetrics = "tracemetrics"
)

// Window is the time a question covers.
type Window struct {
	Start time.Time
	End   time.Time
}

// TableQuery asks for rows: fields, often aggregates, grouped by the plain
// fields among them.
type TableQuery struct {
	Dataset string
	Fields  []string
	Query   string
	Sort    string
	Limit   int
	Window  Window
}

// SeriesQuery asks for aggregates per bucket across a window that ends now:
// every axis in one question.
type SeriesQuery struct {
	Dataset string
	YAxes   []string
	Query   string
	Bucket  time.Duration
	Window  Window
}

// Point is one bucket of a series: when it begins, and its value. Partial is a
// bucket Sentry says it does not hold whole: one the window cuts, one still
// running, one still being taken in.
type Point struct {
	At      time.Time
	Value   float64
	Partial bool
}
