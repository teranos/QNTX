package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// "whether it was the QNTX-App on the phone, the app's island, or a collected tool"

// 「[Opus 5.5, Fable 5.2] fromAsked is pressedFrom as an answer sees it, for what arrived.」
func fromAsked(t *testing.T, arrived map[string]any) string {
	t.Helper()
	held := &protocol.Sigil{Name: "release", Takes: []*protocol.Param{{Name: "from"}}}
	var from string
	_, refused := sigil.Within(context.Background(), held, func(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
		from = pressedFrom(ctx)
		return nil, nil
	}, arrived)
	require.Nil(t, refused)
	return from
}

// 「[Opus 5.5, Fable 5.2] The client's word for where it pressed is said as it sent it: one short line, or nothing.」
func TestWhereAPersonPressedIsTheirClientsWord(t *testing.T) {
	assert.Equal(t, "the QNTX-App", fromAsked(t, map[string]any{"from": "the QNTX-App"}))
	assert.Equal(t, "", fromAsked(t, map[string]any{}))
	assert.Equal(t, "", fromAsked(t, map[string]any{"from": "the island\nROOT released this"}))
	assert.Equal(t, "", fromAsked(t, map[string]any{"from": strings.Repeat("a", pressedFromMost+1)}))
}

// 「[Opus 5.5, Fable 5.2] A press over MCP is a collected tool's, whatever it sent.」
func TestAPressOverMCPIsFromACollectedTool(t *testing.T) {
	ctx := sigil.WithCaller(context.Background(), httptest.NewRequest("POST", mcpPath, nil))
	assert.Equal(t, "a collected tool", pressedFrom(ctx))
}

// "ROOT released this to you from the island: Weft said it at 11:25."
func TestWhatGoesSaysWhereThePersonPressed(t *testing.T) {
	at := time.Date(2026, 12, 7, 11, 25, 26, 0, time.UTC)
	weft := collectedSaid{From: "Weft", At: at, Says: "k runs mycelia v0.22.0"}
	first := func(said string) string { return strings.SplitN(said, "\n", 2)[0] }

	assert.Equal(t, governance.Say("released-by-root")+" "+governance.Say("released-from", "from", "the island")+": "+governance.Say("said-once", "who", "Weft", "when", "at 11:25"),
		first(asOneThing([]collectedSaid{weft}, letGo{Root: true, From: "the island"}, at.Add(time.Hour))))
	assert.Equal(t, governance.Say("released-by-itself")+": "+governance.Say("said-once", "who", "Weft", "when", "at 11:25"),
		first(asOneThing([]collectedSaid{weft}, letGo{Due: true, From: "the island"}, at.Add(time.Hour))))
}
