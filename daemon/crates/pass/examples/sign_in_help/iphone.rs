//! An iPhone that a Mac helps with signing in, written after the text of `docs/contracts/sign-in-help-v1.md` and
//! `docs/contracts/sign-in-help-find-v1.md`. It knows nothing of the crate that answers it. The program beside this file uses it, and
//! `crates/core/tests/help_with_signing_in.rs`.

use std::time::{SystemTime, UNIX_EPOCH};

use hpke::{aead::AesGcm256, kdf::HkdfSha256, kem::X25519HkdfSha256};
use hpke::{Deserializable, Kem, OpModeR, Serializable};
use iogrid_pass::{decode, encode};
use ring::hmac;
use ring::signature::{Ed25519KeyPair, KeyPair, UnparsedPublicKey, ED25519};
use serde_json::{json, Value};

type X25519 = X25519HkdfSha256;

pub struct IPhone {
    key: Ed25519KeyPair,
    pub place: String,
    mac: Vec<u8>,
    /// Of the last question.
    nonce: [u8; 16],
    fresh: [u8; 32],
    /// All that must be nowhere.
    pub secrets: Vec<Vec<u8>>,
}

/// The public half of an X25519 key.
fn public_of(private: &[u8; 32]) -> [u8; 32] {
    let private = <X25519 as Kem>::PrivateKey::from_bytes(private).unwrap();
    let mut out = [0; 32];
    X25519::sk_to_pk(&private).write_exact(&mut out);
    out
}

impl IPhone {
    pub fn new() -> Self {
        let seed: [u8; 32] = rand::random();
        Self {
            key: Ed25519KeyPair::from_seed_unchecked(&seed).unwrap(),
            place: String::new(),
            mac: Vec::new(),
            nonce: [0; 16],
            fresh: [0; 32],
            secrets: vec![seed.into()],
        }
    }

    fn public(&self) -> &[u8] {
        self.key.public_key().as_ref()
    }

    /// Reads the code at the Mac, and returns what it sends to be let in; `None`: that is no such code.
    pub fn reads(&mut self, code: &str) -> Option<String> {
        let ["iogrid-help", "1", place, mac, secret] = code.split(':').collect::<Vec<_>>()[..]
        else {
            return None;
        };
        let (mac, secret) = (decode(mac)?, decode(secret)?);
        let begins = b"iogrid sign-in help 1 join\0";
        let over = [begins, place.as_bytes(), &mac, self.public()].concat();
        let proof = hmac::sign(&hmac::Key::new(hmac::HMAC_SHA256, &secret), &over);
        let body = json!({"v": 1, "phone": encode(self.public()), "proof": encode(proof.as_ref())});
        self.secrets.extend([
            mac.clone(),
            secret,
            self.public().into(),
            proof.as_ref().into(),
        ]);
        (self.place, self.mac) = (place.into(), mac);
        Some(body.to_string())
    }

    /// What it sends when it looks for a Mac by itself.
    pub fn looks(&mut self, ticket: Option<&str>) -> String {
        let time = SystemTime::now().duration_since(UNIX_EPOCH).unwrap();
        let time = time.as_secs();
        let nonce: [u8; 16] = rand::random();
        let begins = b"iogrid sign-in help 1 find\0";
        let over = [begins, &time.to_be_bytes()[..], &nonce, self.public()].concat();
        let sig = self.key.sign(&over);
        let mut body = json!({
            "v": 1, "phone": encode(self.public()), "time": time, "nonce": encode(&nonce), "sig": encode(sig.as_ref()),
        });
        if let Some(ticket) = ticket {
            body["ticket"] = ticket.into();
        }
        let phone = self.public().into();
        self.secrets
            .extend([phone, nonce.into(), sig.as_ref().into()]);
        body.to_string()
    }

    /// Keeps the Mac of the answer to that, when it has signed it.
    pub fn finds(&mut self, answer: &[u8]) -> bool {
        let said: Value = serde_json::from_slice(answer).unwrap_or_default();
        let (Some(place), Some(mac)) = (said["place"].as_str(), said["mac"].as_str()) else {
            return false;
        };
        (self.place, self.mac) = (place.into(), decode(mac).unwrap_or_default());
        self.secrets.push(self.mac.clone());
        self.is_let_in(answer)
    }

    /// Whether the Mac of the code has said that this iPhone is let in.
    pub fn is_let_in(&self, answer: &[u8]) -> bool {
        let answer: Value = serde_json::from_slice(answer).unwrap_or_default();
        let sig = answer["sig"].as_str().and_then(decode).unwrap_or_default();
        let begins = b"iogrid sign-in help 1 joined\0";
        let over = [begins, self.place.as_bytes(), self.public()].concat();
        answer["v"] == 1 && self.signed_by_the_mac(&over, &sig)
    }

    fn signed_by_the_mac(&self, over: &[u8], sig: &[u8]) -> bool {
        let mac = UnparsedPublicKey::new(&ED25519, &self.mac);
        mac.verify(over, sig).is_ok()
    }

    /// A question. `change` makes a wrong one of it.
    pub fn asks(&mut self, change: impl FnOnce(&mut Value)) -> String {
        let time = SystemTime::now().duration_since(UNIX_EPOCH).unwrap();
        let time = time.as_secs();
        (self.nonce, self.fresh) = (rand::random(), rand::random());
        let (nonce, fresh) = (self.nonce, public_of(&self.fresh));
        let begins = b"iogrid sign-in help 1 ask\0";
        let place = self.place.as_bytes();
        let over = [begins, place, &time.to_be_bytes(), &nonce, &fresh].concat();
        let sig = self.key.sign(&over);
        let mut body = json!({
            "v": 1, "phone": encode(self.public()), "time": time, "nonce": encode(&nonce), "fresh": encode(&fresh),
            "sig": encode(sig.as_ref()),
        });
        change(&mut body);
        self.secrets.extend([
            nonce.into(),
            self.fresh.into(),
            fresh.into(),
            sig.as_ref().into(),
        ]);
        body.to_string()
    }

    /// Checks the signature of the answer to the last question, and opens it.
    pub fn opens(&self, raw: &[u8]) -> Option<Vec<u8>> {
        let rest = raw.strip_prefix(b"IOGRIDH1")?;
        let (encapsulated, rest) = rest.split_first_chunk::<32>()?;
        let (sig, closed) = rest.split_first_chunk::<64>()?;
        let fresh = public_of(&self.fresh);
        let question = [self.place.as_bytes(), &self.nonce, &fresh].concat();
        let begins = b"iogrid sign-in help 1 answer\0";
        let over = [&begins[..], &question, encapsulated, closed].concat();
        if !self.signed_by_the_mac(&over, sig) {
            return None;
        }
        let info = [&b"iogrid envelope 1 sign-in help\0"[..], &question].concat();
        let private = <X25519 as Kem>::PrivateKey::from_bytes(&self.fresh).ok()?;
        let encapsulated = <X25519 as Kem>::EncappedKey::from_bytes(encapsulated).ok()?;
        let mut context = hpke::setup_receiver::<AesGcm256, HkdfSha256, X25519>(
            &OpModeR::Base,
            &private,
            &encapsulated,
            &info,
        )
        .ok()?;
        context.open(closed, &[]).ok()
    }
}

/// As a log could have it: base64, hex, the list of its bytes, or raw.
pub fn forms(bytes: &[u8]) -> [String; 4] {
    let hex: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    let list = format!("{bytes:?}");
    [
        encode(bytes),
        hex,
        list.trim_matches(['[', ']']).into(),
        String::from_utf8_lossy(bytes).into(),
    ]
}
