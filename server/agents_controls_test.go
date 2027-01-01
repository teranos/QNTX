package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/teranos/QNTX/internal/forge"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/comet"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.6] envOfATurn is the environment one turn of the Node Agent is run with.」
func envOfATurn(t *testing.T, s *QNTXServer, withoutGround bool) []string {
	t.Helper()
	caller := httptest.NewRequest(http.MethodPost, "/api/agent/say", nil)
	env := []string{}
	turn := aTurn{
		withoutClaude: true, withoutGround: withoutGround,
		in:     &inHarness{file: claudeSessionFile, turn: make(chan struct{}, 1)},
		called: "Claude Code",
		ready:  func(context.Context, string, bool) (bool, *protocol.Refusal) { return false, nil },
		run: func(r turnRun) (proto.Message, error) {
			env = r.env
			return &protocol.ClaudeSaid{Answer: "Up 3 days.", Session: r.session}, nil
		},
	}
	_, refused := s.sayInHarness(sigil.WithCaller(context.Background(), caller), caller, s.nodeAgent, "how long has the box been up?", turn)
	require.Nil(t, refused)
	return env
}

// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
//
// 「[Opus 5.6] Every turn under ground names the sand built from the node's controls.」
func TestATurnNamesTheControlsThatGovernIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s, _ := runningTheNodeAgent(t, opusLow)
	for _, said := range envOfATurn(t, s, false) {
		assert.NotContains(t, said, comet.SandVar, "a node that names no controls gives none")
	}

	s.deps.cfg.Agent.Controls = "abcd-nl/q"
	platform, err := comet.Native()
	require.NoError(t, err)
	controls := filepath.Join(home, ".qntx", "agents-controls")
	require.NoError(t, os.MkdirAll(controls, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(controls, "rules.pbt"), []byte("scope {}\n"), 0o644))
	require.NoError(t, os.WriteFile(comet.AgentGround(s.nodeAgent.home)+".commit", []byte("1111111111111111"), 0o644))
	sand := filepath.Join(home, ".qntx", "agents-sands", "1111111", comet.SandFile(platform))
	require.NoError(t, os.MkdirAll(filepath.Dir(sand), 0o755))
	require.NoError(t, os.WriteFile(sand, []byte("the sand"), 0o755))

	assert.Contains(t, envOfATurn(t, s, false), comet.SandVar+"="+sand)
	assert.NotContains(t, envOfATurn(t, s, true), comet.SandVar+"="+sand)
}

// 「[Opus 5.6] A merge into the repository of controls moves them, and nothing else does.」
func TestOnlyAMergeIntoTheirRepositoryMovesTheControls(t *testing.T) {
	s, _ := runningTheNodeAgent(t, opusLow)
	push := func(host, path, ref string) forge.Push {
		return forge.Push{Repo: forge.Repo{Host: host, Path: path}, Ref: ref, DefaultBranch: "master"}
	}
	merged := push(forge.GitHub, "abcd-nl/q", "refs/heads/master")
	assert.False(t, s.controlsMovedBy(merged), "a node that names no controls has none to move")
	s.deps.cfg.Agent.Controls = "abcd-nl/q"
	assert.True(t, s.controlsMovedBy(merged))
	assert.False(t, s.controlsMovedBy(push(forge.GitHub, "abcd-nl/q", "refs/heads/obsidian-syncbvh")), "written, and not merged yet")
	assert.False(t, s.controlsMovedBy(push(forge.GitHub, "abcd-nl/k", "refs/heads/master")))
	assert.False(t, s.controlsMovedBy(push("forge.example", "abcd-nl/q", "refs/heads/master")))
}

// 「[Opus 5.6] After owner/repo comes the folder in it. A merge into the repository moves them all the same.」
func TestTheControlsAreNamedByTheirFolder(t *testing.T) {
	s, _ := runningTheNodeAgent(t, opusLow)
	s.deps.cfg.Agent.Controls = "abcd-nl/all/machines/t"
	assert.Equal(t, comet.Source{Owner: "abcd-nl", Repo: "all", Folder: "machines/t"}, s.agentsControls())
	assert.True(t, s.controlsMovedBy(forge.Push{
		Repo: forge.Repo{Host: forge.GitHub, Path: "abcd-nl/all"}, Ref: "refs/heads/main", DefaultBranch: "main",
	}))
}
