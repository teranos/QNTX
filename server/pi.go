package server

import (
	"context"
	"fmt"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"
	a2apb "github.com/a2aproject/a2a-go/v2/a2apb/v1"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/effort"
	"github.com/teranos/QNTX/internal/named"
	"github.com/teranos/QNTX/internal/pi"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	harnesswire "github.com/teranos/QNTX/plugin/harness"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/protobuf/proto"
)

// The Node Agent in Pi, its other harness (ADR-048).
// "NOT BE ENTIRELY DEPENDENT ON ONE HARNESS"

// piGatewayProvider is what Pi calls the node's gateway among its providers.
const piGatewayProvider = "qntx"

// piHarness is the Node Agent in Pi.
func (s *QNTXServer) piHarness() *harness {
	named := func() appcfg.PiConfig { return s.deps.cfg.Agent.Root.Pi }
	return &harness{
		name: "pi", called: "Pi", file: piSessionFile,
		named:    func() bool { return named().Named() },
		absent:   s.thereIsNoPi,
		fetching: "Pi is still being built",
		spec:     func() agentSpec { return agentSpec{} },
		part: func(_ context.Context, _ sigil.Sent, agent *rootAgent, _ agentSpec) (aTurn, *protocol.Refusal) {
			return s.piPart(named(), agent), nil
		},
		am: func(is agentIn, _ *rootAgent, _ agentSpec) proto.Message {
			pin := named()
			return &protocol.PiAm{
				Did: is.did, Model: pin.Model, Thinking: effort.Node, Gateway: pin.Gateway,
				Session: is.session, Answering: is.answering, Pi: is.path, PiVersion: pi.PinnedVersion, NotReady: is.notReady,
			}
		},
	}
}

// thereIsNoPi is why the Node Agent cannot be spoken to in Pi on this node.
func (s *QNTXServer) thereIsNoPi() *protocol.Refusal {
	if s.nodeAgent == nil {
		return s.thereIsNoNodeAgent()
	}
	if !s.deps.cfg.Agent.Root.Pi.Named() {
		return &protocol.Refusal{Why: sigil.NotFound, Says: "this node's am.toml names no Pi for the Node Agent ([agent.root.pi]), so it does not run in Pi"}
	}
	return piIsOff()
}

// piIsOff is why no agent runs in Pi: no plugin on the node runs it (ADR-059).
func piIsOff() *protocol.Refusal {
	return &protocol.Refusal{Why: sigil.Failed, Says: "no plugin on this node runs Pi, so no agent runs in it, the Node Agent nor a namespace's: a plugin named pi runs it by declaring harness_provider"}
}

// piPart is Pi's part of one turn of the Node Agent.
func (s *QNTXServer) piPart(named appcfg.PiConfig, agent *rootAgent) aTurn {
	return s.piTurn(effort.Node, func(binary, session, says string, env []string) pi.Said {
		return s.piSaid(agent, named, binary, session, says, env)
	})
}

// piTurn is Pi's part of one turn, run as said gives it.
func (s *QNTXServer) piTurn(thinking string, said func(binary, session, says string, env []string) pi.Said) aTurn {
	// Pi is the pi plugin's to run (ADR-059): the turn is said to it over
	// A2A, and the binary is the plugin's own to name.
	var backend a2apb.A2AServiceClient
	return aTurn{
		effort: effort.Floor(thinking), withoutGround: true,
		ready: func(_ context.Context, _ string, kept bool) (bool, *protocol.Refusal) {
			held, runs := s.harnessBackend(agentLinePi)
			if !runs {
				return false, piIsOff()
			}
			backend = held
			return kept, nil
		},
		run: func(t turnRun) (proto.Message, error) {
			var answer pi.Answer
			handed := said("", t.session, "", t.env)
			t.governs(governance{told: handed.System, limits: [][2]string{{"tools", fmt.Sprint(handed.Tools)}, {"model", handed.Model}, {"effort", handed.Thinking}}})
			ended, err := saidInBackend(s.ctx, backend, t.says, handed, func(event a2asdk.Event) error {
				var record pi.Event
				carries, err := harnesswire.PrintedIn(event, &record)
				if carries && err == nil {
					t.write(t.writes.rowsOfPi(record, t.now()))
				}
				return err
			})
			if err == nil {
				_, err = harnesswire.AnswerIn(ended, &answer)
			}
			if err != nil {
				t.write(t.writes.rowsOfPi(pi.Event{Type: "message_end", Message: &pi.Message{Role: "assistant", StopReason: "error", ErrorMessage: err.Error()}}, t.now()))
				return nil, err
			}
			return &protocol.PiSaid{
				Answer: answer.Text, IsError: answer.IsError, Stop: answer.Stop,
				Session: t.session, Model: answer.Model, PiVersion: pi.PinnedVersion,
				CostUsd: answer.CostUSD, TookMs: float64(answer.Took.Milliseconds()), Unwritten: t.unwritten(),
			}, nil
		},
	}
}

// piSaid is how one turn is run in Pi: the node's MCP and its gateway, each
// reached at the agent's own door. Pi names a key for its provider, and is
// handed the agent's DID, which is no secret: the door admits the agent, not
// what it presents.
func (s *QNTXServer) piSaid(agent *rootAgent, named appcfg.PiConfig, binary, session, says string, env []string) pi.Said {
	said := pi.Said{
		Binary: binary, Home: agent.home, Session: session, Says: says,
		Model: piGatewayProvider + "/" + named.Model, Thinking: effort.Node,
		System: agent.isSaidToBe(), Env: env, Tools: pi.PisOwnTools,
	}
	if reach := s.reachOf(agent); reach != "" {
		said.MCP = s.piMCP(agent, reach)
		said.Provider = &pi.Provider{
			Name: piGatewayProvider, BaseURL: reach + "/api/" + named.Gateway + "/v1",
			Key: agent.did, Models: []string{named.Model},
		}
	}
	return said
}

// piMCP is the node's MCP as an agent in Pi reaches it, at own: its door.
//
// "THE NODE'S MCP NEEDS"
//
// 「[Opus 5.5] A node agent is given each MCP server the node consumes beside it.」
func (s *QNTXServer) piMCP(agent *rootAgent, own string) []pi.MCPServer {
	servers := []pi.MCPServer{{Name: nodeAgentMCP, URL: own + "/mcp"}}
	for _, consumed := range s.consumedForAgent(agent, own) {
		servers = append(servers, pi.MCPServer{Name: consumed.Name, URL: consumed.URL})
	}
	return servers
}

// namespacePiPart is Pi's part of one turn of a namespace's agent: its model
// calls made at its provider on the namespace's key of that name, handed to
// the process and offered to no model (ADR-051).
func (s *QNTXServer) namespacePiPart(held aPiAgentHeld) (aTurn, *protocol.Refusal) {
	agent, line := held.agent, held.line
	variable, known := piProviders[line.provider]
	if !known {
		return aTurn{}, &protocol.Refusal{Why: sigil.Failed, Says: "the agent of " + agent.namespace + " in Pi names provider " + line.provider + ", which is none Pi is run at"}
	}
	own, err := named.TextOf("the door where the agent of "+agent.namespace+" reaches its MCP,", s.reachOf(agent))
	if err != nil {
		return aTurn{}, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	key, err := s.keyValue(agent.namespace, line.provider)
	if err != nil {
		return aTurn{}, &protocol.Refusal{Why: sigil.Failed, Says: "the agent of " + agent.namespace + " in Pi makes its model calls on the namespace's " + line.provider + " key: " + err.Error()}
	}
	return s.piTurn(line.thinking, func(binary, session, says string, env []string) pi.Said {
		return pi.Said{
			Binary: binary, Home: agent.home, Session: session, Says: says,
			Model: line.provider + "/" + line.model, Thinking: effort.Floor(line.thinking),
			System: agent.isSaidToBe(), MCP: s.piMCP(agent, own.String()),
			Env: append(env, variable+"="+key),
			// Pi asks before no tool call and has no sandbox (ADR-048), so a
			// namespace's agent runs none of Pi's own tools: the node's MCP
			// alone.
			Tools: pi.NoneOfPisOwn,
		}
	}), nil
}
