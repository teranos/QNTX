package logger

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// "right now, we are on fire"
// 「[Opus 5.5] A refusal is read off Sentry's own answer: a limit on errors, or on every category, or a 429.」
func TestSentrySaysItRefusesErrors(t *testing.T) {
	answer := func(status int, limits string) *http.Response {
		res := &http.Response{StatusCode: status, Header: http.Header{}}
		if limits != "" {
			res.Header.Set("X-Sentry-Rate-Limits", limits)
		}
		return res
	}
	assert.Equal(t, "usage_exceeded for the organization",
		saidOf(answer(200, "60:error;transaction:organization:usage_exceeded")))
	assert.Equal(t, "rate_limited for the key", saidOf(answer(429, "30::key")))
	assert.Equal(t, "", saidOf(answer(200, "60:transaction:organization:usage_exceeded")),
		"a limit on another category is no refusal of errors")
	assert.Equal(t, "429 Too Many Requests", saidOf(answer(429, "")))
	assert.Equal(t, "", saidOf(answer(200, "")))
	assert.Equal(t, "", saidOf(answer(429, "60:log_item:organization:usage_exceeded")), "a 429 for logs refuses no error")
}

// 「[Opus 5.5] A refusal stands from the first answer that said it until refusedFor after the last.」
func TestARefusalStandsUntilSentryStopsSayingIt(t *testing.T) {
	refusal = nil
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	_, refusing := SentryRefuses(at)
	assert.False(t, refusing)

	noteRefused("usage_exceeded for the organization", time.Minute, at)
	noteRefused("usage_exceeded for the organization", time.Minute, at.Add(time.Hour))
	said, refusing := SentryRefuses(at.Add(90 * time.Minute))
	assert.True(t, refusing)
	assert.Equal(t, at, said.Since)
	assert.Equal(t, 2, said.Times)

	_, refusing = SentryRefuses(at.Add(time.Hour + refusedFor + time.Minute))
	assert.False(t, refusing, "Sentry said nothing of it for refusedFor")

	refusal, watchedSince = nil, at
	assert.False(t, SentryQuiet(at.Add(time.Minute)), "a node that just started knows of no refusal before it")
	assert.True(t, SentryQuiet(at.Add(refusedFor+time.Minute)))
	watchedSince = time.Now()
}

func saidOf(res *http.Response) string {
	said, _ := refusedErrors(res)
	return said
}

// 「[Opus 5.5] Sentry says until when: a refusal stands at least that long, however quiet Sentry is meanwhile.」
func TestARefusalStandsAsLongAsSentrySaid(t *testing.T) {
	refusal = nil
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	noteRefused("usage_exceeded for the organization", 3*time.Hour, at)
	noteRefused("rate_limited for the key", time.Minute, at.Add(time.Minute))
	said, refusing := SentryRefuses(at.Add(2*time.Hour + 30*time.Minute))
	assert.True(t, refusing)
	assert.Equal(t, "usage_exceeded for the organization", said.Said, "what is shown changes once an hour at most")
	_, refusing = SentryRefuses(at.Add(3*time.Hour + time.Minute))
	assert.False(t, refusing)

	noteRefused("rate_limited for the key", 3*time.Hour, at.Add(4*time.Hour))
	noteRefused("usage_exceeded for the organization", 3*time.Hour, at.Add(4*time.Hour+59*time.Minute))
	said, _ = SentryRefuses(at.Add(5 * time.Hour))
	assert.Equal(t, "rate_limited for the key", said.Said)
	noteRefused("usage_exceeded for the organization", 3*time.Hour, at.Add(5*time.Hour))
	said, _ = SentryRefuses(at.Add(5 * time.Hour))
	assert.Equal(t, "usage_exceeded for the organization", said.Said, "an hour on, the new reason is shown")
	_, refusing = SentryRefuses(at.Add(9 * time.Hour))
	assert.False(t, refusing)
	refusal = nil
}
