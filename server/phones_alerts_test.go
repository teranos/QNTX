package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/logger"
)

// 「[Opus 5.5] alertedAs is each of errors marked to be alerted of as how.」
func alertedAs(how string, errors ...insight) []insight {
	marked := []insight{}
	for _, one := range errors {
		one.alerts = how
		marked = append(marked, one)
	}
	return marked
}

// "Alert on new."
// "On recurring, alert once more in 3h, then again in 24h then again in 72h, and a last time in one week."
func TestAnErrorAlertsWhenNewAndAgainAsItRecurs(t *testing.T) {
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	text := func(when time.Time) string { return when.UTC().Format(keptTime) }

	never := insight{key: "k", firstSeen: text(at), lastSeen: text(at)}
	assert.Equal(t, alertNew, alertOf(never, at), "never alerted of: new")

	// 「[Opus 5.5] Its row went after seven days unseen and came back: new again.」
	back := insight{key: "k", firstSeen: text(at), lastSeen: text(at),
		alerted: errorAlerted{known: true, first: text(at.Add(-10 * 24 * time.Hour)), last: text(at.Add(-9 * 24 * time.Hour)), alerts: 5}}
	assert.Equal(t, alertNew, alertOf(back, at))

	// 「[Opus 5.5] Each step is counted from the alert before, and only where it was seen since.」
	last := at
	for n, gap := range alertAgain {
		alerted := errorAlerted{known: true, first: text(at.Add(-time.Minute)), last: text(last), alerts: n + 1}
		recurred := insight{key: "k", firstSeen: text(at.Add(-time.Minute)), lastSeen: text(last.Add(time.Minute)), alerted: alerted}
		assert.Empty(t, alertOf(recurred, last.Add(gap-time.Second)), "alert %d: before %s", n+2, gap)
		assert.Equal(t, alertRecurs, alertOf(recurred, last.Add(gap)), "alert %d: at %s, recurred", n+2, gap)

		quiet := recurred
		quiet.lastSeen = text(last)
		assert.Empty(t, alertOf(quiet, last.Add(gap)), "alert %d: at %s, not seen since", n+2, gap)
		last = last.Add(gap)
	}

	// 「[Opus 5.5] After the one week, it alerts no more while its row stands.」
	done := insight{key: "k", firstSeen: text(at.Add(-time.Minute)), lastSeen: text(last.Add(time.Hour)),
		alerted: errorAlerted{known: true, first: text(at.Add(-time.Minute)), last: text(last), alerts: 1 + len(alertAgain)}}
	assert.Empty(t, alertOf(done, last.Add(30*24*time.Hour)))
}

// 「[Opus 5.5] One to alert of does not wait for the turn: it is shown first at once, and once alerted of,」
// 「[Opus 5.5] the turn stands as it is, alerting no more.」
func TestANewErrorStartsTheTurnAtOnce(t *testing.T) {
	forget()
	t.Cleanup(forget)
	known := func(key string) insight {
		return insight{key: key, says: key, alerted: errorAlerted{known: true, alerts: 1 + len(alertAgain)}}
	}
	latest := []insight{known("A"), known("B"), known("C"), known("D")}
	now := func() []insight { return latest }
	turn := time.Unix(0, 0).Add(1000 * insightTurn)
	assert.Equal(t, []string{"A", "B"}, saysOf(insightNow(now, turn)))
	assert.Empty(t, alertsIn(insightNow(now, turn.Add(time.Minute))))

	latest = []insight{{key: "N", says: "N"}, known("A"), known("B"), known("C")}
	shown := insightNow(now, turn.Add(2*time.Minute))
	assert.Equal(t, []string{"N", "A"}, saysOf(shown), "within the turn, the new one first")
	assert.Equal(t, []string{"N"}, saysOf(alertsIn(shown)))
	title, _ := alertSaid(alertsIn(shown))
	assert.Equal(t, "N", title, "the alert says the new one")

	// 「[Opus 5.5] Until it is written as alerted of, it stays to be alerted of.」
	assert.Equal(t, []string{"N"}, saysOf(alertsIn(insightNow(now, turn.Add(3*time.Minute)))))

	latest[0] = known("N")
	again := insightNow(now, turn.Add(4*time.Minute))
	assert.Equal(t, []string{"N", "A"}, saysOf(again), "the turn stands")
	assert.Empty(t, alertsIn(again), "and alerts no more")
}

// 「[Opus 5.5] Through errors_kept and errors_alerted: new once, then again 3h after, where it recurred.」
func TestTheIslandAlertsOfAKeptErrorAsItSays(t *testing.T) {
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()
	seen := func() {
		s.errorsSeen.count(madeHere("the batch was not sent", errors.Code{}), "collected.deliver:120")
		s.writeErrorsOnce(ctx)
	}
	alerts := func() []string {
		how := []string{}
		for _, one := range s.latestErrors() {
			how = append(how, alertOf(one, at))
		}
		return how
	}

	seen()
	require.Equal(t, []string{alertNew}, alerts())
	require.NoError(t, s.alerted(ctx, alertedAs(alertNew, s.latestErrors()...), at))
	assert.Equal(t, []string{""}, alerts(), "alerted of")

	at = at.Add(time.Hour)
	seen()
	assert.Equal(t, []string{""}, alerts(), "recurred within 3h")

	at = at.Add(2 * time.Hour)
	assert.Equal(t, []string{alertRecurs}, alerts(), "3h after the alert, seen since")
	require.NoError(t, s.alerted(ctx, alertedAs(alertRecurs, s.latestErrors()...), at))
	assert.Equal(t, []string{""}, alerts())

	at = at.Add(24 * time.Hour)
	assert.Equal(t, []string{""}, alerts(), "24h on, not seen since")
	seen()
	assert.Equal(t, []string{alertRecurs}, alerts(), "24h on, seen again")

	var count int
	require.NoError(t, s.nodeDB.QueryRowContext(ctx, `SELECT alerts FROM errors_alerted`).Scan(&count))
	assert.Equal(t, 2, count)
}

// 「[Opus 5.5] A move of the refusal's island alerts with the error it alerts of, and is silent otherwise.」
func TestTheRefusalsIslandAlertsOfANewError(t *testing.T) {
	forget()
	t.Cleanup(forget)
	refused := logger.SentryRefusal{Since: time.Unix(0, 0), Last: time.Unix(0, 0), Times: 1, Said: "error_usage_exceeded for the organization"}
	standing := refusedStanding(refused)
	at := time.Unix(0, 0).Add(4000 * insightTurn)

	shown, failure := sentryShown(someErrors, standing, at)
	move := sentryMoves("t", shown, failure, standing)
	assert.Equal(t, "the batch was not sent", move.Title)
	assert.Equal(t, "anthropic answered 529", move.Body)

	alerted := func() []insight {
		one := someErrors()[0]
		one.alerted = errorAlerted{known: true, alerts: 1 + len(alertAgain)}
		return []insight{one}
	}
	forget()
	quiet, failure := sentryShown(alerted, standing, at)
	assert.Empty(t, sentryMoves("t", quiet, failure, standing).Title, "nothing to alert of: silent")
}
