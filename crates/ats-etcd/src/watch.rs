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

pub struct EtcdWatch {
    key: String,
    said: Arc<Mutex<Said>>,
    following: JoinHandle<()>,
    /// 「[Opus 5.6] The connection is this client's, and it is driven on the runtime's own thread, so」
    /// 「[Opus 5.6] what etcd says arrives while nobody looks.」
    _client: Client,
    _runtime: Runtime,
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
        // 「[Opus 5.6] A member cut off from the others goes on holding a watch and hears nothing: with」
        // 「[Opus 5.6] a leader required, it ends the watch.」
        let options = asking()
            .with_keep_alive(TRIED_EVERY, TRIED_FOR)
            .with_require_leader(true);
        let client = connect(&runtime, endpoint, &options, user)?;
        let (held, stream) = runtime.block_on(begun(client.clone(), key))?;

        let said = Arc::new(Mutex::new(Said::Holds(held)));
        let following = runtime.spawn({
            let (key, said) = (key.to_string(), said.clone());
            async move {
                let why = follow(stream, &key, &said).await;
                *locked(&said) = Said::Over(Some(why));
            }
        });
        Ok(Self {
            key: key.to_string(),
            said,
            following,
            _client: client,
            _runtime: runtime,
        })
    }

    /// 「[Opus 5.6] What the key holds, as etcd said it last. Once the watch is over it is not known」
    /// 「[Opus 5.6] any more, and why is the answer; the key is watched again by a new watch.」
    pub fn now(&self) -> Result<Held> {
        // 「[Opus 5.6] Asked before the value is: what follows sets why it is over, then ends.」
        let ended = self.following.is_finished();
        match &mut *locked(&self.said) {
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
async fn begun(mut client: Client, key: &str) -> Result<(Held, WatchStream)> {
    let got = client.get(key, None).await?;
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
    let mut stream = client.watch(key, Some(from)).await?;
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
