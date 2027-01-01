//! Guests go slower while the home itself needs its line (docs/adr/0033-a-home-is-a-place-of-the-vpn.md, point 6): less
//! than best effort, in the manner of LEDBAT (RFC 6817).
//!
//! What a line cannot take waits in the router, and then a small question of ours comes back later than on a quiet line.
//! So everybody in the home counts, not only who sits at this computer. While no guest sends anything, nothing is asked.

use std::collections::VecDeque;

use crate::stun::Id;
use crate::tcp::Time;

const MS: Time = 1000;
const S: Time = 1000 * MS;
const EVERY: Time = 500 * MS;
/// Guests are here, so long after their last packet.
const HERE: Time = 3 * S;
/// So much longer than on a quiet line an answer may take. Nobody who is on the phone notices it.
const LATER: Time = 30 * MS;
/// An answer that is not there by then was lost, or waits behind a great deal.
const LOST: Time = S;
/// What a quiet line is, is seen anew after so long: the way through the internet changes, too.
const PERIOD: Time = 1800 * S;
const LESS: f64 = 0.7;
const MORE: f64 = 0.1;
/// Slower than this nothing comes to an end, and it is little for any line: 128 kbit/s.
const LEAST: f64 = 16_000.0;
/// As long as nothing is known about the line, a part of what the owner allows. It stays at that where no question is
/// ever answered.
const UNKNOWN: f64 = 0.25;

struct Asked {
    id: Id,
    at: Time,
    lost: bool,
}

pub struct GivesWay {
    /// What the owner allows, and what is taken of it: bytes a second.
    most: f64,
    rate: f64,
    here_until: Time,
    asked: VecDeque<Asked>,
    ask_at: Time,
    /// The shortest time there and back in this period, and in the one before.
    quiet: [Time; 2],
    period_ends: Time,
    /// The last time there and back. One that is late alone says nothing.
    last: Time,
    slower_at: Time,
    answers: bool,
    /// The bytes of guests at the last step, and when that was.
    step: (u64, Time),
}

impl Default for GivesWay {
    fn default() -> Self {
        Self {
            most: LEAST,
            rate: LEAST,
            here_until: 0,
            asked: VecDeque::new(),
            ask_at: 0,
            quiet: [Time::MAX; 2],
            period_ends: 0,
            last: 0,
            slower_at: 0,
            answers: false,
            step: (0, 0),
        }
    }
}

impl GivesWay {
    /// The owner allows so much.
    pub fn most(&mut self, bytes_a_second: u64) {
        let most = (bytes_a_second as f64).max(1.0);
        if most != self.most {
            self.most = most;
            self.rate = self.start();
        }
    }

    fn start(&self) -> f64 {
        (self.most * UNKNOWN).clamp(self.least(), self.most)
    }

    fn least(&self) -> f64 {
        LEAST.min(self.most)
    }

    /// Bytes a second for all guests together.
    pub fn rate(&self) -> u64 {
        self.rate as u64
    }

    /// The home is in another network, or its line is another one: nothing is known.
    pub fn moved(&mut self) {
        let Self { most, rate, .. } = *self;
        *self = Self {
            most,
            rate: rate.min(self.start()),
            here_until: self.here_until,
            ask_at: self.ask_at,
            ..Self::default()
        };
    }

    /// Something of a guest goes by.
    pub fn guests_are_here(&mut self, now: Time) {
        self.here_until = now + HERE;
    }

    /// When it wants to ask again.
    pub fn wakes(&self, now: Time) -> Option<Time> {
        (now < self.here_until).then_some(self.ask_at)
    }

    /// The number of the next question, when it is time for one.
    pub fn asks(&mut self, now: Time) -> Option<Id> {
        if now >= self.here_until || now < self.ask_at {
            return None;
        }
        self.ask_at = now + EVERY;
        self.look_for_lost(now);
        let id: Id = rand::random();
        let (at, lost) = (now, false);
        self.asked.push_back(Asked { id, at, lost });
        Some(id)
    }

    fn look_for_lost(&mut self, now: Time) {
        self.asked.retain(|a| now < a.at + 10 * LOST);
        let mut newest = None;
        for asked in &mut self.asked {
            if !asked.lost && now >= asked.at + LOST {
                asked.lost = true;
                newest = Some(asked.at);
            }
        }
        // A line that is full for a long time looks like one on which nobody answers any more. It is taken for the first.
        if let Some(at) = newest.filter(|_| self.answers) {
            self.slower(now, at);
        }
    }

    /// The answer to one of its questions has come; `bytes`: what guests have moved up to now. False: it was not its
    /// question.
    pub fn answered(&mut self, now: Time, id: &Id, bytes: u64) -> bool {
        let Some(i) = self.asked.iter().position(|a| a.id == *id) else {
            return false;
        };
        let asked = self.asked.remove(i).expect("it was just found");
        let took = now.saturating_sub(asked.at).max(1);
        if now >= self.period_ends {
            self.period_ends = now + PERIOD;
            self.quiet = [took, self.quiet[0]];
        }
        self.quiet[0] = self.quiet[0].min(took);
        let first = !std::mem::replace(&mut self.answers, true);
        let before = std::mem::replace(&mut self.last, took);
        let late = took.min(before) - self.quiet[0].min(self.quiet[1]).min(before);
        let (bytes_before, at) = std::mem::replace(&mut self.step, (bytes, now));
        if first {
            return true;
        }
        if late > LATER {
            self.slower(now, asked.at);
        } else {
            // Who has not used what there is does not know whether the line would take more.
            let time = now.saturating_sub(at).clamp(1, 2 * EVERY) as f64 / S as f64;
            let used = bytes.saturating_sub(bytes_before) as f64 / time;
            if used > self.rate / 2.0 {
                let room = 1.0 - late as f64 / LATER as f64;
                self.rate = (self.rate * (1.0 + MORE * room)).min(self.most);
            }
        }
        true
    }

    /// Once for each time that the line was seen to be full: a question from before the last step says nothing new.
    fn slower(&mut self, now: Time, asked_at: Time) {
        if asked_at >= self.slower_at {
            self.slower_at = now;
            self.rate = (self.rate * LESS).max(self.least());
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A line with a router in which half a second of it can wait.
    struct Line {
        takes: f64,
        waits: f64,
        bytes: u64,
        now: Time,
        gives_way: GivesWay,
        on_the_way: Vec<(Time, Id)>,
        /// The sum of what waited, for the mean.
        sum: f64,
        silent: bool,
    }

    const STEP: Time = 5 * MS;
    const MBIT: f64 = 125_000.0;

    impl Line {
        fn new(takes: f64, most: f64) -> Self {
            let mut gives_way = GivesWay::default();
            gives_way.most(most as u64);
            Self {
                takes,
                waits: 0.0,
                bytes: 0,
                now: 1,
                gives_way,
                on_the_way: Vec::new(),
                sum: 0.0,
                silent: false,
            }
        }

        /// So many seconds with so much from the home itself: what guests had in a second, and how long something waited
        /// on average.
        fn run(&mut self, seconds: u64, home: f64) -> (f64, Time) {
            let (end, bytes, time) = (self.now + seconds * S, self.bytes, STEP as f64 / S as f64);
            let most = self.takes / 2.0;
            self.sum = 0.0;
            while self.now < end {
                self.now += STEP;
                let guests = self.gives_way.rate() as f64;
                self.bytes += (guests * time) as u64;
                self.waits += (home + guests - self.takes) * time;
                let lost = self.waits > most;
                self.waits = self.waits.clamp(0.0, most);
                self.sum += self.waits * time;
                self.gives_way.guests_are_here(self.now);
                if let Some(id) = self.gives_way.asks(self.now).filter(|_| !lost) {
                    let wait = self.waits / self.takes * S as f64;
                    let back = self.now + 20 * MS + wait as Time + Time::from(id[0] % 5) * MS;
                    self.on_the_way.push((back, id));
                }
                for (back, id) in std::mem::take(&mut self.on_the_way) {
                    if back > self.now {
                        self.on_the_way.push((back, id));
                    } else if !self.silent {
                        assert!(self.gives_way.answered(self.now, &id, self.bytes));
                    }
                }
            }
            let mean = self.sum / seconds as f64 / self.takes;
            (
                (self.bytes - bytes) as f64 / seconds as f64,
                (mean * S as f64) as Time,
            )
        }
    }

    #[test]
    fn guests_take_what_is_left_and_no_more() {
        for (takes, most) in [(2.0, 20.0), (10.0, 20.0), (40.0, 20.0), (40.0, 100.0)] {
            let (takes, most) = (takes * MBIT, most * MBIT);
            let mut line = Line::new(takes, most);
            line.run(60, 0.0);
            let (had, waits) = line.run(60, 0.0);
            assert!(had > 0.7 * takes.min(most), "{had} of {takes}");
            assert!(had <= most, "{had} of {most}");
            assert!(waits < 40 * MS, "{waits} with {takes}");

            // The home needs nine parts of ten. What lies in a slow line's router needs some seconds to be gone.
            line.run(30, 0.9 * takes);
            let (had, waits) = line.run(60, 0.9 * takes);
            assert!(had < 0.12 * takes, "{had} of {takes}");
            assert!(waits < 50 * MS, "{waits} with {takes}");

            // And nothing any more.
            line.run(45, 0.0);
            let (had, _) = line.run(30, 0.0);
            assert!(had > 0.7 * takes.min(most), "{had} of {takes}");
        }
    }

    /// The home would take all there is and more, for some minutes.
    #[test]
    fn a_home_that_needs_everything_gets_nearly_everything() {
        let mut line = Line::new(10.0 * MBIT, 20.0 * MBIT);
        line.run(60, 0.0);
        line.run(10, 11.0 * MBIT);
        let (had, _) = line.run(300, 11.0 * MBIT);
        assert!(had <= LEAST * 1.5, "{had}");
    }

    #[test]
    fn who_cannot_look_at_the_line_takes_a_part() {
        let mut line = Line::new(40.0 * MBIT, 20.0 * MBIT);
        line.silent = true;
        let (had, _) = line.run(60, 0.0);
        assert!((had - 5.0 * MBIT).abs() < 0.1 * MBIT, "{had}");
        // It has answered once, and does no more: the line is full, or our server is away.
        line.silent = false;
        line.run(60, 0.0);
        line.silent = true;
        line.run(20, 0.0);
        let (had, _) = line.run(60, 0.0);
        assert!(had <= LEAST * 1.1, "{had}");
        line.silent = false;
        line.run(45, 0.0);
        let (had, _) = line.run(30, 0.0);
        assert!(had > 14.0 * MBIT, "{had}");
    }

    #[test]
    fn nothing_is_asked_without_a_guest() {
        let mut one = GivesWay::default();
        one.most(2_500_000);
        assert_eq!((one.wakes(5), one.asks(5)), (None, None));
        one.guests_are_here(5);
        assert!(one.wakes(5).is_some() && one.asks(5).is_some());
        assert_eq!(one.asks(6), None, "twice a second");
        assert_eq!(one.asks(5 + HERE), None);
        assert!(!one.answered(7, &[0; 12], 0), "somebody else's question");
    }

    #[test]
    fn the_owner_says_how_much() {
        let mut one = GivesWay::default();
        one.most(2_500_000);
        assert_eq!(one.rate(), 625_000);
        one.most(20_000);
        assert_eq!(one.rate(), LEAST as u64);
        one.most(10_000);
        assert_eq!(one.rate(), 10_000);
        one.moved();
        assert_eq!(one.rate(), 10_000);
    }
}
