//! What the two ends and the service say to each other (docs/contracts/direct-v1.md, section 3). The other end
//! of these words is `coordinator/direct/words.go`; the tests of both read the same examples.

use std::ops::RangeInclusive;

use base64::prelude::{Engine, BASE64_STANDARD};
use serde::{Deserialize, Serialize};

/// The most bytes of a message, and of a packet that the service passes on.
pub(crate) const MAX_TEXT: usize = 8 << 10;
pub(crate) const MAX_PACKET: usize = 1500;
/// How many STUN servers are asked at most.
const MAX_STUN: usize = 4;
/// The longest of what the other end says about itself. ICE (RFC 8445, 5.3) lets both names be longer, and nobody
/// needs that: a check that does not fit into its packet would end this program.
const USER: RangeInclusive<usize> = 4..=64;
const PASSWORD: RangeInclusive<usize> = 22..=128;
const MAX_CANDIDATE: usize = 256;
/// A signature of ECDSA with P-256 has 72 bytes at most.
const MAX_SIGNATURE: usize = 80;
/// The certificates of this contract have less than 1 KB.
const MAX_CERT: usize = 4 << 10;

/// The kinds that this end sends or hears. Any other one ends the pipe.
pub(crate) const OPEN: &str = "open";
pub(crate) const READY: &str = "ready";
pub(crate) const TRY: &str = "try";
pub(crate) const AT: &str = "at";
pub(crate) const AGAIN: &str = "again";
pub(crate) const COUNT: &str = "count";
pub(crate) const BUDGET: &str = "budget";
pub(crate) const END: &str = "end";

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub(crate) struct Message {
    #[serde(rename = "t")]
    pub kind: String,
    #[serde(with = "text", skip_serializing_if = "Vec::is_empty")]
    pub cert: Vec<u8>,
    /// Which customer it is, in a word that says nothing to us. A certificate is no secret: two who show the
    /// same one are not the same.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub who: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub stun: Vec<String>,
    #[serde(skip_serializing_if = "is_zero32")]
    pub round: u32,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub user: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub password: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub candidate: String,
    #[serde(skip_serializing_if = "is_false")]
    pub counted: bool,
    #[serde(skip_serializing_if = "is_false")]
    pub hidden: bool,
    #[serde(skip_serializing_if = "is_zero")]
    pub call: u64,
    #[serde(skip_serializing_if = "is_zero")]
    pub units: u64,
    #[serde(with = "text", skip_serializing_if = "Vec::is_empty")]
    pub signature: Vec<u8>,
}

fn is_zero(n: &u64) -> bool {
    *n == 0
}
fn is_zero32(n: &u32) -> bool {
    *n == 0
}
fn is_false(b: &bool) -> bool {
    !*b
}

/// Bytes are base64 in JSON.
mod text {
    use super::*;
    use serde::{de::Error, Deserializer, Serializer};

    pub(super) fn serialize<S: Serializer>(bytes: &[u8], to: S) -> Result<S::Ok, S::Error> {
        to.serialize_str(&BASE64_STANDARD.encode(bytes))
    }
    pub(super) fn deserialize<'d, D: Deserializer<'d>>(from: D) -> Result<Vec<u8>, D::Error> {
        let text = Option::<String>::deserialize(from)?.unwrap_or_default();
        BASE64_STANDARD
            .decode(text)
            .map_err(|_| D::Error::custom("no base64"))
    }
}

/// Something came that is not in the contract. It does not say what: it may hold a password.
#[derive(Debug, thiserror::Error, PartialEq, Eq)]
#[error("a message that is not in the contract")]
pub(crate) struct Wrong;

impl Message {
    pub(crate) fn new(kind: &str) -> Self {
        Self {
            kind: kind.into(),
            ..Self::default()
        }
    }

    pub(crate) fn read(raw: &[u8]) -> Result<Self, Wrong> {
        if raw.len() > MAX_TEXT {
            return Err(Wrong);
        }
        let m: Self = serde_json::from_slice(raw).map_err(|_| Wrong)?;
        let ok = match m.kind.as_str() {
            OPEN => !m.cert.is_empty() && m.stun.len() <= MAX_STUN && m.who.len() <= 64,
            READY => !m.cert.is_empty(),
            TRY => m.round > 0 && is_ice(&m.user, USER) && is_ice(&m.password, PASSWORD),
            AT => m.round > 0 && (1..=MAX_CANDIDATE).contains(&m.candidate.len()),
            AGAIN | BUDGET | END => true,
            COUNT => m.call > 0 && m.units > 0 && (1..=MAX_SIGNATURE).contains(&m.signature.len()),
            _ => false,
        };
        if ok && m.cert.len() <= MAX_CERT {
            Ok(m)
        } else {
            Err(Wrong)
        }
    }

    pub(crate) fn write(&self) -> Vec<u8> {
        serde_json::to_vec(self).unwrap_or_default() // it has only words and numbers
    }
}

/// Whether this is a name or a password of ICE: letters, digits, + and / (RFC 8839, 5.4).
fn is_ice(text: &str, length: RangeInclusive<usize>) -> bool {
    let known = |b: u8| b.is_ascii_alphanumeric() || b == b'+' || b == b'/';
    length.contains(&text.len()) && text.bytes().all(known)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::Value;

    /// The same file as for the other end.
    const EXAMPLES: &str = include_str!("../../../../docs/contracts/direct-v1/vectors.json");

    #[test]
    fn the_words_are_those_of_the_contract() {
        let examples: Value = serde_json::from_str(EXAMPLES).unwrap();
        for one in examples["home"].as_array().unwrap() {
            let raw = one.to_string();
            let m = Message::read(raw.as_bytes()).unwrap_or_else(|_| panic!("{raw}"));
            let again: Value = serde_json::from_slice(&m.write()).unwrap();
            assert_eq!(&again, one);
        }
        for one in examples["wrong"].as_array().unwrap() {
            assert_eq!(
                Message::read(one.to_string().as_bytes()),
                Err(Wrong),
                "{one}"
            );
        }
        assert_eq!(Message::read(&[b' '; MAX_TEXT + 1]), Err(Wrong));
    }

    #[test]
    fn a_field_that_is_new_is_left_out() {
        let m = Message::read(br#"{"t":"again","colour":"blue"}"#).unwrap();
        assert_eq!(m, Message::new(AGAIN));
    }
}
