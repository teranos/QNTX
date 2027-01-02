package server

// "so everything goes to QNTX, we make nice errors to send to Sentry"
// "Sentry takes at most 2K errors per month"
// 「[Opus 5.6] How many it takes is read from Sentry (sentry_plan.go).」
// "QNTX can know about this and be more efficient and prioritise when we need to prioritise"
// "it is more desirable to have the Nodes take priority over their plugins when it comes to error reporting."
// "say, once we know our sending rate would exhaust the 2K, we start not sending Plugin error's first, or maybe Ramen errors or Mycelia or ag, we halt sending those first based on our knowledge of how fast we are sending to sentry, so we know how much less we need to send, or what to deprio"
//
// 「[Opus 5.5] Every different error, at error or panic, is offered to Sentry once in a UTC day.」
// 「[Opus 5.5] Whether it is sent is the shade: the lowest one whose pace fits the month. The pace」
// 「[Opus 5.5] of a shade is what was sent this month, and what was offered in the last 24 hours」
// 「[Opus 5.5] that the shade sends, for each day left. What is held back stays in errors_kept.」

import (
	"context"
	"time"

	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.5] sentryOfferedFor is how long a row of what was offered stays.」
	sentryOfferedFor = 40 * 24 * time.Hour
)

// 「[Opus 5.5] How much a sender's errors matter to Sentry, least first. A shade sends what is at」
// 「[Opus 5.5] or above it: shade 1 holds plugins back, 2 ramen, mycelia and ag too, 3 sends only the」
// 「[Opus 5.5] node's own, and shadeNothing sends nothing.」
const (
	priorityPlugin = iota
	priorityAgents
	priorityPeers
	priorityNode
	shadeNothing
)

// 「[Opus 5.5] heldSecond are the senders held back after the plugins.」
var heldSecond = map[string]bool{"ramen": true, "mycelia": true, "ag": true}

// 「[Opus 5.5] nodeSource is what the node's own Errors are made from.」
const nodeSource = "qntx"

// 「[Opus 5.5] priorityOf is how much an error of this source matters: the node's own most, a」
// 「[Opus 5.5] plugin this node runs least.」
func (s *QNTXServer) priorityOf(source string) int {
	if source == nodeSource {
		return priorityNode
	}
	if s.pluginRegistry != nil {
		if _, runs := s.pluginRegistry.Get(source); runs {
			return priorityPlugin
		}
	}
	if heldSecond[source] {
		return priorityAgents
	}
	return priorityPeers
}

// 「[Opus 5.5] sentryLadder is where the month stands: the shade, what was sent, and each」
// 「[Opus 5.5] shade's projection to the month's end.」
// 「[Fable 5.2] CountedBy is whose count Sent is: sentry's own of its quota period, or the node's of the calendar」
// 「[Fable 5.2] month where Sentry could not be asked.」
type sentryLadder struct {
	Shade     int    `json:"shade"`
	Sent      int    `json:"sent"`
	PerMonth  int    `json:"per_month"`
	Projected [4]int `json:"projected"`
	CountedBy string `json:"counted_by"`
}

// 「[Opus 5.5] shadeOf is the lowest shade whose projection fits the month, or shadeNothing.」
// 「[Opus 5.6] most is what the month holds. Where that is not known, 0, nothing is held back for it: each project's day」
// 「[Opus 5.6] has its cap, and Sentry refuses once it is out.」
func shadeOf(sent, most int, offeredAtLeast [4]int, daysLeft float64) sentryLadder {
	ladder := sentryLadder{Shade: shadeNothing, Sent: sent, PerMonth: most}
	for shade := range offeredAtLeast {
		ladder.Projected[shade] = sent + int(float64(offeredAtLeast[shade])*daysLeft)
	}
	if most == 0 {
		ladder.Shade = priorityPlugin
		return ladder
	}
	if sent >= most {
		return ladder
	}
	for shade, projected := range ladder.Projected {
		if projected <= most {
			ladder.Shade = shade
			return ladder
		}
	}
	return ladder
}

// 「[Opus 5.5] ladder reads where the month stands from errors_to_sentry.」
func (s *QNTXServer) ladder(ctx context.Context, now time.Time) (sentryLadder, error) {
	now = now.UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var sent int
	if err := s.nodeDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM errors_to_sentry WHERE sent = 1 AND at >= ?`, month.Format(keptTime)).Scan(&sent); err != nil {
		return sentryLadder{}, errors.Wrap(err, "failed to count what Sentry was sent this month")
	}
	rows, err := s.nodeDB.QueryContext(ctx,
		`SELECT priority, COUNT(*) FROM errors_to_sentry WHERE at >= ? GROUP BY priority`, now.Add(-24*time.Hour).Format(keptTime))
	if err != nil {
		return sentryLadder{}, errors.Wrap(err, "failed to count what was offered to Sentry in the last 24 hours")
	}
	defer rows.Close()
	var offeredAtLeast [4]int
	for rows.Next() {
		var priority, offered int
		if err := rows.Scan(&priority, &offered); err != nil {
			return sentryLadder{}, errors.Wrap(err, "failed to read what was offered to Sentry")
		}
		for shade := 0; shade <= priority && shade < len(offeredAtLeast); shade++ {
			offeredAtLeast[shade] += offered
		}
	}
	if err := rows.Err(); err != nil {
		return sentryLadder{}, errors.Wrap(err, "failed to read every count of what was offered to Sentry")
	}
	daysLeft := month.AddDate(0, 1, 0).Sub(now).Hours() / 24
	countedBy := "node"
	// "Yesterday Sentry itself said 1064 of 2000 with about 4 days left." / "It means things are in fact / Not fine"
	// 「[Fable 5.2] The month is Sentry's own: what it says it accepted since its quota period began on the 11th, of」
	// 「[Fable 5.2] every project and not only what this node sent, projected to that period's end. On 14 December」
	// 「[Fable 5.2] 2026 the node's own count of the calendar month read as the first shade while Sentry's read」
	// 「[Fable 5.2] over half its quota, and the island was told every error goes to Sentry again. Where Sentry」
	// 「[Fable 5.2] cannot be asked the node's count stands, and CountedBy says so.」
	if took, err := s.sentryTookThisPeriod(ctx, now); err == nil {
		from, whole := sentryPeriod(now)
		// 「[Fable 5.2] What Sentry said is up to sentryTookFor old: what the node sent since Sentry was asked is」
		// 「[Fable 5.2] added, and the count is never less than what the node itself sent this period.」
		var sincePeriod, sinceAsked int
		if err := s.nodeDB.QueryRowContext(ctx,
			`SELECT COUNT(*), COALESCE(SUM(at >= ?), 0) FROM errors_to_sentry WHERE sent = 1 AND at >= ?`,
			s.sentryPeriodAskedAt(now).Format(keptTime), from.Format(keptTime)).Scan(&sincePeriod, &sinceAsked); err != nil {
			return sentryLadder{}, errors.Wrap(err, "failed to count what Sentry was sent this quota period")
		}
		sent, daysLeft, countedBy = max(took+sinceAsked, sincePeriod), whole.Sub(now).Hours()/24, "sentry"
	}
	// 「[Opus 5.6] Why it was not read is said where it is read (sentry_plan.go).」
	most, _ := s.sentryMost(ctx, usage.SentryErrors, now)
	ladder := shadeOf(sent, most, offeredAtLeast, daysLeft)
	ladder.CountedBy = countedBy
	return ladder, nil
}

// 「[Opus 5.5] offerToSentry offers each different error at error or panic, once a UTC day, and」
// 「[Opus 5.5] sends it when the shade sends its sender. send is sacred-error's Shown.」
func (s *QNTXServer) offerToSentry(ctx context.Context, taken map[string]*errorSeen, send func(errors.Error, errors.Sender) bool) {
	if len(taken) == 0 {
		return
	}
	now := s.errorsSeen.now().UTC()
	ladder, err := s.ladder(ctx, now)
	if err != nil {
		s.logger.Named("errors").Warnw("What goes to Sentry was not decided: the month was not read", "error", err)
		return
	}
	day := now.Format(time.DateOnly)
	// 「[Opus 5.5] Each project's day, read once and counted on as this sends.」
	dayOf := map[string]dayFull{}
	for key, seen := range taken {
		if severity := seen.made.Severity(); severity != errors.Err && severity != errors.Panic {
			continue
		}
		source := seen.made.Source()
		priority := s.priorityOf(source)
		offered, err := s.nodeDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO errors_to_sentry (key, day, at, priority, sent, source) VALUES (?, ?, ?, ?, 0, ?)`,
			key, day, now.Format(keptTime), priority, source)
		if err != nil {
			s.logger.Named("errors").Warnw("An error was not offered to Sentry", "key", key, "error", err)
			continue
		}
		if fresh, err := offered.RowsAffected(); err != nil || fresh == 0 {
			continue
		}
		if ladder.Shade == shadeNothing || priority < ladder.Shade {
			continue
		}
		// "Set daily limit of 100 errors for the island per day owned by QNTX"
		// 「[Opus 5.5] Past its project's cap of the day, an error is held back (errors_sentry_day.go).」
		project := s.projectOf(source)
		today, read := dayOf[project]
		if project == "" {
			today, read = dayFull{}, true
		}
		if !read {
			today, err = s.projectDay(ctx, project, now)
			if err != nil {
				s.logger.Named("errors").Warnw("An error was not sent to Sentry: its project's day was not read", "key", key, "project", project, "error", err)
				continue
			}
		}
		// 「[Opus 5.5] A project ROOT paused is sent nothing; what is held back is kept, as past its cap.」
		if today.full() || today.Paused {
			dayOf[project] = today
			continue
		}
		if !send(seen.made, seen.by) {
			dayOf[project] = today
			continue
		}
		today.Took++
		dayOf[project] = today
		if _, err := s.nodeDB.ExecContext(ctx,
			`UPDATE errors_to_sentry SET sent = 1 WHERE key = ? AND day = ?`, key, day); err != nil {
			s.logger.Named("errors").Warnw("An error sent to Sentry was not counted against the month", "key", key, "error", err)
		}
	}
	gone := now.Add(-sentryOfferedFor).Format(keptTime)
	if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM errors_to_sentry WHERE at < ?`, gone); err != nil {
		s.logger.Named("errors").Warnw("What was offered to Sentry before "+gone+" was not taken away", "error", err)
	}
}
