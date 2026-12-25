package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/teranos/QNTX/internal/sentryread"
	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] The weekly mail's three chronographs, as chronograph's chart() takes each」
// 「[Fable 5.2] (teranos/chronograph), drawn as a picture by the chronopy plugin: pyre with」
// 「[Fable 5.2] chronograph inside.」
//
// "all of this is much better doable using a teranos/chronograph svg"
//
// "via Pyre"
//
// The colours are the ones the mail was agreed in: the artifact "The weekly
// cluster mail", version F.

const (
	chartPlugin = "chronopy"

	chartWidth = 600
	chartLeft  = 78

	chartYellow = "250,204,21"
	chartPurple = "168,85,247"
	chartRed    = "239,68,68"
	chartGrey   = "212,212,212"

	// 「[Fable 5.2] A start is coloured by the boot Sentry holds within this of it.」
	bootNear = time.Minute

	loadTitle = "CPU, memory and swap, with restarts and downtime"
	madeTitle = "Attestations created per namespace"
	netTitle  = "Network and query time"
	// 「[Fable 5.2] What a query's mark says, over its panel.」
	slowestUnit = "milliseconds the slowest query of each half hour took"
)

// 「[Fable 5.2] chartDrawer draws one chart as a PNG.」
type chartDrawer func(ctx context.Context, chart map[string]any) ([]byte, error)

// 「[Fable 5.2] drawChart asks the chronopy plugin for a chart's picture.」
func (s *QNTXServer) drawChart(ctx context.Context, chart map[string]any) ([]byte, error) {
	body, err := json.Marshal(chart)
	if err != nil {
		return nil, errors.Wrap(err, "the chart did not marshal")
	}
	if s.pluginRegistry == nil {
		return nil, errors.Newf("this node runs no plugins, and %s draws it", chartPlugin)
	}
	p, ok := s.pluginRegistry.Get(chartPlugin)
	if !ok {
		return nil, errors.Newf("the plugin %s, which draws it, is not on this node", chartPlugin)
	}
	proxy, ok := p.(*grpcplugin.ExternalDomainProxy)
	if !ok {
		return nil, errors.Newf("the plugin %s is not a gRPC plugin", chartPlugin)
	}
	resp, err := proxy.Client().HandleHTTP(ctx, &protocol.HTTPRequest{Method: http.MethodPost, Path: "/png", Body: body})
	if err != nil {
		return nil, errors.Wrapf(err, "%s was asked for the picture and did not answer", chartPlugin)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Newf("%s answered %d: %s", chartPlugin, resp.StatusCode, resp.Body)
	}
	return resp.Body, nil
}

// 「[Fable 5.2] reportChart is one chronograph of the mail: what chart() is handed, and what」
// 「[Fable 5.2] is said under it in plain words. A chart with nothing to draw has no chart.」
type reportChart struct {
	id    string
	title string
	chart map[string]any
	said  []string
}

func (r Report) charts(background string) []reportChart {
	return []reportChart{r.loadChart(background), r.madeChart(background), r.netChart(background)}
}

// 「[Fable 5.2] chartOf is what every chart of the mail is handed: the week, three hours a」
// 「[Fable 5.2] bin, a label a day, in the zone the mail names.」
func (r Report) chartOf(title, unit string, events [][]any, background string) map[string]any {
	return map[string]any{
		"events":     events,
		"t0":         r.Window.Start.Unix(),
		"t1":         r.Window.End.Unix(),
		"size":       int(reportBucket / time.Second),
		"title":      title,
		"unit":       unit,
		"labels":     map[string]any{"every": 24, "as": "%a %d"},
		"together":   true,
		"tz":         "UTC",
		"width":      chartWidth,
		"left":       chartLeft,
		"background": background,
	}
}

func eventsOf(events [][]any, line string, points []sentryread.Point, per float64) [][]any {
	for _, p := range points {
		events = append(events, []any{p.At.Unix(), line, p.Value / per})
	}
	return events
}

// "i am saying, CPU, MEM, SWAP are one chronograph, and in that same chronogrpah
// you also see when downtime and when restarts"
//
// "just show a small legend"
func (r Report) loadChart(background string) reportChart {
	c := reportChart{id: "load", title: loadTitle}
	events, bands, legend := [][]any{}, [][]any{}, []any{}

	boots := r.Boots
	switch {
	case r.SentryErr != "":
		// 「[Fable 5.2] Why Sentry was not asked is said once, here, and not under every chart it would have filled.」
		c.said = append(c.said, "CPU, memory, swap, how long each boot took, downtime, the network and the queries are not in this mail: "+r.SentryErr)
	default:
		if r.Load.Err != "" {
			c.said = append(c.said, "CPU, memory and swap are not in this chart: "+r.Load.Err)
		}
		events = eventsOf(events, "CPU", r.Load.CPU, 1)
		events = eventsOf(events, "memory", r.Load.Memory, 1)
		events = eventsOf(events, "swap", r.Load.Swap, 1)
		if r.BootsErr != "" {
			boots = nil
			c.said = append(c.said, "How long each boot took is not in this chart: "+r.BootsErr)
		}
		if r.DownErr != "" {
			c.said = append(c.said, "Downtime is not in this chart: "+r.DownErr)
		}
	}
	if r.StartsErr != "" {
		c.said = append(c.said, "The restarts are not in this chart: "+r.StartsErr)
	}

	low, high, untimed := math.Inf(1), math.Inf(-1), false
	for i, took := range bootsOf(r.Starts, boots) {
		at := r.Starts[i].Unix()
		if took == nil {
			bands = append(bands, []any{at, at + 1, "", chartGrey})
			untimed = true
			continue
		}
		bands = append(bands, []any{at, at + 1, "", *took})
		low, high = math.Min(low, *took), math.Max(high, *took)
	}
	chart := r.chartOf(loadTitle, "percent of what "+r.Name+" has", events, background)
	if low <= high {
		chart["run"] = map[string]any{"low": low, "high": high, "colours": []string{chartYellow, chartPurple}}
		legend = append(legend, []any{[]string{chartYellow, chartPurple}, "restart, by how long the boot took", fmt.Sprintf("%.0f s", low), fmt.Sprintf("%.0f s", high)})
	}
	if untimed {
		legend = append(legend, []any{chartGrey, "restart, boot time not recorded"})
	}
	if r.SentryErr == "" && r.DownErr == "" {
		for _, d := range r.Down {
			bands = append(bands, []any{d.Start.Unix(), d.End.Unix(), "", chartRed})
		}
		legend = append(legend, []any{chartRed, "downtime: half an hour with no reading"})
	}
	if len(events) == 0 && len(bands) == 0 {
		if len(c.said) == 0 {
			c.said = []string{"Nothing was read of " + r.Name + " and it did not restart in this week."}
		}
		return c
	}
	chart["bands"], chart["legend"], chart["order"] = bands, legend, []string{"CPU", "memory", "swap"}
	c.chart = chart
	return c
}

// 「[Fable 5.2] bootsOf is how long the boot of each start took, in seconds: the boot Sentry」
// 「[Fable 5.2] holds nearest the start and within a minute of it, each boot one start's.」
// 「[Fable 5.2] A start Sentry holds no boot of has none.」
func bootsOf(starts []time.Time, boots []bootTook) []*float64 {
	took := make([]*float64, len(starts))
	taken := make([]bool, len(boots))
	for i, start := range starts {
		nearest, away := -1, bootNear
		for j, boot := range boots {
			if taken[j] {
				continue
			}
			if d := boot.At.Sub(start).Abs(); d <= away {
				nearest, away = j, d
			}
		}
		if nearest >= 0 {
			taken[nearest] = true
			took[i] = &boots[nearest].Seconds
		}
	}
	return took
}

// "the tally cancer about attestations"
//
// "but dont fucking delete iyt"
//
// 「[Fable 5.2] A line a namespace, the busiest first.」
func (r Report) madeChart(background string) reportChart {
	c := reportChart{id: "made", title: madeTitle}
	if r.MadeErr != "" {
		c.said = []string{"The attestations are not in this chart: " + r.MadeErr}
		return c
	}
	events, order := [][]any{}, []string{}
	for _, made := range r.Made {
		if made.Err != "" {
			c.said = append(c.said, made.Namespace+" is not in this chart: "+made.Err)
			continue
		}
		order = append(order, made.Namespace)
		for at, count := range made.Buckets {
			events = append(events, []any{at, made.Namespace, count})
		}
	}
	if len(events) == 0 {
		if len(c.said) == 0 {
			c.said = []string{"No attestation was made on " + r.Name + " in this week."}
		}
		return c
	}
	chart := r.chartOf(madeTitle, "attestations per 3 hours", events, background)
	chart["order"] = order
	c.chart = chart
	return c
}

// "they become one chronograph over the week"
//
// 「[Fable 5.2] The network as lines, and under them, on the same week, a mark for the slowest query」
// 「[Fable 5.2] of each half hour, as tall as it took.」
func (r Report) netChart(background string) reportChart {
	c := reportChart{id: "net", title: netTitle}
	if r.SentryErr != "" {
		// 「[Fable 5.2] Said once, under the first chart.」
		return c
	}
	events := [][]any{}
	if r.Load.Err != "" {
		c.said = append(c.said, "The network is not in this chart: "+r.Load.Err)
	}
	// 「[Fable 5.2] Sentry holds bytes a second.」
	events = eventsOf(events, "net in", r.Load.NetIn, 1000)
	events = eventsOf(events, "net out", r.Load.NetOut, 1000)
	switch {
	case r.QueriesErr != "":
		c.said = append(c.said, "The queries are not in this chart: "+r.QueriesErr)
	case len(r.Queries) == 0:
		c.said = append(c.said, "No query was timed on "+r.Name+" in this week.")
	}
	if len(events) == 0 && len(r.Queries) == 0 {
		return c
	}
	chart := r.chartOf(netTitle, "kB per second", events, background)
	chart["order"] = []string{"net in", "net out"}
	if r.QueriesErr == "" && len(r.Queries) > 0 {
		for _, q := range r.Queries {
			events = append(events, []any{q.At.Unix(), "query", q.Ms})
		}
		chart["events"] = events
		chart["apart"] = map[string]string{"query": slowestUnit}
		chart["points"] = []string{"query"}
	}
	c.chart = chart
	return c
}
