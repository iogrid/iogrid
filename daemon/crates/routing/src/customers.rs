//! Which customer has which address on the tunnel device.
//!
//! A customer is his WireGuard key: the tunnel has proved it for every packet.
//! The sender address inside a packet proves nothing, the customer writes it.
//! So the table is by key: a packet gets the address of the key it came from
//! before the kernel sees it, and an answer goes to the key that has the
//! address it comes back to. No customer can send under the address of
//! another, or receive what is meant for it.
//!
//! - **One address, one key.** It is the address vpn-svc gave the session, or
//!   one derived from the key when vpn-svc gave none or another key has had
//!   that one.
//! - **The sender is replaced, not refused.** Released CLIs all use 10.66.0.2,
//!   and the iOS app may keep the address of an earlier session. The answers
//!   get the address back that the device uses.
//! - **After a session has ended its address stays reserved for the key** and
//!   goes to another one only when no unused address is left. The kernel
//!   forwards late answers to connections of the ended session for minutes,
//!   and they must not reach the next customer.

use std::collections::HashMap;
use std::net::Ipv4Addr;
use std::sync::atomic::{AtomicU32, Ordering};

/// Where an IPv4 header has its sender and its destination.
const SENDER: usize = 12;
const DESTINATION: usize = 16;

struct Customer {
    key: String,
    /// The address the device itself uses, as of its last packet.
    device: AtomicU32,
    /// `None` while the session lives; then how many had ended before it.
    ended: Option<u64>,
}

/// The table. One per tunnel device.
pub(crate) struct Customers {
    /// This machine's address in the tunnel network, and its prefix length.
    tunnel: (Ipv4Addr, u8),
    addresses: HashMap<String, Ipv4Addr>,
    customers: HashMap<Ipv4Addr, Customer>,
    ended: u64,
}

impl Customers {
    pub(crate) fn new(tunnel: (Ipv4Addr, u8)) -> Self {
        Self {
            tunnel,
            addresses: HashMap::new(),
            customers: HashMap::new(),
            ended: 0,
        }
    }

    /// The session of `key` lives. `given` is the address vpn-svc gave it. A
    /// key that is known keeps its address. `None`: every address is taken.
    pub(crate) fn add(&mut self, key: &str, given: Option<Ipv4Addr>) -> Option<Ipv4Addr> {
        if let Some(address) = self.addresses.get(key) {
            self.customers.get_mut(address)?.ended = None;
            return Some(*address);
        }
        let address = self.unused(key, given).or_else(|| self.longest_ended())?;
        let customer = Customer {
            key: key.to_owned(),
            device: AtomicU32::new(address.into()),
            ended: None,
        };
        if let Some(former) = self.customers.insert(address, customer) {
            self.addresses.remove(&former.key);
        }
        self.addresses.insert(key.to_owned(), address);
        Some(address)
    }

    /// The session of `key` has ended: nothing goes out or comes in for it.
    pub(crate) fn end(&mut self, key: &str) {
        let address = self.addresses.get(key);
        if let Some(customer) = address.and_then(|a| self.customers.get_mut(a)) {
            customer.ended = Some(self.ended);
            self.ended += 1;
        }
    }

    /// Give a packet from `key` the address of `key` as its sender. `false`:
    /// no live session, drop it. The packet has passed
    /// [`crate::EgressGuard::check_outgoing`].
    pub(crate) fn outgoing(&self, key: &str, packet: &mut [u8]) -> bool {
        let Some(address) = self.addresses.get(key) else {
            return false;
        };
        let Some(customer) = self.live(address) else {
            return false;
        };
        let device = put_address(packet, SENDER, *address);
        customer.device.store(device.into(), Ordering::Relaxed);
        true
    }

    /// The key an answer is for, and the answer under the address the device
    /// uses. The packet has passed [`crate::EgressGuard::check_incoming`].
    pub(crate) fn incoming(&self, packet: &mut [u8]) -> Option<String> {
        let customer = self.live(&address_at(packet, DESTINATION))?;
        let device = customer.device.load(Ordering::Relaxed);
        put_address(packet, DESTINATION, device.into());
        Some(customer.key.clone())
    }

    fn live(&self, address: &Ipv4Addr) -> Option<&Customer> {
        self.customers.get(address).filter(|c| c.ended.is_none())
    }

    /// `given`, or else one derived from the key, so that a customer without
    /// a given one has the same after a restart of this program. Never one
    /// that another key has had.
    fn unused(&self, key: &str, given: Option<Ipv4Addr>) -> Option<Ipv4Addr> {
        let (ours, len) = self.tunnel;
        let size = 1u32 << (32 - len);
        let first = u32::from(ours) & !(size - 1);
        let start = key
            .bytes()
            .fold(0u32, |sum, b| sum.wrapping_mul(31).wrapping_add(b.into()));
        let derived = (0..size).map(|i| Ipv4Addr::from(first + start.wrapping_add(i) % size));
        given.into_iter().chain(derived).find(|address| {
            // Not outside, the network, the broadcast address or ours.
            let usable = (first + 1..first + size - 1).contains(&u32::from(*address));
            usable && *address != ours && !self.customers.contains_key(address)
        })
    }

    fn longest_ended(&self) -> Option<Ipv4Addr> {
        let ended = |(address, c): (&Ipv4Addr, &Customer)| Some((c.ended?, *address));
        let first = self.customers.iter().filter_map(ended).min();
        first.map(|(_, address)| address)
    }
}

/// `10.66.0.1/16` as address and prefix length.
pub(crate) fn parse_cidr(cidr: &str) -> Option<(Ipv4Addr, u8)> {
    let (address, len) = cidr.split_once('/')?;
    let len = len.parse().ok().filter(|len| (1..=30).contains(len))?;
    Some((address.parse().ok()?, len))
}

/// Put `new` into an IPv4 packet without options as its [`SENDER`] or
/// [`DESTINATION`], with everything that depends on it. Returns the former one.
fn put_address(packet: &mut [u8], at: usize, new: Ipv4Addr) -> Ipv4Addr {
    const ICMP: u8 = 1;
    const TCP: u8 = 6;
    const UDP: u8 = 17;
    let old = address_at(packet, at);
    if old == new {
        return old;
    }
    put_in_header(packet, at, new);
    let first_fragment = packet[6] & 0x1f == 0 && packet[7] == 0;
    if !first_fragment {
        return old; // no transport header in this one
    }
    match packet[9] {
        TCP => update_checksum(packet, 20 + 16, old, new),
        // 0 stands for "no checksum".
        UDP if packet.get(26..28) != Some(&[0, 0][..]) => {
            update_checksum(packet, 20 + 6, old, new);
            if let Some(sum @ [0, 0]) = packet.get_mut(26..28) {
                sum.fill(0xff);
            }
        }
        // An error carries the header of the packet it is about. That one
        // went the other way. The ICMP checksum stays right, because the
        // change of the address and that of the header checksum cancel out.
        ICMP if matches!(packet.get(20), Some(3 | 4 | 5 | 11 | 12)) => {
            let opposite = SENDER + DESTINATION - at;
            if let Some(about) = packet.get_mut(28..).filter(|about| about.len() >= 20) {
                if about[0] >> 4 == 4 && address_at(about, opposite) == old {
                    put_in_header(about, opposite, new);
                }
            }
        }
        _ => {}
    }
    old
}

fn address_at(header: &[u8], at: usize) -> Ipv4Addr {
    Ipv4Addr::new(header[at], header[at + 1], header[at + 2], header[at + 3])
}

fn put_in_header(header: &mut [u8], at: usize, new: Ipv4Addr) {
    let old = address_at(header, at);
    header[at..at + 4].copy_from_slice(&new.octets());
    update_checksum(header, 10, old, new);
}

/// The checksum at `at` after `old` became `new` in what it covers (RFC 1624).
fn update_checksum(packet: &mut [u8], at: usize, old: Ipv4Addr, new: Ipv4Addr) {
    let Some(field) = packet.get_mut(at..at + 2) else {
        return;
    };
    let words = |a: Ipv4Addr| {
        let [a, b, c, d] = a.octets();
        [u16::from_be_bytes([a, b]), u16::from_be_bytes([c, d])]
    };
    let mut sum = u32::from(!u16::from_be_bytes([field[0], field[1]]));
    sum += words(old).map(|w| u32::from(!w)).iter().sum::<u32>();
    sum += words(new).map(u32::from).iter().sum::<u32>();
    while sum > 0xffff {
        sum = (sum & 0xffff) + (sum >> 16);
    }
    field.copy_from_slice(&(!(sum as u16)).to_be_bytes());
}

#[cfg(test)]
mod tests {
    use super::*;

    const A: Ipv4Addr = Ipv4Addr::new(10, 66, 42, 3);
    const CLI: Ipv4Addr = Ipv4Addr::new(10, 66, 0, 2);
    const WEB: Ipv4Addr = Ipv4Addr::new(1, 1, 1, 1);
    const ICMP: u8 = 1;
    const TCP: u8 = 6;
    const UDP: u8 = 17;

    fn customers() -> Customers {
        Customers::new(parse_cidr(crate::PROVIDER_INNER_CIDR).unwrap())
    }

    fn sum(parts: &[&[u8]]) -> u16 {
        let mut sum = 0u32;
        for part in parts {
            for word in part.chunks(2) {
                sum += u32::from(word[0]) << 8 | u32::from(*word.get(1).unwrap_or(&0));
            }
        }
        while sum > 0xffff {
            sum = (sum & 0xffff) + (sum >> 16);
        }
        !(sum as u16)
    }

    fn pseudo_header(packet: &[u8]) -> Vec<u8> {
        let mut pseudo = packet[12..20].to_vec();
        pseudo.extend([0, packet[9]]);
        pseudo.extend(((packet.len() - 20) as u16).to_be_bytes());
        pseudo
    }

    /// An IPv4 packet with every checksum computed from scratch.
    fn packet(from: Ipv4Addr, to: Ipv4Addr, protocol: u8, body: &[u8]) -> Vec<u8> {
        let mut p = vec![0x45, 0, 0, 0, 0x12, 0x34, 0x40, 0, 64, protocol, 0, 0];
        p.extend(from.octets());
        p.extend(to.octets());
        p.extend(body);
        let len = (p.len() as u16).to_be_bytes();
        p[2..4].copy_from_slice(&len);
        let header = sum(&[&p[..20]]);
        p[10..12].copy_from_slice(&header.to_be_bytes());
        let (at, pseudo) = match protocol {
            TCP => (36, pseudo_header(&p)),
            UDP => (26, pseudo_header(&p)),
            ICMP => (22, vec![]),
            _ => return p,
        };
        p[at..at + 2].fill(0);
        let body = sum(&[&pseudo, &p[20..]]);
        p[at..at + 2].copy_from_slice(&body.to_be_bytes());
        p
    }

    fn tcp(from: Ipv4Addr, to: Ipv4Addr) -> Vec<u8> {
        packet(
            from,
            to,
            TCP,
            b"\x9c\x40\x01\xbbsequack.\x50\x18\x10\0..\0\0hello",
        )
    }

    #[test]
    fn an_address_belongs_to_one_key() {
        let mut c = customers();
        assert_eq!(c.add("first", Some(A)), Some(A));
        let second = c.add("second", Some(A)).unwrap();
        assert_ne!(second, A);
        // Asked again, both keep theirs.
        assert_eq!(c.add("second", Some(A)), Some(second));
        assert_eq!(c.add("first", Some(CLI)), Some(A));
    }

    #[test]
    fn what_vpn_svc_gives_is_used_only_when_a_customer_can_have_it() {
        for bad in [
            "10.66.0.0",
            "10.66.0.1",
            "10.66.255.255",
            "10.67.0.5",
            "192.168.1.1",
        ] {
            let bad: Ipv4Addr = bad.parse().unwrap();
            let got = customers().add("key", Some(bad)).unwrap();
            assert_ne!(got, bad);
            assert_eq!(got.octets()[..2], [10, 66]);
        }
    }

    #[test]
    fn a_customer_without_a_given_address_has_the_same_after_a_restart() {
        assert_eq!(customers().add("key", None), customers().add("key", None));
        assert_ne!(customers().add("key", None), customers().add("yek", None));
    }

    /// Both use the CLI's address; the kernel sees two, and each gets his own
    /// answer.
    #[test]
    fn two_devices_with_the_same_address_are_kept_apart() {
        let mut c = customers();
        let addresses = [
            c.add("first", None).unwrap(),
            c.add("second", None).unwrap(),
        ];
        assert_ne!(addresses[0], addresses[1]);
        for (key, address) in ["first", "second"].into_iter().zip(addresses) {
            let mut p = tcp(CLI, WEB);
            assert!(c.outgoing(key, &mut p));
            assert_eq!(p, tcp(address, WEB));
        }
        for (key, address) in ["first", "second"].into_iter().zip(addresses) {
            let mut p = tcp(WEB, address);
            assert_eq!(c.incoming(&mut p).as_deref(), Some(key));
            assert_eq!(p, tcp(WEB, CLI));
        }
    }

    #[test]
    fn a_borrowed_sender_address_brings_nothing() {
        let mut c = customers();
        c.add("victim", Some(A));
        let own = c.add("thief", None).unwrap();
        assert!(c.outgoing("victim", &mut tcp(A, WEB)));
        let mut p = tcp(A, WEB);
        assert!(c.outgoing("thief", &mut p));
        assert_eq!(p, tcp(own, WEB));
        assert_eq!(c.incoming(&mut tcp(WEB, A)).as_deref(), Some("victim"));
    }

    #[test]
    fn an_ended_session_sends_and_receives_nothing_and_leaves_nothing_behind() {
        let mut c = customers();
        c.add("old", Some(A));
        c.end("old");
        assert!(!c.outgoing("old", &mut tcp(A, WEB)));
        assert!(!c.outgoing("never seen", &mut tcp(A, WEB)));
        assert_eq!(c.incoming(&mut tcp(WEB, A)), None);
        // vpn-svc gives the address to the next one at once.
        assert_ne!(c.add("new", Some(A)), Some(A));
        assert_eq!(c.incoming(&mut tcp(WEB, A)), None);
        // The device comes back.
        assert_eq!(c.add("old", None), Some(A));
        assert!(c.outgoing("old", &mut tcp(A, WEB)));
    }

    /// A network with room for five customers.
    #[test]
    fn an_address_is_reused_only_when_none_is_unused_the_oldest_first() {
        let mut c = Customers::new(parse_cidr("10.66.0.1/29").unwrap());
        let keys = ["a", "b", "c", "d", "e"];
        let had = keys.map(|key| c.add(key, None).unwrap());
        assert_eq!(c.add("f", None), None, "all are in use");
        c.end("d");
        c.end("b");
        assert_eq!(c.add("f", Some(had[1])), Some(had[3]));
        assert_eq!(c.add("g", None), Some(had[1]));
        assert_eq!(c.add("h", None), None);
        assert!(!c.outgoing("d", &mut tcp(CLI, WEB)));
        assert_eq!(c.incoming(&mut tcp(WEB, had[3])).as_deref(), Some("f"));
    }

    /// Out and back again, for each protocol: the same as if the packet had
    /// been built with the other address.
    #[test]
    fn every_checksum_is_right() {
        let udp = b"\x9c\x40\x01\xbb\0\x0d\0\0hello";
        let echo = b"\x08\0\0\0\x12\x34\0\x01ping";
        let gre = b"\0\0\x08\0data";
        for (protocol, body) in [
            (TCP, &tcp(CLI, WEB)[20..]),
            (UDP, udp),
            (ICMP, echo),
            (47, gre),
        ] {
            for last in 0..=255 {
                let mut c = customers();
                let given = Ipv4Addr::new(10, 66, last, 77);
                assert_eq!(c.add("key", Some(given)), Some(given));
                let mut p = packet(CLI, WEB, protocol, body);
                assert!(c.outgoing("key", &mut p));
                assert_eq!(p, packet(given, WEB, protocol, body), "{protocol} {given}");
                let mut p = packet(WEB, given, protocol, body);
                assert!(c.incoming(&mut p).is_some());
                assert_eq!(p, packet(WEB, CLI, protocol, body), "{protocol} {given}");
            }
        }
    }

    #[test]
    fn a_udp_checksum_never_becomes_none_and_none_stays_none() {
        // Find a packet whose checksum comes out as 0 under the new address.
        let zero = (0..=u16::MAX).find_map(|x| {
            let mut body = b"\x9c\x40\x01\xbb\0\x0a\0\0..".to_vec();
            body[8..].copy_from_slice(&x.to_be_bytes());
            let p = packet(A, WEB, UDP, &body);
            (p[26..28] == [0, 0]).then_some(body)
        });
        let mut p = packet(CLI, WEB, UDP, &zero.unwrap());
        put_address(&mut p, SENDER, A);
        assert_eq!(p[26..28], [0xff, 0xff]);
        let mut p = packet(CLI, WEB, UDP, b"\x9c\x40\x01\xbb\0\x0a\0\0..");
        p[26..28].fill(0);
        put_address(&mut p, SENDER, A);
        assert_eq!(p[26..28], [0, 0]);
    }

    /// "Fragmentation needed" and the like quote the packet they are about.
    #[test]
    fn an_icmp_error_quotes_the_address_the_device_knows() {
        for kind in [3, 4, 5, 11, 12] {
            let error = |from, to, about: &[u8]| {
                let body = [&[kind, 4, 0, 0, 0, 0, 5, 0], &about[..28]].concat();
                packet(from, to, ICMP, &body)
            };
            let mut c = customers();
            c.add("key", Some(A));
            assert!(c.outgoing("key", &mut tcp(CLI, WEB)));
            let quote = |mut p: Vec<u8>| {
                // The transport part of a quote is not touched.
                p[28 + 20..].fill(0);
                p[22..24].fill(0);
                p
            };
            let mut p = error(WEB, A, &tcp(A, WEB));
            assert!(c.incoming(&mut p).is_some());
            assert_eq!(sum(&[&p[20..]]), 0, "ICMP checksum");
            assert_eq!(quote(p), quote(error(WEB, CLI, &tcp(CLI, WEB))));
            let mut p = error(CLI, WEB, &tcp(WEB, CLI));
            assert!(c.outgoing("key", &mut p));
            assert_eq!(sum(&[&p[20..]]), 0, "ICMP checksum");
            assert_eq!(quote(p), quote(error(A, WEB, &tcp(WEB, A))));
        }
    }

    #[test]
    fn a_later_fragment_has_no_checksum_to_change() {
        let body = [0xaa; 40];
        for protocol in [TCP, UDP, ICMP] {
            let mut p = packet(CLI, WEB, 47, &body);
            p[6..10].copy_from_slice(&[0, 0xb9, 64, protocol]);
            put_address(&mut p, SENDER, A);
            assert_eq!(p[20..], body);
        }
    }

    #[test]
    fn a_packet_cut_short_does_no_harm() {
        for protocol in [ICMP, TCP, UDP] {
            let body = [3; 40];
            for len in 20..60 {
                let mut p = packet(CLI, WEB, protocol, &body)[..len].to_vec();
                put_address(&mut p, SENDER, A);
                assert_eq!(address_at(&p, SENDER), A);
                assert_eq!(sum(&[&p[..20]]), 0);
            }
        }
    }
}
