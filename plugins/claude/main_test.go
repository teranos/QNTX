package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin"
)

// 「[Fable 5.2] The node asks the plugin's health every ten seconds, gives it five to answer,」
// 「[Fable 5.2] and restarts it at the second miss. A turn that verifies Claude Code takes」
// 「[Fable 5.2] longer than that on q: Health is answered while it does, the turn gets the」
// 「[Fable 5.2] binary when it is done, and the next turn does not verify it again.」
func TestHealthIsAnsweredWhileClaudeCodeIsVerified(t *testing.T) {
	verifying, verified := make(chan struct{}), make(chan struct{})
	var asked atomic.Int32
	p := &claudePlugin{ensure: func(context.Context) (string, error) {
		if asked.Add(1) == 1 {
			close(verifying)
		}
		<-verified
		return "/held/claude", nil
	}}

	turn := make(chan string, 1)
	go func() {
		binary, err := p.held(context.Background())
		if err != nil {
			binary = "not held: " + err.Error()
		}
		turn <- binary
	}()
	<-verifying

	answered := make(chan plugin.HealthStatus, 1)
	go func() { answered <- p.Health(context.Background()) }()
	select {
	case health := <-answered:
		assert.True(t, health.Healthy, health.Message)
	case <-time.After(2 * time.Second):
		t.Fatal("Health waited on Claude Code being verified, and the node restarts a plugin that does")
	}

	close(verified)
	require.Equal(t, "/held/claude", <-turn)
	again, err := p.held(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/held/claude", again)
	assert.Equal(t, int32(1), asked.Load(), "Claude Code was verified again by the next turn")
}
