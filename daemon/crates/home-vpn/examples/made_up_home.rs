//! A home for the tests and measurements of `e2e/vpn-direct`: the whole program of this crate, with an internet that is
//! made up. Every address in it is a server on this computer. It tells its state, one JSON line a second, and how much
//! processor time it has taken.
//!
//! `made_up_home <settings as JSON>`; it ends when its standard input does.

use std::io::BufRead;
use std::net::{IpAddr, SocketAddr, SocketAddrV4};
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use iogrid_home_vpn::{Clock, Config, Dial, Found, Outside, Pretend};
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
    let config = Config {
        server: s.server,
        credential: Arc::new(move || Some(credential.clone())),
        key: [s.key.unwrap_or(7); 32],
        version: "0.0.0".into(),
        state: s.state,
        outside: Arc::new(MadeUp(s.internet)),
        clock: Clock::default(),
        pretend: (!s.through.is_empty()).then_some(Pretend {
            through: s.through,
            addresses,
        }),
    };
    let (switch, on) = tokio::sync::watch::channel(true);
    let status = iogrid_home_vpn::start(config, on, || async {});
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
                Some("on") => _ = switch.send(true),
                Some("off") => _ = switch.send(false),
                Some("clock") => println!("{}", iogrid_home_vpn::clock_table()),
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
