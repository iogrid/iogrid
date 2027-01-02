//! Keeps the line open: opens it, comes again when it is over, and moves to the next one when it is told to.

use std::io;
use std::net::SocketAddr;
use std::sync::Arc;
use std::time::Duration;

use futures_util::{SinkExt, StreamExt};
use hyper::header::{HeaderValue, AUTHORIZATION, SEC_WEBSOCKET_PROTOCOL};
use hyper::StatusCode;
use iogrid_routing::beside_vpn;
use iogrid_workload_program::{Door, Stream};
use parking_lot::Mutex;
use rustls::pki_types::ServerName;
use rustls::{ClientConfig, RootCertStore};
use tokio::sync::{oneshot, watch};
use tokio::task::JoinSet;
use tokio::time::{sleep, timeout, Instant};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;
use tokio_tungstenite::tungstenite::{Error as WsError, Message as WsMessage};
use tokio_tungstenite::{client_async_with_config, WebSocketStream};
use url::{Host, Url};

use crate::serve::{serve, Line, Within};
use crate::{Helping, Helps, Key, Message, Why, MAX_BINARY, MOVE_WITHIN, PATH, PROTOCOL};

/// What a computer waits before it comes again: twice as long each time, from the first to the second.
const FIRST_WAIT: Duration = Duration::from_millis(500);
const LONGEST_WAIT: Duration = Duration::from_secs(60);
/// After a credential that is not known (it may be, once this computer is paired anew).
const WAIT_UNKNOWN: Duration = Duration::from_secs(600);
/// After something that the service did not understand.
const WAIT_WORDS: Duration = Duration::from_secs(60);
/// A line that stood that long begins with the first wait again when it is over.
const STOOD: Duration = Duration::from_secs(10);
/// To one address, and from the first packet to the welcome.
const CONNECT_WITHIN: Duration = Duration::from_secs(5);
const OPEN_WITHIN: Duration = Duration::from_secs(20);

/// One WebSocket, over TLS or not.
pub(crate) type Socket = WebSocketStream<Box<dyn Stream>>;

/// Keeps the line to ioGrid open and lets its requests in at the door, and those of the person's own iPhone to
/// `help`. Without a door it is open only while that has a place. It returns when `end` is true, and with `true`
/// when another program with the same credential has the line (`replaced`): then it is for the owner to say which
/// of the two is right, by starting this one anew. No request is under way any more when it has returned.
///
/// `base_url` is the address of the service for the other calls of this computer, `authorization` the whole
/// header as they send it. `up` says whether the line stands. Only then the poll may ask for a program.
pub async fn keep_open(
    base_url: String,
    authorization: HeaderValue,
    door: Option<Arc<dyn Door>>,
    help: Option<Arc<dyn Helps>>,
    up: watch::Sender<bool>,
    mut end: watch::Receiver<bool>,
) -> bool {
    let mut lines = JoinSet::new();
    let keeper = match Keeper::new(&base_url, authorization, Within { door, help }, up) {
        Ok(keeper) => keeper,
        Err(e) => {
            tracing::error!(error = %e, "the address for the line is none");
            let _ = end.wait_for(|end| *end).await;
            return false;
        }
    };
    let replaced = tokio::select! {
        // An error: whoever could have said it is gone.
        _ = end.wait_for(|end| *end) => false,
        () = keeper.keep(&mut lines) => true,
    };
    lines.shutdown().await;
    replaced
}

pub(crate) struct Keeper {
    url: Url,
    ws: String,
    authorization: HeaderValue,
    within: Within,
    up: Arc<Up>,
    tls: Arc<ClientConfig>,
    /// How long a second is. Shorter in tests.
    pub(crate) second: f64,
}

/// Counts the lines that stand: there are two of them during a move.
pub(crate) struct Up(Mutex<usize>, watch::Sender<bool>);

/// One line that stands.
pub(crate) struct Stands(Arc<Up>);

impl Stands {
    /// The first line of all.
    #[cfg(test)]
    pub(crate) fn first(up: watch::Sender<bool>) -> Self {
        Self::new(&Arc::new(Up(Mutex::new(0), up)))
    }

    fn new(up: &Arc<Up>) -> Self {
        let mut count = up.0.lock();
        *count += 1;
        set(&up.1, true);
        Self(up.clone())
    }
}

impl Drop for Stands {
    fn drop(&mut self) {
        let mut count = self.0 .0.lock();
        *count -= 1;
        set(&self.0 .1, *count > 0);
    }
}

/// Whoever watches it hears of changes only.
fn set(up: &watch::Sender<bool>, now: bool) {
    up.send_if_modified(|was| std::mem::replace(was, now) != now);
}

/// Why there is no line.
#[derive(Debug, thiserror::Error)]
enum No {
    /// It was not reached, or it ends, or programs are off.
    #[error("{0}")]
    Later(String),
    #[error("the credential is not known")]
    Unknown,
    #[error("bye: {0:?}")]
    Bye(Why),
}

impl Keeper {
    pub(crate) fn new(
        base_url: &str,
        mut authorization: HeaderValue,
        within: Within,
        up: watch::Sender<bool>,
    ) -> Result<Self, String> {
        authorization.set_sensitive(true); // it stands in no log
        let url = Url::parse(&format!("{}{PATH}", base_url.trim_end_matches('/')))
            .map_err(|e| e.to_string())?;
        // The library knows these names only.
        let ws = match url.scheme() {
            "https" => url.as_str().replacen("https", "wss", 1),
            "http" => url.as_str().replacen("http", "ws", 1),
            other => return Err(format!("{other} is no way to ioGrid")),
        };
        #[allow(unused_mut)]
        let mut roots = RootCertStore::from_iter(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
        #[cfg(feature = "test-ca")]
        trust_the_test(&mut roots)?;
        set(&up, false);
        Ok(Self {
            url,
            ws,
            authorization,
            within,
            up: Arc::new(Up(Mutex::new(0), up)),
            tls: tls(roots),
            second: 1.0,
        })
    }

    fn of(&self, time: Duration) -> Duration {
        time.mul_f64(self.second)
    }

    /// Returns once there is something here that needs a line, with the place for its hello.
    async fn needed(&self, place: &mut watch::Receiver<Option<Helping>>) -> Option<Helping> {
        if self.within.door.is_some() {
            return place.borrow_and_update().clone();
        }
        let there = place.wait_for(Option::is_some).await.map(|p| p.clone());
        match there {
            Ok(place) => place,
            Err(_) => std::future::pending().await, // it will never help
        }
    }

    /// Returns when another program has the line.
    pub(crate) async fn keep(&self, lines: &mut JoinSet<Option<Why>>) {
        let mut key = None;
        let mut tries = 0;
        let mut next_pod = None; // until when it hurries, because the service is about to be renewed
        let mut place = match &self.within.help {
            Some(help) => help.place(),
            None => watch::channel(None).1,
        };
        loop {
            let now = self.needed(&mut place).await;
            let opened = timeout(self.of(OPEN_WITHIN), self.open(&mut key, now.clone())).await;
            let wait = match opened.unwrap_or_else(|_| Err(No::Later("no answer".into()))) {
                Ok(line) => {
                    let (number, since) = (line.number, Instant::now());
                    let (tell, told) = oneshot::channel();
                    let task = lines.spawn(serve(line, self.within.clone(), tell, self.second));
                    match over(lines, task.id(), told, &now, &mut place).await {
                        Over::Move => {
                            tracing::info!(line = number, "ioGrid is renewed, a second line opens");
                            (tries, next_pod) = (0, Some(Instant::now() + self.of(MOVE_WITHIN)));
                            continue;
                        }
                        Over::Changed => {
                            // The older one ends when the service has the new one, or here and now.
                            if self.within.door.is_none() && place.borrow().is_none() {
                                tracing::info!(line = number, "nothing needs the line any more");
                                lines.abort_all();
                            } else {
                                tracing::info!(
                                    line = number,
                                    "help with signing in has changed, a second line opens"
                                );
                            }
                            tries = 0;
                            continue;
                        }
                        Over::End(Some(Why::Replaced)) => {
                            return tracing::warn!(line = number, "another program works with the identity of this computer; the line stays closed until ioGrid is started again");
                        }
                        Over::End(why) => {
                            tracing::info!(line = number, ?why, "the line is over");
                            if since.elapsed() >= self.of(STOOD) {
                                tries = 0;
                            }
                            next_pod = None;
                            if why == Some(Why::Words) {
                                WAIT_WORDS
                            } else {
                                longer(&mut tries)
                            }
                        }
                    }
                }
                Err(No::Bye(Why::Key)) if key.is_some() => {
                    key = None;
                    continue;
                }
                Err(No::Bye(Why::Replaced)) => {
                    return tracing::warn!("another program works with the identity of this computer; the line stays closed until ioGrid is started again");
                }
                Err(No::Unknown) => {
                    tracing::warn!(
                        "ioGrid does not know the credential of this computer; no programs for now"
                    );
                    WAIT_UNKNOWN
                }
                Err(No::Bye(Why::Words)) => WAIT_WORDS,
                Err(no) => {
                    if tries == 0 {
                        tracing::info!(reason = %no, "no line; it tries again");
                    } else {
                        tracing::debug!(reason = %no, "no line");
                    }
                    if next_pod.is_some_and(|until| Instant::now() < until) {
                        FIRST_WAIT
                    } else {
                        longer(&mut tries)
                    }
                }
            };
            // Not all computers at the same moment.
            sleep(self.of(wait.mul_f64(1.0 + rand::random::<f64>() / 4.0))).await;
        }
    }

    /// Opens a line. The key stays until there is a new one: nobody knows whether it was spent when the answer
    /// to it is lost.
    async fn open(&self, key: &mut Option<Key>, help: Option<Helping>) -> Result<Line, No> {
        let later = |e: &dyn std::fmt::Display| No::Later(e.to_string());
        let mut request = self
            .ws
            .as_str()
            .into_client_request()
            .map_err(|e| later(&e))?;
        let headers = request.headers_mut();
        headers.insert(SEC_WEBSOCKET_PROTOCOL, HeaderValue::from_static(PROTOCOL));
        headers.insert(AUTHORIZATION, self.authorization.clone());
        let way = self.connect().await.map_err(|e| later(&e))?;
        let limits = WebSocketConfig::default()
            .max_message_size(Some(MAX_BINARY))
            .max_frame_size(Some(MAX_BINARY));
        let (mut ws, _) = client_async_with_config(request, way, Some(limits))
            .await
            .map_err(|e| match e {
                WsError::Http(r) if r.status() == StatusCode::UNAUTHORIZED => No::Unknown,
                WsError::Http(r) => No::Later(r.status().to_string()),
                e => later(&e),
            })?;

        let hello = Message::Hello {
            version: env!("CARGO_PKG_VERSION").into(),
            key: key.clone(),
            help_others: help.as_ref().is_some_and(|help| help.others),
            help: help.map(|help| help.place),
        };
        ws.send(WsMessage::text(hello.write()))
            .await
            .map_err(|e| later(&e))?;
        loop {
            return match ws.next().await {
                Some(Ok(WsMessage::Text(text))) => match Message::read(&text) {
                    Ok(Message::Welcome { number, key: next }) => {
                        *key = Some(next);
                        tracing::info!(line = number, "the line stands");
                        Ok(Line {
                            number: number.get(),
                            ws,
                            stands: Stands::new(&self.up),
                        })
                    }
                    Ok(Message::Bye { why }) => Err(No::Bye(why)),
                    _ => Err(No::Later("no welcome".into())),
                },
                Some(Ok(WsMessage::Ping(_) | WsMessage::Pong(_))) => continue,
                _ => Err(No::Later("closed before the welcome".into())),
            };
        }
    }

    async fn connect(&self) -> io::Result<Box<dyn Stream>> {
        let port = self.url.port_or_known_default().unwrap_or(443);
        let (mut addresses, name): (Vec<SocketAddr>, _) = match self.url.host() {
            Some(Host::Domain(name)) => (
                tokio::net::lookup_host((name, port)).await?.collect(),
                ServerName::try_from(name.to_owned()).ok(),
            ),
            Some(Host::Ipv4(ip)) => (
                vec![(ip, port).into()],
                Some(ServerName::from(std::net::IpAddr::from(ip))),
            ),
            Some(Host::Ipv6(ip)) => (
                vec![(ip, port).into()],
                Some(ServerName::from(std::net::IpAddr::from(ip))),
            ),
            None => (Vec::new(), None),
        };
        // Many homes have an IPv6 address that leads nowhere.
        addresses.sort_by_key(SocketAddr::is_ipv6);
        let mut last = io::Error::new(io::ErrorKind::NotFound, "the name has no address");
        for address in addresses {
            let tcp = match timeout(CONNECT_WITHIN, beside_vpn::connect(address)).await {
                Ok(Ok(tcp)) => tcp,
                Ok(Err(e)) => {
                    last = e;
                    continue;
                }
                Err(_) => {
                    last = io::ErrorKind::TimedOut.into();
                    continue;
                }
            };
            tcp.set_nodelay(true)?;
            if self.url.scheme() != "https" {
                return Ok(Box::new(tcp));
            }
            let name =
                name.ok_or_else(|| io::Error::new(io::ErrorKind::InvalidInput, "no name for TLS"))?;
            let tls = tokio_rustls::TlsConnector::from(self.tls.clone())
                .connect(name, tcp)
                .await?;
            return Ok(Box::new(tls));
        }
        Err(last)
    }
}

/// The certificate authority of a test, whose services have no public name.
#[cfg(feature = "test-ca")]
fn trust_the_test(roots: &mut RootCertStore) -> Result<(), String> {
    use rustls::pki_types::{pem::PemObject, CertificateDer};
    let Some(file) = std::env::var_os("IOGRID_TEST_CA") else {
        return Ok(());
    };
    let authority = CertificateDer::from_pem_file(file).map_err(|e| e.to_string())?;
    roots.add(authority).map_err(|e| e.to_string())
}

/// With the certificates that this program brings along, as for its other calls (see the workspace's
/// `Cargo.toml` for why not those of the system).
fn tls(roots: RootCertStore) -> Arc<ClientConfig> {
    let provider = Arc::new(rustls::crypto::ring::default_provider());
    let mut config = ClientConfig::builder_with_provider(provider)
        .with_safe_default_protocol_versions()
        .expect("ring has all of them")
        .with_root_certificates(roots)
        .with_no_client_auth();
    config.alpn_protocols = vec![b"http/1.1".to_vec()]; // a WebSocket begins with it
    Arc::new(config)
}

enum Over {
    Move,
    /// Where this computer helps with signing in, or whether it does.
    Changed,
    End(Option<Why>),
}

/// Returns when the newest line is over, or when there has to be another one: `said` is the place in its hello, and
/// with the same one there is no reason for another line. An older one may end meanwhile; that means nothing.
async fn over(
    lines: &mut JoinSet<Option<Why>>,
    newest: tokio::task::Id,
    told: oneshot::Receiver<()>,
    said: &Option<Helping>,
    place: &mut watch::Receiver<Option<Helping>>,
) -> Over {
    let mut told = std::pin::pin!(async {
        if told.await.is_err() {
            std::future::pending::<()>().await; // it ends without a move
        }
    });
    let mut changed = std::pin::pin!(async {
        if place.wait_for(|now| now != said).await.is_err() {
            std::future::pending::<()>().await; // it cannot any more
        }
    });
    loop {
        let done = tokio::select! {
            () = &mut told => return Over::Move,
            () = &mut changed => return Over::Changed,
            done = lines.join_next_with_id() => done,
        };
        match done {
            Some(Ok((id, why))) if id == newest => return Over::End(why),
            Some(Err(e)) if e.id() == newest => return Over::End(None),
            Some(_) => {}
            None => return Over::End(None),
        }
    }
}

fn longer(tries: &mut u32) -> Duration {
    let wait = FIRST_WAIT * 2u32.pow((*tries).min(7));
    *tries += 1;
    wait.min(LONGEST_WAIT)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn each_wait_is_twice_as_long() {
        let mut tries = 0;
        let waits: Vec<_> = (0..10).map(|_| longer(&mut tries).as_secs_f64()).collect();
        assert_eq!(
            waits,
            [0.5, 1.0, 2.0, 4.0, 8.0, 16.0, 32.0, 60.0, 60.0, 60.0]
        );
    }

    /// The one thing that the tests of both ends together do not see: they have no certificate.
    #[tokio::test]
    async fn it_checks_the_certificate() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let made = rcgen::generate_simple_self_signed(vec!["localhost".into()]).unwrap();
        let key = rustls::pki_types::PrivatePkcs8KeyDer::from(made.key_pair.serialize_der());
        let server = rustls::ServerConfig::builder_with_provider(Arc::new(
            rustls::crypto::ring::default_provider(),
        ))
        .with_safe_default_protocol_versions()
        .unwrap()
        .with_no_client_auth()
        .with_single_cert(vec![made.cert.der().clone()], key.into())
        .unwrap();
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!(
            "https://localhost:{}",
            listener.local_addr().unwrap().port()
        );
        tokio::spawn(async move {
            let accept = tokio_rustls::TlsAcceptor::from(Arc::new(server));
            while let Ok((tcp, _)) = listener.accept().await {
                if let Ok(mut tls) = accept.accept(tcp).await {
                    let _ = tls.write_all(b"hello").await;
                    let _ = tls.shutdown().await;
                }
            }
        });
        let place = Arc::new(iogrid_workload_program::made_up::MadeUp::new(
            Duration::ZERO,
        ));
        let door = Arc::new(iogrid_workload_program::OpenDoor {
            place,
            port: Box::new(|_| None),
        });
        let within = Within {
            door: Some(door),
            help: None,
        };
        let mut keeper = Keeper::new(
            &url,
            HeaderValue::from_static("x"),
            within,
            watch::Sender::new(true),
        )
        .unwrap();
        assert!(keeper.connect().await.is_err(), "a certificate of nobody");
        let mut roots = RootCertStore::empty();
        roots.add(made.cert.der().clone()).unwrap();
        keeper.tls = tls(roots);
        let mut way = keeper.connect().await.unwrap();
        let mut heard = String::new();
        way.read_to_string(&mut heard).await.unwrap();
        assert_eq!(heard, "hello");
    }
}
