//! The sockets of the direct way. Many packets go in one call of the system (GSO and GRO, on macOS and Windows their
//! like): a call for each one would take more time than all that WireGuard does.

use std::collections::VecDeque;
use std::io::{self, IoSliceMut};
use std::net::{Ipv4Addr, Ipv6Addr, SocketAddr};
use std::task::Poll;

use iogrid_routing::beside_vpn::Stays;
use quinn_udp::{RecvMeta, Transmit, UdpSocketState};
use socket2::{Domain, Protocol, Socket as Raw, Type};
use tokio::io::Interest;
use tokio::net::UdpSocket;

use crate::clock::{took, Step};
use crate::paths::Place;

/// The most in one call: the length field of UDP ends at 65535.
const CALL: usize = 65_000;
/// Calls that wait while the system takes no more. More would only make everything late.
const WAITING: usize = 8;

pub struct Socket {
    io: UdpSocket,
    state: UdpSocketState,
    beside_vpn: Stays,
    /// A made-up network in a test: every datagram goes there, behind the address that it is for.
    #[cfg(feature = "pretend")]
    through: Option<SocketAddr>,
}

impl Socket {
    /// Bound to all addresses of this computer; to `port`, or to any if that is taken.
    pub fn open(v6: bool, port: u16) -> io::Result<Self> {
        let raw = Raw::new(
            if v6 { Domain::IPV6 } else { Domain::IPV4 },
            Type::DGRAM,
            Some(Protocol::UDP),
        )?;
        let any: SocketAddr = if v6 {
            raw.set_only_v6(true)?;
            (Ipv6Addr::UNSPECIFIED, port).into()
        } else {
            (Ipv4Addr::UNSPECIFIED, port).into()
        };
        if raw.bind(&any.into()).is_err() {
            raw.bind(&SocketAddr::new(any.ip(), 0).into())?;
        }
        Self::with(raw)
    }

    fn with(raw: Raw) -> io::Result<Self> {
        raw.set_nonblocking(true)?;
        // As much as the system allows; a burst waits here while others are served.
        for size in [4 << 20, 1 << 20] {
            if raw.set_recv_buffer_size(size).is_ok() {
                break;
            }
        }
        let _ = raw.set_send_buffer_size(1 << 20);
        let io = UdpSocket::from_std(raw.into())?;
        let state = UdpSocketState::new((&io).into())?;
        Ok(Self {
            io,
            state,
            beside_vpn: Stays::default(),
            #[cfg(feature = "pretend")]
            through: None,
        })
    }

    #[cfg(feature = "pretend")]
    pub fn pretend(through: SocketAddr) -> io::Result<Self> {
        let raw = Raw::new(Domain::IPV4, Type::DGRAM, Some(Protocol::UDP))?;
        raw.bind(&SocketAddr::from((Ipv4Addr::LOCALHOST, 0)).into())?;
        Ok(Self {
            through: Some(through),
            ..Self::with(raw)?
        })
    }

    pub fn port(&self) -> u16 {
        self.io.local_addr().map_or(0, |a| a.port())
    }

    pub async fn writable(&self) {
        let _ = self.io.writable().await;
    }

    pub fn receive(&self, into: &mut Received) -> io::Result<usize> {
        let mut slices = into.buffers.each_mut().map(|b| IoSliceMut::new(b));
        let n = self.io.try_io(Interest::READABLE, || {
            took(Step::Receive, || {
                self.state
                    .recv((&self.io).into(), &mut slices, &mut into.meta)
            })
        })?;
        #[cfg(feature = "pretend")]
        if self.through.is_some() {
            for i in 0..n {
                pretend::take_off(&mut into.buffers[i], &mut into.meta[i]);
            }
        }
        Ok(n)
    }

    /// `bytes` are datagrams of the length `each`; the last one may be shorter.
    fn send(&self, to: SocketAddr, each: usize, bytes: &[u8]) -> io::Result<()> {
        #[cfg(feature = "pretend")]
        if let Some(through) = self.through {
            for (i, one) in bytes.chunks(each).enumerate() {
                match self.io.try_send_to(&pretend::put_on(to, one), through) {
                    Err(e) if i == 0 => return Err(e), // the caller tries again
                    _ => {}
                }
            }
            return Ok(());
        }
        if to.is_ipv4() {
            self.beside_vpn.outside(&self.io);
        }
        let transmit = Transmit {
            destination: to,
            ecn: None,
            contents: bytes,
            segment_size: (bytes.len() > each).then_some(each),
            src_ip: None,
        };
        self.io.try_io(Interest::WRITABLE, || {
            took(Step::Send, || {
                self.state.try_send((&self.io).into(), &transmit)
            })
        })
    }

    fn at_once(&self) -> usize {
        self.state.max_gso_segments()
    }
}

/// Where received datagrams lie.
pub struct Received {
    buffers: [Box<[u8]>; 8],
    meta: [RecvMeta; 8],
}

impl Default for Received {
    fn default() -> Self {
        Self {
            buffers: std::array::from_fn(|_| vec![0; 64 << 10].into()),
            meta: Default::default(),
        }
    }
}

impl Received {
    /// The sender and the bytes of each datagram in the first `n` buffers.
    pub fn datagrams(&mut self, n: usize) -> impl Iterator<Item = (SocketAddr, &mut [u8])> {
        self.buffers
            .iter_mut()
            .zip(&self.meta)
            .take(n)
            .flat_map(|(b, m)| b[..m.len].chunks_mut(m.stride.max(1)).map(|d| (m.addr, d)))
    }
}

struct Call {
    to: Place,
    each: usize,
    bytes: Vec<u8>,
    count: usize,
    /// A shorter one was the last.
    closed: bool,
}

/// What waits to go out by the sockets.
#[derive(Default)]
pub struct Sender {
    /// For everything: IPv4 and, if there is one, IPv6.
    pub sockets: Vec<Socket>,
    /// Those that only help behind a router that gives each other end a new port. The first one is `Place::socket` 1.
    pub helpers: Vec<Option<Socket>>,
    calls: VecDeque<Call>,
    spare: Vec<Vec<u8>>,
}

impl Sender {
    /// The system takes no more for now.
    pub fn is_full(&self) -> bool {
        self.calls.len() >= WAITING
    }

    /// Which socket reaches there.
    fn socket_for(&self, to: Place) -> Option<&Socket> {
        if to.socket > 0 {
            return self.helpers.get(usize::from(to.socket) - 1)?.as_ref();
        }
        let v6 = usize::from(to.at.is_ipv6());
        self.sockets.get(v6).or_else(|| self.sockets.first())
    }

    /// All of them, with the number that `Place` has for them.
    pub fn all(&self) -> impl Iterator<Item = (u16, &Socket)> {
        let main = self.sockets.iter().map(|s| (0, s));
        let helpers = self.helpers.iter().zip(1..);
        main.chain(helpers.filter_map(|(s, i)| Some((i, s.as_ref()?))))
    }

    /// Until something has come to one of them: its place in [`Sender::all`].
    pub async fn readable(&self) -> usize {
        std::future::poll_fn(|cx| {
            // An error shows in the next call.
            let ready = |(_, s): (u16, &Socket)| s.io.poll_recv_ready(cx).is_ready();
            self.all()
                .position(ready)
                .map_or(Poll::Pending, Poll::Ready)
        })
        .await
    }

    /// `write` puts one datagram into the place that it gets, `most` bytes long, and says how long it is.
    pub fn put(&mut self, to: Place, most: usize, write: impl FnOnce(&mut [u8]) -> usize) {
        let Some(at_once) = self.socket_for(to).map(Socket::at_once) else {
            return;
        };
        let joins = self.calls.back().is_some_and(|c| {
            !c.closed && c.to == to && c.count < at_once && c.bytes.len() + most <= CALL
        });
        if !joins {
            let mut bytes = self.spare.pop().unwrap_or_else(|| Vec::with_capacity(CALL));
            bytes.clear();
            self.calls.push_back(Call {
                to,
                each: 0,
                bytes,
                count: 0,
                closed: false,
            });
        }
        let call = self.calls.back_mut().expect("one was just added");
        let start = call.bytes.len();
        call.bytes.resize(start + most, 0);
        let length = write(&mut call.bytes[start..]);
        call.bytes.truncate(start + length);
        if length == 0 {
            if call.count == 0 {
                self.calls.pop_back();
            }
            return;
        }
        call.count += 1;
        if call.count == 1 {
            call.each = length;
        } else if length < call.each {
            call.closed = true;
        } else if length > call.each {
            // A longer one does not fit behind shorter ones: it begins a call of its own.
            let longer = call.bytes.split_off(start);
            call.count -= 1;
            call.closed = true;
            self.calls.push_back(Call {
                to,
                each: length,
                bytes: longer,
                count: 1,
                closed: false,
            });
        }
    }

    /// Hands to the system what it takes. The addresses that cannot be reached at all go into `failed`.
    pub fn flush(&mut self, failed: &mut Vec<Place>) {
        while let Some(call) = self.calls.front() {
            // One that has been closed since takes its packets along.
            let socket = self.socket_for(call.to);
            match socket.map_or(Ok(()), |s| s.send(call.to.at, call.each, &call.bytes)) {
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => return,
                Err(e) if is_no_way(&e) => failed.push(call.to),
                // Any other error is about this one call, for example a packet longer than the next network takes.
                _ => {}
            }
            let call = self.calls.pop_front().expect("it was the first");
            if self.spare.len() < WAITING {
                self.spare.push(call.bytes);
            }
        }
    }

    /// Until the system takes more again.
    pub async fn writable(&self) {
        match self.calls.front().map(|call| self.socket_for(call.to)) {
            Some(Some(socket)) => socket.writable().await,
            Some(None) => {}
            None => std::future::pending().await,
        }
    }
}

fn is_no_way(e: &io::Error) -> bool {
    matches!(
        e.kind(),
        io::ErrorKind::NetworkUnreachable
            | io::ErrorKind::HostUnreachable
            | io::ErrorKind::AddrNotAvailable
            | io::ErrorKind::PermissionDenied
            | io::ErrorKind::NetworkDown
    )
}

/// The made-up network of `e2e/vpn-direct`: 16 bytes of address and 2 of port stand before each datagram.
#[cfg(feature = "pretend")]
mod pretend {
    use super::*;

    pub fn put_on(to: SocketAddr, datagram: &[u8]) -> Vec<u8> {
        let ip = match to.ip() {
            std::net::IpAddr::V4(ip) => ip.to_ipv6_mapped(),
            std::net::IpAddr::V6(ip) => ip,
        };
        let mut out = Vec::with_capacity(18 + datagram.len());
        out.extend(ip.octets());
        out.extend(to.port().to_be_bytes());
        out.extend(datagram);
        out
    }

    /// The buffer may hold several of them, one behind the other: all lose their first 18 bytes.
    pub fn take_off(buffer: &mut [u8], meta: &mut RecvMeta) {
        let stride = meta.stride.max(1);
        let (mut from, mut to) = (0, 0);
        while from < meta.len {
            let end = meta.len.min(from + stride);
            if end - from >= 18 {
                if from == 0 {
                    let ip: [u8; 16] = buffer[..16].try_into().expect("it is that long");
                    let port = u16::from_be_bytes([buffer[16], buffer[17]]);
                    meta.addr = (Ipv6Addr::from(ip).to_canonical(), port).into();
                }
                buffer.copy_within(from + 18..end, to);
                to += end - from - 18;
            }
            from = end;
        }
        meta.len = to;
        meta.stride = stride.saturating_sub(18);
    }
}
