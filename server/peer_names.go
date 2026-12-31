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
//
// "that is the idea, that we continuiously test this out by having a node, (like R) keep leaving and joining."
//
// 「[Opus 5.6] Who is present is asked first (presenceAsked), so a node that is away when this」
// 「[Opus 5.6] one starts is not warned of. One that joins is heard within presenceEvery.」
func (s *QNTXServer) hearPeerNames(heard *auth.Handler, presenceAsked <-chan struct{}) {
	if presenceAsked != nil {
		select {
		case <-s.ctx.Done():
			return
		case <-presenceAsked:
		}
	}
	every, joining := time.NewTicker(peerNamesEvery), time.NewTicker(presenceEvery)
	defer every.Stop()
	defer joining.Stop()
	s.heardPeerNames(s.ctx, heard)
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-every.C:
			s.heardPeerNames(s.ctx, heard)
		case <-joining.C:
			s.heardWhoJoined(s.ctx, heard)
		}
	}
}

// 「[Opus 5.6] holdsNoPresence is whether etcd was asked, and does not have peer. A node that」
// 「[Opus 5.6] does not answer either is away. One may answer all the same: A, G and Z say nothing」
// 「[Opus 5.6] in etcd, and were called away by q on 2026-12-31 while they were there.」
func (s *QNTXServer) holdsNoPresence(peer auth.Client) bool {
	present, known := s.peerPresent(peer.DID)
	return known && !present
}

// "i want R to keep doing that intentionally"
//
// 「[Opus 5.6] heardWhoJoined hears each peer that left and is present again. One that holds its」
// 「[Opus 5.6] presence before it answers is heard at the next pass, and is warned of when it does」
// 「[Opus 5.6] not answer then either.」
func (s *QNTXServer) heardWhoJoined(ctx context.Context, heard *auth.Handler) {
	joined := s.cards.whoJoined(heard.Peers(), s.holdsNoPresence)
	if len(joined) == 0 {
		return
	}
	failed := s.hearCardsOf(ctx, heard, joined)
	for _, peer := range joined {
		err := failed[peer.DID]
		if s.cards.joinedAndHeard(peer.DID, err == nil) {
			s.saidOfPeer(heard, peer, err)
		}
	}
}

// heardPeerNames reads every peer's card once.
func (s *QNTXServer) heardPeerNames(ctx context.Context, heard *auth.Handler) {
	failed := s.hearCards(ctx, heard)
	for _, peer := range heard.Peers() {
		err := failed[peer.DID]
		// 「[Opus 5.6] Leaving is nothing to warn of.」
		if err != nil && s.holdsNoPresence(peer) {
			continue
		}
		s.saidOfPeer(heard, peer, err)
	}
}

// 「[Opus 5.6] saidOfPeer logs what is wrong with what was heard of peer, if anything is.」
func (s *QNTXServer) saidOfPeer(heard *auth.Handler, peer auth.Client, err error) {
	if err != nil {
		s.logger.Warnw("A peer's name was not heard from its card", "peer", peer.Label, "did", peer.DID, "error", err)
		return
	}
	if name := s.cards.name(peer.DID); name != peer.Label {
		s.logger.Warnw("nodes.peers calls a peer what its card does not", "called", peer.Label, "says", name, "did", peer.DID)
	}
	if held := heard.PeerNameHeldBy(peer.DID); held != "" {
		s.logger.Errorw("A peer is refused: its name is said by another key", "peer", peer.Label, "why", held)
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
	// 「[Opus 5.6] left is each peer that went away and was not heard since, by did:key, with how」
	// 「[Opus 5.6] often it was asked for its card since it joined again.」
	left map[string]int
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

// 「[Opus 5.6] whoJoined is each of peers that held no presence at a pass before, and does now.」
func (c *cardsHeard) whoJoined(peers []auth.Client, absent func(auth.Client) bool) []auth.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	var joined []auth.Client
	for _, peer := range peers {
		if absent(peer) {
			if c.left == nil {
				c.left = map[string]int{}
			}
			c.left[peer.DID] = 0
			continue
		}
		if _, was := c.left[peer.DID]; was {
			joined = append(joined, peer)
		}
	}
	return joined
}

// 「[Opus 5.6] joinedAndHeard keeps that a peer that joined was asked for its card, and answers」
// 「[Opus 5.6] whether that settles it: it was heard, or was asked twice.」
func (c *cardsHeard) joinedAndHeard(did string, heard bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.left[did]++
	if !heard && c.left[did] < 2 {
		return false
	}
	delete(c.left, did)
	return true
}

// 「[Opus 5.6] unheard is each of peers whose card did not read at the last try, with why, and」
// 「[Opus 5.6] each that is away, as that.」
func (c *cardsHeard) unheard(peers []auth.Client, absent func(auth.Client) bool) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var unheard []string
	for _, peer := range peers {
		err := c.failed[peer.DID]
		switch {
		case err == nil:
		case absent(peer):
			unheard = append(unheard, peer.Label+" is away")
		default:
			unheard = append(unheard, peer.Label+" ("+err.Error()+")")
		}
	}
	return unheard
}

// 「[Opus 5.6] hearCards reads every peer's card at once, so one that is away holds up no」
// 「[Opus 5.6] other, and answers why each that was not heard was not. What such a peer said」
// 「[Opus 5.6] before stands.」
func (s *QNTXServer) hearCards(ctx context.Context, heard *auth.Handler) map[string]error {
	failed := s.hearCardsOf(ctx, heard, heard.Peers())
	s.cards.mu.Lock()
	defer s.cards.mu.Unlock()
	s.cards.at = time.Now()
	return failed
}

// 「[Opus 5.6] hearCardsOf is hearCards of these peers alone.」
func (s *QNTXServer) hearCardsOf(ctx context.Context, heard *auth.Handler, peers []auth.Client) map[string]error {
	client := &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
	if s.cards.failed == nil {
		s.cards.failed = map[string]error{}
	}
	for i, peer := range peers {
		if errs[i] != nil {
			failed[peer.DID], s.cards.failed[peer.DID] = errs[i], errs[i]
			continue
		}
		delete(s.cards.failed, peer.DID)
		s.cards.said[peer.DID] = said[i]
		heard.PeerSays(peer.DID, said[i].name)
	}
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
