package server

// What names a person is a fixture before it leaves the node (fixtures.go).
// Tim: the Node Agent reads fixtures, a body is written back, a push is marked.
// Spike: a USER reads the answer as it is; a scanner that did not run hands nothing on.

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/server/auth"
)

// standInScanner is a scanner for a test: the one address it knows becomes
// the first fixture, and it says so.
func standInScanner(ctx context.Context, text string) (string, string, error) {
	real := "someone" + "@" + "gmail.com"
	if !strings.Contains(text, real) {
		return text, "", nil
	}
	return strings.ReplaceAll(text, real, "tim@example.com"), "1 mail address", nil
}

// fixturesServer is a node holding the App on teranos/elements, whose GitHub
// is a stand-in that records what it is asked to write.
func fixturesServer(t *testing.T) (*QNTXServer, *[]string) {
	t.Helper()
	s := githubKnowingServer(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s.authHandler.SetGitHubApp("Iv23li-the-app", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	s.scrubWith = standInScanner

	written := &[]string{}
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		switch {
		case route == "GET /repos/teranos/elements/installation":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "app_slug": "the-app"})
		case route == "POST /app/installations/7/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "ghs_minted", "expires_at": "2099-01-01T00:00:00Z",
				"permissions": map[string]string{"contents": "write", "pull_requests": "write", "statuses": "write"}})
		case strings.HasPrefix(route, "GET /repos/teranos/elements/compare/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ahead", "files": []map[string]any{
				{"filename": "examples/late-table.ts", "status": "added", "patch": "@@ -0,0 +1,2 @@\n+const USERS = [\n+  ['someone" + "@" + "gmail.com'],\n"},
				{"filename": "table.ts", "status": "modified", "patch": "@@ -1 +1 @@\n-a\n+b\n"},
			}})
		case route == "PATCH /repos/teranos/elements/pulls/72", route == "PATCH /repos/teranos/elements/issues/comments/9", route == "POST /repos/teranos/elements/statuses/abc123":
			*written = append(*written, route+" "+string(body))
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "number": 72, "state": "failure", "html_url": "https://github.com/teranos/elements/pull/72"})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Not Found: " + route})
		}
	}))
	t.Cleanup(github.Close)
	s.gitHubService().SetBaseURL(github.URL)
	return s, written
}

func agentAdmission(label string) auth.Admission {
	a := auth.Admitted(auth.LevelRoot)
	a.Grant = &auth.Grant{Label: label, DID: "did:key:z6Mkagent"}
	return a
}

func answerOf(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, StructuredContent: json.RawMessage(`{"mail":"` + text + `"}`)}
}

func spoken(r *mcp.CallToolResult) string { return r.Content[0].(*mcp.TextContent).Text }

// "make sure the model never sees it"
func TestTimTheNodeAgentReadsFixtures(t *testing.T) {
	s, _ := fixturesServer(t)
	real := "someone" + "@" + "gmail.com"

	agent := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel), answerOf(real))
	assert.Equal(t, "tim@example.com", spoken(agent))
	assert.JSONEq(t, `{"mail":"tim@example.com"}`, string(agent.StructuredContent.(json.RawMessage)))

	element := s.fixtured(context.Background(), agentAdmission(auth.ElementAgentLabel+":users"), answerOf(real))
	assert.Equal(t, "tim@example.com", spoken(element))
}

// 6SION: GitHub's answer to a branch read carries a signed commit's payload,
// an address between angle brackets, which JSON writes with an escape before
// it. The scanner reads the answer's strings, so the answer is JSON after it.
func TestTimAnAnswerIsStillJSONWithItsFixtures(t *testing.T) {
	s, _ := fixturesServer(t)
	real := "someone" + "@" + "gmail.com"
	s.scrubWith = func(ctx context.Context, text string) (string, string, error) {
		if strings.Contains(text, `\u003c`) {
			return "", "", errors.New("the scanner was handed the answer's JSON, not its strings")
		}
		return standInScanner(ctx, text)
	}
	body, err := json.Marshal(map[string]any{"answer": map[string]any{"payload": "committer GitHub <" + real + "> 1 +0000\n\ngo.sum", "size": 7}})
	require.NoError(t, err)
	require.Contains(t, string(body), `\u003c`)

	answered := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel),
		&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}, StructuredContent: json.RawMessage(body)})
	require.False(t, answered.IsError, spoken(answered))
	want := `{"answer":{"payload":"committer GitHub <tim@example.com> 1 +0000\n\ngo.sum","size":7}}`
	assert.JSONEq(t, want, spoken(answered))
	assert.JSONEq(t, want, string(answered.StructuredContent.(json.RawMessage)))
	_, err = json.Marshal(answered)
	require.NoError(t, err, "an answer that does not marshal is answered to nobody")
}

// Qodo's review of #1510: a string ending in "\n\x1f" meets the separator
// after it as "\n\x1f\n\x1f\n", and the split cuts at the first one. The
// count still matches, and the strings beside it come back changed.
//
// Qodo's review of #1510 again: refusing such a string refused the whole
// answer, an issue body holding one stray byte included. A string holding
// the separator's middle byte is handed to the scanner apart from the rest, so
// it is scrubbed and handed on, and the strings beside it are as they were.
func TestSpikeAStringHoldingPartOfTheSeparatorIsScrubbedOnItsOwn(t *testing.T) {
	s, _ := fixturesServer(t)
	real := "someone" + "@" + "gmail.com"
	body := `{"a":"x\n\u001f","b":"` + real + `","c":"` + real + `\u001f"}`
	answered := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel),
		&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}})
	require.False(t, answered.IsError, spoken(answered))
	assert.JSONEq(t, `{"a":"x\n\u001f","b":"tim@example.com","c":"tim@example.com\u001f"}`, spoken(answered))
	assert.NotContains(t, spoken(answered), real)
}

// Qodo's review of #1510, a third time: each string holding \x1f started a
// scanner of its own, as many as a hostile answer held. They are handed to it
// together, between a separator whose middle byte none of them holds: one
// scan for the rest, and one for them, however many there are.
func TestSpikeStringsHoldingTheSeparatorsByteAreScannedTogether(t *testing.T) {
	s, _ := fixturesServer(t)
	scans := 0
	s.scrubWith = func(ctx context.Context, text string) (string, string, error) {
		scans++
		return standInScanner(ctx, text)
	}
	real := "someone" + "@" + "gmail.com"
	held := map[string]any{"plain": real}
	want := map[string]any{"plain": "tim@example.com"}
	for i := range 50 {
		key := "k" + strconv.Itoa(i)
		held[key] = real + "\x1f" + strconv.Itoa(i)
		want[key] = "tim@example.com\x1f" + strconv.Itoa(i)
	}
	body, err := json.Marshal(held)
	require.NoError(t, err)
	wanted, err := json.Marshal(want)
	require.NoError(t, err)

	answered := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel),
		&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}})
	require.False(t, answered.IsError, spoken(answered))
	assert.JSONEq(t, string(wanted), spoken(answered))
	assert.Equal(t, 2, scans)
}

// When the strings holding \x1f hold every separator byte there is between
// them, there is no separator left to hand them over together: the answer is
// refused, saying how many held \x1f, and nothing unscrubbed is handed on.
func TestSpikeStringsHoldingEverySeparatorByteAreNotHandedOn(t *testing.T) {
	s, _ := fixturesServer(t)
	real := "someone" + "@" + "gmail.com"
	body := `{"a":"` + real + `\u001f\u001e","b":"\u001f\u001d","c":"\u001f\u001c"}`
	answered := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel),
		&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}})
	assert.True(t, answered.IsError, spoken(answered))
	assert.Contains(t, spoken(answered), "3 strings of the answer hold")
	assert.NotContains(t, spoken(answered), real)
}

// Qodo's review of #1510: an address as a key becomes the fixture, and an
// object that already holds the fixture as a key would keep one of the two.
func TestSpikeTwoKeysThatBecomeOneFixtureAreNotHandedOn(t *testing.T) {
	s, _ := fixturesServer(t)
	real := "someone" + "@" + "gmail.com"
	body := `{"` + real + `":"first","tim@example.com":"second"}`
	answered := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel),
		&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}})
	assert.True(t, answered.IsError, spoken(answered))
	assert.Contains(t, spoken(answered), "tim@example.com")
}

func TestSpikeAUserReadsTheAnswerAsItIs(t *testing.T) {
	s, _ := fixturesServer(t)
	real := "someone" + "@" + "gmail.com"
	user := auth.Admitted(auth.LevelUser)
	assert.Equal(t, real, spoken(s.fixtured(context.Background(), user, answerOf(real))))
	assert.Nil(t, s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel), nil))
}

func TestSpikeAScannerThatDidNotRunHandsNothingOn(t *testing.T) {
	s, _ := fixturesServer(t)
	s.scrubWith = nil
	// No agent of this node has a built ground, so there is no scanner.
	answered := s.fixtured(context.Background(), agentAdmission(auth.NodeAgentLabel), answerOf("anything"))
	assert.True(t, answered.IsError)
	assert.Contains(t, spoken(answered), "could not be made into fixtures")
	assert.Contains(t, spoken(answered), "no scanner")
}

// A ground from before scrub prints nothing to stdout: that is no answer.
func TestSpikeAGroundThatAnswersNothingIsNoScanner(t *testing.T) {
	s, _ := fixturesServer(t)
	s.scrubWith = nil
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "ground"), []byte("#!/bin/sh\ncat >/dev/null\nexit 0\n"), 0o700))
	s.underGround.add(home)
	_, _, err := s.scrub(context.Background(), "a line")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "answered nothing")

	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "ground"), []byte("#!/bin/sh\ncat\necho 'ground scrub: 1 mail address' >&2\n"), 0o700))
	scrubbed, found, err := s.scrub(context.Background(), "a line")
	require.NoError(t, err)
	assert.Equal(t, "a line", scrubbed)
	assert.Equal(t, "1 mail address", found)
}

// 「[Claude] A ground whose sand did not load warns on stderr and scrubs with the floor: the warning names no」
// 「[Claude] one, and a finding beside it is still found.」
func TestASandThatDidNotLoadIsNoFinding(t *testing.T) {
	s, _ := fixturesServer(t)
	s.scrubWith = nil
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o700))
	warns := "echo 'ground: /root/.local/share/ground/sand/libground_sand.so: the sand did not load: Dynamic loading not supported. held: the floor' >&2\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "ground"), []byte("#!/bin/sh\n"+warns+"cat\n"), 0o700))
	s.underGround.add(home)
	scrubbed, found, err := s.scrub(context.Background(), "a line")
	require.NoError(t, err)
	assert.Equal(t, "a line", scrubbed)
	assert.Equal(t, "", found)

	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "ground"), []byte("#!/bin/sh\n"+warns+"cat\necho 'ground scrub: 1 mail address' >&2\n"), 0o700))
	_, found, err = s.scrub(context.Background(), "a line")
	require.NoError(t, err)
	assert.Equal(t, "1 mail address", found)
}

func TestTimAPullRequestsBodyIsWrittenBackAsFixtures(t *testing.T) {
	s, written := fixturesServer(t)
	body := `{"action":"opened","number":72,"pull_request":{"title":"A table on a phone","body":"rows for someone` + "@" + `gmail.com"},"repository":{"full_name":"teranos/elements"}}`
	touched, err := s.fixturesFromGitHub(context.Background(), "pull_request", []byte(body))
	require.NoError(t, err)
	assert.Equal(t, []string{"teranos/elements #72"}, touched)
	require.Len(t, *written, 1)
	assert.Contains(t, (*written)[0], "PATCH /repos/teranos/elements/pulls/72")
	assert.Contains(t, (*written)[0], "rows for tim@example.com")
	assert.NotContains(t, (*written)[0], "gmail")

	where := auth.NamespaceDefault()
	if s.held.KeepsSystem() {
		where = auth.NamespaceSystem
	}
	reading, err := s.held.Read(where)
	require.NoError(t, err)
	lines, err := reading.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{fixturesPredicate}, Limit: ats.EveryRow})
	require.NoError(t, err)
	require.Len(t, lines, 1, "the line is written down")
	assert.Equal(t, "teranos/elements #72", lines[0].Subjects[0])
	assert.Equal(t, "1 mail address", lines[0].Attributes["found"])
}

func TestTimACommentIsWrittenBackAsFixtures(t *testing.T) {
	s, written := fixturesServer(t)
	body := `{"action":"created","issue":{"number":26},"comment":{"id":9,"body":"mail someone` + "@" + `gmail.com"},"repository":{"full_name":"teranos/elements"}}`
	touched, err := s.fixturesFromGitHub(context.Background(), "issue_comment", []byte(body))
	require.NoError(t, err)
	assert.Equal(t, []string{"teranos/elements #26 comment 9"}, touched)
	require.Len(t, *written, 1)
	assert.Contains(t, (*written)[0], "PATCH /repos/teranos/elements/issues/comments/9")
	assert.Contains(t, (*written)[0], "mail tim@example.com")
}

func TestTimAPushThatAddsALineNamingAPersonIsMarkedFailed(t *testing.T) {
	s, written := fixturesServer(t)
	body := `{"ref":"refs/heads/root/table","before":"000aaa","after":"abc123","repository":{"full_name":"teranos/elements","default_branch":"main"},"commits":[]}`
	touched, err := s.fixturesFromGitHub(context.Background(), "push", []byte(body))
	require.NoError(t, err)
	assert.Equal(t, []string{"teranos/elements@abc123"}, touched)
	require.Len(t, *written, 1)
	assert.Contains(t, (*written)[0], "POST /repos/teranos/elements/statuses/abc123")
	assert.Contains(t, (*written)[0], `"state":"failure"`)
	assert.Contains(t, (*written)[0], `"context":"fixtures"`)
	assert.Contains(t, (*written)[0], "examples/late-table.ts: 1 mail address")
	assert.NotContains(t, (*written)[0], "; table.ts", "a file that adds nothing of the kind is not named")
}

func TestSpikeWordsWithNothingInThemTouchNothing(t *testing.T) {
	s, written := fixturesServer(t)
	body := `{"action":"opened","number":72,"pull_request":{"title":"A table","body":"rows for tim@example.com"},"repository":{"full_name":"teranos/elements"}}`
	touched, err := s.fixturesFromGitHub(context.Background(), "pull_request", []byte(body))
	require.NoError(t, err)
	assert.Empty(t, touched)
	assert.Empty(t, *written)

	touched, err = s.fixturesFromGitHub(context.Background(), "pull_request", []byte(strings.Replace(body, `"opened"`, `"closed"`, 1)))
	require.NoError(t, err)
	assert.Empty(t, touched)
}

func TestAddedLinesAreThePlusLinesAlone(t *testing.T) {
	assert.Equal(t, "b\n", addedLines("--- a\n+++ b\n@@ -1 +1 @@\n-a\n+b\n"))
	assert.Equal(t, "", addedLines(""))
}
