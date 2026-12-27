//! The packets inside of the tunnel: IPv4 with TCP, UDP and a little ICMP (RFC 791, 792, 768, 9293).

use std::net::{Ipv4Addr, SocketAddrV4};

use crate::tcp::{Ranges, Segment, SYN};

/// This end of the tunnel, and the resolver for names. The addresses are of the block for tests of networks (RFC 2544),
/// which no home, hotel or mobile network has; each device has the same one, since it never sees another device.
pub const HOME: Ipv4Addr = Ipv4Addr::new(198, 18, 111, 1);
/// The device's end.
pub const DEVICE: Ipv4Addr = Ipv4Addr::new(198, 18, 111, 2);
/// How large a packet in the tunnel may be. With WireGuard, UDP and IPv6 around it it has 1360 bytes, which goes
/// through mobile networks and lines with PPPoE as well.
pub const MTU: usize = 1280;

pub const ICMP: u8 = 1;
pub const TCP: u8 = 6;
pub const UDP: u8 = 17;

const IP: usize = 20;

#[derive(Debug, Clone, Copy)]
pub struct Ip<'a> {
    pub protocol: u8,
    pub from: Ipv4Addr,
    pub to: Ipv4Addr,
    pub body: &'a [u8],
}

fn two(b: &[u8], at: usize) -> u16 {
    u16::from_be_bytes([b[at], b[at + 1]])
}

fn four(b: &[u8], at: usize) -> u32 {
    u32::from_be_bytes([b[at], b[at + 1], b[at + 2], b[at + 3]])
}

fn address(b: &[u8], at: usize) -> Ipv4Addr {
    Ipv4Addr::from(four(b, at))
}

/// A whole IPv4 packet without options. Fragments are none: a device cuts nothing below [`MTU`].
pub fn read(packet: &[u8]) -> Option<Ip<'_>> {
    if packet.len() < IP || packet[0] != 0x45 || two(packet, 6) & 0x3fff != 0 {
        return None;
    }
    let body = packet.get(IP..usize::from(two(packet, 2)))?;
    Some(Ip {
        protocol: packet[9],
        from: address(packet, 12),
        to: address(packet, 16),
        body,
    })
}

/// The two ports, the header and the data.
pub fn read_tcp(body: &[u8]) -> Option<(u16, u16, Segment, &[u8])> {
    if body.len() < 20 {
        return None;
    }
    let data = usize::from(body[12] >> 4) * 4;
    if data < 20 || data > body.len() {
        return None;
    }
    let mut s = Segment {
        seq: four(body, 4),
        ack: four(body, 8),
        flags: body[13],
        window: two(body, 14),
        ..Default::default()
    };
    let mut rest = &body[20..data];
    while let [kind, after @ ..] = rest {
        match kind {
            0 => break,
            1 => {
                rest = after;
                continue;
            }
            _ => {}
        }
        let length = usize::from(*after.first()?);
        if length < 2 || length > rest.len() {
            return None;
        }
        let value = &rest[2..length];
        match (kind, value.len()) {
            (2, 2) if s.has(SYN) => s.mss = Some(two(value, 0)),
            (3, 1) if s.has(SYN) => s.scale = Some(value[0]),
            (4, 0) if s.has(SYN) => s.sack_ok = true,
            (5, _) => {
                for (to, pair) in s.sacks.iter_mut().zip(value.chunks_exact(8)) {
                    *to = (four(pair, 0), four(pair, 4));
                    s.sack_count += 1;
                }
            }
            _ => {}
        }
        rest = &rest[length..];
    }
    Some((two(body, 0), two(body, 2), s, &body[data..]))
}

/// The two ports and the data.
pub fn read_udp(body: &[u8]) -> Option<(u16, u16, &[u8])> {
    if body.len() < 8 {
        return None;
    }
    let data = body.get(8..usize::from(two(body, 4)))?;
    Some((two(body, 0), two(body, 2), data))
}

/// The sum of RFC 1071, not folded yet. Eight bytes at a time, which is most of the work for a large packet.
fn sum(mut start: u64, b: &[u8]) -> u64 {
    let mut chunks = b.chunks_exact(8);
    for c in &mut chunks {
        let (more, carry) = start.overflowing_add(u64::from_be_bytes([
            c[0], c[1], c[2], c[3], c[4], c[5], c[6], c[7],
        ]));
        start = more + u64::from(carry);
    }
    let mut last = [0; 8];
    let rest = chunks.remainder();
    last[..rest.len()].copy_from_slice(rest);
    let (more, carry) = start.overflowing_add(u64::from_be_bytes(last));
    more + u64::from(carry)
}

fn fold(mut s: u64) -> u16 {
    s = (s >> 32) + (s & 0xffff_ffff);
    s = (s >> 16) + (s & 0xffff);
    s = (s >> 16) + (s & 0xffff);
    s = (s >> 16) + (s & 0xffff);
    s = (s >> 16) + (s & 0xffff);
    !(s as u16)
}

fn sum_with_addresses(from: Ipv4Addr, to: Ipv4Addr, protocol: u8, body: &[u8]) -> u16 {
    let head = u64::from(u32::from(from))
        + u64::from(u32::from(to))
        + u64::from(protocol)
        + body.len() as u64;
    fold(sum(head, body))
}

fn head(
    out: &mut [u8],
    total: usize,
    id: u16,
    cut: u16,
    protocol: u8,
    from: Ipv4Addr,
    to: Ipv4Addr,
) {
    out[0] = 0x45;
    out[1] = 0;
    out[2..4].copy_from_slice(&(total as u16).to_be_bytes());
    out[4..6].copy_from_slice(&id.to_be_bytes());
    out[6..8].copy_from_slice(&cut.to_be_bytes());
    out[8] = 64;
    out[9] = protocol;
    out[10..12].fill(0);
    out[12..16].copy_from_slice(&from.octets());
    out[16..20].copy_from_slice(&to.octets());
    let s = fold(sum(0, &out[..IP]));
    out[10..12].copy_from_slice(&s.to_be_bytes());
}

const WHOLE: u16 = 0x4000;

/// Writes a segment and says how long the packet is.
pub fn write_tcp(
    out: &mut [u8],
    from: SocketAddrV4,
    to: SocketAddrV4,
    s: &Segment,
    data: (&[u8], &[u8]),
) -> usize {
    let tcp = IP + 20;
    let mut at = tcp;
    let mut option = |bytes: &[u8]| {
        out[at..at + bytes.len()].copy_from_slice(bytes);
        at += bytes.len();
    };
    if let Some(mss) = s.mss {
        let [a, b] = mss.to_be_bytes();
        option(&[2, 4, a, b]);
    }
    if let Some(scale) = s.scale {
        option(&[1, 3, 3, scale]);
    }
    if s.sack_ok {
        option(&[1, 1, 4, 2]);
    }
    if s.sack_count > 0 {
        option(&[1, 1, 5, 2 + 8 * s.sack_count as u8]);
        let sacks: &Ranges = &s.sacks;
        for (a, b) in &sacks[..s.sack_count] {
            option(&a.to_be_bytes());
            option(&b.to_be_bytes());
        }
    }
    let start = at;
    // A packet of the full size has no room for the ranges: then it goes with less data, never larger.
    out[start..start + data.0.len()].copy_from_slice(data.0);
    let middle = start + data.0.len();
    out[middle..middle + data.1.len()].copy_from_slice(data.1);
    let total = middle + data.1.len();
    let h = &mut out[IP..tcp];
    h[0..2].copy_from_slice(&from.port().to_be_bytes());
    h[2..4].copy_from_slice(&to.port().to_be_bytes());
    h[4..8].copy_from_slice(&s.seq.to_be_bytes());
    h[8..12].copy_from_slice(&s.ack.to_be_bytes());
    h[12] = (((start - IP) / 4) as u8) << 4;
    h[13] = s.flags;
    h[14..16].copy_from_slice(&s.window.to_be_bytes());
    h[16..20].fill(0);
    let check = sum_with_addresses(*from.ip(), *to.ip(), TCP, &out[IP..total]);
    out[IP + 16..IP + 18].copy_from_slice(&check.to_be_bytes());
    head(out, total, 0, WHOLE, TCP, *from.ip(), *to.ip());
    total
}

/// Writes a datagram, in as many packets as it takes, and hands each one to `packet`.
pub fn write_udp(
    out: &mut [u8],
    from: SocketAddrV4,
    to: SocketAddrV4,
    id: u16,
    data: &[u8],
    mut packet: impl FnMut(&[u8]),
) {
    let length = 8 + data.len();
    let mut h = [0; 8];
    h[0..2].copy_from_slice(&from.port().to_be_bytes());
    h[2..4].copy_from_slice(&to.port().to_be_bytes());
    h[4..6].copy_from_slice(&(length as u16).to_be_bytes());
    let addresses = u64::from(u32::from(*from.ip()))
        + u64::from(u32::from(*to.ip()))
        + u64::from(UDP)
        + length as u64;
    let check = match fold(sum(sum(addresses, &h), data)) {
        0 => 0xffff, // 0 says that there is none
        s => s,
    };
    h[6..8].copy_from_slice(&check.to_be_bytes());
    if IP + length <= MTU {
        out[IP..IP + 8].copy_from_slice(&h);
        out[IP + 8..IP + length].copy_from_slice(data);
        head(out, IP + length, id, WHOLE, UDP, *from.ip(), *to.ip());
        packet(&out[..IP + length]);
        return;
    }
    // Pieces of a multiple of eight bytes; all but the last one say that more comes.
    const PIECE: usize = (MTU - IP) & !7;
    let mut at = 0;
    while at < length {
        let end = length.min(at + PIECE);
        let body = &mut out[IP..IP + end - at];
        if at == 0 {
            body[..8].copy_from_slice(&h);
            body[8..].copy_from_slice(&data[..end - 8]);
        } else {
            body.copy_from_slice(&data[at - 8..end - 8]);
        }
        let more = if end < length { 0x2000 } else { 0 };
        let total = IP + end - at;
        head(
            out,
            total,
            id,
            more | (at / 8) as u16,
            UDP,
            *from.ip(),
            *to.ip(),
        );
        packet(&out[..total]);
        at = end;
    }
}

/// "Nobody lets you there" (RFC 792 and 1812, 5.2.7.1) about a packet of the device, so that its program does not wait.
pub fn unreachable(about: &[u8], code: u8) -> Option<Vec<u8>> {
    let ip = read(about)?;
    let quoted = &about[..about.len().min(IP + 8)];
    let mut out = vec![0; IP + 8 + quoted.len()];
    out[IP] = 3;
    out[IP + 1] = code;
    out[IP + 8..].copy_from_slice(quoted);
    let check = fold(sum(0, &out[IP..]));
    out[IP + 2..IP + 4].copy_from_slice(&check.to_be_bytes());
    let total = out.len();
    head(&mut out, total, 0, WHOLE, ICMP, ip.to, ip.from);
    Some(out)
}

/// The answer to a ping.
pub fn echo(ip: &Ip<'_>) -> Option<Vec<u8>> {
    if ip.protocol != ICMP || ip.body.len() < 8 || ip.body[0] != 8 {
        return None;
    }
    let mut out = vec![0; IP + ip.body.len()];
    out[IP..].copy_from_slice(ip.body);
    out[IP] = 0;
    out[IP + 2..IP + 4].fill(0);
    let check = fold(sum(0, &out[IP..]));
    out[IP + 2..IP + 4].copy_from_slice(&check.to_be_bytes());
    let total = out.len();
    head(&mut out, total, 0, WHOLE, ICMP, ip.to, ip.from);
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use smoltcp::wire::{Icmpv4Packet, Ipv4Packet, TcpPacket, UdpPacket};

    const FROM: SocketAddrV4 = SocketAddrV4::new(Ipv4Addr::new(93, 184, 215, 14), 443);
    const TO: SocketAddrV4 = SocketAddrV4::new(DEVICE, 50_123);

    fn checked(packet: &[u8]) -> Ipv4Packet<&[u8]> {
        let ip = Ipv4Packet::new_checked(packet).unwrap();
        assert!(ip.verify_checksum() && ip.version() == 4);
        ip
    }

    /// What another library reads out of our packets is what we have written, with every length and both halves.
    #[test]
    fn segments_as_others_read_them() {
        let bytes: Vec<u8> = (0..1240u32).map(|i| (i * 7) as u8).collect();
        for length in (0..=1204).step_by(43).chain([1, 2, 3, 1200, 1204]) {
            for half in [0, length / 3, length] {
                let s = Segment {
                    seq: 0xffff_fff0,
                    ack: 77,
                    flags: crate::tcp::ACK | crate::tcp::PSH,
                    window: 500,
                    sack_ok: false,
                    sacks: [(1, 5), (9, 12), (0, 0), (0, 0)],
                    sack_count: 2,
                    ..Default::default()
                };
                let mut out = [0xee; 1500];
                let n = write_tcp(
                    &mut out,
                    FROM,
                    TO,
                    &s,
                    (&bytes[..half], &bytes[half..length]),
                );
                let ip = checked(&out[..n]);
                let tcp = TcpPacket::new_checked(ip.payload()).unwrap();
                assert!(tcp.verify_checksum(&ip.src_addr().into(), &ip.dst_addr().into()));
                assert_eq!(tcp.payload(), &bytes[..length]);
                let ours = read(&out[..n]).unwrap();
                assert_eq!((ours.from, ours.to), (*FROM.ip(), *TO.ip()));
                let (a, b, back, data) = read_tcp(ours.body).unwrap();
                assert_eq!((a, b, back, data), (443, 50_123, s, &bytes[..length]));
            }
        }
    }

    #[test]
    fn the_first_answer_has_its_options() {
        let s = Segment {
            flags: SYN | crate::tcp::ACK,
            mss: Some(1240),
            scale: Some(8),
            sack_ok: true,
            window: 65535,
            ..Default::default()
        };
        let mut out = [0; 100];
        let n = write_tcp(&mut out, FROM, TO, &s, (&[], &[]));
        let back = read_tcp(read(&out[..n]).unwrap().body).unwrap().2;
        assert_eq!(back, s);
    }

    #[test]
    fn a_large_datagram_comes_in_pieces() {
        for length in [0, 1, 1251, 1252, 1253, 1400, 3000, 60_000] {
            let data: Vec<u8> = (0..length).map(|i| (i * 13) as u8).collect();
            let mut body = Vec::new();
            let mut last = true;
            write_udp(&mut [0; 1500], FROM, TO, 9, &data, |p| {
                assert!(p.len() <= MTU);
                let ip = checked(p);
                assert_eq!(usize::from(ip.frag_offset()), body.len());
                last = ip.more_frags();
                body.extend_from_slice(ip.payload());
            });
            assert!(!last);
            let udp = UdpPacket::new_checked(&body[..]).unwrap();
            assert!(udp.verify_checksum(&(*FROM.ip()).into(), &(*TO.ip()).into()));
            assert_eq!(udp.payload(), data);
        }
    }

    #[test]
    fn icmp() {
        let mut out = [0; 200];
        let mut first = Vec::new();
        write_udp(&mut out, TO, FROM, 1, &[1; 40], |p| first = p.to_vec());
        let refused = unreachable(&first, 13).unwrap();
        let ip = checked(&refused);
        let icmp = Icmpv4Packet::new_checked(ip.payload()).unwrap();
        assert!(icmp.verify_checksum());
        assert_eq!(ip.dst_addr(), *TO.ip());
        assert_eq!(icmp.data(), &first[..28]);

        let ask = Ip {
            protocol: ICMP,
            from: DEVICE,
            to: HOME,
            body: &[8, 0, 1, 2, 3, 4, 5, 6, 7],
        };
        let back = echo(&ask).unwrap();
        let ip = checked(&back);
        assert!(Icmpv4Packet::new_checked(ip.payload())
            .unwrap()
            .verify_checksum());
        assert_eq!((ip.src_addr(), ip.dst_addr()), (HOME, DEVICE));
    }

    #[test]
    fn nonsense_is_nothing() {
        for bad in [&[][..], &[0x45; 10], &[0x46; 40], &[0x60; 60]] {
            assert!(read(bad).is_none());
        }
        // Options that end nowhere.
        let mut tcp = [0u8; 24];
        tcp[12] = 6 << 4;
        tcp[20..].copy_from_slice(&[5, 0, 0, 0]);
        assert!(read_tcp(&tcp).is_none());
        tcp[20..].copy_from_slice(&[5, 40, 0, 0]);
        assert!(read_tcp(&tcp).is_none());
    }
}
