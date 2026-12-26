#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.5] A connection cut under the client, as a laptop's sleep cuts one: the
//! first put after it broke its pipe and was lost to the window (l, 2026-11-19
//! 08:03:02, a BrokenPipe transport error). The client reaches etcd through a
//! proxy here that cuts every connection it carries on cue.」

use std::collections::HashMap;
use std::io::{Read, Write};
use std::net::{Shutdown, TcpListener, TcpStream};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

use ats::attestation::Attestation;
use ats::storage::AttestationStore;
use std::collections::BTreeMap;

use ats_etcd::{EtcdKeys, EtcdStore, EtcdWatch};

fn endpoint() -> String {
    std::env::var("QNTX_ETCD_ENDPOINT")
        .expect("QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh")
}

/// 「[Opus 5.6] What went over a way, both directions together: how many bytes, in how many pieces.」
#[derive(Default)]
struct Carried {
    bytes: AtomicU64,
    pieces: AtomicU64,
}

impl Carried {
    fn so_far(&self) -> (u64, u64) {
        (
            self.bytes.load(Ordering::SeqCst),
            self.pieces.load(Ordering::SeqCst),
        )
    }
}

/// 「[Opus 5.6] Carries what `from` says to `to`, and loses it once hushed.」
fn carry(mut from: TcpStream, mut to: TcpStream, hushed: &AtomicBool, carried: &Carried) {
    let mut said = [0; 16 * 1024];
    while let Ok(n) = from.read(&mut said) {
        if n == 0 {
            break;
        }
        carried.bytes.fetch_add(n as u64, Ordering::SeqCst);
        carried.pieces.fetch_add(1, Ordering::SeqCst);
        if !hushed.load(Ordering::SeqCst) && to.write_all(&said[..n]).is_err() {
            break;
        }
    }
}

/// 「[Opus 5.5] A proxy to etcd on a port of its own; cut shuts every connection it carries.」
/// 「[Opus 5.6] hush leaves them open and carries nothing more over them, as a way that broke and said」
/// 「[Opus 5.6] nothing; a connection made after it is carried.」
struct Proxy {
    port: u16,
    hushed: Arc<Mutex<Vec<Arc<AtomicBool>>>>,
    carried: Arc<Carried>,
    live: Arc<Mutex<Vec<TcpStream>>>,
}

impl Proxy {
    fn to(target: &str) -> Proxy {
        let target = target.trim_start_matches("http://").to_string();
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let port = listener.local_addr().unwrap().port();
        let live: Arc<Mutex<Vec<TcpStream>>> = Arc::default();
        let held = live.clone();
        let hushed: Arc<Mutex<Vec<Arc<AtomicBool>>>> = Arc::default();
        let each = hushed.clone();
        let carried: Arc<Carried> = Arc::default();
        let count = carried.clone();
        thread::spawn(move || {
            for client in listener.incoming() {
                let Ok(client) = client else { continue };
                let Ok(server) = TcpStream::connect(&target) else {
                    continue;
                };
                held.lock().unwrap().push(client.try_clone().unwrap());
                held.lock().unwrap().push(server.try_clone().unwrap());
                let (c1, s1) = (client.try_clone().unwrap(), server.try_clone().unwrap());
                let up: Arc<AtomicBool> = Arc::default();
                let down = up.clone();
                each.lock().unwrap().push(up.clone());
                let (upward, downward) = (count.clone(), count.clone());
                thread::spawn(move || carry(c1, s1, &up, &upward));
                thread::spawn(move || carry(server, client, &down, &downward));
            }
        });
        Proxy {
            port,
            hushed,
            carried,
            live,
        }
    }

    fn endpoint(&self) -> String {
        format!("http://127.0.0.1:{}", self.port)
    }

    fn hush(&self) {
        for one in self.hushed.lock().unwrap().iter() {
            one.store(true, Ordering::SeqCst);
        }
    }

    fn cut(&self) {
        for s in self.live.lock().unwrap().drain(..) {
            s.shutdown(Shutdown::Both).ok();
        }
    }
}

fn attestation(id: &str) -> Attestation {
    Attestation {
        id: id.to_string(),
        subjects: vec!["l".to_string()],
        predicates: vec!["slept".to_string()],
        contexts: vec!["etcd".to_string()],
        actors: vec!["human:bob".to_string()],
        timestamp: 1000,
        source: "test".to_string(),
        attributes: HashMap::new(),
        created_at: 1000,
        signature: None,
        signer_did: None,
    }
}

#[test]
fn a_put_after_the_connection_was_cut_lands() {
    let proxy = Proxy::to(&endpoint());
    let ns = format!("cut{}", std::process::id());
    let mut store = EtcdStore::open(&proxy.endpoint(), &ns).unwrap();
    store.put(attestation("AS-before")).unwrap();
    proxy.cut();
    store.put(attestation("AS-after")).unwrap();
    assert!(store.get("AS-after").unwrap().is_some());
}

/// 「[Opus 5.5] The keys what is collected is kept at are set, read and deleted after a
/// cut as before it: the keeper said a failure on the first pass after each sleep.」
#[test]
fn keys_are_set_after_the_connection_was_cut() {
    let proxy = Proxy::to(&endpoint());
    let at = format!("/cut-keys/{}/", std::process::id());
    let mut keys = EtcdKeys::open(&proxy.endpoint(), &at).unwrap();
    let one: BTreeMap<String, Vec<u8>> = [("a".to_string(), b"1".to_vec())].into();
    keys.set(&one, ats_etcd::Stays::UntilTakenOut).unwrap();
    proxy.cut();
    let two: BTreeMap<String, Vec<u8>> = [("b".to_string(), b"2".to_vec())].into();
    keys.set(&two, ats_etcd::Stays::UntilTakenOut).unwrap();
    proxy.cut();
    assert_eq!(keys.held().unwrap(), two);
}

/// 「[Opus 5.6] How long it took until the watch said it is over, and its words.」
fn over(watch: &EtcdWatch, within: Duration) -> (Duration, String) {
    let begun = Instant::now();
    loop {
        match watch.now() {
            Err(why) => return (begun.elapsed(), format!("{why:?}")),
            Ok(held) => assert!(
                begun.elapsed() < within,
                "after {within:?} it still says {held:?}"
            ),
        }
        thread::sleep(Duration::from_millis(20));
    }
}

/// 「[Opus 5.6] A watch whose way to etcd is gone does not go on saying what it heard last: cut, it is」
/// 「[Opus 5.6] over at once; and where nothing says it broke, once a try of it was not answered.」
#[test]
fn a_watch_is_over_when_its_way_to_etcd_is() {
    let at = format!("/cut-watch/{}/", std::process::id());
    let mut keys = EtcdKeys::open(&endpoint(), &at).unwrap();
    let one: BTreeMap<String, Vec<u8>> = [("a".to_string(), b"1".to_vec())].into();
    keys.set(&one, ats_etcd::Stays::UntilTakenOut).unwrap();
    let key = format!("{at}a");

    let proxy = Proxy::to(&endpoint());
    let mut watch = EtcdWatch::open_as(&proxy.endpoint(), &key, None).unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"1");
    proxy.cut();
    let (took, why) = over(&watch, Duration::from_secs(5));
    println!("cut: over after {took:?}: {why}");
    assert!(watch.now().is_err(), "over, it says something again");

    watch.again().unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"1");
    proxy.hush();
    let (took, why) = over(&watch, Duration::from_secs(20));
    println!("hushed: over after {took:?}: {why}");

    // 「[Opus 5.6] etcd is well and a new connection reaches it, while the old ones say nothing: the look」
    // 「[Opus 5.6] that found the watch over still has what the key holds.」
    let two: BTreeMap<String, Vec<u8>> = [("a".to_string(), b"2".to_vec())].into();
    keys.set(&two, ats_etcd::Stays::UntilTakenOut).unwrap();
    let looked = Instant::now();
    let again = watch.again();
    println!(
        "hushed: watched again after {:?}: {again:?}",
        looked.elapsed()
    );
    again.unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"2");
    keys.set(&BTreeMap::new(), ats_etcd::Stays::UntilTakenOut)
        .unwrap();
}

// "It's like our net in and out for QNTX is quite high, and i dont know what it's for when not a lot is being done."
//
/// 「[Opus 5.6] A node with no member of etcd beside it is told over the wire, and its way is tried over」
/// 「[Opus 5.6] it too. Over the same 40 s: a read each second on one way, the watch alone on another,」
/// 「[Opus 5.6] and mycelia putting what it may at most, once in 15 s (running.d, EVERY).」
#[test]
fn a_watch_carries_less_over_the_wire_than_the_reads_it_stands_for() {
    let at = format!("/wire/{}/", std::process::id());
    let mut keys = EtcdKeys::open(&endpoint(), &at).unwrap();
    let mut says = |n: u8| {
        let whole: BTreeMap<String, Vec<u8>> = [("a".to_string(), vec![b'0' + n; 600])].into();
        keys.set(&whole, ats_etcd::Stays::UntilTakenOut).unwrap();
    };
    says(0);
    let key = format!("{at}a");

    let (asked, told) = (Proxy::to(&endpoint()), Proxy::to(&endpoint()));
    let reading = EtcdKeys::open(&asked.endpoint(), &at).unwrap();
    let watch = EtcdWatch::open_as(&told.endpoint(), &key, None).unwrap();
    reading.read(std::slice::from_ref(&key)).unwrap();
    thread::sleep(Duration::from_secs(1));

    let (asked_before, told_before) = (asked.carried.so_far(), told.carried.so_far());
    let begun = Instant::now();
    for second in 0..40 {
        if second % 15 == 5 {
            says(1 + second / 15);
        }
        reading.read(std::slice::from_ref(&key)).unwrap();
        thread::sleep(Duration::from_secs(u64::from(second) + 1).saturating_sub(begun.elapsed()));
    }
    let less = |after: (u64, u64), before: (u64, u64)| (after.0 - before.0, after.1 - before.1);
    let asked = less(asked.carried.so_far(), asked_before);
    let told = less(told.carried.so_far(), told_before);
    println!(
        "40 reads of 600 bytes: {} bytes in {} pieces",
        asked.0, asked.1
    );
    println!(
        "the watch, told 3 times: {} bytes in {} pieces",
        told.0, told.1
    );
    assert_eq!(watch.now().unwrap().unwrap().0, vec![b'3'; 600]);
    assert!(told.0 * 5 < asked.0 && told.1 * 5 < asked.1);
}
