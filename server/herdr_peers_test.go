package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "1:OK, 2:OK, 3:OK, 4:AGREED_BUT_THIS_IS_BIGGER, 5:OK, 6:OK_BUT_NOT_YOURS"
//
// 「[Opus 5.5] K is read when the node goes on NATS, and again only when K says its agents」
// 「[Opus 5.5] changed. Its agent that waits on a person stands, with nothing to press; when K」
// 「[Opus 5.5] no longer says it waits, it went on.」
func TestAPeersAgentThatWaitsOnYouIsRead(t *testing.T) {
	waits, asked := true, 0
	srv, _, kDID := nodeWithK(t, func(w http.ResponseWriter, r *http.Request) {
		asked++
		assert.Equal(t, herdrHerePath, r.URL.Path)
		assert.Contains(t, r.Header.Get("Authorization"), "Signed ", "K was not asked as this node carries ROOT")
		agent := `{"who":"the agent of namespace ground","core":"agents","terminal":"t1","session":"s1","state":"live","status":"blocked","waits":"permission: Bash","since":"2027-01-01T15:00:00Z"}`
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
	assert.Empty(t, shown.Presses, "a press K's gate refuses is offered")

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

// 「[Opus 5.5] K not answering is K not heard: what stands of it is left, and none stands new.」
func TestAPeerNotHeardLeavesWhatStands(t *testing.T) {
	srv, _, _ := nodeWithK(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "404 page not found", http.StatusNotFound)
	})
	require.True(t, srv.readPeersChanged(t.Context(), map[string]uint64{}))
	blocked, unheard := srv.peersBlocked()
	assert.Empty(t, blocked)
	assert.True(t, unheard["K"], "K did not answer, and is not said to be unheard")
}
