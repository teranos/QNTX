// 「[Opus 5.6] Package entra trades the node's own identity token for one Azure takes. No」
// 「[Opus 5.6] secret is kept: the managed identity trusts this node's issuer.」
//
// 「[Opus 5.6] https://learn.microsoft.com/entra/workload-id/workload-identity-federation-create-trust」
package entra

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Login is where Azure trades tokens.」
const Login = "https://login.microsoftonline.com"

// 「[Opus 5.6] audience is who the node's identity token is for when Azure trades it.」
const audience = "api://AzureADTokenExchange"

// 「[Opus 5.6] Proves is the node saying who it is to an audience.」
type Proves func(audience string) (string, error)

// 「[Opus 5.6] Token is what Azure gave, and until when it is taken.」
type Token struct {
	Value string
	Until time.Time
}

var calls = &http.Client{Timeout: 20 * time.Second}

// 「[Opus 5.6] Trade asks login for a token of scope, as the managed identity client of tenant.」
func Trade(ctx context.Context, login, tenant, client, scope string, proves Proves) (Token, error) {
	assertion, err := proves(audience)
	if err != nil {
		return Token{}, errors.Wrap(err, "this node could not say who it is to Azure")
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {client},
		"scope":                 {scope},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
	}
	asked := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, login+"/"+url.PathEscape(tenant)+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, errors.Wrapf(err, "the node could not ask %s", login)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	answered, err := calls.Do(req)
	if err != nil {
		return Token{}, errors.Wrapf(err, "%s was not reached", req.URL.Host)
	}
	defer answered.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(answered.Body, 1<<20))
	if err != nil {
		return Token{}, errors.Wrapf(err, "the answer of %s broke off", req.URL.Host)
	}
	if answered.StatusCode != http.StatusOK {
		return Token{}, errors.Newf("%s answered %d for %s: %s", req.URL.Host, answered.StatusCode, scope, strings.TrimSpace(string(raw)))
	}
	var traded struct {
		Token   string `json:"access_token"`
		Seconds int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &traded); err != nil {
		return Token{}, errors.Wrapf(err, "the answer of %s was not readable", req.URL.Host)
	}
	if traded.Token == "" {
		return Token{}, errors.Newf("%s gave no token for %s", req.URL.Host, scope)
	}
	return Token{Value: traded.Token, Until: asked.Add(time.Duration(traded.Seconds) * time.Second)}, nil
}
