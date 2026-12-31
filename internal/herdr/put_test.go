package herdr

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func putVersion(t *testing.T, dir, version string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, version), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, version, "herdr-core"), []byte("#!/bin/sh\necho "+version+"\n"), mode))
	next := filepath.Join(dir, ".next")
	require.NoError(t, os.Symlink(version, next))
	require.NoError(t, os.Rename(next, filepath.Join(dir, "current")))
}

// 「[Opus 5.6] The node is handed the link, so what mycelia puts later is what it runs from then on.」
func TestTheHerdrCoreMyceliaPutIsTheOneRun(t *testing.T) {
	dir := t.TempDir()
	putVersion(t, dir, "0.1.23", 0o755)
	hc, err := Put(context.Background(), dir, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "current", "herdr-core"), hc)
	putVersion(t, dir, "0.1.24", 0o755)
	runs, err := filepath.EvalSymlinks(hc)
	require.NoError(t, err)
	assert.Equal(t, "0.1.24", filepath.Base(filepath.Dir(runs)))
}

func TestAHerdrCoreNotYetPutIsWaitedFor(t *testing.T) {
	before := putLook
	putLook = 10 * time.Millisecond
	t.Cleanup(func() { putLook = before })
	dir := t.TempDir()
	came := make(chan error, 1)
	go func() {
		_, err := Put(context.Background(), dir, zap.NewNop().Sugar())
		came <- err
	}()
	select {
	case err := <-came:
		t.Fatalf("none was put, and it was not waited for: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	putVersion(t, dir, "0.1.23", 0o755)
	select {
	case err := <-came:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("it was put, and not seen")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Put(ctx, t.TempDir(), zap.NewNop().Sugar())
	assert.Error(t, err, "a node that ends waits no more")
}

func TestWhatIsNoProgramIsNotRun(t *testing.T) {
	dir := t.TempDir()
	putVersion(t, dir, "0.1.23", 0o644)
	_, err := Put(context.Background(), dir, zap.NewNop().Sugar())
	assert.ErrorContains(t, err, "no program")
	_, err = Put(context.Background(), "herdr-core", zap.NewNop().Sugar())
	assert.ErrorContains(t, err, "absolute")
}
