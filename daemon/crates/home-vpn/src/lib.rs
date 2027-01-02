//! The home's end of a VPN for the owner's own devices (ADR 0024, docs/contracts/vpn-way-v1.md).
//!
//! A phone or a laptop on the road opens a WireGuard tunnel straight to the owner's computer at home, and goes into
//! the internet from there. Our server introduces the two ends to each other and passes the encrypted packets on only
//! while no direct way is open; it cannot read them, and it does not learn the home's address from them.
//!
//! The tunnel ends in this program, not in the system: no administrator, no new network device, and the same on
//! Windows, Linux and macOS. So the device's TCP ends here as well (`tcp.rs`), and each connection goes on through a
//! socket like any other program's, if the home's guard lets it (`outside.rs`).
//!
//! Where the owner shares the connection, guests come in the same way (ADR 0033): strangers at the VPN, for whom the home
//! is the exit. They reach less, and only so much (`guests.rs`), and less than that while the home needs its line
//! (`gives_way.rs`).
//!
//! Where the computer works for others, their doors come in the same way as well, and reach one desk in this program and
//! nothing else (`customers.rs`).
//!
//! - `engine.rs`: the loop that brings all of it together
//! - `paths.rs`: which way the packets go; `seal.rs`: what the two ends say about that
//! - `server.rs`: the line to our server; `stun.rs`, `socket.rs`: the direct way
//! - `packet.rs`, `stack.rs`, `tcp.rs`, `bbr.rs`, `buffer.rs`: the inside of the tunnel

mod bbr;
mod budget;
mod buffer;
mod clock;
mod customers;
mod engine;
mod gives_way;
mod guests;
mod outside;
pub mod packet;
mod paths;
mod seal;
mod server;
mod socket;
mod stack;
mod state;
mod stun;
mod tcp;

use std::net::{IpAddr, Ipv6Addr, SocketAddr, UdpSocket};
use std::num::NonZeroU16;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use iogrid_routing::beside_vpn;
use tokio::sync::watch;
use tokio::time::Instant;

pub use customers::{Customer, Customers, DESK};
pub use guests::{for_guests, ForGuests};
pub use outside::{Dial, Found, Outside};
use socket::{Sender, Socket};

/// Where the time has gone since the last question, for the measurements.
#[cfg(feature = "clock")]
pub use clock::table as clock_table;

/// The time as everything in here counts it.
#[derive(Debug, Clone, Copy)]
pub struct Clock(Instant);

impl Default for Clock {
    fn default() -> Self {
        Self(Instant::now())
    }
}

impl Clock {
    fn now(self) -> tcp::Time {
        // Never 0, which stands for "not yet".
        self.0.elapsed().as_micros() as tcp::Time + 1
    }

    async fn until(self, at: tcp::Time) {
        tokio::time::sleep_until(self.0 + Duration::from_micros(at.saturating_sub(1))).await;
    }
}

pub struct Config {
    /// Our server, with https:// before it.
    pub server: String,
    /// What this computer shows to our server. Asked again for each line.
    pub credential: Arc<dyn Fn() -> Option<String> + Send + Sync>,
    /// The home's WireGuard key.
    pub key: [u8; 32],
    pub version: String,
    /// The file in which the devices' keys are remembered.
    pub state: PathBuf,
    pub outside: Arc<dyn Outside>,
    /// The same for the guest with this id.
    pub outside_for_guests: ForEach,
    /// Who knows the customers of the work that this computer does; None: it does none.
    pub customers: Option<Arc<dyn Customers>>,
    /// The owner has said no to guests on our website. It writes that down here, and says whether it is written.
    pub stop: Arc<dyn Fn() -> bool + Send + Sync>,
    pub clock: Clock,
    #[cfg(feature = "pretend")]
    pub pretend: Option<Pretend>,
}

pub type ForEach = Arc<dyn Fn(&str) -> Arc<dyn Outside> + Send + Sync>;

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
struct Takes {
    /// So many guests.
    guests: usize,
    only_guests: bool,
    /// Why none come, although the owner has said yes.
    waits: Option<&'static str>,
    customers: bool,
}

/// For whom the home is open.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Open {
    /// The owner's own devices.
    pub own: bool,
    pub guests: Option<Guests>,
    /// The owner has said yes to guests, and none may come now: why, in one word for our server. The line stays, so
    /// that the owner sees it on our website and can say no there.
    pub waits: Option<&'static str>,
    /// The doors of customers, whom [`Config::customers`] knows.
    pub customers: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Guests {
    /// So many at once.
    pub most: usize,
    /// At most so many bytes a second for all of them together, both directions counted.
    pub rate: u64,
}

impl Open {
    /// Whether our server hears of this home.
    pub fn any(&self) -> bool {
        self.waits.is_some() || self.lets_in()
    }

    /// Whether anybody may come.
    fn lets_in(&self) -> bool {
        self.own || self.guests.is_some() || self.customers
    }

    /// What our server hears.
    fn takes(&self) -> Takes {
        Takes {
            guests: self.guests.map_or(0, |g| g.most),
            only_guests: !self.own,
            waits: self.waits,
            customers: self.customers,
        }
    }
}

/// A made-up network instead of the real one, for `e2e/vpn-direct`.
#[cfg(feature = "pretend")]
#[derive(Clone)]
pub struct Pretend {
    /// Where every datagram goes, for IPv4 and for IPv6.
    pub through: Vec<SocketAddr>,
    /// The addresses that this computer seems to have; the first one of each kind is the one that packets leave from.
    pub addresses: watch::Receiver<Vec<IpAddr>>,
    /// How long the home goes on without our server, so that a test need not wait for 15 minutes.
    pub alone: Duration,
}

/// Networks inside one computer, of containers and of virtual machines, and other tunnels: nobody outside reaches it
/// there. The Go end has the same list.
const INSIDE: [&str; 14] = [
    "docker",
    "br-",
    "veth",
    "virbr",
    "vmnet",
    "vboxnet",
    "vEthernet",
    "cni",
    "flannel",
    "cali",
    "podman",
    "lxdbr",
    "bridge",
    "utun",
];

impl Config {
    fn sockets(&self, port: u16) -> std::io::Result<Vec<Socket>> {
        #[cfg(feature = "pretend")]
        if let Some(pretend) = &self.pretend {
            return pretend
                .through
                .iter()
                .map(|t| Socket::pretend(*t))
                .collect();
        }
        let mut all = vec![Socket::open(false, port)?];
        // Many homes have IPv6, and with it there is mostly no router that hides anything.
        all.extend(Socket::open(true, port));
        Ok(all)
    }

    /// Without our server the direct way goes on for so long; then a device that has been removed is out as well.
    fn alone(&self) -> Duration {
        #[cfg(feature = "pretend")]
        if let Some(pretend) = &self.pretend {
            return pretend.alone;
        }
        Duration::from_secs(15 * 60)
    }

    /// One more, for behind a router that gives each other end a new port.
    fn helper(&self) -> std::io::Result<Socket> {
        #[cfg(feature = "pretend")]
        if let Some(pretend) = &self.pretend {
            return Socket::pretend(pretend.through[0]);
        }
        Socket::open(false, 0)
    }

    fn router(&self, sender: &Sender) -> Option<portmapper::Client> {
        #[cfg(feature = "pretend")]
        if self.pretend.is_some() {
            return None;
        }
        let port = NonZeroU16::new(sender.sockets.first()?.port())?;
        let client = portmapper::Client::new(portmapper::Config {
            enable_upnp: true,
            enable_pcp: true,
            enable_nat_pmp: true,
            ..Default::default()
        });
        client.update_local_port(port);
        client.procure_mapping();
        Some(client)
    }

    /// The addresses of this computer under which somebody may reach it. A few are enough.
    fn own_addresses(&self) -> Vec<IpAddr> {
        #[cfg(feature = "pretend")]
        if let Some(pretend) = &self.pretend {
            return pretend.addresses.borrow().clone();
        }
        let Ok(interfaces) = if_addrs::get_if_addrs() else {
            return Vec::new();
        };
        let mut all: Vec<_> = interfaces
            .iter()
            .filter(|i| !INSIDE.iter().any(|begin| i.name.starts_with(begin)))
            .filter(|i| !i.is_loopback() && !i.is_link_local())
            .map(|i| i.ip())
            .filter(|ip| !ip.is_unspecified() && !ip.is_multicast())
            .collect();
        all.sort();
        all.dedup();
        all.truncate(16);
        all
    }

    /// The address of this computer from which packets leave for there. The system is asked, and nothing is sent.
    fn leaves_from(&self, to: SocketAddr) -> Option<IpAddr> {
        #[cfg(feature = "pretend")]
        if let Some(pretend) = &self.pretend {
            let all = pretend.addresses.borrow();
            return all.iter().find(|ip| ip.is_ipv4() == to.is_ipv4()).copied();
        }
        let any: IpAddr = match to {
            SocketAddr::V4(to) => beside_vpn::from(*to.ip()).into(),
            SocketAddr::V6(_) => Ipv6Addr::UNSPECIFIED.into(),
        };
        let socket = UdpSocket::bind((any, 0)).ok()?;
        socket.connect(to).ok()?;
        socket.local_addr().ok().map(|a| a.ip())
    }
}

/// How many sockets may help: at most a quarter of what this program may open, since the rest of it needs some, too. A
/// program that macOS has started may open 256, until it asks for more.
fn helpers(wanted: usize) -> usize {
    #[cfg(unix)]
    {
        use nix::sys::resource::{getrlimit, Resource};
        let most = getrlimit(Resource::RLIMIT_NOFILE).map_or(64, |(soft, _)| soft / 4);
        wanted.min(usize::try_from(most).unwrap_or(usize::MAX))
    }
    #[cfg(not(unix))]
    wanted
}

/// A program that macOS or Linux has started may open 256 files or 1024. With guests it needs some more.
fn more_files() {
    #[cfg(unix)]
    {
        use nix::sys::resource::{getrlimit, setrlimit, Resource};
        const WANTED: u64 = 8192;
        if let Ok((soft, hard)) = getrlimit(Resource::RLIMIT_NOFILE) {
            if soft < WANTED.min(hard) {
                let _ = setrlimit(Resource::RLIMIT_NOFILE, WANTED.min(hard), hard);
            }
        }
    }
}

/// What the owner's page shows.
#[derive(Debug, Clone, Default, PartialEq, Eq, serde::Serialize)]
pub struct Status {
    /// The line to our server is open.
    pub server: bool,
    pub devices: Vec<DeviceStatus>,
    /// Nobody is shown these: how many they are is all that the owner learns. Our server counts by them.
    pub guests: Vec<GuestStatus>,
    /// The doors of customers, each with a name that this computer has made of its key.
    pub customers: Vec<GuestStatus>,
    /// All bytes of guests in both directions since the program started.
    pub guest_bytes: u64,
    pub brings: Brings,
}

/// Whether our server brings guests to this home, if the owner wants some.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, serde::Serialize)]
pub enum Brings {
    /// It has not said so yet.
    #[default]
    Unknown,
    Yes,
    /// No home has any yet.
    NotYet,
    /// The VPN is not offered where this home stands, or nobody knows where that is.
    NotHere,
}

#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize)]
pub struct GuestStatus {
    /// The number of the connection at our server.
    pub id: String,
    pub direct: Option<bool>,
    pub rtt_us: Option<u64>,
    /// Bytes that the guest has sent, and that have gone to them.
    pub came: u64,
    pub went: u64,
    pub connections: usize,
}

#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize)]
pub struct DeviceStatus {
    pub id: String,
    pub name: String,
    /// Whether a direct way to the device is open; None while it is not there.
    pub direct: Option<bool>,
    pub rtt_us: Option<u64>,
    /// All bytes in both directions since the program started.
    pub bytes: u64,
    pub connections: usize,
}

/// Starts the home's end on a thread of its own. It works while it is `open` for somebody and ends with its sender.
/// Nothing is open while it is not: no line, no socket, no port at the router.
///
/// `alongside` runs on the same thread while it is on, for what `outside` needs to be kept current.
pub fn start<F, A>(
    config: Config,
    mut open: watch::Receiver<Open>,
    alongside: F,
) -> watch::Receiver<Status>
where
    F: Fn() -> A + Send + 'static,
    A: std::future::Future<Output = ()> + 'static,
{
    let (status, told) = watch::channel(Status::default());
    let config = Arc::new(config);
    let work = move || {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build();
        let runtime = match runtime {
            Ok(runtime) => runtime,
            Err(error) => return tracing::error!(%error, "the VPN cannot start"),
        };
        runtime.block_on(async move {
            while open.wait_for(Open::any).await.is_ok() {
                // All that was started ends with this set.
                let tasks = tokio::task::LocalSet::new();
                tasks
                    .run_until(async {
                        let beside = tokio::task::spawn_local(alongside());
                        engine::run(config.clone(), status.clone(), open.clone()).await;
                        beside.abort();
                        // The last words are on their way.
                        tokio::time::sleep(Duration::from_millis(50)).await;
                    })
                    .await;
            }
        });
    };
    if let Err(error) = std::thread::Builder::new()
        .name("home-vpn".into())
        .spawn(work)
    {
        tracing::error!(%error, "the VPN cannot start");
    }
    told
}
