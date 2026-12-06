package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/teranos/QNTX/internal/logger"
)

// 「[Opus 5.5] aNode is a node with numbers to say, for the island's insights.」
type aNode struct{ answeredBadly bool }

func (aNode) Uptime() time.Duration              { return 76 * time.Hour }
func (aNode) ParserVersion() string              { return "0.1.0" }
func (aNode) Pressure() (float64, float64, bool) { return 12, 41, true }
func (aNode) Attestations() (int, bool)          { return 1204, true }
func (aNode) Watchers() int                      { return 4 }
func (aNode) Schedules() int                     { return 9 }
func (aNode) Handlers() int                      { return 31 }
func (aNode) HandlerNames() []string             { return nil }
func (aNode) Refusals() (int64, int64)           { return 0, 0 }
func (n aNode) Answered() (int64, int64) {
	return map[bool]int64{true: 12}[n.answeredBadly], map[bool]int64{true: 3}[n.answeredBadly]
}
func (aNode) Goroutines() int   { return 1204 }
func (aNode) HeapBytes() uint64 { return 310 << 20 }

// "I imagine also seeing health and uptime related insights"
// "if there's room for 2nd thing It means that we can do 3rd and 4th thing as well by having it scroll by itself infrequently"
func TestTheIslandShowsAnInsightEachTurn(t *testing.T) {
	since := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	refused := logger.SentryRefusal{Since: since, Last: since.Add(26 * time.Hour), Times: 1284, Said: "error_usage_exceeded for the organization"}

	all := insights(aNode{answeredBadly: true}, refused)
	assert.Equal(t, []insight{
		{says: "up 3d4h", preview: "cpu 12% · mem 41% · heap 310MB · 1204 goroutines"},
		{says: "3 5xx, 12 4xx answered", preview: "0 turned away, 0 holding a token"},
		{says: "1204 attestations", preview: "4 watchers · 9 schedules · 31 handlers"},
		{says: "Sentry refused 1284 answers", preview: "last 11:00 UTC, since Dec 4 09:00 UTC"},
	}, all)
	assert.Len(t, insights(aNode{}, refused), 3, "nothing answered badly is no insight")

	// Each turn shows the next, and a turn shows the same throughout.
	turn := time.Unix(0, 0).Add(1000 * insightTurn)
	seen := []insight{}
	for i := range 4 {
		at := turn.Add(time.Duration(i) * insightTurn)
		one := insightNow(aNode{answeredBadly: true}, refused, at)
		assert.Equal(t, one, insightNow(aNode{answeredBadly: true}, refused, at.Add(insightTurn-time.Second)))
		seen = append(seen, one)
	}
	assert.ElementsMatch(t, all, seen, "four turns show all four")

	// "Do we know how much screen-time we give any thing for a 8 or 7 h period?"
	assert.Equal(t, 28, int(sentryRenews/insightTurn), "seven hours are 28 turns")
}
