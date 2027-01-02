package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] The table as https://sentry.io/pricing/index.md said it on 2 January 2027, with a table before it that」
// 「[Opus 5.6] names the plans too.」
const sentrysPricing = `# Pricing: Free Developer Plan, Pay as You Grow

| Feature | Developer | Team | Business |
|---|---|---|---|
| Users | 1 | Unlimited | Unlimited |

## Included volume and pay-as-you-go rates

| Telemetry | Developer | Team | Business | Additional usage |
|---|---|---|---|---|
| Errors | 5,000 | 50,000 | 50,000 | From $0.000363 / error |
| Spans | 5M | 5M | 5M | From $0.0000020 / span |
| Logs | 5 GB | 5 GB | 5 GB | $0.50 / GB |
`

func TestWhatAPlanHoldsIsReadFromSentrysTable(t *testing.T) {
	holds, err := planHolds(sentrysPricing, "Developer")
	require.NoError(t, err)
	assert.Equal(t, map[string]int{usage.SentryErrors: 5_000, usage.SentrySpans: 5_000_000}, holds)

	holds, err = planHolds(sentrysPricing, "team")
	require.NoError(t, err)
	assert.Equal(t, 50_000, holds[usage.SentryErrors])

	for says, page := range map[string]string{
		"no such plan":      "| Telemetry | Hobby |\n|---|---|\n| Errors | 5,000 |\n| Spans | 5M |\n",
		"no row of spans":   "| Telemetry | Developer |\n|---|---|\n| Errors | 5,000 |\n",
		"no count":          "| Telemetry | Developer |\n|---|---|\n| Errors | Unlimited |\n| Spans | 5M |\n",
		"no table":          "Errors: 5,000 on Developer",
		"another table's":   "| Telemetry | Developer |\n\n| Errors | 5,000 |\n| Spans | 5M |\n",
		"nothing was said.": "",
	} {
		_, err := planHolds(page, "Developer")
		assert.Error(t, err, says)
	}
}

// 「[Opus 5.6] On 2 January 2027 Sentry had taken 2962 of 5,000, and the node held every error back.」
func TestTheLadderIsHeldToWhatSentrySaysThePlanHolds(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 10, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = sentryTook(2962)
	asked, answers := 0, error(nil)
	s.sentryPlan.page = func(context.Context) (string, error) { asked++; return sentrysPricing, answers }

	ladder, err := s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 5_000, ladder.PerMonth)
	assert.Equal(t, priorityPlugin, ladder.Shade, "nothing is held back")

	now, answers = now.Add(23*time.Hour), errors.New("sentry.io does not answer")
	_, err = s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 1, asked, "what it said stands for a day")

	now = now.Add(2 * time.Hour)
	ladder, err = s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 2, asked)
	assert.Equal(t, 5_000, ladder.PerMonth, "not read again, and what it last said stands")
}

// 「[Opus 5.6] A page that was never read is no number: nothing is held back for the month, and the usage says why.」
func TestAPlanThatWasNotReadHoldsNothingBack(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 10, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = sentryTook(2962)
	asked := 0
	s.sentryPlan.page = func(context.Context) (string, error) { asked++; return "", errors.New("sentry.io does not answer") }

	ladder, err := s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 0, ladder.PerMonth)
	assert.Equal(t, priorityPlugin, ladder.Shade)

	quota, err := usageSentry{s}.All(context.Background(), usage.SentryErrors, now)
	assert.ErrorContains(t, err, "sentry.io does not answer")
	assert.Equal(t, 2962, quota.Took)
	assert.Equal(t, 1, asked, "it is not asked again at once")

	assert.False(t, runsOutBeforeWhole(2962, 0, 50, now))
	assert.Empty(t, runsOutSaid(2962, 0, 50, now))
	head, side := usageSaid(2962, 0, 1269, now)
	assert.Equal(t, []string{"Sentry Usage", "2962"}, head)
	assert.Equal(t, []string{"1269 per day", "until 11 Jan"}, side)

	now = now.Add(sentryPlanAgain)
	s.sentryPlan.page = func(context.Context) (string, error) { return sentrysPricing, nil }
	ladder, err = s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 5_000, ladder.PerMonth)
}

// 「[Opus 5.6] sentryTook is a Sentry that took this many errors since the 11th, of every project.」
func sentryTook(count int) sentryTool {
	return func(context.Context, string, map[string]any) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"droppedEvents": []any{}, "acceptedEvents": []any{
			map[string]any{"start": time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), "count": count}}})
	}
}
