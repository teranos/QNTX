package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	pluginpkg "github.com/teranos/QNTX/plugin"
	errors "github.com/teranos/sacred-error"
)

// "they dont come back? oh, that sounddddds like an issue"
//
// 「[Opus 5.6] On k, cyrnel came up after boot had registered what was there, and nothing took it in: it」
// 「[Opus 5.6] ran, and k embedded nothing until it was restarted (2026-12-24).」

// 「[Opus 5.6] booting is a manager of a node that has not started yet, and a plugin "mock" to load.」
func booting(t *testing.T) (*PluginManager, *pluginpkg.Registry, *mockPlugin, func()) {
	t.Helper()
	logger := zaptest.NewLogger(t).Sugar()
	mock := newMockPlugin()
	addr, cleanup := startTestServer(t, mock)
	t.Cleanup(cleanup)
	m := NewPluginManager(logger, logger, "")
	t.Cleanup(m.shutdownCancel)
	registry := pluginpkg.NewRegistry("0.1.0", logger)
	registry.PreRegister("mock")
	return m, registry, mock, func() {
		require.NoError(t, m.loadPlugin(context.Background(), PluginConfig{Name: "mock", Enabled: true, Source: RunningAt(addr)}))
	}
}

func TestAPluginThatComesUpAfterBootIsTakenIn(t *testing.T) {
	m, registry, mock, load := booting(t)
	assert.Empty(t, m.TakeAtBoot(), "nothing had loaded when boot was done loading")
	registry.MarkFailed("mock", "nothing answered there")
	load()

	came := make(chan error, 1)
	go func() { came <- bootComeback{m: m}.back(context.Background(), "mock") }()
	select {
	case <-came:
		t.Fatal("taken in before the node had started")
	case <-time.After(100 * time.Millisecond):
	}

	m.Up(registry, newMockServices(t, zaptest.NewLogger(t).Sugar()))
	select {
	case err := <-came:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("not taken in once the node had started")
	}
	assert.True(t, mock.initCalled, "nobody initialized it")
	assert.True(t, registry.IsReady("mock"))
	_, there := registry.Get("mock")
	assert.True(t, there, "nobody registered it")
}

// 「[Opus 5.6] One that came back in time is boot's: it is not initialized a second time.」
func TestAPluginBootTookIsBoots(t *testing.T) {
	m, registry, mock, load := booting(t)
	load()
	require.Len(t, m.TakeAtBoot(), 1)
	m.Up(registry, newMockServices(t, zaptest.NewLogger(t).Sugar()))
	require.NoError(t, bootComeback{m: m}.back(context.Background(), "mock"))
	assert.False(t, mock.initCalled)
}

// 「[Opus 5.6] A restart or a disable while it waits takes it over.」
func TestAPluginTakenOverWhileItWaitsIsLeft(t *testing.T) {
	m, _, mock, load := booting(t)
	load()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, bootComeback{m: m}.back(ctx, "mock"))
	assert.False(t, mock.initCalled)
}

// 「[Opus 5.6] Why it still does not load is what the node says of it now, and not what it said at boot.」
func TestAPluginThatStaysDownAfterBootSaysWhy(t *testing.T) {
	m, registry, _, _ := booting(t)
	bootComeback{m: m}.down("mock", errors.New("while booting"))
	_, said := registry.GetError("mock")
	assert.False(t, said, "boot says it itself")
	m.Up(registry, newMockServices(t, zaptest.NewLogger(t).Sugar()))
	bootComeback{m: m}.down("mock", errors.New("no such binary"))
	why, _ := registry.GetError("mock")
	assert.Equal(t, "no such binary", why)
}

// 「[Opus 5.6] One that boot would have waited for is waited for when it comes up after boot.」
func TestAPluginOfTheBootHasTheBootsTimeToInitialize(t *testing.T) {
	assert.Equal(t, InitializeAtBoot, initializesWithin(BannerBoot))
	assert.Less(t, initializesWithin(BannerRestart), InitializeAtBoot, "who asked for a restart is told sooner")
}
