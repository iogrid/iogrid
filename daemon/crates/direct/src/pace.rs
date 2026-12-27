//! How much a home has on its way at a time.
//!
//! The usual rule (Cubic) sends more until a packet is lost. On a line of a home that means two things: the queue in
//! its router is always full, so that the owner's own calls stutter and every small answer waits behind the
//! large one; and on Wi-Fi or a mobile network, which lose packets for other reasons, it almost stops.
//!
//! This one measures instead what the way carries and how long it is, as BBR does (draft-ietf-ccwg-bbr): the
//! rate at which bytes arrive is taken as that draft says in its section 4.5.2.2, and so are the end of the
//! start (4.3.1.2) and the look for the time of an empty way (4.3.4). It is smaller than BBR where that one takes
//! its share from others: it keeps one amount on its way that fills the line and leaves a queue of a few
//! milliseconds, and it gives way to what the owner sends himself.
//!
//! `quinn` has a BBR too, "experimental". It takes the shortest time between two answers for the speed of the
//! line, so its amount has no end: measured, it kept the router's queue as full as Cubic did.

use std::any::Any;
use std::collections::VecDeque;
use std::sync::Arc;
use std::time::{Duration, Instant};

use quinn::congestion::{Controller, ControllerFactory};
use quinn_proto::RttEstimator;

/// The gain until the speed of the way is known: it doubles the rate in each round.
const START: f64 = 2.0;
/// The queue that is left on the way, as a part of its time and at least. It is what finds out that the way has
/// become faster, and it holds the line busy when answers come in heaps.
const ROOM: f64 = 0.5;
const ROOM_MIN: Duration = Duration::from_millis(10);
/// For so many rounds the fastest rate counts.
const ROUNDS: u64 = 10;
/// How old the shortest time may be before it is looked for again, and how long that takes.
const LOOK_EVERY: Duration = Duration::from_secs(10);
const LOOK_FOR: Duration = Duration::from_millis(200);
/// Above this share of lost bytes in a round the queue is too short for the room, and half of it is left.
const LOST: f64 = 0.1;

/// Builds a [`Measured`] for each way.
#[derive(Default)]
pub(crate) struct Pace;

impl ControllerFactory for Pace {
    fn build(self: Arc<Self>, _: Instant, mtu: u16) -> Box<dyn Controller> {
        Box::new(Measured::new(mtu))
    }
}

/// What was so when some packets left.
#[derive(Clone, Copy, Debug)]
struct Sent {
    at: Instant,
    delivered: u64,
    delivered_at: Instant,
    first_sent: Instant,
}

/// The state of one way.
#[derive(Clone, Debug)]
struct Measured {
    mtu: u64,
    window: u64,
    sent: VecDeque<Sent>,

    /// All bytes that have arrived, when the last ones did, and when the packet left that told us.
    delivered: u64,
    delivered_at: Option<Instant>,
    first_sent: Option<Instant>,
    /// The packet that left last among those of the present answer, and the bytes of them all.
    newest: Option<Instant>,
    acked: u64,

    /// A round ends when a packet has arrived that left after its beginning.
    round: u64,
    round_ends: u64,
    round_acked: u64,
    round_lost: u64,
    /// The fastest rates in bytes per second with their rounds, each faster than those behind it.
    rates: VecDeque<(u64, f64)>,
    careful_until: u64,

    /// The start is over when the rate has not grown by a quarter in three rounds.
    started: bool,
    start_rate: f64,
    start_rounds: u8,

    shortest: Option<(Duration, Instant)>,
    look: Option<Look>,
}

/// A look for the shortest time: little is on its way, so that the queue is empty.
#[derive(Clone, Copy, Debug)]
struct Look {
    until: Option<Instant>,
    shortest: Duration,
}

impl Measured {
    fn new(mtu: u16) -> Self {
        let mut new = Self {
            mtu: mtu.into(),
            window: 0,
            sent: VecDeque::new(),
            delivered: 0,
            delivered_at: None,
            first_sent: None,
            newest: None,
            acked: 0,
            round: 0,
            round_ends: 0,
            round_acked: 0,
            round_lost: 0,
            rates: VecDeque::new(),
            careful_until: 0,
            started: false,
            start_rate: 0.0,
            start_rounds: 0,
            shortest: None,
            look: None,
        };
        new.window = new.initial_window();
        new
    }

    fn least(&self) -> u64 {
        4 * self.mtu
    }

    fn rate(&self) -> f64 {
        self.rates.front().map_or(0.0, |r| r.1)
    }

    fn arrived(&mut self, now: Instant, sent: Instant, bytes: u64) {
        self.delivered += bytes;
        self.delivered_at = Some(now);
        self.acked += bytes;
        self.round_acked += bytes;
        self.newest = self.newest.max(Some(sent));
    }

    /// The rate at which the bytes arrived that were on their way together with the newest packet. It is never
    /// more than the rate at which they left.
    fn sample(&mut self, now: Instant, only_little: bool) {
        let Some(newest) = self.newest.take() else {
            return;
        };
        self.took(now, now.saturating_duration_since(newest), only_little);
        let Ok(at) = self.sent.binary_search_by(|s| s.at.cmp(&newest)) else {
            return;
        };
        let sent = self.sent[at];
        self.sent.drain(..at);
        self.first_sent = Some(sent.at);
        if sent.delivered >= self.round_ends {
            self.round_is_over(only_little);
        }
        let time = (sent.at - sent.first_sent).max(now - sent.delivered_at);
        let shortest = self.shortest.map_or(Duration::ZERO, |s| s.0);
        if time.is_zero() || time < shortest {
            return;
        }
        let rate = (self.delivered - sent.delivered) as f64 / time.as_secs_f64();
        // Who has little to send does not learn how fast the way is, unless it is faster than thought.
        if only_little && rate < self.rate() {
            return;
        }
        self.rates
            .retain(|&(round, r)| r > rate && round + ROUNDS > self.round);
        self.rates.push_back((self.round, rate));
    }

    fn round_is_over(&mut self, only_little: bool) {
        self.round += 1;
        self.round_ends = self.delivered;
        let all = self.round_acked + self.round_lost;
        if all > 0 && self.round_lost as f64 > all as f64 * LOST {
            self.careful_until = self.round + ROUNDS;
            self.started = true;
        }
        (self.round_acked, self.round_lost) = (0, 0);
        if self.started || only_little {
            return;
        }
        if self.rate() >= self.start_rate * 1.25 {
            (self.start_rate, self.start_rounds) = (self.rate(), 0);
            return;
        }
        self.start_rounds += 1;
        self.started = self.start_rounds >= 3;
    }

    /// Learns how long the way is.
    fn took(&mut self, now: Instant, time: Duration, only_little: bool) {
        if let Some(look) = &mut self.look {
            look.shortest = look.shortest.min(time);
            if look.until.is_some_and(|until| now >= until) {
                self.shortest = Some((look.shortest, now));
                self.look = None;
            }
            return;
        }
        match self.shortest {
            Some((shortest, at)) if time > shortest => {
                if now.saturating_duration_since(at) < LOOK_EVERY {
                    return;
                }
                if only_little {
                    self.shortest = Some((time, now)); // there is no queue of ours
                    return;
                }
                self.look = Some(Look {
                    until: None,
                    shortest: time,
                });
            }
            _ => self.shortest = Some((time, now)),
        }
    }

    fn choose(&mut self, now: Instant, on_its_way: u64, acked: u64) {
        let Some((shortest, _)) = self.shortest else {
            return;
        };
        let rate = self.rate();
        let fills = rate * shortest.as_secs_f64();
        if let Some(look) = &mut self.look {
            self.window = ((fills / 2.0) as u64).max(4 * self.mtu);
            if look.until.is_none() && on_its_way <= self.window {
                look.until = Some(now + LOOK_FOR.max(shortest));
            }
            return;
        }
        let mut room = rate * shortest.mul_f64(ROOM).max(ROOM_MIN).as_secs_f64();
        if self.round < self.careful_until {
            room /= 2.0;
        }
        let gain = if self.started { 1.0 } else { START };
        let goal = (fills * gain + room) as u64;
        let goal = if self.started {
            goal
        } else {
            goal.max(self.window) // the start never sends less
        };
        self.window = goal.min(self.window + acked).max(self.least());
    }
}

impl Controller for Measured {
    fn on_sent(&mut self, now: Instant, _: u64, _: u64) {
        if self.sent.back().is_some_and(|s| s.at >= now) {
            return;
        }
        if self.sent.is_empty() {
            (self.first_sent, self.delivered_at) = (Some(now), Some(now));
        }
        self.sent.push_back(Sent {
            at: now,
            delivered: self.delivered,
            delivered_at: self.delivered_at.unwrap_or(now),
            first_sent: self.first_sent.unwrap_or(now),
        });
    }

    fn on_ack(&mut self, now: Instant, sent: Instant, bytes: u64, _: bool, _: &RttEstimator) {
        self.arrived(now, sent, bytes);
    }

    fn on_end_acks(&mut self, now: Instant, on_its_way: u64, only_little: bool, _: Option<u64>) {
        let acked = std::mem::take(&mut self.acked);
        if acked == 0 {
            return;
        }
        self.sample(now, only_little);
        self.choose(now, on_its_way, acked);
        if on_its_way == 0 {
            self.sent.clear();
        }
    }

    fn on_congestion_event(&mut self, _: Instant, _: Instant, nothing_arrives: bool, lost: u64) {
        self.round_lost += lost;
        if nothing_arrives {
            // The way is another one than before, or there is none.
            let fresh = Self::new(self.mtu as u16);
            *self = Self {
                window: self.least(),
                delivered: self.delivered,
                round: self.round,
                ..fresh
            };
        } else if lost == 0 {
            self.careful_until = self.round + ROUNDS; // a router says that its queue is long
        }
    }

    fn on_mtu_update(&mut self, mtu: u16) {
        self.mtu = mtu.into();
        self.window = self.window.max(self.least());
    }

    fn window(&self) -> u64 {
        self.window
    }

    fn clone_box(&self) -> Box<dyn Controller> {
        Box::new(self.clone())
    }

    /// RFC 9002, section 7.2.
    fn initial_window(&self) -> u64 {
        (10 * self.mtu).min(14720.max(2 * self.mtu))
    }

    fn into_any(self: Box<Self>) -> Box<dyn Any> {
        self
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const PACKET: u64 = 1200;

    /// A line with a speed, a time and a queue that has an end. Each packet is answered.
    struct Line {
        speed: f64, // bytes per second
        time: Duration,
        queue: Duration,
        /// One packet of so many is lost on the way, 0 is none.
        loses: u64,
    }

    /// Sends for so long. Gives the share of the line that was used and the longest queue, after the start.
    fn send(line: &Line, for_seconds: u64, other: f64) -> (f64, Duration) {
        let mut c = Measured::new(PACKET as u16);
        let began = Instant::now();
        let end = began + Duration::from_secs(for_seconds);
        let (mut now, mut free, mut n) = (began, began, 0u64);
        // When the answer comes, when it left, and whether it is lost.
        let mut way: VecDeque<(Instant, Instant, bool)> = VecDeque::new();
        let (mut arrived, mut longest) = (0u64, Duration::ZERO);
        while now < end {
            let step = Duration::from_micros(100);
            now += step;
            let mut lost = 0;
            let mut any = false;
            while way.front().is_some_and(|w| w.0 <= now) {
                let (_, left, is_lost) = way.pop_front().unwrap();
                if is_lost {
                    lost += PACKET;
                } else {
                    c.arrived(now, left, PACKET);
                    arrived += PACKET;
                    any = true;
                }
            }
            if any {
                c.on_end_acks(now, way.len() as u64 * PACKET, false, None);
            }
            if lost > 0 {
                c.on_congestion_event(now, now, false, lost);
            }
            if now.duration_since(began) > Duration::from_secs(2) {
                longest = longest.max(free.saturating_duration_since(now));
            }
            // What somebody else sends over the same line.
            free = free.max(now) + step.mul_f64(other);
            let mut most = 20; // the pacer lets no more go at once
            while (way.len() as u64) * PACKET < c.window() && most > 0 {
                most -= 1;
                n += 1;
                let waits = free.saturating_duration_since(now);
                let dropped = waits > line.queue || (line.loses > 0 && n % line.loses == 0);
                if waits <= line.queue {
                    free = free.max(now) + Duration::from_secs_f64(PACKET as f64 / line.speed);
                }
                way.push_back((free.max(now) + line.time, now, dropped));
                c.on_sent(now, PACKET, n);
            }
        }
        let share = arrived as f64 / (line.speed * for_seconds as f64);
        (share, longest)
    }

    #[test]
    fn it_fills_the_line_and_not_the_queue() {
        for (speed, time, loses) in [
            (5e6, 21, 0),
            (5e6, 21, 50),
            (5e6, 21, 20),
            (5e5, 80, 20),
            (5e7, 2, 0),
        ] {
            let line = Line {
                speed,
                time: Duration::from_millis(time),
                queue: Duration::from_millis(200),
                loses,
            };
            let (share, longest) = send(&line, 25, 0.0);
            let most = line.time.mul_f64(ROOM).max(ROOM_MIN) + Duration::from_millis(8);
            assert!(share > 0.85, "{speed} {time} {loses}: {share}");
            assert!(longest < most, "{speed} {time} {loses}: {longest:?}");
        }
    }

    #[test]
    fn a_line_with_a_short_queue_is_used_as_well() {
        let line = Line {
            speed: 5e6,
            time: Duration::from_millis(40),
            queue: Duration::from_millis(4),
            loses: 0,
        };
        let (share, _) = send(&line, 25, 0.0);
        assert!(share > 0.75, "{share}");
    }

    #[test]
    fn it_leaves_the_line_to_somebody_else() {
        let line = Line {
            speed: 5e6,
            time: Duration::from_millis(21),
            queue: Duration::from_millis(200),
            loses: 0,
        };
        let (share, longest) = send(&line, 25, 0.6);
        assert!(share > 0.3 && share < 0.42, "{share}");
        assert!(longest < Duration::from_millis(60), "{longest:?}");
    }

    #[test]
    fn nothing_arrives() {
        let mut c = Measured::new(1200);
        c.window = 1 << 20;
        c.on_congestion_event(Instant::now(), Instant::now(), true, 1200);
        assert_eq!(c.window(), 4800);
        c.on_mtu_update(1452);
        assert_eq!(c.window(), 5808);
    }
}
