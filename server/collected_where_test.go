package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.5] layeCollecting stands a laye up for s on this machine, names it in s's am.toml, and」
// 「[Opus 5.5] answers what each way in handed it, in the order handed.」
func layeCollecting(t *testing.T, s *QNTXServer) func() []layeSaid {
	t.Helper()
	var mu sync.Mutex
	var handed []layeSaid
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != connectorSaidPath {
			http.NotFound(w, r)
			return
		}
		var said layeSaid
		if err := json.NewDecoder(r.Body).Decode(&said); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		handed = append(handed, said)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"task":{"id":"laye-1","status":{"state":"TASK_STATE_INPUT_REQUIRED","message":{"parts":[{"text":"collected at laye"}]}}}}`)
	}))
	t.Cleanup(laye.Close)
	s.deps.cfg.Laye.Origin = laye.URL
	return func() []layeSaid {
		mu.Lock()
		defer mu.Unlock()
		return append([]layeSaid(nil), handed...)
	}
}

// 「[Opus 5.5] handedOnce waits for laye to be handed one thing: a Task is answered submitted」
// 「[Opus 5.5] before what it said reaches laye.」
func handedOnce(t *testing.T, handed func() []layeSaid, what string) layeSaid {
	t.Helper()
	require.Eventually(t, func() bool { return len(handed()) > 0 }, 5*time.Second, 10*time.Millisecond, "laye was not handed "+what)
	require.Len(t, handed(), 1, "laye was handed "+what+" more than once")
	return handed()[0]
}

// 「[Opus 5.5] On a node that names a laye, every way something is said to an agent by no person」
// 「[Opus 5.5] reaches laye, and none is kept in the node's own collection: the collection a person」
// 「[Opus 5.5] is shown is one, and a way in that kept its own would be one nobody is shown.」
func TestEveryWayInCollectsWhereTheNodeSaysItIsCollected(t *testing.T) {
	t.Run("an agent to an agent by its name", func(t *testing.T) {
		srv, _ := namedOverA2A(t)
		handed := layeCollecting(t, srv)
		alder := asAnAgent(t, srv, "Alder", "did:key:z6Mkalder")

		sayTo(t, srv, alder, "Birch", "pull request one is open")

		said := handedOnce(t, handed, "what an agent said to Birch")
		assert.Equal(t, "Birch", said.To)
		assert.Equal(t, "did:key:z6Mkalder", said.FromDID)
		assert.Nil(t, whatWaitsFor(t, srv, "did:key:z6Mkbirch"), "the node kept for Birch what laye collects")
	})

	t.Run("a connector to the Node Agent by its name", func(t *testing.T) {
		srv, tokens, _ := nodeAgentOverA2A(t, "")
		handed := layeCollecting(t, srv)
		lamp := auth.Admitted(auth.LevelRoot, "system")
		lamp.Identity, lamp.ClientDID, lamp.TokenDID = rootAccount, srv.nodeAgent.did, srv.nodeAgent.did
		_, refusal := srv.iName(auth.WithAdmission(context.Background(), lamp), sigil.Sent{"name": "Lamplighter"})
		require.Nil(t, refusal, refusal.GetSays())

		r := asBearer(http.MethodPost, "/a2a/Lamplighter/message:send", tokens[auth.LevelRoot])
		body := saidToTheNode("what waits for Lamplighter", "")
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("A2A-Version", "1.0")
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		said := handedOnce(t, handed, "what a connector said to Lamplighter: "+w.Body.String())
		assert.Equal(t, "Lamplighter", said.To)
		assert.Nil(t, whatWaitsFor(t, srv, srv.nodeAgent.did), "the node kept for Lamplighter what laye collects")
	})

	t.Run("a room's wake to the Node Agent", func(t *testing.T) {
		srv, _, _ := nodeAgentOverA2A(t, "")
		handed := layeCollecting(t, srv)
		room := &commentsRoom{t: t}
		woken := httptest.NewRequest(http.MethodPost, "/github/comments", nil).WithContext(withSpeaker(context.Background(), "teranos"))

		took, err := srv.answerInRoom(woken, "github", room, "room-1", "", "claude", "GitHub", "What was said in the room")
		require.NoError(t, err)
		assert.True(t, took)

		said := handedOnce(t, handed, "the room's wake")
		assert.True(t, said.Node, "the Node Agent's wake was handed to laye as another agent's")
		assert.Equal(t, srv.nodeAgent.did, said.ToDID)
		assert.Nil(t, whatWaitsFor(t, srv, srv.nodeAgent.did), "the node kept the wake laye collects")
	})

	t.Run("what GitHub said of a pull request", func(t *testing.T) {
		srv, _, _ := nodeAgentOverA2A(t, "")
		handed := layeCollecting(t, srv)

		require.NoError(t, srv.collectGitHubs(collectedFor{DID: "did:key:z6Mkbirch", Called: "Birch"}, "the checks passed"))

		said := handedOnce(t, handed, "what GitHub said")
		assert.Equal(t, "GitHub", said.From)
		assert.True(t, said.Quiet)
		assert.Nil(t, whatWaitsFor(t, srv, "did:key:z6Mkbirch"), "the node kept what GitHub said, which laye collects")
	})
}

// 「[Opus 5.5] On a node that names a laye, laye holds what is collected: the node's own collection」
// 「[Opus 5.5] is not asked or changed, and what asks is told where it is, not that nothing waits.」
func TestOnANodeThatNamesALayeTheNodesCollectionIsNotAskedFor(t *testing.T) {
	srv, _ := namedOverA2A(t)
	handed := layeCollecting(t, srv)
	alder := asAnAgent(t, srv, "Alder", "did:key:z6Mkalder")
	sayTo(t, srv, alder, "Birch", "pull request one is open")
	handedOnce(t, handed, "what an agent said to Birch")

	for _, asked := range []struct {
		name string
		sent sigil.Sent
	}{
		{"list", sigil.Sent{}},
		{"hold", sigil.Sent{"to": "Birch", "until": "2030-01-01T00:00:00Z"}},
		{"release", sigil.Sent{"to": "Birch"}},
		{"edit", sigil.Sent{"to": "Birch", "id": "x", "says": "y"}},
		{"later", sigil.Sent{"to": "Birch"}},
		{"cancel", sigil.Sent{"to": "Birch"}},
	} {
		got, refused := srv.collectedSignum().Answers[asked.name](asAPerson(), asked.sent)
		require.NotNil(t, refused, "collected %s answered from the node's own collection, which laye's replaced: %v", asked.name, got)
		assert.Contains(t, refused.GetSays(), srv.layeOrigin()+"/laye/collected", "collected %s did not say where what is collected is", asked.name)
	}
}

// 「[Opus 5.5] A collection the node could not read is said, not answered as one where nothing waits.」
func TestACollectionTheNodeCouldNotReadIsNotNothingWaiting(t *testing.T) {
	t.Setenv("HOME", "")
	s := &QNTXServer{deps: &serverDependencies{cfg: &appcfg.Config{}}}
	got, refused := s.collectedList(asAPerson(), sigil.Sent{})
	require.NotNil(t, refused, "collected list answered %v for a collection it could not read", got)
	assert.Equal(t, sigil.Failed, refused.GetWhy())
}
