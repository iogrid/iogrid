//! The room's side of docs/contracts/room-v1.md: a piece of work on this computer gets a key pair of its own, asks
//! for a pass that says so, renews it, and opens what customers have closed for it (docs/adr/0021).
//!
//! **No room uses it yet**, and nothing here can prove more than the level `standard`.
//!
//! What it promises about the private key: it lies in one page of memory that the system neither writes to the
//! swap nor (on Linux) into a core dump or a child process, and it is wiped when the room closes. What it cannot
//! promise: an administrator of an ordinary computer can read the memory of every program.

mod check;
mod clock;
mod envelope;
mod lease;
mod office;
mod room;
mod secret;
#[cfg(test)]
mod vectors;

pub use check::{Keys, Needs, Pass, Refusal};
// The same care for a key and for what is closed, for the crate `sign-in-help`.
pub use clock::now;
pub use envelope::close;
pub use lease::{keep, Over, Proof, Proves};
pub use office::{Ask, No, Office, Service};
pub use room::Room;
pub use secret::{burn, Locked};

use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use base64::Engine;

/// Why something was not opened, or why there is no room.
#[derive(Debug, thiserror::Error)]
pub enum Error {
    /// The system does not keep the page of the key in memory, or gives none.
    #[error("the system does not lock the memory for a key: {0}")]
    Memory(String),
    /// The id of an order or a run has another form.
    #[error("an id has 32 hex digits")]
    Id,
    /// The version of this program has another form.
    #[error("a version has three numbers")]
    Version,
    /// The room is closed, or it has no pass now.
    #[error("the room is closed or has no pass")]
    Closed,
    /// It was closed for another room, another run, another pass or another order.
    #[error("the envelope is for somebody else")]
    NotForUs,
    /// It was changed on the way, or its end is missing.
    #[error("the envelope was changed or is not complete")]
    Changed,
    #[error(transparent)]
    Io(#[from] std::io::Error),
}

/// base64url without `=`. It refuses a second way to write the same bytes.
pub fn decode(text: &str) -> Option<Vec<u8>> {
    URL_SAFE_NO_PAD.decode(text).ok()
}

/// base64url without `=`.
pub fn encode(bytes: &[u8]) -> String {
    URL_SAFE_NO_PAD.encode(bytes)
}

fn decode_key(text: &str) -> Option<[u8; 32]> {
    decode(text)?.try_into().ok()
}

fn sha256(parts: &[&[u8]]) -> [u8; 32] {
    let mut sum = ring::digest::Context::new(&ring::digest::SHA256);
    for part in parts {
        sum.update(part);
    }
    let mut out = [0; 32];
    out.copy_from_slice(sum.finish().as_ref());
    out
}

fn is_id(text: &str) -> bool {
    text.len() == 32 && text.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}
