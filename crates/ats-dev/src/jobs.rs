//! `ats-dev --db FILE [--sync full|normal] bench jobs [N] [--body BYTES] [--replace]`
//!
//! "Then ats-dev bench jobs replays Q's forward sweep."
//!
//! 「[Opus 5.5] N failed github.forward jobs (default 300), each holding a payload of about」
//! 「[Opus 5.5] BYTES (default 25000; q's hold 9.6–76 KB). Every one is queued again by the」
//! 「[Opus 5.5] sweep, taken by the worker and failed: three writes a job, each its own commit.」
//!
//! CSV: `shape,sync,n,body,took_s,updates_per_s,p50_ms,p99_ms,max_ms,wal_MB,written_MB`;
//! `written_MB` is `/proc/self/io` `write_bytes`, `-` without /proc.

use std::time::{Instant, SystemTime, UNIX_EPOCH};

use sacred_error::Error;

use crate::{fail, open_sqlite, Opts};

const FORWARD: &str = "github.forward";
/// server/github_forward.go forwardUnanswered.
const UNANSWERED: &str = "the far node did not answer";
const FAR: &str = "http://10.88.0.2:8770/github/webhook";

/// 「[Opus 5.5] UpdateJob's statement as it is on main: every column a caller can move,」
/// 「[Opus 5.5] the payload among them, on every write.」
const UPDATE_JOB: &str = "UPDATE async_ix_jobs
    SET handler_name = ?1, payload = ?2, status = ?3, progress_current = ?4, progress_total = ?5,
        pulse_state = ?6, error = ?7, error_details = ?8, retry_count = ?9, plugin_version = ?10,
        started_at = ?11, completed_at = ?12, updated_at = ?13
    WHERE id = ?14";

/// 「[Opus 5.5] RFC 3339 with nanoseconds, the shape the rustdriver writes a time.Time in.」
fn now() -> String {
    let d = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default();
    let s = d.as_secs() % 86_400;
    format!(
        "2026-12-13T{:02}:{:02}:{:02}.{:09}Z",
        s / 3600,
        s / 60 % 60,
        s % 60,
        d.subsec_nanos()
    )
}

/// A forwardPayload (server/github_forward.go) of about `bytes`: its body is
/// []byte, so it travels base64.
fn payload(i: u64, bytes: usize) -> String {
    let head = format!(
        r#"{{"url":"{FAR}","event":"push","delivery":"{i:08x}-0000-0000-0000-000000000000","signature":"sha256={}","body":""#,
        "0".repeat(64)
    );
    const B64: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut x = 0x9E37_79B9_7F4A_7C15u64 ^ i;
    let fill = bytes.saturating_sub(head.len() + 2);
    let mut body = String::with_capacity(fill);
    for _ in 0..fill {
        x ^= x << 13;
        x ^= x >> 7;
        x ^= x << 17;
        body.push(B64.get((x % 64) as usize).copied().unwrap_or(b'A') as char);
    }
    format!("{head}{body}\"}}")
}

fn write_bytes() -> Option<u64> {
    let text = std::fs::read_to_string("/proc/self/io").ok()?;
    text.lines()
        .find_map(|l| l.strip_prefix("write_bytes: "))?
        .trim()
        .parse()
        .ok()
}

fn number(flag: &str, v: Option<&String>) -> Result<u64, Box<Error>> {
    let v = v.ok_or_else(|| fail(&format!("{flag} needs a number"), "none given"))?;
    v.parse()
        .map_err(|e| fail(&format!("{flag} is not a number"), format!("{v}: {e}")))
}

pub fn run(o: &Opts, rest: &[&&String]) -> Result<(), Box<Error>> {
    let (mut n, mut body, mut replace) = (300u64, 25_000u64, false);
    let mut it = rest.iter().map(|s| **s).peekable();
    if it.peek().is_some_and(|f| !f.starts_with("--")) {
        n = number("N", it.next())?;
    }
    while let Some(f) = it.next() {
        match f.as_str() {
            "--body" => body = number("--body", it.next())?,
            "--replace" => replace = true,
            other => return Err(fail("unknown bench jobs flag", other)),
        }
    }
    if n == 0 {
        return Err(fail("N must be at least 1", "0 given"));
    }
    for suffix in ["", "-wal", "-shm"] {
        let f = format!("{}{suffix}", o.db);
        if std::path::Path::new(&f).exists() {
            if !replace {
                return Err(fail(
                    "bench jobs replaces the database",
                    format!("{f} exists; --replace to delete it and the -wal/-shm beside it"),
                ));
            }
            std::fs::remove_file(&f)
                .map_err(|e| fail("could not remove the old database", format!("{f}: {e}")))?;
        }
    }
    let s = open_sqlite(o)?;
    let c = s.connection();
    let sync: i64 = c
        .query_row("PRAGMA synchronous", [], |r| r.get(0))
        .map_err(|e| fail("could not read synchronous", e))?;
    let sync = ["OFF", "NORMAL", "FULL", "EXTRA"]
        .get(usize::try_from(sync).unwrap_or(9))
        .copied()
        .unwrap_or("?");

    let ids: Vec<String> = (0..n).map(|i| format!("JB-FORWARD-{i:08}")).collect();
    let bodies: Vec<String> = (0..n)
        .map(|i| payload(i, usize::try_from(body).unwrap_or(usize::MAX)))
        .collect();
    c.execute_batch("BEGIN")
        .map_err(|e| fail("BEGIN failed", e))?;
    for (id, p) in ids.iter().zip(&bodies) {
        let at = now();
        c.execute(
            "INSERT INTO async_ix_jobs (id, handler_name, source, status, payload, error,
                 made_by, created_at, updated_at, completed_at)
             VALUES (?1, ?2, 'webhook', 'failed', ?3, ?4, 'no caller', ?5, ?5, ?5)",
            (id, FORWARD, p, UNANSWERED, &at),
        )
        .map_err(|e| fail("the failed forwards were not made", e))?;
    }
    c.execute_batch("COMMIT")
        .map_err(|e| fail("COMMIT failed", e))?;
    s.wal_checkpoint_truncate()
        .map_err(|e| fail("checkpoint failed", e))?;

    let details = format!(r#"["Job error: {UNANSWERED}: {FAR}"]"#);
    let (w0, t0) = (write_bytes(), Instant::now());
    let mut lat = Vec::with_capacity(ids.len() * 3);
    for (id, p) in ids.iter().zip(&bodies) {
        let started = now();
        // 「[Opus 5.5] queued by the sweep, running by Dequeue, failed by FailJob.」
        for (status, error, details, started_at, completed) in [
            ("queued", "", None, None, false),
            ("running", "", None, Some(started.as_str()), false),
            (
                "failed",
                UNANSWERED,
                Some(details.as_str()),
                Some(started.as_str()),
                true,
            ),
        ] {
            let at = now();
            let t = Instant::now();
            c.execute(
                UPDATE_JOB,
                (
                    FORWARD,
                    p,
                    status,
                    0,
                    0,
                    None::<&str>,
                    error,
                    details,
                    0,
                    "",
                    started_at,
                    completed.then_some(at.as_str()),
                    &at,
                    id,
                ),
            )
            .map_err(|e| fail("a forward was not updated", e))?;
            lat.push(t.elapsed().as_secs_f64() * 1e3);
        }
    }
    let took = t0.elapsed().as_secs_f64();
    let written = w0.zip(write_bytes()).map(|(a, b)| b.saturating_sub(a));
    lat.sort_by(|a, b| a.partial_cmp(b).unwrap_or(std::cmp::Ordering::Equal));
    let at = |p: f64| {
        lat.get(((lat.len().saturating_sub(1)) as f64 * p) as usize)
            .copied()
            .unwrap_or(0.0)
    };
    let wal = std::fs::metadata(format!("{}-wal", o.db))
        .map(|m| m.len())
        .unwrap_or(0) as f64
        / 1e6;
    println!("shape,sync,n,body,took_s,updates_per_s,p50_ms,p99_ms,max_ms,wal_MB,written_MB");
    println!(
        "inrow,{sync},{n},{body},{took:.2},{:.1},{:.2},{:.2},{:.2},{wal:.1},{}",
        lat.len() as f64 / took,
        at(0.5),
        at(0.99),
        at(1.0),
        written.map_or_else(|| "-".into(), |w| format!("{:.1}", w as f64 / 1e6)),
    );
    Ok(())
}
