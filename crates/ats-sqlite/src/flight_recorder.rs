//! Flight recorder for FFI boundary observability.
//!
//! Records the last FFI operation per thread to a file so it survives crashes.
//! Does NOT install signal handlers — Go's runtime handles signals
//! and produces the goroutine dump. We just ensure the context is
//! available in a file after the crash.
//!
//! Each thread gets its own file: `{db}.flight.{thread_id}`
//! so concurrent operations don't overwrite each other.
//!
//! "no, nothing matters in comparison to healhy k, to k up"
//!
//! 「[Opus 5.5] The files are in memory (/dev/shm), under the database's whole path, where the」
//! 「[Opus 5.5] machine has that: they outlive the process, which is all they are for. Beside the」
//! 「[Opus 5.5] database, a call into the store waited for the disk to take the record of the call」
//! 「[Opus 5.5] before it, holding its connection: 7.1 s in folio_wait_writeback under the open that」
//! 「[Opus 5.5] truncates, on k on 2026-12-19, and the node missed its health behind it.」
//!
//! Caller attribution: Go sets a thread-local caller tag via
//! `flight_recorder_set_caller` before issuing FFI calls. The tag
//! is included in every recorded entry so crashes can be traced
//! back to the originating component (watcher engine, plugin, Pulse, etc).

use std::cell::RefCell;
use std::fs::OpenOptions;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::OnceLock;
use std::time::Instant;

static RECORDER_DIR: OnceLock<String> = OnceLock::new();
static START_TIME: OnceLock<Instant> = OnceLock::new();

thread_local! {
    static THREAD_FILE: RefCell<Option<String>> = const { RefCell::new(None) };
    static CALLER: RefCell<[u8; 64]> = const { RefCell::new([0u8; 64]) };
    static CALLER_LEN: RefCell<usize> = const { RefCell::new(0) };
}

/// 「[Opus 5.5] Where a machine keeps files in memory.」
const IN_MEMORY: &str = "/dev/shm";

/// 「[Opus 5.5] The base path of the database's records: in memory where the machine has that,」
/// 「[Opus 5.5] else beside the database.」
pub fn base_path(database: &str, in_memory: &Path) -> String {
    let whole = whole_path(Path::new(database)).display().to_string();
    let name = format!("{}.flight", whole.trim_start_matches('/').replace('/', "_"));
    let probe = in_memory.join(format!("{name}.{}", std::process::id()));
    if std::fs::write(&probe, "").is_ok() && std::fs::remove_file(&probe).is_ok() {
        return in_memory.join(name).display().to_string();
    }
    format!("{database}.flight")
}

/// "no, nothing matters in comparison to healhy k, to k up"
///
/// 「[Opus 5.6] The database's whole path, also before the database is there: a node that starts from」
/// 「[Opus 5.6] an empty store is asked for it first. Under its name alone the nodes of a machine shared」
/// 「[Opus 5.6] one record, and where another user had written it, every call into the store said it」
/// 「[Opus 5.6] could not: 445235 lines in k's journal on 2026-12-24, which holds 500 MB.」
fn whole_path(database: &Path) -> PathBuf {
    if let Ok(whole) = std::fs::canonicalize(database) {
        return whole;
    }
    let absolute = std::path::absolute(database).unwrap_or_else(|_| database.to_path_buf());
    match (
        absolute.parent().map(std::fs::canonicalize),
        absolute.file_name(),
    ) {
        (Some(Ok(folder)), Some(name)) => folder.join(name),
        _ => absolute,
    }
}

/// Set the base path for flight recorder files.
/// Called once at store initialization.
pub fn init(database: &str) {
    let base_path = base_path(database, Path::new(IN_MEMORY));
    if RECORDER_DIR.set(base_path.clone()).is_err() {
        eprintln!(
            "ats-sqlite flight recorder: already recording to {:?}, ignoring {base_path}",
            RECORDER_DIR.get()
        );
    }
    if START_TIME.set(Instant::now()).is_err() {
        eprintln!(
            "ats-sqlite flight recorder: start time already set, uptimes stay relative to it"
        );
    }
}

/// Set the caller tag for the current thread.
/// Called from Go before issuing FFI calls.
pub fn set_caller(caller: &str) {
    CALLER.with(|c| {
        let mut buf = c.borrow_mut();
        let len = caller.len().min(64);
        for (slot, byte) in buf.iter_mut().zip(caller.bytes().take(len)) {
            *slot = byte;
        }
        CALLER_LEN.with(|cl| *cl.borrow_mut() = len);
    });
}

fn get_caller() -> Option<String> {
    CALLER_LEN.with(|cl| {
        let len = *cl.borrow();
        if len == 0 {
            return None;
        }
        CALLER.with(|c| {
            let buf = c.borrow();
            Some(String::from_utf8_lossy(buf.get(..len).unwrap_or(&buf[..])).into_owned())
        })
    })
}

fn get_thread_file() -> Option<String> {
    THREAD_FILE.with(|tf| {
        let mut tf = tf.borrow_mut();
        if tf.is_none() {
            if let Some(base) = RECORDER_DIR.get() {
                let tid = std::thread::current().id();
                let path = format!("{}.{:?}", base, tid);
                *tf = Some(path);
            }
        }
        tf.clone()
    })
}

fn uptime_secs() -> u64 {
    START_TIME.get().map_or(0, |t| t.elapsed().as_secs())
}

/// Record the current FFI operation.
pub fn record(op: &str) {
    if let Some(path) = get_thread_file() {
        let secs = uptime_secs();
        let entry = match get_caller() {
            Some(caller) => format!("t={}s caller={} {}", secs, caller, op),
            None => format!("t={}s {}", secs, op),
        };
        write_to_file(&path, &entry);
    }
}

/// Record with context detail.
pub fn record_fmt(op: &str, detail: &str) {
    if let Some(path) = get_thread_file() {
        let secs = uptime_secs();
        let entry = match get_caller() {
            Some(caller) => format!("t={}s caller={} {}: {}", secs, caller, op, detail),
            None => format!("t={}s {}: {}", secs, op, detail),
        };
        write_to_file(&path, &entry);
    }
}

fn write_to_file(path: &str, entry: &str) {
    if let Err(e) = try_write(path, entry) {
        eprintln!("ats-sqlite flight recorder: could not write {path}: {e}");
    }
}

fn try_write(path: &str, entry: &str) -> std::io::Result<()> {
    let mut f = OpenOptions::new()
        .create(true)
        .write(true)
        .truncate(true)
        .open(path)?;
    writeln!(f, "{entry}")?;
    f.flush()
}

/// Install crash handler — no-op. Kept for API compatibility.
/// Go's runtime handles SIGBUS/SIGSEGV and produces goroutine dumps.
pub fn install_crash_handler() {
    // Intentionally empty — we don't intercept signals.
}

#[cfg(test)]
#[allow(clippy::unwrap_used)]
mod tests {
    use super::*;

    #[test]
    fn a_record_is_in_memory_where_the_machine_has_that() {
        let dir = tempfile::tempdir().unwrap();
        let memory = dir.path().join("shm");
        std::fs::create_dir(&memory).unwrap();
        let database = dir.path().join("a").join("qntx.db");
        std::fs::create_dir(dir.path().join("a")).unwrap();
        std::fs::write(&database, "").unwrap();
        let database = database.display().to_string();

        let kept = base_path(&database, &memory);
        assert!(kept.starts_with(&memory.display().to_string()), "{kept}");
        assert!(kept.ends_with("_a_qntx.db.flight"), "{kept}");
        assert_eq!(std::fs::read_dir(&memory).unwrap().count(), 0);

        let beside = base_path(&database, &dir.path().join("none"));
        assert_eq!(beside, format!("{database}.flight"));
    }

    #[test]
    fn a_record_has_its_whole_path_before_the_database_is_there() {
        let dir = tempfile::tempdir().unwrap();
        let memory = dir.path().join("shm");
        std::fs::create_dir(&memory).unwrap();
        std::fs::create_dir(dir.path().join("a")).unwrap();
        let database = dir.path().join("a").join("..").join("a").join("qntx.db");
        let named = database.display().to_string();

        let before = base_path(&named, &memory);
        std::fs::write(&database, "").unwrap();
        assert_eq!(before, base_path(&named, &memory));
        assert!(before.ends_with("_a_qntx.db.flight"), "{before}");

        let alone = memory.join("not-there-yet.db.flight").display().to_string();
        assert_ne!(base_path("not-there-yet.db", &memory), alone);
    }
}
