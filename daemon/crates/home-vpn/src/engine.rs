//! Brings the parts together, on one thread: what comes from the sockets and from our server goes through WireGuard into
//! the connections of its device, and what those have to send goes back the best way there is.

use std::cell::{Cell, RefCell};
use std::collections::{HashMap, HashSet, VecDeque};
use std::net::{IpAddr, Ipv6Addr, SocketAddr};
use std::rc::Rc;
use std::sync::Arc;
use std::time::Duration;

use base64::prelude::{Engine as _, BASE64_STANDARD};
use boringtun::noise::rate_limiter::RateLimiter;
use boringtun::noise::{Tunn, TunnResult};
use boringtun::x25519::{PublicKey, StaticSecret};
use bytes::Bytes;
use serde_json::json;
use tokio::sync::{mpsc, watch, Notify};

use crate::budget::{Budget, Strangers};
use crate::clock::{took, Step};
use crate::customers::{Customer, OnlyTheDesk};
use crate::gives_way::GivesWay;
use crate::guests::{Bucket, Everybody, Limits, MEMORY};
use crate::outside::{flow, Names, Outside, Ports, Shared, NAMES_AT_ONCE};
use crate::paths::{is_elsewhere, is_outside, Do, Paths, Place, LONG};
use crate::seal::{is_sealed, question, End, Keys, Once, Question, Words, MOST_ADDRESSES};
use crate::server::{self, Access, Event, FromServer, Line, Meet, MESSAGE};
use crate::socket::{Received, Sender, Socket};
use crate::stack::{Came, Stack};
use crate::state::State;
use crate::stun;
use crate::tcp::Time;
use crate::{Brings, Clock, Config, DeviceStatus, GuestStatus, Open, Status, Takes};

const MS: Time = 1000;
const S: Time = 1000 * MS;
/// An introduction that a newer one has replaced still takes what was on the way.
const OLD: Time = 10 * S;
/// How long a device's connections wait for it when it is gone.
const WAITS: Time = 300 * S;
/// A guest's place is needed for others.
const GUEST_WAITS: Time = 60 * S;
/// Introductions of the own devices, and of one guest.
const MOST_CONNS: usize = 64;
const MOST_GUEST_CONNS: usize = 4;
/// Addresses that one guest may name at once, and places that he may ask from.
const MOST_GUEST_ADDRESSES: usize = 6;
const MOST_GUEST_PLACES: usize = 256;
/// Greetings a second. Each one costs the home a good deal more than the one who sends it.
const GREETINGS: u64 = 100;
const GUEST_GREETINGS: u64 = 10;
/// How often our address outside is asked for. Many routers forget a port after 30 seconds.
const STUN_EVERY: Time = 25 * S;
const STUN_HOLDS: Time = 70 * S;
const LOOK_EVERY: Time = 5 * S;
/// Behind a router that gives each other end a new port, so many sockets ask the device, after the ordinary tries, and
/// wait so long for it to guess one of them.
const HELPERS: usize = 256;
const HELP_AFTER: Time = 700 * MS;
const HELP_HOLDS: Time = 12 * S;
const HELP_AGAIN: Time = 60 * S;
/// Packets of one device before the next one has its turn.
const TURN: usize = 64;
/// So long a device may be silent.
const SILENT: Time = 900 * S;

/// Who is at the other end.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Who {
    /// A device of the owner.
    Own,
    Guest,
    /// The door of a customer.
    Customer,
}

/// One introduction by our server.
struct Conn {
    device: String,
    who: Who,
    /// What this one says about addresses is not believed, and they hear none of this house.
    stranger: bool,
    /// Each one but the own devices has one of their own, so that none keeps the others out.
    limiter: Arc<RateLimiter>,
    keys: Keys,
    theirs: PublicKey,
    psk: [u8; 32],
    slot: u32,
    tunn: Tunn,
    /// Data has come through it, so the device has it too.
    confirmed: bool,
    ends_at: Option<Time>,
    /// The last sign of the device.
    heard_at: Time,
    paths: Paths,
    look_at: Time,
    help_at: Time,
    /// Many sockets have asked there and wait.
    helped: bool,
    /// The number of our last question, and those of the device that have come.
    asked: u32,
    came: Once,
    message: Vec<u8>,
}

impl Conn {
    /// Seals the next question, since when this home is in its network with it.
    fn ask(&mut self, question: Question, since: u32, long: bool) -> Vec<u8> {
        self.asked += 1;
        let words = Words::Ask {
            question,
            since,
            number: self.asked,
        };
        self.keys.seal(&words, if long { LONG } else { 0 })
    }
}

struct Device {
    who: Who,
    /// Empty for everybody but the own devices.
    name: String,
    /// Only a customer has one.
    customer: Option<Arc<dyn Customer>>,
    shared: Shared,
    ports: Ports,
    /// The introduction whose keys are used.
    conn: Option<u32>,
    /// The last one. What goes to our server is always by it, since the server knows no older one for sure.
    newest: u32,
    /// Its packets have come by our server, which lets nobody's through but those of its own visit. Everybody else hears
    /// this home only directly.
    by_server: bool,
    /// Since when the device is in its network.
    since: Option<u32>,
    /// The way that its connections and our server know of.
    told: (u32, Option<Place>),
    /// The address of this computer from which the packets leave that go directly.
    from: Option<IpAddr>,
    alone_since: Time,
    /// The bytes inside of the tunnel, from there and to there.
    came: u64,
    went: u64,
    /// The own devices have 0 and always the first turn; of the guests the one who has waited longest comes next.
    turn: u64,
    /// How often a guest may say where he is.
    says: Bucket,
    budget: Budget,
}

impl Device {
    fn is_guest(&self) -> bool {
        self.who == Who::Guest
    }

    fn end(&self) {
        self.shared.stack.borrow_mut().end();
        self.ports.end();
    }
}

#[derive(Default)]
struct Stun {
    servers: Vec<SocketAddr>,
    asked: HashMap<stun::Id, usize>,
    tries: u8,
    next_at: Time,
    /// The round that runs: when it began, and when nobody answers any more.
    began: Time,
    over_at: Option<Time>,
    /// For each server, the address that it sees and when it said so.
    seen: HashMap<usize, (SocketAddr, Time)>,
}

/// How others can come to this home: docs/contracts/direct-v1.md, section 3.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct Reach {
    reach: &'static str,
    v6: bool,
}

struct Engine {
    clock: Clock,
    config: Arc<Config>,
    open: Rc<Cell<Open>>,
    /// What our server has heard of that.
    told: Rc<Cell<Takes>>,
    everybody: Rc<Everybody>,
    strangers: Strangers,
    gives_way: GivesWay,
    turns: u64,
    guest_bytes: u64,
    brings: Brings,
    secret: StaticSecret,
    limiter: Arc<RateLimiter>,
    state: State,
    sender: Sender,
    line: Rc<RefCell<Option<Line>>>,
    wake: Rc<Notify>,
    conns: HashMap<u32, Conn>,
    slots: u32,
    by_slot: HashMap<u32, u32>,
    by_place: HashMap<Place, u32>,
    /// Many sockets are open, until then.
    help_ends: Option<Time>,
    devices: HashMap<String, Device>,
    stun: Stun,
    /// None until it is measured.
    reach: Rc<Cell<Option<Reach>>>,
    inner: Vec<IpAddr>,
    mapped: Option<SocketAddr>,
    observed: VecDeque<SocketAddr>,
    here: u32,
    here_was: (bool, Vec<SocketAddr>),
    /// Since when this home is in its network, in seconds since 1970, so that it is higher after a new start as well.
    since: u32,
    look_at: Time,
    second_at: Time,
    alone_since: Option<Time>,
    plain: Box<[u8]>,
    sealed: Box<[u8]>,
    status: watch::Sender<Status>,
}

/// Runs as long as the home is open for anybody.
pub async fn run(
    config: Arc<Config>,
    status: watch::Sender<Status>,
    mut opens: watch::Receiver<Open>,
) {
    let open = Rc::new(Cell::new(*opens.borrow_and_update()));
    let told: Rc<Cell<Takes>> = Rc::default();
    let guest_bytes = status.borrow().guest_bytes;
    let state = State::open(config.state.clone());
    let mut sender = Sender::default();
    match config.sockets(state.port) {
        Ok(sockets) => sender.sockets = sockets,
        Err(error) => tracing::warn!(%error, "no socket for the VPN: nobody can come in"),
    }
    let (events, mut said) = mpsc::unbounded_channel();
    let line = Rc::default();
    let wake: Rc<Notify> = Rc::default();
    let secret = StaticSecret::from(config.key);
    let public = PublicKey::from(&secret);
    let reach: Rc<Cell<Option<Reach>>> = Rc::default();
    let hello = {
        let (open, told, version) = (open.clone(), told.clone(), config.version.clone());
        let reach = reach.clone();
        move || {
            let mut hello = json!({
                "t": "home", "v": 1,
                "key": BASE64_STANDARD.encode(public.as_bytes()),
                "version": version,
                // No guest goes where the lists of bad hosts say no: else our server brings none.
                "lists": true,
            });
            let takes = open.get().takes();
            let nothing = Takes::default();
            if told.replace(takes) != nothing || takes != nothing {
                hello["takes"] = takes.guests.into();
                hello["only_guests"] = takes.only_guests.into();
                hello["waits"] = takes.waits.into();
                hello["customers"] = takes.customers.into();
            }
            if let Some(Reach { reach, v6 }) = reach.get() {
                (hello["reach"], hello["v6"]) = (reach.into(), v6.into());
            }
            hello
        }
    };
    let access = Access {
        server: config.server.clone(),
        credential: config.credential.clone(),
        hello: Box::new(hello),
    };
    let keeps =
        tokio::task::spawn_local(server::keep(access, Rc::clone(&line), events, wake.clone()));
    // The router is asked for a port when our server is there for the first time, without which nobody would use one,
    // and while somebody may come: a computer that waits may be in a network that is not its owner's.
    let mut greeted = false;
    let mut router: Option<portmapper::Client> = None;
    let mut mapped = None;

    let mut engine = Engine {
        clock: config.clock,
        limiter: Arc::new(RateLimiter::new(&public, GREETINGS)),
        config,
        open,
        told,
        everybody: Everybody::new(crate::helpers),
        strangers: Strangers::default(),
        gives_way: GivesWay::default(),
        turns: 0,
        guest_bytes,
        brings: Brings::Unknown,
        secret,
        state,
        sender,
        line,
        wake: wake.clone(),
        conns: HashMap::new(),
        slots: 0,
        by_slot: HashMap::new(),
        by_place: HashMap::new(),
        help_ends: None,
        devices: HashMap::new(),
        stun: Stun::default(),
        reach,
        inner: Vec::new(),
        mapped: None,
        observed: VecDeque::new(),
        here: 0,
        here_was: Default::default(),
        since: seconds(),
        look_at: 0,
        second_at: 0,
        alone_since: None,
        plain: vec![0; 2048].into(),
        sealed: vec![0; 64 << 10].into(),
        status,
    };
    engine.remember_port();
    engine.opened(engine.open.get());
    let mut received = Received::default();
    let mut stun_servers = tokio::task::JoinSet::new();
    loop {
        let wants = greeted && engine.open.get().lets_in();
        if wants && router.is_none() {
            router = engine.config.router(&engine.sender);
            mapped = router.as_ref().map(|r| r.watch_external_address());
        } else if let Some(router) = router.take_if(|_| !wants) {
            router.deactivate();
            (mapped, engine.mapped) = (None, None);
        }
        let now = engine.clock.now();
        let more = engine.work(now);
        let until = if more { now } else { engine.wakes(now) };
        let which = tokio::select! {
            biased;
            changed = opens.changed() => {
                let is = *opens.borrow_and_update();
                if changed.is_err() || !is.any() {
                    break;
                }
                engine.opened(is);
                None
            }
            // Others have their turn, too, when there is always something to send.
            () = engine.clock.until(until) => None,
            () = wake.notified() => None,
            () = engine.sender.writable() => None,
            n = engine.sender.readable() => Some(n),
            Some(event) = said.recv() => {
                if let Event::Said(FromServer::Welcome { stun, .. }) = &event {
                    look_up(&mut stun_servers, stun);
                    greeted = true;
                }
                engine.event(event);
                while let Ok(event) = said.try_recv() {
                    engine.event(event);
                }
                None
            }
            Some(Ok(found)) = stun_servers.join_next() => {
                engine.stun_servers(found);
                None
            }
            Ok(()) = changed(&mut mapped) => {
                let at = mapped.as_mut().and_then(|m| *m.borrow_and_update());
                engine.mapped = at.map(Into::into);
                None
            }
        };
        if more {
            tokio::task::yield_now().await;
        }
        // Whatever it was: what lies there is taken along.
        for i in which.map_or(0..engine.sender.all().count(), |w| w..w + 1) {
            for _ in 0..4 {
                let Some((socket, s)) = engine.sender.all().nth(i) else {
                    break;
                };
                let Ok(n) = s.receive(&mut received) else {
                    break;
                };
                for (from, datagram) in received.datagrams(n) {
                    let at = SocketAddr::new(from.ip().to_canonical(), from.port());
                    engine.datagram(Place { socket, at }, datagram);
                }
            }
        }
    }
    engine.bye();
    keeps.abort();
    if let Some(router) = router {
        router.deactivate();
    }
}

fn seconds() -> u32 {
    let since = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH);
    since.map_or(1, |d| d.as_secs() as u32)
}

async fn changed<T>(watch: &mut Option<watch::Receiver<T>>) -> Result<(), watch::error::RecvError> {
    match watch {
        Some(watch) => watch.changed().await,
        None => std::future::pending().await,
    }
}

fn look_up(tasks: &mut tokio::task::JoinSet<Vec<SocketAddr>>, names: &[String]) {
    tasks.abort_all();
    *tasks = tokio::task::JoinSet::new();
    let names: Vec<_> = names.iter().take(4).cloned().collect();
    tasks.spawn(async move {
        let mut all = Vec::new();
        for name in names {
            if let Ok(found) = tokio::net::lookup_host(&name).await {
                let found: Vec<_> = found.collect();
                // One address of each kind is enough.
                all.extend(found.iter().find(|a| a.is_ipv4()));
                all.extend(found.iter().find(|a| a.is_ipv6()));
            }
        }
        all
    });
}

impl Engine {
    fn now(&self) -> Time {
        self.clock.now()
    }

    /// The same port each time: the router then has the same one open.
    fn remember_port(&mut self) {
        if let Some(port) = self.sender.sockets.first().map(Socket::port) {
            self.state.set_port(port);
        }
    }

    // ---- For whom it is open ----

    fn opened(&mut self, is: Open) {
        let was = self.open.replace(is);
        if let Some(guests) = is.guests {
            crate::more_files();
            self.gives_way.most(guests.rate);
            self.everybody.rate(self.gives_way.rate());
        }
        self.out(|_, device| match device.who {
            Who::Own => was.own && !is.own,
            Who::Guest => was.guests.is_some() && is.guests.is_none(),
            Who::Customer => was.customers && !is.customers,
        });
        self.tell_takes();
    }

    /// Our server hears it when it has changed since the last time.
    fn tell_takes(&self) {
        let takes = self.open.get().takes();
        if self.line.borrow().is_some() && self.told.replace(takes) != takes {
            self.say(&json!({
                "t": "takes", "takes": takes.guests, "only_guests": takes.only_guests,
                "waits": takes.waits, "customers": takes.customers,
            }));
        }
    }

    // ---- Our server says something ----

    fn event(&mut self, event: Event) {
        let now = self.now();
        match event {
            Event::Said(FromServer::Welcome {
                devices,
                guests,
                shares,
                why,
                ..
            }) => {
                self.alone_since = None;
                self.brings = match (shares, why.as_str()) {
                    (true, _) => Brings::Yes,
                    (false, "not_offered") => Brings::NotHere,
                    (false, _) => Brings::NotYet,
                };
                if let Some(devices) = devices {
                    self.part_if(now, |conn| {
                        conn.who == Who::Own && !devices.contains(&conn.device)
                    });
                    self.state
                        .keep(|device| devices.iter().any(|d| d == device));
                }
                self.out(|id, device| device.is_guest() && !guests.iter().any(|g| g == id));
                self.tell_takes();
            }
            Event::Said(FromServer::Meet(meet)) => {
                let conn = meet.conn;
                if let Err(why) = self.meet(now, meet) {
                    tracing::warn!(why, "a device was not let in");
                    self.say(&json!({"t": "no", "conn": conn, "why": why}));
                }
            }
            Event::Said(FromServer::Gone { conn }) => self.part(now, conn),
            Event::Said(FromServer::Removed { device }) => {
                self.out(|id, d| d.is_guest() && id == device);
                self.part_if(now, |conn| conn.device == device);
                self.state.keep(|d| d != device);
            }
            Event::Said(FromServer::Stop) => {
                // The owner has said it to us. It is so at once, and written down before we say that it is.
                let is = Open {
                    guests: None,
                    ..self.open.get()
                };
                self.opened(is);
                if (self.config.stop)() {
                    self.say(&json!({"t": "stopped"}));
                }
            }
            Event::Said(FromServer::Other) => {}
            Event::Packets(message) => self.message(&message),
            Event::Lost => self.alone_since = Some(now),
        }
    }

    fn say(&self, words: &serde_json::Value) {
        if let Some(line) = &*self.line.borrow() {
            line.say(words);
        }
    }

    fn meet(&mut self, now: Time, meet: Meet) -> Result<(), &'static str> {
        let Meet {
            conn: id,
            key,
            psk,
            mut device,
            name,
            guest,
            pass,
            at,
        } = meet;
        let bytes =
            |s: &str| -> Option<[u8; 32]> { BASE64_STANDARD.decode(s).ok()?.try_into().ok() };
        let theirs = PublicKey::from(bytes(&key).ok_or("bad_key")?);
        let psk = bytes(&psk).ok_or("bad_key")?;
        if device.is_empty() || device.len() > 100 {
            return Err("busy");
        }
        let who = match (pass.is_empty(), guest) {
            (false, _) => Who::Customer,
            (true, true) => Who::Guest,
            (true, false) => Who::Own,
        };
        if who == Who::Customer {
            // By the key and not by what our server calls them: nobody comes into the connections of another one.
            device = format!("door:{}", BASE64_STANDARD.encode(theirs.as_bytes()));
        }
        // Nobody becomes another kind by the name of somebody who is here.
        let there = self.devices.get(&device);
        if there.is_some_and(|d| d.who != who) {
            return Err("other_key");
        }
        let mut customer = None;
        match who {
            Who::Own if self.open.get().own => {}
            Who::Own => return Err("busy"),
            Who::Guest => self.room_for(&device)?,
            Who::Customer => {
                let all = self.config.customers.as_ref();
                let all = all.filter(|_| self.open.get().customers).ok_or("busy")?;
                customer = Some(all.admit(&pass, theirs.as_bytes()).ok_or("pass")?);
            }
        }
        let stranger = who != Who::Own && !customer.as_ref().is_some_and(|c| c.is_own());
        let same = |c: &Conn| c.who == who && (who == Who::Own || c.device == device);
        let most = if who == Who::Own {
            MOST_CONNS
        } else {
            MOST_GUEST_CONNS
        };
        if self.conns.values().filter(|c| same(c)).count() >= most {
            let all = self.conns.iter().filter(|(_, c)| same(c));
            if let Some(oldest) = all.min_by_key(|(_, c)| c.heard_at).map(|(id, _)| *id) {
                self.part(now, oldest);
            }
        }
        // Our server introduces a device; which key it has, this home remembers by itself. Of guests and of customers
        // it remembers nothing.
        if who == Who::Own && !self.state.is_known(&device, theirs.as_bytes()) {
            return Err("other_key");
        }
        let keys = Keys::new(End::Home, &self.secret, &theirs, &psk).ok_or("bad_key")?;
        self.slots = (self.slots + 1) & 0x00ff_ffff;
        let slot = self.slots;
        let limiter = if who == Who::Own {
            self.limiter.clone()
        } else {
            let public = PublicKey::from(&self.secret);
            Arc::new(RateLimiter::new(&public, GUEST_GREETINGS))
        };
        // A new introduction does not begin it anew.
        let budget = match self.devices.get(&device) {
            Some(known) => known.budget.clone(),
            None => self.strangers.one_more(),
        };
        let conn = Conn {
            device: device.clone(),
            who,
            stranger,
            tunn: self.tunn(&theirs, psk, slot, &limiter),
            limiter,
            keys,
            theirs,
            psk,
            slot,
            confirmed: false,
            ends_at: None,
            heard_at: now,
            paths: if stranger {
                Paths::stranger(now, at.parse().ok(), budget.clone())
            } else {
                Paths::own(now)
            },
            look_at: now,
            help_at: now + HELP_AFTER,
            helped: false,
            asked: 0,
            came: Once::default(),
            message: Vec::new(),
        };
        self.by_slot.insert(slot, id);
        self.conns.insert(id, conn);
        let name: String = name.chars().filter(|c| !c.is_control()).take(60).collect();
        let shared = || {
            let (stack, outside, names, limits) = match (who, &customer) {
                (Who::Guest, _) => (
                    Stack::small(MEMORY),
                    (self.config.outside_for_guests)(&device),
                    self.everybody
                        .names(self.open.get().guests.map_or(1, |g| g.most)),
                    Some(Limits::new(&self.everybody)),
                ),
                (_, Some(customer)) => (
                    Stack::default(),
                    only_the_desk(customer),
                    Names::new(1),
                    None,
                ),
                _ => {
                    let names = Names::new(NAMES_AT_ONCE);
                    (Stack::default(), self.config.outside.clone(), names, None)
                }
            };
            Shared {
                stack: Rc::new(RefCell::new(stack)),
                wake: self.wake.clone(),
                clock: self.clock,
                outside,
                names,
                limits,
            }
        };
        let known = self.devices.entry(device.clone());
        let known = known.or_insert_with(|| Device {
            who,
            name: String::new(),
            customer: None,
            shared: shared(),
            ports: Ports::default(),
            conn: None,
            newest: id,
            by_server: false,
            since: None,
            told: (0, None),
            from: None,
            alone_since: now,
            came: 0,
            went: 0,
            turn: u64::from(who == Who::Guest),
            says: Bucket::new(10.0, 0.5),
            budget,
        });
        if who == Who::Own {
            known.name = name;
        }
        if let Some(customer) = customer {
            // What is open goes on, and what begins from now on is under the new pass.
            known.shared.outside = only_the_desk(&customer);
            known.customer = Some(customer);
        }
        known.newest = id;
        self.say_where(id);
        Ok(())
    }

    /// Whether one more guest may come in. One who is away gives way.
    fn room_for(&mut self, guest: &str) -> Result<(), &'static str> {
        let most = self.open.get().guests.ok_or("busy")?.most;
        let guests = || self.devices.iter().filter(|(_, d)| d.is_guest());
        if self.devices.contains_key(guest) || guests().count() < most {
            return Ok(());
        }
        let here: HashSet<_> = self.conns.values().map(|c| &c.device).collect();
        let away = guests().filter(|(id, _)| !here.contains(id));
        let away = away.min_by_key(|(_, d)| d.alone_since);
        let away = away.map(|(id, _)| id.clone()).ok_or("busy")?;
        self.out(|id, _| id == away);
        Ok(())
    }

    fn tunn(
        &self,
        theirs: &PublicKey,
        psk: [u8; 32],
        slot: u32,
        limiter: &Arc<RateLimiter>,
    ) -> Tunn {
        let limiter = Some(limiter.clone());
        Tunn::new(self.secret.clone(), *theirs, Some(psk), None, slot, limiter)
    }

    fn part_if(&mut self, now: Time, which: impl Fn(&Conn) -> bool) {
        let all = self.conns.iter().filter(|(_, c)| which(c));
        let all: Vec<_> = all.map(|(id, _)| *id).collect();
        for id in all {
            self.part(now, id);
        }
    }

    fn part(&mut self, now: Time, id: u32) {
        let Some(conn) = self.conns.remove(&id) else {
            return;
        };
        self.by_slot.remove(&conn.slot);
        self.by_place.retain(|_, c| *c != id);
        // The newest of the others takes its place.
        let next = self
            .conns
            .iter()
            .filter(|(_, c)| c.device == conn.device && c.confirmed)
            .map(|(id, _)| *id)
            .max();
        if let Some(device) = self.devices.get_mut(&conn.device) {
            if device.newest == id {
                let left = self.conns.iter().filter(|(_, c)| c.device == conn.device);
                device.newest = left.map(|(id, _)| *id).max().unwrap_or(0);
            }
            if device.conn == Some(id) {
                device.conn = next;
                device.alone_since = now;
            }
        }
    }

    // ---- Addresses ----

    /// A stranger hears only what every website sees of this home: not how it looks inside, and not that this computer
    /// has one more address.
    fn addresses(&self, now: Time, for_stranger: bool) -> (bool, Vec<SocketAddr>) {
        let mut all = Vec::new();
        for ip in self.inner.iter().filter(|_| !for_stranger) {
            let socket = &self.sender.sockets.get(usize::from(ip.is_ipv6()));
            all.extend(socket.map(|s| SocketAddr::new(*ip, s.port())));
        }
        all.extend(self.six().filter(|_| for_stranger));
        all.extend(self.mapped);
        let seen = || {
            let fresh = |s: &&(SocketAddr, Time)| now.saturating_sub(s.1) < STUN_HOLDS;
            self.stun.seen.values().filter(fresh).map(|s| s.0)
        };
        all.extend(seen());
        all.extend(self.observed.iter());
        let mut known = HashSet::new();
        all.retain(|a| known.insert(*a) && (!for_stranger || is_outside(a)));
        all.truncate(MOST_ADDRESSES);
        let ports: HashSet<_> = seen().filter(SocketAddr::is_ipv4).collect();
        (ports.len() > 1, all)
    }

    /// Where packets for the internet leave by IPv6.
    fn six(&self) -> Option<SocketAddr> {
        let six = self.sender.sockets.get(1)?;
        // No router puts another address there, so it is the one that is seen. Any in the internet will do.
        let internet = SocketAddr::from((Ipv6Addr::new(0x2000, 0, 0, 0, 0, 0, 0, 1), 443));
        let ip = self.config.leaves_from(internet)?;
        Some(SocketAddr::new(ip, six.port()))
    }

    /// Tells our server how others can come to this home, as soon as that is known and when it has changed. `over`:
    /// nobody else of this round answers any more.
    fn measured(&mut self, over: bool) {
        let stun = &self.stun;
        let asked = stun.servers.iter().enumerate();
        let asked: Vec<_> = asked.filter(|(_, s)| s.is_ipv4()).map(|a| a.0).collect();
        let seen = asked.iter().filter_map(|i| stun.seen.get(i));
        let seen: Vec<_> = seen.filter(|s| s.1 >= stun.began).map(|s| s.0).collect();
        let Some(reach) = stun::reach(&seen, asked.len(), over) else {
            return;
        };
        let v6 = self.six().is_some_and(|at| is_outside(&at));
        let is = Some(Reach { reach, v6 });
        if self.reach.replace(is) != is {
            self.say(&json!({"t": "reach", "reach": reach, "v6": v6}));
        }
    }

    /// Tells each device when something about our addresses has changed.
    fn look_where(&mut self, now: Time) {
        let is = self.addresses(now, false);
        let mut sorted = is.clone();
        sorted.1.sort();
        if sorted == self.here_was {
            return;
        }
        self.here_was = sorted;
        self.here += 1;
        let all: Vec<_> = self.conns.keys().copied().collect();
        for id in all {
            self.say_where(id);
        }
    }

    fn say_where(&mut self, id: u32) {
        let Some(stranger) = self.conns.get(&id).map(|c| c.stranger) else {
            return;
        };
        let (hard, addresses) = self.addresses(self.now(), stranger);
        self.here += 1;
        let number = self.here;
        let conn = self.conns.get_mut(&id).expect("it is there");
        let words = Words::Here {
            since: self.since,
            number,
            hard,
            many: conn.helped,
            addresses,
        };
        let sealed = conn.keys.seal(&words, 0);
        server::put(&mut conn.message, id, &sealed);
        if let Some((place, _)) = conn.paths.used() {
            self.sender.put(place, sealed.len(), |to| {
                to.copy_from_slice(&sealed);
                sealed.len()
            });
        }
    }

    fn stun_servers(&mut self, found: Vec<SocketAddr>) {
        self.stun = Stun {
            servers: found,
            ..Default::default()
        };
    }

    fn ask_stun(&mut self, now: Time) {
        if self.stun.servers.is_empty() || now < self.stun.next_at || self.line.borrow().is_none() {
            return;
        }
        if self.stun.tries == 0 {
            self.stun.asked.clear();
            (self.stun.began, self.stun.over_at) = (now, None);
        }
        let answered: Vec<_> = self
            .stun
            .seen
            .iter()
            .filter(|(_, s)| now.saturating_sub(s.1) < 2 * S)
            .map(|(i, _)| *i)
            .collect();
        for (i, server) in self.stun.servers.iter().enumerate() {
            let v6 = server.is_ipv6();
            if (self.stun.tries > 0 && answered.contains(&i))
                || (v6 && self.sender.sockets.len() < 2)
            {
                continue;
            }
            let id: stun::Id = rand::random();
            self.stun.asked.insert(id, i);
            self.sender.put((*server).into(), 20, |to| {
                to.copy_from_slice(&stun::question(&id));
                20
            });
        }
        self.stun.tries += 1;
        self.stun.next_at = now
            + match self.stun.tries {
                1 => 300 * MS,
                2 => 800 * MS,
                _ => {
                    self.stun.tries = 0;
                    self.stun.over_at = Some(now + S);
                    // At most a few seconds of difference, so that not all homes ask together.
                    STUN_EVERY - u64::from(rand::random::<u16>()) * 50
                }
            };
    }

    /// While guests are here: what the home itself needs of its line, seen by how long a question takes.
    fn look_at_line(&mut self, now: Time) {
        let Some(id) = self.gives_way.asks(now) else {
            return;
        };
        self.everybody.rate(self.gives_way.rate());
        if let Some(server) = self.stun.servers.iter().find(|s| s.is_ipv4()) {
            self.sender.put((*server).into(), 20, |to| {
                to.copy_from_slice(&stun::question(&id));
                20
            });
        }
    }

    fn look_at_interfaces(&mut self, now: Time) {
        let inner = self.config.own_addresses();
        if inner == self.inner {
            return;
        }
        self.inner = inner;
        // One more address, of another program's network for example, changes nothing for packets that leave as before.
        let mut direct = self
            .devices
            .values()
            .filter_map(|d| Some((used(&self.conns, d)?.0, d.from)))
            .peekable();
        let as_before = direct.peek().is_some()
            && direct.all(|(to, from)| from.is_some() && self.config.leaves_from(to.at) == from);
        if as_before {
            for conn in self.conns.values_mut() {
                conn.paths.look_again(now);
                conn.look_at = now;
            }
        } else {
            tracing::info!("this computer is in another network: looking for the direct way again");
            self.observed.clear();
            self.stun.seen.clear();
            self.gives_way.moved();
            self.since = seconds().max(self.since + 1);
            for conn in self.conns.values_mut() {
                conn.paths.we_have_moved(now);
                conn.look_at = now;
            }
        }
        (self.stun.tries, self.stun.next_at) = (0, now);
    }

    // ---- Something has come ----

    /// All packets of one message of our server.
    fn message(&mut self, message: &Bytes) {
        let Some((id, packets)) = server::packets(message) else {
            return;
        };
        for packet in packets {
            if is_sealed(packet) {
                self.sealed(None, Some(id), packet);
            } else if packet.first() == Some(&1) {
                self.tunnel(id, None, packet);
            } else if let Some(other) = self.named(packet) {
                // The device may still have the keys of the introduction before this one.
                let device = |id| self.conns.get(&id).map(|c| &c.device);
                if device(other) == device(id) {
                    self.tunnel(other, None, packet);
                }
            }
        }
    }

    fn datagram(&mut self, from: Place, datagram: &mut [u8]) {
        if is_sealed(datagram) {
            self.sealed(Some(from), None, datagram);
        } else if stun::is_stun(datagram) {
            self.stun_answer(datagram);
        } else if datagram.len() >= 16 && (1..=4).contains(&datagram[0]) && datagram[1..4] == [0; 3]
        {
            let id = match datagram[0] {
                // The first message of a greeting names nobody that is seen before its key is opened. The place is
                // known by the questions that went before it.
                1 => self.by_place.get(&from).copied(),
                _ => self.named(datagram),
            };
            if let Some(id) = id {
                self.tunnel(id, Some(from), datagram);
            }
        }
    }

    /// The introduction whose number a packet of WireGuard has in it.
    fn named(&self, packet: &[u8]) -> Option<u32> {
        let at = if packet.first() == Some(&2) { 8 } else { 4 };
        self.by_slot.get(&slot(packet, at)?).copied()
    }

    fn stun_answer(&mut self, datagram: &[u8]) {
        let Some((id, seen)) = stun::read(datagram) else {
            return;
        };
        let now = self.now();
        if self.gives_way.answered(now, &id, self.guest_bytes) {
            self.everybody.rate(self.gives_way.rate());
        } else if let Some(server) = self.stun.asked.remove(&id) {
            self.stun.seen.insert(server, (seen, now));
            self.measured(false);
            self.look_where(now);
        }
    }

    fn sealed(&mut self, from: Option<Place>, id: Option<u32>, message: &[u8]) {
        let now = self.now();
        // Only one of them has the keys. There are a few, and a wrong one is seen at its first bytes.
        let found = match id {
            Some(id) => self
                .conns
                .get(&id)
                .and_then(|c| Some((id, c.keys.open(message)?))),
            None => self
                .conns
                .iter()
                .find_map(|(id, c)| Some((*id, c.keys.open(message)?))),
        };
        let Some((id, words)) = found else { return };
        if !self.stranger_may(now, id, from, &words) {
            return;
        }
        let conn = self.conns.get_mut(&id).expect("it was just found");
        let stranger = conn.stranger;
        if let Words::Ask { number, .. } = words {
            if !conn.came.is_new(number) {
                return; // somebody has kept it and sends it again
            }
        }
        conn.heard_at = now;
        conn.look_at = now;
        if let Words::Ask { since, .. } | Words::Here { since, .. } = words {
            let long = message.len() >= LONG;
            // Of a stranger only the answer to a question of ours shows where he is.
            self.they_are_there_since(now, id, since, from.filter(|_| long && !stranger));
        }
        let conn = self.conns.get_mut(&id).expect("it was just found");
        match words {
            Words::Ask { question, .. } => {
                let answer = conn.keys.seal(&Words::Yes(question, from.map(|f| f.at)), 0);
                let Some(from) = from else {
                    server::put(&mut conn.message, id, &answer);
                    return;
                };
                self.by_place.insert(from, id);
                conn.paths.was_asked(now, from, message.len());
                self.sender.put(from, answer.len(), |to| {
                    to.copy_from_slice(&answer);
                    answer.len()
                });
            }
            Words::Yes(question, seen) => {
                if let Some(from) = from {
                    conn.paths.was_answered(now, from, question);
                    // How a socket is seen that only helps means nothing for others, and what a stranger says even less.
                    if let Some(seen) = seen.filter(|_| from.socket == 0 && !stranger) {
                        self.observed(now, seen);
                    }
                }
            }
            Words::Here {
                number,
                hard,
                many,
                mut addresses,
                ..
            } => {
                if stranger {
                    let one = self.devices.get(&conn.device);
                    addresses
                        .retain(|at| one.is_some_and(|one| may_be_at(one, &self.inner, at.ip())));
                    addresses.truncate(MOST_GUEST_ADDRESSES);
                }
                conn.paths
                    .they_are_at(now, number, (hard, many), &addresses);
            }
            Words::Bye => self.part(now, id),
        }
    }

    /// Whether these words of a stranger count. He may have made them up, and packets of this home go where they say.
    fn stranger_may(&mut self, now: Time, id: u32, from: Option<Place>, words: &Words) -> bool {
        let Some(conn) = self.conns.get(&id).filter(|c| c.stranger) else {
            return true;
        };
        match (words, from) {
            (Words::Here { .. }, _) => {
                let Some(one) = self.devices.get_mut(&conn.device) else {
                    return false;
                };
                let may = one.says.has(now);
                if may {
                    one.says.take(1.0);
                }
                may
            }
            (Words::Ask { .. }, Some(from)) if self.by_place.get(&from) != Some(&id) => {
                if self.by_place.values().filter(|c| **c == id).count() >= MOST_GUEST_PLACES {
                    self.by_place.retain(|_, c| *c != id);
                }
                let one = self.devices.get(&conn.device);
                one.is_some_and(|one| may_be_at(one, &self.inner, from.at.ip()))
            }
            _ => true,
        }
    }

    /// With a newer number the device is in another network than before.
    fn they_are_there_since(&mut self, now: Time, id: u32, since: u32, from: Option<Place>) {
        let Some(name) = self.conns.get(&id).map(|c| c.device.clone()) else {
            return;
        };
        let Some(device) = self.devices.get_mut(&name) else {
            return;
        };
        let before = device.since;
        if before.is_some_and(|b| b >= since) {
            return;
        }
        device.since = Some(since);
        if before.is_none() {
            return;
        }
        for conn in self.conns.values_mut().filter(|c| c.device == name) {
            conn.paths.they_have_moved(now);
            conn.look_at = now;
        }
        if let (Some(from), Some(conn)) = (from, self.conns.get_mut(&id)) {
            conn.paths.take(now, from);
        }
    }

    /// How the other end sees us: perhaps a new address, for example of a line that nobody asked STUN about.
    fn observed(&mut self, now: Time, at: SocketAddr) {
        if self.here_was.1.contains(&at) || self.observed.contains(&at) {
            return;
        }
        self.observed.push_front(at);
        self.observed.truncate(4);
        self.look_where(now);
    }

    /// A packet of WireGuard.
    fn tunnel(&mut self, id: u32, from: Option<Place>, datagram: &[u8]) {
        let now = self.now();
        let Some(conn) = self.conns.get_mut(&id) else {
            return;
        };
        let is_data = datagram.first() == Some(&4);
        // The answer to anything else goes where it seems to come from.
        let is_known = from.is_none_or(|from| self.by_place.get(&from) == Some(&id));
        if conn.who != Who::Own && !is_data && !is_known {
            return;
        }
        let mut input = datagram;
        loop {
            let ip = from.map(|f| f.at.ip());
            let opened = took(Step::Open, || {
                conn.tunn.decapsulate(ip, input, &mut self.sealed)
            });
            match opened {
                TunnResult::WriteToNetwork(answer) => {
                    // The answer to a greeting goes every way that is known: nothing is quicker than the first one.
                    if let Some(from) = from {
                        self.sender.put(from, answer.len(), |to| {
                            to.copy_from_slice(answer);
                            answer.len()
                        });
                    } else {
                        server::put(&mut conn.message, id, answer);
                    }
                    input = &[];
                }
                TunnResult::WriteToTunnelV4(packet, _) => {
                    let length = packet.len();
                    if conn.paths.busy(now) {
                        conn.look_at = now;
                    }
                    if let Some(device) = self.devices.get_mut(&conn.device) {
                        device.came += length as u64;
                        if conn.who == Who::Guest {
                            self.guest_bytes += length as u64;
                            self.gives_way.guests_are_here(now);
                        }
                        let s = &device.shared;
                        let came = took(Step::Came, || s.stack.borrow_mut().came(now, packet));
                        match came {
                            Came::Open(flow_id, to) => {
                                tokio::task::spawn_local(flow(s.clone(), flow_id, to));
                            }
                            // The desk speaks TCP. A customer's datagrams go nowhere, and no name is looked up.
                            Came::Datagram(..) if conn.who == Who::Customer => {}
                            Came::Datagram(port, to, data) => {
                                device.ports.send(s, port, to, data, packet);
                            }
                            Came::Done => {}
                        }
                    }
                    break;
                }
                TunnResult::Err(error) => {
                    tracing::trace!(?error, "a packet of the VPN was refused");
                    return;
                }
                _ => break,
            }
        }
        conn.heard_at = now;
        if from.is_none() {
            if let Some(device) = self.devices.get_mut(&conn.device) {
                device.by_server = true;
            }
        }
        if is_data && !conn.confirmed {
            conn.confirmed = true;
            self.confirmed(now, id);
        }
    }

    /// The device has the keys of this introduction: from now on everything goes by it.
    fn confirmed(&mut self, now: Time, id: u32) {
        let Some(name) = self.conns.get(&id).map(|c| c.device.clone()) else {
            return;
        };
        for (other, conn) in &mut self.conns {
            if *other < id && conn.device == name && conn.ends_at.is_none() {
                conn.ends_at = Some(now + OLD);
            }
        }
        if let Some(device) = self.devices.get_mut(&name) {
            if device.conn.is_none_or(|c| c < id) {
                let again = device.conn.replace(id).is_some() || device.came > 0;
                if again {
                    device.shared.stack.borrow_mut().another_way(now);
                }
            }
        }
    }

    // ---- Something goes out ----

    /// One round of everything that is due; whether there is more to do at once.
    fn work(&mut self, now: Time) -> bool {
        if now >= self.second_at {
            self.second_at = now + S;
            self.every_second(now);
        }
        self.ask_stun(now);
        if self.stun.over_at.take_if(|at| *at <= now).is_some() && self.line.borrow().is_some() {
            self.measured(true);
        }
        self.look_at_line(now);
        self.work_helpers(now);
        self.look_at_paths(now);
        let more = self.pump(now);
        let mut failed = Vec::new();
        self.sender.flush(&mut failed);
        for at in failed {
            for conn in self.conns.values_mut() {
                conn.paths.failed(now, at);
                conn.look_at = now;
            }
        }
        self.hand_over();
        more
    }

    fn every_second(&mut self, now: Time) {
        self.limiter.reset_count();
        for conn in self.conns.values().filter(|c| c.who != Who::Own) {
            conn.limiter.reset_count();
        }
        if now >= self.look_at {
            self.look_at = now + LOOK_EVERY;
            self.look_at_interfaces(now);
        }
        self.look_where(now);
        self.part_if(now, |c| {
            c.ends_at.is_some_and(|at| at <= now) || now > c.heard_at + SILENT
        });
        self.out(|_, device| device.customer.as_ref().is_some_and(|c| !c.goes_on()));
        let alone = self.alone_since.map_or(0, |at| now.saturating_sub(at));
        if Duration::from_micros(alone) > self.config.alone() && !self.conns.is_empty() {
            tracing::info!("our server is away for too long: the VPN waits for it");
            self.part_if(now, |_| true);
        }
        // The timers of WireGuard count in seconds.
        let ids: Vec<_> = self.conns.keys().copied().collect();
        for id in ids {
            let conn = self.conns.get_mut(&id).expect("it is there");
            match conn.tunn.update_timers(&mut self.sealed) {
                TunnResult::WriteToNetwork(packet) => {
                    let packet = packet.to_vec();
                    self.by_the_way(id, &packet);
                }
                TunnResult::Err(_) => {
                    // Nothing for minutes. It begins anew when the device comes back.
                    let (theirs, psk, slot) = (conn.theirs, conn.psk, conn.slot);
                    let limiter = conn.limiter.clone();
                    let new = self.tunn(&theirs, psk, slot, &limiter);
                    let conn = self.conns.get_mut(&id).expect("it is there");
                    conn.tunn = new;
                    conn.confirmed = false;
                }
                _ => {}
            }
        }
        let here: HashSet<_> = self.conns.values().map(|c| c.device.clone()).collect();
        self.devices.retain(|name, device| {
            if here.contains(name) {
                device.alone_since = now;
                return true;
            }
            let waits = if device.who == Who::Own {
                WAITS
            } else {
                GUEST_WAITS
            };
            let stays = now < device.alone_since + waits;
            if !stays {
                device.end();
            }
            stays
        });
        if self.help_ends.is_none() && !self.sender.helpers.is_empty() {
            self.close_helpers();
        }
        self.tell_status();
    }

    fn tell_status(&mut self) {
        let (mut devices, mut guests, mut customers) = (Vec::new(), Vec::new(), Vec::new());
        for (id, d) in &self.devices {
            let used = used(&self.conns, d);
            let (id, direct) = (id.clone(), d.conn.map(|_| used.is_some()));
            let (rtt_us, connections) = (used.map(|u| u.1), d.shared.stack.borrow().len());
            if d.who != Who::Own {
                let all = if d.is_guest() {
                    &mut guests
                } else {
                    &mut customers
                };
                all.push(GuestStatus {
                    id,
                    direct,
                    rtt_us,
                    came: d.came,
                    went: d.went,
                    connections,
                });
            } else {
                devices.push(DeviceStatus {
                    id,
                    name: d.name.clone(),
                    direct,
                    rtt_us,
                    bytes: d.came + d.went,
                    connections,
                });
            }
        }
        devices.sort_by(|a, b| a.id.cmp(&b.id));
        guests.sort_by(|a, b| a.id.cmp(&b.id));
        customers.sort_by(|a, b| a.id.cmp(&b.id));
        let new = Status {
            server: self.line.borrow().is_some(),
            devices,
            guests,
            customers,
            guest_bytes: self.guest_bytes,
            brings: self.brings,
        };
        self.status.send_if_modified(|old| {
            let changed = *old != new;
            *old = new;
            changed
        });
    }

    // ---- Behind a router that gives each other end a new port ----

    /// The last introductions of the devices for which many sockets can help.
    fn wants_help(&self, now: Time) -> Vec<u32> {
        let devices = self.devices.values();
        let without = devices.filter(|d| used(&self.conns, d).is_none());
        let wants = |id: &u32| self.conns.get(id).is_some_and(|c| c.paths.wants_many(now));
        without.map(|d| d.newest).filter(wants).collect()
    }

    fn work_helpers(&mut self, now: Time) {
        if self.help_ends.is_none() && self.conns.values().all(|c| now < c.help_at) {
            return;
        }
        let wants = self.wants_help(now);
        if let Some(ends) = self.help_ends {
            if now < ends && !wants.is_empty() {
                return;
            }
            self.help_ends = None;
            self.close_helpers();
            for conn in self.conns.values_mut().filter(|c| c.helped) {
                // Who has found a way gets help at once when it is lost.
                let found = conn.paths.used().is_some();
                conn.help_at = now + if found { HELP_AFTER } else { HELP_AGAIN };
                conn.helped = false;
            }
            return;
        }
        for conn in self.conns.values_mut().filter(|c| now >= c.help_at) {
            conn.help_at = now + 2 * S; // looks again then, if it is not needed now
        }
        if wants.is_empty() || !self.addresses(now, false).0 {
            return;
        }
        let may = |id: &u32| (self.conns.get(id)).is_some_and(|c| c.paths.many_may_go(now));
        let wants: Vec<_> = wants.into_iter().filter(may).collect();
        if wants.is_empty() {
            return;
        }
        let most = crate::helpers(HELPERS);
        for i in 0..most {
            let taken = self.sender.helpers.get(i).is_some_and(Option::is_some);
            if taken {
                continue;
            }
            let Ok(socket) = self.config.helper() else {
                break;
            };
            if i < self.sender.helpers.len() {
                self.sender.helpers[i] = Some(socket);
            } else {
                self.sender.helpers.push(Some(socket));
            }
            // It only opens our router for the device. What meets it is asked in earnest.
            for id in &wants {
                let Some(conn) = self.conns.get_mut(id) else {
                    continue;
                };
                for at in conn.paths.outside() {
                    let sealed = conn.ask(question(), self.since, false);
                    let to = Place {
                        socket: i as u16 + 1,
                        at,
                    };
                    self.sender.put(to, sealed.len(), |space| {
                        space.copy_from_slice(&sealed);
                        sealed.len()
                    });
                }
            }
        }
        tracing::debug!(
            sockets = most,
            "our router has a new port for everybody: many sockets try together"
        );
        self.help_ends = Some(now + HELP_HOLDS);
        // The device hears of it and guesses.
        for id in wants {
            if let Some(conn) = self.conns.get_mut(&id) {
                conn.helped = true;
            }
            self.say_where(id);
        }
    }

    /// Closes the sockets that help, but not those that have found somebody.
    fn close_helpers(&mut self) {
        let left = self.conns.values().flat_map(|c| c.paths.helping());
        let left: HashSet<u16> = left.collect();
        for (socket, i) in self.sender.helpers.iter_mut().zip(1..) {
            if !left.contains(&i) {
                *socket = None;
            }
        }
        while self.sender.helpers.last().is_some_and(Option::is_none) {
            self.sender.helpers.pop();
        }
        for conn in self.conns.values_mut() {
            conn.paths.closed_but(&left);
        }
        self.by_place
            .retain(|p, _| p.socket == 0 || left.contains(&p.socket));
    }

    fn look_at_paths(&mut self, now: Time) {
        let mut tell_where = Vec::new();
        let mut looked = false;
        for (id, conn) in &mut self.conns {
            if now < conn.look_at {
                continue;
            }
            for todo in conn.paths.tick(now) {
                match todo {
                    Do::Ask { to, question, long } => {
                        let sealed = conn.ask(question, self.since, long);
                        self.sender.put(to, sealed.len(), |space| {
                            space.copy_from_slice(&sealed);
                            sealed.len()
                        });
                    }
                    Do::SayWhere => tell_where.push(*id),
                }
            }
            conn.look_at = conn.paths.wakes(now);
            looked = true;
        }
        for id in tell_where {
            self.say_where(id);
        }
        if !looked {
            return;
        }
        let mut changed = Vec::new();
        for device in self.devices.values_mut() {
            let used = used(&self.conns, device);
            let mut stack = device.shared.stack.borrow_mut();
            stack.rtt = used.map(|u| u.1);
            let is = (device.newest, used.map(|u| u.0));
            if is == device.told {
                continue;
            }
            if is.1 != device.told.1 {
                stack.another_way(now);
                device.from = is.1.and_then(|to| self.config.leaves_from(to.at));
            }
            device.told = is;
            changed.push((is.0, used.is_some()));
        }
        for (id, direct) in changed {
            tracing::debug!(id, direct, "the way to a device has changed");
            self.say(&json!({"t": "way", "conn": id, "direct": direct}));
        }
    }

    /// Takes packets out of the connections, as long as the way takes them.
    fn pump(&mut self, now: Time) -> bool {
        let lost = self.everybody.take_lost();
        if lost > 0 {
            self.guest_bytes += lost;
            self.gives_way.guests_are_here(now);
        }
        let line_full = self.line.borrow().as_ref().is_none_or(Line::is_full);
        let mut more = false;
        let mut in_turn: Vec<_> = self.devices.values_mut().collect();
        in_turn.sort_unstable_by_key(|d| d.turn);
        for device in in_turn {
            let Some(id) = device.conn else { continue };
            let guest = device.is_guest();
            let (direct, newest) = (way(&self.conns, device), device.newest);
            let by_server = direct.is_none() && device.by_server && !line_full;
            // It is put back below.
            let message = self
                .conns
                .get_mut(&newest)
                .map(|c| std::mem::take(&mut c.message));
            let Some(mut message) = message else { continue };
            let mut stack = device.shared.stack.borrow_mut();
            stack.tick(now);
            let mut went = false;
            for turn in 0..=TURN {
                if !stack.waits() {
                    break;
                }
                let server = by_server && message.len() < MESSAGE - 2000;
                if direct.is_none() && !server || self.sender.is_full() {
                    break; // `wakes` or the line itself calls again
                }
                if guest && self.everybody.waits(now).is_some() {
                    break; // `wakes` knows until when
                }
                if turn == TURN {
                    more = true;
                    break;
                }
                let Some(n) = took(Step::Next, || stack.next(now, &mut self.plain)) else {
                    break;
                };
                device.went += n as u64;
                if guest {
                    self.guest_bytes += n as u64;
                    self.gives_way.guests_are_here(now);
                    self.everybody.went(n);
                }
                went = true;
                let Some(conn) = self.conns.get_mut(&id) else {
                    break;
                };
                let plain = &self.plain[..n];
                let tunn = &mut conn.tunn;
                let mut seal =
                    |space: &mut [u8]| match took(Step::Seal, || tunn.encapsulate(plain, space)) {
                        TunnResult::WriteToNetwork(packet) => packet.len(),
                        _ => 0,
                    };
                if let Some(place) = direct {
                    self.sender.put(place, n.max(116) + 32, seal);
                } else {
                    let length = seal(&mut self.sealed);
                    let packet = &self.sealed[..length];
                    put(&mut self.sender, None, true, &mut message, newest, packet);
                }
            }
            if let Some(conn) = self.conns.get_mut(&newest) {
                conn.message = message;
            }
            if guest && went {
                self.turns += 1;
                device.turn = self.turns;
            }
            for id in [id, newest] {
                if let Some(conn) = self.conns.get_mut(&id).filter(|_| went) {
                    if conn.paths.busy(now) {
                        conn.look_at = now;
                        more = true;
                    }
                }
            }
        }
        more
    }

    /// Sends a packet of an introduction as [`Engine::pump`] does.
    fn by_the_way(&mut self, id: u32, packet: &[u8]) {
        let device = self
            .conns
            .get(&id)
            .and_then(|c| self.devices.get(&c.device));
        let Some(device) = device else { return };
        let (direct, newest) = (way(&self.conns, device), device.newest);
        let server = direct.is_none() && device.by_server;
        if let Some(conn) = self.conns.get_mut(&newest) {
            let to = &mut conn.message;
            put(&mut self.sender, direct, server, to, newest, packet);
        }
    }

    /// What has gathered for our server.
    fn hand_over(&mut self) {
        let line = self.line.borrow();
        for conn in self.conns.values_mut() {
            if !conn.message.is_empty() {
                let message = std::mem::take(&mut conn.message);
                if let Some(line) = &*line {
                    line.packets(message);
                }
            }
        }
    }

    fn wakes(&self, now: Time) -> Time {
        let mut at = self.second_at;
        if !self.stun.servers.is_empty() && self.line.borrow().is_some() {
            at = at.min(self.stun.next_at);
        }
        at = at.min(self.gives_way.wakes(now).unwrap_or(Time::MAX));
        at = at.min(self.stun.over_at.unwrap_or(Time::MAX));
        let line_full = self.line.borrow().as_ref().is_none_or(Line::is_full);
        for conn in self.conns.values() {
            at = at.min(conn.look_at);
            at = at.min(self.help_ends.unwrap_or(conn.help_at));
        }
        for device in self.devices.values() {
            if device.conn.is_none() {
                continue;
            }
            let no_way = way(&self.conns, device).is_none() && (line_full || !device.by_server);
            let blocked = self.sender.is_full() || no_way;
            if !blocked {
                let stack = device.shared.stack.borrow();
                at = at.min(stack.wakes().unwrap_or(Time::MAX));
                if device.is_guest() && stack.waits() {
                    at = at.min(self.everybody.waits(now).unwrap_or(now));
                }
            }
        }
        at.max(now)
    }

    /// The owner has switched it off.
    fn bye(&mut self) {
        self.out(|_, _| true);
        self.status.send_replace(Status {
            guest_bytes: self.guest_bytes,
            ..Default::default()
        });
    }

    /// These are out: each of them hears it at once, and nothing of theirs stays open.
    fn out(&mut self, which: impl Fn(&str, &Device) -> bool) {
        let all = self.devices.iter().filter(|(id, d)| which(id, d));
        let all: HashSet<_> = all.map(|(id, _)| id.clone()).collect();
        if all.is_empty() {
            return;
        }
        let theirs = self.conns.iter().filter(|(_, c)| all.contains(&c.device));
        let mut ids: Vec<_> = theirs.map(|(id, _)| *id).collect();
        ids.sort_unstable();
        for id in &ids {
            let conn = self.conns.get_mut(id).expect("it is there");
            let sealed = conn.keys.seal(&Words::Bye, 0);
            let direct = conn.paths.used().map(|u| u.0);
            put(
                &mut self.sender,
                direct,
                true,
                &mut conn.message,
                *id,
                &sealed,
            );
        }
        self.sender.flush(&mut Vec::new());
        self.hand_over();
        let now = self.now();
        for id in ids {
            self.part(now, id);
        }
        self.devices.retain(|id, device| {
            let stays = !all.contains(id);
            if !stays {
                device.end();
            }
            stays
        });
    }
}

fn only_the_desk(customer: &Arc<dyn Customer>) -> Arc<dyn Outside> {
    Arc::new(OnlyTheDesk(customer.outside()))
}

/// Whether a stranger may be there. `inner` are the addresses of this computer.
fn may_be_at(one: &Device, inner: &[IpAddr], ip: IpAddr) -> bool {
    match one.who {
        Who::Customer => is_elsewhere(ip, inner),
        _ => one.shared.outside.may_be_at(ip),
    }
}

/// One of our numbers in a header of WireGuard. The lowest byte counts its sessions.
fn slot(datagram: &[u8], at: usize) -> Option<u32> {
    let number: [u8; 4] = datagram.get(at..at + 4)?.try_into().ok()?;
    Some(u32::from_le_bytes(number) >> 8)
}

/// The direct way to a device, and how long it takes there and back: that of the introduction whose keys are used, or
/// that of a newer one.
fn used(conns: &HashMap<u32, Conn>, device: &Device) -> Option<(Place, Time)> {
    [device.conn, Some(device.newest)]
        .into_iter()
        .flatten()
        .find_map(|id| conns.get(&id)?.paths.used())
}

fn way(conns: &HashMap<u32, Conn>, device: &Device) -> Option<Place> {
    used(conns, device).map(|u| u.0)
}

fn put(
    sender: &mut Sender,
    direct: Option<Place>,
    server: bool,
    message: &mut Vec<u8>,
    id: u32,
    packet: &[u8],
) {
    if packet.is_empty() {
        return;
    }
    if let Some(place) = direct {
        sender.put(place, packet.len(), |to| {
            to.copy_from_slice(packet);
            packet.len()
        });
    }
    if server {
        server::put(message, id, packet);
    }
}
