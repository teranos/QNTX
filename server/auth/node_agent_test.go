package auth

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
)

// "A signature proves the key, and nothing reusable leaves the node."

// nodeAgentDID is the DID the node derives the Node Agent's key under.
func nodeAgentDID(t *testing.T) string {
	t.Helper()
	key, err := access.DeriveKey(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)), "agent:root")
	require.NoError(t, err)
	return EncodeDIDKey(key.Public().(ed25519.PublicKey))
}

func nodeAgentHandler(roots ...string) (*Handler, *memTokenStore) {
	store := newMemTokenStore()
	h := &Handler{users: &memUsers{}, sessions: newSessionStore(1), tokens: store, logger: testLogger()}
	h.SetIdentities(roots, nil)
	return h, store
}

// throughDoor asks a route reach grants, as a request arriving at the door the
// node opened for the agent whose grant this is: nothing presented.
func throughDoor(h *Handler, grant Grant, reach Reach) (int, Admission) {
	var admitted Admission
	gated := h.Middleware("/test", reach, func(w http.ResponseWriter, r *http.Request) {
		admitted, _ = AdmissionFrom(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	req = req.WithContext(ThroughDoor(context.Background(), grant))
	rec := httptest.NewRecorder()
	gated.ServeHTTP(rec, req)
	return rec.Code, admitted
}

// The Node Agent is ROOT's kind at its own door (ADR-048). It reaches what
// ROOT reaches, what it writes is its own DID's, and no token is written.
func TestTheNodeAgentIsRootsKindAndItsOwnDID(t *testing.T) {
	h, store := nodeAgentHandler(mastodonAccount)
	did := nodeAgentDID(t)
	grant, err := h.NodeAgentGrant(did)
	require.NoError(t, err)

	status, admitted := throughDoor(h, grant, Reach{})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, did, admitted.ActsAs(), "the Node Agent attests as itself")
	assert.Equal(t, mastodonAccount, admitted.Identity, "it speaks for ROOT")
	assert.True(t, admitted.MaySeeSystem())
	assert.True(t, admitted.MayWrite("anything at all"), "no line narrows what ROOT's kind may write")
	assert.True(t, admitted.MayRead("anything at all"))

	held, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, held, "a token was written for the Node Agent")
}

// "i want the strructutural forever solution and not have to think about it"
//
// 「[Opus 5.5, Fable 5.2] A node that knows no ROOT yet still names its Node Agent. It speaks for」
// 「[Opus 5.5, Fable 5.2] nobody and reaches nothing, until the node hears who ROOT is.」
func TestTheNodeAgentSpeaksForRootOnceTheNodeKnowsOne(t *testing.T) {
	h, _ := nodeAgentHandler()
	did := nodeAgentDID(t)
	grant, err := h.NodeAgentGrant(did)
	require.NoError(t, err)
	assert.Empty(t, grant.MintedBy)
	status, _ := throughDoor(h, grant, Reach{})
	assert.Equal(t, http.StatusUnauthorized, status, "an agent speaking for nobody was admitted")

	// 「[Opus 5.5, Fable 5.2] The primary says who the roots are, after the agent was named.」
	h.identities.setFromPrimary([]string{mastodonAccount})
	now, err := h.ForRootNow(grant)
	require.NoError(t, err)
	status, admitted := throughDoor(h, now, Reach{})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, mastodonAccount, admitted.Identity, "it speaks for ROOT")
	assert.Equal(t, did, admitted.ActsAs())
}

// 「[Opus 5.5, Fable 5.2] A grant that is not of ROOT's kind is never made ROOT's.」
func TestOnlyRootsKindSpeaksForRootNow(t *testing.T) {
	h, _ := nodeAgentHandler(mastodonAccount)
	grant := Grant{DID: nodeAgentDID(t), Label: "somebody's", MintedBy: "somebody", Level: LevelToken, Namespaces: []string{"garden"}}
	now, err := h.ForRootNow(grant)
	require.NoError(t, err)
	assert.Equal(t, grant, now)
}

// ROOT struck out of am.toml takes the Node Agent with it at the next request.
func TestTheNodeAgentStopsWithWhoItSpeaksFor(t *testing.T) {
	h, _ := nodeAgentHandler(mastodonAccount)
	grant, err := h.NodeAgentGrant(nodeAgentDID(t))
	require.NoError(t, err)
	h.SetIdentities(nil, nil)
	status, _ := throughDoor(h, grant, Reach{})
	assert.Equal(t, http.StatusUnauthorized, status)
}

// An element agent is ROOT's kind as the Node Agent is, named for its element.
func TestAnElementAgentIsRootsKindNamedForItsElement(t *testing.T) {
	h, store := nodeAgentHandler(mastodonAccount)
	did := nodeAgentDID(t)
	grant, err := h.ElementAgentGrant(did, "tokens-element")
	require.NoError(t, err)
	assert.Equal(t, ElementAgentLabel+":tokens-element", grant.Label)
	status, admitted := throughDoor(h, grant, Reach{})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, did, admitted.ActsAs())
	held, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, held, "a token was written for an element agent")
}

// Minting hands ROOT's kind to nobody.
func TestMintingStillHandsRootToNobody(t *testing.T) {
	_, minted := mintable("ROOT")
	assert.False(t, minted)
}
