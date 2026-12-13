package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two nodes over HTTP: the issuer, and a node that accepts its tokens by
// asking it, signing as its own did:key. Nothing about the network is trusted.

// issuerAndNode is the issuer serving its routes, with the node declared at
// it, and the node configured to accept the issuer's tokens.
func issuerAndNode(t *testing.T) (issuer *Handler, store *memTokenStore, node *Handler) {
	t.Helper()
	issuer, store, key, _ := registered(t)
	mux := http.NewServeMux()
	for path, handle := range issuer.Routes() {
		mux.HandleFunc(path, handle)
	}
	served := httptest.NewServer(mux)
	t.Cleanup(served.Close)
	issuer.configuredOrigin = served.URL

	node = handlerWithDoors(t)
	node.tokens = newMemTokenStore()
	node.nodeKey = key
	require.NoError(t, node.SetPrimary(served.URL))
	return issuer, store, node
}

func bearing(token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/attestations", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

// A token the issuer minted for ground is admitted at the node, by the node.
func TestANodeAdmitsATokenItsIssuerVouchesFor(t *testing.T) {
	_, store, node := issuerAndNode(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())

	admission, admitted := node.admissionOf(node.presented(bearing(token)))
	require.True(t, admitted, "the issuer's token was not admitted at the node")
	assert.Equal(t, []string{NamespaceDefault()}, admission.Namespaces)
	assert.Equal(t, mastodonAccount, admission.Identity)
	require.NotNil(t, admission.Grant)
	assert.Equal(t, "ground-writer", admission.Grant.Label)
}

// "laye owns identity, laye owns login, laye owns A2A"
//
// 「[Fable 5.2] A node that asks its issuer about a token is told who the token's person is」
// 「[Fable 5.2] there, and keeps that id on its own User for them: nobody has to log in at」
// 「[Fable 5.2] the node for it to hold the same human by the id the issuer keeps.」
func TestANodeKeepsTheIssuersUserWhenItAsksAboutAToken(t *testing.T) {
	issuer, store, node := issuerAndNode(t)
	token := tokenOf(t, issuer, store, User{
		ID: "the-user-the-issuer-keeps", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	})
	require.NoError(t, node.users.Put(User{
		ID: "this-nodes-own-id", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	}))

	admission, admitted := node.admissionOf(node.presented(bearing(token)))
	require.True(t, admitted, "the issuer's token was not admitted at the node")
	assert.Equal(t, "this-nodes-own-id", admission.UserID, "what the node admits them as is its own User")

	here, found, err := node.users.ByRoute(mastodonAccount)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "this-nodes-own-id", here.ID)
	assert.Equal(t, "the-user-the-issuer-keeps", here.AtIssuer)
}

// "laye decides who a person is, by one id"
//
// 「[Opus 5.5] The issuer says a token's person by the id it keeps for them, and by a route this」
// 「[Opus 5.5] node knows as somebody else's, or as nobody's. The id decides who they are here.」
func TestANodeGoesByTheIDItsIssuerKeeps(t *testing.T) {
	for _, anothers := range []bool{true, false} {
		issuer, store, node := issuerAndNode(t)
		token := tokenOf(t, issuer, store, User{
			ID: "the-user-the-issuer-keeps", Level: LevelRoot,
			Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
		})
		const known = "google:1"
		node.SetIdentities([]string{mastodonAccount, known}, nil)
		require.NoError(t, node.users.Put(User{
			ID: "theirs-here", Level: LevelRoot, AtIssuer: "the-user-the-issuer-keeps",
			Accounts: []UserAccount{{Provider: "google", CanonicalID: known}},
		}))
		if anothers {
			require.NoError(t, node.users.Put(User{
				ID: "another-here", Level: LevelRoot,
				Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
			}))
		}
		admission, admitted := node.admissionOf(node.presented(bearing(token)))
		require.True(t, admitted)
		assert.Equal(t, "theirs-here", admission.UserID)
		assert.Equal(t, known, admission.Identity)
	}
}

// What the issuer revoked, the node does not admit.
func TestANodeDoesNotAdmitWhatItsIssuerRevoked(t *testing.T) {
	_, store, node := issuerAndNode(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())
	grant, live := store.Lookup(sha256Hex(token))
	require.True(t, live)
	require.NoError(t, store.Revoke(grant.ID))

	_, admitted := node.admissionOf(node.presented(bearing(token)))
	assert.False(t, admitted)
}

// A token for another namespace is not the node's to know of.
func TestANodeDoesNotAdmitATokenForElsewhere(t *testing.T) {
	_, store, node := issuerAndNode(t)
	token := issuedIn(t, store, "vak-writer", "vakconnectie")

	_, admitted := node.admissionOf(node.presented(bearing(token)))
	assert.False(t, admitted)
}

// The node decides who is in: the issuer vouching for a token whose minter
// this node does not admit is not enough.
func TestTheNodesOwnListDecides(t *testing.T) {
	_, store, node := issuerAndNode(t)
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())
	node.SetIdentities(nil, nil)

	_, admitted := node.admissionOf(node.presented(bearing(token)))
	assert.False(t, admitted)
}

// A node the issuer does not hold as a client learns nothing.
func TestANodeTheIssuerDoesNotKnowAdmitsNothing(t *testing.T) {
	_, store, node := issuerAndNode(t)
	stranger, _ := otherNode(t)
	node.nodeKey = stranger
	token := issuedIn(t, store, "ground-writer", NamespaceDefault())

	_, admitted := node.admissionOf(node.presented(bearing(token)))
	assert.False(t, admitted)
}

// vouching is an issuer that answers every token active, as itself, through
// the client named, or through none when client is empty.
func vouching(t *testing.T, client string) *Handler {
	t.Helper()
	var origin string
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		require.NoError(t, json.NewEncoder(w).Encode(introspection{
			Active: true, Issuer: origin, Subject: mastodonAccount, ClientID: client,
			Level: string(LevelAttestor), Namespaces: []string{NamespaceDefault()}, Label: "ground-writer",
		}))
	}))
	t.Cleanup(served.Close)
	origin = served.URL
	key, _ := otherNode(t)
	node := handlerWithDoors(t)
	node.tokens = newMemTokenStore()
	node.nodeKey = key
	require.NoError(t, node.SetPrimary(served.URL))
	return node
}

// An issuer vouching for a bearer issued through no client is not taken at
// its word: the node takes a bearer only from a client's flow, wherever it
// was issued.
func TestANodeDoesNotAdmitABearerItsIssuerVouchesForThroughNoClient(t *testing.T) {
	token := "qntx_" + strings.Repeat("b", 64)

	node := vouching(t, "did:key:zconnector")
	_, admitted := node.admissionOf(node.presented(bearing(token)))
	require.True(t, admitted, "an issuer's bearer through a client was not admitted")

	node = vouching(t, "")
	_, admitted = node.admissionOf(node.presented(bearing(token)))
	assert.False(t, admitted, "an issuer's bearer through no client was admitted")
}
