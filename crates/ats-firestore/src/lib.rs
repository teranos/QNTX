//! 「[Opus 5.6] Firestore storage backend for QNTX attestations.」
//!
//! "so we want a Firestore Namespace, store and retrieved as attestations"
//!
//! 「[Opus 5.6] A namespace is a document of the project's default database, and its」
//! 「[Opus 5.6] attestations are the documents under it:」
//! 「[Opus 5.6] `namespaces/<name>/attestations/<id>`. The default database is the one」
//! 「[Opus 5.6] Google gives a project for nothing.」

pub mod document;
pub mod error;

#[cfg(feature = "ffi")]
pub mod ffi;

use std::collections::HashSet;
use std::sync::Mutex;
use std::time::Duration;

use ats::attestation::Attestation;
use ats::storage::{AttestationStore, StoreError};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::document::{cut, fields, named, piece, Attributes, Document, Fields};
use crate::error::{FirestoreError, Refusal, Result};

type StoreResult<T> = std::result::Result<T, StoreError>;

/// 「[Opus 5.6] Where Firestore answers. The emulator answers elsewhere.」
pub const GOOGLE: &str = "https://firestore.googleapis.com";

/// 「[Opus 5.6] The most documents one page reads. Each is paid for whether or not the」
/// 「[Opus 5.6] filter keeps it.」
const PAGE: usize = 500;

/// 「[Opus 5.6] The most writes, and bytes of them, one request carries. Google takes 500」
/// 「[Opus 5.6] and 10 MiB.」
const WRITES: usize = 500;
const BYTES: usize = 9_000_000;

/// 「[Opus 5.6] How long one request may take: a page of large attestations over a slow」
/// 「[Opus 5.6] line is minutes.」
const PATIENCE: Duration = Duration::from_secs(300);

/// 「[Opus 5.6] google.rpc.Code: what a write is answered with when its document is held.」
const ALREADY_EXISTS: i64 = 6;

/// 「[Opus 5.6] What a filter query asks for. A field left out does not constrain the」
/// 「[Opus 5.6] query; a field given constrains it, an empty list to nothing. The limit is」
/// 「[Opus 5.6] always given: 0 is no rows.」
#[derive(Debug, Default, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct QueryFilter {
    pub subjects: Option<Vec<String>>,
    pub predicates: Option<Vec<String>>,
    pub contexts: Option<Vec<String>>,
    pub actors: Option<Vec<String>>,
    pub source: Option<String>,
    pub time_start: Option<i64>,
    pub time_end: Option<i64>,
    pub limit: usize,
    /// 「[Opus 5.6] Where the page before this one stopped.」
    pub after: Option<Read>,
}

/// 「[Opus 5.6] The last document a page read, kept by the filter or not.」
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Read {
    pub timestamp: i64,
    pub id: String,
}

/// 「[Opus 5.6] Part of what a filter matches, newest first, and where the next part starts.」
#[derive(Debug)]
pub struct Page {
    pub attestations: Vec<Attestation>,
    pub next: Option<Read>,
}

impl QueryFilter {
    fn lists(&self) -> [&Option<Vec<String>>; 4] {
        [
            &self.subjects,
            &self.predicates,
            &self.contexts,
            &self.actors,
        ]
    }

    /// 「[Opus 5.6] Whether an attestation is one this asks for. The time is Firestore's to」
    /// 「[Opus 5.6] keep to; the rest is kept to here, because Firestore indexes none of it.」
    fn keeps(&self, a: &Attestation) -> bool {
        let held = [&a.subjects, &a.predicates, &a.contexts, &a.actors];
        let shares = |(asked, held): (&Option<Vec<String>>, &Vec<String>)| match asked {
            None => true,
            Some(asked) => asked.iter().any(|one| held.contains(one)),
        };
        self.lists().into_iter().zip(held).all(shares)
            && self.source.as_ref().is_none_or(|asked| *asked == a.source)
    }

    /// 「[Opus 5.6] Whether every document of its time is one it asks for.」
    fn keeps_all(&self) -> bool {
        self.source.is_none() && self.lists().iter().all(|asked| asked.is_none())
    }

    /// 「[Opus 5.6] Whether no document is one it asks for.」
    fn keeps_none(&self) -> bool {
        self.limit == 0
            || self
                .lists()
                .iter()
                .any(|asked| asked.as_ref().is_some_and(Vec::is_empty))
    }
}

/// 「[Opus 5.6] One namespace's attestations in Firestore.」
pub struct FirestoreStore {
    at: String,
    agent: ureq::Agent,
    token: Mutex<String>,
    /// 「[Opus 5.6] `projects/<project>/databases/(default)`」
    database: String,
    /// 「[Opus 5.6] The document the namespace is.」
    namespace: String,
}

fn backend(e: FirestoreError) -> StoreError {
    StoreError::Backend(e.sacred_json(None))
}

fn read<T: DeserializeOwned>(asked: &str, body: String) -> Result<T> {
    serde_json::from_str(&body).map_err(|source| FirestoreError::Unread {
        asked: asked.to_string(),
        source,
        body,
    })
}

/// 「[Opus 5.6] A write that puts a document there, whatever was there.」
fn write_of(name: &str, fields: &Fields) -> Value {
    json!({ "update": { "name": name, "fields": fields.map() } })
}

/// 「[Opus 5.6] A write that is refused when the document is held.」
fn create_of(name: &str, fields: &Fields) -> Value {
    json!({
        "update": { "name": name, "fields": fields.map() },
        "currentDocument": { "exists": false },
    })
}

fn piece_named(name: &str, n: usize) -> String {
    format!("{name}/pieces/{n}")
}

/// 「[Opus 5.6] Attributes as the JSON they are, `{}` for none.」
fn attributes_json(a: &Attestation) -> Result<String> {
    serde_json::to_string(&a.attributes).map_err(FirestoreError::Serde)
}

/// 「[Opus 5.6] What deleting a document and its pieces is.」
fn deletes(document: &Document) -> Result<Vec<Value>> {
    let pieces = (0..document.pieces()?).map(|n| piece_named(&document.name, n));
    Ok(std::iter::once(document.name.clone())
        .chain(pieces)
        .map(|name| json!({ "delete": name }))
        .collect())
}

impl FirestoreStore {
    /// 「[Opus 5.6] The namespace's attestations in the default database of `project`, let」
    /// 「[Opus 5.6] in by `token`. At Google the indexes no query here uses are switched」
    /// 「[Opus 5.6] off, once for the project. Anywhere else is Google's emulator, which」
    /// 「[Opus 5.6] keeps no indexes and answers 404 to a question about them.」
    pub fn open(at: &str, project: &str, namespace: &str, token: &str) -> Result<Self> {
        // "example.com:project" is how an old project of a domain is called.
        let called = !project.is_empty()
            && project
                .bytes()
                .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"-.:".contains(&b));
        if !called {
            return Err(FirestoreError::BadProject {
                value: project.to_string(),
            });
        }
        if namespace.is_empty() {
            return Err(FirestoreError::NoNamespace);
        }
        let database = format!("projects/{project}/databases/(default)");
        let store = Self {
            at: at.trim_end_matches('/').to_string(),
            agent: ureq::Agent::config_builder()
                .http_status_as_error(false)
                .timeout_global(Some(PATIENCE))
                .build()
                .into(),
            token: Mutex::new(token.to_string()),
            namespace: format!("{database}/documents/namespaces/{}", named(namespace)),
            database,
        };
        if store.at == GOOGLE {
            store.index_only_time()?;
        }
        Ok(store)
    }

    /// 「[Opus 5.6] Takes the token the calls after this are let in by. Google's lasts an」
    /// 「[Opus 5.6] hour, and a store is open for longer.」
    pub fn let_in(&self, token: &str) -> Result<()> {
        match self.token.lock() {
            Ok(mut held) => {
                *held = token.to_string();
                Ok(())
            }
            Err(_poisoned) => Err(FirestoreError::Poisoned),
        }
    }

    /// 「[Opus 5.6] Asks Firestore, and answers what it said when it did what was asked.」
    fn ask(&self, method: &str, path: &str, body: &str) -> Result<String> {
        let asked = format!("{method} {path}");
        let bearer = match self.token.lock() {
            Ok(token) => format!("Bearer {token}"),
            Err(_poisoned) => return Err(FirestoreError::Poisoned),
        };
        // 「[Opus 5.6] The name of a document has % in it, which a URL would decode.」
        let url = format!("{}/v1/{}", self.at, path.replace('%', "%25"));
        let answered = ureq::http::Request::builder()
            .method(method)
            .uri(url)
            .header("Authorization", bearer)
            .header("Content-Type", "application/json")
            .body(body)
            .map_err(ureq::Error::from)
            .and_then(|request| self.agent.run(request));
        let mut answer = match answered {
            Ok(answer) => answer,
            Err(source) => return Err(FirestoreError::Unreached { asked, source }),
        };
        let http = answer.status();
        let said = answer
            .body_mut()
            .with_config()
            .limit(u64::MAX)
            .read_to_string();
        match said {
            Ok(body) if http.is_success() => Ok(body),
            Ok(body) => Err(FirestoreError::Refused {
                asked,
                http: http.as_u16(),
                body,
            }),
            Err(source) => Err(FirestoreError::Unreached { asked, source }),
        }
    }

    fn post<T: DeserializeOwned>(&self, path: &str, body: &Value) -> Result<T> {
        read(path, self.ask("POST", path, &body.to_string())?)
    }

    /// 「[Opus 5.6] Firestore indexes every field of its own accord and counts the indexes」
    /// 「[Opus 5.6] as storage. Time is what a record is asked by, so what an attestation」
    /// 「[Opus 5.6] says, and its pieces, are left out.」
    fn index_only_time(&self) -> Result<()> {
        for (group, field) in [("attestations", "attestation"), ("pieces", "text")] {
            let path = format!("{}/collectionGroups/{group}/fields/{field}", self.database);
            let now: Value = read(&path, self.ask("GET", &path, "")?)?;
            let indexed = now
                .pointer("/indexConfig/indexes")
                .and_then(Value::as_array)
                .is_some_and(|indexes| !indexes.is_empty());
            if indexed {
                let none = json!({ "indexConfig": { "indexes": [] } });
                let path = format!("{path}?updateMask=indexConfig");
                self.ask("PATCH", &path, &none.to_string())?;
            }
        }
        Ok(())
    }

    fn name(&self, id: &str) -> String {
        format!("{}/attestations/{}", self.namespace, named(id))
    }

    /// 「[Opus 5.6] The documents of these names that are held, in no order.」
    fn held(&self, names: &[String]) -> Result<Vec<Document>> {
        #[derive(Deserialize)]
        struct Answer {
            found: Option<Document>,
        }
        let path = format!("{}/documents:batchGet", self.database);
        let answers: Vec<Answer> = self.post(&path, &json!({ "documents": names }))?;
        Ok(answers.into_iter().filter_map(|one| one.found).collect())
    }

    /// 「[Opus 5.6] The document of an attestation, and none for one that is not held.」
    fn document(&self, id: &str) -> Result<Option<Document>> {
        Ok(self.held(&[self.name(id)])?.pop())
    }

    /// 「[Opus 5.6] Up to `limit` of the namespace's documents in the filter's time, newest」
    /// 「[Opus 5.6] first, with only `select` of what they say when that is given.」
    fn documents(
        &self,
        filter: &QueryFilter,
        after: Option<&Read>,
        limit: usize,
        select: &[&str],
    ) -> Result<Vec<Document>> {
        #[derive(Deserialize)]
        struct Answer {
            document: Option<Document>,
        }
        let bound = |op: &str, at: i64| {
            json!({ "fieldFilter": {
                "field": { "fieldPath": "timestamp" },
                "op": op,
                "value": { "integerValue": at.to_string() },
            } })
        };
        let start = filter
            .time_start
            .map(|at| bound("GREATER_THAN_OR_EQUAL", at));
        let end = filter.time_end.map(|at| bound("LESS_THAN_OR_EQUAL", at));
        let bounds: Vec<Value> = start.into_iter().chain(end).collect();
        // 「[Opus 5.6] The name settles the order within one instant, so a page starts」
        // 「[Opus 5.6] where the one before it stopped.」
        let newest =
            |field: &str| json!({ "field": { "fieldPath": field }, "direction": "DESCENDING" });
        let mut query = serde_json::Map::from_iter([
            (
                "from".to_string(),
                json!([{ "collectionId": "attestations" }]),
            ),
            (
                "orderBy".to_string(),
                json!([newest("timestamp"), newest("__name__")]),
            ),
            ("limit".to_string(), json!(limit)),
        ]);
        if !bounds.is_empty() {
            let all = json!({ "compositeFilter": { "op": "AND", "filters": bounds } });
            query.insert("where".to_string(), all);
        }
        if let Some(read) = after {
            let from = json!({ "before": false, "values": [
                { "integerValue": read.timestamp.to_string() },
                { "referenceValue": self.name(&read.id) },
            ] });
            query.insert("startAt".to_string(), from);
        }
        if !select.is_empty() {
            let paths: Vec<Value> = select.iter().map(|f| json!({ "fieldPath": f })).collect();
            query.insert("select".to_string(), json!({ "fields": paths }));
        }
        let path = format!("{}:runQuery", self.namespace);
        let answers: Vec<Answer> = self.post(&path, &json!({ "structuredQuery": query }))?;
        Ok(answers.into_iter().filter_map(|one| one.document).collect())
    }

    /// 「[Opus 5.6] Every document of the namespace, a page at a time, saying only its id」
    /// 「[Opus 5.6] and how many pieces it is in.」
    fn each_page(&self, mut with: impl FnMut(&[Document]) -> Result<()>) -> Result<()> {
        let select = ["timestamp", "attestation.id", "attestation.pieces"];
        let mut after = None;
        loop {
            let page = self.documents(&QueryFilter::default(), after.as_ref(), PAGE, &select)?;
            with(&page)?;
            match page.last() {
                Some(last) if page.len() == PAGE => {
                    after = Some(Read {
                        timestamp: last.timestamp()?,
                        id: last.id()?,
                    });
                }
                _ => return Ok(()),
            }
        }
    }

    /// 「[Opus 5.6] The attestation a document is, its attributes fetched when they are in」
    /// 「[Opus 5.6] pieces.」
    fn attestation(&self, document: &Document) -> Result<Attestation> {
        let pieces = document.pieces()?;
        if pieces == 0 {
            return document.attestation(&document.attributes()?);
        }
        let names: Vec<String> = (0..pieces)
            .map(|n| piece_named(&document.name, n))
            .collect();
        let held = self.held(&names)?;
        let mut attributes = String::new();
        for name in names {
            let Some(one) = held.iter().find(|one| one.name == name) else {
                return Err(FirestoreError::NotAnAttestation {
                    document: name,
                    field: "text",
                });
            };
            attributes.push_str(one.piece()?);
        }
        document.attestation(&attributes)
    }

    /// 「[Opus 5.6] Part of the attestations matching the filter, newest first. A filter on」
    /// 「[Opus 5.6] anything but time reads every document of that time and keeps what」
    /// 「[Opus 5.6] matches.」
    pub fn page(&self, filter: &QueryFilter) -> StoreResult<Page> {
        if filter.keeps_none() {
            return Ok(Page {
                attestations: Vec::new(),
                next: None,
            });
        }
        let limit = if filter.keeps_all() {
            filter.limit.min(PAGE)
        } else {
            PAGE
        };
        self.page_of(filter, limit).map_err(backend)
    }

    fn page_of(&self, filter: &QueryFilter, limit: usize) -> Result<Page> {
        let documents = self.documents(filter, filter.after.as_ref(), limit, &[])?;
        let mut attestations = Vec::new();
        for document in &documents {
            let a = self.attestation(document)?;
            if filter.keeps(&a) {
                attestations.push(a);
            }
        }
        attestations.truncate(filter.limit);
        let next = match documents.last() {
            Some(last) if documents.len() == limit && attestations.len() < filter.limit => {
                Some(Read {
                    timestamp: last.timestamp()?,
                    id: last.id()?,
                })
            }
            _ => None,
        };
        Ok(Page { attestations, next })
    }

    /// 「[Opus 5.6] Writes all of these or none.」
    fn commit(&self, writes: &[Value]) -> Result<()> {
        let path = format!("{}/documents:commit", self.database);
        self.ask("POST", &path, &json!({ "writes": writes }).to_string())
            .map(|_written| ())
    }

    /// 「[Opus 5.6] Writes each of these on its own. One creating a document that is held」
    /// 「[Opus 5.6] leaves it as it is, and that is no refusal.」
    fn write_each(&self, writes: &[String], names: &[String]) -> Result<()> {
        #[derive(Deserialize)]
        struct Answer {
            #[serde(default)]
            status: Vec<Status>,
        }
        #[derive(Deserialize)]
        struct Status {
            #[serde(default)]
            code: i64,
            #[serde(default)]
            message: String,
        }
        if writes.is_empty() {
            return Ok(());
        }
        let path = format!("{}/documents:batchWrite", self.database);
        let body = format!("{{\"writes\":[{}]}}", writes.join(","));
        let answer: Answer = read(&path, self.ask("POST", &path, &body)?)?;
        if answer.status.len() != names.len() {
            return Err(FirestoreError::Unanswered {
                writes: names.len(),
                answered: answer.status.len(),
            });
        }
        let refused: Vec<Refusal> = answer
            .status
            .into_iter()
            .zip(names)
            .filter(|(status, _)| status.code != 0 && status.code != ALREADY_EXISTS)
            .map(|(status, name)| Refusal {
                document: name.clone(),
                code: status.code,
                message: status.message,
            })
            .collect();
        if refused.is_empty() {
            return Ok(());
        }
        Err(FirestoreError::Unwritten {
            writes: names.len(),
            refused,
        })
    }

    /// 「[Opus 5.6] Creates an attestation, and answers false for one that is held, which」
    /// 「[Opus 5.6] stays as it is. Pieces go first: the document is what says they are all」
    /// 「[Opus 5.6] there, so a create cut short leaves no attestation.」
    fn create(&self, a: &Attestation) -> Result<bool> {
        let name = self.name(&a.id);
        let json = attributes_json(a)?;
        let attributes = cut(&json);
        if let Attributes::Pieces(pieces) = &attributes {
            if !self.held(std::slice::from_ref(&name))?.is_empty() {
                return Ok(false);
            }
            for (n, one) in pieces.iter().enumerate() {
                self.commit(&[write_of(&piece_named(&name, n), &piece(one))])?;
            }
        }
        match self.commit(&[create_of(&name, &fields(a, &attributes))]) {
            Ok(()) => Ok(true),
            Err(e) if e.status().as_deref() == Some("ALREADY_EXISTS") => Ok(false),
            Err(e) => Err(e),
        }
    }

    /// 「[Opus 5.6] Write a batch the landing file sent. A row the record already holds is」
    /// 「[Opus 5.6] one a send cut short already wrote, so it is left as it is. The count」
    /// 「[Opus 5.6] is the rows of the batch the record now holds.」
    pub fn write_batch(&self, attestations: &[Attestation]) -> StoreResult<usize> {
        self.write_all(attestations).map_err(backend)?;
        Ok(attestations.len())
    }

    fn write_all(&self, attestations: &[Attestation]) -> Result<()> {
        let (mut writes, mut names, mut bytes) = (Vec::new(), Vec::new(), 0);
        // 「[Opus 5.6] One request names a document once.」
        let mut seen = HashSet::new();
        for a in attestations {
            if !seen.insert(&a.id) {
                continue;
            }
            let json = attributes_json(a)?;
            let attributes = cut(&json);
            if let Attributes::Pieces(_) = attributes {
                self.create(a)?;
                continue;
            }
            let name = self.name(&a.id);
            let write = create_of(&name, &fields(a, &attributes)).to_string();
            if names.len() == WRITES || bytes + write.len() > BYTES {
                self.write_each(&writes, &names)?;
                writes.clear();
                names.clear();
                bytes = 0;
            }
            bytes += write.len();
            writes.push(write);
            names.push(name);
        }
        self.write_each(&writes, &names)
    }

    /// 「[Opus 5.6] Replaces an attestation and its pieces, and answers false for one that」
    /// 「[Opus 5.6] is not held.」
    fn replace(&self, a: &Attestation) -> Result<bool> {
        let Some(was) = self.document(&a.id)? else {
            return Ok(false);
        };
        let json = attributes_json(a)?;
        let attributes = cut(&json);
        let mut writes = vec![write_of(&was.name, &fields(a, &attributes))];
        let mut now = 0;
        if let Attributes::Pieces(pieces) = &attributes {
            now = pieces.len();
            for (n, one) in pieces.iter().enumerate() {
                writes.push(write_of(&piece_named(&was.name, n), &piece(one)));
            }
        }
        for n in now..was.pieces()? {
            writes.push(json!({ "delete": piece_named(&was.name, n) }));
        }
        self.commit(&writes)?;
        Ok(true)
    }

    fn remove(&self, id: &str) -> Result<bool> {
        let Some(document) = self.document(id)? else {
            return Ok(false);
        };
        self.commit(&deletes(&document)?)?;
        Ok(true)
    }

    fn count_all(&self) -> Result<usize> {
        let path = format!("{}:runAggregationQuery", self.namespace);
        let answer: Value = self.post(
            &path,
            &json!({ "structuredAggregationQuery": {
                "structuredQuery": { "from": [{ "collectionId": "attestations" }] },
                "aggregations": [{ "alias": "held", "count": {} }],
            } }),
        )?;
        let said = answer
            .pointer("/0/result/aggregateFields/held/integerValue")
            .and_then(Value::as_str)
            .ok_or_else(|| FirestoreError::NotAnAttestation {
                document: self.namespace.clone(),
                field: "count",
            })?;
        said.parse().map_err(|source| FirestoreError::NotWhole {
            document: self.namespace.clone(),
            field: "count",
            said: said.to_string(),
            source,
        })
    }
}

impl AttestationStore for FirestoreStore {
    fn put(&mut self, attestation: Attestation) -> StoreResult<()> {
        attestation.writable()?;
        if self.create(&attestation).map_err(backend)? {
            return Ok(());
        }
        Err(StoreError::AlreadyExists(attestation.id))
    }

    fn get(&self, id: &str) -> StoreResult<Option<Attestation>> {
        let Some(document) = self.document(id).map_err(backend)? else {
            return Ok(None);
        };
        self.attestation(&document).map(Some).map_err(backend)
    }

    fn exists(&self, id: &str) -> StoreResult<bool> {
        Ok(self.document(id).map_err(backend)?.is_some())
    }

    fn delete(&mut self, id: &str) -> StoreResult<bool> {
        self.remove(id).map_err(backend)
    }

    fn update(&mut self, attestation: Attestation) -> StoreResult<()> {
        attestation.writable()?;
        if self.replace(&attestation).map_err(backend)? {
            return Ok(());
        }
        Err(StoreError::NotFound(attestation.id))
    }

    fn ids(&self) -> StoreResult<Vec<String>> {
        let mut ids = Vec::new();
        self.each_page(|page| {
            for document in page {
                ids.push(document.id()?);
            }
            Ok(())
        })
        .map_err(backend)?;
        Ok(ids)
    }

    fn count(&self) -> StoreResult<usize> {
        self.count_all().map_err(backend)
    }

    fn clear(&mut self) -> StoreResult<()> {
        self.each_page(|page| {
            let mut writes = Vec::new();
            for document in page {
                writes.extend(deletes(document)?);
            }
            for some in writes.chunks(WRITES) {
                self.commit(some)?;
            }
            Ok(())
        })
        .map_err(backend)
    }
}
