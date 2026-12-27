//! Counts what is charged by its amount: questions to an AI model. The bytes do not pass the service, so both
//! ends count by the same rule (docs/contracts/direct-v1.md, section 7), sign what they saw, and the service
//! charges the smaller of the two. What only one end has signed costs nothing, so this end serves on only while
//! its calls are signed by the other one.

use std::collections::{BTreeMap, BTreeSet, HashMap, VecDeque};
use std::pin::Pin;
use std::sync::Arc;
use std::task::{Context, Poll};

use bytes::Bytes;
use hyper::body::{Frame, SizeHint};
use iogrid_workload_program::{Body, BodyError};
use parking_lot::Mutex;
use serde::Deserialize;
use sha2::{Digest, Sha256};
use tokio::sync::OwnedSemaphorePermit;

use crate::keys::{has_signed, Key};
use crate::records::Pipe;
use crate::words::{Message, COUNT};

/// Calls that the other end has not signed, or with fewer units than this one. A chat or two are always on their
/// way.
const UNSIGNED: usize = 8;
/// How many statements are said again on a new pipe: a break may have lost them.
const SAID_AGAIN: usize = 64;
/// How many numbers of calls are remembered. A lower one than all of these is an old one.
const REMEMBERED: usize = 4096;

/// What is signed. The two certificates bind it to this one connection.
pub(crate) fn statement(tool: &[u8], home: &[u8], call: u64, units: u64) -> Vec<u8> {
    let mut b = b"iogrid-direct-count-1".to_vec();
    b.extend_from_slice(&Sha256::digest(tool));
    b.extend_from_slice(&Sha256::digest(home));
    b.extend_from_slice(&call.to_be_bytes());
    b.extend_from_slice(&units.to_be_bytes());
    b
}

pub(crate) fn chat_units(tokens_in: u64, tokens_out: u64) -> u64 {
    let out = tokens_out.div_ceil(1000).saturating_mul(2);
    tokens_in.div_ceil(1000).saturating_add(out).max(1)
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
    /// How much may be open at a time: under way, or not signed by the other end.
    budget: u64,
    /// The calls under way.
    open: HashMap<u64, Open>,
    /// What the other end has not signed of the calls that are over.
    owed: BTreeMap<u64, u64>,
    seen: BTreeSet<u64>,
    oldest: u64,
    said: VecDeque<Message>,
    pipe: Option<Pipe>,
}

struct Open {
    /// The most that it may use.
    most: u64,
    /// What the other end has signed already: its word may be here before we see that it went away.
    signed: u64,
}

impl Book {
    fn left(&self) -> u64 {
        let open: u64 = self.open.values().map(|o| o.most).sum();
        let owed: u64 = self.owed.values().sum();
        self.budget.saturating_sub(open.saturating_add(owed))
    }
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

    /// From now on it speaks through this pipe, and says the last things again. The service takes each once.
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

    /// The other end's word about a call. It counts only for one that this end knows, and as far as it goes.
    pub(crate) fn hear(&self, m: &Message) {
        let is_known =
            |book: &Book| book.owed.contains_key(&m.call) || book.open.contains_key(&m.call);
        if !is_known(&self.book.lock()) {
            return;
        }
        let what = statement(&self.tool, &self.key.cert, m.call, m.units);
        if !has_signed(&self.tool, &what, &m.signature) {
            return;
        }
        let mut book = self.book.lock();
        if let Some(open) = book.open.get_mut(&m.call) {
            open.signed = m.units;
        } else if book.owed.get(&m.call).is_some_and(|ours| m.units >= *ours) {
            book.owed.remove(&m.call);
        }
    }

    /// Lets a call in that uses at least `least`. Nothing of it needs to be here yet but its number.
    pub(crate) fn begin(self: &Arc<Self>, call: u64, least: u64) -> Result<Call, NoCredit> {
        let mut book = self.book.lock();
        if book.left() < least || book.owed.len() >= UNSIGNED {
            return Err(NoCredit);
        }
        if call <= book.oldest || !book.seen.insert(call) {
            return Err(NoCredit); // its number was there before
        }
        if book.seen.len() > REMEMBERED {
            book.oldest = book.seen.pop_first().unwrap_or_default();
        }
        book.open.insert(
            call,
            Open {
                most: least,
                signed: 0,
            },
        );
        Ok(Call {
            tally: self.clone(),
            call,
            room: None,
            done: false,
        })
    }
}

/// A call that is served now.
pub(crate) struct Call {
    tally: Arc<Tally>,
    call: u64,
    /// Its part of the memory for all questions.
    room: Option<OwnedSemaphorePermit>,
    done: bool,
}

impl Call {
    pub(crate) fn hold(&mut self, more: OwnedSemaphorePermit) {
        match &mut self.room {
            Some(room) => room.merge(more),
            none => *none = Some(more),
        }
    }

    /// Asks for up to `most` units for this call, and returns how many it may use.
    pub(crate) fn may_use(&mut self, most: u64) -> u64 {
        let mut book = self.tally.book.lock();
        let had = book.open.get(&self.call).map_or(0, |o| o.most);
        let may = most.min(book.left().saturating_add(had));
        if let Some(open) = book.open.get_mut(&self.call) {
            open.most = may;
        }
        may
    }

    /// What it has used. A call that brought nothing is over without a word.
    pub(crate) fn used(&mut self, units: u64) {
        if std::mem::replace(&mut self.done, true) {
            return;
        }
        self.room = None;
        let Tally { tool, key, book } = self.tally.as_ref();
        let signature = match units {
            0 => Vec::new(),
            _ => key.sign(&statement(tool, &key.cert, self.call, units)),
        };
        let mut book = book.lock();
        let signed = book.open.remove(&self.call).map_or(0, |o| o.signed);
        if units == 0 {
            return;
        }
        if signed < units {
            book.owed.insert(self.call, units);
        }
        let m = Message {
            call: self.call,
            units,
            signature,
            ..Message::new(COUNT)
        };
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
        self.used(0);
    }
}

/// Tokens that a model puts around the messages.
const OF_ITS_FORM: u64 = 500;

/// What is known of a chat before its answer. Both ends know the same, so an answer that names more than its
/// question can have used costs no more than that.
#[derive(Debug, Clone, Copy)]
pub(crate) struct Asked {
    /// The bytes of the question: more than it has tokens.
    pub(crate) letters: u64,
    /// How many tokens the answer may have.
    pub(crate) tokens: u64,
}

impl Asked {
    pub(crate) fn most(&self) -> u64 {
        chat_units(self.letters.saturating_add(OF_ITS_FORM), self.tokens)
    }

    fn units(&self, said: &Tokens) -> u64 {
        let most_in = self.letters.saturating_add(OF_ITS_FORM);
        chat_units(
            said.prompt_tokens.min(most_in),
            said.completion_tokens.min(self.tokens),
        )
    }

    /// What a stream has used that did not say it: what was read, by the usual four letters to a token, and the
    /// pieces that were sent.
    fn units_by(&self, pieces: u64) -> u64 {
        chat_units(self.letters / 4, pieces)
    }
}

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

/// What a whole answer to a chat has used. Without a count it is none.
pub(crate) fn of_whole(answer: &[u8], asked: Asked) -> Option<u64> {
    let said: Said = serde_json::from_slice(answer).ok()?;
    said.usage.map(|t| asked.units(&t))
}

/// Reads a stream of events while it passes. How much it has used comes in the last event before the end.
pub(crate) struct Events {
    asked: Asked,
    line: Vec<u8>,
    units: Option<u64>,
    /// Events with a piece of the answer.
    pieces: u64,
    /// The stream has said that it is whole.
    done: bool,
}

/// The longest line of a stream. One piece of an answer is far shorter.
pub(crate) const LINE: usize = 1 << 20;

impl Events {
    pub(crate) fn new(asked: Asked) -> Self {
        Self {
            asked,
            line: Vec::new(),
            units: None,
            pieces: 0,
            done: false,
        }
    }

    /// False: this is no stream of events, and nobody could count it.
    fn add(&mut self, mut piece: &[u8]) -> bool {
        while let Some(end) = piece.iter().position(|b| *b == b'\n') {
            if self.line.len() + end > LINE {
                return false;
            }
            self.line.extend_from_slice(&piece[..end]);
            piece = &piece[end + 1..];
            let line = std::mem::take(&mut self.line);
            if let Some(event) = line.strip_prefix(b"data:") {
                self.read(event);
            }
        }
        self.line.extend_from_slice(piece);
        self.line.len() <= LINE
    }

    fn read(&mut self, raw: &[u8]) {
        if raw.trim_ascii() == b"[DONE]" {
            self.done = true;
        } else if let Ok(said) = serde_json::from_slice::<Said>(raw) {
            self.pieces += u64::from(!said.choices.is_empty());
            if let Some(t) = said.usage {
                self.units = Some(self.asked.units(&t));
            }
        }
    }

    /// What was used until now. A stream that `ended` before it was whole broke off here, and costs nothing.
    fn units(&self, ended: bool) -> u64 {
        if ended && !self.done {
            return 0;
        }
        self.units
            .unwrap_or_else(|| self.asked.units_by(self.pieces))
    }
}

/// How an answer is counted.
pub(crate) enum Rule {
    /// By what a stream says.
    Stream(Events),
    /// It is known before the answer goes out.
    Known(u64),
}

impl Rule {
    fn units(&self, ended: bool) -> u64 {
        match self {
            Self::Stream(events) => events.units(ended),
            Self::Known(units) => *units,
        }
    }
}

/// The body of an answer that is counted.
pub(crate) struct Counted {
    body: Body,
    call: Call,
    rule: Rule,
}

impl Counted {
    pub(crate) fn new(body: Body, call: Call, rule: Rule) -> Self {
        Self { body, call, rule }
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
        match (&frame, &mut this.rule) {
            (Some(Ok(frame)), rule) => {
                if let (Some(piece), Rule::Stream(events)) = (frame.data_ref(), rule) {
                    if !events.add(piece) {
                        this.call.used(0);
                        return Poll::Ready(Some(Err("no stream of events".into())));
                    }
                }
                // The last piece of a body of a known length is its end, and nobody may ask for another.
                if this.body.is_end_stream() {
                    this.call.used(this.rule.units(true));
                }
            }
            (None, rule) => this.call.used(rule.units(true)),
            // The answer broke off here: half of one costs nothing.
            (Some(Err(_)), _) => this.call.used(0),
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
    /// The customer went away before the end, and pays for what is done.
    fn drop(&mut self) {
        self.call.used(self.rule.units(false));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use http_body_util::{BodyExt, Full};
    use serde_json::Value;

    const EXAMPLES: &str = include_str!("../../../../docs/contracts/direct-v1/vectors.json");

    #[test]
    fn both_ends_count_alike() {
        let examples: Value = serde_json::from_str(EXAMPLES).unwrap();
        for one in examples["chats"].as_array().unwrap() {
            let answer = one["answer"].as_str().unwrap().as_bytes();
            let expected = one["units"].as_u64().unwrap();
            let asked = Asked {
                letters: one["letters"].as_u64().unwrap(),
                tokens: one["tokens"].as_u64().unwrap(),
            };
            if !one["stream"].as_bool().unwrap() {
                assert_eq!(of_whole(answer, asked).unwrap_or(0), expected, "{one}");
                continue;
            }
            for size in [1, 7, answer.len().max(1)] {
                let mut events = Events::new(asked);
                for piece in answer.chunks(size) {
                    assert!(events.add(piece));
                }
                assert_eq!(events.units(true), expected, "{one}");
                assert_eq!(events.units(false), one["left"].as_u64().unwrap(), "{one}");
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

    /// The other end signs.
    fn sign(tally: &Tally, by: &Key, call: u64, units: u64) {
        tally.hear(&Message {
            call,
            units,
            signature: by.sign(&statement(&tally.tool, &tally.key.cert, call, units)),
            ..Message::new(COUNT)
        });
    }

    fn call(tally: &Arc<Tally>, number: u64, units: u64) -> Result<(), NoCredit> {
        tally.begin(number, 1).map(|mut c| c.used(units))
    }

    #[test]
    fn nothing_is_served_beyond_the_budget() {
        let (tally, tool) = book(10);
        let mut first = tally.begin(1, 1).unwrap();
        assert_eq!(first.may_use(8), 8);
        let mut second = tally.begin(2, 1).unwrap();
        assert_eq!(second.may_use(8), 2);
        assert!(tally.begin(3, 1).is_err());
        second.used(0);
        first.used(10);
        assert!(tally.begin(4, 1).is_err(), "what is not signed is open");
        sign(&tally, &tool, 1, 10);
        assert!(tally.begin(1, 1).is_err(), "a number counts once");
        assert!(tally.begin(5, 11).is_err());
        assert!(tally.begin(5, 10).is_ok());
    }

    #[test]
    fn an_end_that_signs_nothing_is_not_served_on() {
        let (tally, tool) = book(1000);
        for number in 1..=UNSIGNED as u64 {
            call(&tally, number, 1).unwrap();
        }
        assert!(call(&tally, 90, 1).is_err());
        sign(&tally, &tally.key, 1, 1); // signed by the wrong one
        assert!(call(&tally, 91, 1).is_err());
        sign(&tally, &tool, 1, 1);
        assert!(call(&tally, 92, 1).is_ok());
    }

    /// A word about fewer units, or about a call that this end does not know, is no word.
    #[test]
    fn an_end_that_signs_less_or_too_early_is_not_served_on() {
        let (tally, tool) = book(1000);
        for number in 1..=2 * UNSIGNED as u64 {
            sign(&tally, &tool, number, 9); // before the call
        }
        for number in 1..=UNSIGNED as u64 {
            call(&tally, number, 9).unwrap();
            sign(&tally, &tool, number, 1);
        }
        assert!(call(&tally, 90, 1).is_err());
    }

    /// Who hangs up may say so before this end has seen it.
    #[test]
    fn a_word_that_comes_before_the_end_of_its_call_counts() {
        let (tally, tool) = book(1000);
        for number in 1..=2 * UNSIGNED as u64 {
            let mut c = tally.begin(number, 1).unwrap();
            sign(&tally, &tool, number, 3);
            c.used(3);
        }
        assert!(tally.book.lock().owed.is_empty());
    }

    /// A call that brought nothing is no claim.
    #[test]
    fn nothing_is_not_said() {
        let (tally, _tool) = book(1000);
        for number in 1..=2 * UNSIGNED as u64 {
            call(&tally, number, 0).unwrap();
        }
        assert!(tally.book.lock().said.is_empty());
    }

    /// What nobody can count is not given away: it breaks off.
    #[tokio::test]
    async fn a_line_without_an_end_breaks_off() {
        let (tally, _tool) = book(1000);
        let asked = Asked {
            letters: 10,
            tokens: 10,
        };
        let endless = Bytes::from(vec![b'x'; LINE + 1]);
        let body: Body = Full::new(endless).map_err(|e| match e {}).boxed();
        let call = tally.begin(1, 1).unwrap();
        let counted = Counted::new(body, call, Rule::Stream(Events::new(asked)));
        assert!(counted.collect().await.is_err());
        assert!(tally.book.lock().owed.is_empty());
    }
}
