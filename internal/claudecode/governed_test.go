package claudecode

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/herdr"
)

// "governance needs to be observable"
//
// 「[Opus 5.6] Each line is one Claude Code 2.1 wrote, on 2026-12-23.」
func TestWhatAHookToldTheAgentIsRead(t *testing.T) {
	for why, c := range map[string]struct {
		line string
		said []HookSaid
	}{
		"added to what the agent reads, in a session": {
			`{"type":"attachment","attachment":{"type":"hook_additional_context","content":["Use the Read tool instead of cat."],"hookName":"PreToolUse:Bash","hookEvent":"PreToolUse"}}`,
			[]HookSaid{{"PreToolUse", "Use the Read tool instead of cat."}},
		},
		"added to what the agent reads, under -p": {
			`{"type":"system","subtype":"hook_response","hook_name":"SessionStart:startup","hook_event":"SessionStart","output":"{\\"hookSpecificOutput\\":{\\"hookEventName\\":\\"SessionStart\\",\\"additionalContext\\":\\"PBT-SAYS-THIS\\"}}\\n"}`,
			[]HookSaid{{"SessionStart", "PBT-SAYS-THIS"}},
		},
		"kept the agent from ending its turn": {
			`{"type":"attachment","attachment":{"type":"hook_blocking_error","hookName":"Stop","hookEvent":"Stop","blockingError":{"blockingError":"not done yet"}}}`,
			[]HookSaid{{"Stop", "not done yet"}},
		},
		"refused a tool call": {
			`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"PreToolUse:Bash hook error: Tests are CI's.","is_error":true,"tool_use_id":"t"}]}}`,
			[]HookSaid{{"PreToolUse", "Tests are CI's."}},
		},
		"a tool that prints the same words is no hook": {
			`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"PreToolUse:Bash hook error: Tests are CI's.","tool_use_id":"t"}]}}`,
			[]HookSaid{},
		},
		"a hook that said nothing": {
			`{"type":"attachment","attachment":{"type":"hook_success","hookName":"Stop","hookEvent":"Stop","content":"","stdout":""}}`,
			nil,
		},
	} {
		var m Message
		require.NoError(t, json.Unmarshal([]byte(c.line), &m), why)
		assert.Equal(t, c.said, HooksSaid(m), why)
	}
}

// 「[Opus 5.6] A session kept open between turns is resumed once what governs its agent is not what it was started under.」
func TestASessionStartedUnderOtherGovernanceIsResumed(t *testing.T) {
	heard, started := &herdr.Status{State: "idle"}, time.UnixMilli(2000)
	under := func(governed string) hcTerminal {
		return hcTerminal{CreatedMS: 3000, Status: heard, Labels: map[string]string{GovernedLabel: governed}}
	}
	assert.False(t, endedToResume(under("one"), "", "one", started, true))
	assert.True(t, endedToResume(under("one"), "", "another", started, true))
	assert.True(t, endedToResume(hcTerminal{CreatedMS: 3000, Status: heard}, "", "one", started, true), "nothing says what it was started under")
	assert.False(t, endedToResume(under("one"), "", "", started, true), "a turn that names none asks nothing of the session")
}
