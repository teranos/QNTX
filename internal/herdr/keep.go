package herdr

import (
	"context"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] A core that hc starts on its own ends with whatever started it. The node」
// 「[Opus 5.5] starts the one its agents live in apart from itself, so the node stopping is」
// 「[Opus 5.5] not the core stopping, on every node and not only where a unit was written」
// 「[Opus 5.5] for it.」

// 「[Opus 5.5] Unit is the systemd unit the node starts herdr-core in.」
const Unit = "qntx-herdr-core"

// 「[Opus 5.5] keepWait is how long a core the node started is given to listen.」
var keepWait = 10 * time.Second

// 「[Opus 5.5] Socket is where herdr-core listens for whoever runs as home's user.」
func Socket(home string) string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "herdr-core", "default", "default.sock")
}

// 「[Opus 5.5] Serving is whether a core listens at socket.」
func Serving(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// 「[Opus 5.5] Keep has a core of binary listen for home's user: the one already listening,」
// 「[Opus 5.5] or one the node starts apart from itself, in a systemd unit of its own where」
// 「[Opus 5.5] systemd keeps the machine's processes and a session of its own elsewhere.」
// 「[Opus 5.5] started is whether the node started it.」
func Keep(ctx context.Context, binary, home string) (started bool, err error) {
	socket := Socket(home)
	if Serving(socket) {
		return false, nil
	}
	cmd, err := apart(binary, home)
	if err != nil {
		return false, err
	}
	if said, err := cmd.CombinedOutput(); err != nil {
		return false, errors.Wrapf(err, "herdr-core was not started apart from the node: %s", said)
	}
	deadline := time.Now().Add(keepWait)
	for !Serving(socket) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return true, errors.Newf("herdr-core was started and did not listen at %s within %s", socket, keepWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return true, nil
}

// 「[Opus 5.5] apart is how binary serves apart from the node.」
func apart(binary, home string) (*exec.Cmd, error) {
	booted, err := os.Stat("/run/systemd/system")
	if err != nil && !os.IsNotExist(err) {
		return nil, errors.Wrap(err, "whether systemd keeps this machine's processes did not read")
	}
	if err != nil || !booted.IsDir() {
		// 「[Opus 5.5] No systemd: a session of its own, which the node's stopping does not reach.」
		serve := exec.Command("/bin/sh", "-c", `"$0" serve </dev/null >/dev/null 2>&1 &`, binary)
		serve.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return serve, nil
	}
	me, err := user.Current()
	if err != nil {
		return nil, errors.Wrap(err, "who runs the node did not read")
	}
	args := []string{"--unit", Unit, "--collect", "--quiet",
		"-p", "Restart=always", "-p", "KillMode=process", "--setenv=HOME=" + home, binary, "serve"}
	cmd := exec.Command("systemd-run", args...)
	if me.Username == "root" {
		return cmd, nil
	}
	runtime := filepath.Join("/run/user", me.Uid)
	bus := filepath.Join(runtime, "bus")
	if _, err := os.Stat(bus); err != nil {
		return nil, errors.Wrapf(err, "herdr-core runs apart in %s's own systemd, whose bus %s is not there: it runs only while %s is logged in or lingers (loginctl enable-linger %s)", me.Username, bus, me.Username, me.Username)
	}
	cmd.Args = append([]string{"systemd-run", "--user"}, args...)
	cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+runtime, "DBUS_SESSION_BUS_ADDRESS=unix:path="+bus)
	return cmd, nil
}

// "But agents reach each other already, using laye, and I want to stay in control of all communications"
//
// 「[Opus 5.5] Quiet is herdr-core's config for home's user with notes off: hc types」
// 「[Opus 5.5] nothing into an agent's terminal on its own, no note of another terminal」
// 「[Opus 5.5] and no tag on a message. What reaches an agent comes through laye.」
func Quiet(home string) error {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	return quiet(filepath.Join(dir, "herdr-core", "config.toml"))
}

// 「[Opus 5.5] quiet writes notes off into the config at path.」
func quiet(path string) error {
	held, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "herdr-core's config %s did not read", path)
	}
	lines := []string{}
	if len(held) > 0 {
		lines = strings.Split(strings.TrimRight(string(held), "\n"), "\n")
	}
	said := false
	for i, line := range lines {
		if key, _, ok := strings.Cut(line, "="); ok && strings.TrimSpace(key) == "notes" {
			lines[i], said = "notes = false", true
		}
	}
	if !said {
		lines = append([]string{"notes = false"}, lines...)
	}
	quiet := strings.Join(lines, "\n") + "\n"
	if quiet == string(held) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Wrapf(err, "could not create %s", filepath.Dir(path))
	}
	return errors.Wrapf(os.WriteFile(path, []byte(quiet), 0o600), "herdr-core's config %s was not written", path)
}
