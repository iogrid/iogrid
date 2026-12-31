//! One line that stands: the bytes of one HTTP/2 connection in which ioGrid asks and this computer answers.

use std::convert::Infallible;
use std::sync::Arc;

use bytes::{Bytes, BytesMut};
use futures_util::stream::{SplitSink, SplitStream};
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Empty};
use hyper::body::Incoming;
use hyper::header::{self, HeaderMap, HeaderName, HeaderValue};
use hyper::rt::Executor;
use hyper::{Request, Response, StatusCode, Uri, Version};
use hyper_util::rt::TokioIo;
use iogrid_workload_program::{Body, Door, RunId, Trouble};
use parking_lot::Mutex;
use tokio::io::{AsyncReadExt, AsyncWriteExt, ReadHalf, WriteHalf};
use tokio::sync::oneshot;
use tokio::task::JoinSet;
use tokio::time::{interval_at, timeout, Instant, MissedTickBehavior};
use tokio_tungstenite::tungstenite::Message as WsMessage;

use crate::keep::{Socket, Stands};
use crate::{help, Helps, Message, Why, GONE_AFTER, MAX_BINARY, MOVE_WITHIN, SIGN_EVERY};

/// The requests that are open at once on a line, as the service counts them: 128 for the programs of customers,
/// and 128 beside them for the owner's own devices (docs/contracts/vpn-v1.md, section 4).
const MOST: u32 = 256;
/// The questions for help with signing in beside them.
const MOST_QUESTIONS: u32 = 4;
/// How much of a request waits here for a program that reads slowly. Then its sender has to wait, and nobody
/// else: the whole line has room for all of them.
const PER_REQUEST: u32 = 256 << 10;
/// How much of an answer waits here for the line.
const PER_ANSWER: usize = 128 << 10;
/// The most that the headers of a request have.
const MAX_HEADERS: u32 = 64 << 10;
/// The most that those of an answer have, as HTTP/2 counts them. Our end takes 64 KB, and what is far over that
/// is for it a fault of the whole line and not of one request: then all programs here would lose theirs. So
/// this stays safely below. What comes after a body has 16 KB at most, by hyper.
const MAX_ANSWER_HEADERS: usize = 48 << 10;
/// The most that the name or the value of one of them has. HTTP/2 packs a letter that is rare into up to 28 bits
/// (RFC 7541, appendix B), hyper always packs, and a text that is packed longer than 64 KB is for our end a
/// fault of the whole line too.
const MAX_ANSWER_HEADER: usize = 16 << 10;

/// Where this computer says that an answer is its own and not the program's.
const SAY: HeaderName = HeaderName::from_static("iogrid-line");

/// A line that has its welcome.
pub(crate) struct Line {
    pub(crate) number: u64,
    pub(crate) ws: Socket,
    pub(crate) stands: Stands,
}

/// What answers behind the line.
#[derive(Clone)]
pub(crate) struct Within {
    /// To the programs. `None`: there are none here.
    pub(crate) door: Option<Arc<dyn Door>>,
    pub(crate) help: Option<Arc<dyn Helps>>,
}

/// Serves a line until it is over, and says why if the service said so. `moved` is told when a second line is
/// to be opened; this one then goes on for [`MOVE_WITHIN`] at most. All that is open ends with it.
pub(crate) async fn serve(
    line: Line,
    within: Within,
    moved: oneshot::Sender<()>,
    second: f64,
) -> Option<Why> {
    let _stands = line.stands;
    let (out, r#in) = line.ws.split();
    let (ours, its) = tokio::io::duplex(2 * MAX_BINARY);
    let (from_http, to_http) = tokio::io::split(ours);
    let tasks = Tasks::default();
    let http = hyper::server::conn::http2::Builder::new(tasks.clone())
        .max_concurrent_streams(MOST + MOST_QUESTIONS)
        .initial_stream_window_size(PER_REQUEST)
        .initial_connection_window_size(MOST * PER_REQUEST)
        .max_send_buf_size(PER_ANSWER)
        .max_header_list_size(MAX_HEADERS)
        // The other end is the service. Customers who give up often are no attack on this computer.
        .max_pending_accept_reset_streams(4 * MOST as usize)
        .max_local_error_reset_streams(None)
        .auto_date_header(false)
        .serve_connection(
            TokioIo::new(its),
            hyper::service::service_fn(move |request| {
                let within = within.clone();
                async move { Ok::<_, Infallible>(within.answer(request).await) }
            }),
        );
    let why = tokio::select! {
        why = hear(r#in, to_http, moved, second) => why,
        () = say(out, from_http, second) => None,
        ended = http => {
            tracing::debug!(?ended, "HTTP/2 on the line has ended");
            None
        }
    };
    tasks.end();
    why
}

/// Hears the service, and returns when the line is over.
async fn hear(
    mut from: SplitStream<Socket>,
    mut to_http: WriteHalf<tokio::io::DuplexStream>,
    moved: oneshot::Sender<()>,
    second: f64,
) -> Option<Why> {
    let mut moved = Some(moved);
    let mut until = None;
    loop {
        if until.is_some_and(|until| Instant::now() >= until) {
            return None;
        }
        // Only the time in which nothing comes counts, not what HTTP/2 takes for what is there.
        let message = timeout(GONE_AFTER.mul_f64(second), from.next()).await;
        match message.ok()??.ok()? {
            WsMessage::Binary(piece) => to_http.write_all(&piece).await.ok()?,
            WsMessage::Text(text) => match Message::read(&text) {
                Ok(Message::Alive) => {}
                Ok(Message::Move) => {
                    if let Some(moved) = moved.take() {
                        until = Some(Instant::now() + MOVE_WITHIN.mul_f64(second));
                        let _ = moved.send(());
                    }
                }
                Ok(Message::Bye { why }) => return Some(why),
                _ => return None,
            },
            WsMessage::Close(_) => return None,
            _ => {}
        }
    }
}

/// Sends the bytes of HTTP/2, and a sign of life all the time. It returns when the line is over.
async fn say(
    mut to: SplitSink<Socket, WsMessage>,
    mut from_http: ReadHalf<tokio::io::DuplexStream>,
    second: f64,
) {
    let every = SIGN_EVERY.mul_f64(second);
    let mut alive = interval_at(Instant::now() + every, every);
    alive.set_missed_tick_behavior(MissedTickBehavior::Delay);
    let mut piece = BytesMut::new();
    loop {
        piece.reserve(MAX_BINARY);
        let mut room = (&mut from_http).take(MAX_BINARY as u64);
        let message = tokio::select! {
            read = room.read_buf(&mut piece) => match read {
                Ok(0) | Err(_) => return,
                Ok(_) => WsMessage::Binary(piece.split().freeze()),
            },
            _ = alive.tick() => WsMessage::text(Message::Alive.write()),
        };
        if to.send(message).await.is_err() {
            return;
        }
    }
}

/// The requests of one line, which end with it.
#[derive(Clone, Default)]
struct Tasks(Arc<Mutex<JoinSet<()>>>);

impl Tasks {
    fn end(&self) {
        self.0.lock().abort_all();
    }
}

impl<F: std::future::Future<Output = ()> + Send + 'static> Executor<F> for Tasks {
    fn execute(&self, task: F) {
        let mut tasks = self.0.lock();
        while tasks.try_join_next().is_some() {}
        tasks.spawn(task);
    }
}

impl Within {
    async fn answer(&self, request: Request<Incoming>) -> Response<Body> {
        if let (Some(helps), Some((wish, place))) = (&self.help, help::target(&request)) {
            return help::answer(helps.as_ref(), wish, &place, request.into_body()).await;
        }
        match &self.door {
            Some(door) => answer(door.as_ref(), request).await,
            None => own(StatusCode::NOT_FOUND, "no-run"),
        }
    }
}

/// Lets one request in to its run.
async fn answer(door: &dyn Door, request: Request<Incoming>) -> Response<Body> {
    let Some((run, path)) = target(request.uri()) else {
        return own(StatusCode::NOT_FOUND, "no-run");
    };
    let (mut head, body) = request.into_parts();
    head.uri = path;
    head.version = Version::HTTP_11;
    head.extensions = Default::default();
    end_to_end(&mut head.headers);
    one_cookie(&mut head.headers);
    head.headers
        .insert(header::HOST, HeaderValue::from_static("localhost"));
    let request = Request::from_parts(head, body.map_err(Into::into).boxed());
    match door.request(&run, request).await {
        Ok(mut answer) if !answer.status().is_informational() => {
            end_to_end(answer.headers_mut());
            answer.headers_mut().remove(SAY);
            let size = size_of(answer.headers());
            if size > MAX_ANSWER_HEADERS || has_a_long_one(answer.headers()) {
                tracing::debug!(%run, size, "the headers of an answer are too large");
                return own(StatusCode::BAD_GATEWAY, "program");
            }
            answer
        }
        Err(Trouble::Gone) => own(StatusCode::NOT_FOUND, "no-run"),
        Ok(_) => own(StatusCode::BAD_GATEWAY, "program"),
        Err(trouble) => {
            tracing::debug!(%run, %trouble, "a program has not answered");
            own(StatusCode::BAD_GATEWAY, "program")
        }
    }
}

/// An answer of this computer and not of a program.
fn own(status: StatusCode, say: &'static str) -> Response<Body> {
    let mut answer = Response::new(Empty::<Bytes>::new().map_err(|e| match e {}).boxed());
    *answer.status_mut() = status;
    answer
        .headers_mut()
        .insert(SAY, HeaderValue::from_static(say));
    answer
}

/// Takes `/v1/runs/<run>/http<path and query>` apart.
fn target(uri: &Uri) -> Option<(RunId, Uri)> {
    let rest = uri.path_and_query()?.as_str().strip_prefix("/v1/runs/")?;
    let (run, path) = rest.split_once("/http")?;
    let run = RunId::try_from(run.to_owned()).ok()?;
    if !path.starts_with('/') {
        return None;
    }
    Some((run, Uri::builder().path_and_query(path).build().ok()?))
}

/// How HTTP/2 counts headers: 32 bytes more for each (RFC 9113, 6.5.2), and the status is one of them.
fn size_of(headers: &HeaderMap) -> usize {
    let each = headers.iter();
    let each = each.map(|(name, value)| name.as_str().len() + value.len() + 32);
    each.sum::<usize>() + ":status200".len() + 32
}

fn has_a_long_one(headers: &HeaderMap) -> bool {
    let mut all = headers.iter();
    all.any(|(name, value)| name.as_str().len().max(value.len()) > MAX_ANSWER_HEADER)
}

/// Takes out the headers that end at each hop (RFC 9110, 7.6.1).
fn end_to_end(headers: &mut HeaderMap) {
    let named: Vec<HeaderName> = headers
        .get_all(header::CONNECTION)
        .iter()
        .filter_map(|field| field.to_str().ok())
        .flat_map(|field| field.split(','))
        .filter_map(|name| name.trim().parse().ok())
        .collect();
    let always = [
        header::CONNECTION,
        header::PROXY_AUTHENTICATE,
        header::PROXY_AUTHORIZATION,
        header::TE,
        header::TRAILER,
        header::TRANSFER_ENCODING,
        header::UPGRADE,
        HeaderName::from_static("keep-alive"),
        HeaderName::from_static("proxy-connection"),
    ];
    for name in always.iter().chain(&named) {
        headers.remove(name);
    }
}

/// HTTP/2 may bring a cookie in parts, HTTP/1.1 has it in one (RFC 9113, 8.2.3).
fn one_cookie(headers: &mut HeaderMap) {
    let parts: Vec<&[u8]> = headers
        .get_all(header::COOKIE)
        .iter()
        .map(HeaderValue::as_bytes)
        .collect();
    if parts.len() > 1 {
        let one = parts.join(&b"; "[..]);
        match HeaderValue::from_bytes(&one) {
            Ok(one) => headers.insert(header::COOKIE, one),
            Err(_) => headers.remove(header::COOKIE),
        };
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_path_is_taken_apart() {
        let v: serde_json::Value = serde_json::from_str(include_str!(
            "../../../../docs/contracts/line-v1/vectors.json"
        ))
        .unwrap();
        for p in v["paths"].as_array().unwrap() {
            let text = |name: &str| p[name].as_str().unwrap();
            let (run, path) = target(&text("line").parse().unwrap()).unwrap();
            assert_eq!(
                (run.as_str(), path.to_string().as_str()),
                (text("run"), text("path"))
            );
        }
        let run = "0123456789abcdef0123456789abcdef";
        let (_, path) = target(
            &format!("/v1/runs/{run}/http//a/http/../%2e?b=//c")
                .parse()
                .unwrap(),
        )
        .unwrap();
        assert_eq!(path.to_string(), "//a/http/../%2e?b=//c");
        for wrong in [
            "/".into(),
            format!("/v1/runs/{run}"),
            format!("/v1/runs/{run}/http"),
            format!("/v1/runs/{run}/https"),
            format!("/v1/runs/{}/http/", &run[1..]),
            format!("/v1/runs/../{run}/http/"),
        ] {
            assert!(target(&wrong.parse().unwrap()).is_none(), "{wrong}");
        }
    }

    /// As golang.org/x/net/http2 counts them, with the status.
    #[test]
    fn headers_are_counted_as_http2_does() {
        let mut h = HeaderMap::new();
        assert_eq!(size_of(&h), 42);
        h.append("x-a", HeaderValue::from_static("12345"));
        h.append("x-a", HeaderValue::from_static(""));
        assert_eq!(size_of(&h), 42 + 40 + 35);
    }

    #[test]
    fn one_header_is_never_long() {
        let has = |name: usize, value: usize| {
            let mut h = HeaderMap::new();
            h.append("x-a", HeaderValue::from_static("1"));
            let name = HeaderName::from_bytes(&vec![b'`'; name]).unwrap();
            h.append(name, HeaderValue::from_bytes(&vec![0xf9; value]).unwrap());
            has_a_long_one(&h)
        };
        assert!(!has(MAX_ANSWER_HEADER, MAX_ANSWER_HEADER));
        assert!(has(1, MAX_ANSWER_HEADER + 1));
        assert!(has(MAX_ANSWER_HEADER + 1, 1));
    }

    #[test]
    fn headers_of_a_hop_stay_here() {
        let mut h = HeaderMap::new();
        for (name, value) in [
            ("connection", "x-one, close"),
            ("x-one", "1"),
            ("x-two", "2"),
            ("te", "trailers"),
            ("keep-alive", "5"),
            ("cookie", "a=1"),
            ("cookie", "b=2"),
        ] {
            h.append(name, HeaderValue::from_static(value));
        }
        end_to_end(&mut h);
        one_cookie(&mut h);
        assert_eq!(h.len(), 2, "{h:?}");
        assert_eq!(
            (&h["x-two"], &h["cookie"]),
            (
                &HeaderValue::from_static("2"),
                &HeaderValue::from_static("a=1; b=2")
            )
        );
    }
}
