//go:build cgo && rustduckdb

package duckdbcgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-duckdb/include

#include "duckdb_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"sync"
	"unsafe"

	"github.com/teranos/QNTX/internal/nodedid"
	errors "github.com/teranos/sacred-error"
)

// IdentityStore is the parquet-backend implementation of nodedid.IdentityStore.
// ADR-026 makes the system namespace the node, so there is one record here.
type IdentityStore struct {
	ptr unsafe.Pointer // *C.IdentityStore
	mu  sync.Mutex
}

// identityRecord is the wire shape of crates/ats-duckdb/src/nodeidentity.rs.
// Keys are hex because the stored object is JSON.
type identityRecord struct {
	PrivateKeyHex string `json:"private_key_hex"`
	PublicKeyHex  string `json:"public_key_hex"`
	DID           string `json:"did"`
	// 「[Opus 5.5] What the node and its default namespace are called (nodedid.Named);」
	// 「[Opus 5.5] absent on a record written before either was kept.」
	Name             string `json:"name,omitempty"`
	DefaultNamespace string `json:"default_namespace,omitempty"`
}

// NewIdentityStore opens the identity store at a storage location URL.
func NewIdentityStore(location string) (*IdentityStore, error) {
	cLocation := C.CString(location)
	defer C.free(unsafe.Pointer(cLocation))

	var said *C.char
	ptr := C.duckdb_identity_new(cLocation, &said)
	if ptr == nil {
		return nil, reasonf(said, "failed to open the node identity store at %s", location)
	}
	return &IdentityStore{ptr: unsafe.Pointer(ptr)}, nil
}

// Close releases the Rust-owned store.
func (s *IdentityStore) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ptr != nil {
		C.duckdb_identity_free((*C.IdentityStore)(s.ptr))
		s.ptr = nil
	}
}

// Requests is what this store has asked its location for since it opened. One
// record read once, here so that no store holding an Objects is missing from
// the picture.
func (s *IdentityStore) Requests() ([]Asked, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return askedFrom(C.duckdb_identity_requests((*C.IdentityStore)(s.ptr)), "duckdb identity requests failed")
}

// Load returns the stored identity, or nodedid.ErrNoIdentity when the node
// has never generated one — the named answer NewWithStore mints a key on.
func (s *IdentityStore) Load() (*nodedid.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_identity_load((*C.IdentityStore)(s.ptr))
	defer C.duckdb_tokens_result_free(result)

	if !bool(result.success) {
		return nil, failed(result.error_msg, "failed to load the node identity")
	}
	body := C.GoString(result.tokens_json)
	if body == "" {
		return nil, nodedid.ErrNoIdentity
	}

	var record identityRecord
	if err := readBack([]byte(body), &record); err != nil {
		return nil, errors.Wrap(err, "failed to deserialize the node identity")
	}

	priv, err := hex.DecodeString(record.PrivateKeyHex)
	if err != nil {
		return nil, errors.Wrapf(err, "node identity %s has an unreadable private key", record.DID)
	}
	pub, err := hex.DecodeString(record.PublicKeyHex)
	if err != nil {
		return nil, errors.Wrapf(err, "node identity %s has an unreadable public key", record.DID)
	}

	return &nodedid.Identity{
		PrivateKey:       ed25519.PrivateKey(priv),
		PublicKey:        ed25519.PublicKey(pub),
		DID:              record.DID,
		Name:             record.Name,
		DefaultNamespace: record.DefaultNamespace,
	}, nil
}

// Save writes the node's identity, replacing whatever was there.
func (s *IdentityStore) Save(id *nodedid.Identity) error {
	body, err := json.Marshal(identityRecord{
		PrivateKeyHex:    hex.EncodeToString(id.PrivateKey),
		PublicKeyHex:     hex.EncodeToString(id.PublicKey),
		DID:              id.DID,
		Name:             id.Name,
		DefaultNamespace: id.DefaultNamespace,
	})
	if err != nil {
		return errors.Wrapf(err, "failed to serialize node identity %s", id.DID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cBody := C.CString(string(body))
	defer C.free(unsafe.Pointer(cBody))

	result := C.duckdb_identity_save((*C.IdentityStore)(s.ptr), cBody)
	return storageResultErr(result, "save node identity "+id.DID)
}
