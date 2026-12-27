#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! `AzureSqlStore` against `AttestationStore`'s contract, in the session that
//! wrote and after the connection has been closed and opened again. Under
//! scripts/with-sqlserver.sh, like store.rs: unset fails rather than skips.

use ats::storage::conformance::check;
use ats::storage::StoreError;
use ats_azuresql::AzureSqlStore;

#[test]
fn azuresql_does_what_the_trait_says() {
    let url = std::env::var("QNTX_AZURESQL")
        .expect("QNTX_AZURESQL names no SQL Server; run under scripts/with-sqlserver.sh");
    let namespace = format!("conformance_{}", std::process::id());
    let store = AzureSqlStore::open(&url, &namespace).unwrap();
    let found = check(
        store,
        &mut |s| {
            drop(s);
            AzureSqlStore::open(&url, &namespace).map_err(|e| StoreError::Backend(format!("{e:?}")))
        },
        "azuresql",
        true,
    );
    assert!(found.is_empty(), "{found:#?}");
}
