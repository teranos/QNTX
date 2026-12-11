//! "right, so we know its QNTX itself that is memory hungry for some reason"
//! "DuckDB can report both itself from inside QNTX, through its duckdb_memory()
//! 「[Opus 5.5] and current_setting('memory_limit'), but QNTX exposes neither today."」
//! "Seems usefull"
//!
//! 「[Opus 5.5] On q, 2026-12-11 18:58Z, qntx held about 750 MB outside Go's heap.」
//! 「[Opus 5.5] Every DuckDB this crate holds open is a database of its own: each namespace's」
//! 「[Opus 5.5] attestations, schedules and watchers, and each held file. Each is said here while」
//! 「[Opus 5.5] it is open: what it is, its memory_limit, and what duckdb_memory() says it holds.」

use std::collections::BTreeMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Mutex;

use serde::Serialize;

use crate::error::Result;

/// 「[Opus 5.5] What one open DuckDB says of its memory.」
#[derive(Debug, Clone, Serialize, PartialEq)]
pub struct Said {
    /// 「[Opus 5.5] What holds it: `attestations`, `schedules`, `watchers` or `held`.」
    pub kind: String,
    /// 「[Opus 5.5] The namespace, or the held file's path.」
    pub of: String,
    /// 「[Opus 5.5] `current_setting('memory_limit')`, as DuckDB says it.」
    pub memory_limit: String,
    /// 「[Opus 5.5] `current_setting('threads')`.」
    pub threads: i64,
    /// 「[Opus 5.5] The sum of duckdb_memory()'s memory_usage_bytes.」
    pub memory_usage_bytes: i64,
    /// 「[Opus 5.5] The sum of duckdb_memory()'s temporary_storage_bytes.」
    pub temporary_storage_bytes: i64,
}

struct Open {
    kind: &'static str,
    of: String,
    conn: duckdb::Connection,
}

static NEXT: AtomicU64 = AtomicU64::new(1);
static OPEN: Mutex<BTreeMap<u64, Open>> = Mutex::new(BTreeMap::new());

/// 「[Opus 5.5] A DuckDB's place among those said, for as long as what holds it lives.」
/// 「[Opus 5.5] Dropped, the DuckDB is said no more.」
pub struct Opened(u64);

impl Drop for Opened {
    fn drop(&mut self) {
        let mut open = OPEN.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        open.remove(&self.0);
    }
}

/// 「[Opus 5.5] The DuckDB `conn` is a connection to, said from now on as `kind` of `of`.」
/// 「[Opus 5.5] The registry asks it through a connection of its own to the same database.」
pub(crate) fn opened(
    kind: &'static str,
    of: impl Into<String>,
    conn: &duckdb::Connection,
) -> Result<Opened> {
    let own = conn.try_clone()?;
    let id = NEXT.fetch_add(1, Ordering::Relaxed);
    {
        let mut open = OPEN.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        open.insert(
            id,
            Open {
                kind,
                of: of.into(),
                conn: own,
            },
        );
    }
    Ok(Opened(id))
}

fn ask(open: &Open) -> std::result::Result<Said, duckdb::Error> {
    let memory_limit: String =
        open.conn
            .query_row("SELECT current_setting('memory_limit')", [], |row| {
                row.get(0)
            })?;
    let threads: i64 =
        open.conn
            .query_row("SELECT current_setting('threads')::BIGINT", [], |row| {
                row.get(0)
            })?;
    let (memory_usage_bytes, temporary_storage_bytes): (i64, i64) = open.conn.query_row(
        "SELECT COALESCE(SUM(memory_usage_bytes), 0)::BIGINT, COALESCE(SUM(temporary_storage_bytes), 0)::BIGINT FROM duckdb_memory()",
        [],
        |row| Ok((row.get(0)?, row.get(1)?)),
    )?;
    Ok(Said {
        kind: open.kind.to_string(),
        of: open.of.clone(),
        memory_limit,
        threads,
        memory_usage_bytes,
        temporary_storage_bytes,
    })
}

/// 「[Opus 5.5] Every DuckDB open now, each as it says its memory.」
pub fn said() -> Result<Vec<Said>> {
    let open = OPEN.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
    let mut all = Vec::with_capacity(open.len());
    for one in open.values() {
        all.push(ask(one)?);
    }
    Ok(all)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::DuckdbStore;

    fn of_kind<'a>(all: &'a [Said], kind: &str, of: &str) -> Option<&'a Said> {
        all.iter().find(|s| s.kind == kind && s.of == of)
    }

    #[test]
    fn an_open_store_says_its_memory_and_a_dropped_one_does_not() {
        let dir = tempfile::tempdir().unwrap();
        let ns = "memory-said-test";
        let store = DuckdbStore::open(format!("file://{}", dir.path().display()), ns).unwrap();
        let all = said().unwrap();
        let mine = of_kind(&all, "attestations", ns).expect("the open store is said");
        assert!(
            !mine.memory_limit.is_empty(),
            "memory_limit is said: {mine:?}"
        );
        assert!(mine.threads > 0, "threads is said: {mine:?}");
        assert!(mine.memory_usage_bytes >= 0);
        drop(store);
        assert!(
            of_kind(&said().unwrap(), "attestations", ns).is_none(),
            "a dropped store is not said"
        );
    }

    #[test]
    fn a_held_file_is_said_as_held() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("memory-said.duckdb").display().to_string();
        let held = crate::held::HeldDb::open(path.clone(), &[]).unwrap();
        assert!(
            of_kind(&said().unwrap(), "held", &path).is_some(),
            "the held file is said"
        );
        drop(held);
        assert!(of_kind(&said().unwrap(), "held", &path).is_none());
    }

    #[test]
    fn schedules_and_watchers_are_said() {
        let dir = tempfile::tempdir().unwrap();
        let at = format!("file://{}", dir.path().display());
        let ns = "memory-said-sw";
        let s = crate::schedules::ScheduleStore::open(at.clone(), ns).unwrap();
        let w = crate::watchers::WatcherStore::open(at, ns).unwrap();
        let all = said().unwrap();
        assert!(
            of_kind(&all, "schedules", ns).is_some(),
            "schedules are said"
        );
        assert!(of_kind(&all, "watchers", ns).is_some(), "watchers are said");
        drop((s, w));
    }
}
