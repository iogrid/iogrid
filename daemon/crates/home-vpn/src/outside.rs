//! Between a connection or a datagram of the device and the internet: sockets of the system, opened only where the
//! guard of this home lets them ([`Outside`]).

use std::cell::RefCell;
use std::collections::HashMap;
use std::future::Future;
use std::io::{self, IoSlice};
use std::net::{IpAddr, Ipv4Addr, Shutdown, SocketAddr, SocketAddrV4};
use std::pin::Pin;
use std::rc::Rc;
use std::sync::Arc;
use std::time::Duration;

use iogrid_routing::beside_vpn::Stays;
use iogrid_routing::egress::{EgressError, EgressGuard};
use socket2::{SockRef, TcpKeepalive};
use tokio::io::Interest;
use tokio::net::{TcpStream, UdpSocket};
use tokio::sync::{Notify, Semaphore};
use tokio::task::AbortHandle;
use tokio::time::Instant;

use crate::clock::{took, Step};
use crate::guests::{Limits, Taken};
use crate::packet::HOME;
use crate::stack::{FlowId, Stack};
use crate::tcp::Time;
use crate::Clock;

pub type Dial<'a> = Pin<Box<dyn Future<Output = io::Result<TcpStream>> + Send + 'a>>;
pub type Found<'a> = Pin<Box<dyn Future<Output = Result<Vec<Ipv4Addr>, EgressError>> + Send + 'a>>;

/// Who decides what leaves this home.
pub trait Outside: Send + Sync {
    /// With `PermissionDenied` nobody lets it, and nothing has left.
    fn connect(&self, to: SocketAddrV4) -> Dial<'_>;

    /// Where the datagram in this packet goes; None when nobody lets it.
    fn datagram(&self, packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr>;

    /// Whether a list keeps datagrams away from there. It is asked once for each new receiver, not for each datagram.
    fn is_listed(&self, _to: SocketAddrV4) -> bool {
        false
    }

    /// The addresses of a name, as this home sees it.
    fn addresses<'a>(&'a self, name: &'a str) -> Found<'a>;

    /// Whether the other end of the tunnel may be there. The owner's own devices may be anywhere.
    fn may_be_at(&self, _ip: IpAddr) -> bool {
        true
    }
}

/// The one guard of this computer, with the owner's yes to their own devices. The way through our server asks it the same.
impl Outside for EgressGuard {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_> {
        Box::pin(async move {
            // This end answers questions for names, and those never need TCP.
            if *to.ip() == HOME {
                return Err(io::ErrorKind::ConnectionRefused.into());
            }
            self.connect_own_device(&to.to_string(), true)
                .await
                .map_err(io::Error::other)
        })
    }

    fn datagram(&self, packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
        self.check_outgoing_own_device(packet, (HOME, 30)).ok()?;
        Some(to.into())
    }

    fn addresses<'a>(&'a self, name: &'a str) -> Found<'a> {
        Box::pin(self.addresses_for_own_device(name))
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
    pub names: Names,
    /// Only a guest has them.
    pub limits: Option<Rc<Limits>>,
}

impl Shared {
    /// Until when the speed of guests holds this one back, if it does.
    fn waits(&self) -> Option<Time> {
        self.limits.as_ref()?.all.waits(self.clock.now())
    }
}

/// So many names are looked up at once, and whoever asks needs a place in each of these. The system looks in a thread of
/// this program, and nobody can tell it to stop, so a place is free when the system has an answer and not when the one who
/// has asked goes away.
#[derive(Clone)]
pub struct Names(Vec<Arc<Semaphore>>);

impl Names {
    pub fn new(places: usize) -> Self {
        Self(vec![Arc::new(Semaphore::new(places))])
    }

    /// For one of them so many at most.
    pub fn with(&self, places: usize) -> Self {
        let own = Arc::new(Semaphore::new(places));
        Self(std::iter::once(own).chain(self.0.clone()).collect())
    }

    async fn look(
        &self,
        outside: &Arc<dyn Outside>,
        name: String,
    ) -> Result<Vec<Ipv4Addr>, EgressError> {
        let mut taken = Vec::new();
        for places in &self.0 {
            taken.push(places.clone().acquire_owned().await);
        }
        let outside = outside.clone();
        let looks = tokio::spawn(async move {
            let _taken = taken;
            outside.addresses(&name).await
        });
        looks
            .await
            .map_err(|e| EgressError::Resolve(io::Error::other(e)))?
    }
}

/// A guest writes so much before the next one has its turn.
const AT_ONCE: usize = 32 << 10;
const DIAL: Duration = Duration::from_secs(20);

/// A connection of the device, from its first packet to its end.
pub async fn flow(s: Shared, id: FlowId, to: SocketAddrV4) {
    let mut taken = None;
    // This end itself is nobody whom a guest has tried.
    let limits = s.limits.as_ref().filter(|_| *to.ip() != HOME);
    if let Some(limits) = limits {
        taken = limits.socket(Some(*to.ip()));
        if taken.is_none() || !limits.somebody_new(s.clock.now()) {
            // The guest's system asks again in a second.
            return s.stack.borrow_mut().forget(id);
        }
    }
    let stream = tokio::time::timeout(DIAL, s.outside.connect(to)).await;
    let silent = match &stream {
        Ok(Ok(_)) => false,
        Ok(Err(why)) => why.kind() != io::ErrorKind::PermissionDenied,
        Err(_) => true,
    };
    if let Some(limits) = limits.filter(|_| !silent) {
        limits.answered();
    }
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
    drop(taken);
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
        Later(Time),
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
            let (mut a, mut b) = tcp.waiting();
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
            } else if let Some(at) = s.waits() {
                Next::Later(at)
            } else {
                if s.limits.is_some() {
                    a = &a[..a.len().min(AT_ONCE)];
                    b = &b[..b.len().min(AT_ONCE - a.len())];
                }
                let both = [IoSlice::new(a), IoSlice::new(b)];
                match took(Step::Write, || stream.try_write_vectored(&both)) {
                    Ok(n) => {
                        tcp.taken(n, s.clock.now());
                        if let Some(limits) = &s.limits {
                            limits.all.went(n);
                        }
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
            Next::Later(at) => tokio::select! {
                () = s.clock.until(at) => {}
                () = notify.notified() => {}
            },
        }
    }
}

/// More ports than any phone has open for datagrams.
const MOST_PORTS: usize = 1024;
/// How many others one of them may speak to at once.
const MOST_PEERS: usize = 512;
/// So many datagrams of a guest go to somebody who has not answered yet, and so many more with each answer.
const UNANSWERED: u32 = 32;
const ANSWERED: u32 = 1024;
/// RFC 4787 wants two minutes at least.
const IDLE: Duration = Duration::from_secs(180);
/// Every sender loses something while he finds out how fast the line is. One who still loses most of it after this time
/// does not listen.
const LISTENS: Duration = Duration::from_secs(if cfg!(test) { 1 } else { 5 });
const LITTLE: usize = 256 << 10;

/// What came to a port of a guest, and what of it was thrown away.
struct Heard {
    since: Instant,
    bytes: usize,
    lost: usize,
}

impl Heard {
    fn new() -> Self {
        Self {
            since: Instant::now(),
            bytes: 0,
            lost: 0,
        }
    }

    /// The sender goes on and on, whatever is thrown away.
    fn is_flood(&mut self) -> bool {
        if self.since.elapsed() < LISTENS {
            return false;
        }
        let was = std::mem::replace(self, Self::new());
        was.lost > LITTLE && was.lost > was.bytes / 2
    }
}

struct Port {
    socket: Rc<UdpSocket>,
    beside_vpn: Stays,
    /// Whom the device has spoken to, by their real address: only they may answer.
    peers: HashMap<SocketAddr, Peer>,
    used: Instant,
    heard: Heard,
    task: AbortHandle,
    /// The place of a guest's socket.
    _taken: Option<Taken>,
}

struct Peer {
    /// The address that the device knows.
    at: SocketAddrV4,
    answered: bool,
    /// So many more datagrams of a guest go there.
    may: u32,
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
                if s.limits.as_ref().is_none_or(|l| l.name(s.clock.now())) {
                    names(s, port, data);
                }
            } else {
                refused(s, packet, 3); // "no such port"
            }
            return;
        }
        let Some(real) = s.outside.datagram(packet, to) else {
            refused(s, packet, 13);
            return;
        };
        if s.waits().is_some() {
            return; // lost, as on any line that is full
        }
        let mut ports = self.0.borrow_mut();
        let known = ports
            .get(&port)
            .is_some_and(|p| p.peers.contains_key(&real));
        let limits = s.limits.as_ref().filter(|_| !known);
        if let Some(limits) = limits {
            if !limits.somebody_new(s.clock.now()) {
                return;
            }
            if s.outside.is_listed(to) {
                limits.answered();
                refused(s, packet, 13);
                return;
            }
        }
        if !ports.contains_key(&port) {
            let unused = |ports: &mut HashMap<u16, Port>| {
                ports.retain(|_, p| p.used.elapsed() < Duration::from_secs(30));
            };
            if ports.len() >= MOST_PORTS {
                unused(&mut ports);
            }
            if ports.len() >= MOST_PORTS {
                return;
            }
            let mut taken = None;
            if let Some(limits) = limits {
                taken = limits.socket(None).or_else(|| {
                    unused(&mut ports);
                    limits.socket(None)
                });
                if taken.is_none() {
                    return;
                }
            }
            let Some(new) = Self::open(&self.0, s, port, taken) else {
                return;
            };
            ports.insert(port, new);
        }
        let p = ports.get_mut(&port).expect("it is open");
        if p.peers.len() >= MOST_PEERS && !known {
            p.peers.clear();
        }
        let peer = p.peers.entry(real).or_insert(Peer {
            at: to,
            answered: false,
            may: UNANSWERED,
        });
        peer.at = to;
        if let Some(limits) = &s.limits {
            if peer.may == 0 {
                return;
            }
            peer.may -= 1;
            limits.all.went(packet.len());
        }
        p.used = Instant::now();
        p.beside_vpn.outside(&p.socket);
        // Straight to the socket, which never waits: tokio lets nothing out of a new one until it has looked at it,
        // and the first datagram would be lost.
        let _ = SockRef::from(&*p.socket).send_to(data, &real.into());
    }

    fn open(
        all: &Rc<RefCell<HashMap<u16, Port>>>,
        s: &Shared,
        port: u16,
        taken: Option<Taken>,
    ) -> Option<Port> {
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
            beside_vpn: Stays::default(),
            peers: HashMap::new(),
            used: Instant::now(),
            heard: Heard::new(),
            task: task.abort_handle(),
            _taken: taken,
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
            let came = &buffer[..meta[0].len];
            let mut lost = came.len();
            if let Some(peer) = p.peers.get_mut(&meta[0].addr) {
                peer.may = ANSWERED;
                let first = !std::mem::replace(&mut peer.answered, true);
                if let Some(limits) = s.limits.as_ref().filter(|_| first) {
                    limits.answered();
                }
                for data in came.chunks(meta[0].stride.max(1)) {
                    if stack.datagram(peer.at, port, data) {
                        lost -= data.len();
                    }
                }
                p.used = Instant::now();
            }
            if let Some(limits) = &s.limits {
                limits.all.lost(lost);
                p.heard.bytes += came.len();
                p.heard.lost += lost;
            }
        }
        s.wake.notify_one();
        if s.limits.is_some() && p.heard.is_flood() {
            // What still comes finds nobody here. The guest's next datagram opens another port.
            ports.remove(&port);
            return;
        }
    }
}

/// How long somebody waits for the address of a name.
const NAMES: Duration = Duration::from_secs(5);
/// How many names of one device are looked up at once.
pub const NAMES_AT_ONCE: usize = 64;
/// For how long a device may keep an address. The system of this computer does not say how long it holds.
const HOLDS: u32 = 60;
/// More addresses do not fit into the smallest answer that everybody takes, 512 bytes.
const MOST_FOUND: usize = 14;

/// The kinds of question, and what an answer says (RFC 1035, 3.2.2 and 4.1.1).
const A: u16 = 1;
const FINE: u8 = 0;
const FAILED: u8 = 2;
const NO_SUCH_NAME: u8 = 3;
const REFUSED: u8 = 5;

/// A question for the address of a name.
fn names(s: &Shared, port: u16, question: &[u8]) {
    if kind_of_question(question).is_none() || Rc::strong_count(&s.stack) > 4096 {
        return;
    }
    let (s, question) = (s.clone(), question.to_vec());
    tokio::task::spawn_local(async move {
        let asked = Instant::now();
        let Some(answer) = answer(&s.outside, &s.names, &question).await else {
            return;
        };
        if s.limits.is_some() && answer[3] & 0x0f == NO_SUCH_NAME {
            tokio::time::sleep_until(no_sooner(asked)).await;
        }
        s.stack
            .borrow_mut()
            .datagram(SocketAddrV4::new(HOME, 53), port, &answer);
        s.wake.notify_one();
    });
}

/// When a guest hears that there is no such name: at a whole second after the question. A name of this home is found
/// sooner than one is not found in the whole world, and the time would say which it was.
fn no_sooner(asked: Instant) -> Instant {
    asked + Duration::from_secs(asked.elapsed().as_secs() + 1)
}

/// The system of this computer is asked, so a name goes where the names of every program in this home go, and to no other
/// company. It tells IPv4 addresses and nothing else. So every other question hears that there is nothing of its kind,
/// also the one for an IPv6 address: the tunnel has none.
async fn answer(outside: &Arc<dyn Outside>, places: &Names, question: &[u8]) -> Option<Vec<u8>> {
    let kind = kind_of_question(question)?;
    let (says, found) = if kind != A {
        (FINE, Vec::new())
    } else if let Some(name) = name_in(question) {
        match tokio::time::timeout(NAMES, places.look(outside, name)).await {
            Ok(Ok(found)) => (FINE, found),
            Ok(Err(EgressError::Resolve(_))) => (NO_SUCH_NAME, Vec::new()),
            Ok(Err(_)) => (REFUSED, Vec::new()),
            Err(_) => (FAILED, Vec::new()),
        }
    } else {
        (NO_SUCH_NAME, Vec::new())
    };
    let mut answer = question[..end_of_question(question)?].to_vec();
    let found = &found[..found.len().min(MOST_FOUND)];
    answer[2] = 0x80 | (question[2] & 0x01);
    answer[3] = 0x80 | says;
    answer[6..12].fill(0);
    answer[7] = found.len() as u8;
    for ip in found {
        answer.extend([0xc0, 12, 0, 1, 0, 1]); // the name of the question, an IPv4 address
        answer.extend(HOLDS.to_be_bytes());
        answer.extend([0, 4]);
        answer.extend(ip.octets());
    }
    Some(answer)
}

/// The name that is asked for, when it is one that a program can write.
fn name_in(question: &[u8]) -> Option<String> {
    let mut labels = question.get(12..end_of_question(question)?.checked_sub(5)?)?;
    let mut name = String::new();
    while let Some((&length, rest)) = labels.split_first() {
        let (label, others) = rest.split_at_checked(length.into())?;
        let fine = |b: &u8| b.is_ascii_alphanumeric() || b"-_".contains(b);
        if !label.iter().all(fine) {
            return None;
        }
        if !name.is_empty() {
            name.push('.');
        }
        name.push_str(std::str::from_utf8(label).ok()?);
        labels = others;
    }
    (!name.is_empty() && name.len() <= 253).then_some(name)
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
            // The desk in here is for customers alone.
            let desk = Outside::connect(&guard, crate::DESK).await.unwrap_err();
            assert_eq!(desk.kind(), io::ErrorKind::ConnectionRefused);
        }
    }

    /// A home that knows a few names, and that says what it was asked for. A datagram would be a question to somebody
    /// else.
    struct Knows(std::sync::Mutex<Vec<String>>);

    impl Outside for Knows {
        fn connect(&self, _: SocketAddrV4) -> Dial<'_> {
            panic!("nothing is opened for a name");
        }

        fn datagram(&self, _: &[u8], _: SocketAddrV4) -> Option<SocketAddr> {
            panic!("nobody else is asked for a name");
        }

        fn addresses<'a>(&'a self, name: &'a str) -> Found<'a> {
            self.0.lock().unwrap().push(name.into());
            Box::pin(async move {
                match name {
                    "Two.Example.org" => {
                        Ok(vec![[93, 184, 215, 14].into(), [93, 184, 215, 15].into()])
                    }
                    "many.example" => Ok(vec![[93, 184, 215, 14].into(); 100]),
                    "six.example" => Ok(Vec::new()),
                    "inside.local" => Err(EgressError::Blocked("local_name")),
                    "slow.example" => std::future::pending().await,
                    _ => Err(EgressError::Resolve(io::ErrorKind::NotFound.into())),
                }
            })
        }
    }

    /// The system of this computer is asked for a name and nobody else.
    #[tokio::test(start_paused = true)]
    async fn names_are_asked_of_this_computer_alone() {
        let knows = Arc::new(Knows(std::sync::Mutex::default()));
        let home: Arc<dyn Outside> = knows.clone();
        for (name, kind, says, found) in [
            ("Two.Example.org", 1, FINE, 2),
            ("many.example", 1, FINE, MOST_FOUND),
            ("six.example", 1, FINE, 0),
            ("none.example", 1, NO_SUCH_NAME, 0),
            ("inside.local", 1, REFUSED, 0),
            ("slow.example", 1, FAILED, 0),
        ] {
            let mut q = question(name, kind);
            let asked = q.len();
            q.extend([0, 0, 41, 4, 0, 0, 0, 0, 0, 0, 0]); // most programs say how much they take
            q[11] = 1;
            let a = answer(&home, &Names::new(1), &q).await.unwrap();
            assert_eq!(
                (&a[..2], a[2], a[3]),
                (&q[..2], 0x81, 0x80 | says),
                "{name}"
            );
            assert_eq!(a[4..12], [0, 1, 0, found as u8, 0, 0, 0, 0], "{name}");
            assert_eq!(
                (&a[12..asked], a.len()),
                (&q[12..asked], asked + 16 * found),
                "{name}"
            );
            assert!(a.len() <= 512);
            if found > 0 {
                let first = [0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 93, 184, 215, 14];
                assert_eq!(a[asked..][..16], first, "{name}");
            }
            assert_eq!(knows.0.lock().unwrap().pop().as_deref(), Some(name));
        }
        // An IPv6 address, a service, a text: there is none, and nobody has to be asked for that.
        for kind in [28, 33, 65, 16] {
            let q = question("two.example.org", kind);
            let a = answer(&home, &Names::new(1), &q).await;
            assert_eq!(a.unwrap()[2..12], [0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0]);
        }
        for odd in ["a b.example", "a\nb.example", "", "\u{e4}.example"] {
            let mut q = question(odd, 1);
            if odd.is_empty() {
                q.remove(12); // the root is one zero
            }
            let a = answer(&home, &Names::new(1), &q).await;
            assert!(a.is_none_or(|a| a[3] == 0x80 | NO_SUCH_NAME), "{odd:?}");
        }
        assert!(knows.0.lock().unwrap().is_empty());
    }

    /// The system of a home whose name server does not answer: each name takes a minute.
    #[derive(Default)]
    struct Slow {
        now: std::sync::atomic::AtomicUsize,
        most: std::sync::atomic::AtomicUsize,
    }

    impl Outside for Slow {
        fn connect(&self, _: SocketAddrV4) -> Dial<'_> {
            panic!("only names here");
        }

        fn datagram(&self, _: &[u8], _: SocketAddrV4) -> Option<SocketAddr> {
            panic!("only names here");
        }

        fn addresses<'a>(&'a self, _: &'a str) -> Found<'a> {
            use std::sync::atomic::Ordering::SeqCst;
            Box::pin(async move {
                let now = self.now.fetch_add(1, SeqCst) + 1;
                self.most.fetch_max(now, SeqCst);
                tokio::time::sleep(Duration::from_secs(60)).await;
                self.now.fetch_sub(1, SeqCst);
                Ok(Vec::new())
            })
        }
    }

    /// Whoever has asked gives up after some seconds, and the system goes on looking. However many slow names somebody
    /// asks for, and how often, no more threads than these are busy with them, and the others have places of their own.
    #[tokio::test(start_paused = true)]
    async fn names_that_nobody_answers_take_no_more_threads() {
        let (slow, knows) = (
            Arc::new(Slow::default()),
            Arc::new(Knows(Default::default())),
        );
        let (all, asked) = (Names::new(12), question("slow.example", 1));
        let (bad, good) = (all.with(8), all.with(8));
        let home: Arc<dyn Outside> = slow.clone();
        for _ in 0..3 {
            let many = (0..40).map(|_| answer(&home, &bad, &asked));
            for a in futures::future::join_all(many).await {
                assert_eq!(a.unwrap()[3], 0x80 | FAILED);
            }
        }
        assert_eq!(slow.most.load(std::sync::atomic::Ordering::SeqCst), 8);
        let a = answer(&(knows as _), &good, &question("Two.Example.org", 1)).await;
        assert_eq!(a.unwrap()[3], 0x80 | FINE, "another one waits for nobody");
        tokio::time::advance(Duration::from_secs(60)).await;
        let knows: Arc<dyn Outside> = Arc::new(Knows(Default::default()));
        let a = answer(&knows, &bad, &question("Two.Example.org", 1)).await;
        assert_eq!(
            a.unwrap()[3],
            0x80 | FINE,
            "the system has ended, so there is a place"
        );
    }

    /// However many guests the owner lets in, and all but one of them ask for names that nobody answers.
    #[tokio::test(start_paused = true)]
    async fn slow_names_of_all_others_hold_no_guest_up() {
        for guests in [1, 5, 16, 17, 50] {
            let all = crate::guests::Everybody::new(|most| most);
            let (slow, asked) = (Arc::new(Slow::default()), question("slow.example", 1));
            let home: Arc<dyn Outside> = slow.clone();
            let others: Vec<_> = (1..guests).map(|_| all.names(guests)).collect();
            let many = others
                .iter()
                .flat_map(|one| (0..20).map(|_| answer(&home, one, &asked)));
            for a in futures::future::join_all(many).await {
                assert_eq!(a.unwrap()[3], 0x80 | FAILED);
            }
            let busy = slow.now.load(std::sync::atomic::Ordering::SeqCst);
            assert!(busy >= 2 * (guests - 1) && busy < 128, "{guests}: {busy}");
            let knows: Arc<dyn Outside> = Arc::new(Knows(Default::default()));
            let (asked, began) = (question("Two.Example.org", 1), Instant::now());
            let a = answer(&knows, &all.names(guests), &asked).await;
            assert_eq!(a.unwrap()[3], 0x80 | FINE, "one of {guests}");
            assert_eq!(began.elapsed(), Duration::ZERO, "one of {guests}");
        }
    }

    /// Somebody who tries names at a stranger's home does not find out what is there.
    #[tokio::test(start_paused = true)]
    async fn a_name_inside_is_like_one_that_nobody_has() {
        use crate::guests::ForGuests;
        use iogrid_routing::egress::fake::{self, FakeNetwork};
        let network = FakeNetwork::default();
        for (name, ip) in [
            ("nas.fritz.box", [192, 168, 178, 20]),
            ("files.corp.example", [10, 1, 2, 3]),
            ("shop.example", [93, 184, 216, 34]),
        ] {
            let all = vec![vec![ip.into()]];
            network.names.lock().unwrap().insert(name.into(), all);
        }
        let home = ForGuests {
            guard: Arc::new(fake::guard(&Arc::new(network))),
            lists: Arc::new(iogrid_anti_abuse::InMemoryFilter::new()),
            id: "one".into(),
        };
        home.guard.let_guests(true);
        let home: Arc<dyn Outside> = Arc::new(home);
        for (name, says) in [
            ("shop.example", FINE),
            ("nas.fritz.box", NO_SUCH_NAME),
            ("files.corp.example", NO_SUCH_NAME),
            ("printer.fritz.box", NO_SUCH_NAME),
            ("nas.local", NO_SUCH_NAME),
        ] {
            let a = answer(&home, &Names::new(1), &question(name, 1)).await;
            assert_eq!(a.unwrap()[3], 0x80 | says, "{name}");
        }
        for (took, later) in [(0, 1000), (20, 980), (999, 1), (1001, 999)] {
            let asked = Instant::now();
            tokio::time::advance(Duration::from_millis(took)).await;
            let waits = no_sooner(asked) - Instant::now();
            assert_eq!(waits, Duration::from_millis(later), "{took}");
        }
    }

    /// Lets everything go, to this computer too.
    struct Everywhere;

    impl Outside for Everywhere {
        fn connect(&self, _: SocketAddrV4) -> Dial<'_> {
            panic!("only datagrams here");
        }

        fn datagram(&self, _: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
            Some(to.into())
        }

        fn addresses<'a>(&'a self, _: &'a str) -> Found<'a> {
            panic!("no names here");
        }
    }

    /// What is thrown away has used the line of the home: it counts, and a sender who does not stop loses the port.
    #[tokio::test]
    async fn a_flood_for_a_guest_counts_and_ends() {
        use crate::guests::Everybody;
        let everybody = Everybody::new(|most| most);
        everybody.rate(1_000_000_000);
        let shared = Shared {
            stack: Rc::new(RefCell::new(Stack::small(1 << 20))),
            wake: Rc::default(),
            clock: Clock::default(),
            outside: Arc::new(Everywhere),
            names: Names::new(1),
            limits: Some(Limits::new(&everybody)),
        };
        let here = tokio::task::LocalSet::new();
        here.run_until(async {
            let (ports, packet) = (Ports::default(), [0; 40]);
            for (pause, at_once, ends) in [(20, 4, false), (1, 16, true)] {
                let sender = UdpSocket::bind("127.0.0.1:0").await.unwrap();
                let SocketAddr::V4(at) = sender.local_addr().unwrap() else {
                    unreachable!()
                };
                ports.send(&shared, 5000, at, b"more", &packet);
                let (_, guest) = sender.recv_from(&mut [0; 9]).await.unwrap();
                let (began, mut sent) = (Instant::now(), 0);
                while began.elapsed() < LISTENS * 3 && ports.0.borrow().contains_key(&5000) {
                    for _ in 0..at_once {
                        // When the port is closed the system says so here.
                        sent += sender.send_to(&[7; 1000], guest).await.unwrap_or(0);
                    }
                    tokio::time::sleep(Duration::from_millis(pause)).await;
                }
                assert_eq!(ports.0.borrow().is_empty(), ends, "{sent} bytes");
                // Nobody takes anything out of the stack, so all but what fits into it is lost.
                let lost = everybody.take_lost() as usize;
                assert!(lost > sent / 4 && lost <= sent, "{lost} of {sent}");
                ports.end();
            }
        })
        .await;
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
