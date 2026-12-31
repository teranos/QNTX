package server

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/claudecode"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "Phases 6 is really like the North Star here"
//
// 「[Opus 5.5] The node's agents changed when what herdr here says of them changed, and」
// 「[Opus 5.5] only then: a terminal that is no agent's session is not one of them.」
func TestTheAgentsChangeAsHerdrHereSaysThem(t *testing.T) {
	working := []herdr.Terminal{
		{Name: "a-shell", State: "live"},
		{Name: "qntx-0b3c", State: "live", StatusMS: 1798761600000,
			Labels: map[string]string{claudecode.SessionLabel: "0b3c", claudecode.HomeLabel: "/var/lib/qntx-agents/agents/clean/claude-opus-5-5"},
			Status: &herdr.Status{State: "working"}},
	}
	before := agentsSaid(working, nil)

	working[0].State = "finished"
	assert.Equal(t, before, agentsSaid(working, nil), "a shell that ended is no agent's change")

	working[1].Status, working[1].StatusMS = &herdr.Status{State: "blocked", Kind: "permission", Msg: "Bash"}, 1798761660000
	blocked := agentsSaid(working, nil)
	assert.NotEqual(t, before, blocked, "an agent that waits on a person is a change")

	working[1].Status = &herdr.Status{State: "done"}
	assert.NotEqual(t, blocked, agentsSaid(working, nil), "an agent that finished its turn is a change")

	lost := agentsSaid(nil, errors.New("the core said nothing for 45s, not even its heartbeat"))
	assert.NotEqual(t, agentsSaid(nil, nil), lost, "a core that is lost is a change")
	assert.Contains(t, lost, "not even its heartbeat")
}

// 「[Opus 5.5] A peer heard to say its agents changed is said with when, and one not heard」
// 「[Opus 5.5] to is said with nothing.」
func TestWhenAPeersAgentsChangedIsKept(t *testing.T) {
	s := &QNTXServer{}
	assert.Empty(t, s.agentsChangedAt("did:key:z6MkK"))

	s.heardAgentsChanged("did:key:z6MkK", 3)
	at, err := time.Parse(time.RFC3339, s.agentsChangedAt("did:key:z6MkK"))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), at, 2*time.Second)
	assert.Empty(t, s.agentsChangedAt("did:key:z6MkL"), "each node is kept by its own did")
}

// 「[Opus 5.5] What herdr everywhere says of a peer holds when this node last heard it say」
// 「[Opus 5.5] its agents changed, whether or not it answered now; of this node, never.」
func TestEverywhereSaysWhenAPeersAgentsChanged(t *testing.T) {
	for _, c := range []struct {
		name    string
		answers http.HandlerFunc
		heard   bool
	}{
		{"answered", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"node":"k.example","heard":true,"cores":[],"agents":[]}`))
		}, true},
		{"not answered", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "404 page not found", http.StatusNotFound)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, ask, kDID := nodeWithK(t, c.answers)
			nodes := func() []nodeAgents {
				w := ask(herdrEverywherePath)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				var everywhere struct {
					Nodes []nodeAgents `json:"nodes"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &everywhere), w.Body.String())
				require.Len(t, everywhere.Nodes, 2, w.Body.String())
				return everywhere.Nodes
			}

			assert.Empty(t, nodes()[1].Changed, "K was not heard to change yet")
			srv.heardAgentsChanged(kDID, 1)
			now := nodes()
			assert.Empty(t, now[0].Changed, "this node is read, not heard")
			assert.Equal(t, c.heard, now[1].Heard)
			assert.NotEmpty(t, now[1].Changed)
		})
	}
}

// 「[Opus 5.5] nodeWithK is a node with one peer, K, answered by answers: the node, how」
// 「[Opus 5.5] ROOT asks it, and K's did.」
func nodeWithK(t *testing.T, answers http.HandlerFunc) (*QNTXServer, func(path string) *httptest.ResponseRecorder, string) {
	t.Helper()
	k := httptest.NewServer(answers)
	t.Cleanup(k.Close)
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 43))
	did := access.EncodeDIDKey(key.Public().(ed25519.PublicKey))

	namedNode(t)
	srv, tokens := pluginServingServer(t, "fake")
	keyedNode(srv)
	require.NoError(t, srv.authHandler.DeclarePeer("K", did, []string{groundNamespace}, k.URL, k.URL))
	return srv, func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, asBearer(http.MethodGet, path, tokens[auth.LevelRoot]))
		return w
	}, did
}
