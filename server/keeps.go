package server

import (
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// "but i dont want nodes to matter"
//
// "make K announce itself"
//
// 「[Opus 5.6] A node says on the card it signs (a2a_card.go) what it keeps that every node」
// 「[Opus 5.6] is asked for. Its peers hear the card (peer_names.go), and ask that node when」
// 「[Opus 5.6] they are asked. Nobody tells a node which one it is.」

// 「[Opus 5.6] What a node keeps for its peers, as its card says it.」
const (
	keepsMemory      = "memory"
	keepsNotes       = "notes"
	keepsTranscripts = "transcripts"
	keepsErrors      = "errors"
)

// 「[Opus 5.6] keeps is what this node keeps for its peers. What could not be read is not」
// 「[Opus 5.6] said, and is in the log.」
func (s *QNTXServer) keeps() []string {
	kept := []string{}
	if _, _, refused := s.memoryKept(); refused == nil {
		kept = append(kept, keepsMemory)
	} else if refused.GetWhy() != sigil.NotFound {
		s.logger.Warnw("The card does not say whether this node keeps memory: it was not read", "error", refused.GetSays())
	}
	if _, linked := s.linkedAnswer(vaultSignumName, vaultNote); linked {
		if vaults, refused := s.vaultsHere(); refused != nil {
			s.logger.Warnw("The card does not say whether this node keeps notes: its vaults were not read", "error", refused.GetSays())
		} else if len(vaults) > 0 {
			kept = append(kept, keepsNotes)
		}
	}
	if _, linked := s.linkedAnswer(sessionsSignumName, sessionsTranscripts); linked && s.held != nil {
		if _, err := s.held.Serves(groundNamespace); err == nil {
			kept = append(kept, keepsTranscripts)
		}
	}
	if s.nodeDB != nil && s.saysErrorsProjects() {
		kept = append(kept, keepsErrors)
	}
	return kept
}

// 「[Opus 5.6] peersThatKeep is each peer whose card says it keeps what.」
func (s *QNTXServer) peersThatKeep(what string) []auth.Client {
	var keepers []auth.Client
	for _, peer := range s.authHandler.Peers() {
		if s.cards.keeps(peer.DID, what) {
			keepers = append(keepers, peer)
		}
	}
	return keepers
}

// 「[Opus 5.6] peerThatKeeps is the one peer whose card says it keeps what. While no card」
// 「[Opus 5.6] says it, or more than one does, it is the peer nodes.peers says serves the」
// 「[Opus 5.6] ground namespace: a peer of an older build says nothing of what it keeps.」
func (s *QNTXServer) peerThatKeeps(what string) (auth.Client, bool) {
	if s.authHandler == nil || len(s.authHandler.Peers()) == 0 {
		return auth.Client{}, false
	}
	if keepers := s.peersThatKeep(what); len(keepers) == 1 {
		return keepers[0], true
	}
	return s.groundsPeer()
}
