#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.6] The members of etcd lose their leader when work stands still on a machine, so a watch of」
//! 「[Opus 5.6] what the machine says ends in the minute it is to be heard. Two members here, and one of」
//! 「[Opus 5.6] them is stopped: the other has no leader until it is back.」

use std::collections::BTreeMap;
use std::net::TcpListener;
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use ats_etcd::{EtcdKeys, EtcdWatch};

fn free_port() -> u16 {
    TcpListener::bind("127.0.0.1:0")
        .unwrap()
        .local_addr()
        .unwrap()
        .port()
}

/// 「[Opus 5.6] A member of the two, which can be stopped where it stands and go on.」
struct Member {
    child: Child,
    data: std::path::PathBuf,
    at: String,
}

impl Member {
    fn signalled(&self, signal: &str) {
        let done = Command::new("kill")
            .arg(signal)
            .arg(self.child.id().to_string())
            .status()
            .unwrap();
        assert!(done.success(), "kill {signal} was not taken");
    }
}

impl Drop for Member {
    fn drop(&mut self) {
        if let Err(e) = self.child.kill() {
            eprintln!("the etcd of this test was not stopped: {e}");
        }
        if let Err(e) = self.child.wait() {
            eprintln!("the etcd of this test did not end: {e}");
        }
        if let Err(e) = std::fs::remove_dir_all(&self.data) {
            eprintln!("{} was not removed: {e}", self.data.display());
        }
    }
}

fn two_members() -> [Member; 2] {
    let binary = std::env::var("QNTX_ETCD_BIN")
        .map(|bin| format!("{bin}/etcd"))
        .unwrap_or_else(|_| "etcd".into());
    let peers = [free_port(), free_port()].map(|port| format!("http://127.0.0.1:{port}"));
    let whole = format!("one={},two={}", peers[0], peers[1]);
    [("one", &peers[0]), ("two", &peers[1])].map(|(name, peer)| {
        let at = format!("http://127.0.0.1:{}", free_port());
        let data =
            std::env::temp_dir().join(format!("ats-etcd-leader-{name}-{}", std::process::id()));
        let child = Command::new(&binary)
            .args(["--name", name, "--data-dir"])
            .arg(&data)
            .args(["--listen-client-urls", &at])
            .args(["--advertise-client-urls", &at])
            .args(["--listen-peer-urls", peer])
            .args(["--initial-advertise-peer-urls", peer])
            .args(["--initial-cluster", &whole])
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .unwrap_or_else(|e| panic!("{binary} did not start; this test runs a real etcd: {e}"));
        Member { child, data, at }
    })
}

#[test]
fn a_watch_that_lost_the_leader_is_begun_again_once_there_is_one() {
    let [stays, stops] = two_members();
    let begun = Instant::now();
    let mut keys = loop {
        match EtcdKeys::open(&stays.at, "/leader/") {
            Ok(keys) if keys.names().is_ok() => break keys,
            _ => assert!(
                begun.elapsed() < Duration::from_secs(30),
                "the two members never answered"
            ),
        }
        std::thread::sleep(Duration::from_millis(100));
    };
    let one: BTreeMap<String, Vec<u8>> = [("a".to_string(), b"overloaded".to_vec())].into();
    keys.set(&one).unwrap();
    let mut watch = EtcdWatch::open_as(&stays.at, "/leader/a", None).unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"overloaded");

    stops.signalled("-STOP");
    let lost = Instant::now();
    let why = loop {
        match watch.now() {
            Err(why) => break format!("{why:?}"),
            Ok(_) => assert!(
                lost.elapsed() < Duration::from_secs(20),
                "with no leader the watch goes on"
            ),
        }
        std::thread::sleep(Duration::from_millis(10));
    };
    println!("no leader: over after {:?}: {why}", lost.elapsed());

    // 「[Opus 5.6] The members choose a leader two seconds into the look that found the watch over.」
    let back = std::thread::spawn(move || {
        std::thread::sleep(Duration::from_secs(2));
        stops.signalled("-CONT");
        stops
    });
    let looked = Instant::now();
    let again = watch.again();
    println!("watched again after {:?}: {again:?}", looked.elapsed());
    let _stops = back.join().unwrap();
    again.unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"overloaded");
}
