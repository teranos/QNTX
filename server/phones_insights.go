package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/apns"
)

// "I am okay with seeing the thing about sentry"
// "But Let's make it so that also other things can be shown"
// "So it's not always the sentry thing which would resolve itself anyways"
// "Think of the island as a temporary observability surface"
// "if there's room for 2nd thing It means that we can do 3rd and 4th thing as well by having it scroll by itself infrequently"
// "I WANT IT TO CYCLE BETWEEN ERRORS LIKE I ASKED BEFORE"
// "IN THE SITUATION WE ARE IN NOW"
// "NO OBSERVABILITY"
// "I WANT AT LEAST SOMETHING IN ADDITION TO KNOWING I DONT HAVE IT"
// "I WANT TO PROGRESS STILL DURING THAT PERIOD DAMMIT"
//
// 「[Opus 5.5] Under the refusal the island cycles through the node's latest errors (errors_kept, "we own」
// 「[Opus 5.5] errors, not sentry"): one at a time, its title and its why, and every insightTurn the next.」
// 「[Opus 5.5] The errors are read each time the node looks; a turn shows the same ones throughout, unless」
// 「[Opus 5.5] one is to be alerted of (alertOf): that one starts a turn at once, first.」

// "Do we know how much screen-time we give any thing for a 8 or 7 h period?"
// 「[Opus 5.5] A turn is fifteen minutes: seven hours are 28 turns, and with the latest four errors each is」
// 「[Opus 5.5] shown 7 turns, 1h45m of the seven. About four pushes an hour.」
const insightTurn = 15 * time.Minute

// 「[Opus 5.5] errorsOnIsland is how many of the latest errors the island cycles through.」
const errorsOnIsland = 4

// "Don't we have room for a third one if you used space more efficiently? Thin line between each item."
// 「[Opus 5.5] errorsAtOnce is how many of them one turn shows under the refusal: the refusal and two errors.」
// 「[Opus 5.5] With the latest four, two turns show them all: each is on the island 3h30 of seven hours.」
const errorsAtOnce = 2

// 「[Opus 5.5] insight is one error the island shows under the refusal: its title, its why, and the whole」
// 「[Opus 5.5] of it, which a tap opens in the app.」
type insight struct {
	// 「[Opus 5.5] key is which error it is, as errors_kept keys it.」
	key, says, preview string
	whole              json.RawMessage
	// 「[Opus 5.5] source and severity are the error's own, as it was made: whose it is, and whether it counts」
	// 「[Opus 5.5] against Sentry's month (error and panic do).」
	source, severity string
	// 「[Opus 5.5] firstSeen and lastSeen are when errors_kept first and last saw it, as keptTime text.」
	firstSeen, lastSeen string
	// 「[Opus 5.5] alerted is what errors_alerted says of it, where it says anything (known).」
	alerted errorAlerted
	// 「[Opus 5.5] alerts is alertNew or alertAgain where the turn showing it alerts of it, else empty.」
	alerts string
}

// "Alert on new."
// "On recurring, alert once more in 3h, then again in 24h then again in 72h, and a last time in one week."
//
// 「[Opus 5.5] alertAgain is how long after the last alert a recurring error alerts once more, each in turn.」
// 「[Opus 5.5] Counted from the alert before, not the first: one back after four days alerts once, not three」
// 「[Opus 5.5] times over. After the last, it alerts no more until its errors_kept row goes and it is new.」
var alertAgain = []time.Duration{3 * time.Hour, 24 * time.Hour, 72 * time.Hour, 7 * 24 * time.Hour}

const (
	alertNew    = "new"
	alertRecurs = "again"
)

// 「[Opus 5.5] errorAlerted is a row of errors_alerted: when the island first and last alerted of an error,」
// 「[Opus 5.5] as keptTime text, and how many times.」
type errorAlerted struct {
	known       bool
	first, last string
	alerts      int
}

// 「[Opus 5.5] alertOf is whether one is alerted of now: new, where the island never alerted of it or its」
// 「[Opus 5.5] row came back after it did; again, where it was seen since the last alert and the next of」
// 「[Opus 5.5] alertAgain has passed since that alert; else not.」
func alertOf(one insight, now time.Time) string {
	said := one.alerted
	if !said.known || one.firstSeen > said.first {
		return alertNew
	}
	next := said.alerts - 1
	if next < 0 || next >= len(alertAgain) || one.lastSeen <= said.last {
		return ""
	}
	last, err := time.Parse(keptTime, said.last)
	if err != nil || now.Before(last.Add(alertAgain[next])) {
		return ""
	}
	return alertRecurs
}

// 「[Opus 5.5] latestErrors is the node's latest errors, the latest first, as the island shows them, each with」
// 「[Opus 5.5] what errors_alerted says of it. None read is none shown: the island then draws the refusal alone.」
func (s *QNTXServer) latestErrors() []insight {
	if s == nil || s.nodeDB == nil {
		return nil
	}
	ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	rows, err := s.nodeDB.QueryContext(ctx, `
		SELECT k.key, k.error, k.first_seen, k.last_seen, a.first_alerted, a.alerts, a.last_alerted
		FROM errors_kept k LEFT JOIN errors_alerted a ON a.key = k.key
		ORDER BY k.last_seen DESC LIMIT ?`, errorsOnIsland)
	if err != nil {
		s.logger.Named("phones").Warnw("The island shows no errors: errors_kept was not read", "error", err)
		return nil
	}
	defer rows.Close()
	latest := []insight{}
	for rows.Next() {
		var key, said, firstSeen, lastSeen string
		var first, last sql.NullString
		var alerts sql.NullInt64
		if err := rows.Scan(&key, &said, &firstSeen, &lastSeen, &first, &alerts, &last); err != nil {
			s.logger.Named("phones").Warnw("The island shows no errors: a row of errors_kept was not read", "error", err)
			return nil
		}
		var made struct {
			Title    string `json:"title"`
			Why      string `json:"why"`
			Source   string `json:"source"`
			Severity string `json:"severity"`
		}
		if err := json.Unmarshal([]byte(said), &made); err != nil {
			s.logger.Named("phones").Warnw("An error in errors_kept is not shown on the island: it does not read", "error", err)
			continue
		}
		latest = append(latest, insight{
			key: key, says: made.Title, preview: made.Why, whole: json.RawMessage(said),
			source: made.Source, severity: made.Severity,
			firstSeen: firstSeen, lastSeen: lastSeen,
			alerted: errorAlerted{known: first.Valid, first: first.String, last: last.String, alerts: int(alerts.Int64)},
		})
	}
	if err := rows.Err(); err != nil {
		s.logger.Named("phones").Warnw("The island shows no errors: errors_kept was not read to its end", "error", err)
		return nil
	}
	// 「[Opus 5.5] An alert said and not yet written (alertsOwed) counts as written: it is not said twice.」
	alertsOwed.Lock()
	for i, one := range latest {
		if owed, held := alertsOwed.owed[one.key]; held {
			latest[i].alerted = one.alerted.after(owed.how, owed.at)
		}
	}
	alertsOwed.Unlock()
	return latest
}

// 「[Opus 5.5] after is what errors_alerted says of an error once the island alerted of it as how, at.」
func (said errorAlerted) after(how, at string) errorAlerted {
	switch how {
	case alertNew:
		return errorAlerted{known: true, first: at, last: at, alerts: 1}
	case alertRecurs:
		said.last, said.alerts = at, said.alerts+1
	}
	return said
}

// 「[Opus 5.5] alertOwed is an alert said on a phone whose writing to errors_alerted failed: how, and when.」
type alertOwed struct{ how, at, says string }

// 「[Opus 5.5] alertsOwed is each alert said and not yet written, by key, written again at the next look.」
var alertsOwed struct {
	sync.Mutex
	owed map[string]alertOwed
}

// 「[Opus 5.5] alertsSaid is what one look alerted of on any phone, by key: written once, after every phone」
// 「[Opus 5.5] was told, so a phone told later in the look is not told less for an alert written before it.」
type alertsSaid map[string]insight

// 「[Opus 5.5] add is these alerts said on a phone; one said already in the look is said once.」
func (said alertsSaid) add(alerts []insight) {
	for _, one := range alerts {
		if _, held := said[one.key]; !held {
			said[one.key] = one
		}
	}
}

// 「[Opus 5.5] all is every alert said in the look.」
func (said alertsSaid) all() []insight {
	all := []insight{}
	for _, one := range said {
		all = append(all, one)
	}
	slices.SortFunc(all, func(a, b insight) int { return strings.Compare(a.key, b.key) })
	return all
}

// 「[Opus 5.5] alerted writes that the island alerted of each error in shown it alerts of: a new one begins」
// 「[Opus 5.5] its count again, a recurring one counts one more. At now, or where the error was seen after now」
// 「[Opus 5.5] (kept between the tick and the read), when it was seen: an alert is never before what it said.」
// 「[Opus 5.5] One not written is owed (alertsOwed), and written again with the next.」
func (s *QNTXServer) alerted(ctx context.Context, shown []insight, now time.Time) error {
	if s == nil || s.nodeDB == nil {
		return nil
	}
	alertsOwed.Lock()
	defer alertsOwed.Unlock()
	if alertsOwed.owed == nil {
		alertsOwed.owed = map[string]alertOwed{}
	}
	for _, one := range shown {
		if one.alerts == "" {
			continue
		}
		at := max(now.UTC().Format(keptTime), one.firstSeen, one.lastSeen)
		alertsOwed.owed[one.key] = alertOwed{how: one.alerts, at: at, says: one.says}
	}
	keys := []string{}
	for key := range alertsOwed.owed {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	failed := []string{}
	for _, key := range keys {
		owed := alertsOwed.owed[key]
		var err error
		switch owed.how {
		case alertNew:
			_, err = s.nodeDB.ExecContext(ctx, `
				INSERT INTO errors_alerted (key, first_alerted, alerts, last_alerted) VALUES (?, ?, 1, ?)
				ON CONFLICT (key) DO UPDATE SET first_alerted = excluded.first_alerted, alerts = 1, last_alerted = excluded.last_alerted`,
				key, owed.at, owed.at)
		case alertRecurs:
			_, err = s.nodeDB.ExecContext(ctx,
				`UPDATE errors_alerted SET alerts = alerts + 1, last_alerted = ? WHERE key = ?`, owed.at, key)
		}
		if err != nil {
			failed = append(failed, errors.Wrapf(err, "that the island alerted of %q was not written to errors_alerted", owed.says).Error())
			continue
		}
		delete(alertsOwed.owed, key)
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// 「[Opus 5.5] insightHeld is the turn the island is on and the errors it shows in it.」
var insightHeld struct {
	sync.Mutex
	turn  int64
	shown []insight
	held  bool
}

// 「[Opus 5.5] insightNow is the errors whose turn it is: the same throughout a turn. Each turn shows the ones」
// 「[Opus 5.5] after the last error the turn before showed, and from the end the latest; when that error is no」
// 「[Opus 5.5] longer among the latest, from the latest. One to be alerted of (alertOf) starts the turn again」
// 「[Opus 5.5] at once, shown first and marked alerts, until alerted writes it. No errors, nothing under the」
// 「[Opus 5.5] refusal.」
func insightNow(latest func() []insight, now time.Time) []insight {
	turn := now.Unix() / int64(insightTurn/time.Second)
	insightHeld.Lock()
	defer insightHeld.Unlock()
	all := latest()
	due := []insight{}
	for _, one := range all {
		if one.alerts = alertOf(one, now); one.alerts != "" {
			due = append(due, one)
		}
	}
	if insightHeld.held && insightHeld.turn == turn && len(due) == 0 {
		// 「[Opus 5.5] Alerted of already: what the turn shows stays, and alerts no more.」
		for i := range insightHeld.shown {
			insightHeld.shown[i].alerts = ""
		}
		return insightHeld.shown
	}
	before := ""
	if n := len(insightHeld.shown); n > 0 {
		before = insightHeld.shown[n-1].key
	}
	insightHeld.turn, insightHeld.shown, insightHeld.held = turn, nil, true
	if len(all) == 0 {
		return nil
	}
	for _, one := range due[:min(errorsAtOnce, len(due))] {
		insightHeld.shown = append(insightHeld.shown, one)
	}
	next := 0
	if i := slices.IndexFunc(all, func(one insight) bool { return one.key == before }); len(due) == 0 && before != "" && i >= 0 {
		next = (i + 1) % len(all)
	}
	for i := 0; i < len(all) && len(insightHeld.shown) < min(errorsAtOnce, len(all)); i++ {
		one := all[(next+i)%len(all)]
		if !slices.ContainsFunc(insightHeld.shown, func(shown insight) bool { return shown.key == one.key }) {
			insightHeld.shown = append(insightHeld.shown, one)
		}
	}
	return insightHeld.shown
}

// 「[Opus 5.5] alertsIn is the errors a turn alerts of, the first the one the alert says.」
func alertsIn(turn []insight) []insight {
	return slices.DeleteFunc(slices.Clone(turn), func(one insight) bool { return one.alerts == "" })
}

// 「[Opus 5.5] alertSaid is what an alert of these errors says: the first's title, and its why.」
func alertSaid(alerts []insight) (title, body string) {
	if len(alerts) == 0 {
		return "", ""
	}
	return alerts[0].says, strings.TrimSpace(alerts[0].preview)
}

// 「[Opus 5.5] alertOn is a move alerting of these errors: the first's title and its why, or its title alone」
// 「[Opus 5.5] where Apple does not take the why with it. The island shows the why either way.」
func alertOn(move apns.Activity, alerts []insight) apns.Activity {
	move.Title, move.Body = alertSaid(alerts)
	if move.Body != "" && !apns.Fits(move) {
		move.Body = ""
	}
	return move
}
