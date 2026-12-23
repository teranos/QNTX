package server

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.6] vaultsNode is a node whose peer K keeps the vault: how to ask it, and what K was asked.」
func vaultsNode(t *testing.T, answers http.HandlerFunc) (ask func(path string) *httptest.ResponseRecorder, asked *[]*url.URL) {
	t.Helper()
	asked = &[]*url.URL{}
	k := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL)
		assert.Contains(t, r.Header.Get("Authorization"), "Signed ", "K was not asked as the person")
		answers(w, r)
	}))
	t.Cleanup(k.Close)
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 43))
	did := access.EncodeDIDKey(key.Public().(ed25519.PublicKey))

	namedNode(t)
	srv, tokens := pluginServingServer(t, "fake")
	keyedNode(srv)
	require.NoError(t, srv.authHandler.DeclarePeer("K", did, []string{groundNamespace}, k.URL, k.URL))
	return func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, asBearer(http.MethodGet, path, tokens[auth.LevelRoot]))
		return w
	}, asked
}

// "read a note from obsidian,"
//
// "but i dont want nodes to matter"
//
// 「[Opus 5.6] Who asks names the note alone, and is answered by whichever node keeps the vault.」
func TestANoteIsReadWithoutNamingANode(t *testing.T) {
	ask, asked := vaultsNode(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == vaultNotesPath {
			_, _ = w.Write([]byte(`{"notes":["ramen/SPEC.md"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"path":"ramen/SPEC.md","text":"# SPEC\n","modified":"2026-12-22T11:52:06Z"}`))
	})
	w := ask("/api/notes/read?note=spec")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"path":"ramen/SPEC.md","text":"# SPEC\n","modified":"2026-12-22T11:52:06Z"}`, w.Body.String())

	w = ask("/api/notes?place=ramen")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"notes":["ramen/SPEC.md"]}`, w.Body.String())

	require.Len(t, *asked, 2)
	assert.Equal(t, vaultNotePath, (*asked)[0].Path)
	assert.Equal(t, url.Values{"path": {"spec"}}, (*asked)[0].Query(), "a vault that was not named is not sent as an empty one")
	assert.Equal(t, url.Values{"place": {"ramen"}}, (*asked)[1].Query())
}

// 「[Opus 5.6] A refusal keeps its kind and its words, and points at what was sent here.」
func TestANoteRefusedThereIsRefusedInItsWords(t *testing.T) {
	refusal := &protocol.Refusal{Why: sigil.NotFound, Param: "path", Says: "the vault syncbvh has no note Nowhere"}
	ask, _ := vaultsNode(t, func(w http.ResponseWriter, _ *http.Request) {
		writeRefusal(w, "note", refusal, sigil.Status(refusal))
	})
	w := ask("/api/notes/read?note=Nowhere")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), refusal.GetSays())
	assert.Contains(t, w.Body.String(), `"/note"`)
}
