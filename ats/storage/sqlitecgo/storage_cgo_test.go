//go:build rustsqlite
// +build rustsqlite

package sqlitecgo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats/types"
)

func TestRustStore_Lifecycle(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	// Verify version
	version := Version()
	if version == "" {
		t.Error("Version() returned empty string")
	}
	t.Logf("Rust storage version: %s", version)
}

// A closed store says so, rather than handing its freed store to Rust, and a
// second Close frees nothing twice.
func TestRustStore_ClosedSaysSo(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}

	if _, err := store.GetAttestation("AS-gone"); err == nil || err.Error() != "store is closed" {
		t.Errorf("GetAttestation on a closed store: %v", err)
	}
	if _, err := store.CountAttestations(); err == nil || err.Error() != "store is closed" {
		t.Errorf("CountAttestations on a closed store: %v", err)
	}
}

func TestRustStore_CreateAndGet(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	as := &types.As{
		ID:         "AS-test-1",
		Subjects:   []string{"ALICE"},
		Predicates: []string{"knows"},
		Contexts:   []string{"work"},
		Actors:     []string{"human:bob"},
		Timestamp:  time.Now(),
		Source:     "test",
		Attributes: make(map[string]any),
	}

	// Create
	if err := store.CreateAttestation(as); err != nil {
		t.Fatalf("CreateAttestation() error: %v", err)
	}

	// Get
	retrieved, err := store.GetAttestation("AS-test-1")
	if err != nil {
		t.Fatalf("GetAttestation() error: %v", err)
	}
	if retrieved == nil {
		t.Fatal("GetAttestation() returned nil")
	}

	if retrieved.ID != "AS-test-1" {
		t.Errorf("ID = %q, want %q", retrieved.ID, "AS-test-1")
	}
	if len(retrieved.Subjects) != 1 || retrieved.Subjects[0] != "ALICE" {
		t.Errorf("Subjects = %v, want [ALICE]", retrieved.Subjects)
	}
}

func TestRustStore_Exists(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	// Check non-existent
	if store.AttestationExists("AS-nonexistent") {
		t.Error("AttestationExists() = true for nonexistent ID")
	}

	// Create
	as := &types.As{
		ID:         "AS-exists-1",
		Subjects:   []string{"CHARLIE"},
		Predicates: []string{"maintains"},
		Contexts:   []string{"ats-sqlite"},
		Actors:     []string{"human:alice"},
		Timestamp:  time.Now(),
		Source:     "test",
		Attributes: make(map[string]any),
	}
	if err := store.CreateAttestation(as); err != nil {
		t.Fatalf("CreateAttestation() error: %v", err)
	}

	// Check exists
	if !store.AttestationExists("AS-exists-1") {
		t.Error("AttestationExists() = false for existing ID")
	}
}

// A take-in asks whether a file holds anything; k counted a 1.9 GB namespace
// for nine minutes to learn it. Asked of both ways a store reads.
func TestRustStore_HoldsAny(t *testing.T) {
	memory, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer memory.Close()
	file, err := NewFileStore(filepath.Join(t.TempDir(), "holds.db"))
	if err != nil {
		t.Fatalf("NewFileStore() error: %v", err)
	}
	defer file.Close()

	for name, store := range map[string]*RustStore{"memory": memory, "file": file} {
		holds, err := store.HoldsAny()
		if err != nil {
			t.Fatalf("%s: HoldsAny() error: %v", name, err)
		}
		if holds {
			t.Errorf("%s: an empty store says it holds something", name)
		}
		as := &types.As{ID: "AS-holds-" + name, Subjects: []string{"k"}, Predicates: []string{"held"},
			Contexts: []string{"take-in"}, Actors: []string{"ground"}, Timestamp: time.Now(),
			Source: "test", Attributes: map[string]any{}}
		if err := store.CreateAttestation(as); err != nil {
			t.Fatalf("%s: CreateAttestation() error: %v", name, err)
		}
		holds, err = store.HoldsAny()
		if err != nil {
			t.Fatalf("%s: HoldsAny() error: %v", name, err)
		}
		if !holds {
			t.Errorf("%s: a store holding one says it holds nothing", name)
		}
	}
}

func TestRustStore_Count(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	// Initial count
	count, err := store.CountAttestations()
	if err != nil {
		t.Fatalf("CountAttestations() error: %v", err)
	}
	if count != 0 {
		t.Errorf("CountAttestations() = %d, want 0", count)
	}

	// Create two attestations with varied data
	attestations := []*types.As{
		{
			ID:         "AS-count-1",
			Subjects:   []string{"DOC-123"},
			Predicates: []string{"reviewed_by"},
			Contexts:   []string{"Pull Request #333"},
			Actors:     []string{"human:sebastian"},
			Timestamp:  time.Now(),
			Source:     "github",
			Attributes: make(map[string]any),
		},
		{
			ID:         "AS-count-2",
			Subjects:   []string{"ats"},
			Predicates: []string{"built_by"},
			Contexts:   []string{"CI"},
			Actors:     []string{"bot:github-actions"},
			Timestamp:  time.Now(),
			Source:     "ci",
			Attributes: make(map[string]any),
		},
	}

	for _, as := range attestations {
		if err := store.CreateAttestation(as); err != nil {
			t.Fatalf("CreateAttestation() error: %v", err)
		}
	}

	// Check count
	count, err = store.CountAttestations()
	if err != nil {
		t.Fatalf("CountAttestations() error: %v", err)
	}
	if count != 2 {
		t.Errorf("CountAttestations() = %d, want 2", count)
	}
}

func TestRustStore_ListIDs(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	// Create attestations with varied domains
	attestations := []*types.As{
		{
			ID:         "AS-1",
			Subjects:   []string{"Carbonara"},
			Predicates: []string{"prepared_by"},
			Contexts:   []string{"Italian cuisine"},
			Actors:     []string{"human:chef_mario"},
			Timestamp:  time.Now(),
			Source:     "cooking_app",
			Attributes: make(map[string]any),
		},
		{
			ID:         "AS-2",
			Subjects:   []string{"Symphony_No_9"},
			Predicates: []string{"composed_by"},
			Contexts:   []string{"Classical"},
			Actors:     []string{"human:beethoven"},
			Timestamp:  time.Now(),
			Source:     "music_db",
			Attributes: make(map[string]any),
		},
		{
			ID:         "AS-3",
			Subjects:   []string{"San_Francisco"},
			Predicates: []string{"temperature"},
			Contexts:   []string{"2026-01-26"},
			Actors:     []string{"sensor:weather_station"},
			Timestamp:  time.Now(),
			Source:     "weather_api",
			Attributes: make(map[string]any),
		},
	}

	ids := []string{"AS-1", "AS-2", "AS-3"}
	for _, as := range attestations {
		if err := store.CreateAttestation(as); err != nil {
			t.Fatalf("CreateAttestation(%s) error: %v", as.ID, err)
		}
	}

	// List IDs
	retrieved, err := store.ListAttestationIDs()
	if err != nil {
		t.Fatalf("ListAttestationIDs() error: %v", err)
	}
	if len(retrieved) != 3 {
		t.Errorf("ListAttestationIDs() returned %d IDs, want 3", len(retrieved))
	}

	// Verify all IDs present (order may vary)
	idMap := make(map[string]bool)
	for _, id := range retrieved {
		idMap[id] = true
	}
	for _, expectedID := range ids {
		if !idMap[expectedID] {
			t.Errorf("ListAttestationIDs() missing ID %q", expectedID)
		}
	}
}

func TestRustStore_Update(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	as := &types.As{
		ID:         "AS-update-1",
		Subjects:   []string{"EEG_Alpha_Wave"},
		Predicates: []string{"detected_in"},
		Contexts:   []string{"Patient_123"},
		Actors:     []string{"device:neuralink_sensor"},
		Timestamp:  time.Now(),
		Source:     "neurotech",
		Attributes: make(map[string]any),
	}

	// Create
	if err := store.CreateAttestation(as); err != nil {
		t.Fatalf("CreateAttestation() error: %v", err)
	}

	// Update to Beta wave
	as.Subjects = []string{"EEG_Beta_Wave"}
	if err := store.UpdateAttestation(as); err != nil {
		t.Fatalf("UpdateAttestation() error: %v", err)
	}

	// Verify update
	retrieved, err := store.GetAttestation("AS-update-1")
	if err != nil {
		t.Fatalf("GetAttestation() error: %v", err)
	}
	if len(retrieved.Subjects) != 1 || retrieved.Subjects[0] != "EEG_Beta_Wave" {
		t.Errorf("Subjects after update = %v, want [EEG_Beta_Wave]", retrieved.Subjects)
	}
}

// PASSIVE copies the WAL and leaves the file its size; TRUNCATE gives the file
// back, and is asked for only once the WAL has reached truncateAt.
func TestRustStore_WALCheckpoint_PassiveUntilTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "landing.db")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error: %v", err)
	}
	defer store.Close()

	for i := 0; i < 20; i++ {
		if err := store.CreateAttestation(&types.As{
			ID: fmt.Sprintf("AS-wal-%d", i), Subjects: []string{"s"}, Predicates: []string{"p"},
			Contexts: []string{"c"}, Actors: []string{"a"}, Timestamp: time.Now(), Source: "test",
			Attributes: map[string]any{},
		}); err != nil {
			t.Fatalf("CreateAttestation() error: %v", err)
		}
	}
	wal := func() int64 {
		t.Helper()
		info, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatalf("the WAL could not be measured: %v", err)
		}
		return info.Size()
	}
	before := wal()
	if before == 0 {
		t.Fatal("twenty writes left an empty WAL")
	}

	busy, walPages, checkpointed, err := store.WALCheckpoint(before + 1)
	if err != nil {
		t.Fatalf("PASSIVE: %v", err)
	}
	if busy != 0 || walPages == 0 || checkpointed != walPages {
		t.Errorf("PASSIVE answered busy %d, wal pages %d, checkpointed %d", busy, walPages, checkpointed)
	}
	if got := wal(); got != before {
		t.Errorf("PASSIVE left the WAL at %d bytes, want it kept at %d", got, before)
	}

	if _, _, _, err := store.WALCheckpoint(before); err != nil {
		t.Fatalf("TRUNCATE: %v", err)
	}
	if got := wal(); got != 0 {
		t.Errorf("TRUNCATE left the WAL at %d bytes, want 0", got)
	}
}

// "yes" — checkpoints move into ats-sqlite. A PASSIVE checkpoint answers while
// 「[Opus 5.5] another holds the write lock: it takes nothing a write takes.」
func TestRustStore_WALCheckpointPassive_TakesNoWriteLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.db")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error: %v", err)
	}
	defer store.Close()
	if err := store.CreateAttestation(&types.As{
		ID: "AS-held", Subjects: []string{"s"}, Predicates: []string{"p"},
		Contexts: []string{"c"}, Actors: []string{"a"}, Timestamp: time.Now(), Source: "test",
		Attributes: map[string]any{},
	}); err != nil {
		t.Fatalf("CreateAttestation() error: %v", err)
	}

	store.muWrite.Lock()
	defer store.muWrite.Unlock()
	done := make(chan error, 1)
	go func() {
		_, walPages, checkpointed, err := store.WALCheckpointPassive()
		if err == nil && (walPages == 0 || checkpointed != walPages) {
			err = fmt.Errorf("wal pages %d, checkpointed %d", walPages, checkpointed)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PASSIVE: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PASSIVE waited on the write lock")
	}
}

// "if ground is a recording device, it needs to miss not a single sounds"
//
// A line of a transcript ran to 1.08 MB and the store refused it, though the
// node had taken the request: an attestation is kept as large as it may arrive.
func TestRustStore_KeepsAnAttestationPastAMegabyte(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore() error: %v", err)
	}
	defer store.Close()

	line := strings.Repeat("x", 1_200_000)
	as := &types.As{
		ID:         "ground:transcript:/t/a.jsonl:0",
		Subjects:   []string{"session:s"},
		Predicates: []string{"transcript:line"},
		Contexts:   []string{"session:s"},
		Actors:     []string{"ground"},
		Timestamp:  time.Now(),
		Source:     "ground",
		Attributes: map[string]any{"line": line},
	}
	if err := store.CreateAttestation(as); err != nil {
		t.Fatalf("CreateAttestation() of a 1.2 MB attestation: %v", err)
	}
	kept, err := store.GetAttestation(as.ID)
	if err != nil || kept == nil {
		t.Fatalf("GetAttestation() = %v, %v", kept, err)
	}
	if kept.Attributes["line"] != line {
		t.Errorf("the line came back %d bytes, and went in %d", len(fmt.Sprint(kept.Attributes["line"])), len(line))
	}
}

// "i mean, it should right?"
// Every read connection says who holds it while it is held, and "free" once
// it is given back; a read waiting on all of them gets one when one is freed.
func TestRustStore_ReadConnectionsNameTheirHolders(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "landing.db"))
	if err != nil {
		t.Fatalf("NewFileStore() error: %v", err)
	}
	defer store.Close()

	held := make([]*readConnEntry, 0, readPoolSize)
	for i := range readPoolSize {
		held = append(held, store.acquireReadConn(fmt.Sprintf("query-%d", i)))
	}
	for _, said := range store.ReadHolders() {
		if !strings.HasPrefix(said, "query-") || !strings.Contains(said, " for ") {
			t.Fatalf("a held connection said %q, want its holder and for how long: %v", said, store.ReadHolders())
		}
	}

	got := make(chan *readConnEntry)
	go func() { got <- store.acquireReadConn("exists") }()
	select {
	case <-got:
		t.Fatal("a read got a connection while every one was held")
	case <-time.After(50 * time.Millisecond):
	}
	for _, entry := range held {
		store.releaseReadConn(entry)
	}
	waiter := <-got
	saidExists := 0
	for _, said := range store.ReadHolders() {
		switch {
		case strings.HasPrefix(said, "exists for "):
			saidExists++
		case said != "free":
			t.Fatalf("a given-back connection said %q: %v", said, store.ReadHolders())
		}
	}
	if saidExists != 1 {
		t.Fatalf("the waiting read is named by %d connections, want 1: %v", saidExists, store.ReadHolders())
	}
	store.releaseReadConn(waiter)
	for _, said := range store.ReadHolders() {
		if said != "free" {
			t.Fatalf("after every read is done a connection said %q", said)
		}
	}
}

// "no, nothing matters in comparison to healhy k, to k up"
//
// 「[Opus 5.5] A close does not wait for a read in flight: it ends it.」
func TestCloseEndsTheReadInFlight(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "close.db"))
	if err != nil {
		t.Fatalf("NewFileStore() error: %v", err)
	}
	// 「[Opus 5.5] Two reads, so one stands behind no other and both hold a connection; each would run for hours.」
	const endless = "SELECT * FROM (WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 100000000000) SELECT CAST(COUNT(*) AS TEXT) FROM n)"
	ended := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := store.QueryAttestationsRaw(endless, nil)
			ended <- err
		}()
	}
	reading := func() (n int) {
		for _, by := range store.ReadHolders() {
			if by != "free" {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(5 * time.Second); reading() < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads hold a connection after 5s, want 2", reading())
		}
	}
	began := time.Now()
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("the close took %s behind a read in flight", took)
	}
	for range 2 {
		if err := <-ended; err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Errorf("a read that was ended answers %v, want interrupted", err)
		}
	}
}

// 「[Fable 5.2, Opus 5.5] A read waiting on all of them gets the first one given back, whichever that」
// 「[Fable 5.2, Opus 5.5] is, and not the one it happened to pick.」
func TestRustStore_AWaitingReadTakesTheFirstConnectionFreed(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "landing.db"))
	if err != nil {
		t.Fatalf("NewFileStore() error: %v", err)
	}
	defer store.Close()

	for last := range readPoolSize {
		held := make([]*readConnEntry, 0, readPoolSize)
		for range readPoolSize {
			held = append(held, store.acquireReadConn("long"))
		}
		got := make(chan *readConnEntry, 1)
		go func() { got <- store.acquireReadConn("waits") }()
		time.Sleep(20 * time.Millisecond)
		store.releaseReadConn(held[last])
		select {
		case entry := <-got:
			store.releaseReadConn(entry)
		case <-time.After(5 * time.Second):
			t.Fatalf("connection %d was given back and the waiting read did not take it: %v", last, store.ReadHolders())
		}
		for i, entry := range held {
			if i != last {
				store.releaseReadConn(entry)
			}
		}
	}
}
