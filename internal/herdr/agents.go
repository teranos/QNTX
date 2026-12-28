package herdr

// "Phases 6 is really like the North Star here"
//
// 「[Opus 5.5] Phase 1 of herdr on the node: a second core, run as a user of no」
// 「[Opus 5.5] standing, that the node's other agents are later moved into. The Node」
// 「[Opus 5.5] Agent stays in root's core.」

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "i see, make it part of Phase 2 then"
//
// 「[Opus 5.5] hc runs every terminal as the core's own user, so the core and the」
// 「[Opus 5.5] agents are two users: qntx-hc runs the core and alone reaches its socket;」
// 「[Opus 5.5] an agent runs as qntx-agents, through one sudoers rule that lets qntx-hc」
// 「[Opus 5.5] start AgentsClaude as qntx-agents and nothing else.」

// 「[Opus 5.5] AgentsUser is the user of no standing the agents run as.」
const AgentsUser = "qntx-agents"

// 「[Opus 5.5] AgentsHome is the agents' user's home.」
const AgentsHome = "/var/lib/qntx-agents"

// 「[Opus 5.5] CoreUser is the user the agents' core runs as, apart from the agents.」
const CoreUser = "qntx-hc"

// 「[Opus 5.5] CoreHome is the core's user's home, where the core keeps its state,」
// 「[Opus 5.5] open to that user alone.」
const CoreHome = "/var/lib/qntx-hc"

// 「[Opus 5.5] AgentsUnit is the systemd unit the agents' core runs in.」
const AgentsUnit = "qntx-hc-herdr-core"

// 「[Opus 5.5] phase1Unit is the unit phase 1 ran the core in as qntx-agents; it is」
// 「[Opus 5.5] stopped, so no agent reaches a core.」
const phase1Unit = "qntx-agents-herdr-core"

// 「[Opus 5.5] AgentsClaude is the one program qntx-hc may start as qntx-agents.」
const AgentsClaude = "/usr/local/libexec/qntx/claude"

// 「[Opus 5.6] AgentsSands is where the controls that govern the agents are kept built: root's, and only read by qntx-agents.」
const AgentsSands = "/usr/local/libexec/qntx/sands"

// 「[Opus 5.5] AgentsSudoers is the rule that lets it.」
const AgentsSudoers = "/etc/sudoers.d/qntx-hc"

// 「[Opus 5.5] AgentsBinary is where the node puts herdr-core for the agents' user:」
// 「[Opus 5.5] root's own copy is in a home that user cannot enter, and a copy it owned」
// 「[Opus 5.5] it could change.」
const AgentsBinary = "/usr/local/libexec/qntx/herdr-core"

// 「[Opus 5.5] AgentsSocket is where the agents' core listens.」
func AgentsSocket() string {
	return filepath.Join(CoreHome, ".local", "state", "herdr-core", "default", "default.sock")
}

// 「[Opus 5.5] KeepsAgents is whether this node keeps an agents' core: one run as root,」
// 「[Opus 5.5] under systemd. Where it does, every agent but the Node Agent runs there.」
func KeepsAgents() (bool, error) {
	me, err := user.Current()
	if err != nil {
		return false, errors.Wrap(err, "who runs the node did not read")
	}
	if me.Uid != "0" {
		return false, nil
	}
	booted, err := os.Stat("/run/systemd/system")
	return err == nil && booted.IsDir(), nil
}

// 「[Opus 5.5] KeepAgents has the agents' core listen, made where it is missing: the」
// 「[Opus 5.5] user, its quiet config, the binary it may run and the unit it runs in.」
// 「[Opus 5.5] Only a node run as root, under systemd, keeps one; ran is whether this one」
// 「[Opus 5.5] does, and started whether it started the core now.」
func KeepAgents(ctx context.Context, binary string) (ran, started bool, err error) {
	if keeps, err := KeepsAgents(); err != nil || !keeps {
		return false, false, err
	}
	if _, err := systemUser(AgentsUser, AgentsHome); err != nil {
		return true, false, err
	}
	who, err := systemUser(CoreUser, CoreHome)
	if err != nil {
		return true, false, err
	}
	if err := os.Chmod(CoreHome, 0o700); err != nil {
		return true, false, errors.Wrapf(err, "%s was not closed to all but %s", CoreHome, CoreUser)
	}
	if err := quietAt(filepath.Join(CoreHome, ".config", "herdr-core", "config.toml"), who); err != nil {
		return true, false, err
	}
	if err := placeSudoers(AgentsSudoers, sudoersRule()); err != nil {
		return true, false, err
	}
	if said, err := exec.CommandContext(ctx, "systemctl", "stop", phase1Unit).CombinedOutput(); err != nil && !bytes.Contains(said, []byte("not loaded")) {
		return true, false, errors.Wrapf(err, "phase 1's core %s, run as %s, was not stopped: %s", phase1Unit, AgentsUser, said)
	}
	if err := placeBinary(binary, AgentsBinary); err != nil {
		return true, false, err
	}
	socket := AgentsSocket()
	if listens(socket) {
		return true, false, nil
	}
	if said, err := exec.CommandContext(ctx, "systemd-run", agentsArgs(AgentsBinary)...).CombinedOutput(); err != nil {
		return true, false, errors.Wrapf(err, "the agents' herdr-core was not started as %s: %s", CoreUser, said)
	}
	deadline := time.Now().Add(keepWait)
	for !listens(socket) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return true, true, errors.Newf("the agents' herdr-core was started as %s and did not listen at %s within %s", CoreUser, socket, keepWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return true, true, nil
}

// 「[Opus 5.5] agentsArgs is how systemd runs the agents' core: as its user, in its」
// 「[Opus 5.5] home, apart from the node.」
func agentsArgs(binary string) []string {
	return []string{"--unit", AgentsUnit, "--collect", "--quiet",
		"--uid=" + CoreUser, "--gid=" + CoreUser,
		"-p", "Restart=always", "-p", "KillMode=process",
		"-p", "WorkingDirectory=" + CoreHome,
		"--setenv=HOME=" + CoreHome,
		"--setenv=XDG_STATE_HOME=" + filepath.Join(CoreHome, ".local", "state"),
		"--setenv=XDG_CONFIG_HOME=" + filepath.Join(CoreHome, ".config"),
		binary, "serve"}
}

// 「[Opus 5.5] owner is a user's ids, as files are given to it.」
type owner struct{ uid, gid int }

// 「[Opus 5.5] systemUser is the user name, made a system user with no login and its」
// 「[Opus 5.5] home at home where the machine has none.」
func systemUser(name, home string) (owner, error) {
	u, err := user.Lookup(name)
	if err != nil {
		var unknown user.UnknownUserError
		if !errors.As(err, &unknown) {
			return owner{}, errors.Wrapf(err, "whether %s is a user here did not read", name)
		}
		if said, err := exec.Command("useradd", "--system", "--user-group", "--create-home",
			"--home-dir", home, "--shell", "/usr/sbin/nologin", name).CombinedOutput(); err != nil {
			return owner{}, errors.Wrapf(err, "the user %s was not made: %s", name, said)
		}
		if u, err = user.Lookup(name); err != nil {
			return owner{}, errors.Wrapf(err, "the user %s was made and did not read", name)
		}
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return owner{}, errors.Wrapf(err, "%s's uid %q is not a number", name, u.Uid)
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return owner{}, errors.Wrapf(err, "%s's gid %q is not a number", name, u.Gid)
	}
	return owner{uid, gid}, nil
}

// 「[Opus 5.5] quietAt writes the quiet config at path, and gives it and the directories」
// 「[Opus 5.5] made for it to who.」
func quietAt(path string, who owner) error {
	if err := quiet(path); err != nil {
		return err
	}
	for at := path; at != CoreHome && at != filepath.Dir(at); at = filepath.Dir(at) {
		if err := os.Lchown(at, who.uid, who.gid); err != nil {
			return errors.Wrapf(err, "%s was not given to %s", at, CoreUser)
		}
	}
	return nil
}

// 「[Opus 5.5] placeBinary copies from to to, root's and readable by all, where it is」
// 「[Opus 5.5] missing or differs.」
func placeBinary(from, to string) error {
	want, err := os.ReadFile(from)
	if err != nil {
		return errors.Wrapf(err, "herdr-core at %s did not read", from)
	}
	if held, err := os.ReadFile(to); err == nil && bytes.Equal(held, want) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return errors.Wrapf(err, "could not create %s", filepath.Dir(to))
	}
	tmp, err := os.CreateTemp(filepath.Dir(to), ".herdr-core-")
	if err != nil {
		return errors.Wrapf(err, "could not create a file beside %s", to)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, bytes.NewReader(want)); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(err, "herdr-core was not written beside %s", to)
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrapf(err, "herdr-core beside %s did not close", to)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return errors.Wrapf(err, "herdr-core beside %s was not made runnable", to)
	}
	return errors.Wrapf(os.Rename(tmp.Name(), to), "herdr-core was not put at %s", to)
}

// 「[Opus 5.5] sudoersRule lets qntx-hc start AgentsClaude as qntx-agents, and nothing」
// 「[Opus 5.5] else as anyone, in the directory it names: an agent's home is closed to」
// 「[Opus 5.5] qntx-hc, so only qntx-agents can enter it.」
func sudoersRule() string {
	return CoreUser + " ALL=(" + AgentsUser + ") CWD=* NOPASSWD:SETENV: " + AgentsClaude + "\n"
}

// 「[Fable 5.2] AgentsCore is the agents' core as the node reaches it: dialed, as another」
// 「[Fable 5.2] user runs it in a unit of the node's.」
func AgentsCore() Core {
	return Core{Socket: AgentsSocket()}
}

// 「[Opus 5.5] AgentsServing is whether the agents' core listens, so an agent's turn」
// 「[Opus 5.5] can be said in it.」
func AgentsServing() bool {
	return listens(AgentsSocket())
}

// 「[Opus 5.5] AsAgents is how the agents' core starts claude with args in at: through」
// 「[Opus 5.5] the one sudoers rule, as qntx-agents, keeping the environment the turn is」
// 「[Opus 5.5] given. The core starts sudo in CoreHome, and sudo enters at as qntx-agents:」
// 「[Opus 5.5] the core could not, and on 2026-12-12 its terminal.run failed with "cannot」
// 「[Opus 5.5] start /usr/bin/sudo: Permission denied (os error 13)".」
//
// 「[Opus 5.5] -E kept the core's own XDG_CONFIG_HOME and XDG_STATE_HOME too: on」
// 「[Opus 5.5] 2026-12-13 the room's agent ran nix and was refused at」
// 「[Opus 5.5] /var/lib/qntx-hc/.config/nix/registry.json, and was told where the core's」
// 「[Opus 5.5] socket is by HC_TERMINAL_SOCKET. sudo sets them as qntx-agents' own, as the」
// 「[Opus 5.5] rule's SETENV lets it, and says no socket. They stand before the command, as」
// 「[Opus 5.5] sudo reads them only there: after --, sudo took one for the command.」
func AsAgents(at string, args []string) []string {
	return append([]string{"/usr/bin/sudo", "-n", "-E", "-H", "-u", AgentsUser, "-D", at,
		"XDG_CONFIG_HOME=" + filepath.Join(AgentsHome, ".config"),
		"XDG_STATE_HOME=" + filepath.Join(AgentsHome, ".local", "state"),
		"HC_TERMINAL_SOCKET=",
		AgentsClaude}, args...)
}

// 「[Opus 5.5] PlaceClaude puts the node's Claude Code at AgentsClaude, root's and」
// 「[Opus 5.5] readable by all, where it is missing or differs.」
func PlaceClaude(binary string) error {
	return placeBinary(binary, AgentsClaude)
}

// 「[Opus 5.5] GiveToAgents gives everything under path to qntx-agents, so an agent's」
// 「[Opus 5.5] turn run as that user can read and write its own home.」
func GiveToAgents(path string) error {
	who, err := systemUser(AgentsUser, AgentsHome)
	if err != nil {
		return err
	}
	// 「[Opus 5.5] The directories between qntx-agents' home and path are its too, or」
	// 「[Opus 5.5] it could not enter path.」
	for at := filepath.Dir(path); strings.HasPrefix(at, AgentsHome+string(filepath.Separator)); at = filepath.Dir(at) {
		if err := os.Lchown(at, who.uid, who.gid); err != nil {
			return errors.Wrapf(err, "%s was not given to %s", at, AgentsUser)
		}
	}
	return errors.Wrapf(filepath.WalkDir(path, func(at string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(at, who.uid, who.gid)
	}), "%s was not given to %s", path, AgentsUser)
}

// 「[Opus 5.5] AgentsHomes is where the node keeps its namespaces' agents once the」
// 「[Opus 5.5] agents' core serves: in qntx-agents' home, which that user can enter.」
func AgentsHomes() string {
	return filepath.Join(AgentsHome, "agents")
}

// 「[Opus 5.5] placeSudoers writes rule at path, root's and 0440, where it is missing or」
// 「[Opus 5.5] differs, and only once visudo has read it as sound.」
func placeSudoers(path, rule string) error {
	if held, err := os.ReadFile(path); err == nil && string(held) == rule {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".qntx-hc-")
	if err != nil {
		return errors.Wrapf(err, "could not create a file beside %s", path)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(rule); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(err, "the sudoers rule was not written beside %s", path)
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrapf(err, "the sudoers rule beside %s did not close", path)
	}
	if err := os.Chmod(tmp.Name(), 0o440); err != nil {
		return errors.Wrapf(err, "the sudoers rule beside %s was not made 0440", path)
	}
	if said, err := exec.Command("visudo", "-c", "-f", tmp.Name()).CombinedOutput(); err != nil {
		return errors.Wrapf(err, "visudo did not read the rule %q as sound: %s", rule, said)
	}
	return errors.Wrapf(os.Rename(tmp.Name(), path), "the sudoers rule was not put at %s", path)
}
