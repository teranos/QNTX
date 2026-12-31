package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "CAN WE PLEASE STOP EXPECTING AN AGENT TO REQUEST IT OWN PERMISSIONS AND ALSO BE PERFECT?"

// servedNode is a handler serving its own routes, and where.
func servedNode(t *testing.T, h *Handler) string {
	t.Helper()
	mux := http.NewServeMux()
	for path, handle := range h.Routes() {
		mux.HandleFunc(path, handle)
	}
	served := httptest.NewServer(mux)
	t.Cleanup(served.Close)
	return served.URL
}

// layeAsks is laye's request to the primary for what its person approved.
func layeAsks(t *testing.T, primary *Handler, laye ed25519.PrivateKey, layeDID string, asked layeAdmit) *httptest.ResponseRecorder {
	t.Helper()
	primaryDID, err := primary.ownDID()
	require.NoError(t, err)
	body, err := json.Marshal(asked)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, layeAdmitPath, bytes.NewReader(body))
	req.Header.Set("Authorization", signedScheme+carriedBy(t, laye, layeDID, layeDID, primaryDID))
	w := httptest.NewRecorder()
	primary.handleLayeAdmit(w, req)
	return w
}

// The person approved ramen's key at laye: laye asks the primary, the primary
// carries the person to the peer, and the peer holds the key as theirs.
func TestAKeyApprovedAtLayeIsAdmittedOnThePeer(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	primaryURL := servedNode(t, primary)
	primary.configuredOrigin = primaryURL
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, primary.SetLaye(layeDID))

	nodeKey, nodeDID := otherNode(t)
	node := handlerWithDoors(t)
	node.tokens = newMemTokenStore()
	node.nodeKey = nodeKey
	require.NoError(t, node.SetPrimary(primaryURL))
	nodeURL := servedNode(t, node)
	require.NoError(t, primary.DeclarePeer(peerName, nodeDID, []string{"ground"}, nodeURL, nodeURL))

	ramen, ramenDID := aSessionsKey(t)
	w := layeAsks(t, primary, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: nodeDID, DID: ramenDID, Label: "ramen"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	admitted, ok := presentedSigned(node, calling(t, ramen, ramenDID, "ramen", node.publicOrigin()))
	require.True(t, ok, "the key approved at laye is not admitted on the peer")
	assert.Equal(t, mastodonAccount, admitted.Identity)
	// "it is approved, get it the permission it needs"
	// 「[Opus 5.5] The key stands as the person who approved it, at their level: ROOT, as」
	// 「[Opus 5.5] their approve at the passkey would have made it.」
	assert.Equal(t, string(LevelRoot), admitted.LevelName())
}

// "its the move of User from QNTX to laye bro, so laye truly owns identity"
//
// 「[Opus 5.5] laye names who approved a key by the id it keeps for them. The key is held as」
// 「[Opus 5.5] them, by their route. An id no User here holds approves nothing.」
func TestAKeyApprovedAtLayeByItsOwnIDIsHeldAsThePerson(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	primaryURL := servedNode(t, primary)
	primary.configuredOrigin = primaryURL
	primary.users = &memUsers{held: []User{{ID: "US-AT-THE-PRIMARY", Level: LevelRoot, AtIssuer: "the-user-laye-keeps",
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}}}}}
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, primary.SetLaye(layeDID))

	nodeKey, nodeDID := otherNode(t)
	node := handlerWithDoors(t)
	node.tokens = newMemTokenStore()
	node.nodeKey = nodeKey
	require.NoError(t, node.SetPrimary(primaryURL))
	nodeURL := servedNode(t, node)
	require.NoError(t, primary.DeclarePeer(peerName, nodeDID, []string{"ground"}, nodeURL, nodeURL))

	ramen, ramenDID := aSessionsKey(t)
	w := layeAsks(t, primary, laye, layeDID, layeAdmit{Person: "nobodys-id", Peer: nodeDID, DID: ramenDID, Label: "ramen"})
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	w = layeAsks(t, primary, laye, layeDID, layeAdmit{Person: "the-user-laye-keeps", Peer: nodeDID, DID: ramenDID, Label: "ramen"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	admitted, ok := presentedSigned(node, calling(t, ramen, ramenDID, "ramen", node.publicOrigin()))
	require.True(t, ok, "the key approved by laye's id is not admitted on the peer")
	assert.Equal(t, mastodonAccount, admitted.Identity)
}

// "ok, but the fix can you please do it now"
// 「[Opus 5.5] A key already held, approved again by the person at laye, is held as the」
// 「[Opus 5.5] person from then on: on kapteyn on 2026-11-28 Keeper's key stood at SUPER and」
// 「[Opus 5.5] the vault, ROOT's, said "this route is not yours"; the approve came back 409.」
func TestAKeyApprovedAgainAtLayeIsHeldAsThePerson(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	primaryURL := servedNode(t, primary)
	primary.configuredOrigin = primaryURL
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, primary.SetLaye(layeDID))

	nodeKey, nodeDID := otherNode(t)
	node := handlerWithDoors(t)
	node.tokens = newMemTokenStore()
	node.nodeKey = nodeKey
	require.NoError(t, node.SetPrimary(primaryURL))
	nodeURL := servedNode(t, node)
	require.NoError(t, primary.DeclarePeer(peerName, nodeDID, []string{"ground"}, nodeURL, nodeURL))

	keeper, keeperDID := aSessionsKey(t)
	_, err = node.tokens.Issue(IssuedToken{Hash: signedOnly(keeperDID), DID: keeperDID, Label: "Keeper",
		MintedBy: mastodonAccount, Level: LevelSuper, Namespaces: []string{"ground"}, ExpiresAt: NeverEnds()})
	require.NoError(t, err)
	held, ok := presentedSigned(node, calling(t, keeper, keeperDID, "Keeper", node.publicOrigin()))
	require.True(t, ok)
	require.Equal(t, string(LevelSuper), held.LevelName())

	w := layeAsks(t, primary, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: nodeDID, DID: keeperDID, Label: "Keeper"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	admitted, ok := presentedSigned(node, calling(t, keeper, keeperDID, "Keeper", node.publicOrigin()))
	require.True(t, ok, "the key approved again is not admitted")
	assert.Equal(t, mastodonAccount, admitted.Identity)
	assert.Equal(t, string(LevelRoot), admitted.LevelName())
}

// Only ROOT here admits a key on a peer.
func TestSomebodyNotRootAdmitsNoKeyOnAPeer(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, primary.SetLaye(layeDID))
	_, ramenDID := aSessionsKey(t)
	w := layeAsks(t, primary, laye, layeDID, layeAdmit{Person: "https://mastodon.example/@nobody", Peer: peerName, DID: ramenDID, Label: "ramen"})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

// What laye did not sign admits nothing.
func TestWhatLayeDidNotSignAdmitsNoKey(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	require.NoError(t, primary.SetLaye(EncodeDIDKey(laye.Public().(ed25519.PublicKey))))
	other, otherDID := aSessionsKey(t)
	_, ramenDID := aSessionsKey(t)
	w := layeAsks(t, primary, other, otherDID, layeAdmit{Person: mastodonAccount, Peer: peerName, DID: ramenDID, Label: "ramen"})
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

// "missing field id ?"
// 「[Opus 5.6] On 2026-12-26 a person pressed approve three times and was told that a field was missing: laye」
// 「[Opus 5.6] reads an Error and was given a sentence. What this node refuses laye reads as the Error it is.」
func readAsLayeDoes(t *testing.T, w *httptest.ResponseRecorder) errors.Error {
	t.Helper()
	var read errors.Error
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &read), w.Body.String())
	assert.NotEmpty(t, read.ID(), w.Body.String())
	return read
}

func TestLayeIsToldTheErrorOfARefusal(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, primary.SetLaye(layeDID))
	_, ramenDID := aSessionsKey(t)

	w := layeAsks(t, primary, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: "nowhere", DID: ramenDID, Label: "ramen"})
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, readAsLayeDoes(t, w).Title(), "nowhere")
}

// "i tried to approve"
//
// 「[Opus 5.6] K's yes at Q had ended. Approved again at laye, K signs at Q as it did before.」
func TestAKeyApprovedAtLayeIsAdmittedOnTheNodeItself(t *testing.T) {
	node, _, _ := authorizingHandler(t)
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, node.SetLaye(layeDID))
	own, err := node.ownDID()
	require.NoError(t, err)
	k, kDID := aSessionsKey(t)

	w := layeAsks(t, node, laye, layeDID, layeAdmit{Person: "mastodon:nobody", Peer: own, DID: kDID, Label: "node K"})
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	_, held := node.tokenOf(kDID)
	require.False(t, held, "a key is held without ROOT's yes")

	w = layeAsks(t, node, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: own, DID: own, Label: "itself"})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = layeAsks(t, node, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: own, DID: "did:key:zNone", Label: "node K"})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 「[Opus 5.6] Pressed twice, it is held once.」
	for range 2 {
		w = layeAsks(t, node, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: own, DID: kDID, Label: "node K"})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	admitted, ok := presentedSigned(node, calling(t, k, kDID, "node K", node.publicOrigin()))
	require.True(t, ok, "the key approved at laye is not admitted on the node itself")
	assert.Equal(t, mastodonAccount, admitted.Identity)
	assert.Equal(t, string(LevelRoot), admitted.LevelName())
	assert.Equal(t, admitted.TokenDID, admitted.ClientDID)
}

// "it means threaded through"
// 「[Opus 5.6] What the peer refuses its primary is read by laye as the peer's own, with one line of the primary's.」
func TestAPeersRefusalOfAKeyReachesLaye(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	primaryURL := servedNode(t, primary)
	primary.configuredOrigin = primaryURL
	_, laye, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID := EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, primary.SetLaye(layeDID))
	nodeKey, nodeDID := otherNode(t)
	node := handlerWithDoors(t)
	node.tokens = newMemTokenStore()
	node.nodeKey = nodeKey
	require.NoError(t, node.SetPrimary(primaryURL))
	nodeURL := servedNode(t, node)
	require.NoError(t, primary.DeclarePeer(peerName, nodeDID, []string{"ground"}, nodeURL, nodeURL))

	w := layeAsks(t, primary, laye, layeDID, layeAdmit{Person: mastodonAccount, Peer: nodeDID, DID: "did:key:zNone", Label: "ramen"})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	read := readAsLayeDoes(t, w)
	assert.NotContains(t, read.Title(), "did not answer with an Error")
	assert.Contains(t, w.Body.String(), "carried to "+peerName)
}
