package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// "right, so it should be visibly red."
// 「[Opus 5.5] The Live Activity of a refusal wears it whole, as the island reads a failure: red, a panic,」
// 「[Opus 5.5] what Sentry said, and nothing to press.」
func TestSentryRefusingIsWornWholeOnTheIsland(t *testing.T) {
	since := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	refused := logger.SentryRefusal{
		Since: since, Last: since.Add(time.Hour), Times: 3,
		Said: "usage_exceeded for the organization",
	}
	at := since.Add(2 * time.Hour)
	shown, failure := sentryShown(someErrors, refusedStanding(refused), at)
	assert.Empty(t, shown.Presses)
	assert.Equal(t, float64(refused.Until().Truncate(time.Hour).Unix()), shown.Due)

	again := refused
	again.Times++
	moved, _ := sentryShown(someErrors, refusedStanding(again), at.Add(time.Minute))
	assert.Equal(t, shownAs(shown), shownAs(moved), "one more refused answer within a turn pushes nothing")

	raw, err := json.Marshal(islandShown{Waits: sentryWaits, Shown: shown, Failure: failure})
	require.NoError(t, err)
	var state struct {
		A2UI    []json.RawMessage `json:"a2ui"`
		Failure struct {
			Severity string `json:"severity"`
			Title    string `json:"title"`
			Why      string `json:"why"`
			Context  struct {
				Surface string `json:"surface"`
			} `json:"context"`
		} `json:"failure"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.NotEmpty(t, state.A2UI)
	assert.Equal(t, "panic", state.Failure.Severity)
	assert.Equal(t, "Sentry refuses this node's errors", state.Failure.Title)
	assert.Contains(t, state.Failure.Why, "usage_exceeded for the organization")
	assert.Equal(t, "sentry", state.Failure.Context.Surface)

	without, err := json.Marshal(islandShown{Waits: sentryWaits, Shown: shown})
	require.NoError(t, err)
	assert.NotContains(t, string(without), `"failure"`, "nothing worn, no failure in the state")
}

// "Apple is saying max 8 hours per activity, we dont care, we keep it going by cancelling beofre it ends and starting again."
func TestSentryRefusingIsRenewedBeforeApplesEightHours(t *testing.T) {
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	one := sentryStarted{since: at, at: at}
	assert.False(t, one.renews(at.Add(sentryRenews-time.Second)))
	assert.True(t, one.renews(at.Add(sentryRenews)))
	assert.Less(t, sentryRenews, 8*time.Hour)
}

// 「[Opus 5.5] Started once; canceled and started again at seven hours.」
func TestSentryRefusingIsCanceledAndStartedAgain(t *testing.T) {
	srv, _ := namedOverA2A(t)
	apple := &told{}
	srv.shows = apple
	code, said := handsOver(t, srv, inROOTsSession(), naming(aPhone))
	require.Equal(t, http.StatusOK, code, said)
	sentryStartedOn.Clear()
	t.Cleanup(sentryStartedOn.Clear)

	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	refused := logger.SentryRefusal{Since: at, Last: at, Times: 1, Said: "usage_exceeded for the organization"}
	ctx := context.Background()

	require.NoError(t, srv.showSentryRefused(ctx, map[string]started{}, refusedStanding(refused), at, alertsSaid{}))
	require.Len(t, apple.sent, 1)
	assert.Equal(t, apns.ActivityStarts, apple.sent[0].Event)

	live := map[string]started{anActivity: {Waits: sentryWaits, Phone: aPhone}}
	require.NoError(t, srv.showSentryRefused(ctx, live, refusedStanding(refused), at.Add(time.Hour), alertsSaid{}))
	assert.Len(t, apple.sent, 1, "it stands: nothing more is started")

	require.NoError(t, srv.showSentryRefused(ctx, live, refusedStanding(refused), at.Add(sentryRenews), alertsSaid{}))
	require.Len(t, apple.sent, 3)
	assert.Equal(t, apns.ActivityEnds, apple.sent[1].Event)
	assert.Equal(t, anActivity, apple.sent[1].Token)
	assert.Equal(t, apns.ActivityStarts, apple.sent[2].Event)

	require.NoError(t, srv.showSentryRefused(ctx, map[string]started{}, refusedStanding(refused), at.Add(sentryRenews+time.Minute), alertsSaid{}))
	assert.Len(t, apple.sent, 3, "its next seven hours count from the restart")
}

// "it means the island gains about 5 different shades of seriousness of the situation."
// "its like, We arent sending plugin errors anymore, and worse is we arent sending anything anymore, and there are gradations between."
// 「[Opus 5.5] The first shade stands nothing; each one above it stands more seriously than the one below.」
func TestEachShadeStandsMoreSeriouslyThanTheOneBelow(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	_, stands := shadeStanding(sentryLadder{Shade: priorityPlugin, PerMonth: 2000}, nil, nil, at, at)
	assert.False(t, stands, "on pace, nothing stands")

	order := []errors.Severity{errors.Info, errors.Warn, errors.Err, errors.Panic}
	for i, shade := range []int{priorityAgents, priorityPeers, priorityNode, shadeNothing} {
		standing, stands := shadeStanding(sentryLadder{Shade: shade, Sent: 1200, PerMonth: 2000, Projected: [4]int{3100}}, nil, nil, at, at)
		require.True(t, stands, "shade %d", shade)
		assert.Equal(t, order[i], standing.failure.Severity, "shade %d", shade)
		assert.Equal(t, "sentry", standing.failure.Context.Surface)
		assert.Contains(t, standing.says, "1200 of 2000")
		assert.Contains(t, standing.says, "3100")
		assert.True(t, standing.since.Equal(at))
	}
}

// "but i also dont even see the QNTX live activity anymore"
// 「[Opus 5.5] A node that restarts counts the seven hours from when the one standing was started, as its records」
// 「[Opus 5.5] say: one started seven hours ago is canceled and started again at once, before Apple ends it.」
func TestARestartDoesNotCarryItPastApplesEightHours(t *testing.T) {
	srv, _ := namedOverA2A(t)
	apple := &told{}
	srv.shows = apple
	code, said := handsOver(t, srv, inROOTsSession(), naming(aPhone))
	require.Equal(t, http.StatusOK, code, said)
	sentryStartedOn.Clear()
	t.Cleanup(sentryStartedOn.Clear)

	at := time.Date(2026, 12, 6, 18, 44, 0, 0, time.UTC)
	refused := logger.SentryRefusal{Since: at.Add(-9 * time.Hour), Last: at, Times: 1, Said: "usage_exceeded for the organization"}
	live := map[string]started{anActivity: {Waits: sentryWaits, Phone: aPhone, Since: at.Add(-sentryRenews - time.Minute)}}
	require.NoError(t, srv.showSentryRefused(context.Background(), live, refusedStanding(refused), at, alertsSaid{}))
	require.Len(t, apple.sent, 2, "the one started seven hours ago was not started again")
	assert.Equal(t, apns.ActivityEnds, apple.sent[0].Event)
	assert.Equal(t, apns.ActivityStarts, apple.sent[1].Event)

	fresh := map[string]started{anActivity: {Waits: sentryWaits, Phone: aPhone, Since: at.Add(-time.Hour)}}
	sentryStartedOn.Clear()
	apple.sent = nil
	require.NoError(t, srv.showSentryRefused(context.Background(), fresh, refusedStanding(refused), at, alertsSaid{}))
	assert.Empty(t, apple.sent, "one started an hour ago stands as it is")
}

// 「[Opus 5.5] A refusal the node kept reads back as it was kept; one kept as gone is none.」
func TestARefusalKeptReadsBack(t *testing.T) {
	refused, stands := sentryRefusalKept(map[string]any{
		"since": "2026-12-06T10:12:09Z", "last": "2026-12-06T18:00:00Z", "ends": "2026-12-06T18:01:00Z",
		"said": "usage_exceeded for the organization", "times": float64(4),
	})
	require.True(t, stands)
	assert.Equal(t, time.Date(2026, 12, 6, 10, 12, 9, 0, time.UTC), refused.Since)
	assert.Equal(t, 4, refused.Times)
	assert.Equal(t, "usage_exceeded for the organization", refused.Said)
	_, stands = sentryRefusalKept(map[string]any{"gone": true})
	assert.False(t, stands)
}

// "right, I should be seeing we are still on fire, and i am not seeing it yet"
// 「[Opus 5.5] A node that knows no refusal asks Sentry with the latest error it kept, at error or panic, and」
// 「[Opus 5.5] counts it against the month.」
func TestANodeThatKnowsNoRefusalAsksSentryWithItsLatestError(t *testing.T) {
	now := time.Now()
	s := keptServer(t, func() time.Time { return now })
	warned := errors.From("qntx").Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: "a warn"})
	failed := errors.From("qntx").Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "here"}, Title: "a failure"})
	s.errorsSeen.count(failed, "one.go:1")
	now = now.Add(time.Second)
	s.errorsSeen.count(warned, "two.go:2")
	s.writeErrorsOnce(context.Background())

	var asked []string
	s.askSentry(context.Background(), func(made errors.Error) bool { asked = append(asked, made.Title()); return true })
	assert.Equal(t, []string{"a failure"}, asked, "the latest error at error or panic, not the latest warn")
	ladder, err := s.ladder(context.Background(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, ladder.Sent)
}

// 「[Opus 5.5] An error kept behind more warnings than one page of rows is still the one Sentry is asked with.」
func TestSentryIsAskedWithTheLatestErrorBehindManyWarnings(t *testing.T) {
	now := time.Now()
	s := keptServer(t, func() time.Time { return now })
	failed := errors.From("qntx").Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "here"}, Title: "a failure"})
	s.errorsSeen.count(failed, "one.go:1")
	for i := range 250 {
		now = now.Add(time.Second)
		s.errorsSeen.count(errors.From("qntx").Make(errors.What{Severity: errors.Warn, Context: errors.Context{Surface: "here"}, Title: "warn " + strconv.Itoa(i)}), "two.go:2")
	}
	s.writeErrorsOnce(context.Background())

	var asked []string
	s.askSentry(context.Background(), func(made errors.Error) bool { asked = append(asked, made.Title()); return true })
	assert.Equal(t, []string{"a failure"}, asked)
}

// 「[Opus 5.5] CodeRabbit on #2015: a project's full day that ended, after +10, and fills again the same day stands」
// 「[Opus 5.5] again at once, though its since, the day's start, is the same.」
func TestAFullDayEndedStandsAgainTheSameDay(t *testing.T) {
	srv, _ := namedOverA2A(t)
	apple := &told{}
	srv.shows = apple
	code, said := handsOver(t, srv, inROOTsSession(), naming(aPhone))
	require.Equal(t, http.StatusOK, code, said)
	sentryStartedOn.Clear()
	t.Cleanup(sentryStartedOn.Clear)
	ctx := context.Background()

	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	full, _ := fullStanding([]dayFull{{Project: "qntx-app", Took: 100, PerDay: 100, CountedBy: "sentry"}}, inProjects(nil), at)
	require.NoError(t, srv.showSentryRefused(ctx, map[string]started{}, full, at, alertsSaid{}))
	require.Len(t, apple.sent, 1)
	assert.Equal(t, apns.ActivityStarts, apple.sent[0].Event)

	// 「[Opus 5.5] +10, and nothing of Sentry stands: the one on the phone ends.」
	live := map[string]started{anActivity: {Waits: sentryWaits, Phone: aPhone}}
	later := at.Add(24 * time.Hour * 365)
	require.NoError(t, srv.moveWhatStands(ctx, live, nil, false, nil, later, alertsSaid{}))
	require.Len(t, apple.sent, 2)
	assert.Equal(t, apns.ActivityEnds, apple.sent[1].Event)

	require.NoError(t, srv.showSentryRefused(ctx, map[string]started{}, full, at.Add(time.Hour), alertsSaid{}))
	require.Len(t, apple.sent, 3, "the same day full again is started again")
	assert.Equal(t, apns.ActivityStarts, apple.sent[2].Event)
}

// 「[Opus 5.5] CodeRabbit on #2024: the push itself, not only the fingerprint. What stands of one full project,」
// 「[Opus 5.5] shown already, is not pushed again; a second project full the same UTC day is, with both rows.」
func TestASecondFullProjectIsPushedToTheIsland(t *testing.T) {
	srv, _ := namedOverA2A(t)
	apple := &told{}
	srv.shows = apple
	code, said := handsOver(t, srv, inROOTsSession(), naming(aPhone))
	require.Equal(t, http.StatusOK, code, said)
	sentryStartedOn.Clear()
	t.Cleanup(sentryStartedOn.Clear)
	ctx := context.Background()

	at := time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC)
	one, _ := fullStanding([]dayFull{{Project: "qntx-app", Took: 173, PerDay: 100, CountedBy: "sentry"}}, inProjects(nil), at)
	two, _ := fullStanding([]dayFull{
		{Project: "qntx-app", Took: 173, PerDay: 100, CountedBy: "sentry"},
		{Project: "qntx-go", Took: 101, PerDay: 100, CountedBy: "sentry"},
	}, inProjects(nil), at)
	now := one
	srv.sentryStands = func(context.Context, time.Time) (sentryStanding, bool) { return now, true }

	shownOne, _ := sentryShown(srv.latestErrors, one, at)
	live := map[string]started{anActivity: {Waits: sentryWaits, Shows: shownAs(shownOne), Phone: aPhone}}
	require.NoError(t, srv.moveWhatStands(ctx, live, nil, false, nil, at.Add(time.Minute), alertsSaid{}))
	assert.Empty(t, apple.sent, "one project full, shown already: nothing is pushed")

	now = two
	require.NoError(t, srv.moveWhatStands(ctx, live, nil, false, nil, at.Add(2*time.Minute), alertsSaid{}))
	require.Len(t, apple.sent, 1, "a second project full is pushed")
	assert.Equal(t, apns.ActivityMoves, apple.sent[0].Event)
	assert.Equal(t, anActivity, apple.sent[0].Token)
	raw, err := json.Marshal(apple.sent[0].State)
	require.NoError(t, err)
	var state struct {
		Rows []string `json:"rows"`
		Link string   `json:"link"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.Equal(t, []string{"qntx-app took 173 of 100 (counted by sentry)", "qntx-go took 101 of 100 (counted by sentry)"}, state.Rows)
	assert.Equal(t, sentryDayLink, state.Link)
}

// 「[Opus 5.5] inProjects is each source's Sentry project as projects says it; a source it does not name has none.」
func inProjects(projects map[string]string) func(source string) string {
	return func(source string) string { return projects[source] }
}

// 「[Opus 5.5] errorOf is an error the island reads, of source at severity.」
func errorOf(key, source, severity, title string) insight {
	return insight{key: key, says: title, source: source, severity: severity,
		whole: json.RawMessage(`{"source":"` + source + `","severity":"` + severity + `","title":"` + title + `"}`)}
}

// "But why am I not being shown which project went over budget?"
// 「[Opus 5.5] The shade says each source it held back today, the most different errors first: what was sent,」
// 「[Opus 5.5] another day's, and a source it sends are not on it. A tap opens the Sentry day element.」
func TestTheShadeNamesEachSourceItHoldsBack(t *testing.T) {
	now := time.Date(2026, 12, 13, 8, 30, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	ctx := context.Background()
	offer := func(key, source, day string, priority, sent int) {
		_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO errors_to_sentry (key, day, at, priority, sent, source) VALUES (?, ?, ?, ?, ?, ?)`,
			key, day, now.Format(keptTime), priority, sent, source)
		require.NoError(t, err)
	}
	for i := range 3 {
		offer("web-"+strconv.Itoa(i), "qntx-web", "2026-12-13", priorityPeers, 0)
	}
	offer("laye-0", "laye", "2026-12-13", priorityPeers, 0)
	offer("web-sent", "qntx-web", "2026-12-13", priorityPeers, 1)
	offer("web-yesterday", "qntx-web", "2026-12-12", priorityPeers, 0)
	offer("node-0", "qntx", "2026-12-13", priorityNode, 0)

	held, err := s.heldBack(ctx, now, priorityNode)
	require.NoError(t, err)
	assert.Equal(t, []heldSource{{Source: "qntx-web", Errors: 3}, {Source: "laye", Errors: 1}}, held)

	standing, stands := shadeStanding(sentryLadder{Shade: priorityNode, Sent: 253, PerMonth: 2000, Projected: [4]int{6202, 6202, 6202, 1110}},
		held, func(source string) bool { return source != "qntx" }, now, now)
	require.True(t, stands)
	assert.Equal(t, "Sentry is sent only this node's own errors", standing.failure.Title)
	assert.Equal(t, []string{"qntx-web: 3 different errors held back today", "laye: 1 different errors held back today"}, standing.rows)
	assert.Equal(t, sentryDayLink, standing.link)
}

// "And are those errors on the rows errors that belong to the quota breaking project?"
// 「[Opus 5.5] Under the shade, only errors it holds back that count against the month: not the node's own, which」
// 「[Opus 5.5] it still sends, and not a warning, which is never offered.」
func TestOnlyTheShadesOwnErrorsAreUnderIt(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 13, 8, 30, 0, 0, time.UTC)
	latest := func() []insight {
		return []insight{
			errorOf("k", "qntx", "error", "K did not answer"),
			errorOf("w", "qntx-web", "error", "Result element missing content"),
			errorOf("v", "qntx-web", "warn", "no vault backs memory"),
		}
	}
	standing, _ := shadeStanding(sentryLadder{Shade: priorityNode, Sent: 253, PerMonth: 2000, Projected: [4]int{6202}},
		[]heldSource{{Source: "qntx-web", Errors: 1}}, func(source string) bool { return source != "qntx" }, at, at)
	shown, _ := sentryShown(latest, standing, at)
	assert.Equal(t, []string{"qntx-web: 1 different errors held back today"}, shown.rows)
	assert.Equal(t, sentryDayLink, shown.link)
	require.Len(t, shown.shows, 1)
	assert.Contains(t, string(shown.shows[0]), "Result element missing content")
	assert.Equal(t, "Result element missing content", shown.Says)
}

// 「[Opus 5.5] A turn held from before the shade, the node's own error in it, is not drawn under the shade.」
func TestATurnHeldFromBeforeTheShadeKeepsNoOtherError(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 13, 8, 30, 0, 0, time.UTC)
	node := func() []insight { return []insight{errorOf("k", "qntx", "error", "K did not answer")} }
	refused := logger.SentryRefusal{Since: at, Last: at, Times: 1, Said: "usage_exceeded"}
	before, _ := sentryShown(node, refusedStanding(refused), at)
	require.Equal(t, "K did not answer", before.Says, "refused, every error is the refusal's")

	standing, _ := shadeStanding(sentryLadder{Shade: priorityNode, Sent: 253, PerMonth: 2000, Projected: [4]int{6202}},
		nil, func(source string) bool { return source != "qntx" }, at, at)
	shown, _ := sentryShown(node, standing, at.Add(time.Second))
	assert.Empty(t, shown.shows)
	assert.Empty(t, shown.Says)
	assert.Equal(t, sentryDayLink, shown.link, "no source held back yet, and the tap still opens the element")
}

// "And are those errors on the rows errors that belong to the quota breaking project?"
// 「[Opus 5.5] Under a full day, the full project's errors, and no other project's.」
func TestOnlyAFullProjectsErrorsAreUnderItsDay(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	latest := func() []insight {
		return []insight{
			errorOf("i", "island", "error", "the island could not reach the node"),
			errorOf("k", "qntx", "error", "K did not answer"),
		}
	}
	standing, stands := fullStanding([]dayFull{{Project: "qntx-island", Took: 100, PerDay: 100, CountedBy: "node"}},
		inProjects(map[string]string{"island": "qntx-island", "qntx": "qntx-go"}), at)
	require.True(t, stands)
	shown, _ := sentryShown(latest, standing, at)
	assert.Equal(t, []string{"qntx-island took 100 of 100 (counted by node)"}, shown.rows)
	require.Len(t, shown.shows, 1)
	assert.Contains(t, string(shown.shows[0]), "the island could not reach the node")
}
