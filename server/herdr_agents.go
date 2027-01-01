package server

// "Phases 6 is really like the North Star here"
//
// "But agents reach each other already, using laye, and I want to stay in
// control of all communications"
//
// "1:OK, 2:OK, 3:OK, 4:AGREED_BUT_THIS_IS_BIGGER, 5:OK, 6:OK_BUT_NOT_YOURS"
//
// 「[Opus 5.5] Every node says which agents run in its herdr cores, behind its own gate」
// 「[Opus 5.5] (herdr here). One node shows them all (herdr everywhere): it asks each peer」
// 「[Opus 5.5] for what that peer says of itself, as the person asking, over NATS where it」
// 「[Opus 5.5] can, and the peer's gate decides. Nothing here reaches another machine's」
// 「[Opus 5.5] core, and nothing here carries a word to an agent.」

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/claudecode"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

const (
	herdrHerePath       = "/api/herdr/here"
	herdrEverywherePath = "/api/herdr/everywhere"

	// 「[Opus 5.5] The cores a node keeps: root's holds the Node Agent, the agents' every」
	// 「[Opus 5.5] other agent (herdr phase 3).」
	coreOfRoot   = "root"
	coreOfAgents = "agents"

	// 「[Opus 5.5] heardSaidMost is how much of what a peer answered instead is said again.」
	heardSaidMost = 300
)

// 「[Opus 5.5] agentHere is one agent's session in a core of a node.」
type agentHere struct {
	// 「[Opus 5.5] Who is the agent in words, and Namespace, Element and Model what its」
	// 「[Opus 5.5] home says it is.」
	Who       string `json:"who"`
	Namespace string `json:"namespace,omitempty"`
	Element   string `json:"element,omitempty"`
	Model     string `json:"model,omitempty"`
	Core      string `json:"core"`
	Terminal  string `json:"terminal"`
	Session   string `json:"session"`
	// 「[Opus 5.5] State is the terminal's: live or finished. Status is what herdr-core」
	// 「[Opus 5.5] says of the program in it: idle, working, done, blocked or error.」
	State  string `json:"state"`
	Status string `json:"status,omitempty"`
	// 「[Opus 5.5] Waits is what it waits on a person for, while it is blocked.」
	Waits string `json:"waits,omitempty"`
	// 「[Opus 5.5] Since is when herdr-core last said its status changed, and SinceMS the same」
	// 「[Opus 5.5] as a press on it names it (HandleSessionAnswer).」
	Since   string `json:"since,omitempty"`
	SinceMS int64  `json:"since_ms,omitempty"`
}

// 「[Opus 5.5] coreHere is one core a node keeps, and whether it was heard.」
type coreHere struct {
	Core    string `json:"core"`
	Heard   bool   `json:"heard"`
	Unheard string `json:"unheard,omitempty"`
}

// 「[Opus 5.5] nodeAgents is what one node says runs in its cores. A node that was not」
// 「[Opus 5.5] heard says so, with why, and is never an empty list.」
type nodeAgents struct {
	Node    string `json:"node"`
	Heard   bool   `json:"heard"`
	Unheard string `json:"unheard,omitempty"`
	// 「[Opus 5.5] Changed is when this node last heard a peer say on NATS that its」
	// 「[Opus 5.5] agents changed (herdr_changed.go): empty for this node itself, and for」
	// 「[Opus 5.5] a peer not heard to since this node started.」
	Changed string      `json:"changed,omitempty"`
	Cores   []coreHere  `json:"cores"`
	Agents  []agentHere `json:"agents"`
}

func (s *QNTXServer) herdrSignum() sigil.Signum {
	gives := []*protocol.Field{
		{Name: "node", Says: governance.Say("herdr-node")},
		{Name: "heard", Says: governance.Say("herdr-heard")},
		{Name: "unheard", Says: governance.Say("herdr-unheard")},
		{Name: "cores", Says: governance.Say("herdr-cores")},
		{Name: "agents", Says: governance.Say("herdr-agents")},
	}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "herdr",
			Description: governance.Say("herdr"),
			Tags:        []string{"agent", "herdr"},
			Sigils: []*protocol.Sigil{
				{
					Name:  "here",
					Does:  governance.Say("herdr-here"),
					Gives: gives,
					Http:  &protocol.Endpoint{Method: http.MethodGet, Path: herdrHerePath},
				},
				{
					Name: "everywhere",
					Does: governance.Say("herdr-everywhere"),
					Gives: []*protocol.Field{
						{Name: "nodes", Says: governance.Say("herdr-everywhere-nodes")},
					},
					Http: &protocol.Endpoint{Method: http.MethodGet, Path: herdrEverywherePath},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"here":       s.herdrHere,
			"everywhere": s.herdrEverywhere,
		},
	}
}

func (s *QNTXServer) herdrHere(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	return s.agentsHere(ctx), nil
}

func (s *QNTXServer) herdrEverywhere(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("herdr-everywhere-is-asked-through-the-gate")}
	}
	return map[string]any{"nodes": s.agentsEverywhere(ctx, admitted)}, nil
}

// 「[Opus 5.5] agentsHere is what this node says runs in its cores: each core it keeps,」
// 「[Opus 5.5] heard or not, and each agent's session in those heard.」
func (s *QNTXServer) agentsHere(ctx context.Context) nodeAgents {
	here := nodeAgents{Node: s.nodeNamed(), Heard: true, Cores: []coreHere{}, Agents: []agentHere{}}
	homes := s.agentHomes()
	for _, kept := range s.coresKept() {
		if kept.unheard != "" {
			here.Cores = append(here.Cores, coreHere{Core: kept.name, Unheard: kept.unheard})
			continue
		}
		terminals, err := terminalsOf(ctx, kept.serving)
		if err != nil {
			here.Cores = append(here.Cores, coreHere{Core: kept.name, Unheard: err.Error()})
			continue
		}
		here.Cores = append(here.Cores, coreHere{Core: kept.name, Heard: true})
		here.Agents = append(here.Agents, agentsIn(terminals, kept.name, homes)...)
	}
	return here
}

// 「[Opus 5.5] coreKept is a core this node keeps: one that serves, or why it is not heard.」
type coreKept struct {
	name    string
	serving coreFeed
	unheard string
}

// 「[Opus 5.5] coresKept is each core this node keeps. Root's is kept where the node holds」
// 「[Opus 5.5] herdr-core, the agents' where am.toml has the node keep one; one kept that」
// 「[Opus 5.5] does not serve now is said, with why.」
func (s *QNTXServer) coresKept() []coreKept {
	kept := []coreKept{}
	has := map[string]bool{}
	for _, serving := range s.coresServing() {
		name := coreOfRoot
		if serving.core.Socket != "" {
			name = coreOfAgents
		}
		has[name] = true
		kept = append(kept, coreKept{name: name, serving: serving})
	}
	if s.herdrCore != nil && !has[coreOfRoot] {
		unheard := "herdr-core has not arrived on this node yet"
		if _, arrived, err := s.herdrCore.Now(); arrived && err != nil {
			unheard = err.Error()
		}
		kept = append(kept, coreKept{name: coreOfRoot, unheard: unheard})
	}
	if s.agentsCore && !has[coreOfAgents] {
		kept = append(kept, coreKept{name: coreOfAgents, unheard: "the agents' core does not listen at " + herdr.AgentsSocket()})
	}
	return kept
}

// 「[Opus 5.5] agentHomes is where this node keeps its agents, so a terminal's home」
// 「[Opus 5.5] (claudecode.HomeLabel) says whose it is.」
type agentHomes struct {
	node       string // the Node Agent's
	elements   string // each element's agent under it, by its key
	namespaces string // each namespace's agent under it, by namespace and model
}

func (s *QNTXServer) agentHomes() agentHomes {
	homes := agentHomes{namespaces: s.agentsDir}
	if s.agentsCore {
		homes.namespaces = herdr.AgentsHomes()
	}
	if s.nodeAgent != nil {
		homes.node = s.nodeAgent.home
		homes.elements = s.elementsHome()
	} else if s.agentsCore {
		homes.elements = filepath.Join(herdr.AgentsHomes(), elementsDir)
	}
	return homes
}

// 「[Opus 5.5] of is the agent whose home is home. The Node Agent's is checked first, and」
// 「[Opus 5.5] elements before namespaces: the Node Agent's home and the elements' stand」
// 「[Opus 5.5] under where namespaces' agents are kept.」
func (h agentHomes) of(home string) agentHere {
	if home == "" {
		return agentHere{Who: "an agent whose terminal names no home yet"}
	}
	if h.node != "" && filepath.Clean(home) == filepath.Clean(h.node) {
		return agentHere{Who: "the Node Agent"}
	}
	if rest, under := homeUnder(h.elements, home); under {
		element := strings.Split(rest, "/")[0]
		return agentHere{Who: "the agent of element " + element, Element: element}
	}
	if rest, under := homeUnder(h.namespaces, home); under {
		parts := strings.Split(rest, "/")
		agent := agentHere{Who: "the agent of namespace " + parts[0], Namespace: parts[0]}
		if len(parts) > 1 {
			agent.Model = parts[1]
		}
		return agent
	}
	return agentHere{Who: "an agent at " + home}
}

// 「[Opus 5.5] homeUnder is what path is under dir, when it is.」
func homeUnder(dir, path string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rest, err := filepath.Rel(dir, path)
	if err != nil || rest == "." || rest == ".." || strings.HasPrefix(rest, "../") {
		return "", false
	}
	return filepath.ToSlash(rest), true
}

// 「[Opus 5.5] agentsIn is each agent's session among terminals of one core: a terminal」
// 「[Opus 5.5] the node started for an agent keeps its session (claudecode.SessionLabel).」
func agentsIn(terminals []herdr.Terminal, core string, homes agentHomes) []agentHere {
	agents := []agentHere{}
	for _, t := range terminals {
		session := t.Labels[claudecode.SessionLabel]
		if session == "" {
			continue
		}
		agent := homes.of(t.Labels[claudecode.HomeLabel])
		agent.Core, agent.Terminal, agent.Session, agent.State = core, t.Name, session, t.State
		if t.Status != nil {
			agent.Status = t.Status.State
			if t.Blocked() {
				agent.Waits = sessionSays(t)
			}
		}
		if t.StatusMS > 0 {
			agent.Since, agent.SinceMS = time.UnixMilli(t.StatusMS).UTC().Format(time.RFC3339), t.StatusMS
		}
		agents = append(agents, agent)
	}
	return agents
}

// 「[Opus 5.5] agentsEverywhere is what this node says runs in its cores, and what each」
// 「[Opus 5.5] peer says of its own, asked as the person admitted here. A peer that was」
// 「[Opus 5.5] not heard is said, with why.」
func (s *QNTXServer) agentsEverywhere(ctx context.Context, admitted auth.Admission) []nodeAgents {
	everywhere := []nodeAgents{s.agentsHere(ctx)}
	if s.authHandler == nil {
		return everywhere
	}
	answered := map[string]auth.PeerAnswer{}
	for _, answer := range s.authHandler.AskPeers(ctx, admitted, herdrHerePath) {
		answered[answer.Name] = answer
	}
	for _, peer := range s.authHandler.Peers() {
		answer, asked := answered[peer.Label]
		heard := heardFrom(peer.Label, answer, asked)
		heard.Changed = s.agentsChangedAt(peer.DID)
		everywhere = append(everywhere, heard)
	}
	return everywhere
}

// 「[Opus 5.5] heardFrom is what the peer named name said of its cores, as this node names」
// 「[Opus 5.5] it, or why it was not heard.」
func heardFrom(name string, answer auth.PeerAnswer, asked bool) nodeAgents {
	unheard := nodeAgents{Node: name, Cores: []coreHere{}, Agents: []agentHere{}}
	switch {
	case !asked:
		unheard.Unheard = "it is away: it holds no presence, so it was not asked"
	case answer.Err != nil:
		unheard.Unheard = answer.Err.Error()
	case answer.Status != http.StatusOK:
		said := strings.TrimSpace(string(answer.Body))
		if cut := []rune(said); len(cut) > heardSaidMost {
			said = string(cut[:heardSaidMost]) + "…"
		}
		unheard.Unheard = "it answered " + strconv.Itoa(answer.Status) + ": " + said
	default:
		var heard nodeAgents
		if err := json.Unmarshal(answer.Body, &heard); err != nil {
			unheard.Unheard = errors.Wrap(err, "what it answered did not read").Error()
			return unheard
		}
		heard.Node = name
		if heard.Cores == nil {
			heard.Cores = []coreHere{}
		}
		if heard.Agents == nil {
			heard.Agents = []agentHere{}
		}
		return heard
	}
	return unheard
}
