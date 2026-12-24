package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/claudecode"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// Signing an agent in to Claude Code is Claude Code's own flow, carried by the
// node (ADR-048): the URL it prints is given to whoever signs in, and the code
// they are shown is handed back to it. The node holds no credential; what the
// sign-in leaves is in the agent's own config dir.
//
// "The one who set's it up does, they provide their own Subscription or API key"

// signInWindow is how long a sign-in begun waits for its code.
const signInWindow = 10 * time.Minute

// statusWindow is how long asking Claude Code whether it is signed in may take.
const statusWindow = 15 * time.Second

// signingIn is an agent's sign-in begun and not finished.
type signingIn struct {
	mu      sync.Mutex
	pending *claudecode.SigningIn
	cancel  context.CancelFunc
	// unended is why the sign-in whose window closed was not ended cleanly,
	// kept for the next sign-in to say, since the window's closing has nobody
	// to tell.
	unended error
}

// take hands over the pending sign-in, leaving none.
func (s *signingIn) take() (*claudecode.SigningIn, context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, cancel := s.pending, s.cancel
	s.pending, s.cancel = nil, nil
	return pending, cancel
}

// takeUnended hands over why the last sign-in whose window closed was not
// ended, leaving none.
func (s *signingIn) takeUnended() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unended := s.unended
	s.unended = nil
	return unended
}

// loginSigil is Claude Code's own sigil: sign the Node Agent in.
func (s *QNTXServer) loginSigil() harnessSigil {
	h := s.claudeHarness()
	return harnessSigil{
		sigil: &protocol.Sigil{
			Name: "login",
			Does: governance.Say("claude-login-login"),
			Takes: []*protocol.Param{
				{Name: "code", Says: governance.Say("login-code")},
				{Name: "billing", OneOf: claudecode.Billings, Says: governance.Say("login-billing")},
			},
			Gives: []*protocol.Field{
				{Name: "url", Says: governance.Say("login-url")},
				{Name: "signed_in", Says: governance.Say("login-signed-in")},
				{Name: "auth_method", Says: governance.Say("login-auth-method")},
				{Name: "api_provider", Says: governance.Say("login-api-provider")},
			},
			Http: &protocol.Endpoint{Method: http.MethodPost, Path: nodeAgentPath + "/login"},
		},
		answer: func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
			return s.claudeLogin(ctx, h, sent)
		},
	}
}

func (s *QNTXServer) claudeLogin(ctx context.Context, h *harness, sent sigil.Sent) (any, *protocol.Refusal) {
	agent, refused := s.harnessAgent(h)
	if refused != nil {
		return nil, refused
	}
	return s.loginAgent(ctx, h, agent, sent)
}

// loginAgent signs one agent in to Claude Code, or finishes the sign-in begun.
func (s *QNTXServer) loginAgent(ctx context.Context, h *harness, agent *rootAgent, sent sigil.Sent) (any, *protocol.Refusal) {
	binary, err := s.harnessHeldBy(h.name).Path(ctx)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-node-has-no-claude-code-to-2", "error", err.Error())}
	}

	if code := sent["code"]; code != "" {
		pending, cancel := agent.signingIn.take()
		if pending == nil {
			return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "code",
				Says: governance.Say("no-sign-in-is-begun-to-finish")}
		}
		err := pending.Finish(code)
		cancel()
		// 「[Opus 5.6] A token made is kept, whatever failed after it: it is printed once.」
		if pending.Token != "" {
			if kept := s.keepYearToken(ctx, agent.namespace, pending.Token); kept != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.WithSecondaryError(kept, err).Error()}
			}
		}
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Param: "code", Says: err.Error()}
		}
		// 「[Opus 5.6] Claude Code runs on a token before any other sign-in, so one held from」
		// 「[Opus 5.6] before would run what the Console was just signed in to pay for.」
		if pending.Token == "" {
			if err := s.dropYearToken(ctx, agent); err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: "signed in, and the token " + agent.namespace + " signed in with before was not dropped: " + err.Error()}
			}
		}
		return s.signedIn(ctx, binary, agent, "")
	}

	// A sign-in begun over one not finished ends the first: one URL is live.
	// One that does not end is said, and nothing new begins over it.
	if pending, cancel := agent.signingIn.take(); pending != nil {
		err := pending.Abandon()
		cancel()
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-sign-in-begun-before-was-not", "error", err.Error())}
		}
	}
	if err := agent.signingIn.takeUnended(); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-sign-in-whose-window-closed-was", "error", err.Error())}
	}
	// Under the node's own context, not the caller's: the caller leaves, and
	// the process waits for the code until the window ends.
	window, cancel := context.WithTimeout(s.ctx, signInWindow)
	in, err := claudecode.SignIn{Binary: binary, Home: agent.home, Login: agent.login, Billing: sent["billing"],
		Year: agent.login != "" && sent["billing"] != claudecode.BillingConsole}.Begin(window)
	if err != nil {
		cancel()
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-sign-in-did-not-begin", "error", err.Error())}
	}
	agent.signingIn.mu.Lock()
	agent.signingIn.pending, agent.signingIn.cancel = in, cancel
	agent.signingIn.mu.Unlock()
	// A window that closes with no code leaves nothing pending.
	sacred.Go("claude.login.window", func() {
		<-window.Done()
		agent.signingIn.mu.Lock()
		defer agent.signingIn.mu.Unlock()
		if agent.signingIn.pending == in {
			agent.signingIn.unended = in.Abandon()
			agent.signingIn.pending, agent.signingIn.cancel = nil, nil
		}
	})
	return s.signedIn(ctx, binary, agent, in.URL)
}

// signedIn is login's answer: the URL live, if any, and what Claude Code says.
func (s *QNTXServer) signedIn(ctx context.Context, binary string, agent *rootAgent, url string) (any, *protocol.Refusal) {
	status, err := s.claudeStatus(ctx, binary, agent)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("claude-code-did-not-say-whether-the", "error", err.Error())}
	}
	return map[string]any{"url": url, "signed_in": status.SignedIn, "auth_method": status.AuthMethod, "api_provider": status.APIProvider}, nil
}

// 「[Opus 5.6] claudeStatus asks Claude Code whether agent is signed in.」
func (s *QNTXServer) claudeStatus(ctx context.Context, binary string, agent *rootAgent) (claudecode.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, statusWindow)
	defer cancel()
	token, err := s.yearTokenOf(agent)
	if err != nil {
		return claudecode.Status{}, err
	}
	return claudecode.StatusOf(ctx, binary, agent.home, agent.login, token)
}

// 「[Opus 5.6] claudeKeyName is the namespace's key (ADR-051) that is its sign-in to Claude Code for a year.」
const claudeKeyName = "claude"

// 「[Opus 5.6] keepYearToken seals the token as a key of the namespace, set by whoever signed in.」
func (s *QNTXServer) keepYearToken(ctx context.Context, namespace, token string) error {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return errors.Newf("the sign-in of %s came through no gate, so nobody is known to have set it", namespace)
	}
	sealed, err := s.sealKey(namespace, token)
	if err != nil {
		return err
	}
	if err := s.setKeyLine(admitted, namespace, claudeKeyName, map[string]any{keySealed: sealed}); err != nil {
		return err
	}
	s.logger.Infow("a namespace signed in to Claude Code for a year", "namespace", namespace, "by", admitted.Identity)
	return nil
}

// 「[Opus 5.6] dropYearToken drops the token agent's namespace holds, if it holds one.」
func (s *QNTXServer) dropYearToken(ctx context.Context, agent *rootAgent) error {
	held, err := s.yearTokenOf(agent)
	if err != nil || held == "" {
		return err
	}
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return errors.Newf("the sign-in of %s came through no gate, so nobody is known to have dropped it", agent.namespace)
	}
	return s.setKeyLine(admitted, agent.namespace, claudeKeyName, map[string]any{keyDropped: true})
}

// 「[Opus 5.6] yearTokenOf is the token agent's namespace signed in with for a year, or empty where」
// 「[Opus 5.6] it holds none: then its agent runs on the sign-in kept for it (loginHome).」
func (s *QNTXServer) yearTokenOf(agent *rootAgent) (string, error) {
	if agent.login == "" {
		return "", nil
	}
	newest, err := s.newestKeys(agent.namespace)
	if err != nil {
		return "", err
	}
	as, set := newest[claudeKeyName]
	if !set {
		return "", nil
	}
	sealed, holds := as.Attributes[keySealed].(string)
	// 「[Opus 5.6] Claude Code says signed in of any token. One whose year is over is none, so what it says is so.」
	if !holds || !time.Now().Before(as.Timestamp.Add(yearLoginLasts)) {
		return "", nil
	}
	return s.openedKey(as, sealed)
}
