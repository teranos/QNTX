// 「[Opus 5.5] Package effort holds the one floor every model this node starts runs at.」
//
// 「[Opus 5.5] The owner, after a ROOT SHAKE answered at am.toml's effort low:」
//
// "No, I just don't want to see effort low ever, it's a serious liability. What it produces is entirely untrustworthy"
package effort

// 「[Opus 5.5] Least is the least effort anything on this node runs at.」
const Least = "medium"

// 「[Fable 5.2, Opus 5.5] The owner, after setting the Node Agent's own session with /effort high:」
//
// "No wonder things felt bad and you stopping so frequently. I put you on high"
//
// 「[Opus 5.5] Node is the effort the Node Agent runs at, in every harness. am.toml does not set it.」
const Node = "high"

// 「[Opus 5.5] below is every level under Least, in Claude Code's --effort and Pi's --thinking.」
var below = map[string]bool{"": true, "off": true, "minimal": true, "low": true}

// 「[Opus 5.5] Floor is the level a turn runs at: one under Least, or none, is Least; one above it stands.」
func Floor(level string) string {
	if below[level] {
		return Least
	}
	return level
}

// 「[Opus 5.5] Low reports whether a level is under Least, for what refuses to set it.」
func Low(level string) bool {
	return level != "" && below[level]
}
