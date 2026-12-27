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
mod limit;
mod loss;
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
use hyper::{Request, Response, StatusCode};
use iogrid_workload_program::{Body, Door, OpenDoor, Place, RunId, Stream, Trouble};
use parking_lot::Mutex;
use tokio::sync::{oneshot, Semaphore};

use crate::find::Finder;
use crate::keys::Key;
use crate::limit::Limit;
use crate::records::{Came, Pipe, Records};
use crate::router::Router;
use crate::session::Session;
use crate::socket::Socket;
use crate::words::{Message, AGAIN, END, OPEN, READY, TRY};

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

/// The door of a line that also lets direct connections in.
struct Beside(Home, Arc<dyn Port>);

#[async_trait]
impl Door for Beside {
    async fn request(&self, run: &RunId, r: Request<Body>) -> Result<Response<Body>, Trouble> {
        self.1.request(run, r).await
    }

    async fn direct(&self, run: &RunId, request: Body) -> Option<Response<Body>> {
        Some(self.0.pipe(run, request).await)
    }
}

/// What the owner has said yes to.
#[derive(Debug, Clone, Copy)]
pub struct Config {
    /// May the router be asked to open a port, while somebody is connected.
    pub ask_router: bool,
    /// Every connection stays on the way over the service. It is encrypted from end to end as a direct one, and no
    /// customer learns an address of this computer.
    pub hidden: bool,
}

impl Default for Config {
    fn default() -> Self {
        Self {
            ask_router: true,
            hidden: false,
        }
    }
}

/// How many customers' ends may be connected at once.
const MOST: usize = 256;
/// And to one run.
const MOST_OF_RUN: usize = 32;
/// How long the first word may take.
const FIRST_WITHIN: Duration = Duration::from_secs(5);
/// How many looks for a way all of them get together: so many at once, and then one in this time. Who gets none
/// stays on the way over the service.
const LOOKS: (u32, Duration) = (64, Duration::from_millis(250));
/// How often this end looks whether its addresses are others now.
const LOOK_EVERY: Duration = Duration::from_secs(3);

/// This end of all direct connections. It ends with its last clone.
#[derive(Clone)]
pub struct Home(Arc<Inner>);

/// A run, the certificate of a customer's end, and the word of the service for the customer.
type Who = (RunId, Vec<u8>, String);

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
    /// The memory for questions to a model.
    room: Arc<Semaphore>,
    looks: Mutex<Limit>,
    hidden: bool,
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
        let socket = Socket::open(config.hidden)?;
        let router = Router::new(socket.port4(), config.ask_router && !config.hidden);
        Self::over(door, socket, router, Rate::Measured, config.hidden)
    }

    /// The same in a network that is made up. `opened` is a port that its router has opened, and `rate` is there to
    /// compare.
    #[cfg(feature = "made-up")]
    pub fn start_made_up(
        door: Arc<dyn Port>,
        net: made_up::Net,
        opened: Option<SocketAddr>,
        rate: Rate,
        hidden: bool,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        let router = Router::made_up(opened);
        Self::over(door, Socket::made_up(net)?, router, rate, hidden)
    }

    fn over(
        door: Arc<dyn Port>,
        socket: Arc<Socket>,
        router: Router,
        rate: Rate,
        hidden: bool,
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
            room: Arc::new(Semaphore::new(ai::ROOM)),
            looks: Mutex::new(Limit::new(LOOKS.0, LOOKS.1)),
            hidden,
        });
        tokio::spawn(accept(endpoint, Arc::downgrade(&inner)));
        tokio::spawn(look(Arc::downgrade(&inner)));
        Ok(Self(inner))
    }

    /// The door for a line: the requests to the programs as before, and beside them the direct way.
    pub fn beside(self) -> Arc<dyn Door> {
        let port = self.0.door.clone();
        Arc::new(Beside(self, port))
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
        let who = (run.clone(), open.cert, open.who);
        let Some(session) = self.0.session(who.clone(), open.counted) else {
            return status(StatusCode::SERVICE_UNAVAILABLE);
        };
        let at = socket::made_up(self.0.next.fetch_add(1, Ordering::Relaxed));
        // Each of the two ends when the other one does.
        let (answer_lives, answer_gone) = oneshot::channel();
        let (reader_lives, reader_gone) = oneshot::channel::<()>();
        let (pipe, answer) = Pipe::new(answer_lives, reader_gone);
        pipe.say(&Message {
            cert: session.key.cert.to_vec(),
            hidden: self.0.hidden,
            ..Message::new(READY)
        });
        self.0.socket.attach(at, pipe.clone());
        self.0.pipes.lock().insert(at, session.clone());
        session.attach(at, pipe, open.stun);
        let inner = Arc::downgrade(&self.0);
        let socket = self.0.socket.clone();
        tokio::spawn(async move {
            let _reader_lives = reader_lives;
            let last = tokio::select! {
                last = read(request, records, at, &session, &socket, &inner) => last,
                _ = answer_gone => None,
            };
            session.detach(at);
            socket.detach(&at);
            if let Some(inner) = inner.upgrade() {
                inner.pipes.lock().remove(&at);
                if last.is_some() {
                    inner.end(&who);
                }
            }
        });
        Response::new(answer.boxed())
    }
}

/// The service has said that this customer may not come here any more.
struct Ended;

/// Reads what comes through a pipe, until it ends or something comes that is not in the contract.
async fn read(
    mut request: Body,
    mut records: Records,
    at: SocketAddr,
    session: &Session,
    socket: &Arc<Socket>,
    inner: &Weak<Inner>,
) -> Option<Ended> {
    loop {
        while let Some(came) = records.next().ok()? {
            match came {
                Came::Packet(packet) => socket.bring(at, packet),
                Came::Word(word) => {
                    let word = Message::read(&word).ok()?;
                    let inner = inner.upgrade()?;
                    if word.kind == END {
                        return Some(Ended);
                    }
                    if word.kind == TRY && (inner.hidden || !inner.looks.lock().take()) {
                        continue;
                    }
                    let opened = inner.router.opened();
                    session.hear(word, |servers| Finder {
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
    /// Closes the connection of somebody who may not come here any more, and forgets it.
    fn end(&self, who: &Who) {
        let gone = {
            let mut sessions = self.sessions.lock();
            let gone = sessions.remove(who);
            if gone.is_some() && sessions.is_empty() {
                self.router.close();
            }
            gone
        };
        if let Some(session) = gone {
            session.close();
        }
    }

    fn session(&self, key: Who, counted: bool) -> Option<Arc<Session>> {
        let mut sessions = self.sessions.lock();
        if let Some(session) = sessions.get(&key) {
            return (session.counted == counted).then(|| session.clone());
        }
        let of_run = sessions.keys().filter(|(run, ..)| *run == key.0).count();
        if sessions.len() >= MOST || of_run >= MOST_OF_RUN {
            return None; // the others go through the door
        }
        let (socket, transport) = (self.socket.clone(), self.transport.clone());
        let (run, tool, room) = (key.0.clone(), key.1.clone(), self.room.clone());
        let session = Session::new(run, tool, counted, socket, transport, room)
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
            sessions.retain(|_, s| {
                let over = s.is_over();
                if over {
                    s.close();
                }
                !over
            });
            if before > 0 && sessions.is_empty() {
                inner.router.close();
            }
            sessions.values().cloned().collect()
        };
        if left.is_empty() || inner.hidden {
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

#[cfg(test)]
mod tests {
    use super::*;
    use bytes::Bytes;
    use hyper::body::Frame;
    use hyper::Request;
    use iogrid_workload_program::BodyError;
    use std::pin::Pin;
    use std::task::{Context, Poll};
    use tokio::sync::mpsc;

    struct Nothing;

    #[async_trait]
    impl Door for Nothing {
        async fn request(&self, _: &RunId, _: Request<Body>) -> Result<Response<Body>, Trouble> {
            Err(Trouble::Gone)
        }
    }

    #[async_trait]
    impl Port for Nothing {
        async fn connect(&self, _: &RunId) -> Result<Box<dyn Stream>, Trouble> {
            Err(Trouble::Gone)
        }
    }

    struct Up(mpsc::UnboundedReceiver<Bytes>);

    impl hyper::body::Body for Up {
        type Data = Bytes;
        type Error = BodyError;
        fn poll_frame(
            mut self: Pin<&mut Self>,
            cx: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Bytes>, BodyError>>> {
            self.0.poll_recv(cx).map(|b| b.map(|b| Ok(Frame::data(b))))
        }
    }

    /// The service, at the other end of a pipe.
    struct Service {
        up: mpsc::UnboundedSender<Bytes>,
        down: Body,
        came: Records,
    }

    fn run() -> RunId {
        RunId::try_from("0123456789abcdef0123456789abcdef".to_owned()).unwrap()
    }

    impl Service {
        async fn open(home: &Home, tool: &Key, who: &str) -> Self {
            let (up, from) = mpsc::unbounded_channel();
            let mut service = Self {
                up,
                down: Empty::new().map_err(|e| match e {}).boxed(),
                came: Records::default(),
            };
            service.say(&Message {
                cert: tool.cert.to_vec(),
                who: who.into(),
                ..Message::new(OPEN)
            });
            service.down = home.pipe(&run(), Up(from).boxed()).await.into_body();
            let ready = service.hears().await.unwrap();
            assert_eq!((ready.kind.as_str(), ready.hidden), (READY, home.0.hidden));
            service
        }

        fn say(&self, m: &Message) {
            let word = m.write();
            let mut record = vec![0, (word.len() >> 8) as u8, word.len() as u8];
            record.extend(word);
            let _ = self.up.send(record.into());
        }

        /// The next word of the home; none when the pipe has ended.
        async fn hears(&mut self) -> Option<Message> {
            loop {
                if let Came::Word(word) = match self.came.next().unwrap() {
                    Some(came) => came,
                    None => {
                        let piece = self.down.frame().await?.ok()?;
                        self.came.add(piece.data_ref()?);
                        continue;
                    }
                } {
                    return Some(Message::read(&word).unwrap());
                }
            }
        }

        /// The home ends the pipe.
        async fn ends(&mut self) {
            let end = async { while self.hears().await.is_some() {} };
            let within = Duration::from_secs(5);
            let ended = tokio::time::timeout(within, end).await;
            ended.expect("the pipe goes on");
        }

        /// Asks for so many looks, with time for each, and says how many it got.
        async fn looks(&mut self, times: usize) -> usize {
            let mut got = 0;
            for _ in 0..times {
                self.say(&look("user"));
                let wait = Duration::from_millis(5);
                while let Ok(Some(m)) = tokio::time::timeout(wait, self.hears()).await {
                    got += usize::from(m.kind == TRY);
                }
            }
            got
        }
    }

    fn look(user: &str) -> Message {
        Message {
            round: 1,
            user: user.into(),
            password: "0123456789abcdefABCDEF".into(),
            ..Message::new(TRY)
        }
    }

    fn home() -> Home {
        started(false)
    }

    fn started(hidden: bool) -> Home {
        let config = Config {
            ask_router: false,
            hidden,
        };
        Home::start(Arc::new(Nothing), config).unwrap()
    }

    /// Who wants to stay hidden says so, tells no address however often somebody asks, and has no port that a
    /// network reaches.
    #[tokio::test]
    async fn a_hidden_home_tells_no_address() {
        let (home, tool) = (started(true), Key::new().unwrap());
        let mut service = Service::open(&home, &tool, "a").await;
        assert_eq!(service.looks(5).await, 0);
        let hosts = home.0.socket.ports();
        assert!(!hosts.is_empty() && hosts.iter().all(|a| a.ip().is_loopback()));
        assert_eq!(home.0.sessions.lock().len(), 1);
    }

    /// Every look sends packets to addresses that somebody else has named, so there are not as many as one wants:
    /// neither for one customer nor for all together.
    #[tokio::test]
    async fn looks_come_at_a_measured_pace() {
        let begin = std::time::Instant::now();
        let most = |(at_once, every): (u32, Duration)| {
            at_once as usize + (begin.elapsed().as_millis() / every.as_millis()) as usize
        };
        let (home, tool) = (home(), Key::new().unwrap());
        let mut service = Service::open(&home, &tool, "a").await;
        let one = service.looks(100).await;
        assert!((1..=most(session::LOOKS)).contains(&one), "{one} looks");

        let mut all = one;
        for n in 0..16 {
            let mut service = Service::open(&home, &tool, &n.to_string()).await;
            all += service.looks(session::LOOKS.0 as usize).await;
        }
        assert!((one + 1..=most(LOOKS)).contains(&all), "{all} looks");
    }

    /// The longest names that are let in fit into a packet, and a longer one ends its pipe and nothing else.
    #[tokio::test]
    async fn no_name_ends_this_program() {
        let (home, tool) = (home(), Key::new().unwrap());
        let mut service = Service::open(&home, &tool, "a").await;
        let longest = Message {
            password: "p".repeat(128),
            ..look(&"u".repeat(64))
        };
        service.say(&longest);
        service.say(&Message {
            round: 1,
            candidate: "candidate:1 1 udp 2130706431 192.0.2.9 4000 typ host".into(),
            ..Message::new(crate::words::AT)
        });
        tokio::time::sleep(Duration::from_millis(500)).await;
        service.say(&look(&"u".repeat(2000)));
        service.ends().await;
        Service::open(&home, &tool, "a").await;
    }

    /// Who may not come here any more is out at once, and without the service nobody stays for long.
    #[tokio::test]
    async fn the_service_can_end_a_connection() {
        let (home, tool) = (home(), Key::new().unwrap());
        let mut service = Service::open(&home, &tool, "a").await;
        let session = home.0.sessions.lock().values().next().unwrap().clone();
        assert!(!session.is_over());
        service.say(&Message::new(END));
        service.ends().await;
        tokio::time::timeout(Duration::from_secs(5), async {
            while !home.0.sessions.lock().is_empty() {
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .unwrap();
    }

    /// A certificate is no secret. Somebody else who shows it gets a session of his own, and the first one stays
    /// as it is.
    #[tokio::test]
    async fn the_same_certificate_of_somebody_else_is_somebody_else() {
        let (home, tool) = (home(), Key::new().unwrap());
        let mut first = Service::open(&home, &tool, "a").await;
        let _second = Service::open(&home, &tool, "b").await;
        assert_eq!(home.0.sessions.lock().len(), 2);
        first.say(&look("user"));
        assert_eq!(first.hears().await.unwrap().kind, TRY);
    }
}
