package logger

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// "so it's not just Sentry wont accept errors anymore"
// 「[Opus 5.5] A refusal stands from the first answer that said it until Sentry takes an error again, however」
// 「[Opus 5.5] quiet Sentry is meanwhile, and what keeps it is told each change.」
func TestARefusalStandsUntilSentryTakesAnErrorAgain(t *testing.T) {
	refusal, keepRefusal, changes, kept = nil, nil, 0, 0
	var told []*SentryRefusal
	KeepRefusalWith(func(r *SentryRefusal) bool { told = append(told, r); return true })
	t.Cleanup(func() { KeepRefusalWith(nil); refusal, tookAt = nil, time.Time{} })
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	_, refusing := SentryRefuses(at)
	assert.False(t, refusing)

	noteRefused("usage_exceeded for the organization", time.Minute, at)
	noteRefused("usage_exceeded for the organization", time.Minute, at.Add(time.Hour))
	said, refusing := SentryRefuses(at.Add(30 * time.Hour))
	assert.True(t, refusing, "a day of quiet is no error taken")
	assert.Equal(t, at, said.Since)
	assert.Equal(t, 2, said.Times)
	assert.Len(t, told, 2)
	assert.False(t, SentryTookAnError())

	noteTaken()
	_, refusing = SentryRefuses(at.Add(30 * time.Hour))
	assert.False(t, refusing, "Sentry took an error")
	assert.True(t, SentryTookAnError(), "the island ends it at once, not two hours on")
	assert.Nil(t, told[len(told)-1], "what keeps it is told it stands no more")

	refusal, watchedSince = nil, at
	assert.False(t, SentryQuiet(at.Add(time.Minute)), "a node that just started knows of no refusal before it")
	assert.True(t, SentryQuiet(at.Add(refusedFor+time.Minute)))
	watchedSince = time.Now()
}

// 「[Opus 5.5] A refusal noted before the node keeps refusals is kept when it starts to; one not kept is」
// 「[Opus 5.5] handed again, and what is kept is always the refusal as it stands last.」
func TestARefusalIsKeptWhateverCameFirstAndWhateverFailed(t *testing.T) {
	refusal, keepRefusal, changes, kept = nil, nil, 0, 0
	t.Cleanup(func() { KeepRefusalWith(nil); refusal, tookAt = nil, time.Time{} })
	at := time.Date(2026, 12, 6, 18, 44, 0, 0, time.UTC)
	noteRefused("usage_exceeded for the organization", time.Minute, at)

	var told []*SentryRefusal
	takes := false
	KeepRefusalWith(func(r *SentryRefusal) bool { told = append(told, r); return takes })
	require.Len(t, told, 1, "what was noted before the keeper was not kept")
	require.NotNil(t, told[0])

	noteTaken()
	require.Len(t, told, 2)
	assert.Nil(t, told[1], "Sentry took an error: it stands no more")

	takes = true
	KeepRefusal()
	require.Len(t, told, 3, "what failed to be kept was not handed again")
	assert.Nil(t, told[2], "the refusal as it stands last, not as it stood when it failed")
	KeepRefusal()
	assert.Len(t, told, 3, "what is kept is not handed again")
}

// 「[Opus 5.5] A restarted node knows the refusal it kept; one Sentry says since stands over it.」
func TestARefusalKeptBeforeARestartStands(t *testing.T) {
	refusal = nil
	t.Cleanup(func() { refusal = nil })
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	SeedRefusal(SentryRefusal{Since: at, Last: at, Times: 4, Said: "usage_exceeded for the organization"})
	said, refusing := SentryRefuses(at.Add(9 * time.Hour))
	assert.True(t, refusing)
	assert.Equal(t, 4, said.Times)
	SeedRefusal(SentryRefusal{Since: at.Add(time.Hour), Said: "rate_limited for the key"})
	said, _ = SentryRefuses(at.Add(9 * time.Hour))
	assert.Equal(t, "usage_exceeded for the organization", said.Said, "a seed does not stand over what is held")
}

// 「[Opus 5.5] Only an envelope with an error in it is read as one, and its body goes on whole.」
func TestOnlyAnErrorSentIsAnErrorTaken(t *testing.T) {
	sent := func(body string) *http.Request {
		r, _ := http.NewRequest(http.MethodPost, "https://sentry.invalid/api/1/envelope/", strings.NewReader(body))
		return r
	}
	withEvent := sent("{}\n{\"type\":\"event\",\"length\":2}\n{}\n")
	assert.True(t, carriesAnError(withEvent))
	left, _ := io.ReadAll(withEvent.Body)
	assert.Equal(t, "{}\n{\"type\":\"event\",\"length\":2}\n{}\n", string(left), "the body goes on as it was")
	assert.False(t, carriesAnError(sent("{}\n{\"type\":\"log\"}\n{}\n")))
}

func saidOf(res *http.Response) string {
	said, _ := refusedErrors(res)
	return said
}

// 「[Opus 5.5] What is shown changes once an hour at most, however often Sentry says another reason.」
func TestWhatIsShownOfARefusalChangesHourly(t *testing.T) {
	refusal = nil
	t.Cleanup(func() { refusal = nil })
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	noteRefused("usage_exceeded for the organization", 3*time.Hour, at)
	noteRefused("rate_limited for the key", time.Minute, at.Add(time.Minute))
	said, _ := SentryRefuses(at.Add(2*time.Hour + 30*time.Minute))
	assert.Equal(t, "usage_exceeded for the organization", said.Said)
	noteRefused("rate_limited for the key", 3*time.Hour, at.Add(time.Hour+time.Minute))
	said, _ = SentryRefuses(at.Add(time.Hour + time.Minute))
	assert.Equal(t, "rate_limited for the key", said.Said, "an hour on, the new reason is shown")
}
