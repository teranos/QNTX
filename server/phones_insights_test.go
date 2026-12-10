package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/logger"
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
	// 「[Opus 5.5] Alerted of already: what follows is the cycle, with nothing to alert of.」
	require.NoError(t, s.alerted(ctx, alertedAs(alertNew, latest...), at))
	assert.Equal(t, "latest", latest[0].says)
	assert.Equal(t, "second", latest[3].says)
	assert.NotContains(t, []string{latest[0].says, latest[1].says, latest[2].says, latest[3].says}, "oldest")

	// "Don't we have room for a third one if you used space more efficiently?"
	// 「[Opus 5.5] Each turn shows the next two, the same two throughout its turn.」
	forget()
	turn := time.Unix(0, 0).Add(1000 * insightTurn)
	seen := [][]string{}
	for i := range errorsOnIsland / errorsAtOnce {
		begins := turn.Add(time.Duration(i) * insightTurn)
		two := insightNow(s.latestErrors, begins)
		assert.Equal(t, two, insightNow(s.latestErrors, begins.Add(insightTurn-time.Second)))
		seen = append(seen, saysOf(two))
	}
	assert.Equal(t, [][]string{{"latest", "fourth"}, {"third", "second"}}, seen, "two turns, four errors")
	assert.Equal(t, []string{"latest", "fourth"}, saysOf(insightNow(s.latestErrors, turn.Add(2*insightTurn))), "and again from the latest")

	// No errors kept, nothing under the refusal.
	none := keptServer(t, time.Now)
	assert.Empty(t, insightNow(none.latestErrors, turn.Add(10*insightTurn)))

	// "Do we know how much screen-time we give any thing for a 8 or 7 h period?"
	assert.Equal(t, 28, int(sentryRenews/insightTurn), "seven hours are 28 turns")
}

// "AND PRESSING IT BRINGS ME TO THE ACTUAL ERROR EXPANDED IN APP ?"
func TestATapOpensTheErrorShown(t *testing.T) {
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	s.errorsSeen.count(madeHere("the batch was not sent", errors.Code{}), "line:batch")
	s.writeErrorsOnce(context.Background())
	refused := logger.SentryRefusal{Since: at, Last: at, Times: 1, Said: "error_usage_exceeded for the organization"}

	shown, failure := sentryShown(s.latestErrors, refusedStanding(refused), time.Unix(0, 0).Add(2000*insightTurn))
	raw, err := json.Marshal(islandShown{Waits: sentryWaits, Shown: shown, Failure: failure})
	require.NoError(t, err)
	var state struct {
		Failure struct{ Title string } `json:"failure"`
		Opens   struct{ Title string } `json:"opens"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.Equal(t, "Sentry refuses this node's errors", state.Failure.Title, "worn, red")
	assert.Equal(t, "the batch was not sent", state.Opens.Title, "shown under it, and opened by a tap")

	// A tap opens what changed of it, though what is shown did not.
	again := shown
	again.opens = json.RawMessage(`{"title":"the batch was not sent","count":2}`)
	assert.NotEqual(t, shownAs(shown), shownAs(again))
	assert.Equal(t, shownAs(shown), shownAs(shown))
}

// 「[Opus 5.5] forget is the island as it was before any turn.」
func forget() {
	insightHeld.Lock()
	defer insightHeld.Unlock()
	insightHeld.turn, insightHeld.shown, insightHeld.held = 0, nil, false
	alertsOwed.Lock()
	defer alertsOwed.Unlock()
	alertsOwed.owed = nil
}

// 「[Opus 5.5] saysOf is the title of each error a turn shows.」
func saysOf(turn []insight) []string {
	says := []string{}
	for _, one := range turn {
		says = append(says, one.says)
	}
	return says
}

// 「[Opus 5.5] A newer error does not give the turn back to the one just shown.」
func TestANewerErrorDoesNotShowTheSameTwice(t *testing.T) {
	forget()
	one := func(key string) insight {
		return insight{key: key, says: key, alerted: errorAlerted{known: true, alerts: 1}}
	}
	latest := []insight{one("A"), one("B"), one("C"), one("D")}
	turn := time.Unix(0, 0).Add(1000 * insightTurn)
	now := func() []insight { return latest }
	assert.Equal(t, []string{"A", "B"}, saysOf(insightNow(now, turn)))

	latest = []insight{one("E"), one("A"), one("B"), one("C")}
	assert.Equal(t, []string{"C", "E"}, saysOf(insightNow(now, turn.Add(insightTurn))), "after B, and from the end the latest")

	// 「[Opus 5.5] The last one shown is no longer among the latest: from the latest.」
	latest = []insight{one("H"), one("G"), one("F"), one("C")}
	assert.Equal(t, []string{"H", "G"}, saysOf(insightNow(now, turn.Add(2*insightTurn))))

	// 「[Opus 5.5] One error kept: one shown, not twice.」
	latest = []insight{one("H")}
	assert.Equal(t, []string{"H"}, saysOf(insightNow(now, turn.Add(3*insightTurn))))
}

// 「[Opus 5.5] What Apple does not take goes first, and the refusal stands either way.」
func TestTheRefusalStandsHoweverLongTheError(t *testing.T) {
	refused := logger.SentryRefusal{Since: time.Unix(0, 0), Last: time.Unix(0, 0), Times: 1, Said: "error_usage_exceeded for the organization"}
	turn := time.Unix(0, 0).Add(3000 * insightTurn)
	starts := func(shown waitsShown, failure *errors.Error) bool {
		return apns.Fits(sentryStarts("", shown, failure, refusedStanding(refused)))
	}

	// "Thin line between each item."
	// 「[Opus 5.5] Two fit: both whole, the first also what a tap on the lock screen opens.」
	forget()
	two := func() []insight {
		return []insight{
			{key: "a", says: "the batch was not sent", whole: json.RawMessage(`{"title":"the batch was not sent","severity":"error"}`)},
			{key: "b", says: "no comet is kept", whole: json.RawMessage(`{"title":"no comet is kept","severity":"warn"}`)},
		}
	}
	shown, failure := sentryShown(two, refusedStanding(refused), turn.Add(-2*insightTurn))
	require.Len(t, shown.shows, 2)
	assert.JSONEq(t, `{"title":"no comet is kept","severity":"warn"}`, string(shown.shows[1]))
	assert.JSONEq(t, string(shown.shows[0]), string(shown.opens))
	raw, err := json.Marshal(islandShown{Waits: sentryWaits, Shown: shown, Failure: failure})
	require.NoError(t, err)
	var state struct {
		Shows []struct{ Title string } `json:"shows"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.Equal(t, "no comet is kept", state.Shows[1].Title)
	less := shown
	less.shows = less.shows[:1]
	assert.NotEqual(t, shownAs(shown), shownAs(less), "which errors are shown is pushed when it changes")

	// 「[Opus 5.5] The second is too much: the first alone.」
	forget()
	second := func() []insight {
		return []insight{
			{key: "a", says: "the batch was not sent", whole: json.RawMessage(`{"title":"the batch was not sent"}`)},
			{key: "b", says: "no comet is kept", whole: json.RawMessage(`{"title":"` + strings.Repeat("x", 3300) + `"}`)},
		}
	}
	shown, failure = sentryShown(second, refusedStanding(refused), turn.Add(-insightTurn))
	require.Len(t, shown.shows, 1)
	assert.NotEmpty(t, shown.opens)
	assert.True(t, starts(shown, failure))

	// Its whole is too much: shown, and a tap opens the refusal.
	forget()
	long := func() []insight {
		return []insight{{key: "k", says: "the batch was not sent", preview: "anthropic answered 529",
			whole: json.RawMessage(`{"title":"` + strings.Repeat("x", 3000) + `"}`)}}
	}
	shown, failure = sentryShown(long, refusedStanding(refused), turn)
	assert.Equal(t, "the batch was not sent", shown.Says)
	assert.Empty(t, shown.opens)
	assert.Empty(t, shown.shows)
	assert.True(t, starts(shown, failure))

	// Its title is too much: the refusal alone.
	forget()
	longer := func() []insight {
		return []insight{{key: "k", says: strings.Repeat("x", 2049), preview: "anthropic answered 529", whole: json.RawMessage(`{}`)}}
	}
	shown, failure = sentryShown(longer, refusedStanding(refused), turn.Add(insightTurn))
	assert.Empty(t, shown.Says)
	assert.Empty(t, shown.Preview)
	assert.Empty(t, shown.opens)
	assert.Empty(t, shown.shows)
	assert.True(t, starts(shown, failure))
}
