// Package sentryread is what the node asks Sentry about what it sent it (ADR-042), and what comes back.
//
// "can you do it please to the degree that is feasible given sentry access?"
//
// "ADR-025 is DEAD ok?"
//
// "And the node gives Agents access to the MCP of Sentry"
//
// 「[Fable 5.2] Two questions and no more: a table of rows, and series of buckets. Who」
// 「[Fable 5.2] answers them is the caller's: the node asks them of the Sentry MCP server it」
// 「[Fable 5.2] consumes (server/report_sentry.go), and holds no token of its own for Sentry.」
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

// 「[Fable 5.2] SeriesQuery asks for aggregates per bucket across a window that ends now:」
// 「[Fable 5.2] every axis in one question.」
type SeriesQuery struct {
	Dataset string
	YAxes   []string
	Query   string
	Bucket  time.Duration
	Window  Window
}

// 「[Fable 5.2] Point is one bucket of a series: when it begins, and its value. Partial is a」
// 「[Fable 5.2] bucket Sentry says it does not hold whole: one the window cuts, one still」
// 「[Fable 5.2] running, one still being taken in.」
type Point struct {
	At      time.Time
	Value   float64
	Partial bool
}
