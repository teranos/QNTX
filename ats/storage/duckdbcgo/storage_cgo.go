//go:build cgo && rustduckdb

// Package duckdbcgo provides a CGO wrapper for the Rust ats-duckdb storage backend.
//
// Peer of sqlitecgo. Links the ats-duckdb static library and exposes the
// Rust DuckdbStore through Go types. See ADR-024.
//
// Build requirements:
//   - Rust toolchain: cargo build -p ats-duckdb --features ffi --lib
//   - CGO enabled (CGO_ENABLED=1)
//   - Nix-provided libduckdb (see flake.nix; no bundled compile)
//   - `rustduckdb` build tag (this file is gated so Go tests that don't have
//     libats_duckdb.a available skip it cleanly, mirroring the rustsqlite tag).
package duckdbcgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-duckdb/include
#cgo linux LDFLAGS: -L${SRCDIR}/../../../target/release -lats_duckdb -lduckdb -lpthread -ldl -lm
#cgo darwin LDFLAGS: -L${SRCDIR}/../../../target/release -lats_duckdb -lduckdb -lpthread -ldl -lm

#include "duckdb_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"sync"
	"unsafe"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

// DuckdbStore wraps the Rust-owned DuckDB attestation store.
//
// Concurrency: DuckDB is single-writer by default; a single mutex serializes
// all mutating operations. Reads currently share the same mutex — refined
// once the flush layer lands.
type DuckdbStore struct {
	ptr      unsafe.Pointer // *C.DuckdbStore
	location string
	mu       sync.Mutex
}

// NewDuckdbStore opens a DuckDB-backed store for a namespace at the given
// location URL (e.g. "s3://bucket/prefix" or "file:///path"). Attestations
// land under the namespace and a store reads no other.
func NewDuckdbStore(location, namespace string) (*DuckdbStore, error) {
	cLoc := C.CString(location)
	defer C.free(unsafe.Pointer(cLoc))
	cNamespace := C.CString(namespace)
	defer C.free(unsafe.Pointer(cNamespace))

	var said *C.char
	ptr := C.duckdb_storage_new(cLoc, cNamespace, &said)
	if ptr == nil {
		return nil, reasonf(said, "failed to open DuckDB store at %s for %s", location, namespace)
	}
	return &DuckdbStore{ptr: unsafe.Pointer(ptr), location: location}, nil
}

// Location returns the URL this store was configured with.
func (s *DuckdbStore) Location() string {
	return s.location
}

// Close frees the underlying Rust store. Safe to call multiple times.
func (s *DuckdbStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ptr == nil {
		return nil
	}
	C.duckdb_storage_free((*C.DuckdbStore)(s.ptr))
	s.ptr = nil
	return nil
}

// CreateAttestation stores an attestation.
func (s *DuckdbStore) CreateAttestation(as *types.As) error {
	jsonBytes, err := toRustJSON(as)
	if err != nil {
		return errors.Wrapf(err, "failed to marshal attestation %s", as.ID)
	}

	cJson := C.CString(string(jsonBytes))
	defer C.free(unsafe.Pointer(cJson))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_put((*C.DuckdbStore)(s.ptr), cJson)
	defer C.duckdb_storage_result_free(result)

	if !result.success {
		return failed(result.error_msg, "duckdb put failed for %s", as.ID)
	}
	return nil
}

// GetAttestation retrieves an attestation by ID. Returns (nil, nil) if not found.
func (s *DuckdbStore) GetAttestation(id string) (*types.As, error) {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_get((*C.DuckdbStore)(s.ptr), cID)
	defer C.duckdb_attestation_result_free(result)

	if !result.success {
		return nil, failed(result.error_msg, "duckdb get failed for %s", id)
	}
	if result.attestation_json == nil {
		// An admitted exemption, not an oversight. Every caller of this method
		// checks the nil: server.go and embeddings/handler.go each turn it into
		// ErrNotFound at the boundary, and engine.go skips it. The watcher store
		// made this same answer and its callers did not check, which is what
		// took the node down — so this stays exempt only while that list holds.
		//
		// sqlitecgo returns an error here instead. Two implementations of one
		// interface disagreeing is the shape of that outage; reconciling them is
		// its own work, because GetAttestationsByIDs treats the two differently.
		return nil, nil //nolint:nilnil // contract is documented above; all three callers check
	}

	jsonStr := C.GoString(result.attestation_json)
	as, err := fromRustJSON([]byte(jsonStr))
	if err != nil {
		return nil, errors.Wrapf(err, "failed to unmarshal attestation JSON for %s", id)
	}
	return as, nil
}

// GetAttestationsByIDs resolves many ids in one statement. Ids that are not
// held are absent from the result, so callers match on ID rather than order.
func (s *DuckdbStore) GetAttestationsByIDs(ids []string) ([]*types.As, error) {
	if len(ids) == 0 {
		return []*types.As{}, nil
	}

	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to marshal %d attestation ids", len(ids))
	}

	cIDs := C.CString(string(idsJSON))
	defer C.free(unsafe.Pointer(cIDs))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_get_many((*C.DuckdbStore)(s.ptr), cIDs)
	defer C.duckdb_attestation_result_free(result)

	if !result.success {
		return nil, failed(result.error_msg, "duckdb get_many failed for %d ids", len(ids))
	}
	if result.attestation_json == nil {
		return []*types.As{}, nil
	}

	jsonStr := C.GoString(result.attestation_json)
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &raws); err != nil {
		return nil, errors.Wrapf(err, "failed to parse attestation array for %d ids", len(ids))
	}

	out := make([]*types.As, 0, len(raws))
	for _, r := range raws {
		as, err := fromRustJSON([]byte(r))
		if err != nil {
			return nil, errors.Wrap(err, "failed to convert attestation from Rust JSON")
		}
		out = append(out, as)
	}
	return out, nil
}

// AttestationExists returns whether an attestation with the given ID exists.
// Returns false on any error (surface errors through GetAttestation if you need them).
func (s *DuckdbStore) AttestationExists(id string) bool {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_exists((*C.DuckdbStore)(s.ptr), cID)
	defer C.duckdb_storage_result_free(result)

	return bool(result.success)
}

// DeleteAttestation removes an attestation. Returns nil if it didn't exist.
func (s *DuckdbStore) DeleteAttestation(id string) error {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_delete((*C.DuckdbStore)(s.ptr), cID)
	defer C.duckdb_storage_result_free(result)

	if !result.success {
		if result.error_msg != nil && C.GoString(result.error_msg) == "not found" {
			return nil
		}
		return failed(result.error_msg, "duckdb delete failed for %s", id)
	}
	return nil
}

// CountAttestations returns the total number of attestations.
func (s *DuckdbStore) CountAttestations() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_count((*C.DuckdbStore)(s.ptr))
	defer C.duckdb_count_result_free(result)

	if !result.success {
		return 0, failed(result.error_msg, "duckdb count failed")
	}
	return int(result.count), nil
}

// Clear removes all attestations from the store.
func (s *DuckdbStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_clear((*C.DuckdbStore)(s.ptr))
	defer C.duckdb_storage_result_free(result)

	if !result.success {
		return failed(result.error_msg, "duckdb clear failed")
	}
	return nil
}

// GetAttestations retrieves attestations matching the filter. Satisfies
// ats/storage.QueryableStore so AtsStore.GetAttestations delegates here
// instead of returning "backend does not implement filter queries yet".
//
// The filter is serialized to JSON in the same shape sqlitecgo uses
// (time.Time → int64 unix milliseconds, omitempty on slices/strings) and
// passed to duckdb_storage_query, which returns a JSON array of attestations.
func (s *DuckdbStore) GetAttestations(filter ats.AttestationFilter) ([]*types.As, error) {
	rustFilter := struct {
		Subjects   []string `json:"subjects,omitempty"`
		Predicates []string `json:"predicates,omitempty"`
		Contexts   []string `json:"contexts,omitempty"`
		Actors     []string `json:"actors,omitempty"`
		Source     string   `json:"source,omitempty"`
		TimeStart  *int64   `json:"time_start,omitempty"`
		TimeEnd    *int64   `json:"time_end,omitempty"`
		Limit      int      `json:"limit"`
	}{
		Subjects:   filter.Subjects,
		Predicates: filter.Predicates,
		Contexts:   filter.Contexts,
		Actors:     filter.Actors,
		Source:     filter.Source,
		Limit:      filter.Limit,
	}
	// Rust reads an unbounded side as the field left out; a side naming
	// neither is refused.
	start, starts, err := filter.TimeStart.At("start")
	if err != nil {
		return nil, err
	}
	end, ends, err := filter.TimeEnd.At("end")
	if err != nil {
		return nil, err
	}
	if starts {
		ms := start.UnixMilli()
		rustFilter.TimeStart = &ms
	}
	if ends {
		ms := end.UnixMilli()
		rustFilter.TimeEnd = &ms
	}

	filterJSON, err := json.Marshal(rustFilter)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal filter")
	}

	cFilter := C.CString(string(filterJSON))
	defer C.free(unsafe.Pointer(cFilter))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_query((*C.DuckdbStore)(s.ptr), cFilter)
	defer C.duckdb_attestation_result_free(result)

	if !result.success {
		return nil, failed(result.error_msg, "duckdb query failed")
	}
	if result.attestation_json == nil {
		return []*types.As{}, nil
	}

	jsonStr := C.GoString(result.attestation_json)
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &raws); err != nil {
		return nil, errors.Wrap(err, "failed to parse attestation array")
	}

	out := make([]*types.As, 0, len(raws))
	for _, r := range raws {
		as, err := fromRustJSON([]byte(r))
		if err != nil {
			return nil, errors.Wrap(err, "failed to convert attestation from Rust JSON")
		}
		out = append(out, as)
	}
	return out, nil
}

// Flush writes buffered attestations to a new Parquet file at
// <location>/attestations/<millis>-<uuid>.parquet and clears the buffer.
// A no-op if the buffer is empty. Called on a fixed interval by the caller
// and at shutdown; the Rust store also flushes from Drop as a safety net.
//
// Answers the rows written.
func (s *DuckdbStore) Flush() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_flush((*C.DuckdbStore)(s.ptr))
	defer C.duckdb_count_result_free(result)

	if !result.success {
		return 0, failed(result.error_msg, "duckdb flush failed")
	}
	return int(result.count), nil
}

// WriteFile writes the attestations handed in as one new Parquet file and
// answers the rows written. No id is looked up: the landing file they came
// from already refused duplicates (ADR-037).
func (s *DuckdbStore) WriteFile(attestations []*types.As) (int, error) {
	if len(attestations) == 0 {
		return 0, nil
	}
	raws := make([]json.RawMessage, 0, len(attestations))
	for _, as := range attestations {
		raw, err := toRustJSON(as)
		if err != nil {
			return 0, errors.Wrapf(err, "failed to marshal attestation %s", as.ID)
		}
		raws = append(raws, raw)
	}
	batch, err := json.Marshal(raws)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to marshal a batch of %d attestations", len(attestations))
	}

	cBatch := C.CString(string(batch))
	defer C.free(unsafe.Pointer(cBatch))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_write_file((*C.DuckdbStore)(s.ptr), cBatch)
	defer C.duckdb_count_result_free(result)

	if !result.success {
		return 0, failed(result.error_msg, "duckdb write of %d attestations failed", len(attestations))
	}
	return int(result.count), nil
}

// Compact is compaction as ADR-024 declares it, for this namespace. Answers
// the files merged and the bytes of the file the merge wrote, zero of each
// when the namespace was not crowded.
//
// Holds the same mutex every write and read holds, because the files it
// replaces are what those reads and writes are reaching for.
func (s *DuckdbStore) Compact() (files int, bytes uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_compact((*C.DuckdbStore)(s.ptr))
	defer C.duckdb_merged_result_free(result)

	if !result.success {
		return 0, 0, failed(result.error_msg, "duckdb compaction failed")
	}
	return int(result.files), uint64(result.bytes), nil
}

// 「[Opus 5.6] Files is the Parquet files the namespace holds, by path (storage.FiledRecord).」
func (s *DuckdbStore) Files() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return filesFrom(C.duckdb_storage_files((*C.DuckdbStore)(s.ptr)), "duckdb file listing failed")
}

// 「[Opus 5.6] HeldFiles is those of them the landing file holds every row of (storage.FiledRecord).」
func (s *DuckdbStore) HeldFiles() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return filesFrom(C.duckdb_storage_held_files((*C.DuckdbStore)(s.ptr)), "duckdb did not say which files are held")
}

// 「[Opus 5.6] HoldFiles says which those are (storage.FiledRecord).」
func (s *DuckdbStore) HoldFiles(files []string) error {
	if files == nil {
		files = []string{}
	}
	named, err := json.Marshal(files)
	if err != nil {
		return errors.Wrapf(err, "failed to marshal the paths of %d files", len(files))
	}
	cNamed := C.CString(string(named))
	defer C.free(unsafe.Pointer(cNamed))

	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_hold_files((*C.DuckdbStore)(s.ptr), cNamed)
	defer C.duckdb_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "duckdb did not take the paths of %d files", len(files))
	}
	return nil
}

func filesFrom(result C.FilesResultC, whenFailed string) ([]string, error) {
	defer C.duckdb_files_result_free(result)

	if !result.success {
		return nil, failed(result.error_msg, whenFailed)
	}
	raw := C.GoString(result.files_json)
	var files []string
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return nil, errors.Wrapf(err, "the store's file paths are %d bytes and did not parse", len(raw))
	}
	return files, nil
}

// Asked is one reader, one kind of request, and how many of them the store
// has made of its location. Of is the name make parity gives the same thing,
// so a row here and a row there are about one subject.
type Asked struct {
	Of      string `json:"of"`
	Request string `json:"request"`
	Count   int64  `json:"count"`
}

// Requests answers what the store has asked its location for since it opened.
// A running total: this number has more than one reader, and a caller wanting
// an interval subtracts what it saw last.
//
// S3 prices a request and not a statement (ADR-024, Consequences), and the
// two are not the same number: a listing is one request per page it answers
// with, and one compaction is a listing, a write, and a delete per file it
// replaced. The read_parquet DuckDB runs holds its own client and is not
// counted here.
func (s *DuckdbStore) Requests() ([]Asked, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return askedFrom(C.duckdb_storage_requests((*C.DuckdbStore)(s.ptr)), "duckdb requests failed")
}

// askedFrom reads one store's tally off the FFI and frees it.
//
// Every store holding an Objects answers the same shape, and each of them is a
// reader the bill counts separately (ADR-037): the attestation store is the
// one whose reads were moved onto the node, and the others are what is left.
func askedFrom(result C.AskedResultC, whenFailed string) ([]Asked, error) {
	defer C.duckdb_asked_result_free(result)

	if !result.success {
		return nil, failed(result.error_msg, whenFailed)
	}
	if result.asked_json == nil {
		return nil, nil
	}

	raw := C.GoString(result.asked_json)
	var asked []Asked
	if err := json.Unmarshal([]byte(raw), &asked); err != nil {
		return nil, errors.Wrapf(err, "the store's request counts are %d bytes and did not parse", len(raw))
	}
	return asked, nil
}

// FileCount is how many Parquet files the namespace holds: what a read of
// the record costs (ADR-024). Against S3, one listing.
func (s *DuckdbStore) FileCount() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_storage_file_count((*C.DuckdbStore)(s.ptr))
	defer C.duckdb_count_result_free(result)

	if !result.success {
		return 0, failed(result.error_msg, "duckdb file count failed")
	}
	return int(result.count), nil
}
