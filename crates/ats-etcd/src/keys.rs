//! 「[Opus 5.5] Keys under one prefix in etcd, set whole: what the node holds as a
//! 「[Opus 5.5] map is kept there key by key, so a reader watches the prefix and has it」
//! 「[Opus 5.5] as the node does.」
//! 「[Opus 5.6] Whoever puts a key says how long it stays (Stays).」

// "our gap is kv"

use std::collections::BTreeMap;
use std::sync::Mutex;

use etcd_client::{
    Client, Compare, CompareOp, ConnectOptions, GetOptions, KeyValue, PutOptions, Txn, TxnOp,
    TxnOpResponse,
};
use tokio::runtime::Runtime;

use crate::error::{EtcdError, Result};
use crate::{after, once_more};

/// 「[Opus 5.5] How long open waits for etcd to answer, as the window does.」
pub(crate) const OPEN_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(5);

/// 「[Opus 5.5] How many names one page of names holds: names alone, far under 4 MiB.」
const NAMES_PAGE: i64 = 1000;

// "regardless of policy, we are being terribly inefficient"
//
/// 「[Opus 5.6] How many keys one page holds when their values come with them: fewer, so the page」
/// 「[Opus 5.6] that turns out too large was not much to ask for.」
const VALUES_PAGE: i64 = 128;

/// 「[Opus 5.6] How many keys one transaction reads: what etcd takes in one, --max-txn-ops.」
const READ_AT_ONCE: usize = 128;

/// 「[Opus 5.5] gRPC's OUT_OF_RANGE, what an answer past the decoding limit is said as.
/// etcd-client's tonic is not the workspace's, so the code is named by its number.」
const GRPC_OUT_OF_RANGE: i32 = 11;

/// 「[Opus 5.5] A prefix starts and ends at `/`, so no prefix is the start of another
/// 「[Opus 5.5] key's name that is not under it.」」
fn fits(prefix: &str) -> bool {
    prefix.len() > 2 && prefix.starts_with('/') && prefix.ends_with('/')
}

// "can't and etcd key's be made to evict in like an hour after it's key is set to certain value"
// "and/or also evict if it's key value hasn't been changed since like three hours?"
// "if we want to keep things longer that is an intentional act, not something the system should decide to just linger on."
// "but since when do we think it's okay to just trust callers with this?"
// "then we need to fix it on all caller"
//
/// 「[Opus 5.6] How long what is put stays. etcd has no setting for it and keeps what nobody gave an」
/// 「[Opus 5.6] end, so a put here takes one of these, and there is none to leave out.」
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Stays {
    /// 「[Opus 5.6] Seconds after the put that etcd itself deletes it, unless it is put again before.」
    For(i64),
    /// 「[Opus 5.6] Until something deletes it: said on purpose, where it is put.」
    UntilTakenOut,
}

pub struct EtcdKeys {
    runtime: Runtime,
    /// The client, and the token it signed in with, held until etcd forgets the
    /// token and it is signed in again as `user`: q stopped reading who holds a
    /// name when its token went unused past etcd's --auth-token-ttl.
    client: Mutex<Client>,
    endpoint: String,
    user: Option<(String, String)>,
    prefix: String,
}

/// 「[Opus 5.6] How etcd is asked: each request is given up on after `OPEN_TIMEOUT`.」
pub(crate) fn asking() -> ConnectOptions {
    ConnectOptions::new()
        .with_connect_timeout(OPEN_TIMEOUT)
        .with_timeout(OPEN_TIMEOUT)
}

/// A client of the etcd at `endpoint`, signed in as `user` where etcd
/// authenticates anyone, and as nobody where it does not yet.
pub(crate) fn connect(
    runtime: &Runtime,
    endpoint: &str,
    options: &ConnectOptions,
    user: Option<(&str, &str)>,
) -> Result<Client> {
    runtime.block_on(connected(endpoint, options, user))
}

pub(crate) async fn connected(
    endpoint: &str,
    options: &ConnectOptions,
    user: Option<(&str, &str)>,
) -> Result<Client> {
    let answered = async {
        let asked = match user {
            Some((name, password)) => {
                match Client::connect([endpoint], Some(options.clone().with_user(name, password)))
                    .await
                {
                    Err(e) if e.to_string().contains("authentication is not enabled") => {
                        Client::connect([endpoint], Some(options.clone())).await
                    }
                    connected => connected,
                }
            }
            None => Client::connect([endpoint], Some(options.clone())).await,
        };
        let mut client = asked?;
        client.status().await?;
        Ok::<Client, etcd_client::Error>(client)
    };
    answered.await.map_err(|source| EtcdError::Connect {
        endpoint: endpoint.to_string(),
        source,
    })
}

/// 「[Opus 5.6] The lease what stays so long is put under, or none.」
async fn leased(
    client: &mut Client,
    stays: Stays,
) -> std::result::Result<Option<i64>, etcd_client::Error> {
    match stays {
        Stays::For(seconds) => Ok(Some(client.lease_grant(seconds, None).await?.id())),
        Stays::UntilTakenOut => Ok(None),
    }
}

impl EtcdKeys {
    /// 「[Opus 5.5] Connect to the etcd at `endpoint`, for the keys under `prefix`.」
    pub fn open(endpoint: &str, prefix: &str) -> Result<Self> {
        Self::open_as(endpoint, prefix, None)
    }

    // "names and collections and just smaller things, messages say's status"
    //
    /// 「[Opus 5.5] Connect as `user` and its password, whose role reaches only the keys」
    /// 「[Opus 5.5] the node keeps. An etcd that authenticates nobody yet is asked as nobody,」
    /// 「[Opus 5.5] so each node is given its user before authentication is enabled.」
    pub fn open_as(endpoint: &str, prefix: &str, user: Option<(&str, &str)>) -> Result<Self> {
        if !fits(prefix) {
            return Err(EtcdError::BadPrefix {
                value: prefix.to_string(),
            });
        }
        let runtime = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .map_err(EtcdError::Runtime)?;
        let client = connect(&runtime, endpoint, &asking(), user)?;
        Ok(Self {
            runtime,
            client: Mutex::new(client),
            endpoint: endpoint.to_string(),
            user: user.map(|(name, password)| (name.to_string(), password.to_string())),
            prefix: prefix.to_string(),
        })
    }

    /// The client as it is now.
    fn client(&self) -> Client {
        self.client
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone()
    }

    /// What `once` answers, asked again once signed in afresh where etcd forgot
    /// the token it was asked with. A request etcd refuses for its token is
    /// refused before anything in it is done, so asking it again does it once.
    fn asked<T>(&self, once: impl Fn() -> Result<T>) -> Result<T> {
        match once() {
            Err(stale) if stale.stale_token() => {
                let user = self
                    .user
                    .as_ref()
                    .map(|(name, password)| (name.as_str(), password.as_str()));
                let signed_in = connect(&self.runtime, &self.endpoint, &asking(), user);
                let answered = signed_in.and_then(|fresh| {
                    *self
                        .client
                        .lock()
                        .unwrap_or_else(std::sync::PoisonError::into_inner) = fresh;
                    once()
                });
                after(&self.prefix, stale, answered)
            }
            answered => answered,
        }
    }

    /// 「[Opus 5.5] The names under the prefix, read without their values and a page at
    /// 「[Opus 5.5] a time: one answer holding every value passed gRPC's 4 MiB, and then」
    /// 「[Opus 5.5] nothing under the prefix could be set or deleted (CodeRabbit on #1768).」」
    pub fn names(&self) -> Result<Vec<String>> {
        self.asked(|| self.names_once())
    }

    fn names_once(&self) -> Result<Vec<String>> {
        let under = self.under(NAMES_PAGE, GetOptions::with_keys_only)?;
        Ok(under.iter().filter_map(|kv| self.name_of(kv)).collect())
    }

    /// 「[Opus 5.6] The name a key goes by under the prefix.」
    fn name_of(&self, kv: &KeyValue) -> Option<String> {
        kv.key()
            .strip_prefix(self.prefix.as_bytes())
            .map(|name| String::from_utf8_lossy(name).into_owned())
    }

    /// 「[Opus 5.6] Every key under the prefix, `page` of them to a request, each request as `of` has it.」
    fn under(&self, mut page: i64, of: impl Fn(GetOptions) -> GetOptions) -> Result<Vec<KeyValue>> {
        let client = self.client();
        let mut from = self.prefix.clone().into_bytes();
        let mut end = from.clone();
        if let Some(last) = end.last_mut() {
            *last += 1;
        }
        self.runtime.block_on(async {
            let mut under = Vec::new();
            loop {
                let (got, _) = once_more(&self.prefix, || {
                    let mut client = client.clone();
                    let from = from.clone();
                    let options = of(GetOptions::new().with_range(end.clone()).with_limit(page));
                    async move { fitting(client.get(from, Some(options)).await, page > 1) }
                })
                .await?;
                // 「[Opus 5.5] A page is a count, and names can be long: an answer past what
                // 「[Opus 5.6] gRPC decodes is asked again with half the page, down to one name, which」
                // always fits under etcd's own request limit (CodeRabbit on #1768).」
                let Some(mut got) = got else {
                    page /= 2;
                    continue;
                };
                let more = got.more();
                under.append(&mut got.take_kvs());
                let Some(last) = under.last().filter(|_| more) else {
                    break;
                };
                from = last.key().to_vec();
                from.push(0);
            }
            Ok(under)
        })
    }

    /// 「[Opus 5.5] One name's value; None when the prefix does not hold it.」
    pub fn value(&self, name: &str) -> Result<Option<Vec<u8>>> {
        let key = format!("{}{name}", self.prefix);
        self.asked(|| {
            let client = self.client();
            self.runtime.block_on(async {
                let (got, _) = once_more(&key, || {
                    let mut client = client.clone();
                    let key = key.clone();
                    async move { client.get(key, None).await }
                })
                .await?;
                Ok(got.kvs().first().map(|kv| kv.value().to_vec()))
            })
        })
    }

    /// 「[Opus 5.6] What the prefix holds, each key by its name under the prefix. Names and values come」
    /// 「[Opus 5.6] in one request: read a value at a time, /cluster/ was 17 of the 27 requests a node」
    /// 「[Opus 5.6] made every ten seconds, and etcd's leader asks every member before it answers one.」
    pub fn held(&self) -> Result<BTreeMap<String, Vec<u8>>> {
        self.asked(|| {
            Ok(self
                .under(VALUES_PAGE, |options| options)?
                .into_iter()
                .filter_map(|kv| Some((self.name_of(&kv)?, kv.into_key_value().1)))
                .collect())
        })
    }

    /// 「[Opus 5.5] The revision a key was last put at; None when the prefix does not hold it.」
    pub fn revision_of(&self, name: &str) -> Result<Option<i64>> {
        let key = format!("{}{name}", self.prefix);
        self.asked(|| {
            let mut client = self.client();
            let key = key.clone();
            self.runtime.block_on(async {
                let got = client.get(key, None).await?;
                Ok(got.kvs().first().map(|kv| kv.mod_revision()))
            })
        })
    }

    /// 「[Opus 5.5] The prefix holds `whole` from here on: a key whose value changed or
    /// 「[Opus 5.5] that is new is put, one that is not in it is deleted, and one that holds」
    /// 「[Opus 5.5] the same is left, so a watcher is told only what changed. Each is its own」
    /// 「[Opus 5.5] request: etcd refuses a request over its --max-request-bytes, and a key's」
    /// 「[Opus 5.5] value alone is held under that by its writer.」」
    pub fn set(&mut self, whole: &BTreeMap<String, Vec<u8>>, stays: Stays) -> Result<()> {
        let names = self.names()?;
        let prefix = self.prefix.clone();
        // 「[Opus 5.5] A put and a delete of a key are each asked once more when they fail:
        // asked twice, each leaves the key as it was asked to.」
        for (name, value) in whole {
            if names.contains(name) && self.value(name)?.as_ref() == Some(value) {
                continue;
            }
            let key = format!("{prefix}{name}");
            self.asked(|| {
                let client = self.client();
                self.runtime
                    .block_on(once_more(&key, || {
                        let mut client = client.clone();
                        let (key, value) = (key.clone(), value.clone());
                        async move {
                            let under = leased(&mut client, stays).await?;
                            client
                                .put(key, value, under.map(|id| PutOptions::new().with_lease(id)))
                                .await
                        }
                    }))
                    .map(|_| ())
            })?;
        }
        for name in &names {
            if !whole.contains_key(name) {
                let key = format!("{prefix}{name}");
                self.asked(|| {
                    let client = self.client();
                    self.runtime
                        .block_on(once_more(&key, || {
                            let mut client = client.clone();
                            let key = key.clone();
                            async move { client.delete(key, None).await }
                        }))
                        .map(|_| ())
                })?;
            }
        }
        Ok(())
    }

    // "LAYE OWNS IDENTITY"
    //
    // 「[Opus 5.5] read and swap take whole keys, each starting at `/`, and not names under
    // 「[Opus 5.5] the prefix: a name is taken under /names/ and /named/ at once, in one」
    // 「[Opus 5.5] transaction, as laye takes it (laye-front names.rs).」」

    /// 「[Opus 5.5] Each key's value and the revision it was last put at; a key etcd does
    /// 「[Opus 5.5] not hold is left out.」」
    pub fn read(&self, keys: &[String]) -> Result<BTreeMap<String, (Vec<u8>, i64)>> {
        for key in keys {
            whole(key)?;
        }
        self.asked(|| {
            let client = self.client();
            self.runtime.block_on(async {
                let mut read = BTreeMap::new();
                let (mut left, mut at_once) = (keys, READ_AT_ONCE);
                while !left.is_empty() {
                    let (these, after) = left.split_at(at_once.min(left.len()));
                    let (got, _) = once_more(&these.join(", "), || {
                        let mut client = client.clone();
                        let gets: Vec<TxnOp> = these
                            .iter()
                            .map(|key| TxnOp::get(key.as_str(), None))
                            .collect();
                        async move {
                            fitting(client.txn(Txn::new().and_then(gets)).await, these.len() > 1)
                        }
                    })
                    .await?;
                    let Some(got) = got else {
                        at_once = these.len() / 2;
                        continue;
                    };
                    for (key, said) in these.iter().zip(got.op_responses()) {
                        if let TxnOpResponse::Get(said) = said {
                            if let Some(kv) = said.kvs().first() {
                                read.insert(key.clone(), (kv.value().to_vec(), kv.mod_revision()));
                            }
                        }
                    }
                    left = after;
                }
                Ok(read)
            })
        })
    }

    /// 「[Opus 5.5] Puts `put` and deletes `delete` only while each key in `unchanged` is at
    /// 「[Opus 5.5] the revision named, 0 for a key etcd does not hold. False when one moved:」
    /// 「[Opus 5.5] another wrote between the reading and this, and nothing was written. Asked」
    /// 「[Opus 5.5] once: a second asking of one that was taken would be said as not taken.」」
    /// 「[Fable 5.2] A key put again leaves the lease it was under, so its time starts over with the」
    /// 「[Fable 5.2] put. A swap that was not taken ends its lease.」
    pub fn swap(
        &self,
        unchanged: &BTreeMap<String, i64>,
        put: &BTreeMap<String, Vec<u8>>,
        delete: &[String],
        stays: Stays,
    ) -> Result<bool> {
        for key in unchanged.keys().chain(put.keys()).chain(delete) {
            whole(key)?;
        }
        // A swap etcd refused for its token did nothing, and is asked again
        // signed in afresh.
        self.asked(|| {
            let compares: Vec<Compare> = unchanged
                .iter()
                .map(|(key, revision)| {
                    Compare::mod_revision(key.as_str(), CompareOp::Equal, *revision)
                })
                .collect();
            let mut client = self.client();
            self.runtime.block_on(async {
                let lease = if put.is_empty() {
                    None
                } else {
                    leased(&mut client, stays).await?
                };
                let ops: Vec<TxnOp> = put
                    .iter()
                    .map(|(key, value)| {
                        TxnOp::put(
                            key.as_str(),
                            value.clone(),
                            lease.map(|id| PutOptions::new().with_lease(id)),
                        )
                    })
                    .chain(delete.iter().map(|key| TxnOp::delete(key.as_str(), None)))
                    .collect();
                let done = client.txn(Txn::new().when(compares).and_then(ops)).await?;
                if let (false, Some(id)) = (done.succeeded(), lease) {
                    client.lease_revoke(id).await?;
                }
                Ok(done.succeeded())
            })
        })
    }
}

// "lease based node presence ?"
// "yeah, go ahead."
impl EtcdKeys {
    /// 「[Opus 5.5] The prefix holds `name` as `value` while `lease` is kept alive: `lease` is」
    /// 「[Opus 5.5] renewed for another `ttl` seconds, and while it is not alive, a new one is」
    /// 「[Opus 5.5] granted and the key put under it. The lease the key is held under is」
    /// 「[Opus 5.5] answered, to be renewed with at the next call. Etcd deletes the key itself」
    /// 「[Opus 5.5] once nobody renews it for `ttl` seconds, so its being there is the holder's」
    /// 「[Opus 5[1m]] being there.」
    pub fn present(&self, name: &str, value: &[u8], ttl: i64, lease: i64) -> Result<i64> {
        let key = format!("{}{name}", self.prefix);
        self.asked(|| {
            let mut client = self.client();
            let (key, value) = (key.clone(), value.to_vec());
            self.runtime.block_on(async {
                if lease != 0 {
                    let renewed = async {
                        let (mut keeper, mut answers) = client.lease_keep_alive(lease).await?;
                        keeper.keep_alive().await?;
                        Ok::<_, etcd_client::Error>(
                            answers
                                .message()
                                .await?
                                .is_some_and(|answer| answer.ttl() > 0),
                        )
                    }
                    .await;
                    // 「[Opus 5.5] A lease etcd no longer holds is answered with a ttl of 0, or」
                    // 「[Opus 5.5] refused as not found: either way it is granted anew below.」
                    match renewed {
                        Ok(true) => return Ok(lease),
                        Ok(false) => {}
                        Err(etcd_client::Error::LeaseKeepAliveError(why))
                            if why.contains("lease not found") => {}
                        Err(e) => return Err(e.into()),
                    }
                }
                let granted = client.lease_grant(ttl, None).await?.id();
                client
                    .put(key, value, Some(PutOptions::new().with_lease(granted)))
                    .await?;
                Ok(granted)
            })
        })
    }

    /// 「[Opus 5.5] The key held under `lease` goes now, and not `ttl` seconds after its holder」
    /// 「[Opus 5.5] stopped: the lease is revoked. One etcd no longer holds is gone already.」
    pub fn absent(&self, lease: i64) -> Result<()> {
        if lease == 0 {
            return Ok(());
        }
        self.asked(|| {
            let mut client = self.client();
            self.runtime.block_on(async {
                match client.lease_revoke(lease).await {
                    Ok(_) => Ok(()),
                    Err(etcd_client::Error::GRpcStatus(status))
                        if status.message().contains("requested lease not found") =>
                    {
                        Ok(())
                    }
                    Err(e) => Err(e.into()),
                }
            })
        })
    }
}

/// 「[Opus 5.6] What etcd answered, or None where the answer was past what gRPC decodes and `fewer`」
/// 「[Opus 5.6] can be asked for: asked the same again it is as large, so it is no failure to retry.」
fn fitting<T>(
    answered: std::result::Result<T, etcd_client::Error>,
    fewer: bool,
) -> std::result::Result<Option<T>, etcd_client::Error> {
    match answered {
        Err(etcd_client::Error::GRpcStatus(status))
            if fewer && status.code() as i32 == GRPC_OUT_OF_RANGE =>
        {
            Ok(None)
        }
        answered => answered.map(Some),
    }
}

/// 「[Opus 5.5] A whole key starts at `/`.」
pub(crate) fn whole(key: &str) -> Result<()> {
    if key.len() > 1 && key.starts_with('/') {
        Ok(())
    } else {
        Err(EtcdError::BadPrefix {
            value: key.to_string(),
        })
    }
}
