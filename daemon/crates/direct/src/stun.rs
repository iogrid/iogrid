//! STUN (RFC 8489) over the shared socket: which address the internet sees for this port, and to whom a packet
//! of STUN belongs.
//!
//! `iogrid-routing` asks a STUN server too, but from a socket of its own. Its answer is about that socket's port
//! and no help for this one.

use std::collections::HashMap;
use std::net::{IpAddr, SocketAddr};
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use is::stun::StunMessage;
use parking_lot::Mutex;
use tokio::sync::{mpsc, oneshot};

use crate::socket::Socket;

const COOKIE: [u8; 4] = [0x21, 0x12, 0xa4, 0x42];
const REQUEST: [u8; 2] = [0, 1];
const SUCCESS: [u8; 2] = [1, 1];
const MAPPED_ADDRESS: u16 = 0x0001;
const XOR_MAPPED_ADDRESS: u16 = 0x0020;

/// Whether this is a packet of STUN and not of QUIC (RFC 9443).
pub(crate) fn is_stun(packet: &[u8]) -> bool {
    packet.len() >= 20 && packet[0] < 4 && packet[4..8] == COOKIE
}

/// A packet of STUN that arrived.
pub(crate) struct StunIn {
    pub(crate) from: SocketAddr,
    pub(crate) to: SocketAddr,
    pub(crate) packet: Bytes,
}

/// Hands out what arrives.
#[derive(Default)]
pub(crate) struct Post {
    /// The rounds of ICE, by the name that the other end calls them.
    rounds: Mutex<HashMap<String, mpsc::Sender<Arc<StunIn>>>>,
    /// Our questions to STUN servers, by their number.
    asked: Mutex<HashMap<[u8; 12], oneshot::Sender<SocketAddr>>>,
}

impl Post {
    pub(crate) fn arrived(&self, m: StunIn) {
        if m.packet[..2] == REQUEST {
            let to = StunMessage::parse(&m.packet).ok().and_then(|message| {
                let (us, _) = message.split_username()?;
                self.rounds.lock().get(us).cloned()
            });
            if let Some(to) = to {
                let _ = to.try_send(Arc::new(m));
            }
            return;
        }
        let number: [u8; 12] = m.packet[8..20].try_into().unwrap_or_default();
        if let Some(asked) = self.asked.lock().remove(&number) {
            if let Some(address) = seen_as(&m.packet) {
                let _ = asked.send(address);
            }
            return;
        }
        // An answer to a check. Its round knows its number, and no other round takes it.
        let m = Arc::new(m);
        for round in self.rounds.lock().values() {
            let _ = round.try_send(m.clone());
        }
    }

    pub(crate) fn round(&self, name: &str) -> mpsc::Receiver<Arc<StunIn>> {
        let (to, from) = mpsc::channel(64);
        self.rounds.lock().insert(name.to_owned(), to);
        from
    }

    pub(crate) fn forget(&self, name: &str) {
        self.rounds.lock().remove(name);
    }
}

/// The address in the answer of a server (RFC 8489, 14.1 and 14.2). The library for ICE reads only answers with
/// a password, and these have none.
fn seen_as(packet: &[u8]) -> Option<SocketAddr> {
    let (head, mut rest) = packet.split_at_checked(20)?;
    if head[..2] != SUCCESS {
        return None;
    }
    let mut plain = None;
    while let Some((&[k0, k1, l0, l1], after)) = rest.split_first_chunk() {
        let length = usize::from(u16::from_be_bytes([l0, l1]));
        let value = after.get(..length)?;
        match u16::from_be_bytes([k0, k1]) {
            XOR_MAPPED_ADDRESS => return address(value, &head[4..20]),
            MAPPED_ADDRESS => plain = address(value, &[0; 16]),
            _ => {}
        }
        rest = after.get(length.next_multiple_of(4)..)?;
    }
    plain
}

/// One address, hidden under a mask from routers that would change it.
fn address(value: &[u8], mask: &[u8]) -> Option<SocketAddr> {
    let bytes: Vec<u8> = value
        .get(4..)?
        .iter()
        .zip(mask)
        .map(|(b, m)| b ^ m)
        .collect();
    let port = u16::from_be_bytes([value[2] ^ mask[0], value[3] ^ mask[1]]);
    let ip: IpAddr = match value[1] {
        1 => <[u8; 4]>::try_from(bytes).ok()?.into(),
        2 => <[u8; 16]>::try_from(bytes).ok()?.into(),
        _ => return None,
    };
    Some(SocketAddr::new(ip, port))
}

/// How often a server is asked, and when again (RFC 8489, 6.2.1).
const TRIES: [Duration; 3] = [
    Duration::from_millis(500),
    Duration::from_millis(1000),
    Duration::from_millis(2000),
];

/// Asks one server how the internet sees this socket.
pub(crate) async fn ask(socket: &Socket, server: SocketAddr) -> Option<SocketAddr> {
    let number: [u8; 12] = rand::random();
    let mut question = Vec::with_capacity(20);
    question.extend_from_slice(&REQUEST);
    question.extend_from_slice(&[0, 0]);
    question.extend_from_slice(&COOKIE);
    question.extend_from_slice(&number);
    let (to, mut answer) = oneshot::channel();
    socket.post.asked.lock().insert(number, to);
    let _forget = Forget(&socket.post, number);
    for wait in TRIES {
        socket.send(None, server, &question);
        if let Ok(address) = tokio::time::timeout(wait, &mut answer).await {
            return address.ok();
        }
    }
    None
}

struct Forget<'a>(&'a Post, [u8; 12]);

impl Drop for Forget<'_> {
    fn drop(&mut self) {
        self.0.asked.lock().remove(&self.1);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn answer(attributes: &[&[u8]]) -> Vec<u8> {
        let all = attributes.concat();
        let mut b = [&SUCCESS[..], &(all.len() as u16).to_be_bytes(), &COOKIE].concat();
        b.extend_from_slice(b"\xb7\xe7\xa7\x01\xbc\x34\xd6\x86\xfa\x87\xdf\xae");
        b.extend_from_slice(&all);
        b
    }

    /// The addresses of the examples in RFC 5769, 2.2 and 2.3.
    #[test]
    fn it_reads_the_examples_of_the_standard() {
        let software = b"\x80\x22\x00\x0btest vector\x20";
        let v4 = b"\x00\x20\x00\x08\x00\x01\xa1\x47\xe1\x12\xa6\x43";
        let got = seen_as(&answer(&[software, v4]));
        assert_eq!(got, Some("192.0.2.1:32853".parse().unwrap()));
        let v6 = b"\x00\x20\x00\x14\x00\x02\xa1\x47\x01\x13\xa9\xfa\xa5\xd3\xf1\x79\xbc\x25\xf4\xb5\xbe\xd2\xb9\xd9";
        let got = seen_as(&answer(&[software, v6]));
        let expected = "[2001:db8:1234:5678:11:2233:4455:6677]:32853";
        assert_eq!(got, Some(expected.parse().unwrap()));
    }

    #[test]
    fn it_reads_old_servers_and_no_nonsense() {
        let plain = b"\x00\x01\x00\x08\x00\x01\x80\x55\xc0\x00\x02\x01";
        let got = seen_as(&answer(&[plain]));
        assert_eq!(got, Some("192.0.2.1:32853".parse().unwrap()));
        for bad in [
            &b"\x00\x20\x00\x02\x00\x01"[..],
            b"\x00\x20\xff\xff\x00",
            b"",
            b"\x00\x20\x00\x08\x00\x07\x00\x00\x00\x00\x00\x00",
        ] {
            assert_eq!(seen_as(&answer(&[bad])), None);
        }
        assert_eq!(seen_as(b"short"), None);
    }
}
