//! Whether this computer is where its owner has said yes, and not on its battery.
//!
//! A network is known by the hardware address of its router: names of networks and the addresses in them are the same
//! in many homes. What cannot be recognised is no home (docs/adr/0033, point 7).

use std::net::{IpAddr, Ipv4Addr, UdpSocket};
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::Duration;

/// An address of the documentation, which nobody has. Nothing is sent there: the system only says which way it would
/// take.
const OUTSIDE: (Ipv4Addr, u16) = (Ipv4Addr::new(192, 0, 2, 1), 9);
/// Our own VPN on a Mac (docs/adr/0032). This program goes past it.
const OWN_VPN: &str = "/Library/PrivilegedHelperTools/io.iogrid.vpn";
/// So long a program of macOS may take. Each of them needs some hundredths of a second.
const ANSWERS: Duration = Duration::from_secs(1);

/// The network in which this computer is.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Network {
    /// Its router, as `aa:bb:cc:dd:ee:ff`.
    Router(String),
    /// A phone gives it.
    Phone,
    /// Its router cannot be recognised, or there is none.
    Unknown,
}

/// What the computer knows about the place where it is.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Here {
    /// The network it is in.
    pub network: Network,
    /// It runs on its battery, or nobody knows whether it does.
    pub battery: bool,
}

/// How this computer finds that out. The tests have another one.
pub trait Senses: Send + Sync {
    /// The address from which it goes into the internet. When it changes, the network may be another one. Costs nothing.
    fn address(&self) -> Option<IpAddr>;
    /// Looks at the network and at the charger. Can take a second.
    fn look(&self) -> Here;
}

/// The computer itself.
pub struct System;

impl Senses for System {
    fn address(&self) -> Option<IpAddr> {
        let socket = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).ok()?;
        socket.connect(OUTSIDE).ok()?;
        socket.local_addr().ok().map(|a| a.ip())
    }

    fn look(&self) -> Here {
        let (battery, has_battery) = power();
        let router = match self.address() {
            Some(IpAddr::V4(address)) if !in_a_container() => router(address),
            _ => None,
        };
        let network = match router {
            Some((gateway, mac)) => network(gateway, mac, has_battery),
            None => Network::Unknown,
        };
        Here { network, battery }
    }
}

/// The router of a container is a bridge inside its own computer, and that is the same wherever somebody carries it.
pub(super) fn in_a_container() -> bool {
    #[cfg(target_os = "linux")]
    return crate::container::is_here();
    #[cfg(not(target_os = "linux"))]
    false
}

/// An iPhone gives 172.20.10.0/28 and an older Android 192.168.43.0/24. A newer one takes any network, and makes up the
/// hardware address of its end (the second bit says so). Some good routers do that as well, so it counts only for a
/// computer that somebody carries around.
fn network(gateway: Ipv4Addr, mac: [u8; 6], has_battery: bool) -> Network {
    let made_up = mac[0] & 2 != 0;
    match gateway.octets() {
        [172, 20, 10, 0..=15] | [192, 168, 43, _] => Network::Phone,
        _ if made_up && has_battery => Network::Phone,
        _ => Network::Router(mac.map(|byte| format!("{byte:02x}")).join(":")),
    }
}

/// The router behind the network card with this address, and its hardware address.
fn router(source: Ipv4Addr) -> Option<(Ipv4Addr, [u8; 6])> {
    #[cfg(windows)]
    {
        let _ = source;
        iogrid_platform_windows::router()
    }
    #[cfg(not(windows))]
    {
        let cards = if_addrs::get_if_addrs().ok()?;
        let card = cards.iter().find(|card| card.ip() == source)?;
        if cfg!(target_os = "macos") {
            on_a_mac(source, &card.name)
        } else {
            on_linux(&card.name)
        }
    }
}

#[cfg_attr(windows, allow(dead_code))]
fn on_linux(card: &str) -> Option<(Ipv4Addr, [u8; 6])> {
    // Another name for the same card, `eth0:1`.
    let card = card.split(':').next()?;
    let gateway = in_routes(&std::fs::read_to_string("/proc/net/route").ok()?, card)?;
    let known = || {
        in_neighbours(
            &std::fs::read_to_string("/proc/net/arp").ok()?,
            gateway,
            card,
        )
    };
    known()
        .or_else(|| {
            // Nobody has spoken to it for a while. A word to it, and the system asks who it is.
            let socket = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).ok()?;
            socket.send_to(&[0], (gateway, 9)).ok()?;
            (0..5).find_map(|_| {
                std::thread::sleep(Duration::from_millis(100));
                known()
            })
        })
        .map(|mac| (gateway, mac))
}

/// `/proc/net/route`: the router of this card that the system prefers. Addresses are written the wrong way round there.
fn in_routes(table: &str, card: &str) -> Option<Ipv4Addr> {
    let has_router = 2;
    let number = |text: &str| u32::from_str_radix(text, 16).ok();
    table
        .lines()
        .filter_map(|line| {
            let words: Vec<&str> = line.split_whitespace().collect();
            let [name, to, gateway, flags, _, _, metric, mask, ..] = words[..] else {
                return None;
            };
            let all = number(to)? == 0 && number(mask)? == 0 && number(flags)? & has_router != 0;
            let gateway = Ipv4Addr::from(number(gateway)?.swap_bytes());
            (name == card && all).then_some((metric.parse::<u32>().ok()?, gateway))
        })
        .min()
        .map(|(_, gateway)| gateway)
}

/// `/proc/net/arp`.
fn in_neighbours(table: &str, gateway: Ipv4Addr, card: &str) -> Option<[u8; 6]> {
    table.lines().find_map(|line| {
        let words: Vec<&str> = line.split_whitespace().collect();
        let [address, _, _, mac, _, name] = words[..] else {
            return None;
        };
        let is_it = address.parse() == Ok(gateway) && name == card;
        is_it.then(|| mac_in(mac)).flatten()
    })
}

#[cfg_attr(windows, allow(dead_code))]
fn on_a_mac(source: Ipv4Addr, card: &str) -> Option<(Ipv4Addr, [u8; 6])> {
    let routes = say("/usr/sbin/netstat", &["-rn", "-f", "inet"])?;
    let own_vpn =
        card.starts_with("utun") && source.octets()[..2] == [10, 66] && Path::new(OWN_VPN).exists();
    let gateway = in_netstat(&routes, (!own_vpn).then_some(card))?;
    let said = say("/usr/sbin/arp", &["-n", &gateway.to_string()])?;
    Some((gateway, in_arp(&said)?))
}

/// `netstat -rn -f inet`: the router of this card, or of the first real one.
fn in_netstat(table: &str, card: Option<&str>) -> Option<Ipv4Addr> {
    table.lines().find_map(|line| {
        let words: Vec<&str> = line.split_whitespace().collect();
        let ["default", gateway, _, name, ..] = words[..] else {
            return None;
        };
        let is_it = card.map_or(name.starts_with("en"), |card| name == card);
        is_it.then(|| gateway.parse().ok()).flatten()
    })
}

/// `arp -n`: `? (192.168.1.1) at a4:2b:b0:1:2:3 on en0 ifscope [ethernet]`.
fn in_arp(said: &str) -> Option<[u8; 6]> {
    let mut words = said.split_whitespace().skip_while(|word| *word != "at");
    mac_in(words.nth(1)?)
}

/// A Mac leaves out the zeros at the beginning of a part.
fn mac_in(text: &str) -> Option<[u8; 6]> {
    let parts: Option<Vec<u8>> = text
        .split(':')
        .map(|part| u8::from_str_radix(part, 16).ok())
        .collect();
    let mac: [u8; 6] = parts?.try_into().ok()?;
    // Nobody, or everybody.
    (mac != [0; 6] && mac[0] & 1 == 0).then_some(mac)
}

/// Whether this computer runs on its battery, and whether it has one.
fn power() -> (bool, bool) {
    #[cfg(windows)]
    {
        iogrid_platform_windows::power()
    }
    #[cfg(not(windows))]
    {
        if cfg!(target_os = "macos") {
            in_pmset(say("/usr/bin/pmset", &["-g", "ps"]).as_deref())
        } else {
            in_power_supply(Path::new("/sys/class/power_supply"))
        }
    }
}

/// `pmset -g ps`. Without an answer it is a laptop on its battery.
#[cfg_attr(windows, allow(dead_code))]
fn in_pmset(said: Option<&str>) -> (bool, bool) {
    let charger = said.is_some_and(|said| said.contains("'AC Power'"));
    (
        !charger,
        said.is_none_or(|said| said.contains("InternalBattery")),
    )
}

/// What Linux knows about batteries and chargers. The battery of a mouse is none of this computer.
#[cfg_attr(windows, allow(dead_code))]
fn in_power_supply(folder: &Path) -> (bool, bool) {
    let Ok(all) = std::fs::read_dir(folder) else {
        return (false, false);
    };
    let (mut has_battery, mut charger) = (false, false);
    for one in all.flatten() {
        let says = |what: &str| {
            let said = std::fs::read_to_string(one.path().join(what)).unwrap_or_default();
            said.trim().to_owned()
        };
        match says("type").as_str() {
            "Battery" if says("scope") != "Device" => {
                has_battery = true;
                charger |= matches!(
                    says("status").as_str(),
                    "Charging" | "Full" | "Not charging"
                );
            }
            "Battery" => {}
            _ => charger |= says("online").parse::<u32>().is_ok_and(|online| online > 0),
        }
    }
    (has_battery && !charger, has_battery)
}

/// What a program of macOS answers, when it does so soon.
#[cfg_attr(windows, allow(dead_code))]
fn say(program: &str, args: &[&str]) -> Option<String> {
    let mut command = Command::new(program);
    command.args(args).stdin(Stdio::null());
    let (code, said) = iogrid_update::tools::output_of(command, ANSWERS).ok()?;
    (code == Some(0)).then(|| String::from_utf8_lossy(&said).into_owned())
}

#[cfg(test)]
mod tests {
    use super::*;

    const MAC: [u8; 6] = [0xa4, 0x2b, 0xb0, 1, 2, 3];

    /// It starts itself once more, because the variable is for the whole program.
    #[test]
    #[cfg(target_os = "linux")]
    fn a_container_is_nobodys_home() {
        use iogrid_platform_linux::container::CONTAINER;
        if std::env::var_os(CONTAINER).is_some() {
            assert_eq!(System.look().network, Network::Unknown);
            let dir = tempfile::tempdir().unwrap();
            let why = crate::sharing::yes(dir.path(), &System).unwrap_err();
            assert!(why.contains("container"), "{why}");
            return;
        }
        let it = Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "sharing::at_home::tests::a_container_is_nobodys_home",
            ])
            .env(CONTAINER, "1")
            .output()
            .unwrap();
        let said = String::from_utf8_lossy(&it.stdout);
        assert!(it.status.success() && said.contains("1 passed"), "{said}");
    }

    #[test]
    fn linux_says_which_router_it_has() {
        let table = "\
Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT
wlan0\t00000000\t0102A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0
eth0\t00000000\tFE01A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0
eth0\t00000000\t0101A8C0\t0003\t0\t0\t50\t00000000\t0\t0\t0
eth0\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0
wg0\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0
";
        let router = |card| in_routes(table, card).map(|ip| ip.to_string());
        assert_eq!(router("eth0").as_deref(), Some("192.168.1.1"));
        assert_eq!(router("wlan0").as_deref(), Some("192.168.2.1"));
        assert_eq!(router("wg0"), None, "a tunnel has no router");
        assert_eq!(router("eth1"), None);

        let table = "\
IP address       HW type     Flags       HW address            Mask     Device
192.168.1.7      0x1         0x2         66:55:44:33:22:10     *        eth0
192.168.1.1      0x1         0x2         a4:2b:b0:01:02:03     *        eth0
192.168.1.2      0x1         0x0         00:00:00:00:00:00     *        eth0
";
        let mac = |last, card| in_neighbours(table, Ipv4Addr::new(192, 168, 1, last), card);
        assert_eq!(mac(1, "eth0"), Some(MAC));
        assert_eq!(mac(1, "wlan0"), None);
        assert_eq!(mac(2, "eth0"), None, "nobody has answered");
    }

    #[test]
    fn a_mac_says_which_router_it_has() {
        let table = "\
Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            link#22            UCSg                utun4
default            192.168.1.1        UGScIg                en0
default            10.0.0.1           UGScIg                en5
127                127.0.0.1          UCS                   lo0
192.168.1          link#14            UCS                   en0      !
";
        let first = Some(Ipv4Addr::new(192, 168, 1, 1));
        assert_eq!(in_netstat(table, Some("en0")), first);
        assert_eq!(in_netstat(table, None), first);
        assert_eq!(
            in_netstat(table, Some("utun4")),
            None,
            "the VPN of somebody else"
        );
        let arp = "? (192.168.1.1) at a4:2b:b0:1:2:3 on en0 ifscope [ethernet]\n";
        assert_eq!(in_arp(arp), Some(MAC));
        assert_eq!(
            in_arp("? (192.168.1.1) at (incomplete) on en0 ifscope [ethernet]\n"),
            None
        );
        assert_eq!(in_arp("192.168.1.1 (192.168.1.1) -- no entry\n"), None);
    }

    #[cfg(unix)]
    #[test]
    fn a_program_that_hangs_says_nothing() {
        assert_eq!(say("/bin/echo", &["a word"]).as_deref(), Some("a word\n"));
        assert_eq!(say("/bin/ls", &["/nowhere"]), None);
        let began = std::time::Instant::now();
        assert_eq!(say("/bin/sleep", &["9"]), None);
        assert!(began.elapsed() < Duration::from_secs(3));
    }

    #[test]
    fn the_network_of_a_phone_is_no_home() {
        let home = Network::Router("a4:2b:b0:01:02:03".into());
        let at =
            |a, b, c, d, mac, has_battery| network(Ipv4Addr::new(a, b, c, d), mac, has_battery);
        for has_battery in [false, true] {
            assert_eq!(at(192, 168, 1, 1, MAC, has_battery), home);
            assert_eq!(at(172, 20, 10, 1, MAC, has_battery), Network::Phone);
            assert_eq!(at(192, 168, 43, 1, MAC, has_battery), Network::Phone);
        }
        let made_up = [0xa6, 0x2b, 0xb0, 1, 2, 3];
        assert_eq!(at(192, 168, 97, 1, made_up, true), Network::Phone);
        assert!(matches!(
            at(192, 168, 97, 1, made_up, false),
            Network::Router(_)
        ));
    }

    #[test]
    fn a_mac_says_whether_it_has_its_charger() {
        let laptop = "Now drawing from 'AC Power'\n -InternalBattery-0 (id=4522083)\t80%; AC attached; not charging present: true\n";
        assert_eq!(in_pmset(Some(laptop)), (false, true));
        assert_eq!(
            in_pmset(Some(&laptop.replace("AC Power", "Battery Power"))),
            (true, true)
        );
        assert_eq!(
            in_pmset(Some("Now drawing from 'AC Power'\n")),
            (false, false)
        );
        assert_eq!(in_pmset(None), (true, true), "nobody knows");
    }

    #[test]
    fn linux_says_whether_it_has_its_charger() {
        let dir = tempfile::tempdir().unwrap();
        let folder = dir.path();
        let set = |one: &str, what: &[(&str, &str)]| {
            std::fs::create_dir_all(folder.join(one)).unwrap();
            for (name, says) in what {
                std::fs::write(folder.join(one).join(name), format!("{says}\n")).unwrap();
            }
        };
        assert_eq!(in_power_supply(&folder.join("none")), (false, false));
        assert_eq!(in_power_supply(folder), (false, false), "a big computer");
        set(
            "mouse",
            &[
                ("type", "Battery"),
                ("scope", "Device"),
                ("status", "Discharging"),
            ],
        );
        assert_eq!(in_power_supply(folder), (false, false));
        set("BAT0", &[("type", "Battery"), ("status", "Discharging")]);
        assert_eq!(in_power_supply(folder), (true, true));
        set("AC", &[("type", "Mains"), ("online", "0")]);
        assert_eq!(in_power_supply(folder), (true, true));
        set("AC", &[("online", "1")]);
        assert_eq!(in_power_supply(folder), (false, true));
        set("AC", &[("online", "0")]);
        set("BAT0", &[("status", "Charging")]);
        assert_eq!(
            in_power_supply(folder),
            (false, true),
            "by USB, which not every laptop names"
        );
    }
}
