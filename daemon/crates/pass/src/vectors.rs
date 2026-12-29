//! The tests that read docs/contracts/room-v1/vectors.json, as those in Go and TypeScript do, and what the other
//! tests here take from it.

use std::collections::HashMap;
use std::sync::Arc;
use std::time::Duration;

use hpke::aead::AesGcm256;
use hpke::kdf::HkdfSha256;
use hpke::kem::X25519HkdfSha256;
use hpke::{Deserializable, OpModeS, Serializable};
use parking_lot::Mutex;
use ring::signature::Ed25519KeyPair;
use serde_json::{json, Value};

use crate::envelope::{self, Kind, PrivateKey, PublicKey, PIECE};
use crate::room::Clock;
use crate::{decode, encode, sha256, Error, Keys, Needs, Refusal, Room};

pub(crate) const ORDER: &str = "0123456789abcdef0123456789abcdef";
pub(crate) const RUN: &str = "00112233445566778899aabbccddeeff";
pub(crate) const BEGINS: i64 = 1_800_000_000;
/// The keys of the vectors: 32 times the same byte.
pub(crate) const OURS: [u8; 32] = [1; 32];
const ROOM: [u8; 32] = [4; 32];

pub(crate) fn vectors() -> Value {
    serde_json::from_str(include_str!(
        "../../../../docs/contracts/room-v1/vectors.json"
    ))
    .unwrap()
}

pub(crate) fn keys() -> Keys {
    Keys::read(&vectors()["keys"].to_string()).unwrap()
}

/// A room with the key of the vectors.
pub(crate) fn room(clock: Clock) -> Room {
    let key = || PrivateKey::from_bytes(&ROOM).unwrap();
    Room::with(ORDER, RUN, "0.1.10", clock, key).unwrap()
}

/// A pass for that room. The service signs them in Go; here only for the tests.
pub(crate) fn sign(seed: &[u8; 32], from: i64, level: &str, run: &str) -> String {
    let key = Ed25519KeyPair::from_seed_unchecked(seed).unwrap();
    let ours = vectors()["keys"]["keys"][0]["kid"]
        .as_str()
        .unwrap()
        .to_string();
    let head = format!(r#"{{"alg":"EdDSA","kid":"{ours}","typ":"iogrid-pass+jwt"}}"#);
    let public = envelope::public_of(&PrivateKey::from_bytes(&ROOM).unwrap());
    let body = json!({
        "iss": "iogrid", "jti": format!("{from:032x}"), "iat": from, "exp": from + 600, "order": ORDER, "run": run,
        "level": level, "checked": false, "version": "0.1.10", "room": encode(&public),
    });
    let signed = format!(
        "{}.{}",
        encode(head.as_bytes()),
        encode(body.to_string().as_bytes())
    );
    format!("{signed}.{}", encode(key.sign(signed.as_bytes()).as_ref()))
}

fn list(of: &str) -> Vec<Value> {
    let all = vectors()[of].as_array().unwrap().clone();
    assert!(!all.is_empty(), "{of}");
    all
}

fn text<'a>(of: &'a Value, name: &str) -> &'a str {
    of[name].as_str().unwrap_or_default()
}

/// Every door gives the same answer to the same pass.
#[test]
fn passes() {
    let keys = keys();
    for c in list("passes") {
        let n = &c["needs"];
        let needs = Needs {
            order: text(n, "order"),
            run: text(n, "run"),
            room: crate::decode_key(text(n, "room")),
            level: text(n, "level"),
            checked: n["checked"].as_bool().unwrap_or_default(),
            version: text(n, "version"),
        };
        let got = keys.check(text(&c, "pass"), &needs, c["now"].as_i64().unwrap());
        let got = got.err().map(|r| r.to_string()).unwrap_or_default();
        assert_eq!(got, text(&c, "refused"), "{}", text(&c, "name"));
    }
    let none = Keys::default().check(
        &sign(&OURS, BEGINS, "sealed", RUN),
        &Needs::default(),
        BEGINS,
    );
    assert_eq!(none, Err(Refusal::Signature));
}

/// Opens as the entry `e` says, through the doors that a program would use.
fn open(e: &Value, raw: &[u8]) -> Result<Vec<u8>, Error> {
    let clock = || Arc::new(|| Duration::ZERO);
    let mut content = Vec::new();
    if text(e, "order").is_empty() {
        let room = room(clock());
        room.take(text(e, "pass"), &keys(), Duration::ZERO).unwrap();
        assert_eq!(decode(text(e, "private_key")).unwrap(), ROOM);
        if text(e, "kind") == "key" {
            room.open_as(&envelope::KEY, raw, &mut content)?;
        } else {
            room.open(raw, &mut content)?;
        }
        return Ok(content);
    }
    let room = room(clock());
    let pass = sign(&OURS, BEGINS, "sealed", RUN);
    room.take(&pass, &keys(), Duration::ZERO).unwrap();
    let key = json!({"order": text(e, "order"), "key": text(e, "private_key")}).to_string();
    let handed = hand_over(&room, &pass, key.as_bytes());
    room.open_with(&handed[..], raw, &mut content)?;
    Ok(content)
}

/// Closes an envelope. The room does not do that; it is here for the tests.
fn close(
    kind: &Kind,
    id: &str,
    which: &[u8; 32],
    public: &[u8; 32],
    content: &[u8],
) -> Option<Vec<u8>> {
    let info = [kind.info, id.as_bytes(), which].concat();
    let public = PublicKey::from_bytes(public).ok()?;
    let (encapsulated, mut context) =
        hpke::setup_sender::<AesGcm256, HkdfSha256, X25519HkdfSha256>(
            &OpModeS::Base,
            &public,
            &info,
        )
        .ok()?;
    let mut out = [&kind.mark[..], which, &encapsulated.to_bytes()].concat();
    let mut pieces: Vec<&[u8]> = content.chunks(PIECE).collect();
    if pieces.is_empty() {
        pieces.push(&[]);
    }
    let last = pieces.len() - 1;
    for (i, piece) in pieces.into_iter().enumerate() {
        out.extend(context.seal(piece, &[u8::from(i == last)]).ok()?);
    }
    Some(out)
}

pub(crate) fn close_for_room(room: &Room, pass: &str, content: &[u8]) -> Vec<u8> {
    let which = sha256(&[pass.as_bytes()]);
    close(&envelope::ROOM, room.run(), &which, &room.public(), content).unwrap()
}

/// What whoever keeps the key of an order closes for a room.
fn hand_over(room: &Room, pass: &str, words: &[u8]) -> Vec<u8> {
    let which = sha256(&[pass.as_bytes()]);
    close(&envelope::KEY, room.run(), &which, &room.public(), words).unwrap()
}

#[test]
fn envelopes() {
    let good: HashMap<String, Value> = list("envelopes")
        .into_iter()
        .map(|e| (text(&e, "name").to_string(), e))
        .collect();
    for (name, e) in &good {
        let content = open(e, &decode(text(e, "envelope")).unwrap())
            .unwrap_or_else(|e| panic!("{name}: {e}"));
        assert_eq!(
            content.len() as u64,
            e["length"].as_u64().unwrap(),
            "{name}"
        );
        let sum: String = sha256(&[&content])
            .iter()
            .map(|b| format!("{b:02x}"))
            .collect();
        assert_eq!(sum, text(e, "sha256"), "{name}");
    }
    for c in list("changed") {
        let of = &good[text(&c, "of")];
        let whole = decode(text(of, "envelope")).unwrap();
        let mut raw = decode(text(&c, "envelope")).unwrap();
        for part in c["take"].as_array().into_iter().flatten() {
            let at = |i: usize| usize::try_from(part[i].as_u64().unwrap()).unwrap();
            raw.extend(&whole[at(0)..at(1)]);
        }
        if let Some(at) = c["flip"].as_u64() {
            raw[usize::try_from(at).unwrap()] ^= 1;
        }
        assert_ne!(raw, whole, "{}: nothing is changed", text(&c, "name"));
        match open(of, &raw) {
            Err(Error::NotForUs | Error::Changed) => {}
            other => panic!("{}: {other:?}", text(&c, "name")),
        }
    }
}

#[test]
fn nobody_closes_for_a_weak_key() {
    for weak in list("cannot_close") {
        let weak = crate::decode_key(weak.as_str().unwrap()).unwrap();
        assert_eq!(
            close(&envelope::ROOM, RUN, &[0; 32], &weak, b"content"),
            None
        );
    }
}

/// Prints envelopes of this side for the vectors, when ROOM_VECTORS is set.
#[test]
fn make() {
    if std::env::var_os("ROOM_VECTORS").is_none() {
        return;
    }
    let v = vectors();
    let pass = text(&v["envelopes"][0], "pass").to_string();
    let which = sha256(&[pass.as_bytes()]);
    let entry = |kind: &Kind,
                 name: &str,
                 id: &str,
                 which: &[u8; 32],
                 key: [u8; 32],
                 content: &[u8]| {
        let public = envelope::public_of(&PrivateKey::from_bytes(&key).unwrap());
        let which = if kind.mark == envelope::ORDER.mark {
            &public
        } else {
            which
        };
        let sum: String = sha256(&[content])
            .iter()
            .map(|b| format!("{b:02x}"))
            .collect();
        json!({
            "name": name, "made_by": "rust", "private_key": encode(&key), "length": content.len(), "sha256": sum,
            "envelope": encode(&close(kind, id, which, &public, content).unwrap()),
        })
    };
    let mut room = entry(
        &envelope::ROOM,
        "a few words from Rust",
        RUN,
        &which,
        ROOM,
        b"closed in Rust",
    );
    room["run"] = RUN.into();
    room["pass"] = pass.into();
    let mut order = entry(
        &envelope::ORDER,
        "for an order, from Rust",
        ORDER,
        &which,
        [6; 32],
        b"closed in Rust, too",
    );
    order["order"] = ORDER.into();
    println!("MADE {}", json!([room, order]));
}

/// A clock that a test sets.
fn hand_clock() -> (Arc<Mutex<Duration>>, Clock) {
    let hand = Arc::new(Mutex::new(Duration::ZERO));
    let clock = hand.clone();
    (hand, Arc::new(move || *clock.lock()))
}

#[test]
fn a_room_opens_only_with_a_pass_that_is_not_over() {
    let (hand, clock) = hand_clock();
    let room = room(clock);
    let first = sign(&OURS, BEGINS, "sealed", RUN);
    let closed = close_for_room(&room, &first, b"words");
    let open = |raw: &[u8]| {
        let mut out = Vec::new();
        room.open(raw, &mut out).map(|_| out)
    };
    assert!(
        matches!(open(&closed), Err(Error::Closed)),
        "without a pass"
    );
    room.take(&first, &keys(), Duration::ZERO).unwrap();
    assert_eq!(open(&closed).unwrap(), b"words");

    *hand.lock() = Duration::from_secs(400);
    let second = sign(&OURS, BEGINS + 300, "sealed", RUN);
    room.take(&second, &keys(), Duration::from_secs(300))
        .unwrap();
    *hand.lock() = Duration::from_secs(899);
    assert_eq!(
        open(&closed).unwrap(),
        b"words",
        "closed for the pass before"
    );
    assert_eq!(
        open(&close_for_room(&room, &second, b"more")).unwrap(),
        b"more"
    );

    // The first who looks after the end is the one who brings a new pass. It was asked for before the end.
    *hand.lock() = Duration::from_secs(900);
    let third = sign(&OURS, BEGINS + 899, "sealed", RUN);
    room.take(&third, &keys(), Duration::from_secs(899))
        .unwrap_err();
    assert!(room.is_closed());
    assert!(
        matches!(open(&closed), Err(Error::Closed)),
        "the pass is over"
    );
    room.take(&third, &keys(), Duration::from_secs(900))
        .unwrap_err();
    assert!(
        matches!(open(&closed), Err(Error::Closed)),
        "it does not come back"
    );
}

/// A room that closes in the middle of an envelope opens no further piece.
#[test]
fn closing_stops_an_envelope_in_the_middle() {
    struct Closes<'a>(&'a Room, usize);
    impl std::io::Write for Closes<'_> {
        fn write(&mut self, piece: &[u8]) -> std::io::Result<usize> {
            self.1 += piece.len();
            self.0.close();
            Ok(piece.len())
        }
        fn flush(&mut self) -> std::io::Result<()> {
            Ok(())
        }
    }
    let room = room(Arc::new(|| Duration::ZERO));
    let pass = sign(&OURS, BEGINS, "sealed", RUN);
    room.take(&pass, &keys(), Duration::ZERO).unwrap();
    let closed = close_for_room(&room, &pass, &vec![7; 3 * PIECE]);
    let mut to = Closes(&room, 0);
    assert!(matches!(
        room.open(&closed[..], &mut to),
        Err(Error::Closed)
    ));
    assert_eq!(to.1, PIECE);
}

#[test]
fn an_order_key_for_another_order_opens_nothing() {
    let room = room(Arc::new(|| Duration::ZERO));
    let pass = sign(&OURS, BEGINS, "sealed", RUN);
    room.take(&pass, &keys(), Duration::ZERO).unwrap();
    let public = envelope::public_of(&PrivateKey::from_bytes(&[6; 32]).unwrap());
    let big = close(&envelope::ORDER, ORDER, &public, &public, b"words").unwrap();
    let handed = |words: String| hand_over(&room, &pass, words.as_bytes());
    let words = json!({"order": ORDER, "key": encode(&[6; 32])}).to_string();
    let good = handed(words.clone());
    let mut to = Vec::new();
    room.open_with(&good[..], &big[..], &mut to).unwrap();
    assert_eq!(to, b"words");
    // It never comes out as content, and no content is taken for it.
    let mut to = Vec::new();
    assert!(matches!(
        room.open(&good[..], &mut to),
        Err(Error::NotForUs)
    ));
    let content = close_for_room(&room, &pass, words.as_bytes());
    assert!(matches!(
        room.open_with(&content[..], &big[..], &mut to),
        Err(Error::NotForUs)
    ));
    assert!(to.is_empty());
    for wrong in [
        json!({"order": RUN, "key": encode(&[6; 32])}).to_string(),
        json!({"order": ORDER, "key": encode(&[5; 32])}).to_string(),
        json!({"order": ORDER, "key": encode(&[6; 31])}).to_string(),
        "{}".into(),
    ] {
        let mut to = Vec::new();
        let got = room.open_with(&handed(wrong.clone())[..], &big[..], &mut to);
        assert!(
            matches!(got, Err(Error::NotForUs | Error::Changed)),
            "{wrong}: {got:?}"
        );
        assert!(to.is_empty());
    }
}

#[test]
fn a_room_has_a_key_of_its_own_and_says_nothing_of_it() {
    let one = Room::new(ORDER, RUN, "0.1.10").unwrap();
    let two = Room::new(ORDER, RUN, "0.1.10").unwrap();
    assert_ne!(one.public(), two.public());
    assert_eq!(
        format!("{one:?}"),
        format!("Room {{ run: {RUN:?}, open: false, .. }}")
    );
    for id in ["", "../../x", &RUN.to_uppercase()] {
        assert!(matches!(Room::new(ORDER, id, "0.1.10"), Err(Error::Id)));
        assert!(matches!(Room::new(id, RUN, "0.1.10"), Err(Error::Id)));
    }
    let trial = Room::new(ORDER, RUN, "0.1.10-trial.2").unwrap();
    assert_eq!(trial.version(), "0.1.10");
    for version in ["", "0.1", "trial"] {
        assert!(matches!(
            Room::new(ORDER, RUN, version),
            Err(Error::Version)
        ));
    }
}
