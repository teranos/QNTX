package comet

// "to get ground setup for the ROOT agent"

// "AS AN A2A AGENT, IT ALSO NEEDS TO SHACKLE ITSELF UNDER GROUND"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
)

// AgentDeclaration is the agent's sand besides ground's own controls: its work directory as its
// one project, and the node it reports to, at the door the node opened for that agent.
func AgentDeclaration(work, url string) string {
	return "project {\n  path: \"" + work + "\"\n}\n\nqntx {\n  url: \"" + url + "\"\n}\n"
}

// AgentGrove is the agent's checkout of sbvh-nl/grove, where its work keeps each repository as
// work/<owner>/<repo> (AgentTrust): what a grove ritual needs stands there (ADR-050, Not done).
func AgentGrove(home string) string { return filepath.Join(home, "work", "sbvh-nl", "grove") }

// AgentSand is the agent's sand besides ground's own controls: its declaration, and each pbt of its
// grove checkout's controls/, which declare grove's rituals. An agent with no grove checkout has none.
func AgentSand(home, url string) (map[string]string, error) {
	sand, _, err := agentSand(home, url, func() (map[string]string, map[string]string, error) {
		node, _, err := nodeControls()
		return node, nil, err
	})
	return sand, err
}

// 「[Opus 5.6] agentSand is AgentSand with the node's controls from node, and the repository each pbt is of, by」
// 「[Opus 5.6] what their names begin with.」
func agentSand(home, url string, node func() (sand, whose map[string]string, err error)) (sand, whose map[string]string, err error) {
	sand = map[string]string{"comet.pbt": AgentDeclaration(filepath.Join(home, "work"), url)}
	controls := filepath.Join(AgentGrove(home), "controls")
	found, err := filepath.Glob(filepath.Join(controls, "*.pbt"))
	if err != nil {
		return nil, nil, errors.Wrapf(err, "the controls of the agent's grove checkout in %s were not listed", controls)
	}
	for _, path := range found {
		pbt, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "the control %s of the agent's grove checkout was not read", path)
		}
		sand[ofGrove+filepath.Base(path)] = string(pbt)
	}
	whose = map[string]string{ofGrove: "sbvh-nl/grove"}
	// 「[Opus 5.6] A turn holds one sand of its own, so one with rituals carries the node's controls too.」
	if len(sand) > 1 {
		nodes, from, err := node()
		if err != nil {
			return nil, nil, err
		}
		for name, pbt := range nodes {
			sand[name] = pbt
		}
		for begins, repo := range from {
			whose[begins] = repo
		}
	}
	return sand, whose, nil
}

// AgentLocalSand is where the agent's ground holds a local sand: under the HOME its turn carries,
// which is the node's (internal/claudecode run.go, agentenv), as ground's localSandPathInto names it.
func AgentLocalSand(platform string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "the HOME the agent's turn carries was not found, so its sand has nowhere to be held from")
	}
	return filepath.Join(home, ".local", "share", "ground", "sand", SandFile(platform)), nil
}

// AgentGround is where an agent's ground is kept: in its home, beside its Claude Code configuration.
func AgentGround(home string) string { return filepath.Join(home, "bin", "ground") }

// AgentHook is where the binary that answers the agent's hooks is kept, beside its ground.
func AgentHook(home string) string { return filepath.Join(home, "bin", "ground_hook") }

// AgentSky is where the agent's courier is kept, beside its ground.
func AgentSky(home string) string { return filepath.Join(home, "bin", "ground_sky") }

// AgentDrive is where the driver of a ritual the agent performs is kept: beside the ground that started it.
func AgentDrive(home string) string { return filepath.Join(home, "bin", "ground_drive") }

// 「[Opus 5.6] engineNow is the engine an agent is given now: where its binaries are, the commit it is of, and」
// 「[Opus 5.6] the source a sand for it is built from.」
func (b Builder) engineNow(ctx context.Context, builds string) (engine, on string, ground Source, err error) {
	ground = Ground
	if b.Put == "" {
		engine, err = b.agentsEngine(ctx, builds)
		return engine, filepath.Base(engine), ground, err
	}
	on, engine, err = b.groundPut()
	// 「[Fable 5.2] The sand is of the commit its ground is: ground loads the sand of its own ABI alone.」
	ground.Branch = on
	return engine, on, ground, err
}

// 「[Opus 5.5] BuildAgent keeps the ground an agent runs under in its home, for the node's own platform: the」
// 「[Opus 5.5] agents' one engine (agentsEngine), and the sand of its rituals when it has any. The agent's」
// 「[Opus 5.5] comet is the box's own (ADR-050, The ROOT agent).」
func (b Builder) BuildAgent(ctx context.Context, home, url string) error {
	building.Lock()
	defer building.Unlock()
	// An agent's ground runs on the node that builds it: natively.
	native, err := Native()
	if err != nil {
		return err
	}
	builds, err := b.Node.BuildsDir()
	if err != nil {
		return err
	}
	engine, on, ground, err := b.engineNow(ctx, builds)
	if err != nil {
		return err
	}
	// 「[Opus 5.6] Before the agent is given this ground: it holds the node's controls for the one it has.」
	if err := b.nodeSand(ctx, builds, on, ground); err != nil {
		return err
	}
	sand, whose, err := agentSand(home, url, nodeControlsWhose)
	if err != nil {
		return err
	}
	for _, name := range engineBinaries {
		if err := keepBuilt(engine, name, filepath.Join(home, "bin", name)); err != nil {
			return err
		}
	}
	held, err := AgentLocalSand(native)
	if err != nil {
		return err
	}
	// No rituals left: the sand this agent's build kept goes, and one another agent kept stays.
	if len(sand) == 1 {
		if keptBy(held) != home {
			return b.keepPut(home, on)
		}
		for _, path := range []string{held, held + ".digest", held + ".controls", held + ".origins", held + ".pbt", held + ".agent"} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return errors.Wrapf(err, "the sand kept for the agent's rituals at %s was not removed when none were left", path)
			}
		}
		return b.keepPut(home, on)
	}
	// The engine is built from ground's floor alone (ground dub.json -d-version=Floor): the rituals
	// reach it as the sand it holds beside it (ground source/sand/load.d holdLanded).
	work := filepath.Join(builds, "comet-agent-"+filepath.Base(home))
	if err := os.RemoveAll(work); err != nil {
		return errors.Wrapf(err, "the last build of the sand of the agent in %s was not cleared", home)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return errors.Wrapf(err, "failed to make %s to build the agent's sand in", work)
	}
	src, env, err := b.prepareFrom(ctx, ground, work, sand, whose, "agent:"+filepath.Base(home))
	if err != nil {
		return err
	}
	if _, err := b.sandIn(ctx, src, env, native); err != nil {
		return errors.Wrap(err, "the sand that declares the agent's rituals did not build")
	}
	if err := keepBuilt(src, filepath.Join("build", SandFile(native)), held); err != nil {
		return err
	}
	if err := os.WriteFile(held+".controls", []byte(controlsDigest(sand)), 0o644); err != nil {
		return errors.Wrapf(err, "what the sand at %s was built from was not written beside it", held)
	}
	if err := keepOrigins(held, whose); err != nil {
		return err
	}
	if err := keepPbt(held, sand); err != nil {
		return err
	}
	if err := os.WriteFile(held+".agent", []byte(home), 0o644); err != nil {
		return errors.Wrapf(err, "whose the sand at %s is was not written beside it", held)
	}
	return b.keepPut(home, on)
}

// keptBy is the home of the agent whose build kept the sand at held, or empty.
func keptBy(held string) string {
	said, err := os.ReadFile(held + ".agent")
	if err != nil {
		return ""
	}
	return string(said)
}

// controlsDigest is the sha256 of an agent's sand as it is written, file by file in name order.
func controlsDigest(sand map[string]string) string {
	names := make([]string, 0, len(sand))
	for name := range sand {
		names = append(names, name)
	}
	sort.Strings(names)
	sum := sha256.New()
	for _, name := range names {
		sum.Write([]byte(name + "\x00" + sand[name] + "\x00"))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// SandStands is whether the sand the agent in home holds is the one its grove checkout's controls
// make now: none where it has no rituals, and built from these controls where it has. Not standing,
// it says why, and the agent's ground is built again.
func SandStands(home, url string) error {
	sand, err := AgentSand(home, url)
	if err != nil {
		return err
	}
	native, err := Native()
	if err != nil {
		return err
	}
	held, err := AgentLocalSand(native)
	if err != nil {
		return err
	}
	if len(sand) == 1 {
		if keptBy(held) == home {
			return errors.Newf("the agent's grove checkout declares no ritual, and the sand its last build kept at %s still does", held)
		}
		return nil
	}
	if _, err := os.Stat(held); err != nil {
		return errors.Wrapf(err, "the agent's grove checkout declares rituals, and no sand holding them is kept at %s", held)
	}
	if keptBy(held) != home {
		return errors.Newf("the sand at %s was not kept by this agent's build", held)
	}
	if _, err := os.Stat(held + ".pbt"); err != nil {
		return errors.Wrapf(err, "the pbt the sand at %s was built from is not kept beside it", held)
	}
	built, err := os.ReadFile(held + ".controls")
	if err != nil || string(built) != controlsDigest(sand) {
		return errors.Newf("the controls of the agent's grove checkout changed since the sand at %s was built", held)
	}
	_, whose, err := agentSand(home, url, nodeControlsWhose)
	if err != nil {
		return nil // 「[Opus 5.6] Whose they are does not read: what stands is held (keptOf).」
	}
	return keptOf(held, whose)
}

// Building is whether the agent in home has a ground build going.
func Building(home string) bool {
	last, ok := agentBuilds.Load(home)
	return ok && strings.HasPrefix(last.(string), "its ground is building")
}

// 「[Opus 5.6] LastBuild is what the agent in home's last ground build came to, where it did not end well.」
func LastBuild(home string) string {
	if last, ok := agentBuilds.Load(home); ok {
		return last.(string)
	}
	return "its ground is built"
}

// AgentPath is the PATH an agent's turn runs with: its own ground first, which its hooks and a
// ritual it performs run as ground.
func AgentPath(home, path string) string { return filepath.Dir(AgentGround(home)) + ":" + path }

// agentBuilds is what each agent's last ground build came to, by its home, until one stands.
var agentBuilds sync.Map

// 「[Opus 5.5] agentBuildsEnd is, by an agent's home, what closes when the ground build going for it ends.」
var agentBuildsEnd sync.Map

// GroundAgent builds the agent's ground apart from whoever asked, keeps what it loads from as keep
// says, then writes the settings that run it; what the build came to is kept for Under to say, and
// said by log as it ends.
func (b Builder) GroundAgent(ctx context.Context, home, url string, keep func(home string) error, log func(msg string, keysAndValues ...any)) {
	buildAgentApart(home, func() error {
		// 「[Opus 5.5] A build that failed is tried again: the engine keeps each binary it built, so」
		// 「[Opus 5.5] the next try builds what is missing (nix lost a store path under ground_drive on q,」
		// 「[Opus 5.5] 2026-12-12 15:29, and nothing built it again).」
		var err error
		for try := 1; try <= agentBuildTries; try++ {
			if err = b.BuildAgent(ctx, home, url); err == nil {
				break
			}
			if try == agentBuildTries {
				return err
			}
			log("An agent's ground build failed, and is tried again", "home", home, "try", try, "error", err)
			select {
			case <-ctx.Done():
				return errors.WithSecondaryError(errors.Wrap(ctx.Err(), "the node stopped before the agent's ground was built again"), err)
			case <-time.After(agentBuildPause):
			}
		}
		if err = keep(home); err != nil {
			return err
		}
		return AgentSettings(home)
	}, log)
}

// agentBuildTries is how often an agent's ground is built before its build is said to have failed,
// and agentBuildPause how long it waits between two.
var (
	agentBuildTries = 3
	agentBuildPause = time.Minute
)

// 「[Opus 5.5] buildAgentApart runs build for the agent in home apart from whoever asked, and keeps what it came to.」
func buildAgentApart(home string, build func() error, log func(msg string, keysAndValues ...any)) {
	agentBuilds.Store(home, "its ground is building since "+time.Now().UTC().Format(time.RFC3339))
	end := make(chan struct{})
	agentBuildsEnd.Store(home, end)
	sacred.Go("comet.agent."+filepath.Base(home), func() {
		defer close(end)
		if err := build(); err != nil {
			agentBuilds.Store(home, "its last ground build failed: "+err.Error())
			log("An agent's ground build failed", "home", home, "error", err)
			return
		}
		agentBuilds.Delete(home)
		log("An agent's ground is built", "home", home, "ground", AgentGround(home))
	})
}

// 「[Opus 5.5] BuildEnded waits for the ground build going for the agent in home to end, and returns at once」
// 「[Opus 5.5] when none is going. A caller that leaves first is said.」
//
// 「[Opus 5.5] A person's turn to an agent whose ground was building was refused with a 500, and
// 「[Opus 5.5] what they said was lost; their turn waits for the build instead, as it waits for an answer」
// 「[Opus 5.5] (2026-12-11).」」
func BuildEnded(ctx context.Context, home string) error {
	end, going := agentBuildsEnd.Load(home)
	if !going {
		return nil
	}
	select {
	case <-end.(chan struct{}):
		return nil
	case <-ctx.Done():
		return errors.Wrap(ctx.Err(), "the caller left while the agent's ground was building")
	}
}

// Under is whether the agent in home runs under ground: its ground built, and its Claude Code's
// settings running it. Not under ground, it says why.
func Under(home string) error {
	why := "its ground is not built"
	if last, building := agentBuilds.Load(home); building {
		why = last.(string)
	}
	for _, built := range []string{AgentGround(home), AgentHook(home), AgentSky(home)} {
		info, err := os.Stat(built)
		if err != nil {
			return errors.Wrapf(err, "the agent does not run under ground: %s", why)
		}
		const ownerRuns = 0o100
		if info.Mode().Perm()&ownerRuns != ownerRuns {
			return errors.Newf("the agent does not run under ground: %s is not executable", built)
		}
	}
	settings, err := os.ReadFile(filepath.Join(home, "claude", "settings.json"))
	if err != nil {
		return errors.Wrapf(err, "the agent does not run under ground: its settings are not written, and %s", why)
	}
	hook := AgentHook(home)
	if !bytes.Contains(settings, []byte(hook)) {
		return errors.Newf("the agent does not run under ground: its settings run no %s", hook)
	}
	return nil
}

// agentHooks are the events ground answers, as the operator's own Claude Code wires them; sky is
// spawned on skyHooks. Under -p Claude Code waits for an asyncRewake hook to end, a day for sky,
// so an agent's sky is spawned apart: each streams what is pending on its pass (q, 2026-10-19).
var agentHooks = []string{"PreToolUse", "PostToolUse", "PreCompact", "Stop", "SessionStart", "UserPromptSubmit",
	"PostToolUseFailure", "Notification", "StopFailure", "SubagentStart", "SubagentStop", "TeammateIdle",
	"TaskCompleted", "InstructionsLoaded", "ConfigChange", "SessionEnd", "MessageDisplay"}

var skyHooks = map[string]bool{"PostToolUse": true, "Stop": true, "SessionStart": true}

// AgentSettings writes the hooks of the agent's Claude Code, under CLAUDE_CONFIG_DIR, each running its
// ground_hook, and its courier ground_sky. What else the settings hold is kept.
func AgentSettings(home string) error {
	path := filepath.Join(home, "claude", "settings.json")
	settings := map[string]any{}
	held, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "the agent's settings at %s were not read", path)
	}
	if err == nil {
		if err := json.Unmarshal(held, &settings); err != nil {
			return errors.Wrapf(err, "the agent's settings at %s are not JSON", path)
		}
	}
	hooks := map[string]any{}
	for _, event := range agentHooks {
		run := []any{map[string]any{"type": "command", "command": AgentHook(home)}}
		if skyHooks[event] {
			// The event goes with it on a descriptor kept before the &: sh hands a command put in the
			// background /dev/null first, so under dash even <&0 named /dev/null.
			run = append(run, map[string]any{"type": "command", "command": "exec 3<&0; " + AgentSky(home) + " \"$PWD\" <&3 >/dev/null 2>&1 &"})
		}
		hooks[event] = []any{map[string]any{"matcher": "", "hooks": run}}
	}
	settings["hooks"] = hooks
	written, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return errors.Wrap(err, "the agent's settings did not marshal")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Wrapf(err, "failed to make %s", filepath.Dir(path))
	}
	if err := os.WriteFile(path, written, 0o600); err != nil {
		return errors.Wrapf(err, "failed to write the agent's settings at %s", path)
	}
	return AgentTrust(home)
}

// AgentTrust trusts the agent's work directory in its Claude Code, and each repository it keeps there
// as work/<owner>/<repo>: a ritual starts its own agent with claude --bg, which refuses a workspace
// nobody trusted, and a git checkout is trusted only by name, never by a parent's trust.
func AgentTrust(home string) error {
	work := filepath.Join(home, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return errors.Wrapf(err, "failed to make the agent's work directory %s", work)
	}
	resolved, err := filepath.EvalSymlinks(work)
	if err != nil {
		return errors.Wrapf(err, "the agent's work directory %s did not resolve", work)
	}
	trusted := []string{resolved}
	repos, err := filepath.Glob(filepath.Join(resolved, "*", "*", ".git"))
	if err != nil {
		return errors.Wrapf(err, "the repositories under %s were not listed", resolved)
	}
	for _, git := range repos {
		trusted = append(trusted, filepath.Dir(git))
	}
	path := filepath.Join(home, "claude", ".claude.json")
	config := map[string]any{}
	held, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "the agent's Claude Code configuration at %s was not read", path)
	}
	if err == nil {
		if err := json.Unmarshal(held, &config); err != nil {
			return errors.Wrapf(err, "the agent's Claude Code configuration at %s is not JSON", path)
		}
	}
	projects, ok := config["projects"].(map[string]any)
	if !ok {
		projects = map[string]any{}
	}
	for _, dir := range trusted {
		project, ok := projects[dir].(map[string]any)
		if !ok {
			project = map[string]any{}
		}
		project["hasTrustDialogAccepted"] = true
		projects[dir] = project
	}
	config["projects"] = projects
	written, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return errors.Wrap(err, "the agent's Claude Code configuration did not marshal")
	}
	return errors.Wrapf(os.WriteFile(path, written, 0o600), "failed to write the agent's Claude Code configuration at %s", path)
}
