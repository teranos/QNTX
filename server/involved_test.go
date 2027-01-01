package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/governance"
)

// 「[Fable 5.2] whatWaitsFor is what is collected for the agent whose DID this is, as the node keeps it.」
func whatWaitsFor(t *testing.T, srv *QNTXServer, did string) *collectedFor {
	t.Helper()
	kept, err := srv.theCollection()
	require.NoError(t, err)
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	require.NoError(t, err)
	return held[did]
}

// 「[Fable 5.2] The pull request an asking of GitHub is about is named by what was asked,」
// 「[Fable 5.2] or, for one the asking opened, by what GitHub answered.」
func TestThePullRequestAnAskingIsAbout(t *testing.T) {
	about := func(request string, answered map[string]any) string {
		pull, _ := pullAskedAbout([]byte(request), answered)
		return pull
	}
	assert.Equal(t, "teranos/QNTX#1734", about(`{"owner":"teranos","repo":"QNTX","pull_number":1734}`, nil))
	assert.Equal(t, "teranos/QNTX#1734", about(`{"owner":"teranos","repo":"QNTX","issue_number":1734,"body":"Thanks"}`, nil))
	assert.Equal(t, "teranos/QNTX#1740", about(`{"owner":"teranos","repo":"QNTX","title":"t","head":"a","base":"main"}`,
		map[string]any{"number": float64(1740), "head": map[string]any{"ref": "a"}}))
	// 「[Fable 5.2, Opus 5.5] As GitHubService reads and writes them: the other spelling, and a number in a string.」
	assert.Equal(t, "teranos/QNTX#1734", about(`{"owner":"teranos","repo":"QNTX","pullNumber":"1734"}`, nil))
	assert.Equal(t, "teranos/QNTX#1740", about(`{"owner":"teranos","repo":"QNTX","title":"t","head":"a","base":"main"}`,
		map[string]any{"number": "1740", "head": map[string]any{"ref": "a"}}))
	// 「[Fable 5.2, Opus 5.5] A review comment read or changed: the pull request GitHub answers it is on.」
	assert.Equal(t, "teranos/QNTX#1741", about(`{"owner":"teranos","repo":"QNTX","comment_id":"77"}`,
		map[string]any{"pull_request_url": "https://api.github.com/repos/teranos/QNTX/pulls/1741"}))
	// 「[Fable 5.2] An issue that was opened is no pull request, and a branch that was read is about none.」
	assert.Empty(t, about(`{"owner":"teranos","repo":"QNTX","title":"t"}`, map[string]any{"number": float64(9)}))
	assert.Empty(t, about(`{"owner":"teranos","repo":"QNTX","branch":"main"}`, nil))
	assert.Empty(t, about(`not json`, nil))
}

// "「[Opus 5.5] IF SESSION A AND B ARE INVOLVED, THEY EACH GET THE PR ADDED ONTO THERI COLLECTION」"
// 「[Fable 5.2] A pull request that is merged is collected for each session that was」
// 「[Fable 5.2] involved in it, as something that wakes nobody. One that holds no name is」
// 「[Fable 5.2] told nothing, and nothing fails for it.」
func TestAMergeIsCollectedForEachSessionThatWasInvolved(t *testing.T) {
	srv, _ := namedOverA2A(t)
	asAnAgent(t, srv, "Alder", "did:key:z6Mkalder")
	asAnAgent(t, srv, "Hazel", "did:key:z6Mkhazel")
	pull := "teranos/elements#29"
	// 「[Fable 5.2, Opus 5.5] One asked about it by another case than GitHub names it in.」
	for did, asked := range map[string]string{"did:key:z6Mkalder": pull, "did:key:z6Mkhazel": "Teranos/Elements#29", "did:key:z6Mknameless": pull} {
		require.NoError(t, srv.nodeRecords().nodeRecord(did, involvedKey(involvedIn, asked), did, "_", map[string]any{"operation": "CreateAPullRequest"}))
	}

	over := func(closedAt string) {
		require.NoError(t, srv.pullIsOver(pull, "A panel on a phone reads at a phone's size", "https://github.com/teranos/elements/pull/29", closedAt, true))
	}
	over("2026-11-14T01:00:00Z")
	// 「[Fable 5.2, Opus 5.5] GitHub delivers the same closing again: nobody is told twice.」
	over("2026-11-14T01:00:00Z")

	for _, did := range []string{"did:key:z6Mkalder", "did:key:z6Mkhazel"} {
		waits := whatWaitsFor(t, srv, did)
		require.NotNil(t, waits, "nothing was collected for %s", did)
		require.Len(t, waits.Waiting, 1)
		assert.True(t, waits.Waiting[0].Quiet, "a merge woke the session that was involved in it")
		assert.Equal(t, "GitHub", waits.Waiting[0].From)
		assert.Contains(t, waits.Waiting[0].Says, governance.Say("pull-merged", "pull", pull))
		assert.True(t, waits.due().IsZero())
	}
	assert.Nil(t, whatWaitsFor(t, srv, "did:key:z6Mknameless"), "something was collected for a session that holds no name")

	// 「[Fable 5.2, Opus 5.5] Opened again and closed again is another closing, and is told.」
	over("2026-11-14T02:00:00Z")
	assert.Len(t, whatWaitsFor(t, srv, "did:key:z6Mkalder").Waiting, 2)
}

// 「[Fable 5.2, Opus 5.5] What was due when it was looked at, and holds only what wakes nobody when」
// 「[Fable 5.2, Opus 5.5] it is delivered, a person having canceled what woke, stays.」
func TestWhatIsLeftWakingNobodyIsNotDeliveredAsDue(t *testing.T) {
	srv, _ := namedOverA2A(t)
	birch := collectedFor{DID: "did:key:z6Mkbirch", Called: "Birch", Tenant: "Birch"}
	_, err := srv.collect(birch, collectedSaid{From: "GitHub", Says: "teranos/elements#29 was merged", At: time.Now().Add(-7 * time.Hour), Quiet: true})
	require.NoError(t, err)

	sent, err := srv.deliverCollected(context.Background(), birch.DID, "", nil, time.Now())
	require.NoError(t, err)
	assert.Zero(t, sent, "what wakes nobody was delivered as due")
	assert.Len(t, whatWaitsFor(t, srv, birch.DID).Waiting, 1)
}

// "「[Opus 5.5] NO, ANY ONE THAT WAKES. PR MERGE UPDATES DONT WAKE PER SE, THEY GET COLLECTED ON A WAKING COLLECTION」"
// 「[Fable 5.2] What wakes nobody is due at no time: alone it is not delivered and makes」
// 「[Fable 5.2] nothing stand. It goes with what wakes, at the time that is due.」
func TestWhatWakesNobodyIsDueAtNoTimeAndGoesWithWhatWakes(t *testing.T) {
	srv, _ := namedOverA2A(t)
	apple := &told{}
	srv.shows = apple
	code, said := handsOver(t, srv, inROOTsSession(), naming(aPhone))
	require.Equal(t, http.StatusOK, code, said)
	birch := collectedFor{DID: "did:key:z6Mkbirch", Called: "Birch", Tenant: "Birch"}

	merged := time.Now()
	due, err := srv.collect(birch, collectedSaid{From: "GitHub", Says: "teranos/elements#29 was merged", At: merged, Quiet: true})
	require.NoError(t, err)
	assert.True(t, due.IsZero(), "what wakes nobody was due at %s", due)

	// 「[Fable 5.2] A day on: not delivered, and nothing stood for it.」
	require.NoError(t, srv.deliverDue(merged.Add(24*time.Hour)))
	require.NoError(t, srv.showWhatWaits(context.Background(), merged.Add(24*time.Hour)))
	waits := whatWaitsFor(t, srv, birch.DID)
	require.NotNil(t, waits)
	assert.Len(t, waits.Waiting, 1, "what wakes nobody was delivered for itself")
	assert.Empty(t, apple.sent, "what wakes nobody stood on a phone")

	// 「[Fable 5.2] An agent says something to Birch: that wakes, and is due its wait after it was said.」
	alder := asAnAgent(t, srv, "Alder", "did:key:z6Mkalder")
	sayTo(t, srv, alder, "Birch", "pull request two is open")
	waits = whatWaitsFor(t, srv, birch.DID)
	require.Len(t, waits.Waiting, 2, "what wakes nobody did not stay to go with what wakes")
	assert.WithinDuration(t, time.Now().Add(6*time.Hour), waits.due(), time.Minute, "it is due by what wakes nobody, and not by what wakes")

	// 「[Fable 5.2] It stands now, and shows both.」
	require.NoError(t, srv.showWhatWaits(context.Background(), time.Now()))
	require.Len(t, apple.sent, 1)
	assert.Equal(t, "2 wait", apple.sent[0].State.(islandShown).Shown.Says)
}
