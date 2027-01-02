package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/server/usage"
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
	// 「[Claude] The failure is read as an Error, in whichever shape it is said: in error.proto's the」
	// 「[Claude] surface is its own member and the why is its chain.」
	var state struct {
		A2UI    []json.RawMessage `json:"a2ui"`
		Failure errors.Error      `json:"failure"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.NotEmpty(t, state.A2UI)
	assert.Equal(t, errors.Panic, state.Failure.Severity())
	assert.Equal(t, "Sentry refuses this node's errors", state.Failure.Title())
	assert.Contains(t, state.Failure.Why(), "usage_exceeded for the organization")
	assert.Equal(t, "sentry", state.Failure.Context().Surface)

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
	_, stands := shadeStanding(sentryLadder{Shade: priorityPlugin, PerMonth: 2000}, 1064, 0, nil, nil, nil, at, at)
	assert.False(t, stands, "on pace, nothing stands")

	order := []errors.Severity{errors.Info, errors.Warn, errors.Err, errors.Panic}
	for i, shade := range []int{priorityAgents, priorityPeers, priorityNode, shadeNothing} {
		standing, stands := shadeStanding(sentryLadder{Shade: shade, Sent: 1200, PerMonth: 2000, Projected: [4]int{3100}}, 1064, 0, nil, nil, nil, at, at)
		require.True(t, stands, "shade %d", shade)
		assert.Equal(t, order[i], standing.failure.Severity, "shade %d", shade)
		assert.Equal(t, "sentry", standing.failure.Context.Surface)
		assert.NotContains(t, standing.says, "2000", "no tally of the month")
		assert.Empty(t, standing.failure.Why, "no sentence under the title")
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
	s.askSentry(context.Background(), func(made errors.Error, _ errors.Sender) bool { asked = append(asked, made.Title()); return true })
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
	s.askSentry(context.Background(), func(made errors.Error, _ errors.Sender) bool { asked = append(asked, made.Title()); return true })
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
	full, _ := fullStanding([]dayFull{{Project: "page", Took: 100, PerDay: 100, CountedBy: "sentry"}}, inProjects(nil), at)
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
	one, _ := fullStanding([]dayFull{{Project: "page", Took: 173, PerDay: 100, CountedBy: "sentry"}}, inProjects(nil), at)
	two, _ := fullStanding([]dayFull{
		{Project: "page", Took: 173, PerDay: 100, CountedBy: "sentry"},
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
	assert.Equal(t, []string{"page took 173 of 100 (counted by sentry)", "qntx-go took 101 of 100 (counted by sentry)"}, state.Rows)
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

// 「[Fable 5.2] hoursBy is a Sentry MCP server that says each project took what took holds in each hour, the last the hour」
// 「[Fable 5.2] asked up to, as find_dropped_events says it by the hour.」
func hoursBy(took map[string][sentryHoursDrawn]int) sentryTool {
	return func(_ context.Context, tool string, arguments map[string]any) (json.RawMessage, error) {
		if tool != "find_dropped_events" || arguments["interval"] != "1h" {
			return nil, errors.Newf("asked %s by %v", tool, arguments["interval"])
		}
		start, err := time.Parse(time.RFC3339, arguments["start"].(string))
		if err != nil {
			return nil, err
		}
		accepted := []any{}
		// 「[Opus 5.5] No project named is the whole organization: every project's hours.」
		project, named := arguments["projectSlug"].(string)
		for slug, hours := range took {
			if named && slug != project {
				continue
			}
			for hour, count := range hours {
				if count > 0 {
					accepted = append(accepted, map[string]any{"outcome": "accepted", "start": start.Add(time.Duration(hour) * time.Hour).UnixMilli(), "count": count})
				}
			}
		}
		return json.Marshal(map[string]any{"droppedEvents": []any{}, "acceptedEvents": accepted})
	}
}

// "Why not say rate and when we would hit it"
// "And if we know rate, we can still say something about which project is the likely offender"
// "What happened to measuring by the hour and sparkline?"
// "Tallies are a cancer"
// 「[Fable 5.2] The shade's rows are the projects Sentry is taking errors of, as Sentry says it by the hour: the」
// 「[Fable 5.2] fastest now first, each its 24 hours on one scale and its rate over the last six. Sentry's counts of」
// 「[Fable 5.2] 13 December 2026, 13:57 UTC. A project Sentry took nothing of in six hours has no row, and no row」
// 「[Fable 5.2] says a total.」
func TestTheShadesRowsAreWhatSentryTookByTheHour(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = hoursBy(map[string][sentryHoursDrawn]int{
		"qntx-go":     {4, 42, 23, 8, 3, 1, 0, 1, 0, 0, 4, 1, 0, 1, 3, 3, 1, 9, 6, 1, 5, 20, 14, 1},
		"qntx-app":    {14, 54, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 8, 0, 0},
		"qntx-island": {0, 3},
	})
	sending, err := s.projectsSending(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, sending, 2, "qntx-island sent nothing in six hours")
	assert.Equal(t, "qntx-go", sending[0].Project)
	assert.InDelta(t, 47/5.95, sending[0].PerHour, 0.001)
	assert.InDelta(t, 8/5.95, sending[1].PerHour, 0.001)

	standing, stands := shadeStanding(sentryLadder{Shade: priorityNode, Sent: 254, PerMonth: 2000}, 1064, 0, sending, nil,
		inProjects(map[string]string{"qntx": "qntx-go"}), now, now)
	require.True(t, stands)
	assert.Equal(t, []string{
		"Sentry runs out 17 Dec, in 4 days",
		"qntx-go ▁▇▄▂▁▁·▁··▁▁·▁▁▁▁▂▁▁▁▃▃▁ 7.9/h",
		"page ▃█···················▂·· 1.3/h",
	}, standing.rows)
	assert.Equal(t, shadeTitle, standing.failure.Title)
	assert.Empty(t, standing.failure.Why)
	assert.Equal(t, sentryDayLink, standing.link)
	for _, row := range standing.rows {
		assert.NotContains(t, row, "2000")
		assert.NotContains(t, row, "254")
	}
}

// 「[Fable 5.2] Sentry not read is said as that, at the minute it was not: never as a project taking nothing.」
// 「[Fable 5.2] Whose the errors are is then not known, so every error that counts against the month is under it.」
func TestSentryNotReadIsSaidAndNotDrawnAsNothing(t *testing.T) {
	forget()
	t.Cleanup(forget)
	now := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = func(context.Context, string, map[string]any) (json.RawMessage, error) {
		return nil, errors.New("503 Service Unavailable")
	}
	sending, err := s.projectsSending(context.Background(), now)
	require.Error(t, err)
	standing, stands := shadeStanding(sentryLadder{Shade: priorityNode, PerMonth: 2000}, 1064, 0, sending, err, inProjects(nil), now, now)
	require.True(t, stands)
	assert.Equal(t, []string{"Sentry was not read at 13:57 UTC"}, standing.rows)
	shown, _ := sentryShown(func() []insight { return []insight{errorOf("k", "qntx", "error", "K did not answer")} }, standing, now)
	assert.Equal(t, "K did not answer", shown.Says)

	none, _ := shadeStanding(sentryLadder{Shade: priorityNode, PerMonth: 2000}, 1064, 0, nil, nil, inProjects(nil), now, now)
	assert.Equal(t, []string{"Sentry took no error in 6 hours"}, none.rows, "read, and nothing taken, is said as that")
}

// "And are those errors on the rows errors that belong to the quota breaking project?"
// "Why keep bitching about bonetje" / "Myself have never seen it in the surface that is supposed to display it"
// 「[Fable 5.2] Under the shade, the errors of the projects on its rows that count against the month: the node's」
// 「[Fable 5.2] own while qntx-go is the one sending, which the rows of what was held back had kept off. Not」
// 「[Fable 5.2] another project's, and not a warning, which is never offered.」
func TestTheErrorsUnderTheShadeAreOfTheProjectsOnItsRows(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	latest := func() []insight {
		return []insight{
			errorOf("k", "qntx", "error", "K did not answer"),
			errorOf("i", "island", "error", "the island could not reach the node"),
			errorOf("v", "qntx", "warn", "no vault backs memory"),
		}
	}
	sending := []projectSending{{Project: "qntx-go", Hours: [sentryHoursDrawn]int{23: 8}, PerHour: 8.2}}
	standing, _ := shadeStanding(sentryLadder{Shade: priorityNode, PerMonth: 2000}, 1064, 0, sending, nil,
		inProjects(map[string]string{"qntx": "qntx-go", "island": "island"}), at, at)
	shown, _ := sentryShown(latest, standing, at)
	assert.Equal(t, append([]string{"Sentry runs out 18 Dec, in 4 days"}, sendingRows(sending)...), shown.rows)
	assert.Equal(t, sentryDayLink, shown.link)
	require.Len(t, shown.shows, 1)
	assert.Contains(t, string(shown.shows[0]), "K did not answer")
	assert.Equal(t, "K did not answer", shown.Says)

	// "THREE AT MOST" "FOUR EXPANDED"
	// 「[Fable 5.2] One row and five of the project's errors: with the row, no more than four are sent. When it runs out and」
	// 「[Fable 5.2] two projects, and one error is.」
	forget()
	five := func() []insight {
		return []insight{
			errorOf("k", "qntx", "error", "K did not answer"), errorOf("r", "qntx", "error", "the room comment was not kept"),
			errorOf("b", "qntx", "error", "bonnetje answered 403"), errorOf("c", "qntx", "error", "collet answered 404"),
			errorOf("l", "qntx", "error", "laye answered 502"),
		}
	}
	shown, _ = sentryShown(five, standing, at)
	assert.NotEmpty(t, shown.shows)
	assert.LessOrEqual(t, len(shown.rows)+len(shown.shows), 4)
	forget()
	both := append(slices.Clone(sending), projectSending{Project: "page", Hours: [sentryHoursDrawn]int{22: 8}, PerHour: 1.3})
	standing, _ = shadeStanding(sentryLadder{Shade: priorityNode, PerMonth: 2000}, 1064, 0, both, nil,
		inProjects(map[string]string{"qntx": "qntx-go", "island": "island"}), at, at)
	shown, _ = sentryShown(five, standing, at)
	assert.Len(t, shown.rows, 3, "when it runs out, and the two projects")
	assert.Len(t, shown.shows, 1)
}

// 「[Opus 5.5] A turn held from before the shade, another project's error in it, is not drawn under the shade.」
func TestATurnHeldFromBeforeTheShadeKeepsNoOtherError(t *testing.T) {
	forget()
	t.Cleanup(forget)
	at := time.Date(2026, 12, 13, 8, 30, 0, 0, time.UTC)
	island := func() []insight {
		return []insight{errorOf("i", "island", "error", "the island could not reach the node")}
	}
	refused := logger.SentryRefusal{Since: at, Last: at, Times: 1, Said: "usage_exceeded"}
	before, _ := sentryShown(island, refusedStanding(refused), at)
	require.Equal(t, "the island could not reach the node", before.Says, "refused, every error is the refusal's")

	standing, _ := shadeStanding(sentryLadder{Shade: priorityNode, PerMonth: 2000}, 1064, 0, []projectSending{{Project: "qntx-go", PerHour: 8.2}}, nil,
		inProjects(map[string]string{"qntx": "qntx-go", "island": "island"}), at, at)
	shown, _ := sentryShown(island, standing, at.Add(time.Second))
	assert.Empty(t, shown.shows)
	assert.Empty(t, shown.Says)
	assert.Equal(t, sentryDayLink, shown.link, "the tap still opens the element")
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
	standing, stands := fullStanding([]dayFull{{Project: "island", Took: 100, PerDay: 100, CountedBy: "node"}},
		inProjects(map[string]string{"island": "island", "qntx": "qntx-go"}), at)
	require.True(t, stands)
	shown, _ := sentryShown(latest, standing, at)
	assert.Equal(t, []string{"island took 100 of 100 (counted by node)"}, shown.rows)
	require.Len(t, shown.shows, 1)
	assert.Contains(t, string(shown.shows[0]), "the island could not reach the node")
}

// "Nowhere do I see how many days we have until we run out"
// "Could be tomorrow, tonight, in two weeks"
// 「[Fable 5.2] When Sentry runs out, from what Sentry took this period and the rate it takes now: 13 December」
// 「[Fable 5.2] 2026 at 13:57 UTC, 1064 taken, 9.2 an hour, is 936 left over 101 hours, the 17th.」
func TestWhenSentryRunsOutIsSaid(t *testing.T) {
	at := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	assert.Equal(t, "Sentry runs out 17 Dec, in 4 days", runsOutSaid(1064, 2000, 9.2, at))
	assert.Equal(t, "Sentry runs out in 9 hours", runsOutSaid(1064, 2000, 100, at))
	assert.Equal(t, "Sentry runs out within the hour", runsOutSaid(1990, 2000, 100, at))
	assert.Equal(t, "Sentry lasts to 11 Jan", runsOutSaid(1064, 2000, 1.3, at))
	assert.Equal(t, "Sentry is out until 11 Jan", runsOutSaid(2000, 2000, 9.2, at))
	assert.Empty(t, runsOutSaid(1064, 2000, 0, at), "nothing taken now, and no day is made up")

	from, to := sentryPeriod(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), from)
	assert.Equal(t, time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC), to)
}

// "Sentry Usage / 1200/2000" and "140 per day / 6 days till quota"
func TestSlotOneSaysSentrysUsageAndWhenItRunsOut(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	head, side := usageSaid(1064, 2000, 221, now)
	if got, want := strings.Join(head, " / "), "Sentry Usage / 1064/2000"; got != want {
		t.Fatalf("head is %q, want %q", got, want)
	}
	if got, want := strings.Join(side, " / "), "221 per day / 4 days till quota"; got != want {
		t.Fatalf("side is %q, want %q", got, want)
	}
	for _, at := range []struct {
		took   int
		perDay int
		want   string
	}{
		{2000, 221, "out until 11 Jan"},
		{1064, 0, "lasts to 11 Jan"},
		{1064, 12, "lasts to 11 Jan"},
		{1990, 480, "out within 1 hour"},
		{1064, 960, "23 h till quota"},
		{0, 72, "27 days till quota"},
	} {
		head, side := usageSaid(at.took, 2000, at.perDay, now)
		if side[1] != at.want {
			t.Errorf("took %d at %d a day: side says %q, want %q", at.took, at.perDay, side[1], at.want)
		}
		for _, line := range head {
			if len(line) > 12 {
				t.Errorf("head line %q is over 12 characters: it is cut left of the camera", line)
			}
		}
		for _, line := range side {
			if len(line) > 18 {
				t.Errorf("side line %q is over 18 characters: it is cut right of the camera", line)
			}
		}
	}
}

// "Yesterday Sentry itself said 1064 of 2000 with about 4 days left." / "It means things are in fact / Not fine"
// 「[Fable 5.2] 14 December 2026: the node held nothing back, so its shade was the first, and the island was told」
// 「[Fable 5.2] every error goes to Sentry again while Sentry's own count ran out on the 17th. At the first shade」
// 「[Fable 5.2] the island stands as a warning wherever Sentry's count ends before the quota is whole again, as a」
// 「[Fable 5.2] panic once it is out, and not at all where it lasts or where Sentry was not read.」
func TestTheIslandStandsWhileSentrysOwnCountRunsOut(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	first := sentryLadder{Shade: priorityPlugin, Sent: 254, PerMonth: 2000}
	sending := []projectSending{{Project: "qntx-go", PerHour: 7.9}, {Project: "page", PerHour: 1.3}}

	standing, stands := shadeStanding(first, 1064, 0, sending, nil, nil, now, now)
	require.True(t, stands, "1064 of 2000 at 9.2 an hour is out on 17 December, before 11 January")
	assert.Equal(t, errors.Warn, standing.failure.Severity)
	assert.Equal(t, "Sentry runs out 17 Dec, in 4 days", standing.rows[0])
	assert.Equal(t, []string{"Sentry Usage", "1064/2000"}, standing.head)

	standing, stands = shadeStanding(first, 2000, 0, sending, nil, nil, now, now)
	require.True(t, stands)
	assert.Equal(t, errors.Panic, standing.failure.Severity)

	_, stands = shadeStanding(first, 100, 0, []projectSending{{Project: "qntx-go", PerHour: 0.5}}, nil, nil, now, now)
	assert.False(t, stands, "100 of 2000 at half an error an hour lasts to 11 January")
	_, stands = shadeStanding(first, 0, 0, nil, errors.New("Sentry was not asked"), nil, now, now)
	assert.False(t, stands, "what Sentry took is not known")
}

// 「[Fable 5.2] The ladder's month is Sentry's own count of its quota period, of every project, projected to the」
// 「[Fable 5.2] 11th; where Sentry cannot be asked it is the node's count of the calendar month, and it says which.」
func TestTheLadderCountsWhatSentrySaysItTook(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = func(_ context.Context, _ string, arguments map[string]any) (json.RawMessage, error) {
		accepted := []any{}
		if arguments["projectSlug"] == nil {
			accepted = append(accepted, map[string]any{"start": time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).UnixMilli(), "count": 1064})
		}
		return json.Marshal(map[string]any{"droppedEvents": []any{}, "acceptedEvents": accepted})
	}
	ladder, err := s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 1064, ladder.Sent)
	assert.Equal(t, "sentry", ladder.CountedBy)

	asked := keptServer(t, func() time.Time { return now })
	asked.sentryCall = func(context.Context, string, map[string]any) (json.RawMessage, error) {
		return nil, errors.New("Sentry does not answer")
	}
	ladder, err = asked.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 0, ladder.Sent)
	assert.Equal(t, "node", ladder.CountedBy)
}

// 「[Fable 5.2] What Sentry said is minutes old and asked only of projects with a cap: what the node sent since it」
// 「[Fable 5.2] was asked is added, and the count is never less than what the node itself sent this period.」
func TestTheLadderAddsWhatTheNodeSentSinceSentryWasAsked(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 57, 0, 0, time.UTC)
	clock := now
	s := keptServer(t, func() time.Time { return clock })
	took := 1999
	s.sentryCall = func(_ context.Context, _ string, arguments map[string]any) (json.RawMessage, error) {
		accepted := []any{}
		if arguments["projectSlug"] == nil {
			accepted = append(accepted, map[string]any{"start": time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).UnixMilli(), "count": took})
		}
		return json.Marshal(map[string]any{"droppedEvents": []any{}, "acceptedEvents": accepted})
	}
	sent := func(key string, at time.Time) {
		_, err := s.nodeDB.Exec(`INSERT INTO errors_to_sentry (key, day, at, priority, sent) VALUES (?, ?, ?, 0, 1)`,
			key, at.Format(time.DateOnly), at.Format(keptTime))
		require.NoError(t, err)
	}
	// 「[Fable 5.2] Sent before the period began: in nobody's count of this period.」
	sent("before", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	ladder, err := s.ladder(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 1999, ladder.Sent)

	clock = now.Add(time.Minute)
	sent("since", clock)
	ladder, err = s.ladder(context.Background(), clock)
	require.NoError(t, err)
	assert.Equal(t, 2000, ladder.Sent, "Sentry's answer is a minute old; the node sent one since")

	// 「[Fable 5.2] Sentry asked of the capped projects says less than the node itself sent: the node's count stands.」
	took = 0
	clock = now.Add(time.Hour)
	for i := range 3 {
		sent("uncapped-"+string(rune('a'+i)), clock.Add(-time.Duration(i+1)*time.Minute*10))
	}
	ladder, err = s.ladder(context.Background(), clock)
	require.NoError(t, err)
	assert.Equal(t, 4, ladder.Sent)
	assert.Equal(t, "sentry", ladder.CountedBy)
}

// 「[Fable 5.2] The quota is the organization's: Sentry is asked of every project at once, naming none.」
func TestThePeriodCountsEveryProjectOfTheOrganization(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 5, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	asked := 0
	s.sentryCall = func(_ context.Context, _ string, arguments map[string]any) (json.RawMessage, error) {
		asked++
		_, named := arguments["projectSlug"]
		assert.False(t, named, "no project is named")
		day := func(d, count int) map[string]any {
			return map[string]any{"start": time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC).UnixMilli(), "count": count}
		}
		return json.Marshal(map[string]any{"droppedEvents": []any{}, "acceptedEvents": []any{day(11, 691), day(12, 296), day(13, 156), day(14, 68)}})
	}
	took, err := s.sentryTookThisPeriod(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 1211, took)
	assert.Equal(t, 1, asked)
}

// 「[Opus 5.6] Spans are a quota of their own beside the errors: neither is read for the other. Sentry refusing them as it does」
// 「[Opus 5.6] once they are used up is said while it does, and not what it refused before the 11th.」
func TestTheSpansAreCountedBesideTheErrors(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 10, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	refusedAt, reason, asked := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC), "span_usage_exceeded", []string{}
	takenAt := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	s.sentryCall = func(_ context.Context, _ string, arguments map[string]any) (json.RawMessage, error) {
		dataset, _ := arguments["dataset"].(string)
		every, _ := arguments["interval"].(string)
		asked = append(asked, dataset+" "+every)
		_, named := arguments["projectSlug"]
		assert.False(t, named, "no project is named")
		at, count := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), map[string]int{"errors": 1200, "spans": 3_300_000}[dataset]
		if every == "1h" {
			at, count = takenAt, map[string]int{"errors": 40, "spans": 140_000}[dataset]
		}
		return json.Marshal(map[string]any{
			"acceptedEvents": []any{map[string]any{"outcome": "accepted", "start": at.UnixMilli(), "count": count}},
			"droppedEvents":  []any{map[string]any{"outcome": "rate_limited", "reason": reason, "start": refusedAt.UnixMilli(), "count": 9}},
		})
	}
	read := func(of string) usage.SentryQuota {
		quota, err := usageSentry{s}.All(context.Background(), of, now)
		require.NoError(t, err)
		return quota
	}
	assert.Equal(t, usage.SentryQuota{Took: 3_300_000, Of: 5_000_000, PerDay: 140_000}, read(usage.SentrySpans))
	assert.Equal(t, usage.SentryQuota{Took: 1200, Of: 2000, PerDay: 40}, read(usage.SentryErrors))
	read(usage.SentrySpans)
	assert.Equal(t, []string{"spans 1d", "spans 1h", "errors 1d", "errors 1h"}, asked, "what Sentry said stands for a while")

	now = now.Add(time.Hour)
	refusedAt = now.Add(-time.Hour).Truncate(time.Hour)
	assert.True(t, read(usage.SentrySpans).Refused, "it refuses them now")
	now = now.Add(5 * time.Hour)
	assert.True(t, read(usage.SentrySpans).Refused, "nothing was sent since, and it takes no more for that")
	takenAt = refusedAt.Add(time.Hour)
	now = now.Add(time.Hour)
	assert.False(t, read(usage.SentrySpans).Refused, "it took some in an hour since")
	now, reason = now.Add(time.Hour), "key_quota"
	refusedAt = now.Truncate(time.Hour)
	assert.False(t, read(usage.SentrySpans).Refused, "a limit of a key is not the quota")

	now, refusedAt, reason = time.Date(2027, 1, 11, 0, 10, 0, 0, time.UTC), time.Date(2027, 1, 10, 23, 0, 0, 0, time.UTC), "span_usage_exceeded"
	assert.False(t, read(usage.SentrySpans).Refused, "it is whole again")

	_, err := usageSentry{s}.All(context.Background(), "replays", now)
	require.Error(t, err)
}

// "The 132 isn't accounted for in the island"
// 「[Opus 5.5] Per day is what Sentry took of the whole organization in the hours drawn, as it counts them. Sentry's」
// 「[Opus 5.5] hours of 13 to 14 December 2026, 14:20 UTC: qntx-go 5.5 an hour over six hours made 132 a day, while」
// 「[Opus 5.5] the organization took 151, 39 of them of another project in one hour.」
func TestPerDayIsWhatSentryTookOfTheOrganization(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 20, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = hoursBy(map[string][sentryHoursDrawn]int{
		"qntx-go":  {3, 6, 3, 3, 3, 1, 3, 8, 6, 9, 4, 10, 1, 0, 0, 0, 9, 13, 2, 2, 3, 10, 5, 8},
		"qntx-app": {0, 0, 39},
	})
	sending, err := s.projectsSending(context.Background(), now)
	require.NoError(t, err)
	var perDay int
	hours, err := s.sentryHours(context.Background(), everySentryProject, now)
	require.NoError(t, err)
	for _, one := range hours {
		perDay += one
	}
	assert.Equal(t, 151, perDay)
	standing, stands := shadeStanding(sentryLadder{Shade: priorityNode, PerMonth: 2000}, 1219, perDay, sending, nil, nil, now, now)
	require.True(t, stands)
	assert.Equal(t, []string{"151 per day", "5 days till quota"}, standing.side)
}
