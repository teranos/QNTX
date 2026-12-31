package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/server/comet"
)

// "make sure T get's the latest ground"
// "i need solutions"
//
// 「[Opus 5.6] On t, 2026-12-28 23:47, mycelia put ground 824df19; at 11:45 the next day the node's agent, and the」
// 「[Opus 5.6] ritual box handed its copy, still ran b7e4816: nothing had been said to the agent and the node had not」
// 「[Opus 5.6] started. What mycelia puts is taken without either.」
func TestAGroundMyceliaPutsIsTakenWithoutATurnOrAStart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := runningTheNodeAgent(t, opusLow)
	home := s.nodeAgent.home
	underGround(t, home)
	s.underGround.add(home)
	put := t.TempDir()
	s.deps.cfg.Agent.Ground = put

	assert.Empty(t, s.takeGroundPut(""), "where mycelia has put none there is none to take")

	const first, second = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	groundIsPut(t, put, first)
	taken := s.takeGroundPut("")
	assert.Equal(t, first, taken)
	groundIsBuilt(t, home)
	assert.Equal(t, first, groundHeld(t, home))

	// 「[Opus 5.6] The same one is not taken again: a build that failed is not begun anew each time it is looked at.」
	require.NoError(t, os.Remove(comet.AgentGround(home)+".commit"))
	assert.Equal(t, first, s.takeGroundPut(taken))
	assert.False(t, comet.Building(home))

	groundIsPut(t, put, second)
	assert.Equal(t, second, s.takeGroundPut(taken))
	groundIsBuilt(t, home)
	assert.Equal(t, second, groundHeld(t, home))
}

// 「[Opus 5.6] groundIsPut is mycelia putting ground's tree of commit at path, and moving the link current onto it.」
func groundIsPut(t *testing.T, path, commit string) {
	t.Helper()
	bin := filepath.Join(path, commit, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	for _, name := range []string{"ground", "ground_hook", "ground_sky", "ground_drive", "ground_code"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n# "+commit+"\n"), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(path, commit, "commit"), []byte(commit+"\n"), 0o644))
	require.NoError(t, os.Symlink(commit, filepath.Join(path, ".current")))
	require.NoError(t, os.Rename(filepath.Join(path, ".current"), filepath.Join(path, "current")))
}

func groundIsBuilt(t *testing.T, home string) {
	t.Helper()
	require.NoError(t, comet.BuildEnded(t.Context(), home))
}

func groundHeld(t *testing.T, home string) string {
	t.Helper()
	held, err := os.ReadFile(comet.AgentGround(home) + ".commit")
	require.NoError(t, err, comet.LastBuild(home))
	return string(held)
}
