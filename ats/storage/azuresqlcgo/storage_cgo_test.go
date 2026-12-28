//go:build cgo && rustazuresql

package azuresqlcgo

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

// 「[Opus 5.6] open is a store in a namespace no other test touches, on the SQL Server」
// 「[Opus 5.6] QNTX_AZURESQL names. Unset is a failure: a test that passes without a」
// 「[Opus 5.6] database says nothing.」
func open(t *testing.T) *AzureSQLStore {
	t.Helper()
	url := os.Getenv("QNTX_AZURESQL")
	if url == "" {
		t.Fatal("QNTX_AZURESQL names no SQL Server to test against")
	}
	ns := fmt.Sprintf("go%d_%d", os.Getpid(), time.Now().UnixNano())
	store, err := NewAzureSQLStore(url, ns, nil)
	if err != nil {
		t.Fatalf("NewAzureSQLStore in %s: %v", ns, err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return store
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
	store := open(t)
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
// 「[Opus 5.6] reach the record through WriteFile and GetAttestations.」
func TestTheRecordTakesWhatALandingFileSends(t *testing.T) {
	store := open(t)
	early, late := time.UnixMilli(1000), time.UnixMilli(2000)
	batch := []*types.As{attestation("AS-1", "ALICE", early), attestation("AS-2", "BOB", late)}
	for range 2 {
		wrote, err := store.WriteFile(batch)
		if err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if wrote != len(batch) {
			t.Errorf("WriteFile = %d, want %d", wrote, len(batch))
		}
	}
	if n, err := store.CountAttestations(); err != nil || n != 2 {
		t.Errorf("CountAttestations = %d, %v; want 2", n, err)
	}
	since, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.BoundAt(late), TimeEnd: types.Unbounded(), Limit: ats.EveryRow})
	if err != nil {
		t.Fatalf("GetAttestations: %v", err)
	}
	if len(since) != 1 || since[0].ID != "AS-2" {
		t.Errorf("GetAttestations since %v = %v", late, since)
	}
}

// 「[Opus 5.6] A token is asked for before every call, and a call without one says why.」
func TestEveryCallLogsIn(t *testing.T) {
	asked := 0
	store, err := NewAzureSQLStore("Server=tcp:127.0.0.1,1;Database=none", "nowhere", func(context.Context) (string, error) {
		asked++
		return "", errors.New("the node has no identity")
	})
	if err != nil {
		t.Fatalf("NewAzureSQLStore reached for the database: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	for range 2 {
		if _, err := store.CountAttestations(); err == nil || !strings.Contains(err.Error(), "the node has no identity") {
			t.Errorf("CountAttestations = %v, want why there is no token", err)
		}
	}
	if asked != 2 {
		t.Errorf("asked for a token %d times, want 2", asked)
	}
}
