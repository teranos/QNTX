package services

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
)

// 「[Opus 5.5] A plugin asks a sigil the node serves with the token the node handed it, and is」
// 「[Opus 5.5] given the sigil's answer or its no.」
func TestAPluginAsksASigilTheNodeServes(t *testing.T) {
	s := NewSigilServer("handed")

	_, err := s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "handed", Signum: "datapunt", Sigil: "observe"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not finished starting")

	s.SetAsker(func(_ context.Context, _, signum, name string, arrived map[string]any) (json.RawMessage, *protocol.Refusal, error) {
		if name != "observe" {
			return nil, &protocol.Refusal{Why: "not found", Says: "no " + name}, nil
		}
		return json.RawMessage(`{"of":"` + signum + `","field":"` + arrived["field"].(string) + `"}`), nil, nil
	})

	_, err = s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "other", Signum: "datapunt", Sigil: "observe"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid authentication token")

	said, err := s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "handed", Signum: "datapunt", Sigil: "observe", Arrived: `{"field":"name"}`})
	require.NoError(t, err)
	assert.JSONEq(t, `{"of":"datapunt","field":"name"}`, said.GetAnswer())

	said, err = s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "handed", Signum: "datapunt", Sigil: "read"})
	require.NoError(t, err)
	assert.Equal(t, "not found", said.GetRefused().GetWhy())
}

// 「[Opus 5.5] A token the node minted for a plugin asks too.」
func TestAMintedTokenAsksASigil(t *testing.T) {
	s := NewSigilServer("handed")
	s.SetPluginNames(func(token string) (string, bool) { return "humans", token == "minted" })
	s.SetAsker(func(context.Context, string, string, string, map[string]any) (json.RawMessage, *protocol.Refusal, error) {
		return json.RawMessage(`{}`), nil, nil
	})
	_, err := s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "minted", Signum: "datapunt", Sigil: "observe"})
	require.NoError(t, err)
}

// 「[Opus 5.5] A number a plugin sends keeps its digits: 9007199254740993 is not rounded.」
func TestANumberAPluginSendsKeepsItsDigits(t *testing.T) {
	s := NewSigilServer("handed")
	var revision any
	s.SetAsker(func(_ context.Context, _, _, _ string, arrived map[string]any) (json.RawMessage, *protocol.Refusal, error) {
		revision = arrived["revision"]
		return json.RawMessage(`{}`), nil, nil
	})
	_, err := s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "handed", Signum: "vectors", Sigil: "add", Arrived: `{"revision":9007199254740993}`})
	require.NoError(t, err)
	assert.Equal(t, json.Number("9007199254740993"), revision)
}

// 「[Opus 5.5] The sigil call a plugin is answering is handed on with what it asks, so the node」
// 「[Opus 5.5] asks as that call's caller.」
func TestTheCallAPluginAnswersIsHandedOn(t *testing.T) {
	s := NewSigilServer("handed")
	var within string
	s.SetAsker(func(_ context.Context, storeToken, _, _ string, _ map[string]any) (json.RawMessage, *protocol.Refusal, error) {
		within = storeToken
		return json.RawMessage(`{}`), nil, nil
	})
	_, err := s.Ask(context.Background(), &protocol.AskSigilRequest{AuthToken: "handed", StoreToken: "the-call", Signum: "humans", Sigil: "unread"})
	require.NoError(t, err)
	assert.Equal(t, "the-call", within)
}
