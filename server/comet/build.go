package comet

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"
)

// Source is a repository a comet is built from, at its branch's latest; an empty branch is its default.
// 「[Opus 5.6] Folder is where in it, and empty for all of it.」
type Source struct{ Owner, Repo, Branch, Folder string }

func (s Source) String() string {
	if s.Folder != "" {
		return s.Owner + "/" + s.Repo + "/" + s.Folder + "@" + s.Branch
	}
	return s.Owner + "/" + s.Repo + "@" + s.Branch
}

// Ground is where ground's own sources and global controls come from: ground's main, which holds
// `make sand` since libacp was merged into it and left GitHub.
// "12 for now yes"
//
// 「[Fable 5.2, Opus 5.5] The owner, on the agent's ground left at 14 November since ground moved:」
// "Was it pinned? Can you just make it follow main, like other software?"
// 「[Fable 5.2, Opus 5.5] ground is Ground-Institute's now; the App reaches no teranos/ground, so its main was never fetched.」
var Ground = Source{Owner: "Ground-Institute", Repo: "Ground-Code", Branch: "main"}

// Node is what a build asks of the node it runs on: where a source is now, its tarball,
// a directory to build in, and a step run.
type Node interface {
	Latest(ctx context.Context, source Source) (string, error)
	Fetch(ctx context.Context, source Source, rev, tarball string) error
	BuildsDir() (string, error)
	Run(ctx context.Context, dir string, env []string, name string, args ...string) error
}

// Builder builds comets on a node, with the nix at NixBin, every step at the lowest CPU priority.
type Builder struct {
	Node   Node
	NixBin string
	// 「[Fable 5.2] Put is where mycelia puts ground on this machine; empty, and the node builds it (put.go).」
	Put string
	// 「[Opus 5.6] Controls is the repository whose controls/ govern every agent of the node, and Sands where」
	// 「[Opus 5.6] they are kept built: agents read there and write nothing (node_controls.go).」
	Controls Source
	Sands    string
}

// "one build at a time"

// building holds a comet's build while it runs (ADR-050, The builder).
var building sync.Mutex

// Build builds ground with its own controls and the project's, at both repositories' latest, and keeps it.
// Each comet builds in a directory of its own, emptied when its next build begins: a failed build stays to be read until then.
// It answers the engine ABI the comet is kept under.
func (b Builder) Build(ctx context.Context, n Name) (string, error) {
	building.Lock()
	defer building.Unlock()
	builds, err := b.Node.BuildsDir()
	if err != nil {
		return "", err
	}
	work := filepath.Join(builds, "comet-"+n.Owner+"-"+n.Repo)
	if err := os.RemoveAll(work); err != nil {
		return "", errors.Wrapf(err, "the last build of the comet of %s in %s was not cleared", n.Key(), work)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return "", errors.Wrapf(err, "failed to make %s to build the comet of %s in", work, n.Key())
	}
	return b.buildIn(ctx, n, work)
}

// buildIn builds the comet in work and keeps it, under the engine ABI the sand was built for, and answers that ABI.
// Its ground is the one n names, else ground's branch.
func (b Builder) buildIn(ctx context.Context, n Name, work string) (string, error) {
	checkout := filepath.Join(work, "project")
	rev, err := b.unpack(ctx, Source{Owner: n.Owner, Repo: n.Repo}, work, checkout)
	if err != nil {
		return "", err
	}
	// "we can maintain the pbt for the ground comets that impact this laptop on l"
	machineOwner, machineRepo, named := strings.Cut(n.Machine, "/")
	if !named {
		return "", errors.Newf("the comet of %s names no machine as owner/repo: %q", n.Key(), n.Machine)
	}
	machine := filepath.Join(work, "machine")
	machineRev, err := b.unpack(ctx, Source{Owner: machineOwner, Repo: machineRepo}, work, machine)
	if err != nil {
		return "", err
	}
	sand, err := machineSand(machine, n.Machine)
	if err != nil {
		return "", err
	}
	sand["comet.pbt"] = Declaration(checkout, n.Owner, n.Repo)
	of := n.Owner + "/" + n.Repo + "@" + short(rev) + " " + n.Machine + "@" + short(machineRev)
	// "only the compiled controls being their own thing shipped to the user"
	// A comet is the sand alone, loaded by the ground that lands it (ground source/sandload.d).
	ground := Ground
	if n.GroundRev != "" {
		ground.Branch = n.GroundRev
	}
	src, env, err := b.prepareFrom(ctx, ground, work, sand, map[string]string{ofMachine: n.Machine}, of)
	if err != nil {
		return "", errors.Wrapf(err, "the comet of %s did not build", n.Base())
	}
	abi, err := b.sandIn(ctx, src, env, n.Platform)
	if err != nil {
		return "", errors.Wrapf(err, "the comet of %s did not build", n.Base())
	}
	// A ground an engine named that builds another ABI keeps nothing: the comet kept for that ABI
	// was built for it. The caller says which ABI it built.
	if n.GroundRev != "" && abi != n.ABI {
		return abi, nil
	}
	n.ABI = abi
	kept, err := Path(n)
	if err != nil {
		return "", err
	}
	if err := keepBuilt(src, filepath.Join("build", SandFile(n.Platform)), kept); err != nil {
		return "", err
	}
	return abi, errors.Wrapf(os.WriteFile(kept+".machine", []byte(n.Machine), 0o644), "the comet of %s was kept, and the machine it carries was not written beside it", n.Key())
}

// "so a separate file would have to be built into the sand"
//
// 「[Opus 5.6] controlsOf is each pbt in dir but the one named except, and each .py next to them, by the name it」
// 「[Opus 5.6] lands under: an eval names the .py it runs (ground tools/evalfile.d). Python with no pbt is no control.」
func controlsOf(dir, begins, except string) (map[string]string, error) {
	sand := map[string]string{}
	for _, kind := range []string{"*.pbt", "*.py"} {
		found, err := filepath.Glob(filepath.Join(dir, kind))
		if err != nil {
			return nil, errors.Wrapf(err, "the controls in %s were not listed", dir)
		}
		for _, path := range found {
			if filepath.Base(path) == except {
				continue
			}
			text, err := os.ReadFile(path)
			if err != nil {
				return nil, errors.Wrapf(err, "the control %s was not read", path)
			}
			sand[begins+filepath.Base(path)] = string(text)
		}
		if len(sand) == 0 {
			break
		}
	}
	return sand, nil
}

// 「[Opus 5.6] machineSand is the controls in the machine repository's controls/, by the name each lands under in」
// ground's controls/local: a machine's controls are the ones that stay on it. Its qntx.pbt names
// the node the comet reports to and lands from, so a machine without one is no machine.
func machineSand(machine, named string) (map[string]string, error) {
	node := filepath.Join(machine, "controls", "qntx.pbt")
	info, err := os.Stat(node)
	if err != nil {
		return nil, errors.Wrapf(err, "%s holds no controls/qntx.pbt, so it names no node for its comet", named)
	}
	if info.IsDir() {
		return nil, errors.Newf("%s's controls/qntx.pbt is a directory, where the node is named in a file", named)
	}
	sand, err := controlsOf(filepath.Join(machine, "controls"), ofMachine, "")
	return sand, errors.Wrapf(err, "the controls of %s were not gathered", named)
}

// short is a rev as git describe names one.
func short(rev string) string { return rev[:min(len(rev), 7)] }

// Version is what a comet's rows carry after ground in their source column: which ground's branch
// and which project rev it was built from, so the node knows which comet landed (ADR-050, Landing).
func Version(groundRev, of string) string { return "comet " + short(groundRev) + " " + of + "\n" }

// unpack is source at its latest, unpacked into dir, and that rev.
func (b Builder) unpack(ctx context.Context, source Source, work, dir string) (string, error) {
	rev, err := b.Node.Latest(ctx, source)
	if err != nil {
		return "", errors.Wrapf(err, "the latest of %s was not read", source.String())
	}
	tarball := dir + ".tar.gz"
	if err := b.Node.Fetch(ctx, source, rev, tarball); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return "", errors.Wrapf(err, "failed to make %s", dir)
	}
	return rev, errors.Wrapf(b.Node.Run(ctx, work, nil, "tar", "-xzf", tarball, "--strip-components=1", "-C", dir),
		"failed to unpack %s at %s", source.String(), rev)
}

// prepare unpacks ground's branch in work with sand beside its own controls, and answers where, and
// the environment its steps run in. of names what the sand was built from, for its version.
func (b Builder) prepare(ctx context.Context, work string, sand map[string]string, of string) (string, []string, error) {
	return b.prepareFrom(ctx, Ground, work, sand, nil, of)
}

// 「[Opus 5.6] What the name of each pbt begins with in ground's controls/local, by whose it is: one of the」
// 「[Opus 5.6] machine a comet is for, of the agent's grove checkout, of the repository of the node's controls.」
const (
	ofMachine = "machine-"
	ofGrove   = "grove-"
	ofNode    = "node-"
)

// "i need to be able to tell what version a ritual was given ritual performances"
//
// 「[Opus 5.6] origins is whose, as ground reads it beside the pbt (ground tools/stamp.d whose): a line is what」
// 「[Opus 5.6] the names begin with, a space, and owner/repo.」
//
// 「[Opus 5.6] ground looks for the .py an eval names under what the name of its pbt begins with, so a beginning」
// 「[Opus 5.6] in sand that whose says nothing of is said too, with a dash: nobody's, as ground stamps it.」
func origins(sand, whose map[string]string) string {
	said := map[string]string{}
	for name := range sand {
		for _, begins := range []string{ofMachine, ofGrove, ofNode} {
			if strings.HasPrefix(name, begins) {
				said[begins] = "-"
			}
		}
	}
	for begins, repo := range whose {
		said[begins] = repo
	}
	lines := make([]string, 0, len(said))
	for begins, repo := range said {
		lines = append(lines, begins+" "+repo+"\n")
	}
	sort.Strings(lines)
	return strings.Join(lines, "")
}

// prepareFrom is prepare with ground's sources from ground, a branch or a revision.
// 「[Opus 5.6] whose is the repository the pbt of sand are of, by what their names begin with.」
func (b Builder) prepareFrom(ctx context.Context, ground Source, work string, sand, whose map[string]string, of string) (string, []string, error) {
	src := filepath.Join(work, "ground")
	groundRev, err := b.unpack(ctx, ground, work, src)
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(src, ".version"), []byte(Version(groundRev, of)), 0o644); err != nil {
		return "", nil, errors.Wrapf(err, "failed to write the comet's version in %s", src)
	}
	local := filepath.Join(src, "controls", "local")
	if err := os.MkdirAll(local, 0o755); err != nil {
		return "", nil, errors.Wrapf(err, "failed to make %s", local)
	}
	for name, pbt := range sand {
		if err := os.WriteFile(filepath.Join(local, name), []byte(pbt), 0o644); err != nil {
			return "", nil, errors.Wrapf(err, "failed to write the comet's %s in %s", name, local)
		}
	}
	if said := origins(sand, whose); said != "" {
		if err := os.WriteFile(filepath.Join(local, ".origins"), []byte(said), 0o644); err != nil {
			return "", nil, errors.Wrapf(err, "failed to write whose each pbt of the comet is in %s", local)
		}
	}
	if err := os.Mkdir(filepath.Join(work, "tmp"), 0o755); err != nil {
		return "", nil, errors.Wrapf(err, "failed to make the comet's temp directory in %s", work)
	}
	return src, b.envIn(work), nil
}

// envIn is the environment a build's steps in work run in.
func (b Builder) envIn(work string) []string {
	return []string{"PATH=" + b.NixBin + ":" + os.Getenv("PATH"), "TMPDIR=" + filepath.Join(work, "tmp")}
}

// 「[Opus 5.5] engineBinaries are the binaries of ground's engine an agent runs under.」
var engineBinaries = []string{"ground", "ground_hook", "ground_sky", "ground_drive"}

// 「[Opus 5.5] The owner, on each agent compiling its own ground for half an hour on q:」
//
// "Why isn't it the dynamically linked sand that the Node builds? I can hardly believe we need to pay the CTFE tax every single time"
//
// 「[Opus 5.5] agentsEngine is ground's engine at its latest, built once for every agent and kept in」
// 「[Opus 5.5] builds/comet-agents/<rev>. An engine is built from ground's tracked controls alone」
// 「[Opus 5.5] (-d-version=Floor, ground source/sand/text.d): an agent's own reaches it as its sand,」
// 「[Opus 5.5] so no agent's engine differs from another's. Each binary is kept as it is built: a」
// 「[Opus 5.5] build the node's restart ended goes on from the binaries it left.」
func (b Builder) agentsEngine(ctx context.Context, builds string) (string, error) {
	rev, err := b.Node.Latest(ctx, Ground)
	if err != nil {
		return "", errors.Wrapf(err, "the latest of %s was not read", Ground.String())
	}
	engine := filepath.Join(builds, "comet-agents", short(rev))
	missing := []string{}
	for _, name := range engineBinaries {
		if _, err := os.Stat(filepath.Join(engine, name)); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return engine, nil
	}
	work := filepath.Join(builds, "comet-agents-work")
	src := filepath.Join(work, "ground")
	// 「[Opus 5.5] A compile a node's restart left running goes on in its own unit: it is waited for,」
	// 「[Opus 5.5] and the ground it compiled in is built on from what it finished.」
	if err := engineUnitEnded(ctx); err != nil {
		return "", err
	}
	env := b.envIn(work)
	if built, err := builtRev(src); err != nil || built != short(rev) {
		if err := os.RemoveAll(work); err != nil {
			return "", errors.Wrapf(err, "the last build of the agents' engine in %s was not cleared", work)
		}
		if err := os.MkdirAll(work, 0o755); err != nil {
			return "", errors.Wrapf(err, "failed to make %s to build the agents' engine in", work)
		}
		if src, env, err = b.prepare(ctx, work, nil, "agent"); err != nil {
			return "", err
		}
		// Ground may have moved since its latest was read: the engine is kept under the rev it was built from.
		if built, err = builtRev(src); err != nil {
			return "", err
		}
		engine = filepath.Join(builds, "comet-agents", built)
	}
	for _, name := range engineBinaries {
		if _, err := os.Stat(filepath.Join(engine, name)); err == nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(src, name+".done")); err != nil {
			if err := b.stepApart(ctx, src, env, name); err != nil {
				return "", err
			}
		}
		if err := keepBuilt(src, name, filepath.Join(engine, name)); err != nil {
			return "", err
		}
	}
	return engine, nil
}

// engineUnit is the systemd unit the agents' engine compiles in, and engineUnitLoaded where systemd
// keeps it while it is loaded.
var (
	engineUnit       = "qntx-agents-engine"
	engineUnitLoaded = "/run/systemd/transient/qntx-agents-engine.service"
	engineUnitPoll   = 5 * time.Second
)

// 「[Opus 5.5] stepApart compiles the engine's binary name in src in a unit of its own, so a node that」
// 「[Opus 5.5] stops does not take it along (q restarted four times between 16:08 and 16:27 UTC on」
// 「[Opus 5.5] 2026-12-12, each in the middle of ground_drive). name.done beside it says it finished.」
func (b Builder) stepApart(ctx context.Context, src string, env []string, name string) error {
	done := filepath.Join(src, name+".done")
	args := []string{"--unit=" + engineUnit, "--collect", "--wait", "--quiet", "--working-directory=" + src,
		"--setenv=HOME=" + os.Getenv("HOME")}
	for _, each := range env {
		args = append(args, "--setenv="+each)
	}
	entered, err := b.inGround(src, "make", goalOf(name))
	if err != nil {
		return err
	}
	command := append([]string{"nice", "-n", "19", filepath.Join(b.NixBin, "nix")}, entered...)
	quoted := make([]string, len(command))
	for i, word := range command {
		quoted[i] = shellQuoted(word)
	}
	args = append(args, "/bin/sh", "-c", strings.Join(quoted, " ")+" && touch "+shellQuoted(done))
	if err := b.Node.Run(ctx, src, nil, "systemd-run", args...); err != nil {
		return errors.Wrapf(err, "the engine's %s did not build: what it said is in journalctl -u %s", name, engineUnit)
	}
	if _, err := os.Stat(done); err != nil {
		return errors.Wrapf(err, "the engine's %s did not say it was built", name)
	}
	return nil
}

// engineUnitEnded waits for an engine compile still going in its unit to end.
func engineUnitEnded(ctx context.Context) error {
	for {
		if _, err := os.Stat(engineUnitLoaded); err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Wrap(ctx.Err(), "the node stopped while the agents' engine was compiling")
		case <-time.After(engineUnitPoll):
		}
	}
}

// shellQuoted is word as sh reads it back whole.
func shellQuoted(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// 「[Opus 5.5] builtRev is the short rev of ground prepare unpacked in src, as its version names it.」
func builtRev(src string) (string, error) {
	version, err := os.ReadFile(filepath.Join(src, ".version"))
	if err != nil {
		return "", errors.Wrapf(err, "the version of the ground in %s was not read", src)
	}
	fields := strings.Fields(string(version))
	if len(fields) < 2 {
		return "", errors.Newf("the version of the ground in %s names no rev: %q", src, version)
	}
	return fields[1], nil
}

// sandIn builds the sand in src for platform at build/<SandFile>, and answers the engine ABI it is for.
// make sand builds it natively and says its ABI; the ABI is one layout hash whichever 64-bit platform
// 「[Fable 5.2] ground's flake names, so a sand for another is the same ABI.」
// "isnt hardcoded stuff just like the bane of the existence of the whole comet infrastructure"
// 「[Fable 5.2] The sand for another platform is ground's own goal, make sand-for: how it is compiled」
// 「[Fable 5.2] and linked is said in ground's Makefile alone. The copy of it kept here compiled no」
// 「[Fable 5.2] sand from ground 90b98fb until 2026-12-23. A ground that has no such goal builds no」
// 「[Fable 5.2] comet for another platform, and what make said of it is the build's failure.」
func (b Builder) sandIn(ctx context.Context, src string, env []string, platform string) (string, error) {
	native, err := Native()
	if err != nil {
		return "", err
	}
	if err := b.stepInGround(ctx, src, env, "make", "sand"); err != nil {
		return "", err
	}
	abi, err := BuiltABI(src)
	if err != nil {
		return "", err
	}
	if platform != native {
		if err := b.stepInGround(ctx, src, env, "make", "sand-for", "SAND_FOR="+platform); err != nil {
			return "", err
		}
	}
	return abi, b.dropOldToolchains(ctx, src, env)
}

// keepBuilt puts the binary built in src as name at kept, with its digest beside it.
func keepBuilt(src, name, kept string) error {
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		return errors.Wrapf(err, "failed to make %s", filepath.Dir(kept))
	}
	binary, err := os.ReadFile(filepath.Join(src, name))
	if err != nil {
		return errors.Wrapf(err, "the built %s was not found in %s", name, src)
	}
	// Renamed into place, never written over: a GET reading the old one reads it whole.
	staged := kept + ".new"
	if err := os.WriteFile(staged, binary, 0o755); err != nil {
		return errors.Wrapf(err, "failed to write %s", staged)
	}
	if err := os.Rename(staged, kept); err != nil {
		return errors.Wrapf(err, "failed to put the built %s in place at %s", name, kept)
	}
	return KeepDigest(kept)
}

// goalOf is the make goal that builds a binary of ground's natively.
func goalOf(name string) string {
	if name == "ground" {
		return "build"
	}
	return name
}

// 「[Opus 5.6] inGround is args run in ground's own dev shell, the toolchain its flake.lock pins, kept at toolchain.」
func (b Builder) inGround(src string, args ...string) ([]string, error) {
	kept, err := b.toolchain()
	if err != nil {
		return nil, err
	}
	nix := filepath.Join(b.NixBin, "nix")
	return append([]string{"shell", "--inputs-from", src, "nixpkgs#gnumake", "-c", nix,
		"develop", ".#default", "--profile", kept, "--command"}, args...), nil
}

// "I do like things that last"
//
// 「[Opus 5.6] toolchain is the nix profile ground's dev shell is entered through. A profile is a GC root, so」
// 「[Opus 5.6] no collect takes the toolchain however full the disk is. On q a collect every half hour threw」
// 「[Opus 5.6] out 2.7 GB until 2026-12-24, and the next build fetched them again.」
func (b Builder) toolchain() (string, error) {
	builds, err := b.Node.BuildsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(builds, "ground-toolchain"), nil
}

// 「[Opus 5.6] dropOldToolchains lets go of every toolchain but the one just built with: each that ground's」
// 「[Opus 5.6] flake.lock ever pinned is a root of its own, and together they would fill the disk.」
func (b Builder) dropOldToolchains(ctx context.Context, src string, env []string) error {
	kept, err := b.toolchain()
	if err != nil {
		return err
	}
	return errors.Wrapf(b.step(ctx, src, env, []string{"profile", "wipe-history", "--profile", kept}),
		"the toolchains ground was built with before were not let go of at %s", kept)
}

// 「[Opus 5.6] stepInGround is step in ground's own dev shell.」
func (b Builder) stepInGround(ctx context.Context, src string, env []string, args ...string) error {
	entered, err := b.inGround(src, args...)
	if err != nil {
		return err
	}
	return b.step(ctx, src, env, entered)
}

// step runs one nix invocation in src at nice 19, so the node it builds on keeps answering.
func (b Builder) step(ctx context.Context, src string, env []string, args []string) error {
	return b.Node.Run(ctx, src, env, "nice", append([]string{"-n", "19", filepath.Join(b.NixBin, "nix")}, args...)...)
}
