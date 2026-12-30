package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const askedOfGitHub = "https://api.github.com/repos/teranos/ground/actions/runs"

// asksPrimary is what primary answers peer on path, the peer signing as itself.
func asksPrimary(t *testing.T, primary, peer *Handler, path string, handle http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	did, signed, err := peer.asserted(primary.configuredOrigin, time.Now())
	require.NoError(t, err)
	form := url.Values{
		"client_id":             {did},
		"client_assertion_type": {clientAssertionType},
		"client_assertion":      {signed},
		"url":                   {askedOfGitHub},
	}
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	handle(w, r)
	return w
}

// "It's for our side to be diligent about."
//
// 「[Opus 5.6] A peer over its budget is refused before GitHub is asked, on either way to GitHub, and is told」
// 「[Opus 5.6] when to come back.」
func TestAPeerOverItsBudgetIsRefusedBeforeGitHubIsAsked(t *testing.T) {
	asked := 0
	primary, peer := primaryAskingGitHub(t, func(context.Context, string) ([]byte, error) {
		asked++
		return []byte(`{}`), nil
	}, func(context.Context, string) (string, error) {
		t.Fatal("GitHub was asked where it points for a peer over its budget")
		return "", nil
	})
	for range peerAsksAtOnce {
		w := asksPrimary(t, primary, peer, githubForPeersPath, primary.handleGitHubForPeers)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}

	over := asksPrimary(t, primary, peer, githubForPeersPath, primary.handleGitHubForPeers)
	assert.Equal(t, http.StatusTooManyRequests, over.Code, over.Body.String())
	assert.Equal(t, peerAsksAtOnce, asked, "GitHub was asked for a peer over its budget")
	seconds, err := strconv.Atoi(over.Header().Get("Retry-After"))
	require.NoError(t, err)
	assert.Positive(t, seconds)
	assert.LessOrEqual(t, seconds, int(peerAsksEvery/time.Second))

	where := asksPrimary(t, primary, peer, githubLocationForPeersPath, primary.handleGitHubLocationForPeers)
	assert.Equal(t, http.StatusTooManyRequests, where.Code, where.Body.String())
}

// 「[Opus 5.6] A peer that spent its asks of GitHub is still answered its lines: a revoke on the primary」
// 「[Opus 5.6] reaches it by them. The lines have a budget too.」
func TestAPeersLinesHaveABudgetOfTheirOwn(t *testing.T) {
	primary, peer := primaryAskingGitHub(t, func(context.Context, string) ([]byte, error) {
		return []byte(`{}`), nil
	}, locatesGitHubForNobody)
	for range peerAsksAtOnce + 1 {
		asksPrimary(t, primary, peer, githubForPeersPath, primary.handleGitHubForPeers)
	}
	for range peerAsksAtOnce {
		w := asksPrimary(t, primary, peer, linesPath, primary.handleLines)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	over := asksPrimary(t, primary, peer, linesPath, primary.handleLines)
	assert.Equal(t, http.StatusTooManyRequests, over.Code, over.Body.String())
	assert.NotEmpty(t, over.Header().Get("Retry-After"))
}

// 「[Opus 5.6] One peer spending its budget takes nothing from another's.」
func TestOnePeersBudgetIsNotAnothers(t *testing.T) {
	var budget peerBudget
	now := time.Now()
	for range peerAsksAtOnce {
		require.Zero(t, budget.spend("did:key:one", now))
	}
	assert.Positive(t, budget.spend("did:key:one", now))
	assert.Zero(t, budget.spend("did:key:two", now))
}

// 「[Opus 5.6] A refused ask spends nothing: a peer that kept asking is answered once Retry-After has passed.」
func TestARefusedAskSpendsNothing(t *testing.T) {
	var budget peerBudget
	now := time.Now()
	for range peerAsksAtOnce {
		require.Zero(t, budget.spend("did:key:one", now))
	}
	for range 50 {
		require.Positive(t, budget.spend("did:key:one", now))
	}
	assert.Zero(t, budget.spend("did:key:one", now.Add(peerAsksEvery)))
}

// 「[Opus 5.6] A peer asking for its lines every LinesEvery stays within the budget however long it runs.」
func TestAPeerAskingForItsLinesOnTimeIsNeverRefused(t *testing.T) {
	var budget peerBudget
	now := time.Now()
	for i := range 1000 {
		require.Zero(t, budget.spend("did:key:one", now.Add(time.Duration(i)*LinesEvery)))
	}
}

// 「[Opus 5.6] A peer told to come back later does, signed anew, and is answered.」
func TestAPeerToldToAskLaterAsksAgain(t *testing.T) {
	var signed []string
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed = append(signed, r.PostFormValue("client_assertion"))
		if len(signed) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
	}))
	t.Cleanup(primary.Close)
	peer := handlerWithDoors(t)
	peer.nodeKey, _ = otherNode(t)
	require.NoError(t, peer.SetPrimary(primary.URL))
	get, _, throughThePrimary := peer.GitHubThroughThePrimary()
	require.True(t, throughThePrimary)

	body, err := get(context.Background(), askedOfGitHub)
	require.NoError(t, err)
	assert.JSONEq(t, `{"workflow_runs":[]}`, string(body))
	require.Len(t, signed, 2)
	assert.NotEqual(t, signed[0], signed[1], "an assertion is spent once")

	leaving, leave := context.WithCancel(context.Background())
	leave()
	signed = nil
	_, err = get(leaving, askedOfGitHub)
	require.Error(t, err, "a node that is stopping waits on nobody")
}
