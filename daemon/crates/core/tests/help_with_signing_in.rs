//! An iPhone asks a Mac over a real line, and what this Mac says comes from a program in the session of its owner,
//! over the control socket. The page is open beside that. No value, key, nonce or place gets into a log, an error or what
//! `Debug` prints. The test reads all that is written meanwhile, with `RUST_LOG=trace`, at which every library says
//! everything. It is the only one of this file: `tracing` remembers for the whole process whether anybody listens.
//!
//! The iPhone here is written after the text of the contract, and knows nothing of the crate.

#![cfg(unix)]

use std::io::Write;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::sync::Arc;

use bytes::{Bytes, BytesMut};
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Full};
use hyper::client::conn::http2::SendRequest;
use hyper::Request;
use hyper_util::rt::{TokioExecutor, TokioIo};
use iogrid_core::connect::Connector;
use iogrid_core::control::{self, Ask, Control, People};
use iogrid_core::program::Program;
use iogrid_core::reader::{self, Reader};
use iogrid_core::renewal::Renewal;
use iogrid_core::services::{Secret, Services};
use iogrid_core::{BridgeState, DaemonConfig, SchedulerHandle};
use iogrid_line::{Message, PROTOCOL};
use iogrid_pass::{decode, encode};
use iogrid_sign_in_help::{Help, No, FILE};
use iogrid_transport::identity::IdentityBundle;
use parking_lot::Mutex;
use ring::hmac;
use ring::signature::{Ed25519KeyPair, KeyPair};
use serde_json::{json, Value};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::watch;
use tokio_tungstenite::tungstenite::handshake::server;
use tokio_tungstenite::tungstenite::Message as WsMessage;

const VALUES: &str = r#"{"one_time_password":"bWFkZS11cC1wYXNzd29yZA==","machine_id":"bWFkZS11cC1tYWNoaW5l","serial_number":"MADEUP000001","version":1,"time":1800000000}"#;

/// What stands for `iogridd sign-in-values`. It says them where nobody shall read them, too.
fn iogridd(dir: &Path) -> PathBuf {
    let (script, program) = (dir.join("script"), dir.join("iogridd"));
    let how = dir.join("how");
    let text = format!(
        "#!/bin/sh\nprintf %s '{VALUES}' >&2\nprintf %s '{VALUES}'\nexit $(cat {})\n",
        how.display()
    );
    std::fs::write(&how, "0").unwrap();
    std::fs::write(&script, text).unwrap();
    std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
    // Another process writes it, so nobody has it open when it starts.
    let mut copy = std::process::Command::new("/bin/cp");
    let copied = copy.arg("-p").arg(&script).arg(&program).status();
    assert!(copied.unwrap().success());
    program
}

/// The service of a Mac that is in an account, with its control socket and its page.
async fn service(dir: &Path) -> (Arc<Help>, Arc<Reader>, String) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let config = DaemonConfig {
        state_dir: dir.into(),
        ui_listen: listener.local_addr().unwrap(),
        provider_id: "p1".into(),
        ..DaemonConfig::default()
    };
    config.save().unwrap();
    let identity = IdentityBundle {
        cert_pem: b"-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n".to_vec(),
        key_pem: b"-----BEGIN PRIVATE KEY-----\nx\n-----END PRIVATE KEY-----\n".to_vec(),
    };
    identity.save(dir).unwrap();
    let me = dir.metadata().unwrap().uid();
    std::fs::write(dir.join("installed-by"), me.to_string()).unwrap();

    let renewal = Arc::new(Renewal::new(Arc::default()));
    let connector = Arc::new(Connector::new(&config, renewal.clone()));
    let reader = Arc::new(Reader::default());
    let help = Arc::new(Help::open(dir, reader.clone(), || false));
    let services = Arc::new(Services::new(
        &config,
        connector.clone(),
        renewal.clone(),
        Arc::default(),
        help.clone(),
        reader.clone(),
    ));
    let bridge = BridgeState {
        services: Some(services.clone()),
        ..BridgeState::default()
    };
    tokio::spawn(iogrid_ui_bridge::serve(listener, bridge));
    let control = Control {
        state_dir: dir.into(),
        scheduler: SchedulerHandle::new(config.scheduler()),
        shutdown: Arc::default(),
        connector,
        services,
        program: Arc::new(Program::new(renewal)),
        people: People {
            installed_by: dir.join("installed-by"),
            admins: 4_000_000_000,
        },
    };
    let socket = control::listen(&dir.join("sock")).unwrap();
    tokio::spawn(control::serve(socket, Arc::new(control)));
    (help, reader, format!("http://{}", config.ui_listen))
}

/// `iogridd services` and the page that it opens: a click, one with a wrong secret, and nonsense with the right one.
async fn page(dir: &Path, own: &str) -> String {
    let secret = Secret::default();
    let text = secret.as_str().to_owned();
    let socket = dir.join("sock");
    let (opened, opens) = tokio::sync::oneshot::channel();
    tokio::spawn(async move {
        let mut opened = Some(opened);
        let hear = |line: &str| {
            if let Some(opened) = opened.take() {
                opened.send(line.to_owned()).unwrap();
            }
        };
        control::ask(&socket, &Ask::Services { secret }, hear).await
    });
    let address = opens.await.unwrap();
    assert_eq!(address, format!("{own}/services"));
    let click = |body: String| {
        let ask = reqwest::Client::new().post(&address).header("origin", own);
        let ask = ask.header("content-type", "application/json").body(body);
        async move { ask.send().await.unwrap().status().as_u16() }
    };
    let good = json!({"secret": &text, "what": {"do": "look"}}).to_string();
    assert_eq!(click(good.clone()).await, 200);
    assert_eq!(click(good.replace(&text, &text.to_uppercase())).await, 404);
    for wrong in [
        json!({"secret": [&text], "what": {"do": "look"}}),
        json!({"secret": "", "what": {"do": &text}}),
        json!({&text: 1}),
    ] {
        assert_eq!(click(wrong.to_string()).await, 404);
    }
    text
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
    let (help, reader, own) = service(dir.path()).await;
    let open = || Help::open(dir.path(), reader.clone(), || false);
    let secret_of_the_page = page(dir.path(), &own).await;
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
    let (socket, program) = (dir.path().join("sock"), iogridd(dir.path()));
    let person = tokio::spawn(async move { reader::read(&socket, &program).await });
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
    for (no, code) in [(No::Macos, "3"), (No::Failed, "1")] {
        std::fs::write(dir.path().join("how"), code).unwrap();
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
    assert!(
        person.await.unwrap().unwrap(),
        "the reader takes itself away"
    );

    let log = String::from_utf8_lossy(&log.0.lock()).into_owned();
    for word in [
        "asked on the control socket",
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
    never.extend([secret_of_the_page.to_uppercase(), secret_of_the_page]);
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
