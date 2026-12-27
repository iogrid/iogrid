//! Between a connection or a datagram of the device and the internet: sockets of the system, opened only where the
//! guard of this home lets them ([`Outside`]).

use std::cell::RefCell;
use std::collections::HashMap;
use std::future::Future;
use std::io::{self, IoSlice};
use std::net::{Ipv4Addr, Shutdown, SocketAddr, SocketAddrV4};
use std::pin::Pin;
use std::rc::Rc;
use std::sync::Arc;
use std::time::Duration;

use iogrid_routing::egress::EgressGuard;
use socket2::{SockRef, TcpKeepalive};
use tokio::io::Interest;
use tokio::net::{TcpStream, UdpSocket};
use tokio::sync::Notify;
use tokio::task::AbortHandle;
use tokio::time::Instant;

use crate::clock::{took, Step};
use crate::packet::{DEVICE, HOME};
use crate::stack::{FlowId, Stack};
use crate::Clock;

pub type Dial<'a> = Pin<Box<dyn Future<Output = io::Result<TcpStream>> + Send + 'a>>;

/// Who decides what leaves this home.
pub trait Outside: Send + Sync {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_>;

    /// Where the datagram in this packet goes; None when nobody lets it.
    fn datagram(&self, packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr>;
}

/// The one guard of this computer, with the owner's yes to their own devices. The way through our server asks it the same.
impl Outside for EgressGuard {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_> {
        Box::pin(async move {
            self.connect_own_device(&to.to_string(), true)
                .await
                .map_err(io::Error::other)
        })
    }

    fn datagram(&self, packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
        self.check_outgoing_own_device(packet, (HOME, 30)).ok()?;
        Some(to.into())
    }
}

/// What all tasks of one device share. Everything runs on one thread.
#[derive(Clone)]
pub struct Shared {
    pub stack: Rc<RefCell<Stack>>,
    /// The engine sends when it is told.
    pub wake: Rc<Notify>,
    pub clock: Clock,
    pub outside: Arc<dyn Outside>,
    pub resolvers: Arc<[SocketAddrV4]>,
}

const DIAL: Duration = Duration::from_secs(20);

/// A connection of the device, from its first packet to its end.
pub async fn flow(s: Shared, id: FlowId, to: SocketAddrV4) {
    // Names over TCP, which programs use when an answer is long.
    let to = match (*to.ip() == HOME, to.port()) {
        (false, _) => Some(to),
        (true, 53) => s.resolvers.first().copied(),
        (true, _) => None,
    };
    let stream = match to {
        Some(to) => tokio::time::timeout(DIAL, s.outside.connect(to)).await,
        None => Ok(Err(io::ErrorKind::ConnectionRefused.into())),
    };
    let stream = match stream {
        Ok(Ok(stream)) if s.stack.borrow_mut().accept(id, s.clock.now()) => stream,
        _ => {
            s.stack.borrow_mut().refuse(id);
            s.wake.notify_one();
            return;
        }
    };
    s.wake.notify_one();
    // Someone who has vanished on the other side is noticed; the device is by the tunnel.
    let _ = SockRef::from(&stream).set_tcp_keepalive(
        &TcpKeepalive::new()
            .with_time(Duration::from_secs(120))
            .with_interval(Duration::from_secs(30)),
    );
    tokio::join!(to_device(&s, id, &stream), from_device(&s, id, &stream));
}

fn abort(s: &Shared, id: FlowId) {
    let mut stack = s.stack.borrow_mut();
    if let Some(tcp) = stack.flow(id).and_then(|f| f.tcp.as_mut()) {
        tcp.abort();
        stack.touched(id);
        s.wake.notify_one();
    }
}

/// Reads straight into the place from which it is sent.
async fn to_device(s: &Shared, id: FlowId, stream: &TcpStream) {
    enum Next {
        Room,
        More,
        End,
    }
    loop {
        let (next, notify) = {
            let mut stack = s.stack.borrow_mut();
            let Some(flow) = stack.flow(id).filter(|f| !f.over()) else {
                return;
            };
            let notify = flow.writable.clone();
            let Some(tcp) = &mut flow.tcp else { return };
            let room = tcp.room();
            let next = if room.is_empty() {
                Next::Room
            } else {
                match took(Step::Read, || stream.try_read(room)) {
                    Ok(0) => {
                        tcp.finish();
                        Next::End
                    }
                    Ok(n) => {
                        tcp.written(n);
                        Next::Room // tried again at once below
                    }
                    Err(e) if e.kind() == io::ErrorKind::WouldBlock => Next::More,
                    Err(_) => {
                        tcp.abort();
                        Next::End
                    }
                }
            };
            let again = matches!(next, Next::Room) && !tcp.room().is_empty();
            if !matches!(next, Next::More) {
                stack.touched(id);
                s.wake.notify_one();
            }
            (if again { Next::More } else { next }, notify)
        };
        match next {
            Next::End => return,
            Next::Room => notify.notified().await,
            Next::More => tokio::select! {
                _ = stream.readable() => {}
                () = notify.notified() => {}
            },
        }
    }
}

async fn from_device(s: &Shared, id: FlowId, stream: &TcpStream) {
    enum Next {
        Data,
        Room,
        End,
    }
    loop {
        let (next, notify) = {
            let mut stack = s.stack.borrow_mut();
            let Some(flow) = stack.flow(id) else {
                let _ = SockRef::from(stream).shutdown(Shutdown::Both);
                return;
            };
            let over = flow.over();
            let notify = flow.readable.clone();
            let Some(tcp) = &mut flow.tcp else { return };
            let (a, b) = tcp.waiting();
            let next = if over {
                // Broken off: the other side hears it as well.
                let _ = SockRef::from(stream).set_linger(Some(Duration::ZERO));
                Next::End
            } else if a.is_empty() && b.is_empty() {
                if tcp.read_all() {
                    let _ = SockRef::from(stream).shutdown(Shutdown::Write);
                    Next::End
                } else {
                    Next::Data
                }
            } else {
                let both = [IoSlice::new(a), IoSlice::new(b)];
                match took(Step::Write, || stream.try_write_vectored(&both)) {
                    Ok(n) => {
                        tcp.taken(n, s.clock.now());
                        stack.touched(id);
                        s.wake.notify_one();
                        continue;
                    }
                    Err(e) if e.kind() == io::ErrorKind::WouldBlock => Next::Room,
                    Err(_) => Next::End,
                }
            };
            (next, notify)
        };
        match next {
            Next::End => {
                let ended = s
                    .stack
                    .borrow_mut()
                    .flow(id)
                    .and_then(|f| f.tcp.as_ref().map(|t| t.read_all()));
                if ended == Some(false) {
                    abort(s, id);
                }
                return;
            }
            Next::Data => notify.notified().await,
            Next::Room => tokio::select! {
                _ = stream.writable() => {}
                () = notify.notified() => {}
            },
        }
    }
}

/// More ports than any phone has open for datagrams.
const MOST_PORTS: usize = 1024;
/// How many others one of them may speak to at once.
const MOST_PEERS: usize = 512;
/// RFC 4787 wants two minutes at least.
const IDLE: Duration = Duration::from_secs(180);

struct Port {
    socket: Rc<UdpSocket>,
    /// Whom the device has spoken to: only they may answer. The real address, and the one that the device knows.
    peers: HashMap<SocketAddr, SocketAddrV4>,
    used: Instant,
    task: AbortHandle,
}

impl Drop for Port {
    fn drop(&mut self) {
        self.task.abort();
    }
}

/// The ports of one device that send datagrams, each with a socket of its own.
#[derive(Default)]
pub struct Ports(Rc<RefCell<HashMap<u16, Port>>>);

impl Ports {
    /// A datagram of the device; `packet` is all of it.
    pub fn send(&self, s: &Shared, port: u16, to: SocketAddrV4, data: &[u8], packet: &[u8]) {
        if *to.ip() == HOME {
            if to.port() == 53 {
                names(s, port, data);
            } else {
                refused(s, packet, 3); // "no such port"
            }
            return;
        }
        let Some(real) = s.outside.datagram(packet, to) else {
            refused(s, packet, 13);
            return;
        };
        let mut ports = self.0.borrow_mut();
        if !ports.contains_key(&port) {
            if ports.len() >= MOST_PORTS {
                ports.retain(|_, p| p.used.elapsed() < Duration::from_secs(30));
            }
            if ports.len() >= MOST_PORTS {
                return;
            }
            let Some(new) = Self::open(&self.0, s, port) else {
                return;
            };
            ports.insert(port, new);
        }
        let p = ports.get_mut(&port).expect("it is open");
        if p.peers.len() >= MOST_PEERS && !p.peers.contains_key(&real) {
            p.peers.clear();
        }
        p.peers.insert(real, to);
        p.used = Instant::now();
        let _ = p.socket.try_send_to(data, real);
    }

    fn open(all: &Rc<RefCell<HashMap<u16, Port>>>, s: &Shared, port: u16) -> Option<Port> {
        let socket = std::net::UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).ok()?;
        socket.set_nonblocking(true).ok()?;
        let _ = SockRef::from(&socket).set_recv_buffer_size(2 << 20);
        let socket = Rc::new(UdpSocket::from_std(socket).ok()?);
        let state = quinn_udp::UdpSocketState::new((&*socket).into()).ok()?;
        let task = tokio::task::spawn_local(answers(
            Rc::downgrade(all),
            s.clone(),
            port,
            socket.clone(),
            state,
        ));
        Some(Port {
            socket,
            peers: HashMap::new(),
            used: Instant::now(),
            task: task.abort_handle(),
        })
    }

    pub fn end(&self) {
        self.0.borrow_mut().clear();
    }
}

fn refused(s: &Shared, packet: &[u8], code: u8) {
    if let Some(answer) = crate::packet::unreachable(packet, code) {
        s.stack.borrow_mut().reply(answer);
    }
}

/// What comes back to one port of the device.
async fn answers(
    all: std::rc::Weak<RefCell<HashMap<u16, Port>>>,
    s: Shared,
    port: u16,
    socket: Rc<UdpSocket>,
    state: quinn_udp::UdpSocketState,
) {
    let mut buffer = vec![0; 64 << 10];
    loop {
        let readable = tokio::time::timeout(IDLE, socket.readable()).await;
        let Some(ports) = all.upgrade() else { return };
        let mut ports = ports.borrow_mut();
        let Some(p) = ports.get_mut(&port) else {
            return;
        };
        if readable.is_err() {
            if p.used.elapsed() >= IDLE {
                ports.remove(&port);
                return;
            }
            continue;
        }
        let mut meta = [quinn_udp::RecvMeta::default()];
        let mut stack = s.stack.borrow_mut();
        // At most so many before others have their turn.
        for _ in 0..8 {
            let came = socket.try_io(Interest::READABLE, || {
                let mut slices = [io::IoSliceMut::new(&mut buffer)];
                state.recv((&*socket).into(), &mut slices, &mut meta)
            });
            // An error is the answer of someone who is not there; the next one may be.
            let Ok(1) = came else { break };
            let Some(said) = p.peers.get(&meta[0].addr) else {
                continue;
            };
            for data in buffer[..meta[0].len].chunks(meta[0].stride.max(1)) {
                stack.datagram(*said, port, data);
            }
            p.used = Instant::now();
        }
        s.wake.notify_one();
    }
}

/// How long the first resolver has before the second is asked too, and both together.
const SECOND: Duration = Duration::from_millis(700);
const NAMES: Duration = Duration::from_secs(5);

/// A question for the address of a name.
fn names(s: &Shared, port: u16, question: &[u8]) {
    let Some(kind) = kind_of_question(question) else {
        return;
    };
    const AAAA: u16 = 28;
    if kind == AAAA {
        // The tunnel has no IPv6: say so at once instead of letting the device try.
        let mut answer = question[..end_of_question(question).unwrap_or(12)].to_vec();
        answer[2] = 0x80 | (question[2] & 0x01);
        answer[3] = 0x80;
        answer[6..12].fill(0);
        s.stack
            .borrow_mut()
            .datagram(SocketAddrV4::new(HOME, 53), port, &answer);
        return;
    }
    if Rc::strong_count(&s.stack) > 4096 {
        return;
    }
    let (s, question) = (s.clone(), question.to_vec());
    tokio::task::spawn_local(async move {
        let ask = async {
            let first = s.resolvers.first().copied();
            let second = s.resolvers.get(1).copied();
            let later = async {
                tokio::time::sleep(SECOND).await;
                ask_resolver(&s, second, &question).await
            };
            tokio::pin!(later);
            tokio::select! {
                Some(answer) = ask_resolver(&s, first, &question) => Some(answer),
                Some(answer) = &mut later => Some(answer),
                else => None,
            }
        };
        if let Ok(Some(answer)) = tokio::time::timeout(NAMES, ask).await {
            s.stack
                .borrow_mut()
                .datagram(SocketAddrV4::new(HOME, 53), port, &answer);
            s.wake.notify_one();
        }
    });
}

fn end_of_question(q: &[u8]) -> Option<usize> {
    let mut at = 12;
    loop {
        let label = usize::from(*q.get(at)?);
        at += 1;
        if label == 0 {
            break;
        }
        if label > 63 {
            return None;
        }
        at += label;
    }
    (at + 4 <= q.len()).then_some(at + 4)
}

/// The type that is asked for (RFC 1035, 4.1), if it is one question.
fn kind_of_question(q: &[u8]) -> Option<u16> {
    if q.len() < 12 || q[2] & 0xf8 != 0 || q[4..6] != [0, 1] {
        return None;
    }
    let end = end_of_question(q)?;
    Some(u16::from_be_bytes([q[end - 4], q[end - 3]]))
}

async fn ask_resolver(
    s: &Shared,
    resolver: Option<SocketAddrV4>,
    question: &[u8],
) -> Option<Vec<u8>> {
    let resolver = resolver?;
    // The guard decides about a whole packet.
    let mut whole = Vec::new();
    let from = SocketAddrV4::new(DEVICE, 53);
    crate::packet::write_udp(&mut [0; 1500], from, resolver, 0, question, |p| {
        whole.extend_from_slice(p);
    });
    let to = s.outside.datagram(&whole, resolver)?;
    let socket = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).await.ok()?;
    socket.connect(to).await.ok()?;
    // An own number: the port and this are all that a stranger would have to guess.
    let mut own = question.to_vec();
    own[..2].copy_from_slice(&rand::random::<[u8; 2]>());
    let mut answer = vec![0; 4096];
    loop {
        socket.send(&own).await.ok()?;
        let again = tokio::time::Instant::now() + Duration::from_millis(1500);
        while let Ok(came) = tokio::time::timeout_at(again, socket.recv(&mut answer)).await {
            let n = came.ok()?;
            let asked = end_of_question(&own).unwrap_or(12);
            if n >= asked
                && answer[..2] == own[..2]
                && answer[12..asked].eq_ignore_ascii_case(&own[12..asked])
            {
                answer[..2].copy_from_slice(&question[..2]);
                answer.truncate(n);
                return Some(answer);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn question(name: &str, kind: u16) -> Vec<u8> {
        let mut q = vec![0xab, 0xcd, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0];
        for label in name.split('.') {
            q.push(label.len() as u8);
            q.extend(label.as_bytes());
        }
        q.push(0);
        q.extend(kind.to_be_bytes());
        q.extend([0, 1]);
        q
    }

    /// The yes to customers is none to one's own devices, and the other way round.
    #[tokio::test]
    async fn the_owners_yes_to_own_devices_counts() {
        let guard = EgressGuard::new("http://127.0.0.1:1", None);
        let to: SocketAddrV4 = "192.0.2.1:443".parse().unwrap();
        for own in [false, true] {
            guard.share(!own);
            guard.let_own_devices(own);
            let why = Outside::connect(&guard, to).await.unwrap_err().to_string();
            assert_eq!(why.contains("not_for_own_devices"), !own, "{why}");
        }
    }

    #[test]
    fn questions_for_names() {
        assert_eq!(kind_of_question(&question("example.org", 1)), Some(1));
        assert_eq!(kind_of_question(&question("example.org", 28)), Some(28));
        let q = question("example.org", 1);
        for cut in 0..q.len() {
            assert_eq!(kind_of_question(&q[..cut]), None);
        }
        let mut answer = q.clone();
        answer[2] |= 0x80;
        assert_eq!(kind_of_question(&answer), None);
        let mut points = q;
        points[12] = 0xc0;
        assert_eq!(kind_of_question(&points), None);
    }
}
