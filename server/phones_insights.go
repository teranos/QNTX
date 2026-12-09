package server

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"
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
// 「[Opus 5.5] The errors are read once when a turn begins, so nothing is pushed within a turn.」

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
}

// 「[Opus 5.5] latestErrors is the node's latest errors, the latest first, as the island shows them. None」
// 「[Opus 5.5] read is none shown: the island then draws the refusal alone.」
func (s *QNTXServer) latestErrors() []insight {
	if s == nil || s.nodeDB == nil {
		return nil
	}
	ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	rows, err := s.nodeDB.QueryContext(ctx,
		`SELECT key, error FROM errors_kept ORDER BY last_seen DESC LIMIT ?`, errorsOnIsland)
	if err != nil {
		s.logger.Named("phones").Warnw("The island shows no errors: errors_kept was not read", "error", err)
		return nil
	}
	defer rows.Close()
	latest := []insight{}
	for rows.Next() {
		var key, said string
		if err := rows.Scan(&key, &said); err != nil {
			s.logger.Named("phones").Warnw("The island shows no errors: a row of errors_kept was not read", "error", err)
			return nil
		}
		var made struct {
			Title string `json:"title"`
			Why   string `json:"why"`
		}
		if err := json.Unmarshal([]byte(said), &made); err != nil {
			s.logger.Named("phones").Warnw("An error in errors_kept is not shown on the island: it does not read", "error", err)
			continue
		}
		latest = append(latest, insight{key: key, says: made.Title, preview: made.Why, whole: json.RawMessage(said)})
	}
	if err := rows.Err(); err != nil {
		s.logger.Named("phones").Warnw("The island shows no errors: errors_kept was not read to its end", "error", err)
		return nil
	}
	return latest
}

// 「[Opus 5.5] insightHeld is the turn the island is on and the errors it shows in it.」
var insightHeld struct {
	sync.Mutex
	turn  int64
	shown []insight
	held  bool
}

// 「[Opus 5.5] insightNow is the errors whose turn it is: read when its turn begins, and the same until the」
// 「[Opus 5.5] next. Each turn shows the ones after the last error the turn before showed, and from the end」
// 「[Opus 5.5] the latest; when that error is no longer among the latest, from the latest. No errors, nothing」
// 「[Opus 5.5] under the refusal.」
func insightNow(latest func() []insight, now time.Time) []insight {
	turn := now.Unix() / int64(insightTurn/time.Second)
	insightHeld.Lock()
	defer insightHeld.Unlock()
	if insightHeld.held && insightHeld.turn == turn {
		return insightHeld.shown
	}
	before := ""
	if n := len(insightHeld.shown); n > 0 {
		before = insightHeld.shown[n-1].key
	}
	insightHeld.turn, insightHeld.shown, insightHeld.held = turn, nil, true
	all := latest()
	if len(all) == 0 {
		return nil
	}
	next := 0
	if i := slices.IndexFunc(all, func(one insight) bool { return one.key == before }); before != "" && i >= 0 {
		next = (i + 1) % len(all)
	}
	for i := range min(errorsAtOnce, len(all)) {
		insightHeld.shown = append(insightHeld.shown, all[(next+i)%len(all)])
	}
	return insightHeld.shown
}
