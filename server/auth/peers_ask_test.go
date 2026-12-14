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

// "in my imagination, when i type, and i press send, it is me, not the node, and not an agent"
// 「[Opus 5.5] What is said is carried to the peer as the person: the method, the JSON body,」
// 「[Opus 5.5] and the primary's signature for them, as a GET is.」
func TestWhatIsSaidIsCarriedToThePeerAsThePerson(t *testing.T) {
	_, did := otherNode(t)
	primary, _, _ := authorizingHandler(t)
	var method, body, authorization, kind string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read, _ := io.ReadAll(r.Body)
		method, body, authorization, kind = r.Method, string(read), r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(peer.Close)
	require.NoError(t, primary.DeclarePeer(peerName, did, []string{NamespaceDefault()}, peer.URL, peer.URL))
	admitted := Admitted(LevelRoot)
	admitted.Identity = mastodonAccount

	answer := primary.CarryToPeerIn(context.Background(), admitted, primary.Peers()[0], NamespaceDefault(), http.MethodPost, "/api/rooms/r-1/post", []byte(`{"body":"hi"}`), time.Second, 1<<10)
	require.NoError(t, answer.Err)
	assert.Equal(t, http.StatusTeapot, answer.Status)
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, `{"body":"hi"}`, body)
	assert.Equal(t, "application/json", kind)

	signed, carried := strings.CutPrefix(authorization, signedScheme)
	require.True(t, carried, "the person was not carried by a signature: %q", authorization)
	var claims carriedClaims
	_, _, err := jwt.NewParser().ParseUnverified(signed, &claims)
	require.NoError(t, err)
	assert.Equal(t, mastodonAccount, claims.Subject)
	assert.Equal(t, did, claims.Client, "the peer admits a signature naming itself as its client as the person (admittedAsThePerson)")
}
