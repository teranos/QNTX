//! 「[Opus 5.5] `ats-dev bench checkpoint N [--on writer|own] [--replace]`: what a PASSIVE」
//! 「[Opus 5.5] checkpoint costs the puts that arrive while it runs.」
//!
//! "yes"
//!
//! 「[Opus 5.5] On K a PASSIVE checkpoint of namespaces/ground.db ran 182,268 ms on」
//! 「[Opus 5.5] 2026-12-13, and a store write waited 182,187 ms. `--on writer` runs it」
//! 「[Opus 5.5] as the node does, on the write connection under the lock every put takes;」
//! 「[Opus 5.5] `--on own` on a connection of its own.」

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Instant;

use sacred_error::Error;

use crate::bench::{make, ms, put_in_txn, quantile, Rng, SEED};
use crate::{fail, open_sqlite, Opts};

#[derive(Clone, Copy, PartialEq)]
enum On {
    Writer,
    Own,
}

pub fn run(o: &Opts, rest: &[&&String]) -> Result<(), Box<Error>> {
    let total: u64 = rest
        .first()
        .ok_or_else(|| fail("bench checkpoint needs N", "none given"))?
        .parse()
        .map_err(|e| fail("N is not a number", e))?;
    let (mut on, mut replace) = (On::Writer, false);
    let mut flags = rest.iter().skip(1);
    while let Some(f) = flags.next() {
        match f.as_str() {
            "--on" => {
                on = match flags.next().map(|s| s.as_str()) {
                    Some("writer") => On::Writer,
                    Some("own") => On::Own,
                    other => return Err(fail("--on is writer or own", format!("{other:?}"))),
                }
            }
            "--replace" => replace = true,
            other => return Err(fail("unknown bench checkpoint flag", other)),
        }
    }
    for suffix in ["", "-wal", "-shm"] {
        let f = format!("{}{suffix}", o.db);
        if std::path::Path::new(&f).exists() {
            if !replace {
                return Err(fail(
                    "bench checkpoint replaces the database",
                    format!("{f} exists; --replace to delete it and the -wal/-shm beside it"),
                ));
            }
            std::fs::remove_file(&f)
                .map_err(|e| fail("could not remove the old database", format!("{f}: {e}")))?;
        }
    }

    let subjects = (total / 10).max(100);
    let mut s = open_sqlite(o)?;
    let mut rng = Rng(SEED);
    // 「[Opus 5.5] A transaction a put: the store's every-5000th checkpoint is refused inside」
    // 「[Opus 5.5] one, so the WAL grows and nothing folds it back.」
    let mut i = 0u64;
    while i < total {
        one_put(&mut s, i, &mut rng, subjects)?;
        i += 1;
    }
    let wal_before = std::fs::metadata(format!("{}-wal", o.db))
        .map(|m| m.len())
        .unwrap_or(0);

    let store = Arc::new(Mutex::new(s));
    let done = Arc::new(AtomicBool::new(false));
    // 「[Opus 5.5] Puts start once the checkpoint has: under `--on writer` it holds the lock」
    // 「[Opus 5.5] by then, as the node's holds muWrite from its first page to its last.」
    let started = Arc::new(AtomicBool::new(false));
    let db = o.db.clone();
    let checkpointer = {
        let store = Arc::clone(&store);
        let done = Arc::clone(&done);
        let started = Arc::clone(&started);
        std::thread::spawn(move || -> Result<(f64, i64, i64, i64), String> {
            let row = match on {
                On::Writer => {
                    let s = store.lock().map_err(|e| e.to_string())?;
                    started.store(true, Ordering::SeqCst);
                    passive(s.connection())
                }
                On::Own => {
                    let c = rusqlite::Connection::open(&db).map_err(|e| e.to_string())?;
                    c.pragma_update(None, "busy_timeout", "5000")
                        .map_err(|e| e.to_string())?;
                    started.store(true, Ordering::SeqCst);
                    passive(&c)
                }
            };
            done.store(true, Ordering::SeqCst);
            let (busy, log, moved) = row?;
            Ok((0.0, busy, log, moved))
        })
    };

    while !started.load(Ordering::SeqCst) {
        std::thread::yield_now();
    }
    let t0 = Instant::now();
    let mut lat = Vec::new();
    let mut slow = Vec::new();
    while !done.load(Ordering::SeqCst) {
        let at = ms(t0);
        let t = Instant::now();
        {
            let mut s = store
                .lock()
                .map_err(|e| fail("the store lock is poisoned", e))?;
            one_put(&mut s, i, &mut rng, subjects)?;
        }
        let took = ms(t);
        if took >= 1000.0 {
            slow.push((at, took));
        }
        lat.push(took);
        i += 1;
    }
    let during = t0.elapsed().as_secs_f64();
    let took = during * 1e3;
    let (_, busy, log, moved) = checkpointer
        .join()
        .map_err(|_| fail("the checkpoint thread panicked", "join"))?
        .map_err(|e| fail("the checkpoint failed", e))?;
    let max = lat.iter().copied().fold(0.0, f64::max);
    println!("on,n,wal_MB_before,checkpoint_ms,busy,wal_pages,checkpointed_pages,puts_during,puts_per_s_during,p50_ms,p99_ms,max_ms");
    println!(
        "{},{total},{:.1},{took:.0},{busy},{log},{moved},{},{:.0},{:.3},{:.3},{max:.1}",
        if on == On::Writer { "writer" } else { "own" },
        wal_before as f64 / 1e6,
        lat.len(),
        lat.len() as f64 / during,
        quantile(&mut lat, 0.5),
        quantile(&mut lat, 0.99),
    );
    for (at, took) in slow {
        println!("# a put of {took:.0} ms began {at:.0} ms after the checkpoint");
    }
    Ok(())
}

fn one_put(
    s: &mut ats_sqlite::SqliteStore,
    i: u64,
    rng: &mut Rng,
    subjects: u64,
) -> Result<(), Box<Error>> {
    s.connection()
        .execute_batch("BEGIN")
        .map_err(|e| fail("BEGIN failed", e))?;
    put_in_txn(s, make(i, rng, subjects))?;
    s.connection()
        .execute_batch("COMMIT")
        .map_err(|e| fail("COMMIT failed", e))
}

fn passive(c: &rusqlite::Connection) -> Result<(i64, i64, i64), String> {
    c.query_row("PRAGMA wal_checkpoint(PASSIVE)", [], |r| {
        Ok((r.get(0)?, r.get(1)?, r.get(2)?))
    })
    .map_err(|e| e.to_string())
}
