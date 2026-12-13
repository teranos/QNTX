package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/statusline"
	errors "github.com/teranos/sacred-error"
)

// "Agents cant wake Agents willy nilly"
// "the messages collect"
// "and as a human i can dial it"
// "and as a human i can observe it"
// "ROOM WAKE NEEDS TO FOLLOW SAME SAY LIMIT RULES"
// "EXPERT OVERRIDE ALWAYS"
//
// What an agent says to an agent does not go out on its own. It is collected
// for the agent it was said to, and what is collected is delivered whole, as
// one thing said: no sooner than the agent's wait after the oldest of it, and
// no sooner than that after the last delivery. A person sees what waits, holds
// it longer, or releases it. What a person says is never collected.

const collectedPath = "/api/collected"

// How long what is collected waits, by the model of the agent it is for. An
// agent whose model the node does not hold waits the longest of these.
// "Sonnet should be like 30 min"
// "Fable needs to be explicit"
var (
	collectedForFable  = 6 * time.Hour
	collectedForOpus   = 3 * time.Hour
	collectedForSonnet = 30 * time.Minute
)

// collectedForLongest is the longest wait a model is named with.
func collectedForLongest() time.Duration {
	return max(collectedForFable, collectedForOpus, collectedForSonnet)
}

// collectedLooked is how often the node looks for what is due.
var collectedLooked = time.Minute

// collectedFile is where what is collected is kept, beside the agents.
const collectedFile = "collected.json"

// collectedSaid is one thing an agent said to another.
type collectedSaid struct {
	From string `json:"from"`
	// 「[Opus 5.5] FromDID is who said it, by the DID its name may change over.」
	FromDID string    `json:"from_did,omitempty"`
	Says    string    `json:"says"`
	At      time.Time `json:"at"`
	Task    string    `json:"task,omitempty"`
	// ID is what a person names it by; Edited that a person changed what it says.
	ID     string `json:"id,omitempty"`
	Edited bool   `json:"edited,omitempty"`
	// "PR MERGE UPDATES DONT WAKE PER SE, THEY GET COLLECTED ON A WAKING COLLECTION"
	// Quiet is that it wakes nobody: it is delivered with what does, and
	// alone it makes nothing due.
	Quiet bool `json:"quiet,omitempty"`
	// Room is the room it was told of, as provider/room, when a room's wake
	// said it. A room keeps all that was said in it: what waits of it is its
	// newest wake alone, and none older than the agent's wait (roomItemsGo).
	Room string `json:"room,omitempty"`
}

// fromRoom marks a request as a room's wake, by the room it is of.
type fromRoom struct{}

// withRoom is ctx as a wake of room, provider/room.
func withRoom(ctx context.Context, room string) context.Context {
	return context.WithValue(ctx, fromRoom{}, room)
}

// roomOf is the room a request is a wake of, and empty for anything else.
func roomOf(r *http.Request) string {
	if r == nil {
		return ""
	}
	room, _ := r.Context().Value(fromRoom{}).(string)
	return room
}

// "things like coming from rooms, they may degrade over time, as in, it doesnt make sense to keep old room collection items in the waking collection at all"
//
// roomItemsGo lets go of what waits of a room that is older than the agent's
// wait, as of now: the room holds it, and it is read there. What is left is
// answered.
func (c *collectedFor) roomItemsGo(now time.Time) []collectedSaid {
	gone := []collectedSaid{}
	c.Waiting = slices.DeleteFunc(c.Waiting, func(one collectedSaid) bool {
		old := one.Room != "" && now.Sub(one.At) > waitOf(c.Model)
		if old {
			gone = append(gone, one)
		}
		return old
	})
	return gone
}

// replacesFromRoom lets go of what waits of the room said is of, and answers
// said, saying since when the room holds what was said before it: a room's
// newest wake stands for the room.
func (c *collectedFor) replacesFromRoom(said collectedSaid) collectedSaid {
	if said.Room == "" {
		return said
	}
	var since time.Time
	c.Waiting = slices.DeleteFunc(c.Waiting, func(one collectedSaid) bool {
		earlier := one.Room == said.Room
		if earlier && (since.IsZero() || one.At.Before(since)) {
			since = one.At
		}
		return earlier
	})
	if !since.IsZero() {
		said.Says = "(Said in " + said.Room + " before this, since " + since.UTC().Format(time.RFC3339) +
			", is in the room, and not here: read it there.)\n\n" + said.Says
	}
	return said
}

// collectedMostBytes is the most one delivery says. A delivery is one A2A
// Task, whose first line holds all of it, and a line of more than 1,000,000
// bytes of JSON is refused (crates/ats-duckdb/src/ffi.rs, MAX_JSON_LENGTH);
// what JSON escapes and the line wraps it in is kept under that.
const collectedMostBytes = 800_000

// storedSize is how many bytes text takes in a Task's line: written into the
// Task as JSON, and that JSON written as an attribute's value, so each quote
// or backslash grows twice.
func storedSize(text string) int {
	once, err := json.Marshal(text)
	if err != nil {
		return len(text)
	}
	twice, err := json.Marshal(string(once))
	if err != nil {
		return len(once)
	}
	return len(twice)
}

// collectedID is a new name for one thing said.
func collectedID() string {
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// collectedFor is what waits for one agent.
type collectedFor struct {
	// DID is the agent; Called the name it holds or what the node calls it.
	DID    string `json:"did"`
	Called string `json:"called"`
	// Tenant is where the node serves it over A2A: empty for the Node Agent,
	// its name for an agent that holds one.
	Tenant string `json:"tenant"`
	Model  string `json:"model,omitempty"`
	// HeldUntil is a person's word that nothing is delivered before it.
	HeldUntil time.Time `json:"held_until,omitempty"`
	Delivered time.Time `json:"delivered,omitempty"`
	// "The failure is also quiet by construction."
	// Failing is since when delivering what waits has failed, Tries how many
	// times in a row, and Failure why the last one did: kept with what waits,
	// so it is seen wherever what waits is, and cleared when it is delivered.
	Failing time.Time `json:"failing,omitempty"`
	Tries   int       `json:"tries,omitempty"`
	Failure string    `json:"failure,omitempty"`
	// Shown is, for each phone it was started on as a Live Activity, the time
	// it was due when it was started there (phones.go): held to another time,
	// it is started again before that one, and on a phone that was not reached
	// when it is.
	Shown   map[string]time.Time `json:"shown,omitempty"`
	Waiting []collectedSaid      `json:"waiting"`
}

// startedFor is the time what waits was due when it was started on the phone
// a token starts Live Activities on, and, where the phone is not known, the
// latest it was started for on any.
func (c collectedFor) startedFor(phone string) time.Time {
	if at, known := c.Shown[phone]; known {
		return at
	}
	var latest time.Time
	for _, at := range c.Shown {
		if at.After(latest) {
			latest = at
		}
	}
	return latest
}

// waitOf is how long what is collected for an agent on model waits.
func waitOf(model string) time.Duration {
	switch m := strings.ToLower(model); {
	case strings.Contains(m, "fable"):
		return collectedForFable
	case strings.Contains(m, "opus"):
		return collectedForOpus
	case strings.Contains(m, "sonnet"):
		return collectedForSonnet
	}
	return collectedForLongest()
}

// due is when what waits is delivered if nobody holds or releases it: the
// agent's wait after the first thing that wakes it. What only holds what
// wakes nobody is due at no time, and goes when something that wakes does.
func (c collectedFor) due() time.Time {
	first := slices.IndexFunc(c.Waiting, func(one collectedSaid) bool { return !one.Quiet })
	if first < 0 {
		return time.Time{}
	}
	wait := waitOf(c.Model)
	due := c.Waiting[first].At.Add(wait)
	if after := c.Delivered.Add(wait); !c.Delivered.IsZero() && after.After(due) {
		due = after
	}
	if c.HeldUntil.After(due) {
		due = c.HeldUntil
	}
	return due
}

// collection is everything collected on this node, kept in one file.
type collection struct {
	mu sync.Mutex
	// settling is held for the whole of a delivery, and for the whole of what a
	// person changes: what a person holds, edits or cancels is never also on
	// its way out, and what is on its way out is never changed under it.
	settling sync.Mutex
	path     string
	// 「[Opus 5.5] keys, when the node names an etcd, is where each write is kept
	// 「[Opus 5.5] again, a key for each agent; failed says what it did not take.」」
	keys   collectedKeeper
	failed func(error)
}

// "「[Opus 5.5] our gap is kv」"

// 「[Opus 5.5] collectedKeeper keeps what is collected a key for each agent, by its
// 「[Opus 5.5] DID, the value what collected list says of it: a reader watches the keys」
// 「[Opus 5.5] and has what the node has, without asking it. Set is the whole of it.」」
type collectedKeeper interface {
	Set(whole map[string][]byte) error
}

// 「[Opus 5.5] collectedKeysPrefix is where a node keeps its keys: under its own DID, so
// 「[Opus 5.5] the whole a node sets is its own, and nodes on one etcd keep apart. A」
// 「[Opus 5.5] reader watching /collected/ has every node's.」」
func collectedKeysPrefix(nodeDID string) (string, error) {
	if nodeDID == "" {
		return "", errors.New("this node holds no DID, so what it collects has no prefix in etcd")
	}
	return "/collected/" + nodeDID + "/", nil
}

// 「[Opus 5.5] keep sets the keys to what is held. What they do not take is said;
// 「[Opus 5.5] the file holds it all the same.」」
func (c *collection) keep(held map[string]*collectedFor) {
	if c.keys == nil {
		return
	}
	whole := map[string][]byte{}
	for did, waits := range held {
		one := collectedOf(waits)
		if one == nil {
			continue
		}
		body, err := answerJSON(one)
		if err != nil {
			c.failed(errors.Wrapf(err, "what is collected for %s did not marshal for its key", waits.Called))
			return
		}
		whole[did] = body
	}
	if err := c.keys.Set(whole); err != nil {
		c.failed(err)
	}
}

func (c *collection) read() (map[string]*collectedFor, error) {
	held := map[string]*collectedFor{}
	raw, err := os.ReadFile(c.path)
	if os.IsNotExist(err) {
		return held, nil
	}
	if err != nil {
		return nil, errors.Wrapf(err, "what is collected at %s was not read", c.path)
	}
	if err := json.Unmarshal(raw, &held); err != nil {
		return nil, errors.Wrapf(err, "what is collected at %s is not JSON", c.path)
	}
	// What was kept before a thing said had an id is given one, and kept with it.
	named := false
	for _, waits := range held {
		for at := range waits.Waiting {
			if waits.Waiting[at].ID == "" {
				waits.Waiting[at].ID, named = collectedID(), true
			}
		}
	}
	if named {
		if err := c.write(held); err != nil {
			return nil, err
		}
	}
	return held, nil
}

func (c *collection) write(held map[string]*collectedFor) error {
	raw, err := json.MarshalIndent(held, "", "  ")
	if err != nil {
		return errors.Wrap(err, "what is collected did not marshal")
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return errors.Wrapf(err, "%s was not made to keep what is collected in", filepath.Dir(c.path))
	}
	// Written beside and moved over: a node that stops mid-write keeps the last whole one.
	beside := c.path + ".writing"
	if err := os.WriteFile(beside, raw, 0o600); err != nil {
		return errors.Wrapf(err, "what is collected was not written at %s", beside)
	}
	if err := os.Rename(beside, c.path); err != nil {
		return errors.Wrapf(err, "what is collected was not kept at %s", c.path)
	}
	c.keep(held)
	return nil
}

// change reads what is collected, lets change it, and keeps it.
func (c *collection) change(change func(map[string]*collectedFor) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	held, err := c.read()
	if err != nil {
		return err
	}
	if err := change(held); err != nil {
		return err
	}
	return c.write(held)
}

// theCollection is this node's, kept beside its agents.
func (s *QNTXServer) theCollection() (*collection, error) {
	s.collectedOnce.Do(func() {
		home := ""
		if s.nodeAgent != nil {
			home = s.nodeAgent.home
		} else if at, err := nodeAgentHome(); err == nil {
			home = at
		}
		if home == "" {
			return
		}
		keys := s.collectedKeys
		if keys == nil {
			keys = s.collectedKeysOfNode()
		}
		s.collected = &collection{path: filepath.Join(filepath.Dir(home), collectedFile), keys: keys,
			failed: func(err error) {
				// "but l's instability is normal"
				// 「[Opus 5.5] An ephemeral node away from etcd is as its use expects: said, not a failure.」
				if s.deps.cfg != nil && s.deps.cfg.Node.Ephemeral {
					s.logger.Infow("etcd did not take what is collected, on a node that comes and goes", "error", err)
					return
				}
				s.logger.Errorw("etcd did not take what is collected", "error", err)
				s.noteHandlerFailure(statusline.HandlerFailure{Handler: "etcd-collected", Error: err.Error()})
			}}
		// 「[Opus 5.5] The keys start as the file is, not at the first change.」
		if keys != nil {
			func() {
				s.collected.mu.Lock()
				defer s.collected.mu.Unlock()
				if held, err := s.collected.read(); err == nil {
					s.collected.keep(held)
				}
			}()
		}
	})
	if s.collected == nil {
		return nil, errors.New("this node keeps its agents nowhere, so nothing is collected")
	}
	return s.collected, nil
}

// deliversCollected marks a request as the node delivering what was
// collected: said for the agents that said it, released by a person or due.
type deliversCollected struct{}

// aPersonSpeaks is whether the one a request speaks for is a person: one the
// gate admitted who is no agent by a DID of its own (itsOwnDID). A person's
// session is one, and so is a client a person signed in to, which speaks for
// them. What nobody was admitted for, a delivery of GitHub's or a room's wake,
// is no person's. What the node delivers of what it collected is said as a
// person's is.
func aPersonSpeaks(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.Context().Value(deliversCollected{}) != nil {
		return true
	}
	// "anything from anywhere, I expect to be in the middle always, nothing should be allowed to bypass me ever in any way whatsoever"
	// 「[Opus 5.5] An agent speaks as itself, whoever started its turn: what it says is」
	// 「[Opus 5.5] collected for the person, and goes when they release it.」
	admitted, gated := auth.AdmissionFrom(r.Context())
	if !gated {
		// A node with no gate admits nobody, and whoever speaks there is its
		// person. A turn the node's own wake started names who wrote what
		// woke it (wake_github.go), and that is no person.
		return speakerOf(r.Context()) == ""
	}
	_, noAgent := itsOwnDID(admitted)
	return noAgent != nil
}

// 「[Opus 5.5] throughLaye refuses an agent what only a person says directly: what an」
// 「[Opus 5.5] agent says to another goes through a2a SendMessage, where it is collected」
// 「[Opus 5.5] for the person to release.」
func throughLaye(ctx context.Context, does string) *protocol.Refusal {
	if aPersonSpeaks(sigil.Caller(ctx)) {
		return nil
	}
	return &protocol.Refusal{Why: sigil.NotAllowed, Says: does + " is a person's to do in their own session; an agent says something to another with a2a SendMessage, where it is collected for the person to release"}
}

// startedByAPerson is whether a turn asked for by r is a person talking to the
// agent. A delivery of what was collected is the node's, whoever released it:
// a turn it starts speaks for no one.
func startedByAPerson(r *http.Request) bool {
	return aPersonSpeaks(r) && r.Context().Value(deliversCollected{}) == nil
}

// 「[Opus 5.5] collectSaid collects one thing said by no person, and answers what to tell whoever」
// 「[Opus 5.5] said it. Where am.toml names a laye, laye collects it (atLaye); else this node does」
// 「[Opus 5.5] (here, said). Every way in asks here: where the collection is is chosen once, not by」
// 「[Opus 5.5] each caller, so no way in can keep what the others hand to laye.」
func (s *QNTXServer) collectSaid(ctx context.Context, here collectedFor, said collectedSaid, atLaye layeSaid) (string, error) {
	if s.collectedAtLaye() {
		return s.handToLayeAs(ctx, atLaye)
	}
	due, err := s.collect(here, said)
	if err != nil {
		return "", err
	}
	return collectedSays(here.Called, due), nil
}

// 「[Opus 5.5] collectedAtLaye is whether laye holds what is collected for this node. What collects」
// 「[Opus 5.5] and what reads the collection both ask here.」
//
// "why do you keep needing me"
//
// 「[Fable 5.2] laye collects for the one node it stands in front of. t names laye's origin and」
// 「[Fable 5.2] no laye in front of it, and on 2026-12-13 06:41 what was said to its Node Agent」
// 「[Fable 5.2] was answered: laye answered 404: nothing answers /laye/collected/said on this」
// 「[Fable 5.2] node. A node with no laye in front of it keeps its own collection.」
func (s *QNTXServer) collectedAtLaye() bool {
	return s.layeOrigin() != "" && s.layeInFront()
}

// 「[Fable 5.2] layeInFront is whether am.toml names the laye in front of this node, by its key.」
func (s *QNTXServer) layeInFront() bool {
	return s.deps != nil && s.deps.cfg != nil && strings.TrimSpace(s.deps.cfg.Laye.DID) != ""
}

// 「[Opus 5.5] collectedForPath is where laye answers what waits for a person the node admitted,」
// 「[Opus 5.5] and takes their press at collectedForPath/<act> (laye-front COLLECTED_FOR).」
const collectedForPath = "/laye/collected/for"

// 「[Opus 5.5] atLaye answers act from laye where laye holds what is collected (collected_at_laye.go),」
// 「[Opus 5.5] and from the node's own collection where it does not.」
func (s *QNTXServer) atLaye(act string, answer sigil.Answer) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		if s.collectedAtLaye() {
			return s.askedOfLaye(ctx, act, sent)
		}
		return answer(ctx, sent)
	}
}

// collect keeps what an agent said to another, to be delivered with what else
// is collected for it, and answers when that is if nobody holds or releases it.
func (s *QNTXServer) collect(to collectedFor, said collectedSaid) (time.Time, error) {
	kept, err := s.theCollection()
	if err != nil {
		return time.Time{}, err
	}
	var due time.Time
	err = kept.change(func(held map[string]*collectedFor) error {
		waits, found := held[to.DID]
		if !found {
			waits = &collectedFor{DID: to.DID}
			held[to.DID] = waits
		}
		// What it is called, where it is served and what it runs on are as the node holds them now.
		waits.Called, waits.Tenant, waits.Model = to.Called, to.Tenant, to.Model
		said.ID = collectedID()
		// What waits of a room is its newest wake, and none older than the wait.
		waits.roomItemsGo(said.At)
		said = waits.replacesFromRoom(said)
		// What could never be delivered is not collected: the delivery is one
		// Task, and its first line holds the whole of it (collectedMostBytes),
		// measured as it is stored.
		if whole := storedSize(asOneThing(append(slices.Clone(waits.Waiting), said), letGo{Due: true}, time.Now())); whole > collectedMostBytes {
			return errors.Newf("what is collected for %s would be %d bytes with this, and one delivery holds %d: it was not collected, and %s is told nothing of it",
				to.Called, whole, collectedMostBytes, to.Called)
		}
		waits.Waiting = append(waits.Waiting, said)
		due = waits.due()
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	s.logger.Infow("What an agent said to an agent is collected", "to", to.Called, "from", said.From, "task", said.Task, "wakes", !said.Quiet, "due", stamped(due))
	return due, nil
}

// calledBy is the name the agent whose DID this is holds, or what was given:
// a DID that holds none, or who a delivery of GitHub's says wrote it.
func (s *QNTXServer) calledBy(who string) string {
	if names, err := s.agentNames(); err == nil {
		if at := slices.IndexFunc(names, func(kept agentName) bool { return kept.did == who && !kept.let }); at >= 0 {
			return names[at].name
		}
	}
	if who == "" {
		return "nobody the node admitted"
	}
	return who
}

// collectedSays is why what an agent said was not said to the agent now.
func collectedSays(called string, due time.Time) string {
	return "collected for " + called + ", not said to it now: what agents say to an agent is delivered together, here no sooner than " +
		due.UTC().Format(time.RFC3339) + ", or when a person releases it (collected list)"
}

// theNodeAgentsModel is the model the node holds its Node Agent to run on.
func (s *QNTXServer) theNodeAgentsModel() string {
	if s.deps == nil || s.deps.cfg == nil {
		return ""
	}
	return s.deps.cfg.Agent.Root.Claude.Model
}

// "in truth there is always the Agent name,  and yes indeed that me a person, and in this case ROOT <-- so listen to it"
// 「[Opus 5.5, Fable 5.2] letGo is who let what waits go: a person, by the route they act as or as」
// 「[Opus 5.5, Fable 5.2] ROOT, or the node, as it was due.」
type letGo struct {
	By   string
	Root bool
	Due  bool
	// "and if it was via a live-activity or via ag"
	// 「[Opus 5.5] From is where the person pressed (pressedFrom). Empty says nothing of it.」
	From string
}

// 「[Opus 5.5] letGoBy is the person who decided ctx's release, as the node admitted them」
// 「[Opus 5.5] (decidedBy): ROOT acts as no route.」
func letGoBy(ctx context.Context) letGo {
	r := sigil.Caller(ctx)
	if r == nil {
		return letGo{}
	}
	admitted, ok := auth.AdmissionFrom(r.Context())
	if !ok {
		return letGo{}
	}
	if by := admitted.ActsAs(); by != "" {
		return letGo{By: by, From: pressedFrom(ctx)}
	}
	return letGo{Root: true, From: pressedFrom(ctx)}
}

// 「[Opus 5.5] pressedFromMost is the most runes a client's word for where it pressed is said in.」
const pressedFromMost = 40

// 「[Opus 5.5] mcpPath is where an agent's tools ask the node (a2a_card).」
const mcpPath = "/mcp"

// "whether it was the QNTX-App on the phone, the app's island, or a collected tool"
// 「[Opus 5.5] pressedFrom is where the person pressed for ctx's asking. A collected tool is known by the」
// 「[Opus 5.5] node: it asked over MCP. The island's press says it as the node carries it (HandlePhoneAction).」
// 「[Opus 5.5] Anywhere else it is the client's own word, sent as from: one short line, or nothing.」
func pressedFrom(ctx context.Context) string {
	if r := sigil.Caller(ctx); r != nil && r.URL.Path == mcpPath {
		return "a collected tool"
	}
	said, _ := sigil.Arrived(ctx)["from"].(string)
	said = strings.TrimSpace(said)
	if said == "" || strings.ContainsAny(said, "\r\n") || utf8.RuneCountInString(said) > pressedFromMost {
		return ""
	}
	return said
}

// "and if it was said the previous day or its a very old collect, it may be stated in it as well."
// 「[Opus 5.5, Fable 5.2] saidAt is when one thing was said, as the first line says it: the time, and」
// 「[Opus 5.5, Fable 5.2] the day too when it is not the day it goes on.」
func saidAt(at, now time.Time) string {
	at, now = at.UTC(), now.UTC()
	if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return "at " + at.Format("15:04")
	}
	return "on " + at.Format(time.DateOnly) + " at " + at.Format("15:04")
}

// "ROOT released this to you from the island: Weft said it at 11:25."
// "and i still beliee that all of this can be said in one short sentence"
// 「[Opus 5.5] letGoSays is who let it go, who said it and when: the one sentence what」
// 「[Opus 5.5] goes begins with (laye-said let_go), and where the person pressed when that is known.」
func letGoSays(waiting []collectedSaid, by letGo, now time.Time) string {
	line := "A person released this to you"
	switch {
	case by.Due:
		line = "Released by itself, as it was due"
	case by.Root:
		line = "ROOT released this to you"
	case by.By != "":
		line = by.By + " released this to you"
	}
	if !by.Due && by.From != "" {
		line += " from " + by.From
	}
	names := []string{}
	for _, one := range waiting {
		if !slices.Contains(names, one.From) {
			names = append(names, one.From)
		}
	}
	who := names[0]
	if len(names) > 1 {
		who = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	when := saidAt(waiting[0].At, now)
	if len(waiting) == 1 {
		return line + ": " + who + " said it " + when + "."
	}
	return line + ": " + who + " said it, the first " + when + "."
}

// 「[Opus 5.5, Fable 5.2] asOneThing is everything that goes to an agent, as the one thing said to it.」
func asOneThing(waiting []collectedSaid, by letGo, now time.Time) string {
	var said strings.Builder
	said.WriteString(letGoSays(waiting, by, now))
	if slices.ContainsFunc(waiting, func(one collectedSaid) bool { return one.Edited }) {
		said.WriteString(" A person changed what is marked so.")
	}
	said.WriteString("\n")
	for _, one := range waiting {
		changed := ""
		if one.Edited {
			changed = ", changed by a person"
		}
		said.WriteString("\n" + one.From + ", " + one.At.UTC().Format(time.RFC3339) + changed + ":\n" + one.Says + "\n")
	}
	return said.String()
}

// deliverCollected says everything that waits for the agent did to it, as one
// thing, and ends each Task it was said as. Nothing waiting is nothing done.
// authored, when a person gave it, is the whole of what the agent receives.
// only, when a person named them, are the ids of what goes: what they saw, and
// nothing that was collected since. dueAt, when it is not zero, is the moment
// it is asked at: what is not due then, held since it was looked at, stays.
func (s *QNTXServer) deliverCollected(ctx context.Context, did, authored string, only []string, dueAt time.Time) (int, error) {
	kept, err := s.theCollection()
	if err != nil {
		return 0, err
	}
	kept.settling.Lock()
	defer kept.settling.Unlock()
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	if err != nil {
		return 0, err
	}
	waits, found := held[did]
	if !found || len(waits.Waiting) == 0 {
		return 0, nil
	}
	if !dueAt.IsZero() {
		// Asked because it was due: what a person took out of it since may have
		// left only what wakes nobody, which is due at no time and stays.
		if due := waits.due(); due.IsZero() || dueAt.Before(due) {
			return 0, nil
		}
	}
	delivering := slices.Clone(waits.Waiting)
	if len(only) > 0 {
		delivering = slices.DeleteFunc(delivering, func(one collectedSaid) bool { return !slices.Contains(only, one.ID) })
		if len(delivering) == 0 {
			return 0, errors.Newf("nothing that waits for %s is among %s", waits.Called, strings.Join(only, ", "))
		}
	}
	// 「[Opus 5.5, Fable 5.2] What goes for being due is let go by nobody; else by whoever released it.」
	by := letGo{Due: true}
	if dueAt.IsZero() {
		by = letGoBy(ctx)
	}
	receives := asOneThing(delivering, by, time.Now())
	if strings.TrimSpace(authored) != "" {
		receives = authored
	}

	// Said over the node's own A2A, as what a person says is: the agent's
	// turn, or its status row, as it is for anything said to it.
	as := auth.Admitted(auth.LevelRoot)
	said := context.WithValue(auth.WithAdmission(ctx, as), deliversCollected{}, true)
	// Every way delivering what waits fails is kept with it, whoever asked
	// for it: the node when it was due, or a person releasing it.
	notDelivered := func(failure error) (int, error) {
		tries, since, notKept := s.failedToDeliver(kept, did, failure, time.Now())
		failed := errors.Wrapf(failure, "%s, try %d since %s", waits.Called, tries, stamped(since))
		return 0, errors.WithSecondaryError(failed, notKept)
	}
	client, _, refused := s.ownClient(said, waits.Tenant)
	if refused != nil {
		return notDelivered(errors.Newf("what is collected for %s was not delivered: %s", waits.Called, refused.GetSays()))
	}
	defer func() { _ = client.Destroy() }()
	message := a2asdk.NewMessage(a2asdk.MessageRoleUser, a2asdk.NewTextPart(receives))
	returns := true
	answered, err := client.SendMessage(said, &a2asdk.SendMessageRequest{Message: message, Config: &a2asdk.SendMessageConfig{ReturnImmediately: returns}})
	if err != nil {
		return notDelivered(errors.Wrapf(err, "what is collected for %s was not delivered", waits.Called))
	}
	carried := ""
	if info := answered.TaskInfo(); info.TaskID != "" {
		carried = string(info.TaskID)
	}

	now := time.Now()
	if err := kept.change(func(held map[string]*collectedFor) error {
		waits, found := held[did]
		if !found {
			return nil
		}
		// What was said while this was delivered waits for the next.
		waits.Waiting = slices.DeleteFunc(waits.Waiting, func(one collectedSaid) bool {
			return slices.ContainsFunc(delivering, func(sent collectedSaid) bool { return sent.ID == one.ID })
		})
		waits.Delivered, waits.HeldUntil = now, time.Time{}
		waits.Failing, waits.Tries, waits.Failure = time.Time{}, 0, ""
		return nil
	}); err != nil {
		return 0, err
	}
	lines := s.systemTasks(did)
	for _, one := range delivering {
		if one.Task == "" {
			continue
		}
		if err := s.endTask(lines, one.Task, a2asdk.TaskStateCompleted, did, "", "delivered to "+waits.Called+" with what else was collected, as Task "+carried, ""); err != nil {
			s.logger.Errorw("A Task collected and delivered was not ended", "task", one.Task, "to", waits.Called, "error", err)
		}
	}
	s.logger.Infow("What was collected for an agent is delivered", "to", waits.Called, "things", len(delivering), "task", carried)
	return len(delivering), nil
}

// keepDeliveringCollected delivers what is due until the node stops. Every
// try that failed is said, each time: a failure said once, and then not while
// it kept failing the same way, read as a queue that was well while it was
// stuck (Lamplighter's, every minute for nine hours, 2026-11-14).
func (s *QNTXServer) keepDeliveringCollected() {
	tick := time.NewTicker(collectedLooked)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			if err := s.deliverDue(time.Now()); err != nil {
				s.logger.Errorw("What is collected and due was not delivered", "error", err)
			}
		}
	}
}

// failedToDeliver keeps with what waits for did that delivering it failed:
// since when, how many times in a row, and why the last time. It answers the
// tries and since.
func (s *QNTXServer) failedToDeliver(kept *collection, did string, failure error, now time.Time) (int, time.Time, error) {
	tries, since := 0, time.Time{}
	err := kept.change(func(held map[string]*collectedFor) error {
		waits, found := held[did]
		if !found {
			return nil
		}
		if waits.Failing.IsZero() {
			waits.Failing = now
		}
		waits.Tries++
		waits.Failure = failure.Error()
		tries, since = waits.Tries, waits.Failing
		return nil
	})
	return tries, since, err
}

// deliverDue delivers what is due at now, for every agent something waits for.
func (s *QNTXServer) deliverDue(now time.Time) error {
	kept, err := s.theCollection()
	if err != nil {
		return nil
	}
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	if err != nil {
		return err
	}
	failed := []string{}
	// What waits of a room and is older than the wait is let go of, each look.
	let := map[string]int{}
	if err := kept.change(func(held map[string]*collectedFor) error {
		for did, waits := range held {
			if gone := waits.roomItemsGo(now); len(gone) > 0 {
				let[did] = len(gone)
			}
		}
		return nil
	}); err != nil {
		failed = append(failed, err.Error())
	}
	for did, n := range let {
		s.logger.Infow("What waited of a room is let go of: it is older than the wait, and the room holds it", "to", held[did].Called, "things", n)
	}
	kept.mu.Lock()
	held, err = kept.read()
	kept.mu.Unlock()
	if err != nil {
		return err
	}
	for did, waits := range held {
		// What is due at no time holds nothing that wakes, and is not delivered for itself.
		if due := waits.due(); due.IsZero() || now.Before(due) {
			continue
		}
		// What failed is kept with what waits where it was tried (deliverCollected).
		if _, err := s.deliverCollected(s.ctx, did, "", nil, now); err != nil {
			failed = append(failed, err.Error())
		}
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

func (s *QNTXServer) collectedSignum() sigil.Signum {
	to := &protocol.Param{Name: "to", Required: true, Says: "The agent it waits for, by the name it holds or what the node calls it, as collected list gives it."}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "collected",
			Description: "What agents said to an agent, collected: it is delivered together, after the agent's wait, and a person sees it, holds it longer or releases it.",
			Tags:        []string{"agents", "collected"},
			Oasf:        []string{"ai_ml_engineering/agent_orchestration/multi_agent_coordination"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   "What waits for each agent: who said it, what, when, and when it is delivered if nobody holds or releases it.",
					Answer: "protocol.CollectedAll",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: collectedPath},
				},
				{
					Name: "hold",
					Does: "Holds what waits for an agent: nothing collected for it is delivered before the moment said. A person's to say.",
					Takes: []*protocol.Param{to,
						{Name: "until", Required: true, Says: "The moment nothing is delivered before, RFC3339."},
					},
					Answer: "protocol.CollectedAll",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: collectedPath + "/hold"},
				},
				{
					Name: "release",
					Does: "Delivers what waits for an agent now, as one thing said to it. A person's to say.",
					Takes: []*protocol.Param{to,
						{Name: "says", Says: "The whole of what the agent receives, as the person wrote it. Empty delivers what waits as the node puts it together."},
						{Name: "ids", Says: "The things said that go, by id, separated by commas: what the person saw. Empty is everything that waits. What is not among them waits on."},
						{Name: "drawn", Says: "What the person saw, as a press was drawn with it: what waits now is said to have changed, and nothing is done, unless it is still that."},
						{Name: "from", Says: "Where the person pressed, as their client says it: the QNTX-App, QNTX's page. The agent is told it in the sentence what goes begins with. The island and a collected tool are named by the node itself."},
					},
					Answer: "protocol.CollectedAll",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: collectedPath + "/release"},
				},
				{
					Name: "edit",
					Does: "Changes what one thing that waits says: the agent receives what the person left there. A person's to say.",
					Takes: []*protocol.Param{to,
						{Name: "id", Required: true, Says: "The thing said, by its id, as collected list gives it."},
						{Name: "says", Required: true, Says: "What it says from now on."},
					},
					Answer: "protocol.CollectedAll",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: collectedPath + "/edit"},
				},
				{
					Name:   "later",
					Does:   "Passes what waits for an agent to the next delivery: it is held one more of the agent's waits past when it was due. A person's to say.",
					Takes:  []*protocol.Param{to},
					Answer: "protocol.CollectedAll",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: collectedPath + "/later"},
				},
				{
					Name: "cancel",
					Does: "Cancels what waits for an agent: it is never delivered, and each Task it was said as ends canceled. A person's to say.",
					Takes: []*protocol.Param{to,
						{Name: "id", Says: "One thing said, by its id. Empty cancels everything that waits for the agent."},
						{Name: "drawn", Says: "What the person saw, as a press was drawn with it: what waits now is said to have changed, and nothing is done, unless it is still that."},
					},
					Answer: "protocol.CollectedAll",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: collectedPath + "/cancel"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"list": s.atLaye("list", s.collectedList), "hold": s.atLaye("hold", s.collectedHold), "release": s.atLaye("release", s.collectedRelease),
			"edit": s.atLaye("edit", s.collectedEdit), "later": s.atLaye("later", s.collectedLater), "cancel": s.atLaye("cancel", s.collectedCancel),
		},
	}
}

func stamped(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

func (s *QNTXServer) collectedList(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	answer := &protocol.CollectedAll{Collected: []*protocol.Collected{}}
	kept, err := s.theCollection()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	for _, waits := range held {
		if one := collectedOf(waits); one != nil {
			answer.Collected = append(answer.Collected, one)
		}
	}
	slices.SortFunc(answer.Collected, func(a, b *protocol.Collected) int { return strings.Compare(a.GetTo(), b.GetTo()) })
	return answer, nil
}

// 「[Opus 5.5] collectedOf is what collected list says of what waits for one agent,
// 「[Opus 5.5] and nil when nothing waits for it and nothing is held.」」
func collectedOf(waits *collectedFor) *protocol.Collected {
	if len(waits.Waiting) == 0 && waits.HeldUntil.IsZero() {
		return nil
	}
	one := &protocol.Collected{
		To: waits.Called, Did: waits.DID, Model: waits.Model, Waits: waitOf(waits.Model).String(),
		Due: stamped(waits.due()), HeldUntil: stamped(waits.HeldUntil), Delivered: stamped(waits.Delivered),
		Waiting:      []*protocol.CollectedSaid{},
		FailingSince: stamped(waits.Failing), Tries: int32(waits.Tries), Failure: waits.Failure,
	}
	for _, said := range waits.Waiting {
		one.Waiting = append(one.Waiting, &protocol.CollectedSaid{From: said.From, Says: said.Says, At: stamped(said.At), Task: said.Task, Id: said.ID, Edited: said.Edited, FromDid: said.FromDID})
	}
	return one
}

// aPersonsToSay is nil when a person asks, and why not otherwise: what waits
// is held and released by a person, and by no agent.
// 「[Fable 5.2] A connector is admitted as the person who signed it in, and read as that」
// 「[Fable 5.2] person it released, held, canceled and edited what waits: whatever held the」
// 「[Fable 5.2] connector, ChatGPT or an agent with claude.ai's, released its own words. A」
// 「[Fable 5.2] press is the person's, in their own session.」
func aPersonsToSay(ctx context.Context, does string) *protocol.Refusal {
	if _, connector := aConnectorSpeaks(sigil.Caller(ctx)); connector {
		return &protocol.Refusal{Why: sigil.NotAllowed, Says: "collected " + does + " is a person's to say in their own session, and this asks through a connector"}
	}
	if aPersonSpeaks(sigil.Caller(ctx)) {
		return nil
	}
	return &protocol.Refusal{Why: sigil.NotAllowed, Says: "collected " + does + " is a person's to say, and this asks as an agent"}
}

// "a press never asks what the person did not see"
//
// drawnOf is what a person saw of what waits, as a press is drawn with it:
// each thing said, by its id and its words. Something come in, gone or
// edited since is something else.
func drawnOf(waiting []collectedSaid) string {
	sum := sha256.New()
	for _, one := range waiting {
		sum.Write([]byte(one.ID + "\x00" + one.Says + "\x00"))
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}

// changedSince is the refusal of a press drawn with something other than what waits now.
func changedSince(to string) *protocol.Refusal {
	return &protocol.Refusal{Why: sigil.NotAllowed, Param: "drawn", Says: "what waits for " + to + " changed since it was drawn: press again"}
}

// stillAsDrawn is the ids of what waits for did, when that is still what was
// drawn, and a refusal when it is not.
func (s *QNTXServer) stillAsDrawn(did, to, drawn string) ([]string, *protocol.Refusal) {
	kept, err := s.theCollection()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	waits := held[did]
	if waits == nil || len(waits.Waiting) == 0 || drawnOf(waits.Waiting) != drawn {
		return nil, changedSince(to)
	}
	ids := make([]string, 0, len(waits.Waiting))
	for _, one := range waits.Waiting {
		ids = append(ids, one.ID)
	}
	return ids, nil
}

// collectedNamed is the DID of the agent something waits for under name, or under its DID.
func (s *QNTXServer) collectedNamed(name string) (string, *protocol.Refusal) {
	kept, err := s.theCollection()
	if err != nil {
		return "", &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	if err != nil {
		return "", &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	// By its DID first: a name is held by whoever holds it now, and what
	// stands on a phone names the agent it was started for.
	if _, found := held[strings.TrimSpace(name)]; found {
		return strings.TrimSpace(name), nil
	}
	for did, waits := range held {
		if strings.EqualFold(waits.Called, strings.TrimSpace(name)) {
			return did, nil
		}
	}
	return "", &protocol.Refusal{Why: sigil.NotFound, Param: "to", Says: "nothing is collected for " + name}
}

func (s *QNTXServer) collectedHold(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := aPersonsToSay(ctx, "hold"); refused != nil {
		return nil, refused
	}
	until, err := time.Parse(time.RFC3339, strings.TrimSpace(sent["until"]))
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "until", Says: "until is a moment, as RFC3339, and this said " + sent["until"]}
	}
	did, refused := s.collectedNamed(sent["to"])
	if refused != nil {
		return nil, refused
	}
	kept, err := s.theCollection()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.settling.Lock()
	defer kept.settling.Unlock()
	if err := kept.change(func(held map[string]*collectedFor) error {
		held[did].HeldUntil = until
		return nil
	}); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	by, client := decidedBy(ctx)
	s.logger.Infow("What is collected for an agent is held by a person", "to", did, "until", until.UTC().Format(time.RFC3339), "by", by, "client_named_itself", client)
	return s.collectedList(ctx, sent)
}

func (s *QNTXServer) collectedRelease(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := aPersonsToSay(ctx, "release"); refused != nil {
		return nil, refused
	}
	did, refused := s.collectedNamed(sent["to"])
	if refused != nil {
		return nil, refused
	}
	// ids that name nothing are no way to say everything: left out says that.
	only := idsOf(sent["ids"])
	if sent["ids"] != "" && len(only) != len(strings.Split(sent["ids"], ",")) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "ids", Says: "ids names each thing said that goes, separated by commas, and this names nothing in one of its places: leave it out to release everything that waits"}
	}
	if sent["drawn"] != "" {
		as, refused := s.stillAsDrawn(did, sent["to"], sent["drawn"])
		if refused != nil {
			return nil, refused
		}
		// What goes is what was drawn, or what of it the person named: what
		// comes in from here on waits on.
		if len(only) == 0 {
			only = as
		}
	}
	went, err := s.deliverCollected(ctx, did, sent["says"], only, time.Time{})
	if err != nil {
		by, client := decidedBy(ctx)
		s.logger.Errorw("What a person released was not delivered", "to", did, "by", by, "client_named_itself", client, "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	// Said only when something went, and by how many this release delivered:
	// a release of what holds nothing delivers nothing.
	if went > 0 {
		by, client := decidedBy(ctx)
		s.logger.Infow("What is collected for an agent is released by a person", "to", did, "things", went, "things_named", len(only),
			"authored", strings.TrimSpace(sent["says"]) != "", "by", by, "client_named_itself", client)
	}
	return s.collectedList(ctx, sent)
}

// "DELAY QUICKLY (GET'S COLLECTED WITH THE NEXT BATCH)"
// What comes in before then joins what waits, and goes out with it.
func (s *QNTXServer) collectedLater(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := aPersonsToSay(ctx, "later"); refused != nil {
		return nil, refused
	}
	did, refused := s.collectedNamed(sent["to"])
	if refused != nil {
		return nil, refused
	}
	kept, err := s.theCollection()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.settling.Lock()
	defer kept.settling.Unlock()
	var until time.Time
	if err := kept.change(func(held map[string]*collectedFor) error {
		waits := held[did]
		if due := waits.due(); !due.IsZero() {
			waits.HeldUntil = due.Add(waitOf(waits.Model))
			until = waits.HeldUntil
		}
		return nil
	}); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	// Said only when it was delayed: what holds nothing that is due has no time to move.
	if !until.IsZero() {
		by, client := decidedBy(ctx)
		s.logger.Infow("What is collected for an agent is delayed by a person", "to", did, "until", stamped(until), "by", by, "client_named_itself", client)
	}
	return s.collectedList(ctx, sent)
}

// "CANCELS THE MESSAGE"
func (s *QNTXServer) collectedCancel(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := aPersonsToSay(ctx, "cancel"); refused != nil {
		return nil, refused
	}
	did, refused := s.collectedNamed(sent["to"])
	if refused != nil {
		return nil, refused
	}
	kept, err := s.theCollection()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.settling.Lock()
	defer kept.settling.Unlock()
	id := strings.TrimSpace(sent["id"])
	if id == "" && sent["id"] != "" {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "id", Says: "id names one thing said, and this is nothing but space: leave it out to cancel everything that waits"}
	}
	kept.mu.Lock()
	held, err := kept.read()
	kept.mu.Unlock()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if sent["drawn"] != "" && drawnOf(held[did].Waiting) != sent["drawn"] {
		return nil, changedSince(sent["to"])
	}
	called := held[did].Called
	canceled := slices.DeleteFunc(slices.Clone(held[did].Waiting), func(one collectedSaid) bool { return id != "" && one.ID != id })
	if id != "" && len(canceled) == 0 {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "id", Says: "nothing that waits for " + sent["to"] + " is " + id}
	}
	// Each Task ends canceled before the thing said is let go of: one that did
	// not end keeps what it was said as waiting, to be canceled again.
	lines := s.systemTasks(did)
	for _, one := range canceled {
		if one.Task == "" {
			continue
		}
		if err := s.endTask(lines, one.Task, a2asdk.TaskStateCanceled, did, "", "", "a person canceled it before it was delivered to "+called); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "Task " + one.Task + " did not end canceled, so what it was said as still waits: " + err.Error()}
		}
	}
	if err := kept.change(func(held map[string]*collectedFor) error {
		waits := held[did]
		waits.Waiting = slices.DeleteFunc(waits.Waiting, func(one collectedSaid) bool {
			return slices.ContainsFunc(canceled, func(gone collectedSaid) bool { return gone.ID == one.ID })
		})
		if len(waits.Waiting) == 0 {
			waits.HeldUntil = time.Time{}
		}
		return nil
	}); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	by, client := decidedBy(ctx)
	s.logger.Infow("What was collected for an agent is canceled by a person", "to", did, "things", len(canceled), "by", by, "client_named_itself", client)
	return s.collectedList(ctx, sent)
}

// "I AUTHOR, I CHANGE WHATEVER I WANT ABOUT WHAT AN AGENT RECEIVES"
func (s *QNTXServer) collectedEdit(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := aPersonsToSay(ctx, "edit"); refused != nil {
		return nil, refused
	}
	did, refused := s.collectedNamed(sent["to"])
	if refused != nil {
		return nil, refused
	}
	kept, err := s.theCollection()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	kept.settling.Lock()
	defer kept.settling.Unlock()
	found := false
	if err := kept.change(func(held map[string]*collectedFor) error {
		for at := range held[did].Waiting {
			if one := &held[did].Waiting[at]; one.ID != "" && one.ID == sent["id"] {
				one.Says, one.Edited, found = sent["says"], true, true
			}
		}
		return nil
	}); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if !found {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "id", Says: "nothing that waits for " + sent["to"] + " is " + sent["id"]}
	}
	return s.collectedList(ctx, sent)
}

// namedItself is how a client named itself, as fit for a log: the page, or
// what stands on a phone. It is the client's own word and proves nothing, so
// it is written as that and never as who decided; cut where it runs long, and
// with nothing in it that would start a line of its own.
func namedItself(r *http.Request) string {
	if r == nil {
		return ""
	}
	said := strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, r.UserAgent())
	if cut := []rune(said); len(cut) > 120 {
		said = string(cut[:120]) + "…"
	}
	return said
}

// decidedBy is who decided something about what waits, as the node admitted
// them, and how the client they decided from named itself.
func decidedBy(ctx context.Context) (by, client string) {
	r := sigil.Caller(ctx)
	if r == nil {
		return "", ""
	}
	// Who the node admitted: the route they act as, and for ROOT, who acts as no route, who they are.
	if admitted, ok := auth.AdmissionFrom(r.Context()); ok {
		by = admitted.ActsAs()
		if by == "" {
			by = admitted.Identity
		}
	}
	return by, namedItself(r)
}

// idsOf is the ids a person named, separated by commas.
func idsOf(said string) []string {
	ids := []string{}
	for _, one := range strings.Split(said, ",") {
		if id := strings.TrimSpace(one); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
