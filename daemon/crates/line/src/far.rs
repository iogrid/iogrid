//! The service's end of a line, made up for the tests of this crate. The real one is tested together with this
//! end in `cmd/program-gateway/line_integration_test.go` of build-gateway.

use std::sync::Arc;
use std::time::Duration;

use bytes::{Bytes, BytesMut};
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Empty, Full, StreamBody};
use hyper::client::conn::http2::SendRequest;
use hyper::header::HeaderMap;
use hyper::{Method, Request, Response, StatusCode};
use hyper_util::rt::{TokioExecutor, TokioIo};
use iogrid_workload_program::{Body, Door, RunId, Trouble};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{mpsc, oneshot, watch, Semaphore};
use tokio::task::{JoinHandle, JoinSet};
use tokio::time::{timeout, Instant};
use tokio_tungstenite::tungstenite::handshake::server;
use tokio_tungstenite::tungstenite::protocol::Role;
use tokio_tungstenite::tungstenite::Message as WsMessage;
use tokio_tungstenite::WebSocketStream;

use crate::keep::{Keeper, Stands};
use crate::serve::{serve, Line};
use crate::{Key, Message, Why, PATH, PROTOCOL};

const SOON: Duration = Duration::from_secs(20);
const RUN: &str = "0123456789abcdef0123456789abcdef";

fn key(letter: char) -> Key {
    letter.to_string().repeat(43).try_into().unwrap()
}

type Ws = WebSocketStream<TcpStream>;

/// The next computer that comes, or `None` when the answer to it is `status`.
async fn next(listener: &TcpListener, status: StatusCode) -> Option<Ws> {
    let (tcp, _) = timeout(SOON, listener.accept()).await.unwrap().unwrap();
    #[allow(clippy::result_large_err)] // the library wants it so
    let check = |ask: &server::Request, mut answer: server::Response| {
        assert_eq!(ask.uri(), PATH);
        assert_eq!(ask.headers()["authorization"], "Bearer it");
        assert_eq!(ask.headers()["sec-websocket-protocol"], PROTOCOL);
        if status != StatusCode::SWITCHING_PROTOCOLS {
            return Err(Response::builder().status(status).body(None).unwrap());
        }
        answer
            .headers_mut()
            .insert("sec-websocket-protocol", PROTOCOL.parse().unwrap());
        Ok(answer)
    };
    tokio_tungstenite::accept_hdr_async(tcp, check).await.ok()
}

async fn hello(listener: &TcpListener) -> (Ws, Option<Key>) {
    let mut ws = next(listener, StatusCode::SWITCHING_PROTOCOLS)
        .await
        .unwrap();
    match timeout(SOON, ws.next()).await.unwrap() {
        Some(Ok(WsMessage::Text(text))) => match Message::read(&text) {
            Ok(Message::Hello { key, .. }) => (ws, key),
            other => panic!("{other:?}"),
        },
        other => panic!("{other:?}"),
    }
}

async fn tell(ws: &mut Ws, message: Message) {
    ws.send(WsMessage::text(message.write())).await.unwrap();
}

#[tokio::test]
async fn it_comes_again_as_the_contract_says() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}/", listener.local_addr().unwrap());
    let (up, mut stands) = watch::channel(true);
    let mut keeper = Keeper::new(
        &url,
        "Bearer it".parse().unwrap(),
        Arc::new(Programs::new()),
        up,
    )
    .unwrap();
    keeper.second = 0.05;
    let kept = tokio::spawn(async move { keeper.keep(&mut JoinSet::new()).await });

    assert!(next(&listener, StatusCode::SERVICE_UNAVAILABLE)
        .await
        .is_none());
    let (mut first, none) = hello(&listener).await;
    assert_eq!(none, None);
    assert!(!*stands.borrow_and_update());
    tell(
        &mut first,
        Message::Welcome {
            number: 1.try_into().unwrap(),
            key: key('A'),
        },
    )
    .await;
    timeout(SOON, stands.wait_for(|up| *up))
        .await
        .unwrap()
        .unwrap();
    drop(first);
    timeout(SOON, stands.wait_for(|up| !*up))
        .await
        .unwrap()
        .unwrap();

    // The answer to its key is lost. It says that key again, hears that it is spent, and comes at once without.
    let (lost, with) = hello(&listener).await;
    assert_eq!(with, Some(key('A')));
    drop(lost);
    let (mut spent, with) = hello(&listener).await;
    assert_eq!(with, Some(key('A')));
    tell(&mut spent, Message::Bye { why: Why::Key }).await;
    let (mut old, none) = hello(&listener).await;
    assert_eq!(none, None);
    tell(
        &mut old,
        Message::Welcome {
            number: 4.try_into().unwrap(),
            key: key('B'),
        },
    )
    .await;

    // Told to move, it opens a second line while the first one stands.
    tell(&mut old, Message::Move).await;
    assert!(next(&listener, StatusCode::SERVICE_UNAVAILABLE)
        .await
        .is_none());
    let (mut new, with) = hello(&listener).await;
    assert_eq!(with, Some(key('B')));
    assert!(*stands.borrow());
    tell(&mut old, Message::Alive).await;
    tell(
        &mut new,
        Message::Welcome {
            number: 5.try_into().unwrap(),
            key: key('C'),
        },
    )
    .await;
    // On the old line this means nothing, on the newest that another program has it.
    tell(&mut old, Message::Bye { why: Why::Replaced }).await;
    let until = Instant::now() + Duration::from_millis(500);
    while Instant::now() < until {
        tell(&mut new, Message::Alive).await;
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
    assert!(*stands.borrow() && !kept.is_finished());
    tell(&mut new, Message::Bye { why: Why::Replaced }).await;
    timeout(SOON, kept).await.unwrap().unwrap();
}

#[tokio::test]
async fn it_stays_away_for_a_while() {
    for unknown in [true, false] {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let up = watch::Sender::new(false);
        let mut keeper = Keeper::new(
            &url,
            "Bearer it".parse().unwrap(),
            Arc::new(Programs::new()),
            up,
        )
        .unwrap();
        keeper.second = 0.02;
        let kept = tokio::spawn(async move { keeper.keep(&mut JoinSet::new()).await });
        let least = if unknown {
            assert!(next(&listener, StatusCode::UNAUTHORIZED).await.is_none());
            Duration::from_secs(12)
        } else {
            let (mut ws, _) = hello(&listener).await;
            tell(&mut ws, Message::Bye { why: Why::Words }).await;
            Duration::from_millis(1200)
        };
        let since = Instant::now();
        next(&listener, StatusCode::SERVICE_UNAVAILABLE).await;
        assert!(
            since.elapsed() >= least,
            "again after {:?}",
            since.elapsed()
        );
        kept.abort();
    }
}

/// Programs that each do one thing, by the path.
struct Programs {
    /// The requests that were given up.
    dropped: Arc<Semaphore>,
    /// This computer has a direct way.
    direct: bool,
}

impl Programs {
    fn new() -> Self {
        Self {
            dropped: Arc::new(Semaphore::new(0)),
            direct: true,
        }
    }
}

struct Dropped(Arc<Semaphore>);
impl Drop for Dropped {
    fn drop(&mut self) {
        self.0.add_permits(1);
    }
}

fn body(size: usize) -> Body {
    Full::new(Bytes::from(vec![b'x'; size]))
        .map_err(|e| match e {})
        .boxed()
}

#[async_trait::async_trait]
impl Door for Programs {
    async fn request(&self, run: &RunId, r: Request<Body>) -> Result<Response<Body>, Trouble> {
        assert_eq!(run.as_str(), RUN);
        assert_eq!(r.headers()["host"], "localhost");
        match r.uri().path() {
            "/never" => {
                let _dropped = Dropped(self.dropped.clone());
                let _body = r.into_body();
                std::future::pending().await
            }
            "/gone" => Err(Trouble::Gone),
            "/broken" => Err(Trouble::Here("it fell over".into())),
            "/early" => Ok(Response::builder().status(413).body(body(5)).unwrap()),
            "/large" => Ok(Response::new(body(8 << 20))),
            "/fake" => Ok(Response::builder()
                .header("iogrid-line", "no-run")
                .header("connection", "x-hop")
                .header("x-hop", "1")
                .header("x-other", format!("{:?}", r.headers().get("x-hop")))
                .body(body(0))
                .unwrap()),
            _ => Ok(Response::new(r.into_body())), // as it comes
        }
    }

    async fn direct(&self, run: &RunId, request: Body) -> Option<Response<Body>> {
        self.direct.then(|| {
            assert_eq!(run.as_str(), RUN);
            Response::new(request)
        })
    }
}

/// A line without a network, and the service's end of it.
struct Service {
    requests: SendRequest<Body>,
    dropped: Arc<Semaphore>,
    up: watch::Receiver<bool>,
    served: JoinHandle<Option<Why>>,
    cut: Option<mpsc::Sender<()>>,
}

async fn service() -> Service {
    service_of(Programs::new()).await
}

async fn service_of(programs: Programs) -> Service {
    let dropped = programs.dropped.clone();
    let (theirs, ours) = tokio::io::duplex(64 << 10);
    let (up, stands) = watch::channel(false);
    let ws = WebSocketStream::from_raw_socket(Box::new(theirs) as _, Role::Client, None).await;
    let line = Line {
        number: 1,
        ws,
        stands: Stands::first(up),
    };
    let served = tokio::spawn(serve(line, Arc::new(programs), oneshot::channel().0, 1.0));

    let ws = WebSocketStream::from_raw_socket(ours, Role::Server, None).await;
    let (mut out, mut r#in) = ws.split();
    let (http, bytes) = tokio::io::duplex(64 << 10);
    let (mut from_http, mut to_http) = tokio::io::split(bytes);
    let (cut, mut is_cut) = mpsc::channel::<()>(1);
    tokio::spawn(async move {
        let hear = async {
            while let Some(Ok(message)) = r#in.next().await {
                if let WsMessage::Binary(piece) = message {
                    to_http.write_all(&piece).await.unwrap();
                }
            }
        };
        let say = async {
            let mut every = tokio::time::interval(Duration::from_secs(1));
            loop {
                let mut piece = BytesMut::with_capacity(16 << 10);
                let message = tokio::select! {
                    n = from_http.read_buf(&mut piece) => match n { Ok(0) | Err(_) => return, _ => WsMessage::Binary(piece.freeze()) },
                    _ = every.tick() => WsMessage::text(Message::Alive.write()),
                };
                if out.send(message).await.is_err() {
                    return;
                }
            }
        };
        tokio::select! { () = hear => {}, () = say => {}, _ = is_cut.recv() => {} }
    });
    let (requests, connection) = hyper::client::conn::http2::Builder::new(TokioExecutor::new())
        .initial_stream_window_size(256 << 10)
        .initial_connection_window_size(64 << 20)
        .handshake(TokioIo::new(http))
        .await
        .unwrap();
    tokio::spawn(connection);
    Service {
        requests,
        dropped,
        up: stands,
        served,
        cut: Some(cut),
    }
}

impl Service {
    async fn ask(&self, method: Method, path: &str, b: Body) -> Response<hyper::body::Incoming> {
        let ask = Request::builder()
            .method(method)
            .uri(format!("http://localhost/v1/runs/{RUN}/http{path}"))
            .header("x-hop", "2")
            .body(b)
            .unwrap();
        timeout(SOON, self.requests.clone().send_request(ask))
            .await
            .unwrap()
            .unwrap()
    }

    async fn echo(&self, size: usize) {
        let answer = self.ask(Method::POST, "/echo", body(size)).await;
        let got = timeout(SOON, answer.into_body().collect())
            .await
            .unwrap()
            .unwrap()
            .to_bytes();
        assert_eq!(got.len(), size);
    }
}

#[tokio::test]
async fn an_answer_is_the_programs_or_says_so() {
    let s = service().await;
    for (path, status, says) in [
        ("/gone", 404, Some("no-run")),
        ("/broken", 502, Some("program")),
        ("/fake", 200, None),
        ("/early", 413, None),
    ] {
        let answer = s.ask(Method::GET, path, body(0)).await;
        let h: &HeaderMap = answer.headers();
        assert_eq!(
            (
                answer.status().as_u16(),
                h.get("iogrid-line").map(|v| v.to_str().unwrap())
            ),
            (status, says),
            "{path}"
        );
        assert!(
            h.get("x-hop").is_none() && h.get("connection").is_none() && h.get("date").is_none(),
            "{h:?}"
        );
    }
    let ask = Request::get("http://localhost/elsewhere")
        .body(Empty::new().map_err(|e| match e {}).boxed())
        .unwrap();
    let answer = s.requests.clone().send_request(ask).await.unwrap();
    assert_eq!(
        (answer.status().as_u16(), &answer.headers()["iogrid-line"]),
        (404, &"no-run".parse().unwrap())
    );
}

/// What introduces somebody stays open in both directions, and takes nothing from the requests to the programs.
#[tokio::test]
async fn a_direct_way_is_passed_on() {
    let introduce = |b: Body| {
        Request::post(format!("http://localhost/v1/runs/{RUN}/direct"))
            .body(b)
            .unwrap()
    };
    let s = service().await;
    let mut open = Vec::new();
    for _ in 0..128 {
        let (say, heard) = mpsc::channel::<Bytes>(1);
        let words = futures_util::stream::unfold(heard, |mut heard| async {
            let word = heard.recv().await?;
            Some((Ok(hyper::body::Frame::data(word)), heard))
        });
        let ask = introduce(BodyExt::boxed(StreamBody::new(words)));
        let answer = timeout(SOON, s.requests.clone().send_request(ask));
        open.push((say, answer.await.unwrap().unwrap()));
    }
    s.echo(1 << 20).await;
    for word in ["one", "two"] {
        for (say, answer) in &mut open {
            say.send(word.into()).await.unwrap();
            let got = timeout(SOON, answer.body_mut().frame()).await.unwrap();
            assert_eq!(got.unwrap().unwrap().into_data().unwrap(), word);
        }
    }
    // Only so, and only where there is one.
    let get = Request::get(format!("http://localhost/v1/runs/{RUN}/direct"));
    let answer = s.requests.clone().send_request(get.body(body(0)).unwrap());
    assert_eq!(answer.await.unwrap().status(), 404);
    let old = service_of(Programs {
        direct: false,
        ..Programs::new()
    });
    let old = old.await;
    let answer = old.requests.clone().send_request(introduce(body(0)));
    let answer = answer.await.unwrap();
    assert_eq!(
        (answer.status().as_u16(), &answer.headers()["iogrid-line"]),
        (404, &"no-run".parse().unwrap())
    );
}

#[tokio::test]
async fn nobody_waits_for_somebody_elses_program() {
    let s = service().await;
    let mut open = Vec::new();
    for _ in 0..16 {
        // An answer that nobody reads, and one that comes before its request is read.
        open.push(s.ask(Method::GET, "/large", body(0)).await);
        open.push(s.ask(Method::POST, "/early", body(8 << 20)).await);
    }
    let mut never = JoinSet::new();
    for _ in 0..16 {
        // Requests that no program reads.
        let mut requests = s.requests.clone();
        let ask = Request::post(format!("http://localhost/v1/runs/{RUN}/http/never"))
            .body(body(8 << 20))
            .unwrap();
        never.spawn(async move { requests.send_request(ask).await });
    }
    for _ in 0..20 {
        s.echo(1 << 20).await;
    }
    // Given up by its customer, a request is given up here.
    never.abort_all();
    let _ = timeout(SOON, s.dropped.acquire_many(16))
        .await
        .unwrap()
        .unwrap();
    for answer in open.iter_mut().step_by(2) {
        let mut size = 0;
        while let Some(piece) = timeout(SOON, answer.body_mut().frame()).await.unwrap() {
            size += piece.unwrap().into_data().unwrap().len();
        }
        assert_eq!(size, 8 << 20);
    }
}

#[tokio::test]
async fn all_that_is_open_ends_with_the_line() {
    let mut s = service().await;
    assert!(*s.up.borrow_and_update());
    let mut requests = s.requests.clone();
    let ask = Request::get(format!("http://localhost/v1/runs/{RUN}/http/never"))
        .body(body(0))
        .unwrap();
    let never = tokio::spawn(async move { requests.send_request(ask).await });
    s.echo(1).await;
    drop(s.cut.take());
    assert_eq!(timeout(SOON, s.served).await.unwrap().unwrap(), None);
    let _ = timeout(SOON, s.dropped.acquire()).await.unwrap().unwrap();
    assert!(!*s.up.borrow_and_update());
    assert!(timeout(SOON, never).await.unwrap().unwrap().is_err());
}

#[tokio::test]
async fn silence_ends_it() {
    let (theirs, _ours) = tokio::io::duplex(64 << 10);
    let ws = WebSocketStream::from_raw_socket(Box::new(theirs) as _, Role::Client, None).await;
    let line = Line {
        number: 1,
        ws,
        stands: Stands::first(watch::Sender::new(false)),
    };
    let since = Instant::now();
    let why = timeout(
        SOON,
        serve(line, Arc::new(Programs::new()), oneshot::channel().0, 0.05),
    )
    .await
    .unwrap();
    assert!(
        why.is_none() && since.elapsed() >= Duration::from_millis(300),
        "{:?}",
        since.elapsed()
    );
}
