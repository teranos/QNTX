//! 「[Opus 5.6] One key, known without asking for it: etcd says when it is put or deleted, and what it」
//! 「[Opus 5.6] said last is kept here. A reading of a key has etcd's leader ask every member before it is」
//! 「[Opus 5.6] answered; a watch is answered by the one member it is asked of.」

// "regardless of policy, we are being terribly inefficient"

use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::Duration;

use etcd_client::{Client, EventType, WatchOptions, WatchResponse, WatchStream};
use tokio::runtime::Runtime;
use tokio::task::JoinHandle;

use crate::error::{EtcdError, Result};
use crate::keys::{asking, connect, whole, OPEN_TIMEOUT};
use crate::once_more;

/// 「[Opus 5.6] How often the way to etcd is tried while nothing comes over it, and how long an answer」
/// 「[Opus 5.6] is waited for: a way that broke and said nothing would leave the last value standing for」
/// 「[Opus 5.6] good. etcd ends a connection tried more often than every 5 s (--grpc-keepalive-min-time).」
const TRIED_EVERY: Duration = Duration::from_secs(10);
const TRIED_FOR: Duration = Duration::from_secs(5);

/// 「[Opus 5.6] A key's value and the revision it was put at; None while etcd does not hold it.」
pub type Held = Option<(Vec<u8>, i64)>;

enum Said {
    Holds(Held),
    /// 「[Opus 5.6] Why nothing is known any more; None once it was handed over.」
    Over(Option<EtcdError>),
}

/// 「[Opus 5.6] The two ways etcd is asked. A reading waits while the members choose a leader, as every」
/// 「[Opus 5.6] reading here does; asked with a leader required, etcd refuses it at once. A watch does」
/// 「[Opus 5.6] require one: a member cut off from the others goes on holding a watch and hears nothing.」
struct Clients {
    reads: Client,
    watches: Client,
}

impl Clients {
    fn of(runtime: &Runtime, endpoint: &str, user: Option<(&str, &str)>) -> Result<Self> {
        // 「[Opus 5.6] Tried only while something is watched: etcd ends a connection that is tried」
        // 「[Opus 5.6] with nothing open on it (PermitWithoutStream).」
        let watching = asking()
            .with_require_leader(true)
            .with_keep_alive(TRIED_EVERY, TRIED_FOR)
            .with_keep_alive_while_idle(false);
        Ok(Self {
            reads: connect(runtime, endpoint, &asking(), user)?,
            watches: connect(runtime, endpoint, &watching, user)?,
        })
    }
}

pub struct EtcdWatch {
    endpoint: String,
    user: Option<(String, String)>,
    key: String,
    following: Following,
    clients: Clients,
    /// 「[Opus 5.6] The connections are driven on the runtime's own thread, so what etcd says arrives」
    /// 「[Opus 5.6] while nobody looks.」
    runtime: Runtime,
}

/// 「[Opus 5.6] What one watch said last, and what keeps it.」
struct Following {
    said: Arc<Mutex<Said>>,
    task: JoinHandle<()>,
}

impl Following {
    fn begin(runtime: &Runtime, clients: &Clients, key: &str) -> Result<Self> {
        let (held, stream) = runtime.block_on(begun(clients, key))?;
        let said = Arc::new(Mutex::new(Said::Holds(held)));
        let task = runtime.spawn({
            let (key, said) = (key.to_string(), said.clone());
            async move {
                let why = follow(stream, &key, &said).await;
                *locked(&said) = Said::Over(Some(why));
            }
        });
        Ok(Self { said, task })
    }
}

impl EtcdWatch {
    /// 「[Opus 5.6] Watches `key` in the etcd at `endpoint` as `user`, or as nobody (see」
    /// 「[Opus 5.6] `EtcdKeys::open_as`). What it holds now is read once, and watched from the revision」
    /// 「[Opus 5.6] after that reading, so nothing falls between the two.」
    pub fn open_as(endpoint: &str, key: &str, user: Option<(&str, &str)>) -> Result<Self> {
        whole(key)?;
        let runtime = tokio::runtime::Builder::new_multi_thread()
            .worker_threads(1)
            .enable_all()
            .build()
            .map_err(EtcdError::Runtime)?;
        let clients = Clients::of(&runtime, endpoint, user)?;
        let following = Following::begin(&runtime, &clients, key)?;
        Ok(Self {
            endpoint: endpoint.to_string(),
            user: user.map(|(name, password)| (name.to_string(), password.to_string())),
            key: key.to_string(),
            following,
            clients,
            runtime,
        })
    }

    /// 「[Opus 5.6] Reads the key and watches it once more, after the watch was over. etcd forgets a」
    /// 「[Opus 5.6] token that goes unused past its --auth-token-ttl, and a watch uses none: refused for」
    /// 「[Opus 5.6] that, it signs in afresh, as `EtcdKeys::asked` does.」
    pub fn again(&mut self) -> Result<()> {
        self.following.task.abort();
        self.following = match Following::begin(&self.runtime, &self.clients, &self.key) {
            Err(e) if e.stale_token() => {
                let user = self
                    .user
                    .as_ref()
                    .map(|(name, password)| (name.as_str(), password.as_str()));
                self.clients = Clients::of(&self.runtime, &self.endpoint, user)?;
                Following::begin(&self.runtime, &self.clients, &self.key)?
            }
            begun => begun?,
        };
        Ok(())
    }

    /// 「[Opus 5.6] What the key holds, as etcd said it last. Once the watch is over it is not known」
    /// 「[Opus 5.6] any more, and why is the answer, until it is watched `again`.」
    pub fn now(&self) -> Result<Held> {
        // 「[Opus 5.6] Asked before the value is: what follows sets why it is over, then ends.」
        let ended = self.following.task.is_finished();
        match &mut *locked(&self.following.said) {
            Said::Holds(held) if !ended => Ok(held.clone()),
            Said::Holds(_) => Err(over(
                &self.key,
                "what followed it stopped, and said nothing",
            )),
            Said::Over(why) => Err(why
                .take()
                .unwrap_or_else(|| over(&self.key, "why was handed over already"))),
        }
    }
}

fn locked(said: &Mutex<Said>) -> MutexGuard<'_, Said> {
    said.lock().unwrap_or_else(PoisonError::into_inner)
}

fn over(key: &str, why: impl Into<String>) -> EtcdError {
    EtcdError::WatchOver {
        key: key.to_string(),
        why: why.into(),
    }
}

/// 「[Opus 5.6] What the key holds, and the watch of it, once etcd said it watches: a user it refuses」
/// 「[Opus 5.6] is said here, at the opening.」
async fn begun(clients: &Clients, key: &str) -> Result<(Held, WatchStream)> {
    let (got, _) = once_more(|| {
        let mut client = clients.reads.clone();
        async move { client.get(key, None).await }
    })
    .await?;
    let read_at = got
        .header()
        .map(|header| header.revision())
        .ok_or_else(|| {
            over(
                key,
                "etcd answered the reading with no revision to watch from",
            )
        })?;
    let held = got
        .kvs()
        .first()
        .map(|kv| (kv.value().to_vec(), kv.mod_revision()));
    let from = WatchOptions::new().with_start_revision(read_at + 1);
    let (mut stream, _) = once_more(|| {
        let (mut client, from) = (clients.watches.clone(), from.clone());
        async move { client.watch(key, Some(from)).await }
    })
    .await?;
    let first = tokio::time::timeout(OPEN_TIMEOUT, stream.message())
        .await
        .map_err(|late| over(key, format!("etcd did not say it watches: {late}")))??;
    match first {
        Some(answer) => refused(key, &answer)?,
        None => return Err(over(key, "etcd ended it as it began")),
    }
    Ok((held, stream))
}

/// 「[Opus 5.6] etcd ends a watch in an answer over it, with its reason in words.」
fn refused(key: &str, answer: &WatchResponse) -> Result<()> {
    if !answer.canceled() {
        return Ok(());
    }
    Err(match (answer.cancel_reason(), answer.compact_revision()) {
        ("", 0) => over(key, "etcd ended it and gave no reason"),
        (reason, 0) => over(key, reason),
        (reason, compacted) => over(key, format!("{reason} (compacted at {compacted})")),
    })
}

/// 「[Opus 5.6] Keeps what etcd says of the key, until the watch is over: why it is.」
async fn follow(mut stream: WatchStream, key: &str, said: &Mutex<Said>) -> EtcdError {
    loop {
        let answer = match stream.message().await {
            Ok(Some(answer)) => answer,
            Ok(None) => return over(key, "etcd ended it"),
            Err(e) => return e.into(),
        };
        if let Err(why) = refused(key, &answer) {
            return why;
        }
        if let Some(last) = answer.events().last() {
            *locked(said) = Said::Holds(match last.event_type() {
                EventType::Put => last.kv().map(|kv| (kv.value().to_vec(), kv.mod_revision())),
                EventType::Delete => None,
            });
        }
    }
}
