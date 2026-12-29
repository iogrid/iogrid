//! The service: letting iPhones in, and answering them.

use std::io;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use iogrid_line::{Helps, Place, Said, Wish};
use iogrid_pass::{burn, close, decode, encode};
use parking_lot::Mutex;
use rand::rngs::OsRng;
use rand::RngCore;
use ring::hmac;
use ring::signature::{UnparsedPublicKey, ED25519};
use serde::{Deserialize, Serialize};
use tokio::sync::watch;
use tokio::time::timeout;
use zeroize::Zeroizing;

use crate::state::{remove, On, Questions, FILE};
use crate::words;

/// So many iPhones are let in.
pub const MOST_PHONES: usize = 5;
/// So long a code is good, once.
const CODE_IS_GOOD: Duration = Duration::from_secs(5 * 60);
/// The most bytes of a question.
const MAX_QUESTION: usize = 1 << 10;
/// How far the clock of an iPhone may be from ours, in seconds.
const APART: u64 = 30;
/// How long a nonce is known. A question is refused by its time long before that.
const NONCE_IS_KNOWN: Duration = Duration::from_secs(2 * 60);
/// What one iPhone may ask from its first question on, and how long it waits after the last of them. Somebody who
/// waits for a code of Apple on another device needs some minutes.
const QUESTIONS: u32 = 40;
const QUESTIONS_WITHIN: Duration = Duration::from_secs(30 * 60);
const THEN_WAITS: Duration = Duration::from_secs(10 * 60);
/// What the Mac has to say its values, with the time that a question waits for the one before.
const WITHIN: Duration = Duration::from_secs(10);
/// The most bytes of the values. An answer has 8 KB at most.
pub const MAX_VALUES: usize = 4 << 10;

/// Why there is no answer: contract, section 5.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum No {
    /// This iPhone is not let in, or its signature is wrong, or the code is not good any more.
    NotLetIn,
    /// The two clocks are too far apart.
    Clock,
    /// Switched off or paused.
    Off,
    /// This macOS does not give it.
    Macos,
    /// Too many questions.
    Enough,
    /// It cannot be read, or is too long.
    Question,
    /// Everything else. Never why: a reason could hold a value.
    Failed,
}

impl No {
    /// Of HTTP.
    pub fn status(self) -> u16 {
        match self {
            Self::Question => 400,
            Self::NotLetIn => 403,
            Self::Clock => 409,
            Self::Off => 423,
            Self::Macos => 426,
            Self::Enough => 429,
            Self::Failed => 502,
        }
    }

    /// The word of the contract.
    pub fn code(self) -> &'static str {
        match self {
            Self::NotLetIn => "not_let_in",
            Self::Clock => "clock",
            Self::Off => "off",
            Self::Macos => "macos",
            Self::Enough => "enough",
            Self::Question => "bad_question",
            Self::Failed => "mac_failed",
        }
    }

    /// For the person with the iPhone.
    fn message(self) -> &'static str {
        match self {
            Self::NotLetIn => "Connect this iPhone at your Mac.",
            Self::Clock => "The clock of the iPhone or of the Mac is wrong.",
            Self::Off => "Help with signing in is switched off or paused at your Mac.",
            Self::Macos => "The macOS of your Mac does not give what is needed.",
            Self::Enough => "Try again in ten minutes.",
            Self::Question => "The question did not arrive whole. Ask again.",
            Self::Failed => "Your Mac could not say it.",
        }
    }

    /// The body of the answer.
    pub fn body(self) -> String {
        serde_json::json!({"error": {"code": self.code(), "message": self.message()}}).to_string()
    }
}

/// Asks the system of this Mac.
#[async_trait]
pub trait ThisMac: Send + Sync + 'static {
    /// The nine values of now: the JSON of the contract, section 4, in memory that is wiped. [`No::Macos`] or
    /// [`No::Failed`], and never why.
    async fn values(&self) -> Result<Zeroizing<Vec<u8>>, No>;
}

/// The time, twice: that of the world, which somebody can set, and one that only runs.
#[derive(Clone, Copy)]
pub(crate) struct Now {
    /// Seconds since 1970.
    pub(crate) time: u64,
    pub(crate) runs: Duration,
}

pub(crate) type Clock = Box<dyn Fn() -> Now + Send + Sync>;

fn clock() -> Now {
    Now {
        time: u64::try_from(chrono::Utc::now().timestamp()).unwrap_or_default(),
        runs: iogrid_pass::now(),
    }
}

/// See the crate.
pub struct Help {
    file: PathBuf,
    mac: Arc<dyn ThisMac>,
    paused: Box<dyn Fn() -> bool + Send + Sync>,
    clock: Clock,
    state: Mutex<State>,
    place: watch::Sender<Option<Place>>,
    /// The Mac is asked for one question after the other.
    one: tokio::sync::Mutex<()>,
}

#[derive(Default)]
struct State {
    on: Option<On>,
    code: Option<Code>,
    joined: Option<Joined>,
    /// Those of questions with a good signature only.
    nonces: Vec<([u8; 16], Duration)>,
}

/// What the QR code holds beside the place and the key.
struct Code {
    secret: Zeroizing<[u8; 32]>,
    until: Duration,
}

/// Who was let in last: the answer to that can get lost on the way, and is given again as long as the code would
/// have been good.
struct Joined {
    phone: [u8; 32],
    /// ioGrid has carried it, so it is no secret.
    proof: [u8; 32],
    until: Duration,
}

/// How it is, for the page at this Mac. It has no `Debug`: there are keys in it.
#[derive(Clone, Serialize)]
pub struct Seen {
    /// Whether the service is on.
    pub on: bool,
    /// Whether the owner or ioGrid has paused this Mac.
    pub paused: bool,
    /// Whether a code waits for an iPhone.
    pub waits: bool,
    /// Those that are let in, the oldest first.
    pub phones: Vec<Phone>,
    /// The minute in which it helped last, in seconds since 1970.
    pub helped: Option<u64>,
}

impl Seen {
    /// One line for `iogridd status`; `None` while it is off.
    pub fn words(&self) -> Option<String> {
        let phones = match self.phones.len() {
            0 => "no iPhone is let in".into(),
            1 => "1 iPhone is let in".into(),
            more => format!("{more} iPhones are let in"),
        };
        let helped = self.helped.and_then(|at| {
            let at = chrono::DateTime::from_timestamp(i64::try_from(at).ok()?, 0)?;
            let at = at.with_timezone(&chrono::Local);
            Some(
                at.format(", it helped last on %Y-%m-%d at %H:%M")
                    .to_string(),
            )
        });
        self.on
            .then(|| format!("on, {phones}{}", helped.unwrap_or_default()))
    }
}

/// One iPhone in [`Seen`].
#[derive(Clone, Serialize)]
pub struct Phone {
    /// Its public key, by which [`Help::take_out`] knows it.
    pub key: String,
    /// The day on which it was let in: `2026-12-29`.
    pub day: String,
}

#[derive(Deserialize)]
struct Join {
    v: u8,
    phone: String,
    proof: String,
}

#[derive(Deserialize)]
struct Question {
    v: u8,
    phone: String,
    time: u64,
    nonce: String,
    fresh: String,
    sig: String,
}

/// A question that is good, and what its answer is bound to.
struct Asked {
    place: Place,
    phone: [u8; 32],
    nonce: [u8; 16],
    fresh: [u8; 32],
}

/// It says of no text what is wrong with it.
fn read<'a, T: Deserialize<'a>>(body: &'a [u8]) -> Result<T, No> {
    if body.len() > MAX_QUESTION {
        return Err(No::Question);
    }
    serde_json::from_slice(body).map_err(|_| No::Question)
}

fn bytes<const N: usize>(text: &str) -> Result<[u8; N], No> {
    decode(text)
        .and_then(|b| b.try_into().ok())
        .ok_or(No::Question)
}

impl Help {
    /// As the state folder says. `paused` says whether this Mac is paused now.
    pub fn open(
        state_dir: &Path,
        mac: Arc<dyn ThisMac>,
        paused: impl Fn() -> bool + Send + Sync + 'static,
    ) -> Self {
        Self::with(state_dir, mac, Box::new(paused), Box::new(clock))
    }

    pub(crate) fn with(
        state_dir: &Path,
        mac: Arc<dyn ThisMac>,
        paused: Box<dyn Fn() -> bool + Send + Sync>,
        clock: Clock,
    ) -> Self {
        let file = state_dir.join(FILE);
        let on = On::read(&file).unwrap_or_else(|e| {
            tracing::warn!(error = %e, "help with signing in stays off: its settings cannot be read");
            None
        });
        Self {
            file,
            mac,
            paused,
            clock,
            place: watch::Sender::new(on.as_ref().map(|on| on.place.clone())),
            state: Mutex::new(State {
                on,
                ..State::default()
            }),
            one: tokio::sync::Mutex::default(),
        }
    }

    /// Where it is to be found, while it is on. Only a real change is announced: with each one the line opens
    /// anew, and what is open on the older one has to end.
    pub fn place(&self) -> watch::Receiver<Option<Place>> {
        self.place.subscribe()
    }

    /// How it is.
    pub fn see(&self) -> Seen {
        let now = (self.clock)();
        let state = self.state.lock();
        let on = state.on.as_ref();
        let phones = on.map(|on| on.phones.iter());
        Seen {
            on: on.is_some(),
            paused: (self.paused)(),
            waits: state.code.as_ref().is_some_and(|c| now.runs < c.until),
            phones: phones
                .into_iter()
                .flatten()
                .map(|p| Phone {
                    key: encode(&p.key),
                    day: p.day.clone(),
                })
                .collect(),
            helped: on.and_then(|on| on.helped),
        }
    }

    /// Switches it on, with a new key and a new place, or off for good. Off counts at once, also when the file
    /// cannot be taken away: then the error says so, because it would be on again after the next start.
    pub fn switch(&self, on: bool) -> io::Result<()> {
        let mut state = self.state.lock();
        if !on {
            *state = State::default();
            self.place.send_if_modified(|place| place.take().is_some());
            remove(&self.file)?;
            tracing::info!("help with signing in is switched off");
            return Ok(());
        }
        if state.on.is_none() {
            let new = On::new()?;
            new.write(&self.file)?;
            self.place.send_replace(Some(new.place.clone()));
            state.on = Some(new);
            tracing::info!("help with signing in is switched on");
        }
        Ok(())
    }

    /// The text of a QR code that lets one iPhone in. The one before is not good any more. `None`: the service is
    /// off, or as many are let in as it takes.
    pub fn invite(&self) -> Option<Zeroizing<String>> {
        let mut secret = Zeroizing::new([0; 32]);
        OsRng.fill_bytes(&mut *secret);
        self.invite_with(secret)
    }

    pub(crate) fn invite_with(&self, secret: Zeroizing<[u8; 32]>) -> Option<Zeroizing<String>> {
        let until = (self.clock)().runs + CODE_IS_GOOD;
        let mut state = self.state.lock();
        let on = state
            .on
            .as_ref()
            .filter(|on| on.phones.len() < MOST_PHONES)?;
        let text = Zeroizing::new(format!(
            "iogrid-help:1:{}:{}:{}",
            on.place.as_str(),
            encode(&on.public),
            *Zeroizing::new(encode(&*secret)),
        ));
        state.code = Some(Code { secret, until });
        Some(text)
    }

    /// Takes an iPhone out, by its key in [`Seen`]. It counts at once.
    pub fn take_out(&self, key: &str) -> io::Result<()> {
        let mut state = self.state.lock();
        let Some(on) = state.on.as_mut() else {
            return Ok(());
        };
        on.phones.retain(|p| encode(&p.key) != key);
        on.write(&self.file)
    }

    /// Whether anybody is answered now, and at this place.
    fn is_here<'a>(&self, state: &'a mut State, place: &str) -> Result<&'a mut On, No> {
        let on = state.on.as_mut().filter(|on| on.place.as_str() == place);
        on.filter(|_| !(self.paused)()).ok_or(No::Off)
    }

    /// Lets the iPhone in that has seen the code. The answer is JSON: contract, section 2.
    pub fn join(&self, place: &str, body: &[u8]) -> Result<String, No> {
        let now = (self.clock)();
        let mut state = self.state.lock();
        self.is_here(&mut state, place)?;
        let ask: Join = read(body)?;
        let phone: [u8; 32] = bytes(&ask.phone)?;
        let proof: [u8; 32] = bytes(&ask.proof)?;
        if ask.v != 1 {
            return Err(No::Question);
        }
        let state = &mut *state;
        let Some(on) = &mut state.on else {
            return Err(No::Off);
        };
        let answer = |on: &On| {
            let sig = encode(&on.sign(&words::joined(&on.place, &phone)));
            Ok(serde_json::json!({"v": 1, "sig": sig}).to_string())
        };
        state.joined.take_if(|last| now.runs >= last.until);
        let last = state.joined.as_ref();
        if last.is_some_and(|last| last.phone == phone && last.proof == proof)
            && on.phone(&phone).is_some()
        {
            return answer(on);
        }
        let Some(code) = &state.code else {
            return Err(No::NotLetIn);
        };
        // Who guesses takes the code from nobody.
        let secret = hmac::Key::new(hmac::HMAC_SHA256, &*code.secret);
        let has_seen_it =
            hmac::verify(&secret, &words::join(&on.place, &on.public, &phone), &proof);
        burn();
        if now.runs >= code.until || has_seen_it.is_err() {
            return Err(No::NotLetIn);
        }
        let until = code.until;
        state.code = None;
        let day = chrono::Local::now().format("%Y-%m-%d").to_string();
        on.phones.retain(|p| p.key != phone);
        on.phones.push(crate::state::Phone {
            key: phone,
            day,
            questions: None,
        });
        if on.write(&self.file).is_err() {
            on.phones.pop();
            tracing::warn!("an iPhone was not let in: this Mac could not store it");
            return Err(No::Failed);
        }
        state.joined = Some(Joined {
            phone,
            proof,
            until,
        });
        answer(on)
    }

    /// Answers a question with the bytes of the contract, section 4.
    pub async fn ask(&self, place: &str, body: &[u8]) -> Result<Vec<u8>, No> {
        let asked = self.may_ask(place, body)?;
        let values = timeout(WITHIN, async {
            let _one = self.one.lock().await;
            self.mac.values().await
        });
        let values = values.await.map_err(|_| No::Failed)??;
        if values.is_empty() || values.len() > MAX_VALUES {
            return Err(No::Failed);
        }
        let now = (self.clock)();
        let mut state = self.state.lock();
        // Off, a pause and taking an iPhone out count at once, so also for a question that is under way.
        let on = self.is_here(&mut state, asked.place.as_str())?;
        on.phone(&asked.phone).ok_or(No::NotLetIn)?;
        let answer = seal(on, &asked, &values)?;
        // The page says the minute, so it is written down once in each.
        let minute = Some(now.time - now.time % 60);
        if on.helped != minute {
            on.helped = minute;
            if on.write(&self.file).is_err() {
                tracing::warn!("this Mac could not store when it helped last");
            }
        }
        Ok(answer)
    }

    /// Contract, section 3: all that has to hold before the Mac is asked.
    fn may_ask(&self, place: &str, body: &[u8]) -> Result<Asked, No> {
        let now = (self.clock)();
        let mut state = self.state.lock();
        self.is_here(&mut state, place)?;
        let ask: Question = read(body)?;
        let phone: [u8; 32] = bytes(&ask.phone)?;
        let nonce: [u8; 16] = bytes(&ask.nonce)?;
        let fresh: [u8; 32] = bytes(&ask.fresh)?;
        let sig: [u8; 64] = bytes(&ask.sig)?;
        if ask.v != 1 {
            return Err(No::Question);
        }
        let state = &mut *state;
        let on = state.on.as_mut().ok_or(No::Off)?;
        let place = on.place.clone();
        let its = on.phone(&phone).ok_or(No::NotLetIn)?;
        UnparsedPublicKey::new(&ED25519, &phone)
            .verify(&words::ask(&place, ask.time, &nonce, &fresh), &sig)
            .map_err(|_| No::NotLetIn)?;
        // From here on it is really this iPhone.
        if now.time.abs_diff(ask.time) > APART {
            return Err(No::Clock);
        }
        state
            .nonces
            .retain(|(_, came)| now.runs < *came + NONCE_IS_KNOWN);
        // Somebody on the way has sent the question twice. That says nothing about the iPhone.
        if state.nonces.iter().any(|(known, _)| *known == nonce) {
            return Err(No::Failed);
        }
        count(&mut its.questions, now.runs)?;
        state.nonces.push((nonce, now.runs));
        Ok(Asked {
            place,
            phone,
            nonce,
            fresh,
        })
    }
}

#[async_trait]
impl Helps for Help {
    fn place(&self) -> watch::Receiver<Option<Place>> {
        Help::place(self)
    }

    async fn answer(&self, wish: Wish, place: &str, question: &[u8]) -> Said {
        let said = match wish {
            Wish::Join => self.join(place, question).map(|a| (true, a.into_bytes())),
            Wish::Ask => self.ask(place, question).await.map(|a| (false, a)),
        };
        // More than this gets into no log.
        match said {
            Ok((is_json, body)) => {
                tracing::info!(?wish, "an iPhone was answered");
                Said {
                    status: 200,
                    is_json,
                    body,
                }
            }
            Err(no) => {
                tracing::info!(?wish, why = no.code(), "an iPhone was not answered");
                Said {
                    status: no.status(),
                    is_json: true,
                    body: no.body().into_bytes(),
                }
            }
        }
    }
}

/// Counts one more question of an iPhone, if it may ask now.
fn count(questions: &mut Option<Questions>, now: Duration) -> Result<(), No> {
    let counts = |q: &Questions| match q.full {
        Some(full) => now < full + THEN_WAITS,
        None => now <= q.first + QUESTIONS_WITHIN,
    };
    let q = match questions {
        Some(q) if counts(q) => q,
        // The first one, or the first of a new count.
        _ => questions.insert(Questions {
            first: now,
            count: 0,
            full: None,
        }),
    };
    if q.full.is_some() {
        return Err(No::Enough);
    }
    q.count += 1;
    if q.count == QUESTIONS {
        q.full = Some(now);
    }
    Ok(())
}

/// Closes the values for the key that this question has brought, and signs that.
fn seal(on: &On, asked: &Asked, values: &[u8]) -> Result<Vec<u8>, No> {
    let (place, nonce, fresh) = (&asked.place, &asked.nonce, &asked.fresh);
    let (key, closed) =
        close(fresh, &words::info(place, nonce, fresh), values).ok_or(No::Failed)?;
    let sig = on.sign(&words::answer(place, nonce, fresh, &key, &closed));
    Ok([&words::MARK[..], &key, &sig, &closed].concat())
}
