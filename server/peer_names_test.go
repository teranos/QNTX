package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/server/auth"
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

	name, err := peerSaysName(context.Background(), http.DefaultClient, auth.Client{DID: srv.nodeDID.DID, Label: "q", Origin: at})
	require.NoError(t, err)
	assert.Equal(t, "QNTX", name)

	_, err = peerSaysName(context.Background(), http.DefaultClient,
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
