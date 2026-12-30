//! The iPhone's end is made up here. `docs/contracts/sign-in-help-v1/vectors.json` is made by [`make_vectors`]; all
//! its keys are 32 times the same byte, and its values are of no Mac.

use std::path::Path;
use std::sync::atomic::{AtomicBool, AtomicU64, AtomicUsize, Ordering::SeqCst};
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use hpke::{aead::AesGcm256, kdf::HkdfSha256, kem::X25519HkdfSha256, Deserializable, Kem, OpModeR};
use iogrid_line::Place;
use iogrid_pass::{close, decode, encode};
use parking_lot::Mutex;
use ring::hmac;
use ring::signature::{Ed25519KeyPair, KeyPair, UnparsedPublicKey, ED25519};
use serde_json::{json, Value};
use tempfile::TempDir;
use zeroize::Zeroizing;

use crate::help::Now;
use crate::{words, Help, No, ThisMac, FILE, MOST_PHONES};

mod others;

const PLACE: &str = "0123456789abcdef0123456789abcdef";
const MAC: [u8; 32] = [1; 32];
const PHONE: [u8; 32] = [2; 32];
const FRESH: [u8; 32] = [3; 32];
const SECRET: [u8; 32] = [4; 32];
const NONCE: [u8; 16] = [5; 16];
const TIME: u64 = 1_800_000_000;
const VALUES: &str = r#"{"one_time_password":"bWFkZS11cC1wYXNzd29yZA==","machine_id":"bWFkZS11cC1tYWNoaW5l","serial_number":"MADEUP000001","machine_number":"00000000-0000-4000-8000-000000000001","model":"MadeUp1,1","macos":"26.0.1","build":"99Z999","cfnetwork":"9999.1.2","darwin":"25.9.9","version":1,"time":1800000000}"#;

const ALL: [No; 7] = [
    No::NotLetIn,
    No::Clock,
    No::Off,
    No::Macos,
    No::Enough,
    No::Question,
    No::Failed,
];

fn pair(seed: &[u8; 32]) -> Ed25519KeyPair {
    Ed25519KeyPair::from_seed_unchecked(seed).unwrap()
}

fn public(seed: &[u8; 32]) -> [u8; 32] {
    pair(seed).public_key().as_ref().try_into().unwrap()
}

fn fresh_public(private: &[u8; 32]) -> [u8; 32] {
    use hpke::Serializable;
    let private = <X25519HkdfSha256 as Kem>::PrivateKey::from_bytes(private).unwrap();
    let mut out = [0; 32];
    X25519HkdfSha256::sk_to_pk(&private).write_exact(&mut out);
    out
}

fn place(text: &str) -> Place {
    text.to_string().try_into().unwrap()
}

// ---- the iPhone ----

fn proof(secret: &[u8; 32], place: &Place, mac: &[u8; 32], phone: &[u8; 32]) -> String {
    let key = hmac::Key::new(hmac::HMAC_SHA256, secret);
    encode(hmac::sign(&key, &words::join(place, mac, phone)).as_ref())
}

fn join_body(phone: &[u8; 32], proof: &str) -> String {
    json!({"v": 1, "phone": encode(phone), "proof": proof}).to_string()
}

/// What an iPhone with the key `seed` sends that has read `code`.
fn joins(code: &str, seed: &[u8; 32]) -> String {
    let [_, _, at, mac, secret] = code.split(':').collect::<Vec<_>>()[..] else {
        panic!("a code has five parts");
    };
    let key = |text| decode(text).unwrap().try_into().unwrap();
    let phone = public(seed);
    join_body(&phone, &proof(&key(secret), &place(at), &key(mac), &phone))
}

/// A question, and with which key and over what it is signed.
struct Question {
    phone: [u8; 32],
    signs: [u8; 32],
    place: Place,
    time: u64,
    nonce: [u8; 16],
    fresh: [u8; 32],
}

impl Question {
    fn good() -> Self {
        Self {
            phone: public(&PHONE),
            signs: PHONE,
            place: place(PLACE),
            time: TIME,
            nonce: NONCE,
            fresh: fresh_public(&FRESH),
        }
    }

    fn signed(&self) -> Vec<u8> {
        words::ask(&self.place, self.time, &self.nonce, &self.fresh)
    }

    fn json(&self) -> Value {
        json!({
            "v": 1, "phone": encode(&self.phone), "time": self.time, "nonce": encode(&self.nonce),
            "fresh": encode(&self.fresh), "sig": encode(pair(&self.signs).sign(&self.signed()).as_ref()),
        })
    }

    fn body(&self) -> String {
        self.json().to_string()
    }
}

/// Checks the signature first and then opens, as the iPhone has to.
fn opens(mac: &[u8; 32], place: &Place, nonce: &[u8; 16], raw: &[u8]) -> Option<Vec<u8>> {
    let fresh = fresh_public(&FRESH);
    let rest = raw.strip_prefix(b"IOGRIDH1")?;
    let (key, rest) = rest.split_first_chunk::<32>()?;
    let (sig, closed) = rest.split_first_chunk::<64>()?;
    UnparsedPublicKey::new(&ED25519, mac)
        .verify(&words::answer(place, nonce, &fresh, key, closed), sig)
        .ok()?;
    let private = <X25519HkdfSha256 as Kem>::PrivateKey::from_bytes(&FRESH).unwrap();
    let encapsulated = <X25519HkdfSha256 as Kem>::EncappedKey::from_bytes(key).ok()?;
    let mut context = hpke::setup_receiver::<AesGcm256, HkdfSha256, X25519HkdfSha256>(
        &OpModeR::Base,
        &private,
        &encapsulated,
        &words::info(place, nonce, &fresh),
    )
    .ok()?;
    context.open(closed, &[]).ok()
}

// ---- the Mac ----

/// The framework of a Mac that is none.
#[derive(Default)]
struct MadeUp {
    asked: AtomicUsize,
    /// When it was asked.
    at: Mutex<Vec<tokio::time::Instant>>,
    says: Mutex<Option<No>>,
    takes: Mutex<Duration>,
}

#[async_trait]
impl ThisMac for MadeUp {
    async fn values(&self) -> Result<Zeroizing<Vec<u8>>, No> {
        self.asked.fetch_add(1, SeqCst);
        self.at.lock().push(tokio::time::Instant::now());
        let takes = *self.takes.lock();
        tokio::time::sleep(takes).await;
        match *self.says.lock() {
            Some(no) => Err(no),
            None => Ok(Zeroizing::new(VALUES.into())),
        }
    }
}

struct Mac {
    dir: TempDir,
    help: Arc<Help>,
    framework: Arc<MadeUp>,
    paused: Arc<AtomicBool>,
    /// Seconds since `TIME`.
    later: Arc<AtomicU64>,
}

fn open(dir: &Path, mac: &Arc<MadeUp>, paused: &Arc<AtomicBool>, later: &Arc<AtomicU64>) -> Help {
    let (paused, later) = (paused.clone(), later.clone());
    let clock = move || Now {
        time: TIME + later.load(SeqCst),
        runs: Duration::from_secs(7 + later.load(SeqCst)),
    };
    let paused = Box::new(move || paused.load(SeqCst));
    Help::with(dir, mac.clone(), paused, Box::new(clock))
}

impl Mac {
    /// It was never switched on.
    fn new() -> Self {
        Self::in_folder(tempfile::tempdir().unwrap())
    }

    /// With the key and the place of the vectors.
    fn on(phones: &[[u8; 32]]) -> Self {
        let dir = tempfile::tempdir().unwrap();
        let phone = |key: &[u8; 32]| json!({"key": encode(key), "day": "2027-01-15"});
        let phones: Vec<_> = phones.iter().map(phone).collect();
        let kept = json!({"place": PLACE, "key": encode(&MAC), "helped": null, "phones": phones});
        std::fs::write(dir.path().join(FILE), kept.to_string()).unwrap();
        Self::in_folder(dir)
    }

    fn in_folder(dir: TempDir) -> Self {
        let (framework, paused, later) = (Arc::default(), Arc::default(), Arc::default());
        let help = Arc::new(open(dir.path(), &framework, &paused, &later));
        Self {
            dir,
            help,
            framework,
            paused,
            later,
        }
    }

    fn after_a_new_start(&self) -> Help {
        open(self.dir.path(), &self.framework, &self.paused, &self.later)
    }

    fn wait(&self, seconds: u64) {
        self.later.fetch_add(seconds, SeqCst);
    }

    fn back(&self, seconds: u64) {
        self.later.fetch_sub(seconds, SeqCst);
    }

    fn now(&self) -> u64 {
        TIME + self.later.load(SeqCst)
    }

    fn at(&self) -> String {
        let place = self.help.place().borrow().clone();
        place.map(|p| p.place.as_str().into()).unwrap_or_default()
    }

    /// A question of now with a nonce of its own.
    async fn asks(&self, number: u8) -> Result<Vec<u8>, No> {
        let question = Question {
            time: self.now(),
            nonce: [number; 16],
            ..Question::good()
        };
        self.help.ask(PLACE, question.body().as_bytes()).await
    }
}

// ---- the vectors ----

pub(crate) fn vectors() -> Value {
    serde_json::from_str(include_str!(
        "../../../../docs/contracts/sign-in-help-v1/vectors.json"
    ))
    .unwrap()
}

fn text<'a>(of: &'a Value, name: &str) -> &'a str {
    of[name].as_str().unwrap_or_else(|| panic!("no {name}"))
}

fn raw(of: &Value, name: &str) -> Vec<u8> {
    decode(text(of, name)).unwrap()
}

/// Prints the file. The closed answers are others each time, because HPKE draws a key for each.
#[test]
#[ignore = "it makes the vectors"]
fn make_vectors() {
    let here = place(PLACE);
    let (mac, phone, fresh) = (public(&MAC), public(&PHONE), fresh_public(&FRESH));
    let good = Question::good();
    let other = |change: fn(&mut Question)| {
        let mut question = Question::good();
        change(&mut question);
        question.json()
    };
    let changed = |name: &str, value: Value| {
        let mut body = good.json();
        body[name] = value;
        body
    };
    let refused = |name: &str, now: u64, body: Value, no: No| json!({"name": name, "now": now, "body": body.to_string(), "status": no.status(), "code": no.code()});
    let wrong_questions = [
        refused(
            "an iPhone that is not let in",
            TIME,
            other(|q| (q.phone, q.signs) = (public(&[9; 32]), [9; 32])),
            No::NotLetIn,
        ),
        refused(
            "signed with another key",
            TIME,
            other(|q| q.signs = [9; 32]),
            No::NotLetIn,
        ),
        refused(
            "signed for another place",
            TIME,
            other(|q| q.place = place("ffffffffffffffffffffffffffffffff")),
            No::NotLetIn,
        ),
        refused(
            "another key for the answer was put in on the way",
            TIME,
            changed("fresh", encode(&fresh_public(&[9; 32])).into()),
            No::NotLetIn,
        ),
        refused(
            "another time was put in on the way",
            TIME,
            changed("time", (TIME + 1).into()),
            No::NotLetIn,
        ),
        refused("the Mac is 31 s ahead", TIME + 31, good.json(), No::Clock),
        refused(
            "the iPhone is 31 s ahead",
            TIME - 31,
            good.json(),
            No::Clock,
        ),
        refused(
            "a nonce of 15 bytes",
            TIME,
            changed("nonce", encode(&[5; 15]).into()),
            No::Question,
        ),
        refused(
            "a nonce with = at its end",
            TIME,
            changed("nonce", format!("{}==", encode(&NONCE)).into()),
            No::Question,
        ),
        refused(
            "another version",
            TIME,
            changed("v", 2.into()),
            No::Question,
        ),
        refused(
            "without a signature",
            TIME,
            changed("sig", Value::Null),
            No::Question,
        ),
    ];
    let proven = |phone: &[u8; 32], secret: &[u8; 32], place: &Place, mac: &[u8; 32]| {
        proof(secret, place, mac, phone)
    };
    let good_proof = proven(&phone, &SECRET, &here, &mac);
    let refused = |name: &str, body: String, no: No| json!({"name": name, "body": body, "status": no.status(), "code": no.code()});
    let wrong_joins = [
        refused(
            "another secret",
            join_body(&phone, &proven(&phone, &[9; 32], &here, &mac)),
            No::NotLetIn,
        ),
        refused(
            "another iPhone was put in on the way",
            join_body(&public(&[9; 32]), &good_proof),
            No::NotLetIn,
        ),
        refused(
            "for another Mac",
            join_body(&phone, &proven(&phone, &SECRET, &here, &public(&[9; 32]))),
            No::NotLetIn,
        ),
        refused(
            "for another place",
            join_body(
                &phone,
                &proven(
                    &phone,
                    &SECRET,
                    &place("ffffffffffffffffffffffffffffffff"),
                    &mac,
                ),
            ),
            No::NotLetIn,
        ),
        refused(
            "another version",
            join_body(&phone, &good_proof).replace("\"v\":1", "\"v\":2"),
            No::Question,
        ),
        refused(
            "without a proof",
            json!({"v": 1, "phone": encode(&phone)}).to_string(),
            No::Question,
        ),
    ];
    let info = words::info(&here, &NONCE, &fresh);
    let (key, closed) = close(&fresh, &info, VALUES.as_bytes()).unwrap();
    let signed = words::answer(&here, &NONCE, &fresh, &key, &closed);
    let bytes = |mark: &[u8], signs: &[u8; 32], over: &[u8], closed: &[u8]| {
        let sig = pair(signs).sign(over);
        encode(&[mark, &key, sig.as_ref(), closed].concat())
    };
    let answer = bytes(b"IOGRIDH1", &MAC, &signed, &closed);
    let mut changed = decode(&answer).unwrap();
    *changed.last_mut().unwrap() ^= 1;
    let others_nonce = words::answer(&here, &[9; 16], &fresh, &key, &closed);
    // Signed by this Mac, and closed for a question with another key.
    let (their_key, theirs) = close(&fresh_public(&[9; 32]), &info, VALUES.as_bytes()).unwrap();
    let their_sig = pair(&MAC).sign(&words::answer(&here, &NONCE, &fresh, &their_key, &theirs));
    let wrong_answers = [
        json!({"name": "another mark", "answer": bytes(b"IOGRIDR1", &MAC, &signed, &closed)}),
        json!({"name": "signed with another key", "answer": bytes(b"IOGRIDH1", &[9; 32], &signed, &closed)}),
        json!({"name": "one bit was changed on the way", "answer": encode(&changed)}),
        json!({"name": "its end is missing", "answer": encode(&decode(&answer).unwrap()[..200])}),
        json!({"name": "only its first 100 bytes", "answer": encode(&decode(&answer).unwrap()[..100])}),
        json!({"name": "the answer to another question", "answer": bytes(b"IOGRIDH1", &MAC, &others_nonce, &closed)}),
        json!({"name": "closed for another key", "answer": encode(&[b"IOGRIDH1", &their_key[..], their_sig.as_ref(), &theirs].concat())}),
    ];
    let joined = words::joined(&here, &phone);
    let refusals =
        ALL.map(|no| json!({"status": no.status(), "code": no.code(), "body": no.body()}));
    let all = json!({
        "about": "Read by the tests of both ends: docs/contracts/sign-in-help-v1.md. All bytes are base64url without =. The keys were made for this file and are used nowhere else, and the values are of no Mac. find is docs/contracts/sign-in-help-find-v1.md: its ticket is made up too, as its 32 bytes say, and ticket_sha256 is in hex.",
        "place": PLACE,
        "mac": {"private_key": encode(&MAC), "public_key": encode(&mac)},
        "phone": {"private_key": encode(&PHONE), "public_key": encode(&phone)},
        "fresh": {"private_key": encode(&FRESH), "public_key": encode(&fresh)},
        "join": {
            "secret": encode(&SECRET),
            "code": format!("iogrid-help:1:{PLACE}:{}:{}", encode(&mac), encode(&SECRET)),
            "proof_over": encode(&words::join(&here, &mac, &phone)),
            "proof": good_proof,
            "body": join_body(&phone, &good_proof),
            "answer_signed": encode(&joined),
            "answer_sig": encode(pair(&MAC).sign(&joined).as_ref()),
        },
        "wrong_joins": wrong_joins,
        "question": {
            "time": TIME,
            "nonce": encode(&NONCE),
            "signed": encode(&good.signed()),
            "sig": good.json()["sig"],
            "body": good.body(),
        },
        "wrong_questions": wrong_questions,
        "answer": {"info": encode(&info), "signed": encode(&signed), "answer": answer, "values": VALUES},
        "wrong_answers": wrong_answers,
        "refusals": refusals,
        "find": others::find_values(),
    });
    println!("{}", serde_json::to_string_pretty(&all).unwrap());
}

#[tokio::test]
async fn joining_is_as_the_vectors_say() {
    let v = vectors();
    let with_a_code = || {
        let mac = Mac::on(&[]);
        let code = mac.help.invite_with(Zeroizing::new(SECRET)).unwrap();
        assert_eq!(*code, text(&v["join"], "code"));
        mac
    };
    for c in v["wrong_joins"].as_array().unwrap() {
        let mac = with_a_code();
        let no = mac
            .help
            .join(PLACE, text(c, "body").as_bytes())
            .unwrap_err();
        let want = (c["status"].as_u64().unwrap(), text(c, "code"));
        assert_eq!((no.status().into(), no.code()), want, "{}", c["name"]);
        let seen = mac.help.see();
        assert!(seen.phones.is_empty() && seen.waits, "{}", c["name"]);
    }
    let mac = with_a_code();
    let body = text(&v["join"], "body");
    let answer: Value =
        serde_json::from_str(&mac.help.join(PLACE, body.as_bytes()).unwrap()).unwrap();
    assert_eq!(
        answer,
        json!({"v": 1, "sig": text(&v["join"], "answer_sig")})
    );
    let seen = mac.help.see();
    assert_eq!(seen.phones[0].key, text(&v["phone"], "public_key"));
    assert!(!seen.waits, "it is good once");

    let here = place(text(&v, "place"));
    let (mac, phone) = (public(&MAC), public(&PHONE));
    let join = words::join(&here, &mac, &phone);
    assert_eq!(join, raw(&v["join"], "proof_over"));
    let joined = words::joined(&here, &phone);
    assert_eq!(joined, raw(&v["join"], "answer_signed"));
}

#[tokio::test]
async fn a_question_is_as_the_vectors_say() {
    let v = vectors();
    let phone = public(&PHONE);
    let q = &v["question"];
    for c in v["wrong_questions"].as_array().unwrap() {
        let framework = Arc::default();
        let dir = Mac::on(&[phone]).dir;
        let now = c["now"].as_u64().unwrap();
        let clock = move || Now {
            time: now,
            runs: Duration::ZERO,
        };
        let asked: &Arc<MadeUp> = &framework;
        let help = Help::with(
            dir.path(),
            asked.clone(),
            Box::new(|| false),
            Box::new(clock),
        );
        let no = help
            .ask(PLACE, text(c, "body").as_bytes())
            .await
            .unwrap_err();
        let want = (c["status"].as_u64().unwrap(), text(c, "code"));
        assert_eq!((no.status().into(), no.code()), want, "{}", c["name"]);
        assert_eq!(framework.asked.load(SeqCst), 0, "{}", c["name"]);
        assert_eq!(help.see().helped, None);
    }
    let mac = Mac::on(&[phone]);
    let good = Question::good();
    assert_eq!(good.signed(), raw(q, "signed"));
    let body = text(q, "body").as_bytes();
    let answer = mac.help.ask(PLACE, body).await.unwrap();
    let opened = opens(&public(&MAC), &place(PLACE), &NONCE, &answer).unwrap();
    assert_eq!(opened, VALUES.as_bytes());
    let seen = mac.help.see();
    assert_eq!(seen.helped, Some(TIME));
    let words = seen.words().unwrap();
    assert!(words.starts_with("on, 1 iPhone is let in, it helped last on 2027-01-1"));
    // Twice is once.
    assert_eq!(mac.help.ask(PLACE, body).await, Err(No::Failed));
}

/// The iPhone's end of the vectors.
#[test]
fn an_answer_is_as_the_vectors_say() {
    let v = vectors();
    let a = &v["answer"];
    let here = place(text(&v, "place"));
    let mac: [u8; 32] = raw(&v["mac"], "public_key").try_into().unwrap();
    let fresh = fresh_public(&FRESH);
    assert_eq!(raw(&v["fresh"], "public_key"), fresh);
    assert_eq!(words::info(&here, &NONCE, &fresh), raw(a, "info"));
    let answer = raw(a, "answer");
    let signed = words::answer(
        &here,
        &NONCE,
        &fresh,
        answer[8..40].try_into().unwrap(),
        &answer[104..],
    );
    assert_eq!(signed, raw(a, "signed"));
    let opened = opens(&mac, &here, &NONCE, &answer).unwrap();
    assert_eq!(opened, text(a, "values").as_bytes());
    for c in v["wrong_answers"].as_array().unwrap() {
        let got = opens(&mac, &here, &NONCE, &raw(c, "answer"));
        assert!(got.is_none(), "{}", c["name"]);
    }
    let refusals = v["refusals"].as_array().unwrap();
    assert_eq!(refusals.len(), ALL.len());
    for (c, no) in refusals.iter().zip(ALL) {
        let said = (u64::from(no.status()), no.code(), no.body());
        let want = (c["status"].as_u64().unwrap(), text(c, "code"));
        assert_eq!((said.0, said.1), want);
        assert_eq!(said.2, text(c, "body"));
    }
}

// ---- who gets in ----

/// ioGrid carries every byte between the two and knows the place. That lets nobody in.
#[tokio::test]
async fn iogrid_itself_is_not_let_in() {
    let mac = Mac::new();
    // It was never switched on, and nothing that comes over the line changes that.
    let theirs = joins(
        &format!(
            "iogrid-help:1:{PLACE}:{}:{}",
            encode(&public(&MAC)),
            encode(&SECRET)
        ),
        &[9; 32],
    );
    for at in [PLACE, ""] {
        assert_eq!(mac.help.join(at, theirs.as_bytes()), Err(No::Off));
        let question = Question::good().body();
        assert_eq!(mac.help.ask(at, question.as_bytes()).await, Err(No::Off));
    }
    assert!(!mac.help.see().on && !mac.dir.path().join(FILE).exists());

    mac.help.switch(true).unwrap();
    let at = mac.at();
    assert_eq!(at.len(), 32);
    // Without a code, nobody.
    assert_eq!(mac.help.join(&at, theirs.as_bytes()), Err(No::NotLetIn));
    let code = mac.help.invite().unwrap();
    // It knows the place and the key of the Mac, and not what else is in the code.
    let public_part = code.rsplit_once(':').unwrap().0;
    let guess = joins(&format!("{public_part}:{}", encode(&SECRET)), &[9; 32]);
    assert_eq!(mac.help.join(&at, guess.as_bytes()), Err(No::NotLetIn));
    // It sees the iPhone come, and puts a key of its own in that place.
    let good = joins(&code, &PHONE);
    let ours = encode(&public(&PHONE));
    let swapped = good.replace(&ours, &encode(&public(&[9; 32])));
    assert_ne!(good, swapped);
    assert_eq!(mac.help.join(&at, swapped.as_bytes()), Err(No::NotLetIn));
    mac.help.join(&at, good.as_bytes()).unwrap();
    // What it has seen is worth nothing to it afterwards, also not with the next code.
    assert_eq!(mac.help.join(&at, swapped.as_bytes()), Err(No::NotLetIn));
    mac.help.invite().unwrap();
    assert_eq!(mac.help.join(&at, swapped.as_bytes()), Err(No::NotLetIn));
    let keys: Vec<_> = mac.help.see().phones.into_iter().map(|p| p.key).collect();
    assert_eq!(keys, [ours]);
    assert_eq!(mac.framework.asked.load(SeqCst), 0);
}

#[tokio::test]
async fn a_code_is_good_for_five_minutes_and_five_iphones_get_in() {
    let mac = Mac::new();
    assert!(mac.help.invite().is_none(), "it is off");
    mac.help.switch(true).unwrap();
    let at = mac.at();
    let code = mac.help.invite().unwrap();
    mac.wait(299);
    assert!(mac.help.see().waits);
    let newer = mac.help.invite().unwrap();
    assert_ne!(*code, *newer);
    let join = |code: &str, seed: u8| mac.help.join(&at, joins(code, &[seed; 32]).as_bytes());
    assert_eq!(join(&code, 10), Err(No::NotLetIn), "a newer one is there");
    mac.wait(300);
    assert!(!mac.help.see().waits);
    assert_eq!(join(&newer, 10), Err(No::NotLetIn), "it is over");
    for seed in 10..15 {
        join(&mac.help.invite().unwrap(), seed).unwrap();
        // The same one again is the same one.
        if seed == 10 {
            join(&mac.help.invite().unwrap(), seed).unwrap();
        }
    }
    let phones = mac.help.see().phones;
    assert_eq!(phones.len(), MOST_PHONES);
    assert_eq!(phones[0].day.len(), "2026-12-29".len());
    assert!(mac.help.invite().is_none());
    mac.help.take_out(&phones[1].key).unwrap();
    join(&mac.help.invite().unwrap(), 15).unwrap();
    let after = mac.after_a_new_start().see().phones;
    let keys: Vec<_> = after.iter().map(|p| p.key.clone()).collect();
    let want: Vec<_> = [10, 12, 13, 14, 15]
        .map(|s| encode(&public(&[s; 32])))
        .into();
    assert_eq!(keys, want);
}

/// The code is used up, and the person stands there with an iPhone that has heard nothing.
#[tokio::test]
async fn a_lost_answer_is_given_again_to_the_same_iphone_only() {
    let mac = Mac::on(&[]);
    let list = || std::fs::read_to_string(mac.dir.path().join(FILE)).unwrap();
    let code = mac.help.invite().unwrap();
    let (first, other) = (joins(&code, &PHONE), joins(&code, &[9; 32]));
    let join = |body: &str| mac.help.join(PLACE, body.as_bytes());
    let answer = join(&first).unwrap();
    mac.asks(1).await.unwrap();
    let before = list();
    mac.wait(299);
    assert_eq!(join(&first).as_ref(), Ok(&answer));
    assert_eq!(join(&first).as_ref(), Ok(&answer), "as often as it asks");
    assert_eq!(list(), before);
    assert_eq!(mac.help.see().phones.len(), 1);
    // The same code with another iPhone, and the same iPhone with another proof.
    let wrong = join_body(&public(&PHONE), &encode(&[7; 32]));
    for body in [&other, &wrong] {
        assert_eq!(join(body), Err(No::NotLetIn));
    }
    // The owner makes the next code meanwhile. That one stays for the next iPhone.
    let next = mac.help.invite().unwrap();
    assert_eq!(join(&first).as_ref(), Ok(&answer));
    assert!(mac.help.see().waits);
    mac.paused.store(true, SeqCst);
    assert_eq!(join(&first), Err(No::Off));
    mac.paused.store(false, SeqCst);
    mac.wait(1);
    assert_eq!(join(&first), Err(No::NotLetIn), "five minutes are over");

    // Taken out is out. Only a new code lets it in again.
    let again = joins(&next, &PHONE);
    join(&again).unwrap();
    mac.help.take_out(&encode(&public(&PHONE))).unwrap();
    assert_eq!(join(&again), Err(No::NotLetIn));
    assert!(mac.help.see().phones.is_empty());

    // Only the last one is remembered, and nothing over a new start.
    let bodies = [10, 11].map(|seed| joins(&mac.help.invite().unwrap(), &[seed; 32]));
    assert_eq!(join(&bodies[0]), Err(No::NotLetIn), "a newer code is there");
    join(&bodies[1]).unwrap();
    let after = mac.after_a_new_start().join(PLACE, bodies[1].as_bytes());
    assert_eq!(after, Err(No::NotLetIn));
    let last = joins(&mac.help.invite().unwrap(), &[12; 32]);
    join(&last).unwrap();
    assert_eq!(join(&bodies[1]), Err(No::NotLetIn));
}

#[tokio::test(start_paused = true)]
async fn off_a_pause_and_taking_out_count_at_once() {
    let phone = public(&PHONE);
    let mac = Mac::on(&[phone]);
    let place = mac.help.place();
    assert_eq!(place.borrow().as_ref().unwrap().place.as_str(), PLACE);
    mac.paused.store(true, SeqCst);
    assert_eq!(mac.asks(1).await, Err(No::Off));
    assert!(mac.help.see().paused);
    mac.paused.store(false, SeqCst);
    mac.asks(1).await.unwrap();

    // Also for a question that is under way.
    for (number, no) in [(2, No::Off), (3, No::NotLetIn), (4, No::Off)] {
        *mac.framework.takes.lock() = Duration::from_secs(5);
        let question = mac.asks(number);
        let change = async {
            tokio::time::sleep(Duration::from_secs(1)).await;
            match number {
                2 => mac.paused.store(true, SeqCst),
                3 => mac.help.take_out(&encode(&phone)).unwrap(),
                _ => mac.help.switch(false).unwrap(),
            }
        };
        let (answer, ()) = tokio::join!(question, change);
        let answer = answer.map(drop);
        assert_eq!(answer, Err(no), "{number}");
        mac.paused.store(false, SeqCst);
        if number == 3 {
            // Back in for the last one.
            let code = mac.help.invite().unwrap();
            mac.help
                .join(PLACE, joins(&code, &PHONE).as_bytes())
                .unwrap();
        }
    }
    assert_eq!(*place.borrow(), None);
    assert!(!mac.dir.path().join(FILE).exists(), "off leaves nothing");
    assert_eq!(mac.asks(5).await, Err(No::Off));
    // On again is a new beginning: another key, another place, and nobody is let in.
    mac.help.switch(true).unwrap();
    assert_ne!(mac.at(), PLACE);
    assert!(mac.help.see().phones.is_empty());
    let old = mac.at();
    mac.help.switch(true).unwrap();
    assert_eq!(mac.at(), old, "it was on");
}

/// With each change that is announced the line opens anew, and customers lose what is open on the older one.
#[tokio::test]
async fn only_a_real_change_is_announced() {
    let mac = Mac::new();
    let mut place = mac.help.place();
    for (on, changes) in [
        (false, false),
        (true, true),
        (true, false),
        (false, true),
        (false, false),
    ] {
        mac.help.switch(on).unwrap();
        assert_eq!(place.has_changed().unwrap(), changes, "{on}");
        assert_eq!(place.borrow_and_update().is_some(), on);
    }
}

#[tokio::test]
async fn forty_questions_in_thirty_minutes_and_then_a_wait() {
    let mac = Mac::on(&[public(&PHONE), public(&[8; 32])]);
    for number in 0..40 {
        mac.asks(number).await.unwrap();
    }
    assert_eq!(mac.asks(40).await, Err(No::Enough));
    // Another iPhone has its own count.
    let other = Question {
        phone: public(&[8; 32]),
        signs: [8; 32],
        nonce: [99; 16],
        ..Question::good()
    };
    mac.help.ask(PLACE, other.body().as_bytes()).await.unwrap();
    mac.wait(599);
    assert_eq!(mac.asks(41).await, Err(No::Enough));
    mac.wait(1);
    // A new count. Whoever waits long for a code of Apple is not locked out.
    for number in 42..81 {
        mac.asks(number).await.unwrap();
    }
    mac.wait(30 * 60);
    mac.asks(81).await.unwrap();
    // That was the 40th, in the last second. The wait is not shorter for that.
    mac.wait(1);
    assert_eq!(mac.asks(82).await, Err(No::Enough));
    mac.wait(599);
    mac.asks(83).await.unwrap();

    // Later than 30 minutes after the first one there is a new count, without a wait.
    for number in 84..122 {
        mac.asks(number).await.unwrap();
    }
    mac.wait(30 * 60 + 1);
    for number in 122..162 {
        mac.asks(number).await.unwrap();
    }
    assert_eq!(mac.asks(162).await, Err(No::Enough));
}

#[tokio::test]
async fn the_clocks_may_be_thirty_seconds_apart() {
    let mac = Mac::on(&[public(&PHONE)]);
    for (number, time, good) in [
        (1, TIME - 30, true),
        (2, TIME + 30, true),
        (3, TIME - 31, false),
        (4, u64::MAX, false),
        (5, 0, false),
    ] {
        let question = Question {
            time,
            nonce: [number; 16],
            ..Question::good()
        };
        let got = mac.help.ask(PLACE, question.body().as_bytes()).await;
        assert_eq!(got.map(drop), if good { Ok(()) } else { Err(No::Clock) });
    }
}

#[tokio::test(start_paused = true)]
async fn a_mac_that_gives_nothing_says_only_that() {
    let mac = Mac::on(&[public(&PHONE)]);
    for (number, no) in [(1, No::Macos), (2, No::Failed)] {
        *mac.framework.says.lock() = Some(no);
        assert_eq!(mac.asks(number).await, Err(no));
    }
    *mac.framework.says.lock() = None;
    *mac.framework.takes.lock() = Duration::from_secs(11);
    assert_eq!(mac.asks(3).await, Err(No::Failed), "it takes too long");
    *mac.framework.takes.lock() = Duration::from_secs(6);
    // One after the other, and the second one does not wait longer than the first would.
    let (one, two) = tokio::join!(mac.asks(4), mac.asks(5));
    assert!(one.is_ok() && two == Err(No::Failed));
    assert_eq!(mac.help.see().helped, Some(TIME));
}

#[tokio::test]
async fn a_question_that_is_none() {
    let mac = Mac::on(&[public(&PHONE)]);
    let mut long = Question::good().json();
    long["later"] = "a field of later".into();
    let body = long.to_string();
    mac.help.ask(PLACE, body.as_bytes()).await.unwrap();
    long["later"] = "x".repeat(1024).into();
    for body in [long.to_string().as_bytes(), b"", b"[]", b"\xff"] {
        assert_eq!(mac.help.ask(PLACE, body).await, Err(No::Question));
        assert_eq!(mac.help.join(PLACE, body), Err(No::Question));
    }
    // With this key everybody could open the answer.
    let small = Question {
        fresh: [0; 32],
        nonce: [77; 16],
        ..Question::good()
    };
    let got = mac.help.ask(PLACE, small.body().as_bytes()).await;
    assert_eq!(got, Err(No::Failed));
}

#[cfg(unix)]
#[tokio::test]
async fn its_file_is_closed_for_everybody_else_and_whole() {
    use std::os::unix::fs::PermissionsExt;
    let mac = Mac::new();
    let file = mac.dir.path().join(FILE);
    let words = || mac.help.see().words();
    assert_eq!(words(), None);
    mac.help.switch(true).unwrap();
    assert_eq!(words().unwrap(), "on, no iPhone is let in");
    let mode = || std::fs::metadata(&file).unwrap().permissions().mode() & 0o777;
    assert_eq!(mode(), 0o600);
    let code = mac.help.invite().unwrap();
    let body = joins(&code, &PHONE);
    mac.help.join(&mac.at(), body.as_bytes()).unwrap();
    assert_eq!(mode(), 0o600);
    assert_eq!(words().unwrap(), "on, 1 iPhone is let in");
    // The secret of a code is nowhere on the disk.
    let secret = code.rsplit_once(':').unwrap().1;
    let on_disk = std::fs::read_to_string(&file).unwrap();
    assert!(!on_disk.contains(secret));
    let names: Vec<_> = std::fs::read_dir(mac.dir.path()).unwrap().collect();
    assert_eq!(names.len(), 1, "{names:?}");

    // The same Mac after a new start.
    let again = mac.after_a_new_start();
    let place = again.place().borrow().clone().unwrap();
    assert_eq!(place.place.as_str(), mac.at());
    assert_eq!(again.see().phones.len(), 1);

    // It cannot be written: nobody is let in who would be out again after the next start.
    let code = mac.help.invite().unwrap();
    std::fs::remove_file(&file).unwrap();
    std::fs::create_dir_all(file.join("in the way")).unwrap();
    let got = mac.help.join(&mac.at(), joins(&code, &[8; 32]).as_bytes());
    assert_eq!(got, Err(No::Failed));
    assert_eq!(mac.help.see().phones.len(), 1);
    // Off is off, and the owner hears that it would come back.
    mac.help.switch(false).unwrap_err();
    assert!(!mac.help.see().on);
    // What cannot be read is off.
    let broken = mac.after_a_new_start();
    assert!(!broken.see().on && broken.place().borrow().is_none());
}
