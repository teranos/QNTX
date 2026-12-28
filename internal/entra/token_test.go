package entra

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

func TestTheNodesTokenIsTradedForOneOfTheScopeAsked(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/tenant/oauth2/v2.0/token", r.URL.Path)
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "client", r.PostForm.Get("client_id"))
		assert.Equal(t, "a scope", r.PostForm.Get("scope"))
		assert.Equal(t, "the node, to api://AzureADTokenExchange", r.PostForm.Get("client_assertion"))
		_, err := w.Write([]byte(`{"access_token":"given","expires_in":3600}`))
		assert.NoError(t, err)
	}))
	defer login.Close()

	token, err := Trade(context.Background(), login.URL, "tenant", "client", "a scope",
		func(audience string) (string, error) { return "the node, to " + audience, nil })

	require.NoError(t, err)
	assert.Equal(t, "given", token.Value)
	assert.WithinDuration(t, time.Now().Add(time.Hour), token.Until, time.Minute)
}

func TestWhatAzureRefusesIsSaidAsItAnswered(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "AADSTS70021: no matching federated identity", http.StatusUnauthorized)
	}))
	defer login.Close()

	_, err := Trade(context.Background(), login.URL, "tenant", "client", "a scope",
		func(string) (string, error) { return "the node", nil })
	require.ErrorContains(t, err, "AADSTS70021")

	_, err = Trade(context.Background(), login.URL, "tenant", "client", "a scope",
		func(string) (string, error) { return "", errors.New("no key") })
	require.ErrorContains(t, err, "no key")
}
