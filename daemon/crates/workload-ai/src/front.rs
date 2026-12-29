//! What stands between the door of the service and a program: it lets one kind of call through, takes the whole
//! call in before the program hears of it, and gives this Mac to one call at a time. The next ones wait in line,
//! first for their program ([`crate::gate`]), which belongs to one customer at a time, and then for this Mac.
//! Nothing of a call is in a log or on the disk here.

use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicU32, AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use http_body_util::{BodyExt, Full, Limited, StreamBody};
use hyper::body::{Body as _, Frame, Incoming};
use hyper::header::{HeaderMap, HeaderValue, CONTENT_TYPE, HOST, RETRY_AFTER};
use hyper::service::service_fn;
use hyper::{Method, Request, Response, StatusCode};
use hyper_util::rt::TokioIo;
use iogrid_workload_program::{Body, BodyError};
use tokio::io::DuplexStream;
use tokio::net::UnixStream;
use tokio::sync::{mpsc, watch, OwnedSemaphorePermit, Semaphore};
use tokio::task::JoinSet;
use tokio_stream::wrappers::UnboundedReceiverStream;
use tokio_stream::StreamExt;

use crate::gate::{Gate, Whose};
use crate::list::{How, Kind, Model, LONGEST_SOUND, READY};
use crate::place::Risk;

/// A call has to be here within this time.
const ARRIVES: Duration = Duration::from_secs(60);
/// For the question whether the program is ready.
const HEALTH: Duration = Duration::from_secs(4);
/// After so many calls in a row without the beginning of an answer, the program is taken for broken and ends.
const CUT_IN_A_ROW: u32 = 3;
/// What customers have sent and is not answered yet has this much room in the memory of iogridd, in KiB, for all
/// programs together: three of the largest sounds. The next one waits before it is read.
const ROOM_KIB: usize = 96 << 10;
/// All answers that nobody has fetched yet have this much together, in bytes. Whoever goes over it breaks off.
const MOST_UNREAD: usize = 64 << 20;
/// An error of a program is shorter.
const MOST_WORDS: usize = 64 << 10;
/// With these words `ai-sound` refuses a sound that is longer than this Mac takes (images/ai-sound/transcribe.go).
const TOO_LONG: &str = "A sound may be ";
/// How long a sound may be here, in seconds. Each answer says it when that is less than anywhere: the door then
/// sends a longer one to a faster computer, or says at once that there is none.
const TAKES: &str = "iogrid-longest-sound-s";
/// How long this Mac has worked on a call, without its way here and without the calls before it.
const COMPUTE: &str = "iogrid-compute-ms";
/// The same for a voice, until its first sound: the headers leave with it, and the rest follows as it is made.
const FIRST_SOUND: &str = "iogrid-first-sound-ms";
/// See [`crate::list::Model::works_on`].
const ON: &str = "iogrid-computed-on";
/// Whose the call is, see [`Whose`]. The program does not get it.
const FOR: &str = "iogrid-for";
/// How often a program that loads is asked whether it is ready.
const ASK: Duration = Duration::from_millis(100);
/// Between two of our own processes.
const PIPE: usize = 256 << 10;

/// What all programs of this Mac have together.
pub(crate) struct Together {
    /// One call at a time on this computer. It is fair: whoever came first is first.
    turn: Arc<Semaphore>,
    /// See [`ROOM_KIB`].
    pub(crate) room: Arc<Semaphore>,
    /// See [`MOST_UNREAD`].
    pub(crate) unread: Arc<AtomicUsize>,
    most_unread: usize,
}

impl Default for Together {
    fn default() -> Self {
        Self::with(ROOM_KIB, MOST_UNREAD)
    }
}

impl Together {
    pub(crate) fn with(room_kib: usize, most_unread: usize) -> Self {
        Self {
            turn: Arc::new(Semaphore::new(1)),
            room: Arc::new(Semaphore::new(room_kib)),
            unread: Arc::default(),
            most_unread,
        }
    }

    /// Waits until this Mac works on nothing else. `None` does not happen: nobody closes it.
    pub(crate) async fn turn(&self) -> Option<OwnedSemaphorePermit> {
        Arc::clone(&self.turn).acquire_owned().await.ok()
    }
}

/// What one answer has of [`Together::unread`]. It goes with this value.
struct Unread {
    all: Arc<AtomicUsize>,
    most: usize,
    own: AtomicUsize,
}

impl Unread {
    /// `false`: there is no room for so much more.
    fn more(&self, bytes: usize) -> bool {
        self.own.fetch_add(bytes, Ordering::Relaxed);
        self.all.fetch_add(bytes, Ordering::Relaxed) + bytes <= self.most
    }

    fn fetched(&self, bytes: usize) {
        self.own.fetch_sub(bytes, Ordering::Relaxed);
        self.all.fetch_sub(bytes, Ordering::Relaxed);
    }
}

impl Drop for Unread {
    fn drop(&mut self) {
        self.all.fetch_sub(*self.own.get_mut(), Ordering::Relaxed);
    }
}

pub(crate) struct Front {
    socket: PathBuf,
    kind: Kind,
    /// What the program works on.
    on: &'static str,
    longest_sound: Duration,
    together: Arc<Together>,
    /// Says on the disk that the program works on a call: see [`crate::marks`].
    risk: Arc<dyn Fn() -> Option<Risk> + Send + Sync>,
    /// The line before the program.
    pub(crate) gate: Arc<Gate>,
    /// The first one was ready, and calls may come. When a fresh one loads they wait for it.
    was_ready: AtomicBool,
    /// Nothing new comes in any more.
    closed: watch::Sender<bool>,
    /// Calls that the program works on.
    working: watch::Sender<usize>,
    cut: AtomicU32,
    /// It should end: it does not answer any more.
    broken: watch::Sender<bool>,
    longest: Duration,
}

type Answer = Response<Body>;

impl Front {
    pub(crate) fn new(
        socket: PathBuf,
        model: &Model,
        how: How,
        together: Arc<Together>,
        risk: Arc<dyn Fn() -> Option<Risk> + Send + Sync>,
    ) -> Self {
        Self {
            socket,
            kind: model.kind,
            on: model.works_on(how.neural),
            longest_sound: how.longest_sound,
            together,
            risk,
            gate: Arc::default(),
            was_ready: AtomicBool::new(false),
            closed: watch::Sender::new(false),
            working: watch::Sender::new(0),
            cut: AtomicU32::new(0),
            broken: watch::Sender::new(false),
            longest: model.kind.longest(),
        }
    }

    /// Returns when the program that has just been started can take calls.
    pub(crate) async fn loaded(&self) {
        while !self.is_loaded().await {
            tokio::time::sleep(ASK).await;
        }
        self.was_ready.store(true, Ordering::Relaxed);
    }

    /// A new connection to it.
    pub(crate) fn open(self: &Arc<Self>) -> DuplexStream {
        let (theirs, ours) = tokio::io::duplex(PIPE);
        let front = Arc::clone(self);
        tokio::spawn(async move {
            let answers = service_fn(move |r| {
                let front = Arc::clone(&front);
                async move { Ok::<_, std::convert::Infallible>(front.answer(r).await) }
            });
            // When the other side goes away, this drops the call wherever it is.
            let way = hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(ours), answers)
                .await;
            if let Err(e) = way {
                tracing::debug!(error = %e, "a connection to a program for AI ended");
            }
        });
        theirs
    }

    /// Lets nothing new in. Whoever waits in line hears that it goes on elsewhere.
    pub(crate) fn shut(&self) {
        self.closed.send_replace(true);
    }

    /// The same, and returns when the call that is worked on is over.
    pub(crate) async fn close(&self) {
        self.shut();
        let _ = self.working.subscribe().wait_for(|n| *n == 0).await;
    }

    /// Returns when the program is taken for broken.
    pub(crate) async fn broken(&self) {
        let _ = self.broken.subscribe().wait_for(|b| *b).await;
    }

    async fn answer(self: Arc<Self>, request: Request<Incoming>) -> Answer {
        if request.method() == Method::GET && request.uri().path() == READY {
            let ready = self.was_ready.load(Ordering::Relaxed) && !*self.closed.borrow();
            return if ready {
                Response::new(words("ok\n"))
            } else {
                refuse(StatusCode::SERVICE_UNAVAILABLE, "It is not ready yet.")
            };
        }
        if request.method() != Method::POST || request.uri().path() != self.kind.path() {
            return refuse(StatusCode::NOT_FOUND, "There is nothing here.");
        }
        let form = request.headers().get(CONTENT_TYPE).cloned();
        let whose = Whose::new(request.headers().get(FOR).map(HeaderValue::as_bytes));
        let mut closed = self.closed.subscribe();
        // As much as it says it has, or the most.
        let most = self.kind.most();
        let long = request.body().size_hint().upper();
        let long = long.map_or(most, |n| usize::try_from(n).unwrap_or(most).min(most));
        let kib = u32::try_from((long >> 10) + 1).unwrap_or(u32::MAX);
        let room = tokio::select! {
            biased;
            _ = closed.wait_for(|c| *c) => return busy(),
            () = tokio::time::sleep(ARRIVES) => return busy(),
            room = Arc::clone(&self.together.room).acquire_many_owned(kib) => room,
        };
        let Ok(room) = room else { return busy() };
        let body = Limited::new(request.into_body(), most).collect();
        // Before it has its turn: a slow line must not hold up the others.
        let body = match tokio::time::timeout(ARRIVES, body).await {
            Ok(Ok(body)) => body.to_bytes(),
            Ok(Err(e)) if e.is::<http_body_util::LengthLimitError>() => {
                return refuse(StatusCode::PAYLOAD_TOO_LARGE, "The request is too large.")
            }
            Ok(Err(_)) => return refuse(StatusCode::BAD_REQUEST, "The request broke off."),
            Err(_) => return refuse(StatusCode::REQUEST_TIMEOUT, "The request is too slow."),
        };
        let turn = async { Some((self.gate.seat(whose).await?, self.together.turn().await?)) };
        let turn = tokio::select! {
            biased;
            _ = closed.wait_for(|c| *c) => return busy(),
            turn = turn => turn,
        };
        let Some(turn) = turn else { return busy() };
        let mut call = Request::post(self.kind.path()).header(HOST, "localhost");
        if let Some(form) = form {
            call = call.header(CONTENT_TYPE, form);
        }
        let Ok(call) = call.body(Full::new(body)) else {
            return refuse(StatusCode::BAD_REQUEST, "The request cannot be read.");
        };
        let working = Working::begin(&self.working);
        // Beside the call and not before it: a disk takes some hundredths of a second, and each customer would wait
        // for them. The mark goes with this value, also when it is written only later.
        let risk = Arc::clone(&self.risk);
        let risk = tokio::task::spawn_blocking(move || risk());
        let begun = tokio::time::Instant::now();
        let end = begun + self.longest;
        let asked = tokio::time::timeout_at(end, ask(&self.socket, call)).await;
        let (answer, way) = match asked {
            Ok(Ok(both)) => both,
            Ok(Err(e)) => {
                tracing::warn!(error = %e, "a program for AI does not answer");
                return refuse(StatusCode::BAD_GATEWAY, "The program has not answered.");
            }
            Err(_) => {
                self.was_cut();
                return refuse(StatusCode::GATEWAY_TIMEOUT, "It took too long.");
            }
        };
        let took = begun.elapsed().as_millis();
        self.cut.store(0, Ordering::Relaxed);
        let (head, mut body) = answer.into_parts();
        if self.kind == Kind::Transcription && head.status == StatusCode::BAD_REQUEST {
            let words = Limited::new(body, MOST_WORDS).collect();
            let words = tokio::time::timeout_at(end, words).await;
            let words = words.ok().and_then(Result::ok);
            return self.refused(words.map(|w| w.to_bytes()).unwrap_or_default());
        }
        // The rest goes its own way: someone who reads slowly does not hold up this Mac, and the work on the
        // call of someone who has gone ends.
        let (to, from) = mpsc::unbounded_channel::<Result<Frame<Bytes>, BodyError>>();
        let unread = Arc::new(Unread {
            all: Arc::clone(&self.together.unread),
            most: self.together.most_unread,
            own: AtomicUsize::new(0),
        });
        let counts = Arc::clone(&unread);
        tokio::spawn(async move {
            let _until_the_end = (turn, working, way, risk, room);
            let copy = async {
                while let Some(frame) = body.frame().await {
                    let length = |f: &Frame<Bytes>| f.data_ref().map_or(0, Bytes::len);
                    if !counts.more(frame.as_ref().map_or(0, length)) {
                        let full = std::io::Error::from(std::io::ErrorKind::OutOfMemory);
                        let _ = to.send(Err(full.into()));
                        return;
                    }
                    if to.send(frame.map_err(Into::into)).is_err() {
                        return;
                    }
                }
            };
            tokio::select! {
                () = copy => {}
                () = to.closed() => {}
                () = tokio::time::sleep_until(end) => {
                    let late = std::io::Error::from(std::io::ErrorKind::TimedOut);
                    let _ = to.send(Err(late.into()));
                }
            }
        });
        let rest = UnboundedReceiverStream::new(from).map(move |frame| {
            if let Ok(Some(data)) = frame.as_ref().map(Frame::data_ref) {
                unread.fetched(data.len());
            }
            frame
        });
        let mut answer = Response::new(BodyExt::boxed(StreamBody::new(rest)));
        *answer.status_mut() = head.status;
        if let Some(form) = head.headers.get(CONTENT_TYPE) {
            answer.headers_mut().insert(CONTENT_TYPE, form.clone());
        }
        if head.status.is_success() {
            let headers = answer.headers_mut();
            headers.insert(ON, HeaderValue::from_static(self.on));
            let took = HeaderValue::from_str(&took.to_string());
            match (self.kind, took) {
                (Kind::Transcription, Ok(took)) => {
                    headers.insert(COMPUTE, took);
                    self.says_how_long(headers);
                }
                (Kind::Speech, Ok(took)) => drop(headers.insert(FIRST_SOUND, took)),
                _ => {}
            }
        }
        answer
    }

    /// What `ai-sound` says about a call that is wrong. When the sound is only too long for this Mac, the door
    /// reads it in a header.
    fn refused(&self, words: Bytes) -> Answer {
        let said = serde_json::from_slice::<serde_json::Value>(&words).unwrap_or_default();
        let said = said["error"]["message"].as_str().unwrap_or_default();
        let too_long = said.starts_with(TOO_LONG);
        let mut answer = Response::new(Full::from(words).map_err(|e| match e {}).boxed());
        *answer.status_mut() = StatusCode::BAD_REQUEST;
        let headers = answer.headers_mut();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        if too_long {
            self.says_how_long(headers);
        }
        answer
    }

    fn says_how_long(&self, headers: &mut HeaderMap) {
        if self.longest_sound < LONGEST_SOUND {
            headers.insert(TAKES, self.longest_sound.as_secs().into());
        }
    }

    async fn is_loaded(&self) -> bool {
        let ask = async {
            let r = Request::get(READY).header(HOST, "localhost");
            ask(&self.socket, r.body(Full::default())?).await
        };
        match tokio::time::timeout(HEALTH, ask).await {
            Ok(Ok((answer, _way))) => answer.status().is_success(),
            _ => false,
        }
    }

    fn was_cut(&self) {
        if self.cut.fetch_add(1, Ordering::Relaxed) + 1 >= CUT_IN_A_ROW {
            self.broken.send_replace(true);
        }
    }
}

/// One of the calls that the program works on.
struct Working(watch::Sender<usize>);

impl Working {
    fn begin(all: &watch::Sender<usize>) -> Self {
        all.send_modify(|n| *n += 1);
        Self(all.clone())
    }
}

impl Drop for Working {
    fn drop(&mut self) {
        self.0.send_modify(|n| *n -= 1);
    }
}

/// One request over a connection of its own, which ends with what comes back here: that is how whisper.cpp and
/// llama.cpp learn that nobody wants the answer any more.
async fn ask(
    socket: &std::path::Path,
    request: Request<Full<Bytes>>,
) -> Result<(Response<Incoming>, JoinSet<()>), BodyError> {
    let way = UnixStream::connect(socket).await?;
    let (mut sender, connection) = hyper::client::conn::http1::handshake(TokioIo::new(way)).await?;
    let mut way = JoinSet::new();
    way.spawn(async move {
        let _ = connection.await;
    });
    Ok((sender.send_request(request).await?, way))
}

fn words(text: &'static str) -> Body {
    Full::from(text).map_err(|e| match e {}).boxed()
}

/// An error in the form of OpenAI's API, as the programs themselves write it.
fn refuse(status: StatusCode, message: &str) -> Answer {
    let said = serde_json::json!({"error": {"message": message}}).to_string();
    let mut answer = Response::new(Full::from(said).map_err(|e| match e {}).boxed());
    *answer.status_mut() = status;
    let json = HeaderValue::from_static("application/json");
    answer.headers_mut().insert(CONTENT_TYPE, json);
    answer
}

/// The door asks another copy then.
fn busy() -> Answer {
    let mut answer = refuse(
        StatusCode::SERVICE_UNAVAILABLE,
        "This computer is needed for something else now.",
    );
    let soon = HeaderValue::from_static("5");
    answer.headers_mut().insert(RETRY_AFTER, soon);
    answer
}
