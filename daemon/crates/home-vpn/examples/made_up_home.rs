//! A home for the tests and measurements of `e2e/vpn-direct`: the whole program of this crate, with an internet that is
//! made up. Every address in it is a server on this computer. It tells its state, one JSON line a second, and how much
//! processor time it has taken. What guests reach there is said by the guard that people's homes have, in a home that is
//! made up as well.
//!
//! `made_up_home <settings as JSON>`; it ends when its standard input does.

use std::io::BufRead;
use std::net::{IpAddr, Ipv4Addr, SocketAddr, SocketAddrV4};
use std::path::PathBuf;
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use base64::prelude::{Engine as _, BASE64_URL_SAFE_NO_PAD};
use iogrid_anti_abuse::{InMemoryFilter, RulesetSnapshot};
use iogrid_home_vpn::{
    Clock, Config, Customer, Customers, Dial, ForGuests, Found, Guests, Open, Outside, Pretend,
};
use iogrid_routing::egress::fake::{self, FakeNetwork};
use tokio::net::TcpStream;

#[derive(serde::Deserialize)]
struct Settings {
    server: String,
    credential: String,
    state: PathBuf,
    /// Where all of the made-up internet is, for TCP and for datagrams. Port 1 there answers nobody.
    internet: SocketAddr,
    #[serde(default)]
    through: Vec<SocketAddr>,
    #[serde(default)]
    addresses: Vec<IpAddr>,
    #[serde(default)]
    key: Option<u8>,
    #[serde(default)]
    guests: usize,
    /// It works for customers.
    #[serde(default)]
    customers: bool,
    /// Seconds that it goes on without our server.
    alone: u64,
}

/// A word on the standard input: for whom the home is open from now on.
#[derive(Clone, Copy, serde::Deserialize)]
struct Word {
    own: bool,
    guests: usize,
    /// Bytes a second.
    rate: u64,
    #[serde(default)]
    customers: bool,
}

impl From<Word> for Open {
    fn from(word: Word) -> Self {
        let guests = Guests {
            most: word.guests,
            rate: word.rate,
        };
        Self {
            own: word.own,
            guests: (word.guests > 0).then_some(guests),
            waits: None,
            customers: word.customers,
        }
    }
}

/// 192.0.2.0/24 is nobody whom the home lets anyone to.
struct MadeUp(SocketAddr);

impl Outside for MadeUp {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_> {
        Box::pin(async move {
            if to.ip().octets()[0] == 192 {
                return Err(std::io::ErrorKind::PermissionDenied.into());
            }
            let real = if to.ip().is_loopback() {
                to.into()
            } else {
                self.0
            };
            let stream = TcpStream::connect(real).await?;
            stream.set_nodelay(true)?;
            Ok(stream)
        })
    }

    fn datagram(&self, _packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
        match to.ip().octets()[0] {
            192 => None,
            127 => Some(to.into()),
            _ => Some(self.0),
        }
    }

    /// Every name is there.
    fn addresses<'a>(&'a self, _name: &'a str) -> Found<'a> {
        Box::pin(async { Ok(vec![[203, 0, 113, 80].into()]) })
    }
}

/// The network of the tests has addresses that nobody on the internet has.
#[derive(Clone)]
struct InTheTests(Arc<ForGuests>, SocketAddr);

impl Outside for InTheTests {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_> {
        self.0.connect(to)
    }

    fn datagram(&self, packet: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
        self.0.datagram(packet, to).map(|_| self.1)
    }

    fn is_listed(&self, to: SocketAddrV4) -> bool {
        self.0.is_listed(to)
    }

    fn addresses<'a>(&'a self, name: &'a str) -> Found<'a> {
        self.0.addresses(name)
    }

    fn may_be_at(&self, ip: IpAddr) -> bool {
        match ip {
            IpAddr::V4(v4) if v4.octets()[..3] == [198, 51, 100] => self.0.guard.lets_guests(),
            IpAddr::V6(v6) if v6.segments()[..2] == [0x2001, 0xdb8] => self.0.guard.lets_guests(),
            _ => self.0.may_be_at(ip),
        }
    }
}

/// Doors whose pass is for this computer and still good. Who has signed it is not looked at here: that is the real desk's
/// to do, and our server has looked before.
struct Doors {
    own_key: [u8; 32],
    desk: Arc<dyn Outside>,
}

struct Door {
    desk: Arc<dyn Outside>,
    own: bool,
    until: u64,
}

fn seconds() -> u64 {
    let since = SystemTime::now().duration_since(UNIX_EPOCH);
    since.expect("it is after 1970").as_secs()
}

impl Customers for Doors {
    fn admit(&self, pass: &str, from: &[u8; 32]) -> Option<Arc<dyn Customer>> {
        #[derive(serde::Deserialize)]
        struct Pass {
            from: String,
            to: String,
            exp: u64,
            #[serde(default)]
            own: bool,
        }
        let body = BASE64_URL_SAFE_NO_PAD
            .decode(pass.split('.').nth(1)?)
            .ok()?;
        let pass: Pass = serde_json::from_slice(&body).ok()?;
        let is = |key: &[u8; 32], text: &str| BASE64_URL_SAFE_NO_PAD.encode(key) == text;
        if !is(from, &pass.from) || !is(&self.own_key, &pass.to) || pass.exp <= seconds() {
            return None;
        }
        Some(Arc::new(Door {
            desk: self.desk.clone(),
            own: pass.own,
            until: pass.exp,
        }))
    }
}

impl Customer for Door {
    fn outside(&self) -> Arc<dyn Outside> {
        self.desk.clone()
    }

    fn goes_on(&self) -> bool {
        seconds() < self.until
    }

    fn is_own(&self) -> bool {
        self.own
    }
}

fn for_guests(internet: SocketAddr) -> InTheTests {
    let mut network = FakeNetwork::default();
    let there = |last| IpAddr::from(Ipv4Addr::new(93, 184, 216, last));
    network.hosts = (0..=255).map(|last| (there(last), internet)).collect();
    let names = [
        ("shop.example", there(34)),
        ("inside.example", [192, 168, 1, 1].into()),
    ];
    network.names = names
        .map(|(name, ip)| (name.to_owned(), vec![vec![ip]]))
        .into_iter()
        .collect::<std::collections::HashMap<_, _>>()
        .into();
    let lists = InMemoryFilter::new();
    let snapshot = RulesetSnapshot {
        blocked_destinations: vec![there(66).to_string()],
        ..Default::default()
    };
    lists.install(snapshot, [].into(), [].into());
    let guests = ForGuests {
        guard: Arc::new(fake::guard(&Arc::new(network))),
        lists: Arc::new(lists),
        id: "all".into(),
    };
    InTheTests(Arc::new(guests), internet)
}

/// User and system time of this process, in milliseconds.
fn processor() -> Option<u64> {
    let stat = std::fs::read_to_string("/proc/self/stat").ok()?;
    let mut after_name = stat.rsplit_once(") ")?.1.split(' ').skip(11);
    let ticks = |s: Option<&str>| s?.parse::<u64>().ok();
    // The unit is a hundredth of a second on every Linux.
    Some(10 * (ticks(after_name.next())? + ticks(after_name.next())?))
}

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let _ = rustls::crypto::ring::default_provider().install_default();
    tracing_subscriber::fmt()
        .with_env_filter(tracing_subscriber::EnvFilter::from_default_env())
        .with_writer(std::io::stderr)
        .init();
    let settings = std::env::args().nth(1).expect("the settings");
    let s: Settings = serde_json::from_str(&settings).expect("settings that can be read");
    let credential = s.credential;
    let (moves, addresses) = tokio::sync::watch::channel(s.addresses);
    let mut word = Word {
        own: true,
        guests: s.guests,
        rate: 10_000_000,
        customers: s.customers,
    };
    let guests = for_guests(s.internet);
    let guard = guests.0.guard.clone();
    guard.let_guests(word.guests > 0);
    let (switch, open) = tokio::sync::watch::channel(Open::from(word));
    let no = {
        let (switch, guard) = (switch.clone(), guard.clone());
        move || {
            guard.let_guests(false);
            switch.send_modify(|open| open.guests = None);
            true
        }
    };
    let key = [s.key.unwrap_or(7); 32];
    let own_key = boringtun::x25519::StaticSecret::from(key);
    let doors = Doors {
        own_key: boringtun::x25519::PublicKey::from(&own_key).to_bytes(),
        // It lets everybody everywhere: that they come to the desk and no further is not its work.
        desk: Arc::new(MadeUp(s.internet)),
    };
    let config = Config {
        server: s.server,
        credential: Arc::new(move || Some(credential.clone())),
        key,
        version: "0.0.0".into(),
        state: s.state,
        outside: Arc::new(MadeUp(s.internet)),
        outside_for_guests: Arc::new(move |_| Arc::new(guests.clone())),
        customers: Some(Arc::new(doors)),
        stop: Arc::new(no),
        clock: Clock::default(),
        pretend: (!s.through.is_empty()).then_some(Pretend {
            through: s.through,
            addresses,
            alone: Duration::from_secs(s.alone),
        }),
    };
    let status = iogrid_home_vpn::start(config, open, || async {});
    let (line, mut lines) = tokio::sync::mpsc::unbounded_channel();
    std::thread::spawn(move || {
        for said in std::io::stdin().lock().lines().map_while(Result::ok) {
            let _ = line.send(said);
        }
    });
    let mut every = tokio::time::interval(Duration::from_millis(500));
    loop {
        tokio::select! {
            said = lines.recv() => match said.as_deref() {
                Some("on") => _ = switch.send(word.into()),
                Some("off") => _ = switch.send(Open::default()),
                Some("clock") => println!("{}", iogrid_home_vpn::clock_table()),
                Some(new) if new.starts_with('{') => {
                    word = serde_json::from_str(new).expect("for whom it is open");
                    guard.let_guests(word.guests > 0);
                    let _ = switch.send(word.into());
                }
                // The addresses that this computer has from now on.
                Some(all) => _ = moves.send(serde_json::from_str(all).expect("addresses")),
                None => return,
            },
            _ = every.tick() => {
                let status = status.borrow().clone();
                println!("{}", serde_json::json!({"status": status, "processor_ms": processor()}));
            }
        }
    }
}
