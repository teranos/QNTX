//! 「[Opus 5.6] One key, known without asking for it: etcd says when it is put or deleted, and what it」
//! 「[Opus 5.6] said last is kept here. A reading of a key has etcd's leader ask every member before it is」
//! 「[Opus 5.6] answered; a watch is answered by the one member it is asked of.」

// "regardless of policy, we are being terribly inefficient"

use std::future::Future;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::Duration;

use etcd_client::{Client, ConnectOptions, EventType, WatchOptions, WatchResponse, WatchStream};
use tokio::runtime::Runtime;
use tokio::task::{JoinHandle, JoinSet};
use tokio::time::{timeout, timeout_at, Instant};

use crate::error::{EtcdError, Result};
use crate::keys::{asking, connected, whole, OPEN_TIMEOUT};

/// 「[Opus 5.6] How often the way to etcd is tried while nothing comes over it, and how long an answer」
/// 「[Opus 5.6] is waited for: a way that broke and said nothing would leave the last value standing for」
/// 「[Opus 5.6] good. etcd ends a connection tried more often than every 5 s (--grpc-keepalive-min-time).」
const TRIED_EVERY: Duration = Duration::from_secs(10);
const TRIED_FOR: Duration = Duration::from_secs(5);

/// 「[Opus 5.6] How often one look tries, and how long it has for all of them. With no leader a sign-in is」
/// 「[Opus 5.6] waited out, and refused as a leader is chosen; members that choose twice refuse it twice.」
const TRIES: usize = 4;
const LOOK: Duration = Duration::from_secs(10);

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
#[derive(Clone)]
struct Clients {
    reads: Client,
    watches: Client,
}

/// 「[Opus 5.6] Tried only while something is watched: etcd ends a connection that is tried with nothing」
/// 「[Opus 5.6] open on it (PermitWithoutStream).」
fn watching() -> ConnectOptions {
    asking()
        .with_require_leader(true)
        .with_keep_alive(TRIED_EVERY, TRIED_FOR)
        .with_keep_alive_while_idle(false)
}

/// 「[Opus 5.6] The key, and where and as whom it is asked for.」
struct Asked {
    endpoint: String,
    user: Option<(String, String)>,
    key: String,
}

/// 「[Opus 5.6] What a look came to: the key's value and the watch of it, over these clients.」
struct Got {
    clients: Clients,
    held: Held,
    stream: WatchStream,
}

impl Asked {
    /// 「[Opus 5.6] Tries until the key is read and watched, and says beside it why each try before that」
    /// 「[Opus 5.6] failed. The first goes over the clients there are. Every other goes over new ones: a」
    /// 「[Opus 5.6] request that is given up on leaves its connection standing, and one that died without a」
    /// 「[Opus 5.6] word gives the next request nothing either.」
    async fn look(&self, mut had: Option<Clients>) -> Result<(Got, Option<EtcdError>)> {
        let until = Instant::now() + LOOK;
        let mut each = Vec::new();
        while each.is_empty() || (each.len() < TRIES && Instant::now() < until) {
            let tried = timeout_at(until, self.tried(had.take())).await;
            match tried {
                Ok(Ok(got)) => {
                    let missed = (!each.is_empty()).then(|| self.failed(each));
                    return Ok((got, missed));
                }
                Ok(Err(why)) => each.push(why),
                Err(late) => each.push(over(
                    &self.key,
                    format!("a look has {LOOK:?}, and they ended: {late}"),
                )),
            }
        }
        Err(self.failed(each))
    }

    fn failed(&self, each: Vec<EtcdError>) -> EtcdError {
        EtcdError::Tried {
            key: self.key.clone(),
            each,
        }
    }

    /// 「[Opus 5.6] The client that requires a leader is made once the reading was answered, for that is」
    /// 「[Opus 5.6] when there is one: made before, etcd refuses it at once.」
    async fn tried(&self, had: Option<Clients>) -> Result<Got> {
        let user = self
            .user
            .as_ref()
            .map(|(name, password)| (name.as_str(), password.as_str()));
        let (reads, watches) = match had {
            Some(had) => (had.reads, Some(had.watches)),
            None => (connected(&self.endpoint, &asking(), user).await?, None),
        };
        let (held, read_at) = read(&reads, &self.key).await?;
        let watches = match watches {
            Some(watches) => watches,
            None => connected(&self.endpoint, &watching(), user).await?,
        };
        let stream = watched(&watches, &self.key, read_at + 1).await?;
        Ok(Got {
            clients: Clients { reads, watches },
            held,
            stream,
        })
    }
}

pub struct EtcdWatch {
    asked: Asked,
    following: Following,
    clients: Clients,
    /// 「[Opus 5.6] Why tries failed before the one that is followed; None once it was handed over.」
    missed: Option<EtcdError>,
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
    fn begin(runtime: &Runtime, key: &str, held: Held, stream: WatchStream) -> Self {
        let said = Arc::new(Mutex::new(Said::Holds(held)));
        let follows = follow(stream, key.to_string(), said.clone());
        let task = runtime.spawn(kept(key.to_string(), said.clone(), follows));
        Self { said, task }
    }
}

/// 「[Opus 5.6] Says why what follows the key ended, and in its own words where it panicked.」
async fn kept(
    key: String,
    said: Arc<Mutex<Said>>,
    follows: impl Future<Output = EtcdError> + Send + 'static,
) {
    // 「[Opus 5.6] A set, so that what follows ends with this when a watch is begun again.」
    let mut one = JoinSet::new();
    one.spawn(follows);
    let why = match one.join_next().await {
        Some(Ok(why)) => why,
        Some(Err(stopped)) => over(&key, stopped.to_string()),
        None => over(&key, "nothing followed it"),
    };
    *locked(&said) = Said::Over(Some(why));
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
        let asked = Asked {
            endpoint: endpoint.to_string(),
            user: user.map(|(name, password)| (name.to_string(), password.to_string())),
            key: key.to_string(),
        };
        let (got, missed) = runtime.block_on(asked.look(None))?;
        Ok(Self {
            following: Following::begin(&runtime, key, got.held, got.stream),
            asked,
            clients: got.clients,
            missed,
            runtime,
        })
    }

    /// 「[Opus 5.6] Reads the key and watches it once more, after the watch was over. etcd forgets a」
    /// 「[Opus 5.6] token that goes unused past its --auth-token-ttl, and a watch uses none: refused for」
    /// 「[Opus 5.6] that, the next try signs in afresh.」
    pub fn again(&mut self) -> Result<()> {
        self.following.task.abort();
        let had = Some(self.clients.clone());
        let (got, missed) = self.runtime.block_on(self.asked.look(had))?;
        self.following = Following::begin(&self.runtime, &self.asked.key, got.held, got.stream);
        self.clients = got.clients;
        self.missed = missed;
        Ok(())
    }

    /// 「[Opus 5.6] Why tries failed before the key was watched, handed over once: etcd had it in the end,」
    /// 「[Opus 5.6] and what went wrong on the way is not dropped for that.」
    pub fn missed(&mut self) -> Option<EtcdError> {
        self.missed.take()
    }

    /// 「[Opus 5.6] What the key holds, as etcd said it last. Once the watch is over it is not known」
    /// 「[Opus 5.6] any more, and why is the answer, until it is watched `again`.」
    pub fn now(&self) -> Result<Held> {
        // 「[Opus 5.6] Asked before the value is: what follows sets why it is over, then ends.」
        let ended = self.following.task.is_finished();
        match &mut *locked(&self.following.said) {
            Said::Holds(held) if !ended => Ok(held.clone()),
            Said::Holds(_) => Err(over(
                &self.asked.key,
                "what followed it stopped, and said nothing",
            )),
            Said::Over(why) => Err(why
                .take()
                .unwrap_or_else(|| over(&self.asked.key, "why was handed over already"))),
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

/// 「[Opus 5.6] What the key holds, and the revision it was read at.」
async fn read(reads: &Client, key: &str) -> Result<(Held, i64)> {
    let got = reads.clone().get(key, None).await?;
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
    Ok((held, read_at))
}

/// 「[Opus 5.6] The watch of the key, once etcd said it watches: a user it refuses is said here, at the」
/// 「[Opus 5.6] opening.」
async fn watched(watches: &Client, key: &str, from: i64) -> Result<WatchStream> {
    let from = WatchOptions::new().with_start_revision(from);
    let mut stream = watches.clone().watch(key, Some(from)).await?;
    let first = timeout(OPEN_TIMEOUT, stream.message())
        .await
        .map_err(|late| over(key, format!("etcd did not say it watches: {late}")))??;
    match first {
        Some(answer) => refused(key, &answer)?,
        None => return Err(over(key, "etcd ended it as it began")),
    }
    Ok(stream)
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
async fn follow(mut stream: WatchStream, key: String, said: Arc<Mutex<Said>>) -> EtcdError {
    loop {
        let answer = match stream.message().await {
            Ok(Some(answer)) => answer,
            Ok(None) => return over(&key, "etcd ended it"),
            Err(e) => return e.into(),
        };
        if let Err(why) = refused(&key, &answer) {
            return why;
        }
        if let Some(last) = answer.events().last() {
            *locked(&said) = Said::Holds(match last.event_type() {
                EventType::Put => last.kv().map(|kv| (kv.value().to_vec(), kv.mod_revision())),
                EventType::Delete => None,
            });
        }
    }
}

#[cfg(test)]
#[allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
mod tests {
    use super::*;

    async fn falls_over() -> EtcdError {
        panic!("the follower fell over")
    }

    #[test]
    fn what_follows_a_key_and_panics_is_said_in_its_words() {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();
        let said = Arc::new(Mutex::new(Said::Holds(None)));
        runtime.block_on(kept("/machine/k".to_string(), said.clone(), falls_over()));
        let Said::Over(Some(why)) = &*locked(&said) else {
            panic!("it panicked, and the key is still held for known");
        };
        assert!(
            format!("{why:?}").contains("the follower fell over"),
            "{why:?}"
        );
    }

    #[test]
    fn each_try_that_failed_is_said() {
        let each = vec![
            over("/machine/k", "the first"),
            over("/machine/k", "the second"),
        ];
        let key = "/machine/k".to_string();
        let said = EtcdError::Tried { key, each }.sacred_json(None);
        assert!(said.contains("the first"), "{said}");
        assert!(said.contains("; then "), "{said}");
        assert!(said.contains("the second"), "{said}");
    }
}
