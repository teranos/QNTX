package server

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// "NODE is ROOT": a message sent to the node at no tenant is said to the Node
// Agent, and the turn it is is a Task (ADR-048).

// nodeAgentOverA2A is a node serving A2A whose Node Agent runs a stand-in for
// Claude Code, which answers once held is gone, when held names a file.
func nodeAgentOverA2A(t *testing.T, held string) (*QNTXServer, map[auth.Level]string, string) {
	t.Helper()
	srv, tokens := pluginServingServer(t, "fake")
	keyedNode(srv)
	binary, ran := claudeStandIn(t, claudeAnswered)
	if held != "" {
		waits := filepath.Join(filepath.Dir(binary), "claude-held")
		require.NoError(t, os.WriteFile(waits, []byte("#!/bin/sh\nwhile [ -f '"+held+"' ]; do sleep 0.02; done\nexec '"+binary+"' \"$@\"\n"), 0o755))
		binary = waits
	}
	fetched := make(chan struct{})
	close(fetched)
	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 7
	agent, err := theNodeAgent(ed25519.NewKeyFromSeed(seed), t.TempDir())
	require.NoError(t, err)
	underGround(t, agent.home)
	t.Setenv("QNTX_TEST_PLAN_TOKEN", "the-plan-token")
	named := opusLow
	named.Claude.TokenRef = "env:QNTX_TEST_PLAN_TOKEN"

	store, db := createTestStore(t)
	srv.held = servingOne(db, store)
	system, _ := createTestStore(t)
	srv.held.SetSystem(oneNamespace("system", system))
	srv.deps = &serverDependencies{cfg: &appcfg.Config{Agent: appcfg.AgentConfig{Root: named}}}
	srv.nodeAgent, srv.ctx, srv.ownURL = agent, context.Background(), "http://127.0.0.1:8770"
	srv.holdHarness("claude", &harnessHeld{fetched: fetched, path: binary})
	return srv, tokens, ran
}

// "BIG FUCK: Connector-originated says can wake the Node Agent directly, bypassing the release check that named sessions have"
//
// 「[Fable 5.2] onThePersonsWord serves the node to what the person released, or said in a」
// 「[Fable 5.2] turn they started: the turns these tests run. The caller they speak as is」
// 「[Fable 5.2] ROOT's connector, and what a connector says by itself is collected」
// 「[Fable 5.2] (TestWhatAConnectorSaysToTheNodeOverA2AIsCollected).」
func onThePersonsWord(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), onAPersonsWord{}, true)))
	})
}

// "i want the ChatGPT message to be collected right? as in, not sent immediately?"
// "which is also wrong because i keep expecting it to land in a waking collection, not like a direct link"
//
// 「[Fable 5.2] ROOT's connector says something to the node over A2A, with no release: the」
// 「[Fable 5.2] Task waits on a person, and the Node Agent's turn did not run.」
func TestWhatAConnectorSaysToTheNodeOverA2AIsCollected(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")

	r := asBearer(http.MethodPost, "/a2a/message:send", tokens[auth.LevelRoot])
	body := saidToTheNode("how long has the box been up?", "")
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("A2A-Version", "1.0")
	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var sent map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sent), w.Body.String())
	assert.Equal(t, "TASK_STATE_INPUT_REQUIRED", at(sent, "task.status.state"), w.Body.String())
	assert.Nil(t, at(sent, "task.artifacts"), "no turn ran, so nothing was answered")
	_, err := os.Stat(filepath.Join(ran, "0"))
	assert.True(t, os.IsNotExist(err), "the Node Agent's turn ran for what a connector said by itself")
}

// "NOTHING SHOULD BE ABLE TO BYPASS IT"
// "IF THE TESTS ARE SUPPOSED TO BE TESTING ANYTHING, THAT IS IT"
//
// 「[Fable 5.2] ROOT's connector says something to the Node Agent by each way in over A2A:」
// 「[Fable 5.2] at the node, and at the name the Node Agent holds. Each is a Task that」
// 「[Fable 5.2] waits on a person, each is in the collection to be looked at, and no turn ran.」
func TestNoWayInOverA2ARunsTheNodeAgentsTurnForAConnector(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")
	lamp := auth.Admitted(auth.LevelRoot, "system")
	lamp.Identity, lamp.ClientDID, lamp.TokenDID = rootAccount, srv.nodeAgent.did, srv.nodeAgent.did
	_, refusal := srv.iName(auth.WithAdmission(context.Background(), lamp), sigil.Sent{"name": "Lamplighter"})
	require.Nil(t, refusal, refusal.GetSays())

	for said, path := range map[string]string{
		"said at the node":                  "/a2a/message:send",
		"said at the Node Agent's own name": "/a2a/Lamplighter/message:send",
	} {
		r := asBearer(http.MethodPost, path, tokens[auth.LevelRoot])
		body := saidToTheNode(said, "")
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("A2A-Version", "1.0")
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, path+": "+w.Body.String())
		var sent map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sent), w.Body.String())
		assert.Equal(t, "TASK_STATE_INPUT_REQUIRED", at(sent, "task.status.state"), path+": "+w.Body.String())
	}
	_, err := os.Stat(filepath.Join(ran, "0"))
	assert.True(t, os.IsNotExist(err), "a turn of the Node Agent ran for what a connector said by itself")

	// "EVERYTHING NEEDS TO BE IN THE COLLECT"
	// "AND BE ABLE TO BE REVIEWED"
	waits := whatWaitsFor(t, srv, srv.nodeAgent.did)
	require.NotNil(t, waits, "what the connector said was not collected")
	var held []string
	for _, one := range waits.Waiting {
		held = append(held, one.Says)
	}
	require.Len(t, held, 2, "each way in is in the collection once")
	for _, said := range []string{"said at the node", "said at the Node Agent's own name"} {
		assert.True(t, slices.ContainsFunc(held, func(kept string) bool { return strings.HasPrefix(kept, said+"\n") }), said+" is not in the collection: %v", held)
	}
}

// a2aAsked is an A2A request as the bearer of token, its answer and its body.
func a2aAsked(t *testing.T, srv *QNTXServer, method, path, body, token string) (int, map[string]any) {
	t.Helper()
	r := asBearer(method, path, token)
	if body != "" {
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
	}
	r.Header.Set("A2A-Version", "1.0")
	w := httptest.NewRecorder()
	onThePersonsWord(srv.served).ServeHTTP(w, r)
	var answered map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answered), w.Body.String())
	return w.Code, answered
}

// saidToTheNode is a SendMessageRequest saying says, configured as configured.
func saidToTheNode(says, configured string) string {
	sent := `{"message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": ` + quoted(says) + `}]}`
	if configured != "" {
		sent += `, "configuration": ` + configured
	}
	return sent + `}`
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// at is what lies at a dotted path in v: task.status.state, history.0.taskId.
func at(v any, dotted string) any {
	for _, step := range strings.Split(dotted, ".") {
		switch held := v.(type) {
		case map[string]any:
			v = held[step]
		case []any:
			i := 0
			for _, c := range step {
				i = i*10 + int(c-'0')
			}
			if i >= len(held) {
				return nil
			}
			v = held[i]
		default:
			return nil
		}
	}
	return v
}

// SendMessage waits for its Task to end by default (§3.2.2), and answers the
// Task: one turn, completed, the answer its artifact, the message sent its
// history, in the Node Agent's one session.
func TestAMessageToTheNodeIsATaskOfTheNodeAgent(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")

	code, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("how long has the box been up?", ""), tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, sent)
	task := at(sent, "task")
	assert.Equal(t, "TASK_STATE_COMPLETED", at(task, "status.state"))
	assert.Equal(t, "Up 3 days.", at(task, "artifacts.0.parts.0.text"))
	assert.Equal(t, "text/plain", at(task, "artifacts.0.parts.0.mediaType"))
	assert.Equal(t, "how long has the box been up?", at(task, "history.0.parts.0.text"))
	assert.Equal(t, "ROLE_USER", at(task, "history.0.role"))
	id := at(task, "id").(string)
	assert.Equal(t, id, at(task, "history.0.taskId"))

	args := ranWith(t, ran, "0", "args")
	assert.Equal(t, "how long has the box been up?", ranWith(t, ran, "0", "stdin")[0])
	assert.Equal(t, after(args, "--session-id"), at(task, "contextId"), "the context is the Node Agent's one session")

	// And it is the Task GetTask answers, by its id (§3.1.3).
	code, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, got)
	assert.Equal(t, task, any(got))

	// "A value of zero is a request to not include any messages."
	code, got = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id+"?historyLength=0", "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, got)
	assert.Nil(t, at(got, "history"))
}

// A second message is a new Task in the same context: the session continues,
// and the Task it is in is its own (§3.4.3).
func TestTheNextMessageIsANewTaskInTheSameContext(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")

	_, first := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("remember 7", ""), tokens[auth.LevelRoot])
	context := at(first, "task.contextId").(string)
	code, second := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send",
		`{"message": {"messageId": "m2", "role": "ROLE_USER", "contextId": "`+context+`", "parts": [{"text": "what did I ask you to remember?"}]}}`, tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, second)
	assert.Equal(t, context, at(second, "task.contextId"))
	assert.Equal(t, context, at(second, "task.history.0.contextId"))
	assert.NotEqual(t, at(first, "task.id"), at(second, "task.id"))
	assert.Equal(t, context, after(ranWith(t, ran, "1", "args"), "--resume"))
}

// With return_immediately the Task is answered as it stands while its turn
// runs, working once Claude Code runs it, in the session it runs in, and GetTask
// answers it when the turn has ended (§3.2.2).
func TestATaskReturnedImmediatelyIsAnsweredByItsIdWhenItEnds(t *testing.T) {
	held := filepath.Join(t.TempDir(), "held")
	require.NoError(t, os.WriteFile(held, nil, 0o600))
	srv, tokens, ran := nodeAgentOverA2A(t, held)

	code, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("how long has the box been up?", `{"returnImmediately": true}`), tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, sent)
	assert.Contains(t, []any{"TASK_STATE_SUBMITTED", "TASK_STATE_WORKING"}, at(sent, "task.status.state"))
	assert.Nil(t, at(sent, "task.artifacts"))
	id := at(sent, "task.id").(string)
	// The first message: the session it generates is in the answer, before its
	// turn has run (§3.4.1).
	context, _ := at(sent, "task.contextId").(string)
	require.NotEmpty(t, context, "a generated contextId MUST be included in the response")

	// "Indicates that a task is actively being processed by the agent."
	var working map[string]any
	require.Eventually(t, func() bool {
		_, working = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
		return at(working, "status.state") == "TASK_STATE_WORKING"
	}, 10*time.Second, 20*time.Millisecond)
	assert.Nil(t, at(working, "artifacts"))

	require.NoError(t, os.Remove(held))
	require.Eventually(t, func() bool {
		_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
		return at(got, "status.state") == "TASK_STATE_COMPLETED"
	}, 10*time.Second, 20*time.Millisecond)
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.Equal(t, "Up 3 days.", at(got, "artifacts.0.parts.0.text"))
	// Working, it was in the session its turn ran in.
	assert.Equal(t, after(ranWith(t, ran, "0", "args"), "--session-id"), at(working, "contextId"))
	assert.Equal(t, context, after(ranWith(t, ran, "0", "args"), "--session-id"), "the turn ran in another session than the one answered")
}

// A first message in a context that is not the agent's is refused, and keeps no session (§3.4.1).
func TestAFirstMessageInAnotherContextKeepsNoSession(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")
	code, answered := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send",
		`{"message": {"messageId": "m", "role": "ROLE_USER", "contextId": "another", "parts": [{"text": "hi"}]}}`, tokens[auth.LevelRoot])
	assert.Equal(t, http.StatusBadRequest, code, answered)
	_, kept, err := srv.nodeAgent.sessionIn(srv.nodeAgent.in(srv.claudeHarness()).file)
	require.NoError(t, err)
	assert.False(t, kept, "a refused context generated a session")
	entries, err := os.ReadDir(ran)
	require.NoError(t, err)
	assert.Empty(t, entries, "something refused was said to the Node Agent")
}

// Two first messages at once are one session: each Task answers the same context.
func TestTwoFirstMessagesAtOnceAreOneContext(t *testing.T) {
	held := filepath.Join(t.TempDir(), "held")
	require.NoError(t, os.WriteFile(held, nil, 0o600))
	srv, tokens, _ := nodeAgentOverA2A(t, held)

	// Each message is sent from its own goroutine and read here: require stops
	// the test from its own goroutine alone, and a goroutine it stopped would
	// leave this one waiting on its answer until the suite times out.
	answers := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			body := saidToTheNode("hi", `{"returnImmediately": true}`)
			r := asBearer(http.MethodPost, "/a2a/message:send", tokens[auth.LevelRoot])
			r.Body = io.NopCloser(strings.NewReader(body))
			r.ContentLength = int64(len(body))
			r.Header.Set("A2A-Version", "1.0")
			w := httptest.NewRecorder()
			onThePersonsWord(srv.served).ServeHTTP(w, r)
			answers <- w
		}()
	}
	var contexts []any
	var tasks []string
	for range 2 {
		w := <-answers
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var sent map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sent), w.Body.String())
		contexts = append(contexts, at(sent, "task.contextId"))
		tasks = append(tasks, at(sent, "task.id").(string))
	}
	require.NotEmpty(t, contexts[0])
	assert.Equal(t, contexts[0], contexts[1])
	require.NoError(t, os.Remove(held))
	// The turns let go write into the test's directories: the test ends once they have ended.
	for _, task := range tasks {
		require.Eventually(t, func() bool {
			_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+task, "", tokens[auth.LevelRoot])
			state, _ := at(got, "status.state").(string)
			return state == "TASK_STATE_COMPLETED" || state == "TASK_STATE_FAILED" || state == "TASK_STATE_CANCELED"
		}, 10*time.Second, 20*time.Millisecond, "task %s did not end", task)
	}
}

// What the Node Agent does not take is refused before anything is said to it.
func TestWhatTheNodeAgentDoesNotTakeIsRefused(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")
	_, done := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("remember 7", ""), tokens[auth.LevelRoot])
	finished := at(done, "task.id").(string)

	for _, refused := range []struct {
		what, body string
		code       int
		says       string
	}{
		{"a file of a media type no skill takes",
			`{"message": {"messageId": "m", "role": "ROLE_USER", "parts": [{"raw": "UEsDBA==", "filename": "a.zip", "mediaType": "application/zip"}]}}`,
			http.StatusBadRequest, "CONTENT_TYPE_NOT_SUPPORTED"},
		{"a file that says no media type",
			`{"message": {"messageId": "m", "role": "ROLE_USER", "parts": [{"url": "https://example.org/a"}]}}`,
			http.StatusBadRequest, "CONTENT_TYPE_NOT_SUPPORTED"},
		{"a context that is not its session",
			`{"message": {"messageId": "m", "role": "ROLE_USER", "contextId": "another", "parts": [{"text": "hi"}]}}`,
			http.StatusBadRequest, "is one session"},
		{"a task that does not exist",
			`{"message": {"messageId": "m", "role": "ROLE_USER", "taskId": "nothing", "parts": [{"text": "hi"}]}}`,
			http.StatusNotFound, "TASK_NOT_FOUND"},
		{"a task that ended",
			`{"message": {"messageId": "m", "role": "ROLE_USER", "taskId": "` + finished + `", "parts": [{"text": "hi"}]}}`,
			http.StatusBadRequest, "UNSUPPORTED_OPERATION"},
	} {
		code, answered := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", refused.body, tokens[auth.LevelRoot])
		assert.Equal(t, refused.code, code, refused.what)
		said, _ := json.Marshal(answered)
		assert.Contains(t, string(said), refused.says, refused.what)
	}
	entries, err := os.ReadDir(ran)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "something refused was said to the Node Agent")
}

// A task no id names is not found, and nor is one at a tenant (§3.3.2).
func TestATaskNoIdNamesIsNotFound(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	code, answered := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/nothing", "", tokens[auth.LevelRoot])
	assert.Equal(t, http.StatusNotFound, code)
	said, _ := json.Marshal(answered)
	assert.Contains(t, string(said), "TASK_NOT_FOUND")
}

// The card says what the Node Agent takes and gives, turnModes: what a client
// reads before it sends (§3.3.4).
func TestTheNodeAgentsSkillTakesWhatATurnReads(t *testing.T) {
	namedNode(t)
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	code, card := a2aAsked(t, srv, http.MethodGet, "/a2a/extendedAgentCard", "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, card)
	skills, _ := at(card, "skills").([]any)
	var agent any
	for _, skill := range skills {
		if at(skill, "id") == nodeAgentSignumName {
			agent = skill
		}
	}
	require.NotNil(t, agent, "ROOT's card has no skill for the Node Agent")
	modes := make([]any, 0, len(turnModes))
	for _, mode := range turnModes {
		modes = append(modes, mode)
	}
	assert.Equal(t, modes, at(agent, "inputModes"))
	assert.Equal(t, modes, at(agent, "outputModes"))
}

// leftTurn is a turn the node's last process left in agent's home: its stream,
// printed whole, by a process that is gone.
func leftTurn(t *testing.T, agent *rootAgent, session, printed string) string {
	t.Helper()
	stream := filepath.Join(agent.home, "turns", session+".1"+".stream")
	require.NoError(t, os.MkdirAll(filepath.Dir(stream), 0o700))
	require.NoError(t, os.WriteFile(stream, []byte(printed), 0o600))
	return stream
}

// readingOn is a node reading on what its last process left, as one started
// at since does.
func readingOn(srv *QNTXServer, since time.Time) {
	in := srv.nodeAgent.in(srv.claudeHarness())
	in.turn <- struct{}{}
	srv.followLeftTurns(srv.nodeAgent, in, "low", since)
}

// A Task whose turn was running when the node stopped is settled by the node
// after it, from what the turn printed (ADR-048: the node "starts it, resumes
// it and stops it").
func TestATaskWhoseTurnTheLastNodeLeftIsSettledFromItsStream(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	before := time.Now().Add(-time.Minute)
	stream := leftTurn(t, srv.nodeAgent, "s-left", claudeAnswered)
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "left", "TASK_STATE_SUBMITTED", "someone", before, map[string]any{"message": `{"messageId":"m","role":"ROLE_USER","parts":[{"text":"up?"}]}`, "context_id": ""}))
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "left", "TASK_STATE_WORKING", srv.nodeAgent.did, before.Add(time.Second), map[string]any{"context_id": "s-left", "stream": filepath.Base(stream)}, streamContext(stream)))

	readingOn(srv, time.Now())

	code, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/left", "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, got)
	assert.Equal(t, "TASK_STATE_COMPLETED", at(got, "status.state"))
	assert.Equal(t, "Up 3 days.", at(got, "artifacts.0.parts.0.text"))
	assert.Equal(t, "s-left", at(got, "contextId"))
}

// What no turn is left to end is failed, saying why: a Task submitted and never
// started, and one working with no stream left to read. One submitted to this
// node is its own, and is left as it is.
func TestATaskNoTurnIsLeftToEndIsFailed(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	before, since := time.Now().Add(-time.Minute), time.Now()
	message := map[string]any{"message": `{"messageId":"m","role":"ROLE_USER","parts":[{"text":"up?"}]}`, "context_id": ""}
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "waiting", "TASK_STATE_SUBMITTED", "someone", before, message))
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "running", "TASK_STATE_SUBMITTED", "someone", before, message))
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "running", "TASK_STATE_WORKING", srv.nodeAgent.did, before.Add(time.Second), map[string]any{"context_id": "s-gone", "stream": "s-gone.1.stream"}, streamContext("s-gone.1.stream")))
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "mine", "TASK_STATE_SUBMITTED", "someone", since.Add(time.Second), message))

	readingOn(srv, since)

	for task, why := range map[string]string{
		"waiting": "the node stopped before its turn started",
		"running": "no stream was left to read how it ended",
	} {
		_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+task, "", tokens[auth.LevelRoot])
		assert.Equal(t, "TASK_STATE_FAILED", at(got, "status.state"), task)
		assert.Contains(t, at(got, "status.message.parts.0.text"), why, task)
	}
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/mine", "", tokens[auth.LevelRoot])
	assert.Equal(t, "TASK_STATE_SUBMITTED", at(got, "status.state"))
}

// The node stopping while a Task's turn runs is not the Task failing: it stays
// working, and the node after it reads the turn on and settles it.
func TestTheNodeStoppingIsNotATasksTurnEnding(t *testing.T) {
	held := filepath.Join(t.TempDir(), "held")
	require.NoError(t, os.WriteFile(held, nil, 0o600))
	srv, tokens, _ := nodeAgentOverA2A(t, held)
	running, stop := context.WithCancel(context.Background())
	srv.ctx = running

	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("how long has the box been up?", `{"returnImmediately": true}`), tokens[auth.LevelRoot])
	id := at(sent, "task.id").(string)
	require.Eventually(t, func() bool {
		_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
		return at(got, "status.state") == "TASK_STATE_WORKING"
	}, 10*time.Second, 20*time.Millisecond)

	stop()
	require.Eventually(t, func() bool { return srv.nodeAgent.in(srv.claudeHarness()).answering.Load() == nil }, 10*time.Second, 20*time.Millisecond)
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.Equal(t, "TASK_STATE_WORKING", at(got, "status.state"), "the node stopping failed the task")

	// The node after it: the turn it left was stopped with the node, and ended
	// with no result.
	srv.ctx = context.Background()
	readingOn(srv, time.Now())
	_, got = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.Equal(t, "TASK_STATE_FAILED", at(got, "status.state"))
	assert.Contains(t, at(got, "status.message.parts.0.text"), "Claude Code ended with no result")
}

// stoppingAtTheStop is a store that stops the node as a turn's Stop is written:
// Claude Code has printed its result, and its stream is about to be gone.
type stoppingAtTheStop struct {
	ats.AttestationStore
	stop func()
}

func (s stoppingAtTheStop) CreateAttestation(as *types.As) error {
	if slices.Contains(as.Predicates, "Stop") {
		s.stop()
	}
	return s.AttestationStore.CreateAttestation(as)
}

// A turn that answered as the node stopped is its Task's answer. Its stream was
// read to its end and removed, so no node after it reads the answer again.
func TestATurnThatAnsweredAsTheNodeStoppedCompletesItsTask(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	running, stop := context.WithCancel(context.Background())
	srv.ctx = running
	system, _ := createTestStore(t)
	srv.held.SetSystem(oneNamespace("system", stoppingAtTheStop{AttestationStore: system, stop: stop}))

	code, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("how long has the box been up?", ""), tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, sent)
	assert.Equal(t, "TASK_STATE_COMPLETED", at(sent, "task.status.state"))
	assert.Equal(t, "Up 3 days.", at(sent, "task.artifacts.0.parts.0.text"))
}

// ListTasks gives the Node Agent's Tasks the most recently updated first, a
// page at a time, each without its artifacts unless they are asked for, and
// says how many there are and where the next page starts (§3.1.4).
func TestTheNodeAgentsTasksAreListedTheMostRecentlyUpdatedFirst(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	_, first := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("remember 7", ""), tokens[auth.LevelRoot])
	_, second := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("what did I ask you to remember?", ""), tokens[auth.LevelRoot])

	code, page := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks?pageSize=1", "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, page)
	assert.Equal(t, at(second, "task.id"), at(page, "tasks.0.id"))
	assert.Nil(t, at(page, "tasks.1"))
	assert.Equal(t, float64(2), at(page, "totalSize"))
	assert.Equal(t, float64(1), at(page, "pageSize"))
	// "the artifacts field MUST be omitted entirely from each Task object"
	_, artifacts := at(page, "tasks.0").(map[string]any)["artifacts"]
	assert.False(t, artifacts)
	token, _ := at(page, "nextPageToken").(string)
	require.NotEmpty(t, token)

	code, page = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks?pageSize=1&pageToken="+token, "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, page)
	assert.Equal(t, at(first, "task.id"), at(page, "tasks.0.id"))
	// "When there are no more results to retrieve (i.e., this is the final
	// page), the field MUST be set to an empty string"
	next, present := page["nextPageToken"]
	assert.True(t, present, "nextPageToken MUST always be present")
	assert.Equal(t, "", next)

	_, page = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks?includeArtifacts=true&historyLength=0", "", tokens[auth.LevelRoot])
	assert.Equal(t, "Up 3 days.", at(page, "tasks.0.artifacts.0.parts.0.text"))
	assert.Nil(t, at(page, "tasks.0.history"))

	_, page = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks?contextId="+at(first, "task.contextId").(string)+"&status=TASK_STATE_COMPLETED", "", tokens[auth.LevelRoot])
	assert.Equal(t, float64(2), at(page, "totalSize"))
	_, page = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks?status=TASK_STATE_WORKING", "", tokens[auth.LevelRoot])
	assert.Equal(t, []any{}, at(page, "tasks"))
	assert.Equal(t, float64(0), at(page, "totalSize"))
	_, page = a2aAsked(t, srv, http.MethodGet, "/a2a/tasks?statusTimestampAfter="+time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "", tokens[auth.LevelRoot])
	assert.Equal(t, float64(0), at(page, "totalSize"))
}

// "ROOT can do anything": canceling a Task stops its turn, and it ends
// canceled however its turn ends after (§3.1.5).
func TestCancelingAWorkingTaskStopsItsTurn(t *testing.T) {
	held := filepath.Join(t.TempDir(), "held")
	require.NoError(t, os.WriteFile(held, nil, 0o600))
	srv, tokens, _ := nodeAgentOverA2A(t, held)

	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("count to a million", `{"returnImmediately": true}`), tokens[auth.LevelRoot])
	id := at(sent, "task.id").(string)
	require.Eventually(t, func() bool {
		_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
		return at(got, "status.state") == "TASK_STATE_WORKING"
	}, 10*time.Second, 20*time.Millisecond)

	code, canceled := a2aAsked(t, srv, http.MethodPost, "/a2a/tasks/"+id+":cancel", `{}`, tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, canceled)
	assert.Equal(t, "TASK_STATE_CANCELED", at(canceled, "status.state"))

	// The turn stopped while the stand-in was still held: nothing let it answer.
	require.Eventually(t, func() bool { return srv.nodeAgent.in(srv.claudeHarness()).answering.Load() == nil }, 10*time.Second, 20*time.Millisecond)
	assert.FileExists(t, held)
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.Equal(t, "TASK_STATE_CANCELED", at(got, "status.state"), "the turn ending wrote over its cancel")
}

// What a turn says as it moves is streamed as its "said" artifact, chunk by
// chunk and masked, and the Task completed holds it whole beside its answer.
func TestWhatATurnSaysIsStreamedAsItSaysIt(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	srv.harnessBinaries.mu.Lock()
	held := srv.harnessBinaries.held["claude"]
	srv.harnessBinaries.mu.Unlock()
	says := filepath.Join(filepath.Dir(held.path), "claude-saying")
	require.NoError(t, os.WriteFile(says, []byte("#!/bin/sh\n"+
		`echo '{"type":"assistant","message":{"content":[{"type":"text","text":"Looking at uptime."}]}}'`+"\n"+
		`echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}'`+"\n"+
		`echo '{"type":"assistant","message":{"content":[{"type":"text","text":"Found ghp_abcdefghijklmnopqrstuvwxyz0123 in env."}]}}'`+"\n"+
		"sleep 0.3\nexec '"+held.path+"' \"$@\"\n"), 0o755))
	srv.holdHarness("claude", &harnessHeld{fetched: held.fetched, path: says})

	body := saidToTheNode("how long has the box been up?", "")
	r := asBearer(http.MethodPost, "/a2a/message:stream", tokens[auth.LevelRoot])
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("A2A-Version", "1.0")
	r.Header.Set("Accept", "text/event-stream")
	w := httptest.NewRecorder()
	onThePersonsWord(srv.served).ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var chunks []string
	var appends []bool
	var final map[string]any
	for _, line := range strings.Split(w.Body.String(), "\n") {
		data, isData := strings.CutPrefix(line, "data: ")
		if !isData {
			continue
		}
		var event map[string]any
		require.NoError(t, json.Unmarshal([]byte(data), &event), data)
		if update, held := event["artifactUpdate"].(map[string]any); held {
			assert.Equal(t, "said", at(update, "artifact.artifactId"))
			chunks = append(chunks, at(update, "artifact.parts.0.text").(string))
			appending, _ := update["append"].(bool)
			appends = append(appends, appending)
		}
		if task, held := event["task"].(map[string]any); held {
			final = task
		}
	}
	require.Len(t, chunks, 2, w.Body.String())
	assert.Equal(t, "Looking at uptime.", chunks[0])
	assert.NotContains(t, chunks[1], "ghp_abcdefghijklmnopqrstuvwxyz0123", "a secret was streamed")
	assert.Equal(t, []bool{false, true}, appends)

	require.NotNil(t, final, w.Body.String())
	assert.Equal(t, "TASK_STATE_COMPLETED", at(final, "status.state"))
	assert.Equal(t, "answer", at(final, "artifacts.0.artifactId"))
	assert.Equal(t, "said", at(final, "artifacts.1.artifactId"))
	assert.Equal(t, chunks[0], at(final, "artifacts.1.parts.0.text"))
	assert.Equal(t, chunks[1], at(final, "artifacts.1.parts.1.text"))
}

// A turn Claude Code prints in past turnQuietMost is working, not quiet: it is
// left to answer.
func TestATurnThatPrintsPastItsQuietTimeIsNotStopped(t *testing.T) {
	// A second, and a line every twentieth of it: on a runner that stalls a
	// shell for 400ms the turn was ended as quiet, and the test failed on a
	// pull request that touched none of this.
	quiet := turnQuietMost
	turnQuietMost = time.Second
	t.Cleanup(func() { turnQuietMost = quiet })
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	srv.harnessBinaries.mu.Lock()
	held := srv.harnessBinaries.held["claude"]
	srv.harnessBinaries.mu.Unlock()
	prints := filepath.Join(filepath.Dir(held.path), "claude-printing")
	require.NoError(t, os.WriteFile(prints, []byte("#!/bin/sh\n"+
		"i=0\nwhile [ $i -lt 70 ]; do echo '{\"type\":\"system\",\"subtype\":\"status\"}'; sleep 0.05; i=$((i+1)); done\n"+
		"exec '"+held.path+"' \"$@\"\n"), 0o755))
	srv.holdHarness("claude", &harnessHeld{fetched: held.fetched, path: prints})

	started := time.Now()
	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("count to seventy", ""), tokens[auth.LevelRoot])
	assert.Greater(t, time.Since(started), 3*turnQuietMost, "the turn did not print past its quiet time")
	assert.Equal(t, "TASK_STATE_COMPLETED", at(sent, "task.status.state"), sent)
}

// A Task that ended is not canceled, and one no id names is not found: a2a-go
// refuses both before the executor is asked.
func TestATaskEndedOrMissingIsNotCanceled(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")

	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("how long has the box been up?", ""), tokens[auth.LevelRoot])
	id := at(sent, "task.id").(string)
	require.Equal(t, "TASK_STATE_COMPLETED", at(sent, "task.status.state"), sent)

	code, refused := a2aAsked(t, srv, http.MethodPost, "/a2a/tasks/"+id+":cancel", `{}`, tokens[auth.LevelRoot])
	assert.NotEqual(t, http.StatusOK, code, refused)
	said, _ := json.Marshal(refused)
	assert.Contains(t, string(said), "TASK_NOT_CANCELABLE")
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.Equal(t, "TASK_STATE_COMPLETED", at(got, "status.state"))

	code, refused = a2aAsked(t, srv, http.MethodPost, "/a2a/tasks/no-such-task:cancel", `{}`, tokens[auth.LevelRoot])
	assert.Equal(t, http.StatusNotFound, code, refused)
	said, _ = json.Marshal(refused)
	assert.Contains(t, string(said), "TASK_NOT_FOUND")
}

// A turn quiet past turnQuietMost is stopped, and its Task ends.
func TestATurnQuietPastItsTimeIsStopped(t *testing.T) {
	quiet := turnQuietMost
	turnQuietMost = 300 * time.Millisecond
	t.Cleanup(func() { turnQuietMost = quiet })
	held := filepath.Join(t.TempDir(), "held")
	require.NoError(t, os.WriteFile(held, nil, 0o600))
	srv, tokens, _ := nodeAgentOverA2A(t, held)

	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("count to a million", `{"returnImmediately": true}`), tokens[auth.LevelRoot])
	id := at(sent, "task.id").(string)
	var state any
	require.Eventually(t, func() bool {
		_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
		state = at(got, "status.state")
		return state != "TASK_STATE_SUBMITTED" && state != "TASK_STATE_WORKING"
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, "TASK_STATE_FAILED", state)

	// The turn stopped while the stand-in was still held: nothing let it answer.
	require.Eventually(t, func() bool { return srv.nodeAgent.in(srv.claudeHarness()).answering.Load() == nil }, 10*time.Second, 20*time.Millisecond)
	assert.FileExists(t, held)
}

// A Task canceled while its turn waits on another never starts its turn.
func TestATaskCanceledBeforeItsTurnStartsNeverStartsIt(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")
	in := srv.nodeAgent.in(srv.claudeHarness())
	in.turn <- struct{}{}

	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("how long has the box been up?", `{"returnImmediately": true}`), tokens[auth.LevelRoot])
	id := at(sent, "task.id").(string)
	assert.Equal(t, "TASK_STATE_SUBMITTED", at(sent, "task.status.state"))
	code, canceled := a2aAsked(t, srv, http.MethodPost, "/a2a/tasks/"+id+":cancel", `{}`, tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, canceled)
	assert.Equal(t, "TASK_STATE_CANCELED", at(canceled, "status.state"))

	<-in.turn
	assert.Never(t, func() bool {
		entries, err := os.ReadDir(ran)
		require.NoError(t, err)
		return len(entries) > 0
	}, time.Second, 20*time.Millisecond, "the turn of a canceled task was run")
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.Equal(t, "TASK_STATE_CANCELED", at(got, "status.state"))
}

// writeTaskLine writes a Task line as the node wrote them before it served A2A
// through the SDK: what changed, not the Task whole. The node reads them still.
func (s *QNTXServer) writeTaskLine(lines taskLines, id, state, by string, at time.Time, attributes map[string]any, also ...string) error {
	store, err := lines.write()
	if err != nil {
		return err
	}
	line, err := identity.GenerateASUIDWithRetry("AS", taskLineSubject, state, id, store.AttestationExists)
	if err != nil {
		return err
	}
	return store.CreateAttestation(&types.As{
		ID: line, Subjects: []string{taskLineSubject}, Predicates: []string{state},
		Contexts: append([]string{taskContext(id), agentContext(lines.did)}, also...),
		Actors:   []string{by}, Timestamp: at, CreatedAt: at, Source: "a2a", Attributes: attributes,
	})
}

// "streaming": true on the card (§3.3.4): SendStreamingMessage answers the
// turn as it moves, a2a-go's events over SSE, the last the Task completed.
func TestATurnIsStreamedAsItMoves(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	body := saidToTheNode("how long has the box been up?", "")
	r := asBearer(http.MethodPost, "/a2a/message:stream", tokens[auth.LevelRoot])
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("A2A-Version", "1.0")
	r.Header.Set("Accept", "text/event-stream")
	w := httptest.NewRecorder()
	onThePersonsWord(srv.served).ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))

	var states []string
	for _, line := range strings.Split(w.Body.String(), "\n") {
		data, isData := strings.CutPrefix(line, "data: ")
		if !isData {
			continue
		}
		var event map[string]any
		require.NoError(t, json.Unmarshal([]byte(data), &event), data)
		if update, held := event["statusUpdate"]; held {
			states = append(states, at(update.(map[string]any), "status.state").(string))
		}
		if task, held := event["task"]; held {
			states = append(states, at(task.(map[string]any), "status.state").(string))
		}
	}
	require.NotEmpty(t, states, w.Body.String())
	assert.Contains(t, states, "TASK_STATE_WORKING", "the turn was not told as it moved")
	assert.Equal(t, "TASK_STATE_COMPLETED", states[len(states)-1], w.Body.String())
}

// JSON-RPC is answered at /a2a, where the card names it, and not redirected to
// /a2a/: a client that does not follow the redirect reads nothing.
func TestJSONRPCIsAnsweredWhereTheCardNamesIt(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	body := `{"jsonrpc": "2.0", "id": 1, "method": "GetTask", "params": {"id": "no-such-task"}}`
	r := asBearer(http.MethodPost, "/a2a", tokens[auth.LevelRoot])
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("A2A-Version", "1.0")
	w := httptest.NewRecorder()
	onThePersonsWord(srv.served).ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answered map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answered), w.Body.String())
	assert.Equal(t, "2.0", answered["jsonrpc"])
	assert.NotNil(t, answered["error"], "a task no id names is not found")
}

// A message carries a file, a URL and JSON data, and the turn reads them all:
// the file written where the turn works, the URL and data in what it is told.
// What the turn writes for its answer comes back as the Task's artifacts, each
// its bytes, name and media type (§6.7), of the media types the client takes.
func TestFilesGoInAndComeBackOut(t *testing.T) {
	srv, tokens, ran := nodeAgentOverA2A(t, "")
	srv.harnessBinaries.mu.Lock()
	held := srv.harnessBinaries.held["claude"]
	srv.harnessBinaries.mu.Unlock()
	seen := t.TempDir()
	writes := filepath.Join(filepath.Dir(held.path), "claude-writing")
	require.NoError(t, os.WriteFile(writes, []byte("#!/bin/sh\n"+
		"cp a2a/*/in/* '"+seen+"'/\n"+
		"printf 'the harvest is in' > a2a/*/out/report.txt 2>/dev/null || for d in a2a/*/out; do printf 'the harvest is in' > $d/report.txt; done\n"+
		"for d in a2a/*/out; do printf 'PNGBYTES' > $d/chart.png; done\n"+
		"exec '"+held.path+"' \"$@\"\n"), 0o755))
	srv.holdHarness("claude", &harnessHeld{fetched: held.fetched, path: writes})

	sent := func(id, accepts string) map[string]any {
		body := `{"message": {"messageId": "` + id + `", "role": "ROLE_USER", "parts": [` +
			`{"text": "what do these say?"},` +
			`{"raw": "` + base64.StdEncoding.EncodeToString([]byte("apples,3")) + `", "filename": "crop.csv", "mediaType": "text/csv"},` +
			`{"url": "https://example.org/orchard.png", "mediaType": "image/png"},` +
			`{"data": {"rows": 2}}]}`
		if accepts != "" {
			body += `, "configuration": {"acceptedOutputModes": [` + accepts + `]}`
		}
		code, answered := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", body+`}`, tokens[auth.LevelRoot])
		require.Equal(t, http.StatusOK, code, answered)
		require.Equal(t, "TASK_STATE_COMPLETED", at(answered, "task.status.state"), answered)
		return answered
	}

	answered := sent("m-1", "")
	read, err := os.ReadFile(filepath.Join(seen, "crop.csv"))
	require.NoError(t, err, "the file sent was not where the turn works")
	assert.Equal(t, "apples,3", string(read))
	stdin, err := os.ReadFile(filepath.Join(ran, "0", "stdin"))
	require.NoError(t, err)
	assert.Contains(t, string(stdin), "crop.csv (crop.csv, text/csv)")
	assert.Contains(t, string(stdin), "A file is at https://example.org/orchard.png (image/png).")
	assert.Contains(t, string(stdin), `{"rows":2}`)

	byName := map[string]any{}
	for _, artifact := range at(answered, "task.artifacts").([]any) {
		byName[at(artifact, "name").(string)] = artifact
	}
	require.Contains(t, byName, "report.txt", answered)
	require.Contains(t, byName, "chart.png", answered)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("the harvest is in")), at(byName["report.txt"], "parts.0.raw"))
	assert.Equal(t, "report.txt", at(byName["report.txt"], "parts.0.filename"))
	assert.Equal(t, "text/plain", at(byName["report.txt"], "parts.0.mediaType"))
	assert.Equal(t, "image/png", at(byName["chart.png"], "parts.0.mediaType"))

	// "Agents SHOULD use this to tailor their output" (acceptedOutputModes).
	answered = sent("m-2", `"text/plain", "text/csv"`)
	for _, artifact := range at(answered, "task.artifacts").([]any) {
		assert.NotEqual(t, "chart.png", at(artifact, "name"), "a file the client does not take was given")
	}

	// A client that takes a PNG alone is given the PNG alone: no text.
	answered = sent("m-3", `"image/png"`)
	artifacts := at(answered, "task.artifacts").([]any)
	require.Len(t, artifacts, 1, answered)
	assert.Equal(t, "chart.png", at(artifacts[0], "name"))

	// A mode with parameters takes its media type: the PNG is still given.
	answered = sent("m-4", `"image/png; profile=x"`)
	artifacts = at(answered, "task.artifacts").([]any)
	require.Len(t, artifacts, 1, answered)
	assert.Equal(t, "chart.png", at(artifacts[0], "name"))

	// The files went with the Task.
	left, err := filepath.Glob(filepath.Join(srv.nodeAgent.home, "work", "a2a", "*"))
	require.NoError(t, err)
	assert.Empty(t, left, "a Task's files stayed after it ended")
}

// A Task whose turn wrote a file before the node stopped is given that file
// when the next node settles it, and its files go once it is settled.
func TestATaskSettledFromItsStreamGivesTheFilesItsTurnWrote(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	before := time.Now().Add(-time.Minute)
	stream := leftTurn(t, srv.nodeAgent, "s-left", claudeAnswered)
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "left", "TASK_STATE_SUBMITTED", "someone", before, map[string]any{"message": `{"messageId":"m","role":"ROLE_USER","parts":[{"text":"up?"}]}`, "context_id": ""}))
	require.NoError(t, srv.writeTaskLine(srv.systemTasks(srv.nodeAgent.did), "left", "TASK_STATE_WORKING", srv.nodeAgent.did, before.Add(time.Second), map[string]any{"context_id": "s-left", "stream": filepath.Base(stream)}, streamContext(stream)))
	out := filepath.Join(taskFiles(srv.nodeAgent, "left"), "out")
	require.NoError(t, os.MkdirAll(out, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(out, "uptime.txt"), []byte("3 days"), 0o600))

	readingOn(srv, time.Now())

	code, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/left", "", tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, got)
	assert.Equal(t, "TASK_STATE_COMPLETED", at(got, "status.state"))
	assert.Equal(t, "uptime.txt", at(got, "artifacts.1.name"), got)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("3 days")), at(got, "artifacts.1.parts.0.raw"))
	assert.NoDirExists(t, taskFiles(srv.nodeAgent, "left"), "a settled task's files stayed")
}

// A secret sent in JSON data or in a file of text is masked in what the Task
// keeps, as one sent as text is (§14.1.1: "Sensitive information in task
// history and artifacts MUST be protected").
func TestASecretInDataOrATextFileIsNotKept(t *testing.T) {
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	secret := "ghp_abcdefghijklmnopqrstuvwxyz0123"
	body := `{"message": {"messageId": "m", "role": "ROLE_USER", "parts": [` +
		`{"data": {"token": "` + secret + `", "nested": ["` + secret + `"]}},` +
		`{"raw": "` + base64.StdEncoding.EncodeToString([]byte("token="+secret)) + `", "filename": "env.txt", "mediaType": "text/plain"}]}}`
	code, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", body, tokens[auth.LevelRoot])
	require.Equal(t, http.StatusOK, code, sent)
	id := at(sent, "task.id").(string)

	_, held := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	kept, _ := json.Marshal(held)
	require.Contains(t, string(kept), "env.txt", "the task kept no history to look in")
	assert.NotContains(t, string(kept), secret)
	assert.NotContains(t, string(kept), base64.StdEncoding.EncodeToString([]byte("token="+secret)))
}

// "i want to be able to make it stop"
// "why is an a2a message more importabt than a human message"
// A person stops the Node Agent's turn as a canceled Task does: agent stop
// interrupts it, and nothing let it answer.
func TestAPersonStopsTheNodeAgentsTurn(t *testing.T) {
	held := filepath.Join(t.TempDir(), "held")
	require.NoError(t, os.WriteFile(held, nil, 0o600))
	srv, tokens, _ := nodeAgentOverA2A(t, "")
	// A stand-in that, as Claude Code does, ends on an interrupt: a shell
	// waiting on a child of its own goes on after one only it was sent.
	srv.harnessBinaries.mu.Lock()
	standIn := srv.harnessBinaries.held["claude"]
	srv.harnessBinaries.mu.Unlock()
	stops := filepath.Join(filepath.Dir(standIn.path), "claude-stops")
	require.NoError(t, os.WriteFile(stops, []byte("#!/bin/sh\ntrap 'exit 130' INT\nwhile [ -f '"+held+"' ]; do sleep 0.02; done\nexec '"+standIn.path+"' \"$@\"\n"), 0o755))
	srv.holdHarness("claude", &harnessHeld{fetched: standIn.fetched, path: stops})

	// Nothing is running: there is nothing to stop.
	r := asBearer(http.MethodPost, "/api/agent/stop", tokens[auth.LevelRoot])
	r.Body = io.NopCloser(strings.NewReader(`{"harness":"claude"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	onThePersonsWord(srv.served).ServeHTTP(w, r)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// A turn that would run until its stand-in is let go.
	_, sent := a2aAsked(t, srv, http.MethodPost, "/a2a/message:send", saidToTheNode("count to a million", `{"returnImmediately": true}`), tokens[auth.LevelRoot])
	id := at(sent, "task.id").(string)
	require.Eventually(t, func() bool {
		going := srv.nodeAgent.in(srv.claudeHarness()).answering.Load()
		return going != nil && going.stream != ""
	}, 10*time.Second, 20*time.Millisecond)

	r = asBearer(http.MethodPost, "/api/agent/stop", tokens[auth.LevelRoot])
	r.Body = io.NopCloser(strings.NewReader(`{"harness":"claude"}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	onThePersonsWord(srv.served).ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// The turn stopped while the stand-in was still held.
	require.Eventually(t, func() bool { return srv.nodeAgent.in(srv.claudeHarness()).answering.Load() == nil }, 10*time.Second, 20*time.Millisecond)
	assert.FileExists(t, held)
	_, got := a2aAsked(t, srv, http.MethodGet, "/a2a/tasks/"+id, "", tokens[auth.LevelRoot])
	assert.NotEqual(t, "TASK_STATE_COMPLETED", at(got, "status.state"), "a stopped turn answered")
}
