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
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] AgentsUser is the user of no standing the agents' core runs as.」
const AgentsUser = "qntx-agents"

// 「[Opus 5.5] AgentsUnit is the systemd unit the agents' core runs in.」
const AgentsUnit = "qntx-agents-herdr-core"

// 「[Opus 5.5] AgentsHome is the agents' user's home, where its core keeps its state.」
const AgentsHome = "/var/lib/qntx-agents"

// 「[Opus 5.5] AgentsBinary is where the node puts herdr-core for the agents' user:」
// 「[Opus 5.5] root's own copy is in a home that user cannot enter, and a copy it owned」
// 「[Opus 5.5] it could change.」
const AgentsBinary = "/usr/local/libexec/qntx/herdr-core"

// 「[Opus 5.5] AgentsSocket is where the agents' core listens.」
func AgentsSocket() string {
	return filepath.Join(AgentsHome, ".local", "state", "herdr-core", "default", "default.sock")
}

// 「[Opus 5.5] KeepAgents has the agents' core listen, made where it is missing: the」
// 「[Opus 5.5] user, its quiet config, the binary it may run and the unit it runs in.」
// 「[Opus 5.5] Only a node run as root, under systemd, keeps one; ran is whether this one」
// 「[Opus 5.5] does, and started whether it started the core now.」
func KeepAgents(ctx context.Context, binary string) (ran, started bool, err error) {
	me, err := user.Current()
	if err != nil {
		return false, false, errors.Wrap(err, "who runs the node did not read")
	}
	if me.Uid != "0" {
		return false, false, nil
	}
	if booted, err := os.Stat("/run/systemd/system"); err != nil || !booted.IsDir() {
		return false, false, nil
	}
	who, err := agentsUser()
	if err != nil {
		return true, false, err
	}
	if err := quietAt(filepath.Join(AgentsHome, ".config", "herdr-core", "config.toml"), who); err != nil {
		return true, false, err
	}
	if err := placeBinary(binary, AgentsBinary); err != nil {
		return true, false, err
	}
	socket := AgentsSocket()
	if Serving(socket) {
		return true, false, nil
	}
	if said, err := exec.CommandContext(ctx, "systemd-run", agentsArgs(AgentsBinary)...).CombinedOutput(); err != nil {
		return true, false, errors.Wrapf(err, "the agents' herdr-core was not started as %s: %s", AgentsUser, said)
	}
	deadline := time.Now().Add(keepWait)
	for !Serving(socket) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return true, true, errors.Newf("the agents' herdr-core was started as %s and did not listen at %s within %s", AgentsUser, socket, keepWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return true, true, nil
}

// 「[Opus 5.5] agentsArgs is how systemd runs the agents' core: as its user, in its」
// 「[Opus 5.5] home, apart from the node.」
func agentsArgs(binary string) []string {
	return []string{"--unit", AgentsUnit, "--collect", "--quiet",
		"--uid=" + AgentsUser, "--gid=" + AgentsUser,
		"-p", "Restart=always", "-p", "KillMode=process",
		"-p", "WorkingDirectory=" + AgentsHome,
		"--setenv=HOME=" + AgentsHome,
		"--setenv=XDG_STATE_HOME=" + filepath.Join(AgentsHome, ".local", "state"),
		"--setenv=XDG_CONFIG_HOME=" + filepath.Join(AgentsHome, ".config"),
		binary, "serve"}
}

// 「[Opus 5.5] owner is a user's ids, as files are given to it.」
type owner struct{ uid, gid int }

// 「[Opus 5.5] agentsUser is the agents' user, made a system user with no login where」
// 「[Opus 5.5] the machine has none.」
func agentsUser() (owner, error) {
	u, err := user.Lookup(AgentsUser)
	if err != nil {
		var unknown user.UnknownUserError
		if !errors.As(err, &unknown) {
			return owner{}, errors.Wrapf(err, "whether %s is a user here did not read", AgentsUser)
		}
		if said, err := exec.Command("useradd", "--system", "--user-group", "--create-home",
			"--home-dir", AgentsHome, "--shell", "/usr/sbin/nologin", AgentsUser).CombinedOutput(); err != nil {
			return owner{}, errors.Wrapf(err, "the user %s was not made: %s", AgentsUser, said)
		}
		if u, err = user.Lookup(AgentsUser); err != nil {
			return owner{}, errors.Wrapf(err, "the user %s was made and did not read", AgentsUser)
		}
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return owner{}, errors.Wrapf(err, "%s's uid %q is not a number", AgentsUser, u.Uid)
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return owner{}, errors.Wrapf(err, "%s's gid %q is not a number", AgentsUser, u.Gid)
	}
	return owner{uid, gid}, nil
}

// 「[Opus 5.5] quietAt writes the quiet config at path, and gives it and the directories」
// 「[Opus 5.5] made for it to who.」
func quietAt(path string, who owner) error {
	if err := quiet(path); err != nil {
		return err
	}
	for at := path; at != AgentsHome && at != filepath.Dir(at); at = filepath.Dir(at) {
		if err := os.Lchown(at, who.uid, who.gid); err != nil {
			return errors.Wrapf(err, "%s was not given to %s", at, AgentsUser)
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
