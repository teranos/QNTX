package server

import (
	"context"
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
// 「[Opus 5.5] once, as the Error, and under it the latest error whose turn it is (phones_insights.go). What」
// 「[Opus 5.5] Apple does not take goes first: the Error a tap opens, then the error under the refusal. The」
// 「[Opus 5.5] refusal stands either way.」
func sentryShown(latest func() []insight, refused logger.SentryRefusal, now time.Time) (waitsShown, *errors.Error) {
	failure := node.Make(errors.What{
		Severity: errors.Panic,
		Context:  errors.Context{Surface: "sentry", Region: "errors"},
		Title:    "Sentry refuses this node's errors",
		Why:      refused.String(),
	})
	turn := insightNow(latest, now)
	alone := waitsShown{
		// 「[Opus 5.5] By the hour: with what Sentry said, also once an hour at most, and the latest error's」
		// 「[Opus 5.5] turn, every fifteen minutes, about five pushes an hour.」
		Due:      float64(refused.Until().Truncate(time.Hour).Unix()),
		Segments: []waitsSegment{},
		Presses:  []waitsPress{},
	}
	said := alone
	said.Says, said.Preview = turn.says, turn.preview
	opened := said
	opened.opens = turn.whole
	for _, shown := range []waitsShown{opened, said} {
		if apns.Fits(sentryStarts("", shown, &failure, refused)) {
			return shown, &failure
		}
	}
	return alone, &failure
}

// 「[Opus 5.5] sentryStarts is the start of the Live Activity of a refusal on one phone, showing shown.」
func sentryStarts(token string, shown waitsShown, failure *errors.Error, refused logger.SentryRefusal) apns.Activity {
	return apns.Activity{
		Token: token, Event: apns.ActivityStarts,
		Type: waitsType,
		// 「[Opus 5.5] No title: the island says what stands after its line, and "Sentry" is the Error's already.」
		Attributes: waitsOf{Waits: sentryWaits, Kind: "sentry", Title: ""},
		State:      islandShown{Waits: sentryWaits, Shown: shown, Failure: failure},
		Title:      failure.Title(), Body: refused.String(),
		Stale: refused.Until(), Expires: refused.Until(),
	}
}

// 「[Opus 5.5] showSentryRefusing starts the Live Activity of a refusal on each of ROOT's phones it does not stand on.」
func (s *QNTXServer) showSentryRefusing(ctx context.Context, live map[string]started, now time.Time) error {
	refused, refusing := logger.SentryRefuses(now)
	if !refusing {
		return nil
	}
	return s.showSentryRefused(ctx, live, refused, now)
}

// 「[Opus 5.5] showSentryRefused starts it where it does not stand, and where it stood seven hours cancels it and starts it again.」
func (s *QNTXServer) showSentryRefused(ctx context.Context, live map[string]started, refused logger.SentryRefusal, now time.Time) error {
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
		case begun && last.(sentryStarted).since.Equal(refused.Since):
			return true
		case stands:
			// 「[Opus 5.5] Started before this node was: its seven hours are counted from here.」
			sentryStartedOn.Store(token, sentryStarted{since: refused.Since, at: now})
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
	shown, failure := sentryShown(s.latestErrors, refused, now)
	// 「[Opus 5.5] Known before one stands is canceled: a start Apple would not take ends none.」
	if !apns.Fits(sentryStarts("", shown, failure, refused)) {
		return errors.Newf("Sentry refusing this node's errors is not started: what Sentry said, %d bytes, is more than Apple takes", len(refused.String()))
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
		_, err := shows.Show(within, sentryStarts(token, shown, failure, refused))
		done()
		var gone *apns.Refused
		switch {
		case err == nil:
			sentryStartedOn.Store(token, sentryStarted{since: refused.Since, at: now})
			begun++
		case errors.As(err, &gone) && gone.Gone:
			if err := s.nodeRecords().nodeRecord(s.nodeActor(), phonesSubject, token, "_", map[string]any{"platform": "ios", "gone": true}); err != nil {
				failed = append(failed, err.Error())
			}
		default:
			failed = append(failed, err.Error())
		}
	}
	if begun > 0 {
		s.logger.Infow("Sentry refusing this node's errors stands on ROOT's phone, red", "refusal", refused.String(), "phones", begun)
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return errors.New(strings.Join(slices.Compact(failed), "; "))
	}
	return nil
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
