package auth

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/answered"
)

// "An error belongs to whoever's intention failed."
//
// 「[Opus 5.5] A peer that does not answer is the peer's: this node carried the request, and」
// 「[Opus 5.5] said so with a 502 and an attestation. It made no Error of its own; on q every hour」
// 「[Opus 5.5] K's EOF was kept and sent to Sentry as q's (QNTX-GO-5E, 94 events).」
func TestAPeerThatDidNotAnswerIsSaidAndIsNoErrorOfThisNode(t *testing.T) {
	primary, _, _ := authorizingHandler(t)
	kept := &memAttestor{}
	attestingNode(t, primary, kept)
	gone := httptest.NewServer(http.NotFoundHandler())
	at := gone.URL
	gone.Close()
	_, did := otherNode(t)
	require.NoError(t, primary.DeclarePeer(peerName, did, []string{NamespaceDefault()}, at, at))

	var mu sync.Mutex
	var made []errors.Error
	answered.KeepWith(func(e errors.Error, _ string) { mu.Lock(); made = append(made, e); mu.Unlock() })
	t.Cleanup(func() { answered.KeepWith(nil) })

	w := httptest.NewRecorder()
	primary.handlePeer(w, toPeer("/health"))

	assert.Equal(t, http.StatusBadGateway, w.Code, "the caller was not told the peer did not answer")
	assert.Contains(t, w.Body.String(), peerName+" did not answer")
	assert.Contains(t, kept.predicates(), PredicateUnanswered, "the peer's silence was not kept as a fact")
	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, made, "the peer's silence was made an Error of this node")
}
