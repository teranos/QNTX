package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/apns"
)

// 「[Opus 5.5] tookBy is a Sentry MCP server that says each project took what took holds, as find_dropped_events」
// 「[Opus 5.5] says it, and counts what it was asked.」
func tookBy(took map[string]int, asked *[]map[string]any) sentryTool {
	return func(_ context.Context, tool string, arguments map[string]any) (json.RawMessage, error) {
		if tool != "find_dropped_events" {
			return nil, errors.Newf("asked %s", tool)
		}
		*asked = append(*asked, arguments)
		project, _ := arguments["projectSlug"].(string)
		return json.Marshal(map[string]any{"droppedEvents": []any{}, "acceptedEvents": []any{
			map[string]any{"outcome": "accepted", "count": took[project]},
		}})
	}
}

// 「[Opus 5.5] dayServer is a node whose island errors go to qntx-island, with a Sentry MCP server that says took.」
func dayServer(t *testing.T, now *time.Time, took map[string]int) (*QNTXServer, *[]map[string]any) {
	s := keptServer(t, func() time.Time { return *now })
	s.sentryConfig.Projects = map[string]string{"island": "https://o0.ingest.sentry.io/2"}
	asked := &[]map[string]any{}
	s.sentryCall = tookBy(took, asked)
	return s, asked
}

func failedOf(source string, n int) *errorSeen {
	return &errorSeen{made: errors.From(source).Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "here"}, Title: "failed " + strconv.Itoa(n)}), count: 1}
}

// "Sentry already shows qntx-app at 123 accepted events, past the 100 cap"
// "That means I want to see it as a live activity"
// 「[Opus 5.5] A project Sentry counts past its cap is full though the node sent it nothing: its day stands red on」
// 「[Opus 5.5] the island, says what Sentry took, and has its +10, and Apple takes its start and its moves.」
func TestAProjectSentryCountsPastItsCapStandsOnTheIsland(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	s, asked := dayServer(t, &now, map[string]int{"qntx-app": 123, "qntx-go": 37, "qntx-island": 5})
	ctx := context.Background()

	full, err := s.daysFull(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, []dayFull{{Project: "qntx-app", Took: 123, PerDay: 100, CountedBy: "sentry"}}, full)
	require.NotEmpty(t, *asked)
	assert.Equal(t, "2026-12-12T00:00:00Z", (*asked)[0]["start"], "since the UTC day began")
	assert.Equal(t, "errors", (*asked)[0]["dataset"])

	standing, stands := fullStanding(full, s.projectOf, now)
	require.True(t, stands)
	assert.Equal(t, errors.Panic, standing.failure.Severity)
	assert.Equal(t, "Sentry took 123 of qntx-app's 100 errors today", standing.failure.Title)
	assert.Contains(t, standing.says, "qntx-app took 123 of 100 (counted by sentry)")
	assert.True(t, standing.since.Equal(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)))
	assert.True(t, standing.until.Equal(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)), "until the next UTC midnight")

	// "I said the +10 ui should be in QNTX WEB"
	// "One row per violating project and a link to the App and an element for it in Web"
	shown, failure := sentryShown(someErrors, standing, now)
	assert.Empty(t, shown.Presses, "+10 is pressed in QNTX-Web, not on the island")
	assert.Equal(t, []string{"qntx-app took 123 of 100 (counted by sentry)"}, shown.rows)
	assert.Equal(t, sentryDayLink, shown.link)
	assert.Empty(t, shown.shows, "an error of no full project's is not drawn under the full day")
	starts := sentryStarts("token", shown, failure, standing)
	assert.True(t, apns.Fits(starts), "Apple takes its start")
	assert.True(t, apns.Fits(sentryMoves("token", shown, failure, standing)), "and its moves")
	assert.Equal(t, "Sentry took 123 of qntx-app's 100 errors today", starts.Title)

	// 「[Opus 5.5] The phone is said the row and where a tap opens, and no option.」
	state, err := json.Marshal(starts.State)
	require.NoError(t, err)
	assert.Contains(t, string(state), `"rows":["qntx-app took 123 of 100 (counted by sentry)"]`)
	assert.Contains(t, string(state), `"link":"sentry-day"`)
	assert.Contains(t, string(state), `"options":[]`)
	assert.NotContains(t, string(state), `/api/sentry/raise`)
}

// "One row per violating project"
// 「[Opus 5.5] Two projects full are two rows, each its own, not one line joined.」
func TestEachFullProjectIsARowOfItsOwn(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	standing, stands := fullStanding([]dayFull{
		{Project: "qntx-app", Took: 173, PerDay: 100, CountedBy: "sentry"},
		{Project: "qntx-go", Took: 140, PerDay: 110, CountedBy: "node"},
	}, inProjects(nil), now)
	require.True(t, stands)
	assert.Equal(t, "Sentry's day is full for qntx-app, qntx-go", standing.failure.Title)
	shown, _ := sentryShown(someErrors, standing, now)
	assert.Equal(t, []string{"qntx-app took 173 of 100 (counted by sentry)", "qntx-go took 140 of 110 (counted by node)"}, shown.rows)
}

// "an element for it in Web"
// 「[Opus 5.5] The element reads each capped project's day: what it took, of what, by whose count, and whether full.」
func TestTheSentryDayIsReadForTheElement(t *testing.T) {
	now := time.Now()
	s, _ := dayServer(t, &now, map[string]int{"qntx-app": 123, "qntx-go": 37, "qntx-island": 5})
	w := httptest.NewRecorder()
	s.HandleSentryDay(w, httptest.NewRequest(http.MethodGet, sentryDayPath, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var said struct {
		Day      string `json:"day"`
		RaisedBy int    `json:"raised_by"`
		Projects []struct {
			Project   string `json:"project"`
			Took      int    `json:"took"`
			PerDay    int    `json:"per_day"`
			CountedBy string `json:"counted_by"`
			Full      bool   `json:"full"`
		} `json:"projects"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
	assert.Equal(t, now.UTC().Format(time.DateOnly), said.Day)
	assert.Equal(t, 10, said.RaisedBy)
	require.Len(t, said.Projects, 3)
	assert.Equal(t, "qntx-app", said.Projects[0].Project)
	assert.Equal(t, 123, said.Projects[0].Took)
	assert.Equal(t, 100, said.Projects[0].PerDay)
	assert.Equal(t, "sentry", said.Projects[0].CountedBy)
	assert.True(t, said.Projects[0].Full)
	assert.Equal(t, "qntx-go", said.Projects[1].Project)
	assert.False(t, said.Projects[1].Full)

	post := httptest.NewRecorder()
	s.HandleSentryDay(post, httptest.NewRequest(http.MethodPost, sentryDayPath, nil))
	assert.Equal(t, http.StatusMethodNotAllowed, post.Code)
}

// "Set daily limit of 100 errors for the island per day owned by QNTX"
// "+10 would mean most recent ten let it and sent to sentry"
// "That cap resets the next day"
// 「[Opus 5.5] The island's project takes 100 a day, counting what Sentry took already: what is past it is held」
// 「[Opus 5.5] back, the node's own still go, +10 sends the latest held back and raises the day by ten, and the」
// 「[Opus 5.5] next UTC day the cap is 100 again.」
func TestTheIslandTakesAHundredADayAndPlusTenSendsTheLatestHeld(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	took := map[string]int{"qntx-island": 85}
	s, _ := dayServer(t, &now, took)
	ctx := context.Background()
	sent := map[string]int{}
	send := func(made errors.Error) bool { sent[made.Source()]++; return true }

	taken := map[string]*errorSeen{}
	for n := range 30 {
		now = now.Add(time.Second)
		taken["island-"+strconv.Itoa(n)] = failedOf("island", n)
		require.NoError(t, writeErrors(ctx, s.nodeDB, map[string]*errorSeen{"island-" + strconv.Itoa(n): taken["island-"+strconv.Itoa(n)]}))
		s.offerToSentry(ctx, map[string]*errorSeen{"island-" + strconv.Itoa(n): taken["island-"+strconv.Itoa(n)]}, send)
	}
	s.offerToSentry(ctx, map[string]*errorSeen{"node": failedOf("qntx", 0)}, send)
	assert.Equal(t, map[string]int{"island": 15, "qntx": 1}, sent, "85 Sentry took and 15 more is 100; the node's own still goes")

	var held int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_to_sentry WHERE source = 'island' AND sent = 0`).Scan(&held))
	assert.Equal(t, 15, held, "what is past the cap is offered and held back")

	full, err := s.daysFull(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, []dayFull{{Project: "qntx-island", Took: 100, PerDay: 100, CountedBy: "sentry"}}, full,
		"Sentry's 85 when it was asked, and the 15 the node sent it since")

	var raisedSent []string
	showToSentry = func(made errors.Error) bool { raisedSent = append(raisedSent, made.Title()); return true }
	t.Cleanup(func() { showToSentry = func(made errors.Error) bool { return errors.Shown(made, nil) } })
	raised, err := s.raiseDay(ctx, "qntx-island", now)
	require.NoError(t, err)
	assert.Equal(t, 110, raised.PerDay)
	want := []string{}
	for n := 29; n > 19; n-- {
		want = append(want, "failed "+strconv.Itoa(n))
	}
	assert.Equal(t, want, raisedSent, "the ten latest held back, latest first")
	assert.Len(t, raised.Sent, 10)
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_to_sentry WHERE source = 'island' AND sent = 0`).Scan(&held))
	assert.Equal(t, 5, held)

	full, err = s.daysFull(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, []dayFull{{Project: "qntx-island", Took: 110, PerDay: 110, CountedBy: "sentry"}}, full, "the ten it sent count against the day")

	now = now.Add(24 * time.Hour)
	took["qntx-island"] = 0
	clear(sent)
	s.offerToSentry(ctx, map[string]*errorSeen{"island-next": failedOf("island", 100)}, send)
	assert.Equal(t, map[string]int{"island": 1}, sent, "the next UTC day the cap is whole again")
	assert.Equal(t, 100, s.perDayOf(ctx, "qntx-island", now.Format(time.DateOnly)), "and no raise of yesterday's stands")
}

// 「[Opus 5.5] Sentry not asked, the node's own count stands, and the day says it was the node's.」
func TestSentryNotAskedTheNodesCountStands(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	s.sentryCall = func(context.Context, string, map[string]any) (json.RawMessage, error) {
		return nil, errors.New("the Sentry MCP server did not answer")
	}
	today, err := s.projectDay(context.Background(), "qntx-go", now)
	require.NoError(t, err)
	assert.Equal(t, dayFull{Project: "qntx-go", Took: 0, PerDay: 100, CountedBy: "node"}, today)
}

// 「[Opus 5.5] A project with no cap is not raised.」
func TestAProjectWithNoCapIsNotRaised(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	_, err := s.raiseDay(context.Background(), "nobody", now)
	require.Error(t, err)
}

// 「[Opus 5.5] CodeRabbit on #2015: Sentry asked at start is asked with the latest error kept, a real send: its」
// 「[Opus 5.5] project full today, it is not asked; with room, the send is counted against that project.」
func TestSentryAskedAtStartKeepsToItsProjectsDay(t *testing.T) {
	now := time.Now().UTC()
	took := map[string]int{"qntx-island": 100}
	s, _ := dayServer(t, &now, took)
	ctx := context.Background()
	s.errorsSeen.count(failedOf("island", 1).made, "one.go:1")
	s.writeErrorsOnce(ctx)

	var asked []string
	ask := func(made errors.Error) bool { asked = append(asked, made.Title()); return true }
	s.askSentry(ctx, ask)
	assert.Empty(t, asked, "qntx-island took 100 of 100 today")

	took["qntx-island"] = 40
	s.sentryTookRead = nil
	s.askSentry(ctx, ask)
	assert.Equal(t, []string{"failed 1"}, asked)
	var source string
	require.NoError(t, s.nodeDB.QueryRowContext(ctx, `SELECT source FROM errors_to_sentry WHERE sent = 1`).Scan(&source))
	assert.Equal(t, "island", source)
	sent, err := s.nodeSentToday(ctx, "qntx-island", now.Format(time.DateOnly))
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	sent, err = s.nodeSentToday(ctx, "qntx-go", now.Format(time.DateOnly))
	require.NoError(t, err)
	assert.Equal(t, 0, sent)
}

// 「[Opus 5.5] CodeRabbit on #2015: a source [sentry.projects] sends elsewhere, with no project named here, is」
// 「[Opus 5.5] counted against no project: not qntx-go's day, and is held by no cap.」
func TestASourceSentElsewhereIsNotCountedAgainstTheNodesProject(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	s, _ := dayServer(t, &now, map[string]int{"qntx-go": 0})
	s.sentryConfig.Projects["other"] = "https://o0.ingest.sentry.io/9"
	assert.Equal(t, "", s.projectOf("other"))
	assert.Equal(t, "qntx-island", s.projectOf("island"))
	assert.Equal(t, "qntx-go", s.projectOf("page"), "page has no DSN of its own here")
	assert.Equal(t, "qntx-go", s.projectOf("qntx"))
}

// 「[Claude] laye's App sends as laye-app and C as c: each goes to its project once [sentry.projects] gives it a」
// 「[Claude] DSN, and to the node's own until then.」
func TestLayesAppAndCGoToTheirProjectsOnceGivenADSN(t *testing.T) {
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	s, _ := dayServer(t, &now, map[string]int{"qntx-go": 0})
	assert.Equal(t, "qntx-go", s.projectOf("laye-app"), "laye-app has no DSN of its own here")
	assert.Equal(t, "qntx-go", s.projectOf("c"), "c has no DSN of its own here")
	s.sentryConfig.Projects["laye"] = "https://o0.ingest.sentry.io/1"
	s.sentryConfig.Projects["laye-app"] = "https://o0.ingest.sentry.io/1"
	s.sentryConfig.Projects["c"] = "https://o0.ingest.sentry.io/2"
	assert.Equal(t, "laye", s.projectOf("laye"))
	assert.Equal(t, "laye", s.projectOf("laye-app"))
	assert.Equal(t, "c", s.projectOf("c"))
}

// "I want errors centralised"
// 「[Opus 5.5] clean, cleanAPI, capy, f42d and ground each go to the project they sent to themselves, capped there,」
// 「[Opus 5.5] once [sentry.projects] gives them a DSN; cleanAPI by the name ix/sentry keeps it under.」
func TestEachSenderMovedOntoTheNodeIsCappedInItsOwnProject(t *testing.T) {
	now := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	s, _ := dayServer(t, &now, map[string]int{"qntx-go": 0})
	for _, source := range []string{"clean", "cleanapi", "capy", "f42d", "ground"} {
		assert.Equal(t, "qntx-go", s.projectOf(source), "%s has no DSN of its own here", source)
		s.sentryConfig.Projects[source] = "https://o0.ingest.sentry.io/1"
		assert.Equal(t, source, s.projectOf(source))
	}
}

// 「[Opus 5.5] CodeRabbit on #2015: +10 counts each before it sends it. One whose count fails is not sent and stays」
// 「[Opus 5.5] held; one Sentry does not take has its count taken back. What the answer says was sent, was counted.」
func TestPlusTenSendsNothingItDidNotCount(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	s, _ := dayServer(t, &now, map[string]int{"qntx-island": 100})
	ctx := context.Background()
	for n := range 3 {
		now = now.Add(time.Second)
		key := "island-" + strconv.Itoa(n)
		taken := map[string]*errorSeen{key: failedOf("island", n)}
		require.NoError(t, writeErrors(ctx, s.nodeDB, taken))
		s.offerToSentry(ctx, taken, func(errors.Error) bool { return true })
	}
	// 「[Opus 5.5] The count of island-2 fails: the database refuses it.」
	_, err := s.nodeDB.Exec(`CREATE TEMP TRIGGER refuse_island_2 BEFORE UPDATE OF sent ON errors_to_sentry
		WHEN NEW.key = 'island-2' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	var shown []string
	showToSentry = func(made errors.Error) bool {
		shown = append(shown, made.Title())
		return made.Title() != "failed 1"
	}
	t.Cleanup(func() { showToSentry = func(made errors.Error) bool { return errors.Shown(made, nil) } })
	raised, err := s.raiseDay(ctx, "qntx-island", now)
	require.NoError(t, err)
	assert.Equal(t, []string{"failed 1", "failed 0"}, shown, "island-2 was not counted, so it was not sent")
	assert.Equal(t, []string{"island-0"}, raised.Sent, "failed 1 Sentry did not take")

	sent := map[string]int{}
	rows, err := s.nodeDB.Query(`SELECT key, sent FROM errors_to_sentry WHERE source = 'island'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var key string
		var one int
		require.NoError(t, rows.Scan(&key, &one))
		sent[key] = one
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]int{"island-0": 1, "island-1": 0, "island-2": 0}, sent)
}

// 「[Opus 5.5] A second project full the same UTC day changes only the rows: the island is pushed again for it.」
func TestASecondFullProjectChangesWhatTheIslandWasShown(t *testing.T) {
	one := waitsShown{Segments: []waitsSegment{}, Presses: []waitsPress{}, rows: []string{"qntx-app took 173 of 100 (counted by sentry)"}, link: sentryDayLink}
	two := one
	two.rows = append(slices.Clone(one.rows), "qntx-go took 101 of 100 (counted by sentry)")
	assert.NotEqual(t, shownAs(one), shownAs(two))
	unlinked := one
	unlinked.link = ""
	assert.NotEqual(t, shownAs(one), shownAs(unlinked))
	assert.Equal(t, shownAs(one), shownAs(one))
}

// "In the expanded row, you can either pause sending to sentry for that project, set a different daily cap, add 10 to the current daily cap"
// 「[Opus 5.5] Paused, a project is sent nothing and what it holds back is kept; resumed, it is sent again. A cap」
// 「[Opus 5.5] said in the element holds every day after, over am.toml's, and +10 raises it.」
func TestAProjectIsPausedResumedAndGivenACapADay(t *testing.T) {
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, _ := dayServer(t, &now, map[string]int{"qntx-island": 0})
	ctx := context.Background()
	sent := map[string]int{}
	send := func(made errors.Error) bool { sent[made.Source()]++; return true }
	offer := func(n int) {
		now = now.Add(time.Second)
		key := "island-" + strconv.Itoa(n)
		one := map[string]*errorSeen{key: failedOf("island", n)}
		require.NoError(t, writeErrors(ctx, s.nodeDB, one))
		s.offerToSentry(ctx, one, send)
	}

	paused := true
	today, err := s.sayOfProject(ctx, "qntx-island", &paused, nil, now)
	require.NoError(t, err)
	assert.True(t, today.Paused)
	assert.Equal(t, 100, today.PerDay, "a pause leaves the cap as it was")
	for n := range 3 {
		offer(n)
	}
	assert.Empty(t, sent, "paused, nothing goes")
	var held int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_to_sentry WHERE source = 'island' AND sent = 0`).Scan(&held))
	assert.Equal(t, 3, held, "and what it held back is kept")

	paused = false
	_, err = s.sayOfProject(ctx, "qntx-island", &paused, nil, now)
	require.NoError(t, err)
	offer(3)
	assert.Equal(t, map[string]int{"island": 1}, sent, "resumed, it goes again")

	cap := 2
	today, err = s.sayOfProject(ctx, "qntx-island", nil, &cap, now)
	require.NoError(t, err)
	assert.False(t, today.Paused, "a cap leaves the pause as it was")
	assert.Equal(t, 2, today.PerDay)
	offer(4)
	offer(5)
	assert.Equal(t, map[string]int{"island": 2}, sent, "the node sent one before; the cap of 2 takes one more")

	showToSentry = func(errors.Error) bool { return true }
	t.Cleanup(func() { showToSentry = func(made errors.Error) bool { return errors.Shown(made, nil) } })
	raised, err := s.raiseDay(ctx, "qntx-island", now)
	require.NoError(t, err)
	assert.Equal(t, 12, raised.PerDay, "+10 raises the cap said")
	assert.Equal(t, 2, s.perDayOf(ctx, "qntx-island", now.Add(24*time.Hour).Format(time.DateOnly)), "the next day it is the cap said, whole")

	zero := 0
	_, err = s.sayOfProject(ctx, "qntx-island", nil, &zero, now)
	assert.Error(t, err, "a cap of 0 is a pause")
	_, err = s.sayOfProject(ctx, "laye", &paused, nil, now)
	assert.Error(t, err, "laye has no cap a day")
}

// 「[Opus 5.5] The element's say of a project reaches the node at /api/sentry/project and is answered with its day.」
func TestTheElementSaysOfAProject(t *testing.T) {
	now := time.Now()
	s, _ := dayServer(t, &now, map[string]int{"qntx-go": 76})
	ask := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.HandleSentryProject(w, httptest.NewRequest(http.MethodPost, sentryProjectPath, strings.NewReader(body)))
		return w
	}
	w := ask(`{"project": "qntx-go", "paused": true, "per_day": 150}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var day sentryDayOf
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &day))
	assert.Equal(t, "qntx-go", day.Project)
	assert.Equal(t, 76, day.Took)
	assert.Equal(t, 150, day.PerDay)
	assert.Equal(t, 150, day.Cap)
	assert.True(t, day.Paused)

	assert.Equal(t, http.StatusBadRequest, ask(`{"project": "qntx-go"}`).Code, "it says nothing")
	assert.Equal(t, http.StatusBadRequest, ask(`{"paused": true}`).Code, "it names no project")
	assert.Equal(t, http.StatusMethodNotAllowed, func() int {
		w := httptest.NewRecorder()
		s.HandleSentryProject(w, httptest.NewRequest(http.MethodGet, sentryProjectPath, nil))
		return w.Code
	}())
}

// "In the expanded row, you can either pause sending to sentry for that project"
// 「[Fable 5.2] am.toml may name the node's project by its id. Paused and capped by its slug, it is held all the same,」
// 「[Fable 5.2] and its errors are said to be its own.」
func TestAProjectNamedByItsIdIsPausedByItsSlug(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	s, _ := dayServer(t, &now, map[string]int{})
	s.sentryConfig.Project = "4500000000000001"
	assert.Equal(t, "qntx-go", s.projectOf("node"))
	_, err := s.nodeDB.Exec(`INSERT INTO sentry_project_said (project, paused, at) VALUES ('qntx-go', 1, '2026-12-17T13:53:24Z')`)
	require.NoError(t, err)

	sent := 0
	s.offerToSentry(context.Background(), map[string]*errorSeen{"one": failedOf("node", 1)}, func(errors.Error) bool { sent++; return true })
	assert.Zero(t, sent, "it is paused")

	s.sentryConfig.Project = "garden"
	assert.Equal(t, "garden", s.projectOf("node"), "a slug is taken as it is")
}
