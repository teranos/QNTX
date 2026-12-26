#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! "regardless of policy, we are being terribly inefficient"
//!
//! 「[Opus 5.6] How many requests a reading costs, by etcd's own count (/metrics). Each one has」
//! 「[Opus 5.6] etcd's leader ask every other member before it is answered. One test alone in this」
//! 「[Opus 5.6] file: nothing else asks this etcd while it counts.」

use std::collections::BTreeMap;
use std::io::{Read, Write};
use std::net::TcpStream;

use ats_etcd::EtcdKeys;

fn endpoint() -> String {
    std::env::var("QNTX_ETCD_ENDPOINT")
        .expect("QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh")
}

/// 「[Opus 5.6] What etcd counts of itself, as it says it now. Asked in HTTP/1.0: in 1.1 etcd sends it in」
/// 「[Opus 5.6] chunks, and the size of a chunk stands in the middle of a line it cut.」
fn metrics() -> String {
    let at = endpoint();
    let at = at.trim_start_matches("http://");
    let mut to = TcpStream::connect(at).unwrap();
    write!(to, "GET /metrics HTTP/1.0\r\nHost: {at}\r\n\r\n").unwrap();
    let mut said = String::new();
    to.read_to_string(&mut said).unwrap();
    let (head, counts) = said.split_once("\r\n\r\n").unwrap();
    assert!(
        head.contains(" 200 ") && !head.contains("chunked"),
        "{head}"
    );
    counts.to_string()
}

/// 「[Opus 5.6] The one number under `name` whose labels hold `of`; None where etcd has counted none yet.」
fn counted(said: &str, name: &str, of: &str) -> Option<u64> {
    said.lines()
        .filter(|line| line.split(['{', ' ']).next() == Some(name) && line.contains(of))
        .map(|line| line.rsplit(' ').next().unwrap().parse::<f64>().unwrap() as u64)
        .next()
}

/// 「[Opus 5.6] The Range and Txn requests etcd says it has begun.」
fn requests() -> u64 {
    let said = metrics();
    ["Range", "Txn"]
        .map(|method| {
            let of = format!("grpc_method=\"{method}\",grpc_service=\"etcdserverpb.KV\"");
            counted(&said, "grpc_server_started_total", &of).expect("etcd counts it from its start")
        })
        .iter()
        .sum()
}

/// 「[Opus 5.6] What was put through raft: written to every member's log.」
fn proposals() -> u64 {
    counted(&metrics(), "etcd_server_proposals_committed_total", "").unwrap()
}

/// 「[Opus 5.6] The transactions etcd answered as reads.」
fn read_only_transactions() -> u64 {
    let of = "success=\"true\",type=\"ReadonlyTxn\"";
    counted(&metrics(), "etcd_server_request_duration_seconds_count", of).unwrap_or(0)
}

fn costs<T>(what: impl FnOnce() -> T) -> (T, u64) {
    let before = requests();
    let answered = what();
    (answered, requests() - before)
}

#[test]
fn a_reading_is_one_request_however_many_keys_it_is_of() {
    let at = format!("/requests-test/{}/", std::process::id());
    let mut keys = EtcdKeys::open(&endpoint(), &at).unwrap();

    let whole: BTreeMap<String, Vec<u8>> = (0..22)
        .map(|i| (format!("{i:03}"), format!("value {i}").into_bytes()))
        .collect();
    keys.set(&whole, ats_etcd::Stays::UntilTakenOut).unwrap();

    let (held, asked) = costs(|| keys.held().unwrap());
    assert_eq!(held, whole);
    assert_eq!(asked, 1, "22 keys and their values");

    let named: Vec<String> = whole.keys().map(|name| format!("{at}{name}")).collect();
    let mut wanted = named.clone();
    wanted.push(format!("{at}none"));
    let (read, asked) = costs(|| keys.read(&wanted).unwrap());
    assert_eq!(read.keys().cloned().collect::<Vec<_>>(), named);
    for (name, value) in &whole {
        let (said, revision) = read.get(&format!("{at}{name}")).unwrap();
        assert_eq!(said, value);
        assert_eq!(Some(*revision), keys.revision_of(name).unwrap());
    }
    assert_eq!(asked, 1, "22 keys by name, and one etcd does not hold");

    nothing_read_is_written(&keys, &named);

    let (none, asked) = costs(|| keys.read(&[]).unwrap());
    assert!(none.is_empty());
    assert_eq!(asked, 0, "no key");

    // 「[Opus 5.6] etcd takes 128 operations in one transaction (--max-txn-ops).」
    let many: BTreeMap<String, Vec<u8>> = (0..300)
        .map(|i| (format!("{i:03}"), b"{}".to_vec()))
        .collect();
    keys.set(&many, ats_etcd::Stays::UntilTakenOut).unwrap();
    let named: Vec<String> = many.keys().map(|name| format!("{at}{name}")).collect();
    let (read, asked) = costs(|| keys.read(&named).unwrap());
    assert_eq!(read.len(), 300);
    assert_eq!(asked, 3, "300 keys by name");
    assert_eq!(keys.held().unwrap(), many);

    // 「[Opus 5.6] Six values of 900 KB are past the 4 MiB one answer may carry.」
    let big: BTreeMap<String, Vec<u8>> = (0..6)
        .map(|i| (format!("{i:03}"), vec![b'x'; 900_000]))
        .collect();
    keys.set(&big, ats_etcd::Stays::UntilTakenOut).unwrap();
    assert_eq!(keys.held().unwrap(), big);
    let named: Vec<String> = big.keys().map(|name| format!("{at}{name}")).collect();
    let read = keys.read(&named).unwrap();
    assert_eq!(read.len(), 6);
    assert!(read.values().all(|(value, _)| value.len() == 900_000));

    a_write_is_written(&mut keys);
    keys.set(&BTreeMap::new(), ats_etcd::Stays::UntilTakenOut)
        .unwrap();
    assert!(keys.held().unwrap().is_empty());
}

/// 「[Opus 5.6] A transaction etcd puts through raft is a write to every member's log, which costs more」
/// 「[Opus 5.6] than the reads it stands for. One of gets alone is not (etcd 3.7.3, v3_server.go, Txn).」
fn nothing_read_is_written(keys: &EtcdKeys, named: &[String]) {
    const TIMES: u64 = 10;
    let before = read_only_transactions();
    keys.read(named).unwrap();
    assert_eq!(
        read_only_transactions() - before,
        1,
        "etcd took it as a read"
    );

    // 「[Opus 5.6] A lease another test left can end meanwhile, and that is written; and etcd counts a」
    // 「[Opus 5.6] write a moment after it answered it. Neither is there each time, a read's own would be.」
    let mut moved = Vec::new();
    for _ in 0..5 {
        let before = proposals();
        for _ in 0..TIMES {
            keys.held().unwrap();
            keys.read(named).unwrap();
        }
        moved.push(proposals() - before);
        if moved.last() == Some(&0) {
            return;
        }
        std::thread::sleep(std::time::Duration::from_millis(500));
    }
    panic!("ten of held() and of read() were written to raft's log each time: {moved:?}");
}

/// 「[Opus 5.6] The same count does move for a write, so its standing still says something.」
fn a_write_is_written(keys: &mut EtcdKeys) {
    let before = proposals();
    for i in 0..10 {
        keys.set(
            &BTreeMap::from([("000".to_string(), vec![b'a' + i])]),
            ats_etcd::Stays::UntilTakenOut,
        )
        .unwrap();
    }
    let moved = proposals() - before;
    assert!(moved >= 9, "ten writes moved it by {moved}");
}
