package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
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
	failed := s.hearCards(ctx, heard)
	for _, peer := range heard.Peers() {
		if err := failed[peer.DID]; err != nil {
			s.logger.Warnw("A peer's name was not heard from its card", "peer", peer.Label, "did", peer.DID, "error", err)
			continue
		}
		if name := s.cards.name(peer.DID); name != peer.Label {
			s.logger.Warnw("nodes.peers calls a peer what its card does not", "called", peer.Label, "says", name, "did", peer.DID)
		}
		if held := heard.PeerNameHeldBy(peer.DID); held != "" {
			s.logger.Errorw("A peer is refused: its name is said by another key", "peer", peer.Label, "why", held)
		}
	}
}

// 「[Opus 5.6] saidOnCard is what a peer's signed card says that this node goes by: what it」
// 「[Opus 5.6] is called, and what it keeps for its peers.」
type saidOnCard struct {
	name  string
	keeps []string
}

// 「[Opus 5.6] cardsHeard is what each peer's card said when it was last heard, by did:key,」
// 「[Opus 5.6] and why the last try to hear one failed.」
type cardsHeard struct {
	mu     sync.Mutex
	said   map[string]saidOnCard
	failed map[string]error
	// 「[Opus 5.6] again is held while the cards are heard anew, and at is when they last were.」
	again sync.Mutex
	at    time.Time
}

func (c *cardsHeard) name(did string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.said[did].name
}

func (c *cardsHeard) keeps(did, what string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.said[did].keeps, what)
}

// 「[Opus 5.6] unheard is each of peers whose card did not read at the last try, with why.」
func (c *cardsHeard) unheard(peers []auth.Client) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var unheard []string
	for _, peer := range peers {
		if err := c.failed[peer.DID]; err != nil {
			unheard = append(unheard, peer.Label+" ("+err.Error()+")")
		}
	}
	return unheard
}

// 「[Opus 5.6] hearCards reads every peer's card at once, so one that is away holds up no」
// 「[Opus 5.6] other, and answers why each that was not heard was not. What such a peer said」
// 「[Opus 5.6] before stands.」
func (s *QNTXServer) hearCards(ctx context.Context, heard *auth.Handler) map[string]error {
	client := &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	peers := heard.Peers()
	said, errs := make([]saidOnCard, len(peers)), make([]error, len(peers))
	var hearing sync.WaitGroup
	for i, peer := range peers {
		hearing.Go(func() { said[i], errs[i] = peerSays(ctx, client, peer) })
	}
	hearing.Wait()
	failed := map[string]error{}
	s.cards.mu.Lock()
	defer s.cards.mu.Unlock()
	if s.cards.said == nil {
		s.cards.said = map[string]saidOnCard{}
	}
	for i, peer := range peers {
		if errs[i] != nil {
			failed[peer.DID] = errs[i]
			continue
		}
		s.cards.said[peer.DID] = said[i]
		heard.PeerSays(peer.DID, said[i].name)
	}
	s.cards.failed, s.cards.at = failed, time.Now()
	return failed
}

// 「[Opus 5.6] hearAgainAfter is how long after the cards were heard they are not heard anew」
// 「[Opus 5.6] for somebody asking, and hearAgainWithin how long that one waits for them.」
const (
	hearAgainAfter  = 30 * time.Second
	hearAgainWithin = 3 * time.Second
)

// 「[Opus 5.6] hearAgain hears the cards before peerNamesEvery is up, for somebody who asked」
// 「[Opus 5.6] for what no card heard so far says: the peer that keeps it may have started」
// 「[Opus 5.6] since. Whoever asks meanwhile waits for the one hearing.」
func (s *QNTXServer) hearAgain(ctx context.Context) {
	s.cards.again.Lock()
	defer s.cards.again.Unlock()
	s.cards.mu.Lock()
	heardLately := time.Since(s.cards.at) < hearAgainAfter
	s.cards.mu.Unlock()
	if heardLately {
		return
	}
	// 「[Opus 5.6] One who leaves does not have every card fail for whoever waits.」
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hearAgainWithin)
	defer cancel()
	s.hearCards(ctx, s.authHandler)
}

// 「[Opus 5.6] peerSays is what peer's public card says, once its signature is the peer's」
// 「[Opus 5.6] own key.」
func peerSays(ctx context.Context, client *http.Client, peer auth.Client) (saidOnCard, error) {
	ctx, cancel := context.WithTimeout(ctx, peerNameTimeout)
	defer cancel()
	at := peer.Origin.JoinPath(agentCardPath).String()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return saidOnCard{}, errors.Wrapf(err, "no request for %s was made", at)
	}
	resp, err := client.Do(req)
	if err != nil {
		return saidOnCard{}, errors.Wrapf(err, "%s did not answer", at)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, cardHeardMost))
	if err != nil {
		return saidOnCard{}, errors.Wrapf(err, "%s answered, and its body was not read", at)
	}
	if resp.StatusCode != http.StatusOK {
		return saidOnCard{}, errors.Newf("%s answered %d", at, resp.StatusCode)
	}
	if err := verifiedByPeer(ctx, body, peer); err != nil {
		return saidOnCard{}, errors.Wrapf(err, "the card at %s is not signed by %s", at, peer.DID)
	}
	var card struct {
		Name         string `json:"name"`
		Capabilities struct {
			Extensions []struct {
				URI    string `json:"uri"`
				Params struct {
					Keeps []string `json:"keeps"`
				} `json:"params"`
			} `json:"extensions"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(body, &card); err != nil {
		return saidOnCard{}, errors.Wrapf(err, "the card at %s is no JSON", at)
	}
	if card.Name == "" {
		return saidOnCard{}, errors.Newf("the card at %s says no name", at)
	}
	said := saidOnCard{name: card.Name}
	for _, extension := range card.Capabilities.Extensions {
		if extension.URI == nodeExtensionURI {
			said.keeps = extension.Params.Keeps
		}
	}
	return said, nil
}
