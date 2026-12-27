//! The addresses of this computer that somebody else could use.

use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, UdpSocket};

/// The most that are told. A computer with more has networks that lead nowhere.
const MOST: usize = 6;

/// Networks inside one computer, of containers and of virtual machines.
const LEAD_NOWHERE: [&str; 12] = [
    "docker",
    "br-",
    "veth",
    "virbr",
    "vmnet",
    "vEthernet",
    "cni",
    "flannel",
    "cali",
    "podman",
    "bridge",
    "utun",
];

pub(crate) fn of_this_computer(v4: bool) -> Vec<IpAddr> {
    if !v4 {
        // Of the addresses of IPv6 the one that the system itself would take: it is reachable, and it changes
        // from time to time where the owner's system wants that (RFC 8981).
        return outgoing6().into_iter().map(IpAddr::V6).collect();
    }
    let mut all: Vec<IpAddr> = if_addrs::get_if_addrs()
        .unwrap_or_default()
        .into_iter()
        .filter(|i| !LEAD_NOWHERE.iter().any(|begin| i.name.starts_with(begin)))
        .map(|i| i.ip())
        .filter(|ip| matches!(ip, IpAddr::V4(ip) if is_usable4(ip)))
        .collect();
    all.sort_unstable();
    all.dedup();
    all.truncate(MOST);
    all
}

fn is_usable4(ip: &Ipv4Addr) -> bool {
    !(ip.is_loopback()
        || ip.is_link_local()
        || ip.is_unspecified()
        || ip.is_multicast()
        || ip.is_broadcast())
}

/// Asks the system which address it would take for the internet. Nothing is sent.
fn outgoing6() -> Option<Ipv6Addr> {
    let socket = UdpSocket::bind((Ipv6Addr::UNSPECIFIED, 0)).ok()?;
    // Any address outside does. This one is nobody's (RFC 3849), and takes the way that all others take.
    let outside = Ipv6Addr::new(0x2001, 0xdb8, 0, 0, 0, 0, 0, 1);
    socket.connect((outside, 53)).ok()?;
    match socket.local_addr().ok()? {
        SocketAddr::V6(a) if is_global6(a.ip()) => Some(*a.ip()),
        _ => None,
    }
}

/// 2000::/3 is all that is given out (RFC 4291, 2.4).
fn is_global6(ip: &Ipv6Addr) -> bool {
    ip.segments()[0] & 0xe000 == 0x2000
}

/// Whether a check may go there because the other end has named it. An address in a home is only named to
/// somebody whom the internet sees behind the same router; that the service has checked.
pub(crate) fn may_be_asked(a: &SocketAddr) -> bool {
    a.port() != 0
        && match a.ip() {
            IpAddr::V4(ip) => is_usable4(&ip),
            IpAddr::V6(ip) => {
                is_global6(&ip) || (ip.is_unique_local() && !crate::socket::is_made_up(a))
            }
        }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_addresses_that_somebody_can_have() {
        for good in [
            "192.0.2.1:9",
            "10.0.0.7:9",
            "[2001:db8::1]:9",
            "[fd00::1]:9",
        ] {
            assert!(may_be_asked(&good.parse().unwrap()), "{good}");
        }
        for bad in [
            "192.0.2.1:0",
            "127.0.0.1:9",
            "0.0.0.0:9",
            "224.0.0.1:9",
            "255.255.255.255:9",
            "169.254.169.254:80",
            "[::1]:9",
            "[fe80::1]:9",
            "[ff02::1]:9",
            "[::ffff:127.0.0.1]:9",
            "[fd69:6f67:7269:6400::1]:1",
        ] {
            assert!(!may_be_asked(&bad.parse().unwrap()), "{bad}");
        }
    }
}
