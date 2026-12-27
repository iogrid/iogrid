//! The home's end of a VPN for the owner's own devices (ADR 0017, docs/contracts/vpn-way-v1.md).
//!
//! A phone or a laptop on the road opens a WireGuard tunnel straight to the owner's computer at home, and goes into
//! the internet from there. Our server introduces the two ends to each other and passes the encrypted packets on only
//! while no direct way is open; it cannot read them, and it does not learn the home's address from them.
//!
//! The tunnel ends in this program, not in the system: no administrator, no new network device, and the same on
//! Windows, Linux and macOS. So the device's TCP ends here as well (`tcp.rs`), and each connection goes on through a
//! socket like any other program's, if the home's guard lets it (`outside.rs`).
//!
//! - `engine.rs`: the loop that brings all of it together
//! - `paths.rs`: which way the packets go; `seal.rs`: what the two ends say about that
//! - `server.rs`: the line to our server; `stun.rs`, `socket.rs`: the direct way
//! - `packet.rs`, `stack.rs`, `tcp.rs`, `bbr.rs`, `buffer.rs`: the inside of the tunnel

mod bbr;
mod buffer;
mod clock;
mod engine;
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

use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, SocketAddrV4, UdpSocket};
use std::num::NonZeroU16;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use tokio::sync::watch;
use tokio::time::Instant;

pub use outside::{Dial, Outside};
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
    /// Who answers the devices' questions for names.
    pub resolvers: Vec<SocketAddrV4>,
    pub clock: Clock,
    #[cfg(feature = "pretend")]
    pub pretend: Option<Pretend>,
}

/// The resolvers that are asked from this home: Cloudflare's and Google's, as for STUN.
pub const RESOLVERS: [SocketAddrV4; 2] = [
    SocketAddrV4::new(Ipv4Addr::new(1, 1, 1, 1), 53),
    SocketAddrV4::new(Ipv4Addr::new(8, 8, 8, 8), 53),
];

/// A made-up network instead of the real one, for `e2e/vpn-direct`.
#[cfg(feature = "pretend")]
#[derive(Clone)]
pub struct Pretend {
    /// Where every datagram goes, for IPv4 and for IPv6.
    pub through: Vec<SocketAddr>,
    /// The addresses that this computer seems to have; the first one of each kind is the one that packets leave from.
    pub addresses: watch::Receiver<Vec<IpAddr>>,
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
            SocketAddr::V4(_) => Ipv4Addr::UNSPECIFIED.into(),
            SocketAddr::V6(_) => Ipv6Addr::UNSPECIFIED.into(),
        };
        let socket = UdpSocket::bind((any, 0)).ok()?;
        socket.connect(to).ok()?;
        socket.local_addr().ok().map(|a| a.ip())
    }
}

/// How many sockets may help: at most a quarter of what this program may open, since the rest of it needs some, too. A
/// program that macOS has started may open 256.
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

/// What the owner's page shows.
#[derive(Debug, Clone, Default, PartialEq, Eq, serde::Serialize)]
pub struct Status {
    /// The line to our server is open.
    pub server: bool,
    pub devices: Vec<DeviceStatus>,
}

#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize)]
pub struct DeviceStatus {
    pub id: String,
    pub name: String,
    /// Straight to the device, or through our server; None while it is not there.
    pub direct: Option<bool>,
    pub rtt_us: Option<u64>,
    /// All bytes in both directions since the program started.
    pub bytes: u64,
    pub connections: usize,
}

/// Starts the home's end on a thread of its own. It works while `on` says so and ends with its sender. Nothing is
/// open while it is off: no line, no socket, no port at the router.
///
/// `alongside` runs on the same thread while it is on, for what `outside` needs to be kept current.
pub fn start<F, A>(
    config: Config,
    mut on: watch::Receiver<bool>,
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
            while on.wait_for(|on| *on).await.is_ok() {
                // All that was started ends with this set.
                let tasks = tokio::task::LocalSet::new();
                tasks
                    .run_until(async {
                        let beside = tokio::task::spawn_local(alongside());
                        engine::run(config.clone(), status.clone(), on.clone()).await;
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
