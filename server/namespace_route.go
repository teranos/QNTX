package server

import (
	"net/http"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// footing is whether an admission may stand in a namespace, asked at the same
// door a write goes through. Not served is 404, switched off or given no storage is 409.
func (s *QNTXServer) footing(admitted auth.Admission, namespace string) (int, string) {
	_, err := s.held.Universe(admitted, namespace)
	if err == nil {
		return 0, ""
	}
	var off namespaces.Disabled
	var storeless namespaces.NoStorage
	if errors.As(err, &off) || errors.As(err, &storeless) {
		return http.StatusConflict, err.Error()
	}
	var notServed namespaces.NotServed
	var ambiguous namespaces.Ambiguous
	if errors.As(err, &notServed) || errors.As(err, &ambiguous) {
		return http.StatusNotFound, err.Error()
	}
	return http.StatusInternalServerError, governance.Say("could-not-tell-whether-may-be-stood", "namespace", namespace, "error", err.Error())
}

// storeFor returns the attestation store this request acts in.
//
// Namespaces are their own universes and nothing crosses (ADR-026), so where a
// request acts is a fact about the caller. Nothing a request carries names it.
func (s *QNTXServer) storeFor(r *http.Request) (ats.AttestationStore, error) {
	admitted, gated := auth.AdmissionFrom(r.Context())
	u, err := s.universeFor(admitted, gated)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// universeFor is the universe an admission acts in, whole.
//
// A socket outlives the request that opened it, so a connection holds what it
// was admitted as and asks here. storeFor is this and then its attestations.
func (s *QNTXServer) universeFor(admitted auth.Admission, gated bool) (*namespaces.Universe, error) {
	// Not gated is a stranger on an ANYONE route, or a handler wired past the
	// gate. A node without auth admits its one caller at the gate (gate).
	if !gated {
		return nil, namespaces.ReachesNothing{}
	}
	if !admitted.ReachesAStore() {
		return nil, namespaces.ReachesNothing{}
	}
	namespace, stands := s.namespaceOf(admitted)
	if !stands {
		return nil, namespaces.ReachesNothing{}
	}
	return s.held.Universe(admitted, namespace)
}

// namespaceOf is the universe this caller is in.
//
// A token names where it may act when it is minted, and acts there. A session
// acts in the namespace of the door its person registered at (ADR-032).
//
// ROOT and SUPER reach every namespace the node serves, and which one they act
// in is where they are standing — the rectangle in the namespaces bar.
//
// The reading is auth.StandingIn's, which is also what GET /i/ answers, so the
// rectangle a person sees is the namespace their writes land in.
func (s *QNTXServer) namespaceOf(admitted auth.Admission) (string, bool) {
	return auth.StandingIn(admitted, s.authHandler.StandingOf(admitted.UserID))
}
