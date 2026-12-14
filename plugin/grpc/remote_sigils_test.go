package grpc

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"google.golang.org/grpc"
)

// 「[Opus 5.5] A Go plugin asks a sigil by its signum and name, carrying the store token of the」
// 「[Opus 5.5] call it answers, and is given the sigil's answer or its no.」
func TestAGoPluginAsksASigilAsTheCallerOfItsCall(t *testing.T) {
	served := services.NewSigilServer("handed")
	var asked struct{ token, signum, name, field string }
	served.SetAsker(func(_ context.Context, storeToken, signum, name string, arrived map[string]any) (json.RawMessage, *protocol.Refusal, error) {
		asked.token, asked.signum, asked.name = storeToken, signum, name
		asked.field, _ = arrived["field"].(string)
		if storeToken == "" {
			return nil, &protocol.Refusal{Why: "not allowed", Says: "not yours to ask"}, nil
		}
		return json.RawMessage(`{"field":"` + asked.field + `"}`), nil, nil
	})
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	protocol.RegisterSigilServiceServer(server, served)
	go server.Serve(listener)
	defer server.Stop()

	sigils, err := SigilsOf(newRemoteConfig("humans", map[string]string{
		"_sigil_endpoint": listener.Addr().String(),
		"_auth_token":     "handed",
	}))
	require.NoError(t, err)
	defer sigils.Close()

	answer, refused, err := sigils.Ask(context.Background(), "the-call", "datapunt", "observe", map[string]any{"field": "name"})
	require.NoError(t, err)
	require.Nil(t, refused)
	assert.JSONEq(t, `{"field":"name"}`, string(answer))
	assert.Equal(t, "the-call", asked.token)
	assert.Equal(t, "datapunt", asked.signum)
	assert.Equal(t, "observe", asked.name)

	_, refused, err = sigils.Ask(context.Background(), "", "datapunt", "observe", map[string]any{"field": "name"})
	require.NoError(t, err)
	require.NotNil(t, refused)
	assert.Equal(t, "not allowed", refused.GetWhy())

	_, err = SigilsOf(newRemoteConfig("humans", map[string]string{"_sigil_not_running": "it did not start"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "it did not start")
}
