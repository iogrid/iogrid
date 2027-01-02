//! Which direct way the packets of one device go, or none. No socket and no clock is in here, as in `tcp.rs`. The Go end
//! has the same rules (`vpn/way/paths.go`); docs/contracts/vpn-way-v1.md, section 5, tells them.

use std::collections::VecDeque;
use std::net::{IpAddr, Ipv6Addr, SocketAddr};

use crate::budget::Budget;
use crate::seal::{question, Question, ANSWER, QUESTION};
use crate::tcp::Time;

const MS: Time = 1000;
/// When an address is asked, counted from the beginning of a round. The first question often only opens the router on
/// the own side, so the next ones follow quickly.
const TRIES: [Time; 7] = [
    0,
    50 * MS,
    150 * MS,
    350 * MS,
    750 * MS,
    1550 * MS,
    3150 * MS,
];
/// How often the way in use is asked while packets go.
const BEAT: Time = 500 * MS;
/// How often while none go, so that the routers keep it open: many forget it after 30 s.
const REST: Time = 20_000 * MS;
/// Without an answer for so long, the way is asked often, and another one that answers takes its place.
const DOUBT: Time = 1200 * MS;
/// And after this it is none.
const GONE: Time = 3000 * MS;
/// Packets have gone lately.
const BUSY: Time = 3000 * MS;
/// Between two rounds while there is no direct way and packets go: this, then twice as long, and so on.
const AGAIN: Time = 5000 * MS;
const AGAIN_AT_MOST: Time = 60_000 * MS;
const MOST_PATHS: usize = 64;
/// How many random ports are asked when the other end's router gives a new one for each end that it speaks to and it has
/// many sockets open, and how many at once. Those sockets stay for a while, and so long this end waits for its turn.
const GUESSES: u32 = 1200;
const GUESSES_AT_ONCE: u32 = 30;
const GUESS_EVERY: Time = 50 * MS;
const GUESS_WAITS: Time = 10_000 * MS;
/// The largest packet of WireGuard with one of ours in it: a question of this length shows that all come through.
pub const LONG: usize = crate::packet::MTU + 32;
/// A place from which only a question seems to come gets at most so many times the bytes that came from there, as in RFC
/// 9000, section 8.1. Whoever sends a question of the other end from a false address wins nothing by it.
const TIMES: usize = 3;

/// Where the other end is, and through which socket of ours: 0 is the one for everything, others only guess.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub struct Place {
    pub socket: u16,
    pub at: SocketAddr,
}

impl From<SocketAddr> for Place {
    fn from(at: SocketAddr) -> Self {
        Self { socket: 0, at }
    }
}

#[derive(Debug)]
struct Path {
    place: Place,
    asked: VecDeque<(Question, Time, bool)>,
    /// The other end has named this place, or answered from it. Of a stranger only the answer counts: he could name the
    /// address of somebody else.
    sure: bool,
    /// A stranger has named it: what goes there is taken from his budget.
    named: bool,
    /// How many bytes may still go there besides, for what came from there.
    room: usize,
    /// How often it has been asked in this round, and when that began.
    tries: usize,
    round_at: Time,
    /// When it was last asked, and when it last answered.
    asked_at: Time,
    answered_at: Option<Time>,
    /// Packets of the full size come through.
    wide: bool,
    rtt: Time,
}

impl Path {
    /// Packets of every size have come through and an answer back.
    fn is_open(&self) -> bool {
        self.answered_at.is_some() && self.wide
    }
}

/// What is to be done. The caller seals and sends it.
#[derive(Debug, PartialEq, Eq)]
pub enum Do {
    Ask {
        to: Place,
        question: Question,
        long: bool,
    },
    /// Tell the other end our addresses, through our server.
    SayWhere,
}

#[derive(Debug)]
pub struct Paths {
    /// The other end is somebody else's and not a device of the owner.
    stranger: bool,
    /// From where a stranger speaks to our server. Many packets go to no other address that he names, which could be
    /// somebody else's.
    speaks_from: Option<IpAddr>,
    budget: Budget,
    paths: Vec<Path>,
    used: Option<Place>,
    their_number: Option<u32>,
    their_hard: bool,
    next_round: Option<(Time, Time)>,
    busy_since: Time,
    busy_until: Time,
    /// So many are left, or wait until then for their turn.
    guesses: u32,
    guess_waits: Option<Time>,
    guess_at: Time,
}

impl Paths {
    /// To a device of the owner.
    pub fn own(now: Time) -> Self {
        Self::new(now, false, None, Budget::own())
    }

    /// To somebody else, whose budget may be in use by others of his introductions.
    pub fn stranger(now: Time, speaks_from: Option<IpAddr>, budget: Budget) -> Self {
        Self::new(now, true, speaks_from, budget)
    }

    fn new(now: Time, stranger: bool, speaks_from: Option<IpAddr>, budget: Budget) -> Self {
        Self {
            stranger,
            speaks_from,
            budget,
            paths: Vec::new(),
            used: None,
            their_number: None,
            their_hard: false,
            next_round: None,
            busy_since: now,
            busy_until: now + BUSY,
            guesses: 0,
            guess_waits: None,
            guess_at: now,
        }
    }

    /// The direct way in use, and how long it takes there and back.
    pub fn used(&self) -> Option<(Place, Time)> {
        let used = self.used?;
        self.path(used).map(|p| (used, p.rtt))
    }

    fn path(&self, place: Place) -> Option<&Path> {
        self.paths.iter().find(|p| p.place == place)
    }

    fn known(&mut self, now: Time, place: Place) -> &mut Path {
        if let Some(i) = self.paths.iter().position(|p| p.place == place) {
            return &mut self.paths[i];
        }
        if self.paths.len() >= MOST_PATHS {
            // First one that nobody has named.
            let closed = |p: &&Path| Some(p.place) != self.used && p.answered_at.is_none();
            let all = || self.paths.iter().filter(closed);
            let one = all().find(|p| !p.sure).or_else(|| all().next());
            if let Some(place) = one.map(|p| p.place) {
                self.paths.retain(|p| p.place != place);
            }
        }
        self.paths.push(Path {
            place,
            asked: VecDeque::new(),
            sure: false,
            named: false,
            room: 0,
            tries: 0,
            round_at: now,
            asked_at: 0,
            answered_at: None,
            wide: false,
            rtt: 0,
        });
        self.paths.last_mut().expect("one was just added")
    }

    /// Ask everybody again from the beginning.
    fn round(&mut self, now: Time) {
        for p in &mut self.paths {
            (p.tries, p.round_at) = (0, now);
        }
    }

    /// We have one more address, or another router in front of us: perhaps there is a way now.
    pub fn look_again(&mut self, now: Time) {
        if self.used.is_none() {
            self.round(now);
        }
    }

    /// The other end has said where it is.
    pub fn they_are_at(
        &mut self,
        now: Time,
        number: u32,
        (hard, many): (bool, bool),
        addresses: &[SocketAddr],
    ) {
        if self.their_number.is_some_and(|n| number <= n) {
            return;
        }
        self.their_number = Some(number);
        let used = self.used;
        self.paths.retain(|p| {
            let is_tried = !p.sure && p.tries < TRIES.len();
            Some(p.place) == used
                || p.answered_at.is_some()
                || is_tried
                || addresses.contains(&p.place.at)
        });
        let mut new = false;
        for &at in addresses {
            if self.stranger {
                new |= self.path(at.into()).is_none();
                self.known(now, at.into()).named = true;
            } else {
                new |= !std::mem::replace(&mut self.known(now, at.into()).sure, true);
            }
        }
        let may_guess = many && !self.outside().is_empty();
        if may_guess && self.used.is_none() && self.guesses == 0 {
            (self.guess_waits, self.guess_at) = (Some(now + GUESS_WAITS), now);
        }
        self.their_hard = hard;
        if new || self.used.is_none() {
            self.round(now);
        }
        self.next_round = Some((now + AGAIN, 2 * AGAIN));
    }

    /// Many sockets of ours can help when our router gives a new port for each other end: there is no way yet, one is
    /// wanted, and the other end's router is not of that kind.
    pub fn wants_many(&self, now: Time) -> bool {
        self.used.is_none() && self.in_use(now) && !self.their_hard && !self.outside().is_empty()
    }

    /// Whether many sockets may ask there now.
    pub fn many_may_go(&self, now: Time) -> bool {
        !self.stranger || self.budget.turn(now)
    }

    /// Where the other end may be in the internet, IPv4 only, and many packets may go.
    pub fn outside(&self) -> Vec<SocketAddr> {
        let all = self.paths.iter().map(|p| p.place);
        let may = |ip| !self.stranger || self.speaks_from == Some(ip);
        all.filter(|p| p.socket == 0 && p.at.is_ipv4() && is_outside(&p.at))
            .map(|p| p.at)
            .filter(|at| may(at.ip()))
            .take(2)
            .collect()
    }

    /// The sockets that help and have been answered.
    pub fn helping(&self) -> impl Iterator<Item = u16> + '_ {
        let open = self.paths.iter().filter(|p| p.answered_at.is_some());
        open.map(|p| p.place.socket).filter(|s| *s > 0)
    }

    /// Of the sockets that help only these are left.
    pub fn closed_but(&mut self, left: &std::collections::HashSet<u16>) {
        self.paths
            .retain(|p| p.place.socket == 0 || left.contains(&p.place.socket));
    }

    /// Our own network has changed: what was open may be gone.
    pub fn we_have_moved(&mut self, now: Time) {
        self.they_have_moved(now);
        self.round(now);
    }

    /// The other end is in another network: nothing that was open to it is.
    pub fn they_have_moved(&mut self, now: Time) {
        for p in &mut self.paths {
            (p.answered_at, p.wide) = (None, false);
            p.asked.clear();
        }
        self.used = None;
        self.next_round = Some((now + AGAIN, 2 * AGAIN));
    }

    /// The other end has moved and asks from there. It is taken at its word, since only it can have sealed that, and the
    /// next packet already goes there.
    pub fn take(&mut self, now: Time, from: Place) {
        let p = self.known(now, from);
        (p.answered_at, p.wide, p.asked_at, p.rtt) = (Some(now), true, 0, 0);
        p.sure = true;
        self.used = Some(from);
        self.next_round = None;
    }

    /// The system cannot send there.
    pub fn failed(&mut self, now: Time, place: Place) {
        if self.used == Some(place) {
            self.used = None;
            if let Some(p) = self.paths.iter_mut().find(|p| p.place == place) {
                p.answered_at = None;
            }
            self.choose(now);
            if self.used.is_none() {
                self.next_round = Some((now, AGAIN));
            }
        }
    }

    /// A question of the other end has come from there, of that length, and is answered.
    pub fn was_asked(&mut self, now: Time, from: Place, length: usize) {
        let p = self.known(now, from);
        p.room = (p.room + TIMES * length).saturating_sub(ANSWER);
        if p.answered_at.is_none() && p.asked_at + 20 * MS <= now {
            // Its router is open for us now: this is the best moment.
            (p.tries, p.round_at) = (0, now);
        }
    }

    /// An answer. It counts only when the question went to that place.
    pub fn was_answered(&mut self, now: Time, from: Place, q: Question) {
        let Some(p) = self.paths.iter_mut().find(|p| p.place == from) else {
            return;
        };
        let Some(i) = p.asked.iter().position(|a| a.0 == q) else {
            return;
        };
        let (_, at, long) = p.asked[i];
        p.asked.drain(..=i);
        let took = now.saturating_sub(at).max(1);
        p.rtt = if p.answered_at.is_some() && p.rtt > 0 {
            (3 * p.rtt + took) / 4
        } else {
            took
        };
        if p.answered_at.replace(now).is_none() && !long {
            // The other end is there. Now the question whether large packets come through as well.
            (p.tries, p.round_at) = (0, now);
        }
        p.sure = true;
        p.wide |= long;
        (self.guesses, self.guess_waits) = (0, None);
        self.choose(now);
    }

    fn choose(&mut self, now: Time) {
        let fresh = |p: &Path| {
            p.wide
                && p.answered_at
                    .is_some_and(|at| now.saturating_sub(at) < 2 * REST)
        };
        let Some(best) = self.paths.iter().filter(|p| fresh(p)).min_by_key(|p| p.rtt) else {
            return;
        };
        let better = match self.used.and_then(|u| self.path(u)) {
            None => true,
            Some(used) => {
                let quiet = now.saturating_sub(used.answered_at.unwrap_or(0));
                (self.in_use(now) && quiet > DOUBT) || best.rtt * 5 + 10 * MS < used.rtt * 4
            }
        };
        if better {
            self.used = Some(best.place);
            self.next_round = None;
        }
    }

    fn in_use(&self, now: Time) -> bool {
        now < self.busy_until
    }

    /// A packet with something in it goes or has come. True after a rest: then [`Paths::tick`] asks at once.
    pub fn busy(&mut self, now: Time) -> bool {
        let begins = !self.in_use(now);
        if begins {
            self.busy_since = now;
            if self.used.is_none() && !self.paths.is_empty() {
                self.next_round = Some((now, AGAIN));
            }
        }
        self.busy_until = now + BUSY;
        begins
    }

    /// Since when the way in use owes an answer.
    fn quiet_for(&self, now: Time, p: &Path) -> Time {
        let since = p.answered_at.unwrap_or(0).max(self.busy_since);
        now.saturating_sub(since)
    }

    /// Packets go, and nobody knows whether the way in use is still open. After a rest that is so until the first answer.
    fn in_doubt(&self, now: Time) -> bool {
        let used = self.used.and_then(|u| self.path(u));
        let answered_at = used.map(|p| p.answered_at.unwrap_or(0));
        self.in_use(now) && answered_at.is_some_and(|at| now.saturating_sub(at) > DOUBT)
    }

    pub fn tick(&mut self, now: Time) -> Vec<Do> {
        let mut todo = Vec::new();
        let in_use = self.in_use(now);
        if let Some(u) = self.used {
            let p = self.path(u).expect("the one in use is kept");
            let lost = if in_use {
                self.quiet_for(now, p) > GONE
            } else {
                now.saturating_sub(p.answered_at.unwrap_or(0)) > 2 * REST + GONE
            };
            if lost {
                self.used = None;
                for p in &mut self.paths {
                    if p.place == u {
                        p.answered_at = None;
                    }
                }
                self.choose(now);
                if self.used.is_none() {
                    self.next_round = Some((now, AGAIN));
                }
            }
        }
        if let Some((at, wait)) = self.next_round {
            if at <= now && self.used.is_none() {
                self.next_round = None;
                if in_use {
                    self.round(now);
                    todo.push(Do::SayWhere);
                    self.next_round = Some((now + wait, (2 * wait).min(AGAIN_AT_MOST)));
                }
            }
        }
        let doubt = self.in_doubt(now);
        let used = self.used;
        for p in &mut self.paths {
            let mut ask = false;
            if p.answered_at.is_some() {
                let every = match (Some(p.place) == used, in_use) {
                    (true, true) if doubt => 200 * MS,
                    (true, true) => BEAT,
                    _ => REST,
                };
                ask = now >= p.asked_at + every;
            }
            while p.tries < TRIES.len() && now >= p.round_at + TRIES[p.tries] {
                p.tries += 1;
                ask |= !p.is_open();
            }
            if !ask {
                continue;
            }
            let mut long = !p.wide;
            if !p.sure {
                long &= p.room >= LONG;
                match p.room.checked_sub(if long { LONG } else { QUESTION }) {
                    Some(left) => p.room = left,
                    None if p.named && self.budget.question(now) => {}
                    None => continue,
                }
            }
            let q = question();
            p.asked_at = now;
            p.asked.push_back((q, now, long));
            if p.asked.len() > 8 {
                p.asked.pop_front();
            }
            todo.push(Do::Ask {
                to: p.place,
                question: q,
                long,
            });
        }
        self.guess(now, &mut todo);
        todo
    }

    /// Their router has a new port for each of many questions to us; we ask ports there until one of ours meets one of
    /// theirs. 1200 against 256 open ones meet with 99 in 100 (1 - (1 - 256/64512)^1200).
    fn guess(&mut self, now: Time, todo: &mut Vec<Do>) {
        let wants = self.guesses > 0 || self.guess_waits.is_some();
        if !wants || self.guess_at > now || self.used.is_some() {
            return;
        }
        self.guess_at = now + GUESS_EVERY;
        let Some(ip) = self.outside().first().map(SocketAddr::ip) else {
            return;
        };
        if let Some(until) = self.guess_waits {
            if now > until {
                self.guess_waits = None;
            } else if self.budget.turn(now) {
                (self.guesses, self.guess_waits) = (GUESSES, None);
            } else {
                self.guess_at = self.budget.next_turn();
            }
        }
        for _ in 0..GUESSES_AT_ONCE.min(self.guesses) {
            self.guesses -= 1;
            let port = rand::Rng::gen_range(&mut rand::thread_rng(), 1024..=65535);
            // What it finds asks us back, and that question names the place. So nothing is kept here.
            todo.push(Do::Ask {
                to: SocketAddr::new(ip, port).into(),
                question: question(),
                long: false,
            });
        }
    }

    pub fn wakes(&self, now: Time) -> Time {
        let mut at = now + REST;
        let in_use = self.in_use(now);
        let doubt = self.in_doubt(now);
        for p in &self.paths {
            if p.answered_at.is_some() {
                let every = match (Some(p.place) == self.used, in_use) {
                    (true, true) if doubt => 200 * MS,
                    (true, true) => BEAT,
                    _ => REST,
                };
                at = at.min(p.asked_at + every);
            }
            if p.tries < TRIES.len() && !p.is_open() {
                at = at.min(p.round_at + TRIES[p.tries]);
            }
        }
        if let Some((next, _)) = self.next_round {
            if self.used.is_none() && in_use {
                at = at.min(next);
            }
        }
        if (self.guesses > 0 || self.guess_waits.is_some()) && self.used.is_none() {
            at = at.min(self.guess_at);
        }
        if let Some(p) = self.used.and_then(|u| self.path(u)) {
            if in_use {
                at = at.min(p.answered_at.unwrap_or(0).max(self.busy_since) + GONE + 1);
            }
        }
        at.max(now + MS)
    }
}

/// Whether a stranger may be there: in the internet, and not in the network of this computer, whose own addresses are `own`.
pub fn is_elsewhere(ip: IpAddr, own: &[IpAddr]) -> bool {
    // The largest network that a home gets.
    let network = |ip: &Ipv6Addr| <[u16; 3]>::try_from(&ip.segments()[..3]).ok();
    let special = match ip {
        IpAddr::V4(ip) => {
            ip.is_loopback()
                || ip.octets()[0] == 0
                || ip.octets()[0] >= 224
                || own.contains(&ip.into())
        }
        IpAddr::V6(ip) => own
            .iter()
            .any(|own| matches!(own, IpAddr::V6(own) if network(own) == network(&ip))),
    };
    !special && is_outside(&SocketAddr::new(ip, 1))
}

/// Not inside of a home or a carrier.
pub fn is_outside(at: &SocketAddr) -> bool {
    match at {
        SocketAddr::V4(a) => {
            let ip = a.ip();
            let shared = ip.octets()[0] == 100 && ip.octets()[1] & 0xc0 == 64;
            !(ip.is_private() || ip.is_link_local() || shared)
        }
        SocketAddr::V6(a) => a.ip().segments()[0] & 0xe000 == 0x2000,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::budget::Strangers;

    fn at(s: &str) -> SocketAddr {
        s.parse().unwrap()
    }

    #[test]
    fn a_stranger_is_in_the_internet_and_not_in_this_house() {
        let own: Vec<IpAddr> = ["192.168.1.7", "2001:db8:1:2::7", "203.0.113.99"]
            .map(|ip| ip.parse().unwrap())
            .into();
        for (ip, may) in [
            ("203.0.113.14", true),
            ("203.0.113.99", false),
            ("192.168.1.1", false),
            ("10.0.0.1", false),
            ("100.64.0.1", false),
            ("169.254.1.1", false),
            ("127.0.0.1", false),
            ("0.0.0.0", false),
            ("224.0.0.1", false),
            ("255.255.255.255", false),
            ("2001:db8:2::1", true),
            ("2001:db8:1:9::1", false),
            ("fe80::1", false),
            ("fd00::1", false),
            ("::1", false),
        ] {
            assert_eq!(is_elsewhere(ip.parse().unwrap(), &own), may, "{ip}");
        }
    }

    /// Runs the rules for `ms`; `answer` says how long the way to a place is, if it is open.
    fn run(
        p: &mut Paths,
        now: &mut Time,
        ms: Time,
        mut answer: impl FnMut(Place) -> Option<Time>,
    ) -> Vec<(Time, Do)> {
        let mut all = Vec::new();
        let mut back: Vec<(Time, Place, Question)> = Vec::new();
        let end = *now + ms * MS;
        while *now < end {
            back.sort_by_key(|b| b.0);
            while back.first().is_some_and(|b| b.0 <= *now) {
                let (_, from, q) = back.remove(0);
                p.was_answered(*now, from, q);
            }
            for todo in p.tick(*now) {
                if let Do::Ask { to, question, .. } = &todo {
                    if let Some(rtt) = answer(*to) {
                        back.push((*now + rtt, *to, *question));
                    }
                }
                all.push((*now, todo));
            }
            let next = back.iter().map(|b| b.0).min().unwrap_or(Time::MAX);
            *now = p.wakes(*now).min(next.max(*now + 1)).min(end);
        }
        all
    }

    fn used(p: &Paths) -> Option<Place> {
        p.used().map(|u| u.0)
    }

    #[test]
    fn the_quickest_open_way_is_taken() {
        let (mut now, mut p) = (1, Paths::own(1));
        assert_eq!(used(&p), None);
        let (inner, outer, six) = (
            at("192.168.1.5:4000"),
            at("203.0.113.9:4000"),
            at("[2001:db8::5]:4000"),
        );
        p.they_are_at(now, 1, (false, false), &[inner, outer, six]);
        let rtt = move |place: Place| match place.at {
            a if a == outer => Some(40 * MS),
            a if a == six => Some(25 * MS),
            _ => None,
        };
        run(&mut p, &mut now, 100, rtt);
        assert_eq!(used(&p), Some(six.into()));
        // The inner one is asked for a while, then left alone.
        p.busy(now);
        run(&mut p, &mut now, 4000, |place| p_busy(place, rtt));
        let later = run(&mut p, &mut now, 10_000, rtt);
        assert!(!later
            .iter()
            .any(|(_, d)| matches!(d, Do::Ask { to, .. } if to.at == inner)));
    }

    fn p_busy(place: Place, rtt: impl Fn(Place) -> Option<Time>) -> Option<Time> {
        rtt(place)
    }

    #[test]
    fn a_way_that_dies_is_left_in_time() {
        let (mut now, mut p) = (1, Paths::own(1));
        let outer = at("203.0.113.9:4000");
        p.they_are_at(now, 1, (false, false), &[outer]);
        for _ in 0..50 {
            p.busy(now);
            run(&mut p, &mut now, 100, |_| Some(30 * MS));
        }
        assert!(!p.in_doubt(now));
        let dead_since = now;
        let mut in_doubt_since = None;
        let mut said = Vec::new();
        let left = loop {
            p.busy(now);
            said.extend(run(&mut p, &mut now, 20, |_| None));
            if p.in_doubt(now) && in_doubt_since.is_none() {
                in_doubt_since = Some(now - dead_since);
            }
            if p.used().is_none() {
                break now - dead_since;
            }
        };
        let doubt = in_doubt_since.unwrap();
        assert!((700 * MS..=1250 * MS).contains(&doubt), "{doubt}");
        assert!((2400 * MS..=3100 * MS).contains(&left), "{left}");
        // It comes back by itself.
        assert!(said.iter().any(|(_, d)| *d == Do::SayWhere));
        run(&mut p, &mut now, 100, |_| Some(30 * MS));
        assert_eq!(used(&p), Some(outer.into()));
    }

    #[test]
    fn after_a_rest_the_way_is_in_doubt_until_the_first_answer() {
        let (mut now, mut p) = (1, Paths::own(1));
        let outer = at("203.0.113.9:4000");
        p.they_are_at(now, 1, (false, false), &[outer]);
        let asked = run(&mut p, &mut now, 100_000, |_| Some(30 * MS)).len();
        assert!(
            asked < 14,
            "{asked} questions in 100 s in which nothing goes"
        );
        run(&mut p, &mut now, 10_000, |_| Some(30 * MS));
        p.busy(now);
        assert_eq!(used(&p), Some(outer.into()));
        assert!(p.in_doubt(now));
        run(&mut p, &mut now, 50, |_| Some(30 * MS));
        assert!(!p.in_doubt(now));
    }

    /// A device behind a router that nobody can ask first: its question shows where it is.
    #[test]
    fn a_question_from_an_unknown_place_is_asked_back() {
        let (mut now, mut p) = (1, Paths::own(1));
        run(&mut p, &mut now, 8000, |_| None);
        let there = at("198.51.100.77:1234").into();
        p.was_asked(now, there, LONG);
        run(&mut p, &mut now, 60, |_| Some(30 * MS));
        assert_eq!(used(&p), Some(there));
    }

    /// The question of a socket that only guesses is a short one. So the first one back is short as well, and when it is
    /// answered a long one follows.
    #[test]
    fn a_short_question_is_enough_to_find_each_other() {
        let (mut now, mut p) = (1, Paths::own(1));
        let there = at("198.51.100.77:1234").into();
        p.was_asked(now, there, QUESTION);
        // What the other end says about its addresses in the meantime does not make it forgotten.
        p.they_are_at(now, 1, (true, true), &[at("198.51.100.77:99")]);
        let asked = run(&mut p, &mut now, 70, |p| (p == there).then_some(30 * MS));
        assert_eq!(used(&p), Some(there));
        let long = asked.iter().filter_map(|(_, d)| match d {
            Do::Ask { to, long, .. } if *to == there => Some(*long),
            _ => None,
        });
        assert_eq!(long.collect::<Vec<_>>(), [false, true]);
    }

    /// Somebody on the way sends the questions of the other end from other people's addresses.
    #[test]
    fn a_false_address_wins_nothing_and_takes_no_way_from_anybody() {
        for (length, every) in [(QUESTION, 1), (QUESTION, 10), (QUESTION, 100), (LONG, 5)] {
            let (mut now, mut p) = (1, Paths::own(1));
            let (ours, theirs) = (at("203.0.113.9:4000"), at("198.51.100.66:53"));
            let open = |p: Place| (p.at == ours).then_some(every * MS / 2);
            p.they_are_at(now, 1, (false, false), &[ours]);
            run(&mut p, &mut now, 100, open);
            let (mut came, mut went) = (0, 0);
            for i in 0..10_000 / every {
                p.busy(now);
                // One address, and many of them.
                for from in [theirs, SocketAddr::new(theirs.ip(), 1000 + i as u16)] {
                    p.was_asked(now, from.into(), length);
                    (came, went) = (came + length, went + ANSWER);
                }
                for (_, d) in run(&mut p, &mut now, every, open) {
                    let Do::Ask { to, long, .. } = d else {
                        continue;
                    };
                    if to.at != ours {
                        went += if long { LONG } else { QUESTION };
                    }
                }
                assert_eq!(used(&p), Some(ours.into()));
            }
            assert!(
                went <= 3 * came,
                "{length} bytes every {every} ms: {came} came, {went} went"
            );
        }
    }

    #[test]
    fn who_has_moved_gets_the_next_packet_in_the_new_network() {
        let (mut now, mut p) = (1, Paths::own(1));
        let (old, new) = (at("198.51.100.7:1000"), at("192.0.2.8:2000"));
        p.they_are_at(now, 1, (false, false), &[old]);
        run(&mut p, &mut now, 1000, |_| Some(30 * MS));
        assert_eq!(used(&p), Some(old.into()));
        // A question from elsewhere is only one more way.
        p.was_asked(now, new.into(), LONG);
        assert_eq!(used(&p), Some(old.into()));
        p.they_have_moved(now);
        assert_eq!(used(&p), None);
        p.take(now, new.into());
        assert_eq!(used(&p), Some(new.into()));
        assert!(!p.in_doubt(now));
        run(&mut p, &mut now, 200, |p| (p.at == new).then_some(50 * MS));
        assert_eq!(p.used(), Some((new.into(), 50 * MS)));
    }

    #[test]
    fn an_answer_that_nobody_asked_for_means_nothing() {
        let (now, mut p) = (1, Paths::own(1));
        let there: Place = at("198.51.100.77:1234").into();
        p.they_are_at(now, 1, (false, false), &[there.at]);
        let todo = p.tick(now);
        let Do::Ask { question, .. } = todo[0] else {
            panic!()
        };
        p.was_answered(now + 5, there, [0; 8]);
        p.was_answered(now + 5, at("198.51.100.78:1234").into(), question);
        assert_eq!(used(&p), None);
        // An older message with addresses means nothing either.
        p.they_are_at(now, 1, (false, false), &[at("198.51.100.79:1")]);
        p.they_are_at(now, 0, (false, false), &[at("198.51.100.79:1")]);
        assert!(p.path(at("198.51.100.79:1").into()).is_none());
    }

    #[test]
    fn a_way_for_small_packets_only_is_none() {
        let (mut now, mut p) = (1, Paths::own(1));
        p.they_are_at(now, 1, (false, false), &[at("203.0.113.9:4000")]);
        let asked = run(&mut p, &mut now, 100, |_| None);
        assert!(asked
            .iter()
            .all(|(_, d)| matches!(d, Do::Ask { long: true, .. })));
    }

    #[test]
    fn a_router_with_a_new_port_for_everybody_is_guessed_at() {
        let (mut now, mut p) = (1, Paths::own(1));
        let theirs = [at("10.0.0.7:4000"), at("203.0.113.9:4000")];
        p.they_are_at(now, 1, (true, false), &theirs);
        let first = run(&mut p, &mut now, 1000, |_| None);
        assert!(
            first.len() < 20,
            "nothing is open there yet: {}",
            first.len()
        );
        p.they_are_at(now, 2, (true, true), &theirs);
        let mut found = None;
        let open: std::collections::HashSet<u16> = (0..256).map(|i| 2000 + i * 200).collect();
        let mut asked = 0;
        for (_, d) in run(&mut p, &mut now, 3500, |_| None) {
            let Do::Ask {
                to, long: false, ..
            } = d
            else {
                continue;
            };
            assert_eq!(to.at.ip(), at("203.0.113.9:1").ip());
            asked += 1;
            if open.contains(&to.at.port()) {
                found = Some(to);
            }
        }
        assert_eq!(asked, GUESSES);
        let _ = found; // 99 times in 100; `e2e/vpn-direct` counts it
                       // Whoever says it again and again does not make this end send all the time.
        p.they_are_at(now, 3, (true, true), &theirs);
        assert!(run(&mut p, &mut now, 1000, |_| None).len() < 30);
    }

    /// He may name whom he wants. Many packets go only where he himself is, as our server sees it.
    #[test]
    fn many_packets_go_to_a_stranger_only_where_he_speaks_from() {
        let (his, other) = (at("203.0.113.9:4000"), at("198.51.100.66:4000"));
        for speaks_from in [None, Some(other.ip()), Some(his.ip())] {
            let many = speaks_from == Some(his.ip());
            let budget = Strangers::default().one_more();
            let (mut now, mut p) = (1, Paths::stranger(1, speaks_from, budget));
            p.busy(now);
            p.they_are_at(now, 1, (false, false), &[his]);
            assert_eq!(p.wants_many(now), many);
            p.they_are_at(now, 2, (true, true), &[his, at("203.0.113.10:4000")]);
            let asked = run(&mut p, &mut now, 3500, |_| None);
            let to = asked.iter().filter_map(|(_, d)| match d {
                Do::Ask { to, .. } => Some(to.at.ip()),
                Do::SayWhere => None,
            });
            let to_him = to.filter(|ip| *ip == his.ip()).count();
            let guesses = if many { GUESSES as usize } else { 0 };
            assert!((guesses + 1..guesses + 10).contains(&to_him), "{to_him}");
            assert!(asked.len() < guesses + 20, "{}", asked.len());
        }
    }

    /// He never answers, and has himself introduced again each two seconds, or comes as somebody else each time.
    #[test]
    fn a_new_introduction_brings_no_new_guesses() {
        let his = at("203.0.113.9:400"); // no guess asks there
        for others in [false, true] {
            let all = Strangers::default();
            let his_own = all.one_more();
            let (mut now, mut guesses) = (1, 0);
            for _ in 0..10 {
                let budget = if others {
                    all.one_more()
                } else {
                    his_own.clone()
                };
                let mut p = Paths::stranger(now, Some(his.ip()), budget);
                p.they_are_at(now, 1, (true, true), &[his]);
                let asked = run(&mut p, &mut now, 2000, |_| None);
                let guess = |d: &Do| matches!(d, Do::Ask { to, .. } if to.at != his);
                guesses += asked.iter().filter(|(_, d)| guess(d)).count();
                assert!(!p.many_may_go(now), "many sockets have the same turns");
            }
            assert_eq!(guesses, GUESSES as usize, "in 20 s, others: {others}");
        }
    }

    /// Somebody else has it, and his many sockets are still there when it is free.
    #[test]
    fn guesses_wait_for_their_turn() {
        let (his, all) = (at("203.0.113.9:400"), Strangers::default());
        assert!(all.one_more().turn(1));
        for (after, guesses) in [(5, 0), (12, GUESSES as usize)] {
            let mut now = after * 1000 * MS;
            let mut p = Paths::stranger(now, Some(his.ip()), all.one_more());
            p.they_are_at(now, 1, (true, true), &[his]);
            let asked = run(&mut p, &mut now, 30_000, |_| None);
            let guess = |d: &Do| matches!(d, Do::Ask { to, .. } if to.at != his);
            let asked = asked.iter().filter(|(_, d)| guess(d)).count();
            assert_eq!(asked, guesses, "after {after} s");
        }
    }

    /// He names other addresses each time. They are anybody's.
    #[test]
    fn what_he_names_is_asked_within_his_budget() {
        let (mut now, mut asked) = (1, 0);
        let mut p = Paths::stranger(now, None, Strangers::default().one_more());
        for number in 1..=600 {
            let names = |i| SocketAddr::from(([198, 51, 100, i], 1000 + number as u16));
            p.they_are_at(now, number, (false, false), &[1, 2, 3, 4, 5, 6].map(names));
            asked += run(&mut p, &mut now, 100, |_| None).len();
        }
        assert!(
            (850..=910).contains(&asked),
            "{asked} questions in a minute"
        );
    }
}
