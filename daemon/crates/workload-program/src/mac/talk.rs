//! What iogridd and the machine of a run say to each other (`iogrid-program-machine`). A stranger's program is
//! behind it, so nothing that comes from there is believed: a frame that keeps to no form ends the talk.

use std::future::pending;
use std::io;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::Arc;
use std::task::{Context, Poll};
use std::time::Duration;

use iogrid_program_machine::{
    frame, read_head, words, Ask, Kind, No, Say, Start, Tell, BEAT, HEAD, LONGEST, LONGEST_ASK,
};
use parking_lot::Mutex;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWriteExt, DuplexStream, ReadBuf, ReadHalf};
use tokio::net::unix::{OwnedReadHalf, OwnedWriteHalf};
use tokio::net::UnixStream;
use tokio::sync::{mpsc, oneshot, watch, Notify, OwnedSemaphorePermit, Semaphore};
use tokio::task::JoinHandle;
use tokio::time::{interval, sleep, sleep_until, timeout, Instant};

use super::Runs;
use crate::fetch::here;
use crate::limits::{Tail, BEGIN, CONNECT};
use crate::place::{Exit, Stream, Trouble};

/// So many bytes at a time, as the machine does it: more would be a packet in several parts.
const PIECE: usize = 16 << 10;
/// What still comes after a machine is off, comes at once.
const LAST: Duration = Duration::from_secs(2);
/// So much longer than its program a machine may take to end.
const LATER: Duration = Duration::from_secs(3);
/// The ways that are open into one machine at a time, also those that somebody has just left. The line has 128
/// requests at once, for all programs of customers here.
pub(super) const WAYS: usize = 160;

impl From<No> for Trouble {
    fn from(no: No) -> Self {
        match no {
            No::Image(why) => Self::Image(short(&why)),
            No::Start(why) => Self::Start(short(&why)),
            No::Here(why) => Self::Here(short(&why)),
        }
    }
}

/// The owner and the customer read it, and it could be anything if a program had taken its machine over.
fn short(why: &str) -> String {
    let plain = why.chars().filter(|c| !c.is_control());
    plain.take(200).collect()
}

async fn read_frame(from: &mut (impl AsyncRead + Unpin)) -> io::Result<(Kind, Vec<u8>)> {
    let mut head = [0; HEAD];
    from.read_exact(&mut head).await?;
    let (kind, length) = read_head(head, LONGEST)?;
    let mut bytes = vec![0; length];
    from.read_exact(&mut bytes).await?;
    Ok((kind, bytes))
}

async fn read_say(from: &mut (impl AsyncRead + Unpin)) -> io::Result<Say> {
    match read_frame(from).await? {
        // Without the words of serde, for there are those of the other side in them.
        (Kind::Words, bytes) => {
            serde_json::from_slice(&bytes).map_err(|_| io::ErrorKind::InvalidData.into())
        }
        _ => Err(io::ErrorKind::InvalidData.into()),
    }
}

/// A connection to a machine that answers on it.
async fn open(socket: &Path) -> io::Result<UnixStream> {
    let mut way = UnixStream::connect(socket).await?;
    match read_say(&mut way).await? {
        Say::Hello => Ok(way),
        _ => Err(io::ErrorKind::InvalidData.into()),
    }
}

/// One machine from its start to its end. It ends with this value.
pub(super) struct Life {
    pub(super) log: Arc<Mutex<Tail>>,
    /// `Some` when it is over; an error is one of this computer.
    pub(super) end: watch::Receiver<Option<Result<Exit, String>>>,
    stops: mpsc::UnboundedSender<Duration>,
    ways: Arc<Semaphore>,
    task: JoinHandle<()>,
}

impl Drop for Life {
    fn drop(&mut self) {
        self.task.abort();
    }
}

impl Life {
    /// Waits until the machine answers, gives it the program, and returns once that has begun. `unpacks` is the
    /// time that the machine has for the image, and `is_full` says whether the disk of this Mac is.
    pub(super) async fn begin(
        runs: Box<dyn Runs>,
        socket: PathBuf,
        start: Start,
        unpacks: Duration,
        is_full: impl Fn() -> bool + Send + Sync + 'static,
    ) -> Result<Self, Trouble> {
        let ask = words(&Ask::Start(Box::new(start))).map_err(here)?;
        if ask.len() - HEAD > LONGEST_ASK {
            let why = "its arguments and settings are too long";
            return Err(Trouble::Start(why.into()));
        }
        let (says, end) = watch::channel(None);
        let (stops, hears) = mpsc::unbounded_channel();
        let (begins, has_begun) = oneshot::channel();
        let log = Arc::new(Mutex::new(Tail::default()));
        let talk = Talk {
            log: Arc::clone(&log),
            begins: Some(begins),
            hears,
        };
        let task = tokio::spawn(async move {
            let mut runs = runs;
            let over = talk.hold(runs.as_mut(), &socket, &ask, unpacks, is_full);
            let over = over.await;
            // Only now, for whoever hears of the end may clean at once.
            drop(runs);
            says.send_replace(Some(over));
        });
        let life = Self {
            log,
            end,
            stops,
            ways: Arc::new(Semaphore::new(WAYS)),
            task,
        };
        if let Ok(done) = has_begun.await {
            return done.map(|()| life);
        }
        let mut end = life.end.clone();
        let over = end.wait_for(Option::is_some).await;
        let why = over.ok().and_then(|over| over.clone()?.err());
        Err(here(why.unwrap_or("its machine is gone".into())))
    }

    /// Asks the program to end. After `grace` the machine ends it, and if nothing is heard of that the machine
    /// itself goes.
    pub(super) async fn stop(&self, grace: Duration) {
        let _ = self.stops.send(grace);
        let mut end = self.end.clone();
        // Whoever asks for the end goes on after this time, whatever the machine does. It is switched off next.
        let within = grace + LATER + 2 * LAST;
        let _ = timeout(within, end.wait_for(Option::is_some)).await;
    }

    /// A way to a port of the program. With too many of them somebody waits for his turn.
    pub(super) async fn connect(
        &self,
        socket: &Path,
        port: u16,
    ) -> Result<Box<dyn Stream>, Trouble> {
        let turn = timeout(CONNECT, Arc::clone(&self.ways).acquire_owned()).await;
        let Ok(Ok(turn)) = turn else {
            return Err(here("too many requests to this program are open"));
        };
        connect(socket, port, turn).await
    }
}

/// The connection that is the machine's right to run.
struct Talk {
    log: Arc<Mutex<Tail>>,
    begins: Option<oneshot::Sender<Result<(), Trouble>>>,
    hears: mpsc::UnboundedReceiver<Duration>,
}

impl Talk {
    /// Until the program or its machine has ended. An error is one of this computer.
    async fn hold(
        mut self,
        runs: &mut dyn Runs,
        socket: &Path,
        ask: &[u8],
        unpacks: Duration,
        is_full: impl Fn() -> bool,
    ) -> Result<Exit, String> {
        let answers = async {
            // It has to start first, and nobody says when it has.
            loop {
                if let Ok(Ok(way)) = timeout(CONNECT, open(socket)).await {
                    return way;
                }
                sleep(Duration::from_millis(100)).await;
            }
        };
        let way = tokio::select! {
            way = answers => way,
            why = runs.ended() => return Err(why),
            () = sleep(BEGIN) => return Err("its machine does not answer".into()),
        };
        let (mut from, mut to) = way.into_split();
        to.write_all(ask).await.map_err(|e| e.to_string())?;

        let has_begun = Notify::new();
        let reads = listen(&mut from, &self.log, &mut self.begins, &has_begun);
        tokio::pin!(reads);
        let others = async {
            tokio::select! {
                why = tell(&mut to, &mut self.hears) => why,
                why = runs.ended() => why,
                () = until(is_full) => "the disk of this computer became full".into(),
                () = not_in(unpacks, &has_begun) => "its image was not unpacked in time".into(),
            }
        };
        // None goes first: a machine that never stops talking would keep the others from their turn.
        let why = tokio::select! {
            over = &mut reads => return over,
            why = others => why,
        };
        // A machine that switches itself off has said before why.
        match timeout(LAST, reads).await {
            Ok(Ok(exit)) => Ok(exit),
            _ => Err(why),
        }
    }
}

/// What the machine says, until it says how the program has ended.
async fn listen(
    from: &mut OwnedReadHalf,
    log: &Mutex<Tail>,
    begins: &mut Option<oneshot::Sender<Result<(), Trouble>>>,
    has_begun: &Notify,
) -> Result<Exit, String> {
    loop {
        let (kind, bytes) = read_frame(from).await.map_err(|e| match e.kind() {
            io::ErrorKind::InvalidData => format!("its machine: {e}"),
            _ => "its machine has stopped".into(),
        })?;
        let say = match kind {
            Kind::Data if begins.is_none() => {
                log.lock().add(&bytes);
                continue;
            }
            Kind::Words => serde_json::from_slice(&bytes).ok(),
            _ => None,
        };
        match (say, begins.take()) {
            (Some(Say::Runs), Some(begins)) => {
                has_begun.notify_one();
                let _ = begins.send(Ok(()));
            }
            (Some(Say::No(no)), Some(begins)) => {
                let _ = begins.send(Err(no.into()));
                return Err("it did not begin".into());
            }
            (Some(Say::Ended { code, memory }), None) if (0..256).contains(&code) => {
                return Ok(Exit { code, memory });
            }
            _ => return Err("its machine says something that it does not say".into()),
        }
    }
}

/// Says that iogridd is there, and passes a stop on. Returns why that is over.
async fn tell(to: &mut OwnedWriteHalf, stops: &mut mpsc::UnboundedReceiver<Duration>) -> String {
    let mut beat = interval(BEAT);
    let mut last: Option<Instant> = None;
    loop {
        let tell = tokio::select! {
            _ = beat.tick() => Tell::Here,
            Some(grace) = stops.recv() => {
                let until = Instant::now() + grace + LATER;
                last = Some(last.map_or(until, |last| last.min(until)));
                Tell::Stop(u64::try_from(grace.as_millis()).unwrap_or(u64::MAX))
            }
            () = async { match last {
                Some(last) => sleep_until(last).await,
                None => pending().await,
            } } => return "its machine did not end the program".into(),
        };
        let sent = async { to.write_all(&words(&tell)?).await };
        match timeout(BEAT, sent).await {
            Ok(Ok(())) => {}
            _ => return "its machine has stopped".into(),
        }
    }
}

async fn until(is_so: impl Fn() -> bool) {
    while !is_so() {
        sleep(Duration::from_secs(1)).await;
    }
}

/// Returns if it has not been there in this time.
async fn not_in(time: Duration, it: &Notify) {
    if timeout(time, it.notified()).await.is_ok() {
        pending().await
    }
}

/// Opens a way. It has its `turn` until nothing of it is left.
pub(super) async fn connect(
    socket: &Path,
    port: u16,
    turn: OwnedSemaphorePermit,
) -> Result<Box<dyn Stream>, Trouble> {
    let opened = async {
        let mut way = open(socket).await?;
        way.write_all(&words(&Ask::Connect(port))?).await?;
        let say = read_say(&mut way).await?;
        io::Result::Ok((way, say))
    };
    let way = match timeout(CONNECT, opened).await {
        Ok(Ok((way, Say::Open))) => way,
        Ok(Ok((_, Say::No(no)))) => return Err(no.into()),
        Ok(Ok(_)) => return Err(here("its machine says something that it does not say")),
        Ok(Err(e)) => return Err(here(e)),
        Err(_) => return Err(here("its machine does not answer")),
    };
    let (ours, theirs) = tokio::io::duplex(LONGEST);
    let (from, to) = tokio::io::split(ours);
    let (says, gone) = oneshot::channel();
    tokio::spawn(async move {
        pass(way, theirs, gone).await;
        drop(turn);
    });
    Ok(Box::new(tokio::io::join(Reads { from, _gone: says }, to)))
}

/// The reading half of a way, which is there as long as the way is.
struct Reads {
    from: ReadHalf<DuplexStream>,
    _gone: oneshot::Sender<()>,
}

impl AsyncRead for Reads {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        bytes: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        Pin::new(&mut self.from).poll_read(cx, bytes)
    }
}

/// Copies between a way and the machine, until the way is `gone` or the program has closed its side. What passes
/// it on does not say that a side has ended, so each direction says it with a frame.
async fn pass(way: UnixStream, ours: DuplexStream, gone: oneshot::Receiver<()>) {
    let (mut from, mut to) = way.into_split();
    let (mut asks, mut answers) = tokio::io::split(ours);
    let broken = Notify::new();
    let out = async {
        let over = async {
            tokio::select! {
                _ = gone => {}
                () = broken.notified() => {}
            }
        };
        tokio::pin!(over);
        let (mut bytes, mut ended, mut is_over) = (vec![0; PIECE], false, false);
        while !is_over {
            let next = tokio::select! {
                biased;
                () = &mut over => break,
                n = asks.read(&mut bytes), if !ended => match n {
                    Ok(n @ 1..) => frame(Kind::Data, &bytes[..n]),
                    _ => {
                        ended = true;
                        frame(Kind::End, b"")
                    }
                },
            };
            let sends = to.write_all(&next);
            tokio::pin!(sends);
            let sent = tokio::select! {
                sent = &mut sends => sent,
                () = &mut over => {
                    is_over = true;
                    // The rest of this frame, for a program that is only slow. One that reads nothing holds nobody.
                    timeout(LAST, sends).await.unwrap_or_else(|late| Err(late.into()))
                }
            };
            if sent.is_err() {
                return;
            }
        }
        // Only between two frames, or it would be taken for a part of one.
        let _ = timeout(LAST, to.write_all(&frame(Kind::Bye, b""))).await;
    };
    let back = async {
        loop {
            match read_frame(&mut from).await {
                Ok((Kind::Data, bytes)) if answers.write_all(&bytes).await.is_ok() => {}
                Ok((Kind::End, _)) => {
                    let _ = answers.shutdown().await;
                }
                _ => break,
            }
        }
        broken.notify_one();
        pending::<()>().await
    };
    tokio::select! {
        () = out => {}
        () = back => {}
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Whatever the reason is: the owner gets his Mac back, for the machine is deleted next.
    #[tokio::test(start_paused = true)]
    async fn whoever_asks_for_the_end_never_waits_for_ever() {
        let (_says, end) = watch::channel(None);
        let (stops, mut hears) = mpsc::unbounded_channel();
        let life = Life {
            log: Arc::default(),
            end,
            stops,
            ways: Arc::new(Semaphore::new(1)),
            task: tokio::spawn(std::future::pending()),
        };
        let grace = Duration::from_secs(30);
        timeout(Duration::from_secs(40), life.stop(grace))
            .await
            .unwrap();
        assert_eq!(hears.recv().await, Some(grace));
    }
}
