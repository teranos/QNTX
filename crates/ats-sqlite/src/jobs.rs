//! 「[Opus 5.5] The job store's writes: pulse/async's Store calls these through `job_*` in」
//! 「[Opus 5.5] `sql_ffi.rs`.」
//!
//! "The job store moves into ats-sqlite, with the payload written once and a
//! small status row that gets updated."
//!
//! 「[Opus 5.5] SQLite rewrites a whole row, overflow pages and all, on any UPDATE of it: on q」
//! 「[Opus 5.5] a status change on a forward holding a 50 KB body wrote 61,832 bytes of WAL.」
//! 「[Opus 5.5] The payload lives in async_ix_job_payloads (migration 111), and is written」
//! 「[Opus 5.5] when a job is made and again only when a caller hands back a different one.」

use rusqlite::{params, Connection};
use serde::Deserialize;

use crate::error::{Result, SqliteError};

/// 「[Opus 5.5] One async_ix_jobs row as pulse/async's Store writes it, each column the」
/// 「[Opus 5.5] value Go has already decided (NULL or not, its time as RFC 3339).」
#[derive(Debug, Clone, Default, Deserialize)]
pub struct JobRow {
    pub id: String,
    pub handler_name: Option<String>,
    pub source: String,
    pub status: String,
    pub progress_current: i64,
    pub progress_total: i64,
    pub pulse_state: Option<String>,
    pub error: Option<String>,
    pub error_details: Option<String>,
    pub payload: Option<String>,
    pub parent_job_id: Option<String>,
    pub retry_count: i64,
    pub plugin_version: String,
    pub trace_context: String,
    pub trace_baggage: String,
    pub made_by: String,
    pub user_id: String,
    pub namespace: String,
    pub created_at: String,
    pub started_at: Option<String>,
    pub completed_at: Option<String>,
    pub updated_at: String,
}

/// 「[Opus 5.5] A job's writes land together or not at all. A savepoint, not BEGIN: Go may」
/// 「[Opus 5.5] already hold a transaction on this connection.」
fn together<T>(conn: &Connection, f: impl FnOnce() -> Result<T>) -> Result<T> {
    conn.execute_batch("SAVEPOINT ats_job")?;
    match f() {
        Ok(v) => {
            conn.execute_batch("RELEASE ats_job")?;
            Ok(v)
        }
        Err(e) => match conn.execute_batch("ROLLBACK TO ats_job; RELEASE ats_job") {
            Ok(()) => Err(e),
            Err(r) => Err(SqliteError::Job(format!(
                "{e}; and the rollback after it failed: {r}"
            ))),
        },
    }
}

/// 「[Opus 5.5] The payload as `job` holds it: written when it differs, removed when」
/// 「[Opus 5.5] `job` holds none, untouched when it is the same.」
fn keep_payload(conn: &Connection, job: &JobRow) -> Result<()> {
    match &job.payload {
        Some(p) => {
            conn.execute(
                "INSERT INTO async_ix_job_payloads (job_id, payload) VALUES (?1, ?2)
                 ON CONFLICT (job_id) DO UPDATE SET payload = excluded.payload
                 WHERE payload IS NOT excluded.payload",
                params![job.id, p],
            )?;
        }
        None => {
            conn.execute(
                "DELETE FROM async_ix_job_payloads WHERE job_id = ?1",
                params![job.id],
            )?;
        }
    }
    Ok(())
}

/// 「[Opus 5.5] CreateJob. exec_trace_* is absent on purpose: it is written when the job」
/// 「[Opus 5.5] runs, and a job being created has not run.」
pub fn create(conn: &Connection, job: &JobRow) -> Result<()> {
    together(conn, || {
        conn.execute(
            "INSERT INTO async_ix_jobs (
                id, handler_name, source, status,
                progress_current, progress_total,
                pulse_state, error, error_details,
                parent_job_id, retry_count,
                plugin_version,
                trace_context, trace_baggage,
                made_by, user_id, namespace,
                created_at, updated_at
            ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19)",
            params![
                job.id,
                job.handler_name,
                job.source,
                job.status,
                job.progress_current,
                job.progress_total,
                job.pulse_state,
                job.error,
                job.error_details,
                job.parent_job_id,
                job.retry_count,
                job.plugin_version,
                job.trace_context,
                job.trace_baggage,
                job.made_by,
                job.user_id,
                job.namespace,
                job.created_at,
                job.updated_at,
            ],
        )?;
        if job.payload.is_some() {
            keep_payload(conn, job)?;
        }
        Ok(())
    })
}

/// 「[Opus 5.5] UpdateJob: the small row, and the payload only if `job` holds a different」
/// 「[Opus 5.5] one. The trace columns are not written: what caused a job is true once, at」
/// 「[Opus 5.5] creation. Says how many rows it updated, 0 for a job that is not there.」
pub fn update(conn: &Connection, job: &JobRow) -> Result<usize> {
    together(conn, || {
        let n = conn.execute(
            "UPDATE async_ix_jobs
             SET handler_name = ?1, status = ?2, progress_current = ?3, progress_total = ?4,
                 pulse_state = ?5, error = ?6, error_details = ?7, retry_count = ?8,
                 plugin_version = ?9, started_at = ?10, completed_at = ?11, updated_at = ?12
             WHERE id = ?13",
            params![
                job.handler_name,
                job.status,
                job.progress_current,
                job.progress_total,
                job.pulse_state,
                job.error,
                job.error_details,
                job.retry_count,
                job.plugin_version,
                job.started_at,
                job.completed_at,
                job.updated_at,
                job.id,
            ],
        )?;
        if n > 0 {
            keep_payload(conn, job)?;
        }
        Ok(n)
    })
}

/// 「[Opus 5.5] ForgetPayloads: removes the payloads of at most `at_most` of handler's」
/// 「[Opus 5.5] completed or cancelled jobs, and says how many. Read from the payloads, so」
/// 「[Opus 5.5] a pass never walks past the jobs whose payload is already gone.」
pub fn forget_payloads(conn: &Connection, handler: &str, at_most: i64) -> Result<usize> {
    Ok(conn.execute(
        "DELETE FROM async_ix_job_payloads WHERE job_id IN (
             SELECT p.job_id FROM async_ix_job_payloads p
             CROSS JOIN async_ix_jobs j ON j.id = p.job_id
             WHERE j.handler_name = ?1 AND j.status IN ('completed', 'cancelled')
             LIMIT ?2)",
        params![handler, at_most],
    )?)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn store() -> Connection {
        let conn = Connection::open_in_memory().unwrap();
        crate::migrate::migrate(&conn).unwrap();
        conn
    }

    fn job(id: &str, payload: Option<&str>) -> JobRow {
        JobRow {
            id: id.into(),
            handler_name: Some("github.forward".into()),
            source: "webhook".into(),
            status: "queued".into(),
            payload: payload.map(Into::into),
            made_by: "no caller".into(),
            created_at: "2026-12-13T10:00:00Z".into(),
            updated_at: "2026-12-13T10:00:00Z".into(),
            ..JobRow::default()
        }
    }

    fn payload_of(conn: &Connection, id: &str) -> Option<String> {
        conn.query_row(
            "SELECT payload FROM async_ix_job_payloads WHERE job_id = ?1",
            [id],
            |r| r.get(0),
        )
        .ok()
    }

    #[test]
    fn a_status_update_leaves_the_payload_where_it_is() {
        let conn = store();
        create(&conn, &job("JB-1", Some("{\"body\":\"x\"}"))).unwrap();
        let before: i64 = conn
            .query_row(
                "SELECT rowid FROM async_ix_job_payloads WHERE job_id = 'JB-1'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        let changes0: i64 = conn
            .query_row("SELECT total_changes()", [], |r| r.get(0))
            .unwrap();
        let mut running = job("JB-1", Some("{\"body\":\"x\"}"));
        running.status = "running".into();
        assert_eq!(update(&conn, &running).unwrap(), 1);
        let changes1: i64 = conn
            .query_row("SELECT total_changes()", [], |r| r.get(0))
            .unwrap();
        // 「[Opus 5.5] One row changed: the status row. The payload's upsert changed none.」
        assert_eq!(changes1 - changes0, 1);
        let after: i64 = conn
            .query_row(
                "SELECT rowid FROM async_ix_job_payloads WHERE job_id = 'JB-1'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(before, after);
        assert_eq!(
            payload_of(&conn, "JB-1").as_deref(),
            Some("{\"body\":\"x\"}")
        );
    }

    #[test]
    fn a_changed_payload_is_written_and_an_emptied_one_removed() {
        let conn = store();
        create(&conn, &job("JB-2", Some("a"))).unwrap();
        update(&conn, &job("JB-2", Some("b"))).unwrap();
        assert_eq!(payload_of(&conn, "JB-2").as_deref(), Some("b"));
        update(&conn, &job("JB-2", None)).unwrap();
        assert_eq!(payload_of(&conn, "JB-2"), None);
        update(&conn, &job("JB-2", Some("c"))).unwrap();
        assert_eq!(payload_of(&conn, "JB-2").as_deref(), Some("c"));
    }

    #[test]
    fn a_job_that_is_not_there_is_updated_nowhere() {
        let conn = store();
        assert_eq!(update(&conn, &job("JB-none", Some("a"))).unwrap(), 0);
        assert_eq!(payload_of(&conn, "JB-none"), None);
    }

    #[test]
    fn a_deleted_job_takes_its_payload_with_it() {
        let conn = store();
        create(&conn, &job("JB-3", Some("a"))).unwrap();
        conn.execute("DELETE FROM async_ix_jobs WHERE id = 'JB-3'", [])
            .unwrap();
        assert_eq!(payload_of(&conn, "JB-3"), None);
    }

    #[test]
    fn only_done_jobs_forget_their_payload() {
        let conn = store();
        create(&conn, &job("JB-q", Some("a"))).unwrap();
        let mut done = job("JB-d", Some("a"));
        create(&conn, &done).unwrap();
        done.status = "completed".into();
        update(&conn, &done).unwrap();
        assert_eq!(forget_payloads(&conn, "github.forward", 100).unwrap(), 1);
        assert_eq!(payload_of(&conn, "JB-d"), None);
        assert_eq!(payload_of(&conn, "JB-q").as_deref(), Some("a"));
    }
}
