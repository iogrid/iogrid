//! What is the same in the places that fetch their images themselves: how much a program gets, for how long
//! somebody waits for what, and which part of its log is kept.

use std::collections::VecDeque;
use std::fs;
use std::io;
use std::os::unix::fs::DirBuilderExt;
use std::path::Path;
use std::time::Duration;

use bytes::Bytes;

use crate::fetch::here;
use crate::order::Order;
use crate::place::{Log, Trouble};

/// All space for programs on this computer: images, and what programs write.
pub(crate) const SPACE_MIB: u32 = 60 * 1024;
/// Without so much free space no program is taken at all.
pub(crate) const TO_BEGIN_MIB: u32 = 25 * 1024;
/// So much stays free for the owner, whatever is ordered.
pub(crate) const KEEP_FREE_MIB: u32 = 10 * 1024;
/// The least memory that a program is taken for.
pub(crate) const LEAST_MEMORY_MIB: u32 = 512;
/// The part of a log that is kept.
pub(crate) const LOG_KEPT: usize = 1 << 20;
/// To fetch and to unpack an image. A computer on a slow line gives up after that.
pub(crate) const FETCH: Duration = Duration::from_secs(3 * 3600);
/// Until an image is late of which nothing has come ([`crate::fetch::coming`]).
pub(crate) const PATIENCE: Duration = Duration::from_secs(5 * 60);
/// Until a run has begun or has failed to.
pub(crate) const BEGIN: Duration = Duration::from_secs(120);
/// To open a way to a port.
pub(crate) const CONNECT: Duration = Duration::from_secs(10);

/// The end of what a program has written.
#[derive(Default)]
pub(crate) struct Tail {
    bytes: VecDeque<u8>,
    /// So much it was in all.
    all: u64,
}

impl Tail {
    pub(crate) fn add(&mut self, part: &[u8]) {
        self.all += part.len() as u64;
        self.bytes.extend(part);
        let much = self.bytes.len().saturating_sub(LOG_KEPT);
        self.bytes.drain(..much);
    }

    pub(crate) fn from(&self, from: u64) -> Log {
        let first = self.all - self.bytes.len() as u64;
        let skip = usize::try_from(from.saturating_sub(first)).unwrap_or(usize::MAX);
        let bytes: Vec<u8> = self.bytes.iter().skip(skip).copied().collect();
        Log {
            bytes: Bytes::from(bytes),
            next: self.all,
        }
    }
}

/// What a program may write: as much as its image, and 2 GB.
pub(crate) fn writes_mib(order: &Order) -> u32 {
    order.image_mib.saturating_add(2048)
}

/// The packed image, the image, and what the program writes (docs/contracts/programs-v1.md, section 3).
pub(crate) fn needs_mib(order: &Order) -> u32 {
    order.image_mib.saturating_mul(3).saturating_add(2048)
}

pub(crate) fn gave_way() -> Trouble {
    here("its image comes slower than over an ordinary line, and another program needs the place")
}

pub(crate) fn too_large(order: &Order) -> Trouble {
    let need = needs_mib(order);
    Trouble::Image(format!(
        "unpacked it needs more than {need} MB, which is the most for an image of its size"
    ))
}

/// For an offer: what is promised twice is none.
pub(crate) fn some(left: i64) -> u32 {
    u32::try_from(left.max(0)).unwrap_or(u32::MAX)
}

/// The space on the disk of this folder that nobody uses, in MiB.
pub(crate) fn free_mib(folder: &Path) -> io::Result<u32> {
    let disk = rustix::fs::statvfs(folder)?;
    let bytes = disk.f_bavail.saturating_mul(disk.f_frsize);
    Ok(u32::try_from(bytes >> 20).unwrap_or(u32::MAX))
}

/// A folder that only the account of the service reads.
pub(crate) fn folder(at: &Path) -> io::Result<()> {
    fs::DirBuilder::new().recursive(true).mode(0o700).create(at)
}
