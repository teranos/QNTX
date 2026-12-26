//! 「[Opus 5.5] C-compatible FFI for the etcd window: what the node needs to put
//! 「[Opus 5.5] each attestation it creates into it. Same result types and ownership rules」
//! 「[Opus 5.5] as ats-postgres's ffi.rs: the store is allocated on the Rust heap and freed」
//! 「[Opus 5.5] with `etcd_storage_free`; strings in result structs belong to the caller and」
//! 「[Opus 5.5] are freed with the matching `*_result_free`.」」

use std::collections::BTreeMap;
use std::os::raw::c_char;
use std::ptr;

use ats::storage::{AttestationStore, StoreError};
use qntx_ffi_common::{cstr_to_str, free_boxed, free_cstring, FfiResult};

use crate::error::EtcdError;
use crate::{EtcdKeys, EtcdStore, EtcdWatch, Stays};

const MAX_JSON_LENGTH: usize = 1_000_000;

#[repr(C)]
pub struct StorageResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
}

/// 「[Opus 5.5] An opened store, or why it did not open.」
#[repr(C)]
pub struct OpenResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub store: *mut EtcdStore,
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

impl FfiResult for OpenResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            store: ptr::null_mut(),
        }
    }
}

/// 「[Opus 5.5] What an error is when it leaves through the FFI: the sacred
/// 「[Opus 5.5] shape, as the bytes of its JSON, naming the call it left through.」」
trait Crosses {
    fn crosses(self, call: &str) -> String;
}

impl Crosses for EtcdError {
    fn crosses(self, call: &str) -> String {
        self.sacred_json(Some(call))
    }
}

impl Crosses for serde_json::Error {
    fn crosses(self, call: &str) -> String {
        EtcdError::Serde(self).sacred_json(Some(call))
    }
}

/// 「[Opus 5.5] A `Backend` already carries the sacred shape as its string; the
/// 「[Opus 5.5] trait's own variants are built into one.」」
impl Crosses for StoreError {
    fn crosses(self, call: &str) -> String {
        // 「[Opus 5.5] A Backend error was made inside the crate with no call; it names
        // the one it leaves through here (CodeRabbit on #1765).」
        if let StoreError::Backend(json) = &self {
            if let Ok(sacred) = serde_json::from_str::<sacred_error::Error>(json) {
                // 「[Opus 5.5] A hop adds its line and writes no field of the Error.」
                let sacred = sacred.pass(format!("left through {call}"));
                return serde_json::to_string(&sacred).unwrap_or_else(|_| json.clone());
            }
        }
        EtcdError::Store(self).sacred_json(Some(call))
    }
}

/// 「[Opus 5.5] A C string argument as a `&str`, or the typed refusal naming
/// 「[Opus 5.5] which argument of which call was not one.」」
unsafe fn argument<'a>(
    call: &'static str,
    name: &'static str,
    ptr: *const c_char,
) -> Result<&'a str, EtcdError> {
    unsafe { cstr_to_str(ptr) }.map_err(|source| EtcdError::BadArgument {
        call,
        argument: name,
        source,
    })
}

/// 「[Opus 5.5] Connect to the etcd at `endpoint`, for one namespace. The
/// 「[Opus 5.5] result is freed with `etcd_open_result_free`, which leaves the store.」」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_storage_new(
    endpoint: *const c_char,
    namespace: *const c_char,
) -> OpenResultC {
    qntx_ffi_common::guarded_result("etcd_storage_new", || {
        const CALL: &str = "etcd_storage_new";
        let args = || -> Result<(&str, &str), EtcdError> {
            Ok((unsafe { argument(CALL, "endpoint", endpoint) }?, unsafe {
                argument(CALL, "namespace", namespace)
            }?))
        };
        let (endpoint, ns) = match args() {
            Ok(a) => a,
            Err(e) => return OpenResultC::error(e.crosses(CALL)),
        };
        match EtcdStore::open(endpoint, ns) {
            Ok(store) => OpenResultC {
                success: true,
                error_msg: ptr::null_mut(),
                store: Box::into_raw(Box::new(store)),
            },
            Err(e) => OpenResultC::error(e.crosses(CALL)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_storage_free(store: *mut EtcdStore) {
    qntx_ffi_common::guarded("etcd_storage_free", || unsafe { free_boxed(store) }, |_| ())
}

/// 「[Opus 5.5] Put one attestation, as the node's JSON for the proto, into the
/// 「[Opus 5.5] window under a lease of SPAN.」」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_storage_put(
    store: *mut EtcdStore,
    attestation_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("etcd_storage_put", || {
        const CALL: &str = "etcd_storage_put";
        if store.is_null() {
            return StorageResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "store",
                }
                .crosses(CALL),
            );
        }
        let json = match unsafe { argument(CALL, "attestation_json", attestation_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        if json.len() > MAX_JSON_LENGTH {
            return StorageResultC::error(
                EtcdError::TooLong {
                    call: CALL,
                    argument: "attestation_json",
                    length: json.len(),
                    most: MAX_JSON_LENGTH,
                }
                .crosses(CALL),
            );
        }
        let attestation = match crate::attestation_of_node_json(json) {
            Ok(a) => a,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        let store = unsafe { &mut *store };
        match store.put(attestation) {
            Ok(()) => StorageResultC {
                success: true,
                error_msg: ptr::null_mut(),
            },
            Err(e) => StorageResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] Opened keys, or why they did not open.」
#[repr(C)]
pub struct KeysOpenResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub keys: *mut EtcdKeys,
}

impl FfiResult for KeysOpenResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            keys: ptr::null_mut(),
        }
    }
}

/// 「[Opus 5.5] What the prefix holds, as a JSON object of each name to its value.」
#[repr(C)]
pub struct HeldResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub json: *mut c_char,
}

impl FfiResult for HeldResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            json: ptr::null_mut(),
        }
    }
}

/// 「[Opus 5.5] Connect to the etcd at `endpoint`, for the keys under `prefix`. The
/// 「[Opus 5.5] result is freed with `etcd_keys_open_result_free`, which leaves the keys.」」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_new(endpoint: *const c_char, prefix: *const c_char) -> KeysOpenResultC {
    qntx_ffi_common::guarded_result("etcd_keys_new", || {
        const CALL: &str = "etcd_keys_new";
        let args = || -> Result<(&str, &str), EtcdError> {
            Ok((unsafe { argument(CALL, "endpoint", endpoint) }?, unsafe {
                argument(CALL, "prefix", prefix)
            }?))
        };
        let (endpoint, prefix) = match args() {
            Ok(a) => a,
            Err(e) => return KeysOpenResultC::error(e.crosses(CALL)),
        };
        match EtcdKeys::open(endpoint, prefix) {
            Ok(keys) => KeysOpenResultC {
                success: true,
                error_msg: ptr::null_mut(),
                keys: Box::into_raw(Box::new(keys)),
            },
            Err(e) => KeysOpenResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] As `etcd_keys_new`, asking as `user` with `password`; an empty `user`
/// 「[Opus 5.5] asks as nobody.」」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_new_as(
    endpoint: *const c_char,
    prefix: *const c_char,
    user: *const c_char,
    password: *const c_char,
) -> KeysOpenResultC {
    qntx_ffi_common::guarded_result("etcd_keys_new_as", || {
        const CALL: &str = "etcd_keys_new_as";
        let args = || -> Result<(&str, &str, &str, &str), EtcdError> {
            Ok((
                unsafe { argument(CALL, "endpoint", endpoint) }?,
                unsafe { argument(CALL, "prefix", prefix) }?,
                unsafe { argument(CALL, "user", user) }?,
                unsafe { argument(CALL, "password", password) }?,
            ))
        };
        let (endpoint, prefix, user, password) = match args() {
            Ok(a) => a,
            Err(e) => return KeysOpenResultC::error(e.crosses(CALL)),
        };
        let as_user = (!user.is_empty()).then_some((user, password));
        match EtcdKeys::open_as(endpoint, prefix, as_user) {
            Ok(keys) => KeysOpenResultC {
                success: true,
                error_msg: ptr::null_mut(),
                keys: Box::into_raw(Box::new(keys)),
            },
            Err(e) => KeysOpenResultC::error(e.crosses(CALL)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_free(keys: *mut EtcdKeys) {
    qntx_ffi_common::guarded("etcd_keys_free", || unsafe { free_boxed(keys) }, |_| ())
}

/// 「[Opus 5.5] The prefix holds `whole_json` from here on: a JSON object of each
/// 「[Opus 5.5] name to its value. No length is refused here: each value is put on its」
/// 「[Opus 5.5] own, and etcd says when one is more than it takes.」」
/// 「[Opus 5.6] `stays_json` is how long what is put stays (`stays_of`).」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_set(
    keys: *mut EtcdKeys,
    whole_json: *const c_char,
    stays_json: *const c_char,
) -> StorageResultC {
    qntx_ffi_common::guarded_result("etcd_keys_set", || {
        const CALL: &str = "etcd_keys_set";
        if keys.is_null() {
            return StorageResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "keys",
                }
                .crosses(CALL),
            );
        }
        let json = match unsafe { argument(CALL, "whole_json", whole_json) } {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        let whole: BTreeMap<String, String> = match serde_json::from_str(json) {
            Ok(w) => w,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        let stays = unsafe { argument(CALL, "stays_json", stays_json) }
            .and_then(|said| Ok(serde_json::from_str(said)?))
            .and_then(|said: serde_json::Value| stays_of(Some(&said)));
        let stays = match stays {
            Ok(s) => s,
            Err(e) => return StorageResultC::error(e.crosses(CALL)),
        };
        let whole = whole
            .into_iter()
            .map(|(name, value)| (name, value.into_bytes()))
            .collect();
        let keys = unsafe { &mut *keys };
        match keys.set(&whole, stays) {
            Ok(()) => StorageResultC {
                success: true,
                error_msg: ptr::null_mut(),
            },
            Err(e) => StorageResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] What the prefix holds. The result is freed with `etcd_held_result_free`.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_held(keys: *mut EtcdKeys) -> HeldResultC {
    qntx_ffi_common::guarded_result("etcd_keys_held", || {
        const CALL: &str = "etcd_keys_held";
        if keys.is_null() {
            return HeldResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "keys",
                }
                .crosses(CALL),
            );
        }
        let keys = unsafe { &*keys };
        let held = match keys.held() {
            Ok(h) => h,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let held: BTreeMap<String, String> = held
            .into_iter()
            .map(|(name, value)| (name, String::from_utf8_lossy(&value).into_owned()))
            .collect();
        match serde_json::to_string(&held) {
            Ok(json) => HeldResultC {
                success: true,
                error_msg: ptr::null_mut(),
                json: qntx_ffi_common::cstring_new_or_empty(&json),
            },
            Err(e) => HeldResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] The keys named (a JSON array of whole keys), each etcd holds as
/// 「[Opus 5.5] {"value", "revision"}. Freed with `etcd_held_result_free`.」」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_read(keys: *mut EtcdKeys, keys_json: *const c_char) -> HeldResultC {
    qntx_ffi_common::guarded_result("etcd_keys_read", || {
        const CALL: &str = "etcd_keys_read";
        if keys.is_null() {
            return HeldResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "keys",
                }
                .crosses(CALL),
            );
        }
        let json = match unsafe { argument(CALL, "keys_json", keys_json) } {
            Ok(s) => s,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let asked: Vec<String> = match serde_json::from_str(json) {
            Ok(a) => a,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let keys = unsafe { &*keys };
        let read = match keys.read(&asked) {
            Ok(r) => r,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let read: BTreeMap<String, serde_json::Value> = read
            .into_iter()
            .map(|(key, (value, revision))| {
                (
                    key,
                    serde_json::json!({
                        "value": String::from_utf8_lossy(&value),
                        "revision": revision,
                    }),
                )
            })
            .collect();
        match serde_json::to_string(&read) {
            Ok(json) => HeldResultC {
                success: true,
                error_msg: ptr::null_mut(),
                json: qntx_ffi_common::cstring_new_or_empty(&json),
            },
            Err(e) => HeldResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] What a swap is asked as: whole keys and the revisions they must still be
/// 「[Opus 5.5] at, and what is put and deleted when they are.」」
struct Swap {
    unchanged: BTreeMap<String, i64>,
    put: BTreeMap<String, String>,
    delete: Vec<String>,
    stays: Stays,
}

const UNTIL_TAKEN_OUT: &str = "until taken out";

// "if we want to keep things longer that is an intentional act, not something the system should decide to just linger on."
/// 「[Opus 5.6] How long what is put stays: a number of seconds, or "until taken out". Left out it is」
/// 「[Opus 5.6] refused, and so is a 0, which was for ever before.」
fn stays_of(said: Option<&serde_json::Value>) -> Result<Stays, EtcdError> {
    match said {
        Some(serde_json::Value::String(until)) if until == UNTIL_TAKEN_OUT => {
            Ok(Stays::UntilTakenOut)
        }
        Some(seconds) if seconds.as_i64().is_some_and(|s| s > 0) => {
            Ok(Stays::For(seconds.as_i64().unwrap_or_default()))
        }
        got => Err(EtcdError::NoStay {
            got: got.map_or_else(|| "nothing".to_string(), ToString::to_string),
        }),
    }
}

/// 「[Opus 5.5] {"unchanged": {key: revision}, "put": {key: value}, "delete": [key]}, each
/// 「[Opus 5.5] part left out when empty.」」
/// 「[Opus 5.6] "stays" is never left out (`stays_of`).」
fn swap_of(json: &str) -> Result<Swap, EtcdError> {
    let mut asked: BTreeMap<String, serde_json::Value> = serde_json::from_str(json)?;
    let mut swap = Swap {
        unchanged: BTreeMap::new(),
        put: BTreeMap::new(),
        delete: Vec::new(),
        stays: stays_of(asked.get("stays"))?,
    };
    if let Some(v) = asked.remove("unchanged").filter(|v| !v.is_null()) {
        swap.unchanged = serde_json::from_value(v)?;
    }
    if let Some(v) = asked.remove("put").filter(|v| !v.is_null()) {
        swap.put = serde_json::from_value(v)?;
    }
    if let Some(v) = asked.remove("delete").filter(|v| !v.is_null()) {
        swap.delete = serde_json::from_value(v)?;
    }
    Ok(swap)
}

/// 「[Opus 5.5] A swap (see `EtcdKeys::swap`), answered as {"swapped": bool}. Freed with
/// 「[Opus 5.5] `etcd_held_result_free`.」」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_swap(keys: *mut EtcdKeys, swap_json: *const c_char) -> HeldResultC {
    qntx_ffi_common::guarded_result("etcd_keys_swap", || {
        const CALL: &str = "etcd_keys_swap";
        if keys.is_null() {
            return HeldResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "keys",
                }
                .crosses(CALL),
            );
        }
        let json = match unsafe { argument(CALL, "swap_json", swap_json) } {
            Ok(s) => s,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let swap = match swap_of(json) {
            Ok(s) => s,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let put = swap
            .put
            .into_iter()
            .map(|(key, value)| (key, value.into_bytes()))
            .collect();
        let keys = unsafe { &*keys };
        match keys.swap(&swap.unchanged, &put, &swap.delete, swap.stays) {
            Ok(swapped) => HeldResultC {
                success: true,
                error_msg: ptr::null_mut(),
                json: qntx_ffi_common::cstring_new_or_empty(
                    &serde_json::json!({ "swapped": swapped }).to_string(),
                ),
            },
            Err(e) => HeldResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] The prefix holds `name` as `value` while `lease` is kept alive (see」
/// 「[Opus 5.5] `EtcdKeys::present`), answered as {"lease": id}. Freed with」
/// 「[Opus 5.5] `etcd_held_result_free`.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_present(
    keys: *mut EtcdKeys,
    name: *const c_char,
    value: *const c_char,
    ttl: i64,
    lease: i64,
) -> HeldResultC {
    qntx_ffi_common::guarded_result("etcd_keys_present", || {
        const CALL: &str = "etcd_keys_present";
        if keys.is_null() {
            return HeldResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "keys",
                }
                .crosses(CALL),
            );
        }
        let args = || -> Result<(&str, &str), EtcdError> {
            Ok((unsafe { argument(CALL, "name", name) }?, unsafe {
                argument(CALL, "value", value)
            }?))
        };
        let (name, value) = match args() {
            Ok(a) => a,
            Err(e) => return HeldResultC::error(e.crosses(CALL)),
        };
        let keys = unsafe { &*keys };
        match keys.present(name, value.as_bytes(), ttl, lease) {
            Ok(held) => HeldResultC {
                success: true,
                error_msg: ptr::null_mut(),
                json: qntx_ffi_common::cstring_new_or_empty(
                    &serde_json::json!({ "lease": held }).to_string(),
                ),
            },
            Err(e) => HeldResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.5] The key held under `lease` goes now: the lease is revoked.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_keys_absent(keys: *mut EtcdKeys, lease: i64) -> StorageResultC {
    qntx_ffi_common::guarded_result("etcd_keys_absent", || {
        const CALL: &str = "etcd_keys_absent";
        if keys.is_null() {
            return StorageResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "keys",
                }
                .crosses(CALL),
            );
        }
        let keys = unsafe { &*keys };
        match keys.absent(lease) {
            Ok(()) => StorageResultC {
                success: true,
                error_msg: ptr::null_mut(),
            },
            Err(e) => StorageResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.6] A key that is watched, or why it is not.」
#[repr(C)]
pub struct WatchOpenResultC {
    pub success: bool,
    pub error_msg: *mut c_char,
    pub watch: *mut EtcdWatch,
}

impl FfiResult for WatchOpenResultC {
    const ERROR_FALLBACK: &'static str = "error message contains null";
    fn error_fields(error_msg: *mut c_char) -> Self {
        Self {
            success: false,
            error_msg,
            watch: ptr::null_mut(),
        }
    }
}

/// 「[Opus 5.6] Watches one whole key in the etcd at `endpoint` as `user` with `password`; an empty」
/// 「[Opus 5.6] `user` asks as nobody. The result is freed with `etcd_watch_open_result_free`, which」
/// 「[Opus 5.6] leaves the watch.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_watch_new_as(
    endpoint: *const c_char,
    key: *const c_char,
    user: *const c_char,
    password: *const c_char,
) -> WatchOpenResultC {
    qntx_ffi_common::guarded_result("etcd_watch_new_as", || {
        const CALL: &str = "etcd_watch_new_as";
        let args = || -> Result<(&str, &str, &str, &str), EtcdError> {
            Ok((
                unsafe { argument(CALL, "endpoint", endpoint) }?,
                unsafe { argument(CALL, "key", key) }?,
                unsafe { argument(CALL, "user", user) }?,
                unsafe { argument(CALL, "password", password) }?,
            ))
        };
        let (endpoint, key, user, password) = match args() {
            Ok(a) => a,
            Err(e) => return WatchOpenResultC::error(e.crosses(CALL)),
        };
        let as_user = (!user.is_empty()).then_some((user, password));
        match EtcdWatch::open_as(endpoint, key, as_user) {
            Ok(watch) => WatchOpenResultC {
                success: true,
                error_msg: ptr::null_mut(),
                watch: Box::into_raw(Box::new(watch)),
            },
            Err(e) => WatchOpenResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.6] What the watched key holds now, as {"value", "revision"}, and null while etcd does not」
/// 「[Opus 5.6] hold it; etcd is not asked. Freed with `etcd_held_result_free`.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_watch_now(watch: *const EtcdWatch) -> HeldResultC {
    qntx_ffi_common::guarded_result("etcd_watch_now", || {
        const CALL: &str = "etcd_watch_now";
        if watch.is_null() {
            return HeldResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "watch",
                }
                .crosses(CALL),
            );
        }
        let watch = unsafe { &*watch };
        match watch.now() {
            Ok(held) => {
                let held = held.map(|(value, revision)| {
                    serde_json::json!({
                        "value": String::from_utf8_lossy(&value),
                        "revision": revision,
                    })
                });
                HeldResultC {
                    success: true,
                    error_msg: ptr::null_mut(),
                    json: qntx_ffi_common::cstring_new_or_empty(
                        &held.unwrap_or(serde_json::Value::Null).to_string(),
                    ),
                }
            }
            Err(e) => HeldResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.6] The key is read and watched once more, after its watch was over.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_watch_again(watch: *mut EtcdWatch) -> StorageResultC {
    qntx_ffi_common::guarded_result("etcd_watch_again", || {
        const CALL: &str = "etcd_watch_again";
        if watch.is_null() {
            return StorageResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "watch",
                }
                .crosses(CALL),
            );
        }
        let watch = unsafe { &mut *watch };
        match watch.again() {
            Ok(()) => StorageResultC {
                success: true,
                error_msg: ptr::null_mut(),
            },
            Err(e) => StorageResultC::error(e.crosses(CALL)),
        }
    })
}

/// 「[Opus 5.6] Why tries failed before the key was watched, as the error; success where none did, or」
/// 「[Opus 5.6] once it was handed over. Freed with `etcd_storage_result_free`.」
#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_watch_missed(watch: *mut EtcdWatch) -> StorageResultC {
    qntx_ffi_common::guarded_result("etcd_watch_missed", || {
        const CALL: &str = "etcd_watch_missed";
        if watch.is_null() {
            return StorageResultC::error(
                EtcdError::NullPointer {
                    call: CALL,
                    argument: "watch",
                }
                .crosses(CALL),
            );
        }
        let watch = unsafe { &mut *watch };
        match watch.missed() {
            None => StorageResultC {
                success: true,
                error_msg: ptr::null_mut(),
            },
            Some(e) => StorageResultC::error(e.crosses(CALL)),
        }
    })
}

#[no_mangle]
#[allow(clippy::not_unsafe_ptr_arg_deref)]
pub extern "C" fn etcd_watch_free(watch: *mut EtcdWatch) {
    qntx_ffi_common::guarded("etcd_watch_free", || unsafe { free_boxed(watch) }, |_| ())
}

#[no_mangle]
pub extern "C" fn etcd_watch_open_result_free(result: WatchOpenResultC) {
    qntx_ffi_common::guarded(
        "etcd_watch_open_result_free",
        || unsafe { free_cstring(result.error_msg) },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn etcd_keys_open_result_free(result: KeysOpenResultC) {
    qntx_ffi_common::guarded(
        "etcd_keys_open_result_free",
        || unsafe { free_cstring(result.error_msg) },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn etcd_held_result_free(result: HeldResultC) {
    qntx_ffi_common::guarded(
        "etcd_held_result_free",
        || unsafe {
            free_cstring(result.error_msg);
            free_cstring(result.json);
        },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn etcd_open_result_free(result: OpenResultC) {
    qntx_ffi_common::guarded(
        "etcd_open_result_free",
        || unsafe { free_cstring(result.error_msg) },
        |_| (),
    )
}

#[no_mangle]
pub extern "C" fn etcd_storage_result_free(result: StorageResultC) {
    qntx_ffi_common::guarded(
        "etcd_storage_result_free",
        || unsafe { free_cstring(result.error_msg) },
        |_| (),
    )
}

qntx_ffi_common::define_version_fn!(etcd_storage_version);

#[cfg(test)]
#[allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
mod tests {
    use super::*;
    use std::ffi::CStr;

    fn sacred_of(msg: *mut c_char) -> sacred_error::Error {
        let text = unsafe { CStr::from_ptr(msg) }.to_str().unwrap();
        serde_json::from_str(text).unwrap_or_else(|e| panic!("{text:?} is not a sacred error: {e}"))
    }

    /// 「[Opus 5.5] An error etcd gave names the call it left through: Backend carried it
    /// serialized with no call, and it crossed so (CodeRabbit on #1765).」
    #[test]
    fn a_backend_error_names_the_call_it_left_through() {
        let backend = StoreError::Backend(
            EtcdError::BadNamespace {
                value: "Clean".to_string(),
            }
            .sacred_json(None),
        );
        let crossed: sacred_error::Error =
            serde_json::from_str(&backend.crosses("etcd_storage_put")).unwrap();
        assert_eq!(
            crossed.trace().last().map(String::as_str),
            Some("left through etcd_storage_put")
        );
    }

    /// 「[Opus 5.5] A null store is a sacred error naming its call, not a sentence
    /// (CodeRabbit on #1765).」
    #[test]
    fn a_null_store_is_said_as_a_sacred_error() {
        let result = etcd_storage_put(ptr::null_mut(), c"{}".as_ptr());
        assert!(!result.success);
        let said = sacred_of(result.error_msg);
        assert_eq!(said.ffi_call(), Some("etcd_storage_put"));
        etcd_storage_result_free(result);
    }

    // "but since when do we think it's okay to just trust callers with this?"
    /// 「[Opus 5.6] A put that does not say how long it stays is refused, and so is one that says 0.」
    #[test]
    fn a_put_that_does_not_say_how_long_it_stays_is_refused() {
        for unsaid in [
            r#"{"put":{"/a/b":"c"}}"#,
            r#"{"put":{"/a/b":"c"},"stays":0}"#,
            r#"{"put":{"/a/b":"c"},"stays":null}"#,
            r#"{"put":{"/a/b":"c"},"stays":"for ever"}"#,
        ] {
            assert!(
                matches!(swap_of(unsaid), Err(EtcdError::NoStay { .. })),
                "{unsaid}"
            );
        }
        let said = |json: &str| swap_of(json).ok().map(|swap| swap.stays);
        assert_eq!(said(r#"{"stays":60}"#), Some(Stays::For(60)));
        assert_eq!(
            said(r#"{"stays":"until taken out"}"#),
            Some(Stays::UntilTakenOut)
        );
    }

    /// 「[Opus 5.5] Null keys are a sacred error naming their call, as a null store is.」
    #[test]
    fn null_keys_are_said_as_a_sacred_error() {
        let set = etcd_keys_set(ptr::null_mut(), c"{}".as_ptr(), c"60".as_ptr());
        assert!(!set.success);
        assert_eq!(sacred_of(set.error_msg).ffi_call(), Some("etcd_keys_set"));
        etcd_storage_result_free(set);
        let held = etcd_keys_held(ptr::null_mut());
        assert!(!held.success);
        assert_eq!(sacred_of(held.error_msg).ffi_call(), Some("etcd_keys_held"));
        etcd_held_result_free(held);
        let now = etcd_watch_now(ptr::null());
        assert!(!now.success);
        assert_eq!(sacred_of(now.error_msg).ffi_call(), Some("etcd_watch_now"));
        etcd_held_result_free(now);
        let again = etcd_watch_again(ptr::null_mut());
        assert!(!again.success);
        assert_eq!(
            sacred_of(again.error_msg).ffi_call(),
            Some("etcd_watch_again")
        );
        etcd_storage_result_free(again);
    }

    /// 「[Opus 5.5] JSON past its length is a sacred error naming its call, not a sentence
    /// (CodeRabbit on #1765). Run under scripts/with-etcd.sh: the store is a real one.」
    #[test]
    fn json_past_its_length_is_said_as_a_sacred_error() {
        let endpoint = std::env::var("QNTX_ETCD_ENDPOINT")
            .expect("QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh");
        let mut store = EtcdStore::open(&endpoint, "ffi_length").unwrap();
        let long = std::ffi::CString::new("x".repeat(MAX_JSON_LENGTH + 1)).unwrap();
        let result = etcd_storage_put(&mut store, long.as_ptr());
        assert!(!result.success);
        let said = sacred_of(result.error_msg);
        assert_eq!(said.ffi_call(), Some("etcd_storage_put"));
        etcd_storage_result_free(result);
    }
}
