//! C-compatible FFI for the DuckDB attestation store.
//!
//! Mirrors the surface of `ats-sqlite/src/ffi.rs` — same result types, same
//! ownership rules — so the Go side can share memory-management helpers.
//!
//! Ownership: `duckdb_storage_new` allocates on the Rust heap; caller must
//! `duckdb_storage_free`. Strings returned in result structs are owned by the
//! caller and must be freed with `duckdb_string_free`.

use std::os::raw::c_char;
use std::ptr;

use ats::storage::{AttestationStore, StoreError};
use qntx_ffi_common::{
    cstr_to_str, cstring_new_or_empty, cstring_new_or_fallback, free_boxed, free_cstring, FfiResult,
};
use qntx_proto::proto_convert;

use crate::error::{DuckdbError, Object};
use crate::{DuckdbStore, QueryFilter};

// ============================================================================
// Result structs (shape-identical to ats-sqlite/src/ffi.rs)
// ============================================================================

const MAX_ID_LENGTH: usize = 256;
const MAX_JSON_LENGTH: usize = 1_000_000;

// "if ground is a recording device, it needs to miss not a single sounds"
//
// An attestation is as large as the request that carries it: the node takes a
// body of 10 MB (server/attestation_handlers.go, maxAttestationBody), and a
// store that kept only a megabyte of it refused what the node had let in. A
// line of a transcript ran to 1.08 MB on 2026-11-21 and was refused here.
const MAX_ATTESTATION_JSON_LENGTH: usize = 10 * 1024 * 1024;

#[repr(C)]
pub struct StorageResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
}

#[repr(C)]
pub struct AttestationResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub attestation_json: *mut c_char,
}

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

/// What one merge did: the files it replaced and the bytes of the file it wrote.
#[repr(C)]
pub struct MergedResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub files: usize,
    pub bytes: u64,
}

impl MergedResultC {
    fn ok(merged: crate::Merged) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            files: merged.files,
            bytes: merged.bytes,
        }
    }
}

impl FfiResult for MergedResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            files: 0,
            bytes: 0,
        }
    }
}

/// What one store asked its location for: a row per reader per request.
#[repr(C)]
pub struct AskedResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub asked_json: *mut c_char,
}

impl AskedResultC {
    fn ok(asked: Vec<crate::objects::Asked>) -> Self {
        match serde_json::to_string(&asked) {
            Ok(json) => Self {
                success: true,
                error_msg: ptr::null_mut(),
                asked_json: cstring_new_or_empty(&json),
            },
            Err(e) => Self::error(e.crosses("duckdb_storage_requests")),
        }
    }
}

impl FfiResult for AskedResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            asked_json: ptr::null_mut(),
        }
    }
}

/// 「[Opus 5.6] Parquet files by path, as a JSON array of strings.」
#[repr(C)]
pub struct FilesResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub files_json: *mut c_char,
}

impl FilesResultC {
    fn ok(files: &[String], call: &'static str) -> Self {
        match serde_json::to_string(files) {
            Ok(json) => Self {
                success: true,
                error_msg: ptr::null_mut(),
                files_json: cstring_new_or_empty(&json),
            },
            Err(e) => Self::error(e.crosses(call)),
        }
    }
}

impl FfiResult for FilesResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            files_json: ptr::null_mut(),
        }
    }
}

// ============================================================================
// Store lifecycle
// ============================================================================

/// Write the reason a constructor is returning null into the caller's slot.
/// A constructor answers with a pointer, so the cause has nowhere to ride
/// except an out-parameter. Printing it to stderr left the caller holding a
/// null and writing its own guess about why.
fn fail_with<T>(error_out: *mut *mut c_char, call: &'static str, e: DuckdbError) -> *mut T {
    if !error_out.is_null() {
        let json = e.sacred_json(call);
        unsafe { *error_out = cstring_new_or_fallback(&json, "the reason could not be encoded") };
    }
    ptr::null_mut()
}

/// A C string argument as a `&str`, or the typed refusal naming which
/// argument of which call was not one.
unsafe fn argument<'a>(
    call: &'static str,
    name: &'static str,
    ptr: *const c_char,
) -> std::result::Result<&'a str, DuckdbError> {
    unsafe { cstr_to_str(ptr) }.map_err(|source| DuckdbError::BadArgument {
        call,
        argument: name,
        source,
    })
}

/// A store that did not open, wrapped with where it was asked to open.
fn open_failed(
    what: Object,
    location: &str,
    namespace: Option<&str>,
    source: DuckdbError,
) -> DuckdbError {
    DuckdbError::Open {
        what,
        location: location.to_string(),
        namespace: namespace.map(str::to_string),
        source: Box::new(source),
    }
}

/// What an error is when it leaves through the FFI: the sacred shape, as the
/// bytes of its JSON, naming the call it left through.
trait Crosses {
    fn crosses(self, call: &str) -> String;
}

impl Crosses for DuckdbError {
    fn crosses(self, call: &str) -> String {
        self.sacred_json(call)
    }
}

impl Crosses for StoreError {
    fn crosses(self, call: &str) -> String {
        qntx_ffi_common::store::sacred(self, crate::error::SURFACE, call)
    }
}

impl Crosses for serde_json::Error {
    fn crosses(self, call: &str) -> String {
        DuckdbError::Serde(self).sacred_json(call)
    }
}

impl Crosses for qntx_ffi_common::CStrError {
    fn crosses(self, call: &str) -> String {
        DuckdbError::BadArgument {
            call: "",
            argument: "",
            source: self,
        }
        .sacred_json(call)
    }
}

/// Open a DuckDB-backed store at the given location URL.
/// Returns NULL on failure, writing the reason into `error_out`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_new(
    location: *const c_char,
    namespace: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut DuckdbStore {
    qntx_ffi_common::guarded(
        "duckdb_storage_new",
        || {
            const CALL: &str = "duckdb_storage_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let ns = match unsafe { argument(CALL, "namespace", namespace) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match DuckdbStore::open(loc, ns) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(
                    error_out,
                    CALL,
                    open_failed(Object::Attestations, loc, Some(ns), e),
                ),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_free(store: *mut DuckdbStore) {
    qntx_ffi_common::guarded(
        "duckdb_storage_free",
        || {
            unsafe { free_boxed(store) };
        },
        |_| (),
    )
}

// ============================================================================
// CRUD
// ============================================================================

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_put(
    store: *mut DuckdbStore,
    attestation_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_put", || {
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
            Err(e) => return StorageResultC::error(e.crosses("duckdb_storage_put")),
        };
        let attestation = proto_convert::from_proto(proto);
        match store.put(attestation) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_storage_put")),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_get(
    store: *const DuckdbStore,
    id: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_get", || {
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
                    Err(e) => AttestationResultC::error(e.crosses("duckdb_storage_get")),
                }
            }
            Ok(None) => AttestationResultC::not_found(),
            Err(e) => AttestationResultC::error(e.crosses("duckdb_storage_get")),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_exists(
    store: *const DuckdbStore,
    id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_exists", || {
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
            Err(e) => StorageResultC::error(e.crosses("duckdb_storage_exists")),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_delete(
    store: *mut DuckdbStore,
    id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_delete", || {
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
            Err(e) => StorageResultC::error(e.crosses("duckdb_storage_delete")),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_count(store: *const DuckdbStore) -> CountResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_count", || {
        if store.is_null() {
            return CountResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        match store.count() {
            Ok(count) => CountResultC::ok(count),
            Err(e) => CountResultC::error(e.crosses("duckdb_storage_count")),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_clear(store: *mut DuckdbStore) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_clear", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }
        let store = unsafe { &mut *store };
        match store.clear() {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_storage_clear")),
        }
    })
}

/// Filter query. `filter_json` is the JSON serialization of `QueryFilter`
/// (see `lib.rs`). Returns a JSON array of attestations (empty array when
/// no rows match) via `AttestationResultC::attestation_json`; caller frees
/// with `duckdb_attestation_result_free`.
///
/// Same input/output shape as `ats-sqlite`'s `storage_query`, so the Go
/// wrapper can build the same JSON for either backend.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_query(
    store: *const DuckdbStore,
    filter_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_query", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }
        let json_str = match unsafe { cstr_to_str(filter_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return AttestationResultC::error("filter JSON exceeds maximum length");
        }
        let filter: QueryFilter = match serde_json::from_str(json_str) {
            Ok(f) => f,
            Err(e) => return AttestationResultC::error(e.crosses("duckdb_storage_query")),
        };
        let store = unsafe { &*store };
        let attestations = match store.query(&filter) {
            Ok(a) => a,
            Err(e) => return AttestationResultC::error(e.crosses("duckdb_storage_query")),
        };
        let protos: Vec<qntx_proto::Attestation> = attestations
            .into_iter()
            .map(proto_convert::to_proto)
            .collect();
        match serde_json::to_string(&protos) {
            Ok(json) => AttestationResultC::ok(json),
            Err(e) => AttestationResultC::error(e.crosses("duckdb_storage_query")),
        }
    })
}

/// Resolve many ids at once, in `duckdb_storage_query`'s array shape.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_get_many(
    store: *const DuckdbStore,
    ids_json: *const c_char,
) -> AttestationResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_get_many", || {
        if store.is_null() {
            return AttestationResultC::error("null store pointer");
        }
        let json_str = match unsafe { cstr_to_str(ids_json) } {
            Ok(s) => s,
            Err(e) => return AttestationResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return AttestationResultC::error("id list JSON exceeds maximum length");
        }
        let ids: Vec<String> = match serde_json::from_str(json_str) {
            Ok(v) => v,
            Err(e) => return AttestationResultC::error(e.crosses("duckdb_storage_get_many")),
        };
        if ids.iter().any(|id| id.len() > MAX_ID_LENGTH) {
            return AttestationResultC::error("ID exceeds maximum length");
        }
        let store = unsafe { &*store };
        // Ids not held come back absent, so the caller matches on id, not order.
        let attestations = match store.get_many(&ids) {
            Ok(a) => a,
            Err(e) => return AttestationResultC::error(e.crosses("duckdb_storage_get_many")),
        };
        let protos: Vec<qntx_proto::Attestation> = attestations
            .into_iter()
            .map(proto_convert::to_proto)
            .collect();
        match serde_json::to_string(&protos) {
            Ok(json) => AttestationResultC::ok(json),
            Err(e) => AttestationResultC::error(e.crosses("duckdb_storage_get_many")),
        }
    })
}

/// Flush the in-memory buffer to a new Parquet file under `<location>/attestations/`.
/// Called by Go on a fixed interval and at shutdown; also runs from Drop as
/// a safety net if the process exits without an explicit flush.
///
/// The count is the rows written.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_flush(store: *const DuckdbStore) -> CountResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_flush", || {
        if store.is_null() {
            return CountResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        match store.flush() {
            Ok(rows) => CountResultC::ok(rows),
            Err(e) => CountResultC::error(e.crosses("duckdb_storage_flush")),
        }
    })
}

/// The largest batch `duckdb_storage_write_file` takes. A batch is many
/// attestations, each of which may be as large as one `put` takes.
const MAX_BATCH_JSON_LENGTH: usize = 256_000_000;

/// Write a JSON array of attestations as one new Parquet file under
/// `<location>/attestations/`. The landing file handed them over and already
/// refused duplicates (ADR-037), so no id is looked up here.
///
/// The count is the rows written.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_write_file(
    store: *const DuckdbStore,
    attestations_json: *const c_char,
) -> CountResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_write_file", || {
        if store.is_null() {
            return CountResultC::error("null store pointer");
        }
        let json_str = match unsafe { cstr_to_str(attestations_json) } {
            Ok(s) => s,
            Err(e) => return CountResultC::error(e),
        };
        if json_str.len() > MAX_BATCH_JSON_LENGTH {
            return CountResultC::error("attestation batch JSON exceeds maximum length");
        }
        let protos: Vec<qntx_proto::Attestation> = match serde_json::from_str(json_str) {
            Ok(p) => p,
            Err(e) => return CountResultC::error(e.crosses("duckdb_storage_write_file")),
        };
        let attestations: Vec<_> = protos.into_iter().map(proto_convert::from_proto).collect();
        let store = unsafe { &*store };
        match store.write_file(&attestations) {
            Ok(rows) => CountResultC::ok(rows),
            Err(e) => CountResultC::error(e.crosses("duckdb_storage_write_file")),
        }
    })
}

/// Compaction as ADR-024 declares it, for one namespace's attestations.
///
/// Answers the files merged and the bytes of the file the merge wrote; zero
/// of each when the namespace was not crowded.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_compact(store: *const DuckdbStore) -> MergedResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_compact", || {
        if store.is_null() {
            return MergedResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        match store.compact_when_crowded() {
            Ok(merged) => MergedResultC::ok(merged),
            Err(e) => MergedResultC::error(e.crosses("duckdb_storage_compact")),
        }
    })
}

/// The requests the store has made of its location since it opened.
///
/// A running total, not a delta: this number has more than one reader, and a
/// counter that emptied on being read would answer the second with what the
/// first already took. A caller wanting an interval subtracts.
///
/// The `read_parquet` DuckDB runs holds its own client and is not counted;
/// everything the crate asks for is.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_requests(store: *const DuckdbStore) -> AskedResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_requests", || {
        if store.is_null() {
            return AskedResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        AskedResultC::ok(store.asked())
    })
}

/// How many Parquet files the namespace holds. Against S3, one listing.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_file_count(store: *const DuckdbStore) -> CountResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_file_count", || {
        if store.is_null() {
            return CountResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        match store.file_count() {
            Ok(files) => CountResultC::ok(files),
            Err(e) => CountResultC::error(e.crosses("duckdb_storage_file_count")),
        }
    })
}

/// 「[Opus 5.6] The Parquet files the namespace holds, by path. Against S3, one listing.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_files(store: *const DuckdbStore) -> FilesResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_files", || {
        if store.is_null() {
            return FilesResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        match store.files() {
            Ok(files) => FilesResultC::ok(&files, "duckdb_storage_files"),
            Err(e) => FilesResultC::error(e.crosses("duckdb_storage_files")),
        }
    })
}

/// 「[Opus 5.6] The files the landing file holds every row of (DuckdbStore::held_files).」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_held_files(store: *const DuckdbStore) -> FilesResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_held_files", || {
        if store.is_null() {
            return FilesResultC::error("null store pointer");
        }
        let store = unsafe { &*store };
        FilesResultC::ok(&store.held_files(), "duckdb_storage_held_files")
    })
}

/// 「[Opus 5.6] Says which files the landing file holds every row of, as a JSON array of paths.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_storage_hold_files(
    store: *const DuckdbStore,
    files_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_storage_hold_files", || {
        if store.is_null() {
            return StorageResultC::error("null store pointer");
        }
        let json_str = match unsafe { cstr_to_str(files_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let files: Vec<String> = match serde_json::from_str(json_str) {
            Ok(files) => files,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_storage_hold_files")),
        };
        let store = unsafe { &*store };
        store.hold_files(files);
        StorageResultC::ok()
    })
}

// ============================================================================
// Access tokens
// ============================================================================
//
// A separate handle from the attestation store: tokens are objects under
// `<location>/access_tokens/`, not rows in the in-memory DuckDB table, and
// they outlive any flush.
//
// `now_ms` is supplied by Go on every call that needs a clock. Rust never
// reads one, so the same inputs always produce the same result and a test can
// name the instant a token expired.

use crate::namespace_store::{Definition, NamespaceStore};
use std::collections::HashSet;

use crate::tokens::{TokenRecord, TokenStore};
use crate::users::{UserRecord, UserStore};

#[repr(C)]
pub struct NamespacesResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub namespaces_json: *mut c_char,
}

impl NamespacesResultC {
    fn ok(json: String) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            namespaces_json: cstring_new_or_empty(&json),
        }
    }
}

impl FfiResult for NamespacesResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            namespaces_json: ptr::null_mut(),
        }
    }
}

/// Open namespace management at a storage location.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_new(
    location: *const c_char,
    default_namespace: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut NamespaceStore {
    qntx_ffi_common::guarded(
        "duckdb_namespaces_new",
        || {
            const CALL: &str = "duckdb_namespaces_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let default = match unsafe { argument(CALL, "default_namespace", default_namespace) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match NamespaceStore::open(loc, default) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(
                    error_out,
                    CALL,
                    open_failed(Object::Namespaces, loc, None, e),
                ),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_free(store: *mut NamespaceStore) {
    qntx_ffi_common::guarded(
        "duckdb_namespaces_free",
        || {
            unsafe { free_boxed(store) };
        },
        |_| (),
    )
}

/// The requests the namespace store has made of its location since it opened.
/// One listing spans every namespace, so this is the node's spend and not a
/// namespace's. A running total; a caller wanting an interval subtracts.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_requests(store: *const NamespaceStore) -> AskedResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_requests", || {
        if store.is_null() {
            return AskedResultC::error("null namespace store pointer");
        }
        let store = unsafe { &*store };
        AskedResultC::ok(store.asked())
    })
}

/// Every namespace as JSON. Caller frees with `duckdb_namespaces_result_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_list(store: *const NamespaceStore) -> NamespacesResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_list", || {
        if store.is_null() {
            return NamespacesResultC::error("null namespace store pointer");
        }
        let store = unsafe { &*store };
        let found = match store.list() {
            Ok(found) => found,
            Err(e) => return NamespacesResultC::error(e.crosses("duckdb_namespaces_list")),
        };
        match serde_json::to_string(&found) {
            Ok(json) => NamespacesResultC::ok(json),
            Err(e) => NamespacesResultC::error(e.crosses("duckdb_namespaces_list")),
        }
    })
}

/// Create `name` by writing its `ns.toml`. `definition_json` is a `Definition`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_create(
    store: *const NamespaceStore,
    name: *const c_char,
    definition_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_create", || {
        if store.is_null() {
            return StorageResultC::error("null namespace store pointer");
        }
        let name = match unsafe { cstr_to_str(name) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_namespaces_create")),
        };
        let json = match unsafe { cstr_to_str(definition_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_namespaces_create")),
        };
        let definition: Definition = match serde_json::from_str(json) {
            Ok(definition) => definition,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_namespaces_create")),
        };
        match unsafe { &*store }.create(name, &definition) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_namespaces_create")),
        }
    })
}

/// Turn `name` on or off by rewriting its `ns.toml`. Owner and created_at are
/// kept as they stand.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_set_enabled(
    store: *const NamespaceStore,
    name: *const c_char,
    enabled: bool,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_set_enabled", || {
        if store.is_null() {
            return StorageResultC::error("null namespace store pointer");
        }
        let name = match unsafe { cstr_to_str(name) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_namespaces_set_enabled")),
        };
        match unsafe { &*store }.set_enabled(name, enabled) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_namespaces_set_enabled")),
        }
    })
}

/// Give `name` its storage: `record_json` is a `Record`, `{"kind": "parquet"}`
/// and the like. Given once, from none.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_set_record(
    store: *const NamespaceStore,
    name: *const c_char,
    record_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_set_record", || {
        const CALL: &str = "duckdb_namespaces_set_record";
        if store.is_null() {
            return StorageResultC::error("null namespace store pointer");
        }
        let name = match unsafe { cstr_to_str(name) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        let json = match unsafe { cstr_to_str(record_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        let record: crate::namespace_store::Record = match serde_json::from_str(json) {
            Ok(r) => r,
            Err(e) => return StorageResultC::error(DuckdbError::Serde(e).crosses(CALL)),
        };
        match unsafe { &*store }.set_record(name, record) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses(CALL)),
        }
    })
}

/// Empty default without ending it. The one place data leaves, so the level
/// that reaches it is the caller's to check.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_nuke(store: *const NamespaceStore) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_nuke", || {
        if store.is_null() {
            return StorageResultC::error("null namespace store pointer");
        }
        match unsafe { &*store }.nuke() {
            Ok(_) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_namespaces_nuke")),
        }
    })
}

/// Delete `name` and everything under it. Refuses system, default, and any
/// namespace still enabled.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_namespaces_delete(
    store: *const NamespaceStore,
    name: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_namespaces_delete", || {
        if store.is_null() {
            return StorageResultC::error("null namespace store pointer");
        }
        let name = match unsafe { cstr_to_str(name) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_namespaces_delete")),
        };
        match unsafe { &*store }.delete(name) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_namespaces_delete")),
        }
    })
}

#[repr(C)]
pub struct TokensResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub tokens_json: *mut c_char,
}

impl TokensResultC {
    fn ok(json: String) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            tokens_json: cstring_new_or_empty(&json),
        }
    }
}

impl FfiResult for TokensResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            tokens_json: ptr::null_mut(),
        }
    }
}

#[repr(C)]
pub struct UsersResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub users_json: *mut c_char,
}

impl UsersResultC {
    fn ok(json: String) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            users_json: cstring_new_or_empty(&json),
        }
    }
}

impl FfiResult for UsersResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            users_json: ptr::null_mut(),
        }
    }
}

/// Open the User store, which lives in the system namespace (ADR-031).
///
/// A null return writes the reason into `error_out`, which the caller owns and
/// frees with `duckdb_string_free`. Printing it here instead left Go holding a
/// null pointer and inventing a summary for a cause it never received.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_users_new(
    location: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut UserStore {
    qntx_ffi_common::guarded(
        "duckdb_users_new",
        || {
            const CALL: &str = "duckdb_users_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match UserStore::open(loc) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(error_out, CALL, open_failed(Object::Users, loc, None, e)),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_users_free(store: *mut UserStore) {
    qntx_ffi_common::guarded(
        "duckdb_users_free",
        || {
            unsafe { free_boxed(store) };
        },
        |_| (),
    )
}

/// The requests the User store has made of its location since it opened.
/// A User is held on the node (ADR-037), so these are the take-in at open and
/// the write-back of one the table changed. A running total.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_users_requests(store: *const UserStore) -> AskedResultC {
    qntx_ffi_common::guarded_result("duckdb_users_requests", || {
        if store.is_null() {
            return AskedResultC::error("null user store pointer");
        }
        let store = unsafe { &*store };
        AskedResultC::ok(store.asked())
    })
}

/// Write a User whole, so its keys and accounts can never disagree.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_users_put(
    store: *mut UserStore,
    record_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_users_put", || {
        if store.is_null() {
            return StorageResultC::error("null user store pointer");
        }
        let json_str = match unsafe { cstr_to_str(record_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return StorageResultC::error("user JSON exceeds maximum length");
        }
        let record: UserRecord = match serde_json::from_str(json_str) {
            Ok(r) => r,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_users_put")),
        };
        let store = unsafe { &*store };
        match store.put(&record) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_users_put")),
        }
    })
}

/// The User a route reaches as `UserRecord` JSON, or JSON null for none.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_users_by_route(
    store: *const UserStore,
    route: *const c_char,
) -> UsersResultC {
    qntx_ffi_common::guarded_result("duckdb_users_by_route", || {
        if store.is_null() {
            return UsersResultC::error("null user store pointer");
        }
        let route_str = match unsafe { cstr_to_str(route) } {
            Ok(s) => s,
            Err(e) => return UsersResultC::error(e),
        };
        if route_str.len() > MAX_JSON_LENGTH {
            return UsersResultC::error("route exceeds maximum length");
        }
        let store = unsafe { &*store };
        let found = match store.by_route(route_str) {
            Ok(found) => found,
            Err(e) => return UsersResultC::error(e.crosses("duckdb_users_by_route")),
        };
        match serde_json::to_string(&found) {
            Ok(json) => UsersResultC::ok(json),
            Err(e) => UsersResultC::error(e.crosses("duckdb_users_by_route")),
        }
    })
}

/// Every User as JSON. How many there are is what decides ROOT.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_users_list(store: *const UserStore) -> UsersResultC {
    qntx_ffi_common::guarded_result("duckdb_users_list", || {
        if store.is_null() {
            return UsersResultC::error("null user store pointer");
        }
        let store = unsafe { &*store };
        let users = match store.all() {
            Ok(users) => users,
            Err(e) => return UsersResultC::error(e.crosses("duckdb_users_list")),
        };
        match serde_json::to_string(&users) {
            Ok(json) => UsersResultC::ok(json),
            Err(e) => UsersResultC::error(e.crosses("duckdb_users_list")),
        }
    })
}

/// Open the token store. A record names the namespace it authorizes.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_new(
    location: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut TokenStore {
    qntx_ffi_common::guarded(
        "duckdb_tokens_new",
        || {
            const CALL: &str = "duckdb_tokens_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match TokenStore::open(loc) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(error_out, CALL, open_failed(Object::Tokens, loc, None, e)),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

/// Open the token store, leaving unread the tokens whose hashes `skip` names,
/// one per line. Not held to MAX_JSON_LENGTH: it is not JSON, and it grows
/// with every token the operational db holds as expired.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_new_skipping(
    location: *const c_char,
    skip: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut TokenStore {
    qntx_ffi_common::guarded(
        "duckdb_tokens_new_skipping",
        || {
            const CALL: &str = "duckdb_tokens_new_skipping";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let skip = match unsafe { argument(CALL, "skip", skip) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let skip: HashSet<String> = skip
                .lines()
                .filter(|hash| !hash.is_empty())
                .map(str::to_string)
                .collect();
            match TokenStore::open_skipping(loc, &skip) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(error_out, CALL, open_failed(Object::Tokens, loc, None, e)),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_free(store: *mut TokenStore) {
    qntx_ffi_common::guarded(
        "duckdb_tokens_free",
        || {
            unsafe { free_boxed(store) };
        },
        |_| (),
    )
}

/// Every token whole, hashes included. Caller frees with
/// `duckdb_tokens_result_free`.
///
/// `duckdb_tokens_list` strips the hash, which is right for an API answer and
/// wrong for the one caller that has to key by it: the operational db is
/// rebuilt from this after host loss, and a token without its hash cannot be
/// looked up by a presented bearer (ADR-037).
///
/// The hash is not the token. The raw is an ed25519 seed the holder keeps, and
/// the caller already computes this hash from every bearer it is presented.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_records(store: *const TokenStore) -> TokensResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_records", || {
        if store.is_null() {
            return TokensResultC::error("null token store pointer");
        }
        let store = unsafe { &*store };
        match serde_json::to_string(&store.list()) {
            Ok(json) => TokensResultC::ok(json),
            Err(e) => TokensResultC::error(e.crosses("duckdb_tokens_records")),
        }
    })
}

/// The requests the token store has made of its location since it opened.
///
/// `make parity` reports `access_tokens` as held nowhere on the node, so every
/// one of these is a request a node with the table would not have made. The
/// `touch` behind the bearer path is one PUT per authenticated request.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_requests(store: *const TokenStore) -> AskedResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_requests", || {
        if store.is_null() {
            return AskedResultC::error("null token store pointer");
        }
        let store = unsafe { &*store };
        AskedResultC::ok(store.asked())
    })
}

/// Store a token. `record_json` is a `TokenRecord` — Go mints the raw token
/// and hashes it, so the raw value never crosses this boundary in either
/// direction.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_put(
    store: *mut TokenStore,
    record_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_put", || {
        if store.is_null() {
            return StorageResultC::error("null token store pointer");
        }
        let json_str = match unsafe { cstr_to_str(record_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return StorageResultC::error("token JSON exceeds maximum length");
        }
        let record: TokenRecord = match serde_json::from_str(json_str) {
            Ok(r) => r,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_tokens_put")),
        };
        let store = unsafe { &mut *store };
        match store.put(record) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_tokens_put")),
        }
    })
}

/// Whether the token with this hash authorizes a request at `now_ms`.
///
/// `success` carries the answer and a false one is not an error — same shape
/// as `duckdb_storage_exists`. A caller must distinguish the two by checking
/// `error_msg`, because "this token is revoked" and "the store broke" have to
/// reach the middleware differently.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_lookup(
    store: *const TokenStore,
    hash: *const c_char,
    now_ms: i64,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_lookup", || {
        if store.is_null() {
            return StorageResultC::error("null token store pointer");
        }
        let hash_str = match unsafe { cstr_to_str(hash) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if hash_str.len() > MAX_ID_LENGTH {
            return StorageResultC::error("token hash exceeds maximum length");
        }
        let store = unsafe { &*store };
        if store.lookup(hash_str, now_ms) {
            StorageResultC::ok()
        } else {
            StorageResultC {
                success: false,
                error_msg: ptr::null_mut(),
            }
        }
    })
}

/// The live token this hash names as `TokenSummary` JSON, `null` if none.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_resolve(
    store: *const TokenStore,
    hash: *const c_char,
    now_ms: i64,
) -> TokensResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_resolve", || {
        if store.is_null() {
            return TokensResultC::error("null token store pointer");
        }
        let hash_str = match unsafe { cstr_to_str(hash) } {
            Ok(s) => s,
            Err(e) => return TokensResultC::error(e),
        };
        if hash_str.len() > MAX_ID_LENGTH {
            return TokensResultC::error("token hash exceeds maximum length");
        }
        let store = unsafe { &*store };
        let resolved = store
            .resolve(hash_str, now_ms)
            .map(crate::tokens::TokenSummary::from);
        match serde_json::to_string(&resolved) {
            Ok(json) => TokensResultC::ok(json),
            Err(e) => TokensResultC::error(e.crosses("duckdb_tokens_resolve")),
        }
    })
}

/// The token this hash names whether or not it still works, as `TokenStanding`
/// JSON, `null` if the store never held it.
///
/// `duckdb_tokens_resolve` answers only for a live one, which cannot tell a
/// refresh token spent twice from one nobody issued — and those are opposite
/// facts: the first means revoke everything it led to.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_standing(
    store: *const TokenStore,
    hash: *const c_char,
    now_ms: i64,
) -> TokensResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_standing", || {
        if store.is_null() {
            return TokensResultC::error("null token store pointer");
        }
        let hash_str = match unsafe { cstr_to_str(hash) } {
            Ok(s) => s,
            Err(e) => return TokensResultC::error(e),
        };
        if hash_str.len() > MAX_ID_LENGTH {
            return TokensResultC::error("token hash exceeds maximum length");
        }
        let store = unsafe { &*store };
        let standing =
            store
                .standing(hash_str, now_ms)
                .map(|(record, live)| crate::tokens::TokenStanding {
                    token: crate::tokens::TokenSummary::from(record),
                    live,
                });
        match serde_json::to_string(&standing) {
            Ok(json) => TokensResultC::ok(json),
            Err(e) => TokensResultC::error(e.crosses("duckdb_tokens_standing")),
        }
    })
}

/// Every token as JSON, hashes stripped. Caller frees with
/// `duckdb_tokens_result_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_list(store: *const TokenStore) -> TokensResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_list", || {
        if store.is_null() {
            return TokensResultC::error("null token store pointer");
        }
        let store = unsafe { &*store };
        match serde_json::to_string(&store.summaries()) {
            Ok(json) => TokensResultC::ok(json),
            Err(e) => TokensResultC::error(e.crosses("duckdb_tokens_list")),
        }
    })
}

/// Revoke the token with this id. Unknown ids are an error rather than a
/// silent success — a revoke that matched nothing must not read as done.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_revoke(
    store: *mut TokenStore,
    id: *const c_char,
    now_ms: i64,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_revoke", || {
        token_amend(store, id, "revoke", |store, id| store.revoke(id, now_ms))
    })
}

/// Lift a revocation. Unknown ids are an error, same reasoning as revoke.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_enable(
    store: *mut TokenStore,
    id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_enable", || {
        token_amend(store, id, "enable", |store, id| store.enable(id))
    })
}

/// Replace what the token with this id may read and write (TOKATTEST).
///
/// Both lists arrive as one JSON object, because they are one answer. An
/// unknown id is an error, same reasoning as revoke: a scope that matched no
/// token must not read as set.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_set_scope(
    store: *mut TokenStore,
    id: *const c_char,
    scope_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_set_scope", || {
        let json_str = match unsafe { cstr_to_str(scope_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return StorageResultC::error("scope JSON exceeds maximum length");
        }

        #[derive(serde::Deserialize)]
        struct Scope {
            #[serde(default)]
            read: Vec<String>,
            #[serde(default)]
            write: Vec<String>,
        }

        let scope: Scope = match serde_json::from_str(json_str) {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_tokens_set_scope")),
        };

        token_amend(store, id, "set scope", |store, id| {
            store.set_scope(id, &scope.read, &scope.write)
        })
    })
}

/// Record that the token with this hash was used at `now_ms`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_touch(
    store: *mut TokenStore,
    hash: *const c_char,
    now_ms: i64,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_touch", || {
        token_amend(store, hash, "touch", |store, hash| {
            store.touch(hash, now_ms)
        })
    })
}

/// 「[Opus 5.5] Forget the token with this hash: its object is deleted. The open that」
/// 「[Opus 5.5] skipped it does not hold it, and it is deleted all the same.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_tokens_forget(
    store: *mut TokenStore,
    hash: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_tokens_forget", || {
        token_amend(store, hash, "forget", |store, hash| store.forget(hash))
    })
}

/// Shared body for the operations that name one token and change it.
fn token_amend(
    store: *mut TokenStore,
    key: *const c_char,
    operation: &str,
    change: impl FnOnce(&mut TokenStore, &str) -> crate::error::Result<bool>,
) -> StorageResultC {
    if store.is_null() {
        return StorageResultC::error("null token store pointer");
    }
    let key_str = match unsafe { cstr_to_str(key) } {
        Ok(s) => s,
        Err(e) => return StorageResultC::error(e),
    };
    if key_str.len() > MAX_ID_LENGTH {
        return StorageResultC::error("token identifier exceeds maximum length");
    }
    let store = unsafe { &mut *store };
    match change(store, key_str) {
        Ok(true) => StorageResultC::ok(),
        Ok(false) => StorageResultC::error(
            DuckdbError::NotFound {
                what: Object::Token,
                id: key_str.to_string(),
                operation: operation.to_string(),
            }
            .crosses("duckdb_tokens_touch"),
        ),
        Err(e) => StorageResultC::error(e.crosses("duckdb_tokens_touch")),
    }
}

// ============================================================================
// Memory management
// ============================================================================

// Watchers: two prefixes behind one handle.

use crate::watchers::{WatcherRecord, WatcherStore};

#[repr(C)]
pub struct WatchersResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub watchers_json: *mut c_char,
}

impl WatchersResultC {
    fn ok(json: String) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            watchers_json: cstring_new_or_empty(&json),
        }
    }
}

impl FfiResult for WatchersResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            watchers_json: ptr::null_mut(),
        }
    }
}

/// Open the watcher store at `location`. NULL on failure, reason in `error_out`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_new(
    location: *const c_char,
    namespace: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut WatcherStore {
    qntx_ffi_common::guarded(
        "duckdb_watchers_new",
        || {
            const CALL: &str = "duckdb_watchers_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let ns = match unsafe { argument(CALL, "namespace", namespace) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match WatcherStore::open(loc, ns) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(
                    error_out,
                    CALL,
                    open_failed(Object::Watchers, loc, Some(ns), e),
                ),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

/// Flushes before closing, so events the last tick buffered are not lost.
///
/// Returns null when they were written, and the reason when they were not —
/// which is fires that happened and are now gone. The store is freed either
/// way; the caller frees the message with `duckdb_string_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_free(store: *mut WatcherStore) -> *mut c_char {
    qntx_ffi_common::guarded(
        "duckdb_watchers_free",
        || {
            let mut said = ptr::null_mut();
            if !store.is_null() {
                if let Err(e) = unsafe { (*store).flush() } {
                    said = cstring_new_or_fallback(
                        &e.crosses("duckdb_watchers_free"),
                        "watcher fires were lost on close and the reason could not be encoded",
                    );
                }
            }
            unsafe { free_boxed(store) };
            said
        },
        |msg| {
            cstring_new_or_fallback(
                &msg,
                "panic reached the FFI boundary and the reason could not be encoded",
            )
        },
    )
}

/// Declare a watcher; returns when its object is durable.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_put(
    store: *mut WatcherStore,
    record_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_put", || {
        if store.is_null() {
            return StorageResultC::error("null watcher store pointer");
        }
        let json_str = match unsafe { cstr_to_str(record_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return StorageResultC::error("watcher JSON exceeds maximum length");
        }
        let record: WatcherRecord = match serde_json::from_str(json_str) {
            Ok(r) => r,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_watchers_put")),
        };
        let store = unsafe { &mut *store };
        match store.put(record) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_watchers_put")),
        }
    })
}

/// Every declaration as a JSON array; free with `duckdb_watchers_result_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_list(store: *const WatcherStore) -> WatchersResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_list", || {
        if store.is_null() {
            return WatchersResultC::error("null watcher store pointer");
        }
        let store = unsafe { &*store };
        match serde_json::to_string(&store.list()) {
            Ok(json) => WatchersResultC::ok(json),
            Err(e) => WatchersResultC::error(e.crosses("duckdb_watchers_list")),
        }
    })
}

/// The last `limit` fires of one watcher as JSON, newest first.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_recent_fires(
    store: *const WatcherStore,
    id: *const c_char,
    limit: i64,
) -> WatchersResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_recent_fires", || {
        if store.is_null() {
            return WatchersResultC::error("null watcher store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return WatchersResultC::error(e),
        };
        let store = unsafe { &*store };
        let found = match store.recent_fires(id_str, limit.max(0) as usize) {
            Ok(found) => found,
            Err(e) => return WatchersResultC::error(e.crosses("duckdb_watchers_recent_fires")),
        };
        match serde_json::to_string(&found) {
            Ok(json) => WatchersResultC::ok(json),
            Err(e) => WatchersResultC::error(e.crosses("duckdb_watchers_recent_fires")),
        }
    })
}

/// Withdraw a declaration. An id matching nothing is an error.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_delete(
    store: *mut WatcherStore,
    id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_delete", || {
        if store.is_null() {
            return StorageResultC::error("null watcher store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let store = unsafe { &mut *store };
        match store.delete(id_str) {
            Ok(true) => StorageResultC::ok(),
            Ok(false) => StorageResultC::error(
                DuckdbError::NotFound {
                    what: Object::Watcher,
                    id: id_str.to_string(),
                    operation: "delete".to_string(),
                }
                .crosses("duckdb_watchers_delete"),
            ),
            Err(e) => StorageResultC::error(e.crosses("duckdb_watchers_delete")),
        }
    })
}

/// Note a fire. Returns without reaching storage — that is the point.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_record_fire(
    store: *mut WatcherStore,
    id: *const c_char,
    at_ms: i64,
    attestation_id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_record_fire", || {
        if store.is_null() {
            return StorageResultC::error("null watcher store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        // A schedule run passes an empty string: it has no attestation behind it.
        let as_id = match unsafe { cstr_to_str(attestation_id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        unsafe { &mut *store }.record_fire(id_str, at_ms, as_id);
        StorageResultC::ok()
    })
}

/// Note an error against a watcher. Buffered like a fire.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_record_error(
    store: *mut WatcherStore,
    id: *const c_char,
    at_ms: i64,
    message: *const c_char,
    attestation_id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_record_error", || {
        if store.is_null() {
            return StorageResultC::error("null watcher store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let msg = match unsafe { cstr_to_str(message) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let as_id = match unsafe { cstr_to_str(attestation_id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        unsafe { &mut *store }.record_error(id_str, at_ms, msg, as_id);
        StorageResultC::ok()
    })
}

/// Write the buffered events as one file. Go decides how often.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_flush(store: *mut WatcherStore) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_flush", || {
        if store.is_null() {
            return StorageResultC::error("null watcher store pointer");
        }
        match unsafe { &mut *store }.flush() {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_watchers_flush")),
        }
    })
}

/// The counters for one watcher. Never having fired is a zero, not an error.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_watchers_tally(
    store: *const WatcherStore,
    id: *const c_char,
) -> WatchersResultC {
    qntx_ffi_common::guarded_result("duckdb_watchers_tally", || {
        if store.is_null() {
            return WatchersResultC::error("null watcher store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return WatchersResultC::error(e),
        };
        let store = unsafe { &*store };
        match serde_json::to_string(&store.tally(id_str)) {
            Ok(json) => WatchersResultC::ok(json),
            Err(e) => WatchersResultC::error(e.crosses("duckdb_watchers_tally")),
        }
    })
}

// Schedules: a cold declaration prefix and a hot tick prefix, one handle.

use crate::schedules::ScheduleStore;
use qntx_proto::ScheduleDeclaration;

#[repr(C)]
pub struct SchedulesResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub schedules_json: *mut c_char,
}

impl SchedulesResultC {
    fn ok(json: String) -> Self {
        Self {
            success: true,
            error_msg: ptr::null_mut(),
            schedules_json: cstring_new_or_empty(&json),
        }
    }
}

impl FfiResult for SchedulesResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            schedules_json: ptr::null_mut(),
        }
    }
}

/// Open the schedule store at `location`. NULL on failure, reason in `error_out`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_new(
    location: *const c_char,
    namespace: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut ScheduleStore {
    qntx_ffi_common::guarded(
        "duckdb_schedules_new",
        || {
            const CALL: &str = "duckdb_schedules_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let ns = match unsafe { argument(CALL, "namespace", namespace) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match ScheduleStore::open(loc, ns) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(
                    error_out,
                    CALL,
                    open_failed(Object::Schedules, loc, Some(ns), e),
                ),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

/// Flushes before closing, so ticks the last run buffered are not lost.
///
/// Returns null when they were written, and the reason when they were not —
/// ticks that happened and are now gone, which is a schedule that will run
/// again believing it never ran.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_free(store: *mut ScheduleStore) -> *mut c_char {
    qntx_ffi_common::guarded(
        "duckdb_schedules_free",
        || {
            let mut said = ptr::null_mut();
            if !store.is_null() {
                if let Err(e) = unsafe { (*store).flush() } {
                    said = cstring_new_or_fallback(
                        &e.crosses("duckdb_schedules_free"),
                        "schedule ticks were lost on close and the reason could not be encoded",
                    );
                }
            }
            unsafe { free_boxed(store) };
            said
        },
        |msg| {
            cstring_new_or_fallback(
                &msg,
                "panic reached the FFI boundary and the reason could not be encoded",
            )
        },
    )
}

/// Declare a schedule; returns when its object is durable.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_put(
    store: *mut ScheduleStore,
    declaration_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_put", || {
        if store.is_null() {
            return StorageResultC::error("null schedule store pointer");
        }
        let json_str = match unsafe { cstr_to_str(declaration_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return StorageResultC::error("schedule JSON exceeds maximum length");
        }
        let declaration: ScheduleDeclaration = match serde_json::from_str(json_str) {
            Ok(d) => d,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_schedules_put")),
        };
        match unsafe { &mut *store }.put(declaration) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_schedules_put")),
        }
    })
}

/// Every declaration as a JSON array; free with `duckdb_schedules_result_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_list(store: *const ScheduleStore) -> SchedulesResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_list", || {
        if store.is_null() {
            return SchedulesResultC::error("null schedule store pointer");
        }
        match serde_json::to_string(&unsafe { &*store }.list()) {
            Ok(json) => SchedulesResultC::ok(json),
            Err(e) => SchedulesResultC::error(e.crosses("duckdb_schedules_list")),
        }
    })
}

/// What is owed at `now_ms`, as a JSON array of declarations.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_due(
    store: *const ScheduleStore,
    now_ms: i64,
) -> SchedulesResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_due", || {
        if store.is_null() {
            return SchedulesResultC::error("null schedule store pointer");
        }
        match serde_json::to_string(&unsafe { &*store }.due(now_ms)) {
            Ok(json) => SchedulesResultC::ok(json),
            Err(e) => SchedulesResultC::error(e.crosses("duckdb_schedules_due")),
        }
    })
}

/// The soonest run owed, or an empty array when nothing is scheduled.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_next(store: *const ScheduleStore) -> SchedulesResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_next", || {
        if store.is_null() {
            return SchedulesResultC::error("null schedule store pointer");
        }
        let next: Vec<ScheduleDeclaration> =
            unsafe { &*store }.next_scheduled().into_iter().collect();
        match serde_json::to_string(&next) {
            Ok(json) => SchedulesResultC::ok(json),
            Err(e) => SchedulesResultC::error(e.crosses("duckdb_schedules_next")),
        }
    })
}

/// Withdraw a declaration. An id matching nothing is an error.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_delete(
    store: *mut ScheduleStore,
    id: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_delete", || {
        if store.is_null() {
            return StorageResultC::error("null schedule store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        match unsafe { &mut *store }.delete(id_str) {
            Ok(true) => StorageResultC::ok(),
            Ok(false) => StorageResultC::error(
                DuckdbError::NotFound {
                    what: Object::Schedule,
                    id: id_str.to_string(),
                    operation: "delete".to_string(),
                }
                .crosses("duckdb_schedules_delete"),
            ),
            Err(e) => StorageResultC::error(e.crosses("duckdb_schedules_delete")),
        }
    })
}

/// Note a run. Buffered until flush, like a watcher fire.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_record_run(
    store: *mut ScheduleStore,
    id: *const c_char,
    at_ms: i64,
    execution_id: *const c_char,
    next_run_at_ms: i64,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_record_run", || {
        if store.is_null() {
            return StorageResultC::error("null schedule store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        let exec_str = match unsafe { cstr_to_str(execution_id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        unsafe { &mut *store }.record_run(id_str, at_ms, exec_str, next_run_at_ms);
        StorageResultC::ok()
    })
}

/// Move the next run without a run having happened.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_reschedule(
    store: *mut ScheduleStore,
    id: *const c_char,
    at_ms: i64,
    next_run_at_ms: i64,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_reschedule", || {
        if store.is_null() {
            return StorageResultC::error("null schedule store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        unsafe { &mut *store }.reschedule(id_str, at_ms, next_run_at_ms);
        StorageResultC::ok()
    })
}

/// Write the buffered ticks.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_flush(store: *mut ScheduleStore) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_flush", || {
        if store.is_null() {
            return StorageResultC::error("null schedule store pointer");
        }
        match unsafe { &mut *store }.flush() {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_schedules_flush")),
        }
    })
}

/// What the ticks derive for one schedule. Never having run is a zero.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_schedules_progress(
    store: *const ScheduleStore,
    id: *const c_char,
) -> SchedulesResultC {
    qntx_ffi_common::guarded_result("duckdb_schedules_progress", || {
        if store.is_null() {
            return SchedulesResultC::error("null schedule store pointer");
        }
        let id_str = match unsafe { cstr_to_str(id) } {
            Ok(s) => s,
            Err(e) => return SchedulesResultC::error(e),
        };
        match serde_json::to_string(&unsafe { &*store }.progress(id_str)) {
            Ok(json) => SchedulesResultC::ok(json),
            Err(e) => SchedulesResultC::error(e.crosses("duckdb_schedules_progress")),
        }
    })
}

qntx_ffi_common::define_string_free!(duckdb_string_free);

#[no_mangle]
pub extern "C" fn duckdb_schedules_result_free(result: SchedulesResultC) {
    qntx_ffi_common::guarded(
        "duckdb_schedules_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.schedules_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_watchers_result_free(result: WatchersResultC) {
    qntx_ffi_common::guarded(
        "duckdb_watchers_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.watchers_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_tokens_result_free(result: TokensResultC) {
    qntx_ffi_common::guarded(
        "duckdb_tokens_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.tokens_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_users_result_free(result: UsersResultC) {
    qntx_ffi_common::guarded(
        "duckdb_users_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.users_json);
        },
        |_| (),
    )
}

#[repr(C)]
pub struct SchemaResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub tables_json: *mut c_char,
}

impl FfiResult for SchemaResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            tables_json: ptr::null_mut(),
        }
    }
}

/// The tables the migrations leave standing, as a JSON array of names. Caller
/// frees with `duckdb_schema_result_free`.
#[no_mangle]
pub extern "C" fn duckdb_schema_tables() -> SchemaResultC {
    qntx_ffi_common::guarded_result("duckdb_schema_tables", || {
        let tables = match crate::migrate::schema_tables() {
            Ok(tables) => tables,
            Err(e) => return SchemaResultC::error(e.crosses("duckdb_schema_tables")),
        };
        match serde_json::to_string(&tables) {
            Ok(json) => SchemaResultC {
                success: true,
                error_msg: ptr::null_mut(),
                tables_json: cstring_new_or_empty(&json),
            },
            Err(e) => SchemaResultC::error(e.crosses("duckdb_schema_tables")),
        }
    })
}

#[repr(C)]
pub struct MemoryResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub said_json: *mut c_char,
}

impl FfiResult for MemoryResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            said_json: ptr::null_mut(),
        }
    }
}

/// 「[Opus 5.5] Every DuckDB open in this process, each as it says its memory」
/// 「[Opus 5.5] (crate::memory), as a JSON array. Caller frees with `duckdb_memory_result_free`.」
#[no_mangle]
pub extern "C" fn duckdb_memory_said() -> MemoryResultC {
    qntx_ffi_common::guarded_result("duckdb_memory_said", || {
        let said = match crate::memory::said() {
            Ok(said) => said,
            Err(e) => return MemoryResultC::error(e.crosses("duckdb_memory_said")),
        };
        match serde_json::to_string(&said) {
            Ok(json) => MemoryResultC {
                success: true,
                error_msg: ptr::null_mut(),
                said_json: cstring_new_or_empty(&json),
            },
            Err(e) => MemoryResultC::error(e.crosses("duckdb_memory_said")),
        }
    })
}

#[no_mangle]
pub extern "C" fn duckdb_memory_result_free(result: MemoryResultC) {
    qntx_ffi_common::guarded(
        "duckdb_memory_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.said_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_schema_result_free(result: SchemaResultC) {
    qntx_ffi_common::guarded(
        "duckdb_schema_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.tables_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_namespaces_result_free(result: NamespacesResultC) {
    qntx_ffi_common::guarded(
        "duckdb_namespaces_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.namespaces_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_storage_result_free(result: StorageResultC) {
    qntx_ffi_common::guarded(
        "duckdb_storage_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_attestation_result_free(result: AttestationResultC) {
    qntx_ffi_common::guarded(
        "duckdb_attestation_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.attestation_json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_count_result_free(result: CountResultC) {
    qntx_ffi_common::guarded(
        "duckdb_count_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_merged_result_free(result: MergedResultC) {
    qntx_ffi_common::guarded(
        "duckdb_merged_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_files_result_free(result: FilesResultC) {
    qntx_ffi_common::guarded(
        "duckdb_files_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
            unsafe { free_cstring(result.files_json) };
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn duckdb_asked_result_free(result: AskedResultC) {
    qntx_ffi_common::guarded(
        "duckdb_asked_result_free",
        || {
            unsafe { free_cstring(result.error_msg) };
        },
        |_| (),
    )
}

// ============================================================================
// Utilities
// ============================================================================

qntx_ffi_common::define_version_fn!(duckdb_storage_version);

use crate::nodeidentity::{IdentityRecord, IdentityStore};

/// Open the system namespace's identity store. NULL on failure, details to stderr.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_identity_new(
    location: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut IdentityStore {
    qntx_ffi_common::guarded(
        "duckdb_identity_new",
        || {
            const CALL: &str = "duckdb_identity_new";
            let loc = match unsafe { argument(CALL, "location", location) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            match IdentityStore::open(loc) {
                Ok(store) => Box::into_raw(Box::new(store)),
                Err(e) => fail_with(
                    error_out,
                    CALL,
                    open_failed(Object::NodeIdentity, loc, None, e),
                ),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_identity_free(store: *mut IdentityStore) {
    qntx_ffi_common::guarded(
        "duckdb_identity_free",
        || {
            unsafe { free_boxed(store) };
        },
        |_| (),
    )
}

/// The requests the identity store has made of its location since it opened.
/// One record read once, so this is the smallest of the readers and is here so
/// that no store holding an `Objects` is missing from the picture.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_identity_requests(store: *const IdentityStore) -> AskedResultC {
    qntx_ffi_common::guarded_result("duckdb_identity_requests", || {
        if store.is_null() {
            return AskedResultC::error("null identity store pointer");
        }
        let store = unsafe { &*store };
        AskedResultC::ok(store.asked())
    })
}

/// The identity as JSON, empty when there is none — first boot, not an error.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_identity_load(store: *const IdentityStore) -> TokensResultC {
    qntx_ffi_common::guarded_result("duckdb_identity_load", || {
        if store.is_null() {
            return TokensResultC::error("null identity store pointer");
        }
        let store = unsafe { &*store };
        match store.current() {
            Some(record) => match serde_json::to_string(record) {
                Ok(json) => TokensResultC::ok(json),
                Err(e) => TokensResultC::error(e.crosses("duckdb_identity_load")),
            },
            None => TokensResultC::ok(String::new()),
        }
    })
}

/// Write the node's identity. `record_json` is an `IdentityRecord`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_identity_save(
    store: *mut IdentityStore,
    record_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("duckdb_identity_save", || {
        if store.is_null() {
            return StorageResultC::error("null identity store pointer");
        }
        let json_str = match unsafe { cstr_to_str(record_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e),
        };
        if json_str.len() > MAX_JSON_LENGTH {
            return StorageResultC::error("node identity JSON exceeds maximum length");
        }
        let record: IdentityRecord = match serde_json::from_str(json_str) {
            Ok(r) => r,
            Err(e) => return StorageResultC::error(e.crosses("duckdb_identity_save")),
        };
        let store = unsafe { &mut *store };
        match store.save(record) {
            Ok(()) => StorageResultC::ok(),
            Err(e) => StorageResultC::error(e.crosses("duckdb_identity_save")),
        }
    })
}

// ============================================================================
// A DuckDB a subsystem holds for itself (crate::held)
// ============================================================================

use crate::held::HeldDb;

/// The rows a held DuckDB answered: a JSON array of objects by column name.
#[repr(C)]
pub struct HeldResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub rows_json: *mut c_char,
}

impl FfiResult for HeldResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            rows_json: ptr::null_mut(),
        }
    }
}

/// One migration as Go hands it: its version and its SQL.
#[derive(serde::Deserialize)]
#[serde(deny_unknown_fields)]
struct HeldMigration {
    version: String,
    sql: String,
}

/// Open the DuckDB at `path` and apply `migrations_json`, a JSON array of
/// `{"version","sql"}`. NULL on failure, the reason in `error_out`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_held_new(
    path: *const c_char,
    migrations_json: *const c_char,
    error_out: *mut *mut c_char,
) -> *mut HeldDb {
    qntx_ffi_common::guarded(
        "duckdb_held_new",
        || {
            const CALL: &str = "duckdb_held_new";
            let path = match unsafe { argument(CALL, "path", path) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let migrations = match unsafe { argument(CALL, "migrations_json", migrations_json) } {
                Ok(s) => s,
                Err(e) => return fail_with(error_out, CALL, e),
            };
            let migrations: Vec<HeldMigration> = match serde_json::from_str(migrations) {
                Ok(m) => m,
                Err(e) => return fail_with(error_out, CALL, DuckdbError::Serde(e)),
            };
            let migrations: Vec<(String, String)> =
                migrations.into_iter().map(|m| (m.version, m.sql)).collect();
            match HeldDb::open(path, &migrations) {
                Ok(held) => Box::into_raw(Box::new(held)),
                Err(e) => fail_with(error_out, CALL, open_failed(Object::Held, path, None, e)),
            }
        },
        |_| std::ptr::null_mut(),
    )
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_held_free(held: *mut HeldDb) {
    qntx_ffi_common::guarded(
        "duckdb_held_free",
        || {
            unsafe { free_boxed(held) };
        },
        |_| (),
    )
}

/// The SQL and its parameters, read off the C strings.
unsafe fn held_statement(
    call: &'static str,
    sql: *const c_char,
    params_json: *const c_char,
) -> std::result::Result<(String, Vec<serde_json::Value>), String> {
    let sql = unsafe { argument(call, "sql", sql) }.map_err(|e| e.crosses(call))?;
    let params =
        unsafe { argument(call, "params_json", params_json) }.map_err(|e| e.crosses(call))?;
    let params: Vec<serde_json::Value> =
        serde_json::from_str(params).map_err(|e| e.crosses(call))?;
    Ok((sql.to_string(), params))
}

/// Run SQL that answers no rows. `params_json` is a JSON array bound in
/// order; with none, the SQL may hold several statements. The count is the
/// rows it changed.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_held_exec(
    held: *const HeldDb,
    sql: *const c_char,
    params_json: *const c_char,
) -> CountResultC {
    qntx_ffi_common::guarded_result("duckdb_held_exec", || {
        const CALL: &str = "duckdb_held_exec";
        if held.is_null() {
            return CountResultC::error("null held DuckDB pointer");
        }
        let (sql, params) = match unsafe { held_statement(CALL, sql, params_json) } {
            Ok(s) => s,
            Err(e) => return CountResultC::error(e),
        };
        match unsafe { &*held }.exec(&sql, &params) {
            Ok(n) => CountResultC::ok(n),
            Err(e) => CountResultC::error(e.crosses(CALL)),
        }
    })
}

/// The rows SQL answers, as a JSON array of objects in `rows_json`. Free with
/// `duckdb_held_result_free`.
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn duckdb_held_query(
    held: *const HeldDb,
    sql: *const c_char,
    params_json: *const c_char,
) -> HeldResultC {
    qntx_ffi_common::guarded_result("duckdb_held_query", || {
        const CALL: &str = "duckdb_held_query";
        if held.is_null() {
            return HeldResultC::error("null held DuckDB pointer");
        }
        let (sql, params) = match unsafe { held_statement(CALL, sql, params_json) } {
            Ok(s) => s,
            Err(e) => return HeldResultC::error(e),
        };
        let rows = match unsafe { &*held }.query(&sql, &params) {
            Ok(rows) => rows,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        match serde_json::to_string(&rows) {
            Ok(json) => HeldResultC {
                success: true,
                error_msg: ptr::null_mut(),
                rows_json: cstring_new_or_empty(&json),
            },
            Err(e) => HeldResultC::error(e.crosses(CALL)),
        }
    })
}

#[no_mangle]
pub extern "C" fn duckdb_held_result_free(result: HeldResultC) {
    qntx_ffi_common::guarded(
        "duckdb_held_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.rows_json);
        },
        |_| (),
    )
}
