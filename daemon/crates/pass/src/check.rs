//! What every door does with a pass: contract, sections 4 and 7. The words are the same as in Go and TypeScript.

use std::collections::HashMap;

use ring::signature::{UnparsedPublicKey, ED25519};
use serde::Deserialize;

use crate::{decode, decode_key, encode, is_id, sha256};

/// A door compares these bytes and chooses nothing by them.
const HEAD: (&str, &str) = (r#"{"alg":"EdDSA","kid":""#, r#"","typ":"iogrid-pass+jwt"}"#);
const LONGEST_TEXT: usize = 2048;
const LONGEST: i64 = 600;
/// How far the clock of a door may be behind ours.
const AHEAD: i64 = 60;
const LEVELS: [&str; 3] = ["standard", "sealed", "encrypted-memory"];

/// Why a pass is refused.
#[derive(Debug, Clone, Copy, PartialEq, Eq, thiserror::Error)]
pub enum Refusal {
    #[error("form")]
    Form,
    #[error("signature")]
    Signature,
    #[error("early")]
    Early,
    #[error("old")]
    Old,
    #[error("order")]
    Order,
    #[error("run")]
    Run,
    #[error("key")]
    Key,
    #[error("level")]
    Level,
    #[error("checked")]
    Checked,
    #[error("version")]
    Version,
}

/// What ioGrid says about a room.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct Pass {
    iss: String,
    jti: String,
    #[serde(rename = "iat")]
    pub from: i64,
    #[serde(rename = "exp")]
    pub until: i64,
    pub order: String,
    pub run: String,
    pub level: String,
    pub checked: bool,
    pub version: String,
    room: String,
}

/// What a door asks of a pass. The order is always compared; what is empty of the others is not asked.
#[derive(Debug, Clone, Copy, Default)]
pub struct Needs<'a> {
    pub order: &'a str,
    pub run: &'a str,
    pub room: Option<[u8; 32]>,
    pub level: &'a str,
    pub checked: bool,
    pub version: &'a str,
}

/// The public keys that sign passes. Without any, it takes none.
#[derive(Debug, Clone, Default)]
pub struct Keys(HashMap<String, [u8; 32]>);

#[derive(Deserialize)]
struct Set {
    keys: Vec<Jwk>,
}

#[derive(Deserialize)]
struct Jwk {
    #[serde(default)]
    kty: String,
    #[serde(default)]
    crv: String,
    #[serde(default, rename = "use")]
    used_for: String,
    #[serde(default)]
    kid: String,
    #[serde(default)]
    x: String,
}

impl Keys {
    /// Reads the set that ioGrid publishes. It leaves out keys of another kind, and one whose id is not its own.
    pub fn read(json: &str) -> Option<Self> {
        let set: Set = serde_json::from_str(json).ok()?;
        let good = |k: Jwk| {
            let public = decode_key(&k.x)?;
            let id = encode(&sha256(&[
                br#"{"crv":"Ed25519","kty":"OKP","x":""#,
                k.x.as_bytes(),
                br#""}"#,
            ]));
            (k.kty == "OKP" && k.crv == "Ed25519" && k.used_for == "sig" && k.kid == id)
                .then_some((id, public))
        };
        let keys: HashMap<_, _> = set.keys.into_iter().filter_map(good).collect();
        (!keys.is_empty()).then_some(Self(keys))
    }

    /// The pass, if one of the keys has signed it and it is what the door needs now, in seconds since 1970.
    pub fn check(&self, text: &str, needs: &Needs, now: i64) -> Result<Pass, Refusal> {
        let pass = self.pass(text)?;
        if now < pass.from - AHEAD {
            return Err(Refusal::Early);
        }
        if now >= pass.until {
            return Err(Refusal::Old);
        }
        pass.fits(needs)?;
        Ok(pass)
    }

    /// Only that we have signed it. It reads the body only when the signature is good.
    pub(crate) fn pass(&self, text: &str) -> Result<Pass, Refusal> {
        let form = Refusal::Form;
        let parts: Vec<&str> = text.split('.').collect();
        let [head, body, signature] = parts[..] else {
            return Err(form);
        };
        if text.len() > LONGEST_TEXT {
            return Err(form);
        }
        let head = String::from_utf8(decode(head).ok_or(form)?).map_err(|_| form)?;
        let id = head
            .strip_prefix(HEAD.0)
            .and_then(|rest| rest.strip_suffix(HEAD.1))
            .ok_or(form)?;
        decode_key(id).ok_or(form)?;
        let signature = decode(signature).filter(|s| s.len() == 64).ok_or(form)?;
        let signed = &text[..text.len() - parts[2].len() - 1];
        let key = self.0.get(id).ok_or(Refusal::Signature)?;
        UnparsedPublicKey::new(&ED25519, key)
            .verify(signed.as_bytes(), &signature)
            .map_err(|_| Refusal::Signature)?;
        // Read as text first: in a field that it does not know, the library passes over bytes that are none.
        let body = String::from_utf8(decode(body).ok_or(form)?).map_err(|_| form)?;
        let pass: Pass = serde_json::from_str(&body).map_err(|_| form)?;
        let good = pass.iss == "iogrid"
            && [&pass.jti, &pass.order, &pass.run]
                .into_iter()
                .all(|id| is_id(id))
            && LEVELS.contains(&pass.level.as_str())
            && version(&pass.version).is_some()
            && pass.key().is_some()
            && pass.from > 0
            && (1..=LONGEST).contains(&pass.until.saturating_sub(pass.from));
        good.then_some(pass).ok_or(form)
    }
}

impl Pass {
    /// The public key of the room.
    pub(crate) fn key(&self) -> Option<[u8; 32]> {
        decode_key(&self.room)
    }

    /// Whether it is what the door needs, whatever the time.
    pub(crate) fn fits(&self, needs: &Needs) -> Result<(), Refusal> {
        if self.order != needs.order {
            return Err(Refusal::Order);
        }
        if !needs.run.is_empty() && self.run != needs.run {
            return Err(Refusal::Run);
        }
        if needs.room.is_some() && self.key() != needs.room {
            return Err(Refusal::Key);
        }
        // A word that is no level is reached by none.
        let rank = |level: &str| LEVELS.iter().position(|l| *l == level);
        if !needs.level.is_empty()
            && (rank(needs.level).is_none() || rank(&self.level) < rank(needs.level))
        {
            return Err(Refusal::Level);
        }
        if needs.checked && !self.checked {
            return Err(Refusal::Checked);
        }
        if !needs.version.is_empty()
            && (version(needs.version).is_none() || version(&self.version) < version(needs.version))
        {
            return Err(Refusal::Version);
        }
        Ok(())
    }
}

/// Reads `0.1.10`, and nothing else.
pub(crate) fn version(text: &str) -> Option<[u16; 3]> {
    let numbers: Option<Vec<u16>> = text
        .split('.')
        .map(|part| part.parse().ok().filter(|n: &u16| n.to_string() == part))
        .collect();
    numbers?.try_into().ok()
}
