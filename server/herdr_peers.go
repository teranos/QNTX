package server

// "Phases 6 is really like the North Star here"
//
// "1:OK, 2:OK, 3:OK, 4:AGREED_BUT_THIS_IS_BIGGER, 5:OK, 6:OK_BUT_NOT_YOURS"
//
// 「[Opus 5.5] A peer that says on NATS its agents changed is read (herdr here), as ROOT, whom」
// 「[Opus 5.5] the Node Agent speaks for, signed by this node; the peer's gate decides. Its」
// 「[Opus 5.5] agents that wait on a person stand on ROOT's phone as this node's own do.」

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/apns"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.5] peerSessionWaitsPrefix names the Live Activity of a peer's agent that waits」
	// 「[Opus 5.5] on a person: session-of/<peer>/<terminal>.」
	peerSessionWaitsPrefix = "session-of/"

	peersAgentsAskWithin = 5 * time.Second
	peersAgentsAskBytes  = 1 << 20
)

func peerSessionWaits(peer, terminal string) string {
	return peerSessionWaitsPrefix + peer + "/" + terminal
}

// 「[Opus 5.5] peerSessionStartedOn is each phone a peer's waiting agent was started on, for」
// 「[Opus 5.5] when it began to wait: a new wait is a new one.」
var peerSessionStartedOn sync.Map

// 「[Opus 5.5] rootSpokenFor is ROOT as the Node Agent speaks for them: whoever minted its」
// 「[Opus 5.5] grant here.」
func (s *QNTXServer) rootSpokenFor() (auth.Admission, error) {
	admitted := auth.Admitted(auth.LevelRoot)
	agent, err := s.authHandler.NodeAgentGrant(s.nodeActor())
	if err != nil {
		return admitted, errors.Wrap(err, "who the Node Agent speaks for was not read")
	}
	if agent.MintedBy == "" {
		return admitted, errors.New(governance.Say("this-node-knows-no-root-yet-so"))
	}
	admitted.Identity, admitted.UserID, admitted.DisplayName = agent.MintedBy, agent.MintedByUser, agent.MintedByDisplayName
	return admitted, nil
}

// 「[Opus 5.5] readPeersAgents reads each peer's agents once now, and again each time that」
// 「[Opus 5.5] peer says they changed, until the node stops.」
func (s *QNTXServer) readPeersAgents() {
	s.wg.Go("herdr.peers.read", func() {
		read := map[string]uint64{}
		for {
			if s.readPeersChanged(s.ctx, read) {
				select {
				case s.coreFeeds.told() <- struct{}{}:
				default:
				}
			}
			select {
			case <-s.ctx.Done():
				return
			case <-s.peersChanged:
			}
		}
	})
}

// 「[Opus 5.5] readPeersChanged reads each peer not read since it last said its agents」
// 「[Opus 5.5] changed, and says whether any was read. read is what each was read at.」
func (s *QNTXServer) readPeersChanged(ctx context.Context, read map[string]uint64) bool {
	if s.authHandler == nil {
		return false
	}
	asked := false
	for _, peer := range s.authHandler.Peers() {
		var seq uint64
		if held, heard := s.agentsChangedOf.Load(peer.DID); heard {
			seq = held.(agentsChangedHeard).seq
		}
		if at, done := read[peer.DID]; done && at == seq {
			continue
		}
		read[peer.DID] = seq
		asked = true
		root, err := s.rootSpokenFor()
		if err != nil {
			s.peersAgents.Store(peer.DID, nodeAgents{Node: peer.Label, Unheard: err.Error(), Cores: []coreHere{}, Agents: []agentHere{}})
			continue
		}
		answer := s.authHandler.AskPeerFor(ctx, root, peer, herdrHerePath, nil, peersAgentsAskWithin, peersAgentsAskBytes)
		heard := heardFrom(peer.Label, answer, true)
		if !heard.Heard && heard.Unheard == "" {
			heard.Unheard = "it answered, and said it was not heard"
		}
		if heard.Unheard != "" {
			s.logger.Warnw("A peer said its agents changed, and what runs there was not read", "peer", peer.Label, "why", heard.Unheard)
		}
		s.peersAgents.Store(peer.DID, heard)
	}
	return asked
}

// 「[Opus 5.5] peerBlocked is a peer's agent that waits on a person.」
type peerBlocked struct {
	agentHere
	peer string
}

// 「[Opus 5.5] peersBlocked is each peer's agent that waits on a person, as last read, and」
// 「[Opus 5.5] each peer last not heard: what stands of it is left as it is.」
func (s *QNTXServer) peersBlocked() ([]peerBlocked, map[string]bool) {
	blocked, unheard := []peerBlocked{}, map[string]bool{}
	s.peersAgents.Range(func(_, held any) bool {
		heard := held.(nodeAgents)
		if heard.Unheard != "" {
			unheard[heard.Node] = true
			return true
		}
		for _, agent := range heard.Agents {
			if agent.Waits != "" {
				blocked = append(blocked, peerBlocked{agentHere: agent, peer: heard.Node})
			}
		}
		return true
	})
	return blocked, unheard
}

// 「[Opus 5.5] peerSessionShown is what the Live Activity of a peer's waiting agent shows:」
// 「[Opus 5.5] who waits, where, and for what. Nothing to press: a press is the peer's to」
// 「[Opus 5.5] take, and its gate refuses one carried from here (HandleSessionAnswer, aToken).」
func peerSessionShown(b peerBlocked) waitsShown {
	shown := waitsShown{Says: "An agent on " + b.peer + " waits on you", Preview: b.Waits, Segments: []waitsSegment{}, Presses: []waitsPress{}}
	if since, err := time.Parse(time.RFC3339, b.Since); err == nil {
		shown.Due = float64(since.Add(sessionWaitedOn).Unix())
	}
	return shown
}

// 「[Opus 5.5] peerSessionStandsAs is what one standing for waits shows now, or, when that」
// 「[Opus 5.5] agent no longer waits, what became of it.」
func peerSessionStandsAs(blocked []peerBlocked, waits string) (*waitsShown, string) {
	for _, b := range blocked {
		if peerSessionWaits(b.peer, b.Terminal) == waits {
			shown := peerSessionShown(b)
			return &shown, ""
		}
	}
	return nil, "went on"
}

// 「[Opus 5.5] showPeersSessionsBlocked starts the Live Activity of each peer's waiting agent」
// 「[Opus 5.5] on each of ROOT's phones it does not stand on.」
func (s *QNTXServer) showPeersSessionsBlocked(ctx context.Context, live map[string]started, now time.Time) error {
	blocked, _ := s.peersBlocked()
	if len(blocked) == 0 {
		return nil
	}
	tokens, err := s.phones()
	if err != nil {
		return err
	}
	shows, err := s.theShower()
	if err != nil {
		return err
	}
	failed := []string{}
	for _, b := range blocked {
		waits := peerSessionWaits(b.peer, b.Terminal)
		for _, token := range tokens {
			key := token + "\x00" + waits
			if since, begun := peerSessionStartedOn.Load(key); begun && since.(string) == b.Since {
				continue
			}
			if standsOn(live, waits, token, false) {
				peerSessionStartedOn.Store(key, b.Since)
				continue
			}
			shown := peerSessionShown(b)
			within, done := context.WithTimeout(ctx, shownWithin)
			_, err := shows.Show(within, apns.Activity{
				Token: token, Event: apns.ActivityStarts, Type: waitsType,
				Attributes: waitsOf{Waits: waits, Kind: "session", Title: ""},
				State:      islandShown{Waits: waits, Shown: shown},
				Title:      shown.Says, Body: b.Waits,
				Stale: now.Add(time.Hour), Expires: now.Add(time.Hour),
			})
			done()
			var gone *apns.Refused
			switch {
			case err == nil:
				peerSessionStartedOn.Store(key, b.Since)
				s.logger.Infow("A peer's agent that waits on a person is on ROOT's phone", "peer", b.peer, "terminal", b.Terminal, "waits_for", b.Waits)
			case errors.As(err, &gone) && gone.Gone:
				if err := s.nodeRecords().nodeRecord(s.nodeActor(), phonesSubject, token, "_", map[string]any{"platform": "ios", "gone": true}); err != nil {
					failed = append(failed, err.Error())
				}
			default:
				failed = append(failed, err.Error())
			}
		}
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}
