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
		return "You are the user story " + story + " of github.com/teranos/QNTX-Web, and nothing else: that file is your contract, every time you are spoken to. " +
			"What it says ROOT or a user does and sees is what has to hold. The elements it names are agents you can reach. " +
			"So is every other story, named " + storyPrefix + " and its file's name: a story that leads into yours, or that yours leads into, is one to talk to."
	}
	return "The user stories in stories/ of github.com/teranos/QNTX-Web that name you are your contract: what they say a person does and sees with you is what has to hold."
}

// elementsAware is what an element's agent is told of the others: each is an agent of its own,
// reached through the elements say tool, and the ones it is linked to directly.
func elementsAware(element string) string {
	told := "Every element on the page is an agent of its own, as you are. You reach one with the say tool of the elements signum on the " + nodeAgentMCP +
		" MCP server, naming its element id and the claude harness. Never say anything to an element that is waiting on your answer: it cannot answer you until you answer it."
	if linked := elementLinks[element]; len(linked) > 0 {
		told += " You work directly with " + strings.Join(linked, " and ") + "."
	}
	return told + " " + storiesAware(element)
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

// "And when chosen new then you get the choice between actually being the root agent of that element or the Phase 2 herdr-core one."
//
// 「[Opus 5.5] elementAsHerdr is the element's other agent: its own, run in the agents'」
// 「[Opus 5.5] herdr-core as qntx-agents (herdr phase 2), with its own home and」
// 「[Opus 5.5] conversation. The element's agent as ROOT's is elementAsRoot, and is the one」
// 「[Opus 5.5] a call that names none speaks to.」
const (
	elementAsRoot  = "root"
	elementAsHerdr = "herdr"
)

// 「[Opus 5.5] asParam is which of the element's agents a call speaks to.」
func asParam() *protocol.Param {
	return &protocol.Param{Name: "as", OneOf: []string{elementAsRoot, elementAsHerdr},
		Says: "Which of the element's agents: root, ROOT's own, in the Node Agent's home (the one a call that names none speaks to), or herdr, its own run in the agents' herdr-core as qntx-agents."}
}

// 「[Opus 5.5] asOf is which of the element's agents a call names.」
func asOf(sent sigil.Sent) (string, *protocol.Refusal) {
	switch as := sent["as"]; as {
	case "", elementAsRoot:
		return elementAsRoot, nil
	case elementAsHerdr:
		return elementAsHerdr, nil
	default:
		return "", &protocol.Refusal{Why: sigil.Invalid, Param: "as", Says: "an element's agent is root or herdr, and " + as + " is neither"}
	}
}

// elementOf is the element a call names. An element's session is kept under
// 「[Opus 5.5] the Node Agent's home by its key (elementKey), one directory, so an id with a」
// 「[Opus 5.5] part that would climb or name nothing is not an element.」
func elementOf(sent sigil.Sent) (string, *protocol.Refusal) {
	element := sent["element"]
	if element == "" {
		return "", &protocol.Refusal{Why: sigil.Missing, Param: "element", Says: "no element is named"}
	}
	for _, part := range strings.Split(element, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) {
			return "", &protocol.Refusal{Why: sigil.Invalid, Param: "element", Says: "an element is named by its id, and " + element + " is a path"}
		}
	}
	return element, nil
}

// holdElementAgent is the agent of element, held once per element. It stands
// where the Node Agent stands: its home, its ground, its credential, its git.
// Its own are its DID (ADR-048), its token, and its session under elements/<element>/.

// "I SHAKE THE PHONE ON DAY 1"

// "DAY 3 SHAKE AGAIN, SAME ELEMENT"
func (s *QNTXServer) holdElementAgent(element, as string) (*rootAgent, *protocol.Refusal) {
	purpose := elementPurpose(element)
	if as == elementAsHerdr {
		purpose = "agent:element-herdr:" + elementKey(element)
	}
	if held, ok := s.elementAgents.of(purpose); ok {
		return held, nil
	}
	if s.nodeDID == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "this node has no key of its own to derive the agent of " + element + " from"}
	}
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	agent, err := theAgent(s.nodeDID.PrivateKey, purpose, s.nodeAgent.home)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the agent of " + element + " has no key of its own: " + err.Error()}
	}
	agent.namespace, agent.called, agent.element = auth.NamespaceSystem, "the element "+element, element
	agent.sessionDir = filepath.Join(elementsDir, elementKey(element))
	if as == elementAsHerdr {
		if s.herdrCore == nil || !herdr.AgentsServing() {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "no agents' herdr-core serves this node, so " + element + " has no agent run in it"}
		}
		agent.home = filepath.Join(herdr.AgentsHomes(), elementsDir, elementKey(element))
		agent.called, agent.sessionDir = "the element "+element+" in herdr-core", ""
	}
	// The element's name is kept beside its sessions, so the node lists it after a restart (elements list).
	if err := agent.keepIn(filepath.Join(agent.sessionDir, elementNameFile), element); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the agent of " + element + " was not written down: " + err.Error()}
	}
	// It is ROOT's kind, as the Node Agent is: the element is ROOT's to shake.
	if s.authHandler != nil {
		grant, err := s.authHandler.ElementAgentGrant(agent.did, element)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the agent of " + element + " speaks for nobody, so it would reach none of the node's sigils: " + err.Error()}
		}
		if err := s.openDoor(agent, grant, ""); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the agent of " + element + " has no door to the node: " + err.Error()}
		}
	}
	held := s.elementAgents.hold(purpose, agent)
	// 「[Opus 5.5] One run in herdr-core has a home, and a ground, of its own: built once it is held, as a
	// 「[Opus 5.5] namespace's agent's is, so a build a restart ended starts again when the room opens, not at the」
	// 「[Opus 5.5] next thing a person says.」」
	if as == elementAsHerdr && s.underGround.add(held.home) {
		s.groundAgent(held.home)
	}
	return held, nil
}

// elementNameFile is where an element agent's name is kept, beside its sessions.
const elementNameFile = "element"

// elementsList is every element agent this node holds, by the names kept under
// its home.
func (s *QNTXServer) elementsList(_ context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	// "the Agents Element as the main entry-point into all Agents that User has access to."
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	names, err := filepath.Glob(filepath.Join(s.nodeAgent.home, elementsDir, "*", elementNameFile))
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the element agents under " + s.nodeAgent.home + " did not list: " + err.Error()}
	}
	sort.Strings(names)
	answer := &protocol.ElementAgents{Agents: []*protocol.ElementAgent{}}
	for _, name := range names {
		held, err := os.ReadFile(name)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: name + " did not read: " + err.Error()}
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
	kept, err := os.ReadFile(filepath.Join(s.nodeAgent.home, elementsDir, elementKey(element), managedElementFile))
	if os.IsNotExist(err) {
		return answer, nil
	}
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what " + element + " is at Anthropic did not read: " + err.Error()}
	}
	var held managedOf
	if err := json.Unmarshal(kept, &held); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what " + element + " is at Anthropic did not parse: " + err.Error()}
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
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the Sessions of " + element + " at Anthropic did not list: " + err.Error()}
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
		return nil, &protocol.Refusal{Why: sigil.Missing, Param: "session", Says: "no Session is named"}
	}
	if s.nodeAgent == nil {
		return nil, s.thereIsNoNodeAgent()
	}
	file := filepath.Join(s.nodeAgent.home, elementsDir, elementKey(element), managedElementFile)
	kept, err := os.ReadFile(file)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: element + " runs at no Console, so it has no Session to pick: " + err.Error()}
	}
	var held managedOf
	if err := json.Unmarshal(kept, &held); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what " + element + " is at Anthropic did not parse: " + err.Error()}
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
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: "the Console holds no Session " + picked + ": " + err.Error()}
	}
	if found.Agent.ID != held.Agent {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: "Session " + picked + " is not " + element + "'s: it is agent " + found.Agent.ID + "'s"}
	}
	if agent, ok := s.elementAgents.of(elementPurpose(element)); ok && agent.in(s.claudeHarness()).answering.Load() != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: element + " is answering; its Session is picked between turns"}
	}
	held.Session = picked
	if err := os.WriteFile(file, must(json.Marshal(held)), 0o600); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the Session picked for " + element + " was not kept: " + err.Error()}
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
	element := &protocol.Param{Name: "element", Required: true, Says: "The id of the element on screen: a canvas element id, or a tray element id such as agent-element."}
	harness := harnessParam(s.elementHarnesses(), true)
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "elements",
			Description: "The element agent: each element is its own agent, and its own conversation, as ROOT speaks to it (ADR-054).",
			Tags:        []string{"agent", "root"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   "Every element agent this node holds, the stories' included, each by the element's name, with its session and whether it is answering.",
					Answer: "protocol.ElementAgents",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/elements"},
				},
				{
					Name:   "say",
					Does:   "Says something to the element's agent and gives what it answered. One conversation that continues: shaken on day 3, it goes on from day 1. Runs as [agent.root.claude] says.",
					Takes:  append([]*protocol.Param{element, harness, asParam(), {Name: "says", Required: true, Says: "What is said to it."}, screenshotParam()}, claude.sayTakes...),
					Answer: "protocol.NodeAgentSaid",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: elementAgentPath + "/say"},
				},
				{
					Name:   "am",
					Does:   "Who the element's agent is and how the node runs it, in the harness named, or in every harness it can be spoken to in.",
					Takes:  []*protocol.Param{element, harnessParam(s.elementHarnesses(), false), asParam()},
					Answer: "protocol.NodeAgentAm",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: elementAgentPath},
				},
				{
					Name:   "sessions",
					Does:   "Every Session the element's agent has at Anthropic's Console, newest first, the current one marked; none when it runs on the box.",
					Takes:  []*protocol.Param{element},
					Answer: "protocol.ElementSessions",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: elementAgentPath + "/sessions"},
				},
				{
					Name:   "pick",
					Does:   "Makes the Session named the one the element's chat goes on in at the Console: an earlier conversation, picked up where it left off. Answers as sessions does.",
					Takes:  []*protocol.Param{element, {Name: "session", Required: true, Says: "The Session's id at the Console, one of the element's."}},
					Answer: "protocol.ElementSessions",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: elementAgentPath + "/sessions"},
				},
				{
					Name:   "session",
					Does:   "The element's one conversation in the harness named, whole, as a transcript.",
					Takes:  []*protocol.Param{element, harness, asParam(), lastParam()},
					Answer: "protocol.SessionTranscript",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: elementAgentPath + "/session"},
				},
				{
					Name:   "new",
					Does:   "Begins a new conversation with the element's agent in the harness named: the one it continued is forgotten, and kept where the harness wrote it down. Answers as am does.",
					Takes:  []*protocol.Param{element, harness, asParam()},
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
	as, refused := asOf(sent)
	if refused != nil {
		return nil, refused
	}
	return s.holdElementAgent(element, as)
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
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: agent.called + " is answering; a new conversation is begun between turns"}
	}
	if err := os.Remove(filepath.Join(agent.home, in.file)); err != nil && !os.IsNotExist(err) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the conversation of " + agent.called + " was not forgotten: " + err.Error()}
	}
	answer := &protocol.NodeAgentAm{}
	if !amInto(answer, s.amOf(h, agent, h.spec())) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: agent.called + " said who it is in " + h.called + " as no Coding Agent Harness this node runs"}
	}
	return answer, nil
}

func (s *QNTXServer) elementSay(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := throughLaye(ctx, "saying something to an element's agent"); refused != nil {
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
	return nil, &protocol.Refusal{Why: sigil.Failed, Says: agent.called + " answered in " + h.called + " as no Coding Agent Harness this node runs"}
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
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the element's agent said who it is in " + h.called + " as no Coding Agent Harness this node runs"}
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
