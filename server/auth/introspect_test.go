package auth

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A node asks the node that issued a token whether it is live, signing as
// itself. What comes back is what the issuing node's gate admits it as.

func introspectRequest(did, signed, token string) *http.Request {
	form := url.Values{}
	form.Set("token", token)
	form.Set("client_id", did)
	form.Set("client_assertion_type", clientAssertionType)
	form.Set("client_assertion", signed)
	r := httptest.NewRequest(http.MethodPost, introspectPath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func introspected(t *testing.T, h *Handler, key ed25519.PrivateKey, did, jti, token string) introspection {
	t.Helper()
	w := httptest.NewRecorder()
	h.handleIntrospect(w, introspectRequest(did, assertion(t, key, did, nodeOrigin+tokenPath, jti, time.Now().Add(time.Minute)), token))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer introspection
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	return answer
}

// issuedIn is a client's own token, issued here by the client_credentials grant
// and acting in one namespace: the one client-issued token that is not its person.
func issuedIn(t *testing.T, store *memTokenStore, label, namespace string) string {
	t.Helper()
	raw, _, err := store.issueThroughClient(NewToken{
		Label: label, MintedBy: mastodonAccount, Level: LevelToken,
		Namespaces: []string{namespace}, ExpiresAt: NeverEnds(),
	})
	require.NoError(t, err)
	return raw
}

// A token acting where the asking node was registered: live, and who.
func TestANodeLearnsWhoATokenInItsNamespaceIs(t *testing.T) {
	h, store, key, did := registered(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())

	answer := introspected(t, h, key, did, "one", token)
	assert.True(t, answer.Active)
	assert.Equal(t, nodeOrigin, answer.Issuer)
	assert.Equal(t, mastodonAccount, answer.Subject)
	assert.Equal(t, []string{NamespaceDefault()}, answer.Namespaces)
	assert.Equal(t, "ground-writer", answer.Label)
	assert.Equal(t, string(LevelToken), answer.Level)
	assert.Equal(t, "Bearer", answer.TokenType)
}

// tokenOf is a client's token that speaks for the User this node keeps for
// mastodonAccount, as that User stands in this node's record.
func tokenOf(t *testing.T, h *Handler, store *memTokenStore, here User) string {
	t.Helper()
	require.NoError(t, h.users.Put(here))
	raw, _, err := store.issueThroughClient(NewToken{
		Label: "ground-writer", MintedBy: mastodonAccount, MintedByUser: here.ID, Level: LevelToken,
		Namespaces: []string{NamespaceDefault()}, ExpiresAt: NeverEnds(),
	})
	require.NoError(t, err)
	return raw
}

// "all other nodes are peers of the primary"
//
// 「[Fable 5.2] A node that keeps the id its own issuer said for somebody says that id on,」
// 「[Fable 5.2] so a peer behind it keeps the same human by the id laye keeps, not by this」
// 「[Fable 5.2] node's own.」
func TestANodeSaysOnTheUserItsOwnIssuerKeeps(t *testing.T) {
	h, store, key, did := registered(t)
	token := tokenOf(t, h, store, User{
		ID: "this-nodes-own-id", Level: LevelRoot, AtIssuer: "the-user-laye-keeps",
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	})

	answer := introspected(t, h, key, did, "one", token)
	require.True(t, answer.Active)
	assert.Equal(t, "the-user-laye-keeps", answer.User)
}

// 「[Fable 5.2] A node that was told no User by an issuer says its own, as it did.」
func TestANodeThatWasToldNoUserSaysItsOwn(t *testing.T) {
	h, store, key, did := registered(t)
	token := tokenOf(t, h, store, User{
		ID: "this-nodes-own-id", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	})

	answer := introspected(t, h, key, did, "one", token)
	require.True(t, answer.Active)
	assert.Equal(t, "this-nodes-own-id", answer.User)
}

// 「[Fable 5.2] A node whose own people log in elsewhere says no User until its issuer has」
// 「[Fable 5.2] said one: its own id is not the human's, and a peer told it would keep it.」
func TestANodeThatLogsInElsewhereSaysNoUserUntilItsIssuerSaidOne(t *testing.T) {
	h, store, key, did := registered(t)
	require.NoError(t, h.SetPrimary("https://the-issuer.node.test"))
	token := tokenOf(t, h, store, User{
		ID: "this-nodes-own-id", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	})

	answer := introspected(t, h, key, did, "one", token)
	require.True(t, answer.Active)
	assert.Empty(t, answer.User)
}

// A token acting elsewhere is none of the asking node's business.
func TestANodeLearnsNothingOfATokenElsewhere(t *testing.T) {
	h, store, key, did := registered(t)
	token := issuedIn(t, store, "vak-writer", "vakconnectie")

	answer := introspected(t, h, key, did, "one", token)
	assert.False(t, answer.Active)
	assert.Empty(t, answer.Subject, "an inactive answer said who")
}

// Revoked here is revoked wherever it is presented.
func TestARevokedTokenIsInactiveToTheAskingNode(t *testing.T) {
	h, store, key, did := registered(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())
	grant, live := store.Lookup(sha256Hex(token))
	require.True(t, live)
	require.NoError(t, store.Revoke(grant.ID))

	assert.False(t, introspected(t, h, key, did, "one", token).Active)
}

// A peer serving a namespace is told about the tokens that act there, and not
// about the ones that act where it does not.
func TestAPeerLearnsWhoATokenInTheNamespaceItServesIs(t *testing.T) {
	h, store, _ := authorizingHandler(t)
	key, did := otherNode(t)
	require.NoError(t, h.DeclarePeer(peerName, did, []string{"Ground"}, elsewhereOrigin, elsewhereOrigin))

	answer := introspected(t, h, key, did, "one", issuedIn(t, store, "ground-writer", "Ground"))
	assert.True(t, answer.Active)
	assert.Equal(t, []string{"Ground"}, answer.Namespaces)

	assert.False(t, introspected(t, h, key, did, "two", issuedIn(t, store, "default-writer", NamespaceDefault())).Active)
}

// A peer serving two namespaces is told about the tokens acting in either.
func TestAPeerServingTwoNamespacesLearnsOfATokenInEither(t *testing.T) {
	h, store, _ := authorizingHandler(t)
	key, did := otherNode(t)
	require.NoError(t, h.DeclarePeer(peerName, did, []string{"Ground", "pond"}, elsewhereOrigin, elsewhereOrigin))

	assert.True(t, introspected(t, h, key, did, "one", issuedIn(t, store, "ground-writer", "Ground")).Active)
	answer := introspected(t, h, key, did, "two", issuedIn(t, store, "pond-writer", "pond"))
	assert.True(t, answer.Active)
	assert.Equal(t, []string{"pond"}, answer.Namespaces)
	assert.False(t, introspected(t, h, key, did, "three", issuedIn(t, store, "default-writer", NamespaceDefault())).Active)
}

// A bearer issued through no client is inactive to the asking node, as it is
// at this node's own gate.
func TestABearerIssuedThroughNoClientIsInactiveToTheAskingNode(t *testing.T) {
	h, store, key, did := registered(t)
	raw, _, err := store.Create(NewToken{
		Label: "ground-writer", MintedBy: mastodonAccount, Level: LevelAttestor,
		Namespaces: []string{NamespaceDefault()}, ExpiresAt: NeverEnds(),
	})
	require.NoError(t, err)

	answer := introspected(t, h, key, did, "one", raw)
	assert.False(t, answer.Active)
	assert.Empty(t, answer.Subject, "an inactive answer said who")
}

// A token nobody issued is inactive, and says nothing more.
func TestATokenNobodyIssuedIsInactive(t *testing.T) {
	h, _, key, did := registered(t)
	assert.False(t, introspected(t, h, key, did, "one", "qntx_"+strings.Repeat("a", 64)).Active)
}

// Only a node that proves itself asks.
func TestAskingWithoutSigningIsRefused(t *testing.T) {
	h, store, _, _ := registered(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())
	form := url.Values{}
	form.Set("token", token)
	r := httptest.NewRequest(http.MethodPost, introspectPath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.handleIntrospect(w, r)
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

// Another key naming the node is not the node.
func TestAskingAsANodeWithAnotherKeyIsRefused(t *testing.T) {
	h, store, _, did := registered(t)
	stranger, _ := otherNode(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())
	w := httptest.NewRecorder()
	h.handleIntrospect(w, introspectRequest(did, assertion(t, stranger, did, nodeOrigin+tokenPath, "one", time.Now().Add(time.Minute)), token))
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}
