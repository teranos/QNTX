package server

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// The Node Agent's git (ADR-048, Its git): who its commits are by, and how its
// git comes by what carries a push.

// gitIdentityOf is who an agent's commits are by: the Node Agent of the node
// named, at the address its DID is at the host the node answers on.
func gitIdentityOf(did, nodeName, publicOrigin string) (name, email string) {
	name = "Node Agent"
	if nodeName != "" {
		name = nodeName + " " + name
	}
	host := "localhost"
	if origin, err := url.Parse(publicOrigin); err == nil && origin.Hostname() != "" {
		host = origin.Hostname()
	}
	return name, strings.TrimPrefix(did, "did:key:") + "@" + host
}

// writeGitConfig writes the git configuration the agent's git reads as its
// global one: its identity, and the node as where a credential for GitHub is
// asked. qntx is this node's own binary, and node where it answers.
//
// 「[Opus 5.5] It is kept beside the agent's sessions, its own: an element's agent shares the
// 「[Fable 5.2, Opus 5.5] Node Agent's home, and one gitconfig there had each turn of chat:node point the Node」
// 「[Fable 5.2, Opus 5.5] Agent's git at chat:node's door, which closes on every restart, and author its commits」
// as chat:node (2026-12-11).」
func (a *rootAgent) writeGitConfig(name, email, qntx, node string) (string, error) {
	dir := filepath.Join(a.home, a.sessionDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.Wrapf(err, "could not create %s", dir)
	}
	// git runs a helper that starts with ! through the shell.
	helper := "!" + strconv.Quote(qntx) + " git credential --door --to " + strconv.Quote(node)
	config := "[user]\n" +
		"\tname = " + strconv.Quote(name) + "\n" +
		"\temail = " + strconv.Quote(email) + "\n" +
		"[credential \"https://github.com\"]\n" +
		"\thelper = " + strconv.Quote(helper) + "\n" +
		"\tuseHttpPath = true\n"
	path := filepath.Join(dir, "gitconfig")
	return path, errors.Wrapf(os.WriteFile(path, []byte(config), 0o600), "could not write %s", path)
}

// gitEnvironment is what the agent's process is handed so that its git is its
// own: the configuration above, whose credential helper asks the node at the
// agent's door and presents nothing.
func (s *QNTXServer) gitEnvironment(agent *rootAgent) ([]string, error) {
	qntx, err := os.Executable()
	if err != nil {
		return nil, errors.Wrap(err, "the node does not know where its own binary is, so git has no helper to call")
	}
	origin := ""
	if s.authHandler != nil {
		origin = s.authHandler.PublicOrigin()
	}
	name, email := gitIdentityOf(agent.did, s.deps.cfg.Node.Name, origin)
	if agent.namespace != auth.NamespaceSystem {
		name = agent.namespace + " Agent"
	}
	config, err := agent.writeGitConfig(name, email, qntx, s.reachOf(agent))
	if err != nil {
		return nil, err
	}
	return []string{"GIT_CONFIG_GLOBAL=" + config, gitInstructionsOff}, nil
}

// "I have complained about sessions keeping work back from me by holding back on pushing the PR almost every single time"
//
// 「[Opus 5.5] Claude Code tells every agent, in its Bash tool's git section: "Commit or push only」
// 「[Opus 5.5] when the user asks." An agent whose git is its own pushes its work where ROOT sees it,」
// 「[Opus 5.5] so that section is not told.」
const gitInstructionsOff = "CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS=1"
