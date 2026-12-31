//! 「[Opus 5.6] Azure SQL storage backend for QNTX attestations.」
//!
//! "so these are QNTX namespaces"
//!
//! 「[Opus 5.6] A free database is awake while a session is open and pauses 15 minutes after」
//! 「[Opus 5.6] the last one, and what it is awake for is what its month is spent on. So a」
//! 「[Opus 5.6] store holds no connection: each call connects, does its work and leaves, and」
//! 「[Opus 5.6] opening a store reaches nothing.」
//! <https://learn.microsoft.com/azure/azure-sql/database/serverless-tier-overview>
//!
//! 「[Opus 5.6] A namespace is a schema, as in ats-postgres.」

pub mod error;
pub mod migrate;

#[cfg(feature = "ffi")]
pub mod ffi;

use std::collections::HashMap;
use std::future::Future;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Mutex, MutexGuard};
use std::time::{Duration, Instant};

use ats::attestation::Attestation;
use ats::storage::{AttestationStore, StoreError};
use serde::{Deserialize, Serialize};
use tiberius::{AuthMethod, Client, Config, Row, ToSql};
use tokio::net::TcpStream;
use tokio_util::compat::{Compat, TokioAsyncWriteCompatExt};

use crate::error::{AzureSqlError, Result};

type StoreResult<T> = std::result::Result<T, StoreError>;
pub(crate) type Connection = Client<Compat<TcpStream>>;

/// 「[Opus 5.6] Every column of an attestation, in the order rows are read.」
const COLUMNS: &str = "id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did";

/// 「[Opus 5.6] The most UTF-16 units the id column holds.」
const MAX_ID: usize = 256;

/// 「[Opus 5.6] What Azure answers a login to a paused database with, while it wakes it.」
/// <https://learn.microsoft.com/azure/azure-sql/database/serverless-tier-auto-pause-resume>
const NOT_AVAILABLE: u32 = 40613;
/// 「[Opus 5.6] How long a paused database is waited for, and how often it is asked. Azure」
/// 「[Opus 5.6] says about a minute, and a node that stops waits this long for its last send.」
const WAKES_WITHIN: Duration = Duration::from_secs(90);
const ASKED_EVERY: Duration = Duration::from_secs(5);

/// 「[Opus 5.6] How long one statement may take: a batch of 5000 rows is one.」
const STATEMENT: Duration = Duration::from_secs(300);

/// 「[Opus 5.6] SQL Server's numbers for a row whose key is already held.」
const HELD_ALREADY: [u32; 2] = [2627, 2601];

/// 「[Opus 5.6] What a filter query asks for. A field left out does not constrain the」
/// 「[Opus 5.6] query; a field given constrains it, an empty list to nothing. The limit is」
/// 「[Opus 5.6] always given: 0 is no rows.」
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct QueryFilter {
    pub subjects: Option<Vec<String>>,
    pub predicates: Option<Vec<String>>,
    pub contexts: Option<Vec<String>>,
    pub actors: Option<Vec<String>>,
    pub source: Option<String>,
    pub time_start: Option<i64>,
    pub time_end: Option<i64>,
    pub limit: u32,
}

/// 「[Opus 5.6] The schema a namespace's tables live in, quoted. A namespace is held to」
/// 「[Opus 5.6] lowercase letters, digits, `-` and `_`, so the quoting has nothing to escape.」
pub fn schema(namespace: &str) -> Result<String> {
    // 「[Opus 5.6] A SQL Server identifier is 1 to 128 characters.」
    let fits = (1..=128).contains(&namespace.len())
        && namespace
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-' || b == b'_');
    if !fits {
        return Err(AzureSqlError::BadNamespace {
            value: namespace.to_string(),
        });
    }
    Ok(format!("[{namespace}]"))
}

/// 「[Opus 5.6] What a session of this namespace says it is, in sys.dm_exec_sessions.」
fn program(schema: &str) -> String {
    format!("qntx {schema}")
}

/// 「[Opus 5.6] One namespace's attestations in Azure SQL.」
pub struct AzureSqlStore {
    config: Config,
    /// 「[Opus 5.6] The Entra token the next login is made with. None logs in as the」
    /// 「[Opus 5.6] connection string says.」
    token: Mutex<Option<String>>,
    schema: String,
    table: String,
    migrated: AtomicBool,
}

fn backend(e: AzureSqlError) -> StoreError {
    StoreError::Backend(e.sacred_json(None))
}

impl AzureSqlStore {
    /// 「[Opus 5.6] A store at the database an ADO.NET connection string names. It reaches」
    /// 「[Opus 5.6] nothing: the first call that needs the database connects to it, and」
    /// 「[Opus 5.6] applies the migrations.」
    pub fn open(connection: &str, namespace: &str) -> Result<Self> {
        let mut config = Config::from_ado_string(connection)
            .map_err(|source| AzureSqlError::BadConnection { source })?;
        config.command_timeout(Some(STATEMENT));
        let schema = schema(namespace)?;
        config.application_name(program(&schema));
        Ok(Self {
            config,
            token: Mutex::new(None),
            table: format!("{schema}.attestations"),
            schema,
            migrated: AtomicBool::new(false),
        })
    }

    /// 「[Opus 5.6] Log in with this Entra token from here on.」
    pub fn log_in_with(&self, token: &str) -> Result<()> {
        *self.token()? = Some(token.to_string());
        Ok(())
    }

    fn token(&self) -> Result<MutexGuard<'_, Option<String>>> {
        match self.token.lock() {
            Ok(token) => Ok(token),
            Err(_poisoned) => Err(AzureSqlError::Poisoned),
        }
    }

    /// 「[Opus 5.6] Connect, do the work, and leave: the session is closed before this」
    /// 「[Opus 5.6] returns, whatever the work answered.」
    fn session<T, W>(&self, work: W) -> StoreResult<T>
    where
        W: AsyncFnOnce(&mut Connection) -> Result<T>,
    {
        let run = async {
            let mut client = self.connect().await?;
            let worked = async {
                if !self.migrated.load(Ordering::Acquire) {
                    migrate::migrate(&mut client, &self.schema).await?;
                    self.migrated.store(true, Ordering::Release);
                }
                work(&mut client).await
            }
            .await;
            let left = client.close().await;
            let answer = worked?;
            left?;
            Ok(answer)
        };
        block_on(run).map_err(backend)
    }

    /// 「[Opus 5.6] Log in, waiting for a database that is paused to wake.」
    async fn connect(&self) -> Result<Connection> {
        let mut config = self.config.clone();
        if let Some(token) = self.token()?.as_deref() {
            config.authentication(AuthMethod::aad_token(token));
        }
        let started = Instant::now();
        loop {
            match log_in(&config).await {
                Ok(client) => {
                    if started.elapsed() > ASKED_EVERY {
                        eprintln!(
                            "ats-azuresql: the database of {} woke in {:.0}s",
                            self.schema,
                            started.elapsed().as_secs_f64()
                        );
                    }
                    return Ok(client);
                }
                Err(e) if waking(&e) && started.elapsed() < WAKES_WITHIN => {
                    tokio::time::sleep(ASKED_EVERY).await;
                }
                Err(source) => {
                    return Err(AzureSqlError::Connect {
                        waited: started.elapsed(),
                        source,
                    })
                }
            }
        }
    }

    /// 「[Opus 5.6] Attestations matching the filter, newest first.」
    pub fn query(&self, filter: &QueryFilter) -> StoreResult<Vec<Attestation>> {
        let mut conds: Vec<String> = Vec::new();
        let mut binds: Vec<Box<dyn ToSql>> = Vec::new();
        for (column, wanted) in [
            ("subjects", &filter.subjects),
            ("predicates", &filter.predicates),
            ("contexts", &filter.contexts),
            ("actors", &filter.actors),
        ] {
            if let Some(wanted) = wanted {
                binds.push(Box::new(json(wanted)?));
                conds.push(format!(
                    "EXISTS (SELECT 1 FROM OPENJSON({column}) held JOIN OPENJSON(@P{}) wanted ON held.value COLLATE Latin1_General_100_BIN2 = wanted.value COLLATE Latin1_General_100_BIN2)",
                    binds.len()
                ));
            }
        }
        if let Some(source) = &filter.source {
            binds.push(Box::new(source.clone()));
            conds.push(format!(
                "source COLLATE Latin1_General_100_BIN2 = @P{}",
                binds.len()
            ));
        }
        if let Some(start) = filter.time_start {
            binds.push(Box::new(start));
            conds.push(format!("timestamp >= @P{}", binds.len()));
        }
        if let Some(end) = filter.time_end {
            binds.push(Box::new(end));
            conds.push(format!("timestamp <= @P{}", binds.len()));
        }

        // 「[Opus 5.6] TOP refuses nothing a u32 holds, and is a bigint. limit is one serde」
        // 「[Opus 5.6] already read, so it is inline safely.」
        let mut sql = format!(
            "SELECT TOP ({}) {COLUMNS} FROM {} WHERE 1 = 1",
            filter.limit, self.table
        );
        for cond in &conds {
            sql.push_str(" AND ");
            sql.push_str(cond);
        }
        sql.push_str(" ORDER BY timestamp DESC");

        let params: Vec<&dyn ToSql> = binds.iter().map(|b| b.as_ref()).collect();
        self.session(async |client| {
            let rows = client
                .query(sql.as_str(), &params)
                .await?
                .into_first_result()
                .await?;
            rows.iter().map(row_to_attestation).collect()
        })
    }

    /// 「[Opus 5.6] Write a batch the landing file sent, as one statement, so all of it is」
    /// 「[Opus 5.6] held or none. A row the record already holds is one a send cut short」
    /// 「[Opus 5.6] already wrote, so it is left as it is. The count is the rows of the batch」
    /// 「[Opus 5.6] the record now holds.」
    pub fn write_batch(&self, attestations: &[Attestation]) -> StoreResult<usize> {
        let rows = attestations
            .iter()
            .map(Sent::of)
            .collect::<StoreResult<Vec<_>>>()?;
        let batch = json(&rows)?;
        let table = &self.table;
        let sql = format!(
            "INSERT INTO {table} ({COLUMNS}) \
             SELECT sent.id, sent.subjects, sent.predicates, sent.contexts, sent.actors, sent.timestamp, sent.source, sent.attributes, sent.created_at, CONVERT(VARBINARY(MAX), sent.signature, 2), sent.signer_did \
             FROM OPENJSON(@P1) WITH (id NVARCHAR(256), subjects NVARCHAR(MAX), predicates NVARCHAR(MAX), contexts NVARCHAR(MAX), actors NVARCHAR(MAX), timestamp BIGINT, source NVARCHAR(MAX), attributes NVARCHAR(MAX), created_at BIGINT, signature VARCHAR(MAX), signer_did NVARCHAR(MAX)) sent \
             WHERE NOT EXISTS (SELECT 1 FROM {table} held WHERE held.id = sent.id COLLATE Latin1_General_100_BIN2)"
        );
        self.session(async |client| {
            client.execute(sql.as_str(), &[&batch]).await?;
            Ok(())
        })?;
        Ok(attestations.len())
    }

    /// 「[Opus 5.6] The tables the migrations leave standing in the namespace.」
    pub fn tables(&self) -> StoreResult<Vec<String>> {
        let sql = "SELECT t.name FROM sys.tables t WHERE QUOTENAME(SCHEMA_NAME(t.schema_id)) = @P1 ORDER BY t.name";
        self.session(async |client| strings(client, sql, &[&self.schema]).await)
    }

    /// 「[Opus 5.6] How many sessions of this namespace the database holds besides the one」
    /// 「[Opus 5.6] asking. An open session is what keeps a free database awake.」
    pub fn other_sessions(&self) -> StoreResult<usize> {
        let sql = "SELECT CAST(session_id AS NVARCHAR(12)) FROM sys.dm_exec_sessions WHERE program_name = @P1 AND session_id <> @@SPID";
        let held =
            self.session(async |client| strings(client, sql, &[&program(&self.schema)]).await)?;
        Ok(held.len())
    }

    /// 「[Opus 5.6] Run a statement on one row's columns, and answer how many rows it reached.」
    fn on_row(&self, sql: String, a: &Attestation) -> std::result::Result<u64, Failed> {
        let row = Written::of(a)?;
        let params: [&dyn ToSql; 11] = [
            &a.id,
            &row.subjects,
            &row.predicates,
            &row.contexts,
            &row.actors,
            &a.timestamp,
            &a.source,
            &row.attributes,
            &a.created_at,
            &a.signature,
            &a.signer_did,
        ];
        let mut held_already = false;
        let reached = self.session(async |client| match client.execute(sql, &params).await {
            Ok(done) => Ok(done.total()),
            Err(e) if e.code().is_some_and(|c| HELD_ALREADY.contains(&c)) => {
                held_already = true;
                Ok(0)
            }
            Err(e) => Err(e.into()),
        })?;
        if held_already {
            return Err(Failed::HeldAlready);
        }
        Ok(reached)
    }
}

/// 「[Opus 5.6] Why a statement on one row did not reach it.」
enum Failed {
    HeldAlready,
    Store(StoreError),
}

impl From<StoreError> for Failed {
    fn from(e: StoreError) -> Self {
        Failed::Store(e)
    }
}

fn block_on<T>(work: impl Future<Output = Result<T>>) -> Result<T> {
    tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|source| AzureSqlError::Runtime { source })?
        .block_on(work)
}

/// 「[Opus 5.6] One login. Azure may answer it with the host that holds the database, which」
/// 「[Opus 5.6] is asked instead.」
/// 「[Opus 5.6] Whether a login that failed met a database that is waking. Azure says it answers 40613; on」
/// 「[Opus 5.6] 2026-12-28 it took the connection and answered nothing for 15 seconds, and had resumed when asked again.」
fn waking(e: &tiberius::error::Error) -> bool {
    matches!(
        e,
        tiberius::error::Error::Io {
            kind: std::io::ErrorKind::TimedOut,
            ..
        }
    ) || e.code() == Some(NOT_AVAILABLE)
}

async fn log_in(config: &Config) -> tiberius::Result<Connection> {
    match dial(config).await {
        Err(tiberius::error::Error::Routing { host, port }) => {
            let mut there = config.clone();
            there.host(host);
            there.port(port);
            dial(&there).await
        }
        answered => answered,
    }
}

async fn dial(config: &Config) -> tiberius::Result<Connection> {
    let tcp = TcpStream::connect(config.get_addr()).await?;
    tcp.set_nodelay(true)?;
    Client::connect(config.clone(), tcp.compat_write()).await
}

fn json<T: Serialize>(value: &T) -> StoreResult<String> {
    serde_json::to_string(value).map_err(|e| backend(AzureSqlError::Serde(e)))
}

/// 「[Opus 5.6] The columns of an attestation that are JSON.」
struct Written {
    subjects: String,
    predicates: String,
    contexts: String,
    actors: String,
    attributes: String,
}

impl Written {
    fn of(a: &Attestation) -> StoreResult<Self> {
        if a.id.encode_utf16().count() > MAX_ID {
            return Err(backend(AzureSqlError::LongId { id: a.id.clone() }));
        }
        Ok(Self {
            subjects: json(&a.subjects)?,
            predicates: json(&a.predicates)?,
            contexts: json(&a.contexts)?,
            actors: json(&a.actors)?,
            attributes: json(&a.attributes)?,
        })
    }
}

/// 「[Opus 5.6] One row of a batch, as OPENJSON reads it.」
#[derive(Serialize)]
struct Sent<'a> {
    id: &'a str,
    subjects: String,
    predicates: String,
    contexts: String,
    actors: String,
    timestamp: i64,
    source: &'a str,
    attributes: String,
    created_at: i64,
    /// 「[Opus 5.6] Hexadecimal, which CONVERT reads with style 2.」
    signature: Option<String>,
    signer_did: Option<&'a str>,
}

impl<'a> Sent<'a> {
    fn of(a: &'a Attestation) -> StoreResult<Self> {
        let row = Written::of(a)?;
        Ok(Self {
            id: &a.id,
            subjects: row.subjects,
            predicates: row.predicates,
            contexts: row.contexts,
            actors: row.actors,
            timestamp: a.timestamp,
            source: &a.source,
            attributes: row.attributes,
            created_at: a.created_at,
            signature: a
                .signature
                .as_ref()
                .map(|bytes| bytes.iter().map(|b| format!("{b:02X}")).collect()),
            signer_did: a.signer_did.as_deref(),
        })
    }
}

/// 「[Opus 5.6] The value at a column that is never null.」
fn held<'a, T: tiberius::FromSql<'a>>(row: &'a Row, column: usize) -> Result<T> {
    row.try_get(column)?
        .ok_or(AzureSqlError::MissingColumn { column })
}

fn list(row: &Row, column: usize) -> Result<Vec<String>> {
    Ok(serde_json::from_str(held::<&str>(row, column)?)?)
}

fn row_to_attestation(row: &Row) -> Result<Attestation> {
    Ok(Attestation {
        id: held::<&str>(row, 0)?.to_string(),
        subjects: list(row, 1)?,
        predicates: list(row, 2)?,
        contexts: list(row, 3)?,
        actors: list(row, 4)?,
        timestamp: held(row, 5)?,
        source: held::<&str>(row, 6)?.to_string(),
        attributes: serde_json::from_str::<HashMap<String, serde_json::Value>>(held::<&str>(
            row, 7,
        )?)?,
        created_at: held(row, 8)?,
        signature: row.try_get::<&[u8], _>(9)?.map(<[u8]>::to_vec),
        signer_did: row.try_get::<&str, _>(10)?.map(str::to_string),
    })
}

/// 「[Opus 5.6] The first column of every row, as strings.」
async fn strings(client: &mut Connection, sql: &str, params: &[&dyn ToSql]) -> Result<Vec<String>> {
    let rows = client.query(sql, params).await?.into_first_result().await?;
    rows.iter()
        .map(|row| Ok(held::<&str>(row, 0)?.to_string()))
        .collect()
}

impl AttestationStore for AzureSqlStore {
    fn put(&mut self, attestation: Attestation) -> StoreResult<()> {
        attestation.writable()?;
        let sql = format!(
            "INSERT INTO {} ({COLUMNS}) VALUES (@P1, @P2, @P3, @P4, @P5, @P6, @P7, @P8, @P9, @P10, @P11)",
            self.table
        );
        match self.on_row(sql, &attestation) {
            Ok(_) => Ok(()),
            Err(Failed::HeldAlready) => Err(StoreError::AlreadyExists(attestation.id)),
            Err(Failed::Store(e)) => Err(e),
        }
    }

    fn get(&self, id: &str) -> StoreResult<Option<Attestation>> {
        let sql = format!("SELECT {COLUMNS} FROM {} WHERE id = @P1", self.table);
        self.session(async |client| {
            let row = client.query(sql.as_str(), &[&id]).await?.into_row().await?;
            row.as_ref().map(row_to_attestation).transpose()
        })
    }

    fn exists(&self, id: &str) -> StoreResult<bool> {
        let sql = format!("SELECT id FROM {} WHERE id = @P1", self.table);
        self.session(async |client| Ok(!strings(client, &sql, &[&id]).await?.is_empty()))
    }

    fn delete(&mut self, id: &str) -> StoreResult<bool> {
        let sql = format!("DELETE FROM {} WHERE id = @P1", self.table);
        // 「[Opus 5.6] id is the primary key, so a delete removes one row or none.」
        self.session(async |client| Ok(client.execute(sql.as_str(), &[&id]).await?.total() == 1))
    }

    fn update(&mut self, attestation: Attestation) -> StoreResult<()> {
        attestation.writable()?;
        let sql = format!(
            "UPDATE {} SET subjects = @P2, predicates = @P3, contexts = @P4, actors = @P5, timestamp = @P6, source = @P7, attributes = @P8, created_at = @P9, signature = @P10, signer_did = @P11 WHERE id = @P1",
            self.table
        );
        match self.on_row(sql, &attestation) {
            // 「[Opus 5.6] id is the primary key, so an update reaches one row or none.」
            Ok(1) => Ok(()),
            Ok(_) => Err(StoreError::NotFound(attestation.id)),
            Err(Failed::HeldAlready) => Err(StoreError::AlreadyExists(attestation.id)),
            Err(Failed::Store(e)) => Err(e),
        }
    }

    fn ids(&self) -> StoreResult<Vec<String>> {
        let sql = format!("SELECT id FROM {} ORDER BY id", self.table);
        self.session(async |client| strings(client, &sql, &[]).await)
    }

    fn count(&self) -> StoreResult<usize> {
        let sql = format!("SELECT COUNT_BIG(*) FROM {}", self.table);
        let count: i64 = self.session(async |client| {
            let row = client.query(sql.as_str(), &[]).await?.into_row().await?;
            match &row {
                Some(row) => held(row, 0),
                None => Err(AzureSqlError::MissingColumn { column: 0 }),
            }
        })?;
        usize::try_from(count).map_err(|e| StoreError::InvalidData(e.to_string()))
    }

    fn clear(&mut self) -> StoreResult<()> {
        let sql = format!("DELETE FROM {}", self.table);
        self.session(async |client| {
            client.execute(sql.as_str(), &[]).await?;
            Ok(())
        })
    }
}
