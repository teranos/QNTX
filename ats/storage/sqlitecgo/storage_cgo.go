//go:build !quickdev

// Package sqlitecgo provides a CGO wrapper for the Rust ats-sqlite storage backend.
//
// This package links directly with the Rust library via CGO, enabling
// the Go server to use the Rust storage implementation for compatibility testing.
//
// Build Requirements:
//   - Rust toolchain (cargo build --release --features ffi in crates/ats-sqlite)
//   - CGO enabled (CGO_ENABLED=1)
//   - Library path set correctly for your platform
//
// Usage:
//
//	store, err := sqlitecgo.NewMemoryStore()
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer store.Close()
package sqlitecgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-sqlite/include
#cgo linux LDFLAGS: -L${SRCDIR}/../../../target/release -lats_sqlite -lpthread -ldl -lm
#cgo darwin LDFLAGS: -L${SRCDIR}/../../../target/release -lats_sqlite -lpthread -ldl -lm
#cgo windows LDFLAGS: -L${SRCDIR}/../../../target/release -lats_sqlite -lws2_32 -luserenv

#include "storage_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// "each adding things only they can now"
// 「[Fable 5.2] here is this side of the FFI. What the store answered is received as the」
// 「[Fable 5.2] store made it; an answer that is no Error is this side's finding, kept whole.」
var here = errors.From("ats/storage/sqlitecgo")

// readConnEntry is a pooled read connection with its own mutex.
// Each connection can serve one reader at a time; multiple entries
// allow concurrent reads without blocking each other.
type readConnEntry struct {
	mu   sync.Mutex
	conn *C.ReadConn
	// "i mean, it should right?"
	// 「[Opus 5.5] Who holds this connection and since when, as writeHolder says it」
	// 「[Opus 5.5] for the write lock: on k an existence check waited 2m56s for a」
	// 「[Opus 5.5] read connection, and nothing said who held all four.」
	// 「[Opus 5.5] Who and since when are one record, read whole: two loads could pair one」
	// 「[Opus 5.5] holder's name with the next holder's time across a handoff.」
	held atomic.Pointer[heldBy] // nil = free
}

// heldBy is who took a connection, and when.
type heldBy struct {
	caller string
	since  time.Time
}

// hold says who took the connection.
func (e *readConnEntry) hold(caller string) {
	e.held.Store(&heldBy{caller: caller, since: time.Now()})
}

// free says nobody holds the connection.
func (e *readConnEntry) free() {
	e.held.Store(nil)
}

// RustStore wraps the Rust SqliteStore via CGO.
//
// File-backed stores hold a pool of ReadConn instances for queries.
// muWrite serializes write operations against the store's write connection.
// Each read connection has its own mutex — reads never block each other
// or writes. SQLite WAL handles database-level concurrency.
//
// For in-memory stores, readPool is empty and reads go through the write path.
type RustStore struct {
	muWrite  sync.Mutex
	muRead   sync.Mutex // kept for backward compat (driver registration)
	store    *C.SqliteStore
	closed   bool             // set by Close under muWrite, when store is freed
	dbPath   string           // filesystem path (empty for in-memory)
	readConn *C.ReadConn      // primary read conn: the driver's Reserve reads through it, nothing else
	readPool []*readConnEntry // pooled read connections for concurrent reads
	readNext atomic.Uint64    // round-robin index into readPool
	// 「[Fable 5.2, Opus 5.5] readFreed is signaled when a pooled read connection is given back.」
	readFreed *sync.Cond

	// Priority write queue — POST jumps ahead of plugin writes.
	// nil until StartWriteQueue is called (falls back to direct muWrite).
	highPriority chan writeRequest
	lowPriority  chan writeRequest

	// Write-lock holder tracking for watchdog diagnostics.
	writeHolder atomic.Value // string: who holds muWrite (empty = unlocked)
	writeSince  atomic.Int64 // unix nanos when muWrite was acquired
}

// NewMemoryStore creates a new in-memory Rust storage backend.
// The caller must call Close() when done to free resources.
func NewMemoryStore() (*RustStore, error) {
	store := C.storage_new_memory()
	if store == nil {
		return nil, errors.New("failed to create memory store")
	}

	rs := &RustStore{store: store}

	// Set finalizer as safety net (but caller should still call Close)
	runtime.SetFinalizer(rs, func(s *RustStore) {
		// The finalizer is the safety net for a store nobody closed; no
		// caller is left to hand a close error to, so stderr gets it.
		if err := s.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "[sqlitecgo] finalizer close of an unclosed store failed: %v\n", err)
		}
	})

	return rs, nil
}

// readPoolSize is the number of concurrent read connections.
// Each connection memory-maps the WAL -shm file; too many connections
// increase the risk of SIGBUS when the mapping is invalidated by a
// checkpoint. 4 connections keeps reads concurrent while limiting mmap
// surface.
const readPoolSize = 4

// NewFileStore creates a new file-backed Rust storage backend.
// The caller must call Close() when done to free resources.
func NewFileStore(path string) (*RustStore, error) {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))

	store := C.storage_new_file(cPath)
	if store == nil {
		return nil, errors.Newf("failed to create file store at %s", path)
	}

	// Open primary read connection (used by the rustdriver for database/sql queries)
	readConn := C.storage_open_read_conn(store)
	if readConn == nil {
		C.storage_free(store)
		return nil, errors.Newf("failed to open read connection for %s", path)
	}

	// Open pooled read connections for concurrent FFI reads
	pool := make([]*readConnEntry, readPoolSize)
	for i := range pool {
		rc := C.storage_open_read_conn(store)
		if rc == nil {
			// Clean up already-opened connections
			for j := range i {
				C.read_conn_free(pool[j].conn)
			}
			C.read_conn_free(readConn)
			C.storage_free(store)
			return nil, errors.Newf("failed to open read pool connection %d for %s", i, path)
		}
		pool[i] = &readConnEntry{conn: rc}
	}

	rs := &RustStore{store: store, dbPath: path, readConn: readConn, readPool: pool, readFreed: sync.NewCond(&sync.Mutex{})}

	runtime.SetFinalizer(rs, func(s *RustStore) {
		// The finalizer is the safety net for a store nobody closed; no
		// caller is left to hand a close error to, so stderr gets it.
		if err := s.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "[sqlitecgo] finalizer close of an unclosed store failed: %v\n", err)
		}
	})

	return rs, nil
}

// StorePtr returns the raw C store pointer for sharing with the Rust SQL driver.
func (rs *RustStore) StorePtr() unsafe.Pointer {
	return unsafe.Pointer(rs.store)
}

// ReadConnPtr returns the raw C read connection pointer for sharing with the Rust SQL driver.
func (rs *RustStore) ReadConnPtr() unsafe.Pointer {
	return unsafe.Pointer(rs.readConn)
}

// Mu returns the write mutex that serializes write access to the Rust store.
func (rs *RustStore) Mu() *sync.Mutex {
	return &rs.muWrite
}

// MuRead returns the read mutex that serializes read access to the Rust store.
func (rs *RustStore) MuRead() *sync.Mutex {
	return &rs.muRead
}

// SetWriteHolder records who currently holds the write mutex (for watchdog diagnostics).
func (rs *RustStore) SetWriteHolder(caller string) {
	rs.writeHolder.Store(caller)
	rs.writeSince.Store(time.Now().UnixNano())
}

// ClearWriteHolder clears the write holder when the mutex is released.
func (rs *RustStore) ClearWriteHolder() {
	rs.writeHolder.Store("")
	rs.writeSince.Store(0)
}

// WriteHolderInfo returns the current write lock holder and how long it has been held.
func (rs *RustStore) WriteHolderInfo() (holder string, held time.Duration) {
	if v, ok := rs.writeHolder.Load().(string); ok {
		holder = v
	}
	if since := rs.writeSince.Load(); since > 0 {
		held = time.Since(time.Unix(0, since))
	}
	return
}

// PauseReaders locks all pooled read connections, blocking until each is free.
// Returns an unlock function. Used by WAL checkpoint to get exclusive access.
func (rs *RustStore) PauseReaders() func() {
	rs.holdEveryReadConn("pause-readers")
	return rs.freeEveryReadConn
}

// holdEveryReadConn takes every pooled read connection, each once it is free.
func (rs *RustStore) holdEveryReadConn(caller string) {
	for _, entry := range rs.readPool {
		entry.mu.Lock()
		entry.hold(caller)
	}
}

// freeEveryReadConn gives back what holdEveryReadConn took.
func (rs *RustStore) freeEveryReadConn() {
	for _, entry := range rs.readPool {
		entry.free()
		entry.mu.Unlock()
	}
	rs.sayReadFreed()
}

// ReadHolders says who holds each pooled read connection and for how long, a
// free one as "free".
func (rs *RustStore) ReadHolders() []string {
	held := make([]string, 0, len(rs.readPool))
	for _, entry := range rs.readPool {
		by := entry.held.Load()
		if by == nil || by.caller == "" {
			held = append(held, "free")
			continue
		}
		held = append(held, by.caller+" for "+time.Since(by.since).Round(time.Millisecond).String())
	}
	return held
}

// acquireReadConn picks a pooled read connection for caller, who is named as
// its holder until it is released.
// Returns nil for in-memory stores (no pool) — caller must fall back to muWrite + store.
//
// 「[Fable 5.2, Opus 5.5] Strategy: try every slot once without blocking. If all are occupied, wait」
// 「[Fable 5.2, Opus 5.5] for whichever is given back first rather than falling back to muWrite. A」
// wait of mutexWaitThreshold or longer is logged with who held every slot
// when it began.
//
// 「[Opus 5.5] It waited on one slot it had picked: on k a check waited 16 minutes behind a read of 54,」
// 「[Opus 5.5] while the other slots came free (2026-12-18).」
func (rs *RustStore) acquireReadConn(caller string) *readConnEntry {
	pool := rs.readPool
	n := len(pool)
	if n == 0 {
		return nil
	}

	// Try each slot once without blocking.
	base := rs.readNext.Add(1) - 1
	free := func() *readConnEntry {
		for i := range n {
			entry := pool[(base+uint64(i))%uint64(n)]
			if entry.mu.TryLock() {
				entry.hold(caller)
				return entry
			}
		}
		return nil
	}
	if entry := free(); entry != nil {
		return entry
	}

	// 「[Fable 5.2, Opus 5.5] All occupied — wait for the first one given back.」
	heldBy := rs.ReadHolders()
	waitStart := time.Now()
	rs.readFreed.L.Lock()
	entry := free()
	for entry == nil {
		rs.readFreed.Wait()
		entry = free()
	}
	rs.readFreed.L.Unlock()
	if waited := time.Since(waitStart); waited >= mutexWaitThreshold {
		logReadWait(rs.dbPath, caller, waited, heldBy)
	}
	return entry
}

// 「[Fable 5.2, Opus 5.5] AcquireRead is acquireReadConn for the Rust SQL driver: a *sql.DB on this」
// 「[Fable 5.2, Opus 5.5] store reads through the pool, as everything else does. Nil for a store」
// 「[Fable 5.2, Opus 5.5] without one.」
func (rs *RustStore) AcquireRead(caller string) (unsafe.Pointer, func()) {
	if caller == "" {
		caller = "sql"
	}
	entry := rs.acquireReadConn(caller)
	if entry == nil {
		return nil, nil
	}
	return unsafe.Pointer(entry.conn), func() { rs.releaseReadConn(entry) }
}

// releaseReadConn unlocks a previously acquired pooled connection.
func (rs *RustStore) releaseReadConn(entry *readConnEntry) {
	if entry != nil {
		entry.free()
		entry.mu.Unlock()
		rs.sayReadFreed()
	}
}

// 「[Opus 5.5] interruptEvery is how long a close gives a read it ended to let go of its connection」
// 「[Opus 5.5] before it ends what runs there again.」
const interruptEvery = 20 * time.Millisecond

// 「[Opus 5.5] endReads takes mu, ending what reads through conn until it is free. The caller holds」
// 「[Opus 5.5] muWrite, under which alone a connection is replaced.」
func endReads(mu *sync.Mutex, conn *C.ReadConn) {
	for !mu.TryLock() {
		C.read_conn_interrupt(conn)
		time.Sleep(interruptEvery)
	}
}

// 「[Fable 5.2, Opus 5.5] sayReadFreed wakes who waits for a pooled read connection. All of them: one」
// 「[Fable 5.2, Opus 5.5] woken alone could find its slot taken by a newcomer, and another free.」
func (rs *RustStore) sayReadFreed() {
	if rs.readFreed == nil {
		return
	}
	rs.readFreed.L.Lock()
	rs.readFreed.Broadcast()
	rs.readFreed.L.Unlock()
}

// Close frees the underlying Rust store.
// Safe to call multiple times.
//
// 「[Opus 5.5] A read in flight is ended and answers interrupted: a node that is stopped does not wait」
// 「[Opus 5.5] for it. A read still waiting for a connection gets one that is gone, and answers that.」
func (rs *RustStore) Close() error {
	rs.muWrite.Lock()
	defer rs.muWrite.Unlock()
	if rs.closed {
		return nil
	}
	if held := rs.ReadHolders(); slices.ContainsFunc(held, func(by string) bool { return by != "free" }) {
		logger.Logger.Infow("A store closes and ends what still reads it", "path", rs.dbPath, "reads", held)
	}
	endReads(&rs.muRead, rs.readConn)
	defer rs.muRead.Unlock()
	for _, entry := range rs.readPool {
		endReads(&entry.mu, entry.conn)
		entry.hold("close")
	}
	// Free pooled read connections
	for _, entry := range rs.readPool {
		C.read_conn_free(entry.conn)
		entry.conn = nil
		entry.free()
		entry.mu.Unlock()
	}
	rs.readPool = nil
	rs.sayReadFreed()
	// Free primary read connection (used by rustdriver)
	if rs.readConn != nil {
		C.read_conn_free(rs.readConn)
		rs.readConn = nil
	}
	C.storage_free(rs.store)
	rs.closed = true
	return nil
}

// CreateAttestation stores a new attestation (implements ats.AttestationStore).
// Uses low priority by default — plugin/background writes queue behind POST.
func (rs *RustStore) CreateAttestation(as *types.As) error {
	return rs.createAttestationWithPriority(as, false)
}

// CreateAttestationHighPriority stores an attestation with high priority.
// POST handler uses this so it jumps ahead of queued plugin writes.
func (rs *RustStore) CreateAttestationHighPriority(as *types.As) error {
	return rs.createAttestationWithPriority(as, true)
}

func (rs *RustStore) createAttestationWithPriority(as *types.As, high bool) error {
	jsonBytes, err := toRustJSON(as)
	if err != nil {
		return errors.Wrap(err, "failed to convert attestation")
	}

	cJSON := C.CString(string(jsonBytes))
	defer C.free(unsafe.Pointer(cJSON))

	caller := "put"
	if high {
		caller = "put:high"
	}
	return rs.SubmitWrite(high, caller, func() error {
		if rs.closed {
			return errors.New("store is closed")
		}
		result := C.storage_put(rs.store, cJSON)
		defer C.storage_result_free(result)
		if !result.success {
			return here.Receive("storage_put", C.GoString(result.error_msg))
		}
		return nil
	})
}

// "if k took the list in memory and wrote it in one transaction, the drain would go far faster"
//
// CreateAttestations writes many attestations in one transaction, ahead of
// queued plugin writes as a POST's are: one commit for the list where a put
// each is several. Each is answered in the order given, nil for one written,
// and what CreateAttestation would have said for one that was not; the second
// error is the write as a whole failing.
func (rs *RustStore) CreateAttestations(attestations []*types.As) ([]error, error) {
	if len(attestations) == 0 {
		return nil, nil
	}
	list := make([]json.RawMessage, 0, len(attestations))
	for _, as := range attestations {
		jsonBytes, err := toRustJSON(as)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to convert attestation %s", as.ID)
		}
		list = append(list, jsonBytes)
	}
	body, err := json.Marshal(list)
	if err != nil {
		return nil, errors.Wrap(err, "failed to say the attestations as one list")
	}
	cJSON := C.CString(string(body))
	defer C.free(unsafe.Pointer(cJSON))

	var said []*string
	err = rs.SubmitWrite(true, "put-many", func() error {
		if rs.closed {
			return errors.New("store is closed")
		}
		result := C.storage_put_many(rs.store, cJSON)
		defer C.attestation_result_free(result)
		if !result.success {
			return here.Receive("storage_put_many", C.GoString(result.error_msg))
		}
		return json.Unmarshal([]byte(C.GoString(result.attestation_json)), &said)
	})
	if err != nil {
		return nil, err
	}
	if len(said) != len(attestations) {
		return nil, errors.Newf("the store answered %d of %d attestations", len(said), len(attestations))
	}
	answers := make([]error, len(said))
	for i, one := range said {
		if one != nil {
			answers[i] = here.Receive("storage_put_many", *one)
		}
	}
	return answers, nil
}

// BatchCreateAttestations stores multiple attestations in a single write queue slot.
// All JSON serialization happens upfront; the write function calls putLocked N times
// under one mutex acquisition. Returns the number of successfully created attestations.
func (rs *RustStore) BatchCreateAttestations(attestations []*types.As) (int, error) {
	if len(attestations) == 0 {
		return 0, nil
	}

	// Serialize all upfront (outside the write lock)
	type prepared struct {
		as        *types.As
		jsonBytes []byte
	}
	items := make([]prepared, 0, len(attestations))
	for _, as := range attestations {
		jsonBytes, err := toRustJSON(as)
		if err != nil {
			return 0, errors.Wrapf(err, "failed to convert attestation %s", as.ID)
		}
		items = append(items, prepared{as: as, jsonBytes: jsonBytes})
	}

	// Chunk into groups of 500 to avoid holding the write mutex too long.
	// Each chunk is one SubmitWrite call — readers can interleave between chunks.
	const chunkSize = 500
	var created int
	for i := 0; i < len(items); i += chunkSize {
		end := i + chunkSize
		if end > len(items) {
			end = len(items)
		}
		chunk := items[i:end]
		err := rs.SubmitWrite(false, "batch-put", func() error {
			if rs.closed {
				return errors.New("store is closed")
			}
			for _, item := range chunk {
				if err := rs.putLocked(item.jsonBytes); err != nil {
					return errors.Wrapf(err, "batch put failed at attestation %s", item.as.ID)
				}
				created++
			}
			return nil
		})
		if err != nil {
			return created, err
		}
	}
	return created, nil
}

// CreateAttestationInbound stores a synced attestation without signing (preserves provenance).
func (rs *RustStore) CreateAttestationInbound(as *types.As) error {
	// Same as CreateAttestation — Rust does the raw INSERT, signing is Go's concern
	return rs.CreateAttestation(as)
}

// GetAttestation retrieves an attestation by ID (implements ats.AttestationStore).
func (rs *RustStore) GetAttestation(id string) (*types.As, error) {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	var result C.AttestationResultC
	entry := rs.acquireReadConn("get")
	if entry != nil {
		result = C.read_conn_get(entry.conn, cID)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return nil, errors.New("store is closed")
		}
		result = C.storage_get(rs.store, cID)
		rs.muWrite.Unlock()
	}
	defer C.attestation_result_free(result)

	if !result.success {
		errMsg := C.GoString(result.error_msg)
		return nil, errors.New(errMsg)
	}

	if result.attestation_json == nil {
		return nil, errors.Newf("attestation %s not found", id)
	}

	jsonStr := C.GoString(result.attestation_json)
	as, err := fromRustJSON([]byte(jsonStr))
	if err != nil {
		return nil, errors.Wrap(err, "failed to convert from Rust JSON")
	}

	return as, nil
}

// AttestationExists checks if an attestation exists.
func (rs *RustStore) AttestationExists(id string) bool {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	var result C.StorageResultC
	entry := rs.acquireReadConn("exists")
	if entry != nil {
		result = C.read_conn_exists(entry.conn, cID)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return false
		}
		result = C.storage_exists(rs.store, cID)
		rs.muWrite.Unlock()
	}
	defer C.storage_result_free(result)

	return bool(result.success)
}

// UpdateAttestation updates an existing attestation.
func (rs *RustStore) UpdateAttestation(as *types.As) error {
	jsonBytes, err := toRustJSON(as)
	if err != nil {
		return errors.Wrap(err, "failed to convert attestation")
	}

	cJSON := C.CString(string(jsonBytes))
	defer C.free(unsafe.Pointer(cJSON))

	rs.muWrite.Lock()
	rs.SetWriteHolder("update")
	defer func() { rs.ClearWriteHolder(); rs.muWrite.Unlock() }()
	if rs.closed {
		return errors.New("store is closed")
	}

	result := C.storage_update(rs.store, cJSON)
	defer C.storage_result_free(result)

	if !result.success {
		return here.Receive("storage_update", C.GoString(result.error_msg))
	}

	return nil
}

// ListAttestationIDs returns all attestation IDs.
func (rs *RustStore) ListAttestationIDs() ([]string, error) {
	var result C.StringArrayResultC
	entry := rs.acquireReadConn("ids")
	if entry != nil {
		result = C.read_conn_ids(entry.conn)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return nil, errors.New("store is closed")
		}
		result = C.storage_ids(rs.store)
		rs.muWrite.Unlock()
	}
	defer C.string_array_result_free(result)

	if !result.success {
		errMsg := C.GoString(result.error_msg)
		return nil, errors.New(errMsg)
	}

	if result.strings_len == 0 {
		return []string{}, nil
	}

	// Convert C string array to Go slice
	ids := make([]string, result.strings_len)
	stringsSlice := unsafe.Slice(result.strings, result.strings_len)
	for i := 0; i < int(result.strings_len); i++ {
		ids[i] = C.GoString(stringsSlice[i])
	}

	return ids, nil
}

// CountAttestations returns the total count of attestations.
func (rs *RustStore) CountAttestations() (int, error) {
	var result C.CountResultC
	entry := rs.acquireReadConn("count")
	if entry != nil {
		result = C.read_conn_count(entry.conn)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return 0, errors.New("store is closed")
		}
		result = C.storage_count(rs.store)
		rs.muWrite.Unlock()
	}
	defer C.count_result_free(result)

	if !result.success {
		errMsg := C.GoString(result.error_msg)
		return 0, errors.New(errMsg)
	}

	return int(result.count), nil
}

// HoldsAny says whether any attestation is held, reading one row where a count reads them all.
func (rs *RustStore) HoldsAny() (bool, error) {
	var result C.CountResultC
	entry := rs.acquireReadConn("holds-any")
	if entry != nil {
		result = C.read_conn_holds_any(entry.conn)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return false, errors.New("store is closed")
		}
		result = C.storage_holds_any(rs.store)
		rs.muWrite.Unlock()
	}
	defer C.count_result_free(result)

	if !result.success {
		return false, errors.New(C.GoString(result.error_msg))
	}
	return result.count > 0, nil
}

// putLocked stores an attestation without acquiring the lock (caller must hold muWrite).
func (rs *RustStore) putLocked(jsonBytes []byte) error {
	cJSON := C.CString(string(jsonBytes))
	defer C.free(unsafe.Pointer(cJSON))
	result := C.storage_put(rs.store, cJSON)
	defer C.storage_result_free(result)
	if !result.success {
		return here.Receive("storage_put", C.GoString(result.error_msg))
	}
	return nil
}

// GenerateAndCreateAttestation generates a vanity ASID and creates a self-certifying attestation (implements ats.AttestationStore).
func (rs *RustStore) GenerateAndCreateAttestation(ctx context.Context, cmd *types.AsCommand) (*types.As, error) {
	// Use first subject, predicate, and context for vanity generation
	subject := "_"
	if len(cmd.Subjects) > 0 {
		subject = cmd.Subjects[0]
	}
	predicate := "_"
	if len(cmd.Predicates) > 0 {
		predicate = cmd.Predicates[0]
	}
	ctxStr := "_"
	if len(cmd.Contexts) > 0 {
		ctxStr = cmd.Contexts[0]
	}

	// Collision check takes the lock briefly per check, not for the entire generation
	checkExists := func(asid string) bool {
		return rs.AttestationExists(asid)
	}

	asid, err := identity.GenerateASUIDWithRetry("AS", subject, predicate, ctxStr, checkExists)
	if err != nil {
		return nil, errors.Wrap(err, "failed to generate vanity ASID")
	}

	// Convert to As struct
	as, err := cmd.ToAs(asid, "")
	if err != nil {
		return nil, err
	}

	// Serialize outside the lock
	jsonBytes, err := toRustJSON(as)
	if err != nil {
		return nil, errors.Wrap(err, "failed to convert attestation")
	}

	// Low priority — GenerateAndCreate is used by plugins
	err = rs.SubmitWrite(false, "generate-and-create", func() error {
		if rs.closed {
			return errors.New("store is closed")
		}
		return rs.putLocked(jsonBytes)
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to store attestation")
	}

	return as, nil
}

// rustQueryFilter is the filter as Rust reads it: time as Unix milliseconds,
// and omitempty so nil slices are missing rather than null (Rust expects missing or []).
type rustQueryFilter struct {
	Subjects   []string `json:"subjects,omitempty"`
	Predicates []string `json:"predicates,omitempty"`
	Contexts   []string `json:"contexts,omitempty"`
	Actors     []string `json:"actors,omitempty"`
	Source     string   `json:"source,omitempty"`
	TimeStart  *int64   `json:"time_start,omitempty"`
	TimeEnd    *int64   `json:"time_end,omitempty"`
	// Limit always goes: a limit of 0 is 0 rows, and Rust refuses a filter
	// that leaves it out.
	Limit int `json:"limit"`
	// Over is an ax query's `over` clause, read on the resolved path and
	// refused by a raw one (crates/ats-sqlite/src/ffi.rs raw_over).
	Over *string `json:"over,omitempty"`
}

// rustTimes is a query's time range as Rust reads it: Unix milliseconds on a
// bounded side, the field left out on an unbounded one. windowed is whether
// the range starts at a time.
type rustTimes struct {
	from, to *int64
	windowed bool
}

// rustRange is a query's time range as Rust reads it. A side naming neither
// is refused.
func rustRange(start, end types.TimeBound) (rustTimes, error) {
	startAt, starts, err := start.At("start")
	if err != nil {
		return rustTimes{}, err
	}
	endAt, ends, err := end.At("end")
	if err != nil {
		return rustTimes{}, err
	}
	times := rustTimes{windowed: starts}
	if starts {
		ms := startAt.UnixMilli()
		times.from = &ms
	}
	if ends {
		ms := endAt.UnixMilli()
		times.to = &ms
	}
	return times, nil
}

// GetAttestations retrieves attestations based on filters (implements ats.AttestationStore).
func (rs *RustStore) GetAttestations(filter ats.AttestationFilter) ([]*types.As, error) {
	times, err := rustRange(filter.TimeStart, filter.TimeEnd)
	if err != nil {
		return nil, err
	}
	return rs.query(rustQueryFilter{
		Subjects:   filter.Subjects,
		Predicates: filter.Predicates,
		Contexts:   filter.Contexts,
		Actors:     filter.Actors,
		Source:     filter.Source,
		TimeStart:  times.from,
		TimeEnd:    times.to,
		Limit:      filter.Limit,
	}, "storage_query "+slowQueryKey(filter, times.windowed), false)
}

// QueryFilter executes a full AxFilter query through Rust FFI.
// Rust builds the SQL and executes it.
func (rs *RustStore) QueryFilter(filter types.AxFilter) ([]*types.As, error) {
	rustFilter, err := axAsRust(filter)
	if err != nil {
		return nil, err
	}
	return rs.query(rustFilter, "query_filter", false)
}

// QueryFilterResolved executes the whole ax read path in Rust: alias expansion,
// cartesian claim expansion, classification, and resolution. Returns the
// surviving attestations in resolution order.
//
// This is what AxExecutor assembles in Go by driving the same Rust code across
// the wazero boundary a step at a time. It is a separate FFI entry point from
// QueryFilter because QueryFilter's C functions are shared with
// GetAttestations, whose callers — the REST API, the watcher engine — read
// unresolved rows and must keep doing so.
func (rs *RustStore) QueryFilterResolved(filter types.AxFilter) ([]*types.As, error) {
	rustFilter, err := axAsRust(filter)
	if err != nil {
		return nil, err
	}
	return rs.query(rustFilter, "query_filter_resolved", true)
}

// axAsRust is an AxFilter as Rust reads it.
func axAsRust(filter types.AxFilter) (rustQueryFilter, error) {
	times, err := rustRange(filter.TimeStart, filter.TimeEnd)
	if err != nil {
		return rustQueryFilter{}, err
	}
	return rustQueryFilter{
		Subjects:   filter.Subjects,
		Predicates: filter.Predicates,
		Contexts:   filter.Contexts,
		Actors:     filter.Actors,
		TimeStart:  times.from,
		TimeEnd:    times.to,
		Limit:      filter.Limit,
		Over:       filter.Over,
	}, nil
}

// query asks a read connection when one is free, else the store under the
// write lock, and converts the attestations Rust answers with. slowKey names
// the query in the slow-operation log, and resolved asks Rust for the whole ax read path.
func (rs *RustStore) query(rustFilter rustQueryFilter, slowKey string, resolved bool) ([]*types.As, error) {
	filterJSON, err := json.Marshal(rustFilter)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal filter")
	}

	cFilterJSON := C.CString(string(filterJSON))
	defer C.free(unsafe.Pointer(cFilterJSON))

	start := time.Now()
	var result C.AttestationResultC
	entry := rs.acquireReadConn(slowKey)
	if entry != nil {
		if resolved {
			result = C.read_conn_query_resolved(entry.conn, cFilterJSON)
		} else {
			result = C.read_conn_query(entry.conn, cFilterJSON)
		}
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return nil, errors.New("store is closed")
		}
		if resolved {
			result = C.storage_query_resolved(rs.store, cFilterJSON)
		} else {
			result = C.storage_query(rs.store, cFilterJSON)
		}
		rs.muWrite.Unlock()
	}
	var success bool
	var errMsg, jsonStr string
	success = bool(result.success)
	if !success {
		errMsg = C.GoString(result.error_msg)
	} else if result.attestation_json != nil {
		jsonStr = C.GoString(result.attestation_json)
	}
	C.attestation_result_free(result)
	logSlowOp(start, slowKey)

	if !success {
		return nil, errors.New(errMsg)
	}

	if jsonStr == "" {
		return []*types.As{}, nil
	}

	var rustAttestations []json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &rustAttestations); err != nil {
		return nil, errors.Wrap(err, "failed to parse attestation array")
	}

	attestations := make([]*types.As, 0, len(rustAttestations))
	for _, rawAttestation := range rustAttestations {
		as, err := fromRustJSON([]byte(rawAttestation))
		if err != nil {
			return nil, errors.Wrap(err, "failed to convert attestation from Rust JSON")
		}
		attestations = append(attestations, as)
	}

	return attestations, nil
}

// GetStorageStats returns storage statistics from Rust.
func (rs *RustStore) GetStorageStats() (*StorageStats, error) {
	var result C.AttestationResultC
	entry := rs.acquireReadConn("stats")
	if entry != nil {
		result = C.read_conn_stats(entry.conn)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return nil, errors.New("store is closed")
		}
		result = C.storage_get_stats(rs.store)
		rs.muWrite.Unlock()
	}
	var success bool
	var errMsg, jsonStr string
	success = bool(result.success)
	if !success {
		errMsg = C.GoString(result.error_msg)
	} else if result.attestation_json != nil {
		jsonStr = C.GoString(result.attestation_json)
	}
	C.attestation_result_free(result)

	if !success {
		return nil, errors.New(errMsg)
	}

	var stats StorageStats
	if err := json.Unmarshal([]byte(jsonStr), &stats); err != nil {
		return nil, errors.Wrap(err, "failed to parse storage stats")
	}

	return &stats, nil
}

// GetAllPredicates returns all distinct predicates via Rust FFI.
func (rs *RustStore) GetAllPredicates() ([]string, error) {
	values, err := rs.readStrings("predicates",
		func(conn *C.ReadConn) C.StringArrayResultC { return C.read_conn_predicates(conn) },
		func(store *C.SqliteStore) C.StringArrayResultC { return C.storage_predicates(store) },
	)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get predicates")
	}
	return values, nil
}

// GetAllContexts returns all distinct contexts via Rust FFI.
func (rs *RustStore) GetAllContexts() ([]string, error) {
	values, err := rs.readStrings("contexts",
		func(conn *C.ReadConn) C.StringArrayResultC { return C.read_conn_contexts(conn) },
		func(store *C.SqliteStore) C.StringArrayResultC { return C.storage_contexts(store) },
	)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get contexts")
	}
	return values, nil
}

// IntegrityCheck runs PRAGMA integrity_check via Rust FFI.
// A healthy database returns []string{"ok"}.
func (rs *RustStore) IntegrityCheck() ([]string, error) {
	values, err := rs.readStrings("integrity-check",
		func(conn *C.ReadConn) C.StringArrayResultC { return C.read_conn_integrity_check(conn) },
		func(store *C.SqliteStore) C.StringArrayResultC { return C.storage_integrity_check(store) },
	)
	if err != nil {
		return nil, errors.Wrap(err, "integrity check failed")
	}
	return values, nil
}

// readStrings asks a read connection when one is free, else the store under
// the write lock, and copies the string array Rust answers with.
func (rs *RustStore) readStrings(
	caller string,
	onConn func(*C.ReadConn) C.StringArrayResultC,
	onStore func(*C.SqliteStore) C.StringArrayResultC,
) ([]string, error) {
	var result C.StringArrayResultC
	entry := rs.acquireReadConn(caller)
	if entry != nil {
		result = onConn(entry.conn)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return nil, errors.New("store is closed")
		}
		result = onStore(rs.store)
		rs.muWrite.Unlock()
	}
	defer C.string_array_result_free(result)

	if !bool(result.success) {
		return nil, errors.New(C.GoString(result.error_msg))
	}
	var values []string
	if result.strings_len > 0 {
		cStrings := unsafe.Slice(result.strings, result.strings_len)
		values = make([]string, result.strings_len)
		for i, cs := range cStrings {
			values[i] = C.GoString(cs)
		}
	}
	return values, nil
}

// Backup creates a hot backup of the database to destPath.
// Opens its own read-only source connection — does not touch the store pointer,
// so it's safe to call concurrently with storage_put.
func (rs *RustStore) Backup(destPath string) error {
	if rs.dbPath == "" {
		return errors.New("backup requires a file-backed database")
	}

	cSrc := C.CString(rs.dbPath)
	defer C.free(unsafe.Pointer(cSrc))
	cDest := C.CString(destPath)
	defer C.free(unsafe.Pointer(cDest))

	result := C.storage_backup(cSrc, cDest)
	success := bool(result.success)
	var errMsg string
	if !success {
		errMsg = C.GoString(result.error_msg)
	}
	C.storage_result_free(result)

	if !success {
		return errors.Newf("backup failed for %s: %s", destPath, errMsg)
	}
	return nil
}

// CrashTest deliberately triggers a SIGBUS to verify the flight recorder.
// Development/testing only.
func (rs *RustStore) CrashTest() {
	C.storage_crash_test()
}

// QueryAttestationsRaw executes a raw SQL query through Rust's connection.
// The query must select standard attestation columns in order.
// params is a slice of bind parameters (strings, ints, floats, nil).
func (rs *RustStore) QueryAttestationsRaw(sql string, params []any) ([]*types.As, error) {
	if params == nil {
		params = []any{}
	}
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal query params")
	}

	cSQL := C.CString(sql)
	defer C.free(unsafe.Pointer(cSQL))
	cParams := C.CString(string(paramsJSON))
	defer C.free(unsafe.Pointer(cParams))

	start := time.Now()
	var result C.AttestationResultC
	entry := rs.acquireReadConn("storage_query_raw")
	if entry != nil {
		result = C.read_conn_query_raw(entry.conn, cSQL, cParams)
		rs.releaseReadConn(entry)
	} else {
		rs.muWrite.Lock()
		if rs.closed {
			rs.muWrite.Unlock()
			return nil, errors.New("store is closed")
		}
		result = C.storage_query_raw(rs.store, cSQL, cParams)
		rs.muWrite.Unlock()
	}
	var success bool
	var errMsg, jsonStr string
	success = bool(result.success)
	if !success {
		errMsg = C.GoString(result.error_msg)
	} else if result.attestation_json != nil {
		jsonStr = C.GoString(result.attestation_json)
	}
	C.attestation_result_free(result)
	logSlowOp(start, "storage_query_raw sql="+sql)

	if !success {
		return nil, errors.Newf("raw query failed: %s", errMsg)
	}

	if jsonStr == "" {
		return []*types.As{}, nil
	}

	var rustAttestations []json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &rustAttestations); err != nil {
		return nil, errors.Wrap(err, "failed to parse attestation array")
	}

	attestations := make([]*types.As, 0, len(rustAttestations))
	for _, raw := range rustAttestations {
		as, err := fromRustJSON([]byte(raw))
		if err != nil {
			return nil, errors.Wrap(err, "failed to convert attestation from Rust JSON")
		}
		attestations = append(attestations, as)
	}

	return attestations, nil
}

// WALCheckpointTruncate runs a TRUNCATE WAL checkpoint through Rust FFI.
// Closes all read connections, checkpoints, and reopens them.
// Acquires muWrite to prevent concurrent writes during checkpoint.
func (rs *RustStore) WALCheckpointTruncate() (busy, walPages, checkpointedPages int, err error) {
	asked := time.Now()
	rs.muWrite.Lock()
	held := time.Now()
	rs.SetWriteHolder("wal-checkpoint")
	defer func() { rs.ClearWriteHolder(); rs.muWrite.Unlock() }()
	defer func() { keepCheckpoint("TRUNCATE", rs.dbPath, asked, held, busy, walPages, checkpointedPages, err) }()

	if rs.closed {
		return 0, 0, 0, errors.New("store is closed")
	}

	n := len(rs.readPool)

	// Lock all read pool entries so no Go code is using them
	rs.holdEveryReadConn("wal-checkpoint")

	// Build C array of read conn pointers
	var conns **C.ReadConn
	if n > 0 {
		arr := make([]*C.ReadConn, n)
		for i, entry := range rs.readPool {
			arr[i] = entry.conn
		}
		conns = &arr[0]

		result := C.storage_wal_checkpoint(rs.store, conns, C.size_t(n))

		// Write new pointers back
		for i, entry := range rs.readPool {
			entry.conn = arr[i]
		}

		// Unlock all read pool entries
		rs.freeEveryReadConn()

		if !result.success {
			errMsg := C.GoString(result.error_msg)
			C.storage_string_free(result.error_msg)
			return 0, 0, 0, errors.Newf("WAL checkpoint failed: %s", errMsg)
		}

		return int(result.busy), int(result.wal_pages), int(result.checkpointed_pages), nil
	}

	// No read pool (in-memory store) — just unlock and return
	rs.freeEveryReadConn()
	return 0, 0, 0, nil
}

// 「[Opus 5.5] WALCheckpointPassive runs a PASSIVE WAL checkpoint on a connection of its」
// 「[Opus 5.5] own, holding no lock of the store's: writes go on while it copies.」
// 「[Opus 5.5] On K one under muWrite ran 182,268 ms and a store write waited 182,187 ms.」
func (rs *RustStore) WALCheckpointPassive() (busy, walPages, checkpointedPages int, err error) {
	asked := time.Now()
	defer func() {
		keepCheckpoint("PASSIVE", rs.dbPath, asked, asked, busy, walPages, checkpointedPages, err)
	}()
	if rs.dbPath == "" {
		return 0, 0, 0, nil
	}
	cPath := C.CString(rs.dbPath)
	defer C.free(unsafe.Pointer(cPath))
	result := C.storage_wal_checkpoint_passive_at(cPath)
	if !result.success {
		msg := C.GoString(result.error_msg)
		C.storage_string_free(result.error_msg)
		return 0, 0, 0, errors.Newf("PASSIVE WAL checkpoint of %s failed: %s", rs.dbPath, msg)
	}
	return int(result.busy), int(result.wal_pages), int(result.checkpointed_pages), nil
}

// 「[Opus 5.5] WALCheckpointRestart runs a RESTART WAL checkpoint on a connection of its」
// 「[Opus 5.5] own, holding no lock of the store's, waiting up to wait for the readers」
// 「[Opus 5.5] there are. Readers that always overlap never leave the WAL a moment to start」
// 「[Opus 5.5] over: on Q PASSIVE copied all 4,761,433 frames at 12:56:39 and the WAL had」
// 「[Opus 5.5] 5,368,881 at 13:07:24. Once RESTART has run, the next write starts it over.」
func (rs *RustStore) WALCheckpointRestart(wait time.Duration) (busy, walPages, checkpointedPages int, err error) {
	asked := time.Now()
	defer func() {
		keepCheckpoint("RESTART", rs.dbPath, asked, asked, busy, walPages, checkpointedPages, err)
	}()
	if rs.dbPath == "" {
		return 0, 0, 0, nil
	}
	cPath := C.CString(rs.dbPath)
	defer C.free(unsafe.Pointer(cPath))
	result := C.storage_wal_checkpoint_restart_at(cPath, C.uint32_t(wait.Milliseconds()))
	if !result.success {
		msg := C.GoString(result.error_msg)
		C.storage_string_free(result.error_msg)
		return 0, 0, 0, errors.Newf("RESTART WAL checkpoint of %s failed: %s", rs.dbPath, msg)
	}
	return int(result.busy), int(result.wal_pages), int(result.checkpointed_pages), nil
}

// WALCheckpoint is TRUNCATE once this file's WAL has reached truncateAt, and
// PASSIVE before that: TRUNCATE closes every reader for its length.
func (rs *RustStore) WALCheckpoint(truncateAt int64) (busy, walPages, checkpointedPages int, err error) {
	info, err := os.Stat(rs.dbPath + "-wal")
	switch {
	case err == nil && info.Size() >= truncateAt:
		return rs.WALCheckpointTruncate()
	case err == nil, os.IsNotExist(err):
		return rs.WALCheckpointPassive()
	default:
		return 0, 0, 0, errors.Wrapf(err, "the WAL of %s could not be measured", rs.dbPath)
	}
}

// Version returns the library version.
func Version() string {
	return C.GoString(C.storage_version())
}
