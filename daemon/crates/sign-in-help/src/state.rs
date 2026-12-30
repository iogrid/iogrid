//! What the Mac keeps while the service is on: its place, its key, and the iPhones that are let in. One file, which
//! is there whole or not at all. **No file: the service is off.** So a no of the owner leaves nothing behind.

use std::fs;
use std::io;
use std::path::Path;
use std::time::Duration;

use iogrid_line::Place;
use iogrid_pass::{burn, decode, encode, Locked};
use iogrid_transport::identity::write_private;
use rand::rngs::OsRng;
use rand::RngCore;
use ring::signature::{Ed25519KeyPair, KeyPair};
use serde::{Deserialize, Serialize};
use zeroize::Zeroizing;

/// In the state folder.
pub const FILE: &str = "sign-in-help.json";
/// 30 days, in seconds.
const IS_KNOWN_FOR: u64 = 30 * 24 * 60 * 60;

/// The service is on.
pub(crate) struct On {
    pub(crate) place: Place,
    key: Locked<Key>,
    pub(crate) public: [u8; 32],
    pub(crate) phones: Vec<Phone>,
    /// The minute in which it helped last, in seconds since 1970.
    pub(crate) helped: Option<u64>,
    /// While other people may sign in through this Mac too.
    pub(crate) others: Option<Others>,
}

/// What it has to know of them beside [`On::phones`].
#[derive(Default)]
pub(crate) struct Others {
    /// The iPhones that the owner has taken out, and when: they do not come back by themselves for a time.
    pub(crate) out: Vec<([u8; 32], u64)>,
    /// How many new ones came on this day, which counts from 1970.
    pub(crate) day: u64,
    pub(crate) new: u8,
}

struct Key {
    /// To write it down again: the library does not give it back.
    seed: [u8; 32],
    pair: Ed25519KeyPair,
}

/// An iPhone that is let in.
pub(crate) struct Phone {
    pub(crate) key: [u8; 32],
    /// `2026-12-29`, by the clock of this Mac.
    pub(crate) day: String,
    /// In memory only.
    pub(crate) questions: Option<Questions>,
    /// It came by itself, and this is when it asked last, in seconds since 1970. `None`: with a code of this Mac.
    pub(crate) by_itself: Option<u64>,
}

/// The questions of one iPhone since the first, see `Help::may_ask`.
#[derive(Clone, Copy)]
pub(crate) struct Questions {
    pub(crate) first: Duration,
    pub(crate) count: u32,
    /// When the last one that was allowed has come.
    pub(crate) full: Option<Duration>,
}

/// The file. Its text is wiped, and so is what is made of it on the way.
#[derive(Serialize, Deserialize)]
struct Kept<'a> {
    place: &'a str,
    key: &'a str,
    phones: Vec<KeptPhone>,
    helped: Option<u64>,
    /// A program from before this leaves it out, so nobody of these is let in there.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    others: Option<KeptOthers>,
}

#[derive(Serialize, Deserialize)]
struct KeptPhone {
    key: String,
    day: String,
}

#[derive(Serialize, Deserialize)]
struct KeptOthers {
    phones: Vec<KeptGuest>,
    out: Vec<(String, u64)>,
    day: u64,
    new: u8,
}

#[derive(Serialize, Deserialize)]
struct KeptGuest {
    key: String,
    day: String,
    asked: u64,
}

fn key(text: &str) -> io::Result<[u8; 32]> {
    let key = decode(text).and_then(|key| key.try_into().ok());
    key.ok_or_else(wrong)
}

/// It never says what is in the file.
fn wrong() -> io::Error {
    io::Error::new(
        io::ErrorKind::InvalidData,
        "the file is not one of this program",
    )
}

impl On {
    /// A new key and a new place, and nobody is let in.
    pub(crate) fn new() -> io::Result<Self> {
        let mut seed = Zeroizing::new([0; 32]);
        OsRng.fill_bytes(&mut *seed);
        let mut place = [0; 16];
        OsRng.fill_bytes(&mut place);
        let place: String = place.iter().map(|b| format!("{b:02x}")).collect();
        let place = Place::try_from(place).expect("32 hex digits");
        Self::with(place, &seed)
    }

    fn with(place: Place, seed: &[u8; 32]) -> io::Result<Self> {
        let key = Locked::new(|| Key {
            seed: *seed,
            pair: Ed25519KeyPair::from_seed_unchecked(seed).expect("each 32 bytes are a key"),
        });
        let key = key.map_err(io::Error::other)?;
        let mut public = [0; 32];
        public.copy_from_slice(key.get().pair.public_key().as_ref());
        Ok(Self {
            place,
            key,
            public,
            phones: Vec::new(),
            helped: None,
            others: None,
        })
    }

    /// Reads the file. `None`: there is none, so the service is off.
    pub(crate) fn read(file: &Path) -> io::Result<Option<Self>> {
        let text = match fs::read(file) {
            Ok(text) => Zeroizing::new(text),
            Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(None),
            Err(e) => return Err(e),
        };
        // Without the error of the parser: it quotes what it has read.
        let kept: Kept = serde_json::from_slice(&text).map_err(|_| wrong())?;
        let place = Place::try_from(kept.place.to_owned()).map_err(|_| wrong())?;
        let seed = Zeroizing::new(decode(kept.key).ok_or_else(wrong)?);
        let seed = <&[u8; 32]>::try_from(&seed[..]).map_err(|_| wrong())?;
        let on = Self::with(place, seed);
        burn();
        let mut on = on?;
        on.helped = kept.helped;
        let phone = |at: &str, day, by_itself| {
            key(at).map(|key| Phone {
                key,
                day,
                questions: None,
                by_itself,
            })
        };
        for p in kept.phones {
            on.phones.push(phone(&p.key, p.day, None)?);
        }
        if let Some(others) = kept.others {
            for p in others.phones {
                on.phones.push(phone(&p.key, p.day, Some(p.asked))?);
            }
            let out = others.out.iter().map(|(text, at)| Ok((key(text)?, *at)));
            on.others = Some(Others {
                out: out.collect::<io::Result<_>>()?,
                day: others.day,
                new: others.new,
            });
        }
        Ok(Some(on))
    }

    pub(crate) fn write(&self, file: &Path) -> io::Result<()> {
        let key = Zeroizing::new(encode(&self.key.get().seed));
        let phone = |p: &Phone| {
            let (key, day) = (encode(&p.key), p.day.clone());
            p.by_itself.is_none().then_some(KeptPhone { key, day })
        };
        let guest = |p: &Phone| {
            let (key, day) = (encode(&p.key), p.day.clone());
            p.by_itself.map(|asked| KeptGuest { key, day, asked })
        };
        let kept = Kept {
            place: self.place.as_str(),
            key: &key,
            phones: self.phones.iter().filter_map(phone).collect(),
            helped: self.helped,
            others: self.others.as_ref().map(|others| KeptOthers {
                phones: self.phones.iter().filter_map(guest).collect(),
                out: others.out.iter().map(|(k, at)| (encode(k), *at)).collect(),
                day: others.day,
                new: others.new,
            }),
        };
        // It has room for all of it, so that no part stays behind where the text was before.
        let out = self.others.as_ref().map_or(0, |others| others.out.len());
        let mut text = Zeroizing::new(Vec::with_capacity((4 << 10) + 100 * out));
        serde_json::to_writer(&mut *text, &kept)?;
        write_private(file, &text).map_err(io::Error::other)
    }

    pub(crate) fn sign(&self, what: &[u8]) -> [u8; 64] {
        let mut signature = [0; 64];
        signature.copy_from_slice(self.key.get().pair.sign(what).as_ref());
        burn();
        signature
    }

    pub(crate) fn phone(&mut self, key: &[u8; 32]) -> Option<&mut Phone> {
        self.phones.iter_mut().find(|p| p.key == *key)
    }

    /// Who came by itself and has not asked for a long time has no place any more, and who was taken out so long ago
    /// may come again. `time` is now.
    pub(crate) fn forget(&mut self, time: u64) {
        let counts = |since: u64| time.saturating_sub(since) < IS_KNOWN_FOR;
        self.phones.retain(|p| p.by_itself.is_none_or(counts));
        if let Some(others) = &mut self.others {
            others.out.retain(|(_, at)| counts(*at));
        }
    }
}

/// Switched off. Nothing of it stays.
pub(crate) fn remove(file: &Path) -> io::Result<()> {
    match fs::remove_file(file) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}
