#![allow(clippy::unwrap_used, clippy::expect_used, clippy::indexing_slicing)]
//! 「[Opus 5.5] Its own test binary: the stream reads QNTX_SQL_STREAM once per」
//! 「[Opus 5.5] process, so it is set here before any store opens.」

use ats::{Attestation, AttestationStore};
use ats_sqlite::SqliteStore;

#[test]
fn the_stream_keeps_the_shape_the_values_and_its_own_size() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("s.jsonl");
    std::env::set_var("QNTX_SQL_STREAM", &path);
    std::env::set_var("QNTX_SQL_STREAM_MAX_BYTES", "4000");

    let db = dir.path().join("a.db");
    let mut s = SqliteStore::open(&db).unwrap();
    for i in 0..30 {
        s.put(Attestation {
            id: format!("AS-{i}"),
            subjects: vec![format!("S{i}")],
            predicates: vec!["p".into()],
            contexts: vec!["c".into()],
            actors: vec!["a".into()],
            timestamp: 1_700_000_000_000,
            created_at: 1_700_000_000_000,
            source: "t".into(),
            ..Attestation::default()
        })
        .unwrap();
    }
    // 「[Opus 5.5] Opening it sets its pragmas: statements of the read connection.」
    let _read = s.open_read_conn().unwrap();

    let now = std::fs::read_to_string(&path).unwrap();
    let mut old = path.clone().into_os_string();
    old.push(".1");
    let before = std::fs::read_to_string(&old).unwrap();
    assert!(!before.is_empty(), "it rotated");
    // 「[Opus 5.5] A file passes the limit by at most the line that crossed it.」
    let longest = now
        .lines()
        .chain(before.lines())
        .map(str::len)
        .max()
        .unwrap();
    assert!(now.len() <= 4000 + longest + 1, "{}", now.len());
    assert!(before.len() <= 4000 + longest + 1, "{}", before.len());

    let lines: Vec<serde_json::Value> = now
        .lines()
        .chain(before.lines())
        .map(|l| serde_json::from_str(l).unwrap())
        .collect();
    let insert = lines
        .iter()
        .find(|l| {
            l["sql"]
                .as_str()
                .unwrap()
                .starts_with("INSERT INTO attestation_subjects")
                && l["bound"].as_str().unwrap().contains("'S29'")
        })
        .expect("the last put's subject row");
    assert_eq!(
        insert["sql"],
        "INSERT INTO attestation_subjects (attestation_id, subject, created_at) VALUES (?, ?, ?)"
    );
    assert_eq!(insert["conn"], "write");
    assert!(insert["db"].as_str().unwrap().ends_with("a.db"));
    assert!(insert["ns"].as_u64().is_some());
    assert!(lines.iter().any(|l| l["conn"] == "read"));
}
