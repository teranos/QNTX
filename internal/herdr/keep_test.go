package herdr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] standInHC is an hc whose `connect` keeps the line it is asked and answers with answer.」
func standInHC(t *testing.T, answer string) (hc, asked string) {
	t.Helper()
	dir := t.TempDir()
	hc, asked = filepath.Join(dir, "hc"), filepath.Join(dir, "asked")
	script := "#!/bin/sh\n[ \"$1\" = connect ] || exit 2\nread -r line\nprintf '%s\\n' \"$line\" > '" + asked + "'\nprintf '%s\\n' '" + answer + "'\n"
	if err := os.WriteFile(hc, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return hc, asked
}

// 「[Fable 5.2] On T and K the node dialed a socket herdr-core did not listen at. The core」
// 「[Fable 5.2] is asked through hc's own connect, which finds it.」
func TestTheNodesCoreIsAskedThroughHC(t *testing.T) {
	hc, asked := standInHC(t, `{"jsonrpc":"2.0","id":1,"result":{"version":"0.1.23","pid":7,"keeps_running_after_logout":false,"logout_linger_user":"qntx"}}`)
	served, err := Core{HC: hc}.Serves(context.Background())
	if err != nil {
		t.Fatalf("Serves: %v", err)
	}
	if served.Version != "0.1.23" || served.Pid != 7 || served.KeepsRunningAfterLogout == nil || *served.KeepsRunningAfterLogout || served.LingerUser != "qntx" {
		t.Errorf("the core said %+v of itself", served)
	}
	said, err := os.ReadFile(asked)
	if err != nil || !strings.Contains(string(said), `"method":"server.status"`) {
		t.Errorf("hc connect was asked %q: %v", said, err)
	}
}

func TestWhatHerdrCoreRefusesIsSaidInItsOwnWords(t *testing.T) {
	hc, _ := standInHC(t, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"data":{"kind":"not_found"},"message":"no terminal nope"}}`)
	err := Core{HC: hc}.Call(context.Background(), "terminal.get", map[string]any{"terminal": "nope"}, nil)
	var refused *Refused
	if !errors.As(err, &refused) || refused.Kind != "not_found" || refused.Message != "no terminal nope" {
		t.Errorf("the refusal read as %v", err)
	}
}

func TestACoreNobodyHoldsIsNotAsked(t *testing.T) {
	if err := (Core{}).Call(context.Background(), "server.status", map[string]any{}, nil); err == nil {
		t.Error("a core with no hc and no socket was asked")
	}
}

func TestNoCoreListensWhereNoneWasStarted(t *testing.T) {
	if listens(filepath.Join(t.TempDir(), "default.sock")) {
		t.Fatal("a socket nobody listens at was said to serve")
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
	if got != "/usr/bin/sudo -n -E -H -u qntx-agents -D /var/lib/qntx-agents/agents/elements/chat:node "+
		"XDG_CONFIG_HOME=/var/lib/qntx-agents/.config XDG_STATE_HOME=/var/lib/qntx-agents/.local/state HC_TERMINAL_SOCKET= "+
		"/usr/local/libexec/qntx/claude --model m" {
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

// "switch onlt for new sessions"
// 「[Opus 5.5] A version's core is a herdr-core session of its own: hc reaches it by HC_SESSION.」
func TestACoreOfAVersionIsReachedByItsSession(t *testing.T) {
	dir := t.TempDir()
	hc, seen := filepath.Join(dir, "hc"), filepath.Join(dir, "session")
	script := "#!/bin/sh\nread -r line\nprintf '%s' \"${HC_SESSION-unset}\" > '" + seen + "'\nprintf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}'\n"
	if err := os.WriteFile(hc, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HC_SESSION", "")
	for session, want := range map[string]string{"0.1.23-teranos.1": "0.1.23-teranos.1", "": ""} {
		if err := (Core{HC: hc, Session: session}).Call(context.Background(), "server.status", map[string]any{}, nil); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(seen); string(got) != want {
			t.Errorf("session %q: hc ran with HC_SESSION %q", session, got)
		}
	}
}
