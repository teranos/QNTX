package server

import (
	"crypto/ed25519"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/signing"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/comet"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
	"go.uber.org/zap/zaptest"
)

// gardens is the node's namespaces as a test keeps them: each with its own
// store and the owner its definition names.
type gardens struct {
	store map[string]*handed
	owner map[string]string
	// tokens is what the gate holds, where a namespace agent's token lands.
	tokens *auth.TokenTable
}

func (g gardens) List() ([]storage.Namespace, error) {
	out := make([]storage.Namespace, 0, len(g.store))
	for name := range g.store {
		out = append(out, storage.Namespace{Name: name, Definition: &storage.NamespaceDefinition{Owner: g.owner[name], Enabled: true}})
	}
	return out, nil
}
func (gardens) Create(string, storage.NamespaceDefinition) error { return nil }
func (gardens) SetEnabled(string, bool) error                    { return nil }
func (gardens) SetRecord(string, storage.NamespaceRecord) error  { return nil }
func (gardens) Delete(string) error                              { return nil }
func (gardens) Nuke() error                                      { return nil }
func (g gardens) OpenNamespace(name string, _ storage.NamespaceRecord) (*namespaces.Universe, error) {
	if s, ok := g.store[name]; ok {
		return oneNamespace(name, s), nil
	}
	return nil, fmt.Errorf("no namespace %q served in test", name)
}

const (
	gardener = "https://example.org/gardener"
	visitor  = "https://example.org/visitor"
)

// runningNamespaceAgents is a node running the Node Agent that also holds the
// namespaces garden and orchard, garden owned by the gardener.
func runningNamespaceAgents(t *testing.T) (s *QNTXServer, ran string, in gardens) {
	t.Helper()
	s, ran = runningTheNodeAgent(t, opusLow)
	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 9
	s.nodeDID = &nodedid.Handler{PrivateKey: ed25519.NewKeyFromSeed(seed)}
	s.agentsDir = t.TempDir()
	// The gate, holding tokens: a namespace agent's token is what keeps it in
	// its namespace there.
	_, db := createTestStore(t)
	tokens, _, err := auth.OpenTokenTable(db, nil)
	require.NoError(t, err)
	s.authHandler, err = auth.New(db, "localhost", nil, 8770, 8820, 24, zaptest.NewLogger(t).Sugar(),
		func(next http.HandlerFunc) http.HandlerFunc { return next },
		tokens, testUsers(t), false, []string{"https://example.org/root"}, nil)
	require.NoError(t, err)
	in = gardens{store: map[string]*handed{}, owner: map[string]string{"garden": gardener}, tokens: tokens}
	for _, name := range []string{"garden", "orchard"} {
		store, _ := createTestStore(t)
		in.store[name] = &handed{AttestationStore: store}
	}
	s.held.SetKnown(in)
	s.held.SetOpener(in)
	// A key set here is asked of a stand-in provider that issued none.
	issuedNone := providerIssuing(t, "issued-none")
	s.providersAt = map[string]string{"anthropic": issuedNone, "openai": issuedNone, "openrouter": issuedNone}
	return s, ran, in
}

// asking is a call on the agents signum by somebody admitted at level, acting
// in the namespaces named.
func asking(s *QNTXServer, who string, level auth.Level, acting []string, name string, sent sigil.Sent) (map[string]any, *protocol.Refusal) {
	answer, refused := answeredAs(s, who, level, acting, name, sent)
	if refused != nil {
		return nil, refused
	}
	return answer.(map[string]any), nil
}

// answeredAs is what the agents signum answered, as it answered it.
func answeredAs(s *QNTXServer, who string, level auth.Level, acting []string, name string, sent sigil.Sent) (any, *protocol.Refusal) {
	admitted := auth.Admitted(level, acting...)
	admitted.Identity = who
	asked := httptest.NewRequest(http.MethodPost, "/api/agents/"+sent["namespace"], nil)
	asked = asked.WithContext(auth.WithAdmission(asked.Context(), admitted))
	return s.agentsSignum().Answers[name](sigil.WithCaller(asked.Context(), asked), sent)
}

func rootAsks(s *QNTXServer, name string, sent sigil.Sent) (map[string]any, *protocol.Refusal) {
	return asking(s, "https://example.org/root", auth.LevelRoot, nil, name, sent)
}

// askingAm is set or am asked by somebody admitted at level: the namespace's
// agent, as it answers.
func askingAm(s *QNTXServer, who string, level auth.Level, acting []string, name string, sent sigil.Sent) (*protocol.NamespaceAgentAm, *protocol.Refusal) {
	answer, refused := answeredAs(s, who, level, acting, name, sent)
	if refused != nil {
		return nil, refused
	}
	am, held := answer.(*protocol.NamespaceAgentAm)
	if !held {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: name + " did not answer a NamespaceAgentAm"}
	}
	return am, nil
}

func rootAsksAm(s *QNTXServer, name string, sent sigil.Sent) (*protocol.NamespaceAgentAm, *protocol.Refusal) {
	return askingAm(s, "https://example.org/root", auth.LevelRoot, nil, name, sent)
}

var sonnetGarden = sigil.Sent{"namespace": "garden", "harness": "claude", "model": "claude-sonnet-5-5", "effort": "medium", "permission_mode": "dontAsk", "allow": "Read, mcp__qntx"}

// "The Namespace agent is a common Agent of the Namespace it's opted into."
// Opting in is a line in the namespace's own store, and the agent it names is
// the model named: its own DID, which is not ROOT's.
func TestANamespaceOptsIntoAnAgentOfItsOwn(t *testing.T) {
	s, _, in := runningNamespaceAgents(t)

	am, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	assert.Equal(t, "garden", am.GetNamespace())
	assert.Equal(t, "https://example.org/root", am.GetSetBy())
	assert.Equal(t, "claude-sonnet-5-5", am.GetAgent().GetModel())
	assert.Equal(t, "medium", am.GetAgent().GetEffort())
	assert.Equal(t, "dontAsk", am.GetAgent().GetPermissionMode())
	assert.Equal(t, []string{"Read", "mcp__qntx"}, am.GetAgent().GetAllow())
	assert.False(t, am.GetAgent().GetSignedIn())
	assert.NotEqual(t, s.nodeAgent.did, am.GetAgent().GetDid(), "the namespace agent is not the Node Agent")
	holds(t, s.agentsSignum(), "set", am)

	require.Len(t, in.store["garden"].rows, 1, "the AGENT line is in the namespace's own store")
	line := in.store["garden"].rows[0]
	assert.Equal(t, []string{"AGENT"}, line.Subjects)
	assert.Equal(t, []string{"claude"}, line.Predicates)
	assert.Equal(t, []string{"https://example.org/root"}, line.Actors)
	system, _ := s.held.WriteWhatTheNodeKnowsOfItself()
	assert.Empty(t, system.(*handed).rows, "nothing of the namespace's agent is written in system")

	again, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	assert.Equal(t, am.GetAgent().GetDid(), again.GetAgent().GetDid(), "one agent per namespace and model, wherever it is asked for")
	holds(t, s.agentsSignum(), "am", again)

	// It reaches the node at a door of its own, and no token is written for it.
	//
	// "i dont want agents to ever thing they are blcoked"
	held, err := in.tokens.List()
	require.NoError(t, err)
	assert.Empty(t, held, "a token was written for the namespace agent")
	agent, opened := s.namespaceAgents.of(agentPurpose("garden", "claude-sonnet-5-5"))
	require.True(t, opened)
	assert.True(t, strings.HasPrefix(agent.door, "http://127.0.0.1:"), "the namespace agent has no door: %q", agent.door)
}

// A node without auth has no gate to hold the agent's token, and would admit
// it everywhere as its one caller: it runs no namespace agent.
func TestANodeWithoutAuthRunsNoNamespaceAgent(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	s.authHandler = nil
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.NotNil(t, refused)
	assert.Contains(t, refused.Says, "without auth")
}

// Two namespaces are two agents, and so is one namespace naming a new model.
func TestEachNamespaceAndModelIsItsOwnAgent(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	garden, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	orchard, refused := rootAsksAm(s, "set", sigil.Sent{"namespace": "orchard", "harness": "claude", "model": "claude-sonnet-5-5", "effort": "medium", "permission_mode": "dontAsk"})
	require.Nil(t, refused)
	assert.NotEqual(t, garden.GetAgent().GetDid(), orchard.GetAgent().GetDid())

	opus, refused := rootAsksAm(s, "set", sigil.Sent{"namespace": "garden", "harness": "claude", "model": "claude-opus-5-5", "effort": "high", "permission_mode": "dontAsk"})
	require.Nil(t, refused)
	assert.NotEqual(t, garden.GetAgent().GetDid(), opus.GetAgent().GetDid(), "a different model is a different agent")
	assert.Equal(t, "claude-opus-5-5", opus.GetAgent().GetModel())
	am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	assert.Equal(t, opus.GetAgent().GetDid(), am.GetAgent().GetDid(), "the newest line holds")
}

// A namespace agent, like the Node Agent, is said nothing until it runs under ground (ADR-050).
func TestANamespaceAgentIsSaidNothingUntilItRunsUnderGround(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	_, refused = answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "say", sigil.Sent{"namespace": "garden", "harness": "claude", "says": "how long has the box been up?"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.Says, "the agent of garden is said nothing until it runs under ground")
}

// "people have better things to do with their lives than to have to keep logging in"
//
// 「[Opus 5.6] The sign-in is the namespace's: the agent of another model has it, is run」
// 「[Opus 5.6] on it, and no other namespace does.」
func TestAnotherModelIsSignedInAsItsNamespaceIs(t *testing.T) {
	s, ran, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden"})
	require.Nil(t, refused)
	_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": "the-code-shown"})
	require.Nil(t, refused)

	opus, refused := rootAsksAm(s, "set", opusGarden)
	require.Nil(t, refused)
	assert.True(t, opus.GetAgent().GetSignedIn(), "a different model asked for another sign-in")

	home := filepath.Join(s.agentsDir, "garden", "claude-opus-5-5")
	underGround(t, home)
	_, refused = answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "say", sigil.Sent{"namespace": "garden", "harness": "claude", "says": "how long has the box been up?"})
	require.Nil(t, refused)
	env := ranWith(t, ran, theRunSaying(t, ran), "env")
	assert.Contains(t, env, "CLAUDE_CONFIG_DIR="+filepath.Join(home, "claude"), "its sessions and settings are its own")
	assert.Contains(t, env, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+filepath.Join(s.agentsDir, "garden", ".claude-login"))
	assert.Contains(t, env, "CLAUDE_CODE_OAUTH_TOKEN="+standInToken+"the-code-shown")

	orchard, refused := rootAsksAm(s, "set", sigil.Sent{"namespace": "orchard", "harness": "claude", "model": "claude-opus-5-5", "effort": "high", "permission_mode": "dontAsk"})
	require.Nil(t, refused)
	assert.False(t, orchard.GetAgent().GetSignedIn(), "one namespace's sign-in is another's")
}

// "Do you want me to build that next, so a namespace logs in once a year instead of once a month?" "yes"
//
// 「[Opus 5.6] The token is a key of the namespace, sealed, and no sigil answers it.」
func TestANamespaceSignsInForAYear(t *testing.T) {
	s, ran, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	begun, refused := rootAsks(s, "login", sigil.Sent{"namespace": "garden"})
	require.Nil(t, refused)
	assert.Equal(t, standInSignInURL, begun["url"])
	// 「[Opus 5.6] Setting the agent asked whether it is signed in first.」
	assert.Equal(t, []string{"setup-token"}, ranWith(t, ran, "1", "args"))

	finished, refused := rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": "the-code-shown"})
	require.Nil(t, refused)
	assert.Equal(t, true, finished["signed_in"])
	assert.Equal(t, "oauth_token", finished["auth_method"])
	assert.NotContains(t, fmt.Sprint(finished), standInToken, "the token was answered")

	kept, err := s.keyValue("garden", claudeKeyName)
	require.NoError(t, err)
	assert.Equal(t, standInToken+"the-code-shown", kept)
	lines, err := s.newestKeys("garden")
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprint(lines[claudeKeyName].Attributes), standInToken, "the token was kept unsealed")
}

// 「[Opus 5.6] A code refused is said in Claude Code's words, and the sign-in held stays.」
func TestACodeRefusedForAYearLeavesTheSignInHeld(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	for _, code := range []string{"the-code-shown", "bad-code"} {
		_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden"})
		require.Nil(t, refused)
		_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": code})
	}
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "OAuth error: Invalid code")
	kept, err := s.keyValue("garden", claudeKeyName)
	require.NoError(t, err)
	assert.Equal(t, standInToken+"the-code-shown", kept)
}

// 「[Opus 5.6] The Console pays once it is signed in to: a token held from before is dropped.」
func TestTheConsoleSignedInToTakesOverFromAYear(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	for _, billing := range []string{"subscription", "console"} {
		_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden", "billing": billing})
		require.Nil(t, refused)
		_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": "the-code-shown"})
		require.Nil(t, refused)
	}
	_, err := s.keyValue("garden", claudeKeyName)
	assert.ErrorContains(t, err, "was dropped")
	am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	assert.Equal(t, "claude.ai", am.GetAgent().GetAuthMethod())
}

// 「[Opus 5.6] Who acts in a namespace and does not own it signs nobody in there.」
func TestWhoDoesNotOwnANamespaceDoesNotSignItIn(t *testing.T) {
	s, ran, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	before, err := os.ReadDir(ran)
	require.NoError(t, err)
	_, refused = answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "login", sigil.Sent{"namespace": "garden"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotAllowed, refused.GetWhy())
	after, err := os.ReadDir(ran)
	require.NoError(t, err)
	assert.Len(t, after, len(before), "a sign-in was begun for somebody who may not")
}

var opusGarden = sigil.Sent{"namespace": "garden", "harness": "claude", "model": "claude-opus-5-5", "effort": "high", "permission_mode": "dontAsk"}

// 「[Opus 5.6] A namespace signed in under its models before the sign-in was its own keeps the」
// 「[Opus 5.6] newest of them, and is not asked to sign in again.」
func TestASignInKeptUnderAModelBecomesTheNamespaces(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	of := filepath.Join(s.agentsDir, "garden")
	under := func(model, code string, at time.Time) string {
		kept := filepath.Join(of, model, "claude", ".credentials.json")
		require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o700))
		require.NoError(t, os.WriteFile(kept, []byte(code), 0o600))
		require.NoError(t, os.Chtimes(kept, at, at))
		return kept
	}
	now := time.Now()
	newest := under("claude-haiku-5-5", "the newest", now)
	older := under("claude-sonnet-5-5", "the older", now.Add(-time.Hour))

	am, refused := rootAsksAm(s, "set", opusGarden)
	require.Nil(t, refused)
	assert.True(t, am.GetAgent().GetSignedIn())
	kept, err := os.ReadFile(filepath.Join(of, ".claude-login", ".credentials.json"))
	require.NoError(t, err)
	assert.Equal(t, "the newest", string(kept))
	assert.NoFileExists(t, newest, "one sign-in is kept in two places")
	assert.FileExists(t, older, "a sign-in that was not taken was removed")
}

// 「[Opus 5.6] Asked for by many at once, as after a restart, the newest is still the one kept.」
func TestTheNewestSignInIsKeptHoweverManyAskAtOnce(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	for round := range 20 {
		namespace := fmt.Sprintf("garden-%d", round)
		of := filepath.Join(s.agentsDir, namespace)
		for age, model := range []string{"claude-opus-5-6", "claude-opus-5-5", "claude-sonnet-5-5"} {
			kept := filepath.Join(of, model, "claude", ".credentials.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o700))
			require.NoError(t, os.WriteFile(kept, []byte(model), 0o600))
			at := time.Now().Add(-time.Duration(age) * time.Hour)
			require.NoError(t, os.Chtimes(kept, at, at))
		}
		var asked sync.WaitGroup
		failed := make([]error, 8)
		for n := range failed {
			asked.Go(func() { _, failed[n] = s.loginHome(namespace) })
		}
		asked.Wait()
		for _, err := range failed {
			require.NoError(t, err)
		}
		kept, err := os.ReadFile(filepath.Join(of, ".claude-login", ".credentials.json"))
		require.NoError(t, err)
		assert.Equal(t, "claude-opus-5-6", string(kept))
	}
}

// 「[Opus 5.6] It is signed in through claude login, as its namespace, and what is said to」
// it is run as the line says and written in the namespace, signed by its own
// DID: nothing of it lands in system (ADR-026, nothing crosses).
func TestWhatIsSaidToANamespaceAgentIsWrittenInTheNamespace(t *testing.T) {
	s, ran, in := runningNamespaceAgents(t)
	am, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)

	begun, refused := rootAsks(s, "login", sigil.Sent{"namespace": "garden"})
	require.Nil(t, refused)
	assert.Equal(t, standInSignInURL, begun["url"])
	holds(t, s.agentsSignum(), "login", begun)
	home := filepath.Join(s.agentsDir, "garden", "claude-sonnet-5-5")
	assert.Contains(t, ranWith(t, ran, "0", "env"), "CLAUDE_CONFIG_DIR="+filepath.Join(home, "claude"))
	finished, refused := rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": "the-code-shown"})
	require.Nil(t, refused)
	assert.Equal(t, true, finished["signed_in"])
	underGround(t, home)

	said, refused := answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "say", sigil.Sent{"namespace": "garden", "harness": "claude", "says": "how long has the box been up?"})
	require.Nil(t, refused)
	saidIn, isSaid := said.(*protocol.NamespaceAgentSaid)
	require.True(t, isSaid)
	answer := saidIn.GetClaude()
	assert.Equal(t, "Up 3 days.", answer.GetAnswer())
	holds(t, s.agentsSignum(), "say", saidIn)
	// Run as the AGENT line says, on its own sign-in, with its own token.
	run := theRunSaying(t, ran)
	args := ranWith(t, ran, run, "args")
	assert.Equal(t, "claude-sonnet-5-5", after(args, "--model"))
	assert.Equal(t, "medium", after(args, "--effort"))
	assert.Equal(t, "Read,mcp__qntx", after(args, "--allowedTools"))
	assert.Contains(t, after(args, "--append-system-prompt"), "garden")
	assert.Contains(t, after(args, "--append-system-prompt"), am.GetAgent().GetDid())
	env := ranWith(t, ran, run, "env")
	assert.NotContains(t, env, "CLAUDE_CODE_OAUTH_TOKEN=the-plan-token", "ROOT's plan token is not the namespace agent's")
	for _, line := range env {
		assert.False(t, strings.HasPrefix(line, "QNTX_MCP_BEARER_"), "the namespace agent was handed a bearer: %s", line)
	}
	for _, line := range env {
		assert.False(t, len(line) > 13 && line[:13] == "GIT_CONFIG_GL", "the namespace agent holds no git: %s", line)
	}

	// "i wanted ground for the namespace agent under claude first"

	// Its hooks run its own ground, first on its PATH, and ground reports at the agent's door, presenting nothing.
	_, held := s.namespaceAgents.of(agentPurpose("garden", "claude-sonnet-5-5"))
	require.True(t, held)
	for _, line := range env {
		assert.False(t, strings.HasPrefix(line, "QNTX_TOKEN="), "ground was handed a token: %s", line)
	}
	assert.Contains(t, strings.Join(env, "\n"), "PATH="+filepath.Dir(comet.AgentGround(home))+":")

	// Written in garden by the agent, signed as itself; not in system, not in orchard.
	// 「[Opus 5.6] Before it stand the lines ROOT wrote: the agent it opted into, and its sign-in.」
	written := in.store["garden"].rows
	require.Greater(t, len(written), 2)
	assert.Equal(t, []string{keyLineSubject}, written[1].Subjects)
	assert.Equal(t, []string{claudeKeyName}, written[1].Predicates)
	var session []string
	for _, row := range written[2:] {
		assert.Equal(t, am.GetAgent().GetDid(), row.SignerDID)
		require.NoError(t, signing.Verify(row))
		session = append(session, row.Predicates[0])
	}
	assert.Len(t, session, 5, "told, what governs it, session start, tool, answer")
	system, _ := s.held.WriteWhatTheNodeKnowsOfItself()
	assert.Empty(t, system.(*handed).rows)
	assert.Empty(t, in.store["orchard"].rows)

	read, refused := answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "session", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	holds(t, s.agentsSignum(), "session", read)
	whole, held := read.(*protocol.SessionTranscript)
	require.True(t, held)
	require.NotEmpty(t, whole.GetTranscript().GetTurns())
	assert.Equal(t, "how long has the box been up?", whole.GetTranscript().GetTurns()[0].GetText())
}

// "Kill all other agents, they are disposable. Do Phase Three now"
//
// 「[Opus 5.5] Where the node keeps an agents' core, a namespace's agent is said there」
// 「[Opus 5.5] and nowhere else: one whose home qntx-agents cannot enter is refused, and」
// 「[Opus 5.5] no claude -p runs it as root instead. The Node Agent runs as it did.」
func TestWhereTheNodeKeepsAnAgentsCoreNoOtherAgentRunsAsRoot(t *testing.T) {
	s, ran, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden"})
	require.Nil(t, refused)
	_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": "the-code-shown"})
	require.Nil(t, refused)
	underGround(t, filepath.Join(s.agentsDir, "garden", "claude-sonnet-5-5"))
	s.agentsCore = true

	_, refused = answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "say", sigil.Sent{"namespace": "garden", "harness": "claude", "says": "how long has the box been up?"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.Says, "where qntx-agents cannot enter")
	runs, err := os.ReadDir(ran)
	require.NoError(t, err)
	for _, run := range runs {
		assert.NotContains(t, ranWith(t, ran, run.Name(), "args"), "-p", "the namespace's agent ran as root")
	}

	_, refused = saying(s, sigil.Sent{"says": "how long has the box been up?"})
	require.Nil(t, refused, "the Node Agent is not moved")
	theRunSaying(t, ran)
}

// "I want Pi to also serv the function of namespace agent alongside Claude
// code namespace agent": a namespace holds an AGENT line in each harness, the
// one in Pi an agent of its own, and the one in Claude Code stands.
func TestANamespaceOptsIntoAnAgentInPiAlongsideClaudeCode(t *testing.T) {
	s, _, in := runningNamespaceAgents(t)
	claude, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)

	_, refused = rootAsksAm(s, "set", sigil.Sent{"namespace": "garden", "harness": "pi", "model": "anthropic/claude-opus-4.6", "thinking": "low", "provider": "openrouter"})
	require.NotNil(t, refused, "nothing on the node thinks below medium")
	assert.Equal(t, "thinking", refused.Param)
	_, refused = rootAsksAm(s, "set", sigil.Sent{"namespace": "garden", "harness": "claude", "model": "claude-sonnet-5-5", "effort": "low", "permission_mode": "dontAsk"})
	require.NotNil(t, refused, "nothing on the node runs below effort medium")
	assert.Equal(t, "effort", refused.Param)

	pi, refused := rootAsksAm(s, "set", sigil.Sent{"namespace": "garden", "harness": "pi", "model": "anthropic/claude-opus-4.6", "thinking": "high", "provider": "openrouter"})
	require.Nil(t, refused)
	holds(t, s.agentsSignum(), "set", pi)
	assert.Equal(t, "garden", pi.GetNamespace())
	assert.Equal(t, "anthropic/claude-opus-4.6", pi.GetPi().GetModel())
	assert.Equal(t, "high", pi.GetPi().GetThinking())
	assert.NotEmpty(t, pi.GetPi().GetDid())
	assert.NotEqual(t, claude.GetAgent().GetDid(), pi.GetPi().GetDid(), "the agent in Pi is an agent of its own")
	assert.NotEqual(t, s.nodeAgent.did, pi.GetPi().GetDid(), "the agent in Pi is not the Node Agent")

	var harnesses []string
	for _, row := range in.store["garden"].rows {
		if slices.Contains(row.Subjects, "AGENT") {
			harnesses = append(harnesses, row.Predicates...)
		}
	}
	assert.ElementsMatch(t, []string{"claude", "pi"}, harnesses)

	am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	assert.Equal(t, claude.GetAgent().GetDid(), am.GetAgent().GetDid(), "the agent in Claude Code stands")

	_, refused = rootAsksAm(s, "set", sigil.Sent{"namespace": "garden", "harness": "pi", "model": "anthropic/claude-opus-4.6"})
	require.NotNil(t, refused)
	assert.Equal(t, "thinking", refused.Param)
}

// "shared amongst anyone who has REACH on it": who acts in the namespace
// speaks to it; who does not finds no such namespace.
func TestANamespaceAgentIsReachedByWhoActsInTheNamespace(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)

	_, refused = asking(s, visitor, auth.LevelUser, []string{"orchard"}, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.Why)

	_, refused = asking(s, visitor, auth.LevelUser, []string{"orchard"}, "say", sigil.Sent{"namespace": "garden", "harness": "claude", "says": "hello"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.Why)

	_, refused = asking(s, visitor, auth.LevelUser, []string{"orchard"}, "am", sigil.Sent{"namespace": "orchard", "harness": "claude"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.Why, "orchard opted into no agent")
	assert.Contains(t, refused.Says, "opted into no agent")

	_, refused = rootAsksAm(s, "am", sigil.Sent{"namespace": "system", "harness": "claude"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotAllowed, refused.Why, "system has no agent of its own")
}

// "The one who set's it up": the namespace's owner sets its agent, as do ROOT
// and SUPER; somebody who merely acts there does not.
func TestWhoSetsANamespacesAgent(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)

	_, refused := asking(s, visitor, auth.LevelUser, []string{"garden"}, "set", sonnetGarden)
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotAllowed, refused.Why)

	am, refused := askingAm(s, gardener, auth.LevelUser, []string{"garden"}, "set", sonnetGarden)
	require.Nil(t, refused)
	assert.Equal(t, gardener, am.GetSetBy())

	super, refused := askingAm(s, "https://example.org/super", auth.LevelSuper, nil, "set", sigil.Sent{"namespace": "orchard", "harness": "claude", "model": "claude-sonnet-5-5", "effort": "medium", "permission_mode": "dontAsk"})
	require.Nil(t, refused)
	assert.Equal(t, "https://example.org/super", super.GetSetBy())

	_, refused = askingAm(s, gardener, auth.LevelUser, []string{"garden"}, "set", sigil.Sent{"namespace": "garden", "harness": "claude", "effort": "low", "permission_mode": "dontAsk"})
	require.NotNil(t, refused)
	assert.Equal(t, "model", refused.Param, "the agent is the model named, and nothing stands in for it")
}

// The agents paths let in whoever acts in a namespace: ROOT, SUPER and USER.
// Which namespace is the handler's to ask. A token reaches /mcp: the namespace
// agent's own way to the node's sigils.
func TestTheTableLetsTheNamespacesPeopleReachItsAgent(t *testing.T) {
	compiled, err := reach.Reached()
	require.NoError(t, err)
	s, _, _ := runningNamespaceAgents(t)
	for _, held := range s.agentsSignum().GetSigils() {
		assert.Equal(t, []string{"ROOT", "SUPER", "USER"}, compiled[held.GetHttp().GetPath()], held.GetHttp().GetPath())
	}
	assert.Equal(t, []string{"ROOT", "SUPER", "TOKEN"}, compiled["/mcp"])
	require.NoError(t, s.agentsSignum().Check())
}

// theRunSaying is the one run of the stand-in that was a turn: the sign-in and
// status runs before it are Claude Code's own, and how many there were is not
// the test's to count.
func theRunSaying(t *testing.T, ran string) string {
	t.Helper()
	runs, err := os.ReadDir(ran)
	require.NoError(t, err)
	for _, run := range runs {
		if slices.Contains(ranWith(t, ran, run.Name(), "args"), "-p") {
			return run.Name()
		}
	}
	require.FailNow(t, "no run of the stand-in was a turn")
	return ""
}

var _ ats.AttestationStore = (*handed)(nil)

// "I want Pi to also serv the function of namespace agent alongside Claude
// code namespace agent": what is said to the namespace's agent in Pi is
// answered by Pi, its model calls on the namespace's own key, handed to the
// process and offered to no model, and its session written in the namespace.
func TestThePiAgentOfANamespaceAnswersOnTheNamespacesKey(t *testing.T) {
	s, _, in := runningNamespaceAgents(t)
	binary, piRan := claudeStandIn(t, piAnswered)
	piPluginRuns(t, s, binary)
	set, refused := rootAsksAm(s, "set", sigil.Sent{"namespace": "garden", "harness": "pi", "model": "anthropic/claude-opus-4.6", "thinking": "high", "provider": "openrouter"})
	require.Nil(t, refused)

	saying := sigil.Sent{"namespace": "garden", "harness": "pi", "says": "how long has the box been up?"}
	_, refused = answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "say", saying)
	require.NotNil(t, refused, "no key, no model call")
	assert.Contains(t, refused.Says, "openrouter key")

	_, refused = keysAs(s, person(gardener, auth.LevelUser, "garden"), "set", sigil.Sent{"namespace": "garden", "name": "openrouter", "value": "sk-or-the-gardeners"})
	require.Nil(t, refused)

	said, refused := answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "say", saying)
	require.Nil(t, refused)
	saidIn, isSaid := said.(*protocol.NamespaceAgentSaid)
	require.True(t, isSaid)
	holds(t, s.agentsSignum(), "say", saidIn)
	assert.Equal(t, "Up 3 days.", saidIn.GetPi().GetAnswer())

	args := ranWith(t, piRan, "0", "args")
	assert.Equal(t, "openrouter/anthropic/claude-opus-4.6", after(args, "--model"))
	assert.Equal(t, "high", after(args, "--thinking"))
	assert.Contains(t, after(args, "--append-system-prompt"), set.GetPi().GetDid())
	assert.Contains(t, args, "--no-builtin-tools", "none of Pi's own tools: the node's MCP alone")
	env := ranWith(t, piRan, "0", "env")
	assert.Contains(t, env, "OPENROUTER_API_KEY=sk-or-the-gardeners", "the namespace's key, handed to the process")
	for _, line := range env {
		assert.False(t, strings.HasPrefix(line, "QNTX_MCP_BEARER_"), "the namespace agent was handed a bearer: %s", line)
	}
	home := filepath.Join(s.agentsDir, "garden", slug.Of("anthropic/claude-opus-4.6"), "pi")
	mcp, err := os.ReadFile(filepath.Join(home, "mcp.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(mcp), "sk-or-the-gardeners", "offered to no model")
	_, err = os.Stat(filepath.Join(home, "models.json"))
	assert.True(t, os.IsNotExist(err), "no gateway of the node's stands between it and its provider")

	var signers []string
	for _, row := range in.store["garden"].rows {
		if row.SignerDID == set.GetPi().GetDid() {
			signers = append(signers, row.Predicates[0])
		}
	}
	assert.NotEmpty(t, signers, "its session is written in the namespace, signed as itself")
	system, _ := s.held.WriteWhatTheNodeKnowsOfItself()
	assert.Empty(t, system.(*handed).rows)

	am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "pi"})
	require.Nil(t, refused)
	holds(t, s.agentsSignum(), "am", am)
	assert.Equal(t, set.GetPi().GetDid(), am.GetPi().GetDid())
	assert.Equal(t, "openrouter", am.GetPi().GetProvider())

	read, refused := answeredAs(s, visitor, auth.LevelUser, []string{"garden"}, "session", sigil.Sent{"namespace": "garden", "harness": "pi"})
	require.Nil(t, refused)
	whole, held := read.(*protocol.SessionTranscript)
	require.True(t, held)
	assert.NotEmpty(t, whole.GetTranscript().GetTurns())
}
