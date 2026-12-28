package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	errors "github.com/teranos/sacred-error"
)

const (
	azureTenant = "11111111-2222-3333-4444-555555555555"
	azureClient = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	azureObject = "99999999-8888-7777-6666-555555555555"
	azureReturn = "https://api.example.com/auth/binding/callback"
)

func azureTestClient() OperatorClient { return OperatorClient{ID: azureClient, TenantID: azureTenant} }

func azureTestState() providerState {
	return providerState{Host: azureAuthHost, ClientID: azureClient, TenantID: azureTenant, Nonce: "the-nonce", Verifier: "the-verifier"}
}

// 「[Opus 5.6] saysWhoItIs is a node whose identity token names the audience it was asked for.」
func saysWhoItIs(audience string) (string, error) { return "the-node-to-" + audience, nil }

// 「[Opus 5.6] azureSays is what the tenant's token endpoint says about the person, signed by」
// 「[Opus 5.6] signer. A claim given as nil is left out, and any other replaces the true one.」
func azureSays(t *testing.T, signer *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()
	now := time.Now()
	all := jwt.MapClaims{
		"iss": "https://login.microsoftonline.com/" + azureTenant + "/v2.0", "aud": azureClient,
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"sub": "pairwise-to-this-client", "oid": azureObject, "tid": azureTenant,
		"name": "Ada Lovelace", "preferred_username": "the-username", "nonce": "the-nonce",
	}
	for name, value := range claims {
		if value == nil {
			delete(all, name)
			continue
		}
		all[name] = value
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, all)
	token.Header["kid"] = "the-kid"
	signed, err := token.SignedString(signer)
	require.NoError(t, err)
	return signed
}

// 「[Opus 5.6] standInAzure answers as the tenant: idToken at the token endpoint, and the」
// 「[Opus 5.6] public half of published at the keys endpoint. It returns what was posted.」
func standInAzure(t *testing.T, published *rsa.PrivateKey, idToken string) *url.Values {
	t.Helper()
	posted := &url.Values{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + azureTenant + "/oauth2/v2.0/token":
			assert.NoError(t, r.ParseForm())
			*posted = r.PostForm
			_ = json.NewEncoder(w).Encode(map[string]string{"id_token": idToken})
		case "/" + azureTenant + "/discovery/v2.0/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
				"kty": "RSA", "use": "sig", "kid": "the-kid",
				"n": base64.RawURLEncoding.EncodeToString(published.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(published.E)).Bytes()),
			}}})
		default:
			t.Errorf("the exchange asked for %s, which the tenant does not serve", r.URL.Path)
		}
	}))
	was := azureAuthority
	azureAuthority = server.URL
	t.Cleanup(func() {
		azureAuthority = was
		server.Close()
	})
	return posted
}

func azureSigner(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

// 「[Opus 5.6] The person is sent to the operator's tenant, and what proves the ceremony on」
// 「[Opus 5.6] the way back stays in the state.」
func TestAzureAuthorizeIsAtTheOperatorsTenant(t *testing.T) {
	authorize, st, err := azureProvider(azureTestClient(), saysWhoItIs).authorize(context.Background(), azureAuthHost, azureReturn)
	require.NoError(t, err)

	parsed, err := url.Parse(authorize)
	require.NoError(t, err)
	assert.Equal(t, "login.microsoftonline.com", parsed.Host)
	assert.Equal(t, "/"+azureTenant+"/oauth2/v2.0/authorize", parsed.Path)
	q := parsed.Query()
	assert.Equal(t, azureClient, q.Get("client_id"))
	assert.Equal(t, azureReturn, q.Get("redirect_uri"))
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Contains(t, strings.Fields(q.Get("scope")), "openid")
	assert.Contains(t, strings.Fields(q.Get("scope")), "profile", "without it the token carries no oid")

	require.NotEmpty(t, st.Nonce)
	assert.Equal(t, st.Nonce, q.Get("nonce"))
	require.NotEmpty(t, st.Verifier)
	sum := sha256.Sum256([]byte(st.Verifier))
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(sum[:]), q.Get("code_challenge"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.NotContains(t, authorize, st.Verifier)
}

// 「[Opus 5.6] The node says who it is with its own identity token and sends no secret. The」
// 「[Opus 5.6] tenant and the object in it are the identity; the username is the handle.」
func TestAzureExchangeReturnsTheTenantAndTheObject(t *testing.T) {
	key := azureSigner(t)
	posted := standInAzure(t, key, azureSays(t, key, nil))

	acct, err := azureProvider(azureTestClient(), saysWhoItIs).exchange(context.Background(), azureTestState(), "the-code", azureReturn)
	require.NoError(t, err)

	assert.Equal(t, "azure:"+azureTenant+":"+azureObject, acct.CanonicalID)
	assert.Equal(t, "the-username", acct.Handle)
	assert.Equal(t, "Ada Lovelace", acct.Name)

	assert.Equal(t, "authorization_code", posted.Get("grant_type"))
	assert.Equal(t, azureClient, posted.Get("client_id"))
	assert.Equal(t, "the-code", posted.Get("code"))
	assert.Equal(t, "the-verifier", posted.Get("code_verifier"))
	assert.Equal(t, azureReturn, posted.Get("redirect_uri"))
	assert.Equal(t, "urn:ietf:params:oauth:client-assertion-type:jwt-bearer", posted.Get("client_assertion_type"))
	assert.Equal(t, "the-node-to-api://AzureADTokenExchange", posted.Get("client_assertion"))
	assert.False(t, posted.Has("client_secret"))
}

// 「[Opus 5.6] Each is a token that signs in nobody.」
func TestAzureExchangeRefusesATokenThatIsNotThisCeremonys(t *testing.T) {
	const elsewhere = "66666666-6666-6666-6666-666666666666"
	for what, claims := range map[string]jwt.MapClaims{
		"another ceremony": {"nonce": "some-other-ceremony"},
		"another client":   {"aud": elsewhere},
		"another issuer":   {"iss": "https://login.microsoftonline.com/" + elsewhere + "/v2.0"},
		"another tenant":   {"tid": elsewhere},
		"expired":          {"exp": time.Now().Add(-time.Hour).Unix()},
		"no expiry":        {"exp": nil},
		"no object":        {"oid": nil},
		"no tenant":        {"tid": nil},
	} {
		t.Run(what, func(t *testing.T) {
			key := azureSigner(t)
			standInAzure(t, key, azureSays(t, key, claims))
			acct, err := azureProvider(azureTestClient(), saysWhoItIs).exchange(context.Background(), azureTestState(), "the-code", azureReturn)
			require.Error(t, err)
			assert.Empty(t, acct.CanonicalID)
		})
	}
}

// 「[Opus 5.6] A token under the tenant's kid that the tenant's key did not sign.」
func TestAzureExchangeRefusesATokenAStrangerSigned(t *testing.T) {
	standInAzure(t, azureSigner(t), azureSays(t, azureSigner(t), nil))
	_, err := azureProvider(azureTestClient(), saysWhoItIs).exchange(context.Background(), azureTestState(), "the-code", azureReturn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not verify")
}

// 「[Opus 5.6] Microsoft's nbf is the second of issue, so a node some seconds behind still」
// 「[Opus 5.6] signs its person in.」
func TestAzureExchangeStandsAClockAFewSecondsBehind(t *testing.T) {
	key := azureSigner(t)
	standInAzure(t, key, azureSays(t, key, jwt.MapClaims{"nbf": time.Now().Add(20 * time.Second).Unix()}))
	_, err := azureProvider(azureTestClient(), saysWhoItIs).exchange(context.Background(), azureTestState(), "the-code", azureReturn)
	require.NoError(t, err)
}

// 「[Opus 5.6] What Microsoft refuses is said as Microsoft said it, and what kept the node」
// 「[Opus 5.6] from saying who it is is said too.」
func TestAzureExchangeCarriesWhyItFailed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"AADSTS70008: expired"}`))
	}))
	defer server.Close()
	was := azureAuthority
	azureAuthority = server.URL
	defer func() { azureAuthority = was }()

	_, err := azureProvider(azureTestClient(), saysWhoItIs).exchange(context.Background(), azureTestState(), "stale", azureReturn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AADSTS70008")

	mute := func(string) (string, error) { return "", errors.New("this node has no key") }
	_, err = azureProvider(azureTestClient(), mute).exchange(context.Background(), azureTestState(), "the-code", azureReturn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "this node has no key")
}

// 「[Opus 5.6] Azure is drawn only where it can finish: a client, its tenant, and a node whose」
// 「[Opus 5.6] keys Microsoft can read.」
func TestAzureIsOfferedOnlyWhereItCanFinish(t *testing.T) {
	h := &Handler{users: &memUsers{}, logger: testLogger()}
	offered := func() bool { _, known := h.providerAt(NamespaceDefault(), "azure"); return known }

	h.SetIdentityToken(saysWhoItIs)
	h.SetPublicOrigin("https://api.example.com")
	assert.False(t, offered(), "before it is configured")

	h.SetAzureClient(azureClient, azureTenant)
	p, known := h.providerAt(NamespaceDefault(), "azure")
	require.True(t, known)
	assert.Equal(t, azureAuthHost, hostFor(p, "evil.example.com"))

	h.SetPublicOrigin("http://l.localhost:8780")
	assert.False(t, offered(), "at an origin Microsoft cannot read")
	h.SetPublicOrigin("https://api.example.com")

	h.SetIdentityToken(nil)
	assert.False(t, offered(), "on a node that issues no identity token")
	h.SetIdentityToken(saysWhoItIs)

	h.SetAzureClient(azureClient, "")
	assert.False(t, offered(), "with no tenant")
}

// 「[Opus 5.6] A door's own client signs in that door's tenant, and a door naming none falls」
// 「[Opus 5.6] back to the node's.」
func TestADoorSignsInItsOwnTenant(t *testing.T) {
	const gardens = "77777777-7777-7777-7777-777777777777"
	h := &Handler{users: &memUsers{}, logger: testLogger()}
	h.SetIdentityToken(saysWhoItIs)
	h.SetPublicOrigin("https://api.example.com")
	h.SetAzureClient(azureClient, azureTenant)
	h.doors.set(map[string]*door{
		"https://garden.example": {namespace: "garden", clients: map[string]OperatorClient{"azure": {ID: "the-gardens", TenantID: gardens}}},
		"https://pond.example":   {namespace: "pond"},
	})
	for namespace, tenant := range map[string]string{"garden": gardens, "pond": azureTenant} {
		p, ok := h.providerAt(namespace, "azure")
		require.True(t, ok, namespace)
		_, st, err := p.authorize(context.Background(), azureAuthHost, azureReturn)
		require.NoError(t, err)
		assert.Equal(t, tenant, st.TenantID, namespace)
	}
}

// "and i could have my azure as another root identity"
//
// 「[Opus 5.6] The account a ceremony signs reaches ROOT when it is listed, and is a way in」
// 「[Opus 5.6] the first-time setup offers.」
func TestAnAzureAccountIsARootIdentity(t *testing.T) {
	key := azureSigner(t)
	standInAzure(t, key, azureSays(t, key, nil))
	route := "azure:" + azureTenant + ":" + azureObject

	h := ticketHandler()
	h.nodeKey = testNodeKey(t)
	h.SetIdentityToken(saysWhoItIs)
	h.SetPublicOrigin("https://api.example.com")
	h.SetAzureClient(azureClient, azureTenant)

	claim, ok := h.claimable(route)
	require.True(t, ok)
	assert.Equal(t, "azure", claim.provider)

	state, err := h.bindingFlows.open(flow{
		provider: "azure", ceremony: "the-starting-browser", state: azureTestState(),
		redirectURI: azureReturn, door: NamespaceDefault(),
	})
	require.NoError(t, err)
	back := httptest.NewRequest(http.MethodGet, callbackPath+"?state="+state+"&code=the-code", nil)
	back.AddCookie(&http.Cookie{Name: ceremonyCookieName, Value: "the-starting-browser"})
	recorded := httptest.NewRecorder()
	h.handleBindingCallback(recorded, back)
	require.Equal(t, http.StatusOK, recorded.Code, recorded.Body.String())

	val, held := h.signedBindings.Load("the-starting-browser")
	require.True(t, held)
	bound, isHeld := val.(heldBinding)
	require.True(t, isHeld)

	_, _, admitted := h.admits("did:key:the-browser", []SignedBinding{bound.binding})
	assert.False(t, admitted, "before it is listed")
	h.SetIdentities([]string{route}, nil)
	reached, _, admitted := h.admits("did:key:the-browser", []SignedBinding{bound.binding})
	assert.True(t, admitted)
	assert.Equal(t, route, reached)
	assert.Equal(t, LevelRoot, h.levelOf(reached))
}
