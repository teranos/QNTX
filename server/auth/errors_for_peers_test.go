package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "No matter what like node you address."
// 「[Opus 5.6] A peer reads the errors its primary keeps, and is told them as the primary says them.」
func TestAPeerReadsErrorsAtItsPrimary(t *testing.T) {
	primary, peer := primaryAskingGitHub(t, asksGitHubForNobody, locatesGitHubForNobody)
	var asked []string
	primary.SetErrorsForPeers(func(w http.ResponseWriter, _ *http.Request, path string) {
		asked = append(asked, path)
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"errors":[]}`))
		assert.NoError(t, err)
	})
	status, body, err := peer.AskErrorsOfThePrimary(context.Background(), "/api/errors", 1<<10)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"errors":[]}`, string(body))
	assert.Equal(t, []string{"/api/errors"}, asked)

	_, _, err = peer.AskErrorsOfThePrimary(context.Background(), "/api/errors", 4)
	assert.Error(t, err, "an answer cut short was taken for the whole of it")
}

// 「[Opus 5.6] Nobody else is: errors are ROOT's to read, and a stranger has no signature of a peer.」
func TestOnlyANodeReadsErrorsAtThePrimary(t *testing.T) {
	primary, _ := primaryAskingGitHub(t, asksGitHubForNobody, locatesGitHubForNobody)
	primary.SetErrorsForPeers(func(http.ResponseWriter, *http.Request, string) { t.Error("a stranger was answered") })
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w := httptest.NewRecorder()
		primary.handleErrorsForPeers(w, httptest.NewRequest(method, errorsForPeersPath, nil))
		assert.NotEqual(t, http.StatusOK, w.Code)
	}
}
