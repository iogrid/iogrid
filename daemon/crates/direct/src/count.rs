//! Counts what is charged by its amount: questions to an AI model. The bytes do not pass the service, so both
//! ends count by the same rule (docs/contracts/direct-v1.md, section 7), sign what they saw, and the service
//! charges what both have signed. This end serves on only while its calls are signed by the other one.

use std::collections::{BTreeSet, VecDeque};
use std::pin::Pin;
use std::sync::Arc;
use std::task::{Context, Poll};

use bytes::Bytes;
use hyper::body::{Frame, SizeHint};
use iogrid_workload_program::{Body, BodyError};
use parking_lot::Mutex;
use serde::Deserialize;
use sha2::{Digest, Sha256};

use crate::keys::{has_signed, Key};
use crate::records::Pipe;
use crate::words::{Message, COUNT};

/// Calls that the other end has not signed yet. A chat or two are always on their way.
const UNSIGNED: usize = 8;
/// How many statements are said again on a new pipe: a break may have lost them.
const SAID_AGAIN: usize = 64;
/// How many numbers of calls are remembered. A lower one than all of these is an old one.
const REMEMBERED: usize = 4096;

/// What is signed. The two certificates bind it to this one connection.
pub(crate) fn statement(tool: &[u8], home: &[u8], call: u64, units: u64, broken: bool) -> Vec<u8> {
    let mut b = b"iogrid-direct-count-1".to_vec();
    b.extend_from_slice(&Sha256::digest(tool));
    b.extend_from_slice(&Sha256::digest(home));
    b.extend_from_slice(&call.to_be_bytes());
    b.extend_from_slice(&units.to_be_bytes());
    b.push(u8::from(broken));
    b
}

pub(crate) fn chat_units(tokens_in: u64, tokens_out: u64) -> u64 {
    (tokens_in.div_ceil(1000) + 2 * tokens_out.div_ceil(1000)).max(1)
}

pub(crate) fn speech_units(input: &str) -> u64 {
    (10 * (input.chars().count() as u64).div_ceil(1000)).max(1)
}

/// The book of one session.
pub(crate) struct Tally {
    pub(crate) tool: Vec<u8>,
    pub(crate) key: Arc<Key>,
    book: Mutex<Book>,
}

#[derive(Default)]
struct Book {
    budget: u64,
    used: u64,
    /// The most that the calls under way may use.
    open: u64,
    seen: BTreeSet<u64>,
    oldest: u64,
    unsigned: BTreeSet<u64>,
    said: VecDeque<Message>,
    pipe: Option<Pipe>,
}

/// Why a call is not served. The other end then asks the service, which has the right words for its customer.
#[derive(Debug, PartialEq, Eq)]
pub(crate) struct NoCredit;

impl Tally {
    pub(crate) fn new(tool: Vec<u8>, key: Arc<Key>) -> Self {
        Self {
            tool,
            key,
            book: Mutex::default(),
        }
    }

    /// From now on it speaks through this pipe, and says the last things again.
    pub(crate) fn attach(&self, pipe: Pipe) {
        let mut book = self.book.lock();
        for m in &book.said {
            pipe.say(m);
        }
        book.pipe = Some(pipe);
    }

    pub(crate) fn budget(&self, units: u64) {
        self.book.lock().budget = units;
    }

    /// The other end's word about a call.
    pub(crate) fn hear(&self, m: &Message) {
        let what = statement(&self.tool, &self.key.cert, m.call, m.units, m.broken);
        if has_signed(&self.tool, &what, &m.signature) {
            self.book.lock().unsigned.remove(&m.call);
        }
    }

    /// Lets a call in that wants to use up to `most`, and says how much it may.
    pub(crate) fn begin(self: &Arc<Self>, call: u64, most: u64) -> Result<Call, NoCredit> {
        let mut book = self.book.lock();
        let left = book.budget.saturating_sub(book.used + book.open);
        if left == 0 || book.unsigned.len() >= UNSIGNED {
            return Err(NoCredit);
        }
        if call <= book.oldest || !book.seen.insert(call) {
            return Err(NoCredit); // its number was there before
        }
        if book.seen.len() > REMEMBERED {
            book.oldest = book.seen.pop_first().unwrap_or_default();
        }
        let most = most.min(left);
        book.open += most;
        Ok(Call {
            tally: self.clone(),
            call,
            most,
            done: false,
        })
    }
}

/// A call that is served now.
pub(crate) struct Call {
    tally: Arc<Tally>,
    call: u64,
    pub(crate) most: u64,
    done: bool,
}

impl Call {
    /// What it has used. `broken`: we have not seen its end.
    pub(crate) fn used(&mut self, units: u64, broken: bool) {
        if std::mem::replace(&mut self.done, true) {
            return;
        }
        let Tally { tool, key, book } = self.tally.as_ref();
        let signature = key.sign(&statement(tool, &key.cert, self.call, units, broken));
        let m = Message {
            call: self.call,
            units,
            broken,
            signature,
            ..Message::new(COUNT)
        };
        let mut book = book.lock();
        book.open -= self.most;
        book.used += units;
        if units > 0 {
            book.unsigned.insert(self.call);
        }
        if let Some(pipe) = &book.pipe {
            pipe.say(&m);
        }
        book.said.push_back(m);
        if book.said.len() > SAID_AGAIN {
            book.said.pop_front();
        }
    }
}

impl Drop for Call {
    fn drop(&mut self) {
        self.used(0, true);
    }
}

/// What a chat has used, read out of its answer while it passes: from a whole one, or from a stream of events,
/// where it comes in the last one before the end.
#[derive(Default)]
struct Usage {
    stream: bool,
    kept: Vec<u8>,
    units: Option<u64>,
    done: bool,
    /// Events with a piece of the answer.
    pieces: u64,
}

/// The most of an answer that is kept to read it.
const KEPT: usize = 8 << 20;

#[derive(Deserialize)]
struct Said {
    usage: Option<Tokens>,
    #[serde(default)]
    choices: Vec<serde::de::IgnoredAny>,
}

#[derive(Deserialize)]
struct Tokens {
    #[serde(default)]
    prompt_tokens: u64,
    #[serde(default)]
    completion_tokens: u64,
}

impl Usage {
    fn add(&mut self, mut piece: &[u8]) {
        while self.stream {
            let Some(end) = piece.iter().position(|b| *b == b'\n') else {
                break;
            };
            self.keep(&piece[..end]);
            piece = &piece[end + 1..];
            let line = std::mem::take(&mut self.kept);
            if let Some(event) = line.strip_prefix(b"data:") {
                self.read(event);
            }
        }
        self.keep(piece);
    }

    fn keep(&mut self, piece: &[u8]) {
        if self.kept.len() + piece.len() <= KEPT {
            self.kept.extend_from_slice(piece);
        }
    }

    fn read(&mut self, raw: &[u8]) {
        if raw.trim_ascii() == b"[DONE]" {
            self.done = true;
        } else if let Ok(said) = serde_json::from_slice::<Said>(raw) {
            self.pieces += u64::from(!said.choices.is_empty());
            if let Some(t) = said.usage {
                self.units = Some(chat_units(t.prompt_tokens, t.completion_tokens));
            }
        }
    }

    /// What was used, when the answer has come to its end. One that says nothing about it costs the least.
    fn end(&mut self) -> (u64, bool) {
        if !self.stream {
            let whole = std::mem::take(&mut self.kept);
            self.read(&whole);
        }
        match self.units {
            Some(units) => (units, false),
            None if self.stream && !self.done => (0, true),
            None => (1, false),
        }
    }
}

/// How an answer is counted.
pub(crate) enum Rule {
    /// By the tokens that the answer names. `asked` is the length of the question.
    Chat { stream: bool, asked: u64 },
    /// By the text that was asked for.
    Speech { units: u64 },
}

/// The body of an answer that is counted.
pub(crate) struct Counted {
    body: Body,
    call: Call,
    usage: Usage,
    rule: Rule,
}

impl Counted {
    pub(crate) fn new(body: Body, call: Call, rule: Rule) -> Self {
        let stream = matches!(rule, Rule::Chat { stream: true, .. });
        Self {
            body,
            call,
            usage: Usage {
                stream,
                ..Usage::default()
            },
            rule,
        }
    }
}

impl hyper::body::Body for Counted {
    type Data = Bytes;
    type Error = BodyError;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BodyError>>> {
        let this = &mut *self;
        let frame = std::task::ready!(Pin::new(&mut this.body).poll_frame(cx));
        match (&frame, &this.rule) {
            (Some(Ok(frame)), Rule::Chat { .. }) => {
                if let Some(piece) = frame.data_ref() {
                    this.usage.add(piece);
                }
                // The last piece of a body of a known length is its end, and nobody may ask for another.
                if this.body.is_end_stream() {
                    let (units, broken) = this.usage.end();
                    this.call.used(units, broken);
                }
            }
            (None, Rule::Chat { .. }) => {
                let (units, broken) = this.usage.end();
                this.call.used(units, broken);
            }
            (None, Rule::Speech { units }) => this.call.used(*units, false),
            (Some(Ok(_)), Rule::Speech { units }) if this.body.is_end_stream() => {
                this.call.used(*units, false);
            }
            (Some(Err(_)), _) => this.call.used(0, true),
            _ => {}
        }
        Poll::Ready(frame)
    }

    fn is_end_stream(&self) -> bool {
        self.body.is_end_stream()
    }

    fn size_hint(&self) -> SizeHint {
        self.body.size_hint()
    }
}

impl Drop for Counted {
    /// The customer went away before the end. He pays for what was read for him, by the usual four letters to a
    /// token, and for the pieces that he got.
    fn drop(&mut self) {
        let units = match self.rule {
            Rule::Chat { asked, .. } => chat_units(asked / 4, self.usage.pieces),
            Rule::Speech { units } => units,
        };
        self.call.used(units, false);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::Value;

    const EXAMPLES: &str = include_str!("../../../../docs/contracts/direct-v1/vectors.json");

    #[test]
    fn both_ends_count_alike() {
        let examples: Value = serde_json::from_str(EXAMPLES).unwrap();
        for one in examples["chats"].as_array().unwrap() {
            let answer = one["answer"].as_str().unwrap().as_bytes();
            let expected = one["units"].as_u64().unwrap();
            for size in [1, 7, answer.len()] {
                let mut usage = Usage {
                    stream: one["stream"].as_bool().unwrap(),
                    ..Usage::default()
                };
                for piece in answer.chunks(size) {
                    usage.add(piece);
                }
                let (units, broken) = usage.end();
                assert_eq!(
                    (units, !broken),
                    (expected, one["whole"].as_bool().unwrap()),
                    "{one}"
                );
            }
        }
        for one in examples["speech"].as_array().unwrap() {
            let text = one["letter"]
                .as_str()
                .unwrap()
                .repeat(one["times"].as_u64().unwrap() as usize);
            assert_eq!(speech_units(&text), one["units"].as_u64().unwrap(), "{one}");
        }
        let s = &examples["statement"];
        let hex: String = statement(
            s["tool"].as_str().unwrap().as_bytes(),
            s["home"].as_str().unwrap().as_bytes(),
            s["call"].as_u64().unwrap(),
            s["units"].as_u64().unwrap(),
            s["broken"].as_bool().unwrap(),
        )
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
        assert_eq!(hex, s["signed"].as_str().unwrap());
    }

    fn book(budget: u64) -> (Arc<Tally>, Key) {
        let tool = Key::new().unwrap();
        let tally = Arc::new(Tally::new(
            tool.cert.to_vec(),
            Arc::new(Key::new().unwrap()),
        ));
        tally.budget(budget);
        (tally, tool)
    }

    #[test]
    fn nothing_is_served_beyond_the_budget() {
        let (tally, tool) = book(10);
        let mut first = tally.begin(1, 8).unwrap();
        assert_eq!(tally.begin(2, 8).unwrap().most, 2);
        first.used(10, false);
        assert!(tally.begin(3, 1).is_err());
        tally.budget(20);
        assert!(tally.begin(1, 1).is_err(), "a number counts once");
        assert!(tally.begin(4, 1).is_ok());
        drop(tool);
    }

    #[test]
    fn an_end_that_signs_nothing_is_not_served_on() {
        let (tally, tool) = book(1000);
        for call in 1..=UNSIGNED as u64 {
            tally.begin(call, 1).unwrap().used(1, false);
        }
        assert!(tally.begin(90, 1).is_err());
        let mut m = Message {
            call: 1,
            units: 1,
            signature: tally
                .key
                .sign(&statement(&tally.tool, &tally.key.cert, 1, 1, false)),
            ..Message::new(COUNT)
        };
        tally.hear(&m); // signed by the wrong one
        assert!(tally.begin(91, 1).is_err());
        m.signature = tool.sign(&statement(&tally.tool, &tally.key.cert, 1, 1, false));
        tally.hear(&m);
        assert!(tally.begin(92, 1).is_ok());
    }
}
