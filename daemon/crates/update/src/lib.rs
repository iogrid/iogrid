//! How a machine gets a new version of iogridd without its owner (docs/adr/0012, 0029): what is
//! the same on every system.
//!
//! iogridd runs in an account without rights, and its program belongs to root. So there are two
//! sides, and two files between them:
//!
//! - iogridd writes a [`Wish`] into its state folder: a word and a version, nothing else.
//! - The system starts `iogrid-update` as root when that file changes, and with the machine. That
//!   is the program of the version that runs, under a second name, so it is still there when a
//!   new one does not start. It does the wish and writes into a file that everybody may read
//!   how far it is ([`Said`]).
//!
//! What root does with a version it decides itself, whatever the wish says: it knows the one
//! address, takes only what is ours, and only a higher version than its own. The old program
//! comes back when the new one does not start or does not reach our server, also when the machine
//! lost its power in between.
//!
//! The way through all that is [`System::run`]. What a system does in its own manner stands in
//! the trait [`System`]: whose a file is, how the new version gets into its place and the old one
//! back, and what the running program says of itself. A Mac asks Apple whose a file is, and the
//! others look at our own signature ([`signed`] and [`ours`]).
//!
//! "Root" is here whoever may change the programs of a computer. On Windows that is the system, and
//! its job asks iogridd for the wish instead of opening the file.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

use std::fmt;
use std::io;
use std::path::Path;

use serde::{Deserialize, Serialize};

mod job;
pub mod ours;
pub mod signed;
pub mod tools;

pub use job::{by_its_installer, room, No, Not, Patience, Program, System, PATIENCE};

/// The file of iogridd for a [`Wish`], in its state folder. `installer/install.sh` has it too.
pub const WISH: &str = "update-wanted";
/// The name of the program that root runs, beside iogridd.
pub const PROGRAM: &str = "iogrid-update";

/// A version as we give it out: three numbers.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize, Deserialize)]
#[serde(try_from = "String", into = "String")]
pub struct Version(u16, u16, u16);

impl Version {
    /// The one of this program. A trial version like 0.1.8-rc1 counts as 0.1.8.
    pub fn own() -> Self {
        let own = env!("CARGO_PKG_VERSION").split('-').next();
        let own = own.and_then(|own| own.parse().ok());
        own.unwrap_or(Self(u16::MAX, 0, 0))
    }
}

impl std::str::FromStr for Version {
    type Err = String;

    fn from_str(text: &str) -> Result<Self, String> {
        let no = || format!("{text:?} is not a version");
        let mut parts = text.split('.').map(|part| {
            let plain = !part.is_empty() && part.bytes().all(|b| b.is_ascii_digit());
            // 0.1.08 would be a second name for 0.1.8.
            let plain = plain && (part == "0" || !part.starts_with('0'));
            part.parse().ok().filter(|_| plain).ok_or_else(no)
        });
        let mut next = || parts.next().ok_or_else(no)?;
        let version = Self(next()?, next()?, next()?);
        parts.next().is_none().then_some(version).ok_or_else(no)
    }
}

impl TryFrom<String> for Version {
    type Error = String;

    fn try_from(text: String) -> Result<Self, String> {
        text.parse()
    }
}

impl From<Version> for String {
    fn from(version: Version) -> Self {
        version.to_string()
    }
}

impl fmt::Display for Version {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}.{}.{}", self.0, self.1, self.2)
    }
}

/// What iogridd wants of root.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Wish {
    /// Get this version and check it. Customers go on meanwhile.
    Fetch(Version),
    /// Put it in the place of the old one. Nobody works on this machine now.
    Install(Version),
}

impl fmt::Display for Wish {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Fetch(version) => write!(f, "fetch {version}"),
            Self::Install(version) => write!(f, "install {version}"),
        }
    }
}

impl std::str::FromStr for Wish {
    type Err = String;

    fn from_str(text: &str) -> Result<Self, String> {
        // A line. Without its end it may be the half of one: 0.1.1 of 0.1.12.
        match text.strip_suffix('\n').and_then(|it| it.split_once(' ')) {
            Some(("fetch", version)) => version.parse().map(Self::Fetch),
            Some(("install", version)) => version.parse().map(Self::Install),
            _ => Err("this is no wish".into()),
        }
    }
}

/// How far root is with a version.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Step {
    /// It is being fetched.
    Fetching,
    /// It is here, and it is good.
    Ready,
    /// The old program ends now, or the new one has to prove itself.
    Installing,
    /// The new one runs.
    Done,
    /// It did not get here, or the machine went off. The next try may work.
    Later,
    /// What is there under this version is not ours, or cannot run here.
    Refused,
    /// It was here and did not run, so the old one is back. Not tried again.
    Failed,
}

/// The file for everybody.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Said {
    /// Of which version it speaks.
    pub version: Version,
    /// How far it is.
    pub step: Step,
    /// Why it did not work.
    #[serde(default)]
    pub why: String,
    /// So often it was like that. The next try waits longer each time.
    #[serde(default)]
    pub times: u32,
}

/// What stands there.
pub fn said(file: &Path) -> Option<Said> {
    serde_json::from_slice(&std::fs::read(file).ok()?).ok()
}

/// Write the wish into the file that the system watches. Not a new file with a new name: launchd
/// hears of a change in this one. What a full disk leaves of it is no wish.
pub fn want(file: &Path, wish: Wish) -> io::Result<()> {
    std::fs::write(file, format!("{wish}\n"))
}
