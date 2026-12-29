//! A room, as far as keys go: its pair of keys, the passes it has had, and how long it may still live.

use std::fmt;
use std::io::{BufReader, Read, Write};
use std::sync::Arc;
use std::time::Duration;

use hpke::kem::X25519HkdfSha256;
use hpke::{Deserializable, Kem};
use parking_lot::Mutex;
use serde::Deserialize;
use zeroize::Zeroizing;

use crate::check::{self, Keys, Needs};
use crate::envelope::{self, Head, Kind, PrivateKey, KEY, ORDER, ROOM};
use crate::secret::{burn, Locked};
use crate::{clock, decode, is_id, sha256, Error};

/// How long a room waits for its first pass.
pub(crate) const FIRST: Duration = Duration::from_secs(600);

pub(crate) type Clock = Arc<dyn Fn() -> Duration + Send + Sync>;

/// The room of one run. It is not used for a second one.
///
/// It closes by itself when its pass is over, and when it is dropped.
pub struct Room {
    order: String,
    run: String,
    version: String,
    public: [u8; 32],
    clock: Clock,
    state: Mutex<State>,
}

struct State {
    /// `None`: closed, for good.
    key: Option<Locked<PrivateKey>>,
    /// The SHA-256 of each pass that it has had.
    passes: Vec<[u8; 32]>,
    /// Of the first pass; the others must have the same.
    level: String,
    /// When the present pass has begun, by our clock.
    from: i64,
    until: Duration,
}

/// What whoever keeps the key of an order closes for a room: contract, section 8.
#[derive(Deserialize)]
struct Handed<'a> {
    order: &'a str,
    key: &'a str,
}

impl fmt::Debug for Room {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Room")
            .field("run", &self.run)
            .field("open", &self.is_open())
            .finish_non_exhaustive()
    }
}

impl Room {
    /// Makes the keys. `version` is that of this program; a trial version like `0.1.10-trial.2` counts as the
    /// one that it is for.
    pub fn new(order: &str, run: &str, version: &str) -> Result<Self, Error> {
        Self::with(order, run, version, Arc::new(clock::now), || {
            X25519HkdfSha256::gen_keypair().0
        })
    }

    pub(crate) fn with(
        order: &str,
        run: &str,
        version: &str,
        clock: Clock,
        make: impl FnOnce() -> PrivateKey,
    ) -> Result<Self, Error> {
        if !is_id(order) || !is_id(run) {
            return Err(Error::Id);
        }
        let version = version.split('-').next().unwrap_or_default();
        if check::version(version).is_none() {
            return Err(Error::Version);
        }
        let key = Locked::new(make)?;
        let public = envelope::public_of(key.get());
        burn();
        let until = clock() + FIRST;
        Ok(Self {
            order: order.into(),
            run: run.into(),
            version: version.into(),
            public,
            clock,
            state: Mutex::new(State {
                key: Some(key),
                passes: Vec::new(),
                level: String::new(),
                from: 0,
                until,
            }),
        })
    }

    pub fn run(&self) -> &str {
        &self.run
    }

    pub fn version(&self) -> &str {
        &self.version
    }

    /// The public key, for everybody.
    pub fn public(&self) -> [u8; 32] {
        self.public
    }

    /// Whether it can open something now: it has its key and a pass that is not over.
    pub fn is_open(&self) -> bool {
        let has_one = !self.state.lock().passes.is_empty();
        has_one && self.left() > Duration::ZERO
    }

    /// How long it still lives without another pass. When nothing is left it wipes its key.
    pub(crate) fn left(&self) -> Duration {
        let now = self.now();
        let mut state = self.state.lock();
        let left = state.until.saturating_sub(now);
        if left == Duration::ZERO {
            state.key = None;
        }
        if state.key.is_none() {
            return Duration::ZERO;
        }
        left
    }

    pub(crate) fn now(&self) -> Duration {
        (self.clock)()
    }

    /// Whether its key is gone.
    pub fn is_closed(&self) -> bool {
        self.state.lock().key.is_none()
    }

    /// Wipes the key. The room does not come back.
    pub fn close(&self) {
        self.state.lock().key = None;
    }

    /// Takes a pass that was asked for at `asked`, and returns how long it is good. The time of the computer
    /// plays no part in it: somebody could have changed it.
    pub(crate) fn take(
        &self,
        text: &str,
        keys: &Keys,
        asked: Duration,
    ) -> Result<Duration, String> {
        let pass = keys.pass(text).map_err(|e| e.to_string())?;
        let mut state = self.state.lock();
        // A room whose pass is over does not come back, also when nobody has looked at it since.
        if self.now() >= state.until {
            state.key = None;
        }
        if state.key.is_none() {
            return Err("the room is over".into());
        }
        pass.fits(&Needs {
            order: &self.order,
            run: &self.run,
            room: Some(self.public),
            version: &self.version,
            ..Needs::default()
        })
        .map_err(|e| e.to_string())?;
        if !state.level.is_empty() && state.level != pass.level {
            return Err("the level of a room does not change".into());
        }
        if pass.from <= state.from {
            return Err("this pass is not newer than the last one".into());
        }
        let good = Duration::from_secs(u64::try_from(pass.until - pass.from).unwrap_or_default());
        state.passes.push(sha256(&[text.as_bytes()]));
        state.from = pass.from;
        state.level = pass.level;
        state.until = asked + good;
        Ok(good)
    }

    /// Opens an envelope that was closed for this room, and returns how long the content is.
    ///
    /// **What `to` has got counts only when this returns `Ok`.** It says nothing about who closed it.
    pub fn open(&self, from: impl Read, to: impl Write) -> Result<u64, Error> {
        self.open_as(&ROOM, from, to)
    }

    pub(crate) fn open_as(
        &self,
        kind: &Kind,
        from: impl Read,
        mut to: impl Write,
    ) -> Result<u64, Error> {
        let mut from = BufReader::new(from);
        let head = Head::read(&mut from)?;
        if !self.is_open() {
            return Err(Error::Closed);
        }
        let context = {
            let state = self.state.lock();
            let key = state.key.as_ref().ok_or(Error::Closed)?;
            if !head.is(kind) || !state.passes.contains(&head.which) {
                return Err(Error::NotForUs);
            }
            head.begin(key.get(), kind, &self.run)
        };
        burn();
        envelope::pieces(context?, &mut from, &mut to, || self.is_open())
    }

    /// Opens an envelope that was closed for the order, before anybody knew this room. `handed` is the envelope
    /// for this room with the key of the order in it.
    pub fn open_with(
        &self,
        handed: impl Read,
        from: impl Read,
        mut to: impl Write,
    ) -> Result<u64, Error> {
        // It has room for all of it, so that no part stays behind where the list was before.
        let mut words = Zeroizing::new(Vec::with_capacity(envelope::PIECE));
        // Far more than it can hold.
        self.open_as(&KEY, handed.take(envelope::PIECE as u64), &mut *words)?;
        let handed: Handed = serde_json::from_slice(&words).map_err(|_| Error::Changed)?;
        if handed.order != self.order {
            return Err(Error::NotForUs);
        }
        let raw = Zeroizing::new(decode(handed.key).ok_or(Error::Changed)?);
        if raw.len() != 32 {
            return Err(Error::Changed);
        }
        let key = Locked::new(|| PrivateKey::from_bytes(&raw).expect("each 32 bytes are a key"))?;
        let mut from = BufReader::new(from);
        let head = Head::read(&mut from)?;
        if !head.is(&ORDER) || head.which != envelope::public_of(key.get()) {
            return Err(Error::NotForUs);
        }
        let context = head.begin(key.get(), &ORDER, &self.order);
        burn();
        envelope::pieces(context?, &mut from, &mut to, || self.is_open())
    }
}
