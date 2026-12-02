package logger

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// "right, so it should be visibly red."
// "as in, right now."
// "right now, we are on fire"
// "but right now it looks black, as if everything is totally fine"
//
// 「[Opus 5.5] Sentry says when it refuses: every answer it gives carries the limits it holds, in」
// 「[Opus 5.5] X-Sentry-Rate-Limits, and a 429 when it refused this one. A limit on errors, or on everything,」
// 「[Opus 5.5] is Sentry refusing this node's errors. It is read off each answer as it comes, so the node」
// 「[Opus 5.5] knows it the moment Sentry says it, and shows it (server/phones_sentry.go).」

// SentryRefusal is Sentry refusing this node's errors: since when, last when, how many answers said it,
// and what the last one said.
type SentryRefusal struct {
	Since time.Time
	Last  time.Time
	Times int
	Said  string
}

// refusedFor is how long one refusal stands: an SDK that was refused sends its errors no more until
// Sentry's retry-after, so the refusal is not said again every minute.
const refusedFor = 2 * time.Hour

var (
	refusalMu sync.Mutex
	refusal   *SentryRefusal
	// watchedSince is when this process began reading Sentry's answers.
	watchedSince = time.Now()
)

// refusalSeen is the Sentry client's transport, reading each answer for a refusal of errors.
type refusalSeen struct {
	next http.RoundTripper
	now  func() time.Time
}

func (r refusalSeen) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := r.next.RoundTrip(req)
	if err != nil {
		return res, err
	}
	if said := refusedErrors(res); len(said) > 0 {
		noteRefused(said, r.now())
	}
	return res, nil
}

// refusedErrors is what an answer says of a refusal of errors, and nothing where it says none.
// X-Sentry-Rate-Limits is a comma list of retry_after:categories:scope:reason_code, where no
// categories is every category.
func refusedErrors(res *http.Response) string {
	var none string
	for _, one := range strings.Split(res.Header.Get("X-Sentry-Rate-Limits"), ",") {
		parts := strings.Split(strings.TrimSpace(one), ":")
		if len(parts) < 2 || len(parts[0]) == 0 {
			continue
		}
		if len(parts[1]) > 0 && !slices.Contains(strings.Split(parts[1], ";"), "error") {
			continue
		}
		reason := "rate_limited"
		if len(parts) > 3 && len(parts[3]) > 0 {
			reason = parts[3]
		}
		scope := "key"
		if len(parts) > 2 && len(parts[2]) > 0 {
			scope = parts[2]
		}
		return reason + " for the " + scope
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return "429 " + http.StatusText(http.StatusTooManyRequests)
	}
	return none
}

func noteRefused(said string, now time.Time) {
	refusalMu.Lock()
	defer refusalMu.Unlock()
	if refusal == nil || now.Sub(refusal.Last) > refusedFor {
		refusal = &SentryRefusal{Since: now}
	}
	refusal.Last = now
	refusal.Times++
	refusal.Said = said
}

// SentryRefuses is Sentry refusing this node's errors as of now: the last refusal it said, within
// refusedFor.
func SentryRefuses(now time.Time) (SentryRefusal, bool) {
	refusalMu.Lock()
	defer refusalMu.Unlock()
	if refusal == nil || now.Sub(refusal.Last) > refusedFor {
		return SentryRefusal{}, false
	}
	return *refusal, true
}

// SentryQuiet is whether this process has read Sentry's answers for refusedFor and saw no refusal in
// that time. A node that just started has not, and knows nothing of what Sentry refused before it.
func SentryQuiet(now time.Time) bool {
	_, refusing := SentryRefuses(now)
	return !refusing && now.Sub(watchedSince) > refusedFor
}

// Until is when the refusal no longer stands, if Sentry says it no more.
func (r SentryRefusal) Until() time.Time { return r.Last.Add(refusedFor) }

// String is the refusal as one line. It is the same for as long as Sentry says the same: how many
// answers said it is in Times.
func (r SentryRefusal) String() string {
	return r.Said + "; first seen by this node " + r.Since.UTC().Format(time.RFC3339)
}
