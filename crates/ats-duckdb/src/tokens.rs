//! Access token records for the parquet backend.
//!
//! One object per token under `<location>/access_tokens/`, rewritten on
//! change — the "small config" shape from ADR-024. Not Parquet, not a DuckDB
//! table: a token is a single small record that gets replaced when it changes,
//! which is the opposite of the append-only stream attestations use.
//!
//! Revocation is why the shape matters. A revoked token must be dead for
//! everyone, immediately and permanently. Rewriting the one object that holds
//! it means there is no earlier version left anywhere to be read back.
//!
//! The object is named by the token's SHA-256 hash because `Lookup` is by
//! hash — the hot path on every authenticated request resolves to one record
//! with nothing to scan. Only the hash is stored; the raw token is shown once
//! at creation and never persisted. A GITHUB token (ADR-043) is the exception:
//! the node spends it at GitHub, so its record holds the credential.

use std::collections::{HashMap, HashSet};

use serde::{Deserialize, Serialize};

use crate::error::{DuckdbError, Name, Object, Refusal, Result};
use crate::objects::{Asked, Objects};

/// Where a token may act.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(transparent)]
pub struct Namespaces(pub Vec<String>);

/// A stored access token. Mirrors `auth.TokenInfo` in `server/auth/tokens.go`
/// plus the hash, which never leaves this crate.
///
/// Timestamps are milliseconds since the Unix epoch, matching `Attestation`.
/// `expires_at` is optional only so a record written before a token had to say
/// when it ends still reads; such a token is not usable.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct TokenRecord {
    pub id: String,
    pub hash: String,
    pub label: String,
    /// The token's own `did:key`, derived from the seed the raw token is.
    #[serde(default)]
    pub did: String,
    /// The `root_identities` entry whose session minted this token.
    #[serde(default)]
    pub minted_by: String,

    /// Who that entry reaches (ADR-031), resolved when the token was minted.
    /// A route is a way in; this is the person the token speaks for.
    #[serde(default)]
    pub minted_by_user: String,

    /// What that person calls themselves, for reading in a list.
    #[serde(default)]
    pub minted_by_display_name: String,
    /// Which kind of token this is, chosen at minting.
    #[serde(default)]
    pub level: String,
    /// Where the token may act. Resolving the token discovers this, so the
    /// record does not live under the namespaces it names.
    #[serde(default)]
    pub namespaces: Namespaces,
    /// Where a client's codes are sent. A client's, and only a
    /// client's; empty on every other kind.
    #[serde(default)]
    pub return_address: String,
    /// The client this token was issued through. A refresh spent at the token
    /// endpoint is checked against it, so the record carries it or the two
    /// cannot be joined after a restart.
    #[serde(default)]
    pub client_did: String,
    /// The request it was issued under. Rotation names the request rather than
    /// the hash.
    #[serde(default)]
    pub request_id: String,
    /// What a client's connector is told on initialize (ADR-038). A client's,
    /// and only a client's; empty on every other kind.
    #[serde(default)]
    pub instructions: String,
    /// ROOT's client for the node's MCP server (ADR-038). A client's, and only
    /// a client's; false on every other kind.
    #[serde(default)]
    pub root: bool,
    /// Predicates this token may read. Empty is none, not all.
    #[serde(default)]
    pub scope_read: Vec<String>,
    /// Predicates this token may write. Empty is none, not all.
    #[serde(default)]
    pub scope_write: Vec<String>,
    pub created_at: i64,
    #[serde(default)]
    pub expires_at: Option<i64>,
    #[serde(default)]
    pub last_used_at: Option<i64>,
    #[serde(default)]
    pub revoked_at: Option<i64>,
    /// What a GITHUB token holds and no other kind does: the credential the
    /// node spends at GitHub (ADR-043). Never in a summary.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub github: Option<GitHubSecret>,
}

/// Mirrors `auth.GitHubSecret` in `server/auth/github_token.go`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct GitHubSecret {
    pub token: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub refresh: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub expires_at: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub refresh_expires_at: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub client: Option<String>,
    pub source: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub login: Option<String>,
}

impl TokenRecord {
    /// Whether this token authorizes a request made at `now_ms`.
    ///
    /// Revoked beats everything, then expiry. A token says when it ends, and
    /// one saying nothing is not usable: one that does not end says the
    /// node's NeverExpires (internal/access).
    pub fn is_usable(&self, now_ms: i64) -> bool {
        if self.revoked_at.is_some() {
            return false;
        }
        match self.expires_at {
            Some(expiry) => expiry > now_ms,
            None => false,
        }
    }
}

/// A token as callers outside this crate are allowed to see it: everything
/// except the hash.
///
/// Mirrors `auth.TokenInfo` (`server/auth/tokens.go:25`), which also has no
/// hash field. The hash is the only thing standing between the store and
/// anyone who reads a list response, so it stops here.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct TokenSummary {
    pub id: String,
    pub label: String,
    /// Safe to publish — a DID is a public key, and naming it is what lets a
    /// signature made by this token be traced back to it.
    pub did: String,
    pub minted_by: String,

    /// Who the token speaks for, resolved at minting rather than on use.
    #[serde(default)]
    pub minted_by_user: String,

    #[serde(default)]
    pub minted_by_display_name: String,

    /// Which kind of token this is, so a list can say which it is looking at.
    #[serde(default)]
    pub level: String,

    #[serde(default)]
    pub namespaces: Namespaces,
    /// Where a client's codes go. Public the way a door's origin is.
    #[serde(default)]
    pub return_address: String,
    /// The client this was issued through, and the request it was issued
    /// under. Both public the way a DID is.
    #[serde(default)]
    pub client_did: String,
    #[serde(default)]
    pub request_id: String,
    /// What a client's connector is told on initialize. Public the way a
    /// door's origin is.
    #[serde(default)]
    pub instructions: String,
    #[serde(default)]
    pub root: bool,
    pub scope_read: Vec<String>,
    pub scope_write: Vec<String>,
    pub created_at: i64,
    #[serde(default)]
    pub expires_at: Option<i64>,
    #[serde(default)]
    pub last_used_at: Option<i64>,
    #[serde(default)]
    pub revoked_at: Option<i64>,
}

/// A token as the refresh path asks after it: what it is, and whether it still
/// works. One answer, because "spent" and "never issued" are different facts
/// and a caller that cannot tell them apart cannot detect a stolen token.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct TokenStanding {
    pub token: TokenSummary,
    pub live: bool,
}

impl From<&TokenRecord> for TokenSummary {
    fn from(record: &TokenRecord) -> Self {
        Self {
            id: record.id.clone(),
            label: record.label.clone(),
            did: record.did.clone(),
            minted_by: record.minted_by.clone(),
            minted_by_user: record.minted_by_user.clone(),
            minted_by_display_name: record.minted_by_display_name.clone(),
            level: record.level.clone(),
            namespaces: record.namespaces.clone(),
            return_address: record.return_address.clone(),
            client_did: record.client_did.clone(),
            request_id: record.request_id.clone(),
            instructions: record.instructions.clone(),
            root: record.root,
            scope_read: record.scope_read.clone(),
            scope_write: record.scope_write.clone(),
            created_at: record.created_at,
            expires_at: record.expires_at,
            last_used_at: record.last_used_at,
            revoked_at: record.revoked_at,
        }
    }
}

/// Access tokens held at a storage location.
///
/// Every token is read into memory when the store opens and every change is
/// written through to its object before the call returns. Lookup is then a map
/// hit with no I/O, and the durable copy is never behind the in-memory one.
///
/// This is correct because a QNTX deployment is one node. ADR-024 permits
/// several nodes writing to the same location; if that ever happens, a second
/// node would keep honouring a token this one revoked, and the cache would
/// have to go.
pub struct TokenStore {
    location: String,
    prefix: String,
    objects: Objects,
    by_hash: HashMap<String, TokenRecord>,
}

/// A token as it sits in its object. The shape DuckDB wrote before objects
/// went out as requests, kept exactly, so every token already at a location
/// reads back: the namespaces ride as JSON text under `namespace`, and the
/// fields a later node added are absent or null on an older object.
#[derive(Serialize, Deserialize)]
struct TokenObject {
    id: String,
    hash: String,
    label: String,
    #[serde(default)]
    did: Option<String>,
    #[serde(default)]
    minted_by: Option<String>,
    #[serde(default)]
    namespace: Option<String>,
    #[serde(default)]
    scope_read: Vec<String>,
    #[serde(default)]
    scope_write: Vec<String>,
    created_at: i64,
    #[serde(default)]
    expires_at: Option<i64>,
    #[serde(default)]
    last_used_at: Option<i64>,
    #[serde(default)]
    revoked_at: Option<i64>,
    #[serde(default)]
    level: Option<String>,
    #[serde(default)]
    minted_by_user: Option<String>,
    #[serde(default)]
    minted_by_display_name: Option<String>,
    #[serde(default)]
    return_address: Option<String>,
    #[serde(default)]
    client_did: Option<String>,
    #[serde(default)]
    request_id: Option<String>,
    #[serde(default)]
    instructions: Option<String>,
    #[serde(default)]
    root: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    github: Option<GitHubSecret>,
}

impl From<&TokenRecord> for TokenObject {
    fn from(r: &TokenRecord) -> Self {
        Self {
            id: r.id.clone(),
            hash: r.hash.clone(),
            label: r.label.clone(),
            did: Some(r.did.clone()),
            minted_by: Some(r.minted_by.clone()),
            namespace: Some(scope_to_json(&r.namespaces.0)),
            scope_read: r.scope_read.clone(),
            scope_write: r.scope_write.clone(),
            created_at: r.created_at,
            expires_at: r.expires_at,
            last_used_at: r.last_used_at,
            revoked_at: r.revoked_at,
            level: Some(r.level.clone()),
            minted_by_user: Some(r.minted_by_user.clone()),
            minted_by_display_name: Some(r.minted_by_display_name.clone()),
            return_address: Some(r.return_address.clone()),
            client_did: Some(r.client_did.clone()),
            request_id: Some(r.request_id.clone()),
            instructions: Some(r.instructions.clone()),
            root: Some(r.root),
            github: r.github.clone(),
        }
    }
}

impl From<TokenObject> for TokenRecord {
    fn from(o: TokenObject) -> Self {
        Self {
            id: o.id,
            hash: o.hash,
            label: o.label,
            did: o.did.unwrap_or_default(),
            minted_by: o.minted_by.unwrap_or_default(),
            // A token minted before the node wrote down who minted it, or
            // before there were kinds, has no such field. Empty is devoid:
            // the token still says what it may do. Refusing here is a node
            // that will not start over a token it can read perfectly well.
            minted_by_user: o.minted_by_user.unwrap_or_default(),
            minted_by_display_name: o.minted_by_display_name.unwrap_or_default(),
            level: o.level.unwrap_or_default(),
            namespaces: Namespaces(scope_from_json(o.namespace.unwrap_or_default())),
            // Written before there were clients: no address, which is what
            // every kind but OAUTH has anyway.
            return_address: o.return_address.unwrap_or_default(),
            // Written before the flow issued anything: no client, no request.
            // Empty is devoid, and a token that names neither is simply not
            // one a refresh can be spent against.
            client_did: o.client_did.unwrap_or_default(),
            request_id: o.request_id.unwrap_or_default(),
            // Written before a client could guide its agent: no instructions.
            instructions: o.instructions.unwrap_or_default(),
            // Written before ROOT had a client of its own: not one.
            root: o.root.unwrap_or_default(),
            scope_read: o.scope_read,
            scope_write: o.scope_write,
            created_at: o.created_at,
            expires_at: o.expires_at,
            last_used_at: o.last_used_at,
            revoked_at: o.revoked_at,
            github: o.github,
        }
    }
}

impl TokenStore {
    /// Open the store at `location`, loading every token already there.
    pub fn open(location: impl Into<String>) -> Result<Self> {
        Self::open_skipping(location, &HashSet::new())
    }

    /// Open the store at `location`, leaving unread every token whose hash is
    /// in `skip`: the object is named by the hash, so a skipped token costs
    /// its line in the listing and no GET.
    pub fn open_skipping(location: impl Into<String>, skip: &HashSet<String>) -> Result<Self> {
        let location = location.into();
        if location.contains('\'') {
            return Err(DuckdbError::BadName {
                which: Name::Location,
                value: location,
                why: Refusal::CarriesAQuote,
            });
        }

        let mut store = Self {
            prefix: token_prefix(&location),
            objects: Objects::open(&location)?,
            location,
            by_hash: HashMap::new(),
        };
        store.load(skip)?;
        Ok(store)
    }

    /// The location URL this store was opened with.
    pub fn location(&self) -> &str {
        &self.location
    }

    /// The requests this store has made of its location since it opened.
    pub fn asked(&self) -> Vec<Asked> {
        self.objects.asked()
    }

    /// Store a token, replacing any record under the same hash.
    pub fn put(&mut self, record: TokenRecord) -> Result<()> {
        self.write_object(&record)?;
        self.by_hash.insert(record.hash.clone(), record);
        Ok(())
    }

    /// Whether the token with this hash authorizes a request at `now_ms`.
    /// Unknown hashes are not usable, so a deleted object fails closed.
    pub fn lookup(&self, hash: &str, now_ms: i64) -> bool {
        self.resolve(hash, now_ms).is_some()
    }

    /// The token this hash names, when it authorizes a request at `now_ms`.
    /// Carries the namespace, scope and minter the middleware routes on.
    pub fn resolve(&self, hash: &str, now_ms: i64) -> Option<&TokenRecord> {
        self.by_hash.get(hash).filter(|t| t.is_usable(now_ms))
    }

    /// The token this hash names whether or not it still works, with whether
    /// it does. Why `resolve` is not enough: ADR-040.
    pub fn standing(&self, hash: &str, now_ms: i64) -> Option<(&TokenRecord, bool)> {
        self.by_hash
            .get(hash)
            .map(|found| (found, found.is_usable(now_ms)))
    }

    /// Every token, revoked and expired ones included — the UI lists them so
    /// that a revoked token is visibly revoked rather than absent.
    /// Ordered by creation so runs are comparable.
    pub fn list(&self) -> Vec<TokenRecord> {
        let mut all: Vec<TokenRecord> = self.by_hash.values().cloned().collect();
        all.sort_by(|a, b| a.created_at.cmp(&b.created_at).then(a.id.cmp(&b.id)));
        all
    }

    /// The same list with the hashes stripped — what crosses the FFI boundary
    /// and reaches an API response.
    pub fn summaries(&self) -> Vec<TokenSummary> {
        self.list().iter().map(TokenSummary::from).collect()
    }

    /// Mark the token with this id revoked at `now_ms`. Returns whether a
    /// token was found. Revoking twice keeps the first timestamp — the moment
    /// it stopped working is the fact worth keeping.
    pub fn revoke(&mut self, id: &str, now_ms: i64) -> Result<bool> {
        self.amend(id, "revoke", |record| {
            if record.revoked_at.is_none() {
                record.revoked_at = Some(now_ms);
            }
        })
    }

    /// Lift a revocation, making the token usable again.
    ///
    /// Revocation is a switch rather than a one-way door: you kill a token,
    /// watch whether anything is still presenting it, and turn it back on if
    /// the answer is you. While revoked it is dead for everyone — enabling is
    /// a deliberate act by the owner, not a way back in for whoever held it.
    ///
    /// The revocation timestamp clears with it. That a token was ever revoked
    /// lives in the attempt record, not here, because this object only ever
    /// describes the token's state right now.
    pub fn enable(&mut self, id: &str) -> Result<bool> {
        self.amend(id, "enable", |record| {
            record.revoked_at = None;
        })
    }

    /// Replace what this token may read and write (TOKATTEST).
    ///
    /// Both lists are given together because they are one answer to what a
    /// token may touch — setting one and leaving the other is a state nobody
    /// asked for. Empty is none, as it is everywhere else here.
    pub fn set_scope(&mut self, id: &str, read: &[String], write: &[String]) -> Result<bool> {
        self.amend(id, "set scope", |record| {
            record.scope_read = read.to_vec();
            record.scope_write = write.to_vec();
        })
    }

    /// Apply a change to the token with this id and write it through.
    /// `operation` names the caller so a failure says which one lost the race.
    fn amend(
        &mut self,
        id: &str,
        operation: &str,
        change: impl FnOnce(&mut TokenRecord),
    ) -> Result<bool> {
        let hash = match self.by_hash.iter().find(|(_, t)| t.id == id) {
            Some((hash, _)) => hash.clone(),
            None => return Ok(false),
        };

        let current = self
            .by_hash
            .get(&hash)
            .ok_or_else(|| DuckdbError::TokenVanished {
                id: id.to_string(),
                operation: operation.to_string(),
            })?;

        // resolve() authenticates from by_hash, so changing it before the write
        // lands makes a failed revoke report failure and revoke anyway — and a
        // failed enable report failure and enable. Durable first, then in hand.
        let mut updated = current.clone();
        change(&mut updated);
        self.write_object(&updated)?;

        self.by_hash.insert(hash, updated);
        Ok(true)
    }

    /// Record that the token with this hash was used at `now_ms`.
    pub fn touch(&mut self, hash: &str, now_ms: i64) -> Result<bool> {
        let mut record = match self.by_hash.get(hash) {
            Some(record) => record.clone(),
            None => return Ok(false),
        };
        record.last_used_at = Some(now_ms);
        self.write_object(&record)?;

        self.by_hash.insert(hash.to_string(), record);
        Ok(true)
    }

    /// 「[Opus 5.5] Forget the token with this hash: its object is deleted and it is no」
    /// 「[Opus 5.5] longer held. A token past its expiry never works again, and enable」
    /// 「[Opus 5.5] does not extend an expiry, so its object is only what every open lists.」
    /// 「[Opus 5.5] A hash the open skipped is not held and its object is deleted all the」
    /// 「[Opus 5.5] same; an absent object is what this asks for.」
    ///
    /// "22,110 access tokens for 23 users"
    /// "WE DONT NEED TO KEEP SO MANY, NOT ALL ARE ALIVE"
    pub fn forget(&mut self, hash: &str) -> Result<bool> {
        let path = format!("{}/{}.json", self.prefix, hash);
        self.objects.delete(Object::Token, &path)?;
        self.by_hash.remove(hash);
        Ok(true)
    }

    /// Read every token object at the location: list the prefix, then fetch
    /// each object. A prefix holding nothing is a store that has never issued
    /// a token, which is empty and not broken. Any other failure is real and
    /// surfaces with what S3 said. A token whose hash is in `skip` is not
    /// fetched.
    fn load(&mut self, skip: &HashSet<String>) -> Result<()> {
        let wanted: Vec<String> = self
            .objects
            .list(Object::Tokens, &self.prefix)?
            .into_iter()
            .filter(|path| {
                path.rsplit('/')
                    .next()
                    .and_then(|name| name.strip_suffix(".json"))
                    .is_some_and(|hash| !skip.contains(hash))
            })
            .collect();
        let fetched = self.objects.get_all(Object::Token, &wanted)?;
        for (path, bytes) in wanted.into_iter().zip(fetched) {
            let Some(bytes) = bytes else {
                // Listed and then gone. This store is the only writer, so the
                // listing was stale; the next open sees the truth.
                continue;
            };
            let object: TokenObject =
                serde_json::from_slice(&bytes).map_err(|source| DuckdbError::NotJSON {
                    what: Object::Token,
                    path: path.clone(),
                    source,
                })?;
            let record = TokenRecord::from(object);
            self.by_hash.insert(record.hash.clone(), record);
        }
        Ok(())
    }

    /// Write one token to its own object, replacing what was there. One PUT,
    /// and S3's answer to it rides on the error whole.
    fn write_object(&self, record: &TokenRecord) -> Result<()> {
        let path = format!("{}/{}.json", self.prefix, record.hash);
        let body = serde_json::to_vec(&TokenObject::from(record)).map_err(|source| {
            DuckdbError::NotSerializable {
                what: Object::Token,
                id: record.id.clone(),
                source,
            }
        })?;
        self.objects.put(Object::Token, &path, body)
    }
}

/// A scope crosses SQL as JSON text. An unreadable one is an empty scope,
/// which grants nothing — the direction a corrupt record has to fail in.
fn scope_from_json(raw: String) -> Vec<String> {
    serde_json::from_str(&raw).unwrap_or_default()
}

fn scope_to_json(scope: &[String]) -> String {
    serde_json::to_string(scope).unwrap_or_else(|_| "[]".to_string())
}

/// Token objects sit beside `system/node_identity/`: storing them under the
/// namespace they authorize would make authentication enumerate namespaces,
/// because a bearer names none until it has been resolved.
fn token_prefix(location: &str) -> String {
    crate::namespace::prefix(location, crate::namespace::SYSTEM, "access_tokens")
}

#[cfg(test)]
mod tests {
    use super::*;

    fn record(id: &str, hash: &str) -> TokenRecord {
        TokenRecord {
            id: id.to_string(),
            hash: hash.to_string(),
            label: format!("token {id}"),
            did: format!("did:key:z{id}"),
            minted_by: "https://mastodon.example/@tim".to_string(),
            minted_by_user: "US-TIM-7K4M3B9X".to_string(),
            minted_by_display_name: "tim".to_string(),
            level: ATTESTOR.to_string(),
            namespaces: Namespaces(vec![NS.to_string()]),
            return_address: String::new(),
            client_did: String::new(),
            request_id: String::new(),
            instructions: String::new(),
            root: false,
            scope_read: vec!["reads".to_string()],
            scope_write: vec!["writes".to_string()],
            created_at: 1_700_000_000_000,
            expires_at: Some(NEVER_EXPIRES),
            last_used_at: None,
            revoked_at: None,
            github: None,
        }
    }

    const NS: &str = "did:key:ztestnamespace";

    /// internal/access NeverExpires: 9999-12-31T23:59:59Z.
    const NEVER_EXPIRES: i64 = 253_402_300_799_000;

    // "nil is nil"

    /// A token saying nothing of when it ends is not usable.
    #[test]
    fn a_token_saying_no_expiry_is_not_usable() {
        let mut r = record("n1", "hash-n1");
        r.expires_at = None;
        assert!(!r.is_usable(1_800_000_000_000));
    }

    /// A client's return address is where its codes go. One that only lived
    /// in memory is a client whose codes go nowhere after a restart.
    #[test]
    fn a_clients_return_address_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        let mut r = record("c1", "hash-c1");
        r.level = "OAUTH".to_string();
        r.return_address = "https://app.example/callback".to_string();
        s.put(r).unwrap();

        let reopened = store(&dir);
        let found = reopened.resolve("hash-c1", 1_700_000_001_000).unwrap();
        assert_eq!(found.return_address, "https://app.example/callback");
        assert_eq!(
            reopened.summaries()[0].return_address,
            "https://app.example/callback"
        );
    }

    /// 「[Opus 5.5] A forgotten token is gone from the next open, whether this open held」
    /// 「[Opus 5.5] it or skipped it.」
    #[test]
    fn a_forgotten_token_is_not_read_again() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("f1", "hash-f1")).unwrap();
        s.put(record("f2", "hash-f2")).unwrap();
        s.put(record("k1", "hash-k1")).unwrap();
        s.forget("hash-f1").unwrap();

        let skip: HashSet<String> = ["hash-f2".to_string()].into();
        let mut skipping =
            TokenStore::open_skipping(format!("file://{}", dir.path().display()), &skip).unwrap();
        skipping.forget("hash-f2").unwrap();

        let reopened = store(&dir);
        let held: Vec<String> = reopened.list().into_iter().map(|t| t.hash).collect();
        assert_eq!(held, vec!["hash-k1".to_string()]);
    }

    /// A namespace's GitHub token is spent at GitHub by the node (ADR-043).
    /// Lost on reopen, the node has no GitHub after every deploy.
    #[test]
    fn a_github_token_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        let mut r = record("gh1", "hash-gh1");
        r.level = "GITHUB".to_string();
        r.github = Some(GitHubSecret {
            token: "ghu_spend".to_string(),
            refresh: Some("ghr_refresh".to_string()),
            expires_at: Some(1_700_028_800_000),
            refresh_expires_at: None,
            client: Some("Iv23client".to_string()),
            source: "oauth".to_string(),
            login: Some("teranos".to_string()),
        });
        s.put(r.clone()).unwrap();

        let reopened = store(&dir);
        let found = reopened.resolve("hash-gh1", 1_700_000_001_000).unwrap();
        assert_eq!(found.github, r.github);
    }

    /// A refresh token names the client it was issued through and the request
    /// it was issued under. Both only ever live in the record: a refresh
    /// spent after a restart is checked against the client, and rotation
    /// arrives naming the request. Lost on reopen, every connection dies at
    /// the next deploy — and this node deploys on every push.
    #[test]
    fn what_a_refresh_was_issued_through_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        let mut r = record("rt1", "hash-rt1");
        r.level = "REFRESH".to_string();
        r.client_did = "did:key:zclient".to_string();
        r.request_id = "req-7".to_string();
        s.put(r).unwrap();

        let reopened = store(&dir);
        let found = reopened.resolve("hash-rt1", 1_700_000_001_000).unwrap();
        assert_eq!(found.client_did, "did:key:zclient");
        assert_eq!(found.request_id, "req-7");

        let summary = &reopened.summaries()[0];
        assert_eq!(summary.client_did, "did:key:zclient");
        assert_eq!(summary.request_id, "req-7");
    }

    /// A refresh token spent twice is not a refresh token nobody issued: the
    /// first revokes everything it led to, the second is a stranger. resolve
    /// answers false to both, so standing is what tells them apart.
    #[test]
    fn standing_tells_a_spent_token_from_one_never_issued() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("rt1", "hash-rt1")).unwrap();

        let (_, live) = s.standing("hash-rt1", 1_700_000_001_000).unwrap();
        assert!(live);

        s.revoke("rt1", 1_700_000_002_000).unwrap();
        let (found, live) = s.standing("hash-rt1", 1_700_000_003_000).unwrap();
        assert!(!live, "a revoked token still reads as live");
        assert_eq!(found.id, "rt1", "the spent token is still named");
        assert!(s.resolve("hash-rt1", 1_700_000_003_000).is_none());

        assert!(
            s.standing("never-issued", 1_700_000_003_000).is_none(),
            "a token nobody issued reads as one that was spent"
        );
    }

    /// A kind, to show one reaching the object and coming back. This crate
    /// carries the level and never reads it: what a kind means lives in
    /// `server/auth/admission.go`.
    const ATTESTOR: &str = "ATTESTOR";

    fn store(dir: &tempfile::TempDir) -> TokenStore {
        TokenStore::open(format!("file://{}", dir.path().display())).unwrap()
    }

    // Resolution happens before a namespace is known, so the objects sit in
    // system and the record carries the namespace it authorizes.
    #[test]
    fn tokens_land_in_the_system_namespace() {
        let dir = tempfile::tempdir().expect("tempdir");
        let mut store = self::store(&dir);
        store.put(record("id", "hash")).expect("put");

        assert!(dir.path().join("system").join("access_tokens").exists());
        assert!(!dir.path().join(NS).exists());
    }

    // A skipped token is left unread, and its object stays for an open that
    // skips nothing: a host that lost its db takes every token back in.
    #[test]
    fn a_skipped_token_is_not_read_and_the_rest_are() {
        let dir = tempfile::tempdir().unwrap();
        let mut writer = self::store(&dir);
        writer.put(record("AT-SPENT", "spenthash")).expect("put");
        writer.put(record("AT-LIVE", "livehash")).expect("put");

        let skip = HashSet::from(["spenthash".to_string()]);
        let opened =
            TokenStore::open_skipping(format!("file://{}", dir.path().display()), &skip).unwrap();

        let held: Vec<String> = opened.list().into_iter().map(|t| t.id).collect();
        assert_eq!(held, vec!["AT-LIVE".to_string()]);
        assert_eq!(
            self::store(&dir).list().len(),
            2,
            "nothing skipped reads every token"
        );
    }

    // A token object written before the node recorded who minted it, and
    // before a token had a kind, is still a token. The columns come back Null
    // and the node has to start on them: refusing here is a node that will not
    // boot over records it can read perfectly well, and every restart reads
    // the same object and dies the same way.
    #[test]
    fn a_token_object_missing_the_later_fields_still_loads() {
        let dir = tempfile::tempdir().unwrap();
        let mut writer = self::store(&dir);
        writer.put(record("AT-OLD", "oldhash")).expect("put");

        // Take the three keys back off the object, which is what one written
        // before they existed looks like. Doing it this way rather than by
        // hand keeps the rest of the object exactly as this crate writes it.
        let path = dir
            .path()
            .join("system")
            .join("access_tokens")
            .join("oldhash.json");
        let raw = std::fs::read_to_string(&path).unwrap();
        let mut object: serde_json::Value = serde_json::from_str(&raw).unwrap();
        let fields = object.as_object_mut().unwrap();
        fields.remove("minted_by_user");
        fields.remove("minted_by_display_name");
        fields.remove("level");
        std::fs::write(&path, serde_json::to_string(&object).unwrap()).unwrap();

        let store = self::store(&dir);
        let found = store
            .resolve("oldhash", 1_700_000_000_001)
            .expect("the old token did not load");

        assert_eq!(found.id, "AT-OLD");
        assert_eq!(found.scope_read, vec!["reads".to_string()]);
        // Empty is devoid. The token says what it may do and says nothing
        // about the person, because nothing about the person was written.
        assert_eq!(found.minted_by_user, "");
        assert_eq!(found.minted_by_display_name, "");
        assert_eq!(found.level, "");
    }

    // A token that resolves to nothing but true tells the middleware which
    // namespace to route to and which predicates to allow — nothing at all.
    #[test]
    fn resolving_carries_the_namespace_and_scope() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        let found = store(&dir)
            .resolve("hash-1", 1_700_000_001_000)
            .cloned()
            .expect("token resolves");
        assert_eq!(found.namespaces.0, vec![NS.to_string()]);
        assert_eq!(found.minted_by, "https://mastodon.example/@tim");
        assert_eq!(found.did, "did:key:zt1");
        assert_eq!(found.scope_read, vec!["reads".to_string()]);
        assert_eq!(found.scope_write, vec!["writes".to_string()]);
    }

    // A revoked token resolves to nothing, so scope cannot be read off it.
    #[test]
    fn a_revoked_token_resolves_to_nothing() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();

        assert!(s.resolve("hash-1", 1_700_000_003_000).is_none());
    }

    // An empty scope grants nothing. A token issued without one must not read
    // as unrestricted, which is the direction this has to fail in.
    #[test]
    fn an_absent_scope_survives_as_empty() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        let mut r = record("t1", "hash-1");
        r.scope_read = vec![];
        r.scope_write = vec![];
        s.put(r).unwrap();

        let found = store(&dir)
            .resolve("hash-1", 1_700_000_001_000)
            .cloned()
            .unwrap();
        assert!(found.scope_read.is_empty());
        assert!(found.scope_write.is_empty());
    }

    /// A token that survives nothing is a credential that stops working at the
    /// next restart.
    #[test]
    fn token_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        let reopened = store(&dir);
        assert!(reopened.lookup("hash-1", 1_700_000_001_000));
    }

    /// Which kind a token is decides what it may do, so a kind that does not
    /// reach the object is a token that comes back as something else.
    #[test]
    fn the_kind_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        let reopened = store(&dir);
        let found = reopened.resolve("hash-1", 1_700_000_001_000).unwrap();
        assert_eq!(found.level, ATTESTOR);
        // These two went the same way: written into the record, never into the
        // object, and read back empty on every restart.
        assert_eq!(found.minted_by_user, "US-TIM-7K4M3B9X");
        assert_eq!(found.minted_by_display_name, "tim");
    }

    /// A store that cannot be read must not answer the same as one holding no
    /// tokens — that makes every token stop working with nothing saying why.
    #[test]
    fn an_unreadable_location_is_an_error_not_an_empty_store() {
        assert!(TokenStore::open("s3://qntx-no-such-bucket-here/attestations").is_err());
    }

    /// The requirement in one test: revoke it and it is dead, including after
    /// a restart. Nothing may read back a pre-revoke version.
    #[test]
    fn revoked_token_stays_dead_across_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        assert!(s.revoke("t1", 1_700_000_002_000).unwrap());
        assert!(!s.lookup("hash-1", 1_700_000_003_000));

        let reopened = store(&dir);
        assert!(!reopened.lookup("hash-1", 1_700_000_003_000));
    }

    /// resolve() authenticates from memory, so a write that fails must leave
    /// memory alone. Otherwise revoke answers "failed" and revokes anyway.
    #[test]
    fn a_failed_write_changes_nothing() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        assert!(s.lookup("hash-1", 1_700_000_001_000));

        // A file where the prefix directory belongs: create_dir_all cannot make
        // it and COPY cannot write under it, which is a park gone read-only.
        std::fs::remove_dir_all(&s.prefix).unwrap();
        std::fs::write(&s.prefix, b"not a directory").unwrap();

        assert!(s.revoke("t1", 1_700_000_002_000).is_err());
        assert!(
            s.lookup("hash-1", 1_700_000_003_000),
            "the revoke failed and revoked it anyway"
        );
    }

    /// The mirror: an enable that could not be written must not enable.
    #[test]
    fn a_failed_enable_leaves_it_revoked() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();

        std::fs::remove_dir_all(&s.prefix).unwrap();
        std::fs::write(&s.prefix, b"not a directory").unwrap();

        assert!(s.enable("t1").is_err());
        assert!(
            !s.lookup("hash-1", 1_700_000_003_000),
            "the enable failed and enabled it anyway"
        );
    }

    /// Revoking one token must not touch another.
    #[test]
    fn revoke_hits_only_its_own_token() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.put(record("t2", "hash-2")).unwrap();

        s.revoke("t1", 1_700_000_002_000).unwrap();

        assert!(!s.lookup("hash-1", 1_700_000_003_000));
        assert!(s.lookup("hash-2", 1_700_000_003_000));
    }

    /// The first revocation is when it stopped working; a second call must not
    /// move that moment.
    #[test]
    fn revoking_twice_keeps_the_first_moment() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        s.revoke("t1", 1_700_000_002_000).unwrap();
        s.revoke("t1", 1_700_000_009_000).unwrap();

        let revoked_at = store(&dir).list()[0].revoked_at;
        assert_eq!(revoked_at, Some(1_700_000_002_000));
    }

    /// The hash is the only thing between the store and anyone who reads a
    /// list response. It must not survive serialization at the boundary.
    #[test]
    fn summaries_carry_no_hash() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        let json = serde_json::to_string(&s.summaries()).unwrap();
        assert!(!json.contains("hash-1"), "hash leaked into {json}");
        assert!(json.contains("t1"), "id missing from {json}");
    }

    /// A summary still says everything the UI draws, revocation included.
    #[test]
    fn summaries_keep_revocation_state() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();

        let summaries = s.summaries();
        assert_eq!(summaries.len(), 1);
        assert_eq!(summaries[0].revoked_at, Some(1_700_000_002_000));
        assert_eq!(summaries[0].label, "token t1");
    }

    #[test]
    fn revoke_reports_unknown_id() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        assert!(!s.revoke("nobody", 1_700_000_002_000).unwrap());
    }

    /// Revocation is a switch. Kill a token, watch who is still presenting it,
    /// turn it back on if that was you.
    #[test]
    fn enabling_brings_a_revoked_token_back() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();
        assert!(!s.lookup("hash-1", 1_700_000_003_000));

        assert!(s.enable("t1").unwrap());
        assert!(s.lookup("hash-1", 1_700_000_003_000));
    }

    /// TOKATTEST: what a token may touch is changed on the token it already is,
    /// rather than by minting a second one and retiring the first.
    #[test]
    fn scope_is_changed_on_the_token_that_holds_it() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        assert!(s
            .set_scope("t1", &["deploy".to_string()], &["deploy".to_string()])
            .unwrap());

        let resolved = s.resolve("hash-1", 1_700_000_003_000).unwrap();
        assert_eq!(resolved.scope_read, vec!["deploy".to_string()]);
        assert_eq!(resolved.scope_write, vec!["deploy".to_string()]);
    }

    /// A scope that only lived in memory is a permission a restart hands back.
    #[test]
    fn a_changed_scope_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.set_scope("t1", &["deploy".to_string()], &[]).unwrap();

        let reopened = store(&dir);
        let resolved = reopened.resolve("hash-1", 1_700_000_003_000).unwrap();
        assert_eq!(resolved.scope_read, vec!["deploy".to_string()]);
        assert!(resolved.scope_write.is_empty());
    }

    /// Naming no token changed nothing, and saying otherwise is a permission
    /// the caller believes they set.
    #[test]
    fn set_scope_reports_unknown_id() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        assert!(!s.set_scope("nobody", &["deploy".to_string()], &[]).unwrap());
    }

    /// Enabling has to reach the object, or a restart resurrects the
    /// revocation the owner deliberately lifted.
    #[test]
    fn enabling_survives_reopen() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();
        s.enable("t1").unwrap();

        assert!(store(&dir).lookup("hash-1", 1_700_000_003_000));
    }

    /// An expired token is expired whatever its revocation state — enabling
    /// lifts a revocation, it does not extend a lifetime.
    #[test]
    fn enabling_does_not_extend_an_expiry() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        let mut r = record("t1", "hash-1");
        r.expires_at = Some(1_700_000_005_000);
        s.put(r).unwrap();

        s.revoke("t1", 1_700_000_002_000).unwrap();
        s.enable("t1").unwrap();

        assert!(s.lookup("hash-1", 1_700_000_004_999));
        assert!(!s.lookup("hash-1", 1_700_000_006_000));
    }

    /// Enabling one token must not touch another.
    #[test]
    fn enable_hits_only_its_own_token() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.put(record("t2", "hash-2")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();
        s.revoke("t2", 1_700_000_002_000).unwrap();

        s.enable("t1").unwrap();

        assert!(s.lookup("hash-1", 1_700_000_003_000));
        assert!(!s.lookup("hash-2", 1_700_000_003_000));
    }

    #[test]
    fn enable_reports_unknown_id() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        assert!(!s.enable("nobody").unwrap());
    }

    /// Enabling a token that was never revoked changes nothing.
    #[test]
    fn enabling_a_live_token_is_harmless() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        assert!(s.enable("t1").unwrap());
        assert!(s.lookup("hash-1", 1_700_000_003_000));
        assert_eq!(store(&dir).list()[0].revoked_at, None);
    }

    /// A token that does not end says NeverExpires, and one saying nothing is
    /// not looked up as live.
    #[test]
    fn a_token_that_never_ends_says_so() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        assert!(s.lookup("hash-1", NEVER_EXPIRES - 1));
        let mut silent = record("t2", "hash-2");
        silent.expires_at = None;
        s.put(silent).unwrap();
        assert!(!s.lookup("hash-2", 1_700_000_000_000));
    }

    #[test]
    fn expired_token_is_not_usable() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        let mut r = record("t1", "hash-1");
        r.expires_at = Some(1_700_000_005_000);
        s.put(r).unwrap();

        assert!(s.lookup("hash-1", 1_700_000_004_999));
        assert!(!s.lookup("hash-1", 1_700_000_005_000));
    }

    /// An unknown hash fails closed.
    #[test]
    fn unknown_hash_is_not_usable() {
        let dir = tempfile::tempdir().unwrap();
        let s = store(&dir);
        assert!(!s.lookup("never-issued", 1_700_000_000_000));
    }

    /// A revoked token stays on the list. The UI shows it revoked rather than
    /// gone, which is what makes the red X mean something afterwards.
    #[test]
    fn list_keeps_revoked_tokens() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();
        s.revoke("t1", 1_700_000_002_000).unwrap();

        let listed = s.list();
        assert_eq!(listed.len(), 1);
        assert_eq!(listed[0].revoked_at, Some(1_700_000_002_000));
    }

    #[test]
    fn touch_records_use_durably() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = store(&dir);
        s.put(record("t1", "hash-1")).unwrap();

        assert!(s.touch("hash-1", 1_700_000_004_000).unwrap());
        assert_eq!(store(&dir).list()[0].last_used_at, Some(1_700_000_004_000));
    }

    /// A location that never issued a token is empty, not an error.
    #[test]
    fn opening_an_untouched_location_is_empty() {
        let dir = tempfile::tempdir().unwrap();
        assert!(store(&dir).list().is_empty());
    }

    /// A path is interpolated into SQL, so a quote in the location would end
    /// the string literal early. Refuse rather than build the statement.
    #[test]
    fn quoted_location_is_refused() {
        match TokenStore::open("file:///tmp/it's-here") {
            Err(DuckdbError::BadName {
                which: Name::Location,
                why: Refusal::CarriesAQuote,
                ..
            }) => {}
            Err(other) => panic!("expected a rejection, got {other:?}"),
            Ok(store) => panic!("opened a quoted location at {}", store.location()),
        }
    }

    /// Tokens live under their namespace, and `file://` is stripped because
    /// DuckDB wants a bare path for local files.
    #[test]
    fn prefix_is_access_tokens_under_system() {
        assert_eq!(
            token_prefix("file:///var/lib/qntx/parquet"),
            "/var/lib/qntx/parquet/system/access_tokens"
        );
        assert_eq!(
            token_prefix("s3://bucket/prefix"),
            "s3://bucket/prefix/system/access_tokens"
        );
        assert_eq!(
            token_prefix("s3://bucket/prefix/"),
            "s3://bucket/prefix/system/access_tokens"
        );
    }

    /// An s3 location has to load httpfs and register the credential-chain
    /// secret, or every read signs with empty credentials and gets a 403.
    #[test]
    fn remote_locations_set_up_httpfs() {
        let sql = crate::remote_setup_sql("s3://bucket/prefix").expect("s3 needs setup");
        assert!(sql.contains("LOAD httpfs;"), "no httpfs in {sql}");
        assert!(sql.contains("LOAD aws;"), "no aws in {sql}");
        assert!(sql.contains("credential_chain"), "no secret in {sql}");

        assert!(crate::remote_setup_sql("file:///tmp/x").is_none());
    }
}
