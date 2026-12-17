package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/teranos/QNTX/internal/herdr"
)

// standInCore answers terminal.get for one terminal, as herdr-core does, with
// what status says at the moment it is asked.
func standInCore(t *testing.T, status func() map[string]any) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "default.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			var call struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(line, &call)
			result := map[string]any{"state": "live", "pid": os.Getpid()}
			for k, v := range status() {
				result[k] = v
			}
			answer, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
			_, _ = conn.Write(append(answer, '\n'))
			_ = conn.Close()
		}
	}()
	return socket
}

const sessionSaid = `{"type":"user","sessionId":"s-1","message":{"role":"user","content":"what does uname -s print?"}}
{"type":"assistant","sessionId":"s-1","message":{"content":[{"type":"text","text":"It printed Linux."}]}}
{"type":"cost-state","sessionId":"s-1","totalCostUSD":1.75}
`

func TestATurnInASessionIsReadFromTheSessionToWhereHerdrCoreSaysItEnded(t *testing.T) {
	home := t.TempDir()
	log := filepath.Join(home, "s-1.jsonl")
	if err := os.WriteFile(log, []byte(`{"type":"cost-state","sessionId":"s-1","totalCostUSD":1.5}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	from, err := os.Stat(log)
	if err != nil {
		t.Fatal(err)
	}
	sent := time.Now().UnixMilli()
	socket := standInCore(t, func() map[string]any {
		return map[string]any{"status": map[string]any{"state": "idle"}, "status_ms": sent + 1}
	})
	if err := os.MkdirAll(turnsDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	stream := newStream(home, "s-1")
	turn := inSession{Socket: socket, Terminal: "qntx-s1", Session: "s-1", Log: log, From: from.Size(), Sent: sent, Cost: 1.5}
	first, _ := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	if err := os.WriteFile(stream, append(first, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := logFile.WriteString(sessionSaid); err != nil {
		t.Fatal(err)
	}
	_ = logFile.Close()

	var seen []string
	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(context.Background(), func(m Message) { seen = append(seen, m.Type) })
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if answer.Text != "It printed Linux." || answer.IsError {
		t.Errorf("the answer is %+v", answer)
	}
	if answer.CostUSD < 0.2499 || answer.CostUSD > 0.2501 {
		t.Errorf("the turn cost %v, not what the session cost more after it", answer.CostUSD)
	}
	if strings.Join(seen, ",") != "user,assistant,result" {
		t.Errorf("the session was read as %v", seen)
	}
	if _, err := os.Stat(stream); !os.IsNotExist(err) {
		t.Errorf("the stream of a turn read to its end was left: %v", err)
	}
}

// 「[Fable 5.2, Opus 5.5] Answered by the chat, after the person sent /effort medium:」
//
// "error: no_result"
//
// 「[Fable 5.2, Opus 5.5] The person, of it:」
//
// "Why this error?"
func TestACommandClaudeCodeRunsItselfEndsItsTurnWithWhatItPrinted(t *testing.T) {
	held := sessionSilent
	sessionSilent = time.Hour
	t.Cleanup(func() { sessionSilent = held })
	home := t.TempDir()
	log := filepath.Join(home, "s-1.jsonl")
	sent := time.Now().UnixMilli()
	// 「[Fable 5.2, Opus 5.5] herdr-core says nothing new: the session was idle before and is still.」
	socket := standInCore(t, func() map[string]any {
		return map[string]any{"status": map[string]any{"state": "idle"}, "status_ms": sent - 60_000}
	})
	if err := os.MkdirAll(turnsDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	stream := newStream(home, "s-1")
	turn := inSession{Socket: socket, Terminal: "qntx-s1", Session: "s-1", Log: log, Sent: sent}
	first, _ := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	if err := os.WriteFile(stream, append(first, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	ran := `{"type":"user","sessionId":"s-1","message":{"role":"user","content":"<command-name>/effort</command-name>\n            <command-args>medium</command-args>"}}
{"type":"user","sessionId":"s-1","message":{"role":"user","content":"<local-command-stdout>Set effort level to medium</local-command-stdout>"}}
`
	if err := os.WriteFile(log, []byte(ran), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(ctx, func(Message) {})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if answer.IsError || answer.Text != "Set effort level to medium" {
		t.Errorf("the answer is %+v", answer)
	}
}

func TestASessionThatWaitsOnAPersonAnswersSo(t *testing.T) {
	// Waited on no longer: the turn answers that it waits.
	held := sessionWaitsOnAPerson
	sessionWaitsOnAPerson = 0
	t.Cleanup(func() { sessionWaitsOnAPerson = held })
	home := t.TempDir()
	sent := time.Now().UnixMilli()
	socket := standInCore(t, func() map[string]any {
		return map[string]any{"status": map[string]any{"state": "blocked", "kind": "permission", "msg": "Bash wants to run"}, "status_ms": sent + 1}
	})
	if err := os.MkdirAll(turnsDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	stream := newStream(home, "s-1")
	turn := inSession{Socket: socket, Terminal: "qntx-s1", Session: "s-1", Log: filepath.Join(home, "none.jsonl"), Sent: sent}
	first, _ := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	if err := os.WriteFile(stream, append(first, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(context.Background(), func(Message) {})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if !answer.IsError || answer.Subtype != "blocked" || !strings.Contains(answer.Text, "Bash wants to run") {
		t.Errorf("the answer is %+v", answer)
	}
}

func TestASessionsTerminalIsNamedAsHerdrCoreAllows(t *testing.T) {
	name := terminalName("4553bc09-0B36-4b8c-b407-0e62b52bb46f")
	if len(name) > 32 || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		t.Errorf("%q is no name herdr-core allows", name)
	}
}

func TestTheSessionIsWhereClaudeCodeWritesItDown(t *testing.T) {
	got := sessionLog("/root/.qntx/agents/root/claude", "/root/.qntx/agents/root/work", "s-1")
	if got != "/root/.qntx/agents/root/claude/projects/-root--qntx-agents-root-work/s-1.jsonl" {
		t.Errorf("the session is said to be at %s", got)
	}
}

func TestASessionIsSetUpToAskNobodyBeforeItIsSaidTo(t *testing.T) {
	config := t.TempDir()
	if err := os.WriteFile(filepath.Join(config, ".claude.json"), []byte(`{"userID":"kept","projects":{"/w":{"allowedTools":["Bash"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := onboarded(config, "/w"); err != nil {
		t.Fatal(err)
	}
	var held map[string]any
	raw, _ := os.ReadFile(filepath.Join(config, ".claude.json"))
	if err := json.Unmarshal(raw, &held); err != nil {
		t.Fatal(err)
	}
	project := held["projects"].(map[string]any)["/w"].(map[string]any)
	if held["hasCompletedOnboarding"] != true || project["hasTrustDialogAccepted"] != true || held["userID"] != "kept" || project["allowedTools"] == nil || held["fullscreenUpsellSeenCount"] != float64(3) {
		t.Errorf("the config is %s", raw)
	}
}

func TestASessionThatWaitsOnAPersonGoesOnOnceAnswered(t *testing.T) {
	home := t.TempDir()
	sent := time.Now().UnixMilli()
	answered := time.Now().Add(700 * time.Millisecond)
	socket := standInCore(t, func() map[string]any {
		if time.Now().Before(answered) {
			return map[string]any{"status": map[string]any{"state": "blocked", "kind": "permission", "msg": "Bash wants to run"}, "status_ms": sent + 1}
		}
		return map[string]any{"status": map[string]any{"state": "idle"}, "status_ms": sent + 2}
	})
	if err := os.MkdirAll(turnsDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	stream := newStream(home, "s-1")
	turn := inSession{Socket: socket, Terminal: "qntx-s1", Session: "s-1", Log: filepath.Join(home, "none.jsonl"), Sent: sent}
	first, _ := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	if err := os.WriteFile(stream, append(first, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(context.Background(), func(Message) {})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if answer.IsError || time.Now().Before(answered) {
		t.Errorf("the turn did not wait for the person, and answered %+v", answer)
	}
}

func TestATurnApartIsSaidNowhereButInHerdrCore(t *testing.T) {
	said := Said{Started: noted, Binary: "/bin/false", Home: t.TempDir(), Session: "s-1", Says: "hi", Mode: "dontAsk", Apart: true}
	if _, err := said.Run(context.Background(), func(Message) {}); err == nil || !strings.Contains(err.Error(), "keeps no herdr-core") {
		t.Errorf("a turn apart on a node with no herdr-core was not refused: %v", err)
	}
}

// 「[Opus 5.5] A person pressing stop on a turn in a session in herdr-core presses」
// 「[Opus 5.5] herdr-core's stop key: the session goes on, where a signal ended it.」
func TestStoppingATurnInASessionPressesHerdrCoresStopKey(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "default.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	asked := make(chan string, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			var call struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(line, &call)
			asked <- call.Method + " " + call.Params["terminal"].(string)
			answer, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
			_, _ = conn.Write(append(answer, '\n'))
			_ = conn.Close()
		}
	}()

	home := t.TempDir()
	if err := os.MkdirAll(turnsDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	stream := newStream(home, "s-1")
	turn := inSession{Socket: socket, Terminal: "qntx-s1", Session: "s-1"}
	first, _ := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	if err := os.WriteFile(stream, append(first, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	// 「[Opus 5.5] The session's pid, were it signalled, is no process of this test's.」
	if err := os.WriteFile(stream+".pid", []byte("2147483646"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Interrupt(home, filepath.Base(stream)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-asked:
		if !strings.HasPrefix(got, "terminal.interrupt qntx-s1") {
			t.Fatalf("herdr-core was asked %q, not to press the stop key of qntx-s1", got)
		}
	default:
		t.Fatal("herdr-core was not asked to stop the turn")
	}
}

// "In terms of making a big push on the herdr-core phases work."
//
// 「[Opus 5.5] A session started before the node is said in again when its doors are where」
// 「[Opus 5.5] they were: Claude Code finds its MCP servers there again. One given doors that」
// 「[Opus 5.5] moved, one from before doors were kept on it, and one never heard from, are」
// 「[Opus 5.5] ended and resumed.」
func TestASessionOutlivesTheNodeWhereItsDoorsDidNotMove(t *testing.T) {
	started := time.UnixMilli(2000)
	doors := Said{MCP: []MCPServer{{Name: "qntx", URL: "http://127.0.0.1:42259/mcp"}, {Name: "sentry", URL: "https://mcp.example/mcp"}}}.doors()
	assert.Equal(t, "http://127.0.0.1:42259/mcp https://mcp.example/mcp", doors)
	heard := &herdr.Status{State: "idle"}
	for _, c := range []struct {
		why       string
		term      hcTerminal
		unreached bool
		ended     bool
	}{
		{"its doors are where they were", hcTerminal{CreatedMS: 1000, Status: heard, Labels: map[string]string{DoorsLabel: doors}}, false, false},
		{"a door it was given moved", hcTerminal{CreatedMS: 1000, Status: heard, Labels: map[string]string{DoorsLabel: "http://127.0.0.1:34859/mcp https://mcp.example/mcp"}}, false, true},
		{"it was started before doors were kept on it", hcTerminal{CreatedMS: 1000, Status: heard}, false, true},
		{"it gave up on the node while it was away", hcTerminal{CreatedMS: 1000, Status: heard, Labels: map[string]string{DoorsLabel: doors}}, true, true},
		{"it was started by this node, and has not asked it anything", hcTerminal{CreatedMS: 3000, Status: heard}, true, false},
		{"it was started by this node", hcTerminal{CreatedMS: 3000, Status: heard}, false, false},
		{"herdr-core never heard from it", hcTerminal{CreatedMS: 3000, Labels: map[string]string{DoorsLabel: doors}}, false, true},
	} {
		assert.Equal(t, c.ended, endedToResume(c.term, doors, started, !c.unreached), c.why)
	}
}

// "old ones unaffectd"
// 「[Opus 5.5] A session goes on in the core that holds it; one no core holds starts in」
// 「[Opus 5.5] the core of the version new sessions start in.」
func TestASessionGoesOnInTheCoreThatHoldsIt(t *testing.T) {
	held := terminalName("held-session")
	hc := filepath.Join(t.TempDir(), "hc")
	script := "#!/bin/sh\nread -r line\n" +
		"case \"$line\" in *events.subscribe*) exit 1;; esac\n" +
		"if [ -z \"$HC_SESSION\" ] && echo \"$line\" | grep -q '\"" + held + "\"'; then\n" +
		"  printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"address\":\"t1\",\"name\":\"" + held + "\",\"state\":\"live\"}}'\n" +
		"elif echo \"$line\" | grep -q terminal.list; then\n" +
		"  printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"terminals\":[]}}'\n" +
		"else\n" +
		"  printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32000,\"data\":{\"kind\":\"not_found\"},\"message\":\"no terminal\"}}'\n" +
		"fi\n"
	if err := os.WriteFile(hc, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HC_SESSION", "")
	said := Said{Apart: true, Herdr: hc, HerdrSession: "9.9.9", Held: []herdr.Core{{HC: hc}}}

	said.Session = "held-session"
	core, err := said.coreOf(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if core != (herdr.Core{HC: hc}) {
		t.Errorf("a session the core before holds goes on in %+v", core)
	}

	said.Session = "new-session"
	if core, err = said.coreOf(context.Background()); err != nil {
		t.Fatal(err)
	}
	if core != (herdr.Core{HC: hc, Session: "9.9.9"}) {
		t.Errorf("a new session starts in %+v", core)
	}
}
