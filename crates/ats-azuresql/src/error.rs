//! 「[Opus 5.6] Error type for the Azure SQL storage backend.」

// "ERRORS ARE SACRED, WE NEVER DROP, SUPRESS, TRUNCATE, OR ADD LIES TO THEM"

// 「[Opus 5.6] No variant holds a sentence and the type has no Display, so collapsing an」
// 「[Opus 5.6] error into text does not compile. The library's own error rides whole.」

pub type Result<T> = std::result::Result<T, AzureSqlError>;

/// 「[Opus 5.6] No `Display`: the one way out is `sacred`, typed to typed.」
#[derive(Debug)]
pub enum AzureSqlError {
    /// 「[Opus 5.6] The server refused a statement, or the connection broke off under it.」
    Sql(tiberius::error::Error),
    Serde(serde_json::Error),
    /// 「[Opus 5.6] The connection string did not parse.」
    BadConnection {
        source: tiberius::error::Error,
    },
    /// 「[Opus 5.6] The database was not reached, or refused the login, after this long.」
    Connect {
        waited: std::time::Duration,
        source: tiberius::error::Error,
    },
    /// 「[Opus 5.6] The runtime a call waits on did not start.」
    Runtime {
        source: std::io::Error,
    },
    /// 「[Opus 5.6] A call panicked holding the login's token.」
    Poisoned,
    /// 「[Opus 5.6] A row came back without a value its column always has.」
    MissingColumn {
        column: usize,
    },
    /// 「[Opus 5.6] An id longer than the key it is held under.」
    LongId {
        id: String,
    },
    /// 「[Opus 5.6] The store trait's own error, crossing the FFI.」
    Store(ats::storage::StoreError),
    /// 「[Opus 5.6] A namespace names the schema its tables live in, so it is held to what」
    /// 「[Opus 5.6] a schema name may be without quoting tricks.」
    BadNamespace {
        value: String,
    },
    /// 「[Opus 5.6] A migration did not apply.」
    Migrate {
        version: String,
        source: tiberius::error::Error,
    },
    /// 「[Opus 5.6] An argument handed over the FFI was not a string.」
    BadArgument {
        call: &'static str,
        argument: &'static str,
        source: qntx_ffi_common::CStrError,
    },
}

impl From<tiberius::error::Error> for AzureSqlError {
    fn from(e: tiberius::error::Error) -> Self {
        AzureSqlError::Sql(e)
    }
}

impl From<serde_json::Error> for AzureSqlError {
    fn from(e: serde_json::Error) -> Self {
        AzureSqlError::Serde(e)
    }
}

/// 「[Opus 5.6] The surface every error from this crate names.」
pub const SURFACE: &str = "ats-azuresql";

static HERE: sacred_error::Origin = sacred_error::Origin::new(SURFACE, qntx_ffi_common::store::now);

impl AzureSqlError {
    fn region(&self) -> &'static str {
        match self {
            AzureSqlError::Sql(_) => "sql",
            AzureSqlError::Serde(_) => "serde",
            AzureSqlError::BadConnection { .. } => "bad-connection",
            AzureSqlError::Connect { .. } => "connect",
            AzureSqlError::Runtime { .. } => "runtime",
            AzureSqlError::Poisoned => "poisoned",
            AzureSqlError::MissingColumn { .. } => "missing-column",
            AzureSqlError::LongId { .. } => "long-id",
            AzureSqlError::Store(e) => match e {
                ats::storage::StoreError::AlreadyExists(_) => "already-exists",
                ats::storage::StoreError::NotFound(_) => "not-found",
                ats::storage::StoreError::Unwritable(_) => qntx_ffi_common::store::UNWRITABLE,
                ats::storage::StoreError::InvalidData(_) => "invalid-data",
                ats::storage::StoreError::Backend(_) => "backend",
                ats::storage::StoreError::Query(_) => "query",
                ats::storage::StoreError::Serialization(_) => "serialization",
            },
            AzureSqlError::BadNamespace { .. } => "bad-namespace",
            AzureSqlError::Migrate { .. } => "migrate",
            AzureSqlError::BadArgument { .. } => "bad-argument",
        }
    }

    fn title(&self) -> String {
        match self {
            AzureSqlError::Sql(_) => "azure sql refused".to_string(),
            AzureSqlError::Serde(_) => "JSON did not serialize".to_string(),
            AzureSqlError::BadConnection { .. } => {
                "the connection string did not parse".to_string()
            }
            AzureSqlError::Connect { waited, .. } => format!(
                "failed to connect to azure sql, {:.0}s after it was first asked",
                waited.as_secs_f64()
            ),
            AzureSqlError::Runtime { .. } => "the runtime did not start".to_string(),
            AzureSqlError::Poisoned => "a call panicked holding the azure sql login".to_string(),
            AzureSqlError::MissingColumn { column } => {
                format!("a row came back with no value in column {column}")
            }
            AzureSqlError::LongId { id } => {
                format!("{id} is longer than the {} an id is held in", crate::MAX_ID)
            }
            AzureSqlError::Store(e) => e.to_string(),
            AzureSqlError::BadNamespace { value } => {
                format!("namespace {value:?} cannot name a schema")
            }
            AzureSqlError::Migrate { version, .. } => format!("migration {version} did not apply"),
            AzureSqlError::BadArgument { call, argument, .. } => {
                format!("{call} was handed {argument} that is not a string")
            }
        }
    }

    /// 「[Opus 5.6] The library's own words, kept apart from the title.」
    fn why(&self) -> String {
        match self {
            AzureSqlError::Sql(e)
            | AzureSqlError::BadConnection { source: e }
            | AzureSqlError::Connect { source: e, .. }
            | AzureSqlError::Migrate { source: e, .. } => e.to_string(),
            AzureSqlError::Serde(e) => e.to_string(),
            AzureSqlError::Runtime { source } => source.to_string(),
            AzureSqlError::BadArgument { source, .. } => source.to_string(),
            AzureSqlError::BadNamespace { .. }
            | AzureSqlError::MissingColumn { .. }
            | AzureSqlError::LongId { .. }
            | AzureSqlError::Poisoned
            | AzureSqlError::Store(_) => String::new(),
        }
    }

    fn spoke(&self) -> Option<&'static str> {
        match self {
            AzureSqlError::Sql(_)
            | AzureSqlError::BadConnection { .. }
            | AzureSqlError::Connect { .. }
            | AzureSqlError::Migrate { .. } => Some("tiberius"),
            AzureSqlError::Serde(_) => Some("serde_json"),
            AzureSqlError::Runtime { .. } => Some("tokio"),
            AzureSqlError::Store(_) => Some("ats"),
            AzureSqlError::BadArgument { .. } => Some("qntx-ffi-common"),
            AzureSqlError::Poisoned
            | AzureSqlError::MissingColumn { .. }
            | AzureSqlError::LongId { .. }
            | AzureSqlError::BadNamespace { .. } => None,
        }
    }

    /// 「[Opus 5.6] The one typed value this crosses every layer as. `ffi_call` names the」
    /// 「[Opus 5.6] C function it left through, and is None inside the crate.」
    pub fn sacred(self, ffi_call: Option<&str>) -> sacred_error::Error {
        let mut what = sacred_error::What::new(
            sacred_error::Severity::Error,
            SURFACE,
            self.title(),
            self.why(),
        );
        what.context.region = Some(self.region().to_string());
        what.ffi_call = ffi_call.map(str::to_string);
        // 「[Opus 5.5] Who said the why, when it is not this crate.」
        if let Some(spoke) = self.spoke() {
            what.trace.push(format!("{spoke} said so"));
        }
        // 「[Opus 5.5] The whole value, so nothing in it is lost on the way.」
        what.raw = Some(format!("{self:?}"));
        HERE.make(what)
    }

    /// 「[Opus 5.6] The sacred value as the bytes that cross the FFI.」
    /// 「[Opus 5.6] An error that does not serialize crosses as a JSON string saying so,」
    /// 「[Opus 5.6] with its title, which the Go side keeps whole as unshaped.」
    pub fn sacred_json(self, ffi_call: Option<&str>) -> String {
        let sacred = self.sacred(ffi_call);
        match serde_json::to_string(&sacred) {
            Ok(json) => json,
            Err(e) => serde_json::Value::String(format!(
                "{} (and the error itself did not serialize: {e})",
                sacred.title()
            ))
            .to_string(),
        }
    }
}
