//! What iogridd and the machine of a run say to each other (`iogrid-program-machine`). A stranger's program is
//! behind it, so nothing that comes from there is believed: a frame that keeps to no form ends the talk.

use std::future::{pending, Future};
use std::io;
use std::path::{Path, PathBuf};
use std::pin::{pin, Pin};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::task::{Context, Poll};
use std::time::Duration;

use iogrid_program_machine::{
    frame, read_head, words, Ask, Kind, No, Say, Start, Tell, BEAT, HEAD, LINES, LONGEST,
    LONGEST_ASK,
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
/// So long a machine may take to open a way, and then to say that it is over. The line of one that takes longer
/// serves nobody any more.
const LATE: Duration = Duration::from_secs(30);
/// What is said of a machine that is off, when nobody knows more.
const STOPPED: &str = "its machine has stopped";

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

/// A new line to a machine that answers on it.
async fn open(socket: &Path) -> io::Result<UnixStream> {
    let mut line = UnixStream::connect(socket).await?;
    hears_hello(&mut line).await?;
    Ok(line)
}

async fn hears_hello(line: &mut UnixStream) -> io::Result<()> {
    match read_say(line).await? {
        Say::Hello => Ok(()),
        _ => Err(io::ErrorKind::InvalidData.into()),
    }
}

/// One machine from its start to its end. It ends with this value.
pub(super) struct Life {
    pub(super) log: Arc<Mutex<Tail>>,
    /// `Some` when it is over; an error is one of this computer.
    pub(super) end: watch::Receiver<Option<Result<Exit, String>>>,
    lines: Arc<Lines>,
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
        let (tells, hears) = mpsc::unbounded_channel();
        let (begins, has_begun) = oneshot::channel();
        let log = Arc::new(Mutex::new(Tail::default()));
        let (breaks, broken) = mpsc::unbounded_channel();
        let talk = Talk {
            log: Arc::clone(&log),
            begins: Some(begins),
            hears,
            broken,
        };
        let at = socket.clone();
        let task = tokio::spawn(async move {
            let mut runs = runs;
            let over = talk.hold(runs.as_mut(), &at, &ask, unpacks, is_full);
            let over = over.await;
            // Only now, for whoever hears of the end may clean at once.
            drop(runs);
            says.send_replace(Some(over));
        });
        let lines = Lines {
            socket,
            idle: Mutex::default(),
            used_up: Mutex::default(),
            turns: Arc::new(Semaphore::new(LINES)),
            next: AtomicU64::new(0),
            tells,
            breaks,
        };
        let life = Self {
            log,
            end,
            lines: Arc::new(lines),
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
        let millis = u64::try_from(grace.as_millis()).unwrap_or(u64::MAX);
        let _ = self.lines.tells.send(Tell::Stop(millis));
        let mut end = self.end.clone();
        // Whoever asks for the end goes on after this time, whatever the machine does. It is switched off next.
        let within = grace + LATER + 2 * LAST;
        let _ = timeout(within, end.wait_for(Option::is_some)).await;
    }

    /// A way to a port of the program. With too many of them somebody waits for his turn.
    pub(super) async fn connect(&self, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let lines = Arc::clone(&self.lines);
        let turn = timeout(CONNECT, Arc::clone(&lines.turns).acquire_owned()).await;
        let Ok(Ok(turn)) = turn else {
            return Err(here("too many requests to this program are open"));
        };
        let (opens, opened) = oneshot::channel();
        // It brings the line to where the next one can have it, also when nobody waits for this way any more.
        tokio::spawn(async move { lines.serves(port, opens, turn).await });
        match timeout(CONNECT, opened).await {
            Ok(way) => way.unwrap_or_else(|_| Err(here(STOPPED))),
            Err(_) => Err(here("its machine does not answer")),
        }
    }
}

/// The line that is the machine's right to run.
struct Talk {
    log: Arc<Mutex<Tail>>,
    begins: Option<oneshot::Sender<Result<(), Trouble>>>,
    hears: mpsc::UnboundedReceiver<Tell>,
    /// Another line to this machine has broken.
    broken: mpsc::UnboundedReceiver<Broken>,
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
                if let Ok(Ok(line)) = timeout(CONNECT, open(socket)).await {
                    return line;
                }
                sleep(Duration::from_millis(100)).await;
            }
        };
        let line = tokio::select! {
            line = answers => line,
            why = runs.ended() => return Err(why),
            () = sleep(BEGIN) => return Err("its machine does not answer".into()),
        };
        let (mut from, mut to) = line.into_split();
        to.write_all(ask).await.map_err(|e| e.to_string())?;

        let has_begun = Notify::new();
        let mut reads = pin!(listen(&mut from, &self.log, &mut self.begins, &has_begun));
        let others = async {
            tokio::select! {
                broken = tell(&mut to, &mut self.hears) => broken,
                Some(broken) = self.broken.recv() => broken,
                why = runs.ended() => Broken::Why(why),
                () = until(is_full) => Broken::why("the disk of this computer became full"),
                () = not_in(unpacks, &has_begun) => Broken::why("its image was not unpacked in time"),
            }
        };
        // None goes first: a machine that never stops talking would keep the others from their turn.
        let broken = tokio::select! {
            over = &mut reads => match over {
                Ok(exit) => return Ok(exit),
                Err(broken) => broken,
            },
            broken = others => {
                // A machine that switches itself off has said before why.
                if let Ok(Ok(exit)) = timeout(LAST, reads).await {
                    return Ok(exit);
                }
                broken
            }
        };
        match broken {
            Broken::Why(why) => Err(why),
            // Whoever runs it knows more in a moment.
            Broken::Off => Err(timeout(LATER, runs.ended()).await.unwrap_or(STOPPED.into())),
        }
    }
}

/// Why a talk is over before the program is.
#[derive(Debug, PartialEq, Eq)]
enum Broken {
    /// Nobody answers any more.
    Off,
    Why(String),
}

impl Broken {
    fn why(why: &str) -> Self {
        Self::Why(why.into())
    }
}

impl From<io::Error> for Broken {
    fn from(e: io::Error) -> Self {
        match e.kind() {
            io::ErrorKind::InvalidData => Self::Why(format!("its machine: {e}")),
            _ => Self::Off,
        }
    }
}

/// What the machine says, until it says how the program has ended.
async fn listen(
    from: &mut OwnedReadHalf,
    log: &Mutex<Tail>,
    begins: &mut Option<oneshot::Sender<Result<(), Trouble>>>,
    has_begun: &Notify,
) -> Result<Exit, Broken> {
    loop {
        let (kind, bytes) = read_frame(from).await?;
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
                return Err(Broken::why("it did not begin"));
            }
            (Some(Say::Ended { code, memory }), None) if (0..256).contains(&code) => {
                return Ok(Exit { code, memory });
            }
            _ => {
                return Err(Broken::why(
                    "its machine says something that it does not say",
                ))
            }
        }
    }
}

/// Says that iogridd is there, and passes the rest on. Returns why that is over.
async fn tell(to: &mut OwnedWriteHalf, tells: &mut mpsc::UnboundedReceiver<Tell>) -> Broken {
    let mut beat = interval(BEAT);
    let mut last: Option<Instant> = None;
    loop {
        let tell = tokio::select! {
            _ = beat.tick() => Tell::Here,
            Some(tell) = tells.recv() => tell,
            () = async { match last {
                Some(last) => sleep_until(last).await,
                None => pending().await,
            } } => return Broken::why("its machine did not end the program"),
        };
        if let Tell::Stop(grace) = tell {
            let until = Instant::now() + Duration::from_millis(grace) + LATER;
            last = Some(last.map_or(until, |last| last.min(until)));
        }
        let sent = async { to.write_all(&words(&tell)?).await };
        match timeout(BEAT, sent).await {
            Ok(Ok(())) => {}
            _ => return Broken::Off,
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

/// Who waits for a way.
type Opens = oneshot::Sender<Result<Box<dyn Stream>, Trouble>>;

/// The lines into a machine beside the one of its program: a connection pool. As long as the machine is on none is
/// ever closed ([`iogrid_program_machine`] says why): when a way is over, its line serves the next.
struct Lines {
    socket: PathBuf,
    /// Those on which both sides have said that the way is over, so nothing of it can reach the next one.
    idle: Mutex<Vec<UnixStream>>,
    /// Those on which the machine has not said it in time. Each keeps its turn for ever.
    used_up: Mutex<Vec<(UnixStream, OwnedSemaphorePermit)>>,
    /// One for each line that there may be.
    turns: Arc<Semaphore>,
    /// The number of the next way.
    next: AtomicU64,
    /// To the machine, on the line of its program.
    tells: mpsc::UnboundedSender<Tell>,
    /// One of them has broken. Then there is no machine any more, or none that is believed.
    breaks: mpsc::UnboundedSender<Broken>,
}

impl Lines {
    /// Opens a way, and comes back when it is over and its line has its place.
    async fn serves(&self, port: u16, opens: Opens, turn: OwnedSemaphorePermit) {
        let none = |e: io::Error, opens: Opens| drop(opens.send(Err(here(e))));
        let idle = self.idle.lock().pop();
        let (mut line, hello) = match idle {
            Some(line) => (line, Ok(())),
            None => match UnixStream::connect(&self.socket).await {
                Ok(mut line) => {
                    let hello = in_time(hears_hello(&mut line)).await;
                    (line, hello)
                }
                Err(e) => return none(e, opens),
            },
        };
        let over = match hello {
            Ok(()) => self.pass(&mut line, port, opens).await,
            // The machine has taken none, so nothing has broken.
            Err(e) if e.kind() == io::ErrorKind::UnexpectedEof => return none(e, opens),
            Err(e) => Err(e),
        };
        match over {
            Ok(()) => self.idle.lock().push(line),
            Err(e) if e.kind() == io::ErrorKind::TimedOut => {
                let mut used_up = self.used_up.lock();
                used_up.push((line, turn));
                tracing::warn!(lines = used_up.len(), "a machine leaves a way open");
                if used_up.len() == LINES {
                    let why = "its machine has left every line to it open";
                    let _ = self.breaks.send(Broken::why(why));
                }
            }
            Err(e) => drop(self.breaks.send(e.into())),
        }
    }

    /// Copies between a visitor and the machine, until both sides have said that the way is over. An error is one of
    /// the line, and `TimedOut` if the machine did not say it.
    async fn pass(&self, line: &mut UnixStream, port: u16, opens: Opens) -> io::Result<()> {
        let way = self.next.fetch_add(1, Ordering::Relaxed);
        let ask = words(&Ask::Connect { port, way })?;
        let answer = async {
            line.write_all(&ask).await?;
            read_say(line).await
        };
        match in_time(answer).await? {
            Say::Open => {}
            Say::No(no) => {
                let _ = opens.send(Err(no.into()));
                return Ok(());
            }
            _ => return Err(io::ErrorKind::InvalidData.into()),
        }
        let (his, ours) = tokio::io::duplex(LONGEST);
        let (from, to) = tokio::io::split(his);
        let (stays, gone) = oneshot::channel();
        // Has he not waited for it, he has left with this.
        let _ = opens.send(Ok(Box::new(tokio::io::join(
            Reads {
                from,
                _stays: stays,
            },
            to,
        ))));

        let (mut from, mut to) = line.split();
        let (mut asks, mut answers) = tokio::io::split(ours);
        let (is_over, ends) = (Notify::new(), Notify::new());
        let out = async {
            let mut over = pin!(async {
                tokio::select! {
                    // The visitor has left.
                    _ = gone => {}
                    () = is_over.notified() => {}
                }
                ends.notify_one();
            });
            let (mut bytes, mut has_ended, mut is_last) = (vec![0; PIECE], false, false);
            while !is_last {
                let next = tokio::select! {
                    biased;
                    () = &mut over => break,
                    n = asks.read(&mut bytes), if !has_ended => match n {
                        Ok(n @ 1..) => frame(Kind::Data, &bytes[..n]),
                        _ => {
                            has_ended = true;
                            frame(Kind::End, b"")
                        }
                    },
                };
                let mut sends = pin!(to.write_all(&next));
                is_last = tokio::select! {
                    sent = &mut sends => {
                        sent?;
                        false
                    }
                    () = &mut over => {
                        // Or the next word would be taken for a part of this frame.
                        sends.await?;
                        true
                    }
                };
            }
            to.write_all(&frame(Kind::Bye, b"")).await
        };
        let back = async {
            loop {
                match read_frame(&mut from).await? {
                    // Who has left takes nothing. It is read all the same, up to the last word.
                    (Kind::Data, bytes) => drop(answers.write_all(&bytes).await),
                    (Kind::End, _) => drop(answers.shutdown().await),
                    (Kind::Bye, _) => break,
                    (Kind::Words, _) => return Err(io::ErrorKind::InvalidData.into()),
                }
            }
            let _ = answers.shutdown().await;
            is_over.notify_one();
            Ok(())
        };
        let mut both = pin!(async { tokio::try_join!(out, back).map(drop) });
        let still_there = async {
            ends.notified().await;
            sleep(LAST).await;
        };
        tokio::select! {
            over = &mut both => return over,
            () = still_there => {}
        }
        // A program that reads nothing keeps the machine from hearing it there.
        let _ = self.tells.send(Tell::Leave(way));
        in_time(both).await
    }
}

async fn in_time<T>(it: impl Future<Output = io::Result<T>>) -> io::Result<T> {
    timeout(LATE, it).await?
}

/// The reading half of a way, which is there as long as its visitor is.
struct Reads {
    from: ReadHalf<DuplexStream>,
    _stays: oneshot::Sender<()>,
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

#[cfg(test)]
mod tests {
    use super::*;

    /// Whatever the reason is: the owner gets his Mac back, for the machine is deleted next.
    #[tokio::test(start_paused = true)]
    async fn whoever_asks_for_the_end_never_waits_for_ever() {
        let (_says, end) = watch::channel(None);
        let (tells, mut hears) = mpsc::unbounded_channel();
        let (breaks, _) = mpsc::unbounded_channel();
        let life = Life {
            log: Arc::default(),
            end,
            lines: Arc::new(Lines {
                socket: PathBuf::new(),
                idle: Mutex::default(),
                used_up: Mutex::default(),
                turns: Arc::new(Semaphore::new(1)),
                next: AtomicU64::new(0),
                tells,
                breaks,
            }),
            task: tokio::spawn(std::future::pending()),
        };
        let grace = Duration::from_secs(30);
        timeout(Duration::from_secs(40), life.stop(grace))
            .await
            .unwrap();
        assert_eq!(hears.recv().await, Some(Tell::Stop(30_000)));
    }
}
