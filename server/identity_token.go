package server

import "github.com/teranos/QNTX/server/auth"

// IdentityToken is the node itself saying who it is to audience, for a record
// the node logs in to.
func (s *QNTXServer) IdentityToken(audience string) (string, error) {
	i, err := s.theIssuer()
	if err != nil {
		return "", err
	}
	return i.identityTokenFor(s.nodeDID.DID, auth.NamespaceSystem, audience)
}
