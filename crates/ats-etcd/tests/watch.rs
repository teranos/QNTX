#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.6] A watched key is known as etcd has it, and etcd is not asked for it.」

use std::collections::BTreeMap;
use std::time::{Duration, Instant};

use ats_etcd::{EtcdKeys, EtcdWatch};

fn endpoint() -> String {
    std::env::var("QNTX_ETCD_ENDPOINT")
        .expect("QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh")
}

/// 「[Opus 5.6] Waits until the watch says `value`, at the revision etcd has the key at.」
fn comes_to(watch: &EtcdWatch, keys: &EtcdKeys, value: Option<&[u8]>) {
    let begun = Instant::now();
    loop {
        let held = watch.now().unwrap();
        if held.as_ref().map(|(said, _)| said.as_slice()) == value {
            assert_eq!(
                held.map(|(_, revision)| revision),
                keys.revision_of("a").unwrap()
            );
            return;
        }
        assert!(
            begun.elapsed() < Duration::from_secs(5),
            "it says {held:?}, want {value:?}"
        );
        std::thread::sleep(Duration::from_millis(10));
    }
}

#[test]
fn a_watched_key_is_known_as_it_changes() {
    let at = format!("/watch-test/{}/", std::process::id());
    let mut keys = EtcdKeys::open(&endpoint(), &at).unwrap();
    let mut holds = |value: Option<&[u8]>| {
        // 「[Opus 5.6] A key beside it changes too, and is not the one watched.」
        let mut whole: BTreeMap<String, Vec<u8>> =
            BTreeMap::from([("a/1".to_string(), value.unwrap_or(b"none").to_vec())]);
        if let Some(value) = value {
            whole.insert("a".to_string(), value.to_vec());
        }
        keys.set(&whole, ats_etcd::Stays::UntilTakenOut).unwrap();
    };

    holds(None);
    let watch = EtcdWatch::open_as(&endpoint(), &format!("{at}a"), None).unwrap();
    assert_eq!(watch.now().unwrap(), None, "etcd does not hold it yet");

    let reading = EtcdKeys::open(&endpoint(), &at).unwrap();
    for value in [
        Some(b"1".as_slice()),
        Some(b"2".as_slice()),
        None,
        Some(b"3".as_slice()),
    ] {
        holds(value);
        comes_to(&watch, &reading, value);
    }

    // 「[Opus 5.6] What stands when the watch begins is known at once.」
    let begun = EtcdWatch::open_as(&endpoint(), &format!("{at}a"), None).unwrap();
    assert_eq!(begun.now().unwrap().unwrap().0, b"3");

    keys.set(&BTreeMap::new(), ats_etcd::Stays::UntilTakenOut)
        .unwrap();
}

#[test]
fn a_name_that_is_no_whole_key_is_not_watched() {
    assert!(EtcdWatch::open_as(&endpoint(), "a", None).is_err());
}
