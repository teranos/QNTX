package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Fable 5.1, Opus 5.5] forgeMain is what docs/adr of abcd-nl/clean holds on main, by path: stand's main.」
var forgeMain map[string]string

// 「[Fable 5.1, Opus 5.5] codeForgeServer is a node holding the App, whose GitHub is a stand-in: the」
// 「[Fable 5.1, Opus 5.5] App installed on abcd-nl, reaching abcd-nl/clean, whose main holds docs/adr.」
func codeForgeServer(t *testing.T) *QNTXServer {
	t.Helper()
	s := githubKnowingServer(t)
	forgeMain = map[string]string{
		"docs/adr/ADR-001.md":     "# ADR-001\n\nAs main has it.\n",
		"docs/adr/old/ADR-000.md": "# ADR-000\n",
		"docs/adr/diagram.png":    "not a note",
	}
	forged = &forgeRepo{defaultBranch: "main", branches: map[string]map[string]string{"main": forgeMain}}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s.authHandler.SetGitHubApp("Iv23li-the-app", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))

	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented := r.Header.Get("Authorization")
		ownedByTheApp := strings.HasSuffix(r.URL.Path, "/installation") || strings.HasPrefix(r.URL.Path, "/app/")
		give := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case ownedByTheApp && !strings.HasPrefix(presented, "Bearer ey"),
			!ownedByTheApp && presented != "Bearer ghs_minted":
			w.WriteHeader(http.StatusUnauthorized)
			give(map[string]string{"message": "Bad credentials"})
		case r.URL.Path == "/app/installations":
			give([]any{map[string]any{"id": 7, "account": map[string]any{"login": "abcd-nl", "type": "Organization"}}})
		case r.URL.Path == "/repos/abcd-nl/clean/installation":
			give(map[string]any{"id": 7, "app_slug": "the-app"})
		case r.URL.Path == "/app/installations/7/access_tokens":
			w.WriteHeader(http.StatusCreated)
			give(map[string]any{"token": "ghs_minted", "expires_at": "2099-01-01T00:00:00Z"})
		case r.URL.Path == "/installation/repositories":
			give(map[string]any{"total_count": 1, "repositories": []any{map[string]any{"full_name": "abcd-nl/clean"}}})
		case forged.serve(w, r):
		default:
			w.WriteHeader(http.StatusNotFound)
			give(map[string]string{"message": "Not Found"})
		}
	}))
	t.Cleanup(github.Close)
	s.gitHubService().SetBaseURL(github.URL)
	return s
}

func askCodeForge(t *testing.T, s *QNTXServer, sent sigil.Sent) (any, *protocol.Refusal) {
	t.Helper()
	got, refused := s.codeForgeSignum().Answers["propose"](asRoot(), sent)
	if refused == nil {
		holds(t, s.codeForgeSignum(), "propose", got)
	}
	return got, refused
}

// "Can an agent submit a PR via sigil ?"
// 「[Fable 5.1, Opus 5.5] Whoever asks sends the files and holds no credential: the node makes the」
// 「[Fable 5.1, Opus 5.5] branch, commits to it and opens the change, as the App's installation.」
func TestAChangeIsProposedThroughASigil(t *testing.T) {
	s := codeForgeServer(t)
	asked := sigil.Sent{
		"repo":    "github.com/abcd-nl/clean",
		"branch":  "agent-adr-003",
		"title":   "ADR-003",
		"body":    "What the agent wrote.",
		"files":   `{"docs/adr/ADR-003.md": "# ADR-003\n", "docs/adr/ADR-001.md": "# ADR-001\n\nAs the agent has it.\n"}`,
		"removes": `["docs/adr/old/ADR-000.md"]`,
	}

	got, refused := askCodeForge(t, s, asked)
	require.Nil(t, refused, "%v", refused)
	proposed := got.(map[string]any)
	assert.Equal(t, int64(1), proposed["number"])
	assert.Equal(t, "https://github.com/abcd-nl/clean/pull/1", proposed["url"])
	assert.Equal(t, "agent-adr-003", proposed["branch"])
	assert.Equal(t, "main", proposed["into"], "left out, a change is proposed into the default branch")
	assert.Equal(t, []string{"docs/adr/ADR-001.md", "docs/adr/ADR-003.md"}, proposed["committed"])
	assert.Equal(t, []string{"docs/adr/old/ADR-000.md"}, proposed["removed"])

	branch := forged.branches["agent-adr-003"]
	assert.Equal(t, "# ADR-003\n", branch["docs/adr/ADR-003.md"])
	assert.Equal(t, "# ADR-001\n\nAs the agent has it.\n", branch["docs/adr/ADR-001.md"])
	assert.NotContains(t, branch, "docs/adr/old/ADR-000.md")
	assert.Equal(t, "not a note", branch["docs/adr/diagram.png"], "what was not sent is left as the branch has it")
	assert.Equal(t, "# ADR-001\n\nAs main has it.\n", forgeMain["docs/adr/ADR-001.md"], "main is changed by merging, never by proposing")
	require.Len(t, forged.pulls, 1)
	assert.Equal(t, "ADR-003", forged.pulls[0]["title"])
	assert.Equal(t, []string{"agent-adr-003: ADR-003", "agent-adr-003: ADR-003", "agent-adr-003: ADR-003"}, forged.commits,
		"left out, each commit says the title")

	// 「[Fable 5.1, Opus 5.5] Asked again, the branch holds everything as given: nothing is committed」
	// 「[Fable 5.1, Opus 5.5] and the change that is open is the one given back.」
	got, refused = askCodeForge(t, s, asked)
	require.Nil(t, refused, "%v", refused)
	again := got.(map[string]any)
	assert.Equal(t, proposed["url"], again["url"])
	assert.Empty(t, again["committed"])
	assert.Empty(t, again["removed"])
	assert.Len(t, forged.commits, 3)
	assert.Len(t, forged.pulls, 1)
}

// 「[Fable 5.1, Opus 5.5] A change is proposed from a branch of its own: never the branch it is」
// 「[Fable 5.1, Opus 5.5] proposed into, and never the default branch, whatever it is proposed into.」
func TestAChangeIsProposedFromABranchOfItsOwn(t *testing.T) {
	s := codeForgeServer(t)
	forged.branches["release"] = map[string]string{}
	for name, sent := range map[string]sigil.Sent{
		"the default branch":               {"branch": "main"},
		"the branch it is proposed into":   {"branch": "release", "into": "release"},
		"the default, into another branch": {"branch": "main", "into": "release"},
	} {
		sent["repo"], sent["title"], sent["files"] = "github.com/abcd-nl/clean", "x", `{"docs/adr/x.md": "x"}`
		_, refused := askCodeForge(t, s, sent)
		require.NotNil(t, refused, name)
		assert.Equal(t, "branch", refused.GetParam(), name)
	}
	assert.Empty(t, forged.commits)
	assert.Empty(t, forged.pulls)
	assert.Len(t, forged.branches, 2, "a branch was made for a proposal that was refused")
}

// 「[Fable 5.1, Opus 5.5] What does not read is said by the param to change, and the forge is asked」
// 「[Fable 5.1, Opus 5.5] to commit nothing.」
func TestAProposalSaysWhatToChange(t *testing.T) {
	s := codeForgeServer(t)
	for name, c := range map[string]struct {
		sent  sigil.Sent
		param string
	}{
		"files that are not JSON":         {sigil.Sent{"files": `docs/a.md=x`}, "files"},
		"a file's text that is not":       {sigil.Sent{"files": `{"docs/a.md": 1}`}, "files"},
		"a path out of the repository":    {sigil.Sent{"files": `{"../a.md": "x"}`}, "files"},
		"a path from the root":            {sigil.Sent{"files": `{"/etc/a.md": "x"}`}, "files"},
		"git's own":                       {sigil.Sent{"files": `{".git/config": "x"}`}, "files"},
		"nothing to change":               {sigil.Sent{}, "files"},
		"removes that are not a list":     {sigil.Sent{"removes": `docs/a.md`}, "removes"},
		"held and not held":               {sigil.Sent{"files": `{"docs/a.md": "x"}`, "removes": `["docs/a.md"]`}, "removes"},
		"a removal said twice":            {sigil.Sent{"removes": `["docs/adr/old/ADR-000.md", "docs/adr/old/ADR-000.md"]`}, "removes"},
		"no name git takes":               {sigil.Sent{"files": `{"docs/a.md": "x"}`, "branch": "two words"}, "branch"},
		"a forge the node does not reach": {sigil.Sent{"files": `{"docs/a.md": "x"}`, "repo": "gitlab.com/group/sub/project"}, "repo"},
		"a repository with no host":       {sigil.Sent{"files": `{"docs/a.md": "x"}`, "repo": "abcd-nl/clean"}, "repo"},
	} {
		sent := sigil.Sent{"repo": "github.com/abcd-nl/clean", "branch": "agent-x", "title": "x"}
		for param, value := range c.sent {
			sent[param] = value
		}
		_, refused := askCodeForge(t, s, sent)
		require.NotNil(t, refused, name)
		assert.Equal(t, c.param, refused.GetParam(), name)
	}
	assert.Empty(t, forged.commits)
	assert.Len(t, forged.branches, 1, "a branch was made for a proposal that was refused")
}

// 「[Fable 5.1, Opus 5.5] Qodo's review of #1515: GitHub refusing to list a folder is not GitHub having」
// 「[Fable 5.1, Opus 5.5] none. Read as absent, a file the branch holds there was added over, and」
// 「[Fable 5.1, Opus 5.5] GitHub refused it after the files before it were committed.」
func TestAFolderGitHubRefusesToListIsSaidBeforeAnyCommit(t *testing.T) {
	s := codeForgeServer(t)
	forged.refuseList = "docs/adr/old"
	_, refused := askCodeForge(t, s, sigil.Sent{
		"repo": "github.com/abcd-nl/clean", "branch": "agent-old", "title": "x",
		"files": `{"docs/adr/ADR-001.md": "# ADR-001\n", "docs/adr/old/ADR-000.md": "# ADR-000, again\n"}`,
	})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "whether it holds docs/adr/old/ADR-000.md is not known")
	assert.Contains(t, refused.GetSays(), "403")
	assert.Empty(t, forged.commits, "nothing is committed")
	assert.Empty(t, forged.pulls)
}

// 「[Fable 5.1, Opus 5.5] Qodo's review of #1515: GitHub lists a folder to its first 1,000 files. A」
// 「[Fable 5.1, Opus 5.5] file past them was read as absent, added without its blob, and GitHub」
// 「[Fable 5.1, Opus 5.5] refused it as a file that is there.」
func TestAFileGitHubListsItsFolderShortOfIsReplaced(t *testing.T) {
	s := codeForgeServer(t)
	forged.listsAtMost = 1
	got, refused := askCodeForge(t, s, sigil.Sent{
		"repo": "github.com/abcd-nl/clean", "branch": "agent-picture", "title": "x",
		"files": `{"docs/adr/diagram.png": "another picture"}`,
	})
	require.Nil(t, refused, "%v", refused)
	assert.Equal(t, []string{"docs/adr/diagram.png"}, got.(map[string]any)["committed"])
	assert.Equal(t, "another picture", forged.branches["agent-picture"]["docs/adr/diagram.png"])
}

// 「[Fable 5.1, Opus 5.5] Qodo's review of #1515: a proposal that differs in nothing from the branch」
// 「[Fable 5.1, Opus 5.5] it is proposed into made its branch first, then no change could be opened,」
// 「[Fable 5.1, Opus 5.5] and the branch was left behind.」
func TestAProposalThatChangesNothingMakesNoBranch(t *testing.T) {
	s := codeForgeServer(t)
	_, refused := askCodeForge(t, s, sigil.Sent{
		"repo": "github.com/abcd-nl/clean", "branch": "agent-same", "title": "x",
		"files":   `{"docs/adr/ADR-001.md": "# ADR-001\n\nAs main has it.\n"}`,
		"removes": `["docs/adr/gone.md"]`,
	})
	require.NotNil(t, refused)
	assert.Equal(t, "files", refused.GetParam())
	assert.Contains(t, refused.GetSays(), "no branch agent-same was made")
	assert.NotContains(t, forged.branches, "agent-same")
	assert.Empty(t, forged.commits)
	assert.Empty(t, forged.pulls)
}
