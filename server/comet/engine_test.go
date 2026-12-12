package comet

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// engineMaker is a node whose make leaves each binary its goal builds, and says which goals it ran.
type engineMaker struct {
	builds   string
	failOn   string
	failOnce bool
	mu       sync.Mutex
	goals    []string
}

func (e *engineMaker) Latest(context.Context, Source) (string, error) { return "0123456789abcdef", nil }

func (e *engineMaker) Fetch(context.Context, Source, string, string) error { return nil }

func (e *engineMaker) BuildsDir() (string, error) { return e.builds, nil }

func (e *engineMaker) Run(_ context.Context, dir string, _ []string, name string, args ...string) error {
	if name != "nice" || !slices.Contains(args, "make") {
		return nil
	}
	goal := args[len(args)-1]
	e.mu.Lock()
	e.goals = append(e.goals, goal)
	fails := goal == e.failOn
	if fails && e.failOnce {
		e.failOn = ""
	}
	e.mu.Unlock()
	if fails {
		return errors.Newf("make %s was stopped", goal)
	}
	built := goal
	if goal == "build" {
		built = "ground"
	}
	return os.WriteFile(filepath.Join(dir, built), []byte("the engine's "+built), 0o755)
}

func (e *engineMaker) ran() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.goals)
}

// 「[Opus 5.5] Two agents run under one engine, built once: the second agent's ground compiles nothing.」
func TestAgentsRunUnderOneEngineBuiltOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	node := &engineMaker{builds: t.TempDir()}
	builder := Builder{Node: node, NixBin: "/nix/bin"}
	first, second := t.TempDir(), t.TempDir()

	require.NoError(t, builder.BuildAgent(context.Background(), first, "http://127.0.0.1:8772"))
	require.NoError(t, builder.BuildAgent(context.Background(), second, "http://127.0.0.1:8773"))

	assert.Equal(t, []string{"build", "ground_hook", "ground_sky", "ground_drive"}, node.ran())
	for _, name := range engineBinaries {
		of, err := os.ReadFile(filepath.Join(first, "bin", name))
		require.NoError(t, err)
		assert.Equal(t, "the engine's "+name, string(of))
		other, err := os.ReadFile(filepath.Join(second, "bin", name))
		require.NoError(t, err)
		assert.Equal(t, of, other, "%s differs between two agents", name)
	}
}

// 「[Opus 5.5] A build the node's restart ended goes on from the binaries it kept.」
func TestAnEngineBuildGoesOnFromWhatItKept(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	node := &engineMaker{builds: t.TempDir(), failOn: "ground_sky"}
	builder := Builder{Node: node, NixBin: "/nix/bin"}
	home := t.TempDir()

	require.Error(t, builder.BuildAgent(context.Background(), home, "http://127.0.0.1:8772"))
	node.failOn = ""
	require.NoError(t, builder.BuildAgent(context.Background(), home, "http://127.0.0.1:8772"))

	assert.Equal(t, []string{"build", "ground_hook", "ground_sky", "ground_sky", "ground_drive"}, node.ran())
	_, err := os.Stat(filepath.Join(node.builds, "comet-agents", "0123456"))
	assert.NoError(t, err)
}

// 「[Opus 5.5] A ground build that failed is tried again without anyone saying anything, and the」
// 「[Opus 5.5] agent runs under ground once it is built: the try after builds only what is missing.」
func TestAFailedGroundBuildIsTriedAgain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pause := agentBuildPause
	agentBuildPause = 10 * time.Millisecond
	t.Cleanup(func() { agentBuildPause = pause })
	node := &engineMaker{builds: t.TempDir(), failOn: "ground_drive", failOnce: true}
	home := t.TempDir()

	Builder{Node: node, NixBin: "/nix/bin"}.GroundAgent(context.Background(), home, "http://127.0.0.1:8772",
		func(string) error { return nil }, func(string, ...any) {})
	require.NoError(t, BuildEnded(context.Background(), home))

	assert.Equal(t, []string{"build", "ground_hook", "ground_sky", "ground_drive", "ground_drive"}, node.ran())
	assert.NoError(t, Under(home))
}
