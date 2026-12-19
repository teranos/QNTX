package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isIn writes, as Claude Code does, which session the process pid is in.
func isIn(t *testing.T, config string, pid int, session string) {
	t.Helper()
	dir := filepath.Join(config, "sessions")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(fmt.Sprintf(`{"pid":%d,"sessionId":%q,"status":"idle"}`, pid, session)), 0o600))
}

// aTurnIn is a turn said in s-1 in herdr-core under home, and its stream.
func aTurnIn(t *testing.T, home, socket string, sent int64) (stream, projects string) {
	t.Helper()
	projects = filepath.Join(home, "claude", "projects", "-work")
	require.NoError(t, os.MkdirAll(projects, 0o700))
	require.NoError(t, os.MkdirAll(turnsDir(home), 0o700))
	stream = newStream(home, "s-1")
	turn := inSession{Socket: socket, Terminal: "qntx-s1", Session: "s-1", Log: filepath.Join(projects, "s-1.jsonl"), Sent: sent, Pid: os.Getpid()}
	first, err := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(stream, append(first, '\n'), 0o600))
	return stream, projects
}

func idleSince(t *testing.T, ms int64) string {
	return standInCore(t, func() map[string]any {
		return map[string]any{"status": map[string]any{"state": "idle"}, "status_ms": ms}
	})
}

func TestASessionClearedGoesOnInTheOneClaudeCodeBeganForIt(t *testing.T) {
	home, sent := t.TempDir(), time.Now().UnixMilli()
	stream, projects := aTurnIn(t, home, idleSince(t, sent+1), sent)
	isIn(t, filepath.Join(home, "claude"), os.Getpid(), "s-2")
	// As q's Claude Code 2.1.322 wrote a /clear down: nothing it printed.
	require.NoError(t, os.WriteFile(filepath.Join(projects, "s-2.jsonl"), []byte(`{"type":"user","sessionId":"s-2","message":{"role":"user","content":"<command-name>/clear</command-name>\n            <command-message>clear</command-message>"}}
{"type":"system","subtype":"local_command","sessionId":"s-2"}
`), 0o600))

	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(ctx, func(Message) {})
	require.NoError(t, err)
	assert.Equal(t, "s-2", answer.WentOn)
	assert.Equal(t, wentOnSays, answer.Text)
	assert.False(t, answer.IsError)
	assert.NoError(t, answer.NotLetGo)
}

func TestWhatIsAnsweredAfterAClearIsReadWhereItIsWritten(t *testing.T) {
	home, sent := t.TempDir(), time.Now().UnixMilli()
	stream, projects := aTurnIn(t, home, idleSince(t, sent+1), sent)
	isIn(t, filepath.Join(home, "claude"), os.Getpid(), "s-2")
	before, after := time.UnixMilli(sent-60_000).UTC().Format(time.RFC3339Nano), time.UnixMilli(sent+500).UTC().Format(time.RFC3339Nano)
	require.NoError(t, os.WriteFile(filepath.Join(projects, "s-2.jsonl"), []byte(
		`{"type":"assistant","timestamp":"`+before+`","message":{"content":[{"type":"text","text":"Said before this turn."}]}}
{"type":"assistant","timestamp":"`+after+`","message":{"content":[{"type":"text","text":"Hi again! What would you like me to do?"}]}}
`), 0o600))

	heard := 0
	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(context.Background(), func(m Message) {
		if m.Type == "assistant" {
			heard++
		}
	})
	require.NoError(t, err)
	assert.Equal(t, "Hi again! What would you like me to do?", answer.Text)
	assert.Equal(t, "s-2", answer.WentOn)
	assert.Equal(t, 1, heard, "what was said in it before the turn is not the turn's")
}

func TestATurnIsReadOnWhereItWasReadBeforeTheNodeStopped(t *testing.T) {
	home, sent := t.TempDir(), time.Now().UnixMilli()
	stream, projects := aTurnIn(t, home, idleSince(t, sent+1), sent)
	isIn(t, filepath.Join(home, "claude"), os.Getpid(), "s-2")
	read := `{"type":"assistant","message":{"content":[{"type":"text","text":"Read already."}]}}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(projects, "s-2.jsonl"), []byte(read+`{"type":"assistant","message":{"content":[{"type":"text","text":"Read by the next node."}]}}`+"\n"), 0o600))
	require.NoError(t, os.WriteFile(stream+".hc", []byte(fmt.Sprintf("%d s-2", len(read))), 0o600))

	heard := 0
	answer, err := Turn{Session: "s-1", Stream: stream}.Follow(context.Background(), func(m Message) {
		if m.Type == "assistant" {
			heard++
		}
	})
	require.NoError(t, err)
	assert.Equal(t, "Read by the next node.", answer.Text)
	assert.Equal(t, 1, heard)
	assert.Equal(t, "s-2", answer.WentOn, "the node that stopped kept no session of it")
}

func TestTheSessionOfAClaudeCodeStartedThroughAnotherProcessIsFound(t *testing.T) {
	config := t.TempDir()
	child := exec.Command("sleep", "30")
	require.NoError(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	isIn(t, config, child.Process.Pid, "s-child")
	isIn(t, config, 2147483646, "s-of-a-process-long-gone")

	got, err := sessionNow(config, os.Getpid())
	require.NoError(t, err)
	assert.Equal(t, "s-child", got)
	got, err = sessionNow(config, child.Process.Pid)
	require.NoError(t, err)
	assert.Equal(t, "s-child", got)
	got, err = sessionNow(t.TempDir(), os.Getpid())
	require.NoError(t, err)
	assert.Empty(t, got, "a Claude Code that wrote none down names none")
}
