//! Our TCP against another one, smoltcp's, over a made-up line with a made-up clock: the same seed gives the same
//! run. The times in here are those of the line, not of this computer.

use std::collections::VecDeque;
use std::net::Ipv4Addr;

use rand::rngs::StdRng;
use rand::{Rng, SeedableRng};
use smoltcp::iface::{Config, Interface, SocketHandle, SocketSet};
use smoltcp::phy::{Device, DeviceCapabilities, Medium, RxToken, TxToken};
use smoltcp::socket::tcp;
use smoltcp::time::Instant;
use smoltcp::wire::{HardwareAddress, IpAddress, IpCidr};

use super::*;

const SHOP: SocketAddrV4 = SocketAddrV4::new(Ipv4Addr::new(93, 184, 215, 14), 443);

/// One direction of a line.
struct Line {
    /// Bytes per second.
    rate: f64,
    delay: Time,
    /// Packets take up to so much longer, each by itself, and overtake each other.
    jitter: Time,
    loss: f64,
    /// Bytes that may wait in front of it.
    queue: usize,
    free_at: Time,
    on_the_way: Vec<(Time, u64, Vec<u8>)>,
    count: u64,
    lost: u64,
    bytes: u64,
}

impl Line {
    fn new(mbit: f64, delay_ms: Time, loss: f64) -> Self {
        let rate = mbit * 1e6 / 8.0;
        Self {
            rate,
            delay: delay_ms * 1000,
            jitter: 0,
            loss,
            queue: ((rate * 0.1) as usize).max(30_000),
            free_at: 0,
            on_the_way: Vec::new(),
            count: 0,
            lost: 0,
            bytes: 0,
        }
    }

    fn send(&mut self, now: Time, packet: Vec<u8>, dice: &mut StdRng) {
        let waits = self.free_at.saturating_sub(now) as f64 * self.rate / 1e6;
        self.count += 1;
        if waits as usize > self.queue || dice.gen_bool(self.loss) {
            self.lost += 1;
            return;
        }
        self.bytes += packet.len() as u64;
        self.free_at = self.free_at.max(now) + (packet.len() as f64 * 1e6 / self.rate) as Time;
        let more = if self.jitter > 0 {
            dice.gen_range(0..self.jitter)
        } else {
            0
        };
        self.on_the_way
            .push((self.free_at + self.delay + more, self.count, packet));
    }

    fn next(&self) -> Option<Time> {
        self.on_the_way.iter().map(|p| p.0).min()
    }

    fn arrived(&mut self, now: Time) -> Vec<Vec<u8>> {
        let mut here: Vec<_> = self.on_the_way.extract_if(.., |p| p.0 <= now).collect();
        here.sort();
        here.into_iter().map(|p| p.2).collect()
    }
}

/// The device's network card.
#[derive(Default)]
struct Card {
    came: VecDeque<Vec<u8>>,
    goes: Vec<Vec<u8>>,
}

struct In(Vec<u8>);
struct Out<'a>(&'a mut Vec<Vec<u8>>);

impl RxToken for In {
    fn consume<R, F: FnOnce(&[u8]) -> R>(self, f: F) -> R {
        f(&self.0)
    }
}

impl TxToken for Out<'_> {
    fn consume<R, F: FnOnce(&mut [u8]) -> R>(self, len: usize, f: F) -> R {
        let mut packet = vec![0; len];
        let r = f(&mut packet);
        self.0.push(packet);
        r
    }
}

impl Device for Card {
    type RxToken<'a> = In;
    type TxToken<'a> = Out<'a>;

    fn receive(&mut self, _: Instant) -> Option<(In, Out<'_>)> {
        Some((In(self.came.pop_front()?), Out(&mut self.goes)))
    }

    fn transmit(&mut self, _: Instant) -> Option<Out<'_>> {
        Some(Out(&mut self.goes))
    }

    fn capabilities(&self) -> DeviceCapabilities {
        let mut c = DeviceCapabilities::default();
        c.medium = Medium::Ip;
        c.max_transmission_unit = MTU;
        c
    }
}

/// The byte at this place of every stream in these tests.
fn byte(place: usize) -> u8 {
    (place.wrapping_mul(2_654_435_761) >> 11) as u8
}

/// What the internet's end does.
#[derive(Clone, Copy, PartialEq)]
enum Shop {
    /// Sends so many bytes and finishes.
    Sends(usize),
    /// Takes everything, and finishes after the device.
    Takes,
    /// Sends back what comes.
    Echoes,
}

struct Connection {
    socket: SocketHandle,
    /// Bytes that the device still has to send, and has sent; then it finishes.
    send: usize,
    sent: usize,
    got: usize,
    first_at: Option<Time>,
    got_all_at: Option<Time>,
    reads_from: Time,
}

struct World {
    now: Time,
    dice: StdRng,
    up: Line,
    down: Line,
    stack: Stack,
    shop: Shop,
    flows: Vec<(FlowId, usize, usize)>, // sent and taken by the shop
    refuses: bool,
    card: Card,
    iface: Interface,
    sockets: SocketSet<'static>,
    connections: Vec<Connection>,
    shown: Time,
}

impl World {
    fn new(up: Line, down: Line, shop: Shop) -> Self {
        let mut card = Card::default();
        let config = Config::new(HardwareAddress::Ip);
        let mut iface = Interface::new(config, &mut card, Instant::from_micros(1));
        iface.update_ip_addrs(|a| {
            a.push(IpCidr::new(IpAddress::from(DEVICE), 32)).unwrap();
        });
        iface.routes_mut().add_default_ipv4_route(HOME).unwrap();
        Self {
            now: 1,
            dice: StdRng::seed_from_u64(7),
            up,
            down,
            stack: Stack::default(),
            shop,
            flows: Vec::new(),
            refuses: false,
            card,
            iface,
            sockets: SocketSet::new(Vec::new()),
            connections: Vec::new(),
            shown: 0,
        }
    }

    fn connect(&mut self, send: usize, buffer: usize) -> usize {
        let make = || tcp::SocketBuffer::new(vec![0; buffer]);
        let mut socket = tcp::Socket::new(make(), make());
        socket.set_congestion_control(tcp::CongestionControl::Cubic);
        let port = 50_000 + self.connections.len() as u16;
        let to = (IpAddress::from(*SHOP.ip()), SHOP.port());
        socket.connect(self.iface.context(), to, port).unwrap();
        self.connections.push(Connection {
            socket: self.sockets.add(socket),
            send,
            sent: 0,
            got: 0,
            first_at: None,
            got_all_at: None,
            reads_from: 0,
        });
        self.connections.len() - 1
    }

    fn device(&mut self) {
        let at = Instant::from_micros(self.now as i64);
        for packet in self.down.arrived(self.now) {
            self.card.came.push_back(packet);
        }
        loop {
            self.iface.poll(at, &mut self.card, &mut self.sockets);
            let mut moved = false;
            for c in &mut self.connections {
                let socket = self.sockets.get_mut::<tcp::Socket>(c.socket);
                if socket.can_send() && c.sent < c.send {
                    let (from, most) = (c.sent, c.send - c.sent);
                    c.sent += socket
                        .send(|space| {
                            let n = space.len().min(most);
                            for (i, b) in space[..n].iter_mut().enumerate() {
                                *b = byte(from + i);
                            }
                            (n, n)
                        })
                        .unwrap();
                    moved = true;
                    if c.sent == c.send {
                        socket.close();
                    }
                }
                if socket.can_recv() && self.now >= c.reads_from {
                    let from = c.got;
                    c.got += socket
                        .recv(|data| {
                            for (i, b) in data.iter().enumerate() {
                                assert_eq!(*b, byte(from + i), "byte {}", from + i);
                            }
                            (data.len(), data.len())
                        })
                        .unwrap();
                    c.first_at.get_or_insert(self.now);
                    moved = true;
                } else if !socket.may_recv() && c.got_all_at.is_none() && c.got > 0 {
                    c.got_all_at = Some(self.now);
                }
            }
            for packet in self.card.goes.drain(..) {
                self.up.send(self.now, packet, &mut self.dice);
                moved = true;
            }
            if !moved {
                break;
            }
        }
    }

    fn home(&mut self) {
        let now = self.now;
        for packet in self.up.arrived(now) {
            if let Came::Open(id, to) = self.stack.came(now, &packet) {
                assert_eq!(to, SHOP);
                if self.refuses {
                    self.stack.refuse(id);
                } else {
                    self.stack.accept(id, now);
                    self.flows.push((id, 0, 0));
                }
            }
        }
        self.stack.tick(now);
        for (id, sent, taken) in &mut self.flows {
            let Some(flow) = self.stack.flow(*id) else {
                continue;
            };
            let Some(tcp) = &mut flow.tcp else { continue };
            let mut did = false;
            loop {
                let (a, b) = tcp.waiting();
                let count = a.len() + b.len();
                for (i, byte_here) in a.iter().chain(b).enumerate() {
                    assert_eq!(*byte_here, byte(*taken + i), "at home, byte {}", *taken + i);
                }
                let room = match self.shop {
                    Shop::Sends(all) => (all - *sent).min(tcp.room().len()),
                    Shop::Takes => 0,
                    Shop::Echoes => count.min(tcp.room().len()),
                };
                for (i, b) in tcp.room()[..room].iter_mut().enumerate() {
                    *b = byte(*sent + i);
                }
                let take = if self.shop == Shop::Echoes {
                    room
                } else {
                    count
                };
                if room == 0 && take == 0 {
                    break;
                }
                tcp.written(room);
                tcp.taken(take, now);
                *sent += room;
                *taken += take;
                did = true;
            }
            let finished = match self.shop {
                Shop::Sends(all) => *sent == all,
                _ => tcp.read_all(),
            };
            if finished {
                tcp.finish();
                did = true;
            }
            if did {
                self.stack.touched(*id);
            }
        }
        let mut out = [0; 1500];
        while let Some(n) = self.stack.next(now, &mut out) {
            assert!(n <= MTU);
            self.down.send(now, out[..n].to_vec(), &mut self.dice);
        }
    }

    /// Until `done`, or for `limit` seconds of the line at most.
    fn run(&mut self, limit: f64, done: impl Fn(&Self) -> bool) {
        let end = self.now + (limit * 1e6) as Time;
        while !done(self) {
            self.device();
            self.home();
            if done(self) {
                break;
            }
            if std::env::var_os("SHOW").is_some() && self.now / 50_000 != self.shown {
                self.shown = self.now / 50_000;
                if let Some(tcp) = self
                    .flows
                    .first()
                    .and_then(|f| f.0.into())
                    .and_then(|id| self.stack.flow(id))
                    .and_then(|f| f.tcp.as_ref())
                {
                    println!("{:6} ms {}", self.now / 1000, tcp.show());
                }
            }
            let at = Instant::from_micros(self.now as i64);
            let polled = self.iface.poll_at(at, &self.sockets);
            let next = [
                self.up.next(),
                self.down.next(),
                self.stack.wakes(),
                polled.map(|p| p.total_micros() as Time),
            ];
            let next = next.into_iter().flatten().min();
            let next = next.unwrap_or(end).max(self.now + 1).min(self.now + 50_000);
            self.now = next;
            assert!(self.now < end, "it takes longer than {limit} s");
        }
    }

    fn all_read(&self) -> bool {
        self.connections.iter().all(|c| c.got_all_at.is_some())
    }
}

/// Seconds that a download of `bytes` takes, over a line of 20 Mbit/s and 40 ms there and back.
fn download(bytes: usize, loss: f64, jitter: Time, seed: u64) -> (f64, World) {
    let mut down = Line::new(20.0, 20, loss);
    down.jitter = jitter;
    let mut w = World::new(Line::new(20.0, 20, loss), down, Shop::Sends(bytes));
    w.dice = StdRng::seed_from_u64(seed);
    w.connect(1, 1 << 20);
    w.run(300.0, World::all_read);
    assert_eq!(w.connections[0].got, bytes);
    // The greeting of the device may be lost; it comes again after a second, and that is not ours.
    let c = &w.connections[0];
    let took = c.got_all_at.unwrap() - c.first_at.unwrap();
    (took as f64 / 1e6, w)
}

#[test]
fn a_download_fills_the_line_with_losses_too() {
    const BYTES: usize = 6 << 20;
    // 20 Mbit/s take 2.6 s for it, with the headers 2.7.
    for (loss, at_most) in [(0.0, 3.0), (0.02, 3.4), (0.05, 3.9)] {
        let mut worst: f64 = 0.0;
        for seed in 1..=5 {
            let (took, w) = download(BYTES, loss, 0, seed);
            worst = worst.max(took);
            let again = w.down.bytes as f64 / BYTES as f64;
            println!(
                "loss {:.0} %, seed {seed}: {took:.2} s, {:.1} Mbit/s, {again:.3} bytes sent for one, {} of {} packets lost",
                loss * 100.0,
                BYTES as f64 * 8.0 / took / 1e6,
                w.down.lost,
                w.down.count,
            );
            // What is lost is sent again, and the headers; little more.
            assert!(again < 1.10 + 1.5 * loss, "{again}");
        }
        assert!(worst < at_most, "loss {loss}: {worst} s");
    }
}

#[test]
fn packets_that_overtake_each_other_are_not_lost() {
    let (took, w) = download(4 << 20, 0.0, 8_000, 3);
    let again = w.down.bytes as f64 / (4 << 20) as f64;
    println!("{took:.2} s, {again:.3} bytes sent for one");
    assert!(took < 3.0 && again < 1.15, "{took} s, {again}");
}

#[test]
fn an_upload_arrives_whole() {
    for (loss, seed) in [(0.0, 1), (0.02, 2), (0.05, 3), (0.05, 4)] {
        let mut w = World::new(
            Line::new(20.0, 20, loss),
            Line::new(20.0, 20, loss),
            Shop::Takes,
        );
        w.dice = StdRng::seed_from_u64(seed);
        w.connect(2 << 20, 1 << 20);
        w.run(600.0, |w| w.flows.first().is_some_and(|f| f.2 == 2 << 20));
        println!("loss {:.0} %: {:.2} s", loss * 100.0, w.now as f64 / 1e6);
    }
}

#[test]
fn both_directions_and_both_ends_finish() {
    for loss in [0.0, 0.05] {
        let mut w = World::new(
            Line::new(50.0, 10, loss),
            Line::new(50.0, 10, loss),
            Shop::Echoes,
        );
        for _ in 0..20 {
            w.connect(100_000, 64 << 10);
        }
        w.run(120.0, World::all_read);
        assert!(w.connections.iter().all(|c| c.got == 100_000));
        // And nothing stays behind.
        w.run(60.0, |w| w.stack.len() == 0);
        assert_eq!((w.stack.by_key.len(), w.stack.turns.len()), (0, 0));
    }
}

/// One way to and one way back for the greeting, the same again for the question and its answer: 80 ms, and what
/// this program adds to that by itself is nothing.
#[test]
fn a_short_answer_waits_for_nothing() {
    let (_, w) = download(2_000, 0.0, 0, 1);
    let first = w.connections[0].first_at.unwrap();
    println!("first byte after {first} us");
    assert!(first < 81_000, "{first} us");
}

/// The other end counts these answers, also when the segments come all together.
#[test]
fn each_segment_behind_a_gap_has_its_answer() {
    use crate::tcp::{Segment, Tcp, ACK, SYN};
    let first = Segment {
        seq: 99,
        flags: SYN,
        window: 60_000,
        mss: Some(1000),
        sack_ok: true,
        ..Default::default()
    };
    let mut tcp = Tcp::answer(1, &first, 1000, 5000, None, 1 << 20);
    assert!(tcp.next(1).is_some());
    let at = |place: u32| Segment {
        seq: 100 + place,
        ack: 5001,
        flags: ACK,
        window: 60_000,
        ..Default::default()
    };
    tcp.came(2, &at(0), &[]);
    while tcp.next(2).is_some() {}
    for place in [1000, 2000, 3000, 4000] {
        tcp.came(3, &at(place), &[1; 1000]);
    }
    for end in [2100, 3100, 4100, 5100] {
        let (s, _) = tcp.next(3).unwrap();
        assert_eq!((s.ack, s.sack_count, s.sacks[0]), (100, 1, (1100, end)));
    }
    assert!(tcp.next(3).is_none());
    tcp.came(4, &at(0), &[1; 1000]);
    assert_eq!(tcp.next(4).unwrap().0.ack, 5100);
    assert!(tcp.next(4).is_none());
}

#[test]
fn a_reader_that_stops_holds_the_sender_back() {
    let mut w = World::new(
        Line::new(20.0, 20, 0.02),
        Line::new(20.0, 20, 0.02),
        Shop::Sends(3 << 20),
    );
    let c = w.connect(1, 128 << 10);
    w.connections[c].reads_from = 30_000_000;
    w.run(29.0, |w| w.now > 28_000_000);
    let waits = w.flows[0].1;
    assert!(waits < 900_000, "{waits} bytes were taken from the shop");
    w.run(60.0, World::all_read);
    assert_eq!(w.connections[c].got, 3 << 20);
}

#[test]
fn a_line_that_breaks_goes_on_at_once_when_another_way_opens() {
    let mut w = World::new(
        Line::new(20.0, 20, 0.0),
        Line::new(20.0, 20, 0.0),
        Shop::Sends(12 << 20),
    );
    w.connect(1, 1 << 20);
    w.run(10.0, |w| w.now > 1_500_000);
    (w.down.loss, w.up.loss) = (1.0, 1.0);
    w.run(10.0, |w| w.now > 7_000_000);
    let before = w.connections[0].got;
    // Another way: longer, and it loses something.
    (w.down.loss, w.up.loss) = (0.01, 0.01);
    (w.down.delay, w.up.delay) = (40_000, 40_000);
    let now = w.now;
    w.stack.another_way(now);
    w.run(10.0, |w| w.connections[0].got > before);
    let waited = w.now - now;
    println!("the next byte came after {waited} us");
    assert!(waited < 200_000, "{waited} us");
    w.run(60.0, World::all_read);
}

#[test]
fn nobody_there() {
    let mut w = World::new(
        Line::new(20.0, 5, 0.0),
        Line::new(20.0, 5, 0.0),
        Shop::Takes,
    );
    w.refuses = true;
    let c = w.connect(10, 4096);
    let socket = w.connections[c].socket;
    w.run(1.0, |w| {
        w.sockets.get::<tcp::Socket>(socket).state() == tcp::State::Closed
    });
    assert!(w.now < 30_000);
    assert_eq!(w.stack.len(), 0);
}

#[test]
fn either_end_can_break_it_off() {
    for home_does in [true, false] {
        let mut w = World::new(
            Line::new(20.0, 5, 0.0),
            Line::new(20.0, 5, 0.0),
            Shop::Sends(50 << 20),
        );
        let c = w.connect(1, 1 << 20);
        w.run(1.0, |w| w.connections[0].got > 1_000_000);
        let (id, socket) = (w.flows[0].0, w.connections[c].socket);
        if home_does {
            w.stack.flow(id).unwrap().tcp.as_mut().unwrap().abort();
            w.stack.touched(id);
            w.run(1.0, |w| {
                w.sockets.get::<tcp::Socket>(socket).state() == tcp::State::Closed
            });
        } else {
            w.sockets.get_mut::<tcp::Socket>(socket).abort();
        }
        w.run(1.0, |w| w.stack.len() == 0);
    }
}

/// A guest who opens all that he can, and reads nothing of it.
#[test]
fn the_connections_of_a_guest_share_their_memory() {
    use crate::tcp::{Segment, ACK, OUT_LEAST, SYN};
    let memory = 8 << 20;
    let mut stack = Stack::small(memory);
    let mut out = [0; 1500];
    let (mut waits, mut may_send) = (0, 0);
    for port in 1..=200 {
        let to = "203.0.113.80:80".parse().unwrap();
        let first = Segment {
            seq: 99,
            flags: SYN,
            window: 65535,
            mss: Some(1000),
            scale: Some(7),
            ..Default::default()
        };
        let mut packet = vec![0; 1500];
        let from = std::net::SocketAddrV4::new(crate::packet::DEVICE, port);
        let n = crate::packet::write_tcp(&mut packet, from, to, &first, (&[], &[]));
        let Came::Open(id, _) = stack.came(1, &packet[..n]) else {
            panic!("it is not opened");
        };
        assert!(stack.accept(id, 1));
        let n = stack.next(1, &mut out).unwrap();
        let ip = crate::packet::read(&out[..n]).unwrap();
        let (_, _, greeting, _) = crate::packet::read_tcp(ip.body).unwrap();
        assert!(greeting.flags & (SYN | ACK) == SYN | ACK);
        let tcp = stack.flow(id).unwrap().tcp.as_mut().unwrap();
        may_send += tcp.most.min(256 << 10);
        let room = tcp.room().len();
        tcp.written(room);
        waits += room;
    }
    println!("{waits} bytes wait for him, and he may send {may_send}");
    assert!(waits <= 200 * OUT_LEAST + memory, "{waits}");
    assert!(may_send <= 4 * memory, "{may_send}");
}

/// Whatever a device sends, nothing panics and nothing grows without end.
#[test]
fn nonsense() {
    let mut dice = StdRng::seed_from_u64(11);
    let mut stack = Stack::default();
    let mut now = 1;
    let mut out = [0; 1500];
    let mut numbers = vec![0u32, 1, u32::MAX, 1 << 31];
    for _ in 0..300_000 {
        now += dice.gen_range(0..20_000);
        let pick = |dice: &mut StdRng, numbers: &[u32]| {
            numbers[dice.gen_range(0..numbers.len())].wrapping_add(dice.gen_range(0..3000))
        };
        let mut s = Segment {
            seq: pick(&mut dice, &numbers),
            ack: pick(&mut dice, &numbers),
            flags: [ACK, ACK, ACK, SYN, RST, ACK | crate::tcp::FIN, dice.gen()]
                [dice.gen_range(0..7)],
            window: dice.gen(),
            mss: dice.gen_bool(0.5).then(|| dice.gen_range(0..2000)),
            scale: dice.gen_bool(0.5).then(|| dice.gen()),
            sack_ok: dice.gen(),
            ..Default::default()
        };
        if s.has(SYN) {
            numbers.push(s.seq);
        } else {
            (s.mss, s.scale, s.sack_ok) = (None, None, false);
            s.sack_count = dice.gen_range(0..4);
            for i in 0..s.sack_count {
                s.sacks[i] = (pick(&mut dice, &numbers), pick(&mut dice, &numbers));
            }
        }
        let data = vec![1; dice.gen_range(0..1000)];
        let from = SocketAddrV4::new(DEVICE, dice.gen_range(1..4));
        let n = packet::write_tcp(&mut out, from, SHOP, &s, (&data, &[]));
        if let Came::Open(id, _) = stack.came(now, &out[..n]) {
            stack.accept(id, now);
        }
        stack.tick(now);
        let all: Vec<_> = stack.flows.keys().copied().collect();
        for id in all {
            let tcp = stack.flow(id).unwrap().tcp.as_mut().unwrap();
            let (room, waits) = (tcp.room().len(), tcp.waiting().0.len());
            assert!(room <= 4 << 20 && waits <= 4 << 20);
            tcp.written(dice.gen_range(0..=room.min(5000)));
            tcp.taken(dice.gen_range(0..=waits), now);
            match dice.gen_range(0..200) {
                0 => tcp.finish(),
                1 => tcp.abort(),
                _ => {}
            }
            stack.touched(id);
        }
        let mut count = 0;
        while let Some(n) = stack.next(now, &mut out) {
            let ip = packet::read(&out[..n]).unwrap();
            if let Some((_, _, s, _)) = packet::read_tcp(ip.body) {
                numbers.push(s.seq);
                numbers.push(s.ack);
            }
            count += 1;
            assert!(count < 10_000);
        }
        if numbers.len() > 200 {
            numbers.drain(4..150);
        }
        assert!(stack.len() <= 3);
    }
}
