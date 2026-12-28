//go:build cgo && rustduckdb

package duckdbcgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-duckdb/include

#include "duckdb_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"sync"
	"unsafe"

	"github.com/teranos/QNTX/ats/storage"
	errors "github.com/teranos/sacred-error"
)

// NamespaceStore is the parquet implementation of storage.Namespaces. The JSON
// on the FFI boundary is namespace_store.rs's shape, which storage.Namespace
// already matches field for field.
var _ storage.Namespaces = (*NamespaceStore)(nil)

// NamespaceStore manages namespaces at a storage location.
type NamespaceStore struct {
	ptr unsafe.Pointer // *C.NamespaceStore
	mu  sync.Mutex
}

// NewNamespaceStore opens namespace management at a storage location URL.
func NewNamespaceStore(location string) (*NamespaceStore, error) {
	cLocation := C.CString(location)
	defer C.free(unsafe.Pointer(cLocation))
	cDefault := C.CString(NamespaceDefault())
	defer C.free(unsafe.Pointer(cDefault))

	var said *C.char
	ptr := C.duckdb_namespaces_new(cLocation, cDefault, &said)
	if ptr == nil {
		return nil, reasonf(said, "failed to open namespace management at %s", location)
	}
	return &NamespaceStore{ptr: unsafe.Pointer(ptr)}, nil
}

// Close releases the Rust-owned store.
func (s *NamespaceStore) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ptr != nil {
		C.duckdb_namespaces_free((*C.NamespaceStore)(s.ptr))
		s.ptr = nil
	}
}

// Requests is what this store has asked its location for since it opened. One
// listing spans every namespace, so this is the node's spend and not a
// namespace's.
func (s *NamespaceStore) Requests() ([]Asked, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return askedFrom(C.duckdb_namespaces_requests((*C.NamespaceStore)(s.ptr)), "duckdb namespace requests failed")
}

// List returns every namespace at the location, sorted by name.
func (s *NamespaceStore) List() ([]storage.Namespace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_namespaces_list((*C.NamespaceStore)(s.ptr))
	defer C.duckdb_namespaces_result_free(result)

	if !bool(result.success) {
		return nil, failed(result.error_msg, "failed to list namespaces")
	}

	var listed []struct {
		storage.Namespace
		Unread *string `json:"unread"`
	}
	if err := readBack([]byte(C.GoString(result.namespaces_json)), &listed); err != nil {
		return nil, errors.Wrap(err, "failed to parse the namespace list")
	}
	found := make([]storage.Namespace, 0, len(listed))
	for _, one := range listed {
		if one.Unread != nil {
			one.Namespace.Unread = here.Receive("ats-duckdb", *one.Unread)
		}
		found = append(found, one.Namespace)
	}
	return found, nil
}

// Create makes name exist by writing the ns.toml that defines it.
func (s *NamespaceStore) Create(name string, definition storage.NamespaceDefinition) error {
	definitionJSON, err := json.Marshal(definition)
	if err != nil {
		return errors.Wrapf(err, "failed to encode the definition of %s", name)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	cDefinition := C.CString(string(definitionJSON))
	defer C.free(unsafe.Pointer(cDefinition))

	result := C.duckdb_namespaces_create((*C.NamespaceStore)(s.ptr), cName, cDefinition)
	return storageResultErr(result, "create namespace "+name)
}

// SetEnabled puts name in or out of service. The owner and the date it was made
// are kept: this says whether a namespace is served, not whose it is.
func (s *NamespaceStore) SetEnabled(name string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))

	result := C.duckdb_namespaces_set_enabled((*C.NamespaceStore)(s.ptr), cName, C.bool(enabled))
	return storageResultErr(result, "set enabled on namespace "+name)
}

// SetRecord gives name its storage, once, from none. The owner, whether it is
// enabled and the date it was made are kept.
func (s *NamespaceStore) SetRecord(name string, record storage.NamespaceRecord) error {
	recordJSON, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(err, "failed to encode the record of %s", name)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	cRecord := C.CString(string(recordJSON))
	defer C.free(unsafe.Pointer(cRecord))

	result := C.duckdb_namespaces_set_record((*C.NamespaceStore)(s.ptr), cName, cRecord)
	return storageResultErr(result, "set the record of namespace "+name)
}

// Nuke empties default without ending it. Which level reaches this is the
// caller's: the store knows what it may do, not who is asking.
func (s *NamespaceStore) Nuke() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_namespaces_nuke((*C.NamespaceStore)(s.ptr))
	return storageResultErr(result, "nuke the default namespace")
}

// Delete ends name, draining what it holds into default first.
func (s *NamespaceStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))

	result := C.duckdb_namespaces_delete((*C.NamespaceStore)(s.ptr), cName)
	return storageResultErr(result, "delete namespace "+name)
}
