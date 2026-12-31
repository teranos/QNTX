package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/statusline"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/encoding/protojson"
)

// Transcripts are loom's job, done by the node.
// "I want to kill it, and make sure QNTX takes over"

// Derived from what Ground already streams into the namespace the caller stands
// in, and nothing is written to make them.

// What this cannot read: a session Ground never streamed, or streamed only in
// part. Loom read those from the files Claude Code writes under
// ~/.claude/projects (qntx-plugins/loom/lib/jsonl_reader.ml at d512ffb2).

// transcriptPredicates are the hook events a session is found by. Each is asked
// for on its own: a store's filter may AND predicates rather than OR them.
var transcriptPredicates = []string{
	"UserPromptSubmit", "QueuedPromptSubmit", "Stop", "PreToolUse",
	"SessionStart", "SessionEnd", "PreCompact",
	"SubagentStart", "SubagentStop", "TaskCompleted", "StopFailure",
	"GroundedUserPromptSubmit", "GroundedPreToolUse", "GroundedPostToolUse", "GroundedStop",
	"ritual:rite",
}

// How many events of one kind a read covers, and how many sessions an answer
// holds when the caller names no limit.
const (
	maxTranscriptRead      = 5000
	transcriptSessionLimit = 20
)

// transcriptTurn is one thing said or done in a session: who, what, when, and
// the attestation it was read from.
type transcriptTurn struct {
	At      string
	Speaker string
	Text    string
	Of      string

	when time.Time
}

// transcript is one session, every turn in the order it happened, as it is
// read; what is answered is protocol.Transcript.
type transcript struct {
	Session  string
	Subjects []string
	Started  string
	Ended    string
	Turns    []transcriptTurn
	// The model its SessionStart names, and the effort.level its last Stop ran at.
	Model  string
	Effort string

	effortAt time.Time
}

// message is the session as it is answered.
func (t transcript) message() *protocol.Transcript {
	turns := make([]*protocol.Turn, 0, len(t.Turns))
	var spoken int32
	for _, turn := range t.Turns {
		turns = append(turns, &protocol.Turn{At: turn.At, Speaker: turn.Speaker, Text: turn.Text, Of: turn.Of})
		if turn.Speaker == "human" {
			spoken++
		}
	}
	return &protocol.Transcript{Session: t.Session, Subjects: t.Subjects, Started: t.Started, Ended: t.Ended,
		Turns: turns, Model: t.Model, Effort: t.Effort, Spoken: spoken}
}

func (s *QNTXServer) transcriptsSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "transcripts",
			Description: governance.Say("transcripts"),
			Tags:        []string{"transcripts", "agent", "session"},
			Follows:     []*protocol.Follows{transcriptsFollowTEI()},
			Sigils: []*protocol.Sigil{
				{
					Name: "read",
					Does: governance.Say("transcripts-read"),
					Takes: []*protocol.Param{
						{Name: "session", Says: governance.Say("transcripts-read-session")},
						{Name: "name", Says: governance.Say("transcripts-read-name")},
						{Name: "limit", Kind: sigil.Count, Says: governance.Say("transcripts-read-limit")},
					},
					Answer: "protocol.Transcripts",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/transcripts"},
				},
			},
		},
		Answers: map[string]sigil.Answer{"read": s.transcriptsRead},
	}
}

func (s *QNTXServer) transcriptsRead(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("a-transcript-is-read-from-where-its")}
	}
	if ofGround, served := s.transcriptsOfGround(ctx, caller); served {
		answer, refused := ofGround(sent)
		if refused != nil {
			return nil, refused
		}
		// 「[Opus 5.6] A name, and the newest, are the ground namespace's to say. A session it does」
		// 「[Opus 5.6] not hold can be held here still, so one asked by its id is looked for on.」
		if len(answer.GetTranscripts()) > 0 || sent["session"] == "" {
			return answer, nil
		}
	} else if sent["name"] != "" {
		return nil, &protocol.Refusal{Why: sigil.Failed, Param: "name", Says: governance.Say("a-name-is-read-from-the-namespace", "ground-namespace", groundNamespace)}
	}
	store, err := s.storeFor(caller)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("no-namespace-to-read-transcripts-from", "error", err.Error())}
	}
	limit := transcriptSessionLimit
	if sent["limit"] != "" {
		limit, err = strconv.Atoi(sent["limit"])
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "limit", Says: governance.Say("limit-is-a-whole-number-and-is", "sent", sent["limit"])}
		}
	}
	sessions := []string{sent["session"]}
	if sent["session"] == "" {
		var events []*types.As
		for _, predicate := range transcriptPredicates {
			found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{predicate}, Limit: maxTranscriptRead})
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("could-not-read", "predicate", predicate, "error", err.Error())}
			}
			events = append(events, found...)
		}
		sessions = sessions[:0]
		for _, t := range transcriptsOf(events, limit) {
			sessions = append(sessions, t.Session)
		}
	}
	read, refused := sessionsIn(store, sessions, limit)
	if refused != nil {
		return nil, refused
	}
	if sent["session"] != "" && len(read) == 0 {
		return s.transcriptAtPeers(caller, sent["session"])
	}
	answer := &protocol.Transcripts{Transcripts: make([]*protocol.Transcript, 0, len(read))}
	for _, t := range read {
		answer.Transcripts = append(answer.Transcripts, t.message())
	}
	return answer, nil
}

// 「[Opus 5.5] How long a peer is given to read a session from its own disk, and the most」
// 「[Opus 5.5] of it that is read back: one session whole.」
const (
	transcriptAskWithin = 2 * time.Minute
	transcriptAskBytes  = 256 << 20
)

// 「[Opus 5.6] The namespace the history of every session is kept in, whichever machine it ran on,」
// 「[Opus 5.6] and where the node serving it answers its transcripts (QNTX-Provenance, transcribing.go).」
const (
	groundNamespace       = "Ground"
	groundTranscriptsPath = "/api/sessions/transcripts"
	sessionsSignumName    = "sessions"
	sessionsTranscripts   = "transcripts"
)

// 「[Opus 5.6] groundsPeer is the peer nodes.peers says serves the ground namespace.」
func (s *QNTXServer) groundsPeer() (auth.Client, bool) {
	if s.authHandler == nil {
		return auth.Client{}, false
	}
	for _, peer := range s.authHandler.Peers() {
		if peer.Serves(groundNamespace) {
			return peer, true
		}
	}
	return auth.Client{}, false
}

// "would be so cool to have it not matter"
//
// "but i dont want nodes to matter"
//
// 「[Opus 5.6] transcriptsOfGround is how the ground namespace is asked for its sessions: of this node,」
// 「[Opus 5.6] when it serves that namespace itself and the caller may act in it, and else of the peer」
// 「[Opus 5.6] that serves it.」
func (s *QNTXServer) transcriptsOfGround(ctx context.Context, caller *http.Request) (func(sigil.Sent) (*protocol.Transcripts, *protocol.Refusal), bool) {
	if peer, served := s.peerThatKeeps(keepsTranscripts); served {
		// 「[Opus 5.6] It serves the ground namespace: its card says so, or nodes.peers does.」
		peer.Namespaces = []string{groundNamespace}
		return func(sent sigil.Sent) (*protocol.Transcripts, *protocol.Refusal) {
			return s.transcriptsOfPeer(caller, peer, sent)
		}, true
	}
	answers, linked := s.linkedAnswer(sessionsSignumName, sessionsTranscripts)
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !linked || !gated || s.held == nil || !admitted.MayActIn(groundNamespace) {
		return nil, false
	}
	ground, err := s.held.Serves(groundNamespace)
	if err != nil {
		return nil, false // 「[Opus 5.6] This node does not serve it.」
	}
	// 「[Opus 5.6] As a peer is asked: for this one namespace, whichever the caller stands in.」
	admitted.Namespaces = []string{ground}
	within := sigil.WithCaller(ctx, caller.WithContext(auth.WithAdmission(caller.Context(), admitted)))
	return func(sent sigil.Sent) (*protocol.Transcripts, *protocol.Refusal) {
		answer, refused := answers(within, sent)
		if refused != nil {
			return nil, refused
		}
		held, is := answer.(*protocol.Transcripts)
		if !is {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-namespace-answered-what-is-no-transcript", "ground-namespace", groundNamespace)}
		}
		return held, nil
	}, true
}

// 「[Opus 5.6] transcriptsOfPeer asks peer what was asked here, as the caller, in the ground」
// 「[Opus 5.6] namespace. What it refuses is refused here in its own words.」
func (s *QNTXServer) transcriptsOfPeer(caller *http.Request, peer auth.Client, sent sigil.Sent) (*protocol.Transcripts, *protocol.Refusal) {
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !gated {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("is-asked-as-whoever-asks-and-this", "label", peer.Label)}
	}
	asking := url.Values{}
	for name, value := range sent {
		asking.Set(name, value)
	}
	asked := s.authHandler.AskPeerIn(caller.Context(), admitted, peer, groundNamespace, groundTranscriptsPath+"?"+asking.Encode(), transcriptAskWithin, transcriptAskBytes)
	if asked.Err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: peer.Label + "/" + groundNamespace + ": " + asked.Err.Error()}
	}
	if asked.Status != http.StatusOK {
		return nil, refusedByPeer(asked)
	}
	held := &protocol.Transcripts{}
	if err := protojson.Unmarshal(asked.Body, held); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("answered-what-is-no-transcript", "label", peer.Label, "ground-namespace", groundNamespace, "error", err.Error())}
	}
	return held, nil
}

// 「[Opus 5.6] refusedByPeer is a peer's refusal as the peer made it (refusalEnvelope): the kind」
// 「[Opus 5.6] of no, the param, and what it says. An answer that is no Error is said whole.」
func refusedByPeer(asked auth.PeerAnswer) *protocol.Refusal {
	why := whyOf(int32(asked.Status))
	var made errors.Error
	if err := json.Unmarshal(asked.Body, &made); err != nil {
		return &protocol.Refusal{Why: why, Says: governance.Say("answered-3", "name", asked.Name, "ground-namespace", groundNamespace, "status", strconv.Itoa(asked.Status), "body", string(asked.Body))}
	}
	if code, coded := made.Code(); coded && slices.Contains(kindsOfNo, code.Reason) {
		why = code.Reason
	}
	param, pointed := made.Path()
	if pointed {
		param = strings.TrimPrefix(param, "/")
	}
	return &protocol.Refusal{Why: why, Param: param, Says: made.Title()}
}

// 「[Opus 5.5] transcriptAtPeers is one session asked for by id and held nowhere here: it is」
// 「[Opus 5.5] read where it lives. Each namespace a peer serves is asked as the caller,」
// 「[Opus 5.5] signed for that namespace alone (auth.Handler.AskPeerIn), and the first that」
// 「[Opus 5.5] holds the session answers. A peer that could not be asked is said, not taken」
// 「[Opus 5.5] for one that holds nothing.」
func (s *QNTXServer) transcriptAtPeers(caller *http.Request, session string) (any, *protocol.Refusal) {
	none := &protocol.Transcripts{Transcripts: []*protocol.Transcript{}}
	if s.authHandler == nil {
		return none, nil
	}
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !gated {
		return none, nil
	}
	path := "/api/transcripts?session=" + url.QueryEscape(session)
	var unasked []string
	for _, peer := range s.authHandler.Peers() {
		for _, namespace := range peer.Namespaces {
			// 「[Opus 5.6] It was asked first (transcriptsOfGround), and holds none.」
			if slug.Of(namespace) == slug.Of(groundNamespace) {
				continue
			}
			asked := s.authHandler.AskPeerIn(caller.Context(), admitted, peer, namespace, path, transcriptAskWithin, transcriptAskBytes)
			if asked.Err != nil {
				unasked = append(unasked, peer.Label+"/"+namespace+": "+asked.Err.Error())
				continue
			}
			if asked.Status != http.StatusOK {
				unasked = append(unasked, peer.Label+"/"+namespace+" answered "+strconv.Itoa(asked.Status)+": "+string(asked.Body))
				continue
			}
			held := &protocol.Transcripts{}
			if err := protojson.Unmarshal(asked.Body, held); err != nil {
				unasked = append(unasked, peer.Label+"/"+namespace+" answered what is no transcript: "+err.Error())
				continue
			}
			if len(held.GetTranscripts()) > 0 {
				return held, nil
			}
		}
	}
	if len(unasked) > 0 {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("session-is-held-nowhere-here-and-not", "session", session, "unasked", strings.Join(unasked, "; "))}
	}
	return none, nil
}

// humanPredicates are the events a transcript reads as the person speaking.
var humanPredicates = []string{"UserPromptSubmit", "QueuedPromptSubmit"}

// maxHumanRead is a read of every human turn a namespace holds. Zero would be
// none of them.
const maxHumanRead = 1_000_000

// humanTurnsIn is everything the person said in the store: the human turns of
// its transcripts, as typed. A store that will not answer is an error, not no
// turns: the two read the same, and one of them calls every quote invented.
func humanTurnsIn(store namespaces.Reading) ([]string, error) {
	var events []*types.As
	for _, predicate := range humanPredicates {
		found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{predicate}, Limit: maxHumanRead})
		if err != nil {
			return nil, errors.Wrapf(err, "reading %s", predicate)
		}
		events = append(events, found...)
	}
	var said []string
	for _, t := range transcriptsOf(events, len(events)) {
		for _, turn := range t.Turns {
			if turn.Speaker == "human" && turn.Text != "" {
				said = append(said, turn.Text)
			}
		}
	}
	return said, nil
}

// sessionsIn reads each session whole, by its context. Ground names a control's
// row Grounded and the event, for any event, so no list of predicates holds them all.
func sessionsIn(store namespaces.Reading, sessions []string, limit int) ([]transcript, *protocol.Refusal) {
	var events []*types.As
	for _, session := range sessions {
		found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Contexts: []string{"session:" + session}, Limit: maxTranscriptRead})
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("could-not-read-session", "session", session, "error", err.Error())}
		}
		events = append(events, found...)
	}
	return transcriptsOf(events, limit), nil
}

// transcriptsOf is the events as sessions, newest first, the first limit of them.
func transcriptsOf(events []*types.As, limit int) []transcript {
	bySession := map[string]*transcript{}
	subjects := map[string]map[string]bool{}
	// The store's predicate filter is broader than equality: asking for
	// PreToolUse also answers GroundedPreToolUse. One attestation is one turn.
	read := map[string]bool{}
	for _, as := range events {
		if read[as.ID] {
			continue
		}
		read[as.ID] = true
		session := statusline.SessionOf(as.Contexts)
		if session == "" {
			continue
		}
		turn, ok := turnOf(as)
		if !ok {
			continue
		}
		t, seen := bySession[session]
		if !seen {
			t = &transcript{Session: session, Subjects: []string{}, Turns: []transcriptTurn{}}
			bySession[session] = t
			subjects[session] = map[string]bool{}
		}
		t.Turns = append(t.Turns, turn)
		ranOn(t, as)
		for _, subject := range as.Subjects {
			if !subjects[session][subject] {
				subjects[session][subject] = true
				t.Subjects = append(t.Subjects, subject)
			}
		}
	}
	out := make([]transcript, 0, len(bySession))
	for _, t := range bySession {
		sort.SliceStable(t.Turns, func(i, j int) bool {
			if !t.Turns[i].when.Equal(t.Turns[j].when) {
				return t.Turns[i].when.Before(t.Turns[j].when)
			}
			return t.Turns[i].Of < t.Turns[j].Of
		})
		t.Started = earlier(t.Started, t.Turns[0].At)
		t.Ended = later(t.Ended, t.Turns[len(t.Turns)-1].At)
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Ended != out[j].Ended {
			return out[i].Ended > out[j].Ended
		}
		return out[i].Session < out[j].Session
	})
	if limit < len(out) {
		out = out[:limit]
	}
	return out
}

// ranOn takes the model off a SessionStart and the effort off the latest Stop.
func ranOn(t *transcript, as *types.As) {
	switch as.Predicates[0] {
	case "SessionStart":
		if model := attrString(as.Attributes, "model"); model != "" {
			t.Model = model
		}
	case "Stop":
		effort, ok := as.Attributes["effort"].(map[string]any)
		if !ok {
			return
		}
		level := attrString(effort, "level")
		if level != "" && !as.Timestamp.Before(t.effortAt) {
			t.Effort, t.effortAt = level, as.Timestamp
		}
	}
}

// turnOf reads one event as a turn, with loom's speakers. A search names its
// tool: its pattern stays on the machine that ran it, and is not made up here.
func turnOf(as *types.As) (transcriptTurn, bool) {
	if len(as.Predicates) == 0 {
		return transcriptTurn{}, false
	}
	turn := transcriptTurn{At: as.Timestamp.UTC().Format(time.RFC3339), Of: as.ID, when: as.Timestamp}
	predicate := as.Predicates[0]
	attr := func(key string) string { return attrString(as.Attributes, key) }
	switch predicate {
	case "UserPromptSubmit", "QueuedPromptSubmit":
		// A message typed while a turn ran fires no hook; ground reads it from
		// Claude Code's own file (ground source/queued.d). The person said it.
		turn.Speaker, turn.Text = "human", attr("prompt")
	case "Stop":
		turn.Speaker, turn.Text = "assistant", attr("last_assistant_message")
	case "PreToolUse":
		turn.Speaker, turn.Text = toolTurn(attr("tool_name"), attr("file_path"), attr("command"))
	case "SessionStart", "SessionEnd":
		turn.Speaker, turn.Text = "session", strings.TrimPrefix(predicate, "Session")+" "+attr("source")
	case "PreCompact":
		turn.Speaker, turn.Text = "compaction", "compacted"
	case "SubagentStart", "SubagentStop":
		turn.Speaker, turn.Text = "agent", strings.TrimPrefix(predicate, "Subagent")+" "+attr("agent_type")
	case "TaskCompleted":
		turn.Speaker, turn.Text = "task", attr("task_subject")
	case "StopFailure":
		// "the mic needs to speak its exact error"
		// The API's error ended the turn. It is said in the words it came in:
		// which error, then what Claude Code wrote of it, whole.
		turn.Speaker, turn.Text = "error", attr("error")+": "+attr("last_assistant_message")
	case "ritual:rite":
		turn.Speaker, turn.Text = "rite", riteSaid(as.Attributes)
	case governedPredicate:
		turn.Speaker, turn.Text = "governed", attr("governed")
	default:
		event, grounded := strings.CutPrefix(predicate, "Grounded")
		if !grounded {
			return transcriptTurn{}, false
		}
		// 「[Opus 5.6] What a control said to an agent of the node, in the words the agent was told it.」
		if said := attr("said"); said != "" {
			turn.Speaker, turn.Text = "ground", event+": "+said
			break
		}
		turn.Speaker, turn.Text = "ground", attr("control")+" on "+event
	}
	turn.Text = strings.TrimSpace(turn.Text)
	return turn, true
}

// toolTurn is a tool call as loom labelled it. Claude Code names its tools
// Bash and Read, and Pi bash and read: they are one tool to a transcript.
func toolTurn(tool, path, command string) (string, string) {
	switch strings.ToLower(tool) {
	case "bash":
		return "tool", command
	case "edit", "multiedit", "notebookedit":
		return "edit", path
	case "write":
		return "write", path
	case "read":
		return "read", path
	case "grep", "glob", "find", "ls":
		return "search", tool
	}
	if strings.HasPrefix(tool, "mcp__") {
		return "mcp", tool
	}
	return "tool", tool
}

// earlier and later pick between two At times; empty is no time at all.
func earlier(a, b string) string {
	if a == "" || (b != "" && b < a) {
		return b
	}
	return a
}

func later(a, b string) string {
	if b > a {
		return b
	}
	return a
}

// riteSaid is what a rite found: its name, its verdict and the code it read.
func riteSaid(attrs map[string]any) string {
	said := attrString(attrs, "rite") + " " + attrString(attrs, "verdict")
	if code, ok := attrs["code"].(float64); ok {
		said += " " + strconv.Itoa(int(code))
	}
	return said
}

// 「[Fable 5.1] transcriptsFollowTEI is how a transcript's turns are TEI's q: the words as the」
// 「[Fable 5.1] element's content, the speaker as who, the row as source. Transcripts are」
// 「[Sonnet 5.5, Fable 5.1] quotes a person said.」
func transcriptsFollowTEI() *protocol.Follows {
	pairs := [][2]string{
		{"protocol.Turn.text", "q.content"},
		{"protocol.Turn.speaker", "q.who"},
		{"protocol.Turn.of", "q.source"},
	}
	follows := &protocol.Follows{Reference: "tei"}
	for _, pair := range pairs {
		follows.Columns = append(follows.Columns, &protocol.Corresponds{Field: pair[0], Column: pair[1]})
	}
	return follows
}
