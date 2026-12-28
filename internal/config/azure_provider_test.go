package config

import (
	"strings"
	"testing"
)

func TestAzureProviderLoads(t *testing.T) {
	cfg, err := LoadFromFile(writeConfig(t, `
[auth.provider.azure]
client_id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
tenant_id = "11111111-2222-3333-4444-555555555555"
`))
	if err != nil {
		t.Fatalf("LoadFromFile = %v", err)
	}
	azure := cfg.Auth.Provider.Azure
	if azure.ClientID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || azure.TenantID != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("azure = %+v", azure)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate = %v, want nil", err)
	}
}

// 「[Opus 5.6] What cannot sign one tenant in is refused where am.toml is read, at the node」
// 「[Opus 5.6] and at a door, and the refusal names where it stands.」
func TestAzureWithoutOneTenantRejected(t *testing.T) {
	for what, body := range map[string]string{
		"no tenant": `client_id = "a-client"`,
		"no client": `tenant_id = "11111111-2222-3333-4444-555555555555"`,
		"every tenant": `client_id = "a-client"
tenant_id = "common"`,
		"not as Microsoft writes it": `client_id = "a-client"
tenant_id = "AAAAAAAA-2222-3333-4444-555555555555"`,
	} {
		for at, head := range map[string]string{
			"auth.provider.azure":             "[auth.provider.azure]\n",
			"auth.door.garden.provider.azure": "[auth.door.garden]\nrp_id = \"garden.test\"\norigins = [\"https://garden.test\"]\n[auth.door.garden.provider.azure]\n",
		} {
			cfg, err := LoadFromFile(writeConfig(t, head+body+"\n"))
			if err != nil {
				t.Fatalf("%s: LoadFromFile = %v", what, err)
			}
			err = cfg.Validate()
			if err == nil {
				t.Errorf("%s at %s: Validate = nil", what, at)
				continue
			}
			if !strings.Contains(err.Error(), at) {
				t.Errorf("%s: the refusal does not name %s: %v", what, at, err)
			}
		}
	}
}
