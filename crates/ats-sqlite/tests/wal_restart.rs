//! "make sure QNTX can boot under a minute"
//!
//! A boot after an unclean exit reads the whole live WAL before its first
//! statement: on Q that was 2 min 36 s, over a WAL of 19 GB. A WAL starts over
//! only at a moment no reader holds a snapshot in it, and readers that always
//! overlap never give it one. These hold Q's pattern: PASSIVE copies every
//! frame and the WAL still grows; RESTART lets it start over.

#![allow(clippy::unwrap_used, clippy::expect_used)]

use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::Arc;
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

/// Two readers taking turns, one always inside a read transaction: the
/// overlap a node's read pool keeps up.
fn overlapping_readers(path: &str, stop: Arc<AtomicBool>) -> thread::JoinHandle<()> {
    let path = path.to_string();
    thread::spawn(move || {
        let a = Connection::open(&path).unwrap();
        let b = Connection::open(&path).unwrap();
        a.execute_batch("BEGIN").unwrap();
        a.query_row("SELECT count(*) FROM attestations", [], |r| r.get::<_, i64>(0)).unwrap();
        let (mut held, mut next) = (&a, &b);
        while !stop.load(Ordering::Relaxed) {
            next.execute_batch("BEGIN").unwrap();
            next.query_row("SELECT count(*) FROM attestations", [], |r| r.get::<_, i64>(0)).unwrap();
            held.execute_batch("COMMIT").unwrap();
            std::mem::swap(&mut held, &mut next);
            thread::sleep(Duration::from_millis(5));
        }
        held.execute_batch("COMMIT").unwrap();
    })
}

fn wal_frames(path: &str) -> i32 {
    SqliteStore::wal_checkpoint_passive_at(path).unwrap().1
}

#[test]
fn passive_alone_never_lets_overlapping_readers_start_the_wal_over() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("o.db").to_string_lossy().to_string();
    let mut w = SqliteStore::open(&path).unwrap();
    write(&mut w, 500);

    let stop = Arc::new(AtomicBool::new(false));
    let readers = overlapping_readers(&path, stop.clone());
    thread::sleep(Duration::from_millis(50));

    let (_, frames, copied) = SqliteStore::wal_checkpoint_passive_at(&path).unwrap();
    assert_eq!(frames, copied, "PASSIVE did not copy every frame");
    write(&mut w, 10);
    let after = wal_frames(&path);

    stop.store(true, Ordering::Relaxed);
    readers.join().unwrap();
    assert!(after > frames, "the WAL started over with a reader always inside it: {after} frames after {frames}");
}

#[test]
fn restart_lets_the_wal_start_over_while_readers_overlap() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("o.db").to_string_lossy().to_string();
    let mut w = SqliteStore::open(&path).unwrap();
    write(&mut w, 500);

    let stop = Arc::new(AtomicBool::new(false));
    let readers = overlapping_readers(&path, stop.clone());
    thread::sleep(Duration::from_millis(50));

    let before = wal_frames(&path);
    let (busy, _, _) = SqliteStore::wal_checkpoint_restart_at(&path, 2000).unwrap();
    write(&mut w, 10);
    let after = wal_frames(&path);

    stop.store(true, Ordering::Relaxed);
    readers.join().unwrap();
    assert_eq!(busy, 0, "RESTART did not get the readers it waited for");
    assert!(after < before, "the WAL did not start over: {after} frames after {before}");
}
