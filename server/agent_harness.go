package server

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/claudecode"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/protobuf/proto"
)

// A harness the Node Agent runs in (ADR-048). Its sigils, its session and its
// binary have one shape in every harness: one adds what it is called, what its
// sigils say beyond that shape, and its part of a turn.
type harness struct {
	// name is its signum, and where its sigils answer: /api/<name>.
	name string
	// called is the harness as a sentence names it.
	called string
	// file is where the agent's session in it is kept, under the agent's home.
	file string

	// sayTakes is what say takes beyond says, in this harness.
	sayTakes []*protocol.Param

	// named reports whether am.toml names the agent in it, and absent says why
	// it cannot be spoken to there when it does not.
	named  func() bool
	absent func() *protocol.Refusal
	// fetching is what am says while the binary has not arrived.
	fetching string
	// spec is how the Node Agent runs in it, as am.toml names it.
	spec func() agentSpec
	// part is its part of one turn for an agent running as spec says, or why
	// nothing is said to it.
	part func(ctx context.Context, sent sigil.Sent, agent *rootAgent, spec agentSpec) (aTurn, *protocol.Refusal)
	// am is what am answers of an agent in it, running as spec says: what
	// every harness says of the agent in it, and what is the harness's own.
	am func(is agentIn, agent *rootAgent, spec agentSpec) proto.Message
}

// harnessSigil is one sigil a harness has of its own, and what answers it.
type harnessSigil struct {
	sigil  *protocol.Sigil
	answer sigil.Answer
}

// harnesses is every harness the Node Agent runs in.
func (s *QNTXServer) harnesses() []*harness {
	return []*harness{s.claudeHarness(), s.piHarness(), s.codexHarness(), s.agyHarness()}
}

// nodeAgentPath is where the Node Agent's sigils answer, whichever harness a turn runs in.
const nodeAgentPath = "/api/agent"

// "Signa Claude and Pi should not exist"

// "Node Agent is Node agent"

// harnessNames is each harness's name, in the order given.
func harnessNames(hs []*harness) []string {
	names := make([]string, len(hs))
	for i, h := range hs {
		names[i] = h.name
	}
	return names
}

// 「[Opus 5.5] harnessParam is the harness an agent's sigils take, one of those it
// runs in, and a sentence of each. Not required, am answers in every harness
// the agent can be spoken to in.」
func harnessParam(hs []*harness, required bool) *protocol.Param {
	says := make([]string, len(hs))
	for i, h := range hs {
		says[i] = h.name + " for " + h.called
	}
	param := &protocol.Param{Name: "harness", Required: required, OneOf: harnessNames(hs), Says: "The harness it runs in: " + strings.Join(says, ", ") + "."}
	if !required {
		param.Says += " Not sent, it is every harness am.toml names it in."
	}
	return param
}

// nodeAgentSignum is the Node Agent's say, am and session, in the harness named, and its sign-in
// to Claude Code.
func (s *QNTXServer) nodeAgentSignum() sigil.Signum {
	harness := harnessParam(s.harnesses(), true)
	claude := s.claudeHarness()
	login := s.loginSigil()
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "agent",
			Description: "The Node Agent: QNTX itself as expressed to ROOT, run by the node in a Coding Agent Harness.",
			Tags:        []string{"agent", "root"},
			Oasf:        []string{"ai_ml_engineering/agent_orchestration/multi_agent_coordination"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "say",
					Does:   "Says something to the Node Agent in the harness named and gives what it answered. In each harness it is one session that continues, written down by the agent as it goes and read with agent session. A picture attached travels by its file id (ADR-054).",
					Takes:  append([]*protocol.Param{harness, {Name: "says", Required: true, Says: "What is said to it."}, screenshotParam()}, claude.sayTakes...),
					Answer: "protocol.NodeAgentSaid",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: nodeAgentPath + "/say"},
				},
				{
					Name:   "am",
					Does:   "Who the Node Agent is and how the node runs it, in the harness named, or in every harness it can be spoken to in.",
					Takes:  []*protocol.Param{harnessParam(s.harnesses(), false)},
					Answer: "protocol.NodeAgentAm",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: nodeAgentPath},
				},
				{
					Name:   "session",
					Does:   "The Node Agent's one session in the harness named, whole: everything said to it there by whoever said it, as a transcript.",
					Takes:  []*protocol.Param{harness},
					Answer: "protocol.SessionTranscript",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: nodeAgentPath + "/session"},
				},
				{
					Name:   "stop",
					Does:   "Stops the Node Agent's turn running in the harness named, as a person stops it: what it printed until then stays in its session, and it answers no more in that turn. Answers who the Node Agent is now.",
					Takes:  []*protocol.Param{harness},
					Answer: "protocol.NodeAgentAm",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: nodeAgentPath + "/stop"},
				},
				login.sigil,
			},
		},
		Answers: map[string]sigil.Answer{
			"stop":    s.nodeAgentStop,
			"say":     s.nodeAgentSay,
			"am":      s.nodeAgentAm,
			"session": s.nodeAgentSession,
			"login":   login.answer,
		},
	}
}

// harnessNamed is the harness a call names.
func (s *QNTXServer) harnessNamed(sent sigil.Sent) (*harness, *protocol.Refusal) {
	switch sent["harness"] {
	case agentLineClaude:
		return s.claudeHarness(), nil
	case agentLinePi:
		return s.piHarness(), nil
	case agentLineCodex:
		return s.codexHarness(), nil
	case agentLineAgy:
		return s.agyHarness(), nil
	}
	return nil, notAHarness(s.harnesses(), sent)
}

func (s *QNTXServer) nodeAgentSay(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	h, refused := s.harnessNamed(sent)
	if refused != nil {
		return nil, refused
	}
	answer, refused := s.harnessSay(ctx, h, sent)
	if refused != nil {
		return nil, refused
	}
	switch said := answer.(type) {
	case *protocol.ClaudeSaid:
		return &protocol.NodeAgentSaid{Claude: said}, nil
	case *protocol.PiSaid:
		return &protocol.NodeAgentSaid{Pi: said}, nil
	case *protocol.CodexSaid:
		return &protocol.NodeAgentSaid{Codex: said}, nil
	case *protocol.AgySaid:
		return &protocol.NodeAgentSaid{Agy: said}, nil
	}
	return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the Node Agent answered in " + h.called + " as no Coding Agent Harness this node runs"}
}

// "i want to be able to make it stop"
// "the sent button needs to change"
// "into a stop button"
// "why is an a2a message more importabt than a human message"
//
// nodeAgentStop interrupts the turn the Node Agent is in, in the harness
// named, as a Task canceled over A2A interrupts its turn: by the stream the
// turn prints to, whether the node runs it or its harness plugin does.
func (s *QNTXServer) nodeAgentStop(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	h, refused := s.harnessNamed(sent)
	if refused != nil {
		return nil, refused
	}
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	going := s.nodeAgent.in(h).answering.Load()
	if going == nil {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: "the Node Agent is in no turn in " + h.called + ", so there is nothing to stop"}
	}
	if going.stream == "" {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the Node Agent's turn in " + h.called + " prints to no stream yet, so it was not stopped: in Claude Code it does once it starts, and Pi, Codex and agy print to none"}
	}
	if err := claudecode.Interrupt(s.nodeAgent.home, filepath.Base(going.stream)); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the Node Agent's turn was not stopped: " + err.Error()}
	}
	s.logger.Infow("The Node Agent's turn was stopped", "harness", h.name, "session", going.session, "stream", going.stream, "by", actorOf(ctx))
	return s.nodeAgentAm(ctx, sent)
}

func (s *QNTXServer) nodeAgentAm(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if sent["harness"] == "" {
		return s.amInEvery(s.harnesses(), "the Node Agent", s.harnessAm)
	}
	h, refused := s.harnessNamed(sent)
	if refused != nil {
		return nil, refused
	}
	answer, refused := s.harnessAm(h)
	if refused != nil {
		return nil, refused
	}
	into := &protocol.NodeAgentAm{}
	if !amInto(into, answer) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the Node Agent said who it is in " + h.called + " as no Coding Agent Harness this node runs"}
	}
	return into, nil
}

// 「[Opus 5.5] harnessNotReady is why nothing can be said in h yet: its binary
// has not arrived, or failed to. Nil when it is ready. arriving is whether it
// is still on its way, and will be ready.」
func (s *QNTXServer) harnessNotReady(h *harness) (refused *protocol.Refusal, arriving bool) {
	held := s.harnessHeldBy(h.name)
	if held == nil {
		return h.absent(), false
	}
	switch _, arrived, err := held.Now(); {
	case !arrived:
		return &protocol.Refusal{Why: sigil.Failed, Says: h.fetching}, true
	case err != nil:
		return &protocol.Refusal{Why: sigil.Failed, Says: h.called + " did not arrive: " + err.Error()}, false
	}
	return nil, false
}

// amInto puts what am answered in one harness where NodeAgentAm carries that
// harness, and reports whether it carries it.
func amInto(into *protocol.NodeAgentAm, answer any) bool {
	switch am := answer.(type) {
	case *protocol.ClaudeAm:
		into.Claude = am
	case *protocol.PiAm:
		into.Pi = am
	case *protocol.CodexAm:
		into.Codex = am
	case *protocol.AgyAm:
		into.Agy = am
	default:
		return false
	}
	return true
}

// 「[Opus 5.5] amInEvery is am in every harness of hs the agent can be spoken to
// in, each where NodeAgentAm carries it: a harness am.toml does not name, whose
// binary the node does not hold, or whose binary has not arrived or failed to,
// is not in it. A harness whose binary is still arriving is named in arriving,
// so whoever draws the answer asks again until it has arrived. When it can be
// spoken to in none and none is arriving, the first harness's refusal says why.
// am in the one harness named still says why it is not ready.」
//
// "We shouldn't be displaying unavailable things to people"
//
// "My recommendation is that the node also says which harnesses are still
// downloading, and the page asks again only while that list isn't empty."
// "Sure"
func (s *QNTXServer) amInEvery(hs []*harness, called string, am func(*harness) (any, *protocol.Refusal)) (any, *protocol.Refusal) {
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	every := &protocol.NodeAgentAm{}
	var first *protocol.Refusal
	offered := 0
	for _, h := range hs {
		// Whether it can be spoken to in h is asked before am, which holds
		// an element's agent: no harness ready, no agent held.
		refused, arriving := s.harnessNotReady(h)
		if !h.named() {
			refused, arriving = h.absent(), false
		}
		if arriving {
			every.Arriving = append(every.Arriving, h.name)
		}
		var answer any
		if refused == nil {
			answer, refused = am(h)
		}
		if refused != nil {
			if first == nil {
				first = refused
			}
			continue
		}
		if !amInto(every, answer) {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: called + " said who it is in " + h.called + " as no Coding Agent Harness this node runs"}
		}
		offered++
	}
	if offered == 0 && len(every.Arriving) == 0 {
		return nil, first
	}
	return every, nil
}

func (s *QNTXServer) nodeAgentSession(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	h, refused := s.harnessNamed(sent)
	if refused != nil {
		return nil, refused
	}
	return s.harnessSession(h)
}

// harnessAgent is the agent, when it can be spoken to in h.
func (s *QNTXServer) harnessAgent(h *harness) (*rootAgent, *protocol.Refusal) {
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	if !h.named() || s.harnessHeldBy(h.name) == nil {
		return nil, h.absent()
	}
	return s.nodeAgent, nil
}

func (s *QNTXServer) harnessSay(ctx context.Context, h *harness, sent sigil.Sent) (any, *protocol.Refusal) {
	agent, refused := s.harnessAgent(h)
	if refused != nil {
		return nil, refused
	}
	return s.sayTo(ctx, h, agent, h.spec(), sent)
}

// "i want the ChatGPT message to be collected right? as in, not sent immediately?"
// "which is also wrong because i keep expecting it to land in a waking collection, not like a direct link"
//
// collectsFor is whether what caller says to agent is collected for it rather
// than said: the Node Agent, spoken to by no person, or by a connector.
// 「[Fable 5.2] A connector is admitted as the person who signed it in, so it read as that」
// 「[Fable 5.2] person speaking, and ChatGPT's words, or an agent's holding claude.ai's」
// 「[Fable 5.2] connector, ran the Node Agent's turn at once. What it says to a session was」
// 「[Fable 5.2] collected already (a2a_named.go); what it says to the Node Agent is too.」
func (s *QNTXServer) collectsFor(agent *rootAgent, caller *http.Request) bool {
	if agent == nil || agent != s.nodeAgent || agent.element != "" {
		return false
	}
	// 「[Fable 5.2] What the person released, and what an agent says in a turn the person」
	// 「[Fable 5.2] started, is the person's word whoever carries it: it is said, and never」
	// 「[Fable 5.2] collected a second time.」
	if caller != nil && (caller.Context().Value(deliversCollected{}) != nil || caller.Context().Value(onAPersonsWord{}) != nil) {
		return false
	}
	if _, connector := aConnectorSpeaks(caller); connector {
		return true
	}
	return !aPersonSpeaks(caller)
}

// sayTo says something to one agent in h, running as spec says.
func (s *QNTXServer) sayTo(ctx context.Context, h *harness, agent *rootAgent, spec agentSpec, sent sigil.Sent) (any, *protocol.Refusal) {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what is said to " + agent.called + " is written down with who said it, and this asking carried no request"}
	}
	// "Agents cant wake Agents willy nilly"
	// What is said to the Node Agent by no person is collected (collected.go):
	// an agent's words, a room's wake, a delivery of GitHub's.
	if s.collectsFor(agent, caller) {
		// "yeah, because right now, i dont even see the outgoing towards node agent in ag right? yeah thats fucked up as well"
		// Where am.toml names a laye, laye collects it, and hands it back to be
		// the Node Agent's turn once released (laye_delivered.go).
		if s.layeOrigin() != "" {
			said, err := s.handToLayeAs(ctx, layeSaid{
				To: s.calledInMemory(agent.home), ToDID: agent.did,
				FromDID: spokenBy(caller), From: s.calledBy(spokenBy(caller)), Says: sent["says"],
				Person: s.nodesPerson(), Node: true,
			})
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what was said to " + agent.called + " by no person was not collected by laye, and was not said: " + err.Error()}
			}
			return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: said}
		}
		due, err := s.collect(
			collectedFor{DID: agent.did, Called: s.calledInMemory(agent.home), Model: spec.Model},
			collectedSaid{From: s.calledBy(spokenBy(caller)), FromDID: spokenBy(caller), Says: sent["says"], At: time.Now(), Room: roomOf(caller)})
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what was said to " + agent.called + " by no person was not collected, and was not said: " + err.Error()}
		}
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: collectedSays(s.calledInMemory(agent.home), due)}
	}
	screenshot, refused := s.screenshotFor(agent, sent)
	if refused != nil {
		return nil, refused
	}
	t, refused := h.part(ctx, sent, agent, spec)
	if refused != nil {
		return nil, refused
	}
	t.in, t.called, t.element, t.screenshot = agent.in(h), h.called, agent.element, screenshot
	return s.sayInHarness(ctx, caller, agent, sent["says"], t)
}

func (s *QNTXServer) harnessAm(h *harness) (any, *protocol.Refusal) {
	agent, refused := s.harnessAgent(h)
	if refused != nil {
		return nil, refused
	}
	return s.amOf(h, agent, h.spec()), nil
}

// agentIn is what am says of the agent in every harness: its DID, the session
// it continues, whether it is in a turn, where the harness's binary is, and
// why it cannot be spoken to when it cannot.
type agentIn struct {
	did, session, path, notReady string
	answering                    bool
}

// harnessSession reads the agent's session in h from where it is written, so
// whoever may talk to it reads all of it, wherever they stand.
func (s *QNTXServer) harnessSession(h *harness) (any, *protocol.Refusal) {
	agent, refused := s.harnessAgent(h)
	if refused != nil {
		return nil, refused
	}
	return s.readAgentSession(agent, agent.in(h))
}

// harnessesHeld is each harness's binary on this node, by the harness's name.
type harnessesHeld struct {
	mu   sync.Mutex
	held map[string]*harnessHeld
}

// harnessHeldBy is the binary of the harness named, or nil when the node holds
// none. A harness a plugin runs is held where the plugin is (ADR-059): the
// binary is the plugin's own. Only a harness the node holds no binary of is
// held so (harnessesAPluginHolds).
func (s *QNTXServer) harnessHeldBy(name string) *harnessHeld {
	s.harnessBinaries.mu.Lock()
	held := s.harnessBinaries.held[name]
	s.harnessBinaries.mu.Unlock()
	if held != nil {
		return held
	}
	if !harnessesAPluginHolds[name] {
		return nil
	}
	if _, runs := s.harnessBackend(name); !runs {
		return nil
	}
	arrived := make(chan struct{})
	close(arrived)
	return &harnessHeld{name: name, fetched: arrived, path: harnessPluginHeld(name)}
}

// 「[Opus 5.5] holdHarnessOnce is the binary of the harness named, kept by
// fetch the first time it is needed when the node holds none: asked twice at
// once, it is fetched once.」
func (s *QNTXServer) holdHarnessOnce(name string, fetch func() (*harnessHeld, error)) (*harnessHeld, error) {
	s.harnessBinaries.mu.Lock()
	defer s.harnessBinaries.mu.Unlock()
	if held := s.harnessBinaries.held[name]; held != nil {
		return held, nil
	}
	held, err := fetch()
	if err != nil {
		return nil, err
	}
	if s.harnessBinaries.held == nil {
		s.harnessBinaries.held = map[string]*harnessHeld{}
	}
	s.harnessBinaries.held[name] = held
	return held, nil
}

// holdHarness keeps the binary of the harness named.
func (s *QNTXServer) holdHarness(name string, held *harnessHeld) {
	s.harnessBinaries.mu.Lock()
	defer s.harnessBinaries.mu.Unlock()
	if s.harnessBinaries.held == nil {
		s.harnessBinaries.held = map[string]*harnessHeld{}
	}
	s.harnessBinaries.held[name] = held
}
