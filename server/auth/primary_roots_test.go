package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "the root identities administer the laye or mycelia network, however we want to call it"

// laye answering who the roots are, to a node that signs as itself.
func layeSaying(t *testing.T, roots []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != rootsPath {
			http.NotFound(w, r)
			return
		}
		require.NoError(t, r.ParseForm())
		if r.PostForm.Get("client_assertion_type") != clientAssertionType || r.PostForm.Get("client_assertion") == "" {
			http.Error(w, "unsigned", http.StatusUnauthorized)
			return
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[string][]string{"root_identities": roots}))
	}))
}

func nodeWithPrimary(t *testing.T, primary string) *Handler {
	t.Helper()
	h := &Handler{logger: testLogger()}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	h.SetNodeKey(key)
	require.NoError(t, h.SetPrimary(primary))
	return h
}

func TestANodeWhosePrimaryIsLayeGoesByLayesRoots(t *testing.T) {
	laye := layeSaying(t, []string{"github:1739143"})
	defer laye.Close()
	h := nodeWithPrimary(t, laye.URL)
	h.SetIdentities(nil, nil)

	require.NoError(t, h.RefreshPrimaryRoots(time.Now()))
	assert.Equal(t, []string{"github:1739143"}, h.identities.roots())
	assert.Equal(t, LevelRoot, h.levelOf("github:1739143"))
}

func TestRootsLastHeardStandWhenThePrimaryDoesNotAnswer(t *testing.T) {
	laye := layeSaying(t, []string{"github:1739143"})
	h := nodeWithPrimary(t, laye.URL)
	require.NoError(t, h.RefreshPrimaryRoots(time.Now()))
	laye.Close()

	assert.Error(t, h.RefreshPrimaryRoots(time.Now()))
	assert.Equal(t, []string{"github:1739143"}, h.identities.roots())
}

func TestAPrimaryThatIsNotLayeHasNoRootsToSay(t *testing.T) {
	notLaye := httptest.NewServer(http.NotFoundHandler())
	defer notLaye.Close()
	h := nodeWithPrimary(t, notLaye.URL)
	h.SetIdentities([]string{"did:key:z6Mkexample"}, nil)

	require.NoError(t, h.RefreshPrimaryRoots(time.Now()))
	assert.Equal(t, []string{"did:key:z6Mkexample"}, h.identities.roots())
}

func TestANodeWithNoPrimaryAsksNobody(t *testing.T) {
	h := &Handler{logger: testLogger()}
	assert.NoError(t, h.RefreshPrimaryRoots(time.Now()))
}

// "laye decides who a person is, by one id"
//
// 「[Opus 5.5] A node behind a node behind laye goes by laye's roots, with none of its own.」
func TestANodeBehindThePrimaryGoesByLayesRoots(t *testing.T) {
	primary, _, node := issuerAndNode(t)
	primary.SetIdentities([]string{"did:key:z6MkOnlyInThePrimarysOwnList"}, nil)
	node.SetIdentities(nil, nil)

	require.NoError(t, node.RefreshPrimaryRoots(time.Now()), "a primary laye said nothing to says nothing")
	assert.Empty(t, node.identities.roots())

	primary.identities.setFromPrimary([]string{"github:1739143"})
	require.NoError(t, node.RefreshPrimaryRoots(time.Now()))
	assert.Equal(t, []string{"github:1739143"}, node.identities.roots(), "only what laye said is said on")
	assert.Equal(t, LevelRoot, node.levelOf("github:1739143"))

	// 「[Opus 5.6] laye naming nobody any more reaches the node too.」
	primary.identities.setFromPrimary([]string{})
	require.NoError(t, node.RefreshPrimaryRoots(time.Now()))
	assert.Empty(t, node.identities.roots(), "a root laye struck still stands behind the primary")
}

// 「[Opus 5.5] Who the roots are is said to a node that proves itself, and to nobody else.」
func TestWhoTheRootsAreIsSaidToNodesAlone(t *testing.T) {
	primary, _, key, did := registered(t)
	primary.identities.setFromPrimary([]string{"github:1739143"})
	ask := func(signed string) int {
		r := introspectRequest(did, signed, "")
		r.URL.Path = rootsPath
		w := httptest.NewRecorder()
		primary.handlePrimaryRoots(w, r)
		return w.Code
	}
	until := time.Now().Add(time.Minute)
	stranger, _ := otherNode(t)
	assert.Equal(t, http.StatusUnauthorized, ask(assertion(t, stranger, did, nodeOrigin+tokenPath, "one", until)))
	assert.Equal(t, http.StatusUnauthorized, ask(""))
	assert.Equal(t, http.StatusOK, ask(assertion(t, key, did, nodeOrigin+tokenPath, "two", until)))
}
