//! The one place that decides which addresses a customer may reach.
//!
//! Traffic of a customer (proxy or VPN) that leaves through this machine
//! reaches the public internet only: never this machine, never the network it
//! stands in, never another private or special address. Every path that opens
//! a connection or forwards a packet for a customer asks [`EgressGuard`]. So
//! does what this machine fetches itself because a customer has named it, the
//! image of a program: with a guard of its own, for that needs no yes to the
//! sharing of the connection ([`EgressGuard::public_addresses`]).
//!
//! - **Only when the owner shares his connection.** That is off until
//!   [`EgressGuard::share`] says otherwise, and off again at once: what is open
//!   then ends ([`EgressGuard::unshared`]).
//! - **The owner's own devices** (`iogrid_line::own_devices`) are no customers and have a
//!   yes of their own, [`EgressGuard::let_own_devices`]: neither yes stands for
//!   the other. All that is refused to customers is refused to them, and every
//!   port for mail as well. Those that come through our server do not get back
//!   to it: they reach it without this home.
//! - **Guests**, strangers at the VPN who go out through this home
//!   (docs/adr/0033), have a third yes, [`EgressGuard::let_guests`]. They get the
//!   least: all that is refused to the others, our own server, every port that is
//!   not in a short list ([`GUESTS_TCP_PORTS`], [`GUESTS_LOW_UDP_PORTS`]), and
//!   nothing but TCP and UDP.
//! - **Refused unless public.** Every range of [`NOT_PUBLIC`].
//! - **IPv4 only.** A home router also has IPv6 addresses of its own on the
//!   line, often from another block than the home's, and answers on them from
//!   the inside. Nothing on this machine can tell which they are, but anybody
//!   who traces the way to the home sees them. So no IPv6 traffic of customers
//!   leaves, also none to a form that carries an IPv4 address.
//! - **Blocks that carriers number their inside with.** They belong to
//!   somebody else, and a home router can have one of them as its address on
//!   the line while the internet sees another one ([`NOT_PUBLIC`] names them).
//! - **The home's public IPv4 addresses.** Refused are the networks of this
//!   machine's interfaces, the address the home is seen under from outside,
//!   because its router answers on it from the inside, and the /24 around
//!   that one, because a line with several addresses gets neighbouring ones.
//! - **Unknown is refused.** Our own server tells the address the home is
//!   seen under. Where a gateway in front of it hides that, public STUN servers
//!   tell it (`stun.rs`). Until the address is known, nothing leaves. The answer
//!   holds for [`VALID_FOR`], for [`VALID_FOR_SILENT`] when our server is
//!   silent, and until this machine's interfaces change. The owner's own
//!   devices also come here without our server: while they may, the STUN
//!   servers are asked when it is silent.
//!   [`EgressGuard::keep_current`] says when it is asked again.
//! - **Only the way to the internet.** A target that this machine reaches
//!   through another interface than our server (the VPN of an employer, a
//!   second line) is refused, whatever its address.
//! - **The address that is connected to is the one that was checked.** A name
//!   is looked up once; [`EgressGuard::dial`] takes only the checked answers
//!   and checks each again when its turn comes. Names without a dot and those
//!   under `.local` are not looked up at all.
//! - **No port of a protocol that home routers take part in, and no mail.**
//!   [`REFUSED_PORTS`] and [`MAIL_PORT`].
//! - **A VPN customer speaks for himself.** Only TCP, UDP and ICMP leave, from
//!   his tunnel address, and an ICMP error only about a packet he was sent.
//!
//! What the owner of a machine should know:
//!
//! - The guard knows the address that the home is seen under. If the home has
//!   other public addresses as well, in another /24, `--public-ip` names one
//!   that customers must not reach either. That is so too when the router sends
//!   the questions to our server or the STUN servers over another line, or
//!   through a VPN of its own, than the rest: nothing on this machine shows it.
//! - When the machine sends all its traffic through a VPN, that is its way to
//!   the internet, and what is behind that VPN counts as the internet.
//!
//! The rules of the machine's firewall are in `firewall.rs`.

use std::collections::HashMap;
use std::io;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr};
use std::sync::{Arc, PoisonError, RwLock};
use std::time::Duration;

use async_trait::async_trait;
use hyper_util::client::legacy::connect::HttpInfo;
use tokio::net::TcpStream;
use tokio::sync::{watch, Mutex, Notify};
use tokio::time::Instant;

use crate::{beside_vpn, stun};

/// How often this machine's interfaces and ways are looked at.
const LOOK_INTERVAL: Duration = Duration::from_secs(1);

/// After so many questions in a row without an answer the log says why.
const FAILURES_TOLD: u32 = 3;

/// Two pings of our server and something over. When it has been silent for so
/// long, the line may have a new address, so it is asked.
const SILENT_AFTER: Duration = Duration::from_secs(11);

/// The longest time between two questions while our server is silent or this
/// home's address is not known.
const ASK_INTERVAL: Duration = Duration::from_secs(10);

/// The same while our server is heard. A home with two lines is seen under the
/// other address at some of these questions.
const ASK_INTERVAL_HEARD: Duration = Duration::from_secs(120);

/// How long an answer holds while our server is heard but does not answer.
const VALID_FOR: Duration = Duration::from_secs(5 * 60);

/// How long it holds when nothing at all comes from our server: the line may
/// have a new address. An outage of our server that takes longer closes the
/// home until the server is back, unless the STUN servers are asked instead.
const VALID_FOR_SILENT: Duration = Duration::from_secs(60);

/// How many addresses the home was seen under are remembered (a home with two
/// lines shows one at a time).
const MAX_OUTSIDE: usize = 8;

/// How many targets the way is remembered for, until the next look.
const MAX_WAYS: usize = 4096;

/// An address range: any address in it, and the length of its prefix.
type Range = (Ipv4Addr, u8);

const fn net(a: u8, b: u8, c: u8) -> Ipv4Addr {
    Ipv4Addr::new(a, b, c, 0)
}

/// Ranges that are not the public internet, each with the word the log shows.
/// The same table for the Go services is in `coordinator/shared/publicnet`.
///
/// Most are from the IANA special-purpose registry. Those named `inside_carrier`
/// are blocks that some carriers and clouds use inside their networks, so they
/// can be the outside address of a home router. They are on the internet too:
/// 25/8 belongs to the UK Ministry of Defence, the others to the US Department
/// of Defense. If these two offer something to the public from there, customers
/// do not reach it through a home; we know of nothing. Blocks with other public
/// users are not in the table, such as 9/8 (a DNS resolver for everybody) and
/// 51/8 (hosting companies).
const NOT_PUBLIC: &[(Ipv4Addr, u8, &str)] = &[
    (net(0, 0, 0), 8, "this_host"),
    (net(7, 0, 0), 8, "inside_carrier"),
    (net(10, 0, 0), 8, "private"),
    (net(11, 0, 0), 8, "inside_carrier"),
    (net(21, 0, 0), 8, "inside_carrier"),
    (net(22, 0, 0), 8, "inside_carrier"),
    (net(25, 0, 0), 8, "inside_carrier"),
    (net(26, 0, 0), 8, "inside_carrier"),
    (net(28, 0, 0), 8, "inside_carrier"),
    (net(29, 0, 0), 8, "inside_carrier"),
    (net(30, 0, 0), 8, "inside_carrier"),
    (net(33, 0, 0), 8, "inside_carrier"),
    (net(55, 0, 0), 8, "inside_carrier"),
    (net(100, 64, 0), 10, "carrier_nat"),
    (net(127, 0, 0), 8, "loopback"),
    (net(169, 254, 0), 16, "link_local"),
    (net(172, 16, 0), 12, "private"),
    (net(192, 0, 0), 24, "protocol_assignment"),
    (net(192, 0, 2), 24, "documentation"),
    (net(192, 88, 99), 24, "6to4_relay"),
    (net(192, 168, 0), 16, "private"),
    (net(198, 18, 0), 15, "benchmark"),
    (net(198, 51, 100), 24, "documentation"),
    (net(203, 0, 113), 24, "documentation"),
    (net(224, 0, 0), 4, "multicast"),
    (net(240, 0, 0), 4, "reserved"),
];

/// Ports that customers do not reach, over TCP or UDP. Many home routers take
/// part in the protocols on them (application level gateways). Web browsers do
/// not connect to most of these ports either. The same list for the Go services
/// is in `coordinator/shared/publicnet`.
const REFUSED_PORTS: [u16; 19] = [
    21,    // FTP
    69,    // TFTP
    111,   // Sun RPC
    137,   // NetBIOS names
    161,   // SNMP
    514,   // remote shell
    554,   // RTSP
    1701,  // L2TP
    1719,  // H.323
    1720,  // H.323
    1723,  // PPTP
    2000,  // SCCP
    5060,  // SIP
    5061,  // SIP over TLS
    6566,  // SANE
    6667,  // IRC
    7070,  // RTSP
    8554,  // RTSP
    10080, // Amanda
];

/// Mail from server to server. An address that sends some ends on the block
/// lists of the others, and this one is the home's. The gateways refuse it too.
const MAIL_PORT: u16 = 25;

/// Ports over which a mail program hands in its mail. Refused to the owner's own
/// devices as well: a program on a phone that sends mail behind its owner's
/// back would bring the home onto the block lists.
const HAND_IN_MAIL_PORTS: [u16; 3] = [465, 587, 2525];

/// What a browser and the apps of a phone connect to. Everything else is
/// refused to guests: no mail, neither sending nor reading, no remote control,
/// no file shares, no databases.
const GUESTS_TCP_PORTS: [u16; 17] = [
    80, 443, 8080, 8443, // websites
    853,  // encrypted names
    3478, 3479, 3480, 3481, 5349, // calls, when datagrams are blocked
    4244, 5222, 5223, 5242, // messengers, Apple's messages
    5228, 5229, 5230, // Google's messages
];

/// The ports below 1024 to which guests may send datagrams: time, QUIC, encrypted
/// names, and calls over Wi-Fi. Calls and games have theirs above. Plain names are
/// asked of this home, which has the lists for them.
const GUESTS_LOW_UDP_PORTS: [u16; 5] = [123, 443, 500, 853, 4500];

/// Services above 1023 that are only attacked from far away: databases, remote
/// control, and those that answer with much more than they were asked. And the
/// one port that our own exits have open (installer/linux), so that no guest
/// reaches them and we need not tell a home where they all are.
const GUESTS_REFUSED_UDP_PORTS: [u16; 8] =
    [1434, 1900, 3389, 3702, 5353, 5683, 11211, OUR_EXITS_PORT];
const OUR_EXITS_PORT: u16 = 51820;

fn refused_port(port: u16) -> bool {
    port == MAIL_PORT || REFUSED_PORTS.contains(&port)
}

/// Whether nobody of this kind may connect, or send a datagram, to the port.
fn refused_to(whose: For, protocol: u8, port: u16) -> bool {
    let for_this_kind = match (whose, protocol) {
        (For::Guests, TCP) => !GUESTS_TCP_PORTS.contains(&port),
        (For::Guests, _) => {
            (port < 1024 && !GUESTS_LOW_UDP_PORTS.contains(&port))
                || GUESTS_REFUSED_UDP_PORTS.contains(&port)
        }
        (For::OwnDevices { .. }, TCP) => HAND_IN_MAIL_PORTS.contains(&port),
        _ => false,
    };
    refused_port(port) || for_this_kind
}

/// Whether `ip` lies in the range.
fn within(ip: Ipv4Addr, (net, len): Range) -> bool {
    let differ = u32::from(ip) ^ u32::from(net);
    differ.checked_shr(32 - u32::from(len)).unwrap_or(0) == 0
}

/// Why `ip` is no address of the public internet; `None` when it is one.
fn special(ip: Ipv4Addr) -> Option<&'static str> {
    NOT_PUBLIC
        .iter()
        .find(|(net, len, _)| within(ip, (*net, *len)))
        .map(|(_, _, name)| *name)
}

/// The IPv4 addresses of this machine's interfaces, each with its prefix length.
fn interfaces() -> io::Result<Vec<Range>> {
    Ok(if_addrs::get_if_addrs()?
        .into_iter()
        .filter_map(|interface| match interface.addr {
            if_addrs::IfAddr::V4(a) => Some((a.ip, a.prefixlen)),
            if_addrs::IfAddr::V6(_) => None,
        })
        .collect())
}

/// Whether `ip` is an address of somebody on the public internet: no private
/// one, no example, and none that carries an IPv4 address inside.
fn is_public_v6(ip: Ipv6Addr) -> bool {
    let [first, second, ..] = ip.segments();
    let special = first == 0x2001 && (second < 0x200 || second == 0xdb8) || first == 0x2002;
    first & 0xe000 == 0x2000 && !special
}

/// Why no home reaches `ip` for a customer, whichever home it is; `None` when
/// that depends on the home, and then its [`EgressGuard`] says it.
pub fn not_public(ip: IpAddr) -> Option<&'static str> {
    match ip {
        IpAddr::V4(ip) => special(ip),
        IpAddr::V6(_) => Some("ipv6"),
    }
}

/// Whether `address` can be the one that a home is seen under. When it is not,
/// a gateway in front of our `server` has put its own address there.
fn is_outside(address: Ipv4Addr, server: Ipv4Addr) -> bool {
    special(address).is_none() && address != server
}

/// The reason while the owner does not share his connection.
pub const NOT_SHARED: &str = "not_shared";

/// The reason before it is known what belongs to this home.
pub const ADDRESS_UNKNOWN: &str = "own_address_unknown";

/// The reason while the owner's own devices may not use it.
pub const NOT_FOR_OWN_DEVICES: &str = "not_for_own_devices";

/// The reason while no guest may use it.
pub const NOT_FOR_GUESTS: &str = "not_for_guests";

/// For whom a connection is opened. The owner says yes to each of them apart.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum For {
    Customers,
    /// `directly`: not through our server.
    OwnDevices {
        directly: bool,
    },
    /// Strangers at the VPN who go out through this home.
    Guests,
}

/// How this home is seen from outside.
#[derive(Debug, Clone)]
pub struct Seen {
    /// The address the questions came from; several where a home has more lines
    /// than one.
    pub addresses: Vec<Ipv4Addr>,
    /// The address of our server.
    pub server: Ipv4Addr,
    /// The address of this machine that the question left from: the way that
    /// the answer is about.
    pub way: Ipv4Addr,
}

/// What the guard needs from this machine; tests put a world in memory here.
#[async_trait]
pub trait Network: Send + Sync {
    /// Look a `host:port` up.
    async fn resolve(&self, target: &str) -> io::Result<Vec<SocketAddr>>;
    /// Open a TCP connection to exactly this address.
    async fn dial(&self, addr: SocketAddr) -> io::Result<TcpStream>;
    /// The addresses of this machine's interfaces, each with its prefix length.
    fn interfaces(&self) -> io::Result<Vec<(Ipv4Addr, u8)>>;
    /// The IPv6 addresses of this machine.
    fn addresses_v6(&self) -> io::Result<Vec<Ipv6Addr>> {
        Ok(Vec::new())
    }
    /// The address of this machine that packets to `to` leave from.
    fn source(&self, to: Ipv4Addr) -> io::Result<Ipv4Addr>;
    /// The name of the interface that has this address.
    fn interface_of(&self, address: Ipv4Addr) -> Option<String>;
    /// Ask which address this home is seen under: our server, and others when it
    /// cannot see that.
    async fn ask_outside(&self) -> io::Result<Seen>;
    /// The same without our server, for packets that leave from `way`.
    async fn ask_others(&self, _way: Ipv4Addr) -> io::Result<Vec<Ipv4Addr>> {
        Err(io::ErrorKind::Unsupported.into())
    }
}

/// The certificate authority of a test, whose services have no public name.
fn authority_of_a_test() -> Option<reqwest::Certificate> {
    let file = cfg!(feature = "test-ca").then(|| std::env::var_os("IOGRID_TEST_CA"))??;
    reqwest::Certificate::from_pem(&std::fs::read(file).ok()?).ok()
}

struct SystemNetwork {
    http: reqwest::Result<reqwest::Client>,
    question: String,
    stun: Vec<String>,
}

impl SystemNetwork {
    /// Asks the way customers' traffic goes now: over IPv4, through no HTTP
    /// proxy, and each time on a new connection. An old one may still go
    /// another way, or hang after the line has reconnected.
    fn http(from: Ipv4Addr) -> reqwest::ClientBuilder {
        let http = reqwest::Client::builder()
            .user_agent(concat!("iogridd/", env!("CARGO_PKG_VERSION")))
            .local_address(IpAddr::from(from))
            .no_proxy()
            .pool_max_idle_per_host(0)
            .timeout(Duration::from_secs(5));
        authority_of_a_test()
            .into_iter()
            .fold(http, reqwest::ClientBuilder::add_root_certificate)
    }

    fn new(coordinator_url: &str) -> Self {
        Self {
            http: Self::http(Ipv4Addr::UNSPECIFIED).build(),
            question: format!(
                "{}/api/v1/providers/address",
                coordinator_url.trim_end_matches('/')
            ),
            stun: stun::SERVERS.map(String::from).to_vec(),
        }
    }
}

#[async_trait]
impl Network for SystemNetwork {
    async fn resolve(&self, target: &str) -> io::Result<Vec<SocketAddr>> {
        Ok(tokio::net::lookup_host(target).await?.collect())
    }

    async fn dial(&self, addr: SocketAddr) -> io::Result<TcpStream> {
        beside_vpn::connect(addr).await
    }

    fn interfaces(&self) -> io::Result<Vec<(Ipv4Addr, u8)>> {
        interfaces()
    }

    fn addresses_v6(&self) -> io::Result<Vec<Ipv6Addr>> {
        let all = if_addrs::get_if_addrs()?.into_iter();
        let v6 = all.filter_map(|interface| match interface.ip() {
            IpAddr::V4(_) => None,
            IpAddr::V6(ip) => Some(ip),
        });
        Ok(v6.collect())
    }

    fn source(&self, to: Ipv4Addr) -> io::Result<Ipv4Addr> {
        // Connecting a UDP socket sends nothing; the system only chooses the
        // way, by the same rules as for a TCP connection.
        let socket = std::net::UdpSocket::bind((beside_vpn::from(to), 0))?;
        socket.connect((to, 9))?;
        match socket.local_addr()?.ip() {
            IpAddr::V4(ip) => Ok(ip),
            IpAddr::V6(_) => Err(io::ErrorKind::AddrNotAvailable.into()),
        }
    }

    fn interface_of(&self, address: Ipv4Addr) -> Option<String> {
        let mut interfaces = if_addrs::get_if_addrs().ok()?.into_iter();
        let its = interfaces.find(|interface| interface.ip() == address)?;
        // A further address of `eth0` can have the label `eth0:1` on Linux.
        its.name.split(':').next().map(String::from)
    }

    async fn ask_outside(&self) -> io::Result<Seen> {
        #[derive(serde::Deserialize)]
        struct Answer {
            address: Ipv4Addr,
        }
        let past_the_vpn = beside_vpn::own_address().map(|own| Self::http(own).build());
        let http = past_the_vpn.as_ref().unwrap_or(&self.http).as_ref();
        let http = http.map_err(|e| io::Error::other(e.to_string()))?;
        let answer = http.get(&self.question).send().await;
        let answer = answer.and_then(reqwest::Response::error_for_status);
        let answer = answer.map_err(io::Error::other)?;
        let asked = answer.extensions().get::<HttpInfo>();
        let asked = asked.map(|a| (a.remote_addr().ip(), a.local_addr().ip()));
        let Some((IpAddr::V4(server), IpAddr::V4(way))) = asked else {
            return Err(io::Error::other("not asked over IPv4"));
        };
        let Answer { address } = answer.json().await.map_err(io::Error::other)?;
        let addresses = if is_outside(address, server) {
            vec![address]
        } else {
            stun::seen(&self.stun, way).await.map_err(|e| {
                let why =
                    format!("it sees {address}, which is not this home's, and STUN fails: {e}");
                io::Error::new(e.kind(), why)
            })?
        };
        Ok(Seen {
            addresses,
            server,
            way,
        })
    }

    async fn ask_others(&self, way: Ipv4Addr) -> io::Result<Vec<Ipv4Addr>> {
        stun::seen(&self.stun, way).await
    }
}

/// Why a customer got no connection.
#[derive(Debug, thiserror::Error)]
pub enum EgressError {
    /// The name was not found.
    #[error("resolve_failed: {0}")]
    Resolve(#[source] io::Error),
    /// The target is not on the public internet.
    #[error("target_blocked:{0}")]
    Blocked(&'static str),
    /// The target did not answer.
    #[error("dial_failed: {0}")]
    Dial(#[source] io::Error),
}

/// Addresses the guard has checked. Only [`EgressGuard::resolve`] makes them
/// and [`EgressGuard::dial`] takes nothing else, so an unchecked address or a
/// second lookup cannot get in between.
#[derive(Debug)]
pub struct PublicAddrs {
    checked: Vec<SocketAddr>,
    whose: For,
}

/// What is known about this home.
#[derive(Default)]
struct Home {
    /// This machine's interfaces; `None` = they could not be read yet.
    interfaces: Option<Vec<Range>>,
    /// The last look at them failed.
    unreadable: bool,
    /// When our server last sent something on its open stream.
    heard: Option<Instant>,
    /// Addresses the home has been seen under, the current one last. They stay
    /// refused also when nothing is known any more.
    outside: Vec<Ipv4Addr>,
    /// `None` = the home's address is not known.
    answered: Option<Answered>,
    /// The address of our server when it was asked last.
    server: Option<Ipv4Addr>,
    /// How often what was known has been dropped. An answer to a question from
    /// before that does not count.
    dropped: u64,
}

/// The last answer of our server.
#[derive(Clone, Copy)]
struct Answered {
    at: Instant,
    /// The server, and the address of this machine it was asked from.
    server: Ipv4Addr,
    way: Ipv4Addr,
}

impl Home {
    /// The address the home is seen under, if this home is known now.
    fn address(&self) -> Option<Ipv4Addr> {
        let answered = self.answered?.at;
        let last = self.heard.map_or(answered, |heard| heard.max(answered));
        let known = self.interfaces.is_some()
            && answered.elapsed() < VALID_FOR
            && last.elapsed() < VALID_FOR_SILENT;
        self.outside.last().copied().filter(|_| known)
    }

    fn forget(&mut self) {
        self.answered = None;
        self.dropped += 1;
    }
}

/// Decides which addresses customers may reach. One per daemon.
pub struct EgressGuard {
    network: Arc<dyn Network>,
    /// Whether the owner shares this connection with customers.
    shared: watch::Sender<bool>,
    /// Whether the owner's own devices use it.
    own_devices: watch::Sender<bool>,
    /// Whether guests use it.
    guests: watch::Sender<bool>,
    /// An address of the home that the operator has set. It is refused too,
    /// but it does not stand for the answer of our server: a line changes.
    by_hand: Option<Ipv4Addr>,
    home: RwLock<Home>,
    /// The address of this machine that packets to a target leave from, since
    /// the last look; `None` = there is no way. The VPN asks for every packet.
    ways: RwLock<HashMap<Ipv4Addr, Option<Ipv4Addr>>>,
    /// Held while our server is asked.
    asking: Mutex<()>,
    /// Wakes [`EgressGuard::keep_current`].
    ask_now: Notify,
    known: watch::Sender<Option<Ipv4Addr>>,
    /// Why the last question brought no answer that counts.
    failed: RwLock<Option<String>>,
}

impl EgressGuard {
    /// A guard for this machine, which lets nothing out before [`Self::share`].
    /// `coordinator_url` is the server that tells the home's address, `by_hand`
    /// one that the operator has set.
    pub fn new(coordinator_url: &str, by_hand: Option<Ipv4Addr>) -> Self {
        Self::with_network(Arc::new(SystemNetwork::new(coordinator_url)), by_hand)
    }

    /// A guard on top of another [`Network`].
    pub fn with_network(network: Arc<dyn Network>, by_hand: Option<Ipv4Addr>) -> Self {
        let guard = Self {
            network,
            shared: watch::Sender::new(false),
            own_devices: watch::Sender::new(false),
            guests: watch::Sender::new(false),
            by_hand,
            home: RwLock::default(),
            ways: RwLock::default(),
            asking: Mutex::default(),
            ask_now: Notify::new(),
            known: watch::Sender::new(None),
            failed: RwLock::default(),
        };
        guard.read_interfaces();
        guard
    }

    /// Let customers use this connection, or no longer.
    pub fn share(&self, yes: bool) {
        self.shared.send_replace(yes);
    }

    /// Whether they may now.
    pub fn shared(&self) -> watch::Receiver<bool> {
        self.shared.subscribe()
    }

    /// Comes back when they may not. What is open for one ends then.
    pub async fn unshared(&self) {
        let _ = self.shared().wait_for(|shared| !shared).await;
    }

    /// Let the owner's own devices use this connection, or no longer.
    pub fn let_own_devices(&self, yes: bool) {
        self.own_devices.send_replace(yes);
    }

    /// Whether they may, now and later.
    pub fn own_devices(&self) -> watch::Receiver<bool> {
        self.own_devices.subscribe()
    }

    /// Whether they may now.
    pub fn lets_own_devices(&self) -> bool {
        *self.own_devices.borrow()
    }

    /// Comes back when they may not. What is open for one ends then.
    pub async fn no_own_devices(&self) {
        let _ = self.own_devices.subscribe().wait_for(|yes| !yes).await;
    }

    /// Let guests use this connection, or no longer.
    pub fn let_guests(&self, yes: bool) {
        self.guests.send_replace(yes);
    }

    /// Whether they may now.
    pub fn lets_guests(&self) -> bool {
        *self.guests.borrow()
    }

    /// Comes back when they may not. What is open for one ends then.
    pub async fn no_guests(&self) {
        let _ = self.guests.subscribe().wait_for(|yes| !yes).await;
    }

    /// Why nobody of this kind may use the connection now.
    fn no_yes(&self, whose: For) -> Option<&'static str> {
        let (yes, reason) = match whose {
            For::Customers => (&self.shared, NOT_SHARED),
            For::OwnDevices { .. } => (&self.own_devices, NOT_FOR_OWN_DEVICES),
            For::Guests => (&self.guests, NOT_FOR_GUESTS),
        };
        (!*yes.borrow()).then_some(reason)
    }

    /// Why customers may not reach `ip`; `None` when they may. The VPN asks
    /// this for every packet.
    pub fn refusal(&self, ip: IpAddr) -> Option<&'static str> {
        self.refusal_for(For::Customers, ip)
    }

    fn refusal_for(&self, whose: For, ip: IpAddr) -> Option<&'static str> {
        if let Some(reason) = self.no_yes(whose) {
            return Some(reason);
        }
        if let Some(range) = not_public(ip) {
            return Some(range);
        }
        let IpAddr::V4(ip) = ip else {
            return Some("ipv6");
        };
        let way = {
            let home = self.home.read().unwrap_or_else(PoisonError::into_inner);
            let (Some(interfaces), Some(_), Some(Answered { server, way, .. })) =
                (&home.interfaces, home.address(), home.answered)
            else {
                return Some(ADDRESS_UNKNOWN);
            };
            let not_back = matches!(whose, For::OwnDevices { directly: false } | For::Guests);
            if not_back && ip == server {
                return Some("our_server");
            }
            if interfaces.iter().any(|range| within(ip, *range)) {
                return Some("own_network");
            }
            let mut own = home.outside.iter().chain(&self.by_hand);
            if own.any(|own| within(ip, (*own, 24))) {
                return Some("own_address");
            }
            way
        };
        (!self.goes_by(way, ip)).then_some("not_by_the_internet")
    }

    /// Whether the tunnel of a guest may come from `ip`, and packets of ours go there
    /// before anybody has shown to be there. A guest says himself where he is, so he
    /// could name what stands in this home. IPv6 counts here, unlike for what a guest
    /// reaches: many phones have nothing else, and the home's own network is known by
    /// this machine's addresses in it.
    pub fn guest_may_be_at(&self, ip: IpAddr) -> bool {
        let IpAddr::V6(ip) = ip else {
            return self.refusal_for(For::Guests, ip).is_none();
        };
        // The largest network that a home gets.
        let network = |ip: Ipv6Addr| ip.segments()[..3].to_vec();
        let Ok(own) = self.network.addresses_v6() else {
            return false;
        };
        self.no_yes(For::Guests).is_none()
            && is_public_v6(ip)
            && !own.into_iter().any(|own| network(own) == network(ip))
    }

    /// Whether packets to `ip` leave from the address `way` of this machine.
    fn goes_by(&self, way: Ipv4Addr, ip: Ipv4Addr) -> bool {
        let ways = self.ways.read().unwrap_or_else(PoisonError::into_inner);
        if let Some(known) = ways.get(&ip) {
            return *known == Some(way);
        }
        drop(ways);
        let from = self.network.source(ip).ok();
        let mut ways = self.ways.write().unwrap_or_else(PoisonError::into_inner);
        if ways.len() >= MAX_WAYS {
            ways.clear();
        }
        ways.insert(ip, from);
        from == Some(way)
    }

    /// Look `target` (`host:port`) up, once, and keep the answers customers
    /// may reach.
    pub async fn resolve(&self, target: &str) -> Result<PublicAddrs, EgressError> {
        self.resolve_for(For::Customers, target).await
    }

    async fn resolve_for(&self, whose: For, target: &str) -> Result<PublicAddrs, EgressError> {
        // Before a name is looked up, which is traffic too.
        if let Some(reason) = self.no_yes(whose) {
            return Err(EgressError::Blocked(reason));
        }
        if only_known_at_home(target) {
            return Err(EgressError::Blocked("local_name"));
        }
        self.read_interfaces();
        if self.address().is_none() {
            let _one = self.asking.lock().await;
            if self.address().is_none() {
                let _ = self.ask().await; // refused below when that has failed
            }
        }
        let answers = self.network.resolve(target).await;
        let answers = answers.map_err(EgressError::Resolve)?;
        let mut refused = None;
        let mut public = Vec::with_capacity(answers.len());
        for addr in answers {
            let reason = if refused_to(whose, TCP, addr.port()) {
                Some("refused_port")
            } else {
                self.refusal_for(whose, addr.ip())
            };
            match reason {
                None => public.push(addr),
                reason => refused = reason,
            }
        }
        if !public.is_empty() {
            return Ok(PublicAddrs {
                checked: public,
                whose,
            });
        }
        Err(match refused {
            Some(reason) => EgressError::Blocked(reason),
            None => EgressError::Resolve(io::Error::other("no addresses")),
        })
    }

    /// [`EgressGuard::resolve`] for a client that connects by itself: to these
    /// addresses, at once, and without looking the name up again.
    pub async fn public_addresses(&self, target: &str) -> Result<Vec<SocketAddr>, EgressError> {
        Ok(self.resolve(target).await?.checked)
    }

    /// Connect to the first checked address that answers. Those before it may
    /// have taken long, so each is checked again.
    pub async fn dial(&self, addrs: &PublicAddrs) -> Result<TcpStream, EgressError> {
        let mut failure = EgressError::Dial(io::Error::other("no addresses"));
        for addr in &addrs.checked {
            if let Some(reason) = self.refusal_for(addrs.whose, addr.ip()) {
                failure = EgressError::Blocked(reason);
                continue;
            }
            match self.network.dial(*addr).await {
                Ok(stream) => return Ok(crate::at_once(stream)),
                Err(e) => failure = EgressError::Dial(e),
            }
        }
        Err(failure)
    }

    /// [`EgressGuard::resolve`] and [`EgressGuard::dial`] in one step.
    pub async fn connect(&self, target: &str) -> Result<TcpStream, EgressError> {
        self.dial(&self.resolve(target).await?).await
    }

    /// What a name means, for one of the owner's own devices that has come
    /// directly. The system of this machine is asked, as by every program on it,
    /// so nobody hears of the name who does not hear of those anyway.
    pub async fn addresses_for_own_device(&self, name: &str) -> Result<Vec<Ipv4Addr>, EgressError> {
        self.addresses_for(For::OwnDevices { directly: true }, name)
            .await
    }

    /// The same for a guest.
    pub async fn addresses_for_guest(&self, name: &str) -> Result<Vec<Ipv4Addr>, EgressError> {
        self.addresses_for(For::Guests, name).await
    }

    async fn addresses_for(&self, whose: For, name: &str) -> Result<Vec<Ipv4Addr>, EgressError> {
        let found = self.resolve_for(whose, &format!("{name}:443")).await?;
        let v4 = |addr: &SocketAddr| match addr.ip() {
            IpAddr::V4(ip) => Some(ip),
            IpAddr::V6(_) => None,
        };
        Ok(found.checked.iter().filter_map(v4).collect())
    }

    /// The same for one of the owner's own devices. `directly`: it has not come
    /// through our server.
    pub async fn connect_own_device(
        &self,
        target: &str,
        directly: bool,
    ) -> Result<TcpStream, EgressError> {
        let whose = For::OwnDevices { directly };
        self.dial(&self.resolve_for(whose, target).await?).await
    }

    /// The same for a guest.
    pub async fn connect_guest(&self, target: &str) -> Result<TcpStream, EgressError> {
        self.dial(&self.resolve_for(For::Guests, target).await?)
            .await
    }

    /// Whether a packet out of a customer's tunnel may go on. `tunnel` is this
    /// machine's address in the tunnel network.
    ///
    /// The kernel forwards each packet, and each fragment, by its own header,
    /// so that header is what is checked. IPv4 options are refused: a source
    /// route in them names a further destination. The sender must be a tunnel
    /// address: the kernel would deliver the answers to any other sender, and
    /// that could be a device of this home.
    ///
    /// The port is in the first fragment; one that is too short to show it is
    /// refused.
    ///
    /// The kernel applies an ICMP error to the connection of the packet it
    /// quotes. So that packet must have been one to this sender.
    pub fn check_outgoing(&self, packet: &[u8], tunnel: Range) -> Result<(), &'static str> {
        self.check_outgoing_for(For::Customers, packet, tunnel)
    }

    /// The same for one of the owner's own devices that has come directly.
    pub fn check_outgoing_own_device(
        &self,
        packet: &[u8],
        tunnel: Range,
    ) -> Result<(), &'static str> {
        self.check_outgoing_for(For::OwnDevices { directly: true }, packet, tunnel)
    }

    /// The same for a guest. Only whole datagrams and TCP: a fragment does not
    /// show its port, and nothing that a guest needs is ICMP.
    pub fn check_outgoing_guest(&self, packet: &[u8], tunnel: Range) -> Result<(), &'static str> {
        ipv4_addresses(packet).ok_or("not_plain_ipv4")?;
        if packet[9] == ICMP {
            return Err("not_tcp_udp");
        }
        let more_follow = packet[6] & 0x20 != 0;
        if more_follow || later_fragment(packet) {
            return Err("fragment");
        }
        self.check_outgoing_for(For::Guests, packet, tunnel)
    }

    fn check_outgoing_for(
        &self,
        whose: For,
        packet: &[u8],
        tunnel: Range,
    ) -> Result<(), &'static str> {
        let (sender, destination) = ipv4_addresses(packet).ok_or("not_plain_ipv4")?;
        if !within(sender, tunnel) || sender == tunnel.0 {
            return Err("foreign_sender");
        }
        if ![ICMP, TCP, UDP].contains(&packet[9]) {
            return Err("not_tcp_udp_icmp");
        }
        if icmp_error_about_another(packet, sender) {
            return Err("foreign_icmp_error");
        }
        if to_refused_port(whose, packet) {
            return Err("refused_port");
        }
        self.refusal_for(whose, destination.into())
            .map_or(Ok(()), Err)
    }

    /// Whether a packet from the network may go into a customer's tunnel: from
    /// public senders only. The exception is ICMP "fragmentation needed",
    /// which routers send from private addresses too and without which large
    /// packets vanish.
    pub fn check_incoming(&self, packet: &[u8]) -> Result<(), &'static str> {
        const FRAGMENTATION_NEEDED: [u8; 2] = [3, 4];
        if !*self.shared.borrow() {
            return Err(NOT_SHARED);
        }
        let (sender, _) = ipv4_addresses(packet).ok_or("not_plain_ipv4")?;
        if packet[9] == ICMP && packet.get(20..22) == Some(&FRAGMENTATION_NEEDED) {
            return Ok(());
        }
        self.refusal(sender.into()).map_or(Ok(()), Err)
    }

    /// The address this home is seen under; `None` while it is not known. Then
    /// nothing of customers leaves, so this home must not be on offer. A gap
    /// that the next question closes does not show here.
    pub fn known(&self) -> watch::Receiver<Option<Ipv4Addr>> {
        self.known.subscribe()
    }

    /// All addresses that this home has been seen under, and the one set by hand, while
    /// [`EgressGuard::known`] knows one; otherwise why not. A virtual machine gets its
    /// rules when it starts.
    pub fn own_addresses(&self) -> Result<Vec<Ipv4Addr>, String> {
        if self.known.borrow().is_none() {
            let failed = self.failed.read().unwrap_or_else(PoisonError::into_inner);
            return Err(failed
                .clone()
                .unwrap_or_else(|| "it has not answered".into()));
        }
        Ok(self.with_home(|home| home.outside.iter().chain(&self.by_hand).copied().collect()))
    }

    /// The interface that customers' traffic leaves by, if that is known.
    pub fn leaves_by(&self) -> Option<String> {
        let way = self.with_home(|home| home.answered)?.way;
        self.network.interface_of(way)
    }

    /// Drop what is known and ask at once: the line may have changed.
    pub fn ask_again(&self) {
        let mut home = self.home.write().unwrap_or_else(PoisonError::into_inner);
        home.forget();
        self.ask_now.notify_one();
    }

    /// Our server has sent something on its open stream, if only a ping: the
    /// line still has the address that stream was opened from.
    pub fn heard(&self) {
        let mut home = self.home.write().unwrap_or_else(PoisonError::into_inner);
        home.heard = Some(Instant::now());
    }

    /// Whether our server has been heard lately.
    pub fn hears(&self) -> bool {
        let heard = self.with_home(|home| home.heard);
        heard.is_some_and(|at| at.elapsed() < SILENT_AFTER)
    }

    /// Keep what is known about this home current, for as long as the daemon
    /// runs. This machine's interfaces and ways are looked at every second,
    /// also while a question to our server is on its way.
    pub async fn keep_current(&self) {
        let look = async {
            loop {
                if self.look() {
                    self.ask_now.notify_one();
                }
                tokio::time::sleep(LOOK_INTERVAL).await;
            }
        };
        tokio::join!(look, self.keep_asking());
    }

    /// Our server is asked at once when a stream to it opens (then the caller
    /// uses [`EgressGuard::ask_again`]), when this machine's interfaces or its
    /// way to the server change, and when the server falls silent. While all is
    /// well it is asked every one to two minutes; while it is silent or the
    /// address not known, at least every ten seconds. The times are random, so
    /// that homes do not ask in step.
    async fn keep_asking(&self) {
        let mut failed = 0;
        let mut told = false;
        loop {
            let (dropped, answer) = {
                let _one = self.asking.lock().await;
                self.look();
                let dropped = self.with_home(|home| home.dropped);
                (dropped, self.ask().await)
            };
            match answer {
                Ok(()) => (failed, told) = (0, false),
                Err(reason) => {
                    failed += 1;
                    if failed >= FAILURES_TOLD && !told && self.address().is_none() {
                        told = true;
                        tracing::warn!(
                            reason,
                            "our server does not tell this home's address: customers cannot be \
                             served; asking on"
                        );
                    }
                }
            }
            let asked = Instant::now();
            // 1, 2, 3 and so on up to 10 seconds after a failure.
            let soon = up_to(match failed {
                0 => ASK_INTERVAL,
                n => Duration::from_secs(n.into()).min(ASK_INTERVAL),
            });
            let later = up_to(ASK_INTERVAL_HEARD);
            // Until it is time, or what the answer was about has changed.
            while self.with_home(|home| home.dropped) == dropped {
                let quiet = failed == 0 && self.hears();
                let next = asked + if quiet { later } else { soon };
                if next <= Instant::now() {
                    break;
                }
                tokio::select! {
                    () = tokio::time::sleep_until(next.min(Instant::now() + LOOK_INTERVAL)) => {}
                    () = self.ask_now.notified() => {}
                }
            }
        }
    }

    /// Ask our server, once; whether the home's address is known from it.
    pub async fn refresh(&self) -> bool {
        let _one = self.asking.lock().await;
        self.look();
        self.ask().await.is_ok()
    }

    /// Look at this machine's interfaces and ways again; whether that has made
    /// the home unknown.
    fn look(&self) -> bool {
        let before = self.with_home(|home| home.dropped);
        self.read_interfaces();
        self.forget_ways();
        if let Some(Answered { server, way, .. }) = self.with_home(|home| home.answered) {
            if self.network.source(server).ok() != Some(way) {
                let mut home = self.home.write().unwrap_or_else(PoisonError::into_inner);
                home.forget();
            }
        }
        self.with_home(|home| home.dropped) != before
    }

    /// Why there is no answer that counts, if so. Called with [`Self::asking`]
    /// held.
    async fn ask(&self) -> Result<(), String> {
        let dropped = self.with_home(|home| home.dropped);
        let answer = match self.network.ask_outside().await {
            Ok(seen) => self.remember(seen, dropped),
            Err(e) => match self.seen_by_others().await {
                Some(seen) => self.remember(seen, dropped),
                None => Err(with_causes(&e)),
            },
        };
        if let Err(reason) = &answer {
            tracing::debug!(reason, "asking for this home's address failed");
        }
        let failed = answer.as_ref().err().cloned();
        *self.failed.write().unwrap_or_else(PoisonError::into_inner) = failed;
        let now = self.address();
        self.known.send_if_modified(|known| {
            let changed = *known != now;
            match now {
                Some(address) if changed => {
                    tracing::info!(%address, "home address known, customers can be served");
                }
                None if changed => tracing::warn!(
                    "home address no longer known: customers' traffic is refused, \
                     proxy and VPN are not offered"
                ),
                _ => {}
            }
            *known = now;
            changed
        });
        answer
    }

    /// Our server is silent. A tunnel of the owner's own device or of a guest goes on
    /// without it for a while (docs/contracts/vpn-way-v1.md), so others are asked then.
    async fn seen_by_others(&self) -> Option<Seen> {
        if !self.lets_own_devices() && !self.lets_guests() {
            return None;
        }
        let server = self.with_home(|home| home.server)?;
        let way = self.network.source(server).ok()?;
        let addresses = self.network.ask_others(way).await;
        Some(Seen {
            addresses: addresses.ok()?,
            server,
            way,
        })
    }

    fn remember(&self, seen: Seen, dropped: u64) -> Result<(), String> {
        let Seen {
            addresses,
            server,
            way,
        } = seen;
        let now = self.network.source(server);
        let now = now.map_err(|e| format!("no way to {server}: {e}"))?;
        let mut home = self.home.write().unwrap_or_else(PoisonError::into_inner);
        home.server = Some(server);
        let (own, wrong): (Vec<_>, Vec<_>) =
            addresses.into_iter().partition(|a| is_outside(*a, server));
        home.outside.retain(|known| !own.contains(known));
        home.outside.extend(own); // also when the answer as a whole does not count
        let too_many = home.outside.len().saturating_sub(MAX_OUTSIDE);
        home.outside.drain(..too_many);
        if let Some(wrong) = wrong.first() {
            return Err(format!("it sees {wrong}, which is not this home's"));
        }
        if home.dropped != dropped || now != way {
            return Err("this machine's network changed meanwhile".into());
        }
        let at = Instant::now();
        home.answered = Some(Answered { at, server, way });
        Ok(())
    }

    fn address(&self) -> Option<Ipv4Addr> {
        self.with_home(Home::address)
    }

    fn with_home<T>(&self, read: impl FnOnce(&Home) -> T) -> T {
        read(&self.home.read().unwrap_or_else(PoisonError::into_inner))
    }

    /// Whoever calls this asks our server next if the home is unknown then.
    fn read_interfaces(&self) {
        let found = match self.network.interfaces() {
            Ok(found) => found,
            Err(error) => {
                let mut home = self.home.write().unwrap_or_else(PoisonError::into_inner);
                if !std::mem::replace(&mut home.unreadable, true) {
                    tracing::warn!(
                        %error,
                        "reading this machine's addresses failed: the last ones count, and \
                         without any no customer is served; trying on"
                    );
                }
                return;
            }
        };
        // Some systems give no netmask for point-to-point interfaces; length
        // 0 must not stand for the whole internet.
        let found = found.into_iter();
        let mut found: Vec<Range> = found
            .map(|(ip, len)| (ip, if len == 0 { 32 } else { len }))
            .collect();
        found.sort_unstable();
        let mut home = self.home.write().unwrap_or_else(PoisonError::into_inner);
        home.unreadable = false;
        if home.interfaces.as_ref() != Some(&found) {
            // Another network, a VPN that has come up: another line, perhaps,
            // and other ways.
            home.interfaces = Some(found);
            home.forget();
            drop(home);
            self.forget_ways();
        }
    }

    fn forget_ways(&self) {
        let mut ways = self.ways.write().unwrap_or_else(PoisonError::into_inner);
        ways.clear();
    }
}

/// Whether the host of `target` (`host:port`) is a name that means something in
/// the home's own network only. Looking it up would ask the home's devices.
fn only_known_at_home(target: &str) -> bool {
    let host = target.rsplit_once(':').map_or(target, |(host, _)| host);
    let host = host.trim_end_matches('.').to_ascii_lowercase();
    !host.contains(['.', ':']) || host.ends_with(".local")
}

/// An error and what caused it, in one line.
fn with_causes(error: &dyn std::error::Error) -> String {
    let all = std::iter::successors(Some(error), |e| e.source());
    all.map(ToString::to_string).collect::<Vec<_>>().join(": ")
}

/// A random time between half of `longest` and all of it.
fn up_to(longest: Duration) -> Duration {
    longest.mul_f64(rand::Rng::gen_range(&mut rand::thread_rng(), 0.5..=1.0))
}

const ICMP: u8 = 1;
const TCP: u8 = 6;
const UDP: u8 = 17;

/// Whether an IPv4 packet is a fragment other than the first one. It has no
/// header of TCP, UDP or ICMP.
fn later_fragment(packet: &[u8]) -> bool {
    packet[6] & 0x1f != 0 || packet[7] != 0
}

/// Whether an IPv4 packet starts TCP or UDP to a port that is [`refused_to`] this
/// kind, or does not show to which port.
fn to_refused_port(whose: For, packet: &[u8]) -> bool {
    if packet[9] == ICMP || later_fragment(packet) {
        return false;
    }
    let port = packet.get(22..24).map(|p| u16::from_be_bytes([p[0], p[1]]));
    port.is_none_or(|port| refused_to(whose, packet[9], port))
}

/// Whether an IPv4 packet starts an ICMP error, and the packet that it quotes
/// was not one to `sender`.
fn icmp_error_about_another(packet: &[u8], sender: Ipv4Addr) -> bool {
    /// Unreachable, source quench, redirect, time exceeded, parameter problem.
    const ERRORS: [u8; 5] = [3, 4, 5, 11, 12];
    if packet[9] != ICMP || later_fragment(packet) {
        return false;
    }
    let is_error = packet.get(20).is_none_or(|kind| ERRORS.contains(kind));
    let quoted = packet.get(28..48);
    let to_sender = quoted.is_some_and(|q| q[0] >> 4 == 4 && q[16..] == sender.octets());
    is_error && !to_sender
}

/// Sender and destination of an IPv4 packet without options.
fn ipv4_addresses(packet: &[u8]) -> Option<(Ipv4Addr, Ipv4Addr)> {
    const VERSION_4_NO_OPTIONS: u8 = 0x45;
    if packet.len() < 20 || packet[0] != VERSION_4_NO_OPTIONS {
        return None;
    }
    let at = |i: usize| Ipv4Addr::new(packet[i], packet[i + 1], packet[i + 2], packet[i + 3]);
    Some((at(12), at(16)))
}

/// A world in memory for tests.
#[cfg(any(test, feature = "made-up"))]
#[allow(missing_docs)]
pub mod fake {
    use super::*;

    #[derive(Default)]
    pub struct FakeNetwork {
        /// Per name the answers of each lookup in turn; the last one stays.
        pub names: std::sync::Mutex<HashMap<String, Vec<Vec<IpAddr>>>>,
        /// Public addresses, and the listener of the test that plays them.
        pub hosts: HashMap<IpAddr, SocketAddr>,
        /// This machine's interfaces.
        pub interfaces: std::sync::Mutex<Vec<(Ipv4Addr, u8)>>,
        pub addresses_v6: std::sync::Mutex<Vec<Ipv6Addr>>,
        /// Targets that are reached from another address than [`LOCAL`]; not
        /// at all with the address 0.0.0.0.
        pub other_ways: std::sync::Mutex<HashMap<Ipv4Addr, Ipv4Addr>>,
        /// What our server answers; `None` = it is silent.
        pub outside: std::sync::Mutex<Option<Ipv4Addr>>,
        /// What the others answer.
        pub others: std::sync::Mutex<Option<Ipv4Addr>>,
        /// How often our server was asked.
        pub asked: std::sync::Mutex<usize>,
        /// How long our server takes to answer, and a target that is not there
        /// to refuse.
        pub slow: std::sync::Mutex<Duration>,
        /// The interface that has every address; `None` = not known.
        pub interface: std::sync::Mutex<Option<String>>,
        /// The interfaces cannot be read.
        pub unreadable: std::sync::Mutex<bool>,
        /// Every address that was connected to.
        pub dialled: std::sync::Mutex<Vec<SocketAddr>>,
        /// Number of lookups.
        pub lookups: std::sync::Mutex<usize>,
    }

    #[async_trait]
    impl Network for FakeNetwork {
        async fn resolve(&self, target: &str) -> io::Result<Vec<SocketAddr>> {
            *self.lookups.lock().unwrap() += 1;
            let (host, port) = target.rsplit_once(':').unwrap();
            let port = port.parse().unwrap();
            let literal = host.trim_matches(['[', ']']).parse::<IpAddr>();
            let ips = match (literal, self.names.lock().unwrap().get_mut(host)) {
                (Ok(ip), _) => vec![ip],
                (_, Some(answers)) if answers.len() > 1 => answers.remove(0),
                (_, Some(answers)) => answers[0].clone(),
                _ => return Err(io::ErrorKind::NotFound.into()),
            };
            Ok(ips.into_iter().map(|ip| (ip, port).into()).collect())
        }

        async fn dial(&self, addr: SocketAddr) -> io::Result<TcpStream> {
            self.dialled.lock().unwrap().push(addr);
            match self.hosts.get(&addr.ip()) {
                Some(host) => TcpStream::connect(host).await,
                None => {
                    self.wait().await;
                    Err(io::ErrorKind::ConnectionRefused.into())
                }
            }
        }

        fn interfaces(&self) -> io::Result<Vec<(Ipv4Addr, u8)>> {
            if *self.unreadable.lock().unwrap() {
                return Err(io::ErrorKind::PermissionDenied.into());
            }
            Ok(self.interfaces.lock().unwrap().clone())
        }

        fn addresses_v6(&self) -> io::Result<Vec<Ipv6Addr>> {
            Ok(self.addresses_v6.lock().unwrap().clone())
        }

        fn source(&self, to: Ipv4Addr) -> io::Result<Ipv4Addr> {
            let other = self.other_ways.lock().unwrap().get(&to).copied();
            match other.unwrap_or(LOCAL) {
                Ipv4Addr::UNSPECIFIED => Err(io::ErrorKind::NetworkUnreachable.into()),
                source => Ok(source),
            }
        }

        fn interface_of(&self, _: Ipv4Addr) -> Option<String> {
            self.interface.lock().unwrap().clone()
        }

        async fn ask_outside(&self) -> io::Result<Seen> {
            *self.asked.lock().unwrap() += 1;
            let server = SERVER;
            let way = self.source(server)?;
            self.wait().await;
            let address = *self.outside.lock().unwrap();
            let address = address.ok_or(io::ErrorKind::TimedOut)?;
            Ok(Seen {
                addresses: vec![address],
                server,
                way,
            })
        }

        async fn ask_others(&self, _: Ipv4Addr) -> io::Result<Vec<Ipv4Addr>> {
            let address = *self.others.lock().unwrap();
            Ok(vec![address.ok_or(io::ErrorKind::TimedOut)?])
        }
    }

    impl FakeNetwork {
        async fn wait(&self) {
            let slow = *self.slow.lock().unwrap();
            if !slow.is_zero() {
                tokio::time::sleep(slow).await;
            }
        }
    }

    pub fn ip(s: &str) -> IpAddr {
        s.parse().unwrap()
    }

    /// This machine in the home's network, and our server.
    pub const LOCAL: Ipv4Addr = Ipv4Addr::new(192, 168, 1, 9);
    pub const SERVER: Ipv4Addr = Ipv4Addr::new(93, 184, 220, 1);

    /// The outside address of the home in these tests.
    pub const OUTSIDE: Ipv4Addr = Ipv4Addr::new(93, 184, 215, 14);

    /// The guard of a home whose owner shares his connection.
    pub fn sharing(network: &Arc<FakeNetwork>, by_hand: Option<Ipv4Addr>) -> EgressGuard {
        let guard = EgressGuard::with_network(network.clone(), by_hand);
        guard.share(true);
        guard
    }

    /// One that also knows the home's address.
    pub fn guard(network: &Arc<FakeNetwork>) -> EgressGuard {
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        let guard = sharing(network, None);
        let seen = Seen {
            addresses: vec![OUTSIDE],
            server: SERVER,
            way: LOCAL,
        };
        let dropped = guard.with_home(|home| home.dropped);
        guard.remember(seen, dropped).unwrap();
        guard
    }
}

#[cfg(test)]
mod tests {
    use super::fake::{guard, ip, sharing, FakeNetwork, LOCAL, OUTSIDE, SERVER};
    use super::*;

    const PUBLIC: &str = "93.184.216.34";
    /// Another public address: of somebody else, or the home's after a change of its line.
    const ELSEWHERE: &str = "93.184.217.5";
    /// Beside the home after that change, and before it.
    const NEIGHBOURS: [&str; 2] = ["93.184.217.7", "93.184.215.7"];
    const TUNNEL: Range = (Ipv4Addr::new(10, 66, 0, 1), 16);

    fn home() -> (Arc<FakeNetwork>, Arc<EgressGuard>) {
        let network = Arc::new(FakeNetwork::default());
        let guard = guard(&network);
        (network, Arc::new(guard))
    }

    /// A home of which nothing is known yet; our server is silent.
    fn unknown_home() -> (Arc<FakeNetwork>, Arc<EgressGuard>) {
        let network = Arc::new(FakeNetwork::default());
        let guard = sharing(&network, None);
        (network, Arc::new(guard))
    }

    #[tokio::test]
    async fn nothing_leaves_unless_the_owner_shares_his_connection() {
        let network = Arc::new(FakeNetwork::default());
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        let guard = Arc::new(EgressGuard::with_network(network.clone(), None));
        assert!(guard.refresh().await);
        let out = packet("10.66.42.3", PUBLIC);
        let back = packet(PUBLIC, "10.66.42.3");
        for shared in [false, true, false] {
            guard.share(shared);
            let named = guard.connect("shop.example:80").await;
            let reached = guard.connect("93.184.216.34:80").await;
            let passes = shared.then_some(()).ok_or(NOT_SHARED);
            assert_eq!(guard.check_outgoing(&out, TUNNEL), passes);
            assert_eq!(guard.check_incoming(&back), passes);
            assert_eq!(guard.refusal(ip(PUBLIC)), passes.err());
            for end in [named.err(), reached.err()] {
                let refused = matches!(end, Some(EgressError::Blocked(NOT_SHARED)));
                assert_eq!(refused, !shared, "{end:?}");
            }
        }
        // Without his yes not even a name is looked up.
        assert_eq!(*network.lookups.lock().unwrap(), 2);
        assert_eq!(network.dialled.lock().unwrap().len(), 1);
        // The builds on this machine still learn which addresses are its own.
        assert_eq!(guard.own_addresses(), Ok(vec![OUTSIDE]));

        guard.share(true);
        let waits = tokio::time::timeout(Duration::from_millis(50), guard.unshared());
        assert!(waits.await.is_err());
        guard.share(false);
        guard.unshared().await;
    }

    fn named(name: &str, answers: &[&[&str]]) -> (Arc<FakeNetwork>, Arc<EgressGuard>) {
        let (network, guard) = home();
        let answers = answers.iter().map(|a| a.iter().map(|s| ip(s)).collect());
        let mut names = network.names.lock().unwrap();
        names.insert(name.into(), answers.collect());
        drop(names);
        (network, guard)
    }

    /// First and last address of every range that is not the public internet.
    #[test]
    fn no_special_range_is_reachable() {
        let ranges = [
            ("this host", "0.0.0.0", "0.255.255.255"),
            ("private 10/8", "10.0.0.0", "10.255.255.255"),
            ("carrier NAT", "100.64.0.0", "100.127.255.255"),
            ("loopback", "127.0.0.0", "127.255.255.255"),
            ("link local", "169.254.0.0", "169.254.255.255"),
            ("cloud metadata", "169.254.169.254", "169.254.169.254"),
            ("private 172.16/12", "172.16.0.0", "172.31.255.255"),
            ("protocol assignments", "192.0.0.0", "192.0.0.255"),
            ("documentation 1", "192.0.2.0", "192.0.2.255"),
            ("6to4 relay", "192.88.99.0", "192.88.99.255"),
            ("private 192.168/16", "192.168.0.0", "192.168.255.255"),
            ("benchmark", "198.18.0.0", "198.19.255.255"),
            ("documentation 2", "198.51.100.0", "198.51.100.255"),
            ("documentation 3", "203.0.113.0", "203.0.113.255"),
            ("multicast", "224.0.0.0", "239.255.255.255"),
            ("reserved, broadcast", "240.0.0.0", "255.255.255.255"),
        ];
        let (_, guard) = home();
        for (name, first, last) in ranges {
            for address in [first, last] {
                assert!(guard.refusal(ip(address)).is_some(), "{name}: {address}");
            }
        }
        for block in [7, 11, 21, 22, 25, 26, 28, 29, 30, 33, 55] {
            for address in [[block, 0, 0, 0], [block, 255, 255, 255]] {
                assert_eq!(guard.refusal(address.into()), Some("inside_carrier"));
            }
        }
    }

    /// What this machine fetches itself for a customer, by a client of its own.
    #[tokio::test]
    async fn what_a_customer_names_is_fetched_from_public_addresses_only() {
        let (_, guard) = home();
        for (address, reason) in [
            ("127.0.0.1", "loopback"),
            ("10.0.0.7", "private"),
            ("192.168.1.1", "private"),
            ("169.254.169.254", "link_local"),
            ("0.0.0.0", "this_host"),
            ("::1", "ipv6"),
            ("fe80::1", "ipv6"),
            ("::ffff:10.0.0.7", "ipv6"),
            ("2001:db8::1", "ipv6"),
        ] {
            assert_eq!(not_public(ip(address)), Some(reason), "{address}");
            let target = SocketAddr::new(ip(address), 443).to_string();
            let found = guard.public_addresses(&target).await;
            let refused = matches!(found, Err(EgressError::Blocked(r)) if r == reason);
            assert!(refused, "{address}: {found:?}");
        }
        // Only this home does not go to its router, seen from outside.
        assert_eq!(not_public(OUTSIDE.into()), None);
        let found = guard.public_addresses(&format!("{OUTSIDE}:443")).await;
        assert!(
            matches!(found, Err(EgressError::Blocked("own_address"))),
            "{found:?}"
        );
        let found = guard.public_addresses(&format!("{PUBLIC}:443")).await;
        assert_eq!(found.unwrap(), [format!("{PUBLIC}:443").parse().unwrap()]);
        for name in ["localhost:443", "router:443", "printer.local:443"] {
            let found = guard.public_addresses(name).await;
            let refused = matches!(found, Err(EgressError::Blocked("local_name")));
            assert!(refused, "{name}: {found:?}");
        }
    }

    /// FTP, mail, TFTP, Sun RPC, NetBIOS, SNMP, remote shell, RTSP, L2TP, H.323
    /// (two), PPTP, SCCP, SIP (two), SANE, IRC, RTSP (two) and Amanda, for the
    /// proxy and for the VPN.
    #[tokio::test]
    async fn mail_and_ports_of_protocols_that_routers_take_part_in_are_not_reachable() {
        let (network, guard) = home();
        let ports = [
            21, 25, 69, 111, 137, 161, 514, 554, 1701, 1719, 1720, 1723, 2000, 5060, 5061, 6566,
            6667, 7070, 8554, 10080,
        ];
        let refused = |port: u16| {
            [TCP, UDP].map(|protocol| {
                let mut p = packet("10.66.42.3", "1.1.1.1");
                p[9] = protocol;
                p[22..24].copy_from_slice(&port.to_be_bytes());
                guard.check_outgoing(&p, TUNNEL)
            })
        };
        for port in ports {
            let connected = guard.connect(&format!("1.1.1.1:{port}")).await;
            assert!(
                matches!(connected, Err(EgressError::Blocked("refused_port"))),
                "{port}"
            );
            assert_eq!(refused(port), [Err("refused_port"); 2], "{port}");
        }
        assert!(network.dialled.lock().unwrap().is_empty());
        for port in [20, 22, 24, 80, 443, 587, 1722, 5062, 8080, 65535] {
            assert!(guard.resolve(&format!("1.1.1.1:{port}")).await.is_ok());
            assert_eq!(refused(port), [Ok(()); 2], "{port}");
        }
    }

    #[test]
    fn a_first_fragment_shows_its_port_or_is_refused() {
        let (_, guard) = home();
        let mut p = packet("10.66.42.3", "1.1.1.1");
        p[22..24].copy_from_slice(&21u16.to_be_bytes());
        for protocol in [TCP, UDP] {
            p[9] = protocol;
            for more_follow in [0x00, 0x20] {
                p[6..8].copy_from_slice(&[more_follow, 0]);
                for length in [20, 21, 22, 23, 24, 28] {
                    let refused = guard.check_outgoing(&p[..length], TUNNEL);
                    assert_eq!(refused, Err("refused_port"), "{protocol} {length}");
                }
            }
            // A later one has data in that place.
            for later in [[0x00, 0x01], [0x21, 0x00]] {
                p[6..8].copy_from_slice(&later);
                assert_eq!(guard.check_outgoing(&p, TUNNEL), Ok(()));
                assert_eq!(guard.check_outgoing(&p[..20], TUNNEL), Ok(()));
            }
        }
    }

    /// The nearest public neighbours of those ranges stay reachable.
    #[test]
    fn public_addresses_are_reachable() {
        let (_, guard) = home();
        for address in [
            "1.0.0.0",
            "1.1.1.1",
            "6.255.255.255",
            "8.8.8.8",
            "9.9.9.9",
            "9.255.255.255",
            "12.0.0.0",
            "20.255.255.255",
            "23.0.0.0",
            "24.255.255.255",
            "27.0.0.0",
            "31.0.0.0",
            "32.255.255.255",
            "34.0.0.0",
            "51.0.0.0",
            "54.255.255.255",
            "56.0.0.0",
            "100.63.255.255",
            "100.128.0.0",
            "126.255.255.255",
            "128.0.0.0",
            "169.253.255.255",
            "169.255.0.0",
            "172.15.255.255",
            "172.32.0.0",
            "191.255.255.255",
            "192.0.1.0",
            "192.0.3.0",
            "192.88.98.255",
            "192.88.100.0",
            "192.167.255.255",
            "192.169.0.0",
            "198.17.255.255",
            "198.20.0.0",
            "198.51.99.255",
            "198.51.101.0",
            "203.0.112.255",
            "203.0.114.0",
            "223.255.255.255",
            PUBLIC,
        ] {
            assert_eq!(guard.refusal(ip(address)), None, "{address}");
        }
    }

    /// Among them the home router's own address on the line, which is in
    /// another block than the home's.
    #[tokio::test]
    async fn nothing_leaves_over_ipv6() {
        let (network, guard) = home();
        for target in [
            "[2a02:8071:ffff:1::1]:80",
            "[2606:4700:4700::1111]:443",
            "[::ffff:93.184.216.34]:80",
            "::ffff:93.184.216.34:80",
            "[64:ff9b::93.184.216.34]:80",
            "[::1]:80",
            "[fe80::1]:80",
        ] {
            let refused = guard.connect(target).await;
            assert!(
                matches!(refused, Err(EgressError::Blocked("ipv6"))),
                "{target}"
            );
        }
        assert!(network.dialled.lock().unwrap().is_empty());
    }

    /// The name answers with a public address first and with the home router
    /// the next time.
    #[tokio::test]
    async fn a_name_is_looked_up_once_and_only_the_checked_answer_is_dialled() {
        let (network, guard) = named("rebind.example", &[&[PUBLIC], &["192.168.1.1"]]);
        let addrs = guard.resolve("rebind.example:80").await.unwrap();
        let _ = guard.dial(&addrs).await;
        assert_eq!(*network.lookups.lock().unwrap(), 1);
        let dialled = network.dialled.lock().unwrap().clone();
        assert_eq!(dialled, ["93.184.216.34:80".parse().unwrap()]);
    }

    /// An owner's VPN comes up while the first address does not answer.
    #[tokio::test(start_paused = true)]
    async fn an_address_is_checked_again_when_its_turn_comes() {
        let (network, guard) = named("two.example", &[&[PUBLIC, ELSEWHERE]]);
        let addrs = guard.resolve("two.example:443").await.unwrap();
        *network.slow.lock().unwrap() = Duration::from_secs(10);
        let vpn = async {
            tokio::time::sleep(Duration::from_secs(5)).await;
            let (office, tunnel) = (Ipv4Addr::new(93, 184, 217, 5), Ipv4Addr::new(10, 8, 0, 2));
            network.other_ways.lock().unwrap().insert(office, tunnel);
            guard.look();
        };
        let (connected, ()) = tokio::join!(guard.dial(&addrs), vpn);
        assert!(matches!(
            connected,
            Err(EgressError::Blocked("not_by_the_internet"))
        ));
        let dialled = network.dialled.lock().unwrap().clone();
        assert_eq!(dialled, ["93.184.216.34:443".parse().unwrap()]);
    }

    #[tokio::test]
    async fn only_the_public_answers_of_a_name_are_dialled() {
        let answers: &[&str] = &["10.0.0.5", "::ffff:10.0.0.5", "2606:4700::1", PUBLIC];
        let (network, guard) = named("mixed.example", &[answers]);
        let _ = guard.connect("mixed.example:443").await;
        let dialled = network.dialled.lock().unwrap().clone();
        assert_eq!(dialled, ["93.184.216.34:443".parse().unwrap()]);
    }

    #[tokio::test]
    async fn small_pieces_to_a_website_leave_at_once() {
        let website = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let network = Arc::new(FakeNetwork {
            hosts: [(ip(PUBLIC), website.local_addr().unwrap())].into(),
            ..Default::default()
        });
        let stream = guard(&network).connect("93.184.216.34:443").await.unwrap();
        assert!(stream.nodelay().unwrap());
    }

    #[tokio::test]
    async fn a_refused_target_is_never_dialled() {
        let (network, guard) = named("nas.example", &[&["192.168.1.20"]]);
        for target in ["nas.example:80", "10.0.0.1:80", "127.0.0.1:80"] {
            let refused = guard.connect(target).await;
            assert!(matches!(refused, Err(EgressError::Blocked(_))), "{target}");
        }
        assert!(network.dialled.lock().unwrap().is_empty());
    }

    #[tokio::test]
    async fn a_name_that_only_the_home_knows_is_not_looked_up() {
        let (network, guard) = home();
        for target in [
            "nas:80",
            "nas.:80",
            "localhost:80",
            "2130706433:80",
            "printer.local:631",
            "Printer.LOCAL.:631",
        ] {
            let refused = guard.resolve(target).await;
            assert!(
                matches!(refused, Err(EgressError::Blocked("local_name"))),
                "{target}"
            );
        }
        assert_eq!(*network.lookups.lock().unwrap(), 0);
        let _ = guard.resolve("local.example:80").await;
        assert_eq!(*network.lookups.lock().unwrap(), 1);
    }

    #[tokio::test]
    async fn the_homes_own_public_addresses_are_refused() {
        let (network, guard) = home();
        let interfaces = [("80.1.2.3", 24), ("192.168.1.9", 0)];
        let interfaces = interfaces.map(|(a, len)| (a.parse().unwrap(), len));
        *network.interfaces.lock().unwrap() = interfaces.to_vec();
        // Connecting reads the interfaces again.
        for target in [
            "80.1.2.3:22",      // this machine
            "80.1.2.200:80",    // a device next to it
            "93.184.215.14:80", // the router, by its outside address
            "93.184.215.9:80",  // another address of the same line
        ] {
            let refused = guard.connect(target).await;
            assert!(matches!(refused, Err(EgressError::Blocked(_))), "{target}");
        }
        assert!(network.dialled.lock().unwrap().is_empty());
        for other in ["80.1.3.1", "93.184.214.255", "93.184.216.0"] {
            assert_eq!(guard.refusal(ip(other)), None, "{other}");
        }
    }

    /// No netmask must mean this one address, not the whole internet.
    #[tokio::test]
    async fn an_interface_without_a_netmask_does_not_refuse_everything() {
        let (network, guard) = home();
        *network.interfaces.lock().unwrap() = vec![(Ipv4Addr::new(80, 1, 2, 3), 0)];
        guard.refresh().await;
        assert_eq!(guard.refusal(ip("80.1.2.3")), Some("own_network"));
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
    }

    /// The VPN of an employer, or a second line whose address is not known.
    #[tokio::test]
    async fn what_is_reached_another_way_is_not_the_internet() {
        let (network, guard) = home();
        let office = Ipv4Addr::new(93, 184, 217, 5);
        let tunnel = Ipv4Addr::new(10, 8, 0, 2);
        network.other_ways.lock().unwrap().insert(office, tunnel);
        assert_eq!(guard.refusal(office.into()), Some("not_by_the_internet"));
        assert_eq!(
            guard.check_outgoing(&packet("10.66.42.3", ELSEWHERE), TUNNEL),
            Err("not_by_the_internet")
        );
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        // The way of a target may change.
        let known = ip(PUBLIC);
        let IpAddr::V4(moved) = known else {
            unreachable!()
        };
        network.other_ways.lock().unwrap().insert(moved, tunnel);
        assert!(!guard.look());
        assert_eq!(guard.refusal(known), Some("not_by_the_internet"));
        // Now everything goes through that VPN.
        network.other_ways.lock().unwrap().insert(SERVER, tunnel);
        assert!(guard.look());
        assert_eq!(guard.refusal(known), Some("own_address_unknown"));
        guard.refresh().await;
        assert_eq!(guard.refusal(known), None);
        assert_eq!(guard.refusal(ip("8.8.4.4")), Some("not_by_the_internet"));
        // No way at all.
        let nowhere = Ipv4Addr::UNSPECIFIED;
        network.other_ways.lock().unwrap().insert(office, nowhere);
        guard.look();
        assert_eq!(guard.refusal(office.into()), Some("not_by_the_internet"));
    }

    /// An owner's VPN has just come up. The way of a target was known.
    #[tokio::test]
    async fn a_connection_goes_by_the_ways_of_now() {
        let (network, guard) = home();
        let office = Ipv4Addr::new(93, 184, 217, 5);
        assert_eq!(guard.refusal(office.into()), None);
        let tunnel = Ipv4Addr::new(10, 8, 0, 2);
        network.interfaces.lock().unwrap().push((tunnel, 24));
        network.other_ways.lock().unwrap().insert(office, tunnel);
        let refused = guard.connect(&format!("{ELSEWHERE}:443")).await;
        assert!(matches!(
            refused,
            Err(EgressError::Blocked("not_by_the_internet"))
        ));
        assert!(network.dialled.lock().unwrap().is_empty());
    }

    #[tokio::test]
    async fn nothing_leaves_until_the_homes_address_is_known() {
        let (network, guard) = unknown_home();
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        let refused = guard.connect("93.184.216.34:80").await;
        assert!(matches!(
            refused,
            Err(EgressError::Blocked("own_address_unknown"))
        ));
        // Our server sees the address of a gateway in front of it.
        for gateway in [Ipv4Addr::new(10, 42, 0, 1), SERVER] {
            *network.outside.lock().unwrap() = Some(gateway);
            guard.refresh().await;
            assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        }
        assert_eq!(*guard.known().borrow(), None);
        // A connection does not wait for the next question.
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        assert!(guard.resolve("93.184.216.34:80").await.is_ok());
        assert_eq!(guard.refusal(OUTSIDE.into()), Some("own_address"));
        assert_eq!(*guard.known().borrow(), Some(OUTSIDE));
        assert!(network.dialled.lock().unwrap().is_empty());
    }

    /// The operator's address may be wrong, and the line's may change.
    #[tokio::test]
    async fn an_address_set_by_hand_is_refused_but_opens_nothing() {
        let network = Arc::new(FakeNetwork::default());
        let by_hand = Ipv4Addr::new(80, 9, 9, 9);
        let guard = sharing(&network, Some(by_hand));
        guard.refresh().await;
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        guard.refresh().await;
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        assert_eq!(guard.refusal(by_hand.into()), Some("own_address"));
    }

    #[tokio::test(start_paused = true)]
    async fn what_is_known_expires_when_our_server_is_silent() {
        let (network, guard) = home();
        *network.outside.lock().unwrap() = None;
        let second = Duration::from_secs(1);
        tokio::time::advance(59 * second).await;
        guard.refresh().await;
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        // A ping counts as long as an answer.
        guard.heard();
        tokio::time::advance(59 * second).await;
        guard.refresh().await;
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        tokio::time::advance(second).await;
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        guard.refresh().await;
        assert_eq!(*guard.known().borrow(), None);
    }

    /// The direct way of the VPN goes on without our server, and its address may
    /// change meanwhile.
    #[tokio::test(start_paused = true)]
    async fn for_own_devices_others_tell_the_address_when_our_server_is_silent() {
        let (network, guard) = home();
        *network.outside.lock().unwrap() = None;
        let elsewhere: Ipv4Addr = ELSEWHERE.parse().unwrap();
        *network.others.lock().unwrap() = Some(elsewhere);
        let own_device = |to: &str| {
            let packet = packet("10.66.42.3", to);
            guard.check_outgoing_own_device(&packet, TUNNEL)
        };
        for own_devices in [false, true] {
            guard.let_own_devices(own_devices);
            tokio::time::advance(VALID_FOR_SILENT).await;
            assert_eq!(guard.refresh().await, own_devices);
        }
        assert_eq!(own_device(PUBLIC), Ok(()));
        for own in NEIGHBOURS {
            assert_eq!(own_device(own), Err("own_address"), "now and before");
        }
        // This machine gets another network, too.
        *network.interfaces.lock().unwrap() = vec![(Ipv4Addr::new(192, 168, 7, 2), 24)];
        assert!(guard.refresh().await);
        assert_eq!(own_device(PUBLIC), Ok(()));
        *network.others.lock().unwrap() = None;
        tokio::time::advance(VALID_FOR_SILENT).await;
        assert!(!guard.refresh().await);
        assert_eq!(own_device(PUBLIC), Err("own_address_unknown"));
    }

    /// Who comes through our server would go round in a circle.
    #[tokio::test]
    async fn own_devices_reach_our_server_on_the_direct_way_only() {
        let (_, guard) = home();
        guard.let_own_devices(true);
        let ours = format!("{SERVER}:443");
        for directly in [false, true] {
            let refused = guard.connect_own_device(&ours, directly).await;
            let refused = matches!(refused, Err(EgressError::Blocked("our_server")));
            assert_eq!(refused, !directly);
        }
        let packet = packet("10.66.42.3", &SERVER.to_string());
        assert_eq!(guard.check_outgoing_own_device(&packet, TUNNEL), Ok(()));
    }

    #[tokio::test(start_paused = true)]
    async fn what_is_known_expires_when_our_server_is_heard_but_does_not_answer() {
        let (network, guard) = home();
        *network.outside.lock().unwrap() = None;
        for _ in 0..5 * 60 {
            assert_eq!(guard.refusal(ip(PUBLIC)), None);
            guard.heard();
            tokio::time::advance(Duration::from_secs(1)).await;
        }
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
    }

    #[tokio::test]
    async fn another_network_makes_the_home_unknown() {
        let (network, guard) = home();
        *network.outside.lock().unwrap() = None;
        guard.refresh().await;
        assert_eq!(guard.refusal(ip(PUBLIC)), None, "nothing has changed");
        *network.interfaces.lock().unwrap() = vec![(Ipv4Addr::new(192, 168, 7, 2), 24)];
        guard.refresh().await;
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
    }

    #[tokio::test]
    async fn interfaces_that_cannot_be_read_stay_as_they_were() {
        let (network, guard) = home();
        *network.interfaces.lock().unwrap() = vec![(Ipv4Addr::new(80, 1, 2, 3), 24)];
        guard.refresh().await;
        *network.unreadable.lock().unwrap() = true;
        assert!(guard.refresh().await);
        assert_eq!(guard.refusal(ip("80.1.2.200")), Some("own_network"));
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
    }

    /// Nothing can leave then, so the home is not on offer either.
    #[tokio::test(start_paused = true)]
    async fn a_home_is_not_known_before_its_interfaces_are() {
        let (_logging, log) = crate::test_log::warnings();
        let network = Arc::new(FakeNetwork::default());
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        *network.unreadable.lock().unwrap() = true;
        let guard = Arc::new(sharing(&network, None));
        let _on = keep(&guard, true);
        tokio::time::sleep(Duration::from_secs(300)).await;
        assert_eq!(*guard.known().borrow(), None);
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        assert_eq!(log().len(), 1, "told once: {:?}", log());
        *network.unreadable.lock().unwrap() = false;
        tokio::time::sleep(Duration::from_secs(2)).await;
        assert_eq!(*guard.known().borrow(), Some(OUTSIDE));
        // Another time is told again.
        *network.unreadable.lock().unwrap() = true;
        tokio::time::sleep(Duration::from_secs(5)).await;
        assert_eq!(log().len(), 2, "{:?}", log());
        assert_eq!(*guard.known().borrow(), Some(OUTSIDE));
    }

    /// A home with two lines: the question leaves by one, and before the answer
    /// is there the machine goes by the other.
    #[tokio::test(start_paused = true)]
    async fn an_answer_about_another_way_does_not_count() {
        let (network, guard) = unknown_home();
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        *network.slow.lock().unwrap() = Duration::from_millis(500);
        let other = Ipv4Addr::new(192, 168, 2, 9);
        let change = async {
            tokio::time::sleep(Duration::from_millis(100)).await;
            let public = ip(PUBLIC).to_string().parse().unwrap();
            network
                .other_ways
                .lock()
                .unwrap()
                .extend([(SERVER, other), (public, other)]);
        };
        let (known, ()) = tokio::join!(guard.refresh(), change);
        assert!(!known);
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        // Asked again, by the way of now.
        let line = Ipv4Addr::new(80, 5, 6, 7);
        *network.outside.lock().unwrap() = Some(line);
        assert!(guard.refresh().await);
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        for address in [line, OUTSIDE] {
            assert_eq!(guard.refusal(address.into()), Some("own_address"));
        }
    }

    /// The answer was on its way when the line changed.
    #[test]
    fn an_answer_from_before_the_change_does_not_count() {
        let (_, guard) = home();
        let before = guard.with_home(|home| home.dropped);
        guard.ask_again();
        let seen = Seen {
            addresses: vec![OUTSIDE],
            server: Ipv4Addr::new(1, 1, 1, 1),
            way: LOCAL,
        };
        assert!(guard.remember(seen.clone(), before).is_err());
        assert_eq!(guard.refusal(ip(PUBLIC)), Some("own_address_unknown"));
        guard.remember(seen, before + 1).unwrap();
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
    }

    /// Each STUN server can be reached over another line of the home.
    #[test]
    fn every_address_that_the_home_is_seen_under_is_refused() {
        let (_, guard) = home();
        let second = Ipv4Addr::new(80, 5, 6, 7);
        let seen = |addresses| Seen {
            addresses,
            server: SERVER,
            way: LOCAL,
        };
        let now = guard.with_home(|home| home.dropped);
        guard.remember(seen(vec![OUTSIDE, second]), now).unwrap();
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        // One of them alone, when an answer is lost, does not open the other.
        guard.remember(seen(vec![OUTSIDE]), now).unwrap();
        for own in [OUTSIDE, second] {
            assert_eq!(guard.refusal(own.into()), Some("own_address"));
            assert!(guard.with_home(|home| home.outside.contains(&own)));
        }
        // Beside an inside address: the answer does not open the home, but the
        // good one in it is refused from now on.
        let third = Ipv4Addr::new(80, 6, 7, 8);
        let inside = Ipv4Addr::new(100, 64, 1, 2);
        assert!(guard.remember(seen(vec![third, inside]), now).is_err());
        assert_eq!(guard.refusal(third.into()), Some("own_address"));
    }

    #[tokio::test]
    async fn earlier_addresses_stay_refused_and_the_current_one_is_never_forgotten() {
        let (network, guard) = home();
        for n in 1..=20 {
            for address in [Ipv4Addr::new(80, 0, n, 1), OUTSIDE] {
                *network.outside.lock().unwrap() = Some(address);
                guard.refresh().await;
            }
        }
        assert_eq!(guard.refusal(OUTSIDE.into()), Some("own_address"));
        assert_eq!(guard.refusal(ip("80.0.20.1")), Some("own_address"));
        assert_eq!(guard.with_home(|home| home.outside.len()), MAX_OUTSIDE);
        // Also when the line has got a new one and nothing was known between.
        let new = Ipv4Addr::new(80, 5, 6, 7);
        *network.outside.lock().unwrap() = Some(new);
        guard.ask_again();
        guard.refresh().await;
        for earlier in [new, OUTSIDE, Ipv4Addr::new(80, 0, 20, 1)] {
            assert_eq!(guard.refusal(earlier.into()), Some("own_address"));
        }
    }

    fn asked(network: &FakeNetwork) -> usize {
        *network.asked.lock().unwrap()
    }

    /// [`EgressGuard::keep_current`], and our server's ping every five seconds
    /// for as long as the switch is on.
    fn keep(guard: &Arc<EgressGuard>, pings: bool) -> watch::Sender<bool> {
        let (switch, on) = watch::channel(pings);
        let asking = guard.clone();
        tokio::spawn(async move { asking.keep_current().await });
        let pinged = guard.clone();
        tokio::spawn(async move {
            loop {
                if *on.borrow() {
                    pinged.heard();
                }
                tokio::time::sleep(Duration::from_secs(5)).await;
            }
        });
        switch
    }

    /// The network is not up at the first question, as after a boot.
    #[tokio::test(start_paused = true)]
    async fn an_unknown_home_is_soon_known() {
        let (network, guard) = unknown_home();
        let mut known = guard.known();
        let _on = keep(&guard, true);
        tokio::time::sleep(Duration::from_millis(400)).await;
        assert_eq!(*known.borrow_and_update(), None);
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        let started = Instant::now();
        known.changed().await.unwrap();
        assert_eq!(*known.borrow_and_update(), Some(OUTSIDE));
        assert!(started.elapsed() <= Duration::from_secs(1));
    }

    #[tokio::test(start_paused = true)]
    async fn a_silent_server_is_asked_ever_more_slowly() {
        let (network, guard) = unknown_home();
        let _on = keep(&guard, false);
        tokio::time::sleep(Duration::from_secs(54)).await;
        // After 1 + 2 + ... + 10 seconds at the latest.
        assert!((10..=20).contains(&asked(&network)), "{}", asked(&network));
        let before = asked(&network);
        tokio::time::sleep(Duration::from_secs(1000)).await;
        // 133 on average: every 5 to 10 seconds.
        let times = asked(&network) - before;
        assert!((110..=160).contains(&times), "{times}");
        // Another network may be the end of it.
        for n in 1..=5 {
            tokio::time::sleep(Duration::from_secs(7)).await;
            let before = asked(&network);
            let address = Ipv4Addr::new(192, 168, 7, n);
            *network.interfaces.lock().unwrap() = vec![(address, 24)];
            tokio::time::sleep(Duration::from_secs(1)).await;
            assert!(asked(&network) > before, "{n}");
        }
    }

    /// A connection saw the change first, and our server did not answer it.
    #[tokio::test(start_paused = true)]
    async fn what_a_connection_has_dropped_is_asked_for_at_once() {
        let (network, guard) = home();
        let _on = keep(&guard, true);
        tokio::time::sleep(Duration::from_millis(100)).await;
        *network.interfaces.lock().unwrap() = vec![(Ipv4Addr::new(192, 168, 7, 2), 24)];
        *network.outside.lock().unwrap() = None;
        assert!(guard.resolve("93.184.216.34:80").await.is_err());
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        tokio::time::sleep(Duration::from_secs(1)).await;
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
    }

    #[tokio::test(start_paused = true)]
    async fn a_server_that_is_heard_is_asked_every_one_to_two_minutes() {
        let (network, guard) = home();
        let on = keep(&guard, true);
        tokio::time::sleep(Duration::from_secs(3600)).await;
        // 40 on average.
        let times = asked(&network);
        assert!((34..=50).contains(&times), "{times}");
        on.send_replace(false);
        tokio::time::sleep(Duration::from_secs(600)).await;
        // 80 on average.
        let times = asked(&network) - times;
        assert!((67..=100).contains(&times), "{times}");
    }

    /// The line reconnects: the stream with the pings is cut.
    #[tokio::test(start_paused = true)]
    async fn a_new_address_is_known_soon_after_the_pings_stop() {
        let (network, guard) = home();
        let on = keep(&guard, true);
        // Between two pings, and long before the next question.
        tokio::time::sleep(Duration::from_secs(22)).await;
        let before = asked(&network);
        on.send_replace(false);
        let new = Ipv4Addr::new(80, 5, 6, 7);
        *network.outside.lock().unwrap() = Some(new);
        tokio::time::sleep(Duration::from_secs(12)).await;
        assert_eq!(asked(&network), before + 1);
        assert_eq!(guard.refusal(new.into()), Some("own_address"));
    }

    /// The line reconnects while our server is away.
    #[tokio::test(start_paused = true)]
    async fn a_new_address_is_not_taken_for_the_internet_for_long() {
        let (network, guard) = home();
        let on = keep(&guard, true);
        tokio::time::sleep(Duration::from_secs(22)).await;
        on.send_replace(false);
        *network.outside.lock().unwrap() = None;
        tokio::time::sleep(Duration::from_secs(60)).await;
        assert_eq!(guard.refusal(ip("80.5.6.7")), Some("own_address_unknown"));
        // Those who offer this home hear it with the next question.
        tokio::time::sleep(Duration::from_secs(10)).await;
        assert_eq!(*guard.known().borrow(), None);
    }

    #[tokio::test(start_paused = true)]
    async fn a_change_of_this_machine_is_seen_within_a_second() {
        let (network, guard) = home();
        let _on = keep(&guard, true);
        tokio::time::sleep(Duration::from_millis(100)).await;
        let tunnel = Ipv4Addr::new(10, 8, 0, 2);
        // An interface comes up; everything goes that way; and only one target.
        for change in 0..3 {
            let before = asked(&network);
            assert_eq!(guard.refusal(ip(PUBLIC)), None, "{change}");
            match change {
                0 => network.interfaces.lock().unwrap().push((tunnel, 24)),
                1 => drop(network.other_ways.lock().unwrap().insert(SERVER, tunnel)),
                _ => drop(network.other_ways.lock().unwrap().remove(&SERVER)),
            }
            tokio::time::sleep(Duration::from_secs(1)).await;
            assert_eq!(asked(&network), before + 1, "{change}");
            // The public address goes the way of our server again.
            let IpAddr::V4(public) = ip(PUBLIC) else {
                unreachable!()
            };
            let way = network.source(SERVER).unwrap();
            network.other_ways.lock().unwrap().insert(public, way);
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
    }

    /// Our server takes its time, and an owner's VPN comes up meanwhile.
    #[tokio::test(start_paused = true)]
    async fn a_change_is_seen_also_while_a_question_is_on_its_way() {
        let (network, guard) = home();
        *network.slow.lock().unwrap() = Duration::from_secs(4);
        let _on = keep(&guard, true);
        tokio::time::sleep(Duration::from_millis(100)).await;
        assert_eq!(asked(&network), 1);
        let office = Ipv4Addr::new(93, 184, 217, 5);
        assert_eq!(guard.refusal(office.into()), None);
        let tunnel = Ipv4Addr::new(10, 8, 0, 2);
        network.interfaces.lock().unwrap().push((tunnel, 24));
        network.other_ways.lock().unwrap().insert(office, tunnel);
        tokio::time::sleep(Duration::from_secs(1)).await;
        assert!(guard.refusal(office.into()).is_some());
        // What is asked after the change counts.
        tokio::time::sleep(Duration::from_secs(8)).await;
        assert_eq!(asked(&network), 2);
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        assert_eq!(guard.refusal(office.into()), Some("not_by_the_internet"));
    }

    /// Our server never answers, or a gateway in front of it does.
    #[tokio::test(start_paused = true)]
    async fn the_log_says_once_why_a_home_is_not_known() {
        for (answer, reason) in [
            (None, "timed out"),
            (Some(Ipv4Addr::new(10, 42, 0, 1)), "it sees 10.42.0.1"),
        ] {
            let (network, guard) = unknown_home();
            let (_logging, log) = crate::test_log::warnings();
            *network.outside.lock().unwrap() = answer;
            let _on = keep(&guard, false);
            tokio::time::sleep(Duration::from_secs(4)).await;
            let told = log();
            assert_eq!(told.len(), 1, "{told:?}");
            assert!(told[0].contains(reason), "{told:?}");
            assert!(guard.own_addresses().unwrap_err().contains(reason));
            tokio::time::sleep(Duration::from_secs(600)).await;
            assert_eq!(log().len(), 1, "told once");
        }
    }

    /// Asked at once, without a gap for those who offer this home.
    #[tokio::test(start_paused = true)]
    async fn a_new_stream_asks_at_once_and_a_silence_is_told() {
        let (network, guard) = home();
        guard.refresh().await;
        let mut known = guard.known();
        known.borrow_and_update();
        let _on = keep(&guard, true);
        tokio::time::sleep(Duration::from_millis(100)).await;
        let before = asked(&network);
        guard.ask_again();
        assert!(guard.refusal(ip(PUBLIC)).is_some());
        tokio::time::sleep(Duration::from_millis(1)).await;
        assert_eq!(asked(&network), before + 1);
        assert_eq!(guard.refusal(ip(PUBLIC)), None);
        assert!(!known.has_changed().unwrap());

        // Our server falls silent.
        *network.outside.lock().unwrap() = None;
        known.changed().await.unwrap();
        assert_eq!(*known.borrow_and_update(), None);

        // It is back, long before the next question is due.
        *network.outside.lock().unwrap() = Some(OUTSIDE);
        guard.ask_again();
        tokio::time::sleep(Duration::from_millis(1)).await;
        assert_eq!(*known.borrow_and_update(), Some(OUTSIDE));
    }

    #[test]
    fn random_times_differ_and_keep_their_bounds() {
        let ten = Duration::from_secs(10);
        let times: Vec<_> = (0..100).map(|_| up_to(ten)).collect();
        assert!(times.iter().all(|t| (ten / 2..=ten).contains(t)));
        assert!(times.iter().any(|t| *t != times[0]));
    }

    /// Plays our server. It answers once on each connection and keeps it open.
    async fn our_server(status: &'static str, body: &'static str) -> String {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}/", listener.local_addr().unwrap());
        serve(listener, status, body);
        url
    }

    fn serve(listener: tokio::net::TcpListener, status: &'static str, body: &'static str) {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        tokio::spawn(async move {
            let mut open = Vec::new();
            while let Ok((mut sock, _)) = listener.accept().await {
                let mut request = [0u8; 1024];
                let n = sock.read(&mut request).await.unwrap();
                let asked = b"GET /api/v1/providers/address HTTP/1.1\r\n";
                assert!(request[..n].starts_with(asked));
                let len = body.len();
                let answer = format!("HTTP/1.1 {status}\r\nContent-Length: {len}\r\n\r\n{body}");
                sock.write_all(answer.as_bytes()).await.unwrap();
                open.push(sock);
            }
        });
    }

    #[tokio::test]
    async fn our_server_is_asked_over_http() {
        let url = our_server("200 OK", r#"{"address":"93.184.215.14"}"#).await;
        let system = SystemNetwork::new(&url);
        for question in ["first", "on a connection of its own"] {
            let seen = system.ask_outside().await.expect(question);
            assert_eq!(seen.addresses, [OUTSIDE]);
            assert_eq!(seen.server, Ipv4Addr::LOCALHOST);
            assert_eq!(seen.way, Ipv4Addr::LOCALHOST);
        }
        for (status, body) in [
            (
                "500 Internal Server Error",
                r#"{"address":"93.184.215.14"}"#,
            ),
            ("200 OK", r#"{"address":"2a02:8071::1"}"#),
            ("200 OK", r#"{"address":""}"#),
            ("200 OK", "<html>"),
        ] {
            let url = our_server(status, body).await;
            let seen = SystemNetwork::new(&url).ask_outside().await;
            assert!(seen.is_err(), "{status} {body}");
        }
    }

    /// A gateway in front of our server hides the home.
    #[tokio::test]
    async fn where_our_server_does_not_see_the_home_stun_does() {
        for body in [
            r#"{"address":"10.42.0.1"}"#,
            r#"{"address":"127.0.0.1"}"#, // its own address
        ] {
            let mut system = SystemNetwork::new(&our_server("200 OK", body).await);
            system.stun = vec![stun::fake::server(Some(OUTSIDE)).await];
            let seen = system.ask_outside().await.expect(body);
            assert_eq!(seen.addresses, [OUTSIDE], "{body}");
            assert_eq!(seen.server, Ipv4Addr::LOCALHOST);
            assert_eq!(seen.way, Ipv4Addr::LOCALHOST);

            system.stun = vec!["no port".into()];
            assert!(system.ask_outside().await.is_err(), "{body}");
        }
    }

    /// Nobody else is asked when our server knows, and also not when it is out of
    /// order or does not want to tell the address.
    #[tokio::test]
    async fn our_server_comes_first() {
        const NEIGHBOUR: Ipv4Addr = Ipv4Addr::new(93, 184, 215, 99);
        let known = our_server("200 OK", r#"{"address":"93.184.215.14"}"#).await;
        let stun = vec![stun::fake::server(Some(NEIGHBOUR)).await];
        let mut system = SystemNetwork::new(&known);
        system.stun.clone_from(&stun);
        assert_eq!(system.ask_outside().await.unwrap().addresses, [OUTSIDE]);
        for status in ["500 Internal Server Error", "503 Service Unavailable"] {
            let mut system = SystemNetwork::new(&our_server(status, "{}").await);
            system.stun.clone_from(&stun);
            assert!(system.ask_outside().await.is_err(), "{status}");
        }
    }

    /// This machine's side of the connection, not our server's.
    #[cfg(target_os = "linux")] // others have no 127.0.0.2
    #[tokio::test]
    async fn a_question_tells_the_way_it_went() {
        let listener = tokio::net::TcpListener::bind("127.0.0.2:0").await.unwrap();
        let system = SystemNetwork::new(&format!("http://{}", listener.local_addr().unwrap()));
        serve(listener, "200 OK", r#"{"address":"93.184.215.14"}"#);
        let seen = system.ask_outside().await.unwrap();
        assert_eq!(seen.server, Ipv4Addr::new(127, 0, 0, 2));
        assert_eq!(seen.way, Ipv4Addr::LOCALHOST);
    }

    /// The first of these tests in a process of its own: the proxy of the
    /// machine is read once in a process.
    #[test]
    fn our_server_is_not_asked_through_an_http_proxy() {
        let mut asked = std::process::Command::new(std::env::current_exe().unwrap());
        asked.args(["--exact", "egress::tests::our_server_is_asked_over_http"]);
        asked.env_remove("no_proxy").env_remove("NO_PROXY");
        for name in ["http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY"] {
            asked.env(name, "http://127.0.0.1:1");
        }
        let ended = asked.output().unwrap();
        let said = String::from_utf8_lossy(&ended.stdout);
        assert!(ended.status.success(), "{said}");
        assert!(said.contains("1 passed"), "{said}");
    }

    /// Our server has an address of each family, the one of IPv6 first.
    #[tokio::test]
    async fn our_server_is_asked_over_ipv4() {
        const ANSWER: &str = r#"{"address":"93.184.215.14"}"#;
        let v4 = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let port = v4.local_addr().unwrap().port();
        let Ok(v6) = tokio::net::TcpListener::bind(("::1", port)).await else {
            return; // a machine without IPv6
        };
        serve(v4, "200 OK", ANSWER);
        serve(v6, "200 OK", ANSWER);
        let both = [(ip("::1"), port).into(), (ip("127.0.0.1"), port).into()];
        let mut system = SystemNetwork::new(&format!("http://coordinator.example:{port}"));
        system.http = SystemNetwork::http(Ipv4Addr::UNSPECIFIED)
            .resolve_to_addrs("coordinator.example", &both)
            .build();
        let seen = system.ask_outside().await.unwrap();
        assert_eq!(seen.server, Ipv4Addr::LOCALHOST);
    }

    #[tokio::test(start_paused = true)]
    async fn a_question_without_an_answer_ends_after_five_seconds() {
        // Takes connections and says nothing.
        let silent = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let system = SystemNetwork::new(&format!("http://{}", silent.local_addr().unwrap()));
        let started = Instant::now();
        let asked = tokio::time::timeout(Duration::from_secs(60), system.ask_outside());
        assert!(asked.await.expect("a time limit").is_err());
        let took = started.elapsed().as_secs_f32();
        assert!((4.9..5.5).contains(&took), "{took}");
    }

    #[test]
    fn the_real_machine_tells_its_interfaces_and_ways() {
        let system = SystemNetwork::new("https://localhost");
        let interfaces = system.interfaces().unwrap();
        assert!(interfaces.contains(&(Ipv4Addr::LOCALHOST, 8)));
        let way = system.source(Ipv4Addr::LOCALHOST).unwrap();
        assert_eq!(way, Ipv4Addr::LOCALHOST);
        let interface = system.interface_of(way);
        assert!(interface.is_some_and(|name| !name.is_empty()));
        assert_eq!(system.interface_of(OUTSIDE), None);
    }

    fn packet(sender: &str, destination: &str) -> Vec<u8> {
        let (IpAddr::V4(sender), IpAddr::V4(destination)) = (ip(sender), ip(destination)) else {
            panic!("IPv4 only")
        };
        let mut p = vec![0u8; 28];
        p[0] = 0x45;
        p[9] = 17;
        p[12..16].copy_from_slice(&sender.octets());
        p[16..20].copy_from_slice(&destination.octets());
        p
    }

    #[test]
    fn packets_of_own_devices_have_a_yes_of_their_own() {
        let (_, guard) = home();
        let public = packet("10.66.42.3", "1.1.1.1");
        for (customers, own) in [(true, false), (false, true), (true, true), (false, false)] {
            guard.share(customers);
            guard.let_own_devices(own);
            assert_eq!(guard.check_outgoing(&public, TUNNEL).is_ok(), customers);
            assert_eq!(
                guard.check_outgoing_own_device(&public, TUNNEL).is_ok(),
                own
            );
        }
        guard.let_own_devices(true);
        for home in ["192.168.1.1", "10.66.42.4", "127.0.0.1", "169.254.169.254"] {
            let packet = packet("10.66.42.3", home);
            assert!(
                guard.check_outgoing_own_device(&packet, TUNNEL).is_err(),
                "{home}"
            );
        }
    }

    #[test]
    fn customer_packets_leave_to_public_addresses_only() {
        let (_, guard) = home();
        let to = |destination| guard.check_outgoing(&packet("10.66.42.3", destination), TUNNEL);
        assert_eq!(to("1.1.1.1"), Ok(()));
        for home in [
            "192.168.1.1",
            "10.66.0.1",
            "10.66.42.4",
            "127.0.0.1",
            "169.254.169.254",
        ] {
            assert!(to(home).is_err(), "{home}");
        }
        assert_eq!(to("93.184.215.14"), Err("own_address"));
        assert_eq!(to("255.255.255.255"), Err("reserved"));
        assert_eq!(to("224.0.0.251"), Err("multicast"));
    }

    #[test]
    fn every_fragment_is_checked_and_only_three_protocols_leave() {
        let (_, guard) = home();
        for protocol in 0..=255 {
            // Whole, first fragment, last fragment.
            for fragment in [[0x40, 0x00], [0x20, 0x00], [0x00, 0xb9]] {
                let mut home = packet("10.66.42.3", "192.168.1.1");
                let mut public = packet("10.66.42.3", "1.1.1.1");
                for p in [&mut home, &mut public] {
                    p[6..8].copy_from_slice(&fragment);
                    p[9] = protocol;
                }
                assert!(guard.check_outgoing(&home, TUNNEL).is_err());
                let leaves = match protocol {
                    1 | 6 | 17 => Ok(()),
                    _ => Err("not_tcp_udp_icmp"),
                };
                assert_eq!(guard.check_outgoing(&public, TUNNEL), leaves);
            }
        }
    }

    #[test]
    fn an_icmp_error_is_about_a_packet_that_its_sender_got() {
        let (_, guard) = home();
        let error = |kind: u8, quoted: &[u8]| {
            let mut p = packet("10.66.42.3", "1.1.1.1");
            p[9] = 1;
            p[20] = kind;
            p.extend_from_slice(quoted);
            p
        };
        let check = |p: &[u8]| guard.check_outgoing(p, TUNNEL);
        let own = packet("1.1.1.1", "10.66.42.3");
        let foreign = packet("1.1.1.1", "10.66.42.4");
        let mut ipv6 = own.clone();
        ipv6[0] = 0x65;
        for kind in [3, 4, 5, 11, 12] {
            assert_eq!(check(&error(kind, &own)), Ok(()));
            for quoted in [&foreign[..], &ipv6, &own[..19], &[]] {
                assert_eq!(check(&error(kind, quoted)), Err("foreign_icmp_error"));
            }
            // In fragments: the first one has what decides, or is refused.
            let mut first = error(kind, &foreign);
            first[6] = 0x20;
            assert_eq!(check(&first), Err("foreign_icmp_error"));
            assert_eq!(check(&first[..44]), Err("foreign_icmp_error"));
            assert_eq!(check(&first[..20]), Err("foreign_icmp_error"));
            for later in [[0x00, 0x03], [0x01, 0x00]] {
                first[6..8].copy_from_slice(&later);
                assert_eq!(check(&first), Ok(()));
            }
        }
        // A ping has no such part, and TCP may hold anything there.
        assert_eq!(check(&error(8, &foreign)), Ok(()));
        let mut tcp = error(3, &foreign);
        tcp[9] = 6;
        assert_eq!(check(&tcp), Ok(()));
    }

    #[test]
    fn a_customer_cannot_send_in_the_name_of_a_home_device() {
        let (_, guard) = home();
        for sender in ["192.168.1.50", "10.66.0.1", "8.8.8.8", "127.0.0.1"] {
            let sent = guard.check_outgoing(&packet(sender, "1.1.1.1"), TUNNEL);
            assert_eq!(sent, Err("foreign_sender"), "{sender}");
        }
    }

    #[test]
    fn packets_that_are_not_plain_ipv4_are_refused() {
        let (_, guard) = home();
        // Loose source route: the header names 1.1.1.1, the option the router.
        let mut routed = packet("10.66.42.3", "1.1.1.1");
        routed[0] = 0x47;
        routed.splice(20..20, [131, 7, 4, 192, 168, 1, 1, 0]);
        let ipv6 = |destination: &str| {
            let IpAddr::V6(destination) = ip(destination) else {
                panic!("IPv6 only")
            };
            let mut p = vec![0u8; 48];
            p[0] = 0x60;
            p[24..40].copy_from_slice(&destination.octets());
            p
        };
        let short = packet("10.66.42.3", "1.1.1.1")[..19].to_vec();
        let neighbour = ipv6("2a02:8070:1:2::99");
        let link_local = ipv6("fe80::1");
        for p in [routed, neighbour, link_local, short, vec![]] {
            assert_eq!(guard.check_outgoing(&p, TUNNEL), Err("not_plain_ipv4"));
            assert_eq!(guard.check_incoming(&p), Err("not_plain_ipv4"));
        }
    }

    #[test]
    fn answers_come_from_public_addresses_only() {
        let (_, guard) = home();
        let from = |sender| packet(sender, "10.66.42.3");
        assert_eq!(guard.check_incoming(&from("1.1.1.1")), Ok(()));
        for home in ["192.168.1.1", "10.66.0.1", "93.184.215.14"] {
            assert!(guard.check_incoming(&from(home)).is_err(), "{home}");
        }
        // A router's "fragmentation needed" passes, its "time exceeded" not.
        let mut icmp = from("192.168.1.1");
        icmp[9] = 1;
        icmp[20..22].copy_from_slice(&[3, 4]);
        assert_eq!(guard.check_incoming(&icmp), Ok(()));
        icmp[20..22].copy_from_slice(&[11, 0]);
        assert_eq!(guard.check_incoming(&icmp), Err("private"));
    }

    /// The guard of a home whose owner lets guests in and nobody else.
    fn with_guests() -> (Arc<FakeNetwork>, Arc<EgressGuard>) {
        let (network, guard) = home();
        guard.share(false);
        guard.let_guests(true);
        (network, guard)
    }

    /// A packet of a guest, whole.
    fn of_guest(protocol: u8, to: &str, port: u16) -> Vec<u8> {
        let mut p = packet("10.66.42.3", to);
        p[9] = protocol;
        p[22..24].copy_from_slice(&port.to_be_bytes());
        p
    }

    #[tokio::test]
    async fn guests_have_a_yes_of_their_own() {
        let (network, guard) = home();
        let sent = of_guest(UDP, "1.1.1.1", 443);
        for yes in 0..8 {
            let [customers, own, guests] = [1, 2, 4].map(|bit| yes & bit != 0);
            guard.share(customers);
            guard.let_own_devices(own);
            guard.let_guests(guests);
            let lookups = *network.lookups.lock().unwrap();
            let dialled = network.dialled.lock().unwrap().len();
            let connected = guard.connect_guest("93.184.216.34:443").await;
            let refused = matches!(connected, Err(EgressError::Blocked(NOT_FOR_GUESTS)));
            assert_eq!(refused, !guests, "{yes}");
            let named = guard.addresses_for_guest("shop.example").await;
            let refused = matches!(named, Err(EgressError::Blocked(NOT_FOR_GUESTS)));
            assert_eq!(refused, !guests, "{yes}");
            let passes = guests.then_some(()).ok_or(NOT_FOR_GUESTS);
            assert_eq!(guard.check_outgoing_guest(&sent, TUNNEL), passes, "{yes}");
            // Without the yes not even a name is looked up.
            let now = *network.lookups.lock().unwrap();
            assert_eq!(now - lookups, if guests { 2 } else { 0 });
            let now = network.dialled.lock().unwrap().len();
            assert_eq!(now - dialled, usize::from(guests));
            // And theirs opens nothing for the others.
            assert_eq!(guard.check_outgoing(&sent, TUNNEL).is_ok(), customers);
            assert_eq!(guard.check_outgoing_own_device(&sent, TUNNEL).is_ok(), own);
        }
        guard.let_guests(true);
        let waits = tokio::time::timeout(Duration::from_millis(50), guard.no_guests());
        assert!(waits.await.is_err());
        guard.let_guests(false);
        guard.no_guests().await;
    }

    /// Every port there is. A mail program, SSH, a remote desktop, a file share or a
    /// database does not work through somebody else's home.
    #[tokio::test]
    async fn guests_reach_the_ports_of_browsers_and_apps_only() {
        let (network, guard) = with_guests();
        let tcp = [
            80, 443, 853, 3478, 3479, 3480, 3481, 4244, 5222, 5223, 5228, 5229, 5230, 5242, 5349,
            8080, 8443,
        ];
        let low_udp = [123, 443, 500, 853, 4500];
        let high_udp_refused = [
            1434, 1701, 1719, 1720, 1723, 1900, 2000, 3389, 3702, 5060, 5061, 5353, 5683, 6566,
            6667, 7070, 8554, 10080, 11211, 51820,
        ];
        for port in 0..=u16::MAX {
            let passes = |yes: bool| yes.then_some(()).ok_or("refused_port");
            let sent =
                |protocol| guard.check_outgoing_guest(&of_guest(protocol, "1.1.1.1", port), TUNNEL);
            assert_eq!(sent(TCP), passes(tcp.contains(&port)), "TCP {port}");
            let udp =
                low_udp.contains(&port) || (port >= 1024 && !high_udp_refused.contains(&port));
            assert_eq!(sent(UDP), passes(udp), "UDP {port}");
            assert_eq!(refused_to(For::Guests, TCP, port), !tcp.contains(&port));
        }
        for port in [
            22, 23, 25, 110, 139, 143, 445, 465, 587, 993, 995, 2525, 3306, 3389, 5900,
        ] {
            let connected = guard.connect_guest(&format!("1.1.1.1:{port}")).await;
            let refused = matches!(connected, Err(EgressError::Blocked("refused_port")));
            assert!(refused, "{port}: {connected:?}");
        }
        assert!(network.dialled.lock().unwrap().is_empty());
    }

    /// By its number, as a datagram, and behind a name that an attacker has made: the
    /// name means a public address when it is asked and the router a moment later.
    #[tokio::test]
    async fn no_guest_gets_into_the_home_nor_to_our_server() {
        let (network, guard) = with_guests();
        network
            .interfaces
            .lock()
            .unwrap()
            .push((Ipv4Addr::new(93, 184, 218, 9), 29));
        assert!(guard.refresh().await);
        let server = SERVER.to_string();
        let refused = [
            ("0.0.0.0", "this_host"),
            ("10.0.0.1", "private"),
            ("10.66.0.1", "private"),
            ("10.66.42.4", "private"),
            ("100.64.0.1", "carrier_nat"),
            ("100.127.255.254", "carrier_nat"),
            ("127.0.0.1", "loopback"),
            ("169.254.169.254", "link_local"),
            ("172.20.10.1", "private"),
            ("192.168.1.1", "private"),
            ("192.168.1.9", "private"),
            ("198.18.0.1", "benchmark"),
            ("224.0.0.251", "multicast"),
            ("239.255.255.250", "multicast"),
            ("255.255.255.255", "reserved"),
            ("93.184.215.14", "own_address"),
            ("93.184.218.14", "own_network"),
            (&server, "our_server"),
        ];
        for (at, reason) in refused {
            let is = |error: Option<EgressError>| match error {
                Some(EgressError::Blocked(why)) => assert_eq!(why, reason, "{at}"),
                other => panic!("{at}: {other:?}"),
            };
            is(guard.connect_guest(&format!("{at}:443")).await.err());
            for protocol in [TCP, UDP] {
                let sent = guard.check_outgoing_guest(&of_guest(protocol, at, 443), TUNNEL);
                assert_eq!(sent, Err(reason), "{at}");
            }
            network.names.lock().unwrap().extend([
                ("always.example".into(), vec![vec![ip(at)]]),
                ("later.example".into(), vec![vec![ip(PUBLIC)], vec![ip(at)]]),
                ("both.example".into(), vec![vec![ip(at), ip(PUBLIC)]]),
            ]);
            is(guard.addresses_for_guest("always.example").await.err());
            is(guard.connect_guest("always.example:443").await.err());
            let found = guard.addresses_for_guest("later.example").await.unwrap();
            assert_eq!(found, [PUBLIC.parse::<Ipv4Addr>().unwrap()]);
            is(guard.connect_guest("later.example:443").await.err());
            let found = guard.addresses_for_guest("both.example").await.unwrap();
            assert_eq!(found, [PUBLIC.parse::<Ipv4Addr>().unwrap()], "{at}");
        }
        for six in [
            "::1",
            "fe80::1",
            "fc00::1",
            "2001:db8::1",
            "::ffff:192.168.1.1",
            "64:ff9b::c0a8:101",
        ] {
            let sent = guard.connect_guest(&format!("[{six}]:443")).await;
            let blocked = matches!(sent, Err(EgressError::Blocked("ipv6")));
            assert!(blocked, "{six}: {sent:?}");
        }
        for name in ["localhost", "router", "nas.local", "NAS.LOCAL.", "printer."] {
            let lookups = *network.lookups.lock().unwrap();
            for error in [
                guard.addresses_for_guest(name).await.err(),
                guard.connect_guest(&format!("{name}:443")).await.err(),
            ] {
                let blocked = matches!(error, Some(EgressError::Blocked("local_name")));
                assert!(blocked, "{name}: {error:?}");
            }
            assert_eq!(*network.lookups.lock().unwrap(), lookups, "{name}");
        }
        assert!(network.dialled.lock().unwrap().is_empty());
    }

    /// A guest says where his end of the tunnel is, and the home sends something there.
    #[tokio::test]
    async fn no_guest_is_looked_for_in_the_home() {
        let (network, guard) = with_guests();
        let provider = |home, part, one| Ipv6Addr::new(0x2a02, 1, home, part, 0, 0, 0, one);
        *network.addresses_v6.lock().unwrap() = vec![provider(2, 3, 9), "fe80::9".parse().unwrap()];
        assert!(guard.refresh().await);
        let server = SERVER.to_string();
        let (public, next_door) = (ip(PUBLIC), IpAddr::from(provider(3, 3, 1)));
        for at in [public, next_door] {
            assert!(guard.guest_may_be_at(at), "{at}");
        }
        for at in [provider(2, 3, 1), provider(2, 0xffff, 1)] {
            assert!(!guard.guest_may_be_at(at.into()), "{at}");
        }
        for at in [
            "192.168.1.1",
            "172.20.10.1",
            "100.64.0.1",
            "127.0.0.1",
            "224.0.0.251",
            "255.255.255.255",
            NEIGHBOURS[1],
            &server,
            "::1",
            "::",
            "fe80::1",
            "fd00::1",
            "ff02::fb",
            "::ffff:192.168.1.1",
            "64:ff9b::c0a8:101",
            "2002:c0a8:101::1",
            "2001:0:1::1",
            "2001:db8::1",
        ] {
            assert!(!guard.guest_may_be_at(ip(at)), "{at}");
        }
        guard.let_guests(false);
        for at in [public, next_door] {
            assert!(!guard.guest_may_be_at(at), "{at}");
        }
    }

    #[test]
    fn a_guest_sends_whole_datagrams_in_his_own_name_only() {
        let (_, guard) = with_guests();
        let check = |p: &[u8]| guard.check_outgoing_guest(p, TUNNEL);
        let good = of_guest(UDP, "1.1.1.1", 443);
        assert_eq!(check(&good), Ok(()));
        for protocol in 0..=255 {
            let passes = match protocol {
                1 => Err("not_tcp_udp"),
                6 | 17 => Ok(()),
                _ => Err("not_tcp_udp_icmp"),
            };
            assert_eq!(check(&of_guest(protocol, "1.1.1.1", 443)), passes);
        }
        for fragment in [[0x20, 0x00], [0x00, 0xb9], [0x20, 0xb9], [0x01, 0x00]] {
            let mut p = good.clone();
            p[6..8].copy_from_slice(&fragment);
            assert_eq!(check(&p), Err("fragment"));
        }
        for cut in 20..24 {
            assert_eq!(check(&good[..cut]), Err("refused_port"), "{cut}");
        }
        for cut in 0..20 {
            assert_eq!(check(&good[..cut]), Err("not_plain_ipv4"), "{cut}");
        }
        let mut options = good.clone();
        options[0] = 0x47;
        options.splice(20..20, [131, 7, 4, 192, 168, 1, 1, 0]);
        assert_eq!(check(&options), Err("not_plain_ipv4"));
        for sender in ["192.168.1.50", "10.66.0.1", "8.8.8.8", "127.0.0.1"] {
            let mut p = good.clone();
            let IpAddr::V4(sender) = ip(sender) else {
                panic!("IPv4 only")
            };
            p[12..16].copy_from_slice(&sender.octets());
            assert_eq!(check(&p), Err("foreign_sender"), "{sender}");
        }
    }

    /// As for the owner's own devices: the tunnel goes on while our server is silent,
    /// and ends when nobody tells the home's address.
    #[tokio::test(start_paused = true)]
    async fn for_guests_nothing_leaves_while_the_homes_address_is_not_known() {
        let (network, guard) = with_guests();
        *network.outside.lock().unwrap() = None;
        let sent = || guard.check_outgoing_guest(&of_guest(UDP, PUBLIC, 443), TUNNEL);
        assert_eq!(sent(), Ok(()));
        tokio::time::advance(VALID_FOR_SILENT).await;
        assert_eq!(sent(), Err(ADDRESS_UNKNOWN));
        assert!(!guard.refresh().await);
        *network.others.lock().unwrap() = Some(ELSEWHERE.parse().unwrap());
        assert!(guard.refresh().await);
        assert_eq!(sent(), Ok(()));
        for own in NEIGHBOURS {
            let sent = guard.check_outgoing_guest(&of_guest(UDP, own, 443), TUNNEL);
            assert_eq!(sent, Err("own_address"), "now and before");
        }
        // Another network than the one in which it was asked.
        network
            .other_ways
            .lock()
            .unwrap()
            .insert(PUBLIC.parse().unwrap(), Ipv4Addr::new(10, 8, 0, 2));
        guard.look();
        assert_eq!(sent(), Err("not_by_the_internet"));
    }
}
