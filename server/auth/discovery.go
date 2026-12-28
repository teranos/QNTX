package auth

import (
	"net/http"

	"github.com/golang-jwt/jwt/v5"

	"github.com/teranos/QNTX/internal/governance"
)

// Discovery documents: two JSON files at fixed paths that a client reads
// before it sends anybody anywhere. They are how a client that has never
// seen this node finds its doors without being configured by hand. Both say
// only what the branch already built; nothing here is a second source of
// what the node serves.

// authorizationServerPath is RFC 8414's path for the authorization server's
// metadata, at the root because the issuer has no path (§3).
const authorizationServerPath = "/.well-known/oauth-authorization-server"

// protectedResourcePath is RFC 9728's path for the resource's metadata: this
// node, and which authorization server issues tokens for it, which is this
// node.
const protectedResourcePath = "/.well-known/oauth-protected-resource"

// authorizationServerMetadata is RFC 8414 §2, the members this node has an
// answer for.
type authorizationServerMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	IntrospectionEndpoint             string   `json:"introspection_endpoint"`
	DeviceAuthorizationEndpoint       string   `json:"device_authorization_endpoint"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	// A node signs its assertion with its did:key, which is ed25519.
	TokenEndpointAuthSigningAlgValuesSupported []string `json:"token_endpoint_auth_signing_alg_values_supported"`
	// DID is the did:key this node signs as: what a peer checks the person it
	// carries against.
	DID string `json:"did,omitempty"`
}

// protectedResourceMetadata is RFC 9728 §2, the members this node has an
// answer for.
type protectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
}

// handleAuthorizationServerMetadata is where a client finds the doors. The
// issuer is the node's public origin; the authorize and token endpoints are
// the ones under it; a code is the one response, exchanged with S256 PKCE by
// a client presenting its secret as Basic auth or in the form. The same
// secret at the same endpoint is also a client asking for a token on its
// own behalf (client_credentials, RFC 6749 §4.4), with no person in it.
//
// Every grant this node serves is named. A client reads this to learn what
// the node does, so a grant left out of it is one nothing will ever ask for.
func (h *Handler) handleAuthorizationServerMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	issuer := h.publicOrigin()
	// A node with no key of its own signs for nobody, and says no DID.
	did, _ := h.ownDID()
	h.writeJSON(w, http.StatusOK, authorizationServerMetadata{
		DID:                               did,
		Issuer:                            issuer,
		AuthorizationEndpoint:             issuer + authorizePath,
		TokenEndpoint:                     issuer + tokenPath,
		IntrospectionEndpoint:             issuer + introspectPath,
		DeviceAuthorizationEndpoint:       issuer + deviceAuthorizationPath,
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token", "client_credentials", deviceCodeGrant},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_basic", "client_secret_post", "private_key_jwt"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		TokenEndpointAuthSigningAlgValuesSupported: []string{jwt.SigningMethodEdDSA.Alg()},
	})
}

// handleProtectedResourceMetadata is where a client that hit this node finds
// who issues tokens for it: the primary, when this node names one
// (nodes.primary), else this node. A bearer is presented in the header.
//
// "BUT I WANT LAYE TO OWN IT, LAYE IS SUPPOSED TO FALL DOWN LESS EASILY THAN QNTX"
func (h *Handler) handleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	origin := h.publicOrigin()
	issuer := origin
	if primary := h.Primary(); primary != "" {
		issuer = primary
	}
	h.writeJSON(w, http.StatusOK, protectedResourceMetadata{
		Resource:               origin,
		AuthorizationServers:   []string{issuer},
		BearerMethodsSupported: []string{"header"},
	})
}
