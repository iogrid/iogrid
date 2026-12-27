//! Brings the parts together, on one thread: what comes from the sockets and from our server goes through WireGuard into
//! the connections of its device, and what those have to send goes back the best way there is.

use std::cell::RefCell;
use std::collections::{HashMap, VecDeque};
use std::net::{IpAddr, SocketAddr};
use std::rc::Rc;
use std::sync::Arc;

use base64::prelude::{Engine as _, BASE64_STANDARD};
use boringtun::noise::rate_limiter::RateLimiter;
use boringtun::noise::{Tunn, TunnResult};
use boringtun::x25519::{PublicKey, StaticSecret};
use bytes::Bytes;
use serde_json::json;
use tokio::sync::{mpsc, watch, Notify, Semaphore};

use crate::clock::{took, Step};
use crate::outside::{flow, Ports, Shared, NAMES_AT_ONCE};
use crate::paths::{Do, Paths, Place, Way, LONG};
use crate::seal::{is_sealed, question, End, Keys, Once, Question, Words, MOST_ADDRESSES};
use crate::server::{self, Access, Event, FromServer, Line, MESSAGE};
use crate::socket::{Received, Sender, Socket};
use crate::stack::{Came, Stack};
use crate::state::State;
use crate::stun;
use crate::tcp::Time;
use crate::{Clock, Config, DeviceStatus, Status};

const MS: Time = 1000;
const S: Time = 1000 * MS;
/// An introduction that a newer one has replaced still takes what was on the way.
const OLD: Time = 10 * S;
/// How long a device's connections wait for it when it is gone.
const WAITS: Time = 300 * S;
const MOST_CONNS: usize = 64;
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
/// Without our server the direct way goes on for so long; then a device that has been removed is out as well. And for so
/// long a device may be silent.
const ALONE: Time = 900 * S;

/// One introduction by our server.
struct Conn {
    device: String,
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
    name: String,
    shared: Shared,
    ports: Ports,
    /// The introduction whose keys are used.
    conn: Option<u32>,
    /// The last one. The way through our server is always by it, since the server knows no older one for sure.
    newest: u32,
    /// Since when the device is in its network.
    since: Option<u32>,
    /// The way that its connections and our server know of.
    told: (u32, Option<Place>),
    /// The address of this computer from which the packets leave that go directly.
    from: Option<IpAddr>,
    alone_since: Time,
    bytes: u64,
}

#[derive(Default)]
struct Stun {
    servers: Vec<SocketAddr>,
    asked: HashMap<stun::Id, usize>,
    tries: u8,
    next_at: Time,
    /// For each server, the address that it sees and when it said so.
    seen: HashMap<usize, (SocketAddr, Time)>,
}

struct Engine {
    clock: Clock,
    config: Arc<Config>,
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

/// Runs until `on` says no.
pub async fn run(
    config: Arc<Config>,
    status: watch::Sender<Status>,
    mut on: watch::Receiver<bool>,
) {
    let state = State::open(config.state.clone());
    let mut sender = Sender::default();
    match config.sockets(state.port) {
        Ok(sockets) => sender.sockets = sockets,
        // The way through our server is still there.
        Err(error) => tracing::warn!(%error, "no socket for the direct way of the VPN"),
    }
    let (events, mut said) = mpsc::unbounded_channel();
    let line = Rc::default();
    let wake: Rc<Notify> = Rc::default();
    let secret = StaticSecret::from(config.key);
    let public = PublicKey::from(&secret);
    let hello = json!({
        "t": "home", "v": 1,
        "key": BASE64_STANDARD.encode(public.as_bytes()),
        "version": config.version,
    });
    let access = Access {
        server: config.server.clone(),
        credential: config.credential.clone(),
        hello,
    };
    let keeps =
        tokio::task::spawn_local(server::keep(access, Rc::clone(&line), events, wake.clone()));
    // The router is asked for a port when our server is there for the first time: without it nobody would use one.
    let mut router = None;
    let mut mapped = None;

    let mut engine = Engine {
        clock: config.clock,
        limiter: Arc::new(RateLimiter::new(&public, 100)),
        config,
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
    let mut received = Received::default();
    let mut stun_servers = tokio::task::JoinSet::new();
    loop {
        let now = engine.clock.now();
        let more = engine.work(now);
        let until = if more { now } else { engine.wakes(now) };
        let which = tokio::select! {
            biased;
            _ = on.wait_for(|on| !on) => break,
            // Others have their turn, too, when there is always something to send.
            () = engine.clock.until(until) => None,
            () = wake.notified() => None,
            () = engine.sender.writable() => None,
            n = engine.sender.readable() => Some(n),
            Some(event) = said.recv() => {
                if let Event::Said(FromServer::Welcome { stun, .. }) = &event {
                    look_up(&mut stun_servers, stun);
                    if router.is_none() {
                        router = engine.config.router(&engine.sender);
                        mapped = router.as_ref().map(|r| r.watch_external_address());
                    }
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

    // ---- Our server says something ----

    fn event(&mut self, event: Event) {
        let now = self.now();
        match event {
            Event::Said(FromServer::Welcome { devices, .. }) => {
                self.alone_since = None;
                if let Some(devices) = devices {
                    self.part_if(now, |conn| !devices.contains(&conn.device));
                    self.state
                        .keep(|device| devices.iter().any(|d| d == device));
                }
            }
            Event::Said(FromServer::Meet {
                conn,
                key,
                psk,
                device,
                name,
            }) => {
                if let Err(why) = self.meet(now, conn, &key, &psk, device, name) {
                    tracing::warn!(why, "a device was not let in");
                    self.say(&json!({"t": "no", "conn": conn, "why": why}));
                }
            }
            Event::Said(FromServer::Gone { conn }) => self.part(now, conn),
            Event::Said(FromServer::Removed { device }) => {
                self.part_if(now, |conn| conn.device == device);
                self.state.keep(|d| d != device);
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

    fn meet(
        &mut self,
        now: Time,
        id: u32,
        key: &str,
        psk: &str,
        device: String,
        name: String,
    ) -> Result<(), &'static str> {
        let bytes =
            |s: &str| -> Option<[u8; 32]> { BASE64_STANDARD.decode(s).ok()?.try_into().ok() };
        let theirs = PublicKey::from(bytes(key).ok_or("bad_key")?);
        let psk = bytes(psk).ok_or("bad_key")?;
        if device.is_empty() || device.len() > 100 {
            return Err("busy");
        }
        if self.conns.len() >= MOST_CONNS {
            let oldest = self.conns.iter().min_by_key(|(_, c)| c.heard_at);
            if let Some(oldest) = oldest.map(|(id, _)| *id) {
                self.part(now, oldest);
            }
        }
        // Our server introduces a device; which key it has, this home remembers by itself.
        if !self.state.is_known(&device, theirs.as_bytes()) {
            return Err("other_key");
        }
        let keys = Keys::new(End::Home, &self.secret, &theirs, &psk).ok_or("bad_key")?;
        self.slots = (self.slots + 1) & 0x00ff_ffff;
        let slot = self.slots;
        let conn = Conn {
            device: device.clone(),
            keys,
            theirs,
            psk,
            slot,
            tunn: self.tunn(&theirs, psk, slot),
            confirmed: false,
            ends_at: None,
            heard_at: now,
            paths: Paths::new(now),
            look_at: now,
            help_at: now + HELP_AFTER,
            asked: 0,
            came: Once::default(),
            message: Vec::new(),
        };
        self.by_slot.insert(slot, id);
        self.conns.insert(id, conn);
        let name: String = name.chars().filter(|c| !c.is_control()).take(60).collect();
        let known = self.devices.entry(device).or_insert_with(|| Device {
            name: String::new(),
            shared: Shared {
                stack: Rc::new(RefCell::new(Stack::default())),
                wake: self.wake.clone(),
                clock: self.clock,
                outside: self.config.outside.clone(),
                names: Rc::new(Semaphore::new(NAMES_AT_ONCE)),
            },
            ports: Ports::default(),
            conn: None,
            newest: id,
            since: None,
            told: (0, None),
            from: None,
            alone_since: now,
            bytes: 0,
        });
        known.name = name;
        known.newest = id;
        self.say_where(id);
        Ok(())
    }

    fn tunn(&self, theirs: &PublicKey, psk: [u8; 32], slot: u32) -> Tunn {
        let limiter = Some(self.limiter.clone());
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

    fn addresses(&self, now: Time) -> (bool, Vec<SocketAddr>) {
        let mut all = Vec::new();
        for ip in &self.inner {
            let socket = &self.sender.sockets.get(usize::from(ip.is_ipv6()));
            all.extend(socket.map(|s| SocketAddr::new(*ip, s.port())));
        }
        all.extend(self.mapped);
        let seen = || {
            let fresh = |s: &&(SocketAddr, Time)| now.saturating_sub(s.1) < STUN_HOLDS;
            self.stun.seen.values().filter(fresh).map(|s| s.0)
        };
        all.extend(seen());
        all.extend(self.observed.iter());
        let mut known = std::collections::HashSet::new();
        all.retain(|a| known.insert(*a));
        all.truncate(MOST_ADDRESSES);
        let ports: std::collections::HashSet<_> = seen().filter(SocketAddr::is_ipv4).collect();
        (ports.len() > 1, all)
    }

    /// Tells each device when something about our addresses has changed.
    fn look_where(&mut self, now: Time) {
        let is = self.addresses(now);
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
        let (hard, addresses) = self.addresses(self.now());
        self.here += 1;
        let number = self.here;
        let Some(conn) = self.conns.get_mut(&id) else {
            return;
        };
        let words = Words::Here {
            since: self.since,
            number,
            hard,
            many: self.help_ends.is_some(),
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
                    // At most a few seconds of difference, so that not all homes ask together.
                    STUN_EVERY - u64::from(rand::random::<u16>()) * 50
                }
            };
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
        if let Some(server) = self.stun.asked.remove(&id) {
            let now = self.now();
            self.stun.seen.insert(server, (seen, now));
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
        let conn = self.conns.get_mut(&id).expect("it was just found");
        if let Words::Ask { number, .. } = words {
            if !conn.came.is_new(number) {
                return; // somebody has kept it and sends it again
            }
        }
        conn.heard_at = now;
        conn.look_at = now;
        if let Words::Ask { since, .. } | Words::Here { since, .. } = words {
            let long = message.len() >= LONG;
            self.they_are_there_since(now, id, since, from.filter(|_| long));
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
                    // How a socket is seen that only helps means nothing for others.
                    if let Some(seen) = seen.filter(|_| from.socket == 0) {
                        self.observed(now, seen);
                    }
                }
            }
            Words::Here {
                number,
                hard,
                many,
                addresses,
                ..
            } => conn
                .paths
                .they_are_at(now, number, (hard, many), &addresses),
            Words::Bye => self.part(now, id),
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
                        device.bytes += length as u64;
                        let s = &device.shared;
                        let came = took(Step::Came, || s.stack.borrow_mut().came(now, packet));
                        match came {
                            Came::Open(flow_id, to) => {
                                tokio::task::spawn_local(flow(s.clone(), flow_id, to));
                            }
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
                let again = device.conn.replace(id).is_some() || device.bytes > 0;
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
        if now >= self.look_at {
            self.look_at = now + LOOK_EVERY;
            self.look_at_interfaces(now);
        }
        self.look_where(now);
        self.part_if(now, |c| {
            c.ends_at.is_some_and(|at| at <= now) || now > c.heard_at + ALONE
        });
        if self.alone_since.is_some_and(|at| now > at + ALONE) && !self.conns.is_empty() {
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
                    self.by_the_way(now, id, &packet);
                }
                TunnResult::Err(_) => {
                    // Nothing for minutes. It begins anew when the device comes back.
                    let (theirs, psk, slot) = (conn.theirs, conn.psk, conn.slot);
                    let new = self.tunn(&theirs, psk, slot);
                    let conn = self.conns.get_mut(&id).expect("it is there");
                    conn.tunn = new;
                    conn.confirmed = false;
                }
                _ => {}
            }
        }
        let here: std::collections::HashSet<_> =
            self.conns.values().map(|c| c.device.clone()).collect();
        self.devices.retain(|name, device| {
            if here.contains(name) {
                device.alone_since = now;
                return true;
            }
            let stays = now < device.alone_since + WAITS;
            if !stays {
                device.shared.stack.borrow_mut().end();
                device.ports.end();
            }
            stays
        });
        if self.help_ends.is_none() && !self.sender.helpers.is_empty() {
            self.close_helpers();
        }
        self.tell_status();
    }

    fn tell_status(&mut self) {
        let mut devices: Vec<_> = self
            .devices
            .iter()
            .map(|(id, d)| {
                let used = used(&self.conns, d);
                DeviceStatus {
                    id: id.clone(),
                    name: d.name.clone(),
                    direct: d.conn.map(|_| used.is_some()),
                    rtt_us: used.map(|u| u.1),
                    bytes: d.bytes,
                    connections: d.shared.stack.borrow().len(),
                }
            })
            .collect();
        devices.sort_by(|a, b| a.id.cmp(&b.id));
        let new = Status {
            server: self.line.borrow().is_some(),
            devices,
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
            for conn in self.conns.values_mut() {
                // Who has found a way gets help at once when it is lost.
                let found = conn.paths.used().is_some();
                conn.help_at = now + if found { HELP_AFTER } else { HELP_AGAIN };
            }
            return;
        }
        for conn in self.conns.values_mut().filter(|c| now >= c.help_at) {
            conn.help_at = now + 2 * S; // looks again then, if it is not needed now
        }
        if wants.is_empty() || !self.addresses(now).0 {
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
            self.say_where(id);
        }
    }

    /// Closes the sockets that help, but not those that have found somebody.
    fn close_helpers(&mut self) {
        let left = self.conns.values().flat_map(|c| c.paths.helping());
        let left: std::collections::HashSet<u16> = left.collect();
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
        let line_full = self.line.borrow().as_ref().is_none_or(Line::is_full);
        let mut more = false;
        for device in self.devices.values_mut() {
            let Some(id) = device.conn else { continue };
            let (way, newest) = (way(&self.conns, device, now), device.newest);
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
                let server = way.server && !line_full && message.len() < MESSAGE - 2000;
                if way.direct.is_none() && !server || self.sender.is_full() {
                    break; // `wakes` or the line itself calls again
                }
                if turn == TURN {
                    more = true;
                    break;
                }
                let Some(n) = took(Step::Next, || stack.next(now, &mut self.plain)) else {
                    break;
                };
                device.bytes += n as u64;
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
                match way.direct {
                    Some(place) if !server => {
                        self.sender.put(place, n.max(116) + 32, seal);
                    }
                    direct => {
                        let length = seal(&mut self.sealed);
                        let packet = &self.sealed[..length];
                        put(
                            &mut self.sender,
                            direct,
                            server,
                            &mut message,
                            newest,
                            packet,
                        );
                    }
                }
            }
            if let Some(conn) = self.conns.get_mut(&newest) {
                conn.message = message;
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
    fn by_the_way(&mut self, now: Time, id: u32, packet: &[u8]) {
        let device = self
            .conns
            .get(&id)
            .and_then(|c| self.devices.get(&c.device));
        let Some(device) = device else { return };
        let (way, newest) = (way(&self.conns, device, now), device.newest);
        if let Some(conn) = self.conns.get_mut(&newest) {
            let to = &mut conn.message;
            put(&mut self.sender, way.direct, way.server, to, newest, packet);
        }
    }

    /// What has gathered for the way through our server.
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
        let line_full = self.line.borrow().as_ref().is_none_or(Line::is_full);
        for conn in self.conns.values() {
            at = at.min(conn.look_at).min(conn.help_at);
        }
        if let Some(ends) = self.help_ends {
            at = at.min(ends);
        }
        for device in self.devices.values() {
            if device.conn.is_none() {
                continue;
            }
            let blocked = self.sender.is_full()
                || (line_full && way(&self.conns, device, now).direct.is_none());
            if !blocked {
                at = at.min(device.shared.stack.borrow().wakes().unwrap_or(Time::MAX));
            }
        }
        at.max(now)
    }

    /// The owner has switched it off: every device hears it at once.
    fn bye(&mut self) {
        let mut ids: Vec<_> = self.conns.keys().copied().collect();
        ids.sort_unstable();
        for id in ids {
            let conn = self.conns.get_mut(&id).expect("it is there");
            let sealed = conn.keys.seal(&Words::Bye, 0);
            let direct = conn.paths.used().map(|u| u.0);
            put(
                &mut self.sender,
                direct,
                true,
                &mut conn.message,
                id,
                &sealed,
            );
        }
        self.sender.flush(&mut Vec::new());
        self.hand_over();
        for device in self.devices.values() {
            device.shared.stack.borrow_mut().end();
            device.ports.end();
        }
        self.status.send_replace(Status::default());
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

fn way(conns: &HashMap<u32, Conn>, device: &Device, now: Time) -> Way {
    let ways = [device.conn, Some(device.newest)].into_iter().flatten();
    let ways = ways.filter_map(|id| Some(conns.get(&id)?.paths.way(now)));
    ways.min_by_key(|w| w.direct.is_none()).unwrap_or(Way {
        direct: None,
        server: true,
    })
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
