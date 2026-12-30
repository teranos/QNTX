package comet

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
//
// 「[Opus 5.6] The node names one repository (Builder.Controls), and each pbt in its controls/ governs every」
// 「[Opus 5.6] agent the node runs: which agent a scope speaks to is its path, matched on where the agent」
// 「[Opus 5.6] works. It is built into one sand for all of them, which each turn names in GROUND_SAND」
// 「[Opus 5.6] (ground source/sand/load.d): a sand is five minutes of q, and there is an agent an element.」

// 「[Opus 5.6, Fable 5.2] SandVar is the environment variable a turn names its own sand in, as ground reads it (source/comet.d).」
const SandVar = "GROUND_SAND"

// 「[Opus 5.6, Fable 5.2] nodeNamed is the control that names the node to the machine itself. An agent reaches the node at」
// 「[Opus 5.6, Fable 5.2] its own door (AgentDeclaration), so this one is not the agents'.」
const nodeNamed = "qntx.pbt"

// 「[Opus 5.6, Fable 5.2] sandsKept is how many commits of ground keep their sand: an agent stands on an older one until its next turn.」
const sandsKept = 5

// 「[Opus 5.6] takenFrom is the file that says which repository the controls in dir came from. It is the node's」
// 「[Opus 5.6] own, so it is beside dir and not in it: what is in dir is what the repository put there.」
func takenFrom(dir string) string { return dir + ".from" }

// 「[Opus 5.6, Fable 5.2] nodeControlsDir is where the node keeps the pbt it took last.」
func nodeControlsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "the node's home was not found, so the controls of its agents have nowhere to be kept")
	}
	return filepath.Join(home, ".qntx", "agents-controls"), nil
}

// 「[Opus 5.6, Fable 5.2] nodeControls is each pbt the node took last, by the name it lands under in ground's controls/local;」
// 「[Opus 5.6, Fable 5.2] taken is whether it took any repository's yet.」
func nodeControls() (sand map[string]string, taken bool, err error) {
	controlsHeld.RLock()
	defer controlsHeld.RUnlock()
	return nodeControlsNow()
}

// 「[Opus 5.6] nodeControlsNow is nodeControls, for who holds controlsHeld.」
func nodeControlsNow() (sand map[string]string, taken bool, err error) {
	dir, err := nodeControlsDir()
	if err != nil {
		return nil, false, err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return map[string]string{}, false, nil
	}
	sand, err = controlsIn(dir)
	return sand, true, err
}

// 「[Opus 5.6] nodeControlsWhose is nodeControls for a build, and the repository they came from, by what their」
// 「[Opus 5.6] names begin with: not the one the node names now where that one did not come, and none where they」
// 「[Opus 5.6] were taken before a node kept it.」
func nodeControlsWhose() (sand, whose map[string]string, err error) {
	dir, err := nodeControlsDir()
	if err != nil {
		return nil, nil, err
	}
	controlsHeld.RLock()
	defer controlsHeld.RUnlock()
	if sand, _, err = nodeControlsNow(); err != nil {
		return nil, nil, err
	}
	from, err := os.ReadFile(takenFrom(dir))
	if os.IsNotExist(err) {
		return sand, nil, nil
	}
	if err != nil {
		return nil, nil, errors.Wrapf(err, "whose the controls in %s are was not read", dir)
	}
	return sand, map[string]string{ofNode: string(from)}, nil
}

// 「[Opus 5.6, Fable 5.2] controlsIn is each pbt in dir that is the agents', by the name it lands under.」
func controlsIn(dir string) (map[string]string, error) {
	found, err := filepath.Glob(filepath.Join(dir, "*.pbt"))
	if err != nil {
		return nil, errors.Wrapf(err, "the controls in %s were not listed", dir)
	}
	sand := map[string]string{}
	for _, path := range found {
		if filepath.Base(path) == nodeNamed {
			continue
		}
		pbt, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.Wrapf(err, "the control %s was not read", path)
		}
		sand[ofNode+filepath.Base(path)] = string(pbt)
	}
	return sand, nil
}

// 「[Opus 5.6, Fable 5.2] named is whether the node names a repository of controls for its agents.」
func (b Builder) named() bool { return b.Controls.Repo != "" }

// 「[Opus 5.6] controlsRepo is that repository, as owner/repo.」
func (b Builder) controlsRepo() string { return b.Controls.Owner + "/" + b.Controls.Repo }

// 「[Opus 5.6, Fable 5.2] takingControls is held by the one taking of controls that goes, and controlsHeld while the ones kept」
// 「[Opus 5.6, Fable 5.2] are read or swapped.」
var (
	takingControls sync.Mutex
	controlsHeld   sync.RWMutex
)

// 「[Opus 5.6, Fable 5.2] TakeControls takes the controls/ of the repository the node names, at its latest, in place of the」
// 「[Opus 5.6, Fable 5.2] ones taken before. One that does not come leaves those; a node that names none keeps none.」
func (b Builder) TakeControls(ctx context.Context) error {
	takingControls.Lock()
	defer takingControls.Unlock()
	kept, err := nodeControlsDir()
	if err != nil {
		return err
	}
	if !b.named() {
		if err := os.RemoveAll(takenFrom(kept)); err != nil {
			return errors.Wrapf(err, "whose the controls in %s were was not removed, and the node names no repository of controls", kept)
		}
		return errors.Wrapf(os.RemoveAll(kept), "the controls in %s were not removed, and the node names no repository of controls", kept)
	}
	builds, err := b.Node.BuildsDir()
	if err != nil {
		return err
	}
	work := filepath.Join(builds, "agents-controls")
	if err := os.RemoveAll(work); err != nil {
		return errors.Wrapf(err, "the last taking of controls in %s was not cleared", work)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return errors.Wrapf(err, "failed to make %s to take the controls of %s in", work, b.Controls)
	}
	checkout := filepath.Join(work, "node")
	if _, err := b.unpack(ctx, b.Controls, work, checkout); err != nil {
		return errors.Wrapf(err, "the controls of %s were not taken", b.Controls)
	}
	folder := checkout
	if b.Controls.Folder != "" {
		if !filepath.IsLocal(b.Controls.Folder) {
			return errors.Newf("the controls of %s were not taken: %s is not a folder in it", b.Controls, b.Controls.Folder)
		}
		folder = filepath.Join(checkout, b.Controls.Folder)
		if _, err := os.Stat(folder); err != nil {
			return errors.Wrapf(err, "the controls of %s were not taken: it has no folder %s", b.Controls, b.Controls.Folder)
		}
	}
	taken := filepath.Join(folder, "controls")
	if err := os.MkdirAll(taken, 0o755); err != nil {
		return errors.Wrapf(err, "failed to make %s", taken)
	}
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		return errors.Wrapf(err, "failed to make %s", filepath.Dir(kept))
	}
	controlsHeld.Lock()
	defer controlsHeld.Unlock()
	// 「[Opus 5.6] Whose they are goes first and comes last: a taking that ends between leaves controls that are」
	// 「[Opus 5.6] said to be nobody's, and never another's.」
	if err := os.RemoveAll(takenFrom(kept)); err != nil {
		return errors.Wrapf(err, "whose the controls taken before were was not cleared from beside %s", kept)
	}
	if err := os.RemoveAll(kept); err != nil {
		return errors.Wrapf(err, "the controls taken before were not cleared from %s", kept)
	}
	if err := os.Rename(taken, kept); err != nil {
		return errors.Wrapf(err, "the controls of %s were not kept at %s", b.Controls, kept)
	}
	return errors.Wrapf(os.WriteFile(takenFrom(kept), []byte(b.controlsRepo()), 0o644), "that the controls in %s are of %s was not written beside them", kept, b.Controls)
}

// 「[Opus 5.6, Fable 5.2] standsOn is the commit of the ground the agent in home runs; an agent whose ground says none has none built.」
func standsOn(home string) (string, error) {
	commit, err := os.ReadFile(putCommitFile(home))
	return string(commit), errors.Wrapf(err, "the ground of the agent in %s says no commit, so no sand is known for it", home)
}

// 「[Opus 5.6, Fable 5.2] nodeSandAt is where the sand of the node's controls is kept for the ground of one commit: ground」
// 「[Opus 5.6, Fable 5.2] loads a sand of its own ABI alone.」
func (b Builder) nodeSandAt(commit string) (string, error) {
	native, err := Native()
	if err != nil {
		return "", err
	}
	return filepath.Join(b.Sands, short(commit), SandFile(native)), nil
}

// 「[Opus 5.6, Fable 5.2] NodeSandStands is whether the agent in home holds the controls the node took last. Not holding them, it says why.」
func (b Builder) NodeSandStands(home string) error {
	if !b.named() {
		return nil
	}
	commit, err := standsOn(home)
	if err != nil {
		return err
	}
	return b.nodeSandStands(commit)
}

func (b Builder) nodeSandStands(commit string) error {
	sand, taken, err := nodeControls()
	if err != nil {
		return err
	}
	if !taken {
		return errors.Newf("the controls of %s were not taken yet", b.Controls)
	}
	if len(sand) == 0 {
		return nil
	}
	held, err := b.nodeSandAt(commit)
	if err != nil {
		return err
	}
	built, err := os.ReadFile(held + ".controls")
	if err != nil {
		return errors.Wrapf(err, "the controls of %s are in no sand for ground %s", b.Controls, short(commit))
	}
	if string(built) != controlsDigest(sand) {
		return errors.Newf("the controls of %s changed since the sand at %s was built", b.Controls, held)
	}
	_, whose, err := nodeControlsWhose()
	if err != nil {
		return nil // 「[Opus 5.6] Whose they are does not read: what stands is held (keptOf).」
	}
	return keptOf(held, whose)
}

// 「[Opus 5.6] keepOrigins keeps whose each pbt of a sand is beside it, as the sand itself says it.」
func keepOrigins(held string, whose map[string]string) error {
	return errors.Wrapf(os.WriteFile(held+".origins", []byte(origins(whose)), 0o644), "whose the pbt of the sand at %s is was not written beside it", held)
}

// 「[Opus 5.6] keptOf is whether the sand at held names the repositories its pbt is of now. The same pbt taken from」
// 「[Opus 5.6] another is built again, or its agents go on under the name of the one before. One the node does not」
// 「[Opus 5.6] know the repository of is no reason: the sand that stands is held.」
func keptOf(held string, whose map[string]string) error {
	if len(whose) == 0 {
		return nil
	}
	kept, err := os.ReadFile(held + ".origins")
	if err != nil {
		return errors.Wrapf(err, "whose the pbt of the sand at %s is was not kept beside it", held)
	}
	named := strings.Split(string(kept), "\n")
	for _, now := range strings.Split(strings.TrimSpace(origins(whose)), "\n") {
		if !slices.Contains(named, now) {
			return errors.Newf("the sand at %s names %q, and its pbt is of %q now", held, strings.TrimSpace(string(kept)), now)
		}
	}
	return nil
}

// 「[Opus 5.6, Fable 5.2] nodeSandFailed is what the last build of one set of controls came to, and how often it was tried:」
// 「[Opus 5.6, Fable 5.2] pbt that does not build is not compiled again for each agent.」
var nodeSandFailed struct {
	of    string
	tries int
	err   error
}

// 「[Opus 5.6, Fable 5.2] nodeSand builds the sand of the node's controls for the ground of commit, from ground, where none」
// 「[Opus 5.6, Fable 5.2] stands. Its caller holds building.」
func (b Builder) nodeSand(ctx context.Context, builds, commit string, ground Source) error {
	if !b.named() {
		return nil
	}
	if _, taken, err := nodeControls(); err != nil {
		return err
	} else if !taken {
		if err := b.TakeControls(ctx); err != nil {
			return err
		}
	}
	if b.nodeSandStands(commit) == nil {
		return nil
	}
	sand, whose, err := nodeControlsWhose()
	if err != nil {
		return err
	}
	digest := controlsDigest(sand)
	of := commit + " " + digest + " " + origins(whose)
	if nodeSandFailed.of == of && nodeSandFailed.tries >= agentBuildTries {
		return nodeSandFailed.err
	}
	if err := b.buildNodeSand(ctx, builds, commit, ground, digest, sand, whose); err != nil {
		if nodeSandFailed.of != of {
			nodeSandFailed.of, nodeSandFailed.tries = of, 0
		}
		nodeSandFailed.tries++
		nodeSandFailed.err = errors.Wrapf(err, "the controls of %s did not build, so the agents hold the ones built before", b.Controls)
		return nodeSandFailed.err
	}
	return nil
}

// 「[Opus 5.6, Fable 5.2] BuildNodeSand builds the sand of the node's controls as they are now, where none stands: when they」
// 「[Opus 5.6, Fable 5.2] are taken, so pbt that does not build is said then, and not when an agent is next spoken to.」
func (b Builder) BuildNodeSand(ctx context.Context) error {
	if !b.named() {
		return nil
	}
	building.Lock()
	defer building.Unlock()
	builds, err := b.Node.BuildsDir()
	if err != nil {
		return err
	}
	_, on, ground, err := b.engineNow(ctx, builds)
	if err != nil {
		return err
	}
	return b.nodeSand(ctx, builds, on, ground)
}

func (b Builder) buildNodeSand(ctx context.Context, builds, commit string, ground Source, digest string, sand, whose map[string]string) error {
	native, err := Native()
	if err != nil {
		return err
	}
	held, err := b.nodeSandAt(commit)
	if err != nil {
		return err
	}
	work := filepath.Join(builds, "comet-agents-controls")
	if err := os.RemoveAll(work); err != nil {
		return errors.Wrapf(err, "the last build of the agents' controls in %s was not cleared", work)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return errors.Wrapf(err, "failed to make %s to build the agents' controls in", work)
	}
	src, env, err := b.prepareFrom(ctx, ground, work, sand, whose, "agents:"+b.controlsRepo())
	if err != nil {
		return err
	}
	if _, err := b.sandIn(ctx, src, env, native); err != nil {
		return err
	}
	if err := keepBuilt(src, filepath.Join("build", SandFile(native)), held); err != nil {
		return err
	}
	if err := keepPbt(held, sand); err != nil {
		return err
	}
	if err := keepOrigins(held, whose); err != nil {
		return err
	}
	if err := os.WriteFile(held+".controls", []byte(digest), 0o644); err != nil {
		return errors.Wrapf(err, "what the sand at %s was built from was not written beside it", held)
	}
	return b.dropOldSands()
}

// "governance needs to be observable"

// 「[Opus 5.6, Fable 5.2] keepPbt keeps the pbt a sand was built from beside it, whole: a sand is a library, and says none of it.」
func keepPbt(held string, sand map[string]string) error {
	pbt, err := json.Marshal(sand)
	if err != nil {
		return errors.Wrapf(err, "the pbt of the sand at %s did not marshal", held)
	}
	return errors.Wrapf(os.WriteFile(held+".pbt", pbt, 0o644), "the pbt of the sand at %s was not written beside it", held)
}

// 「[Opus 5.6, Fable 5.2] Pbt is the pbt the agent in home is governed by, by file, on a turn that names sand: the one its sand」
// 「[Opus 5.6, Fable 5.2] was built from, which is not the newest where the newest did not build.」
func (b Builder) Pbt(home, sand string) (map[string]string, error) {
	if sand == "" {
		native, err := Native()
		if err != nil {
			return nil, err
		}
		if sand, err = AgentLocalSand(native); err != nil {
			return nil, err
		}
		if keptBy(sand) != home {
			return map[string]string{}, nil
		}
	}
	kept, err := os.ReadFile(sand + ".pbt")
	if err != nil {
		return nil, errors.Wrapf(err, "the pbt of the sand at %s was not read", sand)
	}
	pbt := map[string]string{}
	return pbt, errors.Wrapf(json.Unmarshal(kept, &pbt), "the pbt of the sand at %s did not read", sand)
}

// 「[Opus 5.6, Fable 5.2] dropOldSands leaves the sands of the last sandsKept commits.」
func (b Builder) dropOldSands() error {
	entries, err := os.ReadDir(b.Sands)
	if err != nil {
		return errors.Wrapf(err, "the sands kept in %s were not listed", b.Sands)
	}
	if len(entries) <= sandsKept {
		return nil
	}
	at := map[string]time.Time{}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return errors.Wrapf(err, "when the sand %s was kept was not read", entry.Name())
		}
		at[entry.Name()] = info.ModTime()
	}
	sort.Slice(entries, func(i, j int) bool { return at[entries[i].Name()].After(at[entries[j].Name()]) })
	for _, old := range entries[sandsKept:] {
		if err := os.RemoveAll(filepath.Join(b.Sands, old.Name())); err != nil {
			return errors.Wrapf(err, "the old sand %s was not removed", old.Name())
		}
	}
	return nil
}

// 「[Opus 5.6, Fable 5.2] TurnSand is the sand a turn of the agent in home names in GROUND_SAND: its own where its rituals」
// 「[Opus 5.6, Fable 5.2] have one, which carries the node's controls too, else the one of the node's controls. Empty where the」
// 「[Opus 5.6, Fable 5.2] node's controls are none, and the turn names none. Controls that are in no sand yet are an error: the agent is」
// 「[Opus 5.6, Fable 5.2] said nothing without them.」
func (b Builder) TurnSand(home string) (string, error) {
	if !b.named() {
		return "", nil
	}
	native, err := Native()
	if err != nil {
		return "", err
	}
	own, err := AgentLocalSand(native)
	if err != nil {
		return "", err
	}
	if keptBy(own) == home {
		return own, nil
	}
	sand, taken, err := nodeControls()
	if err != nil {
		return "", err
	}
	if taken && len(sand) == 0 {
		return "", nil
	}
	commit, err := standsOn(home)
	if err != nil {
		return "", errors.Wrapf(err, "the controls of %s are in no sand the agent can hold yet", b.Controls)
	}
	held, err := b.nodeSandAt(commit)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(held); err != nil {
		return "", errors.Wrapf(err, "the controls of %s are in no sand the agent can hold yet", b.Controls)
	}
	return held, nil
}
