package server

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "A signature proves the key, and nothing reusable leaves the node."
//
// "i dont want agents to ever thing they are blcoked"
//
// An agent the node runs reaches the node at a door of its own: a listener on
// this machine's loopback, opened for that agent alone. What arrives there is
// that agent. Nothing is handed to it, so nothing it holds reaches the node
// from anywhere else.

// doorFile is where the port of an agent's door is kept in its home, so its
// ground, built once with where the node is, finds the node at the same door
// after a restart.
const doorFile = "door"

// agentDoors is every door this node opened, by the DID of the agent it is for.
type agentDoors struct {
	mu    sync.Mutex
	byDID map[string]*agentDoor
	// byHome is the door an agent's ground reaches the node at, by its home.
	byHome map[string]string
	// turns is, by agent DID, how many of its turns run now that a person
	// started, and how many nobody did.
	turns map[string]*turnsRunning
}

// turnsRunning counts an agent's turns running now, by who started them.
type turnsRunning struct{ byPerson, byNoPerson int }

// "I said it here. Release it."
//
// onAPersonsWord marks what arrives at an agent's door while a person is
// talking to it: what the agent does in that turn, it does on their word.
type onAPersonsWord struct{}

// aPersonsTurn counts a turn of the agent with did as running until the
// returned func is called: started by a person, or by none.
func (s *QNTXServer) aPersonsTurn(did string, byPerson bool) func() {
	s.doors.mu.Lock()
	defer s.doors.mu.Unlock()
	if s.doors.turns == nil {
		s.doors.turns = map[string]*turnsRunning{}
	}
	running := s.doors.turns[did]
	if running == nil {
		running = &turnsRunning{}
		s.doors.turns[did] = running
	}
	if byPerson {
		running.byPerson++
	} else {
		running.byNoPerson++
	}
	return func() {
		s.doors.mu.Lock()
		defer s.doors.mu.Unlock()
		if byPerson {
			running.byPerson--
		} else {
			running.byNoPerson--
		}
	}
}

// speaksForAPerson is whether every turn of the agent with did running now is
// one a person started: a turn nobody started running beside it speaks for no one.
func (s *QNTXServer) speaksForAPerson(did string) bool {
	s.doors.mu.Lock()
	defer s.doors.mu.Unlock()
	running := s.doors.turns[did]
	return running != nil && running.byPerson > 0 && running.byNoPerson == 0
}

// agentDoor is one agent's door: where it answers, and the agent it admits.
type agentDoor struct {
	url   string
	grant atomicGrant
	// 「[Fable 5.2] reached is whether the agent's Claude Code asked for the node's MCP here」
	// 「[Fable 5.2] since the node started: one that gave up on the node asks no more.」
	reached atomic.Bool
}

// 「[Fable 5.2] agentReached is whether the Claude Code of the agent with did reached the node」
// 「[Fable 5.2] at its door since the node started.」
func (s *QNTXServer) agentReached(did string) bool {
	s.doors.mu.Lock()
	defer s.doors.mu.Unlock()
	door, open := s.doors.byDID[did]
	return open && door.reached.Load()
}

// atomicGrant is the grant a door admits, replaced when the agent is named again.
type atomicGrant struct {
	mu    sync.RWMutex
	grant auth.Grant
}

func (g *atomicGrant) load() auth.Grant {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.grant
}

func (g *atomicGrant) store(grant auth.Grant) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.grant = grant
}

// openDoor gives agent a door admitting grant, or the one it already has with
// grant admitted from now. keepIn is the home its port is kept in, so the door
// stays where its ground was built to reach it; empty, the door is wherever
// loopback has room.
func (s *QNTXServer) openDoor(agent *rootAgent, grant auth.Grant, keepIn string) error {
	s.doors.mu.Lock()
	defer s.doors.mu.Unlock()
	if s.doors.byDID == nil {
		s.doors.byDID, s.doors.byHome = map[string]*agentDoor{}, map[string]string{}
	}
	if held, open := s.doors.byDID[grant.DID]; open {
		held.grant.store(grant)
		agent.door = held.url
		return nil
	}
	listener, err := listenAtKept(keepIn)
	if err != nil {
		return err
	}
	at := listener.Addr().String()
	door := &agentDoor{url: "http://" + at}
	door.grant.store(grant)
	served := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A page in a browser names where it came from; an agent's harness
			// names nothing. A Host other than the door's own is a name that
			// was made to resolve here.
			if r.Header.Get("Origin") != "" || r.Host != at {
				http.Error(w, governance.Say("this-door-is-reached-by-its-agent"), http.StatusForbidden)
				return
			}
			held := door.grant.load()
			// 「[Opus 5.5, Fable 5.2] An agent that is ROOT's speaks for who ROOT is now: a node hears」
			// 「[Opus 5.5, Fable 5.2] its roots from its primary, after the agent was named.」
			if s.authHandler != nil {
				now, err := s.authHandler.ForRootNow(held)
				if err != nil {
					s.logger.Errorw("Who an agent speaks for now was not read", "did", held.DID, "error", err)
					http.Error(w, governance.Say("who-this-agent-speaks-for-was-not", "error", err.Error()), http.StatusServiceUnavailable)
					return
				}
				if now.MintedBy != held.MintedBy {
					door.grant.store(now)
					s.logger.Infow("An agent that is ROOT's speaks for who ROOT is now", "did", now.DID, "label", now.Label, "for", now.MintedBy, "was", held.MintedBy)
				}
				held = now
				if held.Level == auth.LevelRoot && held.MintedBy == "" {
					http.Error(w, governance.Say("this-node-knows-no-root-yet-so"), http.StatusServiceUnavailable)
					return
				}
			}
			if s.authHandler != nil && s.authHandler.SwitchedOff(held.DID) {
				http.Error(w, governance.Say("root-switched-this-agent-off"), http.StatusForbidden)
				return
			}
			// The door opens when the agent is named, which is before the node
			// serves anything: until it does, the agent is told so.
			if s.served == nil {
				http.Error(w, governance.Say("the-node-does-not-serve-yet"), http.StatusServiceUnavailable)
				return
			}
			if r.URL.Path == "/mcp" && strings.HasPrefix(r.UserAgent(), "claude-code/") {
				door.reached.Store(true)
			}
			ctx := auth.ThroughDoor(r.Context(), held)
			if s.speaksForAPerson(held.DID) {
				ctx = context.WithValue(ctx, onAPersonsWord{}, true)
			}
			s.served.ServeHTTP(w, r.WithContext(ctx))
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	called := agent.called
	s.wg.Go("agent.door", func() {
		if err := served.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Errorw("An agent's door stopped answering", "agent", called, "door", door.url, "error", err)
		}
	})
	stops := s.ctx
	if stops == nil {
		stops = context.Background()
	}
	s.wg.Go("agent.doorCloses", func() {
		<-stops.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = served.Shutdown(shutdown)
	})
	s.doors.byDID[grant.DID] = door
	if keepIn != "" {
		s.doors.byHome[keepIn] = door.url
	}
	agent.door = door.url
	s.logger.Infow("An agent has a door of its own", "agent", agent.called, "did", grant.DID, "door", door.url)
	return nil
}

// listenAtKept listens on loopback at the port kept in home, or anywhere on
// loopback when none is kept or it is taken, and keeps the port it got.
func listenAtKept(home string) (net.Listener, error) {
	at := "127.0.0.1:0"
	kept := ""
	if home != "" {
		if held, err := os.ReadFile(filepath.Join(home, doorFile)); err == nil {
			kept = strings.TrimSpace(string(held))
			if _, err := strconv.Atoi(kept); err == nil {
				at = "127.0.0.1:" + kept
			}
		}
	}
	listener, err := net.Listen("tcp", at)
	if err != nil && at != "127.0.0.1:0" {
		listener, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, errors.Wrap(err, "no door could be opened on loopback")
	}
	if home != "" {
		port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
		if port != kept {
			if err := os.MkdirAll(home, 0o700); err != nil {
				return nil, errors.Wrapf(err, "could not create %s to keep the door in", home)
			}
			if err := os.WriteFile(filepath.Join(home, doorFile), []byte(port+"\n"), 0o600); err != nil {
				return nil, errors.Wrapf(err, "the door's port was not kept in %s", home)
			}
		}
	}
	return listener, nil
}

// reachOf is where agent reaches the node: its door, or, on a node with no
// gate to open one at, the node itself.
func (s *QNTXServer) reachOf(agent *rootAgent) string {
	if agent.door != "" {
		return agent.door
	}
	return s.ownURL
}

// groundReach is where the ground of the agent in home reaches the node: the
// door kept in that home, or the node itself.
func (s *QNTXServer) groundReach(home string) string {
	s.doors.mu.Lock()
	defer s.doors.mu.Unlock()
	if door, kept := s.doors.byHome[home]; kept {
		return door
	}
	return s.ownURL
}
