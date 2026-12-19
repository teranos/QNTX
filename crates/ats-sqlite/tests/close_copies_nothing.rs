// 「[Opus 5.5] A store that closes leaves its WAL standing, and the next open reads what it holds.」
#![allow(clippy::unwrap_used, clippy::expect_used)]

use ats::{storage::AttestationStore, AttestationBuilder};
use ats_sqlite::SqliteStore;

#[test]
fn a_close_copies_nothing_and_loses_nothing() {
    let dir = std::env::temp_dir().join(format!("close-copies-nothing-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let path = dir.join("landing.db");
    let mut store = SqliteStore::open(&path).unwrap();
    store
        .put(
            AttestationBuilder::new()
                .id("AS-close")
                .subject("k")
                .predicate("closes")
                .context("stop")
                .actor("test")
                .build(),
        )
        .unwrap();
    let before = std::fs::metadata(&path).unwrap().len();
    drop(store);
    let wal = dir.join("landing.db-wal");
    assert!(
        std::fs::metadata(&wal).map(|m| m.len()).unwrap_or(0) > 0,
        "the WAL was copied and removed at the close"
    );
    assert_eq!(std::fs::metadata(&path).unwrap().len(), before);
    let again = SqliteStore::open(&path).unwrap();
    assert!(again.exists("AS-close").unwrap());
    drop(again);
    std::fs::remove_dir_all(&dir).unwrap();
}
