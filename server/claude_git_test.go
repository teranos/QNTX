package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/governance"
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
	// "anything you hold back I cant see or judge": Claude Code does not tell it to push only when asked.
	assert.Contains(t, env, "CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS=1")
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

// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
// What the node's own file says is what the Node Agent is told, as the file
// reads at that turn; a file that cannot be read is said, not passed over.
func TestTheNodeAgentIsToldWhatItsNodesFileSays(t *testing.T) {
	s, _ := runningTheNodeAgent(t, opusLow)
	assert.Equal(t, governance.Say("node-agent", "did", s.nodeAgent.did, "mcp", nodeAgentMCP), s.nodeAgent.isSaidToBe(), "a node that names no file told it something")

	file := filepath.Join(t.TempDir(), "NODE-AGENT.md")
	require.NoError(t, os.WriteFile(file, []byte("Answer in Dutch.\n"), 0o600))
	s.nodeAgent.instructions = file
	assert.Contains(t, s.nodeAgent.isSaidToBe(), "Answer in Dutch.")

	require.NoError(t, os.WriteFile(file, []byte("Answer in Frisian.\n"), 0o600))
	says := s.nodeAgent.isSaidToBe()
	assert.Contains(t, says, "Answer in Frisian.")
	assert.NotContains(t, says, "Answer in Dutch.", "what the file said before is still told")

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

// "Your job is to make sure software on this Machine keeps doing it's job."
//
// 「[Opus 5.5] An agent's git calls the node by the path it was started at, as systemd」
// 「[Opus 5.5] starts it at /usr/local/bin/qntx, while that is the binary that runs: the」
// 「[Opus 5.5] stand a deploy removes is not named.」
func TestAnAgentsGitCallsTheNodeWhereADeployLeavesIt(t *testing.T) {
	dir := t.TempDir()
	stands := filepath.Join(dir, "stands")
	stand := func(commit string) string {
		bin := filepath.Join(stands, commit, "qntx")
		require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0o755))
		require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho "+commit+"\n"), 0o755))
		return bin
	}
	current := func(commit string) {
		link := filepath.Join(stands, "current")
		_ = os.Remove(link)
		require.NoError(t, os.Symlink(commit, link))
	}
	running := stand("98cb3e0ed")
	current("98cb3e0ed")
	started := filepath.Join(dir, "bin", "qntx")
	require.NoError(t, os.MkdirAll(filepath.Dir(started), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(stands, "current", "qntx"), started))

	called := binaryToCall(started, running)
	assert.Equal(t, started, called, "the stand a deploy removes was named")

	stand("9a2e99b7e")
	current("9a2e99b7e")
	require.NoError(t, os.RemoveAll(filepath.Dir(running)))
	out, err := exec.Command(called).Output()
	require.NoError(t, err, "what was named is gone after the deploy")
	assert.Equal(t, "9a2e99b7e\n", string(out), "the node that runs after the deploy is called")
}

// 「[Opus 5.5] Where the path the node was started at is not its binary, or says nothing」
// 「[Opus 5.5] of where it is, the binary is named where it is.」
func TestAnAgentsGitCallsTheBinaryWhereItIsOtherwise(t *testing.T) {
	dir := t.TempDir()
	running := filepath.Join(dir, "qntx")
	other := filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(running, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755))

	assert.Equal(t, running, binaryToCall("qntx", running), "a path from PATH says nothing of where")
	assert.Equal(t, running, binaryToCall(other, running), "another binary")
	assert.Equal(t, running, binaryToCall(filepath.Join(dir, "gone"), running), "a path that is not there")
	assert.Equal(t, running, binaryToCall(running, running))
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
