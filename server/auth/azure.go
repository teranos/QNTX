package auth

// "and i could have my azure as another root identity"
//
// 「[Opus 5.6] Azure: a client the operator registered in one tenant, spent for one account」
// 「[Opus 5.6] in it. The client has no secret: it trusts this node's issuer, and the node」
// 「[Opus 5.6] says who it is with an identity token of its own.」
//
// 「[Opus 5.6] https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-auth-code-flow」
// 「[Opus 5.6] https://learn.microsoft.com/en-us/entra/workload-id/workload-identity-federation-create-trust」

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] azureIdentityPrefix qualifies the account in auth.root_identities, for the」
// 「[Opus 5.6] reason googleIdentityPrefix does: a tenant and an object id are two bare GUIDs.」
const azureIdentityPrefix = "azure:"

// 「[Opus 5.6] azureAuthHost is where the person consents. Which tenant they consent in is」
// 「[Opus 5.6] the operator's, so the ceremony asks for neither.」
const azureAuthHost = "login.microsoftonline.com"

// 「[Opus 5.6] azureAudience is who the node's identity token is for when Azure trades it.」
const azureAudience = "api://AzureADTokenExchange"

// 「[Opus 5.6] azureClockLeeway is how far this node's clock may stand from Microsoft's: a」
// 「[Opus 5.6] token's nbf is the second it was issued, so a clock one second behind refuses it.」
const azureClockLeeway = time.Minute

// 「[Opus 5.6] azureAuthority is what the token and the keys are asked of. A var for the」
// 「[Opus 5.6] reason providerDialControl is one: the test binary points it at httptest.」
var azureAuthority = "https://" + azureAuthHost

// 「[Opus 5.6] azureIssuer is what the identity token's iss must say: this tenant, and no」
// 「[Opus 5.6] other that Microsoft signs for.」
func azureIssuer(tenant string) string {
	return "https://" + azureAuthHost + "/" + tenant + "/v2.0"
}

// 「[Opus 5.6] azureProvider binds a configured client into a provider, the way」
// 「[Opus 5.6] googleProvider does. proves is the node saying who it is to an audience.」
func azureProvider(client OperatorClient, proves func(audience string) (string, error)) provider {
	return provider{
		ID:          "azure",
		Label:       "Azure",
		Kind:        kindRedirect,
		HostDefault: azureAuthHost,
		authorize: func(_ context.Context, host, redirectURI string) (string, providerState, error) {
			nonce, err := randomTicket()
			if err != nil {
				return "", providerState{}, errors.Wrap(err, "failed to mint a nonce for the Azure ceremony")
			}
			verifier, err := randomTicket()
			if err != nil {
				return "", providerState{}, errors.Wrap(err, "failed to mint a PKCE verifier for the Azure ceremony")
			}
			challenge := sha256.Sum256([]byte(verifier))
			authorize := "https://" + host + "/" + client.TenantID + "/oauth2/v2.0/authorize" +
				"?client_id=" + urlEncode(client.ID) +
				"&redirect_uri=" + urlEncode(redirectURI) +
				"&response_type=code" +
				"&response_mode=query" +
				// 「[Opus 5.6] Microsoft puts the oid in the token only when profile is asked for.」
				"&scope=" + urlEncode("openid email profile") +
				"&nonce=" + urlEncode(nonce) +
				"&code_challenge=" + base64.RawURLEncoding.EncodeToString(challenge[:]) +
				"&code_challenge_method=S256"
			return authorize, providerState{
				Host:     host,
				ClientID: client.ID,
				TenantID: client.TenantID,
				Nonce:    nonce,
				Verifier: verifier,
			}, nil
		},
		exchange: func(ctx context.Context, st providerState, code, redirectURI string) (account, error) {
			assertion, err := proves(azureAudience)
			if err != nil {
				return account{}, errors.Wrap(err, "this node could not say who it is to Azure")
			}
			return azureExchange(ctx, st, assertion, code, redirectURI)
		},
	}
}

// 「[Opus 5.6] azureIdentity is what the identity token says, read only after the token」
// 「[Opus 5.6] has been verified.」
type azureIdentity struct {
	jwt.RegisteredClaims
	Nonce    string `json:"nonce"`
	ObjectID string `json:"oid"`
	TenantID string `json:"tid"`
	Name     string `json:"name"`
	Username string `json:"preferred_username"`
}

func azureExchange(ctx context.Context, st providerState, assertion, code, redirectURI string) (account, error) {
	tokenURL := azureAuthority + "/" + st.TenantID + "/oauth2/v2.0/token"
	form := strings.NewReader("grant_type=authorization_code" +
		"&client_id=" + urlEncode(st.ClientID) +
		"&client_assertion_type=" + urlEncode("urn:ietf:params:oauth:client-assertion-type:jwt-bearer") +
		"&client_assertion=" + urlEncode(assertion) +
		"&redirect_uri=" + urlEncode(redirectURI) +
		"&code=" + urlEncode(code) +
		"&code_verifier=" + urlEncode(st.Verifier))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, form)
	if err != nil {
		return account{}, errors.Wrapf(err, "failed to build the token exchange against %s", tokenURL)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var token struct {
		IDToken string `json:"id_token"`
	}
	if err := getJSON(req, "token exchange", &token); err != nil {
		return account{}, err
	}
	if token.IDToken == "" {
		return account{}, errors.Newf("%s exchanged the code for no identity token", tokenURL)
	}

	// 「[Opus 5.6] Userinfo answers with a sub that is this client's alone, and with neither」
	// 「[Opus 5.6] oid nor tid. The identity token carries both, so it is verified as Apple's is.」
	var who azureIdentity
	if _, err := jwt.ParseWithClaims(token.IDToken, &who, func(unverified *jwt.Token) (any, error) {
		kid, named := unverified.Header["kid"].(string)
		if !named {
			return nil, errors.Newf("the identity token from %s names no key id in its header", tokenURL)
		}
		return publishedKey(ctx, "Azure", azureAuthority+"/"+st.TenantID+"/discovery/v2.0/keys", kid)
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(azureIssuer(st.TenantID)),
		jwt.WithAudience(st.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(azureClockLeeway),
	); err != nil {
		return account{}, errors.Wrapf(err, "the identity token from %s did not verify", tokenURL)
	}
	if who.Nonce != st.Nonce {
		return account{}, errors.Newf("the identity token from %s carries a nonce for a different ceremony", tokenURL)
	}
	if who.TenantID != st.TenantID {
		return account{}, errors.Newf("the identity token from %s is about tenant %q, not %s", tokenURL, who.TenantID, st.TenantID)
	}
	if who.ObjectID == "" {
		return account{}, errors.Newf("the identity token from %s carries no oid", tokenURL)
	}
	// 「[Opus 5.6] The tenant and the object in it never change and are never reused. A username」
	// 「[Opus 5.6] does and is, so it is the handle and never the identity.」
	return account{
		CanonicalID: azureIdentityPrefix + who.TenantID + ":" + who.ObjectID,
		Handle:      who.Username,
		Name:        who.Name,
	}, nil
}
