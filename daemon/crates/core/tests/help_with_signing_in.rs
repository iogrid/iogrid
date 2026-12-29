//! An iPhone asks a Mac over a real line, and no value, key, nonce or place gets into a log, an error or what
//! `Debug` prints. The test reads all that is written meanwhile, with `RUST_LOG=trace`, at which every library says
//! everything. It is the only one of this file: `tracing` remembers for the whole process whether anybody listens.
//!
//! The iPhone here is written after the text of the contract, and knows nothing of the crate.

use std::io::Write;
use std::sync::Arc;

use async_trait::async_trait;
use bytes::{Bytes, BytesMut};
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Full};
use hyper::client::conn::http2::SendRequest;
use hyper::Request;
use hyper_util::rt::{TokioExecutor, TokioIo};
use iogrid_line::{Message, PROTOCOL};
use iogrid_pass::{decode, encode};
use iogrid_sign_in_help::{Help, No, ThisMac, FILE};
use parking_lot::Mutex;
use ring::hmac;
use ring::signature::{Ed25519KeyPair, KeyPair};
use serde_json::{json, Value};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::watch;
use tokio_tungstenite::tungstenite::handshake::server;
use tokio_tungstenite::tungstenite::Message as WsMessage;
use zeroize::Zeroizing;

const VALUES: &str = r#"{"one_time_password":"bWFkZS11cC1wYXNzd29yZA==","machine_id":"bWFkZS11cC1tYWNoaW5l","serial_number":"MADEUP000001","version":1,"time":1800000000}"#;

struct MadeUp(Mutex<Option<No>>);

#[async_trait]
impl ThisMac for MadeUp {
    async fn values(&self) -> Result<Zeroizing<Vec<u8>>, No> {
        match *self.0.lock() {
            Some(no) => Err(no),
            None => Ok(Zeroizing::new(VALUES.into())),
        }
    }
}

struct IPhone {
    key: Ed25519KeyPair,
    place: String,
    /// All that must be nowhere.
    secrets: Vec<Vec<u8>>,
}

impl IPhone {
    fn new() -> Self {
        let seed: [u8; 32] = rand::random();
        Self {
            key: Ed25519KeyPair::from_seed_unchecked(&seed).unwrap(),
            place: String::new(),
            secrets: vec![seed.into()],
        }
    }

    fn public(&self) -> &[u8] {
        self.key.public_key().as_ref()
    }

    fn reads(&mut self, code: &str) -> String {
        let parts: Vec<&str> = code.split(':').collect();
        assert_eq!((parts.len(), parts[0], parts[1]), (5, "iogrid-help", "1"));
        self.place = parts[2].into();
        let (mac, secret) = (decode(parts[3]).unwrap(), decode(parts[4]).unwrap());
        let place = parts[2].as_bytes();
        let over = [b"iogrid sign-in help 1 join\0", place, &mac, self.public()].concat();
        let proof = hmac::sign(&hmac::Key::new(hmac::HMAC_SHA256, &secret), &over);
        let body = json!({"v": 1, "phone": encode(self.public()), "proof": encode(proof.as_ref())});
        self.secrets
            .extend([mac, secret, self.public().into(), proof.as_ref().into()]);
        body.to_string()
    }

    fn asks(&mut self, change: impl FnOnce(&mut Value)) -> String {
        let time = u64::try_from(chrono::Utc::now().timestamp()).unwrap();
        let (nonce, fresh): ([u8; 16], [u8; 32]) = (rand::random(), rand::random());
        let begins = b"iogrid sign-in help 1 ask\0";
        let place = self.place.as_bytes();
        let over = [begins, place, &time.to_be_bytes(), &nonce, &fresh].concat();
        let sig = self.key.sign(&over);
        let mut body = json!({
            "v": 1, "phone": encode(self.public()), "time": time, "nonce": encode(&nonce), "fresh": encode(&fresh),
            "sig": encode(sig.as_ref()),
        });
        change(&mut body);
        self.secrets
            .extend([nonce.into(), fresh.into(), sig.as_ref().into()]);
        body.to_string()
    }
}

/// ioGrid's end of a line.
struct Service(SendRequest<Full<Bytes>>);

/// The Mac that comes, and at which place it helps.
async fn comes(listener: &TcpListener) -> (Service, String) {
    let (tcp, _) = listener.accept().await.unwrap();
    #[allow(clippy::result_large_err)] // the library wants it so
    let check = |_: &server::Request, mut answer: server::Response| {
        let headers = answer.headers_mut();
        headers.insert("sec-websocket-protocol", PROTOCOL.parse().unwrap());
        Ok(answer)
    };
    let mut ws = tokio_tungstenite::accept_hdr_async::<TcpStream, _>(tcp, check)
        .await
        .unwrap();
    let hello = ws.next().await.unwrap().unwrap().into_text().unwrap();
    let hello: Value = serde_json::from_str(&hello).unwrap();
    let place = hello["help"].as_str().unwrap().to_string();
    let welcome = json!({"t": "welcome", "number": 1, "key": "k".repeat(43)});
    ws.send(WsMessage::text(welcome.to_string())).await.unwrap();

    let (http, bytes) = tokio::io::duplex(64 << 10);
    tokio::spawn(async move {
        let (mut from_http, mut to_http) = tokio::io::split(bytes);
        let mut every = tokio::time::interval(std::time::Duration::from_secs(1));
        loop {
            let mut piece = BytesMut::with_capacity(16 << 10);
            tokio::select! {
                read = from_http.read_buf(&mut piece) => match read {
                    Ok(1..) => ws.send(WsMessage::Binary(piece.freeze())).await.unwrap(),
                    _ => return,
                },
                _ = every.tick() => {
                    let _ = ws.send(WsMessage::text(Message::Alive.write())).await;
                }
                came = ws.next() => match came {
                    Some(Ok(WsMessage::Binary(piece))) => to_http.write_all(&piece).await.unwrap(),
                    Some(Ok(_)) => {}
                    _ => return,
                },
            }
        }
    });
    let connection =
        hyper::client::conn::http2::handshake(TokioExecutor::new(), TokioIo::new(http));
    let (requests, connection) = connection.await.unwrap();
    tokio::spawn(connection);
    (Service(requests), place)
}

impl Service {
    async fn post(&self, wish: &str, place: &str, body: &str) -> (u16, Vec<u8>) {
        let ask = Request::post(format!("http://localhost/v1/help/{place}/{wish}"));
        let ask = ask.body(Full::from(body.to_owned())).unwrap();
        let answer = self.0.clone().send_request(ask).await.unwrap();
        let status = answer.status().as_u16();
        let body = answer.into_body().collect().await.unwrap().to_bytes();
        (status, body.into())
    }
}

#[derive(Clone, Default)]
struct Log(Arc<Mutex<Vec<u8>>>);

impl Write for Log {
    fn write(&mut self, piece: &[u8]) -> std::io::Result<usize> {
        self.0.lock().extend_from_slice(piece);
        Ok(piece.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}

/// As a log could have it: base64, hex, the list of its bytes, or raw.
fn forms(bytes: &[u8]) -> [String; 4] {
    let hex: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    let list = format!("{bytes:?}");
    [
        encode(bytes),
        hex,
        list.trim_matches(['[', ']']).into(),
        String::from_utf8_lossy(bytes).into(),
    ]
}

#[tokio::test]
async fn nothing_of_it_stands_in_a_log_or_an_error() {
    let log = Log::default();
    let writes = log.clone();
    std::env::set_var("RUST_LOG", "trace");
    tracing_subscriber::fmt()
        .with_env_filter(iogrid_core::log_filter())
        .with_ansi(false)
        .with_writer(move || writes.clone())
        .init();

    let dir = tempfile::tempdir().unwrap();
    let file = dir.path().join(FILE);
    let mac = Arc::new(MadeUp(Mutex::new(None)));
    let open = || Help::open(dir.path(), mac.clone(), || false);
    let help = Arc::new(open());
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let (end, ends) = watch::channel(false);
    let line = iogrid_line::keep_open(
        url,
        "Bearer it".parse().unwrap(),
        None,
        Some(help.clone()),
        watch::Sender::new(false),
        ends,
    );
    let line = tokio::spawn(line);
    assert!(!help.see().on);
    help.switch(true).unwrap();
    let (service, place) = comes(&listener).await;

    // Let in, answered, and refused in each way.
    let mut said = Vec::new();
    let mut refused = Vec::new();
    let mut phone = IPhone::new();
    let code = help.invite().unwrap();
    let joins = phone.reads(&code);
    let mut late = IPhone::new();
    let comes_late = late.reads(&code);
    assert_eq!(phone.place, place);
    let other = joins.replace("\"proof\":\"", "\"proof\":\"AA");
    for (body, want) in [
        ("{}", 400),
        (&other, 400),
        (&joins, 200),
        // The answer can get lost, and the code is good for one iPhone.
        (&joins, 200),
        (&comes_late, 403),
    ] {
        let (status, body) = service.post("join", &place, body).await;
        assert_eq!(status, want);
        if want != 200 {
            said.push(String::from_utf8(body).unwrap());
        }
    }
    phone.secrets.append(&mut late.secrets);
    let good = phone.asks(|_| {});
    let (status, answer) = service.post("ask", &place, &good).await;
    assert_eq!((status, &answer[..8]), (200, &b"IOGRIDH1"[..]));
    phone.secrets.push(answer[8..40].into());
    refused.push((good, No::Failed));
    for (name, value, no) in [
        ("time", json!(1), No::NotLetIn),
        ("nonce", json!("AAAA"), No::Question),
        ("phone", json!("AAAA"), No::Question),
        ("v", json!(2), No::Question),
    ] {
        refused.push((phone.asks(|body| body[name] = value), no));
    }
    // Where a parser would quote what it has read.
    let secrets: Vec<String> = phone.secrets.iter().map(|s| encode(s)).collect();
    for secret in &secrets {
        for name in ["v", "time"] {
            refused.push((phone.asks(|body| body[name] = json!(secret)), No::Question));
        }
        let wrong = json!({"v": 1, "phone": [secret], "proof": {secret: 1}});
        refused.push((wrong.to_string(), No::Question));
        refused.push((format!("{{\"{secret}"), No::Question));
    }
    for (body, want) in refused {
        let (status, body) = service.post("ask", &place, &body).await;
        assert_eq!((status, &body[..]), (want.status(), want.body().as_bytes()));
        said.push(format!("{want:?} {}", want.body()));
    }
    for no in [No::Macos, No::Failed] {
        *mac.0.lock() = Some(no);
        let (status, _) = service.post("ask", &place, &phone.asks(|_| {})).await;
        assert_eq!(status, no.status());
    }
    let elsewhere = place.chars().rev().collect::<String>();
    let (status, _) = service.post("ask", &elsewhere, "{}").await;
    assert_eq!(status, No::Off.status());
    said.push(format!("{:?}", help.place()));
    said.push(help.see().words().unwrap());

    // Files that are half right.
    let text = std::fs::read_to_string(&file).unwrap();
    let kept: Value = serde_json::from_str(&text).unwrap();
    let seed = kept["key"].as_str().unwrap();
    phone.secrets.push(decode(seed).unwrap());
    for (name, value) in [
        ("phones", json!(seed)),
        ("key", json!({"a": seed})),
        ("key", json!(&seed[1..])),
        ("place", json!(place.to_uppercase())),
        ("helped", json!(place)),
        ("phones", json!([{"key": seed, "day": 1}])),
    ] {
        let mut wrong = kept.clone();
        wrong[name] = value;
        std::fs::write(&file, wrong.to_string()).unwrap();
        assert!(!open().see().on, "{name}");
    }
    help.switch(false).unwrap();
    end.send_replace(true);
    assert!(!line.await.unwrap());

    let log = String::from_utf8_lossy(&log.0.lock()).into_owned();
    for word in [
        "switched on",
        "switched off",
        "cannot be read",
        "the line stands",
        "an iPhone was answered",
        "an iPhone was not answered",
        // A library that says everything.
        "TRACE",
    ] {
        assert!(log.contains(word), "nobody has said: {word}");
    }
    let all = format!("{log}\n{}", said.join("\n"));
    let mut never: Vec<String> = phone.secrets.iter().flat_map(|s| forms(s)).collect();
    never.extend(forms(place.as_bytes()));
    never.extend([place.to_uppercase(), place, elsewhere]);
    let values: Value = serde_json::from_str(VALUES).unwrap();
    let strings = values
        .as_object()
        .unwrap()
        .values()
        .filter_map(Value::as_str);
    never.extend(strings.map(String::from));
    assert!(never.len() > 100);
    for secret in never {
        let Some(at) = all.find(&secret) else {
            continue;
        };
        let line = all[..at].rfind('\n').map_or(0, |n| n + 1);
        panic!("{secret} is in: {}", all[line..].lines().next().unwrap());
    }
}
