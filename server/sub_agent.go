package server

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/teranos/QNTX/internal/claudecode"
	"github.com/teranos/QNTX/internal/effort"
	"github.com/teranos/QNTX/internal/herdr"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// agentSubsystem gets a node what the agents am.toml names run on (ADR-048).
type agentSubsystem struct{}

func (agentSubsystem) Name() string { return "agent" }

// harnessHeld is a pinned Coding Agent Harness on this node: fetched
// once at start, and asked for by whatever runs it.
type harnessHeld struct {
	name    string
	fetched chan struct{}
	path    string
	err     error
	// 「[Opus 5.5] herdr-core alone: where a new session starts, and the cores held for the」
	// 「[Opus 5.5] sessions started before. Set before fetched is closed.」
	herdr *herdrHeld
}

// 「[Opus 5.5] newSessions is the herdr-core core a new session starts in: the one chosen, or」
// 「[Opus 5.5] the core hc at path reaches by itself where none was.」
func (h *harnessHeld) newSessions() herdr.Core {
	if h.herdr == nil {
		return herdr.Core{HC: h.path}
	}
	return h.herdr.newSessions()
}

// 「[Opus 5.5] heldCores is every herdr-core core held for the sessions started before.」
func (h *harnessHeld) heldCores() []herdr.Core {
	if h.herdr == nil {
		return nil
	}
	return h.herdr.heldCores()
}

// called is the harness's name, for a sentence about it.
func (h *harnessHeld) called() string {
	if h.name == "" {
		return "Claude Code"
	}
	return h.name
}

// Path is where the pinned binary is, or why this node has none. It waits for
// a fetch still going, and no longer than whoever asks.
func (h *harnessHeld) Path(ctx context.Context) (string, error) {
	// What has arrived is said first: a select between two things that are
	// both ready picks either.
	if path, arrived, err := h.Now(); arrived {
		return path, err
	}
	select {
	case <-h.fetched:
		return h.path, h.err
	case <-ctx.Done():
		return "", errors.Wrapf(ctx.Err(), "%s is still being fetched", h.called())
	}
}

// Now is where the pinned binary is if the fetch has ended, without waiting
// on one still going.
func (h *harnessHeld) Now() (path string, arrived bool, err error) {
	select {
	case <-h.fetched:
		return h.path, true, h.err
	default:
		return "", false, nil
	}
}

// 「[Opus 5.5] claudeCode is the Claude Code this node holds, fetched the first
// time it is needed: at start when am.toml names the Node Agent in it, or when
// a namespace's agent in Claude Code is first asked for. Holding it names
// nobody in Claude Code.」
func (s *QNTXServer) claudeCode() (*harnessHeld, error) {
	return s.holdHarnessOnce("claude", func() (*harnessHeld, error) {
		pin, err := claudecode.Pinned()
		if err != nil {
			return nil, errors.Wrap(err, "the Claude Code this build pins did not read")
		}
		dir, err := claudeCodeDir()
		if err != nil {
			return nil, err
		}
		return holdClaudeCode(s.ctx, pin, dir, s.wg.Go, s.logger), nil
	})
}

// holdClaudeCode fetches what pin names into dir, off the boot's own time: the
// binary is hundreds of megabytes and the node serves while it arrives.
func holdClaudeCode(ctx context.Context, pin claudecode.Pin, dir string, spawn func(string, func()), logger *zap.SugaredLogger) *harnessHeld {
	held := &harnessHeld{name: "Claude Code", fetched: make(chan struct{})}
	spawn("agent.claudeCode", func() {
		defer close(held.fetched)
		held.path, held.err = pin.Ensure(ctx, dir)
		if held.err != nil {
			logger.Errorw("Claude Code was not fetched, so no agent this node names can run",
				"version", pin.Version, "dir", dir, "error", held.err)
			return
		}
		logger.Infow("Claude Code is on this node", "version", pin.Version, "path", held.path)
	})
	return held
}

// claudeCodeDir is where a node keeps the Claude Code it fetched, beside where
// it keeps the plugins it fetched.
func claudeCodeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "failed to resolve the home directory Claude Code is kept under")
	}
	return filepath.Join(home, ".qntx", "claude-code"), nil
}

func (agentSubsystem) Init(s *QNTXServer) (err error) {
	home, err := nodeAgentHome()
	if err != nil {
		return err
	}
	s.agentsDir = filepath.Dir(home)
	root := s.deps.cfg.Agent.Root
	// "Read them as Claude, warn"
	if moved := root.MovedKeys(); len(moved) > 0 {
		s.logger.Warnw("am.toml names Claude Code under [agent.root] itself, the way it was named before [agent.root.claude]: read as [agent.root.claude], move it there",
			"keys", moved)
	}
	if unread := root.UnreadKeys(); len(unread) > 0 {
		s.logger.Warnw("am.toml names an effort, which the node does not read: the Node Agent runs at effort "+effort.Node+", and nothing on the node runs below "+effort.Least+"; take these keys out of am.toml",
			"keys", unread)
	}
	// 「[Opus 5.5] A Node Agent named in any harness is one: Claude Code no more than the others.」
	if !root.Named() {
		return nil
	}
	// The node serves without its agent, so why there is none is kept for
	// whoever speaks to it.
	defer func() { s.noNodeAgent = err }()
	// Each harness's binary is kept beside the others, under ~/.qntx.
	dir, err := claudeCodeDir()
	if err != nil {
		return err
	}
	if root.Claude.Named() {
		if _, err := s.claudeCode(); err != nil {
			return err
		}
	}
	if s.deps.cfg.Agent.Root.Codex.Named() {
		s.holdHarness("codex", holdCodex(s.ctx, filepath.Join(filepath.Dir(dir), "codex"), s.wg.Go, s.logger))
	}
	if s.deps.cfg.Agent.Root.Agy.Named() {
		s.holdHarness(agentLineAgy, holdAgy(s.ctx, filepath.Join(filepath.Dir(dir), "agy"), s.wg.Go, s.logger))
	}
	// Every node with a Node Agent holds herdr-core, the terminal runtime its
	// agents are to live in, at the release Parity pins.
	s.herdrCore = holdHerdrCore(s.ctx, filepath.Join(filepath.Dir(dir), "herdr-core"), s.wg.Go, s.logger, s.followCore, func() (string, error) {
		kept, err := s.herdrChosen()
		return kept.version, err
	})
	// "Kill all other agents, they are disposable. Do Phase Three now"
	//
	// 「[Opus 5.5] Where this node keeps an agents' core, every agent but the Node Agent」
	// 「[Opus 5.5] lives and runs there, as qntx-agents, and nowhere else.」
	if s.agentsCore, err = herdr.KeepsAgents(); err != nil {
		return err
	}
	// No node holds Pi itself: "disable Pi tmp as a Namespace Agent and as a
	// Node Agent". Pi is the pi plugin's to run (ADR-059), and an agent runs
	// in it where that plugin does.

	if err := s.nameNodeAgent(home); err != nil {
		return err
	}
	// The Node Agent's turns run apart from the node from its boot on: "on a
	// redeploy NODE agent would still be alive" (#1256).
	s.nodeAgentApart = true
	agent := s.nodeAgent
	// A Task is settled by this node only when the node before it held it.
	since := time.Now()
	// 「[Opus 5.5] The turns a last process left are Claude Code's: with none
	// named, there are none to read on, and a Task they left is settled now.」
	if !root.Claude.Named() {
		s.wg.Go("agent.settle", func() {
			if err := s.settleTasksNoTurnLeft(agent, since); err != nil {
				s.logger.Errorw("The tasks the node's last process left with no turn to end them were not settled", "agent", agent.did, "error", err)
			}
		})
		return nil
	}
	// The session is held from here, before anything can be said to it, until
	// the turns the node's last process left are read on.
	in := agent.in(s.claudeHarness())
	in.turn <- struct{}{}
	s.wg.Go("agent.follow", func() { s.followLeftTurns(agent, in, effort.Node, since) })
	return nil
}

// nameNodeAgent makes the Node Agent this node's: a key of its own from the
// node's, and a door of its own the gate admits it at. A node with no login
// has no gate to open one at.
func (s *QNTXServer) nameNodeAgent(home string) error {
	agent, err := theNodeAgent(s.nodeDID.PrivateKey, home)
	if err != nil {
		return errors.Wrap(err, "the Node Agent has no key of its own")
	}
	if s.authHandler != nil {
		grant, err := s.authHandler.NodeAgentGrant(agent.did)
		if err != nil {
			return errors.Wrap(err, "the Node Agent speaks for nobody, so it would reach none of the node's sigils")
		}
		if err := s.openDoor(agent, grant, home); err != nil {
			return errors.Wrap(err, "the Node Agent has no door to the node")
		}
	}
	if s.deps != nil && s.deps.cfg != nil {
		agent.instructions = s.deps.cfg.Agent.Root.Instructions
	}
	s.nodeAgent = agent
	s.underGround.add(home)
	s.logger.Infow("The Node Agent is this node's", "did", agent.did, "home", home)
	return nil
}

// ownURLOf is where a node bound to bind answers on its own machine: an
// address that means every interface is reached on loopback.
func ownURLOf(bind string, port int) string {
	switch bind {
	case "", "0.0.0.0":
		bind = "127.0.0.1"
	case "::":
		bind = "::1"
	}
	return "http://" + net.JoinHostPort(bind, strconv.Itoa(port))
}
