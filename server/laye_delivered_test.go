package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/server/auth"
)

// "but what ChatGPT or anyone should receive is an easy way to check later what the result is no?"
//
// 「[Fable 5.2] What laye released for the Node Agent is its turn, and when the turn ends the」
// 「[Fable 5.2] node tells laye how: the Tasks of the says it was, that it completed, and what」
// 「[Fable 5.2] the agent answered. Whoever said it asks after its one Task and is told.」
func TestTheNodeTellsLayeHowAReleasedTurnEnded(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")

	var mu sync.Mutex
	var told []layeTurned
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != turnedPath {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var one layeTurned
		if err := json.Unmarshal(body, &one); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		told = append(told, one)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"kept":1}`))
	}))
	t.Cleanup(laye.Close)
	srv.deps.cfg.Laye.Origin = laye.URL
	asked := layeTurnAsked
	layeTurnAsked = 10 * time.Millisecond
	t.Cleanup(func() { layeTurnAsked = asked })

	// 「[Opus 5.5] What was said, as the Task whoever said it holds here: waiting, naming its laye Task.」
	lines := srv.systemTasks(srv.nodeAgent.did)
	said := &a2asdk.Task{ID: "said-here-1", ContextID: "said-ctx", Status: a2asdk.TaskStatus{State: a2asdk.TaskStateInputRequired,
		Message: failedWhy("said-here-1", "said-ctx", "collected for Lamplighter, not said to it now (laye task laye-task-1: GetTask at Lamplighter with this id answers how it went)")}}
	require.NoError(t, srv.writeTask(lines, said, "Alder"))

	task, err := srv.layeDelivered(context.Background(), auth.LayeDelivered{
		DID: srv.nodeAgent.did, To: "Lamplighter", From: "Alder",
		Says: "how long has the box been up?", Tasks: []string{"laye-task-1", "laye-task-2"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, task, "the turn it became is a Task")

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(told) == 1
	}, 10*time.Second, 20*time.Millisecond, "laye was not told how the turn ended")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"laye-task-1", "laye-task-2"}, told[0].Tasks)
	assert.Equal(t, "TASK_STATE_COMPLETED", told[0].State)
	assert.Equal(t, "Up 3 days.", told[0].Says)

	// "oh, do it": the Task whoever said it holds here answers too.
	ended, _, _, held, err := srv.heldTask(lines, "said-here-1")
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, a2asdk.TaskStateCompleted, ended.Status.State)
	require.NotEmpty(t, ended.Artifacts)
	assert.Equal(t, "Up 3 days.", ended.Artifacts[0].Parts[0].Text())
}

// "What is the change and why are you asking permission for it?"
//
// 「[Opus 5.5] What laye released for an element's agent the node runs is that agent's turn,」
// 「[Opus 5.5] at its own tenant, and laye is told how it ended; a DID the node runs no agent」
// 「[Opus 5.5] of is refused.」
func TestWhatLayeReleasedForAnElementsAgentIsItsTurn(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")
	require.NotNil(t, srv.nodeDID)
	var mu sync.Mutex
	var told []layeTurned
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var one layeTurned
		if r.URL.Path == turnedPath && json.Unmarshal(body, &one) == nil {
			mu.Lock()
			told = append(told, one)
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{"kept":1}`))
	}))
	t.Cleanup(laye.Close)
	srv.deps.cfg.Laye.Origin = laye.URL
	asked := layeTurnAsked
	layeTurnAsked = 10 * time.Millisecond
	t.Cleanup(func() { layeTurnAsked = asked })

	agent, refused := srv.holdElementAgent("chat:node")
	require.Nil(t, refused)
	element, runs := srv.elementOfDID(agent.did)
	require.True(t, runs, "the node does not know the element's agent by its DID")
	assert.Equal(t, "chat:node", element)

	_, err := srv.layeDelivered(context.Background(), auth.LayeDelivered{DID: "did:key:z6MkNobodyHere", To: "Nobody", Says: "hi"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is no agent this node runs")

	task, err := srv.layeDelivered(context.Background(), auth.LayeDelivered{
		DID: agent.did, To: "Loam", From: "Lamplighter",
		Says: "how long has the box been up?", Tasks: []string{"laye-task-9"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, task, "the element's turn is a Task")
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(told) == 1
	}, 10*time.Second, 20*time.Millisecond, "laye was not told how the element's turn ended")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"laye-task-9"}, told[0].Tasks)
	assert.Equal(t, "TASK_STATE_COMPLETED", told[0].State, told[0].Says)
}
