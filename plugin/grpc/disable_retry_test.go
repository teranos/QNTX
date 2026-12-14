package grpc

import (
	"context"
	"testing"
	"time"

	pluginpkg "github.com/teranos/QNTX/plugin"
	"go.uber.org/zap"
)

// 「[Opus 5.5] On L, ix-linkedin went on restarting to cycle 149 after it was disabled,
// and claude, raven and ipluk ran 150+ restart cycles each, 5 s apart.」

func TestDisablePlugin_StopsItsRetryLoop(t *testing.T) {
	log := zap.NewNop().Sugar()
	m := NewPluginManager(log, log, "")
	registry := pluginpkg.NewRegistry("0.1.0", log)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mu.Lock()
	m.retryCancels["ix-linkedin"] = cancel
	m.failedPlugins["ix-linkedin"] = "did not connect"
	m.mu.Unlock()

	if err := m.DisablePlugin(context.Background(), "ix-linkedin", registry); err != nil {
		t.Fatalf("disabling a plugin that is only retrying: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the retry loop of a disabled plugin goes on")
	}
	m.mu.RLock()
	_, retrying := m.retryCancels["ix-linkedin"]
	_, failed := m.failedPlugins["ix-linkedin"]
	m.mu.RUnlock()
	if retrying || failed {
		t.Fatalf("a disabled plugin is still held as retrying=%v failed=%v", retrying, failed)
	}
}

func TestRetryWait_DoublesUpToTheHealthPollCeiling(t *testing.T) {
	want := map[int]time.Duration{
		1:   5 * time.Second,
		2:   10 * time.Second,
		3:   20 * time.Second,
		8:   640 * time.Second,
		9:   maxRestartBackoff,
		149: maxRestartBackoff,
	}
	for cycle, w := range want {
		if got := retryWait(cycle); got != w {
			t.Errorf("cycle %d waits %s, want %s", cycle, got, w)
		}
	}
}
