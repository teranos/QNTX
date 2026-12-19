//! "make sure QNTX can boot under a minute"
//!
//! 「[Opus 5.5] A boot after an unclean exit reads the whole live WAL before its first」
//! 「[Opus 5.5] statement: on Q that was 2 min 36 s, over a WAL of 19 GB. A WAL starts over」
//! 「[Opus 5.5] only at a write no reader holds a snapshot in it for. It does not when」
//! 「[Opus 5.5] a write comes while a reader from before the checkpoint still reads, and on」
//! 「[Opus 5.5] Q one always does. PASSIVE copies every frame and the WAL still grows;」
//! 「[Opus 5.5] RESTART holds writes off while it waits that reader out.」

#![allow(clippy::unwrap_used, clippy::expect_used)]

use std::sync::atomic::{AtomicUsize, Ordering};
use std::thread;
use std::time::Duration;

use ats::{storage::AttestationStore, AttestationBuilder};
use ats_sqlite::SqliteStore;
use rusqlite::Connection;

static NEXT: AtomicUsize = AtomicUsize::new(0);

fn write(store: &mut SqliteStore, rows: usize) {
    for _ in 0..rows {
        let n = NEXT.fetch_add(1, Ordering::Relaxed);
        store
            .put(
                AttestationBuilder::new()
                    .id(format!("AS-wal-{n}"))
                    .subject("ALICE")
                    .predicate("knows")
                    .context("work")
                    .actor("human:bob")
                    .timestamp(1704067200000)
                    .source("test")
                    .build(),
            )
            .unwrap();
    }
}

/// 「[Opus 5.5] A reader that began before the checkpoint and is still inside its read」
/// 「[Opus 5.5] transaction: at Q's write rate the next write always comes while one is.」
fn reader_from_before(path: &str) -> Connection {
    let r = Connection::open(path).unwrap();
    r.execute_batch("BEGIN").unwrap();
    r.query_row("SELECT count(*) FROM attestations", [], |row| {
        row.get::<_, i64>(0)
    })
    .unwrap();
    r
}

fn wal_frames(path: &str) -> i32 {
    SqliteStore::wal_checkpoint_passive_at(path).unwrap().1
}

#[test]
fn after_passive_a_write_while_an_earlier_reader_reads_grows_the_wal() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("o.db").to_string_lossy().to_string();
    let mut w = SqliteStore::open(&path).unwrap();
    write(&mut w, 500);

    let r = reader_from_before(&path);
    let (_, frames, copied) = SqliteStore::wal_checkpoint_passive_at(&path).unwrap();
    assert_eq!(frames, copied, "PASSIVE did not copy every frame");
    write(&mut w, 10);
    let after = wal_frames(&path);
    r.execute_batch("COMMIT").unwrap();

    assert!(
        after > frames,
        "the WAL started over under a reader: {after} frames after {frames}"
    );
}

#[test]
fn restart_waits_out_the_earlier_reader_and_the_wal_starts_over() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("o.db").to_string_lossy().to_string();
    let mut w = SqliteStore::open(&path).unwrap();
    write(&mut w, 500);

    let r = reader_from_before(&path);
    let before = wal_frames(&path);
    let finishing = thread::spawn(move || {
        thread::sleep(Duration::from_millis(200));
        r.execute_batch("COMMIT").unwrap();
    });
    let (busy, _, _) = SqliteStore::wal_checkpoint_restart_at(&path, 2000).unwrap();
    finishing.join().unwrap();
    write(&mut w, 10);
    let after = wal_frames(&path);

    assert_eq!(busy, 0, "RESTART did not wait out the reader");
    assert!(
        after < before,
        "the WAL did not start over: {after} frames after {before}"
    );
}
