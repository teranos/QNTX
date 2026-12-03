package logger

import (
	"net/http"
	"slices"
	"strconv"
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

// 「[Opus 5.5] SentryRefusal is Sentry refusing this node's errors: since when, last when, how many answers said it,」
// 「[Opus 5.5] and what the last one said.」
type SentryRefusal struct {
	Since time.Time
	Last  time.Time
	Times int
	Said  string
	// 「[Opus 5.5] Ends is the latest time Sentry said it refuses until.」
	Ends time.Time
	// 「[Opus 5.5] saidAt is when Said was last taken: it changes once an hour at most.」
	saidAt time.Time
}

// 「[Opus 5.5] refusedFor is how long one refusal stands: an SDK that was refused sends its errors no more until」
// 「[Opus 5.5] Sentry's retry-after, so the refusal is not said again every minute.」
const refusedFor = 2 * time.Hour

var (
	refusalMu sync.Mutex
	refusal   *SentryRefusal
	// 「[Opus 5.5] watchedSince is when this process began reading Sentry's answers.」
	watchedSince = time.Now()
)

// 「[Opus 5.5] refusalSeen is the Sentry client's transport, reading each answer for a refusal of errors.」
type refusalSeen struct {
	next http.RoundTripper
	now  func() time.Time
}

func (r refusalSeen) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := r.next.RoundTrip(req)
	if err != nil {
		return res, err
	}
	if said, wait := refusedErrors(res); len(said) > 0 {
		noteRefused(said, wait, r.now())
	}
	return res, nil
}

// 「[Opus 5.5] refusedErrors is what an answer says of a refusal of errors, and nothing where it says none.」
// 「[Opus 5.5] X-Sentry-Rate-Limits is a comma list of retry_after:categories:scope:reason_code, where no」
// 「[Opus 5.5] categories is every category.」
func refusedErrors(res *http.Response) (said string, wait time.Duration) {
	limits := res.Header.Get("X-Sentry-Rate-Limits")
	for _, one := range strings.Split(limits, ",") {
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
		if until := seconds(parts[0]); len(said) == 0 || until > wait {
			said, wait = reason+" for the "+scope, until
		}
	}
	// 「[Opus 5.5] Where the header is, it alone says which categories are refused: a 429 for logs refuses no error.」
	if len(limits) == 0 && res.StatusCode == http.StatusTooManyRequests {
		return "429 " + http.StatusText(http.StatusTooManyRequests), seconds(res.Header.Get("Retry-After"))
	}
	return said, wait
}

// 「[Opus 5.5] seconds is what Sentry says to wait, and a minute where it is not a number of seconds.」
func seconds(said string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(said))
	if err != nil || n < 0 {
		return time.Minute
	}
	return time.Duration(n) * time.Second
}

func noteRefused(said string, wait time.Duration, now time.Time) {
	refusalMu.Lock()
	defer refusalMu.Unlock()
	if refusal == nil || now.After(refusal.Until()) {
		refusal = &SentryRefusal{Since: now}
	}
	refusal.Last = now
	refusal.Times++
	if ends := now.Add(wait); ends.After(refusal.Ends) {
		refusal.Ends = ends
	}
	if len(refusal.Said) == 0 || now.Sub(refusal.saidAt) >= time.Hour {
		refusal.Said, refusal.saidAt = said, now
	}
}

// 「[Opus 5.5] SentryRefuses is Sentry refusing this node's errors as of now.」
func SentryRefuses(now time.Time) (SentryRefusal, bool) {
	refusalMu.Lock()
	defer refusalMu.Unlock()
	if refusal == nil || now.After(refusal.Until()) {
		return SentryRefusal{}, false
	}
	return *refusal, true
}

// 「[Opus 5.5] SentryQuiet is whether this process has read Sentry's answers for refusedFor and saw no refusal in」
// 「[Opus 5.5] that time. A node that just started has not, and knows nothing of what Sentry refused before it.」
func SentryQuiet(now time.Time) bool {
	_, refusing := SentryRefuses(now)
	return !refusing && now.Sub(watchedSince) > refusedFor
}

// 「[Opus 5.5] Until is when the refusal no longer stands, if Sentry says it no more.」
func (r SentryRefusal) Until() time.Time {
	if quiet := r.Last.Add(refusedFor); quiet.After(r.Ends) {
		return quiet
	}
	return r.Ends
}

// 「[Opus 5.5] String is the refusal as one line. It is the same for as long as Sentry says the same: how many」
// 「[Opus 5.5] answers said it is in Times.」
func (r SentryRefusal) String() string {
	return r.Said + "; first seen by this node " + r.Since.UTC().Format(time.RFC3339)
}
