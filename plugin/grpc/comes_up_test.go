package grpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

// "so its like a deprioritised plugin, they will run, but they will get out of the way more than they want to be active,"
//
// 「[Opus 5.5] A plugin that yields is given longer to come up than the one that does not.」
func TestAPluginThatYieldsIsGivenLongerToComeUp(t *testing.T) {
	assert.Greater(t, comesUpWithin(true), 10*comesUpWithin(false))
}

// 「[Opus 5.5] One whose process ended is not waited for, and the error says it ended.」
func TestAPluginThatEndedIsNotWaitedFor(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "qntx-ends-plugin")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\necho QNTX_PLUGIN_PORT=1\nexit 3\n"), 0o755))
	logger := zaptest.NewLogger(t).Sugar()
	manager := NewPluginManager(logger, logger, filepath.Join(dir, "pids"))
	manager.logDir = filepath.Join(dir, "logs")

	began := time.Now()
	_, _, _, err := manager.launch(context.Background(), PluginConfig{Name: "ends", Enabled: true, Source: LaunchBinary(binary)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ended")
	assert.Less(t, time.Since(began), 4*time.Second)
}
