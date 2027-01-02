//! The way from the website back to this machine (ADR 0011).
//!
//! The person has installed the program, and it has opened the website in his browser with a
//! secret behind the `#`. He presses Connect there, and the website sends the whole page to
//! `http://127.0.0.1:7777/connect#...` with that secret and a token of his account. The page
//! here takes both out of its address and sends them to its own server, this one. So the
//! token gets to the machine in front of which he sits, whoever has made the link.
//!
//! What the browser sends after a `#` it tells nobody. The website never asks this port with
//! a script of its own: browsers ask people for a permission then, or refuse it.
//!
//! The address can come from the website alone. So where an order needs the person's own yes, the program does nothing
//! at first and hands the page what it means. The page shows that, and sends the same order again after the click.
//!
//! Everybody on this machine reaches the port, and through a browser every website does. So:
//! no other name than the address itself (against a name that suddenly leads here), a POST
//! only from the page here, no frame around it, and nothing at all without the secret. On
//! Linux the door also says which account of the machine brings an order.

use std::net::{IpAddr, SocketAddr};
use std::sync::Arc;

use async_trait::async_trait;
use axum::extract::{ConnectInfo, DefaultBodyLimit, State};
use axum::http::{header, Extensions, HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::routing::get;
use axum::{Json, Router};
use serde::{Deserialize, Serialize};

/// What the page sends.
#[derive(Clone, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Order {
    /// The secret that this machine has given to the browser.
    pub secret: String,
    /// The pairing token of the person's account. Empty: this machine is connected, and he
    /// only changes what it does.
    #[serde(default)]
    pub token: String,
    /// Whether he lets phones and builds for the iPhone run here. `None`: that stays as it is.
    #[serde(default)]
    pub iphone: Option<bool>,
    /// The same for Android.
    #[serde(default)]
    pub android: Option<bool>,
    /// Whether the person's own phone may go into the internet through this machine (ADR 0020).
    /// The page sends it only to a program that has named it.
    #[serde(default)]
    pub own: Option<bool>,
    /// Whether this Mac stays awake on its charger. The page sends it only to a program that has named it,
    /// and only when the person has changed it.
    #[serde(default)]
    pub awake: Option<bool>,
    /// "Share my internet": whether people at the VPN may go out through this computer (ADR 0033), how fast all of
    /// them together, and how many gigabytes in a month. The page sends these as the two above.
    #[serde(default)]
    pub share: Option<bool>,
    /// See `share`: megabits a second.
    #[serde(default)]
    pub mbits: Option<u32>,
    /// See `share`: gigabytes in a month.
    #[serde(default)]
    pub gb: Option<u32>,
    /// The person has read [`Answer::asks`] on the page here and has clicked yes. It is never in the address.
    #[serde(default)]
    pub agreed: bool,
    /// The account of this machine that brings it, by what the kernel of Linux says. The page cannot say it.
    /// `None`: nobody knows.
    #[serde(skip)]
    pub from: Option<u32>,
}

impl Order {
    /// Whether programs of others are to run here.
    pub fn wants_something(&self) -> bool {
        self.iphone == Some(true) || self.android == Some(true)
    }
}

/// Without the two that are secret.
impl std::fmt::Debug for Order {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Order")
            .field("iphone", &self.iphone)
            .field("android", &self.android)
            .field("own", &self.own)
            .field("awake", &self.awake)
            .field("share", &self.share)
            .field("mbits", &self.mbits)
            .field("gb", &self.gb)
            .field("agreed", &self.agreed)
            .finish_non_exhaustive()
    }
}

/// What came of it.
#[derive(Debug, Clone, Serialize)]
pub struct Answer {
    /// Whether this machine is connected now.
    pub ok: bool,
    /// For the person.
    pub words: String,
    /// Nothing is done yet: the person has to read this first and say yes to it.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub asks: Vec<String>,
    /// Where the browser goes on: back to the website, or there for another try. Empty: there
    /// is nowhere to go.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub next: String,
}

/// Decides about an order. The program behind this crate has one.
#[async_trait]
pub trait Door: Send + Sync {
    /// Do it, or say why not.
    async fn connect(&self, order: Order) -> Answer;
}

/// A page of a few words.
const MOST: usize = 16 * 1024;

#[derive(Clone)]
struct Here {
    door: Arc<dyn Door>,
    /// `127.0.0.1:7777`.
    address: Arc<str>,
}

/// The pages of the way back. `address` is the one on which this program listens.
pub(crate) fn router(door: Arc<dyn Door>, address: &str) -> Router {
    Router::new()
        .route("/connect", get(page).post(order))
        .route("/connect.js", get(script))
        .route("/connect.css", get(style))
        .layer(DefaultBodyLimit::max(MOST))
        .with_state(Here {
            door,
            address: address.into(),
        })
}

const PAGE: &str = include_str!("door/connect.html");
const SCRIPT: &str = include_str!("door/connect.js");
const STYLE: &str = include_str!("door/connect.css");

impl Here {
    /// Whether the browser has asked for this address, and not for a name that leads here.
    fn is_asked(&self, headers: &HeaderMap) -> bool {
        is(headers, header::HOST, &self.address)
    }
}

/// Whether a page of this program has sent it: `address` is the one on which it listens.
pub(crate) fn is_from(headers: &HeaderMap, address: &str) -> bool {
    let own = format!("http://{address}");
    is(headers, header::HOST, address) && is(headers, header::ORIGIN, &own)
}

/// Whether there is one header of that name, and it says that.
pub(crate) fn is(headers: &HeaderMap, name: header::HeaderName, value: &str) -> bool {
    let mut all = headers.get_all(name).iter();
    let first = all.next().is_some_and(|v| v.as_bytes() == value.as_bytes());
    first && all.next().is_none()
}

/// Nobody hears more than that.
pub(crate) fn nothing() -> Response {
    StatusCode::NOT_FOUND.into_response()
}

pub(crate) fn answer(status: StatusCode, kind: &'static str, body: impl IntoResponse) -> Response {
    let headers = [
        (header::CONTENT_TYPE, kind),
        (header::CACHE_CONTROL, "no-store"),
        (header::REFERRER_POLICY, "no-referrer"),
        (header::X_CONTENT_TYPE_OPTIONS, "nosniff"),
        (header::X_FRAME_OPTIONS, "DENY"),
        (
            header::CONTENT_SECURITY_POLICY,
            "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; \
             base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
        ),
    ];
    (status, headers, body).into_response()
}

async fn file(here: Here, headers: HeaderMap, kind: &'static str, text: &'static str) -> Response {
    if !here.is_asked(&headers) {
        return nothing();
    }
    answer(StatusCode::OK, kind, text)
}

async fn page(State(here): State<Here>, headers: HeaderMap) -> Response {
    file(here, headers, "text/html; charset=utf-8", PAGE).await
}

async fn script(State(here): State<Here>, headers: HeaderMap) -> Response {
    file(here, headers, "text/javascript; charset=utf-8", SCRIPT).await
}

async fn style(State(here): State<Here>, headers: HeaderMap) -> Response {
    file(here, headers, "text/css; charset=utf-8", STYLE).await
}

/// The account at the other end of a connection inside this machine.
fn account_of(from: SocketAddr, to: SocketAddr) -> Option<u32> {
    let (from, to) = (in_table(from)?, in_table(to)?);
    let look = |table: &&str| {
        let table = std::fs::read_to_string(table).ok()?;
        // "0: 0100007F:A1B2 0100007F:1E61 01 ... 1000 ...": 01 is one that stands, and the eighth is the account.
        table.lines().find_map(|line| {
            let p: Vec<_> = line.split_whitespace().collect();
            let is_it = p.len() > 7 && p[1].ends_with(&from) && p[2].ends_with(&to) && p[3] == "01";
            is_it.then(|| p[7].parse().ok())?
        })
    };
    // A list that changes while it is read may leave one out.
    (0..3).find_map(|_| ["/proc/net/tcp", "/proc/net/tcp6"].iter().find_map(look))
}

/// How the kernel writes an address there.
fn in_table(at: SocketAddr) -> Option<String> {
    let IpAddr::V4(ip) = at.ip().to_canonical() else {
        return None;
    };
    let ip = u32::from_ne_bytes(ip.octets());
    Some(format!("{ip:08X}:{:04X}", at.port()))
}

async fn order(
    State(here): State<Here>,
    of_connection: Extensions,
    headers: HeaderMap,
    Json(mut order): Json<Order>,
) -> Response {
    if !is_from(&headers, &here.address) {
        return nothing();
    }
    order.from = of_connection
        .get()
        .zip(here.address.parse().ok())
        .and_then(|(ConnectInfo(from), to)| account_of(*from, to));
    let done = here.door.connect(order).await;
    let status = if done.ok || !done.asks.is_empty() {
        StatusCode::OK
    } else {
        StatusCode::CONFLICT
    };
    let text = serde_json::to_string(&done).unwrap_or_default();
    answer(status, "application/json", text)
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use axum::http::Request;
    use parking_lot::Mutex;
    use tower::ServiceExt;

    const ADDRESS: &str = "127.0.0.1:7777";
    const OWN: &str = "http://127.0.0.1:7777";
    const ORDER: &str = r#"{"secret":"s","token":"t","iphone":true}"#;

    #[derive(Default)]
    struct Heard(Mutex<Vec<Order>>);

    #[async_trait]
    impl Door for Heard {
        async fn connect(&self, order: Order) -> Answer {
            let asks = order.share == Some(true) && !order.agreed;
            let ok = order.secret == "s" && !asks;
            self.0.lock().push(order);
            Answer {
                ok,
                words: "words".into(),
                asks: asks.then(|| "what it means".into()).into_iter().collect(),
                next: String::new(),
            }
        }
    }

    async fn ask(
        door: &Arc<Heard>,
        method: &str,
        path: &str,
        headers: &[(&str, &str)],
        body: &str,
    ) -> (StatusCode, HeaderMap, String) {
        let mut request = Request::builder().method(method).uri(path);
        for (name, value) in headers {
            request = request.header(*name, *value);
        }
        let request = request.body(Body::from(body.to_string())).unwrap();
        let door: Arc<dyn Door> = door.clone();
        let answer = router(door, ADDRESS).oneshot(request).await.unwrap();
        let (head, body) = answer.into_parts();
        let body = axum::body::to_bytes(body, 1 << 20).await.unwrap();
        let text = String::from_utf8(body.to_vec()).unwrap();
        (head.status, head.headers, text)
    }

    #[tokio::test]
    async fn the_page_brings_the_order() {
        let door = Arc::new(Heard::default());
        for (path, kind) in [
            ("/connect", "text/html"),
            ("/connect.js", "text/javascript"),
            ("/connect.css", "text/css"),
        ] {
            let (status, headers, text) = ask(&door, "GET", path, &[("host", ADDRESS)], "").await;
            assert_eq!(status, StatusCode::OK, "{path}");
            let header = |name: &str| headers[name].to_str().unwrap().to_string();
            assert!(header("content-type").starts_with(kind), "{path}");
            assert!(header("content-security-policy").contains("frame-ancestors 'none'"));
            assert_eq!(header("cache-control"), "no-store");
            assert!(!text.is_empty());
        }
        let own = [
            ("host", ADDRESS),
            ("origin", OWN),
            ("content-type", "application/json"),
        ];
        let (status, _, text) = ask(&door, "POST", "/connect", &own, ORDER).await;
        assert_eq!(
            (status, text.as_str()),
            (StatusCode::OK, r#"{"ok":true,"words":"words"}"#)
        );
        let wrong = ORDER.replace("\"s\"", "\"x\"");
        let (status, _, _) = ask(&door, "POST", "/connect", &own, &wrong).await;
        assert_eq!(status, StatusCode::CONFLICT);
        let yes = r#"{"secret":"s","share":true}"#;
        let (status, _, text) = ask(&door, "POST", "/connect", &own, yes).await;
        assert_eq!(
            (status, text.as_str()),
            (
                StatusCode::OK,
                r#"{"ok":false,"words":"words","asks":["what it means"]}"#
            )
        );
        let yes = r#"{"secret":"s","share":true,"agreed":true}"#;
        let (status, _, text) = ask(&door, "POST", "/connect", &own, yes).await;
        assert!(status == StatusCode::OK && !text.contains("asks"), "{text}");
        let heard = door.0.lock();
        assert_eq!(heard.len(), 4);
        assert_eq!((heard[0].iphone, heard[0].android), (Some(true), None));
        assert!(heard[0].wants_something());
        assert_eq!(
            format!("{:?}", heard[0]),
            "Order { iphone: Some(true), android: None, own: None, awake: None, share: None, mbits: None, gb: None, agreed: false, .. }"
        );
        let more = r#"{"secret":"s","own":false,"awake":false,"share":true,"mbits":50,"gb":7}"#;
        let more: Order = serde_json::from_str(more).unwrap();
        assert!(!more.wants_something());
        assert_eq!((more.own, more.awake), (Some(false), Some(false)));
        assert_eq!(
            (more.share, more.mbits, more.gb),
            (Some(true), Some(50), Some(7))
        );
    }

    #[tokio::test]
    async fn nobody_else_gets_an_answer() {
        let door = Arc::new(Heard::default());
        let json = ("content-type", "application/json");
        let (host, origin) = (("host", ADDRESS), ("origin", OWN));
        let others: [&[(&str, &str)]; 9] = [
            // Another website, one without a name, and one that has no page at all.
            &[host, ("origin", "https://iogrid.org"), json],
            &[host, ("origin", "null"), json],
            &[host, json],
            // A name that leads to this machine.
            &[("host", "evil.example:7777"), origin, json],
            &[
                ("host", "evil.example:7777"),
                ("origin", "http://evil.example:7777"),
                json,
            ],
            &[("host", "localhost:7777"), origin, json],
            &[("host", "127.0.0.1"), origin, json],
            // Two are none.
            &[host, origin, ("origin", "https://iogrid.org"), json],
            // A form can send this without asking first.
            &[host, origin, ("content-type", "text/plain")],
        ];
        for headers in others {
            let (status, answer, text) = ask(&door, "POST", "/connect", headers, ORDER).await;
            assert!(status.is_client_error(), "{headers:?}: {status}");
            assert!(answer.get("access-control-allow-origin").is_none());
            assert!(!text.contains("words"), "{headers:?}: {text}");
        }
        for path in ["/connect", "/connect.js", "/connect.css"] {
            let (status, _, text) =
                ask(&door, "GET", path, &[("host", "evil.example:7777")], "").await;
            assert_eq!((status, text.as_str()), (StatusCode::NOT_FOUND, ""));
        }
        // What a browser asks before a script of another website may send something.
        let before = [host, ("origin", "https://iogrid.org")];
        let (status, headers, _) = ask(&door, "OPTIONS", "/connect", &before, "").await;
        assert!(status.is_client_error());
        assert!(headers.get("access-control-allow-origin").is_none());
        let (status, _, _) = ask(
            &door,
            "POST",
            "/connect",
            &[host, origin, json],
            &format!("{ORDER}{}", " ".repeat(MOST)),
        )
        .await;
        assert_eq!(status, StatusCode::PAYLOAD_TOO_LARGE);
        // Who brings it is not for the page to say.
        let false_name = ORDER.replace('}', r#","from":0}"#);
        let (status, _, _) = ask(
            &door,
            "POST",
            "/connect",
            &[host, origin, json],
            &false_name,
        )
        .await;
        assert_eq!(status, StatusCode::UNPROCESSABLE_ENTITY);
        assert!(door.0.lock().is_empty());
    }

    #[cfg(target_os = "linux")]
    #[tokio::test]
    async fn the_kernel_says_whose_order_it_is() {
        use std::os::unix::fs::MetadataExt;
        use tokio::io::{AsyncReadExt, AsyncWriteExt};

        let door = Arc::new(Heard::default());
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap().to_string();
        let state = crate::BridgeState {
            door: Some(door.clone()),
            ..Default::default()
        };
        tokio::spawn(crate::serve(listener, state));
        let mut one = tokio::net::TcpStream::connect(&address).await.unwrap();
        let order = format!(
            "POST /connect HTTP/1.1\r\nHost: {address}\r\nOrigin: http://{address}\r\n\
             Content-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{ORDER}",
            ORDER.len()
        );
        one.write_all(order.as_bytes()).await.unwrap();
        let mut said = String::new();
        one.read_to_string(&mut said).await.unwrap();
        assert!(said.starts_with("HTTP/1.1 200"), "{said}");
        let me = std::fs::metadata("/proc/self").unwrap().uid();
        assert_eq!(door.0.lock()[0].from, Some(me));
    }
}
