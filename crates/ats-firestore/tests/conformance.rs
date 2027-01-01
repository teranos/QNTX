#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! 「[Opus 5.6] `FirestoreStore` against `AttestationStore`'s contract, in the store that」
//! 「[Opus 5.6] wrote and in one opened after it.」

mod opened;

use ats::storage::conformance::check;
use opened::{namespace, open};

#[test]
fn firestore_does_what_the_trait_says() {
    let namespace = namespace();
    let store = open(&namespace);
    let found = check(
        store,
        &mut |s| {
            drop(s);
            Ok(open(&namespace))
        },
        "firestore",
        true,
    );
    assert!(found.is_empty(), "{found:#?}");
}
