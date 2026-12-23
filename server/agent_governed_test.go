package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// "governance needs to be observable"
//
// 「[Opus 5.6] A session says what governs its agent as it is handed it: once, and again when that changed.」
func TestASessionSaysWhatGovernsItsAgent(t *testing.T) {
	s, _ := runningTheNodeAgent(t, opusLow)
	in := &inHarness{file: claudeSessionFile, turn: make(chan struct{}, 1)}
	named := []string{}
	turn := func(is governance) {
		t.Helper()
		caller := httptest.NewRequest(http.MethodPost, "/api/agent/say", nil)
		_, refused := s.sayInHarness(sigil.WithCaller(context.Background(), caller), caller, s.nodeAgent, "how long has the box been up?", aTurn{
			withoutClaude: true, withoutGround: true, keepBeforeRun: true, in: in, called: "Claude Code",
			ready: func(context.Context, string, bool) (bool, *protocol.Refusal) { return false, nil },
			run: func(r turnRun) (proto.Message, error) {
				named = append(named, r.governs(is))
				return &protocol.ClaudeSaid{Answer: "Up 3 days.", Session: r.session}, nil
			},
		})
		require.Nil(t, refused)
	}
	first := governance{told: "You are the garden's agent.", limits: [][2]string{{"permission mode", "dontAsk"}}}
	turn(first)
	turn(first)
	turn(governance{told: "You are the orchard's agent.", limits: first.limits})
	turn(atAnthropic(&rootAgent{element: "am-element", did: "did:key:am"}, "claude-opus-5-5"))
	turn(first)

	assert.Equal(t, named[0], named[1])
	assert.NotEqual(t, named[1], named[2])

	store, err := s.held.WriteWhatTheNodeKnowsOfItself()
	require.NoError(t, err)
	rows, err := store.GetAttestations(ats.AttestationFilter{Predicates: []string{governedPredicate}, TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: 10})
	require.NoError(t, err)
	said := map[string]int{}
	for _, row := range rows {
		read, isTurn := turnOf(row)
		require.True(t, isTurn)
		assert.Equal(t, "governed", read.Speaker)
		said[read.Text]++
	}
	assert.Equal(t, map[string]int{
		"Told by the node:\nYou are the garden's agent.\n\npermission mode: dontAsk\n\npbt: none":  2,
		"Told by the node:\nYou are the orchard's agent.\n\npermission mode: dontAsk\n\npbt: none": 1,
		"Told by the node:\n" + managedIsSaidToBe(&rootAgent{element: "am-element", did: "did:key:am"}) +
			"\n\nallowed tools: agent_toolset_20260401, mcp__qntx__*\nmodel: claude-opus-5-5\n\npbt: none": 1,
	}, said)
}

// 「[Opus 5.6] What governs an agent is said with its pbt whole, each file under its name.」
func TestWhatGovernsAnAgentIsSaidWithItsPbt(t *testing.T) {
	is := governance{told: "You are an agent.", sand: "/sands/1111111/libground_sand.so",
		pbt: map[string]string{"node-b.pbt": "scope { b }", "node-a.pbt": "scope { a }"}}
	assert.Equal(t, "Told by the node:\nYou are an agent.\n\nsand: /sands/1111111/libground_sand.so\n\nnode-a.pbt:\nscope { a }\n\nnode-b.pbt:\nscope { b }", is.said())
}

// 「[Opus 5.6] What a control said to an agent on its turn is in its transcript, in the words the agent was told it.」
func TestWhatPbtSaidOnATurnIsInTheTranscript(t *testing.T) {
	writes := sessionWriter{did: "did:key:zAgent", session: "s-1"}
	rows, err := writes.rowsOf(streamedMessage(t, `{"type":"attachment","attachment":{"type":"hook_additional_context","content":["Look at the garden first."],"hookName":"SessionStart:startup","hookEvent":"SessionStart"}}`), time.Now())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	read, isTurn := turnOf(rows[0])
	require.True(t, isTurn)
	assert.Equal(t, [2]string{"ground", "SessionStart: Look at the garden first."}, [2]string{read.Speaker, read.Text})
}
