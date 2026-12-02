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

// 「[Opus 5.5] sentryStartedOn is each phone it was started on, by when the refusal it stood for began: started once」
// 「[Opus 5.5] a refusal, as the app hands its own token back after.」
var sentryStartedOn sync.Map

// 「[Opus 5.5] sentryShown is what the Live Activity of a refusal shows, and the Error it wears.」
func sentryShown(refused logger.SentryRefusal) (waitsShown, *errors.Error) {
	failure := node.Make(errors.What{
		Severity: errors.Panic,
		Context:  errors.Context{Surface: "sentry", Region: "errors"},
		Title:    "Sentry refuses this node's errors",
		Why:      refused.String(),
	})
	return waitsShown{
		Says:    "Sentry refuses errors",
		Preview: refused.String(),
		// 「[Opus 5.5] By the hour: what it shows changes, and is pushed, once an hour at most.」
		Due:      float64(refused.Until().Truncate(time.Hour).Unix()),
		Segments: []waitsSegment{},
		Presses:  []waitsPress{},
	}, &failure
}

// 「[Opus 5.5] showSentryRefusing starts the Live Activity of a refusal on each of ROOT's phones it does not stand on.」
func (s *QNTXServer) showSentryRefusing(ctx context.Context, live map[string]started, now time.Time) error {
	refused, refusing := logger.SentryRefuses(now)
	if !refusing {
		return nil
	}
	tokens, err := s.phones()
	if err != nil {
		return err
	}
	without := slices.DeleteFunc(slices.Clone(tokens), func(token string) bool {
		if since, begun := sentryStartedOn.Load(token); begun && since.(time.Time).Equal(refused.Since) {
			return true
		}
		return standsOn(live, sentryWaits, token, false)
	})
	if len(without) == 0 {
		return nil
	}
	shows, err := s.theShower()
	if err != nil {
		return err
	}
	shown, failure := sentryShown(refused)
	begun, failed := 0, []string{}
	for _, token := range without {
		within, done := context.WithTimeout(ctx, shownWithin)
		_, err := shows.Show(within, apns.Activity{
			Token: token, Event: apns.ActivityStarts,
			Type:       waitsType,
			Attributes: waitsOf{Waits: sentryWaits, Kind: "sentry", Title: "Sentry"},
			State:      islandShown{Waits: sentryWaits, Shown: shown, Failure: failure},
			Title:      failure.Title(), Body: refused.String(), Sound: "default",
			Stale: refused.Until(), Expires: refused.Until(),
		})
		done()
		var gone *apns.Refused
		switch {
		case err == nil:
			sentryStartedOn.Store(token, refused.Since)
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
