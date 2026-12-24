//! SQLite storage backend implementing AttestationStore trait

use ats::{
    attestation::{Attestation, AxFilter, AxResult, AxSummary},
    storage::{AttestationStore, QueryStore, StorageStats, StoreError},
};
use rusqlite::{backup, Connection, OptionalExtension};
use std::collections::HashMap;

use crate::error::SqliteError;

/// Raw row tuple from the attestations table, before conversion to Attestation.
type AttestationRow = (
    String,
    String,
    String,
    String,
    String,
    String,
    String,
    Option<String>,
    String,
    Option<Vec<u8>>,
    Option<String>,
);
use crate::json::{
    deserialize_attributes, deserialize_string_vec, serialize_attributes, serialize_string_vec,
    sql_to_timestamp, try_timestamp_to_sql,
};

type StoreResult<T> = Result<T, StoreError>;

/// SQLite-backed attestation store (write connection).
///
/// File-backed stores also create a separate `ReadConn` for queries.
/// SQLite WAL mode allows one writer and multiple concurrent readers,
/// so reads never block writes. Each connection is single-threaded
/// (rusqlite uses RefCell), but Go serializes access per-connection
/// with separate mutexes.
pub struct SqliteStore {
    pub(crate) conn: Connection,
    /// Database file path, if file-backed. Used by backup to open a separate read connection.
    pub(crate) db_path: Option<String>,
    /// Puts since open, for the periodic WAL checkpoint.
    put_count: u64,
}

/// Read-only SQLite connection for concurrent queries.
///
/// Separate from `SqliteStore` so the Rust borrow checker (and FFI)
/// can access them independently without creating overlapping references.
#[allow(dead_code)]
pub struct ReadConn {
    pub(crate) conn: Connection,
    /// 「[Opus 5.5] Ends the statement `conn` runs, from another thread than the one running it.」
    pub(crate) ends: rusqlite::InterruptHandle,
}

impl SqliteStore {
    /// Create a new SQLite store from a connection
    ///
    /// The connection should already have migrations applied.
    /// Use [`crate::migrate::migrate`] to initialize a fresh database.
    pub fn new(conn: Connection) -> Self {
        Self {
            conn,
            db_path: None,
            put_count: 0,
        }
    }

    /// Create a new in-memory SQLite store (for testing)
    pub fn in_memory() -> crate::error::Result<Self> {
        let conn = Connection::open_in_memory()?;
        crate::migrate::migrate(&conn)?;
        Ok(Self::new(conn))
    }

    /// Create a new file-backed SQLite store
    ///
    /// Opens a read-write connection. Use [`open_read_conn`] to create a
    /// separate read-only connection for concurrent queries.
    pub fn open(path: impl AsRef<std::path::Path>) -> crate::error::Result<Self> {
        let path_str = path.as_ref().to_string_lossy().to_string();

        crate::flight_recorder::init(&path_str);
        let conn = Connection::open(&path)?;

        conn.pragma_update(None, "journal_mode", "WAL")?;
        // "sure"
        //
        // 「[Opus 5.5] Asked: should the store use synchronous=NORMAL on every node, accepting that」
        // 「[Opus 5.5] the last commits before a power cut or an OS crash can be lost? Unset it was」
        // 「[Opus 5.5] FULL, a sync of the WAL at every commit: on devkq one row INSERT INTO task_logs」
        // 「[Opus 5.5] ran 2576 ms, and the next writer waited 1761 ms behind it. With WAL, NORMAL」
        // 「[Opus 5.5] syncs at the checkpoint, and the file does not corrupt.」
        conn.pragma_update(None, "synchronous", "NORMAL")?;
        // 「[Opus 5.5] Closing copies nothing: the WAL stands, and the next open reads it. SQLite would copy」
        // 「[Opus 5.5] all of it page by page at the last close, while the node answers nobody; the checkpoint」
        // 「[Opus 5.5] that runs beside the writes does that (server/checkpoint_pulse.go).」
        conn.set_db_config(
            rusqlite::config::DbConfig::SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE,
            true,
        )?;
        conn.pragma_update(None, "foreign_keys", "ON")?;
        conn.pragma_update(None, "busy_timeout", "5000")?;
        conn.pragma_update(None, "mmap_size", "0")?;
        // WAL always memory-maps the -shm index file for reader/writer coordination.
        // With many connections sharing the same mmap, auto-checkpoints during writes
        // can invalidate the mapping → SIGBUS at _platform_memmove with page-aligned
        // fault addresses. Disable auto-checkpoint; put() runs PASSIVE checkpoints
        // every 5000 writes instead (PASSIVE never truncates WAL or -shm).
        conn.pragma_update(None, "wal_autocheckpoint", "0")?;
        // 「[Opus 5.5] A WAL that starts over is cut back to this, so the file a boot」
        // 「[Opus 5.5] after an unclean exit reads is no bigger than what came since.」
        conn.pragma_update(None, "journal_size_limit", 64 * 1024 * 1024)?;
        crate::migrate::migrate(&conn)?;

        Ok(Self {
            conn,
            db_path: Some(path_str),
            put_count: 0,
        })
    }

    /// Open a separate read-only connection for concurrent queries.
    /// Only works for file-backed stores.
    pub fn open_read_conn(&self) -> crate::error::Result<ReadConn> {
        let path = self.db_path.as_deref().ok_or_else(|| {
            crate::error::SqliteError::Migration(
                "read connection requires a file-backed database".into(),
            )
        })?;
        let conn = Connection::open_with_flags(
            path,
            rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY | rusqlite::OpenFlags::SQLITE_OPEN_NO_MUTEX,
        )?;
        conn.pragma_update(None, "busy_timeout", "5000")?;
        conn.pragma_update(None, "mmap_size", "0")?;
        let ends = conn.get_interrupt_handle();
        Ok(ReadConn { conn, ends })
    }

    /// Run a TRUNCATE checkpoint on the write connection.
    /// Caller MUST ensure no read connections are open — TRUNCATE requires
    /// exclusive access to the WAL. Returns (busy, wal_pages, checkpointed_pages).
    pub fn wal_checkpoint_truncate(&self) -> StoreResult<(i32, i32, i32)> {
        let mut busy = 0i32;
        let mut log = 0i32;
        let mut checkpointed = 0i32;
        self.conn
            .query_row("PRAGMA wal_checkpoint(TRUNCATE)", [], |row| {
                busy = row.get(0)?;
                log = row.get(1)?;
                checkpointed = row.get(2)?;
                Ok(())
            })
            .map_err(SqliteError::from)?;
        Ok((busy, log, checkpointed))
    }

    /// 「[Opus 5.5] A PASSIVE checkpoint of the database at `path`, on a connection of its own.」
    ///
    /// 「[Opus 5.5] On T's platter a 1 GB WAL's PASSIVE checkpoint on the write connection」
    /// 「[Opus 5.5] held every put for 8,863 ms; on its own connection puts went on at 364/s.」
    /// 「[Opus 5.5] It never creates the file: a store removed since is an error, not a new empty one.」
    pub fn wal_checkpoint_passive_at(path: &str) -> StoreResult<(i32, i32, i32)> {
        let conn = Connection::open_with_flags(
            path,
            rusqlite::OpenFlags::SQLITE_OPEN_READ_WRITE | rusqlite::OpenFlags::SQLITE_OPEN_NO_MUTEX,
        )
        .map_err(SqliteError::from)?;
        conn.query_row("PRAGMA wal_checkpoint(PASSIVE)", [], |row| {
            Ok((row.get(0)?, row.get(1)?, row.get(2)?))
        })
        .map_err(|e| SqliteError::from(e).into())
    }

    /// 「[Opus 5.5] Run a RESTART checkpoint on a connection of its own, the way」
    /// 「[Opus 5.5] `wal_checkpoint_passive_at` runs PASSIVE: the caller holds no lock of」
    /// 「[Opus 5.5] the store's. A WAL starts again from its first frame only at a moment」
    /// 「[Opus 5.5] no reader holds a snapshot in it, and readers that always overlap never」
    /// 「[Opus 5.5] give it one: PASSIVE copies every frame and the WAL still grows. RESTART」
    /// 「[Opus 5.5] waits, up to `wait_ms`, for the readers there are to finish, so the next」
    /// 「[Opus 5.5] write starts the WAL over. Busy is what it answers when they did not.」
    ///
    /// "make sure QNTX can boot under a minute"
    pub fn wal_checkpoint_restart_at(path: &str, wait_ms: u32) -> StoreResult<(i32, i32, i32)> {
        let conn = Connection::open_with_flags(
            path,
            rusqlite::OpenFlags::SQLITE_OPEN_READ_WRITE | rusqlite::OpenFlags::SQLITE_OPEN_NO_MUTEX,
        )
        .map_err(SqliteError::from)?;
        conn.busy_timeout(std::time::Duration::from_millis(wait_ms as u64))
            .map_err(SqliteError::from)?;
        conn.query_row("PRAGMA wal_checkpoint(RESTART)", [], |row| {
            Ok((row.get(0)?, row.get(1)?, row.get(2)?))
        })
        .map_err(|e| SqliteError::from(e).into())
    }

    /// Run PRAGMA integrity_check and return the result lines.
    /// A healthy database returns a single line: "ok".
    pub fn integrity_check(&self) -> StoreResult<Vec<String>> {
        let mut stmt = self
            .conn
            .prepare("PRAGMA integrity_check")
            .map_err(SqliteError::from)?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(0))
            .map_err(SqliteError::from)?;
        let mut results = Vec::new();
        for row in rows {
            results.push(row.map_err(SqliteError::from)?);
        }
        Ok(results)
    }

    /// Create a hot backup of the database to the given path.
    /// Flushes WAL to the main DB first via TRUNCATE checkpoint, then opens a
    /// separate read-only source connection — callers do NOT need to hold the mutex.
    pub fn backup(&self, dest_path: &str) -> StoreResult<()> {
        let src_path = self
            .db_path
            .as_deref()
            .ok_or_else(|| StoreError::Backend("backup requires a file-backed database".into()))?;

        let src = Connection::open_with_flags(
            src_path,
            rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY | rusqlite::OpenFlags::SQLITE_OPEN_NO_MUTEX,
        )
        .map_err(SqliteError::from)?;
        let mut dest = Connection::open(dest_path).map_err(SqliteError::from)?;
        let b = backup::Backup::new(&src, &mut dest).map_err(SqliteError::from)?;

        loop {
            match b.step(5_000).map_err(SqliteError::from)? {
                backup::StepResult::Done => break,
                backup::StepResult::More => {
                    // Yield briefly so writers aren't starved
                    std::thread::yield_now();
                }
                backup::StepResult::Busy | backup::StepResult::Locked | _ => {
                    // Short backoff — long waits let writers invalidate more pages
                    std::thread::sleep(std::time::Duration::from_millis(5));
                }
            }
        }
        Ok(())
    }

    /// Get a reference to the underlying write connection
    pub fn connection(&self) -> &Connection {
        &self.conn
    }

    /// Extract a row tuple into an Attestation, converting errors through SqliteError.
    pub fn row_to_attestation(row_data: AttestationRow) -> StoreResult<Attestation> {
        let (
            id,
            subjects_json,
            predicates_json,
            contexts_json,
            actors_json,
            timestamp_str,
            source,
            attributes_json,
            created_at_str,
            signature,
            signer_did,
        ) = row_data;

        let subjects = deserialize_string_vec(&subjects_json)?;
        let predicates = deserialize_string_vec(&predicates_json)?;
        let contexts = deserialize_string_vec(&contexts_json)?;
        let actors = deserialize_string_vec(&actors_json)?;
        let attributes = deserialize_attributes(attributes_json)?;
        let timestamp = sql_to_timestamp(&timestamp_str)?;
        let created_at = sql_to_timestamp(&created_at_str)?;

        Ok(Attestation {
            id,
            subjects,
            predicates,
            contexts,
            actors,
            timestamp,
            source,
            attributes,
            created_at,
            signature,
            signer_did,
        })
    }

    /// Execute a raw SQL query with parameters, returning attestation rows as JSON.
    ///
    /// The query MUST select the standard attestation columns in order:
    ///   id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did
    ///
    /// Parameters are passed as a JSON array of values (strings, numbers, nulls).
    /// This allows Go to keep its query builder while Rust owns the connection.
    pub fn query_attestations_raw(
        &self,
        sql: &str,
        params_json: &str,
    ) -> StoreResult<Vec<Attestation>> {
        let params: Vec<serde_json::Value> = if params_json.is_empty() || params_json == "[]" {
            Vec::new()
        } else {
            serde_json::from_str(params_json)
                .map_err(|e| StoreError::Backend(format!("invalid params JSON: {}", e)))?
        };

        let mut stmt = self.conn.prepare(sql).map_err(SqliteError::from)?;

        // Convert JSON values to rusqlite params
        let param_refs: Vec<Box<dyn rusqlite::types::ToSql>> = params
            .iter()
            .map(|v| -> Box<dyn rusqlite::types::ToSql> {
                match v {
                    serde_json::Value::String(s) => Box::new(s.clone()),
                    serde_json::Value::Number(n) => {
                        if let Some(i) = n.as_i64() {
                            Box::new(i)
                        } else if let Some(f) = n.as_f64() {
                            Box::new(f)
                        } else {
                            Box::new(n.to_string())
                        }
                    }
                    serde_json::Value::Bool(b) => Box::new(*b),
                    serde_json::Value::Null => Box::new(rusqlite::types::Null),
                    _ => Box::new(v.to_string()),
                }
            })
            .collect();

        let param_slice: Vec<&dyn rusqlite::types::ToSql> =
            param_refs.iter().map(|p| p.as_ref()).collect();

        let rows = stmt
            .query_map(param_slice.as_slice(), |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, String>(2)?,
                    row.get::<_, String>(3)?,
                    row.get::<_, String>(4)?,
                    row.get::<_, String>(5)?,
                    row.get::<_, String>(6)?,
                    row.get::<_, Option<String>>(7)?,
                    row.get::<_, String>(8)?,
                    row.get::<_, Option<Vec<u8>>>(9)?,
                    row.get::<_, Option<String>>(10)?,
                ))
            })
            .map_err(SqliteError::from)?;

        let mut attestations = Vec::new();
        for row_result in rows {
            let row_data = row_result.map_err(SqliteError::from)?;
            attestations.push(Self::row_to_attestation(row_data)?);
        }

        Ok(attestations)
    }

    /// Helper to query rows from a prepared statement.
    fn query_distinct_values(&self, sql: &str) -> StoreResult<Vec<String>> {
        let mut stmt = self.conn.prepare(sql).map_err(SqliteError::from)?;

        let values = stmt
            .query_map([], |row| row.get::<_, String>(0))
            .map_err(SqliteError::from)?
            .collect::<Result<Vec<String>, rusqlite::Error>>()
            .map_err(SqliteError::from)?;

        Ok(values)
    }
}

/// An instant to be stored, or the refusal that it is one no date holds: a
/// write that cannot keep a date says so, it does not keep today's.
fn instant(id: &str, field: &str, ms: i64) -> StoreResult<String> {
    try_timestamp_to_sql(ms).ok_or_else(|| {
        StoreError::InvalidData(format!(
            "{id}: {field} {ms} ms is outside the dates a store holds"
        ))
    })
}

/// The rows the indexed lookups read (`attestation_{actors,contexts,subjects,predicates}`),
/// one per value of the attestation.
fn write_junctions(
    conn: &Connection,
    attestation: &Attestation,
    created_at_sql: &str,
) -> StoreResult<()> {
    crate::flight_recorder::record_fmt("put:junction_actors", &attestation.id);
    for actor in &attestation.actors {
        conn.execute(
            "INSERT INTO attestation_actors (attestation_id, actor, created_at) VALUES (?, ?, ?)",
            rusqlite::params![attestation.id, actor, created_at_sql],
        )
        .map_err(SqliteError::from)?;
    }
    crate::flight_recorder::record_fmt("put:junction_contexts", &attestation.id);
    for context in &attestation.contexts {
        conn.execute(
            "INSERT INTO attestation_contexts (attestation_id, context, created_at) VALUES (?, ?, ?)",
            rusqlite::params![attestation.id, context, created_at_sql],
        )
        .map_err(SqliteError::from)?;
    }
    crate::flight_recorder::record_fmt("put:junction_subjects", &attestation.id);
    for subject in &attestation.subjects {
        conn.execute(
            "INSERT INTO attestation_subjects (attestation_id, subject, created_at) VALUES (?, ?, ?)",
            rusqlite::params![attestation.id, subject, created_at_sql],
        )
        .map_err(SqliteError::from)?;
    }
    crate::flight_recorder::record_fmt("put:junction_predicates", &attestation.id);
    for predicate in &attestation.predicates {
        conn.execute(
            "INSERT INTO attestation_predicates (attestation_id, predicate, created_at) VALUES (?, ?, ?)",
            rusqlite::params![attestation.id, predicate, created_at_sql],
        )
        .map_err(SqliteError::from)?;
    }

    Ok(())
}

/// Insert an attestation through any Connection (shared by SqliteStore and WriteConn).
/// Handles the main INSERT and the junction tables.
pub(crate) fn put_attestation(conn: &Connection, attestation: &Attestation) -> StoreResult<()> {
    let subjects_json = serialize_string_vec(&attestation.subjects)?;
    let predicates_json = serialize_string_vec(&attestation.predicates)?;
    let contexts_json = serialize_string_vec(&attestation.contexts)?;
    let actors_json = serialize_string_vec(&attestation.actors)?;
    let attributes_json = serialize_attributes(&attestation.attributes)?;

    let timestamp_sql = instant(&attestation.id, "timestamp", attestation.timestamp)?;
    let created_at_sql = instant(&attestation.id, "created_at", attestation.created_at)?;

    crate::flight_recorder::record_fmt("put:insert_main", &attestation.id);
    conn.execute(
        "INSERT INTO attestations (id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        rusqlite::params![
            attestation.id,
            subjects_json,
            predicates_json,
            contexts_json,
            actors_json,
            timestamp_sql,
            attestation.source,
            attributes_json,
            created_at_sql,
            attestation.signature,
            attestation.signer_did,
        ],
    )
    .map_err(SqliteError::from)?;

    write_junctions(conn, attestation, &created_at_sql)?;

    crate::flight_recorder::record_fmt("put:done", &attestation.id);
    Ok(())
}

impl SqliteStore {
    // "if k took the list in memory and wrote it in one transaction, the drain would go far faster"
    //
    /// Many attestations in one transaction: one commit, so one sync of the
    /// WAL for the whole list where a put each is several. Each is answered as
    /// `put` would answer it, in the order given: one the store refuses, one
    /// it holds already (or that came earlier in the list) and one whose write
    /// failed leave the others written, each in a savepoint of its own.
    pub fn put_many(
        &mut self,
        attestations: Vec<Attestation>,
    ) -> StoreResult<Vec<StoreResult<()>>> {
        let before = self.put_count;
        let mut tx = self
            .conn
            .transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)
            .map_err(SqliteError::from)?;
        let mut seen = std::collections::HashSet::new();
        let mut answers = Vec::with_capacity(attestations.len());
        for attestation in attestations {
            if let Err(e) = attestation.writable() {
                answers.push(Err(StoreError::from(e)));
                continue;
            }
            let held = !seen.insert(attestation.id.clone())
                || tx
                    .query_row(
                        "SELECT 1 FROM attestations WHERE id = ? LIMIT 1",
                        [&attestation.id],
                        |_| Ok(()),
                    )
                    .optional()
                    .map_err(SqliteError::from)?
                    .is_some();
            if held {
                answers.push(Err(StoreError::AlreadyExists(attestation.id.clone())));
                continue;
            }
            let one = tx.savepoint().map_err(SqliteError::from)?;
            match put_attestation(&one, &attestation) {
                Ok(()) => {
                    one.commit().map_err(SqliteError::from)?;
                    self.put_count += 1;
                    answers.push(Ok(()));
                }
                // Dropped, the savepoint rolls back what this one wrote.
                Err(e) => answers.push(Err(e)),
            }
        }
        tx.commit().map_err(SqliteError::from)?;
        // The periodic checkpoint `put` keeps, for every 5000 crossed.
        if before / 5000 != self.put_count / 5000 {
            self.conn
                .execute_batch("PRAGMA wal_checkpoint(PASSIVE)")
                .map_err(|e| StoreError::Backend(format!("wal_checkpoint(PASSIVE) failed: {e}")))?;
        }
        Ok(answers)
    }
}

impl AttestationStore for SqliteStore {
    fn put(&mut self, attestation: Attestation) -> StoreResult<()> {
        attestation.writable()?;
        if self.exists(&attestation.id)? {
            return Err(StoreError::AlreadyExists(attestation.id.clone()));
        }

        // 「[Opus 5.6] Each INSERT was a commit of its own, five for a row with one of each, and an」
        // 「[Opus 5.6] exit between two left a row without its junction rows. A savepoint, as a caller」
        // 「[Opus 5.6] may hold a transaction already: sql_begin, and ats-dev's import.」
        let one = self.conn.savepoint().map_err(SqliteError::from)?;
        put_attestation(&one, &attestation)?;
        one.commit().map_err(SqliteError::from)?;

        // Periodic PASSIVE checkpoint — moves WAL pages to the main DB without
        // truncating WAL or -shm. Safe with concurrent readers (PASSIVE skips
        // pages that readers hold). Every 5000 puts keeps WAL bounded at ~20MB.
        self.put_count += 1;
        // 「[Opus 5.6] Not inside a caller's transaction: SQLite refuses it there, and the put would」
        // 「[Opus 5.6] say it failed with its row written.」
        if self.put_count.is_multiple_of(5000) && self.conn.is_autocommit() {
            self.conn
                .execute_batch("PRAGMA wal_checkpoint(PASSIVE)")
                .map_err(|e| StoreError::Backend(format!("wal_checkpoint(PASSIVE) failed: {e}")))?;
        }

        Ok(())
    }

    #[allow(clippy::type_complexity)]
    fn get(&self, id: &str) -> StoreResult<Option<Attestation>> {
        let mut stmt = self
            .conn
            .prepare(
                "SELECT id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did
                 FROM attestations
                 WHERE id = ?",
            )
            .map_err(SqliteError::from)?;

        let result: Option<(
            String,
            String,
            String,
            String,
            String,
            String,
            String,
            Option<String>,
            String,
            Option<Vec<u8>>,
            Option<String>,
        )> = stmt
            .query_row([id], |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, String>(2)?,
                    row.get::<_, String>(3)?,
                    row.get::<_, String>(4)?,
                    row.get::<_, String>(5)?,
                    row.get::<_, String>(6)?,
                    row.get::<_, Option<String>>(7)?,
                    row.get::<_, String>(8)?,
                    row.get::<_, Option<Vec<u8>>>(9)?,
                    row.get::<_, Option<String>>(10)?,
                ))
            })
            .optional()
            .map_err(SqliteError::from)?;

        match result {
            None => Ok(None),
            Some(row_data) => Self::row_to_attestation(row_data).map(Some),
        }
    }

    fn delete(&mut self, id: &str) -> StoreResult<bool> {
        let rows_affected = self
            .conn
            .execute("DELETE FROM attestations WHERE id = ?", [id])
            .map_err(SqliteError::from)?;

        Ok(rows_affected > 0)
    }

    fn update(&mut self, attestation: Attestation) -> StoreResult<()> {
        attestation.writable()?;
        if !self.exists(&attestation.id)? {
            return Err(StoreError::NotFound(attestation.id.clone()));
        }

        let subjects_json = serialize_string_vec(&attestation.subjects)?;
        let predicates_json = serialize_string_vec(&attestation.predicates)?;
        let contexts_json = serialize_string_vec(&attestation.contexts)?;
        let actors_json = serialize_string_vec(&attestation.actors)?;
        let attributes_json = serialize_attributes(&attestation.attributes)?;

        let timestamp_sql = instant(&attestation.id, "timestamp", attestation.timestamp)?;

        // The row and its junction rows change together: an update that left the
        // junction rows alone would keep finding the attestation under values it
        // no longer has, and miss it under the ones it has now.
        let created_at_sql: String = self
            .conn
            .query_row(
                "SELECT created_at FROM attestations WHERE id = ?",
                [&attestation.id],
                |r| r.get(0),
            )
            .map_err(SqliteError::from)?;
        let tx = self.conn.transaction().map_err(SqliteError::from)?;

        tx.execute(
            "UPDATE attestations
             SET subjects = ?, predicates = ?, contexts = ?, actors = ?,
                 timestamp = ?, source = ?, attributes = ?, signature = ?, signer_did = ?
             WHERE id = ?",
            rusqlite::params![
                subjects_json,
                predicates_json,
                contexts_json,
                actors_json,
                timestamp_sql,
                attestation.source,
                attributes_json,
                attestation.signature,
                attestation.signer_did,
                attestation.id,
            ],
        )
        .map_err(SqliteError::from)?;

        for table in [
            "attestation_actors",
            "attestation_contexts",
            "attestation_subjects",
            "attestation_predicates",
        ] {
            tx.execute(
                &format!("DELETE FROM {table} WHERE attestation_id = ?"),
                [&attestation.id],
            )
            .map_err(SqliteError::from)?;
        }
        write_junctions(&tx, &attestation, &created_at_sql)?;
        tx.commit().map_err(SqliteError::from)?;

        Ok(())
    }

    fn ids(&self) -> StoreResult<Vec<String>> {
        self.query_distinct_values("SELECT id FROM attestations ORDER BY created_at DESC")
    }

    fn count(&self) -> StoreResult<usize> {
        self.conn
            .query_row(COUNT_SQL, [], |row| row.get::<_, usize>(0))
            .map_err(|e| SqliteError::from(e).into())
    }

    fn clear(&mut self) -> StoreResult<()> {
        self.conn
            .execute("DELETE FROM attestations", [])
            .map_err(SqliteError::from)?;

        Ok(())
    }
}

/// How many attestations the store holds, as its writes kept it (083).
pub const COUNT_SQL: &str = "SELECT n FROM attestation_total WHERE one = 1";

const ATT_COLUMNS: &str = "att.id, att.subjects, att.predicates, att.contexts, att.actors, att.timestamp, att.source, att.attributes, att.created_at, att.signature, att.signer_did";

fn placeholders(n: usize) -> String {
    vec!["?"; n].join(", ")
}

/// Build SQL and params for an AxFilter query. Used by both SqliteStore and ReadConn.
///
/// A read walks an index newest first and stops at its LIMIT, so what it
/// costs is the rows it answers with, not the rows the file holds (082).
pub fn build_query_sql(filter: &AxFilter) -> (String, Vec<String>) {
    // 「[Opus 5.6] Each table with the index that finds one attestation's names, and the」
    // 「[Opus 5.6] one that holds a name's rows by when they were kept.」
    let names: [(&str, &str, &str, &str, &Vec<String>); 4] = [
        (
            "attestation_subjects",
            "subject",
            "idx_junc_subject_id",
            "idx_junc_subject_created",
            &filter.subjects,
        ),
        (
            "attestation_predicates",
            "predicate",
            "idx_junc_predicate_id",
            "idx_junc_predicate_created",
            &filter.predicates,
        ),
        (
            "attestation_contexts",
            "context",
            "idx_junc_context_id",
            "idx_junc_context_created",
            &filter.contexts,
        ),
        (
            "attestation_actors",
            "actor",
            "idx_junc_actor_id",
            "idx_junc_actor_created",
            &filter.actors,
        ),
    ];

    // A window walks its own rows. Newest first, a window with less than a
    // page in it is only told apart by walking every row older than it.
    let windowed = filter.time_start.is_some() || filter.time_end.is_some();

    let mut conditions = Vec::new();
    let mut params: Vec<String> = Vec::new();
    let mut walk = None;
    for (table, column, by_id, by_time, values) in names {
        if values.is_empty() {
            continue;
        }
        if walk.is_none() && !windowed {
            walk = Some((table, column, values));
            continue;
        }
        // "Software needs to be more lean, more based on what is actually happening."
        // 「[Opus 5.6] An attestation is kept under each of its names at one created_at, so the two」
        // 「[Opus 5.6] indexes alone say which walked rows can hold this name as well, and only those」
        // 「[Opus 5.6] are read. On k (2026-12-23) the prompts and tools of a session of 66,021 rows came」
        // 「[Opus 5.6] in 7.3 s this way, and had not come in 45 s by each row's own names.」
        if walk.is_some() {
            for (side, end) in [(">=", "min"), ("<=", "max")] {
                let ends: Vec<String> = values
                    .iter()
                    .map(|_| {
                        format!("(SELECT {end}(created_at) FROM {table} INDEXED BY {by_time} WHERE {column} = ?)")
                    })
                    .collect();
                conditions.push(format!(
                    "j.created_at {side} (SELECT {end}(column1) FROM (VALUES ({})))",
                    ends.join("), (")
                ));
                params.extend(values.iter().cloned());
            }
            conditions.push(format!(
                "EXISTS (SELECT 1 FROM {table} INDEXED BY {by_time} WHERE {column} IN ({}) AND created_at = j.created_at)",
                placeholders(values.len())
            ));
            params.extend(values.iter().cloned());
        }
        // Left to choose, sqlite reads every row of the name for each row walked.
        conditions.push(format!(
            "EXISTS (SELECT 1 FROM {table} INDEXED BY {by_id} WHERE attestation_id = att.id AND {column} IN ({}))",
            placeholders(values.len())
        ));
        params.extend(values.iter().cloned());
    }
    if let Some(ref source) = filter.source {
        conditions.push("att.source = ?".to_string());
        params.push(source.clone());
    }
    if let Some(start) = filter.time_start {
        conditions.push("att.timestamp >= ?".to_string());
        params.push(crate::json::timestamp_to_sql(start));
    }
    if let Some(end) = filter.time_end {
        conditions.push("att.timestamp <= ?".to_string());
        params.push(crate::json::timestamp_to_sql(end));
    }
    let newest = format!(
        "ORDER BY att.created_at DESC, att.rowid DESC LIMIT {}",
        filter.limit
    );

    let Some((table, column, values)) = walk else {
        if windowed {
            // The page is chosen inside idx_attestations_window (084); the
            // rows themselves are read only for the page.
            let sql = format!(
                "SELECT {ATT_COLUMNS} FROM attestations att WHERE att.rowid IN (SELECT att.rowid FROM attestations att INDEXED BY idx_attestations_window WHERE {} {newest}) {newest}",
                conditions.join(" AND ")
            );
            return (sql, params);
        }
        let mut sql = format!("SELECT {ATT_COLUMNS} FROM attestations att");
        if !conditions.is_empty() {
            sql.push_str(" WHERE ");
            sql.push_str(&conditions.join(" AND "));
        }
        sql.push(' ');
        sql.push_str(&newest);
        return (sql, params);
    };

    // One walk per name, each its own newest LIMIT; the union is at most
    // LIMIT rows a name, and only those are sorted. IN answers a row named twice once.
    let mut walks = Vec::new();
    let mut walk_params = Vec::new();
    for value in values {
        let mut wheres = vec![format!("j.{column} = ?")];
        wheres.extend(conditions.iter().cloned());
        walks.push(format!(
            "SELECT id FROM (SELECT j.attestation_id AS id FROM {table} j JOIN attestations att ON att.id = j.attestation_id WHERE {} ORDER BY j.created_at DESC, j.rowid DESC LIMIT {})",
            wheres.join(" AND "),
            filter.limit
        ));
        walk_params.push(value.clone());
        walk_params.extend(params.iter().cloned());
    }
    let sql = format!(
        "SELECT {ATT_COLUMNS} FROM attestations att WHERE att.id IN ({}) {newest}",
        walks.join(" UNION ALL ")
    );
    (sql, walk_params)
}

impl QueryStore for SqliteStore {
    fn query(&self, filter: &AxFilter) -> StoreResult<AxResult> {
        let (sql, params) = build_query_sql(filter);

        let mut stmt = self.conn.prepare(&sql).map_err(SqliteError::from)?;

        let param_refs: Vec<&dyn rusqlite::ToSql> =
            params.iter().map(|p| p as &dyn rusqlite::ToSql).collect();

        let rows = stmt
            .query_map(&param_refs[..], |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, String>(2)?,
                    row.get::<_, String>(3)?,
                    row.get::<_, String>(4)?,
                    row.get::<_, String>(5)?,
                    row.get::<_, String>(6)?,
                    row.get::<_, Option<String>>(7)?,
                    row.get::<_, String>(8)?,
                    row.get::<_, Option<Vec<u8>>>(9)?,
                    row.get::<_, Option<String>>(10)?,
                ))
            })
            .map_err(SqliteError::from)?;

        let mut attestations = Vec::new();
        for row_result in rows {
            let row_data = row_result.map_err(SqliteError::from)?;
            attestations.push(Self::row_to_attestation(row_data)?);
        }

        // Build summary
        let summary = build_summary(&attestations);

        Ok(AxResult {
            attestations,
            conflicts: Vec::new(), // TODO: implement conflict detection
            summary,
        })
    }

    fn predicates(&self) -> StoreResult<Vec<String>> {
        self.query_distinct_values(
            "SELECT DISTINCT predicate FROM attestation_predicates ORDER BY predicate",
        )
    }

    fn contexts(&self) -> StoreResult<Vec<String>> {
        self.query_distinct_values(
            "SELECT DISTINCT context FROM attestation_contexts ORDER BY context",
        )
    }

    fn subjects(&self) -> StoreResult<Vec<String>> {
        self.query_distinct_values(
            "SELECT DISTINCT subject FROM attestation_subjects ORDER BY subject",
        )
    }

    fn actors(&self) -> StoreResult<Vec<String>> {
        self.query_distinct_values("SELECT DISTINCT actor FROM attestation_actors ORDER BY actor")
    }

    fn stats(&self) -> StoreResult<StorageStats> {
        Ok(StorageStats {
            total_attestations: self.count()?,
            unique_subjects: self.subjects()?.len(),
            unique_predicates: self.predicates()?.len(),
            unique_contexts: self.contexts()?.len(),
            unique_actors: self.actors()?.len(),
        })
    }
}

/// Build a summary from a list of attestations.
fn build_summary(attestations: &[Attestation]) -> AxSummary {
    let mut summary = AxSummary {
        total_attestations: attestations.len(),
        unique_subjects: HashMap::new(),
        unique_predicates: HashMap::new(),
        unique_contexts: HashMap::new(),
        unique_actors: HashMap::new(),
    };

    for attestation in attestations {
        for subject in &attestation.subjects {
            *summary.unique_subjects.entry(subject.clone()).or_insert(0) += 1;
        }
        for predicate in &attestation.predicates {
            *summary
                .unique_predicates
                .entry(predicate.clone())
                .or_insert(0) += 1;
        }
        for context in &attestation.contexts {
            *summary.unique_contexts.entry(context.clone()).or_insert(0) += 1;
        }
        for actor in &attestation.actors {
            *summary.unique_actors.entry(actor.clone()).or_insert(0) += 1;
        }
    }

    summary
}
