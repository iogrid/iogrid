//! The second key of a connection (ADR 0025).
//!
//! WireGuard agrees on its keys with X25519. A quantum computer of the future opens that, also for what somebody has
//! recorded today. So the phone and this program mix in a second secret, made with ML-KEM-768 (FIPS 203): the phone sends
//! the public half of a new key with each connection, and we answer with a secret that is closed with it. WireGuard takes
//! it as its preshared key. Its own key stays, so the second one can only add to what there is.
//!
//! The Coordinator passes both on and learns nothing from them. Here the secret is in memory only: after a start of this
//! program the phone hears nothing, and asks for a new connection by itself.

use std::collections::HashMap;

use base64::engine::general_purpose::STANDARD;
use base64::Engine as _;
use ml_kem::kem::{Encapsulate, Key};
use ml_kem::ml_kem_768::EncapsulationKey;
use sha2::{Digest, Sha256};

use crate::peer_binder::AssignedSession;

/// What both ends of one connection know and nobody else. It stands in no log.
#[derive(Clone, PartialEq, Eq)]
pub struct SecondKey(pub(crate) [u8; 32]);

impl std::fmt::Debug for SecondKey {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("SecondKey(..)")
    }
}

/// The answer to one phone.
#[derive(Debug, Clone)]
pub struct Answer {
    ask: String,
    /// What the phone opens, base64.
    pub(crate) sealed: String,
    pub(crate) key: SecondKey,
}

/// The answers for the connections that are there now.
#[derive(Debug, Default)]
pub struct SecondKeys {
    by_session: HashMap<String, Answer>,
}

impl SecondKeys {
    /// Answers the question of a new connection, the same one each time it comes. `None` when the phone asks nothing or
    /// something that is no key: then the connection has WireGuard's own key alone.
    pub(crate) fn answer(&mut self, session: &AssignedSession, ours: &str) -> Option<&Answer> {
        let ask = session.mlkem768_key.trim();
        if ask.is_empty() {
            self.by_session.remove(&session.session_id);
            return None;
        }
        let known = self.by_session.get(&session.session_id);
        if known.is_none_or(|a| a.ask != ask) {
            let Some((sealed, key)) = seal(ask, ours, &session.customer_wg_public_key) else {
                tracing::warn!(session_id = %session.session_id, "the question for a second key is no key");
                return None;
            };
            let ask = ask.to_owned();
            self.by_session
                .insert(session.session_id.clone(), Answer { ask, sealed, key });
        }
        self.by_session.get(&session.session_id)
    }

    /// What WireGuard needs for a connection that is there already. An `Err` says that it has a second key, or is about
    /// to get one, and that we do not know it: nobody can be let in without it.
    pub(crate) fn of(&self, session: &AssignedSession) -> Result<Option<SecondKey>, Unknown> {
        let known = self.by_session.get(&session.session_id);
        // A server from before the second key says nothing. Then it is as it was.
        let has = session.mlkem768.unwrap_or(known.is_some());
        if !has && session.mlkem768_key.trim().is_empty() {
            return Ok(None);
        }
        match known {
            Some(answer) => Ok(Some(answer.key.clone())),
            None => Err(Unknown),
        }
    }

    /// Forgets the connections that have ended.
    pub(crate) fn retain(&mut self, is_there: impl Fn(&str) -> bool) {
        self.by_session.retain(|session, _| is_there(session));
    }
}

/// See [`SecondKeys::of`].
#[derive(Debug)]
pub(crate) struct Unknown;

/// Makes a secret for whoever has the other half of `ask`. `ours` and `theirs` are the WireGuard keys of both ends.
fn seal(ask: &str, ours: &str, theirs: &str) -> Option<(String, SecondKey)> {
    let ask = STANDARD.decode(ask).ok()?;
    let ask = Key::<EncapsulationKey>::try_from(ask.as_slice()).ok()?;
    let (sealed, secret) = EncapsulationKey::new(&ask).ok()?.encapsulate();
    let key = mix(&secret, ours, theirs)?;
    Some((STANDARD.encode(sealed), key))
}

/// The key for WireGuard. It is good for these two ends alone. The app makes the same (mobile/iphone, SecondKey.swift).
fn mix(secret: &[u8], ours: &str, theirs: &str) -> Option<SecondKey> {
    let mut mixed = Sha256::new_with_prefix(b"ioGrid VPN, second key\n");
    mixed.update(secret);
    for end in [ours, theirs] {
        let end = STANDARD.decode(end.trim()).ok()?;
        mixed.update(<[u8; 32]>::try_from(end).ok()?);
    }
    Some(SecondKey(mixed.finalize().into()))
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use ml_kem::kem::{Decapsulate, KeyExport};
    use ml_kem::ml_kem_768::DecapsulationKey;

    /// The phone of the tests.
    pub(crate) struct Phone(DecapsulationKey);

    impl Phone {
        pub(crate) fn new(seed: u8) -> Self {
            Self(DecapsulationKey::from_seed([seed; 64].into()))
        }
        pub(crate) fn ask(&self) -> String {
            STANDARD.encode(self.0.encapsulation_key().to_bytes())
        }
        pub(crate) fn open(&self, sealed: &str, theirs: &str, mine: &str) -> SecondKey {
            let sealed = STANDARD.decode(sealed).unwrap();
            let secret = self.0.decapsulate(&sealed.as_slice().try_into().unwrap());
            mix(&secret, theirs, mine).unwrap()
        }
    }

    fn asks(session: &str, ask: &str, theirs: &str) -> AssignedSession {
        serde_json::from_value(serde_json::json!({
            "session_id": session, "customer_id": "c", "region": "r", "current_provider_id": "p",
            "customer_wg_public_key": theirs, "mlkem768_key": ask,
        }))
        .unwrap()
    }

    fn end(byte: u8) -> String {
        STANDARD.encode([byte; 32])
    }

    #[test]
    fn both_ends_have_the_same_key_and_no_other_connection_has_it() {
        let (phone, mut keys) = (Phone::new(7), SecondKeys::default());
        let first = asks("first", &phone.ask(), &end(2));
        let answer = keys.answer(&first, &end(1)).unwrap().clone();
        assert_eq!(phone.open(&answer.sealed, &end(1), &end(2)), answer.key);
        assert_ne!(phone.open(&answer.sealed, &end(1), &end(3)), answer.key);
        assert_ne!(phone.open(&answer.sealed, &end(2), &end(1)), answer.key);
        assert_ne!(
            Phone::new(8).open(&answer.sealed, &end(1), &end(2)),
            answer.key
        );

        // The answer did not arrive: the same one again. Another question has another one.
        let again = keys.answer(&first, &end(1)).unwrap();
        assert_eq!((&again.sealed, &again.key), (&answer.sealed, &answer.key));
        let other = asks("first", &Phone::new(9).ask(), &end(2));
        assert_ne!(keys.answer(&other, &end(1)).unwrap().key, answer.key);
        let second = asks("second", &phone.ask(), &end(2));
        assert_ne!(keys.answer(&second, &end(1)).unwrap().key, answer.key);
        assert_eq!(format!("{:?}", answer.key), "SecondKey(..)");
    }

    #[test]
    fn what_is_no_question_has_no_answer() {
        let mut keys = SecondKeys::default();
        let short = STANDARD.encode([1; 100]);
        let wrong = STANDARD.encode([0xff; 1184]); // the numbers in it are larger than the standard allows
        for ask in ["", "x", &short, &wrong] {
            assert!(keys.answer(&asks("s", ask, &end(2)), &end(1)).is_none());
        }
        let good = asks("s", &Phone::new(1).ask(), "no key");
        assert!(keys.answer(&good, &end(1)).is_none());
        assert!(keys.by_session.is_empty());
    }

    #[test]
    fn a_connection_whose_key_is_not_known_is_not_let_in() {
        let (phone, mut keys) = (Phone::new(7), SecondKeys::default());
        let mut session = asks("s", &phone.ask(), &end(2));
        assert!(keys.of(&session).is_err(), "not answered yet");
        let key = keys.answer(&session, &end(1)).unwrap().key.clone();
        assert_eq!(keys.of(&session).unwrap(), Some(key.clone()));
        session.mlkem768_key.clear();
        assert_eq!(
            keys.of(&session).unwrap(),
            Some(key.clone()),
            "a server of before says nothing"
        );
        assert_eq!(SecondKeys::default().of(&session).unwrap(), None);
        session.mlkem768 = Some(false);
        assert_eq!(keys.of(&session).unwrap(), None, "the answer came too late");
        session.mlkem768 = Some(true);
        assert_eq!(keys.of(&session).unwrap(), Some(key));
        assert!(SecondKeys::default().of(&session).is_err(), "after a start");
        keys.retain(|id| id != "s");
        assert!(keys.of(&session).is_err());
    }

    /// The same numbers stand in the tests of the app, which opens them with Apple's library.
    #[test]
    fn the_app_opens_what_we_close() {
        let phone = Phone(DecapsulationKey::from_seed(
            std::array::from_fn(|i| i as u8).into(),
        ));
        let sealed = include_str!("second_key.sealed.txt").trim();
        let key = phone.open(sealed, &end(1), &end(2));
        assert_eq!(
            STANDARD.encode(key.0),
            "o6mF3MRxaptFd25agSrkuRc+asX9wlaFMbKjAGPcSL4="
        );
    }
}
