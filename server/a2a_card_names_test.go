package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/server/auth"
)

// "The Node should state their own name right?"
// 「[Opus 5.5] Asked by anyone, the card the node signs says its name, and the origin a request」
// 「[Opus 5.5] signed for it names, beside its key.」
func TestTheCardSaysTheNodesNameAndTheOriginItIsSignedFor(t *testing.T) {
	namedNode(t)
	srv, _ := pluginServingServer(t, "fake")
	keyedNode(srv)
	table, _, err := auth.OpenTokenTable(qntxtest.CreateTestDB(t), nil)
	require.NoError(t, err)
	h, err := auth.New(nil, "localhost", nil, 8770, 8820, 24, zap.NewNop().Sugar(),
		func(next http.HandlerFunc) http.HandlerFunc { return next },
		table, testUsers(t), false, []string{rootAccount}, nil)
	require.NoError(t, err)
	h.SetPublicOrigin("https://api.q.example")
	srv.authHandler = h

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, httptest.NewRequest(http.MethodGet, agentCardPath, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var card struct {
		Name         string `json:"name"`
		Capabilities struct {
			Extensions []struct {
				URI    string         `json:"uri"`
				Params map[string]any `json:"params"`
			} `json:"extensions"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &card))
	assert.Equal(t, "QNTX", card.Name)
	require.Len(t, card.Capabilities.Extensions, 1)
	node := card.Capabilities.Extensions[0].Params
	assert.Equal(t, srv.nodeDID.DID, node["did"])
	assert.Equal(t, "https://api.q.example", node["origin"])
}
