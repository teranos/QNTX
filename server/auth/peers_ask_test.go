package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/teranos/QNTX/internal/overnats"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The primary asks a peer for its row as the person, signing for them as
// itself, so the peer files and finds news under the same person.
func TestAPeerIsAskedAsThePerson(t *testing.T) {
	primary, got, _ := anyPeer(t)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount

	answers := primary.AskPeers(context.Background(), admitted, "/am/statusline?format=json")
	require.Len(t, answers, 1)
	answer := answers[0]
	require.NoError(t, answer.Err)
	assert.Equal(t, peerName, answer.Name)
	assert.Equal(t, http.StatusTeapot, answer.Status)

	assert.Equal(t, "/am/statusline", got.path)
	assert.Equal(t, "format=json", got.query)
	assert.True(t, strings.HasPrefix(got.authorization, signedScheme), "the person was not carried by a signature")
}

// Nobody is carried to a peer: a caller with no identity is answered with why.
func TestNobodyIsNotCarriedToAPeer(t *testing.T) {
	primary, got, _ := anyPeer(t)
	answers := primary.AskPeers(context.Background(), Admitted(LevelRoot), "/am/statusline?format=json")
	require.Len(t, answers, 1)
	require.Error(t, answers[0].Err)
	assert.Empty(t, got.path, "the peer was asked for nobody")
}

// A node with no peers asks nobody and says so with an empty answer.
func TestANodeWithNoPeersAsksNobody(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount
	assert.Empty(t, primary.AskPeers(context.Background(), admitted, "/am/statusline?format=json"))
}

// 「[Opus 5.5] A peer is asked as the person acting in one namespace it serves: what the」
// 「[Opus 5.5] primary signs names that one, so the peer reads where it was asked to.」
func TestAPeerIsAskedInOneNamespaceItServes(t *testing.T) {
	primary, got, _ := anyPeer(t)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount
	peer := primary.Peers()[0]

	answer := primary.AskPeerIn(context.Background(), admitted, peer, NamespaceDefault(), "/api/transcripts?session=s-1", time.Second, 1<<10)
	require.NoError(t, answer.Err)
	assert.Equal(t, http.StatusTeapot, answer.Status)
	assert.Equal(t, "/api/transcripts", got.path)
	assert.Equal(t, "session=s-1", got.query)

	signed, carried := strings.CutPrefix(got.authorization, signedScheme)
	require.True(t, carried, "the person was not carried by a signature: %q", got.authorization)
	var claims carriedClaims
	_, _, err := jwt.NewParser().ParseUnverified(signed, &claims)
	require.NoError(t, err)
	assert.Equal(t, []string{NamespaceDefault()}, claims.Namespaces)
}

// 「[Opus 5.6] A grant goes as far as it reaches here, and no further: a SUPER key ROOT minted asks a peer as SUPER.」
func TestAPeerIsAskedAtTheLevelOfTheKeyThatAsks(t *testing.T) {
	primary, got, _ := anyPeer(t)
	admitted := Admitted(LevelSuper)
	admitted.Identity = mastodonAccount
	require.Equal(t, LevelRoot, primary.levelOf(mastodonAccount), "who minted the key is ROOT")

	answer := primary.AskPeerIn(context.Background(), admitted, primary.Peers()[0], NamespaceDefault(), "/api/transcripts", time.Second, 1<<10)
	require.NoError(t, answer.Err)
	signed, carried := strings.CutPrefix(got.authorization, signedScheme)
	require.True(t, carried, "the person was not carried by a signature: %q", got.authorization)
	var claims carriedClaims
	_, _, err := jwt.NewParser().ParseUnverified(signed, &claims)
	require.NoError(t, err)
	assert.Equal(t, string(LevelSuper), claims.Level)
}

// 「[Opus 5.5] A namespace the peer is not declared serving is not asked in.」
func TestAPeerIsNotAskedInANamespaceItDoesNotServe(t *testing.T) {
	primary, got, _ := anyPeer(t)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount

	answer := primary.AskPeerIn(context.Background(), admitted, primary.Peers()[0], "Ground", "/api/transcripts?session=s-1", time.Second, 1<<10)
	require.Error(t, answer.Err)
	assert.Empty(t, got.path, "the peer was asked in a namespace it does not serve")
}

// 「[Opus 5.5] An answer longer than the most asked for is an error, never an answer cut short.」
func TestAnAnswerPastWhatWasAskedForIsAnError(t *testing.T) {
	_, did := otherNode(t)
	primary, _, _ := authorizingHandler(t)
	long := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2<<10)))
	}))
	t.Cleanup(long.Close)
	require.NoError(t, primary.DeclarePeer(peerName, did, []string{NamespaceDefault()}, long.URL, long.URL))
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount

	answer := primary.AskPeerIn(context.Background(), admitted, primary.Peers()[0], NamespaceDefault(), "/api/transcripts", time.Second, 1<<10)
	require.Error(t, answer.Err)
	assert.Empty(t, answer.Body)
}

// "lease based node presence ?"
// 「[Opus 5.5] A peer known to hold no presence is away, and is not asked; one present is,」
// 「[Opus 5.5] and so is every peer while nobody can say.」
func TestAPeerKnownToBeAwayIsNotAsked(t *testing.T) {
	primary, got, _ := anyPeer(t)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount
	did := primary.Peers()[0].DID

	primary.Present = func(string) (bool, bool) { return false, true }
	assert.Empty(t, primary.AskPeers(context.Background(), admitted, "/am/statusline?format=json"))
	assert.Empty(t, got.path, "a peer away was asked")

	primary.Present = func(asked string) (bool, bool) { return asked == did, true }
	require.Len(t, primary.AskPeers(context.Background(), admitted, "/am/statusline?format=json"), 1)
	assert.Equal(t, "/am/statusline", got.path)

	got.path = ""
	primary.Present = func(string) (bool, bool) { return false, false }
	require.Len(t, primary.AskPeers(context.Background(), admitted, "/am/statusline?format=json"), 1)
	assert.Equal(t, "/am/statusline", got.path, "while nobody can say, the peer is asked")
}

// 「[Opus 5.6] natsHeard is NATS as a node hears it: a GET of each path it was asked.」
type natsHeard struct{ paths []string }

func (n *natsHeard) Ask(_ context.Context, _, path, _ string, _ int64) (overnats.Answer, error) {
	n.paths = append(n.paths, path)
	return overnats.Answer{Status: http.StatusOK, Body: []byte(`{}`)}, nil
}

// 「[Opus 5.6] NATS carries a GET and no body. What is written at a peer goes over HTTP, and」
// 「[Opus 5.6] is not answered as the GET of its path with nothing written.」
func TestWhatIsWrittenAtAPeerDoesNotGoOverNATS(t *testing.T) {
	_, did := otherNode(t)
	primary, _, _ := authorizingHandler(t)
	var method, sent string
	peer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		method, sent = r.Method, string(body)
	}))
	t.Cleanup(peer.Close)
	require.NoError(t, primary.DeclarePeer(peerName, did, []string{NamespaceDefault()}, peer.URL, peer.URL))
	over := &natsHeard{}
	primary.SetOverNATS(over)
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount

	answer := primary.AskPeerFor(context.Background(), admitted, primary.Peers()[0], "/api/memory/Birch/frost", []byte(`{"text":"x"}`), time.Second, 1<<10)
	require.NoError(t, answer.Err)
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, `{"text":"x"}`, sent)
	assert.Empty(t, over.paths, "a POST went over NATS")

	answer = primary.AskPeerFor(context.Background(), admitted, primary.Peers()[0], "/api/memory/Birch", nil, time.Second, 1<<10)
	require.NoError(t, answer.Err)
	assert.Equal(t, []string{"/api/memory/Birch"}, over.paths)
}
