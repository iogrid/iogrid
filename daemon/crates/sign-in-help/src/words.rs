//! The bytes that are signed, and those that an answer is made of: contract, sections 2 to 4. The tests of both
//! ends read them from `vectors.json`.

use iogrid_line::Place;

/// The first 8 bytes of an answer.
pub(crate) const MARK: &[u8; 8] = b"IOGRIDH1";

/// What an iPhone brings to show that it has seen the code: the HMAC is over this.
pub(crate) fn join(place: &Place, mac: &[u8; 32], phone: &[u8; 32]) -> Vec<u8> {
    [b"iogrid sign-in help 1 join\0", at(place), mac, phone].concat()
}

/// What the Mac signs when it has let an iPhone in.
pub(crate) fn joined(place: &Place, phone: &[u8; 32]) -> Vec<u8> {
    [b"iogrid sign-in help 1 joined\0", at(place), phone].concat()
}

/// What an iPhone signs that looks for a Mac by itself (docs/contracts/sign-in-help-find-v1.md).
pub(crate) fn find(time: u64, nonce: &[u8; 16], phone: &[u8; 32]) -> Vec<u8> {
    let time = time.to_be_bytes();
    [b"iogrid sign-in help 1 find\0", &time[..], nonce, phone].concat()
}

/// What an iPhone signs when it asks.
pub(crate) fn ask(place: &Place, time: u64, nonce: &[u8; 16], fresh: &[u8; 32]) -> Vec<u8> {
    let time = time.to_be_bytes();
    [
        b"iogrid sign-in help 1 ask\0",
        at(place),
        &time,
        nonce,
        fresh,
    ]
    .concat()
}

/// What the Mac signs under an answer. `key` is the encapsulated one, `closed` what only the iPhone opens.
pub(crate) fn answer(
    place: &Place,
    nonce: &[u8; 16],
    fresh: &[u8; 32],
    key: &[u8; 32],
    closed: &[u8],
) -> Vec<u8> {
    let begins = b"iogrid sign-in help 1 answer\0";
    [begins, at(place), nonce, fresh, key, closed].concat()
}

/// `info` of HPKE: an answer opens only as the one to this question.
pub(crate) fn info(place: &Place, nonce: &[u8; 16], fresh: &[u8; 32]) -> Vec<u8> {
    [b"iogrid envelope 1 sign-in help\0", at(place), nonce, fresh].concat()
}

fn at(place: &Place) -> &[u8] {
    place.as_str().as_bytes()
}
