//! One TCP connection of a device, ended in this program (RFC 9293). No socket and no clock is in here: whoever uses
//! it hands in segments and the time, and takes segments out.
//!
//! Why our own: the device's packets come out of the tunnel here, and only an administrator could give them to the
//! system. smoltcp, the library for this in Rust, does not send selectively what was lost (its README: "Selective
//! acknowledgements are not implemented"), and on the way to a phone something is always lost. So what is needed
//! for the one end that never calls itself is here, with
//! - selective acknowledgements in both directions (RFC 2018),
//! - what is lost found by time and not by counting (RACK and the tail loss probe, RFC 8985), because packets overtake
//!   each other when the direct way opens,
//! - windows that grow with the line (RFC 7323, without its timestamps: 12 bytes in each packet for nothing here),
//! - a rate instead of a window that shrinks with each loss (`bbr.rs`).
//!
//! Not checked is the sum over a segment: WireGuard has just proved every byte of it.

use std::collections::VecDeque;

use crate::bbr::{Bbr, Sample};
use crate::buffer::Buffer;

/// Microseconds since some moment.
pub type Time = u64;

pub const FIN: u8 = 0x01;
pub const SYN: u8 = 0x02;
pub const RST: u8 = 0x04;
pub const PSH: u8 = 0x08;
pub const ACK: u8 = 0x10;

/// The least and the most bytes that wait here for the device. In between it is three times what is good for the line:
/// one part is on the way, one waits behind a gap until what was lost has come again, one is next.
pub const OUT_LEAST: usize = 64 << 10;
pub const MOST: usize = 4 << 20;
/// The window that a device begins with. It grows to `MOST`.
const LEAST: usize = 256 << 10;
/// Our window counts in units of 256 bytes.
const SCALE: u8 = 8;
const MIN_RTO: Time = 200_000;
/// Longer waits help nobody: a phone comes back out of a tunnel and wants to go on at once.
const MAX_RTO: Time = 8_000_000;
/// After so many without any answer it is over: that is ten minutes.
const GIVES_UP: u32 = 80;
/// How long an acknowledgement waits for data to go with.
const ACK_WAITS: Time = 20_000;
/// How long the other end may let one wait.
const THEIR_ACK_WAITS: Time = 40_000;
/// How long a connection that is over still answers.
const LINGER: Time = 5_000_000;

pub type Ranges = [(u32, u32); 4];

/// The header of a segment that has come or that goes out.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Segment {
    pub seq: u32,
    pub ack: u32,
    pub flags: u8,
    /// As it stands in the packet: not scaled.
    pub window: u16,
    pub mss: Option<u16>,
    pub scale: Option<u8>,
    pub sack_ok: bool,
    pub sacks: Ranges,
    pub sack_count: usize,
}

impl Segment {
    pub fn has(&self, flag: u8) -> bool {
        self.flags & flag != 0
    }
}

/// A header and its data, in two pieces.
pub type Out<'a> = (Segment, (&'a [u8], &'a [u8]));

/// A piece that is on the way.
#[derive(Debug, Clone, Copy)]
struct Piece {
    /// Place in the stream; the FIN has one of its own behind the last byte.
    start: u64,
    end: u64,
    sent: Time,
    /// For the rate: what had arrived when this was sent, when that was, and when the first of those was sent that
    /// were on the way then.
    delivered: u64,
    delivered_at: Time,
    first_sent: Time,
    app_limited: bool,
    again: bool,
    arrived: bool,
    lost: bool,
}

/// What the connection wants to be woken for.
#[derive(Debug, Default, Clone, Copy, PartialEq, Eq)]
pub struct News {
    /// There is something to read, or the other end has finished.
    pub readable: bool,
    /// There is room to write.
    pub writable: bool,
    /// It is over; nothing of it comes or goes any more.
    pub over: bool,
}

pub struct Tcp {
    // What we send. Places count from the first byte: place 0 has the number `our_start + 1`.
    our_start: u32,
    out: Buffer,
    /// The first place that is not acknowledged; `out` begins there.
    una: u64,
    nxt: u64,
    /// Up to this place the other end takes data.
    may: u64,
    their_scale: u8,
    mss: usize,
    sack_ok: bool,
    finished: bool,
    open: bool,
    pieces: VecDeque<Piece>,
    on_the_way: u64,
    lost_pieces: usize,
    arrived_pieces: usize,
    // The rate.
    bbr: Bbr,
    delivered: u64,
    delivered_at: Time,
    first_sent: Time,
    app_limited: u64,
    credit: f64,
    credit_at: Time,
    // How long the way is, and what is lost.
    srtt: Option<Time>,
    rttvar: Time,
    min_rtt: Time,
    newest_sent: Time,
    newest_end: u64,
    newest_took: Time,
    highest_arrived: u64,
    overtaking: bool,
    /// How many quarters of a round a packet may be late. Grows when something counted as lost and was not.
    patience: u64,
    recover_to: Option<u64>,
    backoff: u32,
    probe_sent: bool,
    silent: bool,
    // What we receive.
    their_start: u32,
    inn: Buffer,
    got: u64,
    /// What came early, behind a gap.
    early: Vec<(u64, u64)>,
    their_end: Option<u64>,
    /// Up to this place the other end may send; it never goes back.
    edge: u64,
    window: usize,
    /// At most so much waits here in each direction.
    pub most: usize,
    window_since: (Time, u64),
    ack_now: bool,
    ack_at: Option<Time>,
    unacked: usize,
    /// One acknowledgement for each segment behind a gap, as it was at that moment (RFC 5681, 4.2). Many segments come
    /// together, and the other end counts these before it sends again what was lost.
    gaps: VecDeque<Segment>,
    /// Ask whether their window is still closed.
    ask: bool,
    // Timers.
    syn_sent: Time,
    syn_tries: u32,
    syn_wait: Time,
    lost_at: Option<Time>,
    timer: Option<(Time, Timer)>,
    over: Option<Over>,
    ended_at: Option<Time>,
    news: News,
}

/// More of them than any sender counts.
const MOST_GAPS: usize = 64;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Timer {
    /// The last piece may be lost: ask.
    Probe,
    /// All that is on the way counts as lost.
    Silence,
    /// The window of the other end is closed: ask whether it still is.
    Closed,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Over {
    /// We say so.
    Tell,
    Told,
}

impl Tcp {
    /// The answer to the first segment of a device. `mss` is the most that one packet of the tunnel holds for us, `start`
    /// a number that nobody can guess.
    /// `rtt` is how long the tunnel takes there and back, if that is known: then a lost greeting is not missed for long.
    /// `most` is between [`OUT_LEAST`] and [`MOST`].
    pub fn answer(
        now: Time,
        first: &Segment,
        mss: usize,
        start: u32,
        rtt: Option<Time>,
        most: usize,
    ) -> Self {
        let theirs = first.mss.unwrap_or(536).max(64) as usize;
        let mss = mss.min(theirs);
        let scaled = first.scale.is_some();
        let window = if scaled { LEAST.min(most) } else { 65535 };
        Self {
            our_start: start,
            out: Buffer::default(),
            una: 0,
            nxt: 0,
            may: first.window as u64,
            their_scale: first.scale.unwrap_or(0).min(14),
            mss,
            sack_ok: first.sack_ok,
            finished: false,
            open: false,
            pieces: VecDeque::new(),
            on_the_way: 0,
            lost_pieces: 0,
            arrived_pieces: 0,
            bbr: Bbr::new(mss as u64, now),
            delivered: 0,
            delivered_at: now,
            first_sent: now,
            app_limited: 0,
            credit: 0.0,
            credit_at: now,
            srtt: None,
            rttvar: 0,
            min_rtt: Time::MAX,
            newest_sent: 0,
            newest_end: 0,
            newest_took: 0,
            highest_arrived: 0,
            overtaking: false,
            patience: 1,
            recover_to: None,
            backoff: 0,
            probe_sent: false,
            silent: false,
            their_start: first.seq,
            inn: Buffer::default(),
            got: 0,
            early: Vec::new(),
            their_end: None,
            edge: window as u64,
            window,
            most,
            window_since: (now, 0),
            ack_now: true,
            ack_at: None,
            gaps: VecDeque::new(),
            unacked: 0,
            ask: false,
            syn_sent: 0,
            syn_tries: 0,
            syn_wait: rtt.map_or(1_000_000, |rtt| (3 * rtt).clamp(MIN_RTO, 1_000_000)),
            lost_at: None,
            timer: None,
            over: None,
            ended_at: None,
            news: News::default(),
        }
    }

    // ---- For the socket of the system ----

    /// What has changed since the last question.
    pub fn news(&mut self) -> News {
        std::mem::take(&mut self.news)
    }

    /// Room for what goes to the device: at most as much as is good for this line.
    pub fn room(&mut self) -> &mut [u8] {
        let most = self.may_wait().saturating_sub(self.out.len());
        if self.finished || self.over.is_some() {
            return &mut [];
        }
        self.out.free(most)
    }

    fn may_wait(&self) -> usize {
        ((3 * self.bbr.window()) as usize).clamp(OUT_LEAST, self.most)
    }

    pub fn written(&mut self, count: usize) {
        self.out.filled(count);
    }

    /// Nothing more goes to the device.
    pub fn finish(&mut self) {
        self.finished = true;
    }

    /// What the device has sent, in two pieces.
    pub fn waiting(&self) -> (&[u8], &[u8]) {
        self.inn.get(0, self.inn.len())
    }

    pub fn taken(&mut self, count: usize, now: Time) {
        self.inn.drop_first(count);
        if self.inn.is_empty() && self.early.is_empty() {
            self.inn.rest();
        }
        // Does the device fill half of the window in one round? Then the window is too small for the line.
        let (since, from) = self.window_since;
        let round = self.srtt.unwrap_or(100_000);
        let time = now.saturating_sub(since);
        if time >= round {
            let in_a_round = (self.got - from) as f64 * round as f64 / time as f64;
            if self.scaled() && in_a_round * 2.0 >= self.window as f64 && self.window < self.most {
                self.window = (2 * self.window).min(self.most);
            }
            self.window_since = (now, self.got);
        }
        // Say it when that opens the window by a good piece.
        let edge = self.read_at() + self.window as u64;
        if edge.saturating_sub(self.edge) >= (self.window / 4) as u64 {
            self.ack_now = true;
        }
    }

    fn scaled(&self) -> bool {
        self.window != 65535
    }

    /// The device has said that nothing more comes, and all of it has been taken.
    pub fn read_all(&self) -> bool {
        self.their_end == Some(self.got) && self.inn.is_empty()
    }

    /// Both ends have finished and know it of each other.
    pub fn ended(&self) -> bool {
        self.their_end == Some(self.got) && self.finished && self.una == self.last_place()
    }

    /// End it at once, and tell the device.
    pub fn abort(&mut self) {
        if self.over.is_none() {
            self.over = Some(Over::Tell);
            self.news.over = true;
        }
    }

    pub fn is_over(&self) -> bool {
        self.over == Some(Over::Told)
    }

    /// Another way has opened or the only one has come back: do not wait for a timer that has grown long.
    pub fn another_way(&mut self, now: Time) {
        self.bbr.another_way(now);
        self.min_rtt = Time::MAX;
        // It may be much longer, and that is no loss.
        self.rttvar = self.rttvar.max(100_000);
        if self.backoff > 0 {
            self.backoff = 0;
            self.silence(now);
        }
    }

    // ---- Places and numbers ----

    fn read_at(&self) -> u64 {
        self.got - self.inn.len() as u64
    }

    fn last_place(&self) -> u64 {
        self.una + self.out.len() as u64 + u64::from(self.finished && !self.fin_acked())
    }

    fn fin_acked(&self) -> bool {
        self.ended_at.is_some()
    }

    fn number(&self, place: u64) -> u32 {
        self.our_start.wrapping_add(1).wrapping_add(place as u32)
    }

    /// The place of a number of ours that has come back.
    fn place(&self, number: u32) -> i64 {
        let distance = number.wrapping_sub(self.number(self.una)) as i32;
        self.una as i64 + i64::from(distance)
    }

    fn their_place(&self, number: u32) -> i64 {
        let next = self
            .their_start
            .wrapping_add(1)
            .wrapping_add(self.got as u32);
        self.got as i64 + i64::from(number.wrapping_sub(next) as i32)
    }

    // ---- A segment has come ----

    pub fn came(&mut self, now: Time, s: &Segment, data: &[u8]) {
        if self.over.is_some() {
            return;
        }
        let start = self.their_place(s.seq);
        if s.has(RST) {
            // Only the exact place ends it (RFC 5961); another one is asked about. A FIN has a place too.
            let place = self.got + u64::from(self.their_end == Some(self.got));
            if start == place as i64 || start == self.got as i64 {
                self.over = Some(Over::Told);
                self.news.over = true;
            } else {
                self.ack_now = true;
            }
            return;
        }
        if s.has(SYN) {
            // The first segment again: our answer was lost. Later it means nothing.
            if !self.open && s.seq == self.their_start {
                self.syn_sent = 0;
            }
            self.ack_now = true;
            return;
        }
        if !s.has(ACK) {
            return;
        }
        let ack = self.place(s.ack);
        if ack > self.nxt as i64 || (!self.open && ack < 0) {
            self.ack_now = true;
            return;
        }
        if !self.open {
            self.open = true;
            self.timer = None;
            if self.syn_tries == 1 {
                self.measured(now.saturating_sub(self.syn_sent));
                self.bbr
                    .first_rtt(now, now.saturating_sub(self.syn_sent).max(1));
            }
            self.window_since = (now, 0);
            self.news.writable = true;
        }
        if ack >= self.una as i64 {
            self.may = self
                .may
                .max(ack as u64 + (u64::from(s.window) << self.their_scale));
            self.acknowledged(now, ack as u64, s);
        }
        self.take(now, start, data, s.has(FIN));
    }

    fn take(&mut self, now: Time, start: i64, data: &[u8], fin: bool) {
        if data.is_empty() && !fin {
            // An acknowledgement alone; one from before the window is a question whether we are there.
            if start < self.got as i64 {
                self.ack_now = true;
            }
            return;
        }
        let end = start + data.len() as i64;
        if fin && self.their_end.is_none() && end >= self.got as i64 {
            self.their_end = Some(end as u64);
        }
        // What is new of it, and inside of the window.
        let from = start.max(self.got as i64);
        let to = end.min(self.edge as i64);
        let new = if from < to {
            &data[(from - start) as usize..(to - start) as usize]
        } else {
            &[]
        };
        if new.is_empty() {
            self.ack_now = true;
            self.end_reached();
            return;
        }
        let (from, to) = (from as u64, to as u64);
        self.inn.put((from - self.read_at()) as usize, new);
        if from == self.got {
            let mut reached = to;
            let before = self.early.len();
            self.early.retain(|&(a, b)| {
                let joins = a <= reached;
                if joins {
                    reached = reached.max(b);
                }
                !joins
            });
            self.inn.filled((reached - self.got) as usize);
            self.got = reached;
            self.news.readable = true;
            self.unacked += new.len();
            if before > 0 || self.unacked >= 2 * self.mss {
                self.ack_now = true;
            } else if self.ack_at.is_none() {
                self.ack_at = Some(now + ACK_WAITS);
            }
        } else {
            self.early_piece(from, to);
            if self.gaps.len() == MOST_GAPS {
                self.gaps.pop_front();
            }
            let answer = self.header(self.nxt);
            self.gaps.push_back(answer);
        }
        self.end_reached();
    }

    fn end_reached(&mut self) {
        if self.their_end == Some(self.got) {
            self.news.readable = true;
            self.ack_now = true;
        }
    }

    /// Joins the piece with those that it touches. The newest stands first: the other end is told of it first.
    fn early_piece(&mut self, mut from: u64, mut to: u64) {
        let mut at = 0;
        while at < self.early.len() {
            let (a, b) = self.early[at];
            if a <= to && from <= b {
                from = from.min(a);
                to = to.max(b);
                self.early.remove(at);
            } else {
                at += 1;
            }
        }
        self.early.insert(0, (from, to));
    }

    // ---- What has arrived at the other end ----

    fn acknowledged(&mut self, now: Time, ack: u64, s: &Segment) {
        if self.pieces.is_empty() {
            self.settle(ack);
            if self.may > self.nxt && self.timer.is_some() {
                // The window was closed and is open again.
                self.timer = None;
                self.backoff = 0;
            }
            return;
        }
        let was_on_the_way = self.on_the_way;
        let mut sample = Sample::default();
        let mut newest: Option<Piece> = None;
        let mut rtt = None;
        let before = self.delivered;
        // All up to `ack`.
        while let Some(first) = self.pieces.front().copied() {
            if first.start >= ack {
                break;
            }
            if first.end > ack {
                // A part of it. The other end has cut it, and the rest is still on the way.
                let part = ack - first.start;
                let front = &mut self.pieces[0];
                front.start = ack;
                if !first.arrived {
                    self.delivered += part;
                    if !first.lost {
                        self.on_the_way -= part;
                    }
                }
                break;
            }
            self.pieces.pop_front();
            if first.lost {
                self.lost_pieces -= 1;
            }
            if first.arrived {
                self.arrived_pieces -= 1;
            } else {
                self.arrived(now, &first, &mut newest, &mut rtt);
            }
        }
        if self.sack_ok {
            for &(a, b) in &s.sacks[..s.sack_count.min(4)] {
                let (a, b) = (self.place(a), self.place(b));
                if a >= ack as i64 && a < b && b <= self.nxt as i64 {
                    self.arrived_early(now, a as u64, b as u64, &mut newest, &mut rtt);
                }
            }
        }
        let progress = ack > self.una;
        self.settle(ack);
        sample.acked = self.delivered - before;
        sample.was_on_the_way = was_on_the_way;
        if sample.acked > 0 {
            self.delivered_at = now;
            if self.silent {
                self.silent = false;
                self.bbr.back();
            }
        }
        if progress {
            self.backoff = 0;
            self.probe_sent = false;
        }
        if let Some(rtt) = rtt {
            self.measured(rtt);
            sample.rtt = Some(rtt);
        }
        if let Some(p) = newest {
            // The rate of draft-cheng-iccrg-delivery-rate-estimation: the longer of the two times counts.
            let sending = p.sent.saturating_sub(p.first_sent);
            let arriving = now.saturating_sub(p.delivered_at);
            let time = sending.max(arriving);
            if time > 0 && time >= self.min_rtt.min(1_000_000) {
                let bytes = self.delivered - p.delivered;
                sample.rate = Some(bytes as f64 * 1e6 / time as f64);
            }
            sample.app_limited = p.app_limited;
            sample.before = p.delivered;
            self.first_sent = p.sent;
        }
        sample.lost = self.find_lost(now);
        if self.recover_to.is_some_and(|to| self.una >= to) {
            self.recover_to = None;
        }
        if self.delivered > self.app_limited {
            self.app_limited = 0;
        }
        if sample.acked > 0 || sample.lost > 0 {
            self.bbr
                .acked(now, &sample, self.on_the_way, self.delivered);
        }
        if progress || sample.acked > 0 {
            self.set_timer(now);
        }
        if progress && self.out.len() < self.may_wait() {
            self.news.writable = true;
        }
    }

    /// Everything before `ack` is done with.
    fn settle(&mut self, ack: u64) {
        let end = self.una + self.out.len() as u64;
        self.out.drop_first((ack.min(end) - self.una) as usize);
        if ack > end {
            self.ended_at = Some(0);
        }
        self.una = ack;
        if self.pieces.is_empty() {
            self.lost_at = None;
        }
    }

    fn arrived(
        &mut self,
        now: Time,
        p: &Piece,
        newest: &mut Option<Piece>,
        rtt: &mut Option<Time>,
    ) {
        let length = p.end - p.start;
        self.delivered += length;
        if !p.lost {
            self.on_the_way -= length;
        }
        if !p.again {
            if p.end < self.highest_arrived {
                self.overtaking = true;
            }
            let took = now.saturating_sub(p.sent);
            *rtt = Some(rtt.map_or(took, |r| r.min(took)));
        } else if now.saturating_sub(p.sent) < self.min_rtt.min(1_000_000) {
            // It was the first one that has arrived, not this one: too quick. So it was late and not lost.
            self.overtaking = true;
            self.patience = (self.patience + 1).min(8);
            return;
        }
        self.highest_arrived = self.highest_arrived.max(p.end);
        if (p.sent, p.end) > (self.newest_sent, self.newest_end) {
            (self.newest_sent, self.newest_end) = (p.sent, p.end);
            self.newest_took = now.saturating_sub(p.sent);
        }
        if newest.is_none_or(|n| (p.delivered, p.sent) >= (n.delivered, n.sent)) {
            *newest = Some(*p);
        }
    }

    fn arrived_early(
        &mut self,
        now: Time,
        from: u64,
        to: u64,
        newest: &mut Option<Piece>,
        rtt: &mut Option<Time>,
    ) {
        let first = self.pieces.partition_point(|p| p.start < from);
        for i in first..self.pieces.len() {
            let p = self.pieces[i];
            if p.end > to {
                break;
            }
            if p.arrived {
                continue;
            }
            self.pieces[i].arrived = true;
            self.arrived_pieces += 1;
            if p.lost {
                self.pieces[i].lost = false;
                self.lost_pieces -= 1;
            }
            self.arrived(now, &p, newest, rtt);
        }
    }

    /// RACK: lost is what was sent well before something that has arrived.
    fn find_lost(&mut self, now: Time) -> u64 {
        self.lost_at = None;
        if self.arrived_pieces == 0 && self.recover_to.is_none() {
            return 0;
        }
        let min_rtt = self.min_rtt.min(1_000_000);
        let waits = if !self.overtaking && (self.recover_to.is_some() || self.arrived_pieces >= 3) {
            0
        } else {
            (self.patience * min_rtt / 4).min(self.srtt.unwrap_or(min_rtt))
        };
        let mut lost = 0;
        let mut next: Option<Time> = None;
        for p in &mut self.pieces {
            if p.sent > self.newest_sent && !p.again {
                break; // so was all that comes behind it
            }
            if p.arrived || p.lost || (p.sent, p.end) >= (self.newest_sent, self.newest_end) {
                continue;
            }
            let over = p.sent + self.newest_took + waits;
            if over <= now {
                p.lost = true;
                self.lost_pieces += 1;
                self.on_the_way -= p.end - p.start;
                lost += p.end - p.start;
            } else {
                next = Some(next.map_or(over, |n| n.min(over)));
            }
        }
        self.lost_at = next;
        if lost > 0 && self.recover_to.is_none() {
            self.recover_to = Some(self.nxt);
        }
        lost
    }

    fn measured(&mut self, rtt: Time) {
        self.min_rtt = self.min_rtt.min(rtt.max(1));
        match self.srtt {
            None => {
                self.srtt = Some(rtt);
                self.rttvar = rtt / 2;
            }
            Some(s) => {
                self.rttvar = (3 * self.rttvar + s.abs_diff(rtt)) / 4;
                self.srtt = Some((7 * s + rtt) / 8);
            }
        }
    }

    fn rto(&self) -> Time {
        let rto = match self.srtt {
            None => 1_000_000,
            Some(s) => s + (4 * self.rttvar).max(MIN_RTO),
        };
        rto.saturating_mul(1 << self.backoff.min(10)).min(MAX_RTO)
    }

    fn set_timer(&mut self, now: Time) {
        self.timer = if !self.pieces.is_empty() {
            if self.probe_sent || self.recover_to.is_some() || self.backoff > 0 {
                Some((now + self.rto(), Timer::Silence))
            } else {
                let mut wait = 2 * self.srtt.unwrap_or(500_000);
                if self.pieces.len() == 1 {
                    wait += THEIR_ACK_WAITS;
                }
                Some((now + wait.clamp(10_000, self.rto()), Timer::Probe))
            }
        } else if self.may <= self.nxt && self.unsent() > 0 {
            Some((now + self.rto(), Timer::Closed))
        } else {
            None
        };
    }

    // ---- Time goes by ----

    /// When [`Tcp::tick`] or [`Tcp::next`] has something to do again.
    pub fn wakes(&self, now: Time) -> Option<Time> {
        if self.over.is_some() {
            return (self.over == Some(Over::Tell)).then_some(now);
        }
        if !self.open {
            return Some(self.syn_again());
        }
        let ack = if self.ack_now || self.ask || !self.gaps.is_empty() {
            Some(now)
        } else {
            self.ack_at
        };
        let paced = self.wants_to_send().then(|| self.paced_until(now));
        let lingers = self.ended_at.filter(|_| self.ended()).map(|at| at + LINGER);
        [ack, self.timer.map(|t| t.0), self.lost_at, paced, lingers]
            .into_iter()
            .flatten()
            .min()
    }

    fn syn_again(&self) -> Time {
        if self.syn_sent == 0 {
            return 0;
        }
        self.syn_sent + (self.syn_wait << self.syn_tries.min(5)) / 2
    }

    pub fn tick(&mut self, now: Time) {
        if self.over.is_some() || !self.open {
            return;
        }
        if self.ack_at.is_some_and(|at| at <= now) {
            self.ack_now = true;
        }
        if self.lost_at.is_some_and(|at| at <= now) {
            let lost = self.find_lost(now);
            if lost > 0 {
                let sample = Sample {
                    lost,
                    ..Default::default()
                };
                self.bbr
                    .acked(now, &sample, self.on_the_way, self.delivered);
                self.set_timer(now);
            }
        }
        let Some((at, kind)) = self.timer else { return };
        if at > now {
            return;
        }
        match kind {
            Timer::Probe => {
                // The last piece again, if there is nothing new: the answer shows what is missing.
                self.probe_sent = true;
                if self.new_piece().is_none() || self.on_the_way >= self.bbr.window() {
                    if let Some(last) = self.pieces.back_mut() {
                        if !last.lost && !last.arrived {
                            last.lost = true;
                            self.lost_pieces += 1;
                            self.on_the_way -= last.end - last.start;
                        }
                    }
                }
                self.credit = self.credit.max(self.mss as f64);
                self.set_timer(now);
            }
            Timer::Silence => {
                self.backoff += 1;
                if self.backoff > GIVES_UP {
                    self.over = Some(Over::Told);
                    self.news.over = true;
                    return;
                }
                self.silence(now);
            }
            Timer::Closed => {
                self.backoff += 1;
                self.ask = true;
                self.set_timer(now);
            }
        }
    }

    fn silence(&mut self, now: Time) {
        for p in &mut self.pieces {
            if !p.lost && !p.arrived {
                p.lost = true;
                self.lost_pieces += 1;
                self.on_the_way -= p.end - p.start;
            }
        }
        if !self.pieces.is_empty() {
            self.recover_to = Some(self.nxt);
            self.silent = true;
            self.bbr.silence();
        }
        self.credit = self.credit.max(self.mss as f64);
        self.set_timer(now);
    }

    // ---- What goes out ----

    fn unsent(&self) -> u64 {
        // The place of the FIN counts as well.
        (self.una + self.out.len() as u64 + u64::from(self.finished && !self.fin_acked()))
            .saturating_sub(self.nxt)
    }

    /// Where the next new piece ends. No crumbs while the window of the other end is nearly full.
    fn new_piece(&self) -> Option<u64> {
        let unsent = self.unsent();
        let room = self.may.saturating_sub(self.nxt);
        let length = unsent.min(room).min(self.mss as u64);
        let crumb = length < self.mss as u64 && length < unsent && self.on_the_way > 0;
        (length > 0 && !crumb).then_some(self.nxt + length)
    }

    fn wants_to_send(&self) -> bool {
        self.open
            && self.on_the_way < self.bbr.window()
            && (self.lost_pieces > 0 || self.new_piece().is_some())
    }

    fn paced_until(&self, now: Time) -> Time {
        let Some(rate) = self.bbr.pacing() else {
            return now;
        };
        if self.credit > 0.0 {
            return now;
        }
        // Half a piece of credit at least, so that packets go out together.
        let need = self.bbr.quantum() as f64 / 2.0 - self.credit;
        self.credit_at + (need * 1e6 / rate) as Time + 1
    }

    fn refill(&mut self, now: Time) {
        let most = 2.0 * self.bbr.quantum() as f64;
        if let Some(rate) = self.bbr.pacing() {
            let came = rate * now.saturating_sub(self.credit_at) as f64 / 1e6;
            self.credit = (self.credit + came).min(most);
        } else {
            self.credit = most;
        }
        self.credit_at = now;
    }

    /// The next segment to send, with its data, or nothing for now.
    pub fn next(&mut self, now: Time) -> Option<Out<'_>> {
        if self.over == Some(Over::Tell) {
            self.over = Some(Over::Told);
            let mut s = self.header(self.nxt);
            s.flags = RST | ACK;
            return Some((s, (&[], &[])));
        }
        if self.over.is_some() {
            return None;
        }
        if !self.open {
            if self.syn_again() > now {
                return None;
            }
            self.syn_sent = now.max(1);
            self.syn_tries += 1;
            if self.syn_tries > 8 {
                self.over = Some(Over::Told);
                self.news.over = true;
                return None;
            }
            self.ack_now = false;
            let s = Segment {
                seq: self.our_start,
                ack: self.their_start.wrapping_add(1),
                flags: SYN | ACK,
                window: self.edge.min(65535) as u16,
                mss: Some(self.mss as u16),
                scale: self.scaled().then_some(SCALE),
                sack_ok: self.sack_ok,
                ..Default::default()
            };
            return Some((s, (&[], &[])));
        }
        if let Some(answer) = self.gaps.pop_front() {
            return Some((answer, (&[], &[])));
        }
        if self.wants_to_send() {
            self.refill(now);
            if self.credit > 0.0 {
                if let Some((start, end)) = self.choose(now) {
                    return Some(self.piece(start, end));
                }
            }
        }
        if self.pieces.is_empty()
            && self.timer.is_none()
            && self.unsent() > 0
            && self.may <= self.nxt
        {
            self.set_timer(now);
        }
        if self.ask {
            // An acknowledgement for a byte from before has to be answered.
            self.ask = false;
            let mut s = self.header(self.nxt);
            s.seq = self.number(self.una).wrapping_sub(1);
            return Some((s, (&[], &[])));
        }
        if self.ack_now {
            return Some((self.header(self.nxt), (&[], &[])));
        }
        None
    }

    /// The first of what is lost, else something new.
    fn choose(&mut self, now: Time) -> Option<(u64, u64)> {
        if self.on_the_way == 0 {
            self.first_sent = now;
            self.delivered_at = now;
            if self.lost_pieces == 0 {
                self.bbr.after_a_rest(now);
            }
        }
        let app_limited = self.app_limited > 0;
        let (delivered, delivered_at, first_sent) =
            (self.delivered, self.delivered_at, self.first_sent);
        if self.lost_pieces > 0 {
            let p = self.pieces.iter_mut().find(|p| p.lost)?;
            p.lost = false;
            p.again = true;
            p.sent = now;
            p.delivered = delivered;
            p.delivered_at = delivered_at;
            p.first_sent = first_sent;
            p.app_limited = app_limited;
            let (start, end) = (p.start, p.end);
            self.lost_pieces -= 1;
            self.sent(now, end - start);
            return Some((start, end));
        }
        // The FIN goes along with the last bytes, if there is room for its place.
        let end = self.new_piece()?;
        let start = self.nxt;
        self.pieces.push_back(Piece {
            start,
            end,
            sent: now,
            delivered,
            delivered_at,
            first_sent,
            app_limited,
            again: false,
            arrived: false,
            lost: false,
        });
        self.nxt = end;
        self.sent(now, end - start);
        if self.unsent() == 0 && self.on_the_way < self.bbr.window() {
            self.app_limited = (self.delivered + self.on_the_way).max(1);
        }
        Some((start, end))
    }

    fn sent(&mut self, now: Time, length: u64) {
        self.on_the_way += length;
        self.credit -= length as f64;
        if !matches!(self.timer, Some((_, Timer::Probe | Timer::Silence))) {
            self.set_timer(now);
        }
    }

    fn piece(&mut self, start: u64, end: u64) -> Out<'_> {
        let data_end = self.una + self.out.len() as u64;
        let mut s = self.header(start);
        if end > data_end {
            s.flags |= FIN;
        }
        if end >= data_end {
            s.flags |= PSH;
        }
        let bytes = (end.min(data_end) - start) as usize;
        if s.sack_count > 0 && bytes + 4 + 8 * s.sack_count > self.mss {
            // No room for the ranges beside so much data: they go out alone after it.
            s.sack_count = 0;
            s.sacks = Ranges::default();
            self.ack_now = true;
        }
        let data = self.out.get((start - self.una) as usize, bytes);
        (s, data)
    }

    /// A header with all that we know: whoever gets it needs no other acknowledgement.
    fn header(&mut self, place: u64) -> Segment {
        self.edge = self.edge.max(self.read_at() + self.window as u64);
        let mut window = self.edge - self.got.min(self.edge);
        if self.scaled() {
            window >>= SCALE;
        }
        let fin = u64::from(self.their_end == Some(self.got));
        let their = |place: u64| self.their_start.wrapping_add(1).wrapping_add(place as u32);
        let mut s = Segment {
            seq: self.number(place),
            ack: their(self.got + fin),
            flags: ACK,
            window: window.min(65535) as u16,
            ..Default::default()
        };
        if self.sack_ok {
            for (to, &(a, b)) in s.sacks.iter_mut().zip(&self.early) {
                *to = (their(a), their(b));
                s.sack_count += 1;
            }
        }
        self.ack_now = false;
        self.ack_at = None;
        self.unacked = 0;
        s
    }

    #[cfg(test)]
    pub fn show(&self) -> String {
        format!(
            "una {} nxt {} out {} on the way {} lost {} arrived {} may {} srtt {:?} min {} patience {} limited {} backoff {} {}",
            self.una, self.nxt, self.out.len(), self.on_the_way, self.lost_pieces, self.arrived_pieces,
            self.may as i64 - self.nxt as i64, self.srtt, self.min_rtt, self.patience, self.app_limited, self.backoff, self.bbr.show()
        )
    }

    /// Keeps a finished connection for a while: the other end may not have heard our last word.
    pub fn may_go(&mut self, now: Time) -> bool {
        if self.is_over() {
            return true;
        }
        if !self.ended() {
            return false;
        }
        match self.ended_at {
            Some(0) | None => {
                self.ended_at = Some(now.max(1));
                false
            }
            Some(at) => now.saturating_sub(at) >= LINGER,
        }
    }
}
