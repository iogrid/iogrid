//! The images on this Mac: which ones are here, what they were made of, and the one
//! job at a time that brings another one.
//!
//! An image is a VM that never runs, in a folder `iogridd-image-...` beside the VMs of
//! the builds. Everything below [`Images::home`] belongs to this program, so a Tart of
//! the owner and his VMs are not touched.

use std::collections::BTreeSet;
use std::fs::{File, TryLockError};
use std::future::Future;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use chrono::{DateTime, Local};
use serde::{Deserialize, Serialize};
use tokio::io::AsyncRead;
use tokio::time::Instant;
use uuid::Uuid;

use crate::android::{self, Linux};
use crate::mac::{self, Outside, Tools};
use crate::make::{NoXcode, Xcode, BASE, GB, LOOK_GB, MOST_GB, RECIPE, RENEWED_GB};
use crate::place::{last_line, spawn};
use crate::platform::{Platform, IPHONE_MIB};
use crate::tart::{lock, Limits, NotReady};
use crate::vm_host::Starter;
use crate::{Settings, RESERVE_GB};

/// The folder of each image begins with this.
const IMAGE: &str = "iogridd-image-";
/// An image on its way out, and one that is not whole.
const OLD: &str = "iogridd-old-";
/// What an image was made of. It lies in the folder of the image.
const RECORD: &str = "iogrid.json";
/// See [`Record::slow`].
pub(crate) const NOT_STARTED: &str = "its iPhone has not started yet";
/// The files without which Tart knows no VM.
const FILES: [&str; 3] = ["config.json", "disk.img", "nvram.bin"];

/// What a job says while orders run here.
pub(crate) const WAITS: &str = "the image waits until no build and no phone runs here";

/// Tries in a row that bring nothing, before a job gives its space back.
const MOST_TRIES: u32 = 10;
/// The same once an image is begun: two days. What it lacks may be in the hands of Apple
/// or of the home's line, and its base is a big download.
const MOST_TRIES_BEGUN: u32 = 48;
/// And if it only takes the place of an older one, with which this Mac builds: no build runs
/// while it is tried.
const MOST_TRIES_RENEWED: u32 = 3;
/// And if it has had these and its pause.
const MOST_TRIES_AGAIN: u32 = 1;
/// The files with the last failures begin with this.
const FAILURE: &str = "failure";
/// How long an image that was begun waits for the next step, if its Xcode is gone.
const BEGUN_WAITS: Duration = Duration::from_secs(2 * 24 * 3600);
const LONGEST_PAUSE: Duration = Duration::from_secs(3600);
/// After a job that has failed for good. It may have cost the home a big download.
const DAY: Duration = Duration::from_secs(24 * 3600);
const MOST_DAYS: u32 = 8;

/// A ready-made image with an Xcode in it.
#[derive(Debug, Clone, Copy)]
pub(crate) struct Ready {
    /// The version of Xcode.
    pub(crate) xcode: &'static str,
    /// Its name without the tag.
    pub(crate) name: &'static str,
    pub(crate) digest: &'static str,
    /// Space that it takes on the disk of a Mac, in GB. Measured from its manifest: all
    /// parts but those of zeros only.
    pub(crate) gb: u64,
    /// The macOS in it. The Mac needs the same or a newer one.
    pub(crate) macos: u32,
}

const SONOMA: &str = "ghcr.io/cirruslabs/macos-sonoma-xcode";
const SEQUOIA: &str = "ghcr.io/cirruslabs/macos-sequoia-xcode";
const TAHOE: &str = "ghcr.io/cirruslabs/macos-tahoe-xcode";
const GOLDEN_GATE: &str = "ghcr.io/cirruslabs/macos-golden-gate-xcode";

/// The version for a Mac without an own Xcode: what a build gets that names none.
pub(crate) const USUAL: &str = "26.5";

/// What the service has builds for (`build-gateway/internal/xcode/versions.go`), newest
/// first. A test compares the two.
#[rustfmt::skip]
pub(crate) const CATALOG: &[Ready] = &[
    ready("27.3", GOLDEN_GATE, "sha256:94b7a957fc748b3e0a8c70a13f51bd81500cd7114b08669525b50446275fc896", 80, 27),
    ready("27.2", TAHOE, "sha256:f8315a2f627daf64ab2c4e11d29a4d267953902a16151ee28fcdd7185927c317", 79, 26),
    ready("27.1", TAHOE, "sha256:2e0dce09b0e0f18a1666c399a9bd333dbab38fad3fd40dd280aaad4be925c9d7", 77, 26),
    ready("27", TAHOE, "sha256:71d9dc1d6c4614b7ecbb328753124912b43425fc8cf1c4085d7f352026df6601", 70, 26),
    ready("26.6", SEQUOIA, "sha256:985623eba2a05fd455527464229f41ddccf7875b8fcd7a9f04712cbbc19acc2d", 83, 15),
    ready("26.5", TAHOE, "sha256:923c98d32e40ffadb6e6815a9722124b7a57bdf7d7763a708a2b28d1970831bd", 84, 26),
    ready("26.4.1", SEQUOIA, "sha256:31413f28df83c37b94e76f8feea8046fb1950b3ed42195523408477189a3f76d", 80, 15),
    ready("26.4", SEQUOIA, "sha256:1cb3a442505d759f760dedd66f8dd4ae763d596a8a5f6ebd3b7313c08b475988", 81, 15),
    ready("26.3", SEQUOIA, "sha256:76122670c984f52fbbcb44cf3356001920c4dd881249b52afbd01a837553d22b", 83, 15),
    ready("26.2", SEQUOIA, "sha256:424c4df3b4cd2d2132d6226adde9410d624dc564b59373d61b1c166fae19ef20", 82, 15),
    ready("26.1.1", SEQUOIA, "sha256:d2f7c8de8651e0572ef316544f0fa05429781c9fc8b0117ac0d7f16435900fc5", 80, 15),
    ready("26.1", SEQUOIA, "sha256:cb58e9946d6dff976d7db225d10cdfe8cb68b9da15104d9be3cf2f85e8f4f887", 79, 15),
    ready("26.0.1", TAHOE, "sha256:65babda876eef85a1d5cf13e3da06b680e1ac0716143f50a21bfad6bda687f03", 83, 26),
    ready("26", SEQUOIA, "sha256:9245e9da333de523a32309312e768f5eaa0cf546284c8faa67d58d8170a1ab9e", 78, 15),
    ready("16.4", SEQUOIA, "sha256:d25b1ba480166790c90326c33f9add68c745f38bad443db0bf803ddb50931f72", 85, 15),
    ready("16.3", SEQUOIA, "sha256:ea240f0ec17ab959ad6edff926e6118d9517300397a06a4f40de2925119994a9", 85, 15),
    ready("16.2", SEQUOIA, "sha256:2686c2cbbfcac1b392424fb4ecc5e2373e6e07217136a86d4cdd002af2a3d5d3", 85, 15),
    ready("16.1", SEQUOIA, "sha256:9e4e2883673c0fe3e67cefd422cab273cfb7c2603a20546955b849cdd690290a", 83, 15),
    ready("16", SEQUOIA, "sha256:f450c1ab5c96a37acf180130b295a4bca0d305739d5f2161deac990b85c1c4d3", 84, 15),
    ready("15.4", SONOMA, "sha256:1bd3978c8d73206d0b21a7cd6a941e11e37a005309dd1131524d712cb6acaf8d", 74, 14),
];

const fn ready(
    xcode: &'static str,
    name: &'static str,
    digest: &'static str,
    gb: u64,
    macos: u32,
) -> Ready {
    Ready {
        xcode,
        name,
        digest,
        gb,
        macos,
    }
}

impl Ready {
    /// What exactly is fetched. A tag could be given to another image at any time.
    pub(crate) fn pinned(&self) -> String {
        format!("{}@{}", self.name, self.digest)
    }

    /// What the service calls it, now and before it had the digests. A Mac says which
    /// images it has in these words, also for one that it made itself.
    pub(crate) fn names(&self) -> [String; 2] {
        [self.pinned(), format!("{}:{}", self.name, self.xcode)]
    }
}

/// What is written down about an image.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub(crate) struct Record {
    /// Images from before there were two say nothing, and are for the iPhone.
    #[serde(skip_serializing_if = "is_for_the_iphone")]
    pub(crate) platform: Platform,
    /// Its version of Xcode, as the service writes it.
    pub(crate) xcode: String,
    /// The build number of that Xcode, for an image that was made here.
    pub(crate) build: String,
    /// The simulator of iOS in it, with its build number.
    pub(crate) runtime: String,
    /// The macOS in it.
    pub(crate) macos: String,
    /// The image it was made from, or that it is.
    pub(crate) from: String,
    /// See [`RECIPE`], and for Android [`android::NUMBER`]. A ready-made image has none until
    /// its iPhone has started once, see [`crate::make::warm`].
    pub(crate) recipe: u32,
    /// See [`android::RECIPE`]. Images from before there was a second one say nothing.
    #[serde(skip_serializing_if = "is_none")]
    pub(crate) android_recipe: u32,
    /// The iPhone in it has never started. The image is good for builds, and a copy of it
    /// gets the start.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub(crate) cold: bool,
    /// Why a build waits longer for a simulator than it could, or has no Android phone.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub(crate) slow: String,
    /// What keeps CocoaPods from working in it. Empty: it works. `None`: nobody has looked.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) pods: Option<String>,
    /// Space it took when it was new, in GB.
    pub(crate) gb: u64,
    /// The steps that are done while it is being made.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub(crate) done: Vec<String>,
}

fn is_for_the_iphone(platform: &Platform) -> bool {
    *platform == Platform::Ios
}

fn is_none(number: &u32) -> bool {
    *number == 0
}

impl Record {
    pub(crate) fn read(folder: &Path) -> Option<Self> {
        let text = std::fs::read(folder.join(RECORD)).ok()?;
        serde_json::from_slice(&text).ok()
    }

    pub(crate) fn write(&self, folder: &Path) -> Result<(), String> {
        let text = serde_json::to_vec_pretty(self).map_err(|e| e.to_string())?;
        write_whole(&folder.join(RECORD), &text)
    }

    /// Made here with the Xcode of this Mac.
    pub(crate) fn made_here(&self) -> bool {
        !self.build.is_empty()
    }

    /// This version of the program would make it in another way, or has to finish it.
    pub(crate) fn is_older(&self) -> bool {
        match self.platform {
            Platform::Ios => self.made_here() && (self.recipe < RECIPE || self.cold),
            Platform::Android => self.android_recipe < android::RECIPE,
        }
    }

    /// A virtual machine with this image has started here: nothing of this comes without one.
    fn has_started(&self) -> bool {
        let made = self.made_here() || self.pods.is_some();
        self.platform == Platform::Ios && made
    }

    /// Fetched as a whole. The one for Android never is, though it has no Xcode.
    fn is_ready_made(&self) -> bool {
        self.platform == Platform::Ios && !self.made_here()
    }

    /// Ready-made, and its iPhone has never started.
    fn is_cold_as_fetched(&self) -> bool {
        self.is_ready_made() && self.recipe < RECIPE
    }

    /// The same as `slow`, for the owner.
    pub(crate) fn slow_words(&self) -> Option<String> {
        let why = if self.is_cold_as_fetched() {
            NOT_STARTED
        } else {
            &self.slow
        };
        let words = || match self.platform {
            Platform::Ios => format!("a build waits longer for its simulator: {why}"),
            Platform::Android => format!("Android builds have no phone here: {why}"),
        };
        (!why.is_empty()).then(words)
    }

    /// What the owner has to know about CocoaPods.
    pub(crate) fn pods_words(&self) -> Option<String> {
        match self.pods.as_deref() {
            Some("") => None,
            Some(why) => Some(format!("CocoaPods does not work in it: {why}")),
            None if self.is_ready_made() => {
                Some("nobody has looked yet whether CocoaPods works in it".into())
            }
            None => None,
        }
    }

    /// Made here with this Xcode, and not older.
    pub(crate) fn is_of(&self, xcode: &Xcode) -> bool {
        self.build == xcode.build && !self.is_older()
    }
}

/// An image that is here.
#[derive(Debug, Clone)]
pub(crate) struct Image {
    /// The name of its folder. A copy that is made later has another one.
    pub(crate) name: String,
    pub(crate) record: Record,
    pub(crate) used: SystemTime,
}

/// What brings an image.
#[derive(Debug, Clone)]
pub(crate) enum Job {
    /// Make it here, with the Xcode of this Mac.
    Make(Xcode),
    /// Fetch a ready-made one.
    Fetch(Ready),
    /// Make the one for Android.
    Android,
    /// Look into a ready-made one that is here, see [`crate::make::look`].
    Look(Ready),
    /// Start the iPhone in such a one for the first time, see [`crate::make::warm`].
    Warm(Ready),
}

impl Job {
    /// The same for the same work, also after a restart.
    fn id(&self) -> String {
        match self {
            Self::Make(x) => format!("{} {}", x.version, x.build),
            Self::Fetch(r) => r.pinned(),
            Self::Android => format!("Android {}", android::RECIPE),
            Self::Look(r) => format!("look into {}", r.pinned()),
            Self::Warm(r) => format!("warm {}", r.pinned()),
        }
    }

    pub(crate) fn platform(&self) -> Platform {
        match self {
            Self::Make(_) | Self::Fetch(_) | Self::Look(_) | Self::Warm(_) => Platform::Ios,
            Self::Android => Platform::Android,
        }
    }

    /// The image that it brings.
    pub(crate) fn brings(&self, image: &Image) -> bool {
        let r = &image.record;
        r.platform == self.platform()
            && match self {
                Self::Make(xcode) => r.is_of(xcode),
                Self::Fetch(ready) => r.from == ready.pinned(),
                Self::Look(ready) => r.from == ready.pinned() && r.pods.is_some(),
                Self::Warm(ready) => r.from == ready.pinned() && !r.is_cold_as_fetched(),
                Self::Android => !r.is_older(),
            }
    }

    pub(crate) fn what(&self) -> String {
        match self {
            Self::Make(x) => format!("making the image for Xcode {}", x.version),
            Self::Fetch(r) => format!("fetching the image for Xcode {}", r.xcode),
            Self::Android => "making the image for Android".into(),
            Self::Look(r) => format!("looking into the image for Xcode {}", r.xcode),
            Self::Warm(r) => format!("starting the iPhone in the image for Xcode {}", r.xcode),
        }
    }

    /// The file that has its last failure. What only betters an image that is here has one
    /// for each image: its pause holds up nothing else, and nothing else ends it.
    fn failure(&self) -> String {
        match self {
            Self::Make(_) | Self::Fetch(_) | Self::Android => self.platform().failure().into(),
            Self::Look(r) => format!("{FAILURE}-look-{}.json", r.xcode),
            Self::Warm(r) => format!("{FAILURE}-warm-{}.json", r.xcode),
        }
    }

    /// It runs in the place of a build, and only as long as no build needs that place. No
    /// other job runs beside builds.
    pub(crate) fn gives_way(&self) -> bool {
        matches!(self, Self::Warm(_))
    }
}

/// A pause, for a person.
pub(crate) fn in_words(pause: Duration) -> String {
    match pause.as_secs().div_ceil(60) {
        0 | 1 => "a minute".into(),
        minutes @ 2..=119 => format!("{minutes} minutes"),
        minutes => format!("{} hours", minutes.div_ceil(60)),
    }
}

/// A time in seconds since 1970, for a person: with its day if that is not today.
fn clock(seconds: u64) -> String {
    let at = DateTime::<Local>::from(UNIX_EPOCH + Duration::from_secs(seconds));
    let today = at.date_naive() == Local::now().date_naive();
    let format = if today { "%H:%M" } else { "%H:%M on %-d %B" };
    at.format(format).to_string()
}

/// How a job ended that did not bring an image.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum Broken {
    /// It goes on where it stopped: what it has is kept.
    Off(String),
    /// Another try would end the same way: all its space is given back.
    ForGood(String),
}

impl Broken {
    pub(crate) fn why(&self) -> &str {
        match self {
            Self::Off(why) | Self::ForGood(why) => why,
        }
    }
}

/// Everything else that goes wrong passes.
impl From<String> for Broken {
    fn from(why: String) -> Self {
        Self::Off(why)
    }
}

/// Tells the owner how a job goes on.
pub(crate) struct Report {
    /// Gets each thing that is done.
    say: Box<dyn Fn(&str) + Send + Sync>,
    /// What it does now, for `iogridd status` and for the service. Another process
    /// may ask, so it is a file.
    now: PathBuf,
    last: Mutex<String>,
}

impl Report {
    pub(crate) fn say(&self, text: &str) {
        (self.say)(text);
    }

    pub(crate) fn now(&self, text: &str) {
        let mut last = lock(&self.last);
        if *last != text {
            if let Err(e) = write_whole(&self.now, text.as_bytes()) {
                tracing::warn!(error = %e, "cannot write down what the job does");
            }
            *last = text.to_string();
        }
    }
}

/// Why the last job failed, and when the next one may begin. It is a file, because a
/// restart of the program must not bring the next big download forward.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
struct Failure {
    /// See [`Job::id`]. It says nothing about another job.
    #[serde(default)]
    job: String,
    why: String,
    /// Tries in a row that brought nothing.
    times: u32,
    for_good: u32,
    /// Seconds since 1970.
    again: u64,
    /// What the broken-off job had on the disk, and how far its image was.
    bytes: u64,
    #[serde(default)]
    steps: usize,
    /// See [`Settings::program`].
    #[serde(default)]
    program: u64,
}

/// The file that says that a virtual machine with macOS has started on this Mac once.
const STARTED: &str = "macos-has-started";

/// The file in which it is written down that Google's kit is another one.
const OTHER_KIT: &str = "android-kit.json";

#[derive(Debug, Serialize, Deserialize)]
struct OtherKit {
    why: String,
    /// See [`Settings::program`].
    program: u64,
}

#[derive(Debug)]
pub(crate) struct Images {
    pub(crate) tools: Tools,
    pub(crate) limits: Limits,
    pub(crate) state_dir: PathBuf,
    /// Where Tart has the images and the VMs of the builds.
    pub(crate) home: PathBuf,
    /// What the owner of this Mac allows builds for.
    pub(crate) platforms: Vec<Platform>,
    pub(crate) linux: Linux,
    pub(crate) catalog: &'static [Ready],
    /// The macOS of this Mac.
    pub(crate) macos: u32,
    pub(crate) macos_version: String,
    /// Processors that a VM may have at most.
    pub(crate) cpus: usize,
    /// Memory of the VM in which the image for Android is made, in MiB.
    pub(crate) memory_mib: u64,
    /// See [`crate::Host::is_for_phones_only`].
    pub(crate) only_phones: bool,
    pub(crate) guest: Guest,
    pub(crate) outside: Outside,
    pub(crate) starter: Arc<dyn Starter>,
    keep: usize,
    pub(crate) min_free_gb: u64,
    program: u64,
    /// VMs of which nobody takes care any more. See [`crate::tart::VmName`].
    pub(crate) left: Arc<Mutex<BTreeSet<String>>>,
    /// Shared by whoever looks for the image of a build or copies it, so that nobody deletes
    /// it meanwhile.
    pub(crate) copying: tokio::sync::RwLock<()>,
}

/// Folders in a VM. A test has others.
#[derive(Debug, Clone)]
pub(crate) struct Guest {
    pub(crate) apps: String,
    /// Where macOS shows what the Mac lends the VM.
    pub(crate) shared: String,
}

impl Default for Guest {
    fn default() -> Self {
        Self {
            apps: "/Applications".into(),
            shared: "/Volumes/My Shared Files".into(),
        }
    }
}

/// Where Tart has the images and the VMs of the builds.
pub(crate) fn home(state_dir: &Path) -> PathBuf {
    state_dir.join("tart")
}

/// A file of this folder that is locked, by this process or another one. The lock ends with
/// this value. Closing the file would not do: a program that is being started has a copy
/// of it for a moment, and the lock would stay as long as that.
#[derive(Debug)]
pub(crate) struct Lock(File);

impl Drop for Lock {
    fn drop(&mut self) {
        let _ = self.0.unlock();
    }
}

impl Images {
    pub(crate) fn new(settings: &Settings) -> Self {
        Self {
            tools: settings.tools.clone(),
            limits: settings.limits,
            starter: Arc::clone(&settings.starter),
            home: home(&settings.state_dir),
            platforms: settings.platforms.clone(),
            linux: settings.linux.clone(),
            state_dir: settings.state_dir.clone(),
            catalog: settings.catalog,
            macos: settings.macos,
            macos_version: settings.macos_version.clone(),
            cpus: settings.cpus_of_a_vm(),
            memory_mib: settings.memory().min(IPHONE_MIB),
            only_phones: settings.host.is_for_phones_only(),
            guest: settings.guest.clone(),
            outside: settings.outside.clone(),
            keep: settings.keep_images,
            min_free_gb: settings.min_free_gb,
            program: settings.program,
            left: Arc::default(),
            copying: tokio::sync::RwLock::default(),
        }
    }

    pub(crate) fn vm(&self, name: &str) -> PathBuf {
        self.home.join("vms").join(name)
    }

    /// Where Tart puts what it fetches. Each of its commands deletes what lies around
    /// in the temporary folder of its home, also the half of a download that broke off.
    /// So nothing but the downloads runs here.
    pub(crate) fn incoming(&self, platform: Platform) -> PathBuf {
        self.state_dir.join(platform.incoming())
    }

    /// The VMs and images that are here, half ones too.
    pub(crate) fn folders(&self) -> Vec<String> {
        folders(&self.home)
    }

    /// The images that a build can use, the one that was needed last first.
    pub(crate) fn here(&self) -> Vec<Image> {
        let image = |name: String| {
            let folder = self.vm(&name);
            let used = folder.join(RECORD).metadata().and_then(|m| m.modified());
            let record = Record::read(&folder)?;
            let old = match record.platform {
                // The service has another one for this version now.
                Platform::Ios => {
                    let entry = self.entry(&record.xcode)?;
                    !record.made_here() && record.from != entry.pinned()
                }
                // Builds use an older one until the new one is here.
                Platform::Android => false,
            };
            let whole = FILES.iter().all(|f| folder.join(f).exists());
            (whole && !old).then_some(Image {
                name,
                record,
                used: used.unwrap_or(UNIX_EPOCH),
            })
        };
        let names = self.folders().into_iter().filter(|n| n.starts_with(IMAGE));
        let mut images: Vec<Image> = names.filter_map(image).collect();
        images.sort_by_key(|i| std::cmp::Reverse(i.used));
        images
    }

    /// Whether a virtual machine with macOS has started on this Mac once, for any program of
    /// it. Older ones did not write it down, and their images tell it.
    pub(crate) fn has_started_macos(&self) -> bool {
        let here = || self.here().iter().any(|i| i.record.has_started());
        self.file(STARTED).exists() || here()
    }

    pub(crate) fn macos_starts(&self) {
        let file = self.file(STARTED);
        if !file.exists() {
            if let Err(e) = write_whole(&file, b"") {
                tracing::warn!(error = %e, "cannot write down that a virtual machine has started");
            }
        }
    }

    /// Why nobody could look into this image.
    pub(crate) fn why_not_seen(&self, image: &Image) -> Option<String> {
        let ready = self.entry(&image.record.xcode)?;
        self.failure(&Job::Look(*ready)).map(|f| f.why)
    }

    /// Those of them for which the owner allows builds.
    pub(crate) fn offered(&self) -> Vec<Image> {
        let mut images = self.here();
        images.retain(|i| self.platforms.contains(&i.record.platform));
        images
    }

    fn entry(&self, xcode: &str) -> Option<&'static Ready> {
        self.catalog.iter().find(|r| r.xcode == xcode)
    }

    /// The version of Xcode that the service means with this name.
    pub(crate) fn xcode_of(&self, name: &str) -> Option<&'static str> {
        let of = |r: &&Ready| r.names().iter().any(|n| n == name);
        self.catalog.iter().find(of).map(|r| r.xcode)
    }

    /// The image for a build: one that was made here first, for Android the newest. An image
    /// for one platform is never one for the other, whatever its name.
    pub(crate) fn of(&self, platform: Platform, name: &str) -> Option<Image> {
        let mut images = self.here();
        images.retain(|i| i.record.platform == platform);
        match platform {
            Platform::Ios => {
                let xcode = self.xcode_of(name)?;
                images.retain(|i| i.record.xcode == xcode);
                images.sort_by_key(|i| !i.record.made_here());
            }
            Platform::Android => {
                images.retain(|_| name == android::NAME);
                images.sort_by_key(|i| std::cmp::Reverse(i.record.android_recipe));
            }
        }
        images.into_iter().next()
    }

    /// [`Self::offered`] and [`Self::of`] for a build. A look that begins before a new version
    /// has its name and ends after the old one is gone would find none.
    pub(crate) async fn offered_now(&self) -> Vec<Image> {
        let _nobody_deletes_one = self.copying.read().await;
        self.offered()
    }

    pub(crate) async fn of_a_build(&self, platform: Platform, name: &str) -> Option<Image> {
        let _nobody_deletes_one = self.copying.read().await;
        self.of(platform, name)
    }

    /// All that the service calls these images.
    pub(crate) fn names_of<'a>(&self, images: impl IntoIterator<Item = &'a Image>) -> Vec<String> {
        let names = |i: &Image| match i.record.platform {
            Platform::Ios => {
                let entry = self.entry(&i.record.xcode);
                entry.map(|e| e.names().to_vec()).unwrap_or_default()
            }
            Platform::Android => vec![android::NAME.into()],
        };
        let mut names: Vec<String> = images.into_iter().flat_map(names).collect();
        names.sort();
        names.dedup();
        names
    }

    /// The image for this Xcode if it is an older one of which a new one can be made: it is
    /// good for builds, and a copy of it needs only what is new.
    pub(crate) fn to_renew(&self, xcode: &Xcode) -> Option<Image> {
        let mut images = self.here().into_iter();
        images.find(|i| {
            let r = &i.record;
            r.build == xcode.build && r.from == BASE && r.is_older()
        })
    }

    /// The image that a job brings to its next version. Builds use it until then.
    fn before(&self, job: &Job) -> Option<Image> {
        let ready = match job {
            Job::Make(xcode) => return self.to_renew(xcode),
            Job::Fetch(_) | Job::Android => return None,
            Job::Look(ready) | Job::Warm(ready) => ready,
        };
        let looks = matches!(job, Job::Look(_));
        self.here().into_iter().find(|i| {
            let r = &i.record;
            // Whatever keeps CocoaPods from working, an iPhone starts all the same.
            let next = r.pods.is_none() == looks && (looks || r.is_cold_as_fetched());
            r.from == ready.pinned() && next
        })
    }

    /// Builds have an older image until this job is done, and wait only while it runs.
    fn renews(&self, job: &Job) -> bool {
        // The one for Android is made anew: no copy, and so no image `before` it.
        let older = || self.of(Platform::Android, android::NAME);
        match job {
            Job::Android => older().is_some_and(|i| i.record.is_older()),
            _ => self.before(job).is_some(),
        }
    }

    /// What betters a ready-made image that is here and can be done now.
    pub(crate) async fn to_better(&self) -> Option<Job> {
        self.nothing_begun().ok()?;
        for job in self
            .catalog
            .iter()
            .flat_map(|r| [Job::Look(*r), Job::Warm(*r)])
        {
            let is_due = self.before(&job).is_some() && !self.pauses(&job);
            if is_due && self.room_for(&job).await.is_ok() {
                return Some(job);
            }
        }
        None
    }

    /// The image that a build has chosen, or the version of it that has taken its place since.
    pub(crate) fn as_it_is_now(&self, image: &Image) -> Image {
        let of = |r: &Record| match r.platform {
            Platform::Ios => Some((r.xcode.clone(), r.build.clone(), r.from.clone())),
            // Each is the one image for Android, whatever it was made from.
            Platform::Android => None,
        };
        let same = |i: &Image| of(&i.record) == of(&image.record);
        let new = || self.here().into_iter().find(same);
        let gone = !self.vm(&image.name).exists();
        gone.then(new).flatten().unwrap_or_else(|| image.clone())
    }

    /// Why an image that is here gets no next version now.
    pub(crate) async fn stays_older(&self) -> Option<String> {
        let own = Xcode::of_this_mac(self, &self.tools.xcode).await.ok();
        let ready = self.catalog.iter().map(|r| Job::Warm(*r));
        let all = own.map(Job::Make).into_iter().chain(ready);
        for job in all.chain([Job::Android]) {
            if self.renews(&job) {
                if let Err(why) = self.room_for(&job).await {
                    return Some(why);
                }
            }
        }
        None
    }

    pub(crate) fn mark_used(&self, image: &Image) {
        let file = File::options()
            .write(true)
            .open(self.vm(&image.name).join(RECORD));
        if let Err(e) = file.and_then(|f| f.set_modified(SystemTime::now())) {
            tracing::warn!(error = %e, "cannot write down when an image was used");
        }
    }

    // ---- which job ----

    /// The job that this Mac needs now for builds of this kind. An error says why it cannot
    /// be done.
    pub(crate) async fn wanted(&self, platform: Platform) -> Result<Option<Job>, String> {
        let mut here = self.here();
        here.retain(|i| i.record.platform == platform);
        if platform == Platform::Android {
            self.can_do_android().await?;
            if here.iter().any(|i| Job::Android.brings(i)) {
                return Ok(None);
            }
            return match self.room_for(&Job::Android).await {
                Ok(()) => Ok(Some(Job::Android)),
                // It goes on with the older one.
                Err(_) if !here.is_empty() => Ok(None),
                Err(why) => Err(why),
            };
        }
        match Xcode::of_this_mac(self, &self.tools.xcode).await {
            Ok(xcode) => {
                if here.iter().any(|i| i.record.is_of(&xcode)) {
                    return Ok(None);
                }
                let job = Job::Make(xcode);
                return match self.room_for(&job).await {
                    Ok(()) => Ok(Some(job)),
                    // It goes on with what it has.
                    Err(_) if !here.is_empty() => Ok(None),
                    Err(why) => Err(why),
                };
            }
            Err(_) if !here.is_empty() => return Ok(None),
            Err(NoXcode::Unknown(why)) => return Err(why),
            Err(NoXcode::None(_)) => self.nothing_begun()?,
        }
        let fits = |r: &&Ready| r.macos <= self.macos;
        let usual = self.entry(USUAL).filter(fits);
        let Some(ready) = usual.or_else(|| self.catalog.iter().find(fits)) else {
            return Err("no image fits the macOS of this Mac".into());
        };
        let job = Job::Fetch(*ready);
        self.room_for(&job).await.map(|()| Some(job))
    }

    /// A job for the version of Xcode that the owner names. `None`: it is here.
    pub(crate) fn fetch(&self, version: &str) -> Result<Option<Job>, String> {
        let entry = self.entry(version).ok_or_else(|| {
            let versions: Vec<&str> = self.catalog.iter().map(|r| r.xcode).collect();
            format!(
                "there is no image for Xcode {version}; there are: {}",
                versions.join(", ")
            )
        })?;
        if entry.macos > self.macos {
            return Err(format!(
                "the image for Xcode {version} needs macOS {} on this Mac, and it has {}",
                entry.macos, self.macos
            ));
        }
        let is_it = |i: &Image| i.record.from == entry.pinned();
        if self.here().iter().any(is_it) {
            return Ok(None);
        }
        self.nothing_begun()?;
        Ok(Some(Job::Fetch(*entry)))
    }

    /// Fetching another image would throw away the one that is being made here, which has
    /// cost the home a download and its Mac an hour.
    fn nothing_begun(&self) -> Result<(), String> {
        let folder = self.vm(Platform::Ios.making());
        let last = folder.join(RECORD).metadata().and_then(|m| m.modified());
        // A clock that was put back says nothing.
        let waits = last.is_ok_and(|t| t.elapsed().is_ok_and(|age| age < BEGUN_WAITS));
        match Record::read(&folder) {
            Some(r) if waits && r.made_here() => Err(format!(
                "the image for Xcode {} ({}) is begun and waits two days for that Xcode",
                r.xcode, r.build
            )),
            _ => Ok(()),
        }
    }

    /// Is there enough space for a job and, afterwards, for a build?
    pub(crate) async fn room_for(&self, job: &Job) -> Result<(), String> {
        let old = self.before(job);
        let (most, in_the_end, name) = match job {
            Job::Make(_) if old.is_some() => (RENEWED_GB, RENEWED_GB, BASE.into()),
            Job::Make(_) => (MOST_GB, GB, BASE.into()),
            Job::Fetch(r) => (r.gb, r.gb, r.pinned()),
            Job::Android => (android::MOST_GB, android::GB, android::BASE.into()),
            Job::Look(r) => (LOOK_GB, LOOK_GB, r.pinned()),
            Job::Warm(r) => (RENEWED_GB, RENEWED_GB, r.pinned()),
        };
        let needed = (most + RESERVE_GB).max(in_the_end + self.min_free_gb);
        let free = mac::free_gb(&self.tools.df, &self.state_dir, mac::ASK).await?;
        let mut there = self.half(job.platform()).await;
        match old {
            // A copy shares with the old one what both have.
            Some(old) => there = there.saturating_sub(taken(self.vm(&old.name)).await),
            None => there += taken(download(&self.home, &name)).await,
        }
        let there = there / (1 << 30);
        if free + there < needed {
            return Err(mac::too_little_space(free, needed - there));
        }
        Ok(())
    }

    /// What a job that broke off has on the disk, in bytes.
    async fn half(&self, platform: Platform) -> u64 {
        let places = [self.incoming(platform), self.vm(platform.making())];
        let look = move || places.iter().map(|p| mac::taken(p)).sum();
        tokio::task::spawn_blocking(look).await.unwrap_or(0)
    }

    // ---- one job at a time, of all processes ----

    fn file(&self, name: &str) -> PathBuf {
        self.state_dir.join("ios-image").join(name)
    }

    fn open(&self, name: &str) -> Result<Lock, String> {
        let file = self.file(name);
        let folder = self.state_dir.join("ios-image");
        let open = || {
            std::fs::create_dir_all(folder)?;
            File::options()
                .create(true)
                .truncate(false)
                .write(true)
                .open(&file)
        };
        let file = open().map_err(|e| format!("{}: {e}", file.display()))?;
        Ok(Lock(file))
    }

    /// What the job of any process does now, if one runs.
    pub(crate) fn job(&self) -> Option<String> {
        let lock = self.open("job.lock").ok()?;
        match lock.0.try_lock_shared() {
            Err(TryLockError::WouldBlock) => {
                let now = std::fs::read_to_string(self.file("now")).unwrap_or_default();
                Some(if now.is_empty() {
                    "it is getting an image".into()
                } else {
                    now
                })
            }
            _ => None,
        }
    }

    /// Held by each VM of a build. While an image is made there is none: a Mac with
    /// little memory cannot run both.
    pub(crate) fn place_for_a_build(&self) -> Result<Lock, NotReady> {
        let making = || {
            let job = self.job();
            NotReady::Preparing(job.unwrap_or_else(|| "it is making an image".into()))
        };
        let place = self.open("vm.lock")?;
        place.0.try_lock_shared().map_err(|_| making())?;
        Ok(place)
    }

    /// Wait until nothing runs here. It keeps no order away meanwhile: a phone has no end
    /// that this Mac knows, and orders go on with the images that are here.
    pub(crate) async fn place_for_the_making(&self, report: &Report) -> Result<Lock, String> {
        let place = self.open("vm.lock")?;
        while let Err(e) = place.0.try_lock() {
            if let TryLockError::Error(e) = e {
                return Err(e.to_string());
            }
            report.now(WAITS);
            tokio::time::sleep(self.limits.pause).await;
        }
        Ok(place)
    }

    /// Why the last jobs for this platform failed, and when the next ones begin, while it is
    /// not time for them.
    pub(crate) fn pausing(&self, platform: Platform) -> Vec<String> {
        // One file is for Android, and all others are for the iPhone.
        let of = |name: &String| match platform {
            Platform::Ios => name != Platform::Android.failure(),
            Platform::Android => name == Platform::Android.failure(),
        };
        let files = self.failures().into_iter().filter(of);
        let failures = files.filter_map(|name| self.failure_in(&name));
        let pausing = failures.filter(|f| now() < f.again);
        let words = |f: Failure| format!("{}; the next try is at {}", f.why, clock(f.again));
        pausing.map(words).collect()
    }

    /// Whether this job has to wait after a failure. A new Xcode does not wait until the
    /// image for the old one gets its next try.
    pub(crate) fn pauses(&self, job: &Job) -> bool {
        !self.pause_left(job).is_zero()
    }

    /// How long it still waits.
    pub(crate) fn pause_left(&self, job: &Job) -> Duration {
        let again = self.failure(job).map_or(0, |f| f.again);
        Duration::from_secs(again.saturating_sub(now()))
    }

    fn failures(&self) -> Vec<String> {
        let files = std::fs::read_dir(self.state_dir.join("ios-image"));
        let names = files.into_iter().flatten().flatten();
        let mut names: Vec<String> = names
            .filter_map(|f| f.file_name().into_string().ok())
            .filter(|name| name.starts_with(FAILURE) && name.ends_with(".json"))
            .collect();
        names.sort();
        names
    }

    fn failure_in(&self, name: &str) -> Option<Failure> {
        let text = std::fs::read(self.file(name)).ok()?;
        serde_json::from_slice(&text).ok()
    }

    /// The last failure of this job, if no other one has failed since.
    fn failure(&self, job: &Job) -> Option<Failure> {
        let last = self.failure_in(&job.failure());
        last.filter(|f| f.job == job.id())
    }

    pub(crate) async fn failed(&self, broken: &Broken, job: &Job) {
        let bytes = self.half(job.platform()).await;
        let steps = self.steps_done(job.platform());
        let last = self.failure(job).unwrap_or_default();
        // A virtual machine writes to its disk whenever it starts, so bytes say something
        // only as long as no image is begun.
        let further = steps > last.steps || (steps == 0 && bytes > last.bytes);
        let (times, for_good) = match broken {
            Broken::Off(_) if further => (1, 0),
            // Nobody has tried anything, so this is no try.
            Broken::Off(why) if why.contains(crate::tart::FULL) => (last.times, last.for_good),
            Broken::Off(_) => (last.times + 1, last.for_good),
            Broken::ForGood(_) => (0, last.for_good + 1),
        };
        let pause = if for_good > last.for_good {
            DAY * (1 << (for_good - 1).min(3)).min(MOST_DAYS)
        } else {
            (self.limits.again * (1 << times.saturating_sub(1).min(16))).min(LONGEST_PAUSE)
        };
        let failure = Failure {
            job: job.id(),
            why: broken.why().to_string(),
            times,
            for_good,
            again: now() + pause.as_secs(),
            bytes,
            steps,
            program: self.program,
        };
        self.remember(&job.failure(), &failure);
    }

    /// How far the image in the making is. Its base counts too.
    fn steps_done(&self, platform: Platform) -> usize {
        Record::read(&self.vm(platform.making())).map_or(0, |r| 1 + r.done.len())
    }

    fn remember(&self, name: &str, failure: &Failure) {
        let text = serde_json::to_vec(failure).unwrap_or_default();
        if let Err(e) = write_whole(&self.file(name), &text) {
            tracing::warn!(error = %e, "cannot write down why the image failed");
        }
    }

    /// The program has started. What broke off goes on at once, for it costs little. What
    /// has failed for good would cost the whole download again, so only another program
    /// tries it before its time.
    pub(crate) fn program_starts(&self) {
        for name in self.failures() {
            let Some(mut last) = self.failure_in(&name) else {
                continue;
            };
            if last.program != self.program {
                let _ = std::fs::remove_file(self.file(&name));
            } else if last.times > 0 {
                last.again = 0;
                self.remember(&name, &last);
            }
        }
    }

    /// Where the memory is just enough for one phone, its owner comes first: nothing new begins
    /// while macOS itself says that it is short of it. What runs goes on to its end.
    pub(crate) async fn owner_has_memory(&self) -> Result<(), String> {
        if self.only_phones && mac::is_short_of_memory(&self.tools).await {
            return Err(
                "this Mac needs its memory for itself now; it goes on by itself when that is over"
                    .into(),
            );
        }
        Ok(())
    }

    // ---- what Android needs of this Mac ----

    /// An error says why this Mac takes no Android builds, for its owner.
    pub(crate) async fn can_do_android(&self) -> Result<(), String> {
        // No phone needs it, only a build.
        if let Some(why) = self.other_kit().filter(|_| !self.only_phones) {
            return Err(format!("{why}; it waits for a new version of iogridd"));
        }
        if !mac::has_rosetta(&self.tools).await {
            return Err(
                "Apple's Rosetta is not on this Mac; `softwareupdate --install-rosetta` brings it"
                    .into(),
            );
        }
        Ok(())
    }

    pub(crate) fn has_android(&self) -> bool {
        self.has(Platform::Android)
    }

    pub(crate) fn has_iphone(&self) -> bool {
        self.has(Platform::Ios)
    }

    pub(crate) fn has(&self, platform: Platform) -> bool {
        self.here().iter().any(|i| i.record.platform == platform)
    }

    /// The same, and why there is no image for them and none is coming.
    pub(crate) async fn android_now(&self) -> Result<(), String> {
        self.wanted(Platform::Android).await?;
        match self.pausing(Platform::Android).pop() {
            Some(why) if !self.has_android() => Err(why),
            _ => Ok(()),
        }
    }

    /// Google gives another kit than the one that this program knows, or another licence
    /// than the one that we have accepted. Until there is another program every build here
    /// would end the same way, so this Mac takes none.
    pub(crate) fn kit_is_another_one(&self, why: &str) {
        let seen = OtherKit {
            why: why.into(),
            program: self.program,
        };
        tracing::error!(why, "no Android builds with this version of iogridd");
        let text = serde_json::to_vec(&seen).unwrap_or_default();
        if let Err(e) = write_whole(&self.file(OTHER_KIT), &text) {
            tracing::warn!(error = %e, "cannot write down that Google's kit is another one");
        }
    }

    fn other_kit(&self) -> Option<String> {
        let text = std::fs::read(self.file(OTHER_KIT)).ok()?;
        let seen: OtherKit = serde_json::from_slice(&text).ok()?;
        (seen.program == self.program).then_some(seen.why)
    }

    /// `None`: another process has a job.
    async fn no_other_job(&self) -> Result<Option<Lock>, String> {
        let lock = self.open("job.lock")?;
        // Somebody may just be asking whether a job runs.
        for _ in 0..20 {
            if lock.0.try_lock().is_ok() {
                return Ok(Some(lock));
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }
        Ok(None)
    }

    /// Do a job to its end. Only one runs at a time, whoever began it. When this future
    /// is dropped, the job stops, and the next one goes on from there.
    pub(crate) async fn run(
        &self,
        job: &Job,
        say: impl Fn(&str) + Send + Sync + 'static,
    ) -> Result<Image, Broken> {
        let Some(_only_one) = self.no_other_job().await? else {
            let now = self.job().unwrap_or_default();
            return Err(Broken::Off(format!("only one job at a time: {now}")));
        };
        // Another job may have brought it while this one waited.
        let platform = job.platform();
        let there = self.here().into_iter().find(|i| job.brings(i));
        if let Some(image) = there {
            return Ok(image);
        }
        if matches!(job, Job::Fetch(_) | Job::Look(_) | Job::Warm(_)) {
            self.nothing_begun()?;
        }
        let report = Report {
            say: Box::new(say),
            now: self.file("now"),
            last: Mutex::default(),
        };
        report.now(&job.what());
        let old = self.before(job);
        let _awake = mac::awake(&self.tools);
        let done = async {
            self.prepare(job).await?;
            self.room_for(job).await?;
            self.while_there_is_space(async {
                match job {
                    Job::Make(xcode) => crate::make::make(self, xcode, &report).await,
                    Job::Fetch(ready) => self.fetch_ready(ready, &report).await,
                    Job::Android => android::make(self, &report).await,
                    Job::Look(_) | Job::Warm(_) => {
                        let gone = || Broken::Off("the image is gone".into());
                        let old = old.as_ref().ok_or_else(gone)?;
                        if matches!(job, Job::Look(_)) {
                            let _alone = self.place_for_the_making(&report).await?;
                            crate::make::look(self, old, &report).await
                        } else {
                            crate::make::warm(self, old, &report).await
                        }
                    }
                }
            })
            .await
        };
        let mut done = done.await;
        if let Err(broken) = &done {
            self.failed(broken, job).await;
            let last = self.failure(job).unwrap_or_default();
            let tries = last.times;
            let most = match self.renews(job) {
                // It takes minutes of this Mac, and each build can do without it.
                true if last.for_good > 0 || job.gives_way() => MOST_TRIES_AGAIN,
                true => MOST_TRIES_RENEWED,
                false if self.steps_done(platform) > 0 => MOST_TRIES_BEGUN,
                false => MOST_TRIES,
            };
            match broken {
                Broken::Off(why) if tries >= most => {
                    let broken = Broken::ForGood(match tries {
                        1 => why.clone(),
                        _ => format!("{why} ({tries} tries brought nothing)"),
                    });
                    self.failed(&broken, job).await;
                    done = Err(broken);
                }
                Broken::Off(why) => {
                    report.say(&format!(
                        "{why}; it goes on in {}",
                        in_words(self.pause_left(job))
                    ));
                }
                Broken::ForGood(_) => {}
            }
        }
        match &done {
            Ok(image) => {
                let _ = std::fs::remove_file(self.file(&job.failure()));
                self.only_as_many_as_wanted(image).await;
                if let Err(why) = self.forget_downloads(platform).await {
                    tracing::warn!(why, "a download that is not needed any more stays");
                }
            }
            Err(Broken::Off(_)) => {}
            Err(Broken::ForGood(_)) => {
                self.give_back(platform).await;
                report.say("all space that it had taken is free again");
            }
        }
        let _ = std::fs::remove_file(self.file("now"));
        done
    }

    /// Makes this home of Tart. An image can be made again, so it does not belong into a backup.
    pub(crate) async fn without_backup(&self, home: &Path) -> Result<(), String> {
        std::fs::create_dir_all(home.join("vms"))
            .map_err(|e| format!("{}: {e}", home.display()))?;
        let mut command = tokio::process::Command::new(&self.tools.tmutil);
        command.arg("addexclusion").arg(home);
        if let Err(why) = mac::output(&mut command, mac::ASK).await {
            tracing::warn!(why, "Time Machine will keep copies of the images");
        }
        Ok(())
    }

    /// The folders of the two homes, and nothing in them that this job cannot use.
    async fn prepare(&self, job: &Job) -> Result<(), String> {
        let platform = job.platform();
        for home in [&self.home, &self.incoming(platform)] {
            self.without_backup(home).await?;
        }
        let usable: Vec<String> = self.here().into_iter().map(|i| i.name).collect();
        for name in self.folders() {
            if name.starts_with(IMAGE) && !usable.contains(&name) {
                self.delete(&name).await?;
            }
        }
        let vm = platform.making();
        let making = Record::read(&self.vm(vm));
        let same = match job {
            Job::Make(xcode) => making.is_some_and(|r| r.build == xcode.build),
            Job::Fetch(_) | Job::Look(_) | Job::Warm(_) => false,
            Job::Android => making
                .is_some_and(|r| r.android_recipe == android::RECIPE && r.from == android::BASE),
        };
        if self.vm(vm).exists() {
            // It still runs if this program was killed.
            self.stop(vm).await;
            if !same {
                self.delete(vm).await?;
            }
        }
        Ok(())
    }

    /// Delete what a job that begins anew the next time has left, wherever it was stopped.
    /// Its place is free only then.
    pub(crate) async fn forget_the_copy(&self) {
        // Another process that has a job already has deleted it.
        let Ok(Some(_only_one)) = self.no_other_job().await else {
            return;
        };
        let copy = Platform::Ios.making();
        if self.vm(copy).exists() {
            if let Err(why) = self.delete_vm(&self.home, copy, None, "0").await {
                tracing::warn!(why, "cannot delete the copy of an image");
            }
        }
        self.sweep().await;
    }

    /// A full disk harms everything on the owner's Mac.
    async fn while_there_is_space(
        &self,
        work: impl Future<Output = Result<Image, Broken>>,
    ) -> Result<Image, Broken> {
        let reserve = RESERVE_GB.min(self.min_free_gb / 2);
        tokio::select! {
            done = work => done,
            why = no_space(&self.tools.df, &self.state_dir, reserve, &self.limits) => {
                Err(match why {
                    NoSpace::Little(why) => Broken::ForGood(why),
                    // What was fetched is no less good for that.
                    NoSpace::Unseen(why) => Broken::Off(why),
                })
            }
        }
    }

    async fn only_as_many_as_wanted(&self, new: &Image) {
        let mut images = self.here();
        // The owner's number is for each platform: an image for one is no other one for the
        // other.
        images.retain(|i| i.record.platform == new.record.platform);
        // One that is made again takes the place of the old one of its version. For Android
        // there is one version, for all that the service asks for is one name.
        let same = |i: &Image| i.record.xcode == new.record.xcode && i.name != new.name;
        let replaces = |i: &Image| !new.record.is_ready_made() || i.record.from == new.record.from;
        let replaced = images.extract_if(.., |i| same(i) && replaces(i));
        let mut old: Vec<Image> = replaced.collect();
        images.retain(|i| i.name != new.name);
        old.extend(images.into_iter().skip(self.keep.saturating_sub(1)));
        // A build that has chosen one of them may be copying it right now.
        let _nobody_copies = self.copying.write().await;
        for image in old {
            tracing::info!(image = image.name, "deleting an image that is not needed");
            if let Err(why) = self.delete(&image.name).await {
                tracing::warn!(why, "cannot delete it");
            }
        }
    }

    /// Delete an image or what is left of one. Nothing sees a half one meanwhile.
    pub(crate) async fn delete(&self, name: &str) -> Result<(), String> {
        let folder = self.vm(name);
        let old = self.vm(&format!("{OLD}{}", Uuid::new_v4()));
        std::fs::rename(&folder, &old).map_err(|e| format!("{}: {e}", folder.display()))?;
        remove(old).await
    }

    /// Delete what a killed program was about to delete.
    pub(crate) async fn sweep(&self) {
        // It was killed when the new image had its name and the old one was not gone yet.
        let _nobody_copies = self.copying.write().await;
        let here = self.here();
        let done = |r: &Record| (r.pods.is_some(), r.recipe);
        for old in here.iter().filter(|i| i.record.is_ready_made()) {
            let further =
                |i: &Image| i.record.from == old.record.from && done(&i.record) > done(&old.record);
            if here.iter().any(further) {
                if let Err(why) = self.delete(&old.name).await {
                    tracing::warn!(why, "cannot delete an image that has a new version");
                }
            }
        }
        for old in here.iter().filter(|i| i.record.is_older()) {
            let of = |r: &Record| (r.platform, r.build.clone());
            let newer = |i: &Image| of(&i.record) == of(&old.record) && !i.record.is_older();
            if here.iter().any(newer) {
                if let Err(why) = self.delete(&old.name).await {
                    tracing::warn!(why, "cannot delete an old image");
                }
            }
        }
        for name in self.folders().iter().filter(|n| n.starts_with(OLD)) {
            if let Err(why) = remove(self.vm(name)).await {
                tracing::warn!(why, "cannot delete an old image");
            }
        }
    }

    /// Delete what was fetched, when a VM has been made of it.
    pub(crate) async fn forget_downloads(&self, platform: Platform) -> Result<(), String> {
        for home in [&self.incoming(platform), &self.home] {
            if home.join("cache").exists() {
                remove(home.join("cache")).await?;
            }
        }
        Ok(())
    }

    /// What [`Self::forget`] deletes of a platform, but not what is of no use to anybody: an image without a record.
    pub(crate) fn all_of(&self, platform: Platform) -> Vec<PathBuf> {
        let mine = |name: &String| {
            let of = || Record::read(&self.vm(name)).map(|r| r.platform);
            name.starts_with(IMAGE) && of() == Some(platform)
        };
        let images = self.folders().into_iter().filter(mine);
        let mut all: Vec<PathBuf> = images.map(|name| self.vm(&name)).collect();
        all.extend([self.vm(platform.making()), self.incoming(platform)]);
        all.retain(|place| place.symlink_metadata().is_ok());
        all
    }

    /// Delete all that is here for a platform. Its owner has switched it off.
    pub(crate) async fn forget(&self, platform: Platform) -> Result<(), String> {
        let _nobody_copies = self.copying.write().await;
        self.give_back(platform).await;
        for name in self.folders().iter().filter(|n| n.starts_with(IMAGE)) {
            // One without a record is of no use to the other platform either.
            if Record::read(&self.vm(name)).is_none_or(|r| r.platform == platform) {
                tracing::info!(image = name, "deleting an image: this is switched off");
                self.delete(name).await?;
            }
        }
        self.forget_downloads(platform).await
    }

    /// Delete what a job has begun.
    async fn give_back(&self, platform: Platform) {
        let making = platform.making();
        if self.vm(making).exists() {
            self.stop(making).await;
        }
        for place in [self.incoming(platform), self.vm(making)] {
            if place.exists() {
                if let Err(why) = remove(place).await {
                    tracing::error!(why, "cannot give the space of a failed image back");
                }
            }
        }
    }

    // ---- fetching ----

    /// Fetch a ready-made image and look into it.
    async fn fetch_ready(&self, ready: &Ready, report: &Report) -> Result<Image, Broken> {
        let what = format!("the image for Xcode {}", ready.xcode);
        let pinned = ready.pinned();
        let folder = self.pull(Platform::Ios, &pinned, &what, report).await?;
        let record = Record {
            xcode: ready.xcode.into(),
            macos: ready.macos.to_string(),
            from: ready.pinned(),
            gb: gb(taken(folder.clone()).await),
            ..Record::default()
        };
        // Before the image has its name, or a build would begin with it and be in the way.
        let _alone = self.place_for_the_making(report).await?;
        // It is here from now on, whatever the look brings: it was a big download.
        let image = self.settle(&folder, record)?;
        match crate::make::look(self, &image, report).await {
            Ok(seen) => Ok(seen),
            Err(broken) => {
                report.say(broken.why());
                Ok(image)
            }
        }
    }

    /// Let builds use the VM in this folder.
    pub(crate) fn settle(&self, folder: &Path, record: Record) -> Result<Image, Broken> {
        record.write(folder)?;
        let id = Uuid::new_v4().simple().to_string();
        let what = match record.platform {
            Platform::Ios => record.xcode.clone(),
            Platform::Android => format!("android-{}", record.android_recipe),
        };
        let name = format!("{IMAGE}{what}-{}", &id[..8]);
        let to = self.vm(&name);
        std::fs::rename(folder, &to).map_err(|e| format!("{}: {e}", to.display()))?;
        Ok(Image {
            name,
            record,
            used: SystemTime::now(),
        })
    }

    /// Fetch what `name` pins and return the folder in which it is.
    pub(crate) async fn pull(
        &self,
        platform: Platform,
        name: &str,
        what: &str,
        report: &Report,
    ) -> Result<PathBuf, Broken> {
        let incoming = self.incoming(platform);
        let folder = download(&incoming, name);
        let whole = |f: &Path| FILES.iter().all(|file| f.join(file).exists());
        if whole(&folder) {
            return Ok(folder);
        }
        // Somebody fetched it by hand, for the VMs of this program.
        let by_hand = download(&self.home, name);
        if whole(&by_hand) {
            report.say(&format!("{what} is here already"));
            let above = folder.parent().map_or(Ok(()), std::fs::create_dir_all);
            let moved = above.and_then(|()| std::fs::rename(&by_hand, &folder));
            moved.map_err(|e| format!("{}: {e}", by_hand.display()))?;
            return Ok(folder);
        }
        report.say(&format!("fetching {what}: {name}"));
        let begun = Instant::now();
        let mut command = self.tools.tart_child(&incoming);
        command.args(["pull", name]).stdin(Stdio::null());
        // Else Tart writes each percent over the last one, with the signs for a terminal.
        command.env("CI", "1");
        let mut child = spawn(command.stdout(Stdio::piped()).stderr(Stdio::piped()))?;
        let watch = Watch {
            heard: Mutex::new(Instant::now()),
            what: format!("fetching {what}"),
            report,
        };
        let (status, said, error) = {
            let (out, err) = (child.stdout.take(), child.stderr.take());
            tokio::select! {
                (status, said, error) = async {
                    tokio::join!(child.wait(), watch.listen(out), watch.listen(err))
                } => (status.map_err(|e| e.to_string())?, said, error),
                () = self.stands_still(&incoming, 1, &watch.heard) => {
                    let minutes = self.limits.stall.as_secs() / 60;
                    return Err(Broken::Off(format!(
                        "{what}: nothing more came for {minutes} minutes"
                    )));
                }
            }
        };
        if !status.success() || !whole(&folder) {
            // The two streams come in any order, and how far it was is no reason.
            let words = if error.is_empty() { said } else { error };
            return Err(Broken::Off(format!("{what} could not be fetched: {words}")));
        }
        let size = gb(taken(folder.clone()).await);
        report.say(&format!("{what} is here: {size} GB, {}", since(begun)));
        Ok(folder)
    }

    /// Ends when work says nothing and writes less than `least` bytes into `folder` for
    /// too long. How long it takes in all is the business of the owner's line.
    pub(crate) async fn stands_still(&self, folder: &Path, least: u64, heard: &Mutex<Instant>) {
        let mut bytes = taken(folder.to_path_buf()).await;
        loop {
            tokio::time::sleep(self.limits.stall / 20).await;
            let now = taken(folder.to_path_buf()).await;
            if now.abs_diff(bytes) >= least {
                bytes = now;
                *lock(heard) = Instant::now();
            }
            if lock(heard).elapsed() >= self.limits.stall {
                return;
            }
        }
    }
}

/// So many looks at the free space in a row may bring no answer.
const LOOKS_WITHOUT_ANSWER: u32 = 3;

/// Why work that fills the disk of this Mac has to end, in words for a person.
#[derive(Debug)]
pub(crate) enum NoSpace {
    Little(String),
    /// Nobody can tell how much there is.
    Unseen(String),
}

/// Ends when less than `reserve` GB are free, or when that cannot be seen any more.
pub(crate) async fn no_space(df: &str, disk: &Path, reserve: u64, limits: &Limits) -> NoSpace {
    let mut without = 0;
    loop {
        tokio::time::sleep(limits.space).await;
        match mac::free_gb(df, disk, limits.look).await {
            Ok(free) if free < reserve => {
                return NoSpace::Little(format!(
                    "the disk of this Mac is nearly full: {free} GB free, {reserve} GB have to \
                     stay free"
                ));
            }
            Ok(_) => without = 0,
            Err(why) => {
                tracing::warn!(why, "cannot see how much space is free");
                without += 1;
                if without == LOOKS_WITHOUT_ANSWER {
                    return NoSpace::Unseen(format!(
                        "the free space on the disk of this Mac could not be measured: {why}"
                    ));
                }
            }
        }
    }
}

/// Listens to what Tart says while it fetches.
struct Watch<'a> {
    /// When it said something last.
    heard: Mutex<Instant>,
    what: String,
    report: &'a Report,
}

impl Watch<'_> {
    /// Returns the last line of this stream.
    async fn listen(&self, stream: Option<impl AsyncRead + Unpin>) -> String {
        let mut words = Vec::new();
        let hear = |new: &[u8]| {
            *lock(&self.heard) = Instant::now();
            mac::keep_end(&mut words, new);
            let said = last_line(&words);
            if said.len() < 5 && said.ends_with('%') {
                self.report.now(&format!("{} ({said})", self.what));
            }
        };
        mac::listen(stream, hear).await;
        last_line(&words)
    }
}

/// Where Tart keeps what it has fetched: ghcr.io/a/b@sha256:1 is in
/// cache/OCIs/ghcr.io/a/b/sha256:1.
fn download(home: &Path, name: &str) -> PathBuf {
    home.join("cache/OCIs").join(name.replacen('@', "/", 1))
}

fn folders(home: &Path) -> Vec<String> {
    let entries = std::fs::read_dir(home.join("vms"));
    let names = entries
        .into_iter()
        .flatten()
        .flatten()
        .map(|e| e.file_name());
    let mut names: Vec<String> = names.filter_map(|n| n.into_string().ok()).collect();
    names.sort();
    names
}

/// The VMs of builds in this home of Tart, whatever state they are in.
pub(crate) fn vms_of_builds(home: &Path) -> Vec<String> {
    let mut names = folders(home);
    names.retain(|n| Platform::of_build(n).is_some());
    names
}

pub(crate) async fn taken(dir: PathBuf) -> u64 {
    let look = move || mac::taken(&dir);
    tokio::task::spawn_blocking(look).await.unwrap_or(0)
}

pub(crate) fn gb(bytes: u64) -> u64 {
    bytes.div_ceil(1 << 30)
}

/// How long something took, for the owner.
pub(crate) fn since(begun: Instant) -> String {
    let s = begun.elapsed().as_secs();
    if s < 60 {
        format!("{s} s")
    } else {
        format!("{} min {} s", s / 60, s % 60)
    }
}

fn now() -> u64 {
    let now = SystemTime::now().duration_since(UNIX_EPOCH);
    now.map_or(0, |d| d.as_secs())
}

/// Nobody ever reads a half file, and none is left by a power cut.
fn write_whole(file: &Path, content: &[u8]) -> Result<(), String> {
    let new = file.with_extension("new");
    let write = || {
        use std::io::Write;
        let mut to = File::create(&new)?;
        to.write_all(content)?;
        to.sync_all()?;
        std::fs::rename(&new, file)
    };
    write().map_err(|e| format!("{}: {e}", file.display()))
}

pub(crate) async fn remove(folder: PathBuf) -> Result<(), String> {
    let delete = move || {
        let deleted = std::fs::remove_dir_all(&folder);
        deleted.map_err(|e| format!("{}: {e}", folder.display()))
    };
    let deleted = tokio::task::spawn_blocking(delete).await;
    deleted.map_err(|e| e.to_string())?
}

#[cfg(test)]
mod tests {
    use super::*;

    // Both sides name an image in the same words, or the service gives this Mac nothing.
    #[test]
    fn the_service_has_the_same_list() {
        let file = concat!(
            env!("CARGO_MANIFEST_DIR"),
            "/../../../coordinator/services/build-gateway/internal/xcode/versions.go"
        );
        let go = std::fs::read_to_string(file).unwrap();
        let quoted = |line: &str| -> Vec<String> {
            line.split('"')
                .skip(1)
                .step_by(2)
                .map(String::from)
                .collect()
        };
        let mut names = std::collections::BTreeMap::new();
        let mut rows = Vec::new();
        for line in go.lines().map(str::trim) {
            if let Some((name, value)) = line.split_once(" = \"ghcr.io/") {
                names.insert(
                    name.trim().to_string(),
                    format!("ghcr.io/{}", value.trim_end_matches(['"', '@'])),
                );
            } else if line.starts_with("{\"") {
                let words = quoted(line);
                let name = line.split(',').nth(1).unwrap().split('+').next().unwrap();
                rows.push((
                    words[0].clone(),
                    format!("{}@{}", names[name.trim()], words[1]),
                ));
            } else if let Some(usual) = line.strip_prefix("const Latest = ") {
                assert_eq!(usual.trim_matches('"'), USUAL);
            }
        }
        let ours = CATALOG.iter().map(|r| (r.xcode.to_string(), r.pinned()));
        assert_eq!(ours.collect::<Vec<_>>(), rows);
        assert!(rows.len() > 10);
    }

    #[test]
    fn the_installer_knows_the_same() {
        let file = concat!(env!("CARGO_MANIFEST_DIR"), "/../../../installer/install.sh");
        let script = std::fs::read_to_string(file).unwrap();
        let after = |begin: &str| {
            let line = script.lines().find_map(|l| l.trim().strip_prefix(begin));
            line.unwrap_or_else(|| panic!("no {begin}")).to_string()
        };
        // The versions with which a Mac makes its image itself.
        let ours: Vec<&str> = CATALOG.iter().map(|r| r.xcode).collect();
        assert_eq!(after("XCODES='").trim_end_matches('\''), ours.join(" "));
        // The sockets for virtual machines and for the tools.
        let folder = after("PUBLIC=\"");
        assert!(script.contains("<key>SockPathName</key><string>$PUBLIC/$1</string>"));
        for socket in [crate::vm_host::SOCKET, crate::tools_job::SOCKET] {
            let name = socket.strip_prefix(folder.trim_end_matches('"')).unwrap();
            let line = format!("$(for_each_connection {})\"", name.trim_start_matches('/'));
            assert!(script.contains(&line), "no {line}");
        }
    }

    // Every program that is being started has such a copy until it runs.
    #[test]
    fn a_lock_ends_while_somebody_has_a_copy_of_its_file() {
        let folder = tempfile::tempdir().unwrap();
        let open = || Lock(File::create(folder.path().join("lock")).unwrap());
        let lock = open();
        lock.0.try_lock().unwrap();
        let copy = lock.0.try_clone().unwrap();
        assert!(open().0.try_lock().is_err());
        drop(lock);
        open().0.try_lock().unwrap();
        drop(copy);
    }

    #[test]
    fn the_macos_of_an_image_is_in_its_name() {
        for r in CATALOG {
            let macos = match r.name {
                GOLDEN_GATE => 27,
                TAHOE => 26,
                SEQUOIA => 15,
                SONOMA => 14,
                other => panic!("{other}"),
            };
            assert_eq!(r.macos, macos, "{}", r.xcode);
            assert_eq!(r.digest.len(), "sha256:".len() + 64);
        }
    }
}
