package server

import (
	"net/http"

	"github.com/teranos/QNTX/internal/overnats"
	"github.com/teranos/QNTX/internal/version"
	errors "github.com/teranos/sacred-error"
)

// "why are we still not married to NATS, its good stuff, use it"
//
// 「[Opus 5.6] goOnNATS puts the node on the NATS am.toml names: its peers are asked over it, and what」
// 「[Opus 5.6] they ask is answered by served, the same gate HTTP goes through. None named: nothing changes.」
func (s *QNTXServer) goOnNATS(served http.Handler) error {
	url := s.deps.cfg.NATS.URL
	if url == "" {
		return nil
	}
	if s.nodeDID == nil {
		return errors.New("am.toml names a NATS, and this node has no key to be there under")
	}
	// 「[Opus 5.6] A node without a login takes everybody at its loopback for ROOT, and on NATS it would」
	// 「[Opus 5.6] take everybody there for ROOT.」
	if !s.authEnabled {
		return errors.New("am.toml names a NATS, and this node asks nobody who they are (auth.enabled = false)")
	}
	link, err := overnats.Open(url, s.nodeDID.DID, s.nodeDID.PrivateKey, s.logger)
	if err != nil {
		return err
	}
	// 「[Opus 5.6] Before anything is served, so nothing asks a peer while this is written.」
	s.authHandler.SetOverNATS(link)
	s.overNATS = link
	s.handsOver.Store(link)
	if err := link.Serve(version.VersionTag, served); err != nil {
		return err
	}
	if s.deps.cfg.Mail.SES.Enabled {
		return link.Offer(mailWork, s.mailForAnother)
	}
	return nil
}
