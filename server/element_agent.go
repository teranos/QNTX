package server

import (
	"context"
	"encoding/json"
	"github.com/anthropics/anthropic-sdk-go/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/protobuf/proto"
)

// The element agent (ADR-054): each element is its own agent, and each is its
// own conversation.

// "ROOT AGENT IS ONE THING"

// "ROOT SHAKE ANOTHER"

// "AGENT PER ELEMENT, EACH ELEMENT IS ITS OWN CONVERSATION"

// "i really want"
// "Agent Awareness about each other"
// "Am Agent should have a direct link to A2A Agent and reverse"
// "so the constellation becomes more of a thing"

// elementLinks is each element's agent and the ones it works with directly, both ways.
var elementLinks = map[string][]string{
	"am-element": {"a2a-card"},
	"a2a-card":   {"am-element"},
}

// "should the User story itself, be it's own Agent ? or should the Element Agent be made aware of the user stories?"
// "i guess both, because having one agent be always in tune with one story, it would make it so you never have to make it shift frame, the contract is always clear."

// storyPrefix is what a user story's agent is named by: story-, then its file's name in QNTX-Web's stories/, without .feature.
const storyPrefix = "story-"

// storyOf is the story file an agent is, or "" when it is an element's.
func storyOf(element string) string {
	if !strings.HasPrefix(element, storyPrefix) {
		return ""
	}
	return "stories/" + strings.TrimPrefix(element, storyPrefix) + ".feature"
}

// storiesAware is what an agent is told of the user stories: a story's agent, that its one story is its contract;
// an element's agent, that the stories naming it are.
func storiesAware(element string) string {
	if story := storyOf(element); story != "" {
		return governance.Say("story-agent", "story", story)
	}
	return governance.Say("stories-of-an-element")
}

// elementsAware is what an element's agent is told of the others: each is an agent of its own,
// reached through the elements say tool, and the ones it is linked to directly.
func elementsAware(element string) string {
	directly := ""
	if linked := elementLinks[element]; len(linked) > 0 {
		directly = governance.Say("linked-elements", "linked", strings.Join(linked, " and "))
	}
	return governance.Together(" ", governance.Say("every-element", "mcp", nodeAgentMCP), directly, storiesAware(element))
}

// elementAgentPath is where an element's agent answers.
const elementAgentPath = "/api/elements/{element}"

// elementPurpose is what an element agent's key and token are derived from the
// node's for: the element, so each element is its own agent.
func elementPurpose(element string) string {
	return "agent:element:" + elementKey(element)
}

// 「[Opus 5.5] elementKey is the one name an element is kept by: its purpose, and the
// 「[Opus 5.5] directory its sessions are kept in. A room is the element room:<provider>/<id>, so a」
// "/" in an id is kept as %2f, and an id without one is kept as it always was.」
func elementKey(element string) string {
	return slug.Of(strings.ReplaceAll(element, "/", "%2F"))
}

// "Kill all other agents, they are disposable. Do Phase Three now"
//
// 「[Opus 5.5] elementsHome is where the element agents are kept: in qntx-agents' home,」
// 「[Opus 5.5] each with a home of its own, where the node keeps an agents' core; under」
// 「[Opus 5.5] the Node Agent's home, as its sessions, where it keeps none.」
func (s *QNTXServer) elementsHome() string {
	if s.agentsCore {
		return filepath.Join(herdr.AgentsHomes(), elementsDir)
	}
	return filepath.Join(s.nodeAgent.home, elementsDir)
}

// elementOf is the element a call names. An element's session is kept under
// 「[Opus 5.5] the Node Agent's home by its key (elementKey), one directory, so an id with a」
// 「[Opus 5.5] part that would climb or name nothing is not an element.」
func elementOf(sent sigil.Sent) (string, *protocol.Refusal) {
	element := sent["element"]
	if element == "" {
		return "", &protocol.Refusal{Why: sigil.Missing, Param: "element", Says: governance.Say("no-element-is-named")}
	}
	for _, part := range strings.Split(element, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) {
			return "", &protocol.Refusal{Why: sigil.Invalid, Param: "element", Says: governance.Say("an-element-is-named-by-its-id", "element", element)}
		}
	}
	return element, nil
}

// holdElementAgent is the agent of element, held once per element. It stands
// where the Node Agent stands: its home, its ground, its credential, its git.
// Its own are its DID (ADR-048), its token, and its session under elements/<element>/.

// "I SHAKE THE PHONE ON DAY 1"

// "DAY 3 SHAKE AGAIN, SAME ELEMENT"
func (s *QNTXServer) holdElementAgent(element string) (*rootAgent, *protocol.Refusal) {
	purpose := elementPurpose(element)
	if held, ok := s.elementAgents.of(purpose); ok {
		return held, nil
	}
	if s.nodeDID == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-node-has-no-key-of-its-2", "element", element)}
	}
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	agent, err := theAgent(s.nodeDID.PrivateKey, purpose, s.nodeAgent.home)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-agent-of-has-no-key-of-2", "element", element, "error", err.Error())}
	}
	agent.namespace, agent.called, agent.element = auth.NamespaceSystem, "the element "+element, element
	agent.sessionDir = filepath.Join(elementsDir, elementKey(element))
	if s.agentsCore {
		agent.home, agent.sessionDir = filepath.Join(s.elementsHome(), elementKey(element)), ""
	}
	// The element's name is kept beside its sessions, so the node lists it after a restart (elements list).
	if err := agent.keepIn(filepath.Join(agent.sessionDir, elementNameFile), element); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-agent-of-was-not-written-down", "element", element, "error", err.Error())}
	}
	// It is ROOT's kind, as the Node Agent is: the element is ROOT's to shake.
	if s.authHandler != nil {
		grant, err := s.authHandler.ElementAgentGrant(agent.did, element)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-agent-of-speaks-for-nobody-so-2", "element", element, "error", err.Error())}
		}
		// 「[Opus 5.5] Its door is kept where it is kept, so a node started after keeps it」
		// 「[Opus 5.5] where its session reaches it (herdr phase 5).」
		if err := s.openDoor(agent, grant, filepath.Join(agent.home, agent.sessionDir)); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-agent-of-has-no-door-to-2", "element", element, "error", err.Error())}
		}
	}
	held := s.elementAgents.hold(purpose, agent)
	// 「[Opus 5.5] One run in herdr-core has a home, and a ground, of its own: built once it is held, as a
	// 「[Opus 5.5] namespace's agent's is, so a build a restart ended starts again when the room opens, not at the」
	// 「[Opus 5.5] next thing a person says.」」
	if s.agentsCore && s.underGround.add(held.home) {
		s.groundAgent(held.home)
	}
	return held, nil
}

// elementNameFile is where an element agent's name is kept, beside its sessions.
const elementNameFile = "element"

// "What is the change and why are you asking permission for it?"
//
// 「[Opus 5.5] elementOfDID is the element whose agent did is, among those this node」
// 「[Opus 5.5] keeps: an agent the node runs the turns of, whatever name it took.」
func (s *QNTXServer) elementOfDID(did string) (string, bool) {
	if s.nodeDID == nil || s.nodeAgent == nil || did == "" {
		return "", false
	}
	names, err := filepath.Glob(filepath.Join(s.elementsHome(), "*", elementNameFile))
	if err != nil {
		return "", false
	}
	for _, name := range names {
		held, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		element := strings.TrimSpace(string(held))
		if agent, err := theAgent(s.nodeDID.PrivateKey, elementPurpose(element), ""); err == nil && agent.did == did {
			return element, true
		}
	}
	return "", false
}

// elementsList is every element agent this node holds, by the names kept under
// its home.
func (s *QNTXServer) elementsList(_ context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	// "the Agents Element as the main entry-point into all Agents that User has access to."
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	names, err := filepath.Glob(filepath.Join(s.elementsHome(), "*", elementNameFile))
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-element-agents-under-did-not-list", "elements-home", s.elementsHome(), "error", err.Error())}
	}
	sort.Strings(names)
	answer := &protocol.ElementAgents{Agents: []*protocol.ElementAgent{}}
	for _, name := range names {
		held, err := os.ReadFile(name)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("did-not-read", "name", name, "error", err.Error())}
		}
		element := strings.TrimSpace(string(held))
		one := &protocol.ElementAgent{Element: element}
		if kept, err := os.ReadFile(filepath.Join(filepath.Dir(name), claudeSessionFile)); err == nil {
			one.Session = strings.TrimSpace(string(kept))
		}
		if agent, ok := s.elementAgents.of(elementPurpose(element)); ok {
			one.Answering = agent.in(s.claudeHarness()).answering.Load() != nil
		}
		// "so it means we need the SDK to list back sessions": its Session at the Console, when it runs there.
		if kept, err := os.ReadFile(filepath.Join(filepath.Dir(name), managedElementFile)); err == nil {
			var held managedOf
			if json.Unmarshal(kept, &held) == nil {
				one.AnthropicSession = held.Session
			}
		}
		answer.Agents = append(answer.Agents, one)
	}
	return answer, nil
}

// elementSessions is every Session the element's agent has at Anthropic's
// Console, listed back from it: "so it means we need the SDK to list back sessions".
func (s *QNTXServer) elementSessions(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	element, refused := elementOf(sent)
	if refused != nil {
		return nil, refused
	}
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	answer := &protocol.ElementSessions{Sessions: []*protocol.ElementSession{}}
	kept, err := os.ReadFile(filepath.Join(s.elementsHome(), elementKey(element), managedElementFile))
	if os.IsNotExist(err) {
		return answer, nil
	}
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("what-is-at-anthropic-did-not-read", "element", element, "error", err.Error())}
	}
	var held managedOf
	if err := json.Unmarshal(kept, &held); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("what-is-at-anthropic-did-not-parse", "element", element, "error", err.Error())}
	}
	answer.Agent = held.Agent
	line, _, err := s.anthropicLine()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	client, err := s.anthropicClient(line)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	pages := client.Beta.Sessions.ListAutoPaging(ctx, anthropic.BetaSessionListParams{AgentID: anthropic.String(held.Agent), IncludeArchived: anthropic.Bool(true)})
	for pages.Next() {
		one := pages.Current()
		answer.Sessions = append(answer.Sessions, &protocol.ElementSession{
			Id: one.ID, Title: one.Title, Status: string(one.Status), CreatedAt: one.CreatedAt.UTC().Format(time.RFC3339),
			Archived: !one.ArchivedAt.IsZero(), Current: one.ID == held.Session,
		})
	}
	if err := pages.Err(); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-sessions-of-at-anthropic-did-not", "element", element, "error", err.Error())}
	}
	sort.SliceStable(answer.Sessions, func(i, j int) bool { return answer.Sessions[i].CreatedAt > answer.Sessions[j].CreatedAt })
	return answer, nil
}

// elementPickSession makes the Session named the one the element's chat goes
// on in at the Console: an earlier conversation, picked up where it left off.
func (s *QNTXServer) elementPickSession(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	element, refused := elementOf(sent)
	if refused != nil {
		return nil, refused
	}
	picked := strings.TrimSpace(sent["session"])
	if picked == "" {
		return nil, &protocol.Refusal{Why: sigil.Missing, Param: "session", Says: governance.Say("no-session-is-named")}
	}
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	file := filepath.Join(s.elementsHome(), elementKey(element), managedElementFile)
	kept, err := os.ReadFile(file)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("runs-at-no-console-so-it-has", "element", element, "error", err.Error())}
	}
	var held managedOf
	if err := json.Unmarshal(kept, &held); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("what-is-at-anthropic-did-not-parse", "element", element, "error", err.Error())}
	}
	line, _, err := s.anthropicLine()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	client, err := s.anthropicClient(line)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	// The Session is the agent's, as the Console says, or it is not picked.
	found, err := client.Beta.Sessions.Get(ctx, picked, anthropic.BetaSessionGetParams{})
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("the-console-holds-no-session", "picked", picked, "error", err.Error())}
	}
	if found.Agent.ID != held.Agent {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("session-is-not-s-it-is-agent", "picked", picked, "element", element, "id", found.Agent.ID)}
	}
	if agent, ok := s.elementAgents.of(elementPurpose(element)); ok && agent.in(s.claudeHarness()).answering.Load() != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("is-answering-its-session-is-picked-between", "element", element)}
	}
	held.Session = picked
	if err := os.WriteFile(file, must(json.Marshal(held)), 0o600); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-session-picked-for-was-not-kept", "element", element, "error", err.Error())}
	}
	return s.elementSessions(ctx, sent)
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// elementsSignum is an element's agent: list, say, am, session and sessions, each at the element's path.
func (s *QNTXServer) elementsSignum() sigil.Signum {
	claude := s.claudeHarness()
	element := &protocol.Param{Name: "element", Required: true, Says: governance.Say("element-agent-element")}
	harness := harnessParam(s.elementHarnesses(), true)
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "elements",
			Description: governance.Say("elements"),
			Tags:        []string{"agent", "root"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   governance.Say("elements-list"),
					Answer: "protocol.ElementAgents",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/elements"},
				},
				{
					Name:   "say",
					Does:   governance.Say("elements-say"),
					Takes:  append([]*protocol.Param{element, harness, {Name: "says", Required: true, Says: governance.Say("elements-say-says")}, screenshotParam()}, claude.sayTakes...),
					Answer: "protocol.NodeAgentSaid",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: elementAgentPath + "/say"},
				},
				{
					Name:   "am",
					Does:   governance.Say("elements-am"),
					Takes:  []*protocol.Param{element, harnessParam(s.elementHarnesses(), false)},
					Answer: "protocol.NodeAgentAm",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: elementAgentPath},
				},
				{
					Name:   "sessions",
					Does:   governance.Say("elements-sessions"),
					Takes:  []*protocol.Param{element},
					Answer: "protocol.ElementSessions",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: elementAgentPath + "/sessions"},
				},
				{
					Name:   "pick",
					Does:   governance.Say("elements-pick"),
					Takes:  []*protocol.Param{element, {Name: "session", Required: true, Says: governance.Say("elements-pick-session")}},
					Answer: "protocol.ElementSessions",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: elementAgentPath + "/sessions"},
				},
				{
					Name:   "session",
					Does:   governance.Say("elements-session"),
					Takes:  []*protocol.Param{element, harness, lastParam()},
					Answer: "protocol.SessionTranscript",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: elementAgentPath + "/session"},
				},
				{
					Name:   "new",
					Does:   governance.Say("elements-new"),
					Takes:  []*protocol.Param{element, harness},
					Answer: "protocol.NodeAgentAm",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: elementAgentPath + "/new"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"list":     s.elementsList,
			"sessions": s.elementSessions,
			"pick":     s.elementPickSession,
			"say":      s.elementSay,
			"am":       s.elementAm,
			"session":  s.elementSession,
			"new":      s.elementNew,
		},
	}
}

// 「[Opus 5.5] elementHarnesses is every harness an element's agent runs in: it
// runs as [agent.root] says, in Claude Code and in Pi so far.」
func (s *QNTXServer) elementHarnesses() []*harness {
	return []*harness{s.claudeHarness(), s.piHarness()}
}

// elementAgentNamed is the agent of the element a call names, in the harness it names.
func (s *QNTXServer) elementAgentNamed(sent sigil.Sent) (*harness, *rootAgent, *protocol.Refusal) {
	h, refused := s.harnessNamed(sent)
	if refused != nil {
		return nil, nil, refused
	}
	agent, refused := s.elementAgentIn(h, sent)
	return h, agent, refused
}

// elementAgentIn is the agent of the element a call names, when it can be spoken to in h.
func (s *QNTXServer) elementAgentIn(h *harness, sent sigil.Sent) (*rootAgent, *protocol.Refusal) {
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	if !h.named() || s.harnessHeldBy(h.name) == nil {
		return nil, h.absent()
	}
	element, refused := elementOf(sent)
	if refused != nil {
		return nil, refused
	}
	return s.holdElementAgent(element)
}

// "or new"
//
// 「[Opus 5.5] elementNew forgets the conversation the element's agent continues in」
// 「[Opus 5.5] the harness named, so what is said next begins a new one. The old one」
// 「[Opus 5.5] stays where Claude Code wrote it down.」
func (s *QNTXServer) elementNew(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	h, agent, refused := s.elementAgentNamed(sent)
	if refused != nil {
		return nil, refused
	}
	in := agent.in(h)
	if in.answering.Load() != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("is-answering-a-new-conversation-is-begun", "called", agent.called)}
	}
	if err := os.Remove(filepath.Join(agent.home, in.file)); err != nil && !os.IsNotExist(err) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-conversation-of-was-not-forgotten", "called", agent.called, "error", err.Error())}
	}
	answer := &protocol.NodeAgentAm{}
	if !amInto(answer, s.amOf(h, agent, h.spec())) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("said-who-it-is-in-as-no", "called", agent.called, "called2", h.called)}
	}
	return answer, nil
}

func (s *QNTXServer) elementSay(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := throughLaye(ctx, governance.Say("to-an-elements-agent")); refused != nil {
		return nil, refused
	}
	h, agent, refused := s.elementAgentNamed(sent)
	if refused != nil {
		return nil, refused
	}
	answer, refused := s.sayTo(ctx, h, agent, h.spec(), sent)
	if refused != nil {
		return nil, refused
	}
	switch said := answer.(type) {
	case *protocol.ClaudeSaid:
		return &protocol.NodeAgentSaid{Claude: said}, nil
	case *protocol.PiSaid:
		return &protocol.NodeAgentSaid{Pi: said}, nil
	}
	return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("answered-in-as-no-coding-agent-harness", "called", agent.called, "called2", h.called)}
}

func (s *QNTXServer) elementAm(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	// The element named is read first: what is arriving is said only of an element.
	if _, refused := elementOf(sent); refused != nil {
		return nil, refused
	}
	amIn := func(h *harness) (any, *protocol.Refusal) {
		agent, refused := s.elementAgentIn(h, sent)
		if refused != nil {
			return nil, refused
		}
		return s.amOf(h, agent, h.spec()), nil
	}
	if sent["harness"] == "" {
		return s.amInEvery(s.elementHarnesses(), "the element's agent", amIn)
	}
	h, refused := s.harnessNamed(sent)
	if refused != nil {
		return nil, refused
	}
	answer, refused := amIn(h)
	if refused != nil {
		return nil, refused
	}
	into := &protocol.NodeAgentAm{}
	if !amInto(into, answer) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-elements-agent-said-who-it-is", "called", h.called)}
	}
	return into, nil
}

func (s *QNTXServer) elementSession(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	h, agent, refused := s.elementAgentNamed(sent)
	if refused != nil {
		return nil, refused
	}
	return s.readAgentSession(agent, agent.in(h), newestAsked(sent))
}

// amOf is who one agent in h is and how the node runs it, and the session it is in.
func (s *QNTXServer) amOf(h *harness, agent *rootAgent, spec agentSpec) proto.Message {
	in := agent.in(h)
	is := agentIn{did: agent.did}
	session, kept, err := agent.sessionIn(in.file)
	if err != nil {
		is.notReady = err.Error()
	} else if kept {
		is.session = session
	}
	// A first turn is in a session not kept yet, and is read all the same.
	if going := in.answering.Load(); going != nil {
		is.answering, is.session = true, going.session
	}
	// Asked without waiting: a fetch still going is said, not sat through.
	switch path, arrived, err := s.harnessHeldBy(h.name).Now(); {
	case !arrived:
		is.notReady = h.fetching
	case err != nil:
		is.notReady = err.Error()
	default:
		is.path = path
	}
	return h.am(is, agent, spec)
}
