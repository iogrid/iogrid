//! "Which address and port do you see me under?", asked of a STUN server (RFC 8489) from the very socket that the
//! tunnel uses: a router may give another socket another port.

use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr};

const COOKIE: [u8; 4] = [0x21, 0x12, 0xa4, 0x42];
const MAPPED: u16 = 0x0001;
const XOR_MAPPED: u16 = 0x0020;

pub type Id = [u8; 12];

pub fn question(id: &Id) -> [u8; 20] {
    let mut q = [0; 20];
    q[1] = 1;
    q[4..8].copy_from_slice(&COOKIE);
    q[8..].copy_from_slice(id);
    q
}

pub fn is_stun(datagram: &[u8]) -> bool {
    datagram.len() >= 20 && datagram[0] & 0xc0 == 0 && datagram[4..8] == COOKIE
}

/// The question that this answers, and the address in it.
pub fn read(answer: &[u8]) -> Option<(Id, SocketAddr)> {
    if !is_stun(answer) || answer[..2] != [1, 1] {
        return None;
    }
    let id: Id = answer[8..20].try_into().ok()?;
    let length = usize::from(u16::from_be_bytes([answer[2], answer[3]]));
    let mut rest = answer.get(20..20 + length)?;
    let mut plain = None;
    while let [k0, k1, l0, l1, after @ ..] = rest {
        let kind = u16::from_be_bytes([*k0, *k1]);
        let length = usize::from(u16::from_be_bytes([*l0, *l1]));
        let value = after.get(..length)?;
        if kind == XOR_MAPPED {
            return Some((id, address(value, &answer[4..20])?));
        }
        if kind == MAPPED {
            plain = address(value, &[0; 16]);
        }
        rest = after.get(length.next_multiple_of(4)..).unwrap_or(&[]);
    }
    Some((id, plain?))
}

fn address(value: &[u8], hidden: &[u8]) -> Option<SocketAddr> {
    let [_, family, p0, p1, ip @ ..] = value else {
        return None;
    };
    let port = u16::from_be_bytes([p0 ^ hidden[0], p1 ^ hidden[1]]);
    let clear: Vec<u8> = ip.iter().zip(hidden).map(|(a, b)| a ^ b).collect();
    let ip: IpAddr = match (family, ip.len()) {
        (1, 4) => Ipv4Addr::from(<[u8; 4]>::try_from(clear).ok()?).into(),
        (2, 16) => Ipv6Addr::from(<[u8; 16]>::try_from(clear).ok()?).into(),
        _ => return None,
    };
    Some((ip, port).into())
}

/// What the addresses tell under which our socket is seen by several of `asked` servers; None: nothing yet.
pub fn reach(seen: &[SocketAddr], asked: usize, over: bool) -> Option<&'static str> {
    match seen {
        _ if asked == 0 => None,
        [first, rest @ ..] if rest.iter().any(|at| at != first) => Some("hard"),
        _ if seen.len() < asked && !over => None,
        [] => Some("none"),
        _ => Some("usual"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_port_for_each_other_end_is_hard() {
        let [a, b] = ["203.0.113.9:4000", "203.0.113.9:4001"].map(|a| a.parse().unwrap());
        for (seen, over, says) in [
            (&[][..], false, None),
            (&[a], false, None),
            (&[a, a], false, Some("usual")),
            (&[a, b], false, Some("hard")),
            (&[a], true, Some("usual")),
            (&[], true, Some("none")),
        ] {
            assert_eq!(reach(seen, 2, over), says, "{seen:?} {over}");
        }
        assert_eq!(reach(&[], 0, true), None); // nobody was asked
    }

    fn hex(s: &str) -> Vec<u8> {
        let s: String = s.split_whitespace().collect();
        (0..s.len())
            .step_by(2)
            .map(|i| u8::from_str_radix(&s[i..i + 2], 16).unwrap())
            .collect()
    }

    /// The answers of RFC 5769, 2.2 and 2.3.
    #[test]
    fn as_the_rfc_shows_it() {
        let four = hex(
            "0101003c 2112a442 b7e7a701 bc34d686 fa87dfae 8022000b 74657374 20766563 746f7220
             00200008 0001a147 e112a643 00080014 2b91f599 fd9e90c3 8c7489f9 2af9ba53 f06be7d7
             80280004 c07d4c96",
        );
        let (id, at) = read(&four).unwrap();
        assert_eq!(id[..], hex("b7e7a701bc34d686fa87dfae")[..]);
        assert_eq!(at, "192.0.2.1:32853".parse().unwrap());
        let six = hex(
            "01010048 2112a442 b7e7a701 bc34d686 fa87dfae 8022000b 74657374 20766563 746f7220
             00200014 0002a147 0113a9fa a5d3f179 bc25f4b5 bed2b9d9 00080014 a382954e 4be67bf1
             1784c97c 8292c275 bfe3ed41 80280004 c8fb0b4c",
        );
        let at = read(&six).unwrap().1;
        assert_eq!(
            at,
            "[2001:db8:1234:5678:11:2233:4455:6677]:32853"
                .parse()
                .unwrap()
        );
        for cut in 0..four.len() {
            assert!(read(&four[..cut]).is_none());
        }
        let id = [9; 12];
        assert!(is_stun(&question(&id)) && read(&question(&id)).is_none());
    }
}
