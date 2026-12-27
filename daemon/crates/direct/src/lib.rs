//! The direct way from a customer's end to his program on this computer (docs/adr/0016,
//! docs/contracts/direct-v1.md). The other end is `coordinator/direct`.
//!
//! The service introduces the two: over a pipe on the line it tells each the other's certificate and addresses.
//! Between them is one QUIC connection. It begins over that pipe, whose packets the service passes on and cannot
//! read, and moves to a direct way as soon as ICE has found one. This end only follows: it answers there where
//! the last packet came from (RFC 9000, section 9).
//!
//! * [`Home`]: this end. The line gives it each `POST /v1/runs/<run>/direct`.
//! * [`Port`]: how it comes to a program.

mod addresses;
mod ai;
mod count;
mod find;
mod keys;
#[cfg(feature = "made-up")]
pub mod made_up;
mod pace;
mod records;
mod router;
mod session;
mod socket;
mod stun;
mod words;

use std::collections::HashMap;
use std::net::SocketAddr;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Weak};
use std::time::Duration;

use async_trait::async_trait;
use http_body_util::{BodyExt, Empty};
use hyper::{Response, StatusCode};
use iogrid_workload_program::{Body, Door, OpenDoor, Place, RunId, Stream, Trouble};
use parking_lot::Mutex;
use tokio::sync::oneshot;

use crate::find::Finder;
use crate::keys::Key;
use crate::records::{Came, Pipe, Records};
use crate::router::Router;
use crate::session::Session;
use crate::socket::Socket;
use crate::words::{Message, AGAIN, OPEN, READY};

/// How a customer's bytes come to his program.
#[async_trait]
pub trait Port: Door {
    /// A connection to the port of a run that takes requests now. [`Trouble::Gone`] for any other.
    async fn connect(&self, run: &RunId) -> Result<Box<dyn Stream>, Trouble>;
}

#[async_trait]
impl<P: Place> Port for OpenDoor<P> {
    async fn connect(&self, run: &RunId) -> Result<Box<dyn Stream>, Trouble> {
        let port = (self.port)(run).ok_or(Trouble::Gone)?;
        self.place.connect(run, port).await
    }
}

/// What the owner has said yes to.
#[derive(Debug, Clone, Copy)]
pub struct Config {
    /// May his router be asked to open a port, while somebody is connected.
    pub ask_router: bool,
}

impl Default for Config {
    fn default() -> Self {
        Self { ask_router: true }
    }
}

/// How many customers' ends may be connected at once.
const MOST: usize = 256;
/// And to one run.
const MOST_OF_RUN: usize = 32;
/// How long the first word may take.
const FIRST_WITHIN: Duration = Duration::from_secs(5);
/// How often this end looks whether its addresses are others now.
const LOOK_EVERY: Duration = Duration::from_secs(3);

/// This end of all direct connections. It ends with its last clone.
#[derive(Clone)]
pub struct Home(Arc<Inner>);

/// A run, and the certificate of a customer's end.
type Who = (RunId, Vec<u8>);

struct Inner {
    endpoint: quinn::Endpoint,
    socket: Arc<Socket>,
    router: Router,
    door: Arc<dyn Port>,
    transport: Arc<quinn::TransportConfig>,
    sessions: Mutex<HashMap<Who, Arc<Session>>>,
    /// Whose pipe an address that is made up stands for.
    pipes: Mutex<HashMap<SocketAddr, Arc<Session>>>,
    next: AtomicU64,
}

/// What decides how fast a home sends.
#[derive(Clone, Copy, Debug, Default)]
pub enum Rate {
    /// What the way was measured to carry.
    #[default]
    Measured,
    /// The two that `quinn` has.
    Cubic,
    Bbr,
}

impl Drop for Inner {
    fn drop(&mut self) {
        self.router.close();
        self.endpoint.close(quinn::VarInt::from_u32(0), b"");
    }
}

impl Home {
    /// Opens the socket. It has to be called within tokio.
    pub fn start(
        door: Arc<dyn Port>,
        config: Config,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        let socket = Socket::open()?;
        let router = Router::new(socket.port4(), config.ask_router);
        Self::over(door, socket, router, Rate::Measured)
    }

    /// The same in a network that is made up. `opened` is a port that its router has opened, and `rate` is there to
    /// compare.
    #[cfg(feature = "made-up")]
    pub fn start_made_up(
        door: Arc<dyn Port>,
        net: made_up::Net,
        opened: Option<SocketAddr>,
        rate: Rate,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        Self::over(door, Socket::made_up(net)?, Router::made_up(opened), rate)
    }

    fn over(
        door: Arc<dyn Port>,
        socket: Arc<Socket>,
        router: Router,
        rate: Rate,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        // Each connection has a configuration of its own. This one lets nobody in: its key is known to no one.
        let nobody = Key::new()?;
        let tls = nobody.tls(nobody.cert.clone())?;
        let quic = quinn::crypto::rustls::QuicServerConfig::try_from(tls)?;
        let mut endpoint = quinn::EndpointConfig::default();
        // So that a packet of STUN among those of QUIC is never taken for one (RFC 9443).
        endpoint.grease_quic_bit(false);
        let endpoint = quinn::Endpoint::new_with_abstract_socket(
            endpoint,
            Some(quinn::ServerConfig::with_crypto(Arc::new(quic))),
            socket.clone(),
            Arc::new(quinn::TokioRuntime),
        )?;
        let inner = Arc::new(Inner {
            endpoint: endpoint.clone(),
            socket,
            router,
            door,
            transport: session::transport(rate),
            sessions: Mutex::default(),
            pipes: Mutex::default(),
            next: AtomicU64::new(1),
        });
        tokio::spawn(accept(endpoint, Arc::downgrade(&inner)));
        tokio::spawn(look(Arc::downgrade(&inner)));
        Ok(Self(inner))
    }

    /// Serves one `POST /v1/runs/<run>/direct` of the line: a customer's end wants to connect to this run. It
    /// returns as soon as the answer begins; both bodies stay open. When the line breaks, the connection
    /// waits for the next pipe with the same certificate, or lives on over its direct way.
    pub async fn pipe(&self, run: &RunId, mut request: Body) -> Response<Body> {
        let mut records = Records::default();
        let open = tokio::time::timeout(FIRST_WITHIN, async {
            loop {
                if let Some(came) = records.next().ok()? {
                    return Some(came);
                }
                records.add(request.frame().await?.ok()?.data_ref()?);
            }
        });
        let open = match open.await {
            Ok(Some(Came::Word(word))) => Message::read(&word).ok().filter(|m| m.kind == OPEN),
            _ => None,
        };
        let Some(open) = open else {
            return status(StatusCode::BAD_REQUEST);
        };
        let Some(session) = self.0.session(run, open.cert, open.counted) else {
            return status(StatusCode::SERVICE_UNAVAILABLE);
        };
        let at = socket::made_up(self.0.next.fetch_add(1, Ordering::Relaxed));
        // Each of the two ends when the other one does.
        let (answer_lives, answer_gone) = oneshot::channel();
        let (reader_lives, reader_gone) = oneshot::channel::<()>();
        let (pipe, answer) = Pipe::new(answer_lives, reader_gone);
        pipe.say(&Message {
            cert: session.key.cert.to_vec(),
            ..Message::new(READY)
        });
        self.0.socket.attach(at, pipe.clone());
        self.0.pipes.lock().insert(at, session.clone());
        session.attach(at, pipe, open.stun);
        let inner = Arc::downgrade(&self.0);
        let socket = self.0.socket.clone();
        tokio::spawn(async move {
            let _reader_lives = reader_lives;
            tokio::select! {
                _ = read(request, records, at, &session, &socket, &inner) => {}
                _ = answer_gone => {}
            }
            session.detach(at);
            socket.detach(&at);
            if let Some(inner) = inner.upgrade() {
                inner.pipes.lock().remove(&at);
            }
        });
        Response::new(answer.boxed())
    }
}

/// Reads what comes through a pipe, until it ends or something comes that is not in the contract.
async fn read(
    mut request: Body,
    mut records: Records,
    at: SocketAddr,
    session: &Session,
    socket: &Arc<Socket>,
    inner: &Weak<Inner>,
) -> Option<()> {
    loop {
        while let Some(came) = records.next().ok()? {
            match came {
                Came::Packet(packet) => socket.bring(at, packet),
                Came::Word(word) => {
                    let opened = inner.upgrade()?.router.opened();
                    session.hear(Message::read(&word).ok()?, |servers| Finder {
                        socket: socket.clone(),
                        servers,
                        opened,
                    });
                }
            }
        }
        records.add(request.frame().await?.ok()?.data_ref()?);
    }
}

fn status(status: StatusCode) -> Response<Body> {
    let mut r = Response::new(Empty::new().map_err(|e| match e {}).boxed());
    *r.status_mut() = status;
    r
}

impl Inner {
    fn session(&self, run: &RunId, tool: Vec<u8>, counted: bool) -> Option<Arc<Session>> {
        let mut sessions = self.sessions.lock();
        let key = (run.clone(), tool);
        if let Some(session) = sessions.get(&key) {
            return (session.counted == counted).then(|| session.clone());
        }
        let of_run = sessions.keys().filter(|(other, _)| other == run).count();
        if sessions.len() >= MOST || of_run >= MOST_OF_RUN {
            return None; // the others go through the door
        }
        let (socket, transport) = (self.socket.clone(), self.transport.clone());
        let session = Session::new(key.0.clone(), key.1.clone(), counted, socket, transport)
            .inspect_err(|e| tracing::warn!(error = %e, "no key for a direct connection"))
            .ok()?;
        if sessions.is_empty() {
            self.router.open();
        }
        let session = Arc::new(session);
        sessions.insert(key, session.clone());
        Some(session)
    }
}

/// Lets the connections in. Their first packets come through a pipe, and that says who it is.
async fn accept(endpoint: quinn::Endpoint, inner: Weak<Inner>) {
    while let Some(incoming) = endpoint.accept().await {
        let Some(inner) = inner.upgrade() else {
            return;
        };
        let session = inner.pipes.lock().get(&incoming.remote_address()).cloned();
        match session {
            Some(session) => {
                tokio::spawn(session.serve(incoming, inner.door.clone()));
            }
            None => incoming.ignore(),
        }
    }
}

/// Forgets who has gone, and tells the others when this computer has other addresses.
async fn look(inner: Weak<Inner>) {
    let Some(mut opened) = inner.upgrade().map(|i| i.router.opened()) else {
        return;
    };
    let mut hosts = Vec::new();
    loop {
        tokio::time::sleep(LOOK_EVERY).await;
        let Some(inner) = inner.upgrade() else {
            return;
        };
        let left: Vec<Arc<Session>> = {
            let mut sessions = inner.sessions.lock();
            let before = sessions.len();
            sessions.retain(|_, s| !s.is_over());
            if before > 0 && sessions.is_empty() {
                inner.router.close();
            }
            sessions.values().cloned().collect()
        };
        if left.is_empty() {
            hosts.clear();
            continue;
        }
        let now = inner.socket.hosts();
        let moved = !hosts.is_empty() && hosts != now;
        hosts = now;
        let has_port =
            opened.has_changed().unwrap_or(false) && opened.borrow_and_update().is_some();
        if moved || has_port {
            left.iter().for_each(|s| s.say(&Message::new(AGAIN)));
        }
    }
}
