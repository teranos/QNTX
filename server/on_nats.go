package server

import (
	"net/http"

	"github.com/teranos/QNTX/internal/overnats"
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
		return errors.Newf("am.toml names NATS at %s, and this node has no key to be there under", url)
	}
	link, err := overnats.Open(url, s.nodeDID.DID, s.nodeDID.PrivateKey, s.logger)
	if err != nil {
		return err
	}
	if err := link.Serve(served); err != nil {
		link.Close()
		return err
	}
	s.overNATS = link
	if s.authHandler != nil {
		s.authHandler.SetOverNATS(link)
	}
	return nil
}
