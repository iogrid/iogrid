//! The messages between the two ends beside WireGuard: "are you there?", "yes, and I see you under this address", "here
//! are my addresses". Sealed for the other end, so neither our server nor the network can read or make one
//! (docs/contracts/vpn-way-v1.md, section 4). The same `vectors.json` tests the Go end.

use std::net::{IpAddr, Ipv6Addr, SocketAddr};

use boringtun::x25519::{PublicKey, StaticSecret};
use chacha20poly1305::aead::{Aead, KeyInit, Payload};
use chacha20poly1305::{XChaCha20Poly1305, XNonce};
use rand::RngCore;
use ring::hkdf;

/// The first bytes of every sealed message. WireGuard's begin with 1 to 4, those of STUN with two bits that are 0.
pub const MAGIC: [u8; 4] = *b"iog1";
const TAG: usize = 8;
const NONCE: usize = 24;
const HEAD: usize = 4 + TAG + NONCE;
/// What a sealed message has beside its words.
pub const AROUND: usize = HEAD + 16;
/// The length of a question with nothing behind it, and of the answer.
pub const QUESTION: usize = AROUND + 17;
pub const ANSWER: usize = AROUND + 27;
/// The most addresses in one message.
pub const MOST_ADDRESSES: usize = 32;

/// Which end this is.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum End {
    Home,
    #[cfg_attr(not(test), allow(dead_code))]
    Device,
}

/// The number of a question, so that nobody can answer one that they have not read.
pub type Question = [u8; 8];

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Words {
    /// Is this way open? As long as the largest packet, the first times. The number says since when this end is in its
    /// network: with a newer one all that was known of it is gone, and it is where this comes from. `number` rises with
    /// each question of this introduction.
    Ask {
        question: Question,
        since: u32,
        number: u32,
    },
    /// Yes. The address that the question came from, or nothing on the way through our server.
    Yes(Question, Option<SocketAddr>),
    /// All addresses under which this end may be reached; a higher number is newer. `hard`: its router gives a new
    /// port for each other end. `many`: it has many sockets open for the other end now, which guesses one of them.
    Here {
        since: u32,
        number: u32,
        hard: bool,
        many: bool,
        addresses: Vec<SocketAddr>,
    },
    /// It is over.
    Bye,
}

fn put(to: &mut Vec<u8>, address: Option<SocketAddr>) {
    let (ip, port) = match address {
        None => (Ipv6Addr::UNSPECIFIED, 0),
        Some(a) => match a.ip() {
            IpAddr::V4(ip) => (ip.to_ipv6_mapped(), a.port()),
            IpAddr::V6(ip) => (ip, a.port()),
        },
    };
    to.extend(ip.octets());
    to.extend(port.to_be_bytes());
}

fn get(from: &[u8]) -> Option<SocketAddr> {
    let ip: [u8; 16] = from[..16].try_into().ok()?;
    let port = u16::from_be_bytes([from[16], from[17]]);
    (port != 0).then(|| (Ipv6Addr::from(ip).to_canonical(), port).into())
}

impl Words {
    fn write(&self) -> Vec<u8> {
        let mut to = Vec::with_capacity(32);
        match self {
            Self::Ask {
                question,
                since,
                number,
            } => {
                to.push(1);
                to.extend(question);
                to.extend(since.to_be_bytes());
                to.extend(number.to_be_bytes());
            }
            Self::Yes(q, seen) => {
                to.push(2);
                to.extend(q);
                put(&mut to, *seen);
            }
            Self::Here {
                since,
                number,
                hard,
                many,
                addresses,
            } => {
                let addresses = &addresses[..addresses.len().min(MOST_ADDRESSES)];
                to.push(3);
                to.extend(since.to_be_bytes());
                to.extend(number.to_be_bytes());
                to.push(u8::from(*hard) | u8::from(*many) << 1);
                to.push(addresses.len() as u8);
                for a in addresses {
                    put(&mut to, Some(*a));
                }
            }
            Self::Bye => to.push(4),
        }
        to
    }

    /// Words that this version does not know are nothing.
    fn read(from: &[u8]) -> Option<Self> {
        match from {
            // Behind a question there may be zeros, to make it long.
            [1, rest @ ..] => Some(Self::Ask {
                question: rest.get(..8)?.try_into().ok()?,
                since: u32::from_be_bytes(rest.get(8..12)?.try_into().ok()?),
                number: u32::from_be_bytes(rest.get(12..16)?.try_into().ok()?),
            }),
            [2, rest @ ..] if rest.len() >= 26 => {
                Some(Self::Yes(rest[..8].try_into().ok()?, get(&rest[8..26])))
            }
            [3, s0, s1, s2, s3, n0, n1, n2, n3, flags, count, rest @ ..] => {
                let count = usize::from(*count);
                if count > MOST_ADDRESSES || rest.len() < count * 18 {
                    return None;
                }
                Some(Self::Here {
                    since: u32::from_be_bytes([*s0, *s1, *s2, *s3]),
                    number: u32::from_be_bytes([*n0, *n1, *n2, *n3]),
                    hard: flags & 1 != 0,
                    many: flags & 2 != 0,
                    addresses: rest.chunks_exact(18).take(count).filter_map(get).collect(),
                })
            }
            [4, ..] => Some(Self::Bye),
            _ => None,
        }
    }
}

/// The questions of one introduction that have come. Each counts once, however often a stranger who has kept it sends it
/// again. All that an end asks within some seconds has room, in whatever order it comes; what is older is an old one.
#[derive(Debug)]
pub struct Once {
    highest: u32,
    seen: [u64; Self::ROOM as usize / 64],
}

impl Once {
    const ROOM: u32 = 4096;

    pub fn is_new(&mut self, number: u32) -> bool {
        let at = |n: u32| ((n % Self::ROOM / 64) as usize, 1 << (n % 64));
        if number > self.highest {
            for n in number.saturating_sub(Self::ROOM - 1).max(self.highest + 1)..=number {
                let (word, bit) = at(n);
                self.seen[word] &= !bit;
            }
            self.highest = number;
        } else if self.highest - number >= Self::ROOM {
            return false;
        }
        let (word, bit) = at(number);
        let new = self.seen[word] & bit == 0;
        self.seen[word] |= bit;
        new
    }
}

impl Default for Once {
    fn default() -> Self {
        Self {
            highest: 0,
            seen: [0; Self::ROOM as usize / 64],
        }
    }
}

struct Bytes(usize);

impl hkdf::KeyType for Bytes {
    fn len(&self) -> usize {
        self.0
    }
}

/// The keys of one introduction, for both directions.
pub struct Keys {
    ours: XChaCha20Poly1305,
    our_tag: [u8; TAG],
    theirs: XChaCha20Poly1305,
    their_tag: [u8; TAG],
}

impl std::fmt::Debug for Keys {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("Keys(hidden)")
    }
}

impl Keys {
    /// From the WireGuard keys of both ends, which our server does not have, and the secret of this introduction. None
    /// when the other key is one of the few that give everybody the same.
    pub fn new(end: End, own: &StaticSecret, other: &PublicKey, secret: &[u8; 32]) -> Option<Self> {
        let shared = own.diffie_hellman(other);
        if !shared.was_contributory() {
            return None;
        }
        let ours = PublicKey::from(own);
        let (home, device) = match end {
            End::Home => (&ours, other),
            End::Device => (other, &ours),
        };
        let mut all = [0; 2 * 32 + 2 * TAG];
        let salt = hkdf::Salt::new(hkdf::HKDF_SHA256, secret);
        salt.extract(shared.as_bytes())
            .expand(
                &[b"iogrid-vpn-1", home.as_bytes(), device.as_bytes()],
                Bytes(all.len()),
            )
            .and_then(|okm| okm.fill(&mut all))
            .ok()?;
        let key = |at: usize| XChaCha20Poly1305::new_from_slice(&all[at..at + 32]).ok();
        let tag = |at: usize| -> Option<[u8; TAG]> { all[at..at + TAG].try_into().ok() };
        let (from_home, from_device) = ((key(0)?, tag(64)?), (key(32)?, tag(72)?));
        let (ours, theirs) = match end {
            End::Home => (from_home, from_device),
            End::Device => (from_device, from_home),
        };
        Some(Self {
            ours: ours.0,
            our_tag: ours.1,
            theirs: theirs.0,
            their_tag: theirs.1,
        })
    }

    /// Sealed, and at least `long` bytes in all.
    pub fn seal(&self, words: &Words, long: usize) -> Vec<u8> {
        let mut nonce = [0; NONCE];
        rand::rngs::OsRng.fill_bytes(&mut nonce);
        self.seal_with(words, long, nonce)
    }

    fn seal_with(&self, words: &Words, long: usize, nonce: [u8; NONCE]) -> Vec<u8> {
        let mut plain = words.write();
        if plain.len() + AROUND < long {
            plain.resize(long - AROUND, 0);
        }
        let mut out = Vec::with_capacity(AROUND + plain.len());
        out.extend(MAGIC);
        out.extend(self.our_tag);
        let sealed = self
            .ours
            .encrypt(
                XNonce::from_slice(&nonce),
                Payload {
                    msg: &plain,
                    aad: &out,
                },
            )
            .expect("a message this short fits");
        out.extend(nonce);
        out.extend(sealed);
        out
    }

    /// None when it is not from the other end of this introduction.
    pub fn open(&self, message: &[u8]) -> Option<Words> {
        if message.len() < AROUND || message[4..4 + TAG] != self.their_tag {
            return None;
        }
        let plain = self
            .theirs
            .decrypt(
                XNonce::from_slice(&message[4 + TAG..HEAD]),
                Payload {
                    msg: &message[HEAD..],
                    aad: &message[..4 + TAG],
                },
            )
            .ok()?;
        Words::read(&plain)
    }
}

pub fn is_sealed(datagram: &[u8]) -> bool {
    datagram.starts_with(&MAGIC)
}

pub fn question() -> Question {
    rand::random()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[derive(serde::Deserialize)]
    struct Vectors {
        home_private: String,
        device_private: String,
        secret: String,
        messages: Vec<Message>,
    }

    #[derive(serde::Deserialize)]
    struct Message {
        name: String,
        from: String,
        nonce: String,
        long: usize,
        sealed: String,
    }

    fn hex(s: &str) -> Vec<u8> {
        (0..s.len())
            .step_by(2)
            .map(|i| u8::from_str_radix(&s[i..i + 2], 16).unwrap())
            .collect()
    }

    fn key(s: &str) -> StaticSecret {
        <[u8; 32]>::try_from(hex(s)).unwrap().into()
    }

    fn words(name: &str) -> Words {
        let q = [1, 2, 3, 4, 5, 6, 7, 8];
        match name {
            "ask" | "ask, long" => Words::Ask {
                question: q,
                since: 1_800_000_000,
                number: 258,
            },
            "yes" => Words::Yes(q, Some("203.0.113.9:41641".parse().unwrap())),
            "yes, through the server" => Words::Yes(q, None),
            "here" | "here, many sockets" => Words::Here {
                since: 1_800_000_001,
                number: 7,
                hard: true,
                many: name != "here",
                addresses: vec![
                    "192.0.2.44:51820".parse().unwrap(),
                    "[2001:db8::7]:4242".parse().unwrap(),
                ],
            },
            "bye" => Words::Bye,
            other => panic!("no words for {other}"),
        }
    }

    /// The Go end reads the same file: both make the same bytes and understand each other's.
    #[test]
    fn as_the_contract_says() {
        let text = include_str!("../../../../docs/contracts/vpn-way-v1/vectors.json");
        let v: Vectors = serde_json::from_str(text).unwrap();
        let (home, device) = (key(&v.home_private), key(&v.device_private));
        let secret = hex(&v.secret).try_into().unwrap();
        let at_home = Keys::new(End::Home, &home, &PublicKey::from(&device), &secret).unwrap();
        let at_device = Keys::new(End::Device, &device, &PublicKey::from(&home), &secret).unwrap();
        assert!(v.messages.len() >= 6);
        for m in v.messages {
            let (from, to) = match m.from.as_str() {
                "home" => (&at_home, &at_device),
                _ => (&at_device, &at_home),
            };
            let nonce = hex(&m.nonce).try_into().unwrap();
            let sealed = from.seal_with(&words(&m.name), m.long, nonce);
            match m.name.as_str() {
                "ask" => assert_eq!(sealed.len(), QUESTION),
                "yes" => assert_eq!(sealed.len(), ANSWER),
                _ => {}
            }
            assert_eq!(sealed, hex(&m.sealed), "{}", m.name);
            assert_eq!(to.open(&sealed), Some(words(&m.name)), "{}", m.name);
            // Neither from the end that wrote it, nor with one bit changed, nor cut.
            assert_eq!(from.open(&sealed), None);
            for i in 0..sealed.len() {
                let mut changed = sealed.clone();
                changed[i] ^= 1;
                if i >= 4 {
                    assert_eq!(to.open(&changed), None, "{}: byte {i}", m.name);
                }
                assert_eq!(to.open(&sealed[..i]), None);
            }
        }
    }

    #[test]
    fn each_question_counts_once() {
        let mut once = Once::default();
        // In any order.
        for n in [1, 5, 3, 4, 2, 70, 69, 4000] {
            assert!(once.is_new(n), "{n}");
            assert!(!once.is_new(n), "{n}");
        }
        for n in 71..4000 {
            assert!(once.is_new(n), "{n}");
        }
        // And not again when many have come since then.
        assert!(once.is_new(6000));
        for n in [1, 70, 1903, 1904, 1905, 3999, 4000, 6000] {
            assert!(!once.is_new(n), "{n}");
        }
        assert!(once.is_new(4001) && once.is_new(5999));
        assert!(once.is_new(u32::MAX) && !once.is_new(6001) && once.is_new(u32::MAX - 4095));
        assert!(!once.is_new(u32::MAX) && !once.is_new(u32::MAX - 4096));
    }

    #[test]
    fn a_key_that_fits_everybody_is_none() {
        let own = StaticSecret::from([7; 32]);
        assert!(Keys::new(End::Home, &own, &PublicKey::from([0; 32]), &[1; 32]).is_none());
    }
}
