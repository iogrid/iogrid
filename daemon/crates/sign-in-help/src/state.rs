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

/// The service is on.
pub(crate) struct On {
    pub(crate) place: Place,
    key: Locked<Key>,
    pub(crate) public: [u8; 32],
    pub(crate) phones: Vec<Phone>,
    /// The minute in which it helped last, in seconds since 1970.
    pub(crate) helped: Option<u64>,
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
}

#[derive(Serialize, Deserialize)]
struct KeptPhone {
    key: String,
    day: String,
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
        Self::with(place, &seed, Vec::new(), None)
    }

    fn with(
        place: Place,
        seed: &[u8; 32],
        phones: Vec<Phone>,
        helped: Option<u64>,
    ) -> io::Result<Self> {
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
            phones,
            helped,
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
        let phone = |p: KeptPhone| {
            Some(Phone {
                key: decode(&p.key)?.try_into().ok()?,
                day: p.day,
                questions: None,
            })
        };
        let phones: Option<Vec<Phone>> = kept.phones.into_iter().map(phone).collect();
        let on = Self::with(place, seed, phones.ok_or_else(wrong)?, kept.helped);
        burn();
        on.map(Some)
    }

    pub(crate) fn write(&self, file: &Path) -> io::Result<()> {
        let key = Zeroizing::new(encode(&self.key.get().seed));
        let phone = |p: &Phone| KeptPhone {
            key: encode(&p.key),
            day: p.day.clone(),
        };
        let kept = Kept {
            place: self.place.as_str(),
            key: &key,
            phones: self.phones.iter().map(phone).collect(),
            helped: self.helped,
        };
        // It has room for all of it, so that no part stays behind where the text was before.
        let mut text = Zeroizing::new(Vec::with_capacity(4 << 10));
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
}

/// Switched off. Nothing of it stays.
pub(crate) fn remove(file: &Path) -> io::Result<()> {
    match fs::remove_file(file) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}

/// One line for `iogridd status`; empty while the service is off.
pub fn words(state_dir: &Path) -> String {
    let on = match On::read(&state_dir.join(FILE)) {
        Ok(Some(on)) => on,
        Ok(None) => return String::new(),
        Err(_) => return "off, because its settings cannot be read".into(),
    };
    let phones = match on.phones.len() {
        0 => "no iPhone is let in".into(),
        1 => "1 iPhone is let in".into(),
        more => format!("{more} iPhones are let in"),
    };
    let helped = on.helped.and_then(|at| {
        let at = chrono::DateTime::from_timestamp(i64::try_from(at).ok()?, 0)?;
        let at = at.with_timezone(&chrono::Local);
        Some(format!(
            ", it helped last on {}",
            at.format("%Y-%m-%d at %H:%M")
        ))
    });
    format!("on, {phones}{}", helped.unwrap_or_default())
}
