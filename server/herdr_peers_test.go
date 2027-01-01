package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "The primary carries a request for a peer to it: the peer decides who is in."
//
// 「[Opus 5.5] K is read when the node goes on NATS, and again only when K says its agents」
// 「[Opus 5.5] changed, by this node as itself: it carries nobody. Its agent that waits on a」
// 「[Opus 5.5] person stands with Allow and Deny, which go to K through /n/; when K no longer」
// 「[Opus 5.5] says it waits, it went on.」
func TestAPeersAgentThatWaitsOnYouIsRead(t *testing.T) {
	waits, asked := true, 0
	srv, _, kDID := nodeWithK(t, func(w http.ResponseWriter, r *http.Request) {
		asked++
		assert.Equal(t, herdrHerePath, r.URL.Path)
		signed, isSigned := strings.CutPrefix(r.Header.Get("Authorization"), "Signed ")
		require.True(t, isSigned, "K was not asked under a signature")
		var claims jwt.RegisteredClaims
		_, _, err := jwt.NewParser().ParseUnverified(signed, &claims)
		require.NoError(t, err)
		assert.Equal(t, claims.Issuer, claims.Subject, "this node carried somebody to K, and asks as itself")
		agent := `{"who":"the agent of namespace ground","core":"agents","terminal":"t1","session":"s1","state":"live","status":"blocked","waits":"permission: Bash","since":"2027-01-01T15:00:00Z","since_ms":1798815600000}`
		if !waits {
			agent = strings.Replace(agent, `"status":"blocked","waits":"permission: Bash"`, `"status":"working"`, 1)
		}
		_, _ = w.Write([]byte(`{"node":"k.example","heard":true,"cores":[{"core":"agents","heard":true}],"agents":[` + agent + `]}`))
	})

	read := map[string]uint64{}
	require.True(t, srv.readPeersChanged(t.Context(), read), "K was not read when the node went on NATS")
	blocked, unheard := srv.peersBlocked()
	assert.Empty(t, unheard)
	require.Len(t, blocked, 1)
	assert.Equal(t, "K", blocked[0].peer)

	shown, became := peerSessionStandsAs(blocked, peerSessionWaits("K", "t1"))
	require.NotNil(t, shown)
	assert.Empty(t, became)
	assert.Equal(t, "An agent on K waits on you", shown.Says)
	assert.Equal(t, "permission: Bash", shown.Preview)
	require.Len(t, shown.Presses, 2)
	for _, press := range shown.Presses {
		assert.Equal(t, "/n/K"+sessionsAnswerPath, press.Path, "a press does not go to K to decide")
		assert.Equal(t, "t1", press.Sent["terminal"])
		assert.Equal(t, "1798815600000", press.Sent["since"])
	}

	assert.False(t, srv.readPeersChanged(t.Context(), read), "K was read again without saying its agents changed")
	assert.Equal(t, 1, asked)

	waits = false
	srv.heardAgentsChanged(kDID, 1)
	require.True(t, srv.readPeersChanged(t.Context(), read))
	assert.Equal(t, 2, asked)
	blocked, _ = srv.peersBlocked()
	assert.Empty(t, blocked)
	shown, became = peerSessionStandsAs(blocked, peerSessionWaits("K", "t1"))
	assert.Nil(t, shown)
	assert.Equal(t, "went on", became)
}

// 「[Opus 5.5] K refusing this node is K not heard, with the refusal as K made it: what stands」
// 「[Opus 5.5] of it is left, and none stands new.」
func TestAPeerThatRefusesThisNodeIsSaidAsItRefused(t *testing.T) {
	srv, _, _ := nodeWithK(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "this node holds no live grant for did:key:z6MkQ", http.StatusUnauthorized)
	})
	require.True(t, srv.readPeersChanged(t.Context(), map[string]uint64{}))
	blocked, unheard := srv.peersBlocked()
	assert.Empty(t, blocked)
	assert.True(t, unheard["K"], "K refused, and is not said to be unheard")
	held, _ := srv.peersAgents.Load(srv.authHandler.Peers()[0].DID)
	assert.Equal(t, "it answered 401: this node holds no live grant for did:key:z6MkQ", held.(nodeAgents).Unheard)
}
