#![allow(clippy::unwrap_used, clippy::expect_used)]
//! Asked: should I write that catch-up migration for main, so K gets main's 103 and 104 when it
//! moves to main?
//! "yes"
//!
//! 「[Opus 5.5] K recorded 103 and 104 for dev-qpsk-stack's own migrations. Moved to main, its store」
//! 「[Opus 5.5] skips main's 103 and 104 by their numbers, and 108 and 109 give it what they make.」

use ats_sqlite::migrate::migrate;
use rusqlite::Connection;

fn has_column(conn: &Connection, table: &str, column: &str) -> bool {
    conn.prepare(&format!("SELECT {column} FROM {table} LIMIT 0"))
        .is_ok()
}

fn has_table(conn: &Connection, table: &str) -> bool {
    conn.query_row(
        "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?",
        [table],
        |_| Ok(()),
    )
    .is_ok()
}

#[test]
fn a_store_that_ran_other_migrations_as_103_and_104_gets_what_main_s_make() {
    let conn = Connection::open_in_memory().unwrap();
    migrate(&conn).unwrap();
    conn.execute_batch(
        "DROP TABLE errors_alerted;
         DROP TABLE sentry_day_raised;
         DROP INDEX idx_errors_to_sentry_source_day;
         ALTER TABLE errors_to_sentry DROP COLUMN source;
         DELETE FROM schema_migrations WHERE version IN ('108', '109');",
    )
    .unwrap();
    assert!(!has_column(&conn, "errors_to_sentry", "source"));

    migrate(&conn).unwrap();

    assert!(
        has_column(&conn, "errors_to_sentry", "source"),
        "104's column is missing"
    );
    assert!(has_table(&conn, "errors_alerted"), "103's table is missing");
    assert!(
        has_table(&conn, "sentry_day_raised"),
        "104's table is missing"
    );
    let index: i64 = conn
        .query_row(
            "SELECT count(*) FROM sqlite_master WHERE name = 'idx_errors_to_sentry_source_day'",
            [],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(index, 1, "104's index is missing");
}

#[test]
fn a_store_where_main_s_103_and_104_ran_migrates_as_before() {
    let conn = Connection::open_in_memory().unwrap();
    migrate(&conn).unwrap();
    migrate(&conn).unwrap();
    assert!(has_column(&conn, "errors_to_sentry", "source"));
    let recorded: i64 = conn
        .query_row(
            "SELECT count(*) FROM schema_migrations WHERE version = '109'",
            [],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(recorded, 1);
}
