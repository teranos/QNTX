package server

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/claudecode"
)

// "governance needs to be observable"
//
// 「[Opus 5.6] governing is all a harness is handed on a turn that governs its agent, taken where it is handed」
// 「[Opus 5.6] over and as it is: what the node's code tells it (isSaidToBe), the pbt its ground holds, and what it may do.」
type governing struct {
	harness string
	// 「[Opus 5.6, Fable 5.2] told is what it is told it is and how it is to act, whole.」
	told string
	// 「[Opus 5.6, Fable 5.2] sand is the compiled pbt it names, none where its ground finds its own.」
	sand string
	pbt  map[string]string
	// 「[Opus 5.6, Fable 5.2] limits is what it may do and how it runs, each as the harness names it.」
	limits [][2]string
}

// 「[Opus 5.6, Fable 5.2] inClaudeCode is what governs a turn said to Claude Code on this machine.」
func inClaudeCode(said claudecode.Said) governing {
	return governing{told: said.System, limits: [][2]string{
		{"permission mode", said.Mode}, {"allowed tools", strings.Join(said.Allow, ", ")}, {"model", said.Model}, {"effort", said.Effort},
	}}
}

// 「[Opus 5.6, Fable 5.2] atAnthropic is what governs a turn an element's agent runs at Anthropic (managedElement).」
func atAnthropic(agent *rootAgent, model string) governing {
	return governing{harness: "Anthropic", told: managedIsSaidToBe(agent), limits: [][2]string{
		{"allowed tools", "agent_toolset_20260401, mcp__" + nodeAgentMCP + "__*"}, {"model", model},
	}}
}

// 「[Opus 5.6, Fable 5.2] governedPredicate is the row of a session that says what governed its agent from there on.」
const governedPredicate = "Governed"

// 「[Opus 5.6, Fable 5.2] said is the whole of it, as a transcript reads it.」
func (g governing) said() string {
	var out strings.Builder
	if g.told == "" {
		out.WriteString("Told by the node: nothing.\n")
	} else {
		out.WriteString("Told by the node:\n" + g.told + "\n")
	}
	for _, limit := range g.limits {
		out.WriteString("\n" + limit[0] + ": " + limit[1])
	}
	if g.sand != "" {
		out.WriteString("\nsand: " + g.sand)
	}
	if len(g.pbt) == 0 {
		out.WriteString("\n\npbt: none\n")
		return out.String()
	}
	names := make([]string, 0, len(g.pbt))
	for name := range g.pbt {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		out.WriteString("\n\n" + name + ":\n" + g.pbt[name])
	}
	return out.String()
}

// 「[Opus 5.6, Fable 5.2] digest names it: two turns under the same are governed the same.」
func (g governing) digest() string {
	sum := sha256.Sum256([]byte(g.harness + "\x00" + g.said()))
	return hex.EncodeToString(sum[:])
}

// 「[Opus 5.6] governedInSession writes down in the agent's session what governs it, where that is not what the」
// 「[Opus 5.6] session said last: a transcript says it once, and again when it changed.」
func (s *QNTXServer) governedInSession(agent *rootAgent, file, session string, is governing, writes sessionWriter, write func([]*types.As, error), unwritten func() string) {
	kept, now := file+".governed", session+" "+is.digest()
	if held, err := os.ReadFile(filepath.Join(agent.home, kept)); err == nil && strings.TrimSpace(string(held)) == now {
		return
	}
	row, err := writes.row(governedPredicate, time.Now(), map[string]any{"harness": is.harness, "governed": is.said(), "digest": is.digest()})
	write([]*types.As{row}, err)
	// 「[Opus 5.6] Not known to be written, it is said again on the next turn.」
	if unwritten() != "" {
		return
	}
	if err := agent.keepIn(kept, now); err != nil {
		s.logger.Errorw("What governs an agent was written down, and that it was is not kept", "agent", agent.did, "session", session, "error", err)
	}
}
