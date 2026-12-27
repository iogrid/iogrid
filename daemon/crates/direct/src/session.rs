//! The connection with one customer's end, and what comes over it.

use std::future::pending;
use std::net::SocketAddr;
use std::sync::Arc;
use std::time::{Duration, Instant};

use iogrid_workload_program::{RunId, Trouble};
use parking_lot::Mutex;
use quinn::congestion::{BbrConfig, CubicConfig};
use quinn::{Connection, RecvStream, SendStream, VarInt};
use rustls::pki_types::CertificateDer;
use tokio::sync::{mpsc, Semaphore};
use tokio::task::{AbortHandle, JoinSet};

use crate::count::Tally;
use crate::find::{round, Finder, Proven};
use crate::keys::Key;
use crate::limit::Limit;
use crate::pace::Pace;
use crate::records::Pipe;
use crate::socket::Socket;
use crate::words::{Message, AT, BUDGET, COUNT, TRY};
use crate::Rate;
use crate::{ai, Port};

/// How a stream ends that cannot be served.
const NO_RUN: VarInt = VarInt::from_u32(1);
const PROGRAM: VarInt = VarInt::from_u32(2);

/// The kinds of a stream, in its first byte.
const TO_PORT: u8 = 1;
const COUNTED: u8 = 2;

/// How long a session waits for its customer's end to come back.
pub(crate) const FORGOTTEN_AFTER: Duration = Duration::from_secs(60);
/// How long a connection lives without a packet: the time for the other end to find a new network.
const IDLE: Duration = Duration::from_secs(60);
/// How long a connection may live without the service: a customer who may not come here any more is told to nobody
/// else.
const WITHOUT_SERVICE: Duration = Duration::from_secs(15 * 60);
/// How many looks for a way one customer's end gets: so many at once, and then one in this time. Each sends packets
/// to addresses that the other end has named.
pub(crate) const LOOKS: (u32, Duration) = (8, Duration::from_secs(5));
/// Connections to the program at once. The other end takes another copy long before.
const STREAMS: u32 = 128;
/// How long a program may take to take a connection.
const CONNECT_WITHIN: Duration = Duration::from_secs(10);
/// How much is copied at once.
const PIECE: usize = 64 << 10;

pub(crate) struct Session {
    pub(crate) run: RunId,
    pub(crate) key: Arc<Key>,
    pub(crate) counted: bool,
    pub(crate) tally: Arc<Tally>,
    /// The memory for all questions on this computer.
    pub(crate) room: Arc<Semaphore>,
    quic: Arc<quinn::ServerConfig>,
    proven: Arc<Mutex<Proven>>,
    now: Mutex<Now>,
}

struct Now {
    /// Which made-up address the pipe has, and the pipe.
    pipe: Option<(SocketAddr, Pipe)>,
    /// Since when there is none.
    without: Instant,
    looks: Limit,
    stun: Vec<String>,
    round: Option<Round>,
    conn: Option<Connection>,
    /// When the last of both went away.
    alone: Option<Instant>,
}

struct Round {
    number: u32,
    theirs: mpsc::Sender<String>,
    task: AbortHandle,
}

impl Drop for Round {
    fn drop(&mut self) {
        self.task.abort();
    }
}

impl Session {
    pub(crate) fn new(
        run: RunId,
        tool: Vec<u8>,
        counted: bool,
        socket: Arc<Socket>,
        transport: Arc<quinn::TransportConfig>,
        room: Arc<Semaphore>,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        let key = Arc::new(Key::new()?);
        let tls = key.tls(CertificateDer::from(tool.clone()))?;
        let mut quic = quinn::ServerConfig::with_crypto(Arc::new(
            quinn::crypto::rustls::QuicServerConfig::try_from(tls)?,
        ));
        quic.transport_config(transport);
        Ok(Self {
            run,
            counted,
            tally: Arc::new(Tally::new(tool, key.clone())),
            key,
            quic: Arc::new(quic),
            proven: Arc::new(Mutex::new(Proven::new(socket))),
            room,
            now: Mutex::new(Now {
                pipe: None,
                without: Instant::now(),
                looks: Limit::new(LOOKS.0, LOOKS.1),
                stun: Vec::new(),
                round: None,
                conn: None,
                alone: None,
            }),
        })
    }

    pub(crate) fn attach(&self, at: SocketAddr, pipe: Pipe, stun: Vec<String>) {
        self.tally.attach(pipe.clone());
        let mut now = self.now.lock();
        (now.pipe, now.stun, now.alone) = (Some((at, pipe)), stun, None);
    }

    /// The pipe with this address has ended. A newer one may be there already.
    pub(crate) fn detach(&self, at: SocketAddr) {
        let mut now = self.now.lock();
        if now.pipe.as_ref().is_some_and(|(a, _)| *a == at) {
            (now.pipe, now.without) = (None, Instant::now());
        }
    }

    /// Ends the connection and every request on it.
    pub(crate) fn close(&self) {
        let mut now = self.now.lock();
        (now.pipe, now.round) = (None, None);
        if let Some(conn) = now.conn.take() {
            conn.close(VarInt::from_u32(0), b"");
        }
    }

    pub(crate) fn say(&self, m: &Message) {
        if let Some((_, pipe)) = &self.now.lock().pipe {
            pipe.say(m);
        }
    }

    /// Whether nobody needs it any more.
    pub(crate) fn is_over(&self) -> bool {
        let mut now = self.now.lock();
        if now.pipe.is_none() && now.without.elapsed() > WITHOUT_SERVICE {
            return true;
        }
        let lives = now
            .conn
            .as_ref()
            .is_some_and(|c| c.close_reason().is_none());
        if lives || now.pipe.is_some() {
            now.alone = None;
            return false;
        }
        now.alone.get_or_insert_with(Instant::now).elapsed() > FORGOTTEN_AFTER
    }

    /// A word of the other end or of the service.
    pub(crate) fn hear(&self, m: Message, find: impl FnOnce(Vec<String>) -> Finder) {
        match m.kind.as_str() {
            TRY => {
                let mut now = self.now.lock();
                let Some((_, pipe)) = now.pipe.clone() else {
                    return;
                };
                // The other end takes no answer for a look that found nothing, and tries again.
                if !now.looks.take() {
                    return;
                }
                now.round = None; // two at once would only disturb each other
                let (theirs, from) = mpsc::channel(32);
                let (number, finder) = (m.round, find(now.stun.clone()));
                let task =
                    tokio::spawn(round(finder, m, from, pipe, self.proven.clone())).abort_handle();
                now.round = Some(Round {
                    number,
                    theirs,
                    task,
                });
            }
            AT => {
                let now = self.now.lock();
                if let Some(round) = now.round.as_ref().filter(|r| r.number == m.round) {
                    let _ = round.theirs.try_send(m.candidate);
                }
            }
            COUNT => self.tally.hear(&m),
            BUDGET => self.tally.budget(m.units),
            _ => {}
        }
    }

    /// Holds a connection of the other end, from its first packet on.
    pub(crate) async fn serve(self: Arc<Self>, incoming: quinn::Incoming, door: Arc<dyn Port>) {
        let conn = match incoming.accept_with(self.quic.clone()) {
            Ok(connecting) => match connecting.await {
                Ok(conn) => conn,
                Err(e) => return tracing::debug!(run = %self.run, error = %e, "no connection"),
            },
            Err(e) => return tracing::debug!(run = %self.run, error = %e, "no connection"),
        };
        if let Some(old) = self.now.lock().conn.replace(conn.clone()) {
            old.close(VarInt::from_u32(0), b""); // the other end has begun anew
        }
        let mut streams = JoinSet::new();
        streams.spawn(crate::loss::tell(conn.clone()));
        while let Ok((send, recv)) = conn.accept_bi().await {
            streams.spawn(stream(self.clone(), door.clone(), send, recv));
            while streams.try_join_next().is_some() {}
        }
        tracing::debug!(run = %self.run, "a connection has ended");
    }
}

/// One connection to the port of the program.
async fn stream(
    session: Arc<Session>,
    door: Arc<dyn Port>,
    send: SendStream,
    mut recv: RecvStream,
) {
    let mut kind = [0];
    if recv.read_exact(&mut kind).await.is_err() {
        return;
    }
    // Who gives up waiting for an answer says so here, when there is nothing to write yet.
    let stopped = send.stopped();
    let given_up = async move {
        if !matches!(stopped.await, Ok(Some(_)) | Err(_)) {
            pending::<()>().await;
        }
    };
    let served = async {
        match (kind[0], session.counted) {
            (TO_PORT, false) => {
                let to = tokio::time::timeout(CONNECT_WITHIN, door.connect(&session.run)).await;
                let mut program = match to {
                    Ok(Ok(program)) => program,
                    Ok(Err(Trouble::Gone)) => return refuse(send, recv, NO_RUN),
                    _ => return refuse(send, recv, PROGRAM),
                };
                let mut customer = tokio::io::join(recv, send);
                let _ = tokio::io::copy_bidirectional_with_sizes(
                    &mut customer,
                    &mut program,
                    PIECE,
                    PIECE,
                )
                .await;
            }
            (COUNTED, true) => ai::serve(session, door, tokio::io::join(recv, send)).await,
            _ => refuse(send, recv, NO_RUN),
        }
    };
    tokio::select! {
        () = served => {}
        () = given_up => {}
    }
}

fn refuse(mut send: SendStream, mut recv: RecvStream, why: VarInt) {
    let _ = send.reset(why);
    let _ = recv.stop(why);
}

/// How both ends' packets are sent.
pub(crate) fn transport(rate: Rate) -> Arc<quinn::TransportConfig> {
    let mut t = quinn::TransportConfig::default();
    t.max_concurrent_bidi_streams(VarInt::from_u32(STREAMS))
        .max_concurrent_uni_streams(VarInt::from_u32(0))
        .max_idle_timeout(IDLE.try_into().ok())
        // 100 ms at 300 and at 600 Mbit/s. It is memory of the owner's computer: with `MOST_OF_RUN` of these a
        // customer who does not read what he asked for holds 400 MB at most.
        .stream_receive_window(VarInt::from_u32(4 << 20))
        .receive_window(VarInt::from_u32(4 << 20))
        .send_window(8 << 20)
        // The other end asks for a sign of life with a datagram. Nobody reads it, the answer is what counts.
        .datagram_receive_buffer_size(Some(4 << 10));
    match rate {
        Rate::Measured => t.congestion_controller_factory(Arc::new(Pace)),
        Rate::Cubic => t.congestion_controller_factory(Arc::new(CubicConfig::default())),
        Rate::Bbr => t.congestion_controller_factory(Arc::new(BbrConfig::default())),
    };
    Arc::new(t)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A direct connection does not outlive the service for long: nobody else tells this end that its customer may
    /// not come here any more.
    #[tokio::test]
    async fn without_the_service_it_is_over_after_a_while() {
        let tool = Key::new().unwrap();
        let session = Session::new(
            RunId::try_from("0123456789abcdef0123456789abcdef".to_owned()).unwrap(),
            tool.cert.to_vec(),
            false,
            Socket::open(false).unwrap(),
            transport(Rate::Measured),
            Arc::new(Semaphore::new(1)),
        )
        .unwrap();
        assert!(!session.is_over());
        session.now.lock().without -= WITHOUT_SERVICE;
        assert!(session.is_over());
    }
}
