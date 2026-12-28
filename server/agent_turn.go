package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/comet"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/proto"
)

// A turn is the same in every harness the Node Agent runs in (ADR-048): who
// said it, one at a time, written down as the agent, and the session kept.
// What differs is the harness's part, an aTurn.

// aTurn is a harness's part of one turn.
type aTurn struct {
	// Codex owns its thread ID and process environment; it needs no Claude binary.
	withoutClaude bool
	// 「[Opus 5.6] Pi runs none of ground's hooks, so no controls reach a turn in it.」
	withoutGround bool
	// Keep the QNTX transcript session even when the first provider turn fails.
	keepBeforeRun bool
	in            *inHarness
	// called is the harness as a refusal names it.
	called string
	// effort is what the harness runs the turn at, as a transcript reads it.
	effort string
	// element is the element the turn is said in, and screenshot where its
	// screenshot was put for the agent, each empty when none (ADR-054).
	element, screenshot string
	// ready is what the harness needs before anything is said to it, and
	// whether it resumes session. A refusal here says nothing to it.
	ready func(ctx context.Context, session string, kept bool) (resumes bool, refused *protocol.Refusal)
	// 「[Fable 5.2] goesOn is the session what is said in session is said in by now, where the」
	// 「[Fable 5.2] harness can go on in another between turns. Nil is a harness that does not.」
	goesOn func(ctx context.Context, session string) (string, error)
	// run says it in the harness and answers, under the node's own context and
	// not the caller's: a caller that leaves does not stop what it asked for
	// halfway. It writes each row its stream says happened, and a row of its
	// failing when it does not answer.
	run func(t turnRun) (proto.Message, error)
}

// turnRun is what a harness runs a turn with.
type turnRun struct {
	says, session string
	// shot is what was said with its screenshot, for a harness that carries the picture itself.
	shot    shaken
	resumes bool
	// env is the agent's git, as the harness hands it on.
	env []string
	// 「[Opus 5.6] governs is told all the agent is handed that governs it, as it is handed, and names it.」
	governs func(is governing) string
	writes  sessionWriter
	write   func([]*types.As, error)
	// unwritten is why a row of the session was not written down, when one
	// was not, as of the rows written so far.
	unwritten func() string
	// 「[Fable 5.2] wentOn is told the session the harness went on in during the turn.」
	wentOn func(session string)
	// started is told the stream the turn prints to once it runs.
	started func(stream string)
	// 「[Opus 5.5] waits is told what was decided of room for the turn's agent before it」
	// 「[Opus 5.5] starts in the agents' core (claudecode.Said.Waits).」
	waits func(said string)
}

func (turnRun) now() time.Time { return time.Now() }

// sayInHarness is one turn of agent in the harness t is the part of.
func (s *QNTXServer) sayInHarness(ctx context.Context, caller *http.Request, agent *rootAgent, says string, t aTurn) (any, *protocol.Refusal) {
	// Its token is ROOT's kind, and it would be asking from inside the turn
	// it then waits on.
	if spokenBy(caller) == agent.did {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("does-not-speak-to-itself-it-is", "called", agent.called)}
	}
	store, err := s.sessionStoreOf(caller, agent)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("nowhere-to-write-the-session-of", "called", agent.called, "error", err.Error())}
	}

	select {
	case t.in.turn <- struct{}{}:
		defer func() { <-t.in.turn }()
	case <-ctx.Done():
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("was-still-answering-somebody-else-when-this", "called", agent.called)}
	}
	// 「[Opus 5.5] From here the turn is the agent's: a caller that leaves while it gets ready,」
	// 「[Opus 5.5] as while its ground builds, leaves it said and answered in the session, as run does.」
	ctx = context.WithoutCancel(ctx)

	session, kept, err := agent.sessionIn(t.in.file)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if kept && t.goesOn != nil {
		now, err := t.goesOn(ctx, session)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("which-session-is-in-was-not-read", "called", agent.called, "error", err.Error())}
		}
		if now != session {
			if err := agent.keepIn(t.in.file, now); err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
			}
			s.logger.Infow("An agent went on in another session between turns", "agent", agent.did, "harness", t.called, "was", session, "session", now)
			session = now
		}
	}
	resumes, refused := t.ready(ctx, session, kept)
	if refused != nil {
		return nil, refused
	}

	t.in.answering.Store(&turnInSession{session: session})
	defer t.in.answering.Store(nil)
	defer s.aPersonsTurn(agent.did, startedByAPerson(caller))()

	writes := sessionWriter{did: agent.did, session: session, resumed: resumes, effort: t.effort, element: t.element, screenshot: t.screenshot}
	write, unwritten := s.sessionRows(agent, store, session, t.called)
	// 「[Opus 5.6] The Node Agent's git is its own (ADR-048, Its git).」
	//
	// 「[Opus 5.6] A namespace agent has one where its namespace has repositories, and reads those alone」
	// 「[Opus 5.6] (HandleGitHubCredential). Codex is handed no environment, so none there.」
	itsGit := []string{}
	if agent.namespace != auth.NamespaceSystem && !t.withoutClaude {
		if agent.repositories, err = s.repositoriesOf(agent.namespace); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-repositories-of-an-agent-were-not-read", "agent", agent.called, "error", err.Error())}
		}
	}
	if agent.namespace == auth.NamespaceSystem || len(agent.repositories) > 0 {
		if itsGit, err = s.gitEnvironment(agent); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-git-of-an-agent-was-not-set", "agent", agent.called, "error", err.Error())}
		}
	}
	// 「[Opus 5.5] Its spans go to the node's own ix/otel, under its own token.」
	itsGit = append(itsGit, s.harnessOTel(agent)...)
	// Its ground is the one its hooks run (ADR-050, Hosted agents under ground),
	// and the node's Claude Code the one a ritual it performs starts its agent with (ground ritual/run.d).
	if !t.withoutClaude {
		path := os.Getenv("PATH")
		// 「[Opus 5.5] A node that names no Claude Code holds none: its rituals
		// start no agent in it, and the turn goes on in its own harness.」
		if held := s.harnessHeldBy("claude"); held != nil {
			claude, err := held.Path(ctx)
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-node-holds-no-claude-code-for", "called", agent.called, "error", err.Error())}
			}
			path = filepath.Dir(claude) + ":" + path
		}
		itsGit = append(itsGit, "PATH="+comet.AgentPath(agent.home, path))
	}

	pbt, sand := map[string]string{}, ""
	if !t.withoutGround {
		if sand, pbt, refused = s.governedBy(ctx, agent); refused != nil {
			return nil, refused
		}
		if sand != "" {
			itsGit = append(itsGit, comet.SandVar+"="+sand)
		}
	}

	if t.keepBeforeRun && !kept {
		if err := agent.keepIn(t.in.file, session); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
	}

	told, err := writes.told(says, spokenBy(caller), time.Now())
	write([]*types.As{told}, err)
	governs := func(is governing) string {
		// 「[Opus 5.6] What runs elsewhere names its own harness, and holds none of this machine's ground.」
		if is.harness == "" {
			is.harness, is.pbt, is.sand = t.called, pbt, sand
		}
		s.governedInSession(agent, t.in.file, session, is, writes, write, unwritten)
		return is.digest()
	}

	// The stream a turn prints to is what live tails while it runs, so the turn
	// going says it. A turn asked for a Task is told to it as it starts (A2A
	// §3.1.1); a say that is no Task's tells nobody.
	starts, forATask := taskStartsIn(ctx)
	started := func(stream string) {
		t.in.answering.Store(&turnInSession{session: session, stream: stream})
		if forATask {
			starts(session, stream)
		}
	}
	// "Doesn’t seem like anything is happening"
	//
	// 「[Opus 5.5] Until it prints, what the agents' core decided of room for it is what live」
	// 「[Opus 5.5] says of the turn: that it waits for memory, and on what reading.」
	waits := func(said string) {
		if going := t.in.answering.Load(); going == nil || going.stream == "" {
			t.in.answering.Store(&turnInSession{session: session, waits: said})
		}
	}
	answer, err := t.run(turnRun{says: shakePrompt(says, t.element, t.screenshot), shot: shaken{says: says, element: t.element, screenshot: t.screenshot}, session: session, resumes: resumes, env: itsGit, governs: governs, writes: writes, write: write,
		unwritten: unwritten, started: started, waits: waits, wentOn: func(now string) { session, kept = now, false }})

	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("did-not-answer", "called", t.called, "error", err.Error())}
	}
	if !kept {
		if err := agent.keepIn(t.in.file, session); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("it-answered-and-the-session-it-answered", "error", err.Error())}
		}
	}
	return answer, nil
}

// sessionRows writes rows of agent's session down in store. The session is the
// agent's to write down, signed as itself. A row that does not land is said by
// unwritten, as of the rows written so far, and never stops the turn.
func (s *QNTXServer) sessionRows(agent *rootAgent, store ats.AttestationStore, session, harness string) (write func([]*types.As, error), unwritten func() string) {
	why := ""
	write = func(rows []*types.As, err error) {
		if err == nil {
			for _, row := range rows {
				if err = agent.signer.Sign(row); err != nil {
					break
				}
				if err = store.CreateAttestation(row); err != nil {
					break
				}
			}
		}
		if err != nil {
			s.logger.Errorw("a row of the agent's session was not written", "agent", agent.did, "session", session, "harness", harness, "error", err)
			if why == "" {
				why = err.Error()
			}
		}
	}
	return write, func() string { return why }
}

// sessionStoreOf is where an agent's session is written: system for ROOT's,
// whose sessions are the node's own record, and its namespace for a namespace
// agent, which stands there and nothing crosses (ADR-026). The namespace is
// written as the caller is admitted to act there.
func (s *QNTXServer) sessionStoreOf(caller *http.Request, agent *rootAgent) (ats.AttestationStore, error) {
	if agent.namespace == auth.NamespaceSystem {
		return s.held.WriteWhatTheNodeKnowsOfItself()
	}
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !gated {
		return nil, errors.Newf("the session of %s is written in %s as its caller acts there, and this caller was admitted nowhere", agent.called, agent.namespace)
	}
	return s.held.Write(admitted, agent.namespace)
}
