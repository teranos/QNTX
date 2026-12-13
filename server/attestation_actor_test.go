package server

import (
	"encoding/json"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/server/auth"
	"go.uber.org/zap"
)

const (
	tokenDID = "did:key:ztoken"
	nodeDID  = "did:key:znode"
)

// writingAs posts one attestation through the real handler as the given caller.
func writingAs(t *testing.T, caller *auth.Admission, body string) (ats.AttestationStore, *httptest.ResponseRecorder) {
	t.Helper()
	s, store := writingServer(t)
	return store, postAs(s, caller, body)
}

// writingServer is a node with a store to write to and nothing else.
func writingServer(t *testing.T) (*QNTXServer, ats.AttestationStore) {
	t.Helper()
	store, db := createTestStore(t)
	s := &QNTXServer{pluginRegistry: plugin.GetDefaultRegistry(), nodeDB: db, logger: zap.NewNop().Sugar(),
		nodeDID: &nodedid.Handler{DID: nodeDID}}
	s.held = servingOne(db, store)
	return s, store
}

// postAs posts one attestation to s through the real handler as the given caller.
func postAs(s *QNTXServer, caller *auth.Admission, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/attestations", jsonBody(body))
	if caller != nil {
		req = req.WithContext(auth.WithAdmission(req.Context(), *caller))
	}
	rec := httptest.NewRecorder()
	s.handleCreateAttestation(rec, req)
	return rec
}

// actorsOf reads back the actors the handler wrote — `by` in AX.
func actorsOf(t *testing.T, store ats.AttestationStore, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	var said struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &said); err != nil {
		t.Fatalf("the response did not parse: %v", err)
	}
	found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: 10})
	if err != nil {
		t.Fatalf("GetAttestations: %v", err)
	}
	for _, as := range found {
		if as.ID == said.ID {
			return as.Actors
		}
	}
	t.Fatalf("the attestation %s the handler said it created is not there", said.ID)
	return nil
}

// A token whose DID holds a role saying `noted`: what it may write is a line,
// not a list on the credential (ADR-034).
func tokenAdmission() *auth.Admission {
	admitted := auth.Admitted(auth.LevelToken, auth.NamespaceDefault())
	admitted.Grant = &auth.Grant{DID: tokenDID, Level: auth.LevelAttestor}
	admitted = auth.Saying(admitted, auth.Words{Write: []string{"noted"}, Read: []string{"noted"}})
	return &admitted
}

// TOKATTEST: each token is its own actor.
func TestATokenIsItsOwnActor(t *testing.T) {
	store, rec := writingAs(t, tokenAdmission(),
		`{"subjects":["qntx"],"predicates":["noted"],"actors":[]}`)

	actors := actorsOf(t, store, rec)
	if len(actors) != 1 || actors[0] != tokenDID {
		t.Fatalf("actors = %v, want the token's own DID alone", actors)
	}
}

// Its own, not the only one. Two actors can make contradictory claims about
// the same subject and both are valid, so what a caller names stands after it.
func TestWhatTheCallerNamesStandsAfterTheToken(t *testing.T) {
	store, rec := writingAs(t, tokenAdmission(),
		`{"subjects":["qntx"],"predicates":["noted"],"actors":["ground","claude"]}`)

	actors := actorsOf(t, store, rec)
	want := []string{tokenDID, "ground", "claude"}
	if len(actors) != len(want) {
		t.Fatalf("actors = %v, want %v", actors, want)
	}
	for i, name := range want {
		if actors[i] != name {
			t.Fatalf("actors = %v, want %v — the DID leads and the rest keep their order", actors, want)
		}
	}
}

// A session carries no grant. Nothing is prepended, or every attestation a
// person writes would gain an actor that is not a token.
func TestASessionAddsNoActor(t *testing.T) {
	session := auth.Admitted(auth.LevelSuper)
	session.Identity = "https://mastodon.example/@tim"
	store, rec := writingAs(t, &session,
		`{"subjects":["qntx"],"predicates":["noted"],"actors":["tim"]}`)

	actors := actorsOf(t, store, rec)
	if len(actors) != 1 || actors[0] != "tim" {
		t.Fatalf("actors = %v, want only what the caller named", actors)
	}
}

// "the node"
//
// authors what its caller named nobody for: a person naming no actor.
func TestTheNodeAuthorsWhatACallerNamedNobodyFor(t *testing.T) {
	session := auth.Admitted(auth.LevelSuper)
	session.Identity = "https://mastodon.example/@tim"
	store, rec := writingAs(t, &session, `{"subjects":["qntx"],"predicates":["noted"],"actors":[]}`)

	actors := actorsOf(t, store, rec)
	if len(actors) != 1 || actors[0] != nodeDID {
		t.Fatalf("actors = %v, want the node's DID", actors)
	}
}

// A timestamp of 0 is 1970, and only one left out is the moment of arrival.
func TestATimestampOfZeroIsZero(t *testing.T) {
	store, rec := writingAs(t, tokenAdmission(),
		`{"subjects":["qntx"],"predicates":["noted"],"timestamp":0}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: 1})
	if err != nil || len(found) != 1 {
		t.Fatalf("read back %v, %v", found, err)
	}
	if found[0].Timestamp.Unix() != 0 {
		t.Fatalf("a timestamp of 0 was written as %v", found[0].Timestamp)
	}
}
