//! How fast a connection may send: BBR, version 1 (draft-cardwell-iccrg-bbr-congestion-control-00, and the rate of
//! draft-cheng-iccrg-delivery-rate-estimation-00). It asks how much arrives and how long the way is, not whether
//! something was lost. A phone on the road loses packets all the time without any line being full; Reno and CUBIC
//! then go down to a crawl.
//!
//! Left out of the draft: the detector of token buckets.

use crate::tcp::Time;

const HIGH_GAIN: f64 = 2.885;
const CYCLE: [f64; 8] = [1.25, 0.75, 1.0, 1.0, 1.0, 1.0, 1.0, 1.0];
/// Rounds that the best rate holds for.
const RATE_ROUNDS: u64 = 10;
const RTT_HOLDS: Time = 10_000_000;
const PROBE_RTT: Time = 200_000;
/// Rounds over which bursts of acknowledgements are remembered.
const BURST_ROUNDS: u64 = 10;

/// What one acknowledgement says about the way.
#[derive(Debug, Default, Clone, Copy)]
pub struct Sample {
    /// Bytes per second, if the time was long enough to say.
    pub rate: Option<f64>,
    /// The connection had nothing more to send then, so the way may be quicker.
    pub app_limited: bool,
    /// All that had arrived when the packet of this sample was sent.
    pub before: u64,
    pub rtt: Option<Time>,
    /// Bytes that have arrived with this one.
    pub acked: u64,
    /// Bytes found lost with this one.
    pub lost: u64,
    /// Bytes on the way before this one.
    pub was_on_the_way: u64,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Phase {
    Startup,
    Drain,
    ProbeBw,
    ProbeRtt,
}

/// The highest value of the last rounds: the three best, each later than the one before (as in Linux, win_minmax.c).
#[derive(Debug, Default, Clone, Copy)]
struct Highest([(u64, f64); 3]);

impl Highest {
    fn now(&self) -> f64 {
        self.0[0].1
    }

    fn see(&mut self, round: u64, value: f64, holds: u64) {
        let new = (round, value);
        let s = &mut self.0;
        if value >= s[0].1 || round - s[2].0 > holds {
            *s = [new; 3];
            return;
        }
        if value >= s[1].1 {
            s[1] = new;
            s[2] = new;
        } else if value >= s[2].1 {
            s[2] = new;
        }
        let age = round - s[0].0;
        if age > holds {
            *s = [s[1], s[2], new];
            if round - s[0].0 > holds {
                *s = [s[1], s[2], new];
            }
        } else if s[1].0 == s[0].0 && age > holds / 4 {
            s[1] = new;
            s[2] = new;
        } else if s[2].0 == s[1].0 && age > holds / 2 {
            s[2] = new;
        }
    }
}

pub struct Bbr {
    mss: u64,
    phase: Phase,
    rate: Highest,
    min_rtt: Option<Time>,
    min_rtt_at: Time,
    round: u64,
    round_ends_at: u64,
    /// The pipe is full when the rate has stopped to grow.
    full: bool,
    full_rate: f64,
    full_rounds: u8,
    turn: usize,
    turn_at: Time,
    probe_rtt_until: Option<(Time, u64)>,
    window: u64,
    window_before: u64,
    pacing: Option<f64>,
    burst: Highest,
    burst_at: Time,
    burst_acked: u64,
}

impl Bbr {
    pub fn new(mss: u64, now: Time) -> Self {
        Self {
            mss,
            phase: Phase::Startup,
            rate: Highest::default(),
            min_rtt: None,
            min_rtt_at: now,
            round: 0,
            round_ends_at: 0,
            full: false,
            full_rate: 0.0,
            full_rounds: 0,
            turn: 0,
            turn_at: now,
            probe_rtt_until: None,
            window: 10 * mss,
            window_before: 0,
            pacing: None,
            burst: Highest::default(),
            burst_at: now,
            burst_acked: 0,
        }
    }

    /// How many bytes may be on the way.
    pub fn window(&self) -> u64 {
        self.window
    }

    /// Bytes per second, once something is known.
    pub fn pacing(&self) -> Option<f64> {
        self.pacing
    }

    #[cfg(test)]
    pub fn show(&self) -> String {
        format!(
            "{:?} round {} rate {:.0} pacing {:.0} window {} rtt {:?}",
            self.phase,
            self.round,
            self.rate.now() / 1000.0,
            self.pacing.unwrap_or(0.0) / 1000.0,
            self.window,
            self.min_rtt
        )
    }

    fn gains(&self) -> (f64, f64) {
        match self.phase {
            Phase::Startup => (HIGH_GAIN, HIGH_GAIN),
            Phase::Drain => (1.0 / HIGH_GAIN, HIGH_GAIN),
            Phase::ProbeBw => (CYCLE[self.turn], 2.0),
            Phase::ProbeRtt => (1.0, 1.0),
        }
    }

    /// What fits on the way at the best rate, times `gain`.
    fn fits(&self, gain: f64) -> u64 {
        match self.min_rtt {
            Some(rtt) if self.rate.now() > 0.0 => {
                let on_the_way = self.rate.now() * rtt as f64 / 1e6;
                (gain * on_the_way) as u64 + 3 * self.quantum()
            }
            _ => 10 * self.mss,
        }
    }

    /// How many bytes go out in one piece: a millisecond's worth.
    pub fn quantum(&self) -> u64 {
        match self.pacing {
            Some(rate) => ((rate / 1000.0) as u64).clamp(2 * self.mss, 64 * self.mss),
            None => 10 * self.mss,
        }
    }

    /// The first time that the other end has answered.
    pub fn first_rtt(&mut self, now: Time, rtt: Time) {
        self.min_rtt = Some(rtt.max(1));
        self.min_rtt_at = now;
        let rate = self.window as f64 * 1e6 / rtt.max(1000) as f64;
        self.pacing = Some(HIGH_GAIN * rate);
    }

    /// Nothing was on the way: the connection starts again, at the rate that it knows.
    pub fn after_a_rest(&mut self, now: Time) {
        self.burst_at = now;
        self.burst_acked = 0;
        if self.phase == Phase::ProbeBw {
            self.pacing = Some(self.rate.now().max(1.0));
        }
    }

    /// Another way has opened, or the only one has come back: what is known may be wrong in both directions.
    pub fn another_way(&mut self, now: Time) {
        let window = self.window.max(10 * self.mss);
        let pacing = self.pacing;
        *self = Self::new(self.mss, now);
        self.window = window;
        self.pacing = pacing;
    }

    /// `on_the_way` bytes are, after this acknowledgement; `delivered` have arrived in all, and nothing more is there
    /// to send when `app_limited`.
    pub fn acked(&mut self, now: Time, s: &Sample, on_the_way: u64, delivered: u64) {
        let new_round = s.acked > 0 && s.before >= self.round_ends_at;
        if new_round {
            self.round_ends_at = delivered;
            self.round += 1;
        }
        if let Some(rate) = s.rate {
            if !s.app_limited || rate >= self.rate.now() {
                self.rate.see(self.round, rate, RATE_ROUNDS);
            }
        }
        self.bursts(now, s);
        // Is the pipe full?
        if !self.full && new_round && !s.app_limited {
            if self.rate.now() >= self.full_rate * 1.25 {
                self.full_rate = self.rate.now();
                self.full_rounds = 0;
            } else {
                self.full_rounds += 1;
                self.full = self.full_rounds >= 3;
            }
        }
        if self.phase == Phase::Startup && self.full {
            self.phase = Phase::Drain;
        }
        if self.phase == Phase::Drain && on_the_way <= self.fits(1.0) {
            self.probe_bw(now);
        }
        self.turn_on(now, s);
        self.look_at_rtt(now, s, on_the_way, new_round, delivered);
        self.set(s, on_the_way, delivered);
    }

    fn probe_bw(&mut self, now: Time) {
        self.phase = Phase::ProbeBw;
        // Not at the second turn, which is the slow one.
        self.turn = [0, 2, 3, 4, 5, 6, 7][rand::random::<usize>() % 7];
        self.turn_at = now;
    }

    fn turn_on(&mut self, now: Time, s: &Sample) {
        if self.phase != Phase::ProbeBw {
            return;
        }
        let long = now.saturating_sub(self.turn_at) > self.min_rtt.unwrap_or(0);
        let next = match CYCLE[self.turn] {
            g if g > 1.0 => long && (s.lost > 0 || s.was_on_the_way >= self.fits(g)),
            g if g < 1.0 => long || s.was_on_the_way <= self.fits(1.0),
            _ => long,
        };
        if next {
            self.turn = (self.turn + 1) % CYCLE.len();
            self.turn_at = now;
        }
    }

    fn look_at_rtt(
        &mut self,
        now: Time,
        s: &Sample,
        on_the_way: u64,
        new_round: bool,
        delivered: u64,
    ) {
        let old = now.saturating_sub(self.min_rtt_at) > RTT_HOLDS;
        if let Some(rtt) = s.rtt {
            if old || self.min_rtt.is_none_or(|min| rtt <= min) {
                self.min_rtt = Some(rtt.max(1));
                self.min_rtt_at = now;
            }
        }
        if old && self.phase != Phase::ProbeRtt && !s.app_limited {
            self.phase = Phase::ProbeRtt;
            self.window_before = self.window;
            self.probe_rtt_until = None;
        }
        if self.phase != Phase::ProbeRtt {
            return;
        }
        match self.probe_rtt_until {
            None if on_the_way <= 4 * self.mss => {
                self.probe_rtt_until = Some((now + PROBE_RTT, self.round));
                self.round_ends_at = delivered;
            }
            Some((until, round)) if now > until && (new_round || self.round > round) => {
                self.min_rtt_at = now;
                self.window = self.window.max(self.window_before);
                if self.full {
                    self.probe_bw(now);
                } else {
                    self.phase = Phase::Startup;
                }
            }
            _ => {}
        }
    }

    /// Wi-Fi and mobile networks let acknowledgements wait and hand them over together. In between something has to
    /// be on the way, or the line stands idle.
    fn bursts(&mut self, now: Time, s: &Sample) {
        let expected = self.rate.now() * now.saturating_sub(self.burst_at) as f64 / 1e6;
        if self.burst_acked as f64 <= expected {
            self.burst_at = now;
            self.burst_acked = 0;
        }
        self.burst_acked += s.acked;
        let extra = (self.burst_acked as f64 - expected.min(self.burst_acked as f64))
            .min(self.window as f64);
        self.burst.see(self.round, extra, BURST_ROUNDS);
    }

    fn set(&mut self, s: &Sample, on_the_way: u64, delivered: u64) {
        let (pacing_gain, window_gain) = self.gains();
        // A hundredth less than was measured, so that no queue stays.
        let pacing = 0.99 * pacing_gain * self.rate.now();
        if pacing > 0.0 && (self.full || self.pacing.is_none_or(|now| pacing > now)) {
            self.pacing = Some(pacing);
        }
        let mut target = self.fits(window_gain);
        if self.full {
            // At most a tenth of a second of it.
            target += self.burst.now().min(self.rate.now() * 0.1) as u64;
        }
        if s.lost > 0 {
            // Packet conservation for this one acknowledgement.
            self.window = self.window.saturating_sub(s.lost).max(on_the_way + s.acked);
        }
        if self.full {
            self.window = (self.window + s.acked).min(target);
        } else if self.window < target || delivered < 10 * self.mss {
            self.window += s.acked;
        }
        self.window = self.window.max(4 * self.mss);
        if self.phase == Phase::ProbeRtt {
            self.window = self.window.min(4 * self.mss);
        }
    }

    /// All that was on the way counts as lost: a single packet now, and what comes back opens the window again.
    pub fn silence(&mut self) {
        self.window_before = self.window_before.max(self.window);
        self.window = self.mss;
    }

    /// The first new acknowledgement after a silence.
    pub fn back(&mut self) {
        self.window = self.window.max(self.window_before);
        self.window_before = 0;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_highest_of_the_last_rounds() {
        let mut h = Highest::default();
        for (round, value, highest) in [
            (1, 5.0, 5.0),
            (2, 9.0, 9.0),
            (3, 4.0, 9.0),
            (8, 6.0, 9.0),
            (12, 3.0, 9.0),
            (13, 2.0, 6.0), // the 9 is over
            (19, 1.0, 3.0),
            (60, 1.0, 1.0),
        ] {
            h.see(round, value, 10);
            assert_eq!(h.now(), highest, "round {round}");
        }
    }
}
