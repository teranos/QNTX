package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// "but what ChatGPT or anyone should receive is an easy way to check later what the result is no?"
//
// 「[Fable 5.2] Whoever said something to the Node Agent by no person was told the id of the」
// 「[Fable 5.2] Task laye collected it as. They ask after it with GetTask, at the node and at」
// 「[Fable 5.2] the name the Node Agent holds, and are answered with the Task as laye keeps」
// 「[Fable 5.2] it: here completed, with what the agent answered. The node asks laye signed」
// 「[Fable 5.2] as itself, under the name laye collected it for. A Task laye keeps none of」
// 「[Fable 5.2] is no Task, and a cancel asks laye nothing.」
func TestATaskLayeCollectedIsAskedAfterAtTheNode(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	lamp := auth.Admitted(auth.LevelRoot, "system")
	lamp.Identity, lamp.ClientDID, lamp.TokenDID = rootAccount, srv.nodeAgent.did, srv.nodeAgent.did
	_, refusal := srv.iName(auth.WithAdmission(context.Background(), lamp), sigil.Sent{"name": "Lamplighter"})
	require.Nil(t, refusal, refusal.GetSays())

	const collected = "05cb6014-25d1-740c-39c6-21aa00b1aaed"
	var mu sync.Mutex
	var asked []layeTaskAsked
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != taskAskedPath || r.Header.Get("Authorization") == "" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var one layeTaskAsked
		if err := json.Unmarshal(body, &one); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		asked = append(asked, one)
		mu.Unlock()
		if one.ID != collected {
			http.Error(w, "laye keeps no Task "+one.ID+" of what was said to "+one.To, http.StatusNotFound)
			return
		}
		// The Task as laye-said's Tasked.a2a writes it.
		_, _ = w.Write([]byte(`{"contextId":"01a24b63-f7fe-76b0-b191-27cfbe99e396","id":"` + collected + `","status":{"message":{"contextId":"01a24b63-f7fe-76b0-b191-27cfbe99e396","messageId":"` + collected + `-said","parts":[{"text":"Up 3 days."}],"role":"ROLE_AGENT","taskId":"` + collected + `"},"state":"TASK_STATE_COMPLETED"}}`))
	}))
	t.Cleanup(laye.Close)
	srv.deps.cfg.Laye.Origin = laye.URL
	// 「[Fable 5.2] laye collects for the node it stands in front of.」
	srv.deps.cfg.Laye.DID = "did:key:z6Mklaye"

	for _, path := range []string{"/a2a/tasks/", "/a2a/Lamplighter/tasks/"} {
		code, got := a2aAsked(t, srv, http.MethodGet, path+collected, "", tokens[auth.LevelRoot])
		require.Equal(t, http.StatusOK, code, got)
		assert.Equal(t, collected, at(got, "id"), path)
		assert.Equal(t, "TASK_STATE_COMPLETED", at(got, "status.state"), path)
		said, _ := json.Marshal(got)
		assert.Contains(t, string(said), "Up 3 days.", path)
	}
	mu.Lock()
	require.Len(t, asked, 2)
	for _, one := range asked {
		assert.Equal(t, layeTaskAsked{ID: collected, To: "Lamplighter"}, one)
	}
	mu.Unlock()

	code, refused := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/no-such-task", "", tokens[auth.LevelRoot])
	assert.Equal(t, http.StatusNotFound, code, refused)
	said, _ := json.Marshal(refused)
	assert.Contains(t, string(said), "TASK_NOT_FOUND")

	code, refused = a2aAsked(t, srv, http.MethodPost, "/a2a/tasks/"+collected+":cancel", `{}`, tokens[auth.LevelRoot])
	assert.Equal(t, http.StatusNotFound, code, refused)
	mu.Lock()
	assert.Len(t, asked, 3, "a cancel asked laye after a Task")
	mu.Unlock()
}
