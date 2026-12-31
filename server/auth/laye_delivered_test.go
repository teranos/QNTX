package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "yeah, because right now, i dont even see the outgoing towards node agent in ag right? yeah thats fucked up as well"

func delivering(t *testing.T, h *Handler, signedBy ed25519.PrivateKey, did string, delivered LayeDelivered) *httptest.ResponseRecorder {
	t.Helper()
	own, err := h.ownDID()
	require.NoError(t, err)
	body, err := json.Marshal(delivered)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, layeDeliveredPath, bytes.NewReader(body))
	req.Header.Set("Authorization", signedScheme+carriedBy(t, signedBy, did, did, own))
	w := httptest.NewRecorder()
	h.handleLayeDelivered(w, req)
	return w
}

func TestWhatLayeReleasesForTheNodesAgentIsItsTurn(t *testing.T) {
	h, _, laye, layeDID, _ := behindLaye(t)
	var ran []LayeDelivered
	h.SetLayeDelivered(func(_ context.Context, delivered LayeDelivered) (string, error) {
		ran = append(ran, delivered)
		return "task-1", nil
	})
	sent := LayeDelivered{DID: "did:key:zLamplighter", To: "Lamplighter", From: "laye", Says: "Collected for you: …"}
	w := delivering(t, h, laye, layeDID, sent)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"task":"task-1"}`, w.Body.String())
	require.Len(t, ran, 1)
	assert.Equal(t, sent.Says, ran[0].Says)
}

func TestWhatLayeDidNotSignIsNoTurn(t *testing.T) {
	h, _, _, _, _ := behindLaye(t)
	ran := 0
	h.SetLayeDelivered(func(context.Context, LayeDelivered) (string, error) { ran++; return "", nil })
	_, other, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	w := delivering(t, h, other, EncodeDIDKey(other.Public().(ed25519.PublicKey)), LayeDelivered{DID: "did:key:zLamplighter", Says: "x"})
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	assert.Zero(t, ran, "what another key signed was run as the agent's turn")
}

// "if i cant approve it, it should 1. not release by itself 2. get us in a state where i can approve or deny it"
// "no, laye should be the only way"

func TestANodeWithNoLayeInFrontTakesBackWhatTheLayeItHandsToReleased(t *testing.T) {
	h, _, laye, layeDID, _ := behindLaye(t)
	require.NoError(t, h.SetLaye(""))
	ran := 0
	h.SetLayeDelivered(func(context.Context, LayeDelivered) (string, error) { ran++; return "task-1", nil })
	sent := LayeDelivered{DID: "did:key:zNodeAgent", To: "Node Agent", From: "laye", Says: "ROOT released this to you: …"}

	// 「[Fable 5.2] It hands to no laye: nothing is taken back.」
	w := delivering(t, h, laye, layeDID, sent)
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	assert.Zero(t, ran)

	// 「[Fable 5.2] The laye it hands to says its key, and what that key signed is the agent's turn.」
	h.SetLayeHandedTo(func(context.Context) ([]string, error) { return []string{layeDID}, nil })
	w = delivering(t, h, laye, layeDID, sent)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, ran)

	// 「[Fable 5.2] Another key's signature is no turn.」
	_, other, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	w = delivering(t, h, other, EncodeDIDKey(other.Public().(ed25519.PublicKey)), sent)
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	assert.Equal(t, 1, ran, "what another key signed was run as the agent's turn")
}

// "yes, because I should be running on my laye, me being myself as my own operator with my own agents."

func TestAPersonsOwnLayeHandsBackThroughTheLayeInFront(t *testing.T) {
	h, _, front, frontDID, _ := behindLaye(t)
	own, err := h.ownDID()
	require.NoError(t, err)
	key := func() (ed25519.PrivateKey, string) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		return private, EncodeDIDKey(private.Public().(ed25519.PublicKey))
	}
	persons, personsDID := key()
	stranger, strangerDID := key()
	var by []string
	h.SetLayeDelivered(func(_ context.Context, delivered LayeDelivered) (string, error) {
		by = append(by, delivered.Laye)
		return "task-1", nil
	})
	h.SetLayeHandedTo(func(context.Context) ([]string, error) { return []string{personsDID}, nil })
	hands := func(signedBy ed25519.PrivateKey, signer, speaks string) int {
		req := httptest.NewRequest(http.MethodPost, layeDeliveredPath, bytes.NewReader([]byte(`{"did":"did:key:zNodeAgent","says":"x","laye":"did:key:zMadeUp"}`)))
		req.Header.Set("Authorization", signedScheme+carriedBy(t, signedBy, signer, speaks, own))
		w := httptest.NewRecorder()
		h.handleLayeDelivered(w, req)
		return w.Code
	}
	assert.Equal(t, http.StatusOK, hands(front, frontDID, personsDID), "carried by the laye in front")
	assert.Equal(t, http.StatusOK, hands(persons, personsDID, personsDID), "signed for the node itself")
	assert.Equal(t, http.StatusOK, hands(front, frontDID, frontDID), "the laye in front, as before")
	assert.Equal(t, []string{personsDID, personsDID, frontDID}, by, "who handed it is what the signature says")

	assert.Equal(t, http.StatusUnauthorized, hands(front, frontDID, strangerDID), "a laye the node hands nothing to")
	assert.Equal(t, http.StatusUnauthorized, hands(stranger, strangerDID, strangerDID))
	assert.Equal(t, http.StatusUnauthorized, hands(stranger, strangerDID, personsDID), "a stranger speaks for nobody")
	assert.Len(t, by, 3)
}

// 「[Opus 5.6] A node that hands to no laye, or to one whose key it does not know, takes back nothing, signed or not.」
func TestWhatNobodySignedIsNoTurnWhateverLayesANodeNames(t *testing.T) {
	h, _, laye, layeDID, _ := behindLaye(t)
	require.NoError(t, h.SetLaye(""))
	ran, asked := 0, 0
	h.SetLayeDelivered(func(context.Context, LayeDelivered) (string, error) { ran++; return "", nil })
	sent := LayeDelivered{DID: "did:key:zNodeAgent", Says: "x"}
	for _, knows := range [][]string{nil, {layeDID}} {
		h.SetLayeHandedTo(func(context.Context) ([]string, error) { asked++; return knows, nil })
		w := httptest.NewRecorder()
		h.handleLayeDelivered(w, httptest.NewRequest(http.MethodPost, layeDeliveredPath, bytes.NewReader([]byte(`{"did":"did:key:zNodeAgent","says":"x"}`))))
		assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	}
	assert.Zero(t, asked, "layes were asked their key for what nobody signed")
	h.SetLayeHandedTo(func(context.Context) ([]string, error) { return nil, nil })
	assert.Equal(t, http.StatusUnauthorized, delivering(t, h, laye, layeDID, sent).Code)
	assert.Zero(t, ran)
}
