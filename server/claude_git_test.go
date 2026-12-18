package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/server/sigil"
)

// gitSays is what git reads of one key from the global config it is pointed at.
func gitSays(t *testing.T, config, key string) string {
	t.Helper()
	cmd := exec.Command("git", "config", "--global", "--get", key)
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+config)
	out, err := cmd.Output()
	require.NoError(t, err, "git reads no %s from %s", key, config)
	return strings.TrimSpace(string(out))
}

// "another thing i want it to have is its own git user so it can develop and create branches and so on."
func TestTheNodeAgentHasAGitUserOfItsOwn(t *testing.T) {
	s, ran := runningTheNodeAgent(t, opusLow)
	_, refused := saying(s, sigil.Sent{"says": "do you have git?"})
	require.Nil(t, refused)

	config := filepath.Join(s.nodeAgent.home, "gitconfig")
	env := ranWith(t, ran, "0", "env")
	assert.Contains(t, env, "GIT_CONFIG_GLOBAL="+config)
	// What its git asks the node, it asks as itself, at its door, presenting nothing.
	for _, line := range env {
		assert.False(t, strings.HasPrefix(line, "QNTX_TOKEN="), "its git was handed a token: %s", line)
	}

	// Its author is itself: its DID, at the node it is the agent of.
	assert.Equal(t, "Node Agent", gitSays(t, config, "user.name"))
	key, isKey := strings.CutPrefix(s.nodeAgent.did, "did:key:")
	require.True(t, isKey)
	assert.Equal(t, key+"@localhost", gitSays(t, config, "user.email"))

	// It holds no token: its git asks the node when it pushes.
	helper := gitSays(t, config, "credential.https://github.com.helper")
	assert.Contains(t, helper, "git credential")
	assert.Contains(t, helper, "http://127.0.0.1:8770")
	assert.Equal(t, "true", gitSays(t, config, "credential.https://github.com.useHttpPath"))
}

// On the box it was not told how its git works, asked for a credential as a
// tool and carried the token by hand. It is told: its git asks the node, a
// credential is never its to handle, and GitHub's API is one tool.
func TestTheNodeAgentIsToldHowItsGitWorks(t *testing.T) {
	s, _ := runningTheNodeAgent(t, opusLow)
	told := s.nodeAgent.isSaidToBe()
	assert.Contains(t, told, "your git asks the node")
	assert.Contains(t, told, "Never ask for, read, print or store a GitHub credential")
	assert.Contains(t, told, "github_ask")
}

// "「[Opus 5.5] I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN」"
// 「[Opus 5.5] What the node's own file says is what the Node Agent is told, as the file」
// 「[Opus 5.5] reads at that turn; a file that cannot be read is said, not passed over.」
func TestTheNodeAgentIsToldWhatItsNodesFileSays(t *testing.T) {
	s, _ := runningTheNodeAgent(t, opusLow)
	assert.NotContains(t, s.nodeAgent.isSaidToBe(), "What this node tells you", "a node that names no file told it something")

	file := filepath.Join(t.TempDir(), "NODE-AGENT.md")
	require.NoError(t, os.WriteFile(file, []byte("Answer in Dutch.\n"), 0o600))
	s.nodeAgent.instructions = file
	assert.Contains(t, s.nodeAgent.isSaidToBe(), "Answer in Dutch.")

	require.NoError(t, os.WriteFile(file, []byte("Answer in Frisian.\n"), 0o600))
	told := s.nodeAgent.isSaidToBe()
	assert.Contains(t, told, "Answer in Frisian.")
	assert.NotContains(t, told, "Answer in Dutch.", "what the file said before is still told")

	require.NoError(t, os.Remove(file))
	assert.Contains(t, s.nodeAgent.isSaidToBe(), "could not be read")
}

// git itself, reading the configuration the node writes, runs the helper it
// names with the node's address, says which repository it is reaching, and
// takes what the helper hands back.
func TestGitAsksTheHelperTheNodeConfigured(t *testing.T) {
	dir := t.TempDir()
	// A stand-in for the node's own binary, in a directory with a space in it.
	bin := filepath.Join(dir, "the node", "qntx")
	require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0o755))
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"+
		"printf '%s\\n' \"$@\" > '"+dir+"/args'\n"+
		"cat > '"+dir+"/asked'\n"+
		"printf 'username=x-access-token\\npassword=ghs_minted\\n'\n"), 0o755))

	agent := &rootAgent{home: filepath.Join(dir, "home")}
	config, err := agent.writeGitConfig("QNTX Node Agent", "z6MkAgent@localhost", bin, "http://127.0.0.1:8770")
	require.NoError(t, err)

	fill := exec.Command("git", "credential", "fill")
	fill.Env = append(fill.Environ(), "GIT_CONFIG_GLOBAL="+config, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	fill.Stdin = strings.NewReader("url=https://github.com/teranos/QNTX.git\n\n")
	filled, err := fill.CombinedOutput()
	require.NoError(t, err, "git said: %s", filled)
	assert.Contains(t, string(filled), "password=ghs_minted")

	args, err := os.ReadFile(filepath.Join(dir, "args"))
	require.NoError(t, err)
	assert.Equal(t, "git\ncredential\n--door\n--to\nhttp://127.0.0.1:8770\nget\n", string(args))
	asked, err := os.ReadFile(filepath.Join(dir, "asked"))
	require.NoError(t, err)
	assert.Contains(t, string(asked), "host=github.com\n")
	assert.Contains(t, string(asked), "path=teranos/QNTX.git\n")
}

// 「[Opus 5.5] An element's agent shares the Node Agent's home, and keeps a git of its own
// there: writing its door and its name leaves the Node Agent's as they were.」
func TestAnElementsGitIsNotTheNodeAgents(t *testing.T) {
	home := t.TempDir()
	node := &rootAgent{home: home}
	element := &rootAgent{home: home, sessionDir: filepath.Join(elementsDir, elementKey("chat:node"))}

	nodeConfig, err := node.writeGitConfig("QNTX Node Agent", "z6MkNode@localhost", "/bin/qntx", "http://127.0.0.1:42259")
	require.NoError(t, err)
	elementConfig, err := element.writeGitConfig("QNTX Node Agent", "z6MkElement@localhost", "/bin/qntx", "http://127.0.0.1:38709")
	require.NoError(t, err)

	assert.NotEqual(t, nodeConfig, elementConfig)
	kept, err := os.ReadFile(nodeConfig)
	require.NoError(t, err)
	assert.Contains(t, string(kept), "127.0.0.1:42259")
	assert.Contains(t, string(kept), "z6MkNode@localhost")
	assert.NotContains(t, string(kept), "z6MkElement")
}

// The address is its DID at the host the node answers on, and its name says
// which node's Node Agent it is when the node has a name.
func TestAnAgentsGitIdentityIsItsDIDAtItsNode(t *testing.T) {
	name, email := gitIdentityOf("did:key:z6MkAgent", "QNTX", "https://api.example.org")
	assert.Equal(t, "QNTX Node Agent", name)
	assert.Equal(t, "z6MkAgent@api.example.org", email)

	name, email = gitIdentityOf("did:key:z6MkAgent", "", "")
	assert.Equal(t, "Node Agent", name)
	assert.Equal(t, "z6MkAgent@localhost", email)
}
