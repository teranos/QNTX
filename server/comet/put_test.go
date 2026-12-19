package comet

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Fable 5.2] putGround is mycelia putting ground at path, as its stands.d does: the tree of a commit, whole,」
// 「[Fable 5.2] and the link current moved onto it in one rename.」
func putGround(t *testing.T, path, commit string) {
	t.Helper()
	bin := filepath.Join(path, commit, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	for _, name := range engineBinaries {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(name+" of "+commit), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(path, commit, "commit"), []byte(commit+"\n"), 0o644))
	require.NoError(t, os.Symlink(commit, filepath.Join(path, ".current")))
	require.NoError(t, os.Rename(filepath.Join(path, ".current"), filepath.Join(path, "current")))
}

const (
	onePut     = "1111111111111111111111111111111111111111"
	anotherPut = "2222222222222222222222222222222222222222"
)

// "nothing about ground or mycelia or laye or QNTX demands it to be custom compiled for their standard users"
func TestAnAgentRunsTheGroundMyceliaPutAndNothingIsCompiled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	node := &engineMaker{builds: t.TempDir()}
	put, home := t.TempDir(), t.TempDir()
	builder := Builder{Node: node, NixBin: "/nix/bin", Put: put}

	putGround(t, put, onePut)
	require.Error(t, builder.PutStands(home), "an agent with no ground stands on none that was put")
	require.NoError(t, builder.BuildAgent(context.Background(), home, "http://127.0.0.1:8772"))
	require.NoError(t, builder.PutStands(home))

	putGround(t, put, anotherPut)
	assert.ErrorContains(t, builder.PutStands(home), "mycelia put ground 2222222, and the agent's is 1111111")
	require.NoError(t, builder.BuildAgent(context.Background(), home, "http://127.0.0.1:8772"))
	require.NoError(t, builder.PutStands(home))

	assert.Empty(t, node.ran(), "nothing is compiled")
	for _, name := range engineBinaries {
		held, err := os.ReadFile(filepath.Join(home, "bin", name))
		require.NoError(t, err)
		assert.Equal(t, name+" of "+anotherPut, string(held))
	}
}

// 「[Fable 5.2] Before mycelia has put one, an agent's ground stays as it is, and none is compiled in its place.」
func TestAnAgentKeepsItsGroundUntilMyceliaPutsOne(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	node := &engineMaker{builds: t.TempDir()}
	home := t.TempDir()
	builder := Builder{Node: node, NixBin: "/nix/bin", Put: t.TempDir()}

	assert.NoError(t, builder.PutStands(home))
	assert.ErrorContains(t, builder.BuildAgent(context.Background(), home, "http://127.0.0.1:8772"), "mycelia has put no ground")
	assert.Empty(t, node.ran())
}

// 「[Fable 5.2] A tree that lacks a binary an agent runs is not given to it.」
func TestAGroundPutWithoutABinaryIsNotGiven(t *testing.T) {
	put := t.TempDir()
	putGround(t, put, onePut)
	require.NoError(t, os.Remove(filepath.Join(put, onePut, "bin", "ground_sky")))

	err := Builder{Node: &engineMaker{builds: t.TempDir()}, Put: put}.BuildAgent(context.Background(), t.TempDir(), "http://127.0.0.1:8772")
	assert.ErrorContains(t, err, "holds no ground_sky")
}

// 「[Fable 5.2] A node mycelia puts no ground on builds it, as before.」
func TestANodeWithNoGroundPutBuildsIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	node := &engineMaker{builds: t.TempDir()}
	builder := Builder{Node: node, NixBin: "/nix/bin"}
	home := t.TempDir()

	require.NoError(t, builder.BuildAgent(context.Background(), home, "http://127.0.0.1:8772"))
	assert.NoError(t, builder.PutStands(home))
	assert.NotEmpty(t, node.ran())
}
