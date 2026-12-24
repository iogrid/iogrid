//! iOS builds on this Mac (ADR 0001: where they run, ADR 0003: what the Mac and
//! the service say to each other).
//!
//! A build runs in a fresh [Tart](https://tart.run) VM that is deleted
//! afterwards, or straight on the Mac if its owner chose that:
//!
//! ```text
//!   tart clone <image> iogridd-ios-<attempt>
//!   tart run   --net-softnet-block=@host ... iogridd-ios-<attempt>
//!   tart exec  ... source in, build command, results out
//!   tart stop, tart delete
//! ```
//!
//! - The customer's source, settings and secrets go in over standard input and
//!   the results come out as a stream. Neither is ever a file on this Mac or a
//!   part of a command line.
//! - The VM cannot reach this Mac or the owner's home network. Without that
//!   protection there are no builds in VMs ([`runner_for`]).
//! - The VM is deleted in every case. If this program is killed or the Mac
//!   restarts, the next start does it.
//!
//! The crate compiles everywhere, so that its tests run on Linux with a
//! stand-in for `tart`; only a Mac gets a [`Runner`], and with the feature
//! `stand-in-mac` the host of a test.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

#[cfg(all(feature = "stand-in-mac", not(debug_assertions)))]
compile_error!("stand-in-mac is for tests, not for a release");

mod api;
mod build;
pub mod build_poller;
mod logs;
mod mac;
mod native;
mod place;
mod scripts;
mod tart;
#[cfg(all(test, unix))]
mod tests;

use std::collections::BTreeMap;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tokio::sync::watch;
use uuid::Uuid;

use api::{Assignment, Attempt};
use build::End;
use logs::Logs;
use native::Native;
use place::Place;
use tart::{is_image, Limits, Offer, Tart, Vm};

/// Every VM and folder of a build is called this and the attempt's id. Nothing
/// else on the Mac is ever deleted.
const PREFIX: &str = "iogridd-ios-";

/// The build that a VM or folder belongs to, if it is one of ours.
fn ours(name: &str) -> Option<Uuid> {
    let id = name.strip_prefix(PREFIX)?;
    let build = Uuid::parse_str(id).ok()?;
    // `parse_str` knows other spellings too, this program does not use them.
    (build.to_string() == id).then_some(build)
}

/// A build is stopped when it leaves less free space on the disk of this Mac, in GB.
const RESERVE_GB: u64 = 15;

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

/// Which runner the owner of this Mac allows for iOS builds. It is stored as
/// `ios_runner` in the daemon's `config.toml`; ADR 0001 explains the two.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RunnerChoice {
    /// Tart if this Mac has it, otherwise no iOS builds.
    #[default]
    Auto,
    /// Straight on this Mac with its own Xcode, without isolation. Never
    /// picked for the owner: he has to choose it (ADR 0001, Addendum 8).
    Native,
    /// Only in a Tart VM. Like `auto`, but a missing Tart is an error.
    Tart,
}

impl std::str::FromStr for RunnerChoice {
    type Err = String;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        match s.trim().to_ascii_lowercase().as_str() {
            "auto" => Ok(Self::Auto),
            "native" => Ok(Self::Native),
            "tart" => Ok(Self::Tart),
            other => Err(format!("{other:?} is not one of auto, native, tart")),
        }
    }
}

/// What this host has for iOS builds.
#[derive(Debug, Clone, Copy)]
struct HostTools {
    /// macOS major version, 0 when this is not a Mac.
    macos_major: u32,
    /// `tart` runs.
    tart: bool,
    /// A local Xcode is selected.
    xcode: bool,
}

impl HostTools {
    /// Look at this host.
    fn detect() -> Self {
        let macos_major = host_macos_major();
        let tart = || std::process::Command::new("tart").arg("--version").output();
        Self {
            macos_major,
            tart: macos_major > 0 && tart().is_ok_and(|o| o.status.success()),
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
            Self::Native if host.xcode => Ok(RunnerKind::Native),
            Self::Native => Err("ios_runner is native but no Xcode is selected (xcode-select -p)"),
            Self::Auto | Self::Tart if host.macos_major < 15 => {
                Err("Tart builds need macOS 15 or newer")
            }
            Self::Auto | Self::Tart if host.tart => Ok(RunnerKind::Tart),
            Self::Auto | Self::Tart => Err("Tart is not installed"),
        }
    }
}

/// What the owner of the Mac set for builds.
#[derive(Debug, Clone)]
pub struct Settings {
    state_dir: PathBuf,
    max_builds: usize,
    keep_images: usize,
    min_free_gb: u64,
    tools: mac::Tools,
    limits: Limits,
}

impl Settings {
    /// `max_builds` is 1 or 2, because Apple allows two macOS VMs on a Mac.
    /// `keep_images` counts the images that this program fetched; there are fewer when
    /// a new one needs the room. No build starts with less than `min_free_gb` of free
    /// space.
    pub fn new(
        state_dir: PathBuf,
        max_builds: usize,
        keep_images: usize,
        min_free_gb: u64,
    ) -> Self {
        Self {
            state_dir,
            max_builds: max_builds.clamp(1, 2),
            keep_images: keep_images.max(1),
            min_free_gb,
            tools: mac::Tools::default(),
            limits: Limits::default(),
        }
    }
}

/// Runs the builds of this Mac.
#[derive(Debug)]
pub struct Runner {
    kind: RunnerKind,
    max_builds: usize,
    limits: Limits,
    df: String,
    /// Where builds take space.
    disk: PathBuf,
    /// See [`RESERVE_GB`].
    reserve_gb: u64,
    tart: Tart,
    native: Native,
}

/// The runner for the owner's choice. An error says why this host takes no iOS
/// builds: then `IOS_BUILD` must not be advertised either.
pub fn runner_for(choice: RunnerChoice, settings: &Settings) -> Result<Runner, String> {
    let host = HostTools::detect();
    let kind = choice.resolve(host).map_err(String::from);
    let kind = kind.and_then(|kind| {
        if kind == RunnerKind::Tart {
            mac::protection(&settings.tools)?;
        }
        Ok(kind)
    });
    match &kind {
        Ok(RunnerKind::Tart) => {}
        Ok(RunnerKind::Native) => tracing::warn!(
            "iOS builds run straight on this Mac without isolation, \
             because its owner set ios_runner = \"native\""
        ),
        Err(why) if host.macos_major == 0 => tracing::debug!(why, "no iOS builds on this host"),
        Err(why) if choice == RunnerChoice::Auto => {
            tracing::info!(why, "no iOS builds on this Mac");
        }
        Err(why) => tracing::error!(why, "no iOS builds on this Mac, its ios_runner cannot work"),
    }
    Ok(Runner::new(kind?, settings))
}

/// Delete what interrupted builds left behind on a Mac that builds no more. A
/// Mac with a [`Runner`] does it in [`build_poller::spawn_build_poller`].
pub async fn sweep(settings: &Settings) {
    let runner = Runner::new(RunnerKind::Tart, settings);
    runner.sweep().await;
}

impl Runner {
    fn new(kind: RunnerKind, settings: &Settings) -> Self {
        Self {
            kind,
            max_builds: settings.max_builds,
            limits: settings.limits,
            df: settings.tools.df.clone(),
            disk: match kind {
                RunnerKind::Tart => settings.tools.tart_home.clone(),
                RunnerKind::Native => settings.state_dir.clone(),
            },
            // Below what a build may start with, whatever the owner has set.
            reserve_gb: RESERVE_GB.min(settings.min_free_gb / 2),
            tart: Tart::new(settings),
            native: Native::new(settings),
        }
    }

    fn poll_interval(&self) -> Duration {
        self.limits.poll
    }

    /// What this Mac can take. An error says why it cannot build now.
    async fn ready(&self) -> Result<Offer, String> {
        match self.kind {
            RunnerKind::Tart => {
                let offer = self.tart.ready().await?;
                self.tart.trouble().map_or(Ok(offer), Err)
            }
            RunnerKind::Native => self.native.ready().await.map(|()| Offer::default()),
        }
    }

    /// Start a VM and delete it again, to see whether that works again.
    async fn trial(&self, image: &str, stop: &Stop) {
        tracing::info!(
            image,
            "a trial start, because the last virtual machine failed"
        );
        let mut vm = Vm::new(Uuid::new_v4());
        let logs = Logs::nowhere();
        let work = async {
            self.tart.ready().await?;
            self.tart.start(image, 0, &mut vm, &logs).await
        };
        tokio::select! {
            biased;
            _ = stop.wait() => {}
            started = work => tracing::info!(error = ?started.err(), "the trial is over"),
        }
        self.tart.remove(vm).await;
    }

    /// Do the steps of a build as long as there is space: the disk of a VM grows while it
    /// is used, and a full disk harms everything on the owner's Mac.
    async fn while_there_is_space(
        &self,
        steps: impl std::future::Future<Output = Result<End, End>>,
    ) -> Result<End, End> {
        let full = async {
            loop {
                tokio::time::sleep(self.limits.space).await;
                match mac::free_gb(&self.df, &self.disk).await {
                    Ok(free) if free < self.reserve_gb => return free,
                    Ok(_) => {}
                    Err(why) => tracing::warn!(why, "cannot see how much space is free"),
                }
            }
        };
        tokio::select! {
            end = steps => end,
            free = full => Err(End::Fault(format!(
                "the disk of this Mac is nearly full: {free} GB free, {} GB have to stay free",
                self.reserve_gb
            ))),
        }
    }

    /// Delete what an earlier run of this program left, of both runners: the
    /// owner may have changed his choice. Only before the first build.
    async fn sweep(&self) {
        // Without Tart there are no VMs. `Tart::ready` tries again.
        if let Err(why) = self.tart.sweep().await {
            tracing::debug!(why, "cannot look for old VMs");
        }
        self.native.sweep().await;
    }

    /// Run one build. When this returns, its VM or folder is gone.
    async fn build(&self, a: &Assignment, attempt: &Attempt, logs: &Logs, stop: &Stop) -> End {
        if let Err(why) = self.ready().await {
            return End::NotBegun(format!("this Mac cannot build: {why}"));
        }
        let image = &a.tart_image;
        match self.kind {
            // No Mac can do it, so it must not go to another one.
            RunnerKind::Tart if !is_image(image) => {
                End::Refused(format!("{image:?} is not the name of an image"))
            }
            RunnerKind::Tart => {
                if let Some(why) = self.tart.trouble_with(image) {
                    let why = format!("this Mac cannot build with {image}: {why}");
                    return End::NotBegun(why);
                }
                let mut vm = Vm::new(a.attempt_id);
                let end = {
                    let work = async {
                        let start = self.tart.start(image, a.cpu, &mut vm, logs);
                        let place = start.await.map_err(End::NotBegun)?;
                        let steps = build::steps(&place, a, attempt, logs);
                        self.while_there_is_space(steps).await
                    };
                    until_stopped(stop, work).await
                };
                self.tart.remove(vm).await;
                end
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
                let end = {
                    let work = async {
                        self.native.create(&dir).map_err(End::NotBegun)?;
                        let steps = build::steps(&place, a, attempt, logs);
                        self.while_there_is_space(steps).await
                    };
                    until_stopped(stop, work).await
                };
                place.end().await;
                self.native.remove(&dir).await;
                end
            }
        }
    }
}

async fn until_stopped(
    stop: &Stop,
    work: impl std::future::Future<Output = Result<End, End>>,
) -> End {
    tokio::select! {
        biased;
        why = stop.wait() => End::Stopped(why),
        end = work => end.unwrap_or_else(|end| end),
    }
}
