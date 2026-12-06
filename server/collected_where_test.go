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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// 「[Opus 5.5] On a node that names a laye, every way something is said to an agent by no person」
// 「[Opus 5.5] reaches laye, and none is kept in the node's own collection: the collection a person」
// 「[Opus 5.5] is shown is one, and a way in that kept its own would be one nobody is shown.」
func TestEveryWayInCollectsWhereTheNodeSaysItIsCollected(t *testing.T) {
	t.Run("an agent to an agent by its name", func(t *testing.T) {
		srv, _ := namedOverA2A(t)
		handed := layeCollecting(t, srv)
		alder := asAnAgent(t, srv, "Alder", "did:key:z6Mkalder")

		sayTo(t, srv, alder, "Birch", "pull request one is open")

		require.Len(t, handed(), 1, "laye was not handed what an agent said to Birch")
		assert.Equal(t, "Birch", handed()[0].To)
		assert.Equal(t, "did:key:z6Mkalder", handed()[0].FromDID)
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

		require.Len(t, handed(), 1, "laye was not handed what a connector said to Lamplighter: "+w.Body.String())
		assert.Equal(t, "Lamplighter", handed()[0].To)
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

		require.Len(t, handed(), 1, "laye was not handed the room's wake")
		assert.True(t, handed()[0].Node, "the Node Agent's wake was handed to laye as another agent's")
		assert.Equal(t, srv.nodeAgent.did, handed()[0].ToDID)
		assert.Nil(t, whatWaitsFor(t, srv, srv.nodeAgent.did), "the node kept the wake laye collects")
	})

	t.Run("what GitHub said of a pull request", func(t *testing.T) {
		srv, _, _ := nodeAgentOverA2A(t, "")
		handed := layeCollecting(t, srv)

		require.NoError(t, srv.collectGitHubs(collectedFor{DID: "did:key:z6Mkbirch", Called: "Birch"}, "the checks passed"))

		require.Len(t, handed(), 1, "laye was not handed what GitHub said")
		assert.Equal(t, "GitHub", handed()[0].From)
		assert.True(t, handed()[0].Quiet)
		assert.Nil(t, whatWaitsFor(t, srv, "did:key:z6Mkbirch"), "the node kept what GitHub said, which laye collects")
	})
}
