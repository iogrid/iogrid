//! The service's end of a line, made up for the tests of this crate. The real one is tested together with this
//! end in `cmd/program-gateway/line_integration_test.go` of build-gateway.

use std::sync::Arc;
use std::time::Duration;

use bytes::{Bytes, BytesMut};
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Empty, Full};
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
use crate::serve::{serve, Line, Within};
use crate::{Helping, Helps, Key, Message, Said, Why, Wish, PATH, PROTOCOL};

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
    let (ws, key, help) = greeted(listener).await;
    assert_eq!(help, None);
    (ws, key)
}

async fn greeted(listener: &TcpListener) -> (Ws, Option<Key>, Option<Helping>) {
    let mut ws = next(listener, StatusCode::SWITCHING_PROTOCOLS)
        .await
        .unwrap();
    match timeout(SOON, ws.next()).await.unwrap() {
        Some(Ok(WsMessage::Text(text))) => match Message::read(&text) {
            Ok(Message::Hello {
                key,
                help,
                help_others: others,
                ..
            }) => (ws, key, help.map(|place| Helping { place, others })),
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
        only(Programs::new()),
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
            only(Programs::new()),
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
}

impl Programs {
    fn new() -> Self {
        Self {
            dropped: Arc::new(Semaphore::new(0)),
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
}

/// A line without a network, and the service's end of it.
struct Service {
    requests: SendRequest<Body>,
    dropped: Arc<Semaphore>,
    up: watch::Receiver<bool>,
    served: JoinHandle<Option<Why>>,
    cut: Option<mpsc::Sender<()>>,
}

fn only(programs: Programs) -> Within {
    Within {
        door: Some(Arc::new(programs)),
        help: None,
    }
}

async fn service() -> Service {
    let programs = Programs::new();
    let dropped = programs.dropped.clone();
    let (theirs, ours) = tokio::io::duplex(64 << 10);
    let (up, stands) = watch::channel(false);
    let ws = WebSocketStream::from_raw_socket(Box::new(theirs) as _, Role::Client, None).await;
    let line = Line {
        number: 1,
        ws,
        stands: Stands::first(up),
    };
    let within = Within {
        help: Some(Arc::new(MadeUpHelp(watch::Sender::new(None)))),
        ..only(programs)
    };
    let served = tokio::spawn(serve(line, within, oneshot::channel().0, 1.0));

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
        serve(line, only(Programs::new()), oneshot::channel().0, 0.05),
    )
    .await
    .unwrap();
    assert!(
        why.is_none() && since.elapsed() >= Duration::from_millis(300),
        "{:?}",
        since.elapsed()
    );
}

/// It says what it was asked.
struct MadeUpHelp(watch::Sender<Option<Helping>>);

#[async_trait::async_trait]
impl Helps for MadeUpHelp {
    fn place(&self) -> watch::Receiver<Option<Helping>> {
        self.0.subscribe()
    }
    async fn answer(&self, wish: Wish, place: &str, question: &[u8]) -> Said {
        Said {
            status: if wish == Wish::Join { 409 } else { 200 },
            is_json: wish == Wish::Join,
            body: [format!("{wish:?} {place} ").as_bytes(), question].concat(),
        }
    }
}

#[tokio::test]
async fn questions_for_help_go_to_nobody_else() {
    let s = service().await;
    let send = |method: Method, path: &str, b: Body| {
        let ask = Request::builder()
            .method(method)
            .uri(format!("http://localhost{path}"));
        let mut requests = s.requests.clone();
        let sent = requests.send_request(ask.body(b).unwrap());
        async move {
            let (head, body) = timeout(SOON, sent).await.unwrap().unwrap().into_parts();
            let body = body.collect().await.unwrap().to_bytes();
            let kind = head
                .headers
                .get("content-type")
                .map(|v| v.to_str().unwrap().to_string());
            (
                head.status.as_u16(),
                kind,
                String::from_utf8(body.to_vec()).unwrap(),
            )
        }
    };
    let text = |b: &'static str| Full::new(Bytes::from(b)).map_err(|e| match e {}).boxed();
    let want = (409, Some("application/json".into()), "Join abc x".into());
    assert_eq!(
        send(Method::POST, "/v1/help/abc/join", text("x")).await,
        want
    );
    let binary = Some("application/octet-stream".to_string());
    let want = (200, binary.clone(), "Ask  y".into());
    assert_eq!(send(Method::POST, "/v1/help//ask", text("y")).await, want);
    // Too much of it is no question.
    let got = send(Method::POST, "/v1/help/abc/ask", body(3000)).await;
    assert_eq!(got, (200, binary, "Ask abc ".into()));
    for (method, path) in [
        (Method::GET, "/v1/help/abc/ask"),
        (Method::POST, "/v1/help/abc/else"),
        (Method::POST, "/v1/help/abc"),
    ] {
        let got = send(method, path, body(1)).await;
        assert_eq!(got, (404, None, String::new()), "{path}");
    }
}

#[tokio::test]
async fn a_new_line_says_where_it_helps_now() {
    for has_programs in [false, true] {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let help = Arc::new(MadeUpHelp(watch::Sender::new(None)));
        let (up, mut stands) = watch::channel(false);
        let programs = only(Programs::new());
        let within = Within {
            door: programs.door.filter(|_| has_programs),
            help: Some(help.clone()),
        };
        let mut keeper = Keeper::new(&url, "Bearer it".parse().unwrap(), within, up).unwrap();
        keeper.second = 0.1;
        let kept = tokio::spawn(async move { keeper.keep(&mut JoinSet::new()).await });
        let helping = |letter: &str, others| Helping {
            place: letter.repeat(32).try_into().unwrap(),
            others,
        };
        let place = |letter: &str| helping(letter, false);
        let mut number = 0;
        let mut welcome = |letter| {
            number += 1;
            Message::Welcome {
                number: number.try_into().unwrap(),
                key: key(letter),
            }
        };
        let mut first = None;
        if has_programs {
            let (mut ws, _) = hello(&listener).await;
            tell(&mut ws, welcome('A')).await;
            stands.wait_for(|up| *up).await.unwrap();
            first = Some(ws);
        } else {
            // Nothing needs a line.
            let none = timeout(Duration::from_millis(300), listener.accept()).await;
            assert!(none.is_err());
        }
        help.0.send_replace(Some(place("a")));
        let (mut second, with, help_at) = greeted(&listener).await;
        assert_eq!(
            (with, help_at),
            (first.is_some().then(|| key('A')), Some(place("a")))
        );
        // What was open on the older one goes on until the service ends it.
        assert_eq!(*stands.borrow(), has_programs);
        tell(&mut second, welcome('B')).await;
        stands.wait_for(|up| *up).await.unwrap();
        // Off and on again.
        help.0.send_replace(Some(place("b")));
        let (mut third, with, help_at) = greeted(&listener).await;
        assert_eq!((with, help_at), (Some(key('B')), Some(place("b"))));
        tell(&mut third, welcome('C')).await;
        // For other people too, at the same place, and only for its own person again.
        help.0.send_replace(Some(helping("b", true)));
        let (mut fourth, with, help_at) = greeted(&listener).await;
        assert_eq!((with, help_at), (Some(key('C')), Some(helping("b", true))));
        tell(&mut fourth, welcome('D')).await;
        help.0.send_replace(Some(place("b")));
        let (mut fifth, with, help_at) = greeted(&listener).await;
        assert_eq!((with, help_at), (Some(key('D')), Some(place("b"))));
        tell(&mut fifth, welcome('E')).await;
        // Nothing has changed: a second line would only end what is open on this one.
        help.0.send_replace(Some(place("b")));
        let none = timeout(Duration::from_millis(200), listener.accept()).await;
        assert!(none.is_err(), "another line opens");
        drop((first, second));
        help.0.send_replace(None);
        if has_programs {
            let (_ws, with) = hello(&listener).await;
            assert_eq!(with, Some(key('E')));
        } else {
            timeout(SOON, stands.wait_for(|up| !*up))
                .await
                .unwrap()
                .unwrap();
            let none = timeout(Duration::from_millis(300), listener.accept()).await;
            assert!(none.is_err());
        }
        assert!(!kept.is_finished());
        kept.abort();
    }
}
