//go:build cgo && rustazuresql

// 「[Opus 5.6] Package azuresqlcgo provides a CGO wrapper for the Rust ats-azuresql storage」
// 「[Opus 5.6] backend. Peer of postgrescgo.」
//
// "so these are QNTX namespaces"
//
// 「[Opus 5.6] Build requirements:」
//   「[Opus 5.6] - cargo build --release -p ats-azuresql --features ffi --lib」
//   「[Opus 5.6] - CGO enabled, and the `rustazuresql` build tag」
package azuresqlcgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-azuresql/include
#cgo linux LDFLAGS: -L${SRCDIR}/../../../target/release -lats_azuresql -lpthread -ldl -lm
// A static library does not carry the frameworks its crates link:
// rustls-native-certs reads the Mac's own certificates through Security.
#cgo darwin LDFLAGS: -L${SRCDIR}/../../../target/release -lats_azuresql -lpthread -ldl -lm -framework Security -framework CoreFoundation

#include "azuresql_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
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
var here = errors.From("ats/storage/azuresqlcgo")

// 「[Opus 5.6] LogsIn answers the Entra token a call logs in with. It is asked before every」
// 「[Opus 5.6] call, since a token ends and a store does not.」
type LogsIn func(ctx context.Context) (string, error)

// 「[Opus 5.6] AzureSQLStore wraps the Rust-owned Azure SQL attestation store of one」
// 「[Opus 5.6] namespace. It holds no connection: each call connects and leaves. One mutex」
// 「[Opus 5.6] serializes every call.」
type AzureSQLStore struct {
	ptr       unsafe.Pointer // *C.AzureSqlStore
	namespace string
	logsIn    LogsIn
	mu        sync.Mutex
	closed    bool
}

// 「[Opus 5.6] failed reads the error slot of a result that said success=false, which the」
// 「[Opus 5.6] crate always writes; the caller still frees the struct.」
func failed(said *C.char, format string, args ...any) error {
	return errors.Wrapf(here.Receive("ats-azuresql", C.GoString(said)), format, args...)
}

// 「[Opus 5.6] NewAzureSQLStore is a store at the database an ADO.NET connection string」
// 「[Opus 5.6] names. It reaches nothing: the first call that needs the database connects,」
// 「[Opus 5.6] and applies the migrations. A nil logsIn logs in as the connection string says.」
func NewAzureSQLStore(connection, namespace string, logsIn LogsIn) (*AzureSQLStore, error) {
	cConnection := C.CString(connection)
	defer C.free(unsafe.Pointer(cConnection))
	cNamespace := C.CString(namespace)
	defer C.free(unsafe.Pointer(cNamespace))

	result := C.azuresql_storage_new(cConnection, cNamespace)
	defer C.azuresql_open_result_free(result)
	if !result.success {
		// 「[Opus 5.6] The connection string is not repeated: it can carry a password.」
		return nil, failed(result.error_msg, "failed to open the azure sql store for %s", namespace)
	}
	return &AzureSQLStore{ptr: unsafe.Pointer(result.store), namespace: namespace, logsIn: logsIn}, nil
}

// 「[Opus 5.6] logIn hands the crate the token its next connection is made with. The caller」
// 「[Opus 5.6] holds mu.」
func (s *AzureSQLStore) logIn() error {
	if s.logsIn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	token, err := s.logsIn(ctx)
	if err != nil {
		return errors.Wrapf(err, "no token to log in to the azure sql record of %s with", s.namespace)
	}
	cToken := C.CString(token)
	defer C.free(unsafe.Pointer(cToken))
	result := C.azuresql_storage_log_in_with((*C.AzureSqlStore)(s.ptr), cToken)
	defer C.azuresql_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "the login of %s was not taken", s.namespace)
	}
	return nil
}

// 「[Opus 5.6] Close frees the Rust store and its connection. Safe to call more than once.」
func (s *AzureSQLStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	C.azuresql_storage_free((*C.AzureSqlStore)(s.ptr))
	s.closed = true
	return nil
}

// 「[Opus 5.6] CreateAttestation stores an attestation.」
func (s *AzureSQLStore) CreateAttestation(as *types.As) error {
	body, err := toRustJSON(as)
	if err != nil {
		return errors.Wrapf(err, "failed to marshal attestation %s", as.ID)
	}
	cJSON := C.CString(string(body))
	defer C.free(unsafe.Pointer(cJSON))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.logIn(); err != nil {
		return err
	}
	result := C.azuresql_storage_put((*C.AzureSqlStore)(s.ptr), cJSON)
	defer C.azuresql_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "azure sql put failed for %s in %s", as.ID, s.namespace)
	}
	return nil
}

// 「[Opus 5.6] GetAttestation retrieves an attestation by ID: nil and an error saying so」
// 「[Opus 5.6] when none is held.」
func (s *AzureSQLStore) GetAttestation(id string) (*types.As, error) {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.logIn(); err != nil {
		return nil, err
	}
	result := C.azuresql_storage_get((*C.AzureSqlStore)(s.ptr), cID)
	defer C.azuresql_found_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "azure sql get failed for %s in %s", id, s.namespace)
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

// 「[Opus 5.6] AttestationExists reports whether the attestation is held. A failure to ask」
// 「[Opus 5.6] answers false, as the interface has nowhere else to put it.」
func (s *AzureSQLStore) AttestationExists(id string) bool {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.logIn(); err != nil {
		return false
	}
	result := C.azuresql_storage_exists((*C.AzureSqlStore)(s.ptr), cID)
	defer C.azuresql_found_result_free(result)
	return bool(result.success) && bool(result.found)
}

// 「[Opus 5.6] CountAttestations returns how many attestations the namespace holds.」
func (s *AzureSQLStore) CountAttestations() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.logIn(); err != nil {
		return 0, err
	}
	result := C.azuresql_storage_count((*C.AzureSqlStore)(s.ptr))
	defer C.azuresql_count_result_free(result)
	if !result.success {
		return 0, failed(result.error_msg, "azure sql count failed in %s", s.namespace)
	}
	return int(result.count), nil
}

// 「[Opus 5.6] millis is an instant as it crosses: milliseconds since 1970.」
type millis time.Time

func (m millis) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(m).UnixMilli())
}

// 「[Opus 5.6] GetAttestations retrieves attestations matching the filter, newest first.」
//
// 「[Opus 5.6] The crate reads a field it is given as a constraint, an empty list matching」
// 「[Opus 5.6] nothing, and a field left out as none. An empty list in an AttestationFilter」
// 「[Opus 5.6] is how every backend is asked for no constraint on that field, so it is left」
// 「[Opus 5.6] out here: that meaning is AttestationFilter's, and it stays in these tags.」
// 「[Opus 5.6] The limit always crosses, and 0 is no rows.」
func (s *AzureSQLStore) GetAttestations(filter ats.AttestationFilter) ([]*types.As, error) {
	rustFilter := struct {
		Subjects   []string `json:"subjects,omitempty"`
		Predicates []string `json:"predicates,omitempty"`
		Contexts   []string `json:"contexts,omitempty"`
		Actors     []string `json:"actors,omitempty"`
		Source     string   `json:"source,omitempty"`
		TimeStart  *millis  `json:"time_start,omitempty"`
		TimeEnd    *millis  `json:"time_end,omitempty"`
		Limit      int      `json:"limit"`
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
	body, err := json.Marshal(rustFilter)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal filter")
	}
	cFilter := C.CString(string(body))
	defer C.free(unsafe.Pointer(cFilter))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.logIn(); err != nil {
		return nil, err
	}
	result := C.azuresql_storage_query((*C.AzureSqlStore)(s.ptr), cFilter)
	defer C.azuresql_attestation_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "azure sql query failed in %s", s.namespace)
	}
	return fromRustArray(C.GoString(result.attestation_json))
}

// 「[Opus 5.6] WriteFile writes a batch the landing file sent, in one transaction, and」
// 「[Opus 5.6] answers the rows of the batch the record now holds. storage.SendOut names」
// 「[Opus 5.6] the method for the parquet record, whose batch is a file.」
func (s *AzureSQLStore) WriteFile(attestations []*types.As) (int, error) {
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
	if err := s.logIn(); err != nil {
		return 0, err
	}
	result := C.azuresql_storage_write_batch((*C.AzureSqlStore)(s.ptr), cBatch)
	defer C.azuresql_count_result_free(result)
	if !result.success {
		return 0, failed(result.error_msg, "azure sql write of %d attestations failed in %s", len(attestations), s.namespace)
	}
	return int(result.count), nil
}
