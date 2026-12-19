//go:build cgo && rustduckdb

package duckdbcgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-duckdb/include

#include "duckdb_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/google/uuid"
	"github.com/teranos/QNTX/internal/access"
	errors "github.com/teranos/sacred-error"
)

// Defined once in server/auth, where Caller carries a namespace.
const NamespaceSystem = access.NamespaceSystem

// 「[Opus 5.5] NamespaceDefault is this node's default namespace, named once (access.NameDefault).」
var NamespaceDefault = access.NamespaceDefault

// TokenStore is the parquet-backend implementation of auth.TokenStore.
// Tokens are one object each under `<location>/access_tokens/`,
// held by the Rust crate.
//
// The raw token is minted here and never crosses the FFI boundary — only its
// SHA-256 hash does, and only inbound. Nothing below this line can hand a
// working credential back out, except a GITHUB token's (ADR-043).
type TokenStore struct {
	ptr unsafe.Pointer // *C.TokenStore
	mu  sync.Mutex
}

// tokenRecord is the wire shape of crates/ats-duckdb/src/tokens.rs.
// Timestamps are Unix milliseconds, matching the attestation path.
//
// One shape rather than two: the operational db holds the same token this
// writes (ADR-037), and a take-in compares them field by field.
type tokenRecord = access.TokenRecord

// tokenSummary is what comes back from a list: the same record without the
// hash. Mirrors TokenSummary in the crate.
type tokenSummary struct {
	ID                  string   `json:"id"`
	Label               string   `json:"label"`
	DID                 string   `json:"did"`
	MintedBy            string   `json:"minted_by"`
	MintedByUser        string   `json:"minted_by_user"`
	MintedByDisplayName string   `json:"minted_by_display_name"`
	Level               string   `json:"level"`
	Namespaces          []string `json:"namespaces"`
	ReturnAddress       string   `json:"return_address"`
	ClientDID           string   `json:"client_did"`
	RequestID           string   `json:"request_id"`
	Instructions        string   `json:"instructions"`
	Root                bool     `json:"root"`
	ScopeRead           []string `json:"scope_read"`
	ScopeWrite          []string `json:"scope_write"`
	CreatedAt           int64    `json:"created_at"`
	ExpiresAt           *int64   `json:"expires_at,omitempty"`
	LastUsedAt          *int64   `json:"last_used_at,omitempty"`
	RevokedAt           *int64   `json:"revoked_at,omitempty"`
}

// tokenStanding is what the refresh path asks for: the token, and whether it
// still works. Mirrors TokenStanding in the crate.
type tokenStanding struct {
	Token tokenSummary `json:"token"`
	Live  bool         `json:"live"`
}

// NewTokenStore opens the token store at a storage location. There is one for
// the deployment: a token record names the namespace it authorizes, because a
// bearer arrives naming none (ADR-027).
func NewTokenStore(location string) (*TokenStore, error) {
	cLocation := C.CString(location)
	defer C.free(unsafe.Pointer(cLocation))

	var said *C.char
	ptr := C.duckdb_tokens_new(cLocation, &said)
	if ptr == nil {
		return nil, reasonf(said, "failed to open the access token store at %s", location)
	}
	return &TokenStore{ptr: unsafe.Pointer(ptr)}, nil
}

// NewTokenStoreSkipping opens the token store leaving unread every token whose
// hash is in skip: its object is named by the hash, so it costs no GET.
func NewTokenStoreSkipping(location string, skip []string) (*TokenStore, error) {
	cLocation := C.CString(location)
	defer C.free(unsafe.Pointer(cLocation))
	cSkip := C.CString(strings.Join(skip, "\n"))
	defer C.free(unsafe.Pointer(cSkip))

	var said *C.char
	ptr := C.duckdb_tokens_new_skipping(cLocation, cSkip, &said)
	if ptr == nil {
		return nil, reasonf(said, "failed to open the access token store at %s", location)
	}
	return &TokenStore{ptr: unsafe.Pointer(ptr)}, nil
}

// Close releases the Rust-owned store.
func (s *TokenStore) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ptr != nil {
		C.duckdb_tokens_free((*C.TokenStore)(s.ptr))
		s.ptr = nil
	}
}

// Records is every token whole, hashes included — what the operational db is
// rebuilt from after host loss (ADR-037). List strips the hash, which is right
// for an API answer and wrong for a table keyed by it.
func (s *TokenStore) Records() ([]access.TokenRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_tokens_records((*C.TokenStore)(s.ptr))
	defer C.duckdb_tokens_result_free(result)
	if !bool(result.success) {
		return nil, failed(result.error_msg, "duckdb token records failed")
	}
	if result.tokens_json == nil {
		return nil, nil
	}

	var held []access.TokenRecord
	if err := readBack([]byte(C.GoString(result.tokens_json)), &held); err != nil {
		return nil, errors.Wrap(err, "the token records did not parse")
	}
	return held, nil
}

// PutRecord writes one token whole, replacing what was there. The table writes
// first and this second, so a token is in the operational db before it is in
// the record.
func (s *TokenStore) PutRecord(held access.TokenRecord) error {
	body, err := json.Marshal(held)
	if err != nil {
		return errors.Wrapf(err, "failed to serialize access token %s (%s)", held.ID, held.Label)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cBody := C.CString(string(body))
	defer C.free(unsafe.Pointer(cBody))

	return storageResultErr(C.duckdb_tokens_put((*C.TokenStore)(s.ptr), cBody), "write access token "+held.Label)
}

// 「[Opus 5.5] Forget deletes the token with this hash from the record, whether the open」
// 「[Opus 5.5] read it or skipped it.」
func (s *TokenStore) Forget(hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cHash := C.CString(hash)
	defer C.free(unsafe.Pointer(cHash))
	return storageResultErr(C.duckdb_tokens_forget((*C.TokenStore)(s.ptr), cHash), "forget access token "+hash)
}

// Requests is what this store has asked its location for since it opened.
//
// make parity reports access_tokens as held nowhere on the node, so every one
// of these is a request a node holding the table would not have made. Touch is
// the one that runs per authenticated request: a token's record is rewritten
// on every use (ADR-037).
//
// A running total, as DuckdbStore.Requests is — a caller wanting an interval
// subtracts what it saw last.
func (s *TokenStore) Requests() ([]Asked, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return askedFrom(C.duckdb_tokens_requests((*C.TokenStore)(s.ptr)), "duckdb token requests failed")
}

// Create issues a token. The raw value is returned once and never stored —
// only its hash reaches the backend, so a leaked store yields nothing usable.
func (s *TokenStore) Create(spec access.NewToken) (string, string, error) {
	raw, did, err := access.MintToken()
	if err != nil {
		return "", "", err
	}
	id, err := s.put(access.IssuedToken{
		Hash:                hashToken(raw),
		DID:                 did,
		Label:               spec.Label,
		MintedBy:            spec.MintedBy,
		MintedByUser:        spec.MintedByUser,
		MintedByDisplayName: spec.MintedByDisplayName,
		Level:               spec.Level,
		Namespaces:          spec.Namespaces,
		ExpiresAt:           spec.ExpiresAt,
		Instructions:        spec.Instructions,
		Root:                spec.Root,
	}, spec.ReturnAddress)
	if err != nil {
		return "", "", err
	}
	return raw, id, nil
}

// Issue writes down a token the flow already minted: the strategy
// drew the raw and named its DID, and only the hash and the DID arrive here.
// The same record Create writes, less the return address a client alone has.
func (s *TokenStore) Issue(spec access.IssuedToken) (string, error) {
	return s.put(spec, "")
}

// put is the one write a token record gets, whichever hand minted the raw.
func (s *TokenStore) put(spec access.IssuedToken, returnAddress string) (string, error) {
	id := uuid.NewString()

	record := tokenRecord{
		ID:                  id,
		Hash:                spec.Hash,
		Label:               spec.Label,
		DID:                 spec.DID,
		MintedBy:            spec.MintedBy,
		MintedByUser:        spec.MintedByUser,
		MintedByDisplayName: spec.MintedByDisplayName,
		Level:               string(spec.Level),
		Namespaces:          spec.Namespaces,
		ReturnAddress:       returnAddress,
		ClientDID:           spec.ClientDID,
		RequestID:           spec.RequestID,
		Instructions:        spec.Instructions,
		Root:                spec.Root,
		// The lines say what a token may touch (ADR-034). The two lists stay
		// on the object so what was written before still reads, and carry
		// nothing.
		ScopeRead:  []string{},
		ScopeWrite: []string{},
		CreatedAt:  time.Now().UTC().UnixMilli(),
	}
	if spec.ExpiresAt == nil {
		return "", errors.Newf("token %q says nothing of when it ends; one that does not end says never", spec.Label)
	}
	ms := spec.ExpiresAt.UTC().UnixMilli()
	record.ExpiresAt = &ms
	// A token naming no namespace acts wherever its person reaches. A nil list
	// marshals as null and the store reads a list, so none is written as none.
	if record.Namespaces == nil {
		record.Namespaces = []string{}
	}

	body, err := json.Marshal(record)
	if err != nil {
		return "", errors.Wrapf(err, "failed to serialize access token %s (%s)", id, spec.Label)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cBody := C.CString(string(body))
	defer C.free(unsafe.Pointer(cBody))

	result := C.duckdb_tokens_put((*C.TokenStore)(s.ptr), cBody)
	if err := storageResultErr(result, "write access token "+spec.Label); err != nil {
		return "", err
	}
	return id, nil
}

// Lookup reports whether the token authorizes a request right now.
//
// A backend failure returns false. The interface has no error to return, so
// the only safe reading of "the store did not answer" is that the credential
// is not good — a store that fails open is a store that authenticates
// everyone the moment it breaks.
func (s *TokenStore) Lookup(hash string) (access.Grant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cHash := C.CString(hash)
	defer C.free(unsafe.Pointer(cHash))

	result := C.duckdb_tokens_resolve((*C.TokenStore)(s.ptr), cHash, C.int64_t(time.Now().UTC().UnixMilli()))
	defer C.duckdb_tokens_result_free(result)
	if !bool(result.success) || result.tokens_json == nil {
		return access.Grant{}, false
	}

	// A live token serializes as an object; `null` is the store saying no such
	// token, which is an answer rather than a failure.
	var resolved *tokenSummary
	if err := readBack([]byte(C.GoString(result.tokens_json)), &resolved); err != nil || resolved == nil {
		return access.Grant{}, false
	}
	return grantOf(*resolved), true
}

// LookupSpent answers for a revoked or expired token too: the grant, whether
// it is live, and whether the store holds it at all. Lookup drops a spent
// token entirely, which cannot tell a refresh token presented twice from one
// nobody ever issued — and the first revokes everything it led to.
func (s *TokenStore) LookupSpent(hash string) (access.Grant, bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cHash := C.CString(hash)
	defer C.free(unsafe.Pointer(cHash))

	result := C.duckdb_tokens_standing((*C.TokenStore)(s.ptr), cHash, C.int64_t(time.Now().UTC().UnixMilli()))
	defer C.duckdb_tokens_result_free(result)
	if !bool(result.success) || result.tokens_json == nil {
		return access.Grant{}, false, false
	}

	var standing *tokenStanding
	if err := readBack([]byte(C.GoString(result.tokens_json)), &standing); err != nil || standing == nil {
		return access.Grant{}, false, false
	}
	return grantOf(standing.Token), standing.Live, true
}

// grantOf is a stored summary as the middleware and the flow read it.
func grantOf(found tokenSummary) access.Grant {
	return access.Grant{
		ID:                  found.ID,
		Label:               found.Label,
		DID:                 found.DID,
		MintedBy:            found.MintedBy,
		MintedByUser:        found.MintedByUser,
		MintedByDisplayName: found.MintedByDisplayName,
		Level:               access.Level(found.Level),
		Namespaces:          found.Namespaces,
		ReturnAddress:       found.ReturnAddress,
		ClientDID:           found.ClientDID,
		RequestID:           found.RequestID,
	}
}

// List returns every token without raw values or hashes.
func (s *TokenStore) List() ([]access.TokenInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := C.duckdb_tokens_list((*C.TokenStore)(s.ptr))
	defer C.duckdb_tokens_result_free(result)

	if !bool(result.success) {
		return nil, failed(result.error_msg, "failed to list access tokens")
	}

	var summaries []tokenSummary
	if err := readBack([]byte(C.GoString(result.tokens_json)), &summaries); err != nil {
		return nil, errors.Wrap(err, "failed to parse the access token list from the parquet backend")
	}

	out := make([]access.TokenInfo, 0, len(summaries))
	for _, s := range summaries {
		out = append(out, access.TokenInfo{
			ID:                  s.ID,
			Label:               s.Label,
			DID:                 s.DID,
			MintedBy:            s.MintedBy,
			MintedByUser:        s.MintedByUser,
			MintedByDisplayName: s.MintedByDisplayName,
			Level:               access.Level(s.Level),
			Namespaces:          s.Namespaces,
			ReturnAddress:       s.ReturnAddress,
			ClientDID:           s.ClientDID,
			RequestID:           s.RequestID,
			Instructions:        s.Instructions,
			Root:                s.Root,
			CreatedAt:           millisToRFC3339(&s.CreatedAt),
			ExpiresAt:           optionalRFC3339(s.ExpiresAt),
			LastUsedAt:          optionalRFC3339(s.LastUsedAt),
			RevokedAt:           optionalRFC3339(s.RevokedAt),
		})
	}
	return out, nil
}

// Revoke stops the token authenticating. Durable before it returns.
func (s *TokenStore) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	result := C.duckdb_tokens_revoke((*C.TokenStore)(s.ptr), cID, C.int64_t(time.Now().UTC().UnixMilli()))
	return storageResultErr(result, "revoke access token "+id)
}

// Enable lifts a revocation. It does not extend an expiry.
func (s *TokenStore) Enable(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	result := C.duckdb_tokens_enable((*C.TokenStore)(s.ptr), cID)
	return storageResultErr(result, "enable access token "+id)
}

// Touch stamps the token as presented now. The record is rewritten, the way
// every change to one is.
func (s *TokenStore) Touch(hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cHash := C.CString(hash)
	defer C.free(unsafe.Pointer(cHash))

	result := C.duckdb_tokens_touch((*C.TokenStore)(s.ptr), cHash, C.int64_t(time.Now().UTC().UnixMilli()))
	return storageResultErr(result, "record the access token as used")
}

// storageResultErr turns a StorageResultC into an error carrying what failed,
// and frees the Rust-owned message either way.
func storageResultErr(result C.StorageResultC, operation string) error {
	defer C.duckdb_storage_result_free(result)
	if bool(result.success) {
		return nil
	}
	return failed(result.error_msg, "failed to %s", operation)
}

// hashToken is the only form of a token that is ever stored.
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func millisToRFC3339(ms *int64) string {
	if ms == nil {
		return ""
	}
	return time.UnixMilli(*ms).UTC().Format(time.RFC3339Nano)
}

func optionalRFC3339(ms *int64) *string {
	if ms == nil {
		return nil
	}
	formatted := millisToRFC3339(ms)
	return &formatted
}
