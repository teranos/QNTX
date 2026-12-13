//! "record a node's real statement stream (the trace I added today, made
//! permanent and switched on by an environment variable) and replay it on T.
//! That replaces guessing at production query shapes, which is today's open
//! risk on #2042."
//!
//! 「[Opus 5.5] Every statement a store's connections finish, one JSON `Line`」
//! 「[Opus 5.5] each, when `QNTX_SQL_STREAM` names a file (see `stream`).」
//! 「[Opus 5.5] `ats-dev bench replay FILE` reads it.」

use std::cell::RefCell;
use std::collections::HashMap;
use std::ffi::{c_char, c_int, c_uint, c_void, CStr};
use std::fs::{File, OpenOptions};
use std::io::Write;
use std::path::PathBuf;
use std::sync::{Mutex, OnceLock};
use std::time::Instant;

use rusqlite::{ffi, Connection};
use serde::Serialize;

const DEFAULT_MAX_BYTES: u64 = 64 * 1024 * 1024;
const BOUND_MAX: usize = 16 * 1024;

/// 「[Opus 5.5] What one statement leaves in the stream.」
#[derive(Serialize)]
pub struct Line<'a> {
    /// 「[Opus 5.5] Unix milliseconds when the statement finished.」
    pub t: u64,
    /// 「[Opus 5.5] Wall-clock ns from the statement's first step to its end, as its caller」
    /// 「[Opus 5.5] read it. Measured here: SQLite's own profile time counts whole milliseconds.」
    pub ns: u64,
    /// 「[Opus 5.5] `write` (`SqliteStore::open`), `read` (`open_read_conn`) or `memory`」
    /// 「[Opus 5.5] (`SqliteStore::in_memory`).」
    pub conn: &'a str,
    /// 「[Opus 5.5] The main database's file; empty for an in-memory one.」
    pub db: String,
    /// 「[Opus 5.5] The thread's `flight_recorder::set_caller` tag: the Go component that asked.」
    #[serde(skip_serializing_if = "Option::is_none")]
    pub caller: Option<String>,
    /// 「[Opus 5.5] The statement as prepared, its `?` unfilled: the shape, one text for every call.」
    pub sql: String,
    /// 「[Opus 5.5] The statement with its values written in (`sqlite3_expanded_sql`), so a」
    /// 「[Opus 5.5] replay runs what ran. These are the rows the database holds: the stream」
    /// 「[Opus 5.5] is as private as the database. Absent over 16 KiB.」
    #[serde(skip_serializing_if = "Option::is_none")]
    pub bound: Option<String>,
}

struct Stream {
    path: PathBuf,
    max: u64,
    out: Mutex<Out>,
}

struct Out {
    file: File,
    written: u64,
    complained: bool,
}

static STREAM: OnceLock<Option<Stream>> = OnceLock::new();

thread_local! {
    /// 「[Opus 5.5] When each statement running on this thread took its first step.」
    static STARTED: RefCell<HashMap<usize, Instant>> = RefCell::new(HashMap::new());
}

/// 「[Opus 5.5] `QNTX_SQL_STREAM=FILE` switches it on; unset or empty, no connection gets a」
/// 「[Opus 5.5] callback and a statement costs what it did before. `FILE` is appended to.」
/// 「[Opus 5.5] Past `QNTX_SQL_STREAM_MAX_BYTES` (default 64 MiB) it is renamed `FILE.1`,」
/// 「[Opus 5.5] replacing the one before, and a new `FILE` begins: at most twice that on」
/// 「[Opus 5.5] disk. Both are read once per process, at the first connection a store opens.」
fn stream() -> Option<&'static Stream> {
    STREAM.get_or_init(start).as_ref()
}

fn start() -> Option<Stream> {
    let path = PathBuf::from(std::env::var_os("QNTX_SQL_STREAM").filter(|p| !p.is_empty())?);
    let max = match std::env::var("QNTX_SQL_STREAM_MAX_BYTES") {
        Err(_) => DEFAULT_MAX_BYTES,
        Ok(v) => match v.parse::<u64>() {
            Ok(n) if n > 0 => n,
            _ => {
                eprintln!("ats-sqlite sql stream: QNTX_SQL_STREAM_MAX_BYTES={v:?} is not a positive number, using {DEFAULT_MAX_BYTES}");
                DEFAULT_MAX_BYTES
            }
        },
    };
    match open(&path) {
        Ok((file, written)) => {
            eprintln!(
                "ats-sqlite sql stream: recording every statement to {} (rotates at {max} bytes)",
                path.display()
            );
            Some(Stream {
                path,
                max,
                out: Mutex::new(Out {
                    file,
                    written,
                    complained: false,
                }),
            })
        }
        Err(e) => {
            eprintln!(
                "ats-sqlite sql stream: could not open {}: {e}; not recording",
                path.display()
            );
            None
        }
    }
}

fn open(path: &PathBuf) -> std::io::Result<(File, u64)> {
    let file = OpenOptions::new().create(true).append(true).open(path)?;
    let written = file.metadata()?.len();
    Ok((file, written))
}

/// 「[Opus 5.5] Which connection a line came from.」
#[derive(Clone, Copy)]
pub enum Conn {
    Write,
    Read,
    Memory,
}

static WRITE: &str = "write";
static READ: &str = "read";
static MEMORY: &str = "memory";

/// 「[Opus 5.5] Give `conn` the callback, when the stream is switched on.」
pub fn install(conn: &Connection, which: Conn) {
    if stream().is_none() {
        return;
    }
    let label: &'static &'static str = match which {
        Conn::Write => &WRITE,
        Conn::Read => &READ,
        Conn::Memory => &MEMORY,
    };
    // 「[Opus 5.5] SAFETY: the handle is the open connection's own; the context pointer is」
    // 「[Opus 5.5] a 'static that `on_trace` only reads.」
    let rc = unsafe {
        ffi::sqlite3_trace_v2(
            conn.handle(),
            (ffi::SQLITE_TRACE_STMT | ffi::SQLITE_TRACE_PROFILE) as c_uint,
            Some(on_trace),
            std::ptr::from_ref(label).cast_mut().cast(),
        )
    };
    if rc != ffi::SQLITE_OK {
        eprintln!("ats-sqlite sql stream: sqlite3_trace_v2 returned {rc}; this connection is not recorded");
    }
}

/// 「[Opus 5.5] `SQLITE_TRACE_STMT` as a statement starts (`x` its text, `--` first for a」
/// 「[Opus 5.5] trigger's), `SQLITE_TRACE_PROFILE` as it ends; `p` is the statement.」
unsafe extern "C" fn on_trace(
    event: c_uint,
    ctx: *mut c_void,
    p: *mut c_void,
    x: *mut c_void,
) -> c_int {
    // 「[Opus 5.5] Nothing here may unwind into SQLite.」
    let caught = std::panic::catch_unwind(|| {
        if p.is_null() || x.is_null() || ctx.is_null() {
            return;
        }
        if event == ffi::SQLITE_TRACE_STMT as c_uint {
            // 「[Opus 5.5] SAFETY: for this event x is the statement's NUL-terminated text.」
            let trigger = unsafe { CStr::from_ptr(x.cast::<c_char>()) }
                .to_bytes()
                .starts_with(b"--");
            if !trigger {
                STARTED.with(|m| m.borrow_mut().insert(p as usize, Instant::now()));
            }
            return;
        }
        let Some(started) = STARTED.with(|m| m.borrow_mut().remove(&(p as usize))) else {
            return;
        };
        let ns = started.elapsed().as_nanos() as u64;
        let stmt = p.cast::<ffi::sqlite3_stmt>();
        // 「[Opus 5.5] SAFETY: ctx is `install`'s label.」
        let conn = unsafe { *(ctx.cast::<&'static str>()) };
        // 「[Opus 5.5] SAFETY: the statement is live for the duration of the callback.」
        let Some(sql) = (unsafe { text(ffi::sqlite3_sql(stmt)) }) else {
            return;
        };
        // 「[Opus 5.5] SAFETY: as above; the expanded text is ours to free.」
        let bound = unsafe {
            let z = ffi::sqlite3_expanded_sql(stmt);
            let s = text(z).filter(|s| s.len() <= BOUND_MAX);
            ffi::sqlite3_free(z.cast());
            s
        };
        // 「[Opus 5.5] SAFETY: the statement's own connection, and the name of its main database.」
        let db = unsafe {
            text(ffi::sqlite3_db_filename(
                ffi::sqlite3_db_handle(stmt),
                c"main".as_ptr(),
            ))
        }
        .unwrap_or_default();
        let t = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_millis() as u64)
            .unwrap_or(0);
        let line = Line {
            t,
            ns,
            conn,
            db,
            caller: crate::flight_recorder::caller(),
            sql,
            bound,
        };
        match serde_json::to_string(&line) {
            Ok(s) => write(s),
            Err(e) => eprintln!("ats-sqlite sql stream: could not encode a line: {e}"),
        }
    });
    if caught.is_err() {
        eprintln!("ats-sqlite sql stream: the callback panicked; this statement is not recorded");
    }
    0
}

/// 「[Opus 5.5] # Safety」
/// 「[Opus 5.5] `z` is null or a NUL-terminated string that outlives the call.」
unsafe fn text(z: *const c_char) -> Option<String> {
    if z.is_null() {
        return None;
    }
    // 「[Opus 5.5] SAFETY: the caller's contract.」
    Some(unsafe { CStr::from_ptr(z) }.to_string_lossy().into_owned())
}

/// 「[Opus 5.5] One `write` to a file opened `O_APPEND`, under a process-wide lock. A line」
/// 「[Opus 5.5] that is not written is said on stderr once, and not retried.」
fn write(mut line: String) {
    let Some(s) = stream() else { return };
    line.push('\n');
    let mut out = match s.out.lock() {
        Ok(o) => o,
        Err(poisoned) => poisoned.into_inner(),
    };
    if out.written >= s.max {
        if let Err(e) = rotate(s, &mut out) {
            let what = format!("could not rotate {}: {e}", s.path.display());
            complain(&mut out, &what);
        }
    }
    match out.file.write_all(line.as_bytes()) {
        Ok(()) => out.written += line.len() as u64,
        Err(e) => {
            let what = format!("could not write {}: {e}", s.path.display());
            complain(&mut out, &what);
        }
    }
}

fn rotate(s: &Stream, out: &mut Out) -> std::io::Result<()> {
    let mut old = s.path.clone().into_os_string();
    old.push(".1");
    std::fs::rename(&s.path, &old)?;
    let (file, written) = open(&s.path)?;
    out.file = file;
    out.written = written;
    Ok(())
}

fn complain(out: &mut Out, what: &str) {
    if !out.complained {
        out.complained = true;
        eprintln!("ats-sqlite sql stream: {what} (said once; later failures are not)");
    }
}
