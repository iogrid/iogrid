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
    /// Whether it is too small for builds and iPhones, and runs Android phones.
    pub only_phones: bool,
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
            only_phones: self.is_for_phones_only(),
        }
    }

    /// Whether this Mac is too small for builds and iPhones, and runs Android phones.
    pub fn is_for_phones_only(&self) -> bool {
        self.host.is_for_phones_only()
    }

    /// Why this Mac can never run what its owner wants: something for the `iphone`, or else for
    /// Android alone. Too little space is no such reason: the owner can make room.
    pub fn why_never(&self, iphone: bool) -> Option<String> {
        let kind = RunnerChoice::Tart.resolve(HostTools::detect());
        let kind = kind.map_err(String::from);
        let fits = |_| {
            if iphone {
                self.host.most_vms().map(|_| ())
            } else {
                self.host.carries_a_phone()
            }
        };
        kind.and_then(fits).err()
    }

    /// What the owner of such a Mac has to know who has just said yes to the iPhone by hand.
    pub fn only_phones(&self, choice: RunnerChoice) -> Option<String> {
        (choice == RunnerChoice::Tart && self.is_for_phones_only()).then(|| self.host.only_phones())
    }
}
