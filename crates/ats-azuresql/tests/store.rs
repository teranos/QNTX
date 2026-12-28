#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.6] The store against the SQL Server QNTX_AZURESQL names, which」
//! 「[Opus 5.6] scripts/with-sqlserver.sh starts and names. Unset fails rather than skips: a」
//! 「[Opus 5.6] test that passes without a database says nothing.」

use std::collections::HashMap;
use std::net::{Shutdown, TcpListener, TcpStream};
use std::sync::atomic::{AtomicUsize, Ordering};

use ats::attestation::Attestation;
use ats::storage::{AttestationStore, StoreError};
use ats_azuresql::{AzureSqlStore, QueryFilter};

fn url() -> String {
    std::env::var("QNTX_AZURESQL")
        .expect("QNTX_AZURESQL names no SQL Server; run under scripts/with-sqlserver.sh")
}

/// 「[Opus 5.6] A namespace no other test touches.」
fn namespace() -> String {
    static N: AtomicUsize = AtomicUsize::new(0);
    format!(
        "t{}_{}",
        std::process::id(),
        N.fetch_add(1, Ordering::SeqCst)
    )
}

fn attestation(id: &str, subject: &str, timestamp: i64) -> Attestation {
    let mut attributes = HashMap::new();
    attributes.insert("k".to_string(), serde_json::json!({"n": 1.5}));
    Attestation {
        id: id.to_string(),
        subjects: vec![subject.to_string()],
        predicates: vec!["knows".to_string()],
        contexts: vec!["work".to_string()],
        actors: vec!["human:bob".to_string()],
        timestamp,
        source: "test".to_string(),
        attributes,
        created_at: timestamp,
        signature: Some(vec![1, 2, 3]),
        signer_did: Some("did:key:z".to_string()),
    }
}

#[test]
fn an_attestation_round_trips() {
    let mut store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    let a = attestation("AS-1", "ALICE", 1000);
    store.put(a.clone()).unwrap();
    assert_eq!(store.get("AS-1").unwrap(), Some(a.clone()));
    assert!(store.exists("AS-1").unwrap());
    assert_eq!(store.count().unwrap(), 1);
    assert!(matches!(store.put(a), Err(StoreError::AlreadyExists(_))));
    assert_eq!(store.get("AS-2").unwrap(), None);
}

/// 「[Opus 5.6] A filter that constrains nothing, asking for every row.」
fn every_row() -> QueryFilter {
    QueryFilter {
        subjects: None,
        predicates: None,
        contexts: None,
        actors: None,
        source: None,
        time_start: None,
        time_end: None,
        limit: i32::MAX as u32,
    }
}

#[test]
fn a_query_filters_and_answers_newest_first() {
    let mut store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    store.put(attestation("AS-1", "ALICE", 1000)).unwrap();
    store.put(attestation("AS-2", "BOB", 2000)).unwrap();
    store.put(attestation("AS-3", "ALICE", 3000)).unwrap();

    let alice = store
        .query(&QueryFilter {
            subjects: Some(vec!["ALICE".to_string()]),
            ..every_row()
        })
        .unwrap();
    let ids: Vec<_> = alice.iter().map(|a| a.id.as_str()).collect();
    assert_eq!(ids, ["AS-3", "AS-1"]);

    let since = store
        .query(&QueryFilter {
            time_start: Some(2000),
            ..every_row()
        })
        .unwrap();
    assert_eq!(since.len(), 2);
}

#[test]
fn zero_means_zero_and_none_means_none() {
    let mut store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    store.put(attestation("AS-1", "ALICE", 1000)).unwrap();

    let limited = store
        .query(&QueryFilter {
            limit: 0,
            ..every_row()
        })
        .unwrap();
    assert_eq!(limited.len(), 0);

    let nobody = store
        .query(&QueryFilter {
            subjects: Some(Vec::new()),
            ..every_row()
        })
        .unwrap();
    assert_eq!(nobody.len(), 0);
}

#[test]
fn a_batch_sent_twice_is_held_once() {
    let store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    let batch = vec![
        attestation("AS-1", "ALICE", 1000),
        attestation("AS-2", "BOB", 2000),
    ];
    assert_eq!(store.write_batch(&batch).unwrap(), 2);
    assert_eq!(store.write_batch(&batch).unwrap(), 2);
    assert_eq!(store.count().unwrap(), 2);
}

#[test]
fn namespaces_do_not_see_each_other() {
    let mut a = AzureSqlStore::open(&url(), &namespace()).unwrap();
    let b = AzureSqlStore::open(&url(), &namespace()).unwrap();
    a.put(attestation("AS-1", "ALICE", 1000)).unwrap();
    assert_eq!(b.count().unwrap(), 0);
}

#[test]
fn a_namespace_that_cannot_name_a_schema_is_refused() {
    assert!(AzureSqlStore::open(&url(), "x\"; DROP SCHEMA public; --").is_err());
}

#[test]
fn the_schema_is_what_the_migrations_leave() {
    let store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    assert_eq!(
        store.tables().unwrap(),
        ["attestations", "schema_migrations"]
    );
}

/// 「[Opus 5.6] The rows a send carries hold what `put` holds, quotes, other scripts and a」
/// 「[Opus 5.6] missing signature included.」
#[test]
fn a_batch_holds_what_was_sent() {
    let store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    let mut said = attestation("AS-1", "it's \"Ünï\" 中 🜁", 1000);
    said.attributes
        .insert("text".to_string(), serde_json::json!("a\n\\b 🜁"));
    let mut unsigned = attestation("AS-2", "BOB", 2000);
    unsigned.signature = None;
    unsigned.signer_did = None;
    store
        .write_batch(&[said.clone(), unsigned.clone()])
        .unwrap();
    assert_eq!(store.get("AS-1").unwrap(), Some(said));
    assert_eq!(store.get("AS-2").unwrap(), Some(unsigned));
}

#[test]
fn ids_that_differ_in_case_are_two() {
    let store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    let batch = [
        attestation("AS-a", "ALICE", 1000),
        attestation("AS-A", "ALICE", 1000),
    ];
    store.write_batch(&batch).unwrap();
    assert_eq!(store.count().unwrap(), 2);
}

/// 「[Opus 5.6] Opening reaches nothing, and after a call no session is left: an open one」
/// 「[Opus 5.6] keeps a free database awake and spends its month.」
#[test]
fn no_session_is_held_between_calls() {
    AzureSqlStore::open("Server=tcp:127.0.0.1,1;Database=none", "nowhere").unwrap();
    let store = AzureSqlStore::open(&url(), &namespace()).unwrap();
    store
        .write_batch(&[attestation("AS-1", "ALICE", 1000)])
        .unwrap();
    store.count().unwrap();
    // 「[Opus 5.6] The server ends a session a moment after its connection closed.」
    let mut held = store.other_sessions().unwrap();
    for _ in 0..20 {
        if held == 0 {
            break;
        }
        std::thread::sleep(std::time::Duration::from_millis(250));
        held = store.other_sessions().unwrap();
    }
    assert_eq!(held, 0);
}

/// 「[Opus 5.6] A door before the SQL Server that takes the first connection and answers it」
/// 「[Opus 5.6] nothing, as a database that is waking did, and lets the ones after through.」
fn silent_at_first() -> String {
    let (server, rest) = url()
        .split_once(';')
        .map(|(server, rest)| (server.to_string(), rest.to_string()))
        .unwrap();
    let there = server.split_once(':').unwrap().1.replace(',', ":");
    let door = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = door.local_addr().unwrap().port();
    std::thread::spawn(move || {
        let _unanswered = door.accept().unwrap();
        for came in door.incoming() {
            let (from, to) = (came.unwrap(), TcpStream::connect(&there).unwrap());
            for (mut a, mut b) in [
                (from.try_clone().unwrap(), to.try_clone().unwrap()),
                (to, from),
            ] {
                std::thread::spawn(move || {
                    let _ended = std::io::copy(&mut a, &mut b);
                    let _closed = b.shutdown(Shutdown::Write);
                });
            }
        }
    });
    format!("Server=tcp:127.0.0.1,{port};{rest}")
}

#[test]
fn a_database_that_is_silent_while_it_wakes_is_asked_again() {
    let mut store = AzureSqlStore::open(&silent_at_first(), &namespace()).unwrap();
    store.put(attestation("AS-1", "ALICE", 1000)).unwrap();
    assert_eq!(store.count().unwrap(), 1);
}
