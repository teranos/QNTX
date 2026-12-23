package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/server/auth"
)

// "To approve each time"
//
// A session of an agent's in herdr-core (claudecode, hcsession.go) that waits
// on a person stands on ROOT's phones, with Allow and Deny. A press is typed
// into the session as a person at its terminal would: Enter takes what the
// prompt offers first, Esc refuses it.

// sessionWaitsPrefix names the Live Activity of a session waiting on a person.
const sessionWaitsPrefix = "session/"

func sessionWaits(terminal string) string { return sessionWaitsPrefix + terminal }

// sessionsAnswerPath takes a press on a session that waits on a person.
const sessionsAnswerPath = "/api/agents/session/answer"

// What each press is typed into the session as.
var sessionKeys = map[string][]string{"allow": {"enter"}, "deny": {"esc"}}

// 「[Opus 5.5] sessionWaitedOn is how long a turn waits on its person, as the session's」
// 「[Opus 5.5] turn does (claudecode, sessionWaitsOnAPerson).」
const sessionWaitedOn = time.Hour

// sessionStartedOn is each phone a waiting session was started on, for the
// moment it began to wait: a new wait is a new one.
var sessionStartedOn sync.Map

// sessionsBlocked is every agent's session in herdr-core that waits on a
// person. A node that keeps no core has none.
//
// 「[Opus 5.5] Root's core holds the Node Agent's, and since herdr phase 3 the agents' core」
// 「[Opus 5.5] holds every other agent's: both are read, each as its feed last heard it.」
func (s *QNTXServer) sessionsBlocked(ctx context.Context) ([]blockedSession, error) {
	blocked := []blockedSession{}
	for _, c := range s.coresServing() {
		within, done := context.WithTimeout(ctx, shownWithin)
		terminals, err := terminalsOf(within, c)
		done()
		if err != nil {
			return nil, err
		}
		blocked = append(blocked, blockedIn(terminals, c.core, c.core.Socket != "")...)
	}
	return blocked, nil
}

// sessionSays is what a waiting session says it waits for.
func sessionSays(t herdr.Terminal) string {
	says := strings.TrimSpace(t.Status.Kind + ": " + t.Status.Msg)
	says = strings.TrimPrefix(says, ": ")
	if says == "" {
		says = "it waits on you"
	}
	if cut := []rune(says); len(cut) > 200 {
		says = string(cut[:200]) + "…"
	}
	return says
}

// sessionShown is what the Live Activity of a waiting session shows: what it
// waits for, and Allow and Deny.
func sessionShown(b blockedSession) waitsShown {
	t := b.Terminal
	press := func(option string) map[string]string {
		return map[string]string{"terminal": t.Name, "since": strconv.FormatInt(t.StatusMS, 10), "option": option}
	}
	return waitsShown{
		// 「[Opus 5.5] The island says it, then the title: the title is empty, so it reads whole.」
		Says: whoWaitsOnYou(b), Preview: sessionSays(t), Segments: []waitsSegment{},
		// 「[Opus 5.5] Counted down to when the turn stops waiting on the person (claudecode, sessionWaitsOnAPerson).」
		Due: float64(time.UnixMilli(t.StatusMS).Add(sessionWaitedOn).Unix()),
		Presses: []waitsPress{
			{Says: "Allow", Does: "approve", Then: "allowed", Path: sessionsAnswerPath, Sent: press("allow")},
			{Says: "Deny", Does: "cancel", Then: "denied", Path: sessionsAnswerPath, Sent: press("deny")},
		},
	}
}

// 「[Opus 5.5] whoWaitsOnYou is who the island says waits: the Node Agent in root's core,」
// 「[Opus 5.5] an agent in the agents' core.」
func whoWaitsOnYou(b blockedSession) string {
	if b.agents {
		return "An agent waits on you"
	}
	return "The Node Agent waits on you"
}

// showSessionsBlocked starts the Live Activity of each waiting session on each
// of ROOT's phones it does not stand on.
func (s *QNTXServer) showSessionsBlocked(ctx context.Context, live map[string]started, now time.Time) error {
	blocked, err := s.sessionsBlocked(ctx)
	if err != nil || len(blocked) == 0 {
		return err
	}
	tokens, err := s.phones()
	if err != nil {
		return err
	}
	shows, err := s.theShower()
	if err != nil {
		return err
	}
	failed := []string{}
	for _, t := range blocked {
		waits := sessionWaits(t.Name)
		for _, token := range tokens {
			key := token + "\x00" + waits
			if since, begun := sessionStartedOn.Load(key); begun && since.(int64) == t.StatusMS {
				continue
			}
			if standsOn(live, waits, token, false) {
				sessionStartedOn.Store(key, t.StatusMS)
				continue
			}
			within, done := context.WithTimeout(ctx, shownWithin)
			_, err := shows.Show(within, apns.Activity{
				Token: token, Event: apns.ActivityStarts, Type: waitsType,
				Attributes: waitsOf{Waits: waits, Kind: "session", Title: ""},
				State:      islandShown{Waits: waits, Shown: sessionShown(t)},
				Title:      whoWaitsOnYou(t), Body: sessionSays(t.Terminal),
				Stale: now.Add(time.Hour), Expires: now.Add(time.Hour),
			})
			done()
			var gone *apns.Refused
			switch {
			case err == nil:
				sessionStartedOn.Store(key, t.StatusMS)
				s.logger.Infow("A session that waits on a person is on ROOT's phone", "terminal", t.Name, "waits_for", sessionSays(t.Terminal))
			case errors.As(err, &gone) && gone.Gone:
				if err := s.nodeRecords().nodeRecord(s.nodeActor(), phonesSubject, token, "_", map[string]any{"platform": "ios", "gone": true}); err != nil {
					failed = append(failed, err.Error())
				}
			default:
				failed = append(failed, err.Error())
			}
		}
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return errors.New(strings.Join(slices.Compact(failed), "; "))
	}
	return nil
}

// sessionStandsAs is what one standing for terminal shows now, or, when the
// session no longer waits, what became of it.
func sessionStandsAs(blocked []blockedSession, terminal string) (*waitsShown, string) {
	i := slices.IndexFunc(blocked, func(t blockedSession) bool { return t.Name == terminal })
	if i < 0 {
		return nil, "went on"
	}
	shown := sessionShown(blocked[i])
	return &shown, ""
}

// HandleSessionAnswer takes one press on a session that waits on a person:
// the human's, at ROOT, as HandleApprovalAnswer takes one. It is typed into
// the session only while it still waits as it did when the press was shown.
func (s *QNTXServer) HandleSessionAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("answers-post-and-this-was-4", "sessions-answer-path", sessionsAnswerPath, "method", r.Method))
		return
	}
	admitted, ok := auth.AdmissionFrom(r.Context())
	switch {
	case !ok:
		writeError(w, http.StatusUnauthorized, governance.Say("a-session-that-waits-on-a-person"))
		return
	case aToken(admitted):
		writeError(w, http.StatusForbidden, governance.Say("a-session-that-waits-on-a-person-2", "admitted", admitted.ActsAs()))
		return
	case !admitted.IsRoot():
		writeError(w, http.StatusForbidden, governance.Say("the-agents-sessions-are-roots-and-this", "level-name", admitted.LevelName()))
		return
	}
	var sent struct {
		Terminal string `json:"terminal"`
		Since    string `json:"since"`
		Option   string `json:"option"`
	}
	if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
		writeError(w, http.StatusBadRequest, governance.Say("what-was-sent-is-not-a-json-4", "error", err.Error()))
		return
	}
	keys, known := sessionKeys[sent.Option]
	if !known {
		writeError(w, http.StatusBadRequest, governance.Say("no-press-is-a-session-is-allowed", "option", strconv.Quote(sent.Option)))
		return
	}
	blocked, err := s.sessionsBlocked(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	i := slices.IndexFunc(blocked, func(t blockedSession) bool { return t.Name == sent.Terminal })
	if i < 0 {
		writeError(w, http.StatusNotFound, governance.Say("waits-on-nobody-2", "terminal", sent.Terminal))
		return
	}
	if strconv.FormatInt(blocked[i].StatusMS, 10) != sent.Since {
		writeError(w, http.StatusConflict, governance.Say("waits-on-something-else-now", "terminal", sent.Terminal, "terminal2", sessionSays(blocked[i].Terminal)))
		return
	}
	// 「[Opus 5.5] The press is typed in the core that holds the session.」
	if err := blocked[i].core.Call(r.Context(), "terminal.keys", map[string]any{"terminal": sent.Terminal, "keys": keys}, nil); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// A press goes into an agent's session: who pressed, what, and what it
	// waited for stand in the node's log.
	s.logger.Infow("A session that waited on a person is answered by the human", "terminal", sent.Terminal,
		"option", sent.Option, "waited_for", sessionSays(blocked[i].Terminal), "by", admitted.Identity, "client_named_itself", namedItself(r))
	respond(w, s.logger, http.StatusOK, map[string]string{"terminal": sent.Terminal, "did": sent.Option})
}
