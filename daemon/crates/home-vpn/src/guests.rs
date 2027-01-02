//! What a guest may (docs/adr/0033-a-home-is-a-place-of-the-vpn.md): strangers go out with the address of this home, and
//! no attack and no scan may. The guard says where they may go ([`ForGuests`]), the rest of this says how often and how
//! much. What counts for one of them counts once more for all together.

use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::io;
use std::net::{IpAddr, Ipv4Addr, SocketAddr, SocketAddrV4};
use std::rc::Rc;
use std::sync::Arc;

use futures::FutureExt;
use iogrid_anti_abuse::{Filter, FilterRequest, Verdict};
use iogrid_routing::egress::{EgressError, EgressGuard};

use crate::outside::{Dial, Found, Names, Outside};
use crate::packet::HOME;
use crate::tcp::Time;
use crate::ForEach;

/// Where a guest may go: the one guard of this computer with the owner's yes to them, and the lists that our server keeps.
pub struct ForGuests {
    pub guard: Arc<EgressGuard>,
    pub lists: Arc<dyn Filter>,
    /// The lists can have a limit for each one, and whoever is at theirs takes nothing from the others.
    pub id: String,
}

/// One of them for each guest.
pub fn for_guests(guard: Arc<EgressGuard>, lists: Arc<dyn Filter>) -> ForEach {
    Arc::new(move |id| {
        Arc::new(ForGuests {
            guard: guard.clone(),
            lists: lists.clone(),
            id: id.into(),
        })
    })
}

impl ForGuests {
    async fn lists_have(&self, host: String, port: Option<u16>) -> bool {
        let asked = FilterRequest {
            destination_url: host,
            customer_id: self.id.clone(),
            port,
            content_hash: None,
        };
        let says = self.lists.check(&asked).await;
        !matches!(says, Ok(Verdict::Allow | Verdict::Review { .. }))
    }
}

impl Outside for ForGuests {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_> {
        Box::pin(async move {
            // This end answers questions for names, and those never need TCP.
            if *to.ip() == HOME {
                return Err(io::ErrorKind::ConnectionRefused.into());
            }
            if self.lists_have(to.ip().to_string(), Some(to.port())).await {
                return Err(io::ErrorKind::PermissionDenied.into());
            }
            let why = |why| match why {
                EgressError::Blocked(_) => io::ErrorKind::PermissionDenied.into(),
                why => io::Error::other(why),
            };
            self.guard.connect_guest(&to.to_string()).await.map_err(why)
        })
    }

    fn datagram(&self, packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
        self.guard.check_outgoing_guest(packet, (HOME, 30)).ok()?;
        Some(to.into())
    }

    /// A datagram waits for nobody: lists that do not answer at once keep it here.
    fn is_listed(&self, to: SocketAddrV4) -> bool {
        self.lists_have(to.ip().to_string(), Some(to.port()))
            .now_or_never()
            .unwrap_or(true)
    }

    fn addresses<'a>(&'a self, name: &'a str) -> Found<'a> {
        Box::pin(async move {
            if self.lists_have(name.into(), None).await {
                return Err(EgressError::Blocked("listed"));
            }
            // What leads into this home is answered as what does not exist: a guest who tries names is not to learn
            // what stands here.
            let found = self.guard.addresses_for_guest(name).await;
            found.map_err(|why| match why {
                EgressError::Blocked(_) => EgressError::Resolve(io::ErrorKind::NotFound.into()),
                why => why,
            })
        })
    }

    fn may_be_at(&self, ip: IpAddr) -> bool {
        self.guard.guest_may_be_at(ip)
    }
}

const S: f64 = 1_000_000.0;

/// So much at once, and so much more each second.
#[derive(Debug)]
pub struct Bucket {
    left: f64,
    most: f64,
    a_second: f64,
    at: Time,
}

impl Bucket {
    pub const fn new(most: f64, a_second: f64) -> Self {
        Self {
            left: most,
            most,
            a_second,
            at: 0,
        }
    }

    pub fn has(&mut self, now: Time) -> bool {
        let time = now.saturating_sub(self.at) as f64 / S;
        self.left = (self.left + time * self.a_second).min(self.most);
        self.at = self.at.max(now);
        self.left >= 1.0
    }

    /// It may take more than there is; then the next one waits the longer.
    pub fn take(&mut self, count: f64) {
        self.left -= count;
    }

    fn give_back(&mut self) {
        self.left = (self.left + 1.0).min(self.most);
    }

    /// When there is something again.
    pub fn when(&self) -> Time {
        self.at + ((1.0 - self.left).max(0.0) / self.a_second * S).ceil() as Time
    }
}

struct Most {
    /// New connections, and others to whom datagrams go.
    new: (f64, f64),
    /// Those of them that have not answered. A scan is made of these.
    silent: (f64, f64),
    names: (f64, f64),
    sockets: usize,
    /// Connections to one address.
    to_one: usize,
}

/// A page with everything on it opens a hundred connections, and the next page follows some seconds later.
const ONE: Most = Most {
    new: (120.0, 10.0),
    silent: (60.0, 0.25),
    names: (300.0, 20.0),
    sockets: 200,
    to_one: 64,
};
const ALL: Most = Most {
    new: (300.0, 30.0),
    silent: (120.0, 0.5),
    names: (600.0, 60.0),
    sockets: 1000,
    to_one: 128,
};
/// How many names of guests are looked up at once, and how many of one at most ([`Everybody::names`]).
const NAMES_AT_ONCE: usize = 128;
const NAMES_OF_ONE: usize = 8;
/// Connections of one guest wait here for a line that is slower.
pub const MEMORY: usize = 8 << 20;
/// Slower than this nothing comes to an end.
const LEAST_RATE: u64 = 16_000;

struct Counts {
    new: Bucket,
    silent: Bucket,
    names: Bucket,
    sockets: usize,
    to: HashMap<Ipv4Addr, usize>,
    most_sockets: usize,
    to_one: usize,
}

impl Counts {
    fn new(most: &Most) -> Self {
        let bucket = |(most, a_second)| Bucket::new(most, a_second);
        Self {
            new: bucket(most.new),
            silent: bucket(most.silent),
            names: bucket(most.names),
            sockets: 0,
            to: HashMap::new(),
            most_sockets: most.sockets,
            to_one: most.to_one,
        }
    }

    fn lets_open(&self, to: Option<Ipv4Addr>) -> bool {
        let there = to.and_then(|to| self.to.get(&to)).copied();
        self.sockets < self.most_sockets && there.unwrap_or(0) < self.to_one
    }

    fn open(&mut self, to: Option<Ipv4Addr>) {
        self.sockets += 1;
        if let Some(to) = to {
            *self.to.entry(to).or_default() += 1;
        }
    }

    fn close(&mut self, to: Option<Ipv4Addr>) {
        self.sockets -= 1;
        if let Some(there) = to.and_then(|to| self.to.get_mut(&to)) {
            *there -= 1;
            if *there == 0 {
                self.to.remove(&to.expect("it is in there"));
            }
        }
    }
}

/// All guests of this home together.
pub struct Everybody {
    counts: RefCell<Counts>,
    /// Bytes that go to them or that they send.
    speed: RefCell<Bucket>,
    lost: Cell<u64>,
    names: Names,
}

impl Everybody {
    /// `sockets`: at most so many may be open.
    pub fn new(sockets: impl Fn(usize) -> usize) -> Rc<Self> {
        let most = Most {
            sockets: sockets(ALL.sockets),
            ..ALL
        };
        Rc::new(Self {
            counts: RefCell::new(Counts::new(&most)),
            speed: RefCell::new(Bucket::new(0.0, LEAST_RATE as f64)),
            lost: Cell::new(0),
            names: Names::new(NAMES_AT_ONCE),
        })
    }

    /// For one more guest, where so many may be at the same time. Each of them has places that are there for him,
    /// however slow the names of all the others are.
    pub fn names(&self, guests: usize) -> Names {
        let his = NAMES_AT_ONCE / guests.max(1);
        self.names.with(his.clamp(1, NAMES_OF_ONE))
    }

    /// So many bytes a second from now on. What may go at once is little, so that it does not stand in the router.
    pub fn rate(&self, bytes: u64) {
        let rate = bytes.max(LEAST_RATE) as f64;
        let mut speed = self.speed.borrow_mut();
        (speed.a_second, speed.most) = (rate, (rate / 20.0).max(16_384.0));
        speed.left = speed.left.max(-rate);
    }

    /// Until when they have to wait, if they have to.
    pub fn waits(&self, now: Time) -> Option<Time> {
        let mut speed = self.speed.borrow_mut();
        (!speed.has(now)).then(|| speed.when().max(now + 1))
    }

    pub fn went(&self, bytes: usize) {
        self.speed.borrow_mut().take(bytes as f64);
    }

    /// So much came for one of them and was thrown away. The line of this home has carried it all the same, so it
    /// counts like the rest, but it holds the others up for a second at most.
    pub fn lost(&self, bytes: usize) {
        self.lost.set(self.lost.get() + bytes as u64);
        let mut speed = self.speed.borrow_mut();
        let least = speed.left.min(-speed.a_second);
        speed.left = (speed.left - bytes as f64).max(least);
    }

    /// What was lost since the last time.
    pub fn take_lost(&self) -> u64 {
        self.lost.take()
    }
}

/// One guest.
pub struct Limits {
    own: RefCell<Counts>,
    pub all: Rc<Everybody>,
}

impl Limits {
    pub fn new(all: &Rc<Everybody>) -> Rc<Self> {
        Rc::new(Self {
            own: RefCell::new(Counts::new(&ONE)),
            all: all.clone(),
        })
    }

    fn both<T>(&self, act: impl Fn(&mut Counts) -> T) -> (T, T) {
        let own = act(&mut self.own.borrow_mut());
        (own, act(&mut self.all.counts.borrow_mut()))
    }

    /// Somebody new is spoken to. He counts as silent until [`Limits::answered`].
    pub fn somebody_new(&self, now: Time) -> bool {
        let lets = self.both(|c| c.new.has(now) && c.silent.has(now)) == (true, true);
        if lets {
            self.both(|c| {
                c.new.take(1.0);
                c.silent.take(1.0);
            });
        }
        lets
    }

    /// He is there, or the guard has let nothing go there.
    pub fn answered(&self) {
        self.both(|c| c.silent.give_back());
    }

    pub fn name(&self, now: Time) -> bool {
        let lets = self.both(|c| c.names.has(now)) == (true, true);
        if lets {
            self.both(|c| c.names.take(1.0));
        }
        lets
    }

    /// One more socket; for a connection `to` is where it goes.
    pub fn socket(self: &Rc<Self>, to: Option<Ipv4Addr>) -> Option<Taken> {
        let lets = self.both(|c| c.lets_open(to)) == (true, true);
        lets.then(|| {
            self.both(|c| c.open(to));
            Taken(self.clone(), to)
        })
    }
}

/// An open socket of a guest. The next one has its place when this is gone.
pub struct Taken(Rc<Limits>, Option<Ipv4Addr>);

impl Drop for Taken {
    fn drop(&mut self) {
        self.0.both(|c| c.close(self.1));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const SECOND: Time = 1_000_000;
    const SHOP: Ipv4Addr = Ipv4Addr::new(203, 0, 113, 80);

    fn guest() -> (Rc<Everybody>, Rc<Limits>) {
        let all = Everybody::new(|most| most);
        let one = Limits::new(&all);
        (all, one)
    }

    /// The lists of our server count for a name and for an address, and neither is asked of anybody then.
    #[tokio::test]
    async fn what_is_on_a_list_is_not_reached() {
        use iogrid_anti_abuse::{InMemoryFilter, RulesetSnapshot};
        use iogrid_routing::egress::fake::{self, FakeNetwork};
        let on = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let (good, bad) = (
            Ipv4Addr::new(93, 184, 216, 34),
            Ipv4Addr::new(93, 184, 216, 35),
        );
        let mut network = FakeNetwork::default();
        for ip in [good, bad] {
            network.hosts.insert(ip.into(), on.local_addr().unwrap());
        }
        for name in ["good.example", "phish.example", "www.bad.example"] {
            let all = vec![vec![good.into()]];
            network.names.lock().unwrap().insert(name.into(), all);
        }
        let network = Arc::new(network);
        let guard = Arc::new(fake::guard(&network));
        let lists = InMemoryFilter::new();
        let snapshot = RulesetSnapshot {
            blocked_destinations: vec!["*.bad.example".into(), bad.to_string()],
            blocked_ports: vec![8443],
            ..Default::default()
        };
        lists.install(snapshot, ["phish.example".into()].into(), [].into());
        let home = for_guests(guard.clone(), Arc::new(lists))("one");

        // Without the owner's yes to guests nothing goes, whatever else they have said yes to.
        guard.let_own_devices(true);
        let no = home.connect(SocketAddrV4::new(good, 443)).await;
        assert_eq!(no.unwrap_err().kind(), io::ErrorKind::PermissionDenied);
        assert!(home.addresses("good.example").await.is_err());

        guard.let_guests(true);
        assert!(home.connect(SocketAddrV4::new(good, 443)).await.is_ok());
        assert_eq!(home.addresses("good.example").await.unwrap(), [good]);
        network.dialled.lock().unwrap().clear();
        for to in [
            (bad, 443),
            (good, 8443),
            (good, 25),
            (Ipv4Addr::new(192, 168, 1, 1), 80),
        ] {
            let no = home.connect(SocketAddrV4::new(to.0, to.1)).await;
            assert_eq!(
                no.unwrap_err().kind(),
                io::ErrorKind::PermissionDenied,
                "{to:?}"
            );
        }
        for (to, listed) in [
            ((good, 443), false),
            ((bad, 443), true),
            ((good, 8443), true),
        ] {
            assert_eq!(
                home.is_listed(SocketAddrV4::new(to.0, to.1)),
                listed,
                "{to:?}"
            );
        }
        let home_itself = home.connect(SocketAddrV4::new(HOME, 80)).await;
        assert_eq!(
            home_itself.unwrap_err().kind(),
            io::ErrorKind::ConnectionRefused
        );
        *network.lookups.lock().unwrap() = 0;
        for name in [
            "phish.example",
            "PHISH.example",
            "www.bad.example",
            "bad.example",
        ] {
            let no = home.addresses(name).await;
            assert!(matches!(no, Err(EgressError::Blocked("listed"))), "{name}");
        }
        assert!(network.dialled.lock().unwrap().is_empty());
        assert_eq!(*network.lookups.lock().unwrap(), 0);
    }

    /// The lists can say how often one may ask. That is for each guest, and not for all of them as if they were one.
    #[test]
    fn a_guest_at_their_limit_takes_nothing_from_the_others() {
        use iogrid_anti_abuse::{InMemoryFilter, RulesetSnapshot};
        let lists = InMemoryFilter::new();
        let snapshot = RulesetSnapshot {
            per_customer_rpm: 2,
            ..Default::default()
        };
        lists.install(snapshot, [].into(), [].into());
        let guard = Arc::new(EgressGuard::new("https://api.example.com", None));
        let each = for_guests(guard, Arc::new(lists));
        let (one, two) = (each("one"), each("two"));
        let shop = SocketAddrV4::new(SHOP, 443);
        let says = |guest: &Arc<dyn Outside>| [(); 3].map(|()| guest.is_listed(shop));
        assert_eq!(says(&one), [false, false, true]);
        assert_eq!(says(&two), [false, false, true]);
    }

    #[test]
    fn a_scan_comes_to_a_few_targets() {
        let (all, one) = guest();
        let mut reached = (0..100_000).filter(|_| one.somebody_new(1)).count();
        assert_eq!(reached, 60);
        // For ten minutes it goes on as fast as it can.
        for ms in 0..600_000 {
            reached += usize::from(one.somebody_new(ms * 1000));
        }
        assert!((200..=211).contains(&reached), "{reached}");
        // Many together get no more than twice of that.
        let others: Vec<_> = (0..20).map(|_| Limits::new(&all)).collect();
        let now = 601 * SECOND;
        let reached = others
            .iter()
            .map(|one| (0..1000).filter(|_| one.somebody_new(now)).count());
        assert!(reached.sum::<usize>() <= 120);
    }

    #[test]
    fn who_speaks_with_those_that_answer_notices_little() {
        let (_, one) = guest();
        let mut reached = 0;
        for ms in 0..60_000 {
            if one.somebody_new(ms * 1000) {
                one.answered();
                reached += 1;
            }
        }
        assert!((700..=721).contains(&reached), "{reached}");
    }

    #[test]
    fn so_many_sockets_and_no_more() {
        let (all, one) = guest();
        let mut open: Vec<_> = (0..1000).map_while(|_| one.socket(Some(SHOP))).collect();
        assert_eq!(open.len(), 64);
        open.extend((0..1000).map_while(|_| one.socket(None)));
        assert_eq!(open.len(), 200);
        let others: Vec<_> = (0..20).map(|_| Limits::new(&all)).collect();
        for other in &others {
            open.extend((0..1000).map_while(|_| other.socket(Some(SHOP))));
        }
        assert_eq!(open.len(), 264, "one address has 128 at most");
        for other in &others {
            open.extend((0..1000).map_while(|_| other.socket(None)));
        }
        assert_eq!(open.len(), 1000);
        drop(open);
        assert_eq!(all.counts.borrow().sockets, 0);
        assert!(all.counts.borrow().to.is_empty());
        assert!(one.socket(Some(SHOP)).is_some());
    }

    #[test]
    fn the_speed_is_the_one_that_was_set() {
        let all = Everybody::new(|most| most);
        all.rate(1_000_000);
        let (mut now, mut bytes) = (1, 0);
        while now < 10 * SECOND {
            match all.waits(now) {
                Some(at) => now = at,
                None => {
                    all.went(1400);
                    bytes += 1400;
                }
            }
        }
        assert!((9_990_000..10_070_000).contains(&bytes), "{bytes}");
        // What was lost counts too, but holds everybody up for a second at most.
        all.lost(100_000);
        let at = all.waits(now).unwrap();
        assert!(
            (SECOND / 10..SECOND / 8).contains(&(at - now)),
            "{}",
            at - now
        );
        all.lost(50_000_000);
        let at = all.waits(now).unwrap();
        assert!((SECOND..SECOND + 10).contains(&(at - now)), "{}", at - now);
        assert_eq!((all.take_lost(), all.take_lost()), (50_100_000, 0));
        // Nothing is not a speed: it goes on, slowly.
        all.rate(0);
        assert!(all.waits(now + 2 * SECOND).is_none());
    }
}
