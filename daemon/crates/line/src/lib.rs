//! The line that this computer opens outwards to ioGrid, so that requests reach the programs on it without an
//! open port at home (docs/adr/0015, docs/contracts/line-v1.md). Here are its words; the tests of the service
//! read the same `vectors.json`.
//!
//! Over the same line this computer helps its own person with signing in ([`Helps`],
//! docs/contracts/sign-in-help-v1.md).

#[cfg(test)]
mod far;
mod help;
mod keep;
pub mod own_devices;
mod serve;
mod share;

use std::time::Duration;

use serde::{Deserialize, Deserializer, Serialize};

pub use help::{Helping, Helps, Said, Wish};
pub use keep::keep_open;
pub use share::Share;

/// Where the line goes to, at the host that this program knows for its other calls.
pub const PATH: &str = "/v1/line";
/// The subprotocol of the WebSocket.
pub const PROTOCOL: &str = "iogrid-line-1";
/// How often each end says that it is there.
pub const SIGN_EVERY: Duration = Duration::from_secs(2);
/// How long nothing may come before the other end is gone.
pub const GONE_AFTER: Duration = Duration::from_secs(6);
/// How long a line that is to move still serves the requests that are open on it.
pub const MOVE_WITHIN: Duration = Duration::from_secs(30);
/// The most bytes of a text message.
pub const MAX_TEXT: usize = 4 << 10;
/// The most bytes of a binary message.
pub const MAX_BINARY: usize = 64 << 10;

/// The length of a key: 256 random bits in base64url without its end.
const KEY_LETTERS: usize = 43;

/// The key for the next line. It stands in no log.
#[derive(Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(try_from = "String", into = "String")]
pub struct Key(String);

impl std::fmt::Debug for Key {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("Key(hidden)")
    }
}

impl TryFrom<String> for Key {
    type Error = &'static str;
    fn try_from(s: String) -> Result<Self, Self::Error> {
        (s.len() == KEY_LETTERS)
            .then_some(Self(s))
            .ok_or("a key has 43 letters")
    }
}

impl From<Key> for String {
    fn from(key: Key) -> Self {
        key.0
    }
}

/// Where help with signing in is to be found (docs/contracts/sign-in-help-v1.md): it says which computer, and
/// nothing about it. Who knows it can knock there, so it stands in no log.
#[derive(Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(try_from = "String", into = "String")]
pub struct Place(String);

impl Place {
    /// Its 32 letters.
    pub fn as_str(&self) -> &str {
        &self.0
    }
}

impl std::fmt::Debug for Place {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("Place(hidden)")
    }
}

impl TryFrom<String> for Place {
    type Error = &'static str;
    fn try_from(s: String) -> Result<Self, Self::Error> {
        let good = s.len() == 32 && s.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'));
        good.then_some(Self(s)).ok_or("a place has 32 hex digits")
    }
}

impl From<Place> for String {
    fn from(place: Place) -> Self {
        place.0
    }
}

/// One text message. Binary messages are the bytes of one HTTP/2 connection and no matter of it.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "t", rename_all = "lowercase")]
pub enum Message {
    /// Ours, the first one.
    Hello {
        /// Of this program.
        version: String,
        /// From the last [`Message::Welcome`] of this run of the program, once.
        #[serde(default, skip_serializing_if = "Option::is_none")]
        key: Option<Key>,
        /// Only while this computer helps with signing in. What is no place is as if it were not there.
        #[serde(
            default,
            skip_serializing_if = "Option::is_none",
            deserialize_with = "a_place_or_none"
        )]
        help: Option<Place>,
        /// Whether it helps other people too (docs/contracts/sign-in-help-find-v1.md). What is no yes is a no.
        #[serde(
            default,
            skip_serializing_if = "std::ops::Not::not",
            deserialize_with = "a_yes_or_none"
        )]
        help_others: bool,
    },
    /// The answer.
    Welcome {
        /// Of this line. For one computer it only grows.
        number: std::num::NonZeroU64,
        /// For the next hello.
        key: Key,
    },
    /// From both ends, every [`SIGN_EVERY`].
    Alive,
    /// Open a second line now. This one serves what is open on it, for [`MOVE_WITHIN`] at most.
    Move,
    /// The last message of the service on this line.
    Bye {
        /// Why.
        why: Why,
    },
}

fn a_place_or_none<'de, D: Deserializer<'de>>(from: D) -> Result<Option<Place>, D::Error> {
    let place = serde_json::Value::deserialize(from)?;
    Ok(place.as_str().and_then(|p| p.to_owned().try_into().ok()))
}

fn a_yes_or_none<'de, D: Deserializer<'de>>(from: D) -> Result<bool, D::Error> {
    Ok(serde_json::Value::deserialize(from)? == true)
}

/// Why the service ends a line.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Why {
    /// Another program with the same identity has a newer line. Who hears it on his newest line opens none
    /// again until he is started anew.
    Replaced,
    /// The key was used before. Come again at once, without one.
    Key,
    /// We have sent something that this line does not have.
    Words,
    /// A reason from after this program was made: come again later.
    #[serde(other)]
    Other,
}

/// A text message that is not in the contract.
#[derive(Debug, thiserror::Error)]
#[error("a message on the line that is not in the contract")]
pub struct Wrong;

impl Message {
    /// Takes a text message apart. Fields that it does not know are left out.
    pub fn read(text: &str) -> Result<Self, Wrong> {
        if text.len() > MAX_TEXT {
            return Err(Wrong);
        }
        // Without the error of the parser: it may quote a key.
        match serde_json::from_str(text) {
            Ok(Self::Hello { version, .. }) if version.is_empty() => Err(Wrong),
            Ok(message) => Ok(message),
            Err(_) => Err(Wrong),
        }
    }

    /// As it is sent.
    pub fn write(&self) -> String {
        serde_json::to_string(self).expect("a message has only words and numbers")
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::Value;

    fn vectors() -> Value {
        serde_json::from_str(include_str!(
            "../../../../docs/contracts/line-v1/vectors.json"
        ))
        .unwrap()
    }

    #[test]
    fn the_words_are_those_of_the_contract() {
        let v = vectors();
        let messages = v["messages"].as_array().unwrap();
        assert!(!messages.is_empty());
        for m in messages {
            let text = m["text"].as_str().unwrap();
            let got = Message::read(text).unwrap();
            let key = |k: &Key| k.0.clone();
            let said = match &got {
                Message::Hello {
                    version,
                    key: k,
                    help,
                    help_others,
                } => {
                    let mut said = serde_json::json!({"kind": "hello", "version": version});
                    if let Some(k) = k {
                        said["key"] = key(k).into();
                    }
                    if let Some(place) = help {
                        said["help"] = place.as_str().into();
                    }
                    if *help_others {
                        said["help_others"] = true.into();
                    }
                    said
                }
                Message::Welcome { number, key: k } => {
                    serde_json::json!({"kind": "welcome", "number": number, "key": key(k)})
                }
                Message::Alive => serde_json::json!({"kind": "alive"}),
                Message::Move => serde_json::json!({"kind": "move"}),
                Message::Bye { why } => serde_json::json!({"kind": "bye", "why": why}),
            };
            let mut want = m.clone();
            want.as_object_mut().unwrap().remove("text");
            assert_eq!(said, want);
            assert_eq!(Message::read(&got.write()).unwrap(), got);
            let hidden = format!("{got:?}");
            assert!(!hidden.contains("AAAA") && !hidden.contains("0123"));
        }
        for text in v["wrong"].as_array().unwrap() {
            let text = text.as_str().unwrap();
            assert!(Message::read(text).is_err(), "{text}");
        }
    }

    #[test]
    fn a_reason_from_later_is_no_fault() {
        let bye = Message::read(r#"{"t":"bye","why":"holiday"}"#).unwrap();
        assert_eq!(bye, Message::Bye { why: Why::Other });
    }
}
