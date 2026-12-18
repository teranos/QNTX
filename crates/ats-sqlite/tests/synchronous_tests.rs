#![allow(clippy::unwrap_used, clippy::expect_used)]
//! "sure"
//!
//! 「[Opus 5.5] The file-backed store's write connection syncs the WAL at the checkpoint, not at」
//! 「[Opus 5.5] every commit: synchronous is NORMAL (1), where unset it was FULL (2).」

use ats_sqlite::SqliteStore;

#[test]
fn a_file_store_writes_with_synchronous_normal() {
    let dir = tempfile::tempdir().unwrap();
    let store = SqliteStore::open(dir.path().join("operational.db")).unwrap();
    let synchronous: i64 = store
        .connection()
        .query_row("PRAGMA synchronous", [], |row| row.get(0))
        .unwrap();
    assert_eq!(
        synchronous, 1,
        "synchronous is {synchronous}, want NORMAL (1)"
    );
    let mode: String = store
        .connection()
        .query_row("PRAGMA journal_mode", [], |row| row.get(0))
        .unwrap();
    assert_eq!(mode, "wal");
}
