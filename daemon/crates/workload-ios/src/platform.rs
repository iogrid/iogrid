//! What differs between an order for the iPhone and one for Android, all of it in one
//! place (ADR 0007, section 8): the machine of the first is a Mac with Xcode, that of the
//! second a Linux with Android's tools. What a build does with its machine is the same.

use serde::{Deserialize, Deserializer, Serialize};
use uuid::Uuid;

use crate::{android, scripts, Secrets};

/// For which phones an order builds. The words are those of `docs/contracts/builds-v1`.
#[derive(
    Debug, Clone, Copy, Default, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize, Deserialize,
)]
#[serde(rename_all = "lowercase")]
pub enum Platform {
    /// The iPhone: what every order was before there were two.
    #[default]
    Ios,
    /// Android.
    Android,
}

impl Platform {
    const ALL: [Self; 2] = [Self::Ios, Self::Android];

    /// As the poll and the order say it.
    pub(crate) fn word(self) -> &'static str {
        match self {
            Self::Ios => "ios",
            Self::Android => "android",
        }
    }

    /// For a person.
    pub(crate) fn name(self) -> &'static str {
        match self {
            Self::Ios => "iOS",
            Self::Android => "Android",
        }
    }

    // ---- the names of the machines ----

    /// Every VM and folder of a build is called this and the attempt's id.
    pub(crate) fn prefix(self) -> &'static str {
        match self {
            Self::Ios => "iogridd-ios-",
            Self::Android => "iogridd-android-",
        }
    }

    /// The VM in which an image is made.
    pub(crate) const fn making(self) -> &'static str {
        match self {
            Self::Ios => "iogridd-making",
            Self::Android => "iogridd-making-android",
        }
    }

    /// The folder for downloads in that of this program. Each platform has its own, so that
    /// the end of one job does not cost the other one its half download. That for Android has
    /// no name of its own beside the others: the installer knows them all, and an older one
    /// would take a new one for a file of the owner.
    pub(crate) fn incoming(self) -> &'static str {
        match self {
            Self::Ios => "tart-incoming",
            Self::Android => "ios-image/android-incoming",
        }
    }

    /// Where it is written down why the last job failed.
    pub(crate) fn failure(self) -> &'static str {
        match self {
            Self::Ios => "failure.json",
            Self::Android => "failure-android.json",
        }
    }

    /// The build that a VM or folder belongs to, if it is one of ours.
    pub(crate) fn of_build(name: &str) -> Option<(Self, Uuid)> {
        Self::ALL.into_iter().find_map(|platform| {
            let id = name.strip_prefix(platform.prefix())?;
            let build = Uuid::parse_str(id).ok()?;
            // `parse_str` knows other spellings too, this program does not use them.
            (build.to_string() == id).then_some((platform, build))
        })
    }

    /// What runs in the VM of this name, if this program ever starts it.
    pub(crate) fn of_vm(name: &str) -> Option<Self> {
        let making = Self::ALL.into_iter().find(|p| p.making() == name);
        making.or_else(|| Self::of_build(name).map(|(platform, _)| platform))
    }

    /// What the VM gets beside the protection of the home. Google's programs for Linux are
    /// made for Intel, and Apple's Rosetta runs them.
    pub(crate) fn options(self) -> &'static [&'static str] {
        match self {
            Self::Ios => &[],
            Self::Android => &[android::ROSETTA],
        }
    }

    /// The memory of a VM that starts only to see whether one does, in MiB.
    pub(crate) fn memory_of_a_trial(self) -> u64 {
        match self {
            Self::Ios => IPHONE_MIB,
            Self::Android => PHONE_MIB,
        }
    }

    // ---- the scripts in the machine ----

    /// What every machine needs once it answers, and what that is called if it fails.
    pub(crate) fn set_up(self, linux: &android::Linux) -> (&'static str, String) {
        match self {
            Self::Ios => ("the network", scripts::name_servers().into()),
            Self::Android => ("the set-up", linux.set_up()),
        }
    }

    /// Begins the build command. The order may say something else behind it.
    pub(crate) fn setting(self) -> String {
        format!("export IOGRID_PLATFORM={}\n", self.word())
    }

    /// Loads the key with which the app is signed. We take none for Android: its maker signs.
    pub(crate) fn signing(self, secrets: &Secrets) -> Option<String> {
        match self {
            Self::Ios => scripts::signing(secrets),
            Self::Android => None,
        }
    }

    /// The program that prints the SHA-256 of what it reads.
    pub(crate) fn sha256(self) -> &'static str {
        match self {
            Self::Ios => "shasum -a 256",
            Self::Android => "sha256sum",
        }
    }

    /// Put a folder into an archive. Both are words of the shell. `ditto` keeps what a
    /// signature or an archive of Xcode needs: links, rights and extended attributes.
    pub(crate) fn zip(self, folder: &str, archive: &str) -> String {
        match self {
            Self::Ios => format!("ditto -c -k --sequesterRsrc --keepParent {folder} {archive}"),
            Self::Android => format!(
                "to=\"$PWD/{archive}\"\n\
                 ( cd \"$(dirname {folder})\" && zip -qry - \"$(basename {folder})\" ) > \"$to\""
            ),
        }
    }
}

/// Memory of a machine for the iPhone, in MiB.
pub(crate) const IPHONE_MIB: u64 = 8192;
/// The same for an Android phone, as the service orders it. A build for Android has more.
pub(crate) const PHONE_MIB: u64 = 4096;

/// The word of an order. One without it is for the iPhone, for good; one that this program
/// does not know never counts as that.
pub(crate) fn of_an_order<'de, D>(d: D) -> Result<Platform, D::Error>
where
    D: Deserializer<'de>,
{
    let word: Option<String> = Option::deserialize(d)?;
    match word.as_deref() {
        None | Some("") => Ok(Platform::Ios),
        Some(word) => {
            let known = Platform::ALL.into_iter().find(|p| p.word() == word);
            known.ok_or_else(|| serde::de::Error::custom(format!("unknown platform {word:?}")))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_machine_says_by_its_name_what_it_is() {
        let id = "11111111-1111-4111-8111-111111111111";
        for (name, platform) in [
            (format!("iogridd-ios-{id}"), Some(Platform::Ios)),
            (format!("iogridd-android-{id}"), Some(Platform::Android)),
            ("iogridd-making".into(), Some(Platform::Ios)),
            ("iogridd-making-android".into(), Some(Platform::Android)),
            ("iogridd-image-android-1-one".into(), None),
            ("iogridd-android-x".into(), None),
            (format!("iogridd-android-{{{id}}}"), None),
            (format!("iogridd-watch-{id}"), None),
            ("tahoe".into(), None),
        ] {
            assert_eq!(Platform::of_vm(&name), platform, "{name}");
        }
    }
}
