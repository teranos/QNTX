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

// 「[Opus 5.5] A why Apple does not take in the alert with the rest: the error is shown, and the alert says its title.」
func TestALongWhyStillShowsAndAlerts(t *testing.T) {
	forget()
	t.Cleanup(forget)
	refused := logger.SentryRefusal{Since: time.Unix(0, 0), Last: time.Unix(0, 0), Times: 1, Said: "error_usage_exceeded for the organization"}
	standing := refusedStanding(refused)
	long := func() []insight {
		return []insight{{key: "k", says: "the batch was not sent", preview: strings.Repeat("y", 1900), whole: json.RawMessage(`{}`)}}
	}
	shown, failure := sentryShown(long, standing, time.Unix(0, 0).Add(5000*insightTurn))
	assert.Equal(t, "the batch was not sent", shown.Says)
	require.Equal(t, []string{"the batch was not sent"}, saysOf(shown.alerts), "shown, and alerted of")
	move := sentryMoves("t", shown, failure, standing)
	assert.Equal(t, "the batch was not sent", move.Title)
	assert.Empty(t, move.Body, "the why is on the island, not in the alert")
	assert.True(t, apns.Fits(move))
}

// 「[Opus 5.5] One Apple does not take even by its title stays out of the turn: it neither stands first nor」
// 「[Opus 5.5] is written as alerted of, and the others are shown.」
func TestAnErrorAppleDoesNotTakeKeepsNoOtherOff(t *testing.T) {
	forget()
	t.Cleanup(forget)
	refused := logger.SentryRefusal{Since: time.Unix(0, 0), Last: time.Unix(0, 0), Times: 1, Said: "error_usage_exceeded for the organization"}
	latest := func() []insight {
		return []insight{
			{key: "huge", says: strings.Repeat("x", 4096)},
			{key: "b", says: "no comet is kept", alerted: errorAlerted{known: true, alerts: 1 + len(alertAgain)}},
		}
	}
	shown, _ := sentryShown(latest, refusedStanding(refused), time.Unix(0, 0).Add(6000*insightTurn))
	assert.Equal(t, "no comet is kept", shown.Says)
	assert.Empty(t, shown.alerts)
}

// 「[Opus 5.5] Where Apple takes the first error alone, the alert is of the first alone: the second, not shown,」
// 「[Opus 5.5] stays to be alerted of.」
func TestOnlyWhatIsShownIsAlertedOf(t *testing.T) {
	forget()
	t.Cleanup(forget)
	refused := logger.SentryRefusal{Since: time.Unix(0, 0), Last: time.Unix(0, 0), Times: 1, Said: "error_usage_exceeded for the organization"}
	latest := func() []insight {
		return []insight{
			{key: "a", says: "the batch was not sent", whole: json.RawMessage(`{"title":"the batch was not sent"}`)},
			{key: "b", says: "no comet is kept", whole: json.RawMessage(`{"title":"` + strings.Repeat("x", 3300) + `"}`)},
		}
	}
	shown, _ := sentryShown(latest, refusedStanding(refused), time.Unix(0, 0).Add(7000*insightTurn))
	require.Len(t, shown.shows, 1)
	assert.Equal(t, []string{"the batch was not sent"}, saysOf(shown.alerts))
}

// 「[Opus 5.5] In one look, what any phone was told is written once, whichever phone told it first.」
func TestALookWritesEachAlertOnce(t *testing.T) {
	said := alertsSaid{}
	said.add(alertedAs(alertNew, insight{key: "a", says: "A"}))
	said.add(alertedAs(alertNew, insight{key: "b", says: "B"}, insight{key: "a", says: "A"}))
	assert.Equal(t, []string{"A", "B"}, saysOf(said.all()))
}

// 「[Opus 5.5] An alert is written as no earlier than the error it said: one kept after the look's tick is」
// 「[Opus 5.5] not new again at the next.」
func TestAnAlertIsNeverBeforeWhatItSaid(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at.Add(time.Second) })
	ctx := context.Background()
	s.errorsSeen.count(madeHere("the batch was not sent", errors.Code{}), "collected.deliver:120")
	s.writeErrorsOnce(ctx)
	latest := s.latestErrors()
	require.Len(t, latest, 1)
	require.NoError(t, s.alerted(ctx, alertedAs(alertNew, latest...), at), "the look's tick, a second before it was kept")
	assert.Empty(t, alertOf(s.latestErrors()[0], at.Add(time.Minute)))
}

// 「[Opus 5.5] An alert said and not written is not said again: it is owed, and written at the next look.」
func TestAnAlertNotWrittenIsOwedNotSaidAgain(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return at })
	ctx := context.Background()
	s.errorsSeen.count(madeHere("the batch was not sent", errors.Code{}), "collected.deliver:120")
	s.writeErrorsOnce(ctx)
	latest := s.latestErrors()
	require.Len(t, latest, 1)

	_, err := s.nodeDB.ExecContext(ctx, `CREATE TRIGGER refuse BEFORE INSERT ON errors_alerted BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	require.Error(t, s.alerted(ctx, alertedAs(alertNew, latest...), at))
	assert.Empty(t, alertOf(s.latestErrors()[0], at), "owed: not new again")

	_, err = s.nodeDB.ExecContext(ctx, `DROP TRIGGER refuse`)
	require.NoError(t, err)
	require.NoError(t, s.alerted(ctx, nil, at.Add(time.Minute)), "the next look writes what is owed")
	var alerts int
	require.NoError(t, s.nodeDB.QueryRowContext(ctx, `SELECT alerts FROM errors_alerted`).Scan(&alerts))
	assert.Equal(t, 1, alerts)
	forget()
	assert.Empty(t, alertOf(s.latestErrors()[0], at), "written: nothing owed, and not new")
}
