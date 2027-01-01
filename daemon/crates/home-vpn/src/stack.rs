//! All connections of one device, and whose turn it is to send. No socket is in here either: `engine.rs` gives it the
//! packets of the tunnel, and `outside.rs` stands between a connection and the internet.

use std::cmp::Reverse;
use std::collections::{BinaryHeap, HashMap, VecDeque};
use std::net::SocketAddrV4;
use std::rc::Rc;

use tokio::sync::Notify;

use crate::packet::{self, DEVICE, HOME, MTU};
use crate::tcp::{self, Segment, Tcp, Time, ACK, RST, SYN};

/// More connections than any phone opens; what comes above is refused.
const MOST_FLOWS: usize = 4096;
/// Packets that one connection sends before it is the next one's turn.
const TURN: usize = 32;
/// Bytes of datagrams that wait for the device. What comes above is lost, as on any line that is full.
const MOST_READY: usize = 1 << 20;
/// The same for a guest, who gets only a part of the line.
const MOST_READY_SMALL: usize = 128 << 10;

/// The number of a connection. None is used twice.
pub type FlowId = u64;

/// The device's port and the other end.
type Key = (u16, SocketAddrV4);

/// What a packet of the device asks for.
#[derive(Debug, PartialEq, Eq)]
pub enum Came<'a> {
    /// Nothing more to do.
    Done,
    /// A connection to there, please. [`Stack::accept`] or [`Stack::refuse`] answers.
    Open(FlowId, SocketAddrV4),
    /// A datagram from this port of the device to there.
    Datagram(u16, SocketAddrV4, &'a [u8]),
}

pub struct Flow {
    key: Key,
    first: Segment,
    /// None while the other end is being called.
    pub tcp: Option<Tcp>,
    /// Somebody who reads from the device, and one who writes to it, wait here.
    pub readable: Rc<Notify>,
    pub writable: Rc<Notify>,
    over: bool,
    waits: bool,
    wakes_at: Option<Time>,
}

impl Flow {
    /// The device or the other end has ended it.
    pub fn over(&self) -> bool {
        self.over
    }

    fn tell(&mut self) {
        let Some(tcp) = &mut self.tcp else { return };
        let news = tcp.news();
        self.over |= news.over;
        if news.readable || news.over {
            self.readable.notify_one();
        }
        if news.writable || news.over {
            self.writable.notify_one();
        }
    }
}

#[derive(Default)]
pub struct Stack {
    flows: HashMap<FlowId, Flow>,
    by_key: HashMap<Key, FlowId>,
    last: FlowId,
    /// Those that have something to send, in turn.
    turns: VecDeque<FlowId>,
    sent_in_turn: usize,
    timers: BinaryHeap<Reverse<(Time, FlowId)>>,
    /// Packets that belong to no connection, and how many bytes they are.
    ready: VecDeque<Vec<u8>>,
    ready_bytes: usize,
    spare: Vec<Vec<u8>>,
    datagrams: u16,
    /// How long the tunnel takes there and back.
    pub rtt: Option<Time>,
    /// What all connections together may let wait; None: each one as much as is good for it.
    memory: Option<usize>,
}

impl Stack {
    /// One for a guest. Nobody knows what he does with it, so it takes only so much memory.
    pub fn small(memory: usize) -> Self {
        Self {
            memory: Some(memory),
            ..Default::default()
        }
    }

    /// What one connection may let wait.
    fn share(&self) -> usize {
        let share = |all| all / self.flows.len().max(1);
        self.memory
            .map_or(tcp::MOST, share)
            .clamp(tcp::OUT_LEAST, tcp::MOST)
    }

    fn is_full(&self) -> bool {
        self.ready_bytes >= self.memory.map_or(MOST_READY, |_| MOST_READY_SMALL)
    }

    pub fn len(&self) -> usize {
        self.flows.len()
    }

    /// A packet out of the tunnel.
    pub fn came<'a>(&mut self, now: Time, packet: &'a [u8]) -> Came<'a> {
        let Some(ip) = packet::read(packet) else {
            return Came::Done;
        };
        if ip.from != DEVICE {
            return Came::Done;
        }
        match ip.protocol {
            packet::TCP => {
                let Some((from, to, segment, data)) = packet::read_tcp(ip.body) else {
                    return Came::Done;
                };
                self.segment(now, (from, SocketAddrV4::new(ip.to, to)), segment, data)
            }
            packet::UDP => match packet::read_udp(ip.body) {
                Some((from, to, data)) => Came::Datagram(from, SocketAddrV4::new(ip.to, to), data),
                None => Came::Done,
            },
            _ => {
                if ip.to == HOME {
                    if let Some(answer) = packet::echo(&ip) {
                        self.reply(answer);
                    }
                }
                Came::Done
            }
        }
    }

    fn segment(&mut self, now: Time, key: Key, s: Segment, data: &[u8]) -> Came<'static> {
        let begins = s.has(SYN) && !s.has(ACK) && !s.has(RST);
        if let Some(&id) = self.by_key.get(&key) {
            let flow = self.flows.get_mut(&id).expect("it has a key");
            match &mut flow.tcp {
                // The device takes the port of a connection that is over for a new one.
                Some(tcp) if begins && s.seq != flow.first.seq && tcp.ended() => self.forget(id),
                Some(tcp) => {
                    tcp.came(now, &s, data);
                    flow.tell();
                    self.touched(id);
                    return Came::Done;
                }
                None => {
                    if s.has(RST) {
                        flow.over = true;
                        flow.readable.notify_one();
                        flow.writable.notify_one();
                        self.forget(id);
                    }
                    return Came::Done;
                }
            }
        }
        if !begins || self.flows.len() >= MOST_FLOWS {
            if !s.has(RST) {
                self.reset(key, &s, data.len());
            }
            return Came::Done;
        }
        self.last += 1;
        let id = self.last;
        self.by_key.insert(key, id);
        let flow = Flow {
            key,
            first: s,
            tcp: None,
            readable: Rc::default(),
            writable: Rc::default(),
            over: false,
            waits: false,
            wakes_at: None,
        };
        self.flows.insert(id, flow);
        Came::Open(id, key.1)
    }

    /// "There is no such connection" (RFC 9293, §3.10.7.1).
    fn reset(&mut self, key: Key, s: &Segment, length: usize) {
        let mut answer = Segment {
            flags: RST,
            ..Default::default()
        };
        if s.has(ACK) {
            answer.seq = s.ack;
        } else {
            let took = length as u32 + u32::from(s.has(SYN)) + u32::from(s.has(crate::tcp::FIN));
            answer.flags |= ACK;
            answer.ack = s.seq.wrapping_add(took);
        }
        let mut out = [0; 60];
        let to = SocketAddrV4::new(DEVICE, key.0);
        let n = packet::write_tcp(&mut out, key.1, to, &answer, (&[], &[]));
        self.reply(out[..n].to_vec());
    }

    /// A packet that belongs to no connection.
    pub fn reply(&mut self, packet: Vec<u8>) {
        if !self.is_full() {
            self.ready_bytes += packet.len();
            self.ready.push_back(packet);
        }
    }

    /// A datagram for the device. False: it is lost, because too much waits already.
    pub fn datagram(&mut self, from: SocketAddrV4, port: u16, data: &[u8]) -> bool {
        if self.is_full() {
            return false;
        }
        self.datagrams = self.datagrams.wrapping_add(1);
        let to = SocketAddrV4::new(DEVICE, port);
        packet::write_udp(&mut [0; MTU], from, to, self.datagrams, data, |packet| {
            let mut own = self.spare.pop().unwrap_or_default();
            own.clear();
            own.extend_from_slice(packet);
            self.ready_bytes += own.len();
            self.ready.push_back(own);
        });
        true
    }

    /// The other end has answered.
    pub fn accept(&mut self, id: FlowId, now: Time) -> bool {
        let most = self.share();
        let Some(flow) = self.flows.get_mut(&id) else {
            return false;
        };
        flow.tcp = Some(Tcp::answer(
            now,
            &flow.first,
            MTU - 40,
            rand::random(),
            self.rtt,
            most,
        ));
        self.touched(id);
        true
    }

    /// It has not, or nobody may go there.
    pub fn refuse(&mut self, id: FlowId) {
        if let Some(flow) = self.flows.get(&id) {
            let (key, first) = (flow.key, flow.first);
            self.reset(key, &first, 0);
            self.forget(id);
        }
    }

    pub fn flow(&mut self, id: FlowId) -> Option<&mut Flow> {
        let most = self.share();
        let flow = self.flows.get_mut(&id)?;
        if let Some(tcp) = &mut flow.tcp {
            tcp.most = most;
        }
        Some(flow)
    }

    /// Something has changed in it: perhaps it has to send now.
    pub fn touched(&mut self, id: FlowId) {
        if let Some(flow) = self.flows.get_mut(&id) {
            if !flow.waits {
                flow.waits = true;
                self.turns.push_back(id);
            }
        }
    }

    /// Nothing is said about it. A greeting that is forgotten comes again.
    pub fn forget(&mut self, id: FlowId) {
        if let Some(mut flow) = self.flows.remove(&id) {
            if self.by_key.get(&flow.key) == Some(&id) {
                self.by_key.remove(&flow.key);
            }
            flow.over = true;
            flow.readable.notify_one();
            flow.writable.notify_one();
        }
    }

    /// All of them end: the device is gone, or may not any more.
    pub fn end(&mut self) {
        let all: Vec<_> = self.flows.keys().copied().collect();
        for id in all {
            self.forget(id);
        }
        self.ready.clear();
        self.ready_bytes = 0;
    }

    pub fn another_way(&mut self, now: Time) {
        let all: Vec<_> = self.flows.keys().copied().collect();
        for id in all {
            if let Some(tcp) = self.flows.get_mut(&id).and_then(|f| f.tcp.as_mut()) {
                tcp.another_way(now);
            }
            self.touched(id);
        }
    }

    /// Something may have to be sent now.
    pub fn waits(&self) -> bool {
        !self.turns.is_empty() || !self.ready.is_empty()
    }

    /// When a timer is due.
    pub fn wakes(&self) -> Option<Time> {
        self.timers.peek().map(|Reverse((at, _))| *at)
    }

    pub fn tick(&mut self, now: Time) {
        while let Some(Reverse((at, id))) = self.timers.peek().copied() {
            if at > now {
                break;
            }
            self.timers.pop();
            if let Some(flow) = self.flows.get_mut(&id) {
                if flow.wakes_at == Some(at) {
                    flow.wakes_at = None;
                    self.touched(id);
                }
            }
        }
    }

    /// The next packet for the device: how many bytes of `out` it has.
    pub fn next(&mut self, now: Time, out: &mut [u8]) -> Option<usize> {
        if let Some(packet) = self.ready.pop_front() {
            let n = packet.len();
            out[..n].copy_from_slice(&packet);
            self.ready_bytes -= n;
            if self.spare.len() < 64 {
                self.spare.push(packet);
            }
            return Some(n);
        }
        while let Some(&id) = self.turns.front() {
            let Some(flow) = self.flows.get_mut(&id) else {
                self.turns.pop_front();
                continue;
            };
            if self.sent_in_turn >= TURN {
                self.sent_in_turn = 0;
                self.turns.rotate_left(1);
                continue;
            }
            let Some(tcp) = &mut flow.tcp else {
                flow.waits = false;
                self.turns.pop_front();
                continue;
            };
            tcp.tick(now);
            if let Some((segment, data)) = tcp.next(now) {
                self.sent_in_turn += 1;
                let to = SocketAddrV4::new(DEVICE, flow.key.0);
                let n = packet::write_tcp(out, flow.key.1, to, &segment, data);
                return Some(n);
            }
            // It has nothing more for now.
            self.sent_in_turn = 0;
            self.turns.pop_front();
            flow.waits = false;
            flow.tell();
            let tcp = flow.tcp.as_mut().expect("it has just sent");
            if tcp.may_go(now) {
                self.forget(id);
            } else if let Some(at) = tcp.wakes(now) {
                let at = at.max(now + 1);
                if flow.wakes_at.is_none_or(|before| at < before) {
                    flow.wakes_at = Some(at);
                    self.timers.push(Reverse((at, id)));
                }
            }
        }
        None
    }
}

#[cfg(test)]
mod tests;
