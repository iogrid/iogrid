//! ioGrid's own programs for AI, natively on the Mac of an owner (docs/adr/0019): speech to text, text to speech
//! and answers, on its graphics chip.
//!
//! A customer sends sound or text to the door of ioGrid and never a program. So what runs here is only what
//! stands in [`list`], file for file with its SHA-256; an order names a model of that list and nothing else.
//! Seen from the service it is a program like any other: [`place::AiPlace`] is a [`Place`], and what is in
//! it answers the same requests as the images under `images/`.
//!
//! 1. [`files::Files`] fetches the programs and the models from our own releases.
//! 2. [`keeper`] is a process of its own for each program. It checks the files, starts the program in the
//!    sandbox `native.sb`, looks at its memory, and ends it when iogridd is gone.
//! 3. [`place::AiPlace`] gives the calls to the programs, one at a time on this Mac, and leaves when a build
//!    or a phone needs it.
//!    A running program belongs to one customer: a fresh one begins before the call of another one, and when
//!    nothing has come for a minute (`gate.rs`).
//! 4. [`both::Both`] is that place and the one for customers' own programs together, for a Mac that has both.
//! 5. [`marks`] remember that this Mac went down while a model was at work, and that model stays away. One that
//!    only breaks, again and again, rests longer each time, and is then measured again.
//! 6. [`look`] and [`measure`] say what this Mac is, how fast it is and how long a sound it takes, so that nobody
//!    has to log in to it.
//! 7. [`owner`] says when the owner needs all of this Mac: on its battery, or when it is short of memory.
//!
//! [`Place`]: iogrid_workload_program::Place

#![cfg(unix)]
#![forbid(unsafe_code)]
#![deny(missing_docs)]

pub mod both;
mod brake;
pub mod files;
mod front;
mod gate;
pub mod keeper;
pub mod list;
pub mod look;
pub mod marks;
pub mod measure;
pub mod owner;
pub mod place;

pub use brake::GaveUp;
