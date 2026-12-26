//! What the owner of a Mac has to know before he lets phones and builds run on it.

use crate::images::Images;
use crate::make::Xcode;
use crate::{mac, HostTools, RunnerChoice, Settings};

/// This Mac, for the page on which its owner chooses. The page makes the words of it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Looks {
    /// Whether it has Apple's own processor.
    pub apple_chip: bool,
    /// See [`crate::host_macos_major`].
    pub macos: u32,
    /// Memory in GB.
    pub memory_gb: u64,
    /// Processors.
    pub cpus: usize,
    /// Free space in GB, if the Mac tells.
    pub free_gb: Option<u64>,
    /// Whether the image for the iPhone can be made with the Xcode of this Mac, which takes
    /// less space than a ready-made one.
    pub xcode: bool,
}

impl Settings {
    /// Look at this Mac.
    pub async fn looks(&self) -> Looks {
        let images = Images::new(self);
        Looks {
            apple_chip: HostTools::detect().apple_silicon,
            macos: self.macos,
            memory_gb: self.host.memory_gb,
            cpus: self.host.cpus,
            free_gb: mac::free_gb(&self.tools.df, &self.state_dir, mac::ASK)
                .await
                .ok(),
            xcode: Xcode::of_this_mac(&images, &self.tools.xcode).await.is_ok(),
        }
    }

    /// Why no virtual machine of a customer can ever run on this Mac, whatever its owner
    /// wants. Too little space is no such reason: he can make room.
    pub fn why_never(&self) -> Option<String> {
        let kind = RunnerChoice::Tart.resolve(HostTools::detect());
        let kind = kind.map_err(String::from);
        kind.and_then(|_| self.host.most_vms()).err()
    }
}
