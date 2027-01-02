//! iOS and Android builds on this Mac (ADR 0001: where they run, ADR 0003: what the Mac and
//! the service say to each other, ADR 0007 and `docs/contracts/builds-v1`: what Android
//! adds). The crate has its name from the time when there was only the first.
//!
//! A build runs in a fresh [Tart](https://tart.run) VM that is deleted
//! afterwards, or straight on the Mac if its owner chose that:
//!
//! ```text
//!   tart clone iogridd-image-<version>-... iogridd-ios-<attempt>
//!   tart run   --net-softnet-block=@host,... iogridd-ios-<attempt>
//!   tart exec  ... source in, build command, results out
//!   tart stop, tart delete
//! ```
//!
//! - The customer's source, settings and secrets go in over standard input and
//!   the results come out as a stream. Neither is ever a file on this Mac or a
//!   part of a command line.
//! - The VM cannot reach this Mac or the owner's home network. Without that
//!   protection there are no builds in VMs ([`runner_for`]).
//! - The image with macOS and Xcode is made on this Mac or fetched ready-made, by a job
//!   of its own: no build waits for it ([`images`], [`make`]).
//! - An order for Android gets a VM with Linux from an image of its own, which this Mac
//!   makes too ([`android`]). What differs between the two is in [`platform`].
//! - launchd starts the VM, not this program ([`vm_host`]).
//! - The VM is deleted in every case. If this program is killed, the VM goes on, and the
//!   next start ends and deletes it, as after a restart of the Mac.
//!
//! The crate compiles everywhere, so that its tests run on Linux with a
//! stand-in for `tart`; only a Mac gets a [`Runner`], and with the feature
//! `stand-in-mac` the host of a test.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

#[cfg(all(feature = "stand-in-mac", not(debug_assertions)))]
compile_error!("stand-in-mac is for tests, not for a release");

mod android;
mod api;
mod build;
pub mod build_poller;
mod ended;
pub mod image;
mod images;
mod logs;
mod looks;
mod mac;
mod make;
mod measured;
mod native;
mod place;
mod platform;
mod program;
mod scripts;
mod statement;
mod tart;
#[cfg(all(test, unix))]
mod tests;
mod tools_job;
mod vm_host;
mod whole;

use std::collections::BTreeMap;
use std::future::Future;
use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering::Relaxed};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime};

use serde::{Deserialize, Serialize};
use tokio::sync::watch;
use uuid::Uuid;

use api::{Assignment, Attempt};
use build::{End, Who};
use build_poller::Room;
use images::{no_space, Image, NoSpace};
use logs::Logs;
pub use looks::Looks;
pub use mac::TOOLS;
use measured::Measured;
use native::Native;
use place::Place;
pub use platform::Platform;
use platform::{IPHONE_MIB, PHONE_MIB};
pub use program::{forget_programs, why_no_programs};
#[cfg(unix)]
pub use program::{sum_of, ProgramDisk, Programs};
pub use statement::{key_in_use, public_key, KEY_FILE};
use statement::{Failed, Made};
use tart::{lock, Limits, NotReady, Offer, Size, Tart, FEWEST_CPUS};
pub use tools_job::Order as ToolsOrder;
use vm_host::Starter;
pub use whole::{Whole, WholeMac};

/// A build or the making of an image is stopped when it leaves less free space on the
/// disk of this Mac, in GB.
pub const RESERVE_GB: u64 = 15;

/// The customer's secrets. Their values never show in a debug line.
#[derive(Clone, Default, Deserialize)]
struct Secrets(BTreeMap<String, String>);

impl std::fmt::Debug for Secrets {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_set().entries(self.0.keys()).finish()
    }
}

impl std::ops::Deref for Secrets {
    type Target = BTreeMap<String, String>;

    fn deref(&self) -> &Self::Target {
        &self.0
    }
}

impl FromIterator<(String, String)> for Secrets {
    fn from_iter<I: IntoIterator<Item = (String, String)>>(pairs: I) -> Self {
        Self(pairs.into_iter().collect())
    }
}

/// Why somebody stopped a build.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum StopReason {
    /// The service does not want it any more: cancelled, or given to another Mac.
    Over,
    /// This program ends.
    Shutdown,
}

/// Stops one build. The first reason counts.
#[derive(Debug, Clone)]
struct Stop(Arc<watch::Sender<Option<StopReason>>>);

impl Default for Stop {
    fn default() -> Self {
        Self(Arc::new(watch::Sender::new(None)))
    }
}

impl Stop {
    fn now(&self, reason: StopReason) {
        self.0.send_if_modified(|why| {
            let first = why.is_none();
            why.get_or_insert(reason);
            first
        });
    }

    async fn wait(&self) -> StopReason {
        let mut why = self.0.subscribe();
        loop {
            if let Some(reason) = *why.borrow_and_update() {
                return reason;
            }
            // The sender is `self`, so this never fails.
            let _ = why.changed().await;
        }
    }
}

/// Whether the owner of this Mac allows iOS builds, and how they run. It is stored as
/// `ios_runner` in the daemon's `config.toml`; ADR 0001 explains the two ways.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RunnerChoice {
    /// No iOS builds. The code of strangers runs on a Mac only when its owner has said
    /// yes to that. (Releases before 0.1.4 wrote `auto` for a Mac nobody had asked.)
    #[default]
    #[serde(alias = "auto")]
    Off,
    /// Straight on this Mac with its own Xcode, without isolation (ADR 0001, Addendum 8).
    Native,
    /// Each build in a virtual machine of its own.
    Tart,
}

impl std::str::FromStr for RunnerChoice {
    type Err = String;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        match s.trim().to_ascii_lowercase().as_str() {
            "off" | "auto" => Ok(Self::Off),
            "native" => Ok(Self::Native),
            "tart" => Ok(Self::Tart),
            other => Err(format!("{other:?} is not one of off, tart, native")),
        }
    }
}

/// How large this host is.
#[derive(Debug, Clone, Copy)]
pub struct Host {
    /// Memory in GB.
    pub memory_gb: u64,
    /// Processors.
    pub cpus: usize,
}

/// Memory that a Mac needs for one VM with macOS, of 8 GB, beside macOS itself and the
/// owner's programs, and for two, in GB. Two run only if the owner asks for two.
const MEMORY_FOR_ONE: u64 = 16;
const MEMORY_FOR_TWO: u64 = 24;
/// The same for one Android phone, which takes [`PHONE_MIB`].
const MEMORY_FOR_A_PHONE: u64 = 8;
/// What of the memory stays for macOS and the owner's programs, in MiB (the contract
/// `builds-v1`, section 3).
const MEMORY_FOR_THE_OWNER: u64 = 4096;
/// Processors that are left to the owner.
const CPUS_FOR_THE_OWNER: usize = 2;

impl Host {
    /// How many VMs with macOS this Mac can carry. Apple allows two at a time.
    fn most_vms(self) -> Result<usize, String> {
        self.carries_a_phone()?;
        if self.memory_gb < MEMORY_FOR_ONE {
            return Err(self.only_phones());
        }
        let for_vms = self.cpus.saturating_sub(CPUS_FOR_THE_OWNER);
        let two = self.memory_gb >= MEMORY_FOR_TWO && for_vms >= 2 * FEWEST_CPUS;
        Ok(if two { 2 } else { 1 })
    }

    /// Whether this Mac can carry an Android phone. An error says why it runs nothing at all.
    fn carries_a_phone(self) -> Result<(), String> {
        if self.memory_gb < MEMORY_FOR_A_PHONE {
            return Err(format!(
                "this Mac has {} GB of memory. Android phones need {MEMORY_FOR_A_PHONE}, \
                 building apps and iPhones {MEMORY_FOR_ONE}",
                self.memory_gb
            ));
        }
        let for_vms = self.cpus.saturating_sub(CPUS_FOR_THE_OWNER);
        if for_vms < FEWEST_CPUS {
            return Err(format!(
                "this Mac has {} processors, and builds need {}",
                self.cpus,
                FEWEST_CPUS + CPUS_FOR_THE_OWNER
            ));
        }
        Ok(())
    }

    /// Whether this Mac runs Android phones and nothing else. A build for Android takes 12 GB
    /// and a VM with macOS 8 beside macOS itself, and here is not as much.
    fn is_for_phones_only(self) -> bool {
        self.memory_gb < MEMORY_FOR_ONE && self.carries_a_phone().is_ok()
    }

    /// The same for its owner.
    fn only_phones(self) -> String {
        format!(
            "this Mac has {} GB: it runs Android phones. Building apps and iPhones need \
             {MEMORY_FOR_ONE}",
            self.memory_gb
        )
    }
}

/// What this host has for iOS builds.
#[derive(Debug, Clone, Copy, Default)]
struct HostTools {
    /// macOS major version, 0 when this is not a Mac.
    macos_major: u32,
    /// Apple's own processor. An Intel Mac runs no VM with macOS for it.
    apple_silicon: bool,
    /// A local Xcode is selected.
    xcode: bool,
}

impl HostTools {
    /// Look at this host.
    fn detect() -> Self {
        Self {
            macos_major: host_macos_major(),
            apple_silicon: cfg!(target_arch = "aarch64") || cfg!(feature = "stand-in-mac"),
            #[cfg(target_os = "macos")]
            xcode: iogrid_platform_mac::xcode_present(),
            #[cfg(not(target_os = "macos"))]
            xcode: false,
        }
    }
}

/// The major version of macOS on this host (14 = Sonoma). 0 when it is not a
/// Mac, or when the Mac does not tell. The service needs it to choose a Mac: one
/// with macOS 14 cannot run a VM with macOS 15 (#737, ADR 0001 Addendum 10).
pub fn host_macos_major() -> u32 {
    #[cfg(target_os = "macos")]
    let version = iogrid_platform_mac::macos_major_version().unwrap_or(0);
    #[cfg(not(target_os = "macos"))]
    let version = if cfg!(feature = "stand-in-mac") {
        26
    } else {
        0
    };
    version
}

/// The same as people know it, for example `15.6.1`. Empty when nobody knows it.
fn host_macos() -> String {
    #[cfg(target_os = "macos")]
    let version = iogrid_platform_mac::macos_version().unwrap_or_default();
    #[cfg(not(target_os = "macos"))]
    let version = String::new();
    version
}

/// The runner that takes the builds of this host.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum RunnerKind {
    /// Each build in its own VM.
    Tart,
    /// Straight on this Mac.
    Native,
}

impl RunnerChoice {
    /// Match the owner's choice with what the host has. An error says why
    /// this host takes no iOS builds.
    fn resolve(self, host: HostTools) -> Result<RunnerKind, &'static str> {
        if host.macos_major == 0 {
            return Err("not a Mac");
        }
        match self {
            Self::Off => Err("off; the install command with IOGRID_IOS_RUNNER=tart turns them on"),
            Self::Native if host.xcode => Ok(RunnerKind::Native),
            Self::Native => Err("ios_runner is native but no Xcode is selected (xcode-select -p)"),
            Self::Tart if !host.apple_silicon => Err("they need a Mac with an Apple processor"),
            Self::Tart if host.macos_major < 15 => Err("they need macOS 15 or newer"),
            Self::Tart => Ok(RunnerKind::Tart),
        }
    }

    /// The same with the owner's word on Android, which is one of its own: his yes to builds
    /// for the iPhone was none to these. They run only in a VM.
    fn with_android(
        self,
        android: bool,
        host: HostTools,
    ) -> Result<(RunnerKind, Vec<Platform>), &'static str> {
        let ios = [Platform::Ios].to_vec();
        match (self, android) {
            (_, false) => Ok((self.resolve(host)?, ios)),
            (Self::Off, true) => Ok((Self::Tart.resolve(host)?, vec![Platform::Android])),
            (Self::Native, true) => {
                tracing::error!("no Android builds: they need ios_runner = \"tart\" or \"off\"");
                Ok((self.resolve(host)?, ios))
            }
            (Self::Tart, true) => Ok((self.resolve(host)?, vec![Platform::Ios, Platform::Android])),
        }
    }
}

/// What the owner of the Mac set for builds, and what the Mac is.
#[derive(Debug, Clone)]
pub struct Settings {
    state_dir: PathBuf,
    max_builds: usize,
    keep_images: usize,
    min_free_gb: u64,
    host: Host,
    /// See [`host_macos_major`].
    macos: u32,
    macos_version: String,
    outside: mac::Outside,
    tools: mac::Tools,
    starter: Arc<dyn Starter>,
    limits: Limits,
    catalog: &'static [images::Ready],
    guest: images::Guest,
    linux: android::Linux,
    /// Whether the owner allows Android builds.
    android: bool,
    /// Whether he allows customers' own programs in machines of their own.
    programs: bool,
    /// What a [`Runner`] with these settings builds for.
    platforms: Vec<Platform>,
    /// When the file of this program was made: another one is another program, also with
    /// the same version.
    program: u64,
}

impl Settings {
    /// `max_builds` is 1 or 2. On a Mac that cannot carry two VMs with macOS, 2 are at most
    /// one for the iPhone and one for Android beside it. `keep_images` is how many images
    /// stay when there is a new one. No build starts with less than `min_free_gb` of free
    /// space.
    pub fn new(
        state_dir: PathBuf,
        max_builds: usize,
        keep_images: usize,
        min_free_gb: u64,
        host: Host,
    ) -> Self {
        let host = if cfg!(feature = "stand-in-mac") {
            Host {
                memory_gb: 64,
                cpus: 12,
            }
        } else {
            host
        };
        #[cfg(not(feature = "stand-in-mac"))]
        let starter = vm_host::Launchd(vm_host::SOCKET.into());
        #[cfg(feature = "stand-in-mac")]
        let starter = vm_host::Child {
            program: std::env::current_exe().unwrap_or_default(),
            args: vec!["vm-host".into()],
            state_dir: state_dir.clone(),
        };
        Self {
            starter: Arc::new(starter),
            state_dir,
            max_builds: max_builds.clamp(1, 2),
            keep_images: keep_images.max(1),
            min_free_gb,
            host,
            macos: host_macos_major(),
            macos_version: host_macos(),
            // The host of a test has a home that nobody asks for.
            outside: mac::Outside::new(|| {
                if cfg!(feature = "stand-in-mac") {
                    return Ok(vec![Ipv4Addr::new(203, 0, 113, 9)]);
                }
                Err("nobody has asked it".into())
            }),
            tools: mac::Tools::default(),
            limits: Limits::default(),
            catalog: images::CATALOG,
            guest: images::Guest::default(),
            linux: android::Linux::default(),
            android: false,
            programs: false,
            platforms: vec![Platform::Ios],
            program: made_at(std::env::current_exe()).unwrap_or(0),
        }
    }

    /// `ask` tells under which addresses the internet sees this home, or why that is not
    /// known. Without an address no build begins in a VM, unless it is not `needed`.
    #[must_use]
    pub fn seen_from_outside(
        mut self,
        ask: impl Fn() -> Result<Vec<Ipv4Addr>, String> + Send + Sync + 'static,
        needed: bool,
    ) -> Self {
        if !cfg!(feature = "stand-in-mac") {
            self.outside = mac::Outside::new(ask);
            self.outside.needed = needed;
        }
        self
    }

    /// Whether the owner allows Android builds too. Without his word there are none.
    #[must_use]
    pub fn with_android(mut self, allowed: bool) -> Self {
        self.android = allowed;
        self
    }

    /// Where the launchd service listens that starts the virtual machines, if it is not the one of the installer: a
    /// trial on a real Mac has its own.
    #[cfg(unix)]
    #[must_use]
    pub fn started_at(mut self, socket: PathBuf) -> Self {
        // The host of a test has no launchd.
        if !cfg!(feature = "stand-in-mac") {
            self.starter = Arc::new(vm_host::Launchd(socket));
        }
        self
    }

    /// Whether customers' own programs run here, each in a machine of its own. Without the owner's word none does.
    #[must_use]
    pub fn with_programs(mut self, allowed: bool) -> Self {
        self.programs = allowed;
        self
    }

    /// What this Mac does for the choice of its owner, or why nothing. Programs need what a virtual machine needs
    /// and no image, so they can be alone.
    fn plan(
        &self,
        choice: RunnerChoice,
        host: HostTools,
    ) -> Result<(RunnerKind, Vec<Platform>), String> {
        let builds = self.plan_for_builds(choice, host);
        if builds.is_ok() || !self.programs || choice == RunnerChoice::Native {
            return builds;
        }
        RunnerChoice::Tart.resolve(host)?;
        self.host.carries_a_phone()?;
        Ok((RunnerKind::Tart, Vec::new()))
    }

    /// Why this Mac takes no builds, whatever else it does.
    pub fn why_no_builds(&self, choice: RunnerChoice) -> Option<String> {
        self.plan_for_builds(choice, HostTools::detect()).err()
    }

    fn plan_for_builds(
        &self,
        choice: RunnerChoice,
        host: HostTools,
    ) -> Result<(RunnerKind, Vec<Platform>), String> {
        let plan = choice.with_android(self.android, host);
        if choice == RunnerChoice::Native {
            return Ok(plan?);
        }
        if self.host.is_for_phones_only() {
            RunnerChoice::Tart.resolve(host)?;
            if self.android {
                return Ok((RunnerKind::Tart, vec![Platform::Android]));
            }
            // A yes to the iPhone, if there was one, is no yes to these.
            let what = self.host.only_phones();
            return Err(format!("{what}. To switch the phones on: iogridd connect"));
        }
        let plan = plan?;
        self.host.most_vms()?;
        Ok(plan)
    }

    /// How many VMs with macOS run at the same time.
    fn iphones(&self) -> usize {
        self.host.most_vms().unwrap_or(1).min(self.max_builds)
    }

    /// How many VMs run at the same time. Where Android builds are allowed, [`Self::memory`]
    /// says which ones fit beside each other. Each needs [`FEWEST_CPUS`], and all together
    /// never have more than this Mac.
    fn vms(&self) -> usize {
        if self.host.is_for_phones_only() {
            return 1; // What the owner has read before the yes, whatever the memory would carry.
        }
        if self.platforms.contains(&Platform::Android) {
            let phones = usize::try_from(self.memory_left() / PHONE_MIB).unwrap_or(usize::MAX);
            let most = (self.host.cpus / FEWEST_CPUS).min(phones);
            self.max_builds.min(most.max(1))
        } else {
            self.iphones()
        }
    }

    /// The memory without that of the owner, in MiB.
    fn memory_left(&self) -> u64 {
        (self.host.memory_gb * 1024).saturating_sub(MEMORY_FOR_THE_OWNER)
    }

    /// What all VMs together can have of the memory, in MiB.
    fn memory(&self) -> u64 {
        let all = self.memory_left();
        if self.vms() > self.iphones() {
            // Never two for the iPhone, also where only the processors are too few for them.
            all.min(2 * IPHONE_MIB - 1)
        } else {
            all
        }
    }

    /// The most that one VM gets. Those that may run at the same time never have more than
    /// this Mac, also when one of them is a demo that mostly waits for its visitor: how many
    /// a VM has is fixed when it starts, and nobody knows then what comes beside it.
    fn cpus_of_a_vm(&self) -> usize {
        let for_vms = self.host.cpus.saturating_sub(CPUS_FOR_THE_OWNER);
        (for_vms / self.vms()).max(FEWEST_CPUS)
    }

    /// The most that the machine of a program gets: exactly what was ordered, so that two of this Mac's stay
    /// free whatever comes beside it.
    fn cpus_of_a_program(&self) -> u32 {
        let for_vms = self.host.cpus.saturating_sub(CPUS_FOR_THE_OWNER);
        u32::try_from(for_vms / self.vms()).unwrap_or(u32::MAX)
    }

    /// For an owner who wants two builds at a time on a Mac that does not carry any two.
    fn fewer_than_wanted(&self) -> Option<&'static str> {
        if self.vms() < self.max_builds {
            if self.host.is_for_phones_only() {
                return Some("this Mac carries only one phone at a time");
            }
            return Some("this Mac carries only one build at a time");
        }
        let iphone = self.platforms.contains(&Platform::Ios);
        (iphone && self.iphones() < self.max_builds).then_some(
            "this Mac carries only one build for the iPhone at a time, and beside it one for \
             Android that fits into the memory",
        )
    }
}

/// So many files may one of our programs have open at once.
#[cfg(unix)]
const OPEN_FILES: u64 = 8192;

/// macOS lets a program that it starts open 256 files, and this one has more ways open at once. It asks for itself:
/// the same in its plist would change the limits of the whole Mac (`SoftResourceLimits` in launchd.plist(5)).
#[cfg(unix)]
pub fn open_more_files() {
    use nix::sys::resource::{getrlimit, setrlimit, Resource::RLIMIT_NOFILE};
    let done = getrlimit(RLIMIT_NOFILE).and_then(|(now, most)| {
        let wanted = OPEN_FILES.min(most);
        match now < wanted {
            true => setrlimit(RLIMIT_NOFILE, wanted, most),
            false => Ok(()),
        }
    });
    if let Err(e) = done {
        tracing::warn!(error = %e, "this program cannot have more files open");
    }
}

/// In seconds since 1970.
fn made_at(file: std::io::Result<PathBuf>) -> Option<u64> {
    let made = file.ok()?.metadata().ok()?.modified().ok()?;
    Some(made.duration_since(std::time::UNIX_EPOCH).ok()?.as_secs())
}

/// `iogridd vm-host`, which launchd starts when this program wants a VM: it takes one
/// order from the standard input and becomes that VM. It returns only with the reason why
/// it could not, and whoever asked has got that too.
#[cfg(unix)]
pub fn vm_host(state_dir: &Path) -> String {
    // It takes them along, and needs two for each way into the machine of a program.
    open_more_files();
    vm_host::serve(&mac::Tools::default(), &images::home(state_dir))
}

/// `iogridd tools-host`, which launchd starts as root when this program wants the tools for
/// virtual machines: it takes one order from the standard input and does it.
#[cfg(unix)]
pub fn tools_host() {
    tools_job::serve(&mut std::process::Command::new("/bin/sh"));
}

/// What the owner reads while [`mac::only_dozes`].
const DOZES: &str = "it runs on its battery and its lid is closed, so macOS lets it sleep; \
                     builds go on when it is plugged in or open";

/// Says why the owner wants no builds now, if he does.
type Pause = Box<dyn Fn() -> Option<String> + Send + Sync>;

/// What changes while builds run: the choice of the owner, or the version of this program.
pub trait Changes: Send + Sync {
    /// The program ends for something new as soon as no customer works here, and takes nothing
    /// until then. This says why.
    fn why_none(&self) -> Option<String>;
    /// The service opens the phones that are here on other Macs meanwhile.
    fn moves(&self) -> bool;
    /// The last [`SwitchOff`] that is in the settings, or 0.
    fn last_order(&self) -> u64;
    /// He has switched something off on the website. The service says it again until
    /// [`Self::last_order`] is this one.
    fn switch_off(&self, off: SwitchOff);
}

/// The only order that this program takes from the service. There is none that switches
/// something on.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct SwitchOff {
    /// Counts his orders.
    pub order: u64,
    /// Builds and phones for the iPhone.
    pub iphone: bool,
    /// Those for Android.
    pub android: bool,
    /// Customers on this Mac's internet connection.
    pub connection: bool,
}

/// Nobody changes anything.
struct Never;

impl Changes for Never {
    fn why_none(&self) -> Option<String> {
        None
    }
    fn moves(&self) -> bool {
        false
    }
    fn last_order(&self) -> u64 {
        0
    }
    fn switch_off(&self, _: SwitchOff) {}
}

/// Runs the builds of this Mac.
pub struct Runner {
    kind: RunnerKind,
    max_builds: usize,
    /// See [`Settings::memory`]. 0 without VMs: nothing says what such a build needs.
    memory: u64,
    /// See [`Settings::cpus_of_a_program`].
    #[cfg_attr(not(unix), allow(dead_code))]
    cpus_of_a_program: u32,
    /// What is in it: builds, phones and customers' programs, or ioGrid's own AI programs.
    room: Arc<Room>,
    /// Why this Mac runs Android phones and nothing else, if that is so.
    only_phones: Option<String>,
    limits: Limits,
    df: String,
    /// The state folder: builds take space there, and the key for their results is in it.
    disk: PathBuf,
    /// See [`RESERVE_GB`].
    reserve_gb: u64,
    paused: Pause,
    /// See [`Runner::moves_when`].
    wanted_back: Box<dyn Fn() -> bool + Send + Sync>,
    /// See [`Runner::sleeps_when`].
    may_sleep: Box<dyn Fn() -> bool + Send + Sync>,
    /// See [`Runner::direct_when`].
    direct: Box<dyn Fn() -> bool + Send + Sync>,
    /// See [`mac::only_dozes`], and when that was seen.
    dozes: Mutex<(Option<SystemTime>, bool)>,
    /// See [`mac::has_vpn`], as it was at the last look.
    has_vpn: AtomicBool,
    changes: Arc<dyn Changes>,
    tart: Tart,
    native: Native,
}

/// The runner for the owner's choice. An error says why this host takes no builds: then
/// none may be advertised either ([`Runner::workload_types`]).
pub fn runner_for(choice: RunnerChoice, settings: &Settings) -> Result<Runner, String> {
    let host = HostTools::detect();
    let plan = settings.plan(choice, host).and_then(|plan| {
        if plan.0 == RunnerKind::Tart {
            mac::protection(&settings.tools)?;
        }
        Ok(plan)
    });
    match &plan {
        Ok((RunnerKind::Tart, _)) => {}
        Ok((RunnerKind::Native, _)) => tracing::warn!(
            "iOS builds run straight on this Mac without isolation, \
             because its owner set ios_runner = \"native\""
        ),
        Err(why) if host.macos_major == 0 => tracing::debug!(why, "no builds on this host"),
        Err(why) if choice == RunnerChoice::Off && !settings.android => {
            tracing::info!(why, "no builds on this Mac");
        }
        Err(why) => tracing::error!(why, "no builds on this Mac, its settings cannot work"),
    }
    let (kind, platforms) = plan?;
    let mut settings = settings.clone();
    settings.platforms = platforms;
    if kind == RunnerKind::Tart {
        if let Some(fewer) = settings.fewer_than_wanted() {
            tracing::warn!(host = ?settings.host, "{fewer}");
        }
    }
    Ok(Runner::new(kind, &settings))
}

/// Delete what interrupted builds left behind on a Mac that builds no more. A
/// Mac with a [`Runner`] does it in [`build_poller::spawn_build_poller`].
pub async fn sweep(settings: &Settings) {
    let runner = Runner::new(RunnerKind::Tart, settings);
    runner.sweep().await;
}

/// Give the owner the space back of what he has switched off: the images, what was fetched for
/// them, and without any virtual machine the tools of root too. What is off and has `stays` was kept for him.
pub async fn give_space_back(
    choice: RunnerChoice,
    settings: &Settings,
    stays: impl Fn(Platform) -> bool,
) -> Result<(), String> {
    let images = Tart::new(settings).images;
    if choice == RunnerChoice::Off && !stays(Platform::Ios) {
        images.forget(Platform::Ios).await?;
    }
    if !settings.android && !stays(Platform::Android) {
        images.forget(Platform::Android).await?;
    }
    if choice == RunnerChoice::Off && !settings.android && !settings.programs {
        // A Mac without them has 40 MB more. The next yes gets them again.
        if let Err(why) = tools_job::remove().await {
            tracing::warn!(why, "Tart and Softnet stay here");
        }
    }
    Ok(())
}

/// All that was fetched and made here for the builds of a platform, whole or begun.
pub fn downloads(settings: &Settings, platform: Platform) -> Vec<PathBuf> {
    images::Images::new(settings).all_of(platform)
}

/// Whether a build can begin with what is here.
pub fn has_image(settings: &Settings, platform: Platform) -> bool {
    images::Images::new(settings).has(platform)
}

/// What a file or a folder takes on the disk, in bytes.
pub fn space_of(place: &Path) -> u64 {
    mac::taken(place)
}

impl Runner {
    fn new(kind: RunnerKind, settings: &Settings) -> Self {
        let (max_builds, memory) = match kind {
            RunnerKind::Tart => (settings.vms(), settings.memory()),
            RunnerKind::Native => (settings.max_builds, 0),
        };
        let small = kind == RunnerKind::Tart && settings.host.is_for_phones_only();
        Self {
            kind,
            max_builds,
            memory,
            cpus_of_a_program: settings.cpus_of_a_program(),
            room: Arc::new(Room::new(max_builds, memory)),
            only_phones: small.then(|| settings.host.only_phones()),
            limits: settings.limits,
            df: settings.tools.df.clone(),
            disk: settings.state_dir.clone(),
            // Below what a build may start with, whatever the owner has set.
            reserve_gb: RESERVE_GB.min(settings.min_free_gb / 2),
            paused: Box::new(|| None),
            wanted_back: Box::new(|| false),
            may_sleep: Box::new(|| false),
            direct: Box::new(|| true),
            dozes: Mutex::default(),
            has_vpn: AtomicBool::default(),
            changes: Arc::new(Never),
            tart: Tart::new(settings),
            native: Native::new(settings),
        }
    }

    /// Take nothing new while `paused` gives a reason. What is open goes on, but see [`Runner::moves_when`].
    #[must_use]
    pub fn pause_when(
        mut self,
        paused: impl Fn() -> Option<String> + Send + Sync + 'static,
    ) -> Self {
        self.paused = Box::new(paused);
        self
    }

    /// The phones here move to another Mac while the owner has `wanted_back` this one. When only ioGrid has stopped
    /// it they stay: we have promised that to whoever stops it.
    #[must_use]
    pub fn moves_when(mut self, wanted_back: impl Fn() -> bool + Send + Sync + 'static) -> Self {
        self.wanted_back = Box::new(wanted_back);
        self
    }

    /// The phones here are to go on on another Mac: its owner has paused it, or changes something.
    fn moves(&self) -> bool {
        (self.wanted_back)() || self.changes.moves()
    }

    /// Do not hold the Mac awake between two orders while `may_sleep` says so: its owner wants that. One that
    /// builds is held until the end of the build.
    #[must_use]
    pub fn sleeps_when(mut self, may_sleep: impl Fn() -> bool + Send + Sync + 'static) -> Self {
        self.may_sleep = Box::new(may_sleep);
        self
    }

    /// Let the visitors of a demo connect straight to this Mac only while `direct` says so: they see the address
    /// of its owner's home then. Each phone asks once, when it begins.
    #[must_use]
    pub fn direct_when(mut self, direct: impl Fn() -> bool + Send + Sync + 'static) -> Self {
        self.direct = Box::new(direct);
        self
    }

    /// Hear what the owner changes.
    #[must_use]
    pub fn with_changes(mut self, changes: Arc<dyn Changes>) -> Self {
        self.changes = changes;
        self
    }

    /// Whether customers' programs can have a machine here. Not where builds run straight on this Mac: nobody
    /// counts what such a build takes.
    pub fn has_machines(&self) -> bool {
        self.kind == RunnerKind::Tart
    }

    /// What this Mac builds for others, in the words of the service. Empty: it is here for programs alone.
    pub fn workload_types(&self) -> Vec<&'static str> {
        let word = |platform: &Platform| match platform {
            Platform::Ios => "IOS_BUILD",
            Platform::Android => "ANDROID_BUILD",
        };
        self.platforms().iter().map(word).collect()
    }

    fn platforms(&self) -> &[Platform] {
        &self.tart.images.platforms
    }

    fn poll_interval(&self) -> Duration {
        self.limits.poll
    }

    /// Why this Mac takes nothing, whatever it could do.
    fn why_none(&self) -> Option<NotReady> {
        let paused = (self.paused)().map(NotReady::Trouble);
        // The customers read that this Mac is being prepared: it goes on by itself.
        paused
            .or_else(|| self.changes.why_none().map(NotReady::Preparing))
            .or_else(|| {
                lock(&self.dozes)
                    .1
                    .then(|| NotReady::Preparing(DOZES.into()))
            })
    }

    /// The same for builds and phones alone: the others need no internet in their machines.
    fn why_no_builds(&self) -> Option<NotReady> {
        let has_vpn = || self.has_vpn.load(Relaxed).then_some(NotReady::VpnIsOn);
        self.why_none().or_else(has_vpn)
    }

    async fn look_at_vpn(&self) -> bool {
        // What runs without a machine runs in this account, and that goes past the VPN.
        let is_on = self.kind == RunnerKind::Tart && mac::has_vpn(&self.tart.images.tools).await;
        self.has_vpn.store(is_on, Relaxed);
        is_on
    }

    /// Ends when the owner switches his VPN on: from then on a running machine has no internet.
    async fn loses_internet(&self) -> String {
        loop {
            tokio::time::sleep(self.limits.vpn).await;
            if self.look_at_vpn().await {
                return tart::NO_INTERNET.into();
            }
        }
    }

    /// Look at the cable and the lid, now and then. This asks the clock: [`tokio::time::Instant`]
    /// does not count the time that a Mac has slept.
    async fn look_at_power(&self) {
        let last = lock(&self.dozes).0;
        let is_new = |at: SystemTime| at.elapsed().is_ok_and(|past| past < self.limits.power);
        if last.is_some_and(is_new) {
            return;
        }
        let dozes = mac::only_dozes(&self.tart.images.tools).await;
        *lock(&self.dozes) = (Some(SystemTime::now()), dozes);
    }

    /// What this Mac can take. An error says why it cannot build now.
    async fn ready(&self) -> Result<Offer, NotReady> {
        if let Some(why) = self.why_no_builds() {
            return Err(why);
        }
        match self.kind {
            RunnerKind::Tart => {
                let offer = self.tart.ready().await?;
                let trouble = self.tart.trouble().map(NotReady::Trouble);
                let trouble = trouble.or_else(|| self.tart.trouble_with_all());
                trouble.map_or(Ok(offer), Err)
            }
            RunnerKind::Native => {
                self.native.ready().await?;
                Ok(Offer::default())
            }
        }
    }

    /// Start a VM and delete it again, to see whether that works again.
    async fn trial(&self, image: &Image, stop: &Stop) {
        tracing::info!(
            image = image.name,
            "a trial start, because the last virtual machine failed or there was none yet"
        );
        let platform = image.record.platform;
        let mut vm = self.tart.vm(platform, Uuid::new_v4());
        let logs = Logs::nowhere();
        let size = Size {
            cpus: 0,
            memory_mib: platform.memory_of_a_trial(),
        };
        let work = async {
            self.tart.ready().await?;
            self.tart.start(image, size, &mut vm, &logs).await
        };
        tokio::select! {
            biased;
            _ = stop.wait() => {}
            started = work => tracing::info!(error = ?started.err(), "the trial is over"),
        }
        self.tart.remove(vm).await;
    }

    /// Do the steps of a build as long as there is space: the disk of a VM grows while it
    /// is used, and a full disk harms everything on the owner's Mac. `full` tells whether
    /// it ended them.
    async fn while_there_is_space(
        &self,
        full: &mut bool,
        steps: impl Future<Output = Result<End, End>>,
    ) -> Result<End, End> {
        let reserve = self.reserve_gb;
        tokio::select! {
            end = steps => end,
            NoSpace::Little(why) | NoSpace::Unseen(why) =
                no_space(&self.df, &self.disk, reserve, &self.limits) => {
                *full = true;
                Err(End::Fault(Who::Machine, why))
            }
        }
    }

    /// Send the files that the customer wants of a build that has failed, if this `end` is
    /// one for that. It stays the end, whatever becomes of the files, unless nobody wants
    /// the build any more. `harm` says when they have to stop, besides what holds for each
    /// build.
    async fn files_of(
        &self,
        end: End,
        full: &mut bool,
        stop: &Stop,
        harm: impl Future<Output = String>,
        files: impl Future<Output = Result<(), StopReason>>,
        logs: &Logs,
    ) -> End {
        let why = tokio::select! {
            biased;
            why = stop.wait() => match why {
                StopReason::Over => return End::Stopped(why),
                StopReason::Shutdown => "the program on the Mac was stopped".into(),
            },
            sent = files => return sent.map_or_else(End::Stopped, |()| end),
            why = harm => why,
            NoSpace::Little(why) | NoSpace::Unseen(why) =
                no_space(&self.df, &self.disk, self.reserve_gb, &self.limits) => {
                *full = true;
                why
            }
            () = tokio::time::sleep(self.limits.files) => {
                format!("it took longer than {} seconds", self.limits.files.as_secs())
            }
        };
        logs.say(&format!(
            "no more files of the failed build come back: {why}"
        ));
        end
    }

    /// Delete what an earlier run of this program left, of both runners: the
    /// owner may have changed his choice. Only before the first build.
    async fn sweep(&self) {
        // Without Tart there are no VMs. `Tart::ready` tries again.
        if let Err(why) = self.tart.sweep().await {
            tracing::debug!(why = why.why(), "cannot look for old VMs");
        }
        self.native.sweep().await;
    }

    /// Google's kit for a machine that builds an app for Android. The customer does not pay
    /// for this time, so it comes before the build begins. A demo builds nothing.
    async fn fetch_kit(&self, place: &Place, a: &Assignment, logs: &Logs) -> Result<(), End> {
        if a.platform != Platform::Android || a.is_a_demo() {
            return Ok(());
        }
        logs.say("fetching Google's kit for Android");
        let images = &self.tart.images;
        let kit = android::fetch_kit(&images.linux, place, |l| logs.line("stdout", l));
        kit.await.map_err(|why| {
            End::NotBegun(match why {
                android::NoKit::Away(why) => why,
                android::NoKit::Other(why) => {
                    images.kit_is_another_one(&why);
                    why
                }
            })
        })
    }

    /// Run one build. When this returns, its VM or folder is gone. `measured` becomes what
    /// it was made with.
    async fn build(
        &self,
        a: &Assignment,
        attempt: &Attempt,
        logs: &Logs,
        stop: &Stop,
        measured: &mut Measured,
    ) -> End {
        if let Err(why) = self.ready().await {
            return End::NotBegun(format!("this Mac cannot build: {}", why.for_others()));
        }
        let mut full = false;
        match self.kind {
            RunnerKind::Tart => {
                let images = &self.tart.images;
                let name = a.image();
                let Some(image) = images.of_a_build(a.platform, name).await else {
                    let why = format!("this Mac does not have the image {name}");
                    return End::NotBegun(why);
                };
                let (ordered, has) = (&a.xcode_version, &image.record.xcode);
                if !ordered.is_empty() && ordered != has {
                    // No other Mac could do both.
                    let why = format!(
                        "the service orders Xcode {ordered} with an image that has Xcode {has}"
                    );
                    return End::Fault(Who::Machine, why);
                }
                if let Some(why) = self.tart.trouble_with(&image) {
                    let why = format!("this Mac cannot build with {name}: {}", why.why());
                    return End::NotBegun(why);
                }
                // The key of now: the owner may change the account of this Mac meanwhile, and
                // then the next build has another one. A service that does not name the
                // build takes no statement.
                let key = (!a.build_id.is_empty()).then(|| statement::key(&self.disk));
                measured.set("image", &image.record.from);
                let mut made = Made::default();
                let mut vm = self.tart.vm(a.platform, a.attempt_id);
                let size = Size {
                    cpus: a.cpu,
                    memory_mib: a.memory(),
                };
                let mut place = None;
                let mut end = {
                    let work = async {
                        let job = build::Job {
                            a,
                            attempt,
                            ahead: build::Ahead::of(a, attempt, self.limits.ahead),
                            direct: &self.direct,
                        };
                        let start = self.tart.start(&image, size, &mut vm, logs);
                        let place = &*place.insert(start.await.map_err(End::NotBegun)?);
                        let patience = self.limits.measure;
                        let steps = async {
                            self.fetch_kit(place, a, logs).await?;
                            build::steps(place, job, logs, &mut made, measured, patience).await
                        };
                        tokio::select! {
                            end = self.while_there_is_space(&mut full, steps) => end,
                            why = self.tart.home_moves(&vm) => Err(End::Fault(Who::Machine, why)),
                            why = self.loses_internet() => Err(End::Fault(Who::Machine, why)),
                        }
                    };
                    until_stopped(stop, work).await
                };
                made.failed = a.wants_files_of(&end);
                if let (Some(place), Some(_)) = (&place, made.failed) {
                    let files = build::return_on_failure(place, a, attempt, logs, &mut made);
                    let moves = self.tart.home_moves(&vm);
                    end = self
                        .files_of(end, &mut full, stop, moves, files, logs)
                        .await;
                }
                vm.at_once = full;
                self.tart.remove(vm).await;
                // Its limit is over then, and so is all that can end a build.
                let wanted = !matches!(end, End::Stopped(_)) && !made.files.is_empty();
                let Some(key) = key.filter(|_| wanted) else {
                    return end;
                };
                let signed = key.map(|key| statement::signed(&key, a, &image.record, &made));
                let (what, limit) = (made.what(), self.limits.statement);
                build::send_statement(signed, what, limit, attempt, logs, stop)
                    .await
                    .map_or_else(End::Stopped, |()| end)
            }
            // Whether this Mac is trusted does not matter here: without a VM a build can
            // read the builds beside it and the key of this program.
            RunnerKind::Native if !a.native_allowed => End::NotBegun(
                "this Mac builds without a virtual machine and takes only builds of its owner"
                    .into(),
            ),
            RunnerKind::Native => {
                let dir = self.native.folder(a.attempt_id);
                let place = Place::folder(&dir);
                let mut made = Made::default();
                let mut end = {
                    let work = async {
                        self.native.create(&dir).map_err(End::NotBegun)?;
                        let patience = self.limits.measure;
                        let job = build::Job {
                            a,
                            attempt,
                            ahead: build::Ahead::default(),
                            direct: &self.direct,
                        };
                        let steps = build::steps(&place, job, logs, &mut made, measured, patience);
                        self.while_there_is_space(&mut full, steps).await
                    };
                    until_stopped(stop, work).await
                };
                made.failed = a.wants_files_of(&end);
                if made.failed.is_some() {
                    let files = build::return_on_failure(&place, a, attempt, logs, &mut made);
                    let never = std::future::pending();
                    end = self
                        .files_of(end, &mut full, stop, never, files, logs)
                        .await;
                }
                place.end().await;
                self.native.remove(&dir).await;
                if !made.files.is_empty() {
                    // It could read the key and sign what it likes.
                    logs.say(&format!(
                        "{} are not signed: this Mac builds without a virtual machine",
                        made.what()
                    ));
                }
                end
            }
        }
    }
}

impl Assignment {
    /// How the build has failed, if there may be files for that case to send.
    fn wants_files_of(&self, end: &End) -> Option<Failed> {
        let failed = end.failed();
        failed.filter(|_| !self.artifact_paths_on_failure.is_empty())
    }
}

async fn until_stopped(stop: &Stop, work: impl Future<Output = Result<End, End>>) -> End {
    tokio::select! {
        biased;
        why = stop.wait() => End::Stopped(why),
        end = work => end.unwrap_or_else(|end| end),
    }
}
