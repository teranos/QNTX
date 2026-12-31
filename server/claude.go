package server

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/teranos/QNTX/ats/signing"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/claudecode"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/effort"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/internal/secretref"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/comet"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/proto"
)

// The Node Agent, as the node runs it. What it is and why is ADR-048's.

// nodeAgentPurpose is what the Node Agent's key is derived from the node's for.
const nodeAgentPurpose = "agent:root"

// nodeAgentMCP is the name the node's own MCP has to the agent.
const nodeAgentMCP = "qntx"

// rootAgent is the Node Agent this node runs: who it is, where it works, and
// the one session it continues.
type rootAgent struct {
	did    string
	signer *signing.Signer
	// door is where it reaches the node: a listener opened for it alone
	// (agent_door.go). Empty on a node with no gate to open one at.
	door string
	home string
	// 「[Opus 5.5] instructions is what the node tells its Node Agent (am.toml,」
	// 「[Opus 5.5] [agent.root] instructions): a file by its absolute path, or a note in」
	// 「[Opus 5.5] the vault by its place in it. Empty when it names none.」
	instructions string
	// 「[Opus 5.6] readNote reads a note of the vault for ROOT, who the Node Agent speaks」
	// 「[Opus 5.6] for. Nil on a node that was given no way to.」
	readNote func(ctx context.Context, note string) (string, error)
	// sessions is its session in each harness, by the harness's name.
	sessions   map[string]*inHarness
	sessionsMu sync.Mutex
	// turn holds one value while it is being spoken to, in any harness: "there
	// should be one NODE agent at a time".
	turn chan struct{}
	// signingIn is its sign-in to Claude Code begun and not finished.
	signingIn signingIn
	// 「[Opus 5.6] login is the directory its sign-in to Claude Code is kept in: the namespace's」
	// 「[Opus 5.6] for a namespace agent (loginHome), empty for one signed in under its own home.」
	login string
	// namespace is the namespace this agent stands in: system for ROOT's,
	// whose sessions are the node's own record (ADR-048).
	namespace string
	// 「[Opus 5.6] repositories is its namespace's, as the turn it is in read them. The turn holds it.」
	repositories []string
	// called is the agent as a sentence names it.
	called string
	// element is the element this agent is, for an element's agent (ADR-054); empty for the others.
	element string
	// sessionDir is where its sessions are kept under its home: elements/<element> for an element's agent, the home itself for the others.
	sessionDir string
}

// agentSpec is how an agent runs in Claude Code: am.toml's [agent.root.claude] for
// ROOT's, and the namespace's AGENT line for a namespace agent.
type agentSpec struct {
	Model, Effort, Mode string
	Allow               []string
	// TokenRef is a reference to a Claude plan token, or empty for an agent on
	// its own sign-in (claude login).
	TokenRef string
}

// 「[Fable 5.2, Opus 5.5] specOf is how am.toml says the Node Agent runs in Claude Code, at the effort」
// 「[Fable 5.2, Opus 5.5] the node gives it.」
func specOf(root appcfg.ClaudeConfig) agentSpec {
	return agentSpec{Model: root.Model, Effort: effort.Node, Mode: root.Mode, Allow: root.Allow, TokenRef: root.TokenRef}
}

// in is the agent's session in h: the one it continues.
func (a *rootAgent) in(h *harness) *inHarness {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	if a.sessions == nil {
		a.sessions = map[string]*inHarness{}
		a.turn = make(chan struct{}, 1)
	}
	held, ok := a.sessions[h.name]
	if !ok {
		held = &inHarness{file: filepath.Join(a.sessionDir, h.file), turn: a.turn}
		a.sessions[h.name] = held
	}
	return held
}

// elementsDir is where the node keeps each element's agent, beside ROOT's (ADR-054).
const elementsDir = "elements"

// inHarness is the Node Agent's session in one harness: where it is kept, and
// the turn it is in.
type inHarness struct {
	// file is where the session is kept, under the agent's home.
	file string
	// turn is the agent's: one value while it is being spoken to, in this
	// harness or another.
	turn chan struct{}
	// answering is the turn it is in, and nil between turns.
	answering atomic.Pointer[turnInSession]
}

// The file each harness's session is kept in, under the agent's home.
const (
	claudeSessionFile = "session"
	piSessionFile     = "pi-session"
)

// turnInSession is a turn going on, by the session it is in, and the stream it
// prints to once it runs: empty until then, and in a harness that prints to no
// file (Pi).
// 「[Opus 5.5] waits is what was last decided of room for the turn's agent, while it」
// 「[Opus 5.5] has no stream yet.」
type turnInSession struct{ session, stream, waits string }

// theNodeAgent is the Node Agent of the node holding this key, working in home.
func theNodeAgent(node ed25519.PrivateKey, home string) (*rootAgent, error) {
	agent, err := theAgent(node, nodeAgentPurpose, home)
	if err != nil {
		return nil, err
	}
	agent.namespace, agent.called = auth.NamespaceSystem, "the Node Agent"
	return agent, nil
}

// theAgent is an agent of the node holding this key: its own key derived from
// the node's for purpose, so it is the same DID wherever the node is rebuilt
// from its record, working in home.
func theAgent(node ed25519.PrivateKey, purpose, home string) (*rootAgent, error) {
	key, err := access.DeriveKey(node, purpose)
	if err != nil {
		return nil, err
	}
	return agentOf(key, purpose, home)
}

// 「[Fable 5.2] agentOf is the agent whose key this is, working in home.」
func agentOf(key ed25519.PrivateKey, purpose, home string) (*rootAgent, error) {
	public, isEd25519 := key.Public().(ed25519.PublicKey)
	if !isEd25519 {
		return nil, errors.Newf("the key of %s has no ed25519 public half, so the agent has no DID", purpose)
	}
	did := access.EncodeDIDKey(public)
	return &rootAgent{did: did, signer: signing.NewSigner(key, did), home: home}, nil
}

// nodeAgentHome is where a node keeps its Node Agent: its Claude Code
// configuration, its work, and the session it continues.
func nodeAgentHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "failed to resolve the home directory the Node Agent is kept under")
	}
	return filepath.Join(home, ".qntx", "agents", "root"), nil
}

// sessionIn is the session file keeps, or a new id when it keeps none yet.
func (a *rootAgent) sessionIn(file string) (id string, kept bool, err error) {
	held, err := os.ReadFile(filepath.Join(a.home, file))
	if os.IsNotExist(err) {
		return uuid.NewString(), false, nil
	}
	if err != nil {
		return "", false, errors.Wrapf(err, "the Node Agent's session in %s did not read", file)
	}
	return strings.TrimSpace(string(held)), true, nil
}

// keepIn writes id down in file as the session continued from here on.
func (a *rootAgent) keepIn(file, id string) error {
	path := filepath.Join(a.home, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Wrapf(err, "could not create %s", filepath.Dir(path))
	}
	return errors.Wrapf(os.WriteFile(path, []byte(id+"\n"), 0o600), "could not write %s", path)
}

// isSaidToBe is what the Node Agent additionally is, said to Claude Code with
// everything said to it.
func (a *rootAgent) isSaidToBe() string {
	// "THE CONVERSATION IS WITH THE ELEMENT"
	if a.element != "" {
		return governance.Together(" ", governance.Say("element-agent", "element", a.element, "did", a.did, "mcp", nodeAgentMCP), elementsAware(a.element))
	}
	if a.namespace != auth.NamespaceSystem {
		says := governance.Say("namespace-agent", "namespace", a.namespace, "did", a.did, "mcp", nodeAgentMCP)
		if len(a.repositories) == 0 {
			return says
		}
		return governance.Together(" ", says, governance.Say("namespace-repositories", "namespace", a.namespace, "repositories", strings.Join(a.repositories, ", ")))
	}
	return governance.Say("node-agent", "did", a.did, "mcp", nodeAgentMCP) + a.instructed()
}

// "the Node Agent system prompt"
// "should live with the Node repo"
// "we dont know what other people want to use QNTX for"
// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
//
// 「[Opus 5.5] instructed is what the node's own file or note tells its Node Agent, read」
// 「[Opus 5.5] at every turn so that what was written there last is what it is told. What」
// cannot be read is said to the agent, to say to whoever it answers.
//
// 「the copy on disk is a month old」: a note is read from the vault itself,
// 「[Opus 5.5] never from a copy of it.」
func (a *rootAgent) instructed() string {
	if a.instructions == "" {
		return ""
	}
	says, err := a.instructionsSay()
	if err != nil {
		return " " + governance.Say("node-agent-instructions-unread", "file", a.instructions, "error", err.Error())
	}
	return "\n\n" + governance.Together("\n\n", governance.Say("node-agent-instructions", "file", a.instructions), strings.TrimSpace(says))
}

// 「[Opus 5.5] instructionsSay is what the file, or the note, says now.」
func (a *rootAgent) instructionsSay() (string, error) {
	if filepath.IsAbs(a.instructions) {
		says, err := os.ReadFile(a.instructions)
		return string(says), err
	}
	if a.readNote == nil {
		return "", errors.Newf("%s names a note, and this node reads no vault", a.instructions)
	}
	ctx, cancel := context.WithTimeout(context.Background(), noteAskWithin)
	defer cancel()
	return a.readNote(ctx, a.instructions)
}

// claudeHarness is the Node Agent in Claude Code.
func (s *QNTXServer) claudeHarness() *harness {
	named := func() appcfg.ClaudeConfig { return s.deps.cfg.Agent.Root.Claude }
	h := &harness{
		name: "claude", called: "Claude Code", file: claudeSessionFile,
		sayTakes: []*protocol.Param{
			{Name: "permission_mode", OneOf: appcfg.PermissionModes, Says: governance.Say("claude-permission-mode")},
			// "the hardcoded list is BS": the node keeps no list of models. The name
			// goes to Claude Code, which runs the model and refuses a name it does not know.
			{Name: "model", Says: governance.Say("claude-model")},
			{Name: "in", Says: governance.Say("claude-in")},
		},
		// "Let's say that I don't like how it's putting Claude on a pedestal."
		named:    func() bool { return named().Named() },
		absent:   s.thereIsNoClaude,
		fetching: governance.Say("claude-code-is-still-being-fetched"),
		spec:     func() agentSpec { return specOf(named()) },
		part: func(ctx context.Context, sent sigil.Sent, agent *rootAgent, spec agentSpec) (aTurn, *protocol.Refusal) {
			return s.claudePart(spec, sent, agent)
		},
		am: func(is agentIn, agent *rootAgent, spec agentSpec) proto.Message {
			am := &protocol.ClaudeAm{
				Did: is.did, Model: spec.Model, Effort: effort.Floor(spec.Effort), PermissionMode: spec.Mode,
				PermissionModes: appcfg.PermissionModes, Models: []string{spec.Model}, Allow: spec.Allow,
				Session: is.session, Answering: is.answering, ClaudeCode: is.path, NotReady: is.notReady,
			}
			// 「[Opus 5.5] Asked of Claude Code itself, when the node holds one and the agent」
			// 「[Opus 5.5] runs on its own sign-in. With a plan token named a turn never asks」
			// 「[Opus 5.5] (part), so am does not either: a chat following a turn asks am」
			// 「[Opus 5.5] every two seconds, and each ask started a Claude Code of its own.」
			if binary, arrived, err := s.harnessHeldBy("claude").Now(); arrived && err == nil && spec.TokenRef == "" {
				status, err := s.claudeStatus(s.ctx, binary, agent)
				if err != nil {
					// 「[Opus 5.6] Not known is not signed out: why is said.」
					am.NotReady = "whether it is signed in to Claude Code is not known: " + err.Error()
				}
				am.SignedIn, am.AuthMethod = status.SignedIn, status.AuthMethod
			}
			return am
		},
	}
	return h
}

// spokenBy is who said it, as the node admitted them: a token by its DID, a
// person by the route they came in by. Empty on a node with no login.
func spokenBy(caller *http.Request) string {
	admitted, gated := auth.AdmissionFrom(caller.Context())
	switch {
	case !gated:
		// A turn a verified GitHub delivery started is said by the app that
		// wrote the comment; any other request without a login says nobody.
		return speakerOf(caller.Context())
	case admitted.Grant != nil:
		return admitted.Grant.DID
	case admitted.TokenDID != "":
		return admitted.TokenDID
	}
	return admitted.Identity
}

// thereIsNoNodeAgent is why this node has no Node Agent to speak to: am.toml
// names none, or the one it names did not start.
func (s *QNTXServer) thereIsNoNodeAgent() *protocol.Refusal {
	if s.noNodeAgent != nil {
		return &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-node-agent-am-toml-names-did", "error", s.noNodeAgent.Error())}
	}
	return &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("this-nodes-am-toml-names-no-node")}
}

// 「[Opus 5.5] thereIsNoClaude is why the Node Agent cannot be spoken to in
// Claude Code: there is no Node Agent, or am.toml names it in other harnesses only.」
func (s *QNTXServer) thereIsNoClaude() *protocol.Refusal {
	if s.nodeAgent == nil || !s.deps.cfg.Agent.Root.Named() {
		return s.thereIsNoNodeAgent()
	}
	return &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("this-nodes-am-toml-names-no-claude")}
}

// claudePart is Claude Code's part of one turn: run in the permission mode
// whoever speaks names, or the one am.toml gives.
func (s *QNTXServer) claudePart(named agentSpec, sent sigil.Sent, agent *rootAgent) (aTurn, *protocol.Refusal) {
	mode := sent["permission_mode"]
	if mode == "" {
		mode = named.Mode
	}
	// "would like ability to pick model as well"
	model := sent["model"]
	if model == "" {
		model = named.Model
	}
	if mode == "" {
		return aTurn{}, &protocol.Refusal{Why: sigil.Missing, Param: "permission_mode",
			Says: governance.Say("no-permission-mode-was-named-and-none", "called", agent.called)}
	}

	level := effort.Floor(named.Effort)

	var binary, plan string
	return aTurn{
		effort: level,
		ready: func(ctx context.Context, session string, kept bool) (bool, *protocol.Refusal) {
			var err error
			if binary, err = s.harnessHeldBy("claude").Path(ctx); err != nil {
				return false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-node-has-no-claude-code-to", "error", err.Error())}
			}
			// "which is for A2A agents to receive a coment first, or be known that they run under ground before they do A2A shut"
			if err := comet.Under(agent.home); err != nil {
				// 「[Opus 5.5] An agent whose ground was never built has it built now; nothing」
				// 「[Opus 5.5] else would build it, and it would be refused for ever.」
				if !comet.Building(agent.home) {
					reach := s.groundReach(agent.home)
					s.cometHandler().Builder.GroundAgent(s.ctx, agent.home, reach, s.keepGroundReaching(reach), s.logger.Named("comet").Infow)
				}
				if waited := comet.BuildEnded(ctx, agent.home); waited != nil {
					return false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("is-said-nothing-until-it-runs-under-2", "called", agent.called, "error", waited.Error(), "error2", err.Error())}
				}
				if err := comet.Under(agent.home); err != nil {
					return false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("is-said-nothing-until-it-runs-under-3", "called", agent.called, "error", err.Error())}
				}
			}
			// A repository the agent cloned since its last turn is trusted before a ritual starts in it.
			if err := comet.AgentTrust(agent.home); err != nil {
				return false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("s-work-was-not-trusted-for-the", "called", agent.called, "error", err.Error())}
			}
			// A grove checkout that arrived or changed since its ground was built is built into its
			// sand apart from this turn, which is said on what it holds now.
			reach := s.groundReach(agent.home)
			if err := s.cometHandler().Builder.PutStands(agent.home); err != nil && !comet.Building(agent.home) {
				s.logger.Named("comet").Infow("An agent is given the ground mycelia put", "home", agent.home, "because", err.Error())
				s.cometHandler().Builder.GroundAgent(s.ctx, agent.home, reach, s.keepGroundReaching(reach), s.logger.Named("comet").Infow)
			}
			if err := comet.SandStands(agent.home, reach); err != nil && !comet.Building(agent.home) {
				s.logger.Named("comet").Infow("An agent's ground is built again: its sand does not stand", "home", agent.home, "reach", reach, "because", err.Error())
				s.cometHandler().Builder.GroundAgent(s.ctx, agent.home, reach, s.keepGroundReaching(reach), s.logger.Named("comet").Infow)
			}
			if err := s.cometHandler().Builder.NodeSandStands(agent.home); err != nil && !comet.Building(agent.home) {
				s.logger.Named("comet").Infow("An agent's ground is built again: it does not hold the node's controls", "home", agent.home, "because", err.Error())
				s.cometHandler().Builder.GroundAgent(s.ctx, agent.home, reach, s.keepGroundReaching(reach), s.logger.Named("comet").Infow)
			}
			if plan, err = secretref.Resolve(ctx, named.TokenRef); err != nil {
				return false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-claude-plan-token-am-toml-names", "error", err.Error())}
			}
			if plan == "" {
				if plan, err = s.yearTokenOf(agent); err != nil {
					return false, &protocol.Refusal{Why: sigil.Failed, Says: "the sign-in of " + agent.namespace + " to Claude Code was not read: " + err.Error()}
				}
			}
			// No plan token named is Claude Code on its own sign-in, which has
			// to have happened: a turn with no credential at all is not run.
			// The claude plugin's Claude Code is the plugin's to have signed in
			// (ADR-059): the node holds no binary to ask.
			if _, pluginRuns := s.harnessBackend(agentLineClaude); plan == "" && !pluginRuns {
				status, err := s.claudeStatus(ctx, binary, agent)
				if err != nil {
					return false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("claude-code-did-not-say-whether-the", "error", err.Error())}
				}
				if !status.SignedIn {
					return false, &protocol.Refusal{Why: sigil.Failed,
						Says: governance.Say("has-no-claude-credential-no-plan-token", "called", agent.called)}
				}
			}
			// Pi may have started the session: Claude Code resumes only what it holds.
			return kept && claudecode.Holds(agent.home, session), nil
		},
		goesOn: func(ctx context.Context, session string) (string, error) {
			said := claudecode.Said{Home: agent.home, Session: session, Apart: s.nodeAgentApart && agent.namespace == auth.NamespaceSystem}
			if err := s.saidInItsCore(agent, &said); err != nil {
				return "", err
			}
			return said.GoesOnIn(ctx)
		},
		run: func(t turnRun) (proto.Message, error) {
			said := claudecode.Said{
				Binary: binary, Home: agent.home, Own: agent.sessionDir, Session: t.session, Resumes: t.resumes,
				Says: t.says, Model: model, Effort: level, Token: plan,
				System: agent.isSaidToBe(), Mode: mode, Allow: named.Allow, Env: t.env, In: sent["in"],
				// "on a redeploy NODE agent would still be alive, which is the
				// intended state, rather than being killed mid-turn" (#1256).
				Apart:   s.nodeAgentApart && agent.namespace == auth.NamespaceSystem,
				Started: t.started, Waits: t.waits, Reached: s.agentReached(agent.did),
			}
			if err := s.saidInItsCore(agent, &said); err != nil {
				return nil, err
			}
			if agent.login != "" {
				said.Env = append(slices.Clone(said.Env), claudecode.LoginIn(agent.login)...)
				// 「[Opus 5.6] The node signs in as its own user, and the turn runs as qntx-agents.」
				if said.Agents {
					if err := herdr.GiveToAgents(agent.login); err != nil {
						return nil, err
					}
				}
			}
			if reach := s.reachOf(agent); reach != "" {
				said.MCP = []claudecode.MCPServer{{Name: nodeAgentMCP, URL: reach + "/mcp"}}
				// "THE NODE'S MCP NEEDS"
				for _, consumed := range s.consumedForAgent(agent, reach) {
					said.MCP = append(said.MCP, claudecode.MCPServer{Name: consumed.Name, URL: consumed.URL})
					// 「[Opus 5.5] A server ROOT said yes to is one the agent may use, unasked:」
					// 「[Opus 5.5] each of its tools, whatever its name holds.」
					said.Allow = append(slices.Clone(said.Allow), "mcp__"+consumed.Name, "mcp__"+consumed.Name+"__*")
				}
			}
			answer, err := s.spend(agent, said, t.shot, t.governs, func(m claudecode.Message) { t.write(t.writes.rowsOf(m, t.now())) })
			if answer.NotLetGo != nil {
				s.logger.Errorw("A turn ran, and what the node handed it was not tidied after it", "session", t.session, "error", answer.NotLetGo)
			}
			if err != nil {
				// The node stopping leaves the turn to the node that comes
				// next, which reads it on from its stream to how it ends.
				if nodeErr := s.ctx.Err(); nodeErr != nil {
					return nil, errors.WithSecondaryError(errors.Wrap(nodeErr, "the node stopped while the turn ran, and the next node reads it on"), err)
				}
				t.write(t.writes.rowsOf(claudecode.Message{Type: "result", Subtype: "no_result", IsError: true, Result: err.Error()}, t.now()))
				return nil, err
			}
			if answer.WentOn != "" {
				t.wentOn(answer.WentOn)
			}
			return &protocol.ClaudeSaid{
				Answer: answer.Text, IsError: answer.IsError, Subtype: answer.Subtype,
				Session: t.session, Model: answer.Model, ClaudeCode: answer.Version,
				PermissionMode: mode, Denied: answer.Denied,
				CostUsd: answer.CostUSD, TookMs: float64(answer.Took.Milliseconds()), Unwritten: t.unwritten(),
			}, nil
		},
	}, nil
}

// 「[Fable 5.2] saidInItsCore says in which herdr-core what is said to agent is said.」
func (s *QNTXServer) saidInItsCore(agent *rootAgent, said *claudecode.Said) error {
	// "Kill all other agents, they are disposable. Do Phase Three now"
	//
	// 「[Opus 5.5] Where the node keeps an agents' core, every agent but the Node Agent」
	// 「[Opus 5.5] is said there, as qntx-agents, and nowhere else: a core that does not」
	// 「[Opus 5.5] serve refuses the turn, and no claude -p runs it as root instead.」
	if s.agentsCore && agent != s.nodeAgent {
		if !strings.HasPrefix(agent.home, herdr.AgentsHomes()+string(filepath.Separator)) {
			return errors.Newf("%s lives in %s, where qntx-agents cannot enter, so it is not said in the agents' core", agent.called, agent.home)
		}
		said.Apart, said.Agents = true, true
	}
	if said.Apart && s.herdrCore != nil {
		if hc, arrived, err := s.herdrCore.Now(); arrived && err == nil {
			said.Herdr = hc
		}
	}
	return nil
}

// 「[Opus 5.5] readAgentSession reads the session in keeps, or the one a turn going is in:」
// 「[Opus 5.5] its newest last turns, or every turn when last is 0.」
func (s *QNTXServer) readAgentSession(agent *rootAgent, in *inHarness, last int) (any, *protocol.Refusal) {
	session, kept, err := agent.sessionIn(in.file)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if going := in.answering.Load(); going != nil {
		session, kept = going.session, true
	}
	return s.sessionTranscript(agent, session, kept, last)
}

// 「[Opus 5.5] sessionTranscript is session read from where the agent writes it」
// 「[Opus 5.5] (sessionStoreOf), or empty before it was kept: its newest last turns, or」
// 「[Opus 5.5] every turn when last is 0. Started, ended and spoken are the whole session's.」
func (s *QNTXServer) sessionTranscript(agent *rootAgent, session string, resumes bool, last int) (any, *protocol.Refusal) {
	none := transcript{Subjects: []string{}, Turns: []transcriptTurn{}}
	if !resumes {
		return &protocol.SessionTranscript{Transcript: none.message()}, nil
	}
	written, err := s.held.Read(agent.namespace)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("no-to-read-the-session-of-from", "namespace", agent.namespace, "called", agent.called, "error", err.Error())}
	}
	read, refused := sessionsIn(written, []string{session}, 1)
	if refused != nil {
		return nil, refused
	}
	if len(read) == 0 {
		none.Session = session
		return &protocol.SessionTranscript{Transcript: none.message()}, nil
	}
	whole := read[0].message()
	if last > 0 && last < len(whole.Turns) {
		whole.Turns = whole.Turns[len(whole.Turns)-last:]
	}
	return &protocol.SessionTranscript{Transcript: whole}, nil
}

// 「[Opus 5.5] lastParam is how many of a session's newest turns a session sigil gives. A chat opens on」
// 「[Opus 5.5] its newest turns: on the phone a session of 5000 turns was 4.6 MB, and took 20 s to come.」
func lastParam() *protocol.Param {
	return &protocol.Param{Name: "last", Kind: sigil.Count, Says: governance.Say("claude-last")}
}

// 「[Opus 5.5] newestAsked is the last a call sent, or 0 for every turn.」
func newestAsked(sent sigil.Sent) int {
	last, err := strconv.Atoi(sent["last"])
	if err != nil || last < 0 {
		return 0
	}
	return last
}
