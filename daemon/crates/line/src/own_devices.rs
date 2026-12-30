//! The way of the owner's own devices into the internet, through this computer (docs/adr/0020,
//! docs/contracts/vpn-v1.md).
//!
//! Their phone asks our service for `shop.example:443`, the service asks this computer over the line, and
//! this computer connects, if its guard lets it ([`EgressGuard::connect_own_device`]). No port is open at
//! home, nothing needs the rights of an administrator, and it is the same on Windows, Linux and a Mac.
//!
//! The yes to that is given at this computer and lies in its state folder ([`choose`]). Without it there is
//! no way, whatever the service says. **Nobody writes down where a device goes to:** no target, no name and
//! no address stands in a log, also not in an error.

use std::future::Future;
use std::net::Ipv6Addr;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::task::{ready, Context, Poll};
use std::time::Duration;

use async_trait::async_trait;
use bytes::{Bytes, BytesMut};
use http_body_util::{BodyExt, Empty};
use hyper::body::Frame;
use hyper::{Method, Request, Response, StatusCode};
use iogrid_workload_program::{Body, BodyError, Door, RunId, Trouble};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::{mpsc, watch, OwnedSemaphorePermit, Semaphore};

use iogrid_routing::egress::{EgressError, EgressGuard, ADDRESS_UNKNOWN, NOT_FOR_OWN_DEVICES};

use crate::Helping;

/// The id under which the service asks for this way, "own-devices-v1-1". No order of a customer has it, and
/// customers of another kind would come with another one, which this version does not know.
pub const RUN: &str = "6f776e2d646576696365732d76312d31";
/// The path of a request.
pub const PATH: &str = "/open";
/// The header with the target, `host:port`.
pub const TO: &str = "iogrid-to";
/// The header with the reason why there is no connection.
pub const WHY: &str = "iogrid-why";

/// How many connections are open at once, which is what one line carries.
const MOST_OPEN: usize = 128;
/// What looking a name up and connecting may take together.
const CONNECTS_WITHIN: Duration = Duration::from_secs(10);
/// The most that is read from a website at once.
const PIECE: usize = 32 << 10;
/// How often the owner's yes is looked at.
const LOOKS_EVERY: Duration = Duration::from_secs(1);
/// What a line has to end when the yes is gone. Its connections are closed already.
const LINE_ENDS_WITHIN: Duration = Duration::from_secs(5);

/// The file in the state folder that has the yes.
const FILE: &str = "own-devices";

/// Whether the owner lets their own devices use this computer's internet. What cannot be read is no yes.
pub fn chosen(state_dir: &Path) -> bool {
    std::fs::read_to_string(state_dir.join(FILE)).is_ok_and(|said| said.trim() == "yes")
}

/// Keep what the owner has said, here at this computer. [`keep`] hears it within a second.
pub fn choose(state_dir: &Path, yes: bool) -> std::io::Result<()> {
    let file = state_dir.join(FILE);
    if yes {
        return std::fs::write(file, "yes\n");
    }
    match std::fs::remove_file(file) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}

/// What else on this computer takes requests from the line, which is one for all of it: customers' programs, and
/// help with signing in.
pub struct Others {
    /// Gets every request that is not for this way.
    pub door: Arc<dyn Door>,
    /// Whether they want a line now.
    pub want: watch::Receiver<bool>,
    /// Where this computer helps its own person with signing in: it wants a line while it has a place. Whoever opens
    /// the line gives it the help itself ([`keep_open`](crate::keep_open)).
    pub help: Option<watch::Receiver<Option<Helping>>>,
}

/// Keeps the way open as long as the owner's yes stands and this computer is not `paused`, and the line of
/// this computer as long as somebody wants it. Never returns.
///
/// `line` holds that line, over which the requests come to the door that it gets. It ends when its second
/// argument becomes true. If it ends by itself, another program works with this computer's identity, and no
/// new one is opened until nobody has wanted one, or this program has started anew.
pub async fn keep<L, F>(
    state_dir: PathBuf,
    guard: Arc<EgressGuard>,
    paused: impl Fn() -> bool,
    others: Option<Others>,
    line: L,
) where
    L: Fn(Arc<dyn Door>, watch::Receiver<bool>) -> F,
    F: Future<Output = ()> + Send + 'static,
{
    let (door, mut want, mut help) = match others {
        Some(o) => (Some(o.door), Some(o.want), o.help),
        None => (None, None, None),
    };
    let door = Arc::new(Doors {
        own: OwnDevices::new(guard.clone()),
        others: door,
    });
    let mut open: Option<(watch::Sender<bool>, tokio::task::JoinHandle<()>)> = None;
    let mut was = false;
    loop {
        let own = chosen(&state_dir) && !paused();
        if own != was {
            // First of all: a no ends every connection of a device at once, whatever the line does.
            guard.let_own_devices(own);
            tracing::info!(
                yes = own,
                "the owner's own devices and this computer's internet"
            );
            was = own;
        }
        let others = want.as_ref().is_some_and(|want| *want.borrow())
            || help.as_ref().is_some_and(|place| place.borrow().is_some());
        if own || others {
            open.get_or_insert_with(|| {
                let (end, ends) = watch::channel(false);
                (end, tokio::spawn(line(door.clone(), ends)))
            });
        } else if let Some((end, mut task)) = open.take() {
            end.send_replace(true);
            let ends = tokio::time::timeout(LINE_ENDS_WITHIN, &mut task);
            if ends.await.is_err() {
                task.abort();
            }
        }
        tokio::select! {
            () = tokio::time::sleep(LOOKS_EVERY) => {}
            () = says(&mut want) => {}
            () = says(&mut help) => {}
        }
    }
}

/// Returns when somebody has something new to say. Whoever is not there, or has gone, says nothing.
async fn says<T>(who: &mut Option<watch::Receiver<T>>) {
    let said = match who {
        Some(who) => who.changed().await.is_ok(),
        None => false,
    };
    if !said {
        std::future::pending::<()>().await;
    }
}

/// The door of the whole computer.
struct Doors {
    own: OwnDevices,
    others: Option<Arc<dyn Door>>,
}

#[async_trait]
impl Door for Doors {
    async fn request(
        &self,
        run: &RunId,
        request: Request<Body>,
    ) -> Result<Response<Body>, Trouble> {
        match &self.others {
            Some(others) if run.as_str() != RUN => others.request(run, request).await,
            _ => self.own.request(run, request).await,
        }
    }
}

/// The door through which the owner's own devices go out.
pub struct OwnDevices {
    guard: Arc<EgressGuard>,
    places: Arc<Semaphore>,
}

impl OwnDevices {
    /// A door in front of this guard.
    pub fn new(guard: Arc<EgressGuard>) -> Self {
        let places = Arc::new(Semaphore::new(MOST_OPEN));
        Self { guard, places }
    }

    async fn open(&self, target: &str) -> Result<TcpStream, EgressError> {
        let connect = self.guard.connect_own_device(target, false);
        match tokio::time::timeout(CONNECTS_WITHIN, connect).await {
            Ok(done) => done,
            Err(_) => Err(EgressError::Dial(std::io::ErrorKind::TimedOut.into())),
        }
    }
}

/// Why there is no connection, as the service hears it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Why {
    Refused,
    NotFound,
    NoAnswer,
    Busy,
    NotYet,
}

impl Why {
    fn answer(self) -> Response<Body> {
        let (word, status) = match self {
            Self::Refused => ("refused", StatusCode::FORBIDDEN),
            Self::NotFound => ("not_found", StatusCode::BAD_GATEWAY),
            Self::NoAnswer => ("no_answer", StatusCode::GATEWAY_TIMEOUT),
            Self::Busy => ("busy", StatusCode::SERVICE_UNAVAILABLE),
            Self::NotYet => ("not_yet", StatusCode::SERVICE_UNAVAILABLE),
        };
        let mut answer = Response::new(Empty::new().map_err(|e| match e {}).boxed());
        *answer.status_mut() = status;
        let word = hyper::header::HeaderValue::from_static(word);
        answer.headers_mut().insert(WHY, word);
        answer
    }
}

#[async_trait]
impl Door for OwnDevices {
    async fn request(
        &self,
        run: &RunId,
        request: Request<Body>,
    ) -> Result<Response<Body>, Trouble> {
        // Also for a question without a target: our service asks so whether the yes stands.
        if run.as_str() != RUN || !self.guard.lets_own_devices() {
            return Err(Trouble::Gone);
        }
        let asks = request.method() == Method::POST && request.uri().path() == PATH;
        let mut targets = request.headers().get_all(TO).iter();
        let target = targets.next().filter(|_| asks && targets.next().is_none());
        let Some(target) = target.and_then(|t| target_in(t.to_str().ok()?)) else {
            return Ok(Why::Refused.answer());
        };
        let Ok(place) = self.places.clone().try_acquire_owned() else {
            return Ok(Why::Busy.answer());
        };
        let why = match self.open(&target).await {
            Ok(website) => {
                let (send, bytes) = mpsc::channel(1);
                let whole = Arc::new(AtomicBool::new(false));
                let down = Down {
                    bytes,
                    whole: whole.clone(),
                    over: false,
                };
                let guard = self.guard.clone();
                tokio::spawn(carry(
                    request.into_body(),
                    website,
                    send,
                    guard,
                    whole,
                    place,
                ));
                return Ok(Response::new(down.boxed()));
            }
            Err(EgressError::Blocked(NOT_FOR_OWN_DEVICES)) => return Err(Trouble::Gone),
            Err(EgressError::Blocked(ADDRESS_UNKNOWN)) => Why::NotYet,
            Err(EgressError::Blocked(reason)) => {
                tracing::debug!(reason, "a device asked for something that is refused");
                Why::Refused
            }
            Err(EgressError::Resolve(_)) => Why::NotFound,
            Err(EgressError::Dial(_)) => Why::NoAnswer,
        };
        Ok(why.answer())
    }
}

/// Reads `host:port` and writes it as the guard takes it. `None` for everything that is not exactly that.
fn target_in(text: &str) -> Option<String> {
    let (host, port) = text.rsplit_once(':')?;
    let digits = !port.is_empty() && port.bytes().all(|b| b.is_ascii_digit());
    let port: u16 = port.parse().ok().filter(|p| digits && *p > 0)?;
    if let Some(v6) = host.strip_prefix('[').and_then(|h| h.strip_suffix(']')) {
        return Some(format!("[{}]:{port}", v6.parse::<Ipv6Addr>().ok()?));
    }
    let host = host.strip_suffix('.').unwrap_or(host).to_ascii_lowercase();
    let letters = |b: u8| b.is_ascii_alphanumeric() || b"-_.".contains(&b);
    ((1..=253).contains(&host.len()) && host.bytes().all(letters)).then(|| format!("{host}:{port}"))
}

/// Carries the bytes of one connection both ways, until the website has said its last word, the device hangs
/// up, or the owner says no.
async fn carry(
    mut from_device: Body,
    website: TcpStream,
    to_device: mpsc::Sender<Bytes>,
    guard: Arc<EgressGuard>,
    whole: Arc<AtomicBool>,
    _place: OwnedSemaphorePermit,
) {
    let (mut read, mut write) = website.into_split();
    let up = async {
        while let Some(frame) = from_device.frame().await {
            let Ok(bytes) = frame?.into_data() else {
                continue;
            };
            if write.write_all(&bytes).await.is_err() {
                // It takes no more. What it still says goes to the device.
                return Ok(());
            }
        }
        // The device has said its last word, and may still listen.
        let _ = write.shutdown().await;
        Ok::<_, BodyError>(())
    };
    let down = async {
        let mut piece = BytesMut::new();
        loop {
            piece.reserve(PIECE);
            if read.read_buf(&mut piece).await? == 0 {
                return Ok::<_, BodyError>(());
            }
            if to_device.send(piece.split().freeze()).await.is_err() {
                return Err("the device has hung up".into());
            }
        }
    };
    let both = async {
        tokio::pin!(up, down);
        tokio::select! {
            done = &mut down => done,
            sent = &mut up => match sent {
                Ok(()) => down.await,
                Err(e) => Err(e),
            },
        }
    };
    tokio::select! {
        done = both => whole.store(done.is_ok(), Ordering::Release),
        () = guard.no_own_devices() => {}
        () = to_device.closed() => {}
    }
}

/// What the website sends. When the connection broke off, the body does as well: half a page must not look
/// like a whole one.
struct Down {
    bytes: mpsc::Receiver<Bytes>,
    whole: Arc<AtomicBool>,
    over: bool,
}

impl hyper::body::Body for Down {
    type Data = Bytes;
    type Error = BodyError;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BodyError>>> {
        if self.over {
            return Poll::Ready(None);
        }
        Poll::Ready(match ready!(self.bytes.poll_recv(cx)) {
            Some(bytes) => Some(Ok(Frame::data(bytes))),
            None => {
                self.over = true;
                let whole = self.whole.load(Ordering::Acquire);
                (!whole).then(|| Err("the connection broke off".into()))
            }
        })
    }
}

#[cfg(test)]
#[path = "own_devices/tests.rs"]
mod tests;
