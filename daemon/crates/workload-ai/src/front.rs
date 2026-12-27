//! What stands between the door of the service and a program: it lets one kind of call through, takes the whole
//! call in before the program hears of it, and gives this Mac to one call at a time. The next ones wait in line,
//! in the order in which they came. Nothing of a call is in a log or on the disk here.

use std::path::PathBuf;
use std::sync::atomic::{AtomicU32, AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use http_body_util::{BodyExt, Full, Limited, StreamBody};
use hyper::body::{Frame, Incoming};
use hyper::header::{HeaderValue, CONTENT_TYPE, HOST, RETRY_AFTER};
use hyper::service::service_fn;
use hyper::{Method, Request, Response, StatusCode};
use hyper_util::rt::TokioIo;
use iogrid_workload_program::{Body, BodyError};
use tokio::io::DuplexStream;
use tokio::net::UnixStream;
use tokio::sync::{mpsc, watch, Semaphore};
use tokio::task::JoinSet;
use tokio_stream::wrappers::UnboundedReceiverStream;
use tokio_stream::StreamExt;

use crate::list::{Kind, READY};

/// A call has to be here within this time.
const ARRIVES: Duration = Duration::from_secs(60);
/// For the question whether the program is ready.
const HEALTH: Duration = Duration::from_secs(4);
/// After so many calls in a row without the beginning of an answer, the program is taken for broken and ends.
const CUT_IN_A_ROW: u32 = 3;
/// An answer that nobody fetches has this much room in memory.
const MOST_ANSWER: usize = 64 << 20;
/// How long this Mac has worked on a call, without its way here and without the calls before it.
const COMPUTE: &str = "iogrid-compute-ms";
/// The same for a voice, until its first sound: the headers leave with it, and the rest follows as it is made.
const FIRST_SOUND: &str = "iogrid-first-sound-ms";
/// See [`crate::list::Model::works_on`].
const ON: &str = "iogrid-computed-on";
/// Between two of our own processes.
const PIPE: usize = 256 << 10;

/// One call at a time on this computer. It is fair: whoever came first is first.
pub(crate) type Turn = Arc<Semaphore>;

pub(crate) struct Front {
    socket: PathBuf,
    kind: Kind,
    /// What the program works on.
    on: &'static str,
    turn: Turn,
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
    pub(crate) fn new(socket: PathBuf, kind: Kind, on: &'static str, turn: Turn) -> Self {
        Self {
            socket,
            kind,
            on,
            turn,
            closed: watch::Sender::new(false),
            working: watch::Sender::new(0),
            cut: AtomicU32::new(0),
            broken: watch::Sender::new(false),
            longest: kind.longest(),
        }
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

    /// Lets nothing new in, and returns when the call that is worked on is over.
    pub(crate) async fn close(&self) {
        self.closed.send_replace(true);
        let _ = self.working.subscribe().wait_for(|n| *n == 0).await;
    }

    /// Returns when the program is taken for broken.
    pub(crate) async fn broken(&self) {
        let _ = self.broken.subscribe().wait_for(|b| *b).await;
    }

    async fn answer(self: Arc<Self>, request: Request<Incoming>) -> Answer {
        if request.method() == Method::GET && request.uri().path() == READY {
            return self.health().await;
        }
        if request.method() != Method::POST || request.uri().path() != self.kind.path() {
            return refuse(StatusCode::NOT_FOUND, "There is nothing here.");
        }
        let form = request.headers().get(CONTENT_TYPE).cloned();
        let body = Limited::new(request.into_body(), self.kind.most()).collect();
        // Before it has its turn: a slow line must not hold up the others.
        let body = match tokio::time::timeout(ARRIVES, body).await {
            Ok(Ok(body)) => body.to_bytes(),
            Ok(Err(e)) if e.is::<http_body_util::LengthLimitError>() => {
                return refuse(StatusCode::PAYLOAD_TOO_LARGE, "The request is too large.")
            }
            Ok(Err(_)) => return refuse(StatusCode::BAD_REQUEST, "The request broke off."),
            Err(_) => return refuse(StatusCode::REQUEST_TIMEOUT, "The request is too slow."),
        };
        let mut closed = self.closed.subscribe();
        let turn = tokio::select! {
            biased;
            _ = closed.wait_for(|c| *c) => return busy(),
            turn = Arc::clone(&self.turn).acquire_owned() => turn,
        };
        let Ok(turn) = turn else { return busy() };
        let mut call = Request::post(self.kind.path()).header(HOST, "localhost");
        if let Some(form) = form {
            call = call.header(CONTENT_TYPE, form);
        }
        let Ok(call) = call.body(Full::new(body)) else {
            return refuse(StatusCode::BAD_REQUEST, "The request cannot be read.");
        };
        let working = Working::begin(&self.working);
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
        // The rest goes its own way: someone who reads slowly does not hold up this Mac, and the work on the
        // call of someone who has gone ends.
        let (to, from) = mpsc::unbounded_channel::<Result<Frame<Bytes>, BodyError>>();
        let waits = Arc::new(AtomicUsize::new(0));
        let counts = Arc::clone(&waits);
        tokio::spawn(async move {
            let _until_the_end = (turn, working, way);
            let copy = async {
                while let Some(frame) = body.frame().await {
                    let length = |f: &Frame<Bytes>| f.data_ref().map_or(0, Bytes::len);
                    let more = frame.as_ref().map_or(0, length);
                    let much = counts.fetch_add(more, Ordering::Relaxed) > MOST_ANSWER;
                    if much || to.send(frame.map_err(Into::into)).is_err() {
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
                waits.fetch_sub(data.len(), Ordering::Relaxed);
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
                (Kind::Transcription, Ok(took)) => drop(headers.insert(COMPUTE, took)),
                (Kind::Speech, Ok(took)) => drop(headers.insert(FIRST_SOUND, took)),
                _ => {}
            }
        }
        answer
    }

    async fn health(&self) -> Answer {
        let ask = async {
            let r = Request::get(READY).header(HOST, "localhost");
            ask(&self.socket, r.body(Full::default())?).await
        };
        let ready = match tokio::time::timeout(HEALTH, ask).await {
            Ok(Ok((answer, _way))) => answer.status().is_success(),
            _ => false,
        };
        if ready && !*self.closed.borrow() {
            return Response::new(words("ok\n"));
        }
        refuse(StatusCode::SERVICE_UNAVAILABLE, "It is not ready yet.")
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
