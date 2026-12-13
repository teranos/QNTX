package comet

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

func quiet(string, ...any) {}

// 「[Opus 5.5] A person's turn to an agent whose ground is building waits for the build to end,
// 「[Opus 5.5] and then reads what it came to.」」
func TestATurnWaitsForTheGroundBuilding(t *testing.T) {
	home := t.TempDir()
	release := make(chan struct{})
	buildAgentApart(home, func() error { <-release; return errors.New("libmcp's tests failed") }, quiet)
	require.True(t, Building(home))

	waited := make(chan error, 1)
	go func() { waited <- BuildEnded(context.Background(), home) }()
	select {
	case err := <-waited:
		t.Fatalf("the turn did not wait for the build: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-waited:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the turn still waits after the build ended")
	}
	assert.False(t, Building(home))
	assert.ErrorContains(t, Under(home), "its last ground build failed: libmcp's tests failed")
}

func TestATurnLeftWhileTheGroundBuildsIsSaid(t *testing.T) {
	home := t.TempDir()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	buildAgentApart(home, func() error { <-release; return nil }, quiet)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorContains(t, BuildEnded(ctx, home), "the caller left while the agent's ground was building")
}

func TestNoBuildGoingIsNotWaitedFor(t *testing.T) {
	assert.NoError(t, BuildEnded(context.Background(), t.TempDir()))
}
