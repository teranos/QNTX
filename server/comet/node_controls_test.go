package comet

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] controlsNode is a node whose GitHub holds one repository of controls beside ground, and whose」
// 「[Opus 5.6] make sand folds the pbt it is given into the sand, so a sand says what it was built from.」
type controlsNode struct {
	agentNode
	source   Source
	controls map[string]string
	gitHub   error
	broken   bool
	sands    int
	folder   string
	links    map[string]string
}

func (n *controlsNode) Latest(_ context.Context, source Source) (string, error) {
	if source == n.source && n.gitHub != nil {
		return "", n.gitHub
	}
	return "0123456789abcdef", nil
}

func (n *controlsNode) Run(ctx context.Context, dir string, env []string, name string, args ...string) error {
	if name == "tar" {
		into := args[len(args)-1]
		if filepath.Base(into) != "node" {
			return nil
		}
		if err := os.MkdirAll(filepath.Join(into, n.folder, "controls"), 0o755); err != nil {
			return err
		}
		for file, pbt := range n.controls {
			if err := os.WriteFile(filepath.Join(into, n.folder, "controls", file), []byte(pbt), 0o644); err != nil {
				return err
			}
		}
		for link, to := range n.links {
			if err := os.Symlink(to, filepath.Join(into, link)); err != nil {
				return err
			}
		}
		return nil
	}
	if len(args) == 0 || args[len(args)-1] != "sand" {
		return n.agentNode.Run(ctx, dir, env, name, args...)
	}
	n.sands++
	if n.broken {
		return errors.New("controls/local/node-rules.pbt: unclosed block")
	}
	if err := n.agentNode.Run(ctx, dir, env, name, args...); err != nil {
		return err
	}
	folded, err := filepath.Glob(filepath.Join(dir, "controls", "local", "*.pbt"))
	if err != nil {
		return err
	}
	whole := ""
	for _, path := range folded {
		pbt, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		whole += filepath.Base(path) + "\n" + string(pbt)
	}
	platform, err := Native()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "build", SandFile(platform)), []byte(whole), 0o644)
}

const (
	doorOfOne   = "http://127.0.0.1:8772"
	rulesPbt    = "scope {\n  path: \"/agents/garden/\"\n  event: \"SessionStart\"\n  control { name: \"test\" msg: \"one\" }\n}\n"
	changedPbt  = "scope {\n  path: \"/agents/garden/\"\n  event: \"SessionStart\"\n  control { name: \"test\" msg: \"two\" }\n}\n"
	nodeNamePbt = "qntx {\n  url: \"http://127.0.0.1:8770\"\n}\n"
)

// 「[Opus 5.6] aNodeWithControls is a node that names a repository of controls holding pbt, and its builder.」
func aNodeWithControls(t *testing.T, pbt map[string]string) (*controlsNode, Builder) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	source := Source{Owner: "abcd-nl", Repo: "q"}
	node := &controlsNode{agentNode: agentNode{builds: t.TempDir()}, source: source, controls: pbt}
	return node, Builder{Node: node, NixBin: "/nix/bin", Controls: source, Sands: t.TempDir()}
}

// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
//
// 「[Opus 5.6] One sand is built for every agent, and each agent's turn names it.」
func TestTheNodesPbtReachesEveryAgentInOneSand(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt, "qntx.pbt": nodeNamePbt, "README.md": "no pbt"})
	one, another := t.TempDir(), t.TempDir()
	ctx := context.Background()

	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildNodeSand(ctx))
	require.NoError(t, builder.BuildAgent(ctx, one, doorOfOne))
	require.NoError(t, builder.BuildAgent(ctx, another, "http://127.0.0.1:8773"))
	assert.Equal(t, 1, node.sands, "one sand is built, however many agents hold it")

	for _, home := range []string{one, another} {
		sand, err := builder.TurnSand(home)
		require.NoError(t, err)
		held, err := os.ReadFile(sand)
		require.NoError(t, err)
		assert.Contains(t, string(held), rulesPbt)
		assert.NotContains(t, string(held), "8770", "an agent reaches the node at its own door, not where the machine does")
		require.NoError(t, builder.NodeSandStands(home))
		pbt, err := builder.Pbt(home, sand)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"node-rules.pbt": rulesPbt}, pbt)
	}
}

// 「[Opus 5.6] The controls of a node may stand in a folder of a repository. One that is not in it is said, and」
// 「[Opus 5.6] the controls taken before stay.」
func TestTheControlsStandInAFolder(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	node.folder = "machines/t"
	builder.Controls.Folder = "machines/t"
	node.source = builder.Controls
	ctx := context.Background()
	require.NoError(t, builder.TakeControls(ctx))
	taken, _, err := nodeControls()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"node-rules.pbt": rulesPbt}, taken)

	// 「[Opus 5.6] A link in the repository leads to nothing outside of it.」
	outside := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(outside, "controls"), 0o755))
	node.links = map[string]string{"machines/out": outside, "machines/u": "t"}
	for _, wrong := range []string{"machines/x", "../t", "machines/out"} {
		builder.Controls.Folder = wrong
		require.ErrorContains(t, builder.TakeControls(ctx), wrong)
		taken, _, err = nodeControls()
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"node-rules.pbt": rulesPbt}, taken)
	}
	require.DirExists(t, filepath.Join(outside, "controls"))
	builder.Controls.Folder = "machines/u"
	require.NoError(t, builder.TakeControls(ctx))
}

// 「[Opus 5.6] A sand says whose each pbt in it is. The same pbt taken from another repository is built again,」
// 「[Opus 5.6] or it goes on naming the one it came from before.」
func TestTheSamePbtOfAnotherRepositoryIsBuiltAgain(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	home, ctx := t.TempDir(), context.Background()
	groveCheckout(t, home, map[string]string{"grove.pbt": willow})
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))
	require.NoError(t, builder.NodeSandStands(home))
	require.NoError(t, SandStands(home, doorOfOne))

	builder.Controls = Source{Owner: "abcd-nl", Repo: "all", Folder: "machines/q"}
	node.source, node.folder = builder.Controls, builder.Controls.Folder
	require.NoError(t, builder.TakeControls(ctx))
	require.Error(t, builder.NodeSandStands(home))
	require.Error(t, SandStands(home, doorOfOne))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))
	require.NoError(t, builder.NodeSandStands(home))
	require.NoError(t, SandStands(home, doorOfOne))
}

// 「[Opus 5.6] A merge that changes, adds or removes pbt is taken, and the sand built again from it.」
func TestAChangedPbtIsBuiltAgain(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	home, ctx := t.TempDir(), context.Background()
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))

	node.controls = map[string]string{"rules.pbt": changedPbt}
	require.NoError(t, builder.TakeControls(ctx))
	require.Error(t, builder.NodeSandStands(home))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))
	require.NoError(t, builder.NodeSandStands(home))
	sand, err := builder.TurnSand(home)
	require.NoError(t, err)
	held, err := os.ReadFile(sand)
	require.NoError(t, err)
	assert.Contains(t, string(held), changedPbt)

	node.controls = map[string]string{"qntx.pbt": nodeNamePbt}
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.NodeSandStands(home))
	sand, err = builder.TurnSand(home)
	require.NoError(t, err)
	assert.Empty(t, sand, "pbt taken away governs nobody")
}

// 「[Opus 5.6] An agent with rituals of its own holds them and the node's pbt together.」
func TestAnAgentWithRitualsHoldsTheNodesPbtBesideThem(t *testing.T) {
	_, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	home, ctx := t.TempDir(), context.Background()
	groveCheckout(t, home, map[string]string{"grove.pbt": willow})
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))

	sand, err := builder.TurnSand(home)
	require.NoError(t, err)
	held, err := os.ReadFile(sand)
	require.NoError(t, err)
	assert.Contains(t, string(held), rulesPbt)
	assert.Contains(t, string(held), "ritual willow")
	pbt, err := builder.Pbt(home, sand)
	require.NoError(t, err)
	assert.Equal(t, rulesPbt, pbt["node-rules.pbt"])
	assert.Equal(t, willow, pbt["grove-grove.pbt"])
	require.NoError(t, SandStands(home, doorOfOne))
}

// 「[Opus 5.6] pbt that does not build is said as ground said it. The sand built before stays held, and the」
// 「[Opus 5.6] same pbt is not compiled over and over for each agent.」
func TestPbtThatDoesNotBuildIsSaidAndTheLastSandStays(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	home, ctx := t.TempDir(), context.Background()
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))

	node.controls, node.broken = map[string]string{"rules.pbt": "scope {"}, true
	require.NoError(t, builder.TakeControls(ctx))
	node.sands = 0
	require.ErrorContains(t, builder.BuildNodeSand(ctx), "unclosed block")
	for range agentBuildTries + 2 {
		require.ErrorContains(t, builder.BuildAgent(ctx, home, doorOfOne), "unclosed block")
	}
	assert.Equal(t, agentBuildTries, node.sands)
	pbt, err := builder.Pbt(home, "")
	require.NoError(t, err)
	assert.Empty(t, pbt, "an agent with no sand of its own")
	sand, err := builder.TurnSand(home)
	require.NoError(t, err)
	held, err := os.ReadFile(sand)
	require.NoError(t, err)
	assert.Contains(t, string(held), rulesPbt)
	pbt, err = builder.Pbt(home, sand)
	require.NoError(t, err)
	assert.Equal(t, rulesPbt, pbt["node-rules.pbt"], "what governs it is what was built, not what was written after")
}

// 「[Opus 5.6] An agent is not said anything ungoverned: pbt that is there and in no sand yet is an error.」
func TestAnAgentWithoutTheNodesSandIsNotSaidAnything(t *testing.T) {
	_, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	require.NoError(t, builder.TakeControls(context.Background()))
	_, err := builder.TurnSand(t.TempDir())
	require.ErrorContains(t, err, "abcd-nl/q")
}

// 「[Opus 5.6] GitHub not answering leaves the pbt taken before in place.」
func TestControlsThatDoNotComeLeaveTheOnesHeld(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	home, ctx := t.TempDir(), context.Background()
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))
	node.gitHub = errors.New("GitHub answered 502")
	require.ErrorContains(t, builder.TakeControls(ctx), "GitHub answered 502")
	require.NoError(t, builder.NodeSandStands(home))
}

// 「[Opus 5.6] A node that names no repository of controls runs its agents as before.」
func TestANodeThatNamesNoControlsGivesNone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	builder := Builder{Node: agentNode{builds: t.TempDir()}, NixBin: "/nix/bin", Sands: t.TempDir()}
	home := t.TempDir()
	require.NoError(t, builder.TakeControls(context.Background()))
	require.NoError(t, builder.BuildAgent(context.Background(), home, doorOfOne))
	require.NoError(t, builder.NodeSandStands(home))
	sand, err := builder.TurnSand(home)
	require.NoError(t, err)
	assert.Empty(t, sand)
}

// "i need to be able to tell what version a ritual was given ritual performances"
//
// 「[Opus 5.6] A pbt lands beside others under a name that is not its own. What the sand is built from says」
// 「[Opus 5.6] whose each is, by what its name begins with there (ground tools/stamp.d whose).」
func TestASandSaysWhoseEachPbtIs(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	home := t.TempDir()
	groveCheckout(t, home, map[string]string{"grove.pbt": willow})
	require.NoError(t, builder.BuildAgent(context.Background(), home, doorOfOne))

	origins := func(work string) string {
		said, err := os.ReadFile(filepath.Join(node.builds, work, "ground", "controls", "local", ".origins"))
		require.NoError(t, err)
		return string(said)
	}
	assert.Equal(t, "grove- sbvh-nl/grove\nnode- abcd-nl/q\n", origins("comet-agent-"+filepath.Base(home)))
	assert.Equal(t, "node- abcd-nl/q\n", origins("comet-agents-controls"))
}

// 「[Opus 5.6] A node told of another repository whose controls do not come keeps the ones it has, and they」
// 「[Opus 5.6] are still the first one's: a sand never says a pbt is of a repository it did not come from.」
func TestControlsKeptWhenAnotherRepositoryDoesNotComeAreStillTheFirsts(t *testing.T) {
	node, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	ctx := context.Background()
	home := t.TempDir()
	groveCheckout(t, home, map[string]string{"grove.pbt": willow})
	require.NoError(t, builder.TakeControls(ctx))

	builder.Controls = Source{Owner: "abcd-nl", Repo: "other"}
	node.source, node.gitHub = builder.Controls, errors.New("GitHub answered 503")
	require.Error(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))

	for work, want := range map[string]string{
		"comet-agents-controls":              "node- abcd-nl/q\n",
		"comet-agent-" + filepath.Base(home): "grove- sbvh-nl/grove\nnode- abcd-nl/q\n",
	} {
		said, err := os.ReadFile(filepath.Join(node.builds, work, "ground", "controls", "local", ".origins"))
		require.NoError(t, err)
		assert.Equal(t, want, string(said), work)
	}
}

// 「[Opus 5.6] Whose the controls are is the node's to say. What a repository puts among them says nothing of it,」
// 「[Opus 5.6] and a node that cannot read it still holds its agents to the sand that stands.」
func TestWhoseTheControlsAreIsTheNodesToSay(t *testing.T) {
	_, builder := aNodeWithControls(t, map[string]string{"rules.pbt": rulesPbt})
	ctx := context.Background()
	home := t.TempDir()
	require.NoError(t, builder.TakeControls(ctx))
	require.NoError(t, builder.BuildAgent(ctx, home, doorOfOne))
	dir, err := nodeControlsDir()
	require.NoError(t, err)

	inside, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, inside, 1, "nothing but what the repository holds is among its controls")

	require.NoError(t, os.Remove(takenFrom(dir)))
	_, whose, err := nodeControlsWhose()
	require.NoError(t, err)
	assert.Empty(t, whose, "controls the node kept no repository of are nobody's")

	require.NoError(t, os.Mkdir(takenFrom(dir), 0o755))
	_, _, err = nodeControlsWhose()
	require.Error(t, err)
	require.NoError(t, builder.NodeSandStands(home))
	_, err = builder.TurnSand(home)
	require.NoError(t, err)

	require.NoError(t, builder.TakeControls(ctx))
	_, whose, err = nodeControlsWhose()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{ofNode: "abcd-nl/q"}, whose)
}
