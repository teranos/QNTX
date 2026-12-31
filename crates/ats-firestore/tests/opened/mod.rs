//! 「[Opus 5.6] The Firestore a test runs against: the emulator scripts/with-firestore.sh」
//! 「[Opus 5.6] starts and names, or Google's own, when QNTX_FIRESTORE_PROJECT names a」
//! 「[Opus 5.6] project and QNTX_FIRESTORE_TOKEN lets in to it. Neither fails rather than」
//! 「[Opus 5.6] skips: a test that passes without a database says nothing.」

use std::sync::atomic::{AtomicUsize, Ordering};

use ats_firestore::{FirestoreStore, GOOGLE};

pub fn open(namespace: &str) -> FirestoreStore {
    if let Ok(host) = std::env::var("FIRESTORE_EMULATOR_HOST") {
        // "owner" is whom the emulator lets do everything.
        return FirestoreStore::open(&format!("http://{host}"), "demo-qntx", namespace, "owner")
            .unwrap();
    }
    let project = std::env::var("QNTX_FIRESTORE_PROJECT")
        .expect("no Firestore is named; run under scripts/with-firestore.sh");
    let token = std::env::var("QNTX_FIRESTORE_TOKEN")
        .expect("QNTX_FIRESTORE_PROJECT is named and QNTX_FIRESTORE_TOKEN is not");
    FirestoreStore::open(GOOGLE, &project, namespace, &token).unwrap()
}

/// 「[Opus 5.6] A namespace no other test touches, its name one a namespace may have and a」
/// 「[Opus 5.6] document may not.」
pub fn namespace() -> String {
    static N: AtomicUsize = AtomicUsize::new(0);
    let since = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap();
    format!(
        "__t{}_{}__",
        since.as_nanos(),
        N.fetch_add(1, Ordering::SeqCst)
    )
}
