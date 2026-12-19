//! C-compatible FFI interface for SqliteStore
//!
//! Exposes ats-sqlite through a C ABI for integration with Go via CGO.
//!
//! # Memory Ownership Rules
//!
//! - `storage_new()` allocates on Rust heap, caller owns pointer
//! - `storage_free()` must be called to deallocate
//! - String results are owned by caller and must be freed with `storage_string_free()`
//! - JSON strings passed to functions are copied, caller retains ownership

use std::ffi::CStr;
use std::os::raw::c_char;
use std::path::Path;
use std::ptr;

use ats::storage::AttestationStore;
use qntx_ffi_common::{
    cstr_to_str, cstring_new_or_empty, free_boxed, free_cstring, vec_into_raw, FfiResult,
};
use qntx_proto::proto_convert;
use rusqlite::OptionalExtension;

use crate::store::ReadConn;
use crate::SqliteStore;

/// The surface a refusal crossing this FFI names.
const SURFACE: &str = "ats-sqlite";

// Safety limits
const MAX_ID_LENGTH: usize = 256;
const MAX_JSON_LENGTH: usize = 1_000_000; // 1MB

// "if ground is a recording device, it needs to miss not a single sounds"
//
// An attestation is as large as the request that carries it: the node takes a
// body of 10 MB (server/attestation_handlers.go, maxAttestationBody), and a
// store that kept only a megabyte of it refused what the node had let in. A
// line of a transcript ran to 1.08 MB on 2026-11-21 and was refused here.
const MAX_ATTESTATION_JSON_LENGTH: usize = 10 * 1024 * 1024;

/// C-compatible result wrapper
#[repr(C)]
pub struct StorageResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
}

/// C-compatible attestation result (for get operations)
#[repr(C)]
pub struct AttestationResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub attestation_json: *mut c_char, // NULL if not found
}

/// C-compatible string array result (for ids operation)
#[repr(C)]
pub struct StringArrayResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub strings: *mut *mut c_char,
    pub strings_len: usize,
}

/// C-compatible count result
#[repr(C)]
pub struct CountResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub count: usize,
}

impl StorageResultC {
    fn ok() -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
        }
    }
}

impl FfiResult for StorageResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";

    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
        }
    }
}

impl AttestationResultC {
    fn ok(json: String) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            attestation_json: cstring_new_or_empty(&json),
        }
    }

    fn not_found() -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            attestation_json: ptr::null_mut(),
        }
    }
}

impl FfiResult for AttestationResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";

    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            attestation_json: ptr::null_mut(),
        }
    }
}

impl StringArrayResultC {
    fn ok(strings: Vec<String>) -> Self {
        let c_strings: Vec<*mut c_char> = strings
            .into_iter()
            .map(|s| cstring_new_or_empty(&s))
            .collect();

        let (ptr, len) = vec_into_raw(c_strings);

        Self {
            success: true,
            error_msg: ptr::null_mut(),
            strings: ptr,
            strings_len: len,
        }
    }
}

impl FfiResult for StringArrayResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";

    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            strings: ptr::null_mut(),
            strings_len: 0,
        }
    }
}

impl CountResultC {
    fn ok(count: usize) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            count,
        }
    }
}

impl FfiResult for CountResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";

    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            count: 0,
        }
    }
}

// ============================================================================
// Store Lifecycle
// ============================================================================

#[no_mangle]
pub extern "C" fn storage_new_memory() -> *mut SqliteStore {
    qntx_ffi_common::guarded(
        "storage_new_memory",
        || match SqliteStore::in_memory() {
            Ok(store) => Box::into_raw(Box::new(store)),
            Err(e) => {
                eprintln!("ats-sqlite: failed to create in-memory store: {}", e);
                ptr::null_mut()
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_new_file(path: *const c_char) -> *mut SqliteStore {
    qntx_ffi_common::guarded(
        "storage_new_file",
        || {
            let path_str = match unsafe { cstr_to_str(path) } {
                Ok(s) => s,
                Err(e) => {
                    eprintln!("ats-sqlite: invalid path string: {}", e);
                    return ptr::null_mut();
                }
            };

            match SqliteStore::open(Path::new(path_str)) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => {
                    eprintln!("ats-sqlite: failed to open {}: {}", path_str, e);
                    ptr::null_mut()
                }
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_free(store: *mut SqliteStore) {
    qntx_ffi_common::guarded(
        "storage_free",
        || {
            unsafe { free_boxed(store) };
        },
        |_| (),
    )
}

// ============================================================================
// Read Connection (separate pointer, independent of SqliteStore)
// ============================================================================

/// Open a read-only connection from a file-backed store.
/// Returns NULL for in-memory stores or on failure.
/// The returned pointer is independent of the store — Go can access it
/// without creating overlapping Rust references.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_open_read_conn(store: *const SqliteStore) -> *mut ReadConn {
    qntx_ffi_common::guarded(
        "storage_open_read_conn",
        || {
            if store.is_null() {
                return ptr::null_mut();
            }
            let store = unsafe { &*store };
            match store.open_read_conn() {
                Ok(rc) => Box::into_raw(Box::new(rc)),
                Err(e) => {
                    eprintln!("ats-sqlite: failed to open read connection: {}", e);
                    ptr::null_mut()
                }
            }
        },
        |_| std::ptr::null_mut(),
    )
}

/// 「[Opus 5.5] End the statement a read connection runs: it answers interrupted. Nothing when it runs」
/// 「[Opus 5.5] none. Called while another thread reads through the connection, which the caller keeps」
/// 「[Opus 5.5] from being freed meanwhile.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_interrupt(rc: *const ReadConn) {
    qntx_ffi_common::guarded(
        "read_conn_interrupt",
        || {
            if !rc.is_null() {
                unsafe { &*ptr::addr_of!((*rc).ends) }.interrupt();
            }
        },
        |_| (),
    )
}

/// Free a read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_free(rc: *mut ReadConn) {
    qntx_ffi_common::guarded(
        "read_conn_free",
        || {
            unsafe { free_boxed(rc) };
        },
        |_| (),
    )
}

/// WAL checkpoint result
#[repr(C)]
pub struct CheckpointResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub busy: i32,
    pub wal_pages: i32,
    pub checkpointed_pages: i32,
}

impl FfiResult for CheckpointResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";

    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            busy: 0,
            wal_pages: 0,
            checkpointed_pages: 0,
        }
    }
}

/// 「[Opus 5.5] A PASSIVE checkpoint of the database at `path` on a connection of its own:」
/// 「[Opus 5.5] the caller holds no lock of the store's, and writes go on while it runs.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_wal_checkpoint_passive_at(path: *const c_char) -> CheckpointResultC {
    qntx_ffi_common::guarded_result("storage_wal_checkpoint_passive_at", || {
        let failed = |msg: String| CheckpointResultC {
            success: false,
            error_msg: cstring_new_or_empty(&msg),
            busy: 0,
            wal_pages: 0,
            checkpointed_pages: 0,
        };
        if path.is_null() {
            return failed("null path".into());
        }
        let path = match unsafe { CStr::from_ptr(path) }.to_str() {
            Ok(p) => p,
            Err(e) => return failed(format!("path is not UTF-8: {e}")),
        };
        match SqliteStore::wal_checkpoint_passive_at(path) {
            Ok((busy, wal_pages, checkpointed_pages)) => CheckpointResultC {
                success: true,
                error_msg: ptr::null_mut(),
                busy,
                wal_pages,
                checkpointed_pages,
            },
            Err(e) => failed(e.to_string()),
        }
    })
}

/// 「[Opus 5.5] Run a RESTART checkpoint on a connection of its own, waiting up to」
/// 「[Opus 5.5] `wait_ms` for the readers there are: the caller holds no lock of the」
/// 「[] store's.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_wal_checkpoint_restart_at(
    path: *const c_char,
    wait_ms: u32,
) -> CheckpointResultC {
    qntx_ffi_common::guarded_result("storage_wal_checkpoint_restart_at", || {
        let failed = |msg: String| CheckpointResultC {
            success: false,
            error_msg: cstring_new_or_empty(&msg),
            busy: 0,
            wal_pages: 0,
            checkpointed_pages: 0,
        };
        if path.is_null() {
            return failed("null path".into());
        }
        let path = match unsafe { CStr::from_ptr(path) }.to_str() {
            Ok(p) => p,
            Err(e) => return failed(format!("path is not UTF-8: {e}")),
        };
        match SqliteStore::wal_checkpoint_restart_at(path, wait_ms) {
            Ok((busy, wal_pages, checkpointed_pages)) => CheckpointResultC {
                success: true,
                error_msg: ptr::null_mut(),
                busy,
                wal_pages,
                checkpointed_pages,
            },
            Err(e) => failed(e.to_string()),
        }
    })
}

/// Run a TRUNCATE checkpoint. Closes all provided read connections first,
/// runs the checkpoint on the write connection, then reopens read connections
/// and writes new pointers back to the array.
///
/// `read_conns` is a mutable array of `count` ReadConn pointers. On success,
/// each slot is replaced with a fresh read connection. On failure, slots that
/// were closed are set to NULL.
///
/// Caller must hold the write mutex (muWrite) before calling.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_wal_checkpoint(
    store: *mut SqliteStore,
    read_conns: *mut *mut ReadConn,
    count: usize,
) -> CheckpointResultC {
    qntx_ffi_common::guarded_result("storage_wal_checkpoint", || {
        if store.is_null() {
            return CheckpointResultC {
                success: false,
                error_msg: cstring_new_or_empty("null store pointer"),
                busy: 0,
                wal_pages: 0,
                checkpointed_pages: 0,
            };
        }
        let store = unsafe { &*store };
        let slots = if read_conns.is_null() || count == 0 {
            &mut [][..]
        } else {
            unsafe { std::slice::from_raw_parts_mut(read_conns, count) }
        };

        // Phase 1: close all read connections (drops SQLite file handles)
        for slot in slots.iter_mut() {
            if !slot.is_null() {
                unsafe { free_boxed(*slot) };
                *slot = ptr::null_mut();
            }
        }

        // Phase 2: TRUNCATE checkpoint on write connection
        let (busy, wal_pages, checkpointed_pages) = match store.wal_checkpoint_truncate() {
            Ok(r) => r,
            Err(e) => {
                // Reopen read connections even on checkpoint failure
                for slot in slots.iter_mut() {
                    match store.open_read_conn() {
                        Ok(rc) => *slot = Box::into_raw(Box::new(rc)),
                        Err(_) => *slot = ptr::null_mut(),
                    }
                }
                return CheckpointResultC {
                    success: false,
                    error_msg: cstring_new_or_empty(&format!("{}", e)),
                    busy: 0,
                    wal_pages: 0,
                    checkpointed_pages: 0,
                };
            }
        };

        // Phase 3: reopen all read connections
        for slot in slots.iter_mut() {
            match store.open_read_conn() {
                Ok(rc) => *slot = Box::into_raw(Box::new(rc)),
                Err(e) => {
                    eprintln!(
                        "ats-sqlite: failed to reopen read connection after checkpoint: {}",
                        e
                    );
                    *slot = ptr::null_mut();
                }
            }
        }

        CheckpointResultC {
            success: true,
            error_msg: ptr::null_mut(),
            busy,
            wal_pages,
            checkpointed_pages,
        }
    })
}

/// Get an attestation by ID through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_get(rc: *const ReadConn, id: *const c_char) -> AttestationResultC {
    qntx_ffi_common::guarded_result("read_conn_get", || {
        if rc.is_null() {
            return AttestationResultC::error("null read connection");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        if id_str.len() > MAX_ID_LENGTH {
            return AttestationResultC::error("ID exceeds maximum length");
        }
        let rc = unsafe { &*rc };
        let mut stmt = match rc.conn.prepare(
            "SELECT id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did FROM attestations WHERE id = ?",
        ) {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(&format!("{}", e)),
        };
        let result = match stmt
            .query_row([id_str], |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, String>(2)?,
                    row.get::<_, String>(3)?,
                    row.get::<_, String>(4)?,
                    row.get::<_, String>(5)?,
                    row.get::<_, String>(6)?,
                    row.get::<_, Option<String>>(7)?,
                    row.get::<_, String>(8)?,
                    row.get::<_, Option<Vec<u8>>>(9)?,
                    row.get::<_, Option<String>>(10)?,
                ))
            })
            .optional()
        {
            Ok(r) => r,
            Err(e) => return AttestationResultC::error(&format!("{}", e)),
        };
        match result {
            None => AttestationResultC::not_found(),
            Some(row_data) => match SqliteStore::row_to_attestation(row_data) {
                Ok(attestation) => {
                    let proto = proto_convert::to_proto(attestation);
                    match serde_json::to_string(&proto) {
                        Ok(json) => AttestationResultC::ok(json),
                        Err(e) => AttestationResultC::error(&format!("failed to serialize: {}", e)),
                    }
                }
                Err(e) => AttestationResultC::error(&format!("{}", e)),
            },
        }
    })
}

/// Check if an attestation exists through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_exists(rc: *const ReadConn, id: *const c_char) -> StorageResultC {
    qntx_ffi_common::guarded_result("read_conn_exists", || {
        if rc.is_null() {
            return StorageResultC::error("null read connection");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let rc = unsafe { &*rc };
        match rc
            .conn
            .query_row("SELECT 1 FROM attestations WHERE id = ?", [id_str], |_| {
                Ok(())
            }) {
            Ok(()) => StorageResultC::ok(),
            Err(rusqlite::Error::QueryReturnedNoRows) => StorageResultC {
                success: false,
                error_msg: ptr::null_mut(),
            },
            Err(e) => StorageResultC::error(&format!("{}", e)),
        }
    })
}

/// Query attestations through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_query(
    rc: *const ReadConn,
    filter_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("read_conn_query", || {
        if rc.is_null() {
            return AttestationResultC::error("null read connection");
        }
        let filter_str = match unsafe { cstr_to_str(filter_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        if filter_str.len() > MAX_JSON_LENGTH {
            return AttestationResultC::error("filter JSON exceeds maximum length");
        }
        let rc = unsafe { &*rc };
        let filter: ats::AxFilter = match serde_json::from_str(filter_str) {
            Ok(f) => f,
            Err(e) => return AttestationResultC::error(&format!("invalid filter JSON: {}", e)),
        };

        if let Some(over) = &filter.over {
            return AttestationResultC::error(&raw_over(over));
        }

        // Build the same query as QueryStore::query but using rc.conn
        use crate::store::build_query_sql;
        let (sql, params) = build_query_sql(&filter);

        let mut stmt = match rc.conn.prepare(&sql) {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(&format!("{}", e)),
        };

        let param_refs: Vec<&dyn rusqlite::ToSql> =
            params.iter().map(|p| p as &dyn rusqlite::ToSql).collect();

        let rows = match stmt.query_map(&param_refs[..], |row| {
            Ok((
                row.get::<_, String>(0)?,
                row.get::<_, String>(1)?,
                row.get::<_, String>(2)?,
                row.get::<_, String>(3)?,
                row.get::<_, String>(4)?,
                row.get::<_, String>(5)?,
                row.get::<_, String>(6)?,
                row.get::<_, Option<String>>(7)?,
                row.get::<_, String>(8)?,
                row.get::<_, Option<Vec<u8>>>(9)?,
                row.get::<_, Option<String>>(10)?,
            ))
        }) {
            Ok(r) => r,
            Err(e) => return AttestationResultC::error(&format!("{}", e)),
        };

        let mut attestations = Vec::new();
        for row_result in rows {
            let row_data = match row_result {
                Ok(r) => r,
                Err(e) => return AttestationResultC::error(&format!("{}", e)),
            };
            match SqliteStore::row_to_attestation(row_data) {
                Ok(a) => attestations.push(a),
                Err(e) => return AttestationResultC::error(&format!("{}", e)),
            }
        }

        let proto_attestations: Vec<qntx_proto::Attestation> = attestations
            .into_iter()
            .map(proto_convert::to_proto)
            .collect();
        match serde_json::to_string(&proto_attestations) {
            Ok(json) => AttestationResultC::ok(json),
            Err(e) => AttestationResultC::error(&format!("failed to serialize results: {}", e)),
        }
    })
}

/// Get all attestation IDs through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_ids(rc: *const ReadConn) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("read_conn_ids", || {
        if rc.is_null() {
            return StringArrayResultC::error("null read connection");
        }
        let rc = unsafe { &*rc };
        match query_distinct(
            &rc.conn,
            "SELECT id FROM attestations ORDER BY created_at DESC",
        ) {
            Ok(ids) => StringArrayResultC::ok(ids),
            Err(e) => StringArrayResultC::error(&e),
        }
    })
}

/// Get total count through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_count(rc: *const ReadConn) -> CountResultC {
    qntx_ffi_common::guarded_result("read_conn_count", || {
        if rc.is_null() {
            return CountResultC::error("null read connection");
        }
        let rc = unsafe { &*rc };
        match rc
            .conn
            .query_row(crate::store::COUNT_SQL, [], |row| row.get::<_, usize>(0))
        {
            Ok(count) => CountResultC::ok(count),
            Err(e) => CountResultC::error(&format!("{}", e)),
        }
    })
}

/// Whether any attestation is held, as a count of 0 or 1: one row read, where
/// COUNT(*) reads them all.
const HOLDS_ANY: &str = "SELECT EXISTS(SELECT 1 FROM attestations)";

fn holds_any(conn: &rusqlite::Connection) -> CountResultC {
    match conn.query_row(HOLDS_ANY, [], |row| row.get::<_, bool>(0)) {
        Ok(held) => CountResultC::ok(usize::from(held)),
        Err(e) => CountResultC::error(e.to_string()),
    }
}

/// Whether any attestation is held, through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_holds_any(rc: *const ReadConn) -> CountResultC {
    qntx_ffi_common::guarded_result("read_conn_holds_any", || {
        if rc.is_null() {
            return CountResultC::error("null read connection");
        }
        holds_any(&unsafe { &*rc }.conn)
    })
}

/// Whether any attestation is held, through the store's own connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_holds_any(store: *const SqliteStore) -> CountResultC {
    qntx_ffi_common::guarded_result("storage_holds_any", || {
        if store.is_null() {
            return CountResultC::error("null store pointer");
        }
        holds_any(unsafe { &*store }.connection())
    })
}

/// Get distinct predicates through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_predicates(rc: *const ReadConn) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("read_conn_predicates", || {
        if rc.is_null() {
            return StringArrayResultC::error("null read connection");
        }
        let rc = unsafe { &*rc };
        match query_distinct(
            &rc.conn,
            "SELECT DISTINCT predicate FROM attestation_predicates ORDER BY predicate",
        ) {
            Ok(values) => StringArrayResultC::ok(values),
            Err(e) => StringArrayResultC::error(&e.to_string()),
        }
    })
}

/// Get distinct contexts through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_contexts(rc: *const ReadConn) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("read_conn_contexts", || {
        if rc.is_null() {
            return StringArrayResultC::error("null read connection");
        }
        let rc = unsafe { &*rc };
        match query_distinct(
            &rc.conn,
            "SELECT DISTINCT context FROM attestation_contexts ORDER BY context",
        ) {
            Ok(values) => StringArrayResultC::ok(values),
            Err(e) => StringArrayResultC::error(&e.to_string()),
        }
    })
}

/// Get storage stats through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_stats(rc: *const ReadConn) -> AttestationResultC {
    qntx_ffi_common::guarded_result("read_conn_stats", || {
        if rc.is_null() {
            return AttestationResultC::error("null read connection");
        }
        let rc = unsafe { &*rc };
        let count = |sql: &str| -> Result<usize, String> {
            rc.conn
                .query_row(sql, [], |row| row.get::<_, usize>(0))
                .map_err(|e| format!("{}", e))
        };
        let total = match count(crate::store::COUNT_SQL) {
            Ok(v) => v,
            Err(e) => return AttestationResultC::error(&e),
        };
        let subjects = match count("SELECT COUNT(DISTINCT subject) FROM attestation_subjects") {
            Ok(v) => v,
            Err(e) => return AttestationResultC::error(&e),
        };
        let predicates = match count("SELECT COUNT(DISTINCT predicate) FROM attestation_predicates")
        {
            Ok(v) => v,
            Err(e) => return AttestationResultC::error(&e),
        };
        let contexts = match count("SELECT COUNT(DISTINCT context) FROM attestation_contexts") {
            Ok(v) => v,
            Err(e) => return AttestationResultC::error(&e),
        };
        let actors = match count("SELECT COUNT(DISTINCT actor) FROM attestation_actors") {
            Ok(v) => v,
            Err(e) => return AttestationResultC::error(&e),
        };
        let json = format!(
            r#"{{"total_attestations":{},"unique_subjects":{},"unique_predicates":{},"unique_contexts":{},"unique_actors":{}}}"#,
            total, subjects, predicates, contexts, actors,
        );
        AttestationResultC::ok(json)
    })
}

/// Execute a raw SQL query through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_query_raw(
    rc: *const ReadConn,
    sql: *const c_char,
    params_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("read_conn_query_raw", || {
        if rc.is_null() {
            return AttestationResultC::error("null read connection");
        }
        let sql_str = match unsafe { cstr_to_str(sql) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        let params_str = match unsafe { cstr_to_str(params_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        let sql_upper = sql_str.trim().to_uppercase();
        if !sql_upper.starts_with("SELECT") {
            return AttestationResultC::error("raw query must be a SELECT statement");
        }
        let rc = unsafe { &*rc };

        let params: Vec<serde_json::Value> = if params_str.is_empty() || params_str == "[]" {
            Vec::new()
        } else {
            match serde_json::from_str(params_str) {
                Ok(p) => p,
                Err(e) => return AttestationResultC::error(&format!("invalid params JSON: {}", e)),
            }
        };
        let mut stmt = match rc.conn.prepare(sql_str) {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(&format!("{}", e)),
        };
        let param_refs: Vec<Box<dyn rusqlite::types::ToSql>> = params
            .iter()
            .map(|v| -> Box<dyn rusqlite::types::ToSql> {
                match v {
                    serde_json::Value::String(s) => Box::new(s.clone()),
                    serde_json::Value::Number(n) => {
                        if let Some(i) = n.as_i64() {
                            Box::new(i)
                        } else if let Some(f) = n.as_f64() {
                            Box::new(f)
                        } else {
                            Box::new(n.to_string())
                        }
                    }
                    serde_json::Value::Bool(b) => Box::new(*b),
                    serde_json::Value::Null => Box::new(rusqlite::types::Null),
                    _ => Box::new(v.to_string()),
                }
            })
            .collect();
        let param_slice: Vec<&dyn rusqlite::types::ToSql> =
            param_refs.iter().map(|p| p.as_ref()).collect();

        let rows = match stmt.query_map(param_slice.as_slice(), |row| {
            Ok((
                row.get::<_, String>(0)?,
                row.get::<_, String>(1)?,
                row.get::<_, String>(2)?,
                row.get::<_, String>(3)?,
                row.get::<_, String>(4)?,
                row.get::<_, String>(5)?,
                row.get::<_, String>(6)?,
                row.get::<_, Option<String>>(7)?,
                row.get::<_, String>(8)?,
                row.get::<_, Option<Vec<u8>>>(9)?,
                row.get::<_, Option<String>>(10)?,
            ))
        }) {
            Ok(r) => r,
            Err(e) => return AttestationResultC::error(&format!("{}", e)),
        };
        let mut attestations = Vec::new();
        for row_result in rows {
            let row_data = match row_result {
                Ok(r) => r,
                Err(e) => return AttestationResultC::error(&format!("{}", e)),
            };
            match SqliteStore::row_to_attestation(row_data) {
                Ok(a) => attestations.push(a),
                Err(e) => return AttestationResultC::error(&format!("{}", e)),
            }
        }
        let protos: Vec<qntx_proto::Attestation> = attestations
            .into_iter()
            .map(proto_convert::to_proto)
            .collect();
        match serde_json::to_string(&protos) {
            Ok(json) => AttestationResultC::ok(json),
            Err(e) => AttestationResultC::error(&format!("failed to serialize results: {}", e)),
        }
    })
}

/// Run PRAGMA integrity_check through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_integrity_check(rc: *const ReadConn) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("read_conn_integrity_check", || {
        if rc.is_null() {
            return StringArrayResultC::error("null read connection");
        }
        let rc = unsafe { &*rc };
        match query_distinct(&rc.conn, "PRAGMA integrity_check") {
            Ok(lines) => StringArrayResultC::ok(lines),
            Err(e) => StringArrayResultC::error(&format!("integrity check failed: {}", e)),
        }
    })
}

/// Helper: query a single-column result set.
fn query_distinct(conn: &rusqlite::Connection, sql: &str) -> Result<Vec<String>, String> {
    let mut stmt = conn.prepare(sql).map_err(|e| format!("{}", e))?;
    let rows = stmt
        .query_map([], |row| row.get::<_, String>(0))
        .map_err(|e| format!("{}", e))?;
    let mut results = Vec::new();
    for row in rows {
        results.push(row.map_err(|e| format!("{}", e))?);
    }
    Ok(results)
}

// ============================================================================
// CRUD Operations
// ============================================================================

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_put(
    store: *mut SqliteStore,
    attestation_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("storage_put", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }

        let json_str = match unsafe { cstr_to_str(attestation_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };

        if json_str.len() > MAX_ATTESTATION_JSON_LENGTH {
            return StorageResultC::error("attestation JSON exceeds maximum length");
        }

        let store = unsafe { &mut *store };

        let proto: qntx_proto::Attestation = match serde_json::from_str(json_str) {
            Ok(a) => a,
            Err(e) => return StorageResultC::error(&format!("failed to parse JSON: {}", e)),
        };
        let attestation = proto_convert::from_proto(proto);

        crate::flight_recorder::record_fmt("storage_put", &attestation.id);

        match store.put(attestation) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => {
                StorageResultC::error(&qntx_ffi_common::store::sacred(e, SURFACE, "storage_put"))
            }
        }
    })
}

/// Many attestations, a JSON array of them, written in one transaction
/// (`SqliteStore::put_many`). Answered as a JSON array in the same order: null
/// for one written, and the error `storage_put` would have said for one that
/// was not. Freed with `attestation_result_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_put_many(
    store: *mut SqliteStore,
    attestations_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("storage_put_many", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }
        let json_str = match unsafe { cstr_to_str(attestations_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        let protos: Vec<qntx_proto::Attestation> = match serde_json::from_str(json_str) {
            Ok(a) => a,
            Err(e) => return AttestationResultC::error(format!("failed to parse JSON: {}", e)),
        };
        let attestations: Vec<_> = protos.into_iter().map(proto_convert::from_proto).collect();
        crate::flight_recorder::record_fmt("storage_put_many", &attestations.len().to_string());

        let store = unsafe { &mut *store };
        let answers = match store.put_many(attestations) {
            Ok(answers) => answers,
            Err(e) => {
                return AttestationResultC::error(qntx_ffi_common::store::sacred(
                    e,
                    SURFACE,
                    "storage_put_many",
                ))
            }
        };
        let said: Vec<Option<String>> = answers
            .into_iter()
            .map(|answer| {
                answer
                    .err()
                    .map(|e| qntx_ffi_common::store::sacred(e, SURFACE, "storage_put_many"))
            })
            .collect();
        match serde_json::to_string(&said) {
            Ok(json) => AttestationResultC::ok(json),
            Err(e) => AttestationResultC::error(format!("failed to say the answers: {}", e)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_get(store: *const SqliteStore, id: *const c_char) -> AttestationResultC {
    qntx_ffi_common::guarded_result("storage_get", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }

        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };

        if id_str.len() > MAX_ID_LENGTH {
            return AttestationResultC::error("ID exceeds maximum length");
        }

        let store = unsafe { &*store };

        match store.get(id_str) {
            Ok(Some(attestation)) => {
                let proto = proto_convert::to_proto(attestation);
                match serde_json::to_string(&proto) {
                    Ok(json) => AttestationResultC::ok(json),
                    Err(e) => AttestationResultC::error(&format!("failed to serialize: {}", e)),
                }
            }
            Ok(None) => AttestationResultC::not_found(),
            Err(e) => AttestationResultC::error(&format!("{}", e)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_exists(store: *const SqliteStore, id: *const c_char) -> StorageResultC {
    qntx_ffi_common::guarded_result("storage_exists", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }

        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };

        let store = unsafe { &*store };

        match store.exists(id_str) {
            Ok(true) => StorageResultC::ok(),
            Ok(false) => StorageResultC {
                success: false,
                error_msg: ptr::null_mut(),
            },
            Err(e) => StorageResultC::error(&format!("{}", e)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_delete(store: *mut SqliteStore, id: *const c_char) -> StorageResultC {
    qntx_ffi_common::guarded_result("storage_delete", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }

        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };

        let store = unsafe { &mut *store };

        match store.delete(id_str) {
            Ok(true) => StorageResultC::ok(),
            Ok(false) => StorageResultC::error("not found"),
            Err(e) => StorageResultC::error(&format!("{}", e)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_update(
    store: *mut SqliteStore,
    attestation_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("storage_update", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }

        let json_str = match unsafe { cstr_to_str(attestation_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };

        let store = unsafe { &mut *store };

        let proto: qntx_proto::Attestation = match serde_json::from_str(json_str) {
            Ok(a) => a,
            Err(e) => return StorageResultC::error(&format!("failed to parse JSON: {}", e)),
        };
        let attestation = proto_convert::from_proto(proto);

        match store.update(attestation) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(&qntx_ffi_common::store::sacred(
                e,
                SURFACE,
                "storage_update",
            )),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_ids(store: *const SqliteStore) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("storage_ids", || {
        if store.is_null() {
            return StringArrayResultC::error("null store pointer");
        }

        let store = unsafe { &*store };

        match store.ids() {
            Ok(ids) => StringArrayResultC::ok(ids),
            Err(e) => StringArrayResultC::error(&format!("{}", e)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_count(store: *const SqliteStore) -> CountResultC {
    qntx_ffi_common::guarded_result("storage_count", || {
        if store.is_null() {
            return CountResultC::error("null store pointer");
        }

        let store = unsafe { &*store };

        match store.count() {
            Ok(count) => CountResultC::ok(count),
            Err(e) => CountResultC::error(&format!("{}", e)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_clear(store: *mut SqliteStore) -> StorageResultC {
    qntx_ffi_common::guarded_result("storage_clear", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }

        let store = unsafe { &mut *store };

        match store.clear() {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(&format!("{}", e)),
        }
    })
}

/// Query attestations with filters (returns JSON array of matching attestations)
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_query(
    store: *const SqliteStore,
    filter_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("storage_query", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }

        let filter_str = match unsafe { cstr_to_str(filter_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };

        if filter_str.len() > MAX_JSON_LENGTH {
            return AttestationResultC::error("filter JSON exceeds maximum length");
        }

        let store = unsafe { &*store };

        // Parse filter JSON
        let filter: ats::AxFilter = match serde_json::from_str(filter_str) {
            Ok(f) => f,
            Err(e) => return AttestationResultC::error(&format!("invalid filter JSON: {}", e)),
        };

        if let Some(over) = &filter.over {
            return AttestationResultC::error(&raw_over(over));
        }

        // Query attestations
        use ats::storage::QueryStore;
        let result = match store.query(&filter) {
            Ok(r) => r,
            Err(e) => return AttestationResultC::error(&format!("query failed: {}", e)),
        };

        // Convert attestations to proto types and serialize
        let proto_attestations: Vec<qntx_proto::Attestation> = result
            .attestations
            .into_iter()
            .map(proto_convert::to_proto)
            .collect();
        match serde_json::to_string(&proto_attestations) {
            Ok(json) => AttestationResultC::ok(json),
            Err(e) => AttestationResultC::error(&format!("failed to serialize results: {}", e)),
        }
    })
}

/// Query attestations and resolve them — alias expansion, classification, and
/// conflict resolution, all in Rust.
///
/// This is `storage_query` plus the steps that `AxExecutor` performs in Go
/// around it. It is a **separate** entry point on purpose: `storage_query` and
/// `read_conn_query` are shared with `GetAttestations`, which feeds the REST
/// API and the watcher engine. Those read raw attestations today, and
/// resolution drops superseded ones — folding it into the shared path would
/// silently change what a watcher sees.
///
/// Returns the surviving attestations in resolution order (confidence desc,
/// recency desc, ID asc). Conflicts and the summary are computed but not
/// carried across the boundary; no caller reads them.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_query_resolved(
    store: *const SqliteStore,
    filter_json: *const c_char,
) -> AttestationResultC {
    if store.is_null() {
        return AttestationResultC::error("null store pointer");
    }

    let filter = match parse_filter(filter_json) {
        Ok(f) => f,
        Err(e) => return AttestationResultC::error(&e),
    };

    let store = unsafe { &*store };

    let result = match ats::ax::execute_with_aliases(
        store,
        &filter,
        &ats::classify::TemporalConfig::default(),
        now_ms(),
    ) {
        Ok(r) => r,
        Err(e) => return AttestationResultC::error(&format!("resolved query failed: {}", e)),
    };

    serialize_attestations(result.attestations)
}

/// [`storage_query_resolved`] through the read connection.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn read_conn_query_resolved(
    rc: *const ReadConn,
    filter_json: *const c_char,
) -> AttestationResultC {
    if rc.is_null() {
        return AttestationResultC::error("null read connection");
    }

    let filter = match parse_filter(filter_json) {
        Ok(f) => f,
        Err(e) => return AttestationResultC::error(&e),
    };

    let rc = unsafe { &*rc };
    let aliases = crate::alias::ConnAliases(&rc.conn);

    let expanded = match ats::ax::expand_aliases(&aliases, &filter) {
        Ok(f) => f,
        Err(e) => return AttestationResultC::error(&format!("alias expansion failed: {}", e)),
    };

    let attestations = match ats::ax::over::read_over(&expanded, |f| read_conn_attestations(rc, f))
    {
        Ok(a) => a,
        Err(e) => return AttestationResultC::error(&e),
    };

    let result = ats::ax::resolve(
        attestations,
        &ats::classify::TemporalConfig::default(),
        now_ms(),
    );

    serialize_attestations(result.attestations)
}

/// Why a raw query refuses `over`: it is read on the resolved ax path, which
/// reads the type definitions that say where an attestation starts and ends.
fn raw_over(over: &ats::span::Span) -> String {
    format!("over {over} is read on the resolved ax path, not by a raw query: it needs the type definitions that say where an attestation starts and ends")
}

/// Read and validate an `AxFilter` from a C string.
fn parse_filter(filter_json: *const c_char) -> Result<ats::AxFilter, String> {
    let filter_str = unsafe { cstr_to_str(filter_json) }.map_err(|e| e.to_string())?;

    if filter_str.len() > MAX_JSON_LENGTH {
        return Err("filter JSON exceeds maximum length".to_string());
    }

    serde_json::from_str(filter_str).map_err(|e| format!("invalid filter JSON: {}", e))
}

/// Run a filter against a read connection, returning the matching rows.
fn read_conn_attestations(
    rc: &ReadConn,
    filter: &ats::AxFilter,
) -> Result<Vec<ats::Attestation>, String> {
    use crate::store::build_query_sql;
    let (sql, params) = build_query_sql(filter);

    let mut stmt = rc.conn.prepare(&sql).map_err(|e| format!("{}", e))?;

    let param_refs: Vec<&dyn rusqlite::ToSql> =
        params.iter().map(|p| p as &dyn rusqlite::ToSql).collect();

    let rows = stmt
        .query_map(&param_refs[..], |row| {
            Ok((
                row.get::<_, String>(0)?,
                row.get::<_, String>(1)?,
                row.get::<_, String>(2)?,
                row.get::<_, String>(3)?,
                row.get::<_, String>(4)?,
                row.get::<_, String>(5)?,
                row.get::<_, String>(6)?,
                row.get::<_, Option<String>>(7)?,
                row.get::<_, String>(8)?,
                row.get::<_, Option<Vec<u8>>>(9)?,
                row.get::<_, Option<String>>(10)?,
            ))
        })
        .map_err(|e| format!("{}", e))?;

    let mut attestations = Vec::new();
    for row_result in rows {
        let row_data = row_result.map_err(|e| format!("{}", e))?;
        attestations.push(SqliteStore::row_to_attestation(row_data).map_err(|e| format!("{}", e))?);
    }

    Ok(attestations)
}

/// Convert to proto shape and serialize, the form every attestation-returning
/// FFI function hands back.
fn serialize_attestations(attestations: Vec<ats::Attestation>) -> AttestationResultC {
    let proto: Vec<qntx_proto::Attestation> = attestations
        .into_iter()
        .map(proto_convert::to_proto)
        .collect();

    match serde_json::to_string(&proto) {
        Ok(json) => AttestationResultC::ok(json),
        Err(e) => AttestationResultC::error(&format!("failed to serialize results: {}", e)),
    }
}

/// Wall clock for classification. The `ats` crate takes `now_ms` as a parameter
/// so it stays deterministic and WASM-safe; reading the clock is this layer's job.
fn now_ms() -> i64 {
    chrono::Utc::now().timestamp_millis()
}

// ============================================================================
// Stats
// ============================================================================

/// Get storage statistics. Returns JSON with counts.
///
/// Output JSON: `{"total_attestations":N,"unique_subjects":N,...}`
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_get_stats(store: *const SqliteStore) -> AttestationResultC {
    qntx_ffi_common::guarded_result("storage_get_stats", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }

        let store = unsafe { &*store };

        use ats::storage::QueryStore;
        match store.stats() {
            Ok(stats) => {
                // Serialize StorageStats — it doesn't derive Serialize so do it manually
                let json = format!(
                    r#"{{"total_attestations":{},"unique_subjects":{},"unique_predicates":{},"unique_contexts":{},"unique_actors":{}}}"#,
                    stats.total_attestations,
                    stats.unique_subjects,
                    stats.unique_predicates,
                    stats.unique_contexts,
                    stats.unique_actors,
                );
                AttestationResultC::ok(json)
            }
            Err(e) => AttestationResultC::error(&format!("failed to get stats: {}", e)),
        }
    })
}

// ============================================================================
// Distinct Value Queries
// ============================================================================

/// Get all distinct predicates.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_predicates(store: *const SqliteStore) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("storage_predicates", || {
        if store.is_null() {
            return StringArrayResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        use ats::storage::QueryStore;
        match store.predicates() {
            Ok(values) => StringArrayResultC::ok(values),
            Err(e) => StringArrayResultC::error(&format!("{}", e)),
        }
    })
}

/// Get all distinct contexts.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_contexts(store: *const SqliteStore) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("storage_contexts", || {
        if store.is_null() {
            return StringArrayResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        use ats::storage::QueryStore;
        match store.contexts() {
            Ok(values) => StringArrayResultC::ok(values),
            Err(e) => StringArrayResultC::error(&format!("{}", e)),
        }
    })
}

// ============================================================================
// Raw Query (Go query builder → Rust connection)
// ============================================================================

/// Execute a raw SQL query against attestations through Rust's connection.
///
/// Go keeps its query builder logic; Rust just executes the SQL.
/// The query MUST select standard attestation columns in order.
/// `params_json` is a JSON array of bind parameters, e.g. `["value1", 42]`.
/// Returns JSON array of matching attestations.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_query_raw(
    store: *const SqliteStore,
    sql: *const c_char,
    params_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("storage_query_raw", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }

        let sql_str = match unsafe { cstr_to_str(sql) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };

        let params_str = match unsafe { cstr_to_str(params_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };

        // Safety: reject writes through the raw query path
        let sql_upper = sql_str.trim().to_uppercase();
        if !sql_upper.starts_with("SELECT") {
            return AttestationResultC::error("raw query must be a SELECT statement");
        }

        let store = unsafe { &*store };

        match store.query_attestations_raw(sql_str, params_str) {
            Ok(attestations) => {
                let protos: Vec<qntx_proto::Attestation> = attestations
                    .into_iter()
                    .map(proto_convert::to_proto)
                    .collect();
                match serde_json::to_string(&protos) {
                    Ok(json) => AttestationResultC::ok(json),
                    Err(e) => {
                        AttestationResultC::error(&format!("failed to serialize results: {}", e))
                    }
                }
            }
            Err(e) => AttestationResultC::error(&format!("raw query failed: {}", e)),
        }
    })
}

// ============================================================================
// Memory Management
// ============================================================================

qntx_ffi_common::define_string_free!(storage_string_free);

#[no_mangle]
pub extern "C" fn storage_result_free(result: StorageResultC) {
    qntx_ffi_common::guarded(
        "storage_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn attestation_result_free(result: AttestationResultC) {
    qntx_ffi_common::guarded(
        "attestation_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.attestation_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn string_array_result_free(result: StringArrayResultC) {
    qntx_ffi_common::guarded(
        "string_array_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            qntx_ffi_common::free_cstring_array(result.strings, result.strings_len);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn count_result_free(result: CountResultC) {
    qntx_ffi_common::guarded(
        "count_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
        },
        |_| (),
    )
}

// ============================================================================
// Integrity
// ============================================================================

/// Run PRAGMA integrity_check and return result lines.
/// A healthy database returns a single-element array: ["ok"].
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_integrity_check(store: *const SqliteStore) -> StringArrayResultC {
    qntx_ffi_common::guarded_result("storage_integrity_check", || {
        let store = unsafe {
            match store.as_ref() {
                Some(s) => s,
                None => return StringArrayResultC::error("null store pointer"),
            }
        };
        match store.integrity_check() {
            Ok(lines) => StringArrayResultC::ok(lines),
            Err(e) => StringArrayResultC::error(&format!("integrity check failed: {}", e)),
        }
    })
}

// ============================================================================
// Backup
// ============================================================================

/// Create a hot backup of the database.
/// Does NOT take a store pointer — opens its own read-only source connection
/// to avoid concurrent access with storage_put (which caused SIGBUS).
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn storage_backup(
    src_path: *const c_char,
    dest_path: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("storage_backup", || {
        let src = match unsafe { cstr_to_str(src_path) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let dest = match unsafe { cstr_to_str(dest_path) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        crate::flight_recorder::record_fmt("storage_backup", dest);
        match backup_standalone(src, dest) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(&format!("backup failed: {}", e)),
        }
    })
}

/// Standalone backup — no SqliteStore reference needed.
fn backup_standalone(src_path: &str, dest_path: &str) -> crate::error::Result<()> {
    use crate::error::SqliteError;

    let src = rusqlite::Connection::open_with_flags(
        src_path,
        rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY | rusqlite::OpenFlags::SQLITE_OPEN_NO_MUTEX,
    )
    .map_err(SqliteError::from)?;
    let mut dest = rusqlite::Connection::open(dest_path).map_err(SqliteError::from)?;
    let b = rusqlite::backup::Backup::new(&src, &mut dest).map_err(SqliteError::from)?;

    loop {
        match b.step(5_000).map_err(SqliteError::from)? {
            rusqlite::backup::StepResult::Done => break,
            rusqlite::backup::StepResult::More => {
                std::thread::yield_now();
            }
            rusqlite::backup::StepResult::Busy | rusqlite::backup::StepResult::Locked | _ => {
                std::thread::sleep(std::time::Duration::from_millis(5));
            }
        }
    }
    Ok(())
}

// ============================================================================
// Crash test
// ============================================================================

/// Deliberately abort the process to verify the flight recorder works.
/// Only for development/testing — never call in production.
#[no_mangle]
pub extern "C" fn storage_crash_test() {
    crate::flight_recorder::record("storage_crash_test: deliberate crash");
    std::process::abort();
}

// ============================================================================
// Utilities
// ============================================================================

qntx_ffi_common::define_version_fn!(storage_version);

#[cfg(test)]
mod tests {
    use super::*;
    use std::ffi::CString;

    #[test]
    fn test_lifecycle() {
        let store = storage_new_memory();
        assert!(!store.is_null());
        storage_free(store);
    }

    #[test]
    fn test_put_and_get() {
        let store = storage_new_memory();
        assert!(!store.is_null());

        let json = r#"{"id":"AS-1","subjects":["ALICE"],"predicates":["knows"],"contexts":["work"],"actors":["human:bob"],"timestamp":1000,"source":"test","attributes":{},"created_at":1000}"#;
        let json_cstr = CString::new(json).unwrap();

        let put_result = storage_put(store, json_cstr.as_ptr());
        assert!(put_result.success);
        storage_result_free(put_result);

        let id_cstr = CString::new("AS-1").unwrap();
        let get_result = storage_get(store, id_cstr.as_ptr());
        assert!(get_result.success);
        assert!(!get_result.attestation_json.is_null());
        attestation_result_free(get_result);

        storage_free(store);
    }
}
