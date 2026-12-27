//! A computer at home, for the tests of the customer's end (coordinator/direct). Everything around it is
//! made up: the line is plain HTTP/2 on this computer, the network is a program that plays the routers, and the
//! program of the customer is a few lines here.
//!
//! It takes its settings from the environment: `INTERNET` (host:port of the made-up network, or nothing for the
//! real one), `ADDRESS` (ours in there), `OPENED` (a port that the router has opened), `RATE` (`cubic`
//! or `bbr`, else our own). Its first line of output has the address of the line and that of the program.

use std::convert::Infallible;
use std::env::var;
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use bytes::Bytes;
use http_body_util::{BodyExt, Full, StreamBody};
use hyper::body::{Frame, Incoming};
use hyper::{Request, Response, StatusCode};
use hyper_util::rt::{TokioExecutor, TokioIo};
use iogrid_direct::made_up::Net;
use iogrid_direct::{Config, Home, Port, Rate};
use iogrid_workload_program::{Body, Door, RunId, Stream, Trouble};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};

type Failure = Box<dyn std::error::Error + Send + Sync>;

/// The program: it answers HTTP on one port of this computer, and a run whose id begins with `dead` has none.
struct Program(std::net::SocketAddr);

#[async_trait]
impl Port for Program {
    async fn connect(&self, run: &RunId) -> Result<Box<dyn Stream>, Trouble> {
        if run.as_str().starts_with("dead") {
            return Err(Trouble::Gone);
        }
        let way = TcpStream::connect(self.0).await;
        let way = way.map_err(|e| Trouble::Here(e.to_string()))?;
        way.set_nodelay(true)
            .map_err(|e| Trouble::Here(e.to_string()))?;
        Ok(Box::new(way))
    }
}

#[async_trait]
impl Door for Program {
    async fn request(&self, run: &RunId, r: Request<Body>) -> Result<Response<Body>, Trouble> {
        let way = self.connect(run).await?;
        let http = hyper::client::conn::http1::handshake(TokioIo::new(way)).await;
        let (mut to, connection) = http.map_err(|e| Trouble::Here(e.to_string()))?;
        tokio::spawn(connection);
        let answer = to.send_request(r).await;
        let answer = answer.map_err(|e| Trouble::Here(e.to_string()))?;
        Ok(answer.map(|b| b.map_err(Into::into).boxed()))
    }
}

/// What the program of the customer does.
async fn program(r: Request<Incoming>) -> Result<Response<Body>, Infallible> {
    let whole = |b: Bytes| Full::new(b).map_err(|e| match e {}).boxed();
    let path = r.uri().path().to_owned();
    let answer = match path.as_str() {
        // As many bytes as the path says; each block of eight has its number, so that a lost or a doubled one
        // is found.
        p if p.starts_with("/bytes/") => {
            let size: u64 = p[7..].parse().unwrap_or(0);
            let blocks = (0..size / 65536).map(|n| {
                let block: Vec<u8> = (n * 8192..(n + 1) * 8192)
                    .flat_map(u64::to_be_bytes)
                    .collect();
                Ok::<_, Failure>(Frame::data(Bytes::from(block)))
            });
            BodyExt::boxed(StreamBody::new(Blocks(blocks)))
        }
        // A header of as many bytes as the path says.
        p if p.starts_with("/header/") => {
            let long = "x".repeat(p[8..].parse().unwrap_or(0));
            let answer = Response::builder().header("x-long", long);
            return Ok(answer.body(whole(Bytes::new())).unwrap_or_default());
        }
        // A piece every 100 ms, with its number.
        "/ticks" => {
            let (to, from) = tokio::sync::mpsc::channel(1);
            tokio::spawn(async move {
                for n in 0.. {
                    let piece = Bytes::from(format!("{n}\n"));
                    if to.send(Ok::<_, Failure>(Frame::data(piece))).await.is_err() {
                        return;
                    }
                    tokio::time::sleep(Duration::from_millis(100)).await;
                }
            });
            BodyExt::boxed(StreamBody::new(Channel(from)))
        }
        "/upgrade" => {
            tokio::spawn(async move {
                let Ok(both) = hyper::upgrade::on(r).await else {
                    return;
                };
                let (mut from, mut to) = tokio::io::split(TokioIo::new(both));
                let _ = tokio::io::copy(&mut from, &mut to).await;
            });
            let answer = Response::builder()
                .status(StatusCode::SWITCHING_PROTOCOLS)
                .header("connection", "upgrade")
                .header("upgrade", "echo");
            return Ok(answer.body(whole(Bytes::new())).unwrap_or_default());
        }
        "/v1/chat/completions" => {
            let q = r
                .into_body()
                .collect()
                .await
                .map(|b| b.to_bytes())
                .unwrap_or_default();
            let asked = String::from_utf8_lossy(&q).into_owned();
            let usage = r#""usage":{"prompt_tokens":1200,"completion_tokens":2100}"#;
            if !asked.contains(r#""stream":true"#) {
                let text =
                    format!(r#"{{"choices":[{{"message":{{"content":"hello"}}}}],{usage}}}"#);
                return Ok(Response::new(whole(text.into())));
            }
            let kind = hyper::header::HeaderValue::from_static("text/event-stream");
            if asked.contains("without end") {
                let (to, from) = tokio::sync::mpsc::channel(1);
                tokio::spawn(async move {
                    let piece = "data: {\"choices\":[{\"delta\":{\"content\":\"on\"}}]}\n\n";
                    let piece = Bytes::from_static(piece.as_bytes());
                    while to
                        .send(Ok::<_, Failure>(Frame::data(piece.clone())))
                        .await
                        .is_ok()
                    {
                        tokio::time::sleep(Duration::from_millis(5)).await;
                    }
                });
                let mut answer = Response::new(BodyExt::boxed(StreamBody::new(Channel(from))));
                answer.headers_mut().insert("content-type", kind);
                return Ok(answer);
            }
            let events = format!(
                "data: {{\"choices\":[{{\"delta\":{{\"content\":\"hel\"}}}}]}}\n\ndata: {{\"choices\":[{{\"delta\":{{\"content\":\"lo\"}}}}]}}\n\ndata: {{\"choices\":[],{usage}}}\n\ndata: [DONE]\n\n"
            );
            let mut answer = Response::new(whole(events.into()));
            answer.headers_mut().insert("content-type", kind);
            return Ok(answer);
        }
        // Everything else says what it got.
        _ => {
            let head = format!(
                "{} {} host={}\n",
                r.method(),
                r.uri(),
                r.headers()
                    .get("host")
                    .and_then(|h| h.to_str().ok())
                    .unwrap_or("")
            );
            let body = r
                .into_body()
                .collect()
                .await
                .map(|b| b.to_bytes())
                .unwrap_or_default();
            whole([head.as_bytes(), &body].concat().into())
        }
    };
    Ok(Response::new(answer))
}

struct Blocks<I>(I);

impl<I: Iterator + Unpin> futures_core::Stream for Blocks<I> {
    type Item = I::Item;
    fn poll_next(
        mut self: std::pin::Pin<&mut Self>,
        _: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Option<I::Item>> {
        std::task::Poll::Ready(self.0.next())
    }
}

struct Channel<T>(tokio::sync::mpsc::Receiver<T>);

impl<T> futures_core::Stream for Channel<T> {
    type Item = T;
    fn poll_next(
        mut self: std::pin::Pin<&mut Self>,
        cx: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Option<T>> {
        self.0.poll_recv(cx)
    }
}

/// The line: `POST /v1/runs/<run>/direct`, and `/v1/runs/<run>/http/…` as it is without a direct way.
async fn line(
    home: Home,
    door: Arc<Program>,
    r: Request<Incoming>,
) -> Result<Response<Body>, Infallible> {
    let (head, body) = r.into_parts();
    let body: Body = body.map_err(Into::into).boxed();
    let empty = |status| {
        let mut r = Response::new(Full::default().map_err(|e| match e {}).boxed());
        *r.status_mut() = status;
        r
    };
    let path = head
        .uri
        .path_and_query()
        .map(|p| p.as_str().to_owned())
        .unwrap_or_default();
    let target = path
        .strip_prefix("/v1/runs/")
        .and_then(|p| p.split_once('/'));
    let Some((run, rest)) = target else {
        return Ok(empty(StatusCode::NOT_FOUND));
    };
    let Ok(run) = RunId::try_from(run.to_owned()) else {
        return Ok(empty(StatusCode::NOT_FOUND));
    };
    if rest == "direct" {
        return Ok(home.pipe(&run, body).await);
    }
    let Some(path) = rest.strip_prefix("http") else {
        return Ok(empty(StatusCode::NOT_FOUND));
    };
    let request = Request::builder()
        .method(head.method)
        .uri(path)
        .header("host", "localhost")
        .body(body);
    match request {
        Ok(request) => Ok(match door.request(&run, request).await {
            Ok(answer) => answer,
            Err(_) => empty(StatusCode::BAD_GATEWAY),
        }),
        Err(_) => Ok(empty(StatusCode::BAD_REQUEST)),
    }
}

#[tokio::main]
async fn main() -> Result<(), Failure> {
    tracing_subscriber::fmt()
        .with_env_filter(tracing_subscriber::EnvFilter::from_default_env())
        .with_writer(std::io::stderr)
        .init();
    let programs = TcpListener::bind("127.0.0.1:0").await?;
    let door = Arc::new(Program(programs.local_addr()?));
    tokio::spawn(async move {
        while let Ok((conn, _)) = programs.accept().await {
            let _ = conn.set_nodelay(true);
            let serve = hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(conn), hyper::service::service_fn(program))
                .with_upgrades();
            tokio::spawn(serve);
        }
    });
    let home = match var("INTERNET") {
        Ok(internet) => {
            let net = Net::new(internet.parse()?, var("ADDRESS")?.parse()?).await?;
            let opened = var("OPENED").ok().map(|a| a.parse()).transpose()?;
            let rate = match var("RATE").as_deref() {
                Ok("cubic") => Rate::Cubic,
                Ok("bbr") => Rate::Bbr,
                _ => Rate::Measured,
            };
            Home::start_made_up(door.clone(), net, opened, rate, var("HIDDEN").is_ok())?
        }
        Err(_) => {
            let (ask_router, hidden) = (false, var("HIDDEN").is_ok());
            Home::start(door.clone(), Config { ask_router, hidden })?
        }
    };
    let lines = TcpListener::bind("127.0.0.1:0").await?;
    let mut out = tokio::io::stdout();
    out.write_all(format!("{} {}\n", lines.local_addr()?, door.0).as_bytes())
        .await?;
    out.flush().await?;
    // It ends with the one that has started it.
    tokio::spawn(async {
        let _ = tokio::io::stdin().read(&mut [0]).await;
        std::process::exit(0);
    });
    loop {
        let (conn, _) = lines.accept().await?;
        conn.set_nodelay(true)?;
        let (home, door) = (home.clone(), door.clone());
        let serve = hyper::server::conn::http2::Builder::new(TokioExecutor::new())
            .initial_stream_window_size(256 << 10)
            .initial_connection_window_size(32 << 20)
            .max_send_buf_size(128 << 10)
            .serve_connection(
                TokioIo::new(conn),
                hyper::service::service_fn(move |r| line(home.clone(), door.clone(), r)),
            );
        tokio::spawn(serve);
    }
}
