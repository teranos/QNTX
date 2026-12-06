package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] someErrors is the node's latest errors, as a test says them.」
func someErrors() []insight {
	return []insight{{says: "the batch was not sent", preview: "anthropic answered 529"}}
}

// "I WANT IT TO CYCLE BETWEEN ERRORS LIKE I ASKED BEFORE"
// "I WANT TO PROGRESS STILL DURING THAT PERIOD DAMMIT"
func TestTheIslandCyclesThroughTheLatestErrors(t *testing.T) {
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()
	for i, title := range []string{"oldest", "second", "third", "fourth", "latest"} {
		at = at.Add(time.Duration(i+1) * time.Minute)
		s.errorsSeen.count(madeHere(title, errors.Code{}), "line:"+title)
		s.writeErrorsOnce(ctx)
	}

	latest := s.latestErrors()
	require.Len(t, latest, errorsOnIsland, "the latest four")
	assert.Equal(t, "latest", latest[0].says)
	assert.Equal(t, "second", latest[3].says)
	assert.NotContains(t, []string{latest[0].says, latest[1].says, latest[2].says, latest[3].says}, "oldest")

	// Each turn shows the next error, the same one throughout its turn.
	turn := time.Unix(0, 0).Add(1000 * insightTurn)
	seen := []string{}
	for i := range errorsOnIsland {
		begins := turn.Add(time.Duration(i) * insightTurn)
		one := insightNow(s.latestErrors, begins)
		assert.Equal(t, one, insightNow(s.latestErrors, begins.Add(insightTurn-time.Second)))
		seen = append(seen, one.says)
	}
	assert.ElementsMatch(t, []string{"latest", "fourth", "third", "second"}, seen, "four turns, four errors")

	// No errors kept, nothing under the refusal.
	none := keptServer(t, time.Now)
	assert.Equal(t, insight{}, insightNow(none.latestErrors, turn.Add(10*insightTurn)))

	// "Do we know how much screen-time we give any thing for a 8 or 7 h period?"
	assert.Equal(t, 28, int(sentryRenews/insightTurn), "seven hours are 28 turns")
}
