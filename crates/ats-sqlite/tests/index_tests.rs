#![allow(clippy::unwrap_used, clippy::expect_used)]
//! "so, what is the biggest PERF you see potentially?"
//!
//! 「[Opus 5.5] A put writes a page of every index on the attestation tables. What is」
//! 「[Opus 5.5] indexed is what a read takes, and a name's rows are still read newest first」
//! 「[Opus 5.5] and listed in order, from the (name, created_at) indexes.」

use ats_sqlite::SqliteStore;

fn indexes(store: &SqliteStore) -> Vec<String> {
    let conn = store.connection();
    let mut stmt = conn
        .prepare(
            "SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name LIKE 'attestation%' \
             AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name",
        )
        .unwrap();
    stmt.query_map([], |row| row.get(0))
        .unwrap()
        .map(|r| r.unwrap())
        .collect()
}

fn plan(store: &SqliteStore, sql: &str) -> String {
    let conn = store.connection();
    let mut stmt = conn.prepare(&format!("EXPLAIN QUERY PLAN {sql}")).unwrap();
    stmt.query_map([], |row| row.get::<_, String>(3))
        .unwrap()
        .map(|r| r.unwrap())
        .collect::<Vec<_>>()
        .join(" | ")
}

#[test]
fn the_attestation_tables_hold_only_the_indexes_a_read_takes() {
    let store = SqliteStore::in_memory().unwrap();
    assert_eq!(
        indexes(&store),
        [
            "idx_attestations_created",
            "idx_attestations_window",
            "idx_junc_actor_created",
            "idx_junc_actor_id",
            "idx_junc_context_created",
            "idx_junc_context_id",
            "idx_junc_predicate_created",
            "idx_junc_predicate_id",
            "idx_junc_subject_created",
            "idx_junc_subject_id",
        ]
    );
}

#[test]
fn a_name_is_still_read_newest_first_and_listed_in_order_from_an_index() {
    let store = SqliteStore::in_memory().unwrap();
    for (table, column) in [
        ("attestation_subjects", "subject"),
        ("attestation_predicates", "predicate"),
        ("attestation_contexts", "context"),
        ("attestation_actors", "actor"),
    ] {
        let newest = plan(
            &store,
            &format!(
                "SELECT attestation_id FROM {table} WHERE {column} = 'x' ORDER BY created_at DESC LIMIT 300"
            ),
        );
        assert!(
            newest.contains("USING INDEX idx_junc_") && !newest.contains("TEMP B-TREE"),
            "{table}: {newest}"
        );
        let listed = plan(
            &store,
            &format!("SELECT DISTINCT {column} FROM {table} ORDER BY {column}"),
        );
        assert!(
            listed.contains("COVERING INDEX idx_junc_") && !listed.contains("TEMP B-TREE"),
            "{table}: {listed}"
        );
    }
}
