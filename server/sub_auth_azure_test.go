package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// 「[Opus 5.6] [auth.provider.azure] puts Azure on the door of a node Microsoft can read the」
// 「[Opus 5.6] keys of. One it cannot read offers no Azure, and says why.」
func TestAzureIsOfferedWhereTheNodesKeysAreRead(t *testing.T) {
	cfg := &appcfg.Config{}
	cfg.Auth.Provider.Azure = appcfg.AzureClientConfig{ClientID: "a-client", TenantID: "11111111-2222-3333-4444-555555555555"}
	h := bareAuthHandler(t)
	h.SetIdentityToken(func(string) (string, error) { return "the-node", nil })

	core, said := observer.New(zapcore.ErrorLevel)
	setOperatorClients(h, cfg, zap.New(core).Sugar())
	assert.Equal(t, []string{"mastodon", "atproto"}, offeredProviders(t, h))
	assert.Equal(t, 1, said.Len())

	h.SetPublicOrigin("https://api.example.com")
	setOperatorClients(h, cfg, zap.New(core).Sugar())
	assert.Equal(t, []string{"mastodon", "atproto", "azure"}, offeredProviders(t, h))
	assert.Equal(t, 1, said.Len())

	cfg.Auth.Provider.Azure = appcfg.AzureClientConfig{}
	setOperatorClients(h, cfg, zap.New(core).Sugar())
	assert.Equal(t, []string{"mastodon", "atproto"}, offeredProviders(t, h))
}

func TestADoorTakesItsOwnAzureClient(t *testing.T) {
	configured := appcfg.ProviderConfig{Azure: appcfg.AzureClientConfig{ClientID: "the-gardens", TenantID: "a-tenant"}}
	assert.Equal(t, map[string]auth.OperatorClient{"azure": {ID: "the-gardens", TenantID: "a-tenant"}},
		doorClients(zap.NewNop().Sugar(), "garden", configured))
}
