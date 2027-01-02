//! Which address the internet sees this machine under, asked of public STUN
//! servers (RFC 8489). For a home whose address our own server cannot see.
//!
//! A question holds nothing about the home or its owner: twenty bytes, twelve
//! of them random. The server learns the address it came from.

use std::io;
use std::net::{Ipv4Addr, SocketAddr};
use std::time::Duration;

use tokio::net::UdpSocket;
use tokio::task::JoinSet;
use tokio::time::{timeout, timeout_at, Instant};

/// Of two operators: one can be out of order, and a home with two lines can be
/// seen under another address by each.
pub(crate) const SERVERS: [&str; 2] = ["stun.cloudflare.com:3478", "stun.l.google.com:19302"];

/// How long one server has, with its name looked up.
const LIMIT: Duration = Duration::from_secs(3);

/// The first question is repeated after this time, each further one after
/// twice the time: UDP loses some.
const REPEAT: Duration = Duration::from_millis(400);

const MAGIC: u32 = 0x2112_A442;
const QUESTION: [u8; 2] = [0x00, 0x01];
const ANSWER: [u8; 2] = [0x01, 0x01];
const XOR_MAPPED_ADDRESS: [u8; 2] = [0x00, 0x20];

type Id = [u8; 12];

/// The addresses that packets from `way`, an address of this machine, are seen
/// under. All servers are asked at once, and every answer counts; there is at
/// least one.
pub(crate) async fn seen(servers: &[String], way: Ipv4Addr) -> io::Result<Vec<Ipv4Addr>> {
    let mut asked = JoinSet::new();
    for server in servers {
        asked.spawn(ask(server.clone(), way));
    }
    let mut seen = Vec::new();
    let mut failed = io::Error::other("no STUN server is known");
    while let Some(answer) = asked.join_next().await {
        match answer.map_err(io::Error::other).and_then(|answer| answer) {
            Ok(address) => seen.push(address),
            Err(e) => failed = e,
        }
    }
    seen.sort_unstable(); // not in the order in which they came
    seen.dedup();
    if seen.is_empty() {
        return Err(failed);
    }
    Ok(seen)
}

async fn ask(server: String, way: Ipv4Addr) -> io::Result<Ipv4Addr> {
    let asked = timeout(LIMIT, async {
        let mut found = tokio::net::lookup_host(&server).await?;
        let to = found.find_map(|to| match to {
            SocketAddr::V4(to) => Some(to),
            SocketAddr::V6(_) => None,
        });
        let to = to.ok_or_else(|| io::Error::other("no IPv4 address"))?;
        let socket = UdpSocket::bind((crate::beside_vpn::from(*to.ip()), 0)).await?;
        // From now on the socket takes packets of this server only.
        socket.connect(to).await?;
        if socket.local_addr()?.ip() != way {
            return Err(io::Error::other("it is reached another way"));
        }
        let id: Id = rand::random();
        let mut answer = [0; 1500];
        let mut wait = REPEAT;
        loop {
            socket.send(&question(&id)).await?;
            let until = Instant::now() + wait;
            while let Ok(length) = timeout_at(until, socket.recv(&mut answer)).await {
                if let Some(address) = read(&answer[..length?], &id) {
                    return Ok(address);
                }
            }
            wait *= 2;
        }
    });
    let asked = asked.await.unwrap_or(Err(io::ErrorKind::TimedOut.into()));
    asked.map_err(|e| io::Error::new(e.kind(), format!("{server}: {e}")))
}

fn question(id: &Id) -> [u8; 20] {
    let mut question = [0; 20];
    question[..2].copy_from_slice(&QUESTION);
    question[4..8].copy_from_slice(&MAGIC.to_be_bytes());
    question[8..].copy_from_slice(id);
    question
}

/// The IPv4 address in an answer to the question `id`; `None` for anything else.
fn read(answer: &[u8], id: &Id) -> Option<Ipv4Addr> {
    let (head, body) = answer.split_first_chunk::<20>()?;
    if head[..2] != ANSWER || head[4..8] != MAGIC.to_be_bytes() || head[8..] != *id {
        return None;
    }
    let mut rest = body.get(..usize::from(u16::from_be_bytes([head[2], head[3]])))?;
    while let [k0, k1, l0, l1, after @ ..] = rest {
        let length = usize::from(u16::from_be_bytes([*l0, *l1]));
        let value = after.get(..length)?;
        if [*k0, *k1] == XOR_MAPPED_ADDRESS {
            // The second byte is the family, 1 = IPv4. Then come the port and the address.
            let [_, 1, _, _, a, b, c, d] = *value else {
                return None;
            };
            return Some(Ipv4Addr::from(u32::from_be_bytes([a, b, c, d]) ^ MAGIC));
        }
        rest = after.get(length.next_multiple_of(4)..)?;
    }
    None
}

#[cfg(test)]
pub(crate) mod fake {
    use super::*;

    /// An attribute before the one that counts, with three bytes of padding.
    const SOFTWARE: [u8; 12] = [0x80, 0x22, 0, 5, b'i', b'o', b'g', b'r', b'd', 0, 0, 0];

    pub(crate) fn answer(id: &[u8], address: Ipv4Addr) -> Vec<u8> {
        let mut answer = vec![1, 1, 0, 24];
        answer.extend(MAGIC.to_be_bytes());
        answer.extend(id);
        answer.extend(SOFTWARE);
        answer.extend([0, 0x20, 0, 8, 0, 1, 0x12, 0x34]);
        answer.extend((u32::from(address) ^ MAGIC).to_be_bytes());
        answer
    }

    /// A STUN server on this machine that sees everybody under `address`, or
    /// says nothing. Of each question it hears only the second try.
    pub(crate) async fn server(address: Option<Ipv4Addr>) -> String {
        let socket = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let at = socket.local_addr().unwrap().to_string();
        tokio::spawn(async move {
            let mut last = Vec::new();
            let mut question = [0; 64];
            while let Ok((length, from)) = socket.recv_from(&mut question).await {
                assert_eq!((length, &question[..4]), (20, &[0, 1, 0, 0][..]));
                let id = question[8..20].to_vec();
                if let Some(address) = address.filter(|_| last == id) {
                    // Somebody else's answer first.
                    let others = answer(&[7; 12], Ipv4Addr::new(9, 9, 9, 9));
                    socket.send_to(&others, from).await.unwrap();
                    socket.send_to(&answer(&id, address), from).await.unwrap();
                }
                last = id;
            }
        });
        at
    }
}

#[cfg(test)]
mod tests {
    use super::fake::{answer, server};
    use super::*;

    const HOME: Ipv4Addr = Ipv4Addr::new(93, 184, 215, 14);
    const OTHER: Ipv4Addr = Ipv4Addr::new(93, 184, 215, 15);
    const WAY: Ipv4Addr = Ipv4Addr::LOCALHOST;

    #[tokio::test]
    async fn the_servers_tell_the_address() {
        let servers = [server(Some(HOME)).await, server(Some(HOME)).await];
        assert_eq!(seen(&servers, WAY).await.unwrap(), [HOME]);
    }

    #[tokio::test]
    async fn one_that_is_silent_or_unknown_does_not_matter() {
        let servers = [
            server(None).await,
            "no port".into(),
            server(Some(HOME)).await,
        ];
        assert_eq!(seen(&servers, WAY).await.unwrap(), [HOME]);
        let started = Instant::now();
        let none = seen(&servers[..1], WAY).await.unwrap_err();
        assert_eq!(none.kind(), io::ErrorKind::TimedOut);
        assert!(started.elapsed() < LIMIT + Duration::from_secs(1));
        assert!(seen(&[], WAY).await.is_err());
    }

    #[tokio::test]
    async fn a_home_with_two_lines_has_two_addresses() {
        let servers = [server(Some(OTHER)).await, server(Some(HOME)).await];
        assert_eq!(seen(&servers, WAY).await.unwrap(), [HOME, OTHER]);
    }

    #[tokio::test]
    async fn a_server_that_is_reached_another_way_does_not_count() {
        let servers = [server(Some(HOME)).await];
        let why = seen(&servers, OTHER).await.unwrap_err();
        assert!(why.to_string().contains("another way"), "{why}");
    }

    #[test]
    fn only_a_whole_answer_to_this_question_counts() {
        let id = [3; 12];
        let good = answer(&id, HOME);
        assert_eq!(read(&good, &id), Some(HOME));
        assert_eq!(read(&good, &[4; 12]), None);
        for length in 0..good.len() {
            assert_eq!(read(&good[..length], &id), None, "{length} bytes");
        }
        // A question, an error, another magic number, an answer for IPv6, and a
        // length that goes over the end.
        for (at, wrong) in [(0, 0), (1, 0x11), (4, 0), (37, 2), (35, 200), (3, 12)] {
            let mut bad = good.clone();
            bad[at] = wrong;
            assert_eq!(read(&bad, &id), None, "byte {at}");
        }
    }
}
