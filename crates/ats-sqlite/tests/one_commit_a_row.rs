#![allow(clippy::unwrap_used, clippy::expect_used)]
//! "Optimise efficiency, throughput, performance, stability, dependability."
//!
//! 「[Opus 5.6] A row and its junction rows are one commit, and what a savepoint keeps for its」
//! 「[Opus 5.6] rollback stays in memory.」

use ats::{storage::AttestationStore, AttestationBuilder};
use ats_sqlite::SqliteStore;

/// 「[Opus 5.6] The commits in a WAL: a frame whose header names the database's size ends one.」
fn commits(wal: &std::path::Path) -> usize {
    const HEADER: usize = 32;
    const FRAME: usize = 24 + 4096;
    let bytes = std::fs::read(wal).unwrap();
    let salt = bytes.get(16..24).unwrap();
    bytes
        .get(HEADER..)
        .unwrap()
        .chunks_exact(FRAME)
        .take_while(|frame| frame.get(8..16) == Some(salt))
        .filter(|frame| frame.get(4..8) != Some(&[0u8; 4][..]))
        .count()
}

fn row(id: &str) -> ats::Attestation {
    AttestationBuilder::new()
        .id(id)
        .subject("session:one")
        .predicate("placed")
        .context("project:one")
        .actor("provenance")
        .timestamp(1704067200000)
        .source("test")
        .build()
}

#[test]
fn a_row_and_its_junction_rows_are_one_commit() {
    let dir = tempfile::tempdir().unwrap();
    let mut store = SqliteStore::open(dir.path().join("ground.db")).unwrap();
    store.put(row("AS-first")).unwrap();
    store.wal_checkpoint_truncate().unwrap();

    store.put(row("AS-second")).unwrap();

    assert_eq!(commits(&dir.path().join("ground.db-wal")), 1);
}

#[test]
fn rows_put_in_a_transaction_their_caller_holds_are_its_one_commit() {
    let dir = tempfile::tempdir().unwrap();
    let mut store = SqliteStore::open(dir.path().join("ground.db")).unwrap();
    store.put(row("AS-first")).unwrap();
    store.wal_checkpoint_truncate().unwrap();

    store.connection().execute_batch("begin immediate").unwrap();
    store.put(row("AS-second")).unwrap();
    store.put(row("AS-third")).unwrap();
    store.connection().execute_batch("commit").unwrap();

    assert_eq!(commits(&dir.path().join("ground.db-wal")), 1);
}

#[test]
fn a_row_whose_junction_fails_is_not_there() {
    let dir = tempfile::tempdir().unwrap();
    let mut store = SqliteStore::open(dir.path().join("ground.db")).unwrap();
    store
        .connection()
        .execute_batch("DROP TABLE attestation_predicates")
        .unwrap();

    store.put(row("AS-half")).unwrap_err();

    let kept: i64 = store
        .connection()
        .query_row("SELECT count(*) FROM attestations", [], |r| r.get(0))
        .unwrap();
    assert_eq!(kept, 0, "half a row was kept");
}

#[test]
fn what_a_savepoint_keeps_stays_in_memory() {
    let dir = tempfile::tempdir().unwrap();
    let store = SqliteStore::open(dir.path().join("ground.db")).unwrap();
    let temp_store: i64 = store
        .connection()
        .query_row("PRAGMA temp_store", [], |r| r.get(0))
        .unwrap();
    assert_eq!(temp_store, 2, "temp_store is {temp_store}, want MEMORY (2)");
}
