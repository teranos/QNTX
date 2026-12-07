package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// "i say no two Nodes may hold the same name"
// "A node's name is carried with it"
//
// 「[Opus 5.5] Each peer's name is heard from its own card, signed by the key nodes.peers pins,」
// 「[Opus 5.5] when the node starts and every peerNamesEvery after; a name two keys say is」
// 「[Opus 5.5] refused at /n/ (auth/peer_names.go).」

// peerNamesEvery is how often each peer's card is read again.
const peerNamesEvery = 10 * time.Minute

// peerNameTimeout is how long a peer is given to hand over its card.
const peerNameTimeout = 10 * time.Second

// "QNTX on q is restarting over and over"
//
// 「[Fable 5.2] Heard by the handler it is given: Init starts this before the server holds」
// 「[Fable 5.2] its handler, and reading it from the server was a nil read that ended the node,」
// 「[Fable 5.2] on q every 35 seconds from 2026-12-06T21:10Z (auth.(*Handler).Peers(0x0)).」
func (s *QNTXServer) hearPeerNames(heard *auth.Handler) {
	ticker := time.NewTicker(peerNamesEvery)
	defer ticker.Stop()
	for {
		s.heardPeerNames(s.ctx, heard)
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// heardPeerNames reads every peer's card once.
func (s *QNTXServer) heardPeerNames(ctx context.Context, heard *auth.Handler) {
	client := &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, peer := range heard.Peers() {
		name, err := peerSaysName(ctx, client, peer)
		if err != nil {
			s.logger.Warnw("A peer's name was not heard from its card", "peer", peer.Label, "did", peer.DID, "error", err)
			continue
		}
		heard.PeerSays(peer.DID, name)
		if name != peer.Label {
			s.logger.Warnw("nodes.peers calls a peer what its card does not", "called", peer.Label, "says", name, "did", peer.DID)
		}
		if held := heard.PeerNameHeldBy(peer.DID); held != "" {
			s.logger.Errorw("A peer is refused: its name is said by another key", "peer", peer.Label, "why", held)
		}
	}
}

// peerSaysName is the name on peer's public card, once its signature is the
// peer's own key.
func peerSaysName(ctx context.Context, client *http.Client, peer auth.Client) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, peerNameTimeout)
	defer cancel()
	at := peer.Origin.JoinPath(agentCardPath).String()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return "", errors.Wrapf(err, "no request for %s was made", at)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.Wrapf(err, "%s did not answer", at)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, cardHeardMost))
	if err != nil {
		return "", errors.Wrapf(err, "%s answered, and its body was not read", at)
	}
	if resp.StatusCode != http.StatusOK {
		return "", errors.Newf("%s answered %d", at, resp.StatusCode)
	}
	if err := verifiedByPeer(ctx, body, peer); err != nil {
		return "", errors.Wrapf(err, "the card at %s is not signed by %s", at, peer.DID)
	}
	var card struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &card); err != nil {
		return "", errors.Wrapf(err, "the card at %s is no JSON", at)
	}
	if card.Name == "" {
		return "", errors.Newf("the card at %s says no name", at)
	}
	return card.Name, nil
}
