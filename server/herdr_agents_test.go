package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/claudecode"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "Phases 6 is really like the North Star here"
//
// 「[Opus 5.5] Every agent on every node in one answer: K is asked what it says of itself,」
// 「[Opus 5.5] as the person asking, and what it said stands beside this node's own.」
func TestTheAgentsOfEveryNodeAreOneAnswer(t *testing.T) {
	ask, asked := vaultsNode(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"node":"k.example","heard":true,"cores":[{"core":"agents","heard":true}],` +
			`"agents":[{"who":"the agent of namespace ground","namespace":"ground","model":"claude-opus-5-5","core":"agents",` +
			`"terminal":"qntx-maria","session":"0b3c","state":"live","status":"blocked","waits":"permission: Bash"}]}`))
	})
	w := ask(herdrEverywherePath)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var everywhere struct {
		Nodes []nodeAgents `json:"nodes"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &everywhere), w.Body.String())
	require.Len(t, everywhere.Nodes, 2, w.Body.String())

	here := everywhere.Nodes[0]
	assert.True(t, here.Heard, "this node is heard first")
	assert.NotNil(t, here.Agents, "a node with no agents says none, not null")

	k := everywhere.Nodes[1]
	assert.Equal(t, "K", k.Node, "a peer is named as this node names it")
	assert.True(t, k.Heard)
	require.Len(t, k.Agents, 1)
	assert.Equal(t, "ground", k.Agents[0].Namespace)
	assert.Equal(t, "blocked", k.Agents[0].Status)
	assert.Equal(t, "permission: Bash", k.Agents[0].Waits)

	require.Len(t, *asked, 1)
	assert.Equal(t, herdrHerePath, (*asked)[0].Path, "K is asked what it says of itself, and nothing else")
	assert.Equal(t, url.Values{}, (*asked)[0].Query())
}

// 「[Opus 5.5] A peer that does not answer is said, with what it answered, and is never a」
// 「[Opus 5.5] node with no agents.」
func TestAPeerNotHeardIsSaidWithWhy(t *testing.T) {
	ask, _ := vaultsNode(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "404 page not found", http.StatusNotFound)
	})
	w := ask(herdrEverywherePath)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var everywhere struct {
		Nodes []nodeAgents `json:"nodes"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &everywhere), w.Body.String())
	require.Len(t, everywhere.Nodes, 2, w.Body.String())
	k := everywhere.Nodes[1]
	assert.False(t, k.Heard)
	assert.Equal(t, "it answered 404: 404 page not found", k.Unheard)
	assert.Empty(t, k.Agents)
}

func TestWhyAPeerWasNotHeard(t *testing.T) {
	for _, c := range []struct {
		name    string
		answer  auth.PeerAnswer
		asked   bool
		unheard string
	}{
		{"away", auth.PeerAnswer{}, false, "it is away: it holds no presence, so it was not asked"},
		{"failed", auth.PeerAnswer{Err: errors.New("K did not answer: context deadline exceeded")}, true, "K did not answer: context deadline exceeded"},
		{"refused", auth.PeerAnswer{Status: http.StatusUnauthorized, Body: []byte("not carried\n")}, true, "it answered 401: not carried"},
	} {
		t.Run(c.name, func(t *testing.T) {
			heard := heardFrom("K", c.answer, c.asked)
			assert.Equal(t, "K", heard.Node)
			assert.False(t, heard.Heard)
			assert.Equal(t, c.unheard, heard.Unheard)
			assert.NotNil(t, heard.Agents)
			assert.NotNil(t, heard.Cores)
		})
	}
	unread := heardFrom("K", auth.PeerAnswer{Status: http.StatusOK, Body: []byte("<html>")}, true)
	assert.False(t, unread.Heard)
	assert.Contains(t, unread.Unheard, "what it answered did not read")
}

// 「[Opus 5.5] A terminal says whose it is by its agent's home, wherever the node keeps」
// 「[Opus 5.5] agents: in root's home, or in the agents' core's.」
func TestATerminalSaysWhoseAgentItIs(t *testing.T) {
	for _, homes := range []agentHomes{
		{node: "/root/.qntx/agents/root", elements: "/root/.qntx/agents/root/elements", namespaces: "/root/.qntx/agents"},
		{node: "/root/.qntx/agents/root", elements: "/var/lib/qntx-agents/agents/elements", namespaces: "/var/lib/qntx-agents/agents"},
	} {
		assert.Equal(t, agentHere{Who: "the Node Agent"}, homes.of("/root/.qntx/agents/root"))
		assert.Equal(t, agentHere{Who: "the agent of element 7f3a", Element: "7f3a"}, homes.of(homes.elements+"/7f3a"))
		assert.Equal(t, agentHere{Who: "the agent of namespace clean", Namespace: "clean", Model: "claude-opus-5-5"},
			homes.of(homes.namespaces+"/clean/claude-opus-5-5"))
		assert.Equal(t, agentHere{Who: "an agent whose terminal names no home yet"}, homes.of(""))
		assert.Equal(t, agentHere{Who: "an agent at /srv/elsewhere"}, homes.of("/srv/elsewhere"))
	}
}

// 「[Opus 5.5] Only a terminal the node started for an agent is an agent's session, and」
// 「[Opus 5.5] one that waits on a person says what for.」
func TestOnlyAnAgentsSessionIsListed(t *testing.T) {
	homes := agentHomes{node: "/root/.qntx/agents/root", namespaces: "/var/lib/qntx-agents/agents"}
	agents := agentsIn([]herdr.Terminal{
		{Name: "a-shell", State: "live"},
		{Name: "qntx-0b3c", State: "live", StatusMS: 1798761600000,
			Labels: map[string]string{claudecode.SessionLabel: "0b3c", claudecode.HomeLabel: "/var/lib/qntx-agents/agents/clean/claude-opus-5-5"},
			Status: &herdr.Status{State: "blocked", Kind: "permission", Msg: "Bash"}},
		{Name: "qntx-9e1d", State: "live",
			Labels: map[string]string{claudecode.SessionLabel: "9e1d", claudecode.HomeLabel: "/root/.qntx/agents/root"},
			Status: &herdr.Status{State: "working"}},
	}, coreOfAgents, homes)
	require.Len(t, agents, 2)
	assert.Equal(t, agentHere{Who: "the agent of namespace clean", Namespace: "clean", Model: "claude-opus-5-5", Core: coreOfAgents,
		Terminal: "qntx-0b3c", Session: "0b3c", State: "live", Status: "blocked", Waits: "permission: Bash", Since: "2027-01-01T00:00:00Z", SinceMS: 1798761600000}, agents[0])
	assert.Equal(t, "the Node Agent", agents[1].Who)
	assert.Equal(t, "working", agents[1].Status)
	assert.Empty(t, agents[1].Waits)
}
