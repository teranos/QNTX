#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.6] What the record asks of the store beyond the trait: pages, batches, and an」
//! 「[Opus 5.6] attestation larger than a document.」

mod opened;

use std::collections::HashMap;

use ats::attestation::Attestation;
use ats::storage::{AttestationStore, StoreError};
use ats_firestore::{FirestoreStore, QueryFilter};
use opened::{namespace, open};

fn attestation(id: &str, subject: &str, timestamp: i64) -> Attestation {
    Attestation {
        id: id.to_string(),
        subjects: vec![subject.to_string()],
        predicates: vec!["knows".to_string()],
        contexts: vec!["work".to_string()],
        actors: vec!["human:bob".to_string()],
        timestamp,
        source: "test".to_string(),
        attributes: HashMap::from([("k".to_string(), serde_json::json!({"n": 1.5}))]),
        created_at: timestamp,
        signature: Some(vec![1, 2, 3]),
        signer_did: Some("did:key:z".to_string()),
    }
}

/// 「[Opus 5.6] An attestation of `bytes` of attributes.」
fn large(id: &str, bytes: usize) -> Attestation {
    Attestation {
        attributes: HashMap::from([("k".to_string(), serde_json::json!("€".repeat(bytes / 3)))]),
        ..attestation(id, "ALICE", 1000)
    }
}

/// 「[Opus 5.6] A filter that constrains nothing, asking for every row.」
fn every_row() -> QueryFilter {
    QueryFilter {
        limit: usize::MAX,
        ..QueryFilter::default()
    }
}

/// 「[Opus 5.6] Every page of a filter, and how many there were.」
fn all(store: &FirestoreStore, mut filter: QueryFilter) -> (Vec<Attestation>, usize) {
    let (mut found, mut pages) = (Vec::new(), 0);
    loop {
        let page = store.page(&filter).unwrap();
        pages += 1;
        filter.limit -= page.attestations.len();
        found.extend(page.attestations);
        filter.after = page.next;
        if filter.after.is_none() {
            return (found, pages);
        }
    }
}

fn ids(store: &FirestoreStore, filter: QueryFilter) -> Vec<String> {
    all(store, filter).0.into_iter().map(|a| a.id).collect()
}

#[test]
fn a_query_filters_and_answers_newest_first() {
    let store = open(&namespace());
    let batch = [
        attestation("AS-1", "ALICE", 1000),
        attestation("AS-2", "BOB", 2000),
        attestation("AS-3", "ALICE", 3000),
    ];
    store.write_batch(&batch).unwrap();

    let alice = QueryFilter {
        subjects: Some(vec!["CAROL".to_string(), "ALICE".to_string()]),
        ..every_row()
    };
    assert_eq!(ids(&store, alice), ["AS-3", "AS-1"]);
    let since = QueryFilter {
        time_start: Some(2000),
        ..every_row()
    };
    assert_eq!(ids(&store, since), ["AS-3", "AS-2"]);
    let between = QueryFilter {
        time_start: Some(2000),
        time_end: Some(2000),
        source: Some("test".to_string()),
        ..every_row()
    };
    assert_eq!(ids(&store, between), ["AS-2"]);
    let newest = QueryFilter {
        limit: 1,
        ..QueryFilter::default()
    };
    assert_eq!(ids(&store, newest), ["AS-3"]);
    let newest_of_bob = QueryFilter {
        subjects: Some(vec!["BOB".to_string()]),
        limit: 1,
        ..QueryFilter::default()
    };
    assert_eq!(ids(&store, newest_of_bob), ["AS-2"]);
}

#[test]
fn zero_means_zero_and_none_means_none() {
    let mut store = open(&namespace());
    store.put(attestation("AS-1", "ALICE", 1000)).unwrap();
    assert!(ids(&store, QueryFilter::default()).is_empty());
    let nobody = QueryFilter {
        subjects: Some(Vec::new()),
        ..every_row()
    };
    assert!(ids(&store, nobody).is_empty());
}

/// 「[Opus 5.6] Many share an instant, and one page does not hold them: none is read twice」
/// 「[Opus 5.6] and none is passed over.」
#[test]
fn pages_meet_within_one_instant() {
    let store = open(&namespace());
    let batch: Vec<_> = (0..501)
        .map(|n| attestation(&format!("AS/{n:04}"), "ALICE", 1000))
        .collect();
    assert_eq!(store.write_batch(&batch).unwrap(), 501);
    let (found, pages) = all(&store, every_row());
    assert_eq!(pages, 2);
    let mut found: Vec<_> = found.into_iter().map(|a| a.id).collect();
    found.sort();
    let sent: Vec<_> = batch.into_iter().map(|a| a.id).collect();
    assert_eq!(found, sent);
}

#[test]
fn a_batch_sent_twice_is_held_once() {
    let store = open(&namespace());
    let batch = [
        attestation("AS-1", "ALICE", 1000),
        attestation("AS-2", "BOB", 2000),
    ];
    assert_eq!(store.write_batch(&batch).unwrap(), 2);
    let again = [attestation("AS-1", "ZED", 1000), batch[1].clone()];
    assert_eq!(store.write_batch(&again).unwrap(), 2);
    assert_eq!(store.count().unwrap(), 2);
    assert_eq!(store.get("AS-1").unwrap(), Some(batch[0].clone()));
}

/// 「[Opus 5.6] One attestation Firestore would not take whole held up every one landed」
/// 「[Opus 5.6] after it.」
#[test]
fn an_attestation_larger_than_a_document_is_held_as_it_was() {
    let mut store = open(&namespace());
    let a = large("AS-1", 2_100_000);
    let batch = [a.clone(), attestation("AS-2", "BOB", 2000)];
    for _ in 0..2 {
        assert_eq!(store.write_batch(&batch).unwrap(), 2);
        assert_eq!(store.get("AS-1").unwrap(), Some(a.clone()));
    }
    let (found, _) = all(&store, every_row());
    assert_eq!(found, [batch[1].clone(), a.clone()]);
    assert!(matches!(
        store.put(large("AS-1", 900_000)),
        Err(StoreError::AlreadyExists(_))
    ));
    assert_eq!(store.get("AS-1").unwrap(), Some(a));

    let less = large("AS-1", 900_000);
    store.update(less.clone()).unwrap();
    assert_eq!(store.get("AS-1").unwrap(), Some(less));
    assert!(store.delete("AS-1").unwrap());
    assert_eq!(store.get("AS-1").unwrap(), None);
}

#[test]
fn namespaces_do_not_see_each_other() {
    let mut a = open(&namespace());
    let b = open(&namespace());
    a.put(attestation("AS-1", "ALICE", 1000)).unwrap();
    assert_eq!(b.count().unwrap(), 0);
}

#[test]
fn what_is_no_project_and_what_is_no_namespace_are_refused() {
    let at = "http://127.0.0.1:1";
    assert!(FirestoreStore::open(at, "a/databases/b", "pond", "").is_err());
    assert!(FirestoreStore::open(at, "", "pond", "").is_err());
    assert!(FirestoreStore::open(at, "a-project", "", "").is_err());
}
