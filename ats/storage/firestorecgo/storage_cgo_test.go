//go:build cgo && rustfirestore

package firestorecgo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] named is the Firestore a test runs against: the emulator」
// 「[Opus 5.6] scripts/with-firestore.sh starts and names, or Google's own, when」
// 「[Opus 5.6] QNTX_FIRESTORE_PROJECT names a project and QNTX_FIRESTORE_TOKEN lets in to it.」
func named(t *testing.T) (at, project, token string) {
	t.Helper()
	if host := os.Getenv("FIRESTORE_EMULATOR_HOST"); host != "" {
		return "http://" + host, "demo-qntx", "owner"
	}
	project, token = os.Getenv("QNTX_FIRESTORE_PROJECT"), os.Getenv("QNTX_FIRESTORE_TOKEN")
	if project == "" || token == "" {
		t.Fatal("no Firestore is named to test against; run under scripts/with-firestore.sh")
	}
	return Google, project, token
}

// 「[Opus 5.6] open is a store in a namespace no other test touches.」
func open(t *testing.T, token Token) *FirestoreStore {
	t.Helper()
	at, project, _ := named(t)
	store, err := NewFirestoreStore(at, project, fmt.Sprintf("Go %d", time.Now().UnixNano()), token)
	if err != nil {
		t.Fatalf("NewFirestoreStore: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return store
}

func letsIn(t *testing.T) Token {
	_, _, token := named(t)
	return func(context.Context) (string, error) { return token, nil }
}

func attestation(id, subject string, at time.Time) *types.As {
	return &types.As{
		ID:         id,
		Subjects:   []string{subject},
		Predicates: []string{"knows"},
		Contexts:   []string{"work"},
		Actors:     []string{"human:bob"},
		Timestamp:  at,
		Source:     "test",
		Attributes: map[string]any{"k": "v"},
		CreatedAt:  at,
	}
}

func TestAnAttestationRoundTrips(t *testing.T) {
	store := open(t, letsIn(t))
	at := time.UnixMilli(1_700_000_000_000)
	if err := store.CreateAttestation(attestation("AS-1", "ALICE", at)); err != nil {
		t.Fatalf("CreateAttestation: %v", err)
	}
	got, err := store.GetAttestation("AS-1")
	if err != nil {
		t.Fatalf("GetAttestation: %v", err)
	}
	if got.Subjects[0] != "ALICE" || !got.Timestamp.Equal(at) || got.Attributes["k"] != "v" {
		t.Errorf("got %+v", got)
	}
	if !store.AttestationExists("AS-1") || store.AttestationExists("AS-2") {
		t.Error("AttestationExists answered wrong")
	}
	if _, err := store.GetAttestation("AS-2"); err == nil {
		t.Error("GetAttestation of an id not held answered no error")
	}
}

// 「[Opus 5.6] TestTheRecordTakesWhatALandingFileSends: storage.SendOut and storage.TakeIn」
// 「[Opus 5.6] reach the record through WriteFile and GetAttestations, and what they carry」
// 「[Opus 5.6] is more than one request or one page does.」
func TestTheRecordTakesWhatALandingFileSends(t *testing.T) {
	store := open(t, letsIn(t))
	batch := make([]*types.As, 0, written+2)
	for n := range cap(batch) {
		batch = append(batch, attestation(fmt.Sprintf("AS-%d", n), "ALICE", time.UnixMilli(int64(n))))
	}
	for range 2 {
		wrote, err := store.WriteFile(batch)
		if err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if wrote != len(batch) {
			t.Errorf("WriteFile = %d, want %d", wrote, len(batch))
		}
	}
	if n, err := store.CountAttestations(); err != nil || n != len(batch) {
		t.Errorf("CountAttestations = %d, %v; want %d", n, err, len(batch))
	}
	whole, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: ats.EveryRow})
	if err != nil {
		t.Fatalf("GetAttestations: %v", err)
	}
	if len(whole) != len(batch) {
		t.Fatalf("the whole record answered %d, want %d", len(whole), len(batch))
	}
	for n, as := range whole {
		if want := batch[len(batch)-1-n].ID; as.ID != want {
			t.Fatalf("answer %d is %s, want %s: newest first", n, as.ID, want)
		}
	}
	last := batch[len(batch)-1]
	since, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.BoundAt(last.Timestamp), TimeEnd: types.Unbounded(), Limit: ats.EveryRow})
	if err != nil {
		t.Fatalf("GetAttestations: %v", err)
	}
	if len(since) != 1 || since[0].ID != last.ID {
		t.Errorf("GetAttestations since %v = %v", last.Timestamp, since)
	}
}

// 「[Opus 5.6] Google's token lasts an hour, and a namespace is open for weeks.」
func TestATokenPastItsTimeIsAskedForAgain(t *testing.T) {
	asked := 0
	letIn := letsIn(t)
	store := open(t, func(ctx context.Context) (string, error) { asked++; return letIn(ctx) })
	for range 2 {
		if _, err := store.CountAttestations(); err != nil {
			t.Fatalf("CountAttestations: %v", err)
		}
	}
	if asked != 1 {
		t.Errorf("a token that stands was asked for %d times", asked)
	}
	store.letInAt = time.Now().Add(-tokenStands)
	if _, err := store.CountAttestations(); err != nil {
		t.Fatalf("CountAttestations: %v", err)
	}
	if asked != 2 {
		t.Errorf("after its time the token was asked for %d times, want 2", asked)
	}
}

func TestANodeGoogleDoesNotLetInIsToldSo(t *testing.T) {
	at, project, _ := named(t)
	_, err := NewFirestoreStore(at, project, "pond", func(context.Context) (string, error) {
		return "", errors.New("the node is not connected to Google Cloud")
	})
	if err == nil || !strings.Contains(err.Error(), "not connected to Google Cloud") {
		t.Errorf("NewFirestoreStore = %v", err)
	}
}
