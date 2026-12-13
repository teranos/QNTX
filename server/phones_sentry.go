package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/logger"
)

// "so, the island should scream at you"
// "vividly"
// "right, so it should be visibly red."
// "as in, right now."
// "but right now it looks black, as if everything is totally fine"
//
// 「[Opus 5.5] While Sentry refuses this node's errors (internal/logger/sentry_refused.go), a Live Activity」
// 「[Opus 5.5] stands on ROOT's phone wearing that refusal as an Error, which the island draws red. It moves as」
// 「[Opus 5.5] Sentry keeps refusing and ends when Sentry says it no more.」

// 「[Opus 5.5] sentryWaits names the Live Activity of Sentry refusing errors.」
const sentryWaits = "sentry/errors"

// "so the island needs another way to represent the degraded but not totally fucked up error budget exhaustion"
// "it means the island gains about 5 different shades of seriousness of the situation."
// "so it's not just Sentry wont accept errors anymore"
// "its like, We arent sending plugin errors anymore, and worse is we arent sending anything anymore, and there are gradations between."
//
// 「[Opus 5.5] sentryStanding is what stands on the island of Sentry: Sentry refusing, or a shade of the」
// 「[Opus 5.5] month (errors_sentry.go) above the first. since is when it began; a new since is a new one.」
type sentryStanding struct {
	since, until time.Time
	says         string
	failure      errors.What
	// "I said the +10 ui should be in QNTX WEB"
	// "One row per violating project and a link to the App and an element for it in Web"
	// 「[Opus 5.5] rows are what the island draws under it in place of the latest errors: a project's full day,」
	// 「[Opus 5.5] one row each. link is what a tap opens in the app: the element +10 is pressed in.」
	rows []string
	link string
	// "And are those errors on the rows errors that belong to the quota breaking project?"
	// 「[Opus 5.5] owns is which of the latest errors are this standing's own, the only ones drawn under it: a」
	// 「[Opus 5.5] full project's, or a source the shade holds back. nil owns every error: Sentry refusing refuses」
	// 「[Opus 5.5] them all.」
	owns func(insight) bool
}

// 「[Opus 5.5] sentryDayLink is the Sentry day element in the app, as the island links to it (ios-common, link).」
const sentryDayLink = "sentry-day"

// 「[Opus 5.5] refusedStanding is Sentry refusing this node's errors, red, a panic.」
func refusedStanding(refused logger.SentryRefusal) sentryStanding {
	return sentryStanding{since: refused.Since, until: refused.Until(), says: refused.String(), failure: errors.What{
		Severity: errors.Panic,
		Context:  errors.Context{Surface: "sentry", Region: "errors"},
		Title:    "Sentry refuses this node's errors",
		Why:      refused.String(),
	}}
}

// 「[Opus 5.5] What each shade says, and how serious it is: the island draws each in its severity's colour.」
var shadesSaid = map[int]struct {
	severity errors.Severity
	title    string
}{
	priorityAgents: {errors.Info, "Sentry is not sent plugin errors"},
	priorityPeers:  {errors.Warn, "Sentry is not sent plugin, ramen, mycelia or ag errors"},
	priorityNode:   {errors.Err, "Sentry is sent only this node's own errors"},
	shadeNothing:   {errors.Panic, "Sentry is sent nothing more this month"},
}

// 「[Opus 5.5] shadeStanding is the month's shade as it stands from since, or nothing at the first shade.」
// "But why am I not being shown which project went over budget?"
// 「[Opus 5.5] Under it, a row for each source it held back today, the most different errors first, and the」
// 「[Opus 5.5] link into the Sentry day element. owns is whether an error's source is one it holds back.」
func shadeStanding(ladder sentryLadder, held []heldSource, owns func(source string) bool, since, now time.Time) (sentryStanding, bool) {
	said, holds := shadesSaid[ladder.Shade]
	if !holds {
		return sentryStanding{}, false
	}
	says := fmt.Sprintf("%d of %d errors sent to Sentry this month; at this pace, sending everything, %d by its end",
		ladder.Sent, ladder.PerMonth, ladder.Projected[0])
	rows := make([]string, 0, len(held))
	for _, one := range held {
		rows = append(rows, fmt.Sprintf("%s: %d different errors held back today", one.Source, one.Errors))
	}
	return sentryStanding{since: since, until: now.Add(time.Hour), says: says, rows: rows, link: sentryDayLink, owns: countsAgainstTheMonth(owns), failure: errors.What{
		Severity: said.severity,
		Context:  errors.Context{Surface: "sentry", Region: "month"},
		Title:    said.title,
		Why:      says,
	}}, true
}

// "AND WHEN A DAILY CAP OF A PROJECT IS REACHED, that should become a clear live-activity on my phone"
// "One row per violating project and a link to the App and an element for it in Web"
// 「[Opus 5.5] fullStanding is the day of one or more projects full: red, a panic, from the UTC day's start, so」
// 「[Opus 5.5] the next day's full is a new one, until the next UTC midnight, when each cap is whole again. Each」
// 「[Opus 5.5] project full is a row of its own; +10 is pressed in the app, where the link opens.」
// 「[Opus 5.5] projectOf is the Sentry project of a source's errors: the errors drawn under it are the full」
// 「[Opus 5.5] projects' own.」
func fullStanding(full []dayFull, projectOf func(source string) string, now time.Time) (sentryStanding, bool) {
	if len(full) == 0 {
		return sentryStanding{}, false
	}
	day := now.UTC().Truncate(24 * time.Hour)
	projects := make([]string, 0, len(full))
	rows := make([]string, 0, len(full))
	isFull := map[string]bool{}
	for _, one := range full {
		projects = append(projects, one.Project)
		isFull[one.Project] = true
		rows = append(rows, fmt.Sprintf("%s took %d of %d (counted by %s)", one.Project, one.Took, one.PerDay, one.CountedBy))
	}
	title := fmt.Sprintf("Sentry took %d of %s's %d errors today", full[0].Took, full[0].Project, full[0].PerDay)
	if len(full) > 1 {
		title = "Sentry's day is full for " + strings.Join(projects, ", ")
	}
	says := strings.Join(rows, "; ") + ". The node sends it nothing more until 00:00 UTC; +10 is in QNTX"
	owns := countsAgainstTheMonth(func(source string) bool { return isFull[projectOf(source)] })
	return sentryStanding{since: day, until: day.Add(24 * time.Hour), says: says, rows: rows, link: sentryDayLink, owns: owns, failure: errors.What{
		Severity: errors.Panic,
		Context:  errors.Context{Surface: "sentry", Region: "day"},
		Title:    title,
		Why:      says,
	}}, true
}

// 「[Opus 5.5] shadeHeld is the shade the month was last read at, and since when.」
var shadeHeld struct {
	sync.Mutex
	shade int
	since time.Time
}

// 「[Opus 5.5] whatStandsOfSentry is what the island is told stands of Sentry now: sentryStandingNow, unless the」
// 「[Opus 5.5] node was given another.」
func (s *QNTXServer) whatStandsOfSentry(ctx context.Context, now time.Time) (sentryStanding, bool) {
	if s.sentryStands != nil {
		return s.sentryStands(ctx, now)
	}
	return s.sentryStandingNow(ctx, now)
}

// 「[Opus 5.5] sentryStandingNow is what stands of Sentry now: its refusal first, else the month's shade.」
func (s *QNTXServer) sentryStandingNow(ctx context.Context, now time.Time) (sentryStanding, bool) {
	if refused, refusing := logger.SentryRefuses(now); refusing {
		standing := refusedStanding(refused)
		// 「[Opus 5.5] A refusal stands until Sentry takes an error again: what Apple is told it stands until moves with it.」
		if hour := now.Add(time.Hour); standing.until.Before(hour) {
			standing.until = hour
		}
		return standing, true
	}
	if s.nodeDB == nil || !logger.SentryRunning() {
		return sentryStanding{}, false
	}
	ladder, err := s.ladder(ctx, now)
	if err != nil {
		s.logger.Named("phones").Warnw("The island shows no shade: the month with Sentry was not read", "error", err)
		return sentryStanding{}, false
	}
	// 「[Opus 5.5] Nothing more this month stands over a project's full day; a full day over any other shade.」
	if ladder.Shade != shadeNothing {
		full, err := s.daysFull(ctx, now)
		if err != nil {
			s.logger.Named("phones").Warnw("The island shows no full day: what each project was sent today was not read", "error", err)
		} else if standing, stands := fullStanding(full, s.projectOf, now); stands {
			return standing, true
		}
	}
	shadeHeld.Lock()
	if ladder.Shade != shadeHeld.shade || shadeHeld.since.IsZero() {
		shadeHeld.shade, shadeHeld.since = ladder.Shade, now
	}
	since := shadeHeld.since
	shadeHeld.Unlock()
	held, err := s.heldBack(ctx, now, ladder.Shade)
	if err != nil {
		s.logger.Named("phones").Warnw("The shade names no source it holds back: what was held back today was not read", "error", err)
	}
	return shadeStanding(ladder, held, func(source string) bool { return s.priorityOf(source) < ladder.Shade }, since, now)
}

// 「[Opus 5.5] heldSource is a source the shade held back today, and how many different errors of it.」
type heldSource struct {
	Source string
	Errors int
}

// 「[Opus 5.5] heldBack is each source of which an error was offered to Sentry today and not sent, under」
// 「[Opus 5.5] shade: the most different errors first. Each is one row of errors_to_sentry, which keeps a」
// 「[Opus 5.5] different error once a UTC day, however often it fired.」
func (s *QNTXServer) heldBack(ctx context.Context, now time.Time, shade int) ([]heldSource, error) {
	rows, err := s.nodeDB.QueryContext(ctx,
		`SELECT source, COUNT(*) FROM errors_to_sentry WHERE day = ? AND sent = 0 AND priority < ?
		 GROUP BY source ORDER BY COUNT(*) DESC, source`, now.UTC().Format(time.DateOnly), shade)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read which sources were held back from Sentry today")
	}
	defer rows.Close()
	held := []heldSource{}
	for rows.Next() {
		var one heldSource
		if err := rows.Scan(&one.Source, &one.Errors); err != nil {
			return nil, errors.Wrap(err, "failed to read a source held back from Sentry today")
		}
		held = append(held, one)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "failed to read every source held back from Sentry today")
	}
	return held, nil
}

// 「[Opus 5.5] countsAgainstTheMonth owns an error of a source whose is, at error or panic: what Sentry's」
// 「[Opus 5.5] month counts. A warning is never offered to Sentry.」
func countsAgainstTheMonth(whose func(source string) bool) func(insight) bool {
	return func(one insight) bool {
		return whose != nil && (one.severity == string(errors.Err) || one.severity == string(errors.Panic)) && whose(one.source)
	}
}

// "Apple is saying max 8 hours per activity, we dont care, we keep it going by cancelling beofre it ends and starting again."
// 「[Opus 5.5] As laye does it (crates/laye-front/src/island.rs, RENEW): canceled at seven hours, and started again.」
const sentryRenews = 7 * time.Hour

// 「[Opus 5.5] sentryStarted is when one was started on a phone, and for the refusal that began when.」
type sentryStarted struct{ since, at time.Time }

// 「[Opus 5.5] renews is whether one started then is canceled and started again now.」
func (one sentryStarted) renews(now time.Time) bool { return now.Sub(one.at) >= sentryRenews }

// 「[Opus 5.5] sentryStartedOn is each phone it was started on.」
var sentryStartedOn sync.Map

// 「[Opus 5.5] sentryShown is what the Live Activity of a refusal shows, and the Error it wears: the refusal」
// 「[Opus 5.5] once, as the Error, and under it the latest errors whose turn it is (phones_insights.go). What」
// 「[Opus 5.5] Apple does not take goes first: the errors from the last, the Error a tap opens, then the error」
// 「[Opus 5.5] under the refusal. The refusal stands either way.」
func sentryShown(latest func() []insight, standing sentryStanding, now time.Time) (waitsShown, *errors.Error) {
	failure := node.Make(standing.failure)
	alone := waitsShown{
		// 「[Opus 5.5] By the hour: with what Sentry said, also once an hour at most, and the latest errors'」
		// 「[Opus 5.5] turn, every fifteen minutes, about five pushes an hour.」
		Due:      float64(standing.until.Truncate(time.Hour).Unix()),
		Segments: []waitsSegment{},
		Presses:  []waitsPress{},
		rows:     standing.rows,
		link:     standing.link,
	}
	fits := func(shown waitsShown) bool {
		return apns.Fits(sentryStarts("", shown, &failure, standing)) && apns.Fits(sentryMoves("", shown, &failure, standing))
	}
	// 「[Opus 5.5] An error Apple does not take even by its title is not in the turn: it would stand first while」
	// 「[Opus 5.5] it is to be alerted of, show nothing, and keep every other error off the island.」
	// "And are those errors on the rows errors that belong to the quota breaking project?"
	// 「[Opus 5.5] Only the standing's own errors are in the turn, under its rows: a turn held from before it」
	// 「[Opus 5.5] is read through the same, so no other error stays on.」
	owned := func(one insight) bool { return standing.owns == nil || standing.owns(one) }
	shownAtAll := func() []insight {
		return slices.DeleteFunc(latest(), func(one insight) bool {
			titled := alone
			titled.Says = one.says
			one.alerts = alertNew
			titled.alerts = []insight{one}
			return !owned(one) || !fits(titled)
		})
	}
	turn := slices.DeleteFunc(slices.Clone(insightNow(shownAtAll, now)), func(one insight) bool { return !owned(one) })
	// 「[Opus 5.5] Rows that Apple does not take go last, after every error: what stands is still worn.」
	unrowed := alone
	unrowed.rows = nil
	if len(turn) == 0 {
		if fits(alone) {
			return alone, &failure
		}
		return unrowed, &failure
	}
	// "Alert on new."
	// 「[Opus 5.5] Each alerts of what it shows: one that shows the first alone alerts of the first alone.」
	titled := alone
	titled.Says, titled.alerts = turn[0].says, alertsIn(turn[:1])
	said := titled
	said.Preview = turn[0].preview
	opened := said
	opened.opens = turn[0].whole
	// "Don't we have room for a third one if you used space more efficiently?"
	// 「[Opus 5.5] Each error of the turn whole (ios-common, shows): the expanded island draws each, and a tap」
	// 「[Opus 5.5] on one opens it. What Apple does not take goes from the end: the second, then the first, then」
	// 「[Opus 5.5] the whole a tap opens, then the why.」
	ladder := []waitsShown{}
	for n := len(turn); n > 0; n-- {
		each := opened
		each.alerts = alertsIn(turn[:n])
		for _, one := range turn[:n] {
			each.shows = append(each.shows, one.whole)
		}
		ladder = append(ladder, each)
	}
	for _, shown := range append(ladder, opened, said, titled, alone) {
		if fits(shown) {
			return shown, &failure
		}
	}
	return unrowed, &failure
}

// 「[Opus 5.5] sentryStarts is the start of the Live Activity of a refusal on one phone, showing shown.」
func sentryStarts(token string, shown waitsShown, failure *errors.Error, standing sentryStanding) apns.Activity {
	return apns.Activity{
		Token: token, Event: apns.ActivityStarts,
		Type: waitsType,
		// 「[Opus 5.5] No title: the island says what stands after its line, and "Sentry" is the Error's already.」
		Attributes: waitsOf{Waits: sentryWaits, Kind: "sentry", Title: ""},
		State:      islandShown{Waits: sentryWaits, Shown: shown, Failure: failure},
		Title:      failure.Title(), Body: standing.says,
		Stale: standing.until, Expires: standing.until,
	}
}

// 「[Opus 5.5] sentryMoves is a move of the Live Activity of a refusal to shown, alerting where it alerts of an error.」
func sentryMoves(token string, shown waitsShown, failure *errors.Error, standing sentryStanding) apns.Activity {
	return alertOn(apns.Activity{
		Token: token, Event: apns.ActivityMoves,
		State: islandShown{Waits: sentryWaits, Shown: shown, Failure: failure},
		Stale: standing.until,
	}, shown.alerts)
}

// 「[Opus 5.5] showSentryRefusing starts the Live Activity of a refusal on each of ROOT's phones it does not stand on.」
// 「[Opus 5.5] What a start alerts of is added to said, and written once the look is done (alertsSaid).」
func (s *QNTXServer) showSentryRefusing(ctx context.Context, live map[string]started, now time.Time, said alertsSaid) error {
	standing, stands := s.whatStandsOfSentry(ctx, now)
	if !stands {
		return nil
	}
	return s.showSentryRefused(ctx, live, standing, now, said)
}

// 「[Opus 5.5] showSentryRefused starts it where it does not stand, and where it stood seven hours cancels it and starts it again.」
func (s *QNTXServer) showSentryRefused(ctx context.Context, live map[string]started, standing sentryStanding, now time.Time, said alertsSaid) error {
	tokens, err := s.phones()
	if err != nil {
		return err
	}
	renewing := map[string]bool{}
	without := slices.DeleteFunc(slices.Clone(tokens), func(token string) bool {
		last, begun := sentryStartedOn.Load(token)
		stands := standsOn(live, sentryWaits, token, false)
		switch {
		case begun && last.(sentryStarted).renews(now):
			renewing[token] = true
			return false
		case begun && last.(sentryStarted).since.Equal(standing.since):
			return true
		case stands:
			// 「[Opus 5.5] Started before this node was: its seven hours are counted from when it was started,」
			// 「[Opus 5.5] as the node's records say, so a restart does not carry it past Apple's eight.」
			at := startedOn(live, sentryWaits, token)
			if at.IsZero() || at.After(now) {
				at = now
			}
			sentryStartedOn.Store(token, sentryStarted{since: standing.since, at: at})
			if (sentryStarted{at: at}).renews(now) {
				renewing[token] = true
				return false
			}
			return true
		}
		return false
	})
	if len(without) == 0 {
		return nil
	}
	shows, err := s.theShower()
	if err != nil {
		return err
	}
	shown, failure := sentryShown(s.latestErrors, standing, now)
	// 「[Opus 5.5] Known before one stands is canceled: a start Apple would not take ends none.」
	if !apns.Fits(sentryStarts("", shown, failure, standing)) {
		return errors.Newf("what stands of Sentry is not started: what it says, %d bytes, is more than Apple takes", len(standing.says))
	}
	begun, failed := 0, []string{}
	for _, token := range without {
		if renewing[token] {
			if err := s.cancelSentryOn(ctx, shows, live, token, now); err != nil {
				failed = append(failed, err.Error())
				continue
			}
		}
		within, done := context.WithTimeout(ctx, shownWithin)
		_, err := shows.Show(within, sentryStarts(token, shown, failure, standing))
		done()
		var gone *apns.Refused
		switch {
		case err == nil:
			sentryStartedOn.Store(token, sentryStarted{since: standing.since, at: now})
			begun++
		case errors.As(err, &gone) && gone.Gone:
			if err := s.nodeRecords().nodeRecord(s.nodeActor(), phonesSubject, token, "_", map[string]any{"platform": "ios", "gone": true}); err != nil {
				failed = append(failed, err.Error())
			}
		default:
			failed = append(failed, err.Error())
		}
	}
	// 「[Opus 5.5] Started showing errors to alert of: the start lit the island with them, and they are alerted of.」
	if begun > 0 {
		said.add(shown.alerts)
	}
	if begun > 0 {
		s.logger.Infow("What stands of Sentry is on ROOT's phone", "title", failure.Title(), "says", standing.says, "phones", begun)
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return errors.New(strings.Join(slices.Compact(failed), "; "))
	}
	return nil
}

// 「[Opus 5.5] startedOn is when the earliest one of waits standing on phone was started, or zero for none.」
func startedOn(live map[string]started, waits, phone string) time.Time {
	var earliest time.Time
	for _, one := range live {
		if one.Waits == waits && one.Phone == phone && !one.Since.IsZero() && (earliest.IsZero() || one.Since.Before(earliest)) {
			earliest = one.Since
		}
	}
	return earliest
}

// 「[Opus 5.5] cancelSentryOn ends every one that stands on a phone, at once, so the next is started in its place.」
func (s *QNTXServer) cancelSentryOn(ctx context.Context, shows shower, live map[string]started, phone string, now time.Time) error {
	for token, one := range live {
		if one.Waits != sentryWaits || one.Phone != phone {
			continue
		}
		within, done := context.WithTimeout(ctx, shownWithin)
		_, err := shows.Show(within, apns.Activity{
			Token: token, Event: apns.ActivityEnds, Gone: now,
			State: islandShown{Waits: sentryWaits, Shown: ended("started again")},
		})
		done()
		var gone *apns.Refused
		if err != nil && !(errors.As(err, &gone) && gone.Gone) {
			return err
		}
		if err := s.nodeRecords().nodeRecord(s.nodeActor(), activitiesSubject, token, "_", map[string]any{
			"platform": "ios", "waits": sentryWaits, "phone": phone, "gone": true,
		}); err != nil {
			return err
		}
		delete(live, token)
	}
	return nil
}
