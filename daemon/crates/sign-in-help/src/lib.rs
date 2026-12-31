//! The Mac's side of help with signing in (docs/contracts/sign-in-help-v1.md): an iPhone asks the Mac of its own
//! person, through ioGrid, for nine values of this Mac, and only that iPhone can read the answer.
//!
//! * It is off until somebody at this Mac switches it on ([`Help::switch`]); nothing that comes over the line can.
//! * An iPhone is let in only by the code that this Mac shows ([`Help::invite`]). Only when somebody at this Mac has
//!   switched that on too ([`Help::switch_others`]), those of other people come by themselves
//!   (docs/contracts/sign-in-help-find-v1.md).
//! * **No value, key, nonce or place stands in a log, in an error or in what `Debug` prints.** So a refusal never
//!   says why, and the error of a library that quotes what it has read is left out.
//!
//! What asks Apple's framework is behind [`ThisMac`]: it needs a Mac, and the account of its owner
//! ([`this_mac`]).

// Only what speaks with that framework needs it.
#![deny(unsafe_code)]

mod help;
mod state;
#[cfg(test)]
mod tests;
pub mod this_mac;
mod words;

pub use help::{Help, No, Phone, Seen, ThisMac, MAX_VALUES, MOST_PHONES};
pub use state::FILE;
