package comet

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	onelinePbt = "eval oneline {\n  file: \"oneline.py\"\n  description: \"One line?\"\n}\n"
	onelinePy  = "import sys\nsys.exit(\"no page\")\n"
)

// "so a separate file would have to be built into the sand"
//
// 「[Opus 5.6] An eval names the .py next to its pbt (ground tools/evalfile.d), so whoever's controls are gathered,」
// 「[Opus 5.6] the .py come with the pbt and under the same beginning.」
func TestThePythonComesWithTheControlsThatNameIt(t *testing.T) {
	held := map[string]string{"rules.pbt": onelinePbt, "oneline.py": onelinePy, "README.md": "no control"}

	t.Run("a machine's", func(t *testing.T) {
		machine := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(machine, "controls"), 0o755))
		for name, text := range held {
			require.NoError(t, os.WriteFile(filepath.Join(machine, "controls", name), []byte(text), 0o644))
		}
		require.NoError(t, os.WriteFile(filepath.Join(machine, "controls", "qntx.pbt"), []byte(nodeNamePbt), 0o644))
		sand, err := machineSand(machine, "abcd-nl/l")
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"machine-qntx.pbt": nodeNamePbt, "machine-rules.pbt": onelinePbt, "machine-oneline.py": onelinePy}, sand)
	})

	t.Run("an agent's grove checkout's", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		home := t.TempDir()
		groveCheckout(t, home, held)
		sand, err := AgentSand(home, doorOfOne)
		require.NoError(t, err)
		assert.Equal(t, onelinePy, sand["grove-oneline.py"])
		assert.Len(t, sand, 3)
	})

	t.Run("the node's, where a change to the Python alone is a change", func(t *testing.T) {
		node, builder := aNodeWithControls(t, held)
		ctx := context.Background()
		home := t.TempDir()
		require.NoError(t, builder.TakeControls(ctx))
		require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))
		local := filepath.Join(node.builds, "comet-agents-controls", "ground", "controls", "local")
		copied, err := os.ReadFile(filepath.Join(local, "node-oneline.py"))
		require.NoError(t, err)
		assert.Equal(t, onelinePy, string(copied))
		sand, err := builder.TurnSand(home)
		require.NoError(t, err)
		pbt, err := builder.Pbt(home, sand)
		require.NoError(t, err)
		assert.Equal(t, onelinePy, pbt["node-oneline.py"], "it governs the agent as the pbt does")

		require.NoError(t, builder.NodeSandStands(home))
		node.controls = map[string]string{"rules.pbt": onelinePbt, "oneline.py": "print(1)\n"}
		require.NoError(t, builder.TakeControls(ctx))
		assert.ErrorContains(t, builder.NodeSandStands(home), "changed since the sand")
	})
}

// 「[Opus 5.6] Python with no pbt beside it is no control: an agent with none is given no sand.」
func TestPythonWithNoPbtIsNoControl(t *testing.T) {
	_, builder := aNodeWithControls(t, map[string]string{"oneline.py": onelinePy, "qntx.pbt": nodeNamePbt})
	require.NoError(t, builder.TakeControls(context.Background()))
	sand, taken, err := nodeControls()
	require.NoError(t, err)
	assert.True(t, taken)
	assert.Empty(t, sand)

	home := t.TempDir()
	groveCheckout(t, home, map[string]string{"oneline.py": onelinePy})
	agents, err := AgentSand(home, doorOfOne)
	require.NoError(t, err)
	assert.Len(t, agents, 1)
}

// 「[Opus 5.6] ground finds the .py by what the name of its pbt begins with, which .origins says, so each is said」
// 「[Opus 5.6] there: with a dash where nothing says whose it is, which ground's stamp reads as nobody's.」
func TestWhatANameBeginsWithIsSaidWhereNobodyKnowsWhoseItIs(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": onelinePbt, "oneline.py": onelinePy})
	ctx := context.Background()
	require.NoError(t, builder.TakeControls(ctx))
	dir, err := nodeControlsDir()
	require.NoError(t, err)
	require.NoError(t, os.Remove(takenFrom(dir)))
	require.NoError(t, builder.BuildAgent(ctx, t.TempDir(), doorOfOne))
	said, err := os.ReadFile(filepath.Join(node.builds, "comet-agents-controls", "ground", "controls", "local", ".origins"))
	require.NoError(t, err)
	assert.Equal(t, "node- -\n", string(said))
}
