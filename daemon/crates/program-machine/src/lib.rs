//! The small Linux machine in which a customer's program runs on a Mac (docs/adr/0025).
//!
//! * here: what the machine and iogridd say to each other, for both of them.
//! * [`user`]: which user of an image a program is.
//! * `unpack`, `serve` and `inside`: the machine itself. `main.rs` makes it out of them.
//!
//! They talk over connections. The machine says first that it is there ([`Say::Hello`]), then iogridd says what
//! one is for ([`Ask`]). Everything is a frame: a letter for its kind, its length in four bytes, and that many
//! bytes. What stands between them (`tart run`) does not pass on that one side has ended, so both sides say it:
//! [`Kind::End`] after the last byte of one direction, and [`Kind::Bye`] when nobody listens here any more.

#![forbid(unsafe_code)]
#![warn(missing_docs)]

use std::io;
use std::time::Duration;

use serde::{Deserialize, Serialize};

#[cfg(target_os = "linux")]
pub mod inside;
#[cfg(target_os = "linux")]
pub mod serve;
#[cfg(all(target_os = "linux", feature = "stand-in"))]
pub mod stand_in;
#[cfg(target_os = "linux")]
pub mod unpack;
pub mod user;

/// Where the machine listens on its socket to the Mac. Tart knows only this one.
pub const PORT: u32 = 8080;
/// No frame is longer, but for an [`Ask`].
pub const LONGEST: usize = 64 << 10;
/// The arguments and settings of a customer have 64 KB together (`programs.Order`), and six times as much at
/// most when they are written as JSON.
pub const LONGEST_ASK: usize = 1 << 20;
/// So often iogridd says that it is there ([`Tell::Here`]).
pub const BEAT: Duration = Duration::from_secs(10);
/// A machine to which nobody has said that for so long switches itself off. The end of the connection would not
/// tell it: `tart run` goes on when iogridd has died, and does not say so.
pub const LEASE: Duration = Duration::from_secs(60);
/// What stands before each frame.
pub const HEAD: usize = 5;

/// What a frame is.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Kind {
    /// JSON: an [`Ask`], a [`Tell`] or a [`Say`].
    Words,
    /// Bytes of a connection to a port, or of what the program writes.
    Data,
    /// There are no more bytes from this side.
    End,
    /// This side is gone. The other one closes the connection.
    Bye,
}

impl Kind {
    const ALL: [(u8, Self); 4] = [
        (b'w', Self::Words),
        (b'd', Self::Data),
        (b'e', Self::End),
        (b'b', Self::Bye),
    ];
}

/// Which of them it is, and how many bytes follow. Whoever says something else than this is not believed any
/// further.
pub fn read_head(head: [u8; HEAD], longest: usize) -> io::Result<(Kind, usize)> {
    let [kind, length @ ..] = head;
    let length = u32::from_be_bytes(length) as usize;
    let kind = Kind::ALL.into_iter().find(|(letter, _)| *letter == kind);
    let fits = |(_, kind): &(u8, Kind)| {
        let most = match kind {
            Kind::Words => longest,
            Kind::Data => LONGEST,
            Kind::End | Kind::Bye => 0,
        };
        length <= most
    };
    match kind.filter(fits) {
        Some((_, kind)) => Ok((kind, length)),
        None => Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "the other side does not keep to the form",
        )),
    }
}

/// One frame, ready to be sent. `bytes` are not more than the kind allows.
pub fn frame(kind: Kind, bytes: &[u8]) -> Vec<u8> {
    let letter = Kind::ALL.iter().find(|(_, k)| *k == kind);
    let length = u32::try_from(bytes.len()).unwrap_or(u32::MAX);
    let mut frame = Vec::with_capacity(HEAD + bytes.len());
    frame.push(letter.map_or(0, |(letter, _)| *letter));
    frame.extend(length.to_be_bytes());
    frame.extend(bytes);
    frame
}

/// The same for words.
pub fn words(words: &impl Serialize) -> io::Result<Vec<u8>> {
    Ok(frame(Kind::Words, &serde_json::to_vec(words)?))
}

/// What iogridd wants with a connection.
#[derive(Serialize, Deserialize)]
#[serde(rename_all = "snake_case", deny_unknown_fields)]
pub enum Ask {
    /// Start the program. It is asked once. The connection brings what the program writes and how it ended, and
    /// it is the machine's right to run: when it breaks, or nobody says [`Tell::Here`] on it for the time of a
    /// [`LEASE`], the machine switches itself off.
    Start(Box<Start>),
    /// A way to this port of the program.
    Connect(u16),
}

/// The program. Its fields are in no log: there are the customer's settings in it.
#[derive(Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Start {
    /// The parts of its files in the archive, `sha256:…`, the lowest first.
    pub layers: Vec<String>,
    /// The command.
    pub args: Vec<String>,
    /// `NAME=value`, all of them.
    pub env: Vec<String>,
    /// The folder in which it begins.
    pub cwd: String,
    /// As the image says it, see [`user::find`].
    pub user: String,
    /// How it is asked to end, as the image says it.
    pub stop_signal: String,
    /// All of its memory.
    pub memory_mib: u32,
}

/// What iogridd says to a program that runs.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case", deny_unknown_fields)]
pub enum Tell {
    /// There is still somebody who wants it to run.
    Here,
    /// Ask it to end, and end it after so many milliseconds.
    Stop(u64),
}

/// What the machine says.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case", deny_unknown_fields)]
pub enum Say {
    /// The first word on each connection.
    Hello,
    /// The files are unpacked, and the program has begun.
    Runs,
    /// The way to the port is open.
    Open,
    /// The program has ended. 128 and the number of the signal if one ended it.
    Ended {
        /// From 0 to 255.
        code: i32,
        /// It wanted more memory than it has.
        memory: bool,
    },
    /// It could not be done.
    No(No),
}

/// Why something could not be done, in words without anything of the customer.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case", deny_unknown_fields)]
pub enum No {
    /// The files of the image are at fault.
    Image(String),
    /// The command cannot be started.
    Start(String),
    /// The machine is at fault.
    Here(String),
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_frame_is_read_as_it_was_written() {
        let say = Say::Ended {
            code: 137,
            memory: true,
        };
        let sent = words(&say).unwrap();
        let (kind, length) = read_head(sent[..HEAD].try_into().unwrap(), LONGEST).unwrap();
        assert_eq!((kind, length), (Kind::Words, sent.len() - HEAD));
        assert_eq!(serde_json::from_slice::<Say>(&sent[HEAD..]).unwrap(), say);
        assert_eq!(frame(Kind::End, b""), [b'e', 0, 0, 0, 0]);
        assert_eq!(frame(Kind::Data, b"xy"), [b'd', 0, 0, 0, 2, b'x', b'y']);
    }

    #[test]
    fn a_stranger_who_keeps_to_no_form_is_not_believed() {
        for head in [
            [0, 0, 0, 0, 0],
            [b'x', 0, 0, 0, 1],
            [b'd', 0, 1, 0, 1],
            [b'd', 0xff, 0xff, 0xff, 0xff],
            [b'w', 0, 1, 0, 1],
            [b'e', 0, 0, 0, 1],
            [b'b', 0, 0, 0, 1],
        ] {
            assert!(read_head(head, LONGEST).is_err(), "{head:?}");
        }
        assert!(read_head([b'w', 0, 1, 0, 1], LONGEST_ASK).is_ok());
        for text in [
            r#"{"ended":{"code":0}}"#,
            r#"{"ended":{"code":0,"memory":false,"more":1}}"#,
            r#""running""#,
            r#"{"no":{"other":"x"}}"#,
        ] {
            assert!(serde_json::from_str::<Say>(text).is_err(), "{text}");
        }
    }
}
