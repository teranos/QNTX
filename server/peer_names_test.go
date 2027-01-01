package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// "A node's name is tied to it's identity": a peer's name is heard from the
// card its own key signed, and a card under another key names nothing.
func TestAPeersNameIsHeardFromTheCardItsKeySigned(t *testing.T) {
	namedNode(t)
	srv, _ := pluginServingServer(t, "fake")
	keyedNode(srv)
	peer := httptest.NewServer(srv.served)
	t.Cleanup(peer.Close)
	at, err := url.Parse(peer.URL)
	require.NoError(t, err)

	said, err := peerSays(context.Background(), http.DefaultClient, auth.Client{DID: srv.nodeDID.DID, Label: "q", Origin: at})
	require.NoError(t, err)
	assert.Equal(t, "QNTX", said.name)

	_, err = peerSays(context.Background(), http.DefaultClient,
		auth.Client{DID: "did:key:z6MkhaXgBZDvotDkL5257faiztiGiC2QtKLGpbnnEGta2doK", Label: "q", Origin: at})
	assert.Error(t, err, "a card signed by another key was read as this peer's")
}

// "QNTX on q is restarting over and over"
//
// 「[Fable 5.2] Peers' names are heard while the node starts, before the server holds its」
// 「[Fable 5.2] handler: on q that was a nil read that ended the node every 35 seconds.」
func TestPeersNamesAreHeardBeforeTheServerHoldsItsHandler(t *testing.T) {
	namedNode(t)
	srv, _ := pluginServingServer(t, "fake")
	keyedNode(srv)
	peer := httptest.NewServer(srv.served)
	t.Cleanup(peer.Close)

	heard := srv.authHandler
	require.NoError(t, heard.DeclarePeer("QNTX", srv.nodeDID.DID, []string{"default"}, peer.URL, peer.URL))
	require.Len(t, heard.Peers(), 1)
	// 「[Fable 5.2] As in authSubsystem.Init, where the handler is not the server's yet.」
	srv.authHandler = nil
	t.Cleanup(func() { srv.authHandler = heard })
	assert.NotPanics(t, func() { srv.heardPeerNames(context.Background(), heard) })
}

// "that is the idea, that we continuiously test this out by having a node, (like R) keep leaving and joining."
//
// "i want R to keep doing that intentionally"
//
// 「[Opus 5.6] A node that left is not warned of, and what needs it says that it is away. Joined」
// 「[Opus 5.6] again, it is heard at the next pass. Present and not answering is what is warned of.」
func TestANodeKeepsLeavingAndJoining(t *testing.T) {
	primary, _ := clusterOf(t)
	r := newLinkedNode(t, 40, &listsVaults{name: "abcd", path: t.TempDir()})
	there, called := true, 0
	at, err := url.Parse(r.url)
	require.NoError(t, err)
	through := httputil.NewSingleHostReverseProxy(at)
	door := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		called++
		if !there {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		through.ServeHTTP(w, q)
	}))
	t.Cleanup(door.Close)
	require.NoError(t, r.authHandler.SetPrimary(primary.url))
	require.NoError(t, primary.authHandler.DeclarePeer("QNTX", r.did, []string{"r"}, door.URL, door.URL))
	core, written := observer.New(zapcore.WarnLevel)
	primary.logger = zap.New(core).Sugar()
	heard := primary.authHandler
	joins := func() {
		there = true
		primary.present.read(map[string][]byte{"R": []byte(`{"did":"` + r.did + `"}`)}, time.Now())
	}
	leaves := func() {
		there = false
		primary.present.read(map[string][]byte{}, time.Now())
	}

	leaves()
	primary.heardPeerNames(t.Context(), heard)
	primary.heardWhoJoined(t.Context(), heard)
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "QNTX is away")

	for range 5 {
		joins()
		before := called
		primary.heardWhoJoined(t.Context(), heard)
		assert.Equal(t, before+1, called, "it joined, and its card was not read")
		assert.Contains(t, primary.cards.said[r.did].keeps, keepsMemory)
		primary.heardWhoJoined(t.Context(), heard)
		assert.Equal(t, before+1, called, "it was heard, and is asked again")

		leaves()
		primary.heardWhoJoined(t.Context(), heard)
		primary.heardPeerNames(t.Context(), heard)
		assert.Contains(t, primary.cards.unheard(heard.Peers(), primary.holdsNoPresence), "QNTX is away")
	}
	assert.Empty(t, written.All(), "leaving and joining was warned of")

	joins()
	there = false
	primary.heardWhoJoined(t.Context(), heard)
	assert.Empty(t, written.All(), "it holds its presence before it answers")
	primary.heardWhoJoined(t.Context(), heard)
	require.Len(t, written.All(), 1, "it is present, and does not answer")
	assert.Equal(t, "A peer's name was not heard from its card", written.All()[0].Message)
}

// 「[Opus 5.6] A node that says nothing in etcd and answers is there: A, G and Z on 2026-12-31.」
func TestANodeThatAnswersIsThereWhetherOrNotEtcdHasIt(t *testing.T) {
	primary, _ := clusterOf(t)
	z := newLinkedNode(t, 40, &listsVaults{name: "abcd", path: t.TempDir()})
	joins(t, primary, "QNTX", z)
	core, written := observer.New(zapcore.WarnLevel)
	primary.logger = zap.New(core).Sugar()

	primary.present.read(map[string][]byte{}, time.Now())
	primary.heardPeerNames(t.Context(), primary.authHandler)
	assert.Empty(t, written.All())
	assert.Empty(t, primary.cards.unheard(primary.authHandler.Peers(), primary.holdsNoPresence))
	assert.Contains(t, primary.cards.said[z.did].keeps, keepsMemory)
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
}
