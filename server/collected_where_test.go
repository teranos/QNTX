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

// 「[Opus 5.5] layeAsked is one thing the node asked laye for a person: where, signed how, and」
// 「[Opus 5.5] what it sent.」
type layeAsked struct {
	Path, Signed string
	Sent         map[string]any
}

// 「[Opus 5.5] What waits for Lamplighter at laye, as laye-said's Collected writes it, with」
// 「[Opus 5.5] what QNTX's Collected does not name.」
const layeWaitsForLamplighter = `{"to":"Lamplighter","did":"did:key:z6MkLamp","model":"opus","waits":"1h0m0s","due":"2030-01-01T08:00:00Z","held_until":"","delivered":"","waiting":[{"from":"a connector","says":"how long has the box been up?","at":"2029-12-31T23:00:00Z","task":"t1","id":"x1","edited":false,"from_did":"did:key:z6MkConnector","quiet":true}],"failing_since":"","tries":0,"failure":"","person":"google:1","node":true}`

// 「[Opus 5.5] layeHolding stands a laye up for s that holds what waits for Lamplighter, answers」
// 「[Opus 5.5] what the node asks for a person, and refuses a press on what waits for Birch as」
// 「[Opus 5.5] another's.」
func layeHolding(t *testing.T, s *QNTXServer) func() []layeAsked {
	t.Helper()
	var mu sync.Mutex
	var asked []layeAsked
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, collectedForPath) {
			http.NotFound(w, r)
			return
		}
		var sent map[string]any
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		asked = append(asked, layeAsked{Path: r.URL.Path, Signed: r.Header.Get("Authorization"), Sent: sent})
		mu.Unlock()
		switch {
		case r.URL.Path == collectedForPath:
			_, _ = io.WriteString(w, `{"collected":[`+layeWaitsForLamplighter+`,{"to":"Birch","did":"did:key:z6Mkbirch","model":"","waits":"","due":"","held_until":"","delivered":"","waiting":[{"from":"Alder","says":"hi","at":"","task":"","id":"b1","edited":false,"from_did":""}],"failing_since":"","tries":0,"failure":""}]}`)
		case sent["did"] == "did:key:z6Mkbirch":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"title":"what waits for did:key:z6Mkbirch is not google:1's to act on"}`)
		default:
			_, _ = io.WriteString(w, layeWaitsForLamplighter)
		}
	}))
	t.Cleanup(laye.Close)
	s.deps.cfg.Laye.Origin = laye.URL
	return func() []layeAsked {
		mu.Lock()
		defer mu.Unlock()
		return append([]layeAsked(nil), asked...)
	}
}

// 「[Opus 5.5] On a node that names a laye, laye holds what is collected, and a person the node」
// 「[Opus 5.5] admitted holds the node's session, which laye does not read. What waits for them,」
// 「[Opus 5.5] and their presses on it, are asked of laye by the node, signed as itself, naming」
// 「[Opus 5.5] the route they came in by. The node's own collection is not asked.」
func TestOnANodeThatNamesALayeWhatWaitsForAPersonIsAskedOfLaye(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")
	asked := layeHolding(t, srv)

	got, refused := askCollected(t, srv, asAPerson(), "list", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
	require.Len(t, got.GetCollected(), 2)
	lamp := got.GetCollected()[1]
	assert.Equal(t, "Lamplighter", lamp.GetTo())
	assert.Equal(t, "did:key:z6MkLamp", lamp.GetDid())
	assert.Equal(t, "2030-01-01T08:00:00Z", lamp.GetDue())
	require.Len(t, lamp.GetWaiting(), 1)
	assert.Equal(t, "how long has the box been up?", lamp.GetWaiting()[0].GetSays())
	assert.Equal(t, "did:key:z6MkConnector", lamp.GetWaiting()[0].GetFromDid())
	assert.Equal(t, "x1", lamp.GetWaiting()[0].GetId())
	require.Len(t, asked(), 1)
	assert.Equal(t, collectedForPath, asked()[0].Path)
	assert.True(t, strings.HasPrefix(asked()[0].Signed, "Signed "), "the node did not sign as itself: %q", asked()[0].Signed)
	assert.Equal(t, map[string]any{"person": rootAccount}, asked()[0].Sent)

	for _, press := range []struct {
		name string
		sent sigil.Sent
		laye map[string]any
	}{
		{"release", sigil.Sent{"to": "Lamplighter", "ids": "x1", "says": "go"}, map[string]any{"ids": []any{"x1"}, "says": "go"}},
		{"hold", sigil.Sent{"to": "lamplighter", "until": "2030-01-02T00:00:00Z"}, map[string]any{"until": "2030-01-02T00:00:00Z"}},
		{"edit", sigil.Sent{"to": "did:key:z6MkLamp", "id": "x1", "says": "and the disk?"}, map[string]any{"id": "x1", "says": "and the disk?"}},
		{"later", sigil.Sent{"to": "Lamplighter"}, map[string]any{}},
		{"cancel", sigil.Sent{"to": "Lamplighter", "id": "x1"}, map[string]any{"id": "x1"}},
	} {
		before := len(asked())
		got, refused := askCollected(t, srv, asAPerson(), press.name, press.sent)
		require.Nil(t, refused, "%s: %s", press.name, refused.GetSays())
		assert.NotEmpty(t, got.GetCollected(), press.name)
		pressed := asked()[before:]
		var at *layeAsked
		for i := range pressed {
			if pressed[i].Path == collectedForPath+"/"+press.name {
				at = &pressed[i]
			}
		}
		require.NotNil(t, at, "%s was not pressed at laye: %v", press.name, pressed)
		want := map[string]any{"person": rootAccount, "did": "did:key:z6MkLamp"}
		for k, v := range press.laye {
			want[k] = v
		}
		assert.Equal(t, want, at.Sent, press.name)
	}

	// 「[Opus 5.5] What laye refuses is refused, in laye's words.」
	_, refused = askCollected(t, srv, asAPerson(), "later", sigil.Sent{"to": "Birch"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotAllowed, refused.GetWhy())
	assert.Contains(t, refused.GetSays(), "is not google:1's to act on")

	// 「[Opus 5.5] ids that name nothing are no way to say everything, as at the node: laye is not」
	// 「[Opus 5.5] asked to release all of it.」
	before := len(asked())
	_, refused = askCollected(t, srv, asAPerson(), "release", sigil.Sent{"to": "Lamplighter", "ids": ","})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.Invalid, refused.GetWhy())
	assert.Equal(t, "ids", refused.GetParam())
	for _, one := range asked()[before:] {
		assert.Equal(t, collectedForPath, one.Path, "a release naming nothing reached laye as one of everything")
	}

	// 「[Opus 5.5] A name nothing waits under is not pressed.」
	before = len(asked())
	_, refused = askCollected(t, srv, asAPerson(), "later", sigil.Sent{"to": "Nobody"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.GetWhy())
	for _, one := range asked()[before:] {
		assert.Equal(t, collectedForPath, one.Path, "a press on nothing reached laye")
	}

	// 「[Opus 5.5] A press is a person's: an agent's asks laye nothing.」
	before = len(asked())
	agent := auth.WithAdmission(context.Background(), auth.Admitted(auth.LevelRoot, "garden"))
	_, refused = srv.collectedSignum().Answers["later"](agent, sigil.Sent{"to": "Lamplighter"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotAllowed, refused.GetWhy())
	assert.Len(t, asked(), before, "an agent's press reached laye")
}

// "/api/collected/release: HTTP 500 laye answered /laye/collected/for/release 429 Too Many Requests: error code: 1015"
//
// 「[Opus 5.5] Every chat that looks at what is collected is shown what laye last showed」
// 「[Opus 5.5] within five seconds, so laye is asked once for all of them; and a laye that said」
// 「[Opus 5.5] too many requests is not asked again until its wait is over.」
func TestLayeIsAskedOnceForEveryoneWhoLooksAndNotWhileItSaysTooMany(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")
	var mu sync.Mutex
	asked, tooMany := 0, false
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if tooMany {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "error code: 1015")
			return
		}
		_, _ = io.WriteString(w, `{"collected":[`+layeWaitsForLamplighter+`]}`)
	}))
	t.Cleanup(laye.Close)
	srv.deps.cfg.Laye.Origin = laye.URL
	count := func() int { mu.Lock(); defer mu.Unlock(); return asked }

	for range 3 {
		got, refused := askCollected(t, srv, asAPerson(), "list", sigil.Sent{})
		require.Nil(t, refused, refused.GetSays())
		require.Len(t, got.GetCollected(), 1)
	}
	assert.Equal(t, 1, count(), "three looks within five seconds asked laye more than once")

	mu.Lock()
	tooMany = true
	mu.Unlock()
	held := srv.laye.at(laye.URL)
	held.mu.Lock()
	held.shown = nil
	held.mu.Unlock()
	_, refused := askCollected(t, srv, asAPerson(), "list", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "429 Too Many Requests: error code: 1015")
	assert.Contains(t, refused.GetSays(), "laye is not asked again until")
	before := count()
	_, refused = askCollected(t, srv, asAPerson(), "release", sigil.Sent{"to": "Lamplighter"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "laye said this node asks too many requests")
	assert.Equal(t, before, count(), "laye was asked while it said too many requests")
}

// 「[Opus 5.5] A collection the node could not read is said, not answered as one where nothing waits.」
func TestACollectionTheNodeCouldNotReadIsNotNothingWaiting(t *testing.T) {
	t.Setenv("HOME", "")
	s := &QNTXServer{deps: &serverDependencies{cfg: &appcfg.Config{}}}
	got, refused := s.collectedList(asAPerson(), sigil.Sent{})
	require.NotNil(t, refused, "collected list answered %v for a collection it could not read", got)
	assert.Equal(t, sigil.Failed, refused.GetWhy())
}
