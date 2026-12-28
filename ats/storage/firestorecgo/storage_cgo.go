//go:build cgo && rustfirestore

// Package firestorecgo provides a CGO wrapper for the Rust ats-firestore storage
// backend. Peer of sqlitecgo, duckdbcgo and postgrescgo.
//
// "so we want a Firestore Namespace, store and retrieved as attestations"
//
// Build requirements:
//   - cargo build --release -p ats-firestore --features ffi --lib
//   - CGO enabled, and the `rustfirestore` build tag
package firestorecgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-firestore/include
#cgo linux LDFLAGS: -L${SRCDIR}/../../../target/release -lats_firestore -lpthread -ldl -lm
#cgo darwin LDFLAGS: -L${SRCDIR}/../../../target/release -lats_firestore -lpthread -ldl -lm

#include "firestore_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

// "each adding things only they can now"
// 「[Fable 5.2] here is this side of the FFI. What the crate answered is received as the」
// 「[Fable 5.2] crate made it; an answer that is no Error is this side's finding, kept whole.」
var here = errors.From("ats/storage/firestorecgo")

// Google is where Firestore answers. The emulator answers elsewhere.
const Google = "https://firestore.googleapis.com"

// tokenStands is how long a token is used for. Google's lasts an hour, and what
// is left of it is for the call it was given to.
const tokenStands = 50 * time.Minute

// written is how many attestations one call to the crate writes: what Google
// takes in one request. A file's worth over a slow line outlasts a token.
const written = 500

// Token is how the node is let in at Google, asked again once tokenStands is
// over.
type Token func(context.Context) (string, error)

// FirestoreStore wraps the Rust-owned Firestore attestation store of one
// namespace. The token is the store's and not a call's, so one mutex
// serializes every call.
type FirestoreStore struct {
	ptr       unsafe.Pointer // *C.FirestoreStore
	namespace string
	mu        sync.Mutex
	closed    bool
	token     Token
	letInAt   time.Time
}

// failed reads the error slot of a result that said success=false, which the
// crate always writes; the caller still frees the struct.
func failed(said *C.char, format string, args ...any) error {
	return errors.Wrapf(here.Receive("ats-firestore", C.GoString(said)), format, args...)
}

// NewFirestoreStore opens the namespace's attestations in the default database of
// project, asked of Firestore at the address at.
func NewFirestoreStore(at, project, namespace string, token Token) (*FirestoreStore, error) {
	asked := time.Now()
	letIn, err := token(context.Background())
	if err != nil {
		return nil, errors.Wrapf(err, "the node was not let in at %s for %s", project, namespace)
	}
	cAt := C.CString(at)
	defer C.free(unsafe.Pointer(cAt))
	cProject := C.CString(project)
	defer C.free(unsafe.Pointer(cProject))
	cNamespace := C.CString(namespace)
	defer C.free(unsafe.Pointer(cNamespace))
	cToken := C.CString(letIn)
	defer C.free(unsafe.Pointer(cToken))

	result := C.firestore_storage_new(cAt, cProject, cNamespace, cToken)
	defer C.firestore_open_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "failed to open the firestore store for %s in %s", namespace, project)
	}
	return &FirestoreStore{ptr: unsafe.Pointer(result.store), namespace: namespace, token: token, letInAt: asked}, nil
}

// enter gives the crate a token that still stands. The caller holds mu.
func (s *FirestoreStore) enter() error {
	if time.Since(s.letInAt) < tokenStands {
		return nil
	}
	asked := time.Now()
	letIn, err := s.token(context.Background())
	if err != nil {
		return errors.Wrapf(err, "the node was not let in at Google for %s", s.namespace)
	}
	cToken := C.CString(letIn)
	defer C.free(unsafe.Pointer(cToken))
	result := C.firestore_storage_let_in((*C.FirestoreStore)(s.ptr), cToken)
	defer C.firestore_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "firestore did not take the token for %s", s.namespace)
	}
	s.letInAt = asked
	return nil
}

// Close frees the Rust store and its connections. Safe to call more than once.
func (s *FirestoreStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	C.firestore_storage_free((*C.FirestoreStore)(s.ptr))
	s.closed = true
	return nil
}

// CreateAttestation stores an attestation.
func (s *FirestoreStore) CreateAttestation(as *types.As) error {
	body, err := toRustJSON(as)
	if err != nil {
		return errors.Wrapf(err, "failed to marshal attestation %s", as.ID)
	}
	cJSON := C.CString(string(body))
	defer C.free(unsafe.Pointer(cJSON))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(); err != nil {
		return err
	}
	result := C.firestore_storage_put((*C.FirestoreStore)(s.ptr), cJSON)
	defer C.firestore_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "firestore put failed for %s in %s", as.ID, s.namespace)
	}
	return nil
}

// GetAttestation retrieves an attestation by ID: nil and an error saying so
// when none is held.
func (s *FirestoreStore) GetAttestation(id string) (*types.As, error) {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(); err != nil {
		return nil, err
	}
	result := C.firestore_storage_get((*C.FirestoreStore)(s.ptr), cID)
	defer C.firestore_found_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "firestore get failed for %s in %s", id, s.namespace)
	}
	if !result.found {
		return nil, errors.Newf("attestation %s is not held in %s", id, s.namespace)
	}
	as, err := fromRustJSON([]byte(C.GoString(result.attestation_json)))
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read attestation %s", id)
	}
	return as, nil
}

// AttestationExists reports whether the attestation is held. A failure to ask
// answers false, as the interface has nowhere else to put it.
func (s *FirestoreStore) AttestationExists(id string) bool {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(); err != nil {
		return false
	}
	result := C.firestore_storage_exists((*C.FirestoreStore)(s.ptr), cID)
	defer C.firestore_found_result_free(result)
	return bool(result.success) && bool(result.found)
}

// CountAttestations returns how many attestations the namespace holds.
func (s *FirestoreStore) CountAttestations() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(); err != nil {
		return 0, err
	}
	result := C.firestore_storage_count((*C.FirestoreStore)(s.ptr))
	defer C.firestore_count_result_free(result)
	if !result.success {
		return 0, failed(result.error_msg, "firestore count failed in %s", s.namespace)
	}
	return int(result.count), nil
}

// millis is an instant as it crosses: milliseconds since 1970.
type millis time.Time

func (m millis) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(m).UnixMilli())
}

// GetAttestations retrieves attestations matching the filter, newest first.
//
// The crate reads a field it is given as a constraint, an empty list matching
// nothing, and a field left out as none. An empty list in an AttestationFilter
// is how every backend is asked for no constraint on that field, so it is left
// out here: that meaning is AttestationFilter's, and it stays in these tags.
// The limit always crosses, and 0 is no rows.
//
// The crate answers a page at a time, so that a token is asked for between two
// of them and not only before the first.
func (s *FirestoreStore) GetAttestations(filter ats.AttestationFilter) ([]*types.As, error) {
	rustFilter := struct {
		Subjects   []string        `json:"subjects,omitempty"`
		Predicates []string        `json:"predicates,omitempty"`
		Contexts   []string        `json:"contexts,omitempty"`
		Actors     []string        `json:"actors,omitempty"`
		Source     string          `json:"source,omitempty"`
		TimeStart  *millis         `json:"time_start,omitempty"`
		TimeEnd    *millis         `json:"time_end,omitempty"`
		Limit      int             `json:"limit"`
		After      json.RawMessage `json:"after,omitempty"`
	}{
		Subjects:   filter.Subjects,
		Predicates: filter.Predicates,
		Contexts:   filter.Contexts,
		Actors:     filter.Actors,
		Source:     filter.Source,
		Limit:      filter.Limit,
	}
	start, starts, err := filter.TimeStart.At("start")
	if err != nil {
		return nil, err
	}
	end, ends, err := filter.TimeEnd.At("end")
	if err != nil {
		return nil, err
	}
	if starts {
		at := millis(start)
		rustFilter.TimeStart = &at
	}
	if ends {
		at := millis(end)
		rustFilter.TimeEnd = &at
	}
	found := []*types.As{}
	for {
		page, next, err := s.page(rustFilter)
		if err != nil {
			return nil, err
		}
		found = append(found, page...)
		if next == nil {
			return found, nil
		}
		rustFilter.After = next
		rustFilter.Limit -= len(page)
	}
}

// page asks for one page of a filter, and answers where the one after it starts.
func (s *FirestoreStore) page(filter any) ([]*types.As, json.RawMessage, error) {
	body, err := json.Marshal(filter)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to marshal filter")
	}
	cFilter := C.CString(string(body))
	defer C.free(unsafe.Pointer(cFilter))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(); err != nil {
		return nil, nil, err
	}
	result := C.firestore_storage_query((*C.FirestoreStore)(s.ptr), cFilter)
	defer C.firestore_attestation_result_free(result)
	if !result.success {
		return nil, nil, failed(result.error_msg, "firestore query failed in %s", s.namespace)
	}
	return fromRustPart(C.GoString(result.attestation_json))
}

// WriteFile writes a batch the landing file sent, and answers the rows of the
// batch the record now holds. storage.SendOut names the method for the parquet
// record, whose batch is a file.
func (s *FirestoreStore) WriteFile(attestations []*types.As) (int, error) {
	holds := 0
	for some := range slices.Chunk(attestations, written) {
		n, err := s.write(some)
		if err != nil {
			return holds, errors.Wrapf(err, "firestore write of %d attestations failed in %s after %d of them", len(attestations), s.namespace, holds)
		}
		holds += n
	}
	return holds, nil
}

func (s *FirestoreStore) write(attestations []*types.As) (int, error) {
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
		return 0, errors.Wrapf(err, "failed to marshal %d attestations", len(attestations))
	}
	cBatch := C.CString(string(batch))
	defer C.free(unsafe.Pointer(cBatch))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(); err != nil {
		return 0, err
	}
	result := C.firestore_storage_write_batch((*C.FirestoreStore)(s.ptr), cBatch)
	defer C.firestore_count_result_free(result)
	if !result.success {
		return 0, failed(result.error_msg, "%d attestations were not written", len(attestations))
	}
	return int(result.count), nil
}
