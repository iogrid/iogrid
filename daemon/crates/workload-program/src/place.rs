//! The place in which a customer's program is locked, and how a request gets in to it.

use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use bytes::Bytes;
use http_body_util::{BodyExt, Empty};
use hyper::{header, Request, Response};
use hyper_util::rt::TokioIo;
use tokio::io::{AsyncRead, AsyncWrite};

use crate::order::{Offer, Order, RunId};
use crate::{Body, Door};

/// Why something could not be done.
#[derive(Debug, thiserror::Error)]
pub enum Trouble {
    /// The image is at fault: another computer would fare no better.
    #[error("the image: {0}")]
    Image(String),
    /// Its command cannot be started. The same.
    #[error("the start: {0}")]
    Start(String),
    /// This computer is at fault. Another one may do it.
    #[error("this computer: {0}")]
    Here(String),
    /// There is no such run here, or it takes no request now.
    #[error("no such run")]
    Gone,
}

/// The way to the port of a program.
pub trait Stream: AsyncRead + AsyncWrite + Send + Unpin {}
impl<T: AsyncRead + AsyncWrite + Send + Unpin> Stream for T {}

/// How a program ended.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Exit {
    /// 128 and the number of the signal if one ended it.
    pub code: i32,
    /// It was ended because it wanted more memory than it has.
    pub memory: bool,
}

/// A part of what a program has written.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Log {
    /// Both of its outputs, in the order of time.
    pub bytes: Bytes,
    /// Where the next part begins.
    pub next: u64,
}

/// A place locks one run away from the owner's computer, from his home and from other runs: an own kernel, or
/// one that answers the program's calls itself. A container alone is no place.
///
/// The one that calls it (the worker) has one task for each run and calls these in this order: `prepare`,
/// `start`, then the rest, and `clean` at the end, whatever happened before. All of them may be called for
/// several runs at once. A future that is dropped leaves nothing behind that `clean` does not take away.
#[async_trait]
pub trait Place: Send + Sync + 'static {
    /// Which place this is, for a log: "gvisor", "wsl", "tart", "kvm".
    fn name(&self) -> &'static str;

    /// What it can give to one more program now, or one sentence for the owner why it can give nothing. The
    /// internet in it is what the place can do; the worker takes it off without the owner's yes.
    async fn offer(&self) -> Result<Offer, String>;

    /// Fetches the image, or takes one that is there, and checks its digest. May take many minutes. The image
    /// is not started and nothing of it runs.
    async fn prepare(&self, order: &Order) -> Result<(), Trouble>;

    /// Starts the program with exactly the processors, memory and card of the order, an empty disk of its own,
    /// and no network but the one that the order allows.
    async fn start(&self, order: &Order) -> Result<(), Trouble>;

    /// Opens a connection to a port of a running program. It needs no network in the place.
    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble>;

    /// Returns when the program has ended.
    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble>;

    /// What the program has written from this byte on; nothing new is an empty part. A place keeps the last
    /// MiB, and `next` may jump over what is gone.
    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble>;

    /// Asks the program to end, and ends it when `grace` is over. A run that is not there is no error.
    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble>;

    /// Takes away everything of the run: what still runs, its disk, what it had in the memory of the card.
    /// The image may stay, within the space that the owner has given. May be called again and again.
    async fn clean(&self, run: &RunId) -> Result<(), Trouble>;

    /// Takes away what no run has needed for a long time. The worker says when, also while nothing may begin.
    async fn tidy(&self) {}

    /// The runs that something is there of. After a start of this program they are cleaned before the first
    /// poll.
    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble>;
}

/// How long the path `ready` has for its answer.
const READY_WITHIN: Duration = Duration::from_secs(5);

/// Asks a program once whether it is ready. `false` is "not yet". A program without a port is ready at once.
pub async fn is_ready(place: &dyn Place, order: &Order) -> Result<bool, Trouble> {
    if order.port == 0 {
        return Ok(true);
    }
    let ask = async {
        let way = match place.connect(&order.run_id, order.port).await {
            Ok(way) => way,
            Err(Trouble::Gone) => return Err(Trouble::Gone),
            Err(_) => return Ok(false), // nothing listens there yet
        };
        if order.ready.is_empty() {
            return Ok(true);
        }
        let ask = Request::get(&order.ready)
            .header(header::HOST, "localhost")
            .header(header::CONNECTION, "close")
            .body(Empty::new().map_err(|e| match e {}).boxed())
            .map_err(|e| Trouble::Start(format!("the path for ready: {e}")))?;
        Ok(over(way, ask).await.is_ok_and(|r| r.status().is_success()))
    };
    tokio::time::timeout(READY_WITHIN, ask)
        .await
        .unwrap_or(Ok(false))
}

/// Sends a request to a program and returns when its answer begins.
pub async fn request(
    place: &dyn Place,
    run: &RunId,
    port: u16,
    request: Request<Body>,
) -> Result<Response<Body>, Trouble> {
    over(place.connect(run, port).await?, request)
        .await
        .map_err(|e| Trouble::Here(format!("the program has not answered: {e}")))
}

/// One request over a connection of its own: HTTP/1.1, which every program speaks.
async fn over(way: Box<dyn Stream>, request: Request<Body>) -> hyper::Result<Response<Body>> {
    let (mut sender, connection) = hyper::client::conn::http1::handshake(TokioIo::new(way)).await?;
    // It ends with the answer, or when nobody reads that any more.
    tokio::spawn(async move {
        if let Err(e) = connection.await {
            tracing::debug!(error = %e, "a connection to a program ended");
        }
    });
    let answer = sender.send_request(request).await?;
    Ok(answer.map(|b| b.map_err(Into::into).boxed()))
}

/// The port of a run that takes requests now; `None` if it takes none.
pub type PortOf = Box<dyn Fn(&RunId) -> Option<u16> + Send + Sync>;

/// The door to the runs of one place that are ready, for a test or a small worker.
pub struct OpenDoor<P: ?Sized> {
    /// Where they run.
    pub place: Arc<P>,
    /// Which of them take requests, and where.
    pub port: PortOf,
}

#[async_trait]
impl<P: Place> Door for OpenDoor<P> {
    async fn request(&self, run: &RunId, r: Request<Body>) -> Result<Response<Body>, Trouble> {
        let port = (self.port)(run).ok_or(Trouble::Gone)?;
        request(self.place.as_ref(), run, port, r).await
    }
}
