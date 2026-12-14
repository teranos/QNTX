package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/server/auth"
)

// aCoreWithASessionWaiting stands in for herdr-core holding one agent's
// session that waits on a person, and keeps what is typed into it.
func aCoreWithASessionWaiting(t *testing.T) (held *harnessHeld, typed func() [][]string) {
	t.Helper()
	dir := t.TempDir()
	listed, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"terminals": []map[string]any{
		{"name": "qntx-s1", "state": "live", "labels": map[string]string{"qntx-session": "s-1"},
			"status": map[string]any{"state": "blocked", "kind": "permission", "msg": "Bash wants to run git push"}, "status_ms": 1000},
		{"name": "a-shell", "state": "live", "status": map[string]any{"state": "blocked"}, "status_ms": 1000},
	}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "listed"), append(listed, '\n'), 0o600))
	// 「[Fable 5.2] The node asks through `hc connect`: a line in, a line out.」
	hc := filepath.Join(dir, "hc")
	script := "#!/bin/sh\n[ \"$1\" = connect ] || exit 2\nread -r line\nprintf '%s\\n' \"$line\" >> '" + dir + "/asked'\n" +
		"case \"$line\" in\n*terminal.list*) cat '" + dir + "/listed' ;;\n*) echo '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}' ;;\nesac\n"
	require.NoError(t, os.WriteFile(hc, []byte(script), 0o700))
	fetched := make(chan struct{})
	close(fetched)
	return &harnessHeld{name: "herdr-core", path: hc, fetched: fetched}, func() [][]string {
		keys := [][]string{}
		asked, err := os.ReadFile(filepath.Join(dir, "asked"))
		if err != nil {
			return keys
		}
		for _, line := range strings.Split(strings.TrimSpace(string(asked)), "\n") {
			var call struct {
				Method string `json:"method"`
				Params struct {
					Keys []string `json:"keys"`
				} `json:"params"`
			}
			if json.Unmarshal([]byte(line), &call) == nil && call.Method == "terminal.keys" {
				keys = append(keys, call.Params.Keys)
			}
		}
		return keys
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
	held, _ := aCoreWithASessionWaiting(t)
	s, _ := approvingServer(t)
	s.herdrCore = held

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
	held, typed := aCoreWithASessionWaiting(t)
	s, _ := approvingServer(t)
	s.herdrCore = held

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
