//! The one socket of this end. QUIC, the checks of ICE and the questions to STUN servers share it, for a router
//! opens a way for one port and not for a program. The packets that the service passes on come in here as well,
//! from addresses that are made up, so that for QUIC the way over the service is one address among others.
//!
//! QUIC hears only of packets from an address that has proven itself: by a check of ICE with the password that
//! the service has told, or because the service has brought it. To anybody else this port is silent.

use std::collections::HashMap;
use std::fmt;
use std::future::Future;
use std::io::{self, IoSliceMut};
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr};
use std::pin::Pin;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::task::{ready, Context, Poll};

use bytes::Bytes;
use parking_lot::{Mutex, RwLock};
use quinn::udp::{RecvMeta, Transmit, UdpSocketState};
use quinn::{AsyncUdpSocket, UdpPoller};
use tokio::io::Interest;
use tokio::sync::mpsc;

use crate::records::Pipe;
use crate::stun::{is_stun, Post, StunIn};

/// Packets from the service that wait for QUIC.
const WAITING: usize = 1024;
/// The addresses that are made up: a network of RFC 4193 that nobody has.
const MADE_UP: [u16; 4] = [0xfd69, 0x6f67, 0x7269, 0x6400];

/// The `n`th address that is made up.
pub(crate) fn made_up(n: u64) -> SocketAddr {
    let [a, b, c, d] = MADE_UP;
    let part = |shift: u32| (n >> shift) as u16;
    let ip = Ipv6Addr::new(a, b, c, d, part(48), part(32), part(16), part(0));
    SocketAddr::new(ip.into(), 1)
}

pub(crate) fn is_made_up(a: &SocketAddr) -> bool {
    matches!(a.ip(), IpAddr::V6(ip) if ip.segments()[..4] == MADE_UP)
}

/// A packet that the service has brought.
struct Brought {
    from: SocketAddr,
    packet: Bytes,
}

pub(crate) struct Socket {
    /// One for IPv4 and one for IPv6, as far as this computer has both.
    ways: Vec<Way>,
    brought: Mutex<mpsc::Receiver<Brought>>,
    to_quic: mpsc::Sender<Brought>,
    pipes: RwLock<HashMap<SocketAddr, Pipe>>,
    /// Who has proven himself, and in how many sessions.
    proven: RwLock<HashMap<SocketAddr, usize>>,
    pub(crate) post: Post,
    turn: AtomicUsize,
    failed: AtomicUsize,
}

impl fmt::Debug for Socket {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("Socket") // without an address
    }
}

impl Socket {
    /// Opens it on a free port. Nobody has to know which: who may come is told. `hidden`: nobody may, so no network
    /// reaches it.
    pub(crate) fn open(hidden: bool) -> io::Result<Arc<Self>> {
        let (v4, v6) = if hidden {
            (Ipv4Addr::LOCALHOST, Ipv6Addr::LOCALHOST)
        } else {
            (Ipv4Addr::UNSPECIFIED, Ipv6Addr::UNSPECIFIED)
        };
        let (v4, v6) = (System::open(v4.into()), System::open(v6.into()));
        let ways: Vec<Way> = match (v4, v6) {
            (Err(e), Err(_)) => return Err(e),
            (v4, v6) => [v4, v6].into_iter().flatten().map(Way::System).collect(),
        };
        Ok(Self::over(ways))
    }

    /// A socket in a network that is made up.
    #[cfg(feature = "made-up")]
    pub(crate) fn made_up(net: crate::made_up::Net) -> io::Result<Arc<Self>> {
        Ok(Self::over(vec![Way::MadeUp(net)]))
    }

    fn over(ways: Vec<Way>) -> Arc<Self> {
        let (to_quic, brought) = mpsc::channel(WAITING);
        Arc::new(Self {
            ways,
            brought: Mutex::new(brought),
            to_quic,
            pipes: RwLock::default(),
            proven: RwLock::default(),
            post: Post::default(),
            turn: AtomicUsize::new(0),
            failed: AtomicUsize::new(0),
        })
    }

    /// From now on this made-up address is the end of that pipe.
    pub(crate) fn attach(&self, at: SocketAddr, pipe: Pipe) {
        self.pipes.write().insert(at, pipe);
    }

    pub(crate) fn detach(&self, at: &SocketAddr) {
        self.pipes.write().remove(at);
    }

    /// Gives QUIC a packet that came through a pipe.
    pub(crate) fn bring(&self, from: SocketAddr, packet: Bytes) {
        let _ = self.to_quic.try_send(Brought { from, packet });
    }

    pub(crate) fn let_in(&self, who: SocketAddr) {
        *self.proven.write().entry(who).or_default() += 1;
    }

    pub(crate) fn shut_out(&self, who: &SocketAddr) {
        let mut proven = self.proven.write();
        if let Some(n) = proven.get_mut(who) {
            *n -= 1;
            if *n == 0 {
                proven.remove(who);
            }
        }
    }

    /// The addresses of this socket, for the other end if it is in the same home, and those of IPv6.
    pub(crate) fn hosts(&self) -> Vec<SocketAddr> {
        self.ways.iter().flat_map(Way::hosts).collect()
    }

    #[cfg(test)]
    pub(crate) fn ports(&self) -> Vec<SocketAddr> {
        self.ways.iter().map(|w| w.local().unwrap()).collect()
    }

    /// The port for IPv4, for the router.
    pub(crate) fn port4(&self) -> Option<u16> {
        self.ways.iter().find_map(|w| match w.local().ok()? {
            SocketAddr::V4(a) => Some(a.port()),
            SocketAddr::V6(_) => None,
        })
    }

    fn way(&self, to: &SocketAddr) -> Option<&Way> {
        self.ways
            .iter()
            .find(|w| w.local().is_ok_and(|l| l.is_ipv4() == to.is_ipv4()))
    }

    /// Sends one packet that is not of QUIC. What does not leave is lost: whoever sends it sends it again.
    pub(crate) fn send(&self, from: Option<IpAddr>, to: SocketAddr, packet: &[u8]) {
        if let Some(way) = self.way(&to) {
            let _ = way.try_send(&Transmit {
                destination: to,
                ecn: None,
                contents: packet,
                segment_size: None,
                src_ip: from,
            });
        }
    }

    /// Takes out what is not for QUIC, and says whether something is left.
    fn sort(&self, way: &Way, bufs: &[IoSliceMut<'_>], meta: &mut [RecvMeta]) -> bool {
        let mut left = false;
        for (m, buf) in meta.iter_mut().zip(bufs) {
            let mut quic = false;
            for packet in buf[..m.len].chunks(m.stride.max(1)) {
                if !is_stun(packet) {
                    quic = true;
                } else if let Ok(local) = way.local() {
                    let to = SocketAddr::new(m.dst_ip.unwrap_or(local.ip()), local.port());
                    self.post.arrived(StunIn {
                        from: m.addr,
                        to,
                        packet: Bytes::copy_from_slice(packet),
                    });
                }
            }
            if quic && self.proven.read().contains_key(&m.addr) {
                left = true; // a STUN packet among these has no fixed bit, and QUIC drops it
            } else {
                m.len = 0;
            }
        }
        left
    }

    fn poll_brought(
        &self,
        cx: &mut Context<'_>,
        bufs: &mut [IoSliceMut<'_>],
        meta: &mut [RecvMeta],
    ) -> Poll<usize> {
        let (mut brought, mut n) = (self.brought.lock(), 0);
        while n < bufs.len().min(meta.len()) {
            let Poll::Ready(Some(one)) = brought.poll_recv(cx) else {
                break;
            };
            let Some(room) = bufs[n].get_mut(..one.packet.len()) else {
                continue;
            };
            room.copy_from_slice(&one.packet);
            meta[n] = RecvMeta::default();
            (meta[n].addr, meta[n].len, meta[n].stride) = (one.from, room.len(), room.len());
            n += 1;
        }
        if n > 0 {
            Poll::Ready(n)
        } else {
            Poll::Pending
        }
    }
}

impl AsyncUdpSocket for Socket {
    fn create_io_poller(self: Arc<Self>) -> Pin<Box<dyn UdpPoller>> {
        Box::pin(Writable {
            socket: self,
            wait: None,
        })
    }

    fn try_send(&self, transmit: &Transmit<'_>) -> io::Result<()> {
        if is_made_up(&transmit.destination) {
            if let Some(pipe) = self.pipes.read().get(&transmit.destination) {
                let size = transmit.segment_size.unwrap_or(transmit.contents.len());
                for packet in transmit.contents.chunks(size.max(1)) {
                    pipe.carry(packet);
                }
            }
            return Ok(());
        }
        match self.way(&transmit.destination) {
            Some(way) => way.try_send(transmit),
            None => Ok(()),
        }
    }

    fn poll_recv(
        &self,
        cx: &mut Context<'_>,
        bufs: &mut [IoSliceMut<'_>],
        meta: &mut [RecvMeta],
    ) -> Poll<io::Result<usize>> {
        let all = self.ways.len() + 1;
        // Each has the first turn as often as the others, so that a full one does not starve them.
        let first = self.turn.fetch_add(1, Ordering::Relaxed);
        for i in 0..all {
            let Some(way) = self.ways.get((first + i) % all) else {
                if let Poll::Ready(n) = self.poll_brought(cx, bufs, meta) {
                    return Poll::Ready(Ok(n));
                }
                continue;
            };
            loop {
                match way.poll_recv(cx, bufs, meta) {
                    Poll::Pending => break,
                    Poll::Ready(Ok(n)) => {
                        self.failed.store(0, Ordering::Relaxed);
                        if self.sort(way, bufs, &mut meta[..n]) {
                            return Poll::Ready(Ok(n));
                        }
                    }
                    // A computer that changes its network, or an answer that somebody does not listen: the
                    // next packet may come all the same.
                    Poll::Ready(Err(e)) => {
                        if self.failed.fetch_add(1, Ordering::Relaxed) > 1000 {
                            return Poll::Ready(Err(e));
                        }
                    }
                }
            }
        }
        Poll::Pending
    }

    fn local_addr(&self) -> io::Result<SocketAddr> {
        self.ways[0].local()
    }

    fn max_transmit_segments(&self) -> usize {
        self.ways.iter().map(Way::segments).min().unwrap_or(1)
    }

    fn max_receive_segments(&self) -> usize {
        self.ways.iter().map(Way::receives).max().unwrap_or(1)
    }

    fn may_fragment(&self) -> bool {
        self.ways.iter().any(Way::may_fragment)
    }
}

/// Waits until all ways take packets again. One that is not full does so at once.
struct Writable {
    socket: Arc<Socket>,
    wait: Option<Pin<Box<dyn Future<Output = io::Result<()>> + Send + Sync>>>,
}

impl fmt::Debug for Writable {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("Writable")
    }
}

impl UdpPoller for Writable {
    fn poll_writable(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        let socket = self.socket.clone();
        let wait = self.wait.get_or_insert_with(|| {
            Box::pin(async move {
                for way in &socket.ways {
                    way.writable().await?;
                }
                Ok(())
            })
        });
        let done = ready!(wait.as_mut().poll(cx));
        self.wait = None;
        Poll::Ready(done)
    }
}

enum Way {
    System(System),
    #[cfg(feature = "made-up")]
    MadeUp(crate::made_up::Net),
}

/// A socket of the system, with all that it can do for many packets at once.
struct System {
    io: tokio::net::UdpSocket,
    state: UdpSocketState,
    local: SocketAddr,
}

impl System {
    fn open(ip: IpAddr) -> io::Result<Self> {
        let socket = std::net::UdpSocket::bind(SocketAddr::new(ip, 0))?;
        let state = UdpSocketState::new((&socket).into())?;
        // A gigabit fills the usual 200 KB within 2 ms. A system that gives less gives what it has.
        for set in [
            state.set_recv_buffer_size((&socket).into(), 2 << 20),
            state.set_send_buffer_size((&socket).into(), 2 << 20),
        ] {
            if let Err(e) = set {
                tracing::debug!(error = %e, "the socket keeps its small buffer");
            }
        }
        socket.set_nonblocking(true)?;
        Ok(Self {
            local: socket.local_addr()?,
            io: tokio::net::UdpSocket::from_std(socket)?,
            state,
        })
    }
}

impl Way {
    fn local(&self) -> io::Result<SocketAddr> {
        match self {
            Self::System(s) => Ok(s.local),
            #[cfg(feature = "made-up")]
            Self::MadeUp(net) => Ok(net.address.into()),
        }
    }

    fn hosts(&self) -> Vec<SocketAddr> {
        match self {
            Self::System(s) => crate::addresses::of_this_computer(s.local.is_ipv4())
                .into_iter()
                .map(|ip| SocketAddr::new(ip, s.local.port()))
                .collect(),
            #[cfg(feature = "made-up")]
            Self::MadeUp(net) => vec![net.address.into()],
        }
    }

    async fn writable(&self) -> io::Result<()> {
        match self {
            Self::System(s) => s.io.writable().await,
            #[cfg(feature = "made-up")]
            Self::MadeUp(net) => net.io.writable().await,
        }
    }

    fn try_send(&self, transmit: &Transmit<'_>) -> io::Result<()> {
        match self {
            Self::System(s) => s.io.try_io(Interest::WRITABLE, || {
                match s.state.try_send((&s.io).into(), transmit) {
                    // While the network changes each packet fails. That is a lost packet, and QUIC knows
                    // what to do about it.
                    Err(e) if e.kind() != io::ErrorKind::WouldBlock => Ok(()),
                    other => other,
                }
            }),
            #[cfg(feature = "made-up")]
            Self::MadeUp(net) => net.try_send(transmit),
        }
    }

    fn poll_recv(
        &self,
        cx: &mut Context<'_>,
        bufs: &mut [IoSliceMut<'_>],
        meta: &mut [RecvMeta],
    ) -> Poll<io::Result<usize>> {
        match self {
            Self::System(s) => loop {
                ready!(s.io.poll_recv_ready(cx))?;
                match s.io.try_io(Interest::READABLE, || {
                    s.state.recv((&s.io).into(), bufs, meta)
                }) {
                    Err(e) if e.kind() == io::ErrorKind::WouldBlock => {}
                    done => return Poll::Ready(done),
                }
            },
            #[cfg(feature = "made-up")]
            Self::MadeUp(net) => net.poll_recv(cx, bufs, meta),
        }
    }

    fn segments(&self) -> usize {
        match self {
            Self::System(s) => s.state.max_gso_segments(),
            #[cfg(feature = "made-up")]
            Self::MadeUp(_) => 1,
        }
    }

    fn receives(&self) -> usize {
        match self {
            Self::System(s) => s.state.gro_segments(),
            #[cfg(feature = "made-up")]
            Self::MadeUp(_) => 1,
        }
    }

    fn may_fragment(&self) -> bool {
        match self {
            Self::System(s) => s.state.may_fragment(),
            #[cfg(feature = "made-up")]
            Self::MadeUp(_) => false,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A real socket, for both kinds of addresses: a stranger is not heard, and who has proven himself is
    /// heard and answered from the port that he knows.
    #[tokio::test]
    async fn it_is_silent_to_strangers_on_both_kinds_of_addresses() {
        let socket = Socket::open(false).unwrap();
        for way in &socket.ways {
            let port = way.local().unwrap().port();
            let here: IpAddr = match way.local().unwrap() {
                SocketAddr::V4(_) => Ipv4Addr::LOCALHOST.into(),
                SocketAddr::V6(_) => Ipv6Addr::LOCALHOST.into(),
            };
            let other = tokio::net::UdpSocket::bind((here, 0)).await.unwrap();
            let who = other.local_addr().unwrap();
            let hear = || async {
                let (mut buf, mut meta) = ([0; 100], [RecvMeta::default()]);
                let one = std::future::poll_fn(|cx| {
                    socket.poll_recv(cx, &mut [IoSliceMut::new(&mut buf)], &mut meta)
                });
                let within = tokio::time::timeout(std::time::Duration::from_millis(200), one);
                let n = within.await.ok()?.unwrap();
                assert_eq!(n, 1);
                Some((meta[0].addr, buf[..meta[0].len].to_vec()))
            };
            other.send_to(b"hello", (here, port)).await.unwrap();
            assert_eq!(hear().await, None, "a stranger is heard at {here}");
            socket.let_in(who);
            other.send_to(b"hello", (here, port)).await.unwrap();
            assert_eq!(hear().await, Some((who, b"hello".to_vec())));
            socket.send(None, who, b"yes");
            let mut buf = [0; 100];
            let (n, from) = other.recv_from(&mut buf).await.unwrap();
            assert_eq!((&buf[..n], from.port()), (&b"yes"[..], port));
            socket.shut_out(&who);
        }
        // This computer may have no IPv6 at all.
        println!("{} kinds of addresses", socket.ways.len());
    }

    #[test]
    fn made_up_addresses_are_told_apart() {
        assert_ne!(made_up(1), made_up(1 << 20));
        assert!(is_made_up(&made_up(u64::MAX)));
        assert!(!is_made_up(&"[fd00::1]:1".parse().unwrap()));
        assert!(!is_made_up(&"192.0.2.1:1".parse().unwrap()));
    }
}
