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

/// 「[Opus 5.6] The Range and Txn requests etcd says it has begun.」
fn requests() -> u64 {
    let at = endpoint();
    let at = at.trim_start_matches("http://");
    let mut to = TcpStream::connect(at).unwrap();
    write!(
        to,
        "GET /metrics HTTP/1.1\r\nHost: {at}\r\nConnection: close\r\n\r\n"
    )
    .unwrap();
    let mut said = String::new();
    to.read_to_string(&mut said).unwrap();
    let counted: Vec<u64> = said
        .lines()
        .filter(|l| l.starts_with("grpc_server_started_total{"))
        .filter(|l| {
            l.contains("grpc_method=\"Range\",grpc_service=\"etcdserverpb.KV\"")
                || l.contains("grpc_method=\"Txn\",grpc_service=\"etcdserverpb.KV\"")
        })
        .map(|l| l.rsplit(' ').next().unwrap().parse().unwrap())
        .collect();
    assert_eq!(
        counted.len(),
        2,
        "etcd's metrics do not count both:\n{said}"
    );
    counted.iter().sum()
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
    keys.set(&whole).unwrap();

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

    let (none, asked) = costs(|| keys.read(&[]).unwrap());
    assert!(none.is_empty());
    assert_eq!(asked, 0, "no key");

    // 「[Opus 5.6] etcd takes 128 operations in one transaction (--max-txn-ops).」
    let many: BTreeMap<String, Vec<u8>> = (0..300)
        .map(|i| (format!("{i:03}"), b"{}".to_vec()))
        .collect();
    keys.set(&many).unwrap();
    let named: Vec<String> = many.keys().map(|name| format!("{at}{name}")).collect();
    let (read, asked) = costs(|| keys.read(&named).unwrap());
    assert_eq!(read.len(), 300);
    assert_eq!(asked, 3, "300 keys by name");
    assert_eq!(keys.held().unwrap(), many);

    // 「[Opus 5.6] Six values of 900 KB are past the 4 MiB one answer may carry.」
    let big: BTreeMap<String, Vec<u8>> = (0..6)
        .map(|i| (format!("{i:03}"), vec![b'x'; 900_000]))
        .collect();
    keys.set(&big).unwrap();
    assert_eq!(keys.held().unwrap(), big);
    let named: Vec<String> = big.keys().map(|name| format!("{at}{name}")).collect();
    let read = keys.read(&named).unwrap();
    assert_eq!(read.len(), 6);
    assert!(read.values().all(|(value, _)| value.len() == 900_000));

    keys.set(&BTreeMap::new()).unwrap();
    assert!(keys.held().unwrap().is_empty());
}
