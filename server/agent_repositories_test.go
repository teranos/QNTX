package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.6] aPluginIn is a plugin added from repo, enabled or not, standing in namespace.」
func aPluginIn(t *testing.T, s *QNTXServer, repo, name, namespace string, enabled bool) {
	t.Helper()
	records := s.pluginRecords()
	_, err := records.AddPlugin(rootAccount, repo)
	require.NoError(t, err)
	require.NoError(t, records.ConfigurePlugin(rootAccount, name, map[string]string{grpcplugin.PluginNamespaceKey: namespace}))
	require.NoError(t, records.EnablePlugin(rootAccount, name, enabled))
}

// "Right, so you don’t have access to the right repos?"
//
// 「[Opus 5.6] The agent of a namespace is minted what reads a repository its namespace's plugin was added」
// 「[Opus 5.6] from. Another namespace's, one of a plugin switched off, and one nobody names are refused before」
// 「[Opus 5.6] GitHub is asked, and so is every token acting there that is not the agent.」
func TestANamespacesAgentReadsItsOwnRepositoriesAlone(t *testing.T) {
	s, asked := appHoldingServer(t, "read")
	aPluginIn(t, s, "https://github.com/teranos/QNTX/tree/main/plugins/garden", "garden", "Garden", true)
	aPluginIn(t, s, "https://github.com/teranos/orchard", "orchard", "orchard", true)
	aPluginIn(t, s, "https://github.com/teranos/shed", "shed", "Garden", false)
	s.namespaceAgents.hold("agent:garden", &rootAgent{did: "did:key:gardens", namespace: "garden"})

	asks := func(did, owner, repo string) (int, map[string]any) {
		admitted := auth.Admitted(auth.LevelToken, "garden")
		admitted.Grant = &auth.Grant{DID: did, Level: auth.LevelToken, Namespaces: []string{"garden"}}
		r := httptest.NewRequest(http.MethodPost, githubCredentialPath, strings.NewReader(`{"owner": "`+owner+`", "repo": "`+repo+`"}`))
		answered := httptest.NewRecorder()
		s.HandleGitHubCredential(answered, r.WithContext(auth.WithAdmission(r.Context(), admitted)))
		var said map[string]any
		require.NoError(t, json.Unmarshal(answered.Body.Bytes(), &said), answered.Body.String())
		return answered.Code, said
	}

	for _, refused := range []struct{ why, did, owner, repo string }{
		{"another namespace's", "did:key:gardens", "teranos", "orchard"},
		{"of a plugin switched off", "did:key:gardens", "teranos", "shed"},
		{"of nobody here", "did:key:gardens", "elsewhere", "thing"},
		{"asked for by a token that is no agent", "did:key:visitor", "teranos", "QNTX"},
	} {
		status, said := asks(refused.did, refused.owner, refused.repo)
		assert.Equal(t, http.StatusForbidden, status, refused.why)
		assert.Contains(t, said["error"], refused.owner+"/"+refused.repo, refused.why)
	}
	assert.Empty(t, *asked, "GitHub was asked for a repository that is not the namespace's")

	status, credential := asks("did:key:gardens", "teranos", "QNTX")
	require.Equal(t, http.StatusOK, status, "the node said %v", credential)
	assert.Equal(t, "ghs_minted", credential["password"])
	require.Len(t, *asked, 2)
	assert.JSONEq(t, `{"repositories": ["QNTX"], "permissions": {"contents": "read"}}`, (*asked)[1].Body)

	// 「[Opus 5.6] ROOT's own git is minted one of its own, not the one that only reads.」
	status, _ = gitAsks(t, s, `{"owner": "teranos", "repo": "QNTX"}`)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, *asked, 4)
	assert.JSONEq(t, `{"repositories": ["QNTX"]}`, (*asked)[3].Body)
}

// 「[Opus 5.6] It is told which they are, and its git asks the node at its own door.」
func TestANamespacesAgentIsToldItsRepositories(t *testing.T) {
	s, ran, _ := runningNamespaceAgents(t)
	aPluginIn(t, s, "https://github.com/teranos/greenhouse/tree/main/plugin", "plugin", "garden", true)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden"})
	require.Nil(t, refused)
	_, refused = rootAsks(s, "login", sigil.Sent{"namespace": "garden", "code": "the-code-shown"})
	require.Nil(t, refused)
	underGround(t, filepath.Join(s.agentsDir, "garden", "claude-sonnet-5-5"))
	_, refused = answeredAs(s, "https://example.org/root", auth.LevelRoot, nil, "say", sigil.Sent{"namespace": "garden", "harness": "claude", "says": "what grows?"})
	require.Nil(t, refused)

	run := theRunSaying(t, ran)
	assert.Contains(t, after(ranWith(t, ran, run, "args"), "--append-system-prompt"), "teranos/greenhouse")
	config := ""
	for _, line := range ranWith(t, ran, run, "env") {
		if at, its := strings.CutPrefix(line, "GIT_CONFIG_GLOBAL="); its {
			config = at
		}
	}
	require.NotEmpty(t, config, "the namespace agent was handed no git")
	written, err := os.ReadFile(config)
	require.NoError(t, err)
	assert.Contains(t, string(written), "garden Agent")
	for _, agent := range s.namespaceAgents.all() {
		assert.Contains(t, string(written), agent.door)
	}
}
