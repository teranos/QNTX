package herdr

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] The node reaches herdr-core through hc, its own client, and names no」
// 「[Fable 5.2] path of its: on T and K the node dialed a socket in herdr-core's state」
// 「[Fable 5.2] while the core listened under /run/user, and no turn was said in it.」
// 「[Fable 5.2] hc finds the core of whoever runs the node, wakes one that stopped, and」
// 「[Fable 5.2] keeps it as a service of that user's, apart from the node.」

// 「[Fable 5.2] Core is a herdr-core as the node reaches it.」
type Core struct {
	// 「[Fable 5.2] HC is herdr-core's own client: what is asked goes through `hc connect`.」
	HC string
	// 「[Fable 5.2] Socket is set for the agents' core alone, which another user runs」
	// 「[Fable 5.2] in a unit of the node's (phase 2), and for a turn said before the」
	// 「[Fable 5.2] node reached its own core through hc: it is dialed.」
	Socket string
	// 「[Opus 5.5] Session is the herdr-core session hc reaches, HC_SESSION: a version's own」
	// 「[Opus 5.5] core is one. Empty is the core hc reaches by itself.」
	// "switch onlt for new sessions"
	Session string
}

// 「[Opus 5.5] keepWait is how long a core the node started is given to listen.」
var keepWait = 10 * time.Second

// 「[Opus 5.5] listens is whether a core listens at socket.」
func listens(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// 「[Fable 5.2] Served is what a core says of itself.」
type Served struct {
	Version string `json:"version"`
	Pid     int    `json:"pid"`
	// 「[Fable 5.2] KeepsRunningAfterLogout is herdr-core's own word on whether it outlives」
	// 「[Fable 5.2] its user's last login; nil where it does not know.」
	KeepsRunningAfterLogout *bool  `json:"keeps_running_after_logout"`
	LingerUser              string `json:"logout_linger_user"`
}

// 「[Fable 5.2] Serves is the core as it says it serves, woken by hc where it had stopped.」
func (c Core) Serves(ctx context.Context) (Served, error) {
	var served Served
	return served, c.Call(ctx, "server.status", map[string]any{}, &served)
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
