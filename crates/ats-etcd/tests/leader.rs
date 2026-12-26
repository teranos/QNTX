#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.6] The members of etcd lose their leader when work stands still on a machine, so a watch of」
//! 「[Opus 5.6] what the machine says ends in the minute it is to be heard. Two members here, and one of」
//! 「[Opus 5.6] them is stopped: the other has no leader until it is back.」

use std::collections::BTreeMap;
use std::net::TcpListener;
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use ats_etcd::{EtcdKeys, EtcdWatch};
use etcd_client::{Client, Permission, PermissionType};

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

/// 「[Opus 5.6] Two members, named for the test they are of, with `/leader/a` put in them.」
fn two_members(of: &str) -> [Member; 2] {
    let binary = std::env::var("QNTX_ETCD_BIN")
        .map(|bin| format!("{bin}/etcd"))
        .unwrap_or_else(|_| "etcd".into());
    let peers = [free_port(), free_port()].map(|port| format!("http://127.0.0.1:{port}"));
    let whole = format!("one={},two={}", peers[0], peers[1]);
    let members = [("one", &peers[0]), ("two", &peers[1])].map(|(name, peer)| {
        let at = format!("http://127.0.0.1:{}", free_port());
        let data =
            std::env::temp_dir().join(format!("ats-etcd-{of}-{name}-{}", std::process::id()));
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
    });
    let begun = Instant::now();
    let mut keys = loop {
        match EtcdKeys::open(&members[0].at, "/leader/") {
            Ok(keys) if keys.names().is_ok() => break keys,
            _ => assert!(
                begun.elapsed() < Duration::from_secs(30),
                "the two members never answered"
            ),
        }
        std::thread::sleep(Duration::from_millis(100));
    };
    let one: BTreeMap<String, Vec<u8>> = [("a".to_string(), b"overloaded".to_vec())].into();
    keys.set(&one, ats_etcd::Stays::UntilTakenOut).unwrap();
    members
}

/// 「[Opus 5.6] `stops` stands still, and the watch of the other says that there is no leader.」
fn loses_the_leader(watch: &EtcdWatch, stops: &Member) {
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
}

/// 「[Opus 5.6] The members choose a leader `seconds` into the look that is begun beside this.」
fn back_in(seconds: u64, stops: Member) -> std::thread::JoinHandle<Member> {
    std::thread::spawn(move || {
        std::thread::sleep(Duration::from_secs(seconds));
        stops.signalled("-CONT");
        stops
    })
}

#[test]
fn a_watch_that_lost_the_leader_is_begun_again_once_there_is_one() {
    let [stays, stops] = two_members("again");
    let mut watch = EtcdWatch::open_as(&stays.at, "/leader/a", None).unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"overloaded");
    loses_the_leader(&watch, &stops);

    let back = back_in(2, stops);
    let looked = Instant::now();
    let again = watch.again();
    println!("watched again after {:?}: {again:?}", looked.elapsed());
    let _stops = back.join().unwrap();
    again.unwrap();
    assert_eq!(watch.now().unwrap().unwrap().0, b"overloaded");
}

/// 「[Opus 5.6] The user a node asks as, who may read what machines say; and authentication on.」
const NODE: (&str, &str) = ("qntx", "qntx-word");

fn lets_in_its_users_alone(at: &str) {
    let runtime = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    runtime.block_on(async {
        let mut auth = Client::connect([at], None).await.unwrap().auth_client();
        auth.user_add("root", "root-word", None).await.unwrap();
        auth.user_grant_role("root", "root").await.unwrap();
        auth.user_add(NODE.0, NODE.1, None).await.unwrap();
        auth.role_add("reads").await.unwrap();
        let machines = Permission::new(PermissionType::Read, "/leader/").with_prefix();
        auth.role_grant_permission("reads", machines).await.unwrap();
        auth.user_grant_role(NODE.0, "reads").await.unwrap();
        auth.auth_enable().await.unwrap();
    });
}

/// 「[Opus 5.6] A look that finds no watch opens one: as a node starts, and after a look that gave up. With」
/// 「[Opus 5.6] no leader it waits for one as a reading does, and is not refused at once.」
fn opened_with_the_leader_back_in(seconds: u64, of: &str, user: Option<(&str, &str)>) {
    let [stays, stops] = two_members(of);
    if user.is_some() {
        lets_in_its_users_alone(&stays.at);
    }
    let first = EtcdWatch::open_as(&stays.at, "/leader/a", user).unwrap();
    loses_the_leader(&first, &stops);

    let back = back_in(seconds, stops);
    let looked = Instant::now();
    let opened = EtcdWatch::open_as(&stays.at, "/leader/a", user);
    println!(
        "{of}, a leader after {seconds} s: opened after {:?}: {:?}",
        looked.elapsed(),
        opened.as_ref().err()
    );
    let _stops = back.join().unwrap();
    assert_eq!(opened.unwrap().now().unwrap().unwrap().0, b"overloaded");
}

#[test]
fn a_watch_is_opened_as_nobody_once_there_is_a_leader() {
    opened_with_the_leader_back_in(2, "nobody", None);
}

/// 「[Opus 5.6] A user signs in before anything is read, and etcd reads to sign one in: it waits for a」
/// 「[Opus 5.6] leader too, and is refused as one is chosen (etcd, v3_server.go, Authenticate).」
#[test]
fn a_watch_is_opened_as_a_user_once_there_is_a_leader() {
    opened_with_the_leader_back_in(2, "user", Some(NODE));
}

#[test]
fn a_watch_is_opened_as_a_user_when_the_first_try_was_waited_out() {
    opened_with_the_leader_back_in(7, "user-late", Some(NODE));
}
