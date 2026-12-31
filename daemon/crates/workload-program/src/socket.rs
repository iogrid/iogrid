//! A place in another process. gVisor needs root, and the program that talks with the internet must not have
//! it. So a small service of root has the place, and [`Remote`] is what the other one sees of it. All that
//! somebody could do who breaks into the other one is to run locked programs.
//!
//! One connection for each call: a line of JSON with the call, a line with the answer. Behind the answer to
//! `log` come its bytes; behind that to `connect` the connection goes on as the way to the port. A call ends
//! when the one who asked goes away.

use std::io;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use serde::Deserialize;
use serde_json::{json, Value};
use tokio::io::{copy_bidirectional, AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{UnixListener, UnixStream};
use tokio::sync::Semaphore;

use crate::gvisor::Card;
use crate::order::{Offer, Order, RunId};
use crate::place::{Exit, Log, Place, Stream, Trouble};

/// The longest call: an order with its settings.
const LONGEST: u64 = 4 << 20;
/// Calls at the same time. Requests to programs are among them.
const CALLS: usize = 1024;

/// A place that also knows the graphics cards of its computer.
#[async_trait]
pub trait WithCards: Place {
    /// Each with the reason if no program can have it.
    async fn cards(&self) -> Result<Vec<Card>, String>;
}

#[async_trait]
impl WithCards for crate::gvisor::Gvisor {
    async fn cards(&self) -> Result<Vec<Card>, String> {
        crate::gvisor::Gvisor::cards(self).await
    }
}

#[derive(Deserialize)]
#[serde(tag = "call", rename_all = "lowercase")]
enum Call {
    Offer,
    Cards,
    Prepare { order: Box<Order> },
    Start { order: Box<Order> },
    Connect { run: RunId, port: u16 },
    Ended { run: RunId },
    Log { run: RunId, from: u64 },
    Stop { run: RunId, grace_ms: u64 },
    Clean { run: RunId },
    Leftovers,
}

/// An order as [`Order`] reads it. It goes over the socket only, never into a file or a log.
fn order_words(o: &Order) -> Value {
    json!({
        "run_id": o.run_id, "program_id": o.program_id, "copy": o.copy, "image": o.image,
        "image_mib": o.image_mib, "processor": o.processor, "cpus": o.cpus, "memory_mib": o.memory_mib,
        "card_memory_mib": o.card_memory_mib, "ends_after_secs": o.ends_after_secs, "port": o.port,
        "ready": o.ready, "internet": o.internet, "arguments": o.arguments.0, "settings": o.settings.0,
    })
}

fn trouble_words(why: &Trouble) -> Value {
    let (kind, words) = match why {
        Trouble::Image(words) => ("image", words.as_str()),
        Trouble::Start(words) => ("start", words.as_str()),
        Trouble::Here(words) => ("here", words.as_str()),
        Trouble::Gone => ("gone", ""),
    };
    json!({"trouble": kind, "words": words})
}

/// Where the service of root listens. Only it and `group` can open the socket.
pub fn listen(at: &Path, group: u32) -> io::Result<UnixListener> {
    match std::fs::remove_file(at) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => return Err(e),
        _ => {}
    }
    let listener = UnixListener::bind(at)?;
    std::os::unix::fs::chown(at, None, Some(group))?;
    std::fs::set_permissions(at, std::fs::Permissions::from_mode(0o660))?;
    Ok(listener)
}

/// Answers the calls of these accounts until the listener breaks.
pub async fn serve<P: WithCards>(
    listener: UnixListener,
    place: Arc<P>,
    accounts: Vec<u32>,
) -> io::Error {
    let room = Arc::new(Semaphore::new(CALLS));
    loop {
        let stream = match listener.accept().await {
            Ok((stream, _)) => stream,
            Err(e) => return e,
        };
        let who = stream.peer_cred().map(|c| c.uid());
        if !who.as_ref().is_ok_and(|uid| accounts.contains(uid)) {
            tracing::warn!(?who, "somebody else asked the part for programs");
            continue;
        }
        let Ok(room) = Arc::clone(&room).try_acquire_owned() else {
            continue;
        };
        let place = Arc::clone(&place);
        tokio::spawn(async move {
            let _room = room;
            if let Err(e) = answer(stream, place.as_ref()).await {
                tracing::debug!(error = %e, "a call about programs broke off");
            }
        });
    }
}

async fn say(stream: &mut BufReader<UnixStream>, words: &Value) -> io::Result<()> {
    stream.write_all(format!("{words}\n").as_bytes()).await
}

async fn answer<P: WithCards>(stream: UnixStream, place: &P) -> io::Result<()> {
    let mut stream = BufReader::new(stream);
    let mut line = Vec::new();
    (&mut stream)
        .take(LONGEST)
        .read_until(b'\n', &mut line)
        .await?;
    // The error quotes nothing: there are settings of a customer in the line.
    let call =
        serde_json::from_slice::<Call>(&line).map_err(|_| io::Error::other("no such call"))?;
    drop(line);
    if let Call::Connect { run, port } = call {
        return match place.connect(&run, port).await {
            Ok(mut way) => {
                say(&mut stream, &json!({"ok": null})).await?;
                copy_bidirectional(&mut stream, &mut way).await.map(drop)
            }
            Err(why) => say(&mut stream, &trouble_words(&why)).await,
        };
    }
    let mut bytes = None;
    let done = async {
        Ok(match call {
            Call::Offer => match place.offer().await {
                Ok(o) => json!({
                    "processor": o.processor, "cpus": o.cpus, "memory_mib": o.memory_mib,
                    "card_memory_mib": o.card_memory_mib, "disk_mib": o.disk_mib, "internet": o.internet,
                    "ai": o.ai,
                }),
                Err(why) => return Err(Trouble::Here(why)),
            },
            Call::Cards => json!(place.cards().await.map_err(Trouble::Here)?),
            Call::Prepare { order } => json!(place.prepare(&order).await?),
            Call::Start { order } => json!(place.start(&order).await?),
            Call::Ended { run } => {
                let exit = place.ended(&run).await?;
                json!({"code": exit.code, "memory": exit.memory})
            }
            Call::Log { run, from } => {
                let log = place.log(&run, from).await?;
                let words = json!({"next": log.next, "len": log.bytes.len()});
                bytes = Some(log.bytes);
                words
            }
            Call::Stop { run, grace_ms } => {
                json!(place.stop(&run, Duration::from_millis(grace_ms)).await?)
            }
            Call::Clean { run } => json!(place.clean(&run).await?),
            Call::Leftovers => json!(place.leftovers().await?),
            Call::Connect { .. } => return Err(Trouble::Gone),
        })
    };
    let done = tokio::select! {
        biased;
        done = done => done,
        // Nobody says anything more, so this is the end of the one who asked.
        _ = stream.fill_buf() => return Ok(()),
    };
    match done {
        Ok(words) => say(&mut stream, &json!({"ok": words})).await?,
        Err(why) => say(&mut stream, &trouble_words(&why)).await?,
    }
    if let Some(bytes) = bytes {
        stream.write_all(&bytes).await?;
    }
    Ok(())
}

/// The place behind a socket.
#[derive(Debug, Clone)]
pub struct Remote {
    socket: PathBuf,
}

/// The answer of the other side.
#[derive(Deserialize)]
struct Said {
    #[serde(default)]
    ok: Value,
    trouble: Option<String>,
    #[serde(default)]
    words: String,
}

impl Remote {
    /// `socket` is where the service of root listens.
    pub fn new(socket: impl Into<PathBuf>) -> Self {
        Self {
            socket: socket.into(),
        }
    }

    async fn call(&self, words: Value) -> Result<(Value, BufReader<UnixStream>), Trouble> {
        let away = |_: io::Error| {
            Trouble::Here(
                "the part of ioGrid that runs programs does not answer, it starts again by itself"
                    .into(),
            )
        };
        let mut stream = BufReader::new(UnixStream::connect(&self.socket).await.map_err(away)?);
        stream
            .write_all(format!("{words}\n").as_bytes())
            .await
            .map_err(away)?;
        let mut line = Vec::new();
        (&mut stream)
            .take(LONGEST)
            .read_until(b'\n', &mut line)
            .await
            .map_err(away)?;
        let said: Said = serde_json::from_slice(&line).map_err(|e| away(e.into()))?;
        match said.trouble.as_deref() {
            None => Ok((said.ok, stream)),
            Some("image") => Err(Trouble::Image(said.words)),
            Some("start") => Err(Trouble::Start(said.words)),
            Some("gone") => Err(Trouble::Gone),
            Some(_) => Err(Trouble::Here(said.words)),
        }
    }

    async fn get<T: serde::de::DeserializeOwned>(&self, words: Value) -> Result<T, Trouble> {
        let (ok, _) = self.call(words).await?;
        serde_json::from_value(ok).map_err(|e| Trouble::Here(e.to_string()))
    }

    /// The graphics cards of this computer.
    pub async fn cards(&self) -> Result<Vec<Card>, String> {
        self.get(json!({"call": "cards"}))
            .await
            .map_err(for_the_owner)
    }
}

/// Without the words for a log.
fn for_the_owner(why: Trouble) -> String {
    match why {
        Trouble::Here(words) => words,
        other => other.to_string(),
    }
}

#[derive(Deserialize)]
struct ExitWords {
    code: i32,
    memory: bool,
}

#[derive(Deserialize)]
struct LogWords {
    next: u64,
    len: u64,
}

#[async_trait]
impl Place for Remote {
    fn name(&self) -> &'static str {
        "gvisor"
    }

    async fn offer(&self) -> Result<Offer, String> {
        self.get(json!({"call": "offer"}))
            .await
            .map_err(for_the_owner)
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        self.get(json!({"call": "prepare", "order": order_words(order)}))
            .await
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        self.get(json!({"call": "start", "order": order_words(order)}))
            .await
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let (_, way) = self
            .call(json!({"call": "connect", "run": run, "port": port}))
            .await?;
        Ok(Box::new(way))
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        let exit: ExitWords = self.get(json!({"call": "ended", "run": run})).await?;
        Ok(Exit {
            code: exit.code,
            memory: exit.memory,
        })
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        let (ok, stream) = self
            .call(json!({"call": "log", "run": run, "from": from}))
            .await?;
        let words: LogWords =
            serde_json::from_value(ok).map_err(|e| Trouble::Here(e.to_string()))?;
        let mut bytes = Vec::new();
        let read = stream
            .take(words.len.min(LONGEST))
            .read_to_end(&mut bytes)
            .await;
        if read.is_ok_and(|n| n as u64 == words.len) {
            Ok(Log {
                bytes: bytes.into(),
                next: words.next,
            })
        } else {
            Err(Trouble::Here("a part of a log did not come".into()))
        }
    }

    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble> {
        let grace = u64::try_from(grace.as_millis()).unwrap_or(u64::MAX);
        self.get(json!({"call": "stop", "run": run, "grace_ms": grace}))
            .await
    }

    async fn clean(&self, run: &RunId) -> Result<(), Trouble> {
        self.get(json!({"call": "clean", "run": run})).await
    }

    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        self.get(json!({"call": "leftovers"})).await
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::made_up::MadeUp;
    use crate::place::{is_ready, request};
    use crate::Body;
    use bytes::Bytes;
    use http_body_util::{BodyExt, Full};
    use hyper::Request;

    #[async_trait]
    impl WithCards for MadeUp {
        async fn cards(&self) -> Result<Vec<Card>, String> {
            Err("no driver".into())
        }
    }

    fn own() -> (u32, u32) {
        let about = std::fs::metadata("/proc/self").unwrap();
        use std::os::unix::fs::MetadataExt;
        (about.uid(), about.gid())
    }

    /// A made-up place behind a socket, and the folder of that.
    fn behind(accounts: Vec<u32>) -> (Remote, Arc<MadeUp>, tempfile::TempDir) {
        let folder = tempfile::tempdir().unwrap();
        let at = folder.path().join("place.sock");
        let place = Arc::new(MadeUp::new(Duration::ZERO));
        let listener = listen(&at, own().1).unwrap();
        let mode = std::fs::metadata(&at).unwrap().permissions().mode();
        assert_eq!(mode & 0o777, 0o660);
        tokio::spawn(serve(listener, Arc::clone(&place), accounts));
        (Remote::new(at), place, folder)
    }

    fn order(image: &str) -> Order {
        serde_json::from_value(json!({
            "run_id": "a".repeat(32), "program_id": "p", "copy": 1, "image": image, "image_mib": 7,
            "processor": "amd64", "cpus": 1, "memory_mib": 512, "card_memory_mib": 5, "ends_after_secs": 6,
            "port": 8080, "ready": "/health", "arguments": ["--fast"], "settings": {"KEY": "value"},
        }))
        .unwrap()
    }

    #[test]
    fn an_order_comes_over_whole() {
        let order = order("web");
        let back: Order = serde_json::from_value(order_words(&order)).unwrap();
        assert_eq!(back, order);
    }

    #[tokio::test]
    async fn a_program_runs_behind_the_socket() {
        let (remote, place, _folder) = behind(vec![own().0]);
        assert_eq!(remote.offer().await, place.offer().await);
        assert_eq!(remote.cards().await, Err("no driver".into()));
        let order = order("web");
        let run = &order.run_id;
        assert!(matches!(remote.log(run, 0).await, Err(Trouble::Gone)));
        remote.prepare(&order).await.unwrap();
        remote.start(&order).await.unwrap();
        assert!(is_ready(&remote, &order).await.unwrap());

        let large = Bytes::from(vec![7u8; 3 << 20]);
        let body: Body = Full::new(large.clone()).map_err(|e| match e {}).boxed();
        let ask = Request::post("/a").body(body).unwrap();
        let answer = request(&remote, run, 8080, ask).await.unwrap();
        let back = answer.into_body().collect().await.unwrap().to_bytes();
        assert!(back.ends_with(&large));

        let log = remote.log(run, 0).await.unwrap();
        assert_eq!(log, place.log(run, 0).await.unwrap());
        assert!(log.bytes.ends_with(b"POST /a\n"));
        assert_eq!(remote.leftovers().await.unwrap(), std::slice::from_ref(run));
        remote.stop(run, Duration::from_secs(1)).await.unwrap();
        assert_eq!(remote.ended(run).await.unwrap().code, 143);
        remote.clean(run).await.unwrap();
        assert!(remote.leftovers().await.unwrap().is_empty());
        assert!(matches!(remote.ended(run).await, Err(Trouble::Gone)));
    }

    #[tokio::test]
    async fn what_goes_wrong_keeps_its_reason() {
        let (remote, _, folder) = behind(vec![own().0]);
        assert!(matches!(
            remote.prepare(&order("missing")).await,
            Err(Trouble::Image(_))
        ));
        assert!(matches!(
            remote.start(&order("broken")).await,
            Err(Trouble::Start(_))
        ));
        let nobody = Remote::new(folder.path().join("nobody.sock"));
        assert!(matches!(
            nobody.start(&order("web")).await,
            Err(Trouble::Here(_))
        ));
        assert!(nobody
            .offer()
            .await
            .unwrap_err()
            .contains("does not answer"));
    }

    /// What a stranger has written can find one. In the program itself it needs `panic = "unwind"`, which
    /// [`crate::host`] insists on.
    #[tokio::test]
    async fn a_fault_in_the_work_for_one_program_ends_no_other() {
        let (remote, _, _folder) = behind(vec![own().0]);
        let good = order("web");
        remote.prepare(&good).await.unwrap();
        remote.start(&good).await.unwrap();
        let mut bad = order("fault");
        bad.run_id = "b".repeat(32).try_into().unwrap();
        let why = remote.prepare(&bad).await.unwrap_err();
        assert!(matches!(why, Trouble::Here(_)), "{why}");
        assert!(is_ready(&remote, &good).await.unwrap());
        assert_eq!(remote.leftovers().await.unwrap(), [good.run_id]);
    }

    #[tokio::test]
    async fn another_account_hears_nothing() {
        let (remote, _, _folder) = behind(vec![own().0 + 1]);
        assert!(matches!(remote.leftovers().await, Err(Trouble::Here(_))));
    }
}
