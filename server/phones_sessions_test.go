package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/server/auth"
)

// aCoreWithASessionWaiting stands in for herdr-core holding one agent's
// session that waits on a person, and keeps what is typed into it.
func aCoreWithASessionWaiting(t *testing.T) (typed func() [][]string) {
	t.Helper()
	state, err := os.MkdirTemp("/tmp", "hc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	t.Setenv("XDG_STATE_HOME", state)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	socket := herdr.Socket(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(socket), 0o700))
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	var mu sync.Mutex
	keys := [][]string{}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			var call struct {
				Method string `json:"method"`
				Params struct {
					Keys []string `json:"keys"`
				} `json:"params"`
			}
			_ = json.Unmarshal(line, &call)
			var result any = map[string]any{}
			switch call.Method {
			case "terminal.list":
				result = map[string]any{"terminals": []map[string]any{
					{"name": "qntx-s1", "state": "live", "labels": map[string]string{"qntx-session": "s-1"},
						"status": map[string]any{"state": "blocked", "kind": "permission", "msg": "Bash wants to run git push"}, "status_ms": 1000},
					{"name": "a-shell", "state": "live", "status": map[string]any{"state": "blocked"}, "status_ms": 1000},
				}}
			case "terminal.keys":
				mu.Lock()
				keys = append(keys, call.Params.Keys)
				mu.Unlock()
			}
			answer, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
			_, _ = conn.Write(append(answer, '\n'))
			_ = conn.Close()
		}
	}()
	return func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		return append([][]string{}, keys...)
	}
}

func pressSession(s *QNTXServer, ctx context.Context, terminal, since, option string) (int, map[string]any) {
	body := `{"terminal":"` + terminal + `","since":"` + since + `","option":"` + option + `"}`
	r := httptest.NewRequest(http.MethodPost, sessionsAnswerPath, strings.NewReader(body)).WithContext(ctx)
	w := httptest.NewRecorder()
	s.HandleSessionAnswer(w, r)
	var answered map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &answered)
	return w.Code, answered
}

func TestOnlyAnAgentsSessionThatWaitsIsShown(t *testing.T) {
	aCoreWithASessionWaiting(t)
	s, _ := approvingServer(t)
	s.herdrCore = &harnessHeld{}

	blocked, err := s.sessionsBlocked(context.Background())
	require.NoError(t, err)
	require.Len(t, blocked, 1)
	shown := sessionShown(blocked[0])
	assert.Equal(t, "permission: Bash wants to run git push", shown.Preview)
	require.Len(t, shown.Presses, 2)
	assert.Equal(t, "approve", shown.Presses[0].Does)
	assert.Equal(t, "cancel", shown.Presses[1].Does)
}

func TestAPressOnAWaitingSessionIsTypedIntoIt(t *testing.T) {
	typed := aCoreWithASessionWaiting(t)
	s, _ := approvingServer(t)
	s.herdrCore = &harnessHeld{}

	// The human at ROOT only: an agent is refused however ROOT it is.
	agent := auth.Admitted(auth.LevelRoot, "garden")
	agent.Identity = rootAccount
	agent.Grant = &auth.Grant{Label: "Node Agent", DID: "did:key:z6Mkagent", MintedBy: rootAccount}
	status, _ := pressSession(s, auth.WithAdmission(context.Background(), agent), "qntx-s1", "1000", "allow")
	assert.Equal(t, http.StatusForbidden, status)

	// What it waited for when the press was shown is what it is pressed for.
	status, _ = pressSession(s, asRoot(), "qntx-s1", "999", "allow")
	assert.Equal(t, http.StatusConflict, status)
	status, _ = pressSession(s, asRoot(), "qntx-s1", "1000", "yes")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Empty(t, typed())

	status, answered := pressSession(s, asRoot(), "qntx-s1", "1000", "allow")
	assert.Equal(t, http.StatusOK, status, "%v", answered)
	status, _ = pressSession(s, asRoot(), "qntx-s1", "1000", "deny")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, [][]string{{"enter"}, {"esc"}}, typed())
}
