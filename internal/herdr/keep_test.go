package herdr

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestACoreThatListensIsKeptAsItIs(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("XDG_STATE_HOME", "")
	socket := Socket(home)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	started, err := Keep(context.Background(), filepath.Join(home, "no-such-herdr-core"), home)
	if err != nil || started {
		t.Fatalf("a listening core was not kept as it is: started %v, %v", started, err)
	}
}

func TestNoCoreListensWhereNoneWasStarted(t *testing.T) {
	if Serving(filepath.Join(t.TempDir(), "default.sock")) {
		t.Fatal("a socket nobody listens at was said to serve")
	}
}

func TestTheSocketIsWhereHerdrCoreKeepsItsState(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	if got := Socket("/root"); got != "/root/.local/state/herdr-core/default/default.sock" {
		t.Errorf("the socket is %s", got)
	}
	t.Setenv("XDG_STATE_HOME", "/var/state")
	if got := Socket("/root"); got != "/var/state/herdr-core/default/default.sock" {
		t.Errorf("the socket is %s", got)
	}
}

func TestTheAgentsCoreRunsAsQntxHcApartFromTheAgents(t *testing.T) {
	got := strings.Join(agentsArgs(AgentsBinary), " ")
	for _, want := range []string{
		"--unit qntx-hc-herdr-core", "--uid=qntx-hc", "--gid=qntx-hc",
		"--setenv=HOME=/var/lib/qntx-hc", "-p KillMode=process",
		"/usr/local/libexec/qntx/herdr-core serve",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("systemd-run is given %q, without %q", got, want)
		}
	}
	if strings.Contains(got, "qntx-agents") {
		t.Errorf("the core is run with the agents' user in %q", got)
	}
	if AgentsSocket() != "/var/lib/qntx-hc/.local/state/herdr-core/default/default.sock" {
		t.Errorf("the agents' socket is %s", AgentsSocket())
	}
}

func TestQntxHcMayStartOnlyClaudeAsTheAgents(t *testing.T) {
	if got := sudoersRule(); got != "qntx-hc ALL=(qntx-agents) CWD=* NOPASSWD:SETENV: /usr/local/libexec/qntx/claude\n" {
		t.Errorf("the sudoers rule is %q", got)
	}
}

// 「[Opus 5.5] The core cannot enter an agent's home, so sudo enters it as qntx-agents.」
func TestAnAgentIsStartedAsQntxAgentsThroughTheOneRule(t *testing.T) {
	got := strings.Join(AsAgents("/var/lib/qntx-agents/agents/elements/chat:node", []string{"--model", "m"}), " ")
	if got != "/usr/bin/sudo -n -E -H -u qntx-agents -D /var/lib/qntx-agents/agents/elements/chat:node -- /usr/local/libexec/qntx/claude --model m" {
		t.Errorf("an agent is started with %q", got)
	}
}

func TestTheAgentsBinaryIsPlacedOnceAndRunnable(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "libexec", "herdr-core")
	if err := os.WriteFile(from, []byte("core"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := placeBinary(from, to); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(to)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("the placed binary is %v, %v", info, err)
	}
	if err := placeBinary(from, to); err != nil {
		t.Fatalf("placing the same binary again: %v", err)
	}
}

func TestHerdrCoreTypesNothingIntoAnAgentOnItsOwn(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	path := filepath.Join(config, "herdr-core", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("wait_timeout = 600\nnotes = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Quiet("/nowhere"); err != nil {
		t.Fatal(err)
	}
	held, _ := os.ReadFile(path)
	if string(held) != "wait_timeout = 600\nnotes = false\n" {
		t.Errorf("the config is %q", held)
	}

	fresh := filepath.Join(t.TempDir(), "x")
	t.Setenv("XDG_CONFIG_HOME", fresh)
	if err := Quiet("/nowhere"); err != nil {
		t.Fatal(err)
	}
	held, _ = os.ReadFile(filepath.Join(fresh, "herdr-core", "config.toml"))
	if string(held) != "notes = false\n" {
		t.Errorf("a new config is %q", held)
	}
}
