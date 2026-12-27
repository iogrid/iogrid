//! The place on Linux: gVisor, which answers the calls of a program itself, so that the kernel of the owner's
//! computer never sees them.
//!
//! The images are fetched here ([`registry`]), and a containerd of our own unpacks them; neither it nor its
//! tool asks anybody on the internet, and nothing here knows the owner's Docker. A run
//! is started by gVisor directly: containerd would write the settings of the customer into its database on
//! the disk. So they are in memory only, below [`Settings::run`].
//!
//! All of this needs root, so it lives in a service of its own (`iogridd place-host`, [`crate::socket`]) and
//! not in the program that talks with the internet.

use std::collections::{HashMap, HashSet, VecDeque};
use std::fs;
use std::future::Future;
use std::io;
use std::os::unix::fs::{DirBuilderExt, MetadataExt, OpenOptionsExt};
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::atomic::{AtomicBool, AtomicU32, AtomicU64, Ordering::Relaxed};
use std::sync::{Arc, Weak};
use std::time::Duration;

use async_trait::async_trait;
use bytes::Bytes;
use iogrid_routing::EgressGuard;
use parking_lot::Mutex;
use serde_json::json;
use tokio::io::{AsyncReadExt, AsyncWriteExt, BufWriter};
use tokio::net::{UnixListener, UnixStream};
use tokio::sync::{watch, MutexGuard, Notify};
use tokio::time::Instant;

use crate::order::{Offer, Order, Processor, RunId};
use crate::place::{Exit, Log, Place, Stream, Trouble};

mod card;
mod coming;
mod command;
mod group;
mod image;
mod registry;

pub use card::Card;
use coming::Coming;
use command::{ask, command, feed, must};
use group::Group;
pub use group::{make_room, own_group};
use registry::{file_of, Broken, Internet, Registry};

/// All space for programs on this computer: images, and what programs write.
const SPACE_MIB: u32 = 60 * 1024;
/// The least memory that a program is taken for.
const LEAST_MEMORY_MIB: u32 = 512;
/// The part of a log that is kept.
const LOG_KEPT: usize = 1 << 20;
/// When somebody else fills the disk during a fetch, the size of the image is looked at again after so much more.
const LOOK_AGAIN_MIB: u32 = 1024;
/// For everything that takes a moment.
const SOON: Duration = Duration::from_secs(60);
/// To fetch and to unpack an image. A computer on a slow line gives up after that.
const FETCH: Duration = Duration::from_secs(3 * 3600);
/// Until an image is late of which nothing has come ([`coming`]).
const PATIENCE: Duration = Duration::from_secs(5 * 60);
/// So often parts of an image may vanish that were there when the others were fetched.
const VANISHED: u32 = 5;
/// Until a run has begun or has failed to.
const BEGIN: Duration = Duration::from_secs(120);
/// To open a way to a port.
const CONNECT: Duration = Duration::from_secs(10);
/// How long images of runs may be mounted. Never the reason for an end.
const LEASE: &str = "87600h";
const NAMESPACE: &str = "iogrid";

/// Where everything is. A test has its own.
#[derive(Debug, Clone)]
pub struct Settings {
    /// gVisor.
    pub runsc: PathBuf,
    /// The tool of containerd.
    pub ctr: PathBuf,
    /// The socket of our containerd.
    pub containerd: PathBuf,
    /// Images, the files of the graphics card's driver, and what programs write.
    pub disk: PathBuf,
    /// In memory: what must never be on a disk.
    pub run: PathBuf,
    /// The group in which those of the runs are.
    pub group: PathBuf,
    /// The top of all groups.
    pub groups: PathBuf,
    /// A network that leads nowhere: only its own loopback.
    pub network: PathBuf,
    /// Tools of the driver of a graphics card, and of the system.
    pub nvidia_smi: PathBuf,
    /// Makes the devices of a card.
    pub nvidia_modprobe: PathBuf,
    /// Knows where the files of the driver are.
    pub ldconfig: PathBuf,
    /// `/dev`
    pub dev: PathBuf,
    /// `/proc`
    pub proc: PathBuf,
    /// `/sys`
    pub sys: PathBuf,
    /// Without so much free space no program is taken at all.
    pub to_begin_mib: u32,
    /// So much stays free for the owner, whatever is ordered.
    pub keep_free_mib: u32,
    /// So long an image may take, and longer the more of it has come.
    pub patience: Duration,
    /// How many files can still be made on a disk, and how many it can have.
    pub files: fn(&Path) -> io::Result<(u64, u64)>,
    /// How many processors the computer has.
    pub cpus: fn() -> usize,
}

impl Settings {
    /// Those of the service: `tools` has gVisor and containerd, `disk` is a folder of root.
    pub fn of_the_service(tools: &Path, disk: &Path, run: &Path, group: PathBuf) -> Self {
        Self {
            runsc: tools.join("runsc"),
            ctr: tools.join("ctr"),
            containerd: run.join("containerd.sock"),
            disk: disk.into(),
            run: run.into(),
            group,
            groups: "/sys/fs/cgroup".into(),
            network: "/run/netns/iogrid-programs".into(),
            nvidia_smi: "nvidia-smi".into(),
            nvidia_modprobe: "nvidia-modprobe".into(),
            ldconfig: "ldconfig".into(),
            dev: "/dev".into(),
            proc: "/proc".into(),
            sys: "/sys".into(),
            to_begin_mib: 25 * 1024,
            keep_free_mib: 10 * 1024,
            patience: PATIENCE,
            files: files_of,
            cpus: || std::thread::available_parallelism().map_or(1, usize::from),
        }
    }
}

/// See the top of this file.
pub struct Gvisor {
    settings: Settings,
    internet: Internet,
    processor: Processor,
    runs: Mutex<HashMap<RunId, Arc<Run>>>,
    /// The images on their way.
    coming: Mutex<HashMap<String, Weak<Coming>>>,
    /// containerd unpacks one image at a time, so that each one knows how much space it takes. While it is on
    /// its way, an image holds nobody else's up.
    unpacking: tokio::sync::Mutex<()>,
    /// One run is taken at a time, so that two that come at once never get the same card or the same space.
    choosing: tokio::sync::Mutex<()>,
    /// The images here, the one that was used last at the end.
    images: Mutex<Vec<String>>,
    /// What lies in our folder on the disk.
    used_mib: AtomicU32,
    /// What images take of that.
    images_mib: AtomicU32,
    /// Cards that could not be emptied. No program gets them before a restart.
    broken: Mutex<HashSet<String>>,
    connections: AtomicU64,
}

/// What a run has, from the moment that its image is fetched.
struct Run {
    cpus: u32,
    memory_mib: u32,
    /// Still to come: its image, and what it writes.
    disk_mib: u32,
    image: String,
    /// The image takes at most so much.
    image_mib: u32,
    /// `None`: it is here.
    coming: Option<Arc<Coming>>,
    /// containerd has it in hand at the moment.
    unpacks: AtomicBool,
    /// Another program gets its place.
    gives_way: Notify,
    /// Its own from now until it is cleaned.
    card: Option<Card>,
    group: Group,
    began: Mutex<Option<Began>>,
}

impl Run {
    /// What it holds is on offer. See [`coming`].
    fn is_late(&self) -> bool {
        self.coming.as_ref().is_some_and(|c| c.late())
    }
}

/// What is left on this computer beside some runs. Less than 0: more is promised than there is.
struct Left {
    cpus: i64,
    memory_mib: i64,
    disk_mib: i64,
}

/// The folder of an image on its way. It goes with the one that fetches it.
struct Folder(PathBuf);

impl Drop for Folder {
    fn drop(&mut self) {
        if let Err(e) = remove_folder(&self.0) {
            tracing::warn!(error = %e, "what has come of an image is not gone");
        }
    }
}

/// What it has in addition once it was started.
#[derive(Clone)]
struct Began {
    log: Arc<Mutex<Tail>>,
    /// `Some` when it is over; an error is one of this computer.
    end: watch::Receiver<Option<Result<Exit, String>>>,
    kill: Arc<Notify>,
    stop_signal: String,
}

/// The end of what a program has written.
#[derive(Default)]
struct Tail {
    bytes: VecDeque<u8>,
    /// So much it was in all.
    all: u64,
}

impl Tail {
    fn add(&mut self, part: &[u8]) {
        self.all += part.len() as u64;
        self.bytes.extend(part);
        let much = self.bytes.len().saturating_sub(LOG_KEPT);
        self.bytes.drain(..much);
    }

    fn from(&self, from: u64) -> Log {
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
fn writes_mib(order: &Order) -> u32 {
    order.image_mib.saturating_add(2048)
}

/// The packed image, the image, and what the program writes (docs/contracts/programs-v1.md, section 3).
fn needs_mib(order: &Order) -> u32 {
    order.image_mib.saturating_mul(3).saturating_add(2048)
}

fn here(e: impl std::fmt::Display) -> Trouble {
    Trouble::Here(e.to_string())
}

fn gave_way() -> Trouble {
    here("its image comes slower than over an ordinary line, and another program needs the place")
}

/// For an offer: what is promised twice is none.
fn some(left: i64) -> u32 {
    u32::try_from(left.max(0)).unwrap_or(u32::MAX)
}

/// The space on the disk of this folder that nobody uses, in MiB.
fn free_mib(folder: &Path) -> io::Result<u32> {
    let disk = rustix::fs::statvfs(folder)?;
    let bytes = disk.f_bavail.saturating_mul(disk.f_frsize);
    Ok(u32::try_from(bytes >> 20).unwrap_or(u32::MAX))
}

fn files_of(folder: &Path) -> io::Result<(u64, u64)> {
    let disk = rustix::fs::statvfs(folder)?;
    Ok((disk.f_favail, disk.f_files))
}

/// Of the files that a disk can have so many stay free: 5 %. Many file systems have a fixed number of them, and an
/// empty one counts as well. One that has no such number says 0.
fn kept_files((_, all): (u64, u64)) -> u64 {
    all / 20
}

/// What a folder takes on the disk, in MiB. Links are not followed and no other disk is counted.
fn size_mib(folder: &Path) -> u32 {
    let Ok(disk) = fs::metadata(folder).map(|m| m.dev()) else {
        return 0;
    };
    let (mut folders, mut blocks) = (vec![folder.to_path_buf()], 0u64);
    while let Some(folder) = folders.pop() {
        for entry in fs::read_dir(&folder).into_iter().flatten().flatten() {
            let Ok(about) = entry.metadata() else {
                continue;
            };
            if about.dev() != disk {
                continue;
            }
            blocks += about.blocks();
            if about.is_dir() {
                folders.push(entry.path());
            }
        }
    }
    u32::try_from(blocks / 2048).unwrap_or(u32::MAX)
}

/// What containerd has on this disk, packed and unpacked. Only a fetch makes it more: what programs write is
/// elsewhere. The other folders there are places where it mounts the same files once more.
fn in_images_mib(disk: &Path) -> u32 {
    let parts = fs::read_dir(disk.join("containerd")).into_iter();
    let of_a_plugin = |name: &str| name.starts_with("io.containerd.");
    parts
        .flatten()
        .flatten()
        .filter(|p| p.file_name().to_str().is_some_and(of_a_plugin))
        .fold(0u32, |all, p| all.saturating_add(size_mib(&p.path())))
}

/// A folder that only root reads.
fn folder(at: &Path) -> io::Result<()> {
    fs::DirBuilder::new().recursive(true).mode(0o700).create(at)
}

fn write_new(at: &Path, text: &str, mode: u32) -> io::Result<()> {
    let mut file = fs::File::options();
    let file = file
        .write(true)
        .create(true)
        .truncate(true)
        .mode(mode)
        .open(at)?;
    io::Write::write_all(&mut &file, text.as_bytes())
}

fn remove_folder(at: &Path) -> io::Result<()> {
    match fs::remove_dir_all(at) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
        done => done,
    }
}

impl Gvisor {
    /// The place, with nothing in it. `home` says which addresses belong to this home. An error is a sentence
    /// for the owner.
    pub fn new(settings: Settings, home: Arc<EgressGuard>) -> Result<Self, String> {
        Self::with(settings, Internet::new(home)?)
    }

    fn with(settings: Settings, internet: Internet) -> Result<Self, String> {
        let processor = Processor::of_this_computer()
            .ok_or("ioGrid has no programs for the processor of this computer.")?;
        // Nobody goes on with what an earlier service has begun to fetch.
        let begun = settings.disk.join("coming");
        remove_folder(&begun).map_err(|e| format!("{}: {e}", begun.display()))?;
        for part in [settings.disk.join("runs"), settings.run.join("runs")] {
            folder(&part).map_err(|e| format!("{}: {e}", part.display()))?;
        }
        let used = size_mib(&settings.disk);
        let in_images = in_images_mib(&settings.disk);
        Ok(Self {
            settings,
            internet,
            processor,
            runs: Mutex::default(),
            coming: Mutex::default(),
            unpacking: tokio::sync::Mutex::default(),
            choosing: tokio::sync::Mutex::default(),
            images: Mutex::default(),
            used_mib: AtomicU32::new(used),
            images_mib: AtomicU32::new(in_images),
            broken: Mutex::default(),
            connections: AtomicU64::new(0),
        })
    }

    /// The graphics cards of this computer, each with the reason if no program can have it.
    pub async fn cards(&self) -> Result<Vec<Card>, String> {
        let mut cards = card::all(&self.settings).await?;
        for card in &mut cards {
            if self.broken.lock().contains(&card.uuid) {
                card.cannot =
                    "The graphics card could not be emptied after a program. Please restart the \
                               computer."
                        .into();
            }
        }
        Ok(cards)
    }

    fn ctr(&self, words: &[&str]) -> tokio::process::Command {
        let mut ctr = command(&self.settings.ctr);
        ctr.arg("--address").arg(&self.settings.containerd);
        ctr.args(["--namespace", NAMESPACE]).args(words);
        ctr
    }

    fn runsc(&self, words: &[&str]) -> tokio::process::Command {
        let mut runsc = command(&self.settings.runsc);
        runsc.arg("--root").arg(self.settings.run.join("runsc"));
        runsc.args(words);
        runsc
    }

    /// In memory.
    fn run_folder(&self, run: &str) -> PathBuf {
        self.settings.run.join("runs").join(run)
    }

    fn disk_folder(&self, run: &str) -> PathBuf {
        self.settings.disk.join("runs").join(run)
    }

    fn run(&self, id: &RunId) -> Result<Arc<Run>, Trouble> {
        self.runs.lock().get(id).cloned().ok_or(Trouble::Gone)
    }

    fn began(&self, id: &RunId) -> Result<Began, Trouble> {
        self.run(id)?.began.lock().clone().ok_or(Trouble::Gone)
    }

    /// Without what is on its way: that is in what its runs were promised.
    async fn measure(&self) {
        let (disk, coming) = (self.settings.disk.clone(), self.folder_for_coming());
        let size = move || {
            let used = size_mib(&disk).saturating_sub(size_mib(&coming));
            (used, in_images_mib(&disk))
        };
        if let Ok((used, in_images)) = tokio::task::spawn_blocking(size).await {
            self.used_mib.store(used, Relaxed);
            self.images_mib.store(in_images, Relaxed);
        }
    }

    /// At least so much comes free as soon as somebody needs it: the images that nobody uses.
    fn unused_mib(&self) -> i64 {
        let runs = self.all_runs();
        let in_use: HashMap<_, _> = runs.iter().map(|r| (&r.image, r.image_mib)).collect();
        let in_use: i64 = in_use.into_values().map(i64::from).sum();
        (i64::from(self.images_mib.load(Relaxed)) - in_use).max(0)
    }

    fn folder_for_coming(&self) -> PathBuf {
        self.settings.disk.join("coming")
    }

    fn files(&self) -> io::Result<(u64, u64)> {
        (self.settings.files)(&self.settings.disk)
    }

    /// The free space, as if nothing were on its way.
    fn free_without_coming_mib(&self) -> io::Result<u32> {
        let free = free_mib(&self.settings.disk)?;
        Ok(free.saturating_add(size_mib(&self.folder_for_coming())))
    }

    /// The runs whose place is not on offer.
    fn held(&self) -> Vec<Arc<Run>> {
        let runs = self.runs.lock();
        runs.values().filter(|r| !r.is_late()).cloned().collect()
    }

    fn all_runs(&self) -> Vec<Arc<Run>> {
        self.runs.lock().values().cloned().collect()
    }

    /// What is left beside these runs. A quarter of the processors and of the memory stays with the owner.
    fn left(&self, runs: &[Arc<Run>]) -> Result<Left, String> {
        let sum = |of: fn(&Run) -> u32| runs.iter().map(|r| i64::from(of(r))).sum::<i64>();
        let cpus = i64::try_from((self.settings.cpus)()).unwrap_or(i64::MAX);
        let cpus = cpus - (cpus / 4).max(1).min(cpus - 1);

        let text = fs::read_to_string(self.settings.proc.join("meminfo"));
        let text = text.map_err(|e| format!("ioGrid cannot read how much memory is free: {e}"))?;
        let mib = |name: &str| {
            let line = text.lines().find_map(|l| l.strip_prefix(name));
            let kib = line.and_then(|l| l.split_whitespace().next()?.parse::<i64>().ok());
            kib.unwrap_or(0) / 1024
        };
        let (all, free) = (mib("MemTotal:"), mib("MemAvailable:"));
        let promised = sum(|r| r.memory_mib);
        let in_use = sum(|r| r.group.memory_mib().min(r.memory_mib));

        let disk = self.free_without_coming_mib();
        let disk = disk.map_err(|e| format!("ioGrid cannot read how much space is free: {e}"))?;
        let disk = i64::from(disk) - i64::from(self.settings.keep_free_mib);
        let of_ours = i64::from(SPACE_MIB) - i64::from(self.used_mib.load(Relaxed));
        Ok(Left {
            cpus: cpus - sum(|r| r.cpus),
            memory_mib: (all - all / 4 - promised).min(free - 1024 - (promised - in_use)),
            disk_mib: disk.min(of_ours) - sum(|r| r.disk_mib),
        })
    }

    /// Makes room for a run that has just been taken: first an image goes that nobody uses, then one that is
    /// late.
    async fn make_room(&self, for_it: &RunId) -> Result<(), Trouble> {
        loop {
            let left = self.left(&self.all_runs()).map_err(here)?;
            let no_space = left.disk_mib < 0;
            if !no_space && left.cpus >= 0 && left.memory_mib >= 0 {
                return Ok(());
            }
            if no_space {
                let _turn = self.turn(for_it, None).await;
                if self.forget_an_image().await {
                    continue;
                }
            }
            if self.one_gives_way(for_it, |_| true) {
                continue;
            }
            return Err(here(if no_space {
                "there is not enough space for this image"
            } else {
                "its processors or its memory are not free any more"
            }));
        }
    }

    /// Ends the fetch of the run that is late for longest. `false`: there is none like that.
    fn one_gives_way(&self, for_it: &RunId, which: impl Fn(&Run) -> bool) -> bool {
        let mut runs = self.runs.lock();
        let late = |(id, run): &(&RunId, &Arc<Run>)| *id != for_it && run.is_late() && which(run);
        let until = |run: &Run| run.coming.as_ref().map(|c| c.until());
        let first = runs.iter().filter(late).min_by_key(|(_, r)| until(r));
        let Some(id) = first.map(|(id, _)| id.clone()) else {
            return false;
        };
        tracing::info!(run = %id, %for_it, "a program whose image is late gives way");
        if let Some(run) = runs.remove(&id) {
            run.gives_way.notify_one();
        }
        true
    }

    /// The turn at containerd. An image is not late because it waits for that, and one that is late does not
    /// keep the others waiting.
    async fn turn(&self, for_it: &RunId, coming: Option<&Coming>) -> MutexGuard<'_, ()> {
        let turn = self.unpacking.lock();
        tokio::pin!(turn);
        loop {
            let a_while = Duration::from_secs(1);
            tokio::select! {
                biased;
                turn = &mut turn => return turn,
                () = tokio::time::sleep(a_while) => {
                    if let Some(coming) = coming {
                        coming.more(a_while);
                    }
                    self.one_gives_way(for_it, |r| r.unpacks.load(Relaxed));
                }
            }
        }
    }

    /// The image of an order, on its way for one run or for several.
    fn coming(&self, image: &str) -> Arc<Coming> {
        let mut coming = self.coming.lock();
        coming.retain(|_, c| c.strong_count() > 0);
        if let Some(there) = coming.get(image).and_then(Weak::upgrade) {
            return there;
        }
        let new = Arc::new(Coming::new(self.settings.patience));
        coming.insert(image.into(), Arc::downgrade(&new));
        new
    }

    /// Removes the image that nobody has used for longest. `false`: there is none. Whoever calls this has the
    /// [`turn`](Self::turn), for an image that is unpacked may count on its parts.
    async fn forget_an_image(&self) -> bool {
        let oldest = {
            let (runs, mut images) = (self.runs.lock(), self.images.lock());
            let in_use = |i: &String| runs.values().any(|r| &r.image == i);
            let free = images.iter().position(|i| !in_use(i));
            free.map(|at| images.remove(at))
        };
        let Some(image) = oldest else { return false };
        let done = must(&mut self.ctr(&["images", "rm", "--sync", &image]), SOON).await;
        if let Err(e) = done {
            let e = crate::worker::without_its_name(&e, &image);
            tracing::warn!(error = %e, "an image could not be removed");
        }
        self.measure().await;
        true
    }

    /// What an interrupted fetch has left. The leases of mounted images have the path of their folder.
    async fn forget_what_was_begun(&self) -> Result<(), String> {
        let all = must(&mut self.ctr(&["leases", "ls", "-q"]), SOON)
            .await?
            .text();
        for lease in all.lines().map(str::trim).filter(|l| !l.is_empty()) {
            if !lease.starts_with('/') {
                must(&mut self.ctr(&["leases", "rm", "--sync", lease]), SOON).await?;
            }
        }
        Ok(())
    }

    /// The parts of all images that are here. An image has some of them in common with others.
    async fn parts_here(&self) -> Result<HashSet<String>, String> {
        let all = must(&mut self.ctr(&["content", "ls", "-q"]), SOON).await?;
        Ok(all.text().lines().map(|l| l.trim().into()).collect())
    }

    async fn in_images_mib(&self) -> u32 {
        let disk = self.settings.disk.clone();
        let size = tokio::task::spawn_blocking(move || in_images_mib(&disk));
        size.await.unwrap_or(0)
    }

    async fn images_here(&self) -> Result<Vec<String>, String> {
        let all = must(&mut self.ctr(&["images", "ls", "-q"]), SOON).await?;
        Ok(all
            .text()
            .lines()
            .map(|l| l.trim().to_string())
            .filter(|l| !l.is_empty())
            .collect())
    }

    /// Gets the image, unless it is there. Meanwhile others get theirs; only what containerd does with them goes
    /// one after the other.
    async fn fetch(&self, order: &Order, coming: &Coming, run: &Run) -> Result<(), Trouble> {
        let there = self.images_here().await.map_err(here)?;
        if there.contains(&order.image) {
            return Ok(());
        }
        let folder = Folder(self.folder_for_coming().join(order.run_id.as_str()));
        self::folder(&folder.0).map_err(here)?;
        let mut registry = Registry::of(&self.internet, &order.image)?;
        let image = registry.look(&order.image, self.processor).await?;
        for _ in 0..VANISHED {
            let parts = self.bring(order, &mut registry, &image, &folder.0, coming);
            self.unless_full(parts).await?;
            let _turn = self.turn(&order.run_id, Some(coming)).await;
            // Another image that had some of them may be gone.
            if !self.missing(&image, &folder.0).await?.is_empty() {
                continue;
            }
            coming.unpacks(order.image_mib);
            run.unpacks.store(true, Relaxed);
            // Of those that were ended in the middle.
            self.forget_what_was_begun().await.map_err(here)?;
            let done = self.unpack(order, &image, &folder.0).await;
            if done.is_err() {
                self.forget_what_was_begun().await.map_err(here)?;
                let mut remove = self.ctr(&["images", "rm", "--sync", &order.image]);
                let _ = ask(&mut remove, SOON).await;
            }
            self.measure().await;
            return done;
        }
        Err(here(
            "parts of this image went again and again with other images",
        ))
    }

    /// Gets the parts that are missing.
    async fn bring(
        &self,
        order: &Order,
        registry: &mut Registry,
        image: &registry::Image,
        folder: &Path,
        coming: &Coming,
    ) -> Result<(), Trouble> {
        let missing = self.missing(image, folder).await?;
        let bytes = missing
            .iter()
            .fold(0u64, |all, p| all.saturating_add(p.size));
        if bytes >> 20 > u64::from(needs_mib(order)) {
            return Err(too_large(order));
        }
        for part in missing {
            let file = tokio::fs::File::create(file_of(folder, part)).await;
            let mut file = BufWriter::with_capacity(1 << 20, file.map_err(here)?);
            let comes = |bytes| coming.bytes(bytes);
            registry.part(part, &mut file, comes).await?;
            file.flush().await.map_err(here)?;
        }
        Ok(())
    }

    /// What neither containerd has of an image nor the folder.
    async fn missing<'a>(
        &self,
        image: &'a registry::Image,
        folder: &Path,
    ) -> Result<Vec<&'a image::Blob>, Trouble> {
        let there = self.parts_here().await.map_err(here)?;
        let is_missing =
            |p: &&image::Blob| !there.contains(&p.digest) && !file_of(folder, p).exists();
        Ok(image.parts.iter().filter(is_missing).collect())
    }

    /// Until somebody else has filled the disk.
    async fn unless_full<T>(
        &self,
        work: impl Future<Output = Result<T, Trouble>>,
    ) -> Result<T, Trouble> {
        let has_space = || {
            free_mib(&self.settings.disk).is_ok_and(|m| m >= self.settings.keep_free_mib / 2)
                && self.files().is_ok_and(|f| f.0 >= kept_files(f))
        };
        let full = async {
            while has_space() {
                tokio::time::sleep(Duration::from_secs(1)).await;
            }
        };
        tokio::select! {
            biased;
            done = work => done,
            () = full => Err(here("the disk of this computer became full")),
        }
    }

    /// Gives containerd the image whose parts are in the folder.
    async fn unpack(
        &self,
        order: &Order,
        image: &registry::Image,
        folder: &Path,
    ) -> Result<(), Trouble> {
        let (need, keep) = (needs_mib(order), self.settings.keep_free_mib);
        // Others may write meanwhile what they were promised.
        let promised = self.all_runs();
        let promised = promised.iter().map(|r| r.disk_mib);
        let mut most = promised.fold(0u32, u32::saturating_add);
        let platform = format!("linux/{}", self.processor.word());
        let before = self.free_without_coming_mib().map_err(here)?;
        let files = self.files().map_err(here)?.0;
        let in_images = self.in_images_mib().await;
        let mut import = self.ctr(&["images", "import", "--local", "--platform", &platform, "-"]);
        let import = feed(&mut import, FETCH, |mut its| async move {
            image.write(folder, &mut its).await
        });
        tokio::pin!(import);
        // An image can be larger than anybody has said, above all unpacked.
        let mut look = tokio::time::interval(Duration::from_secs(1));
        let (written, answer) = loop {
            tokio::select! {
                done = &mut import => break done.map_err(here)?,
                _ = look.tick() => {
                    let now = self.files().map_err(here)?;
                    if now.0 < kept_files(now) {
                        // They are as many on every other computer.
                        return Err(if files.saturating_sub(now.0) > kept_files(now) {
                            Trouble::Image("it has too many files".into())
                        } else {
                            here("the disk of this computer became full")
                        });
                    }
                    let free = free_mib(&self.settings.disk).map_err(here)?;
                    let now = self.free_without_coming_mib().map_err(here)?;
                    let gone = before.saturating_sub(now);
                    if gone <= most && free >= keep / 2 {
                        continue;
                    }
                    let its = self.in_images_mib().await.saturating_sub(in_images);
                    // A file with two names counts twice there. It is as large on every other computer.
                    if its.min(gone) > need {
                        return Err(too_large(order));
                    }
                    // Something else has filled the disk, so the image is not blamed.
                    if free < keep / 2 {
                        return Err(here("the disk of this computer became full"));
                    }
                    most = gone.saturating_add(LOOK_AGAIN_MIB);
                }
            }
        };
        if let Err(Broken::Trouble(why)) = written {
            return Err(why);
        }
        if answer.code == 0 {
            return Ok(());
        }
        Err(if is_of_the_image(&answer.err) {
            Trouble::Image(answer.err)
        } else {
            here(answer.err)
        })
    }

    async fn config(&self, image: &str) -> Result<image::Config, Trouble> {
        let mut digest = image::digest(image)?.to_string();
        // An index, a manifest, and what it says. An index in an index is allowed, and nobody does it.
        for _ in 0..4 {
            let mut get = self.ctr(&["content", "get", &digest]);
            let text = must(&mut get, SOON).await.map_err(here)?.out;
            match image::Manifest::read(&text)?.next(self.processor)? {
                image::Next::Manifest(next) => digest = next,
                image::Next::Config(config) => {
                    let mut get = self.ctr(&["content", "get", &config]);
                    let config =
                        image::Config::read(&must(&mut get, SOON).await.map_err(here)?.out)?;
                    config.fits(self.processor)?;
                    return Ok(config);
                }
            }
        }
        Err(Trouble::Image("its manifest leads nowhere".into()))
    }

    fn is_mounted(&self, at: &Path) -> bool {
        let mounts = fs::read_to_string(self.settings.proc.join("self/mountinfo"));
        let at = at.display().to_string();
        let mounts = mounts.unwrap_or_default();
        mounts
            .lines()
            .any(|l| l.split(' ').nth(4) == Some(at.as_str()))
    }

    /// A card that nobody uses and that has enough memory; the smallest one of these. If there is none, one of
    /// a run whose image is late.
    async fn free_card(&self, order: &Order) -> Result<Card, Trouble> {
        let (taken, held) = (cards_of(&self.all_runs()), cards_of(&self.held()));
        let cards = self.cards().await.map_err(here)?.into_iter();
        let fits = |c: &Card| c.offers() >= order.card_memory_mib && !held.contains(&c.uuid);
        cards
            .filter(fits)
            .min_by_key(|c| (taken.contains(&c.uuid), c.memory_mib))
            .ok_or_else(|| here("the graphics card is not free"))
    }

    /// What gVisor reads. It has the settings of the customer in it, so it is in memory only.
    async fn write_the_spec(
        &self,
        order: &Order,
        run: &Run,
        config: &image::Config,
        card: Option<&Card>,
    ) -> Result<(), Trouble> {
        let (memory, disk) = (
            self.run_folder(order.run_id.as_str()),
            self.disk_folder(order.run_id.as_str()),
        );
        let root = disk.join("image");
        let text = |name: &str, text: &str| {
            let at = memory.join(name);
            write_new(&at, text, 0o644).map_err(here)?;
            Ok::<_, Trouble>(at)
        };
        let hosts = text("hosts", "127.0.0.1 localhost program\n::1 localhost\n")?;
        let bind = |from: &Path, to: &str, how: &[&str]| {
            let options: Vec<&str> = ["rbind", "nosuid", "nodev"]
                .iter()
                .chain(how)
                .copied()
                .collect();
            json!({"destination": to, "type": "bind", "source": from, "options": options})
        };
        let shared = u64::from(order.memory_mib) / 2;
        let mut mounts = vec![
            json!({"destination": "/proc", "type": "proc", "source": "proc"}),
            json!({"destination": "/dev", "type": "tmpfs", "source": "tmpfs",
                "options": ["nosuid", "strictatime", "mode=755", "size=65536k"]}),
            json!({"destination": "/dev/pts", "type": "devpts", "source": "devpts",
                "options": ["nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"]}),
            // Models hand their data from one process to the other here.
            json!({"destination": "/dev/shm", "type": "tmpfs", "source": "shm",
                "options": ["nosuid", "nodev", "mode=1777", format!("size={shared}m")]}),
            json!({"destination": "/sys", "type": "sysfs", "source": "sysfs",
                "options": ["nosuid", "noexec", "nodev", "ro"]}),
            bind(&hosts, "/etc/hosts", &["ro"]),
        ];
        // gVisor would put a /tmp that is empty into the memory of the program.
        if image::is_empty_in(&root, "tmp") {
            let tmp = disk.join("tmp");
            fs::create_dir_all(&tmp).map_err(here)?;
            fs::set_permissions(&tmp, std::os::unix::fs::PermissionsExt::from_mode(0o1777))
                .map_err(here)?;
            mounts.push(bind(&tmp, "/tmp", &["rw"]));
        }
        let (mut devices, mut more) = (Vec::new(), Vec::new());
        if let Some(card) = card {
            let files = card::libraries(&self.settings, &card.driver)
                .await
                .map_err(here)?;
            mounts.push(bind(&files, card::LIBRARIES, &["ro"]));
            for d in card::devices(&self.settings, card).await.map_err(here)? {
                devices.push(
                    json!({"path": d.path, "type": "c", "major": d.major, "minor": d.minor,
                    "fileMode": 0o666, "uid": 0, "gid": 0}),
                );
            }
            more = vec![
                ("LD_LIBRARY_PATH", card::LIBRARIES.to_string()),
                ("NVIDIA_VISIBLE_DEVICES", card.uuid.clone()),
                // gVisor refuses more than it passes on, whatever the image says.
                ("NVIDIA_DRIVER_CAPABILITIES", "compute,utility".into()),
            ];
        }
        let mut process = config.process(order, &root, &more)?;
        if card.is_some() {
            process
                .env
                .retain(|e| !e.starts_with("NVIDIA_DRIVER_CAPABILITIES="));
            process
                .env
                .push("NVIDIA_DRIVER_CAPABILITIES=compute,utility".into());
        }
        // Rights inside of gVisor only: what an image needs that begins as root and goes on as another user.
        let rights = [
            "CAP_CHOWN",
            "CAP_DAC_OVERRIDE",
            "CAP_FOWNER",
            "CAP_FSETID",
            "CAP_KILL",
            "CAP_NET_BIND_SERVICE",
            "CAP_SETGID",
            "CAP_SETPCAP",
            "CAP_SETUID",
            "CAP_SYS_CHROOT",
        ];
        let spec = json!({
            "ociVersion": "1.1.0",
            "hostname": "program",
            "process": {
                "terminal": false,
                "user": {"uid": process.uid, "gid": process.gid, "additionalGids": process.groups},
                "args": process.args,
                "env": process.env,
                "cwd": process.cwd,
                "noNewPrivileges": true,
                "capabilities": {"bounding": rights, "effective": rights, "permitted": rights},
                "rlimits": [{"type": "RLIMIT_NOFILE", "hard": 65536, "soft": 65536}],
            },
            "root": {"path": root, "readonly": false},
            "mounts": mounts,
            "linux": {
                "cgroupsPath": run.group.name(&self.settings.groups),
                "devices": devices,
                "namespaces": [
                    {"type": "pid"}, {"type": "ipc"}, {"type": "uts"}, {"type": "mount"},
                    {"type": "network", "path": self.settings.network},
                ],
            },
        });
        write_new(&memory.join("config.json"), &spec.to_string(), 0o600).map_err(here)
    }

    /// Starts gVisor and does not wait for anything.
    fn begin(&self, order: &Order, config: &image::Config) -> io::Result<Began> {
        let id = order.run_id.as_str();
        let (memory, disk) = (self.run_folder(id), self.disk_folder(id));
        let writes = disk.join("writes");
        folder(&writes)?;
        // Half for /tmp and half for the rest: each has its own limit.
        let each = u64::from(writes_mib(order)) << 19;
        let overlay = format!("all:dir={},size={each}", writes.display());
        let (from_it, out) = io::pipe()?;
        let mut run = self.runsc(&[
            "--log-format=json",
            "--network=sandbox",
            "--platform=systrap",
            // Files are opened by a second process of gVisor, so the first one needs no rights at all.
            "--directfs=false",
            "--host-uds=none",
            "--overlay2",
            &overlay,
        ]);
        run.arg("--log").arg(memory.join("log"));
        run.arg("run").arg("--bundle").arg(&memory).arg(id);
        run.stdout(Stdio::from(out.try_clone()?))
            .stderr(Stdio::from(out));
        let mut child = run.spawn()?;
        drop(run); // It has our end of the pipe, which would keep it open.

        let mut from_it = tokio::net::unix::pipe::Receiver::from_owned_fd(from_it.into())?;
        let log = Arc::<Mutex<Tail>>::default();
        let (tail, kill) = (Arc::clone(&log), Arc::<Notify>::default());
        let killed = Arc::clone(&kill);
        let (tell, end) = watch::channel(None);
        let group = Group::of(&self.settings.group, id);
        tokio::spawn(async move {
            let read = async move {
                let mut part = vec![0; 16 << 10];
                while let Ok(n @ 1..) = from_it.read(&mut part).await {
                    tail.lock().add(&part[..n]);
                }
            };
            let read = tokio::spawn(read);
            let status = tokio::select! {
                status = child.wait() => status,
                () = killed.notified() => {
                    let _ = child.start_kill();
                    child.wait().await
                }
            };
            // What was written last; something that keeps the pipe open does not hold this up.
            let _ = tokio::time::timeout(Duration::from_secs(2), read).await;
            let words = failure(&memory.join("log"));
            let more_memory = group.wanted_more_memory();
            let code = status.ok().and_then(|s| s.code()).unwrap_or(137);
            tell.send_replace(Some(match words {
                // gVisor ends with 1 or 128 when it cannot do it, and so may a program. Only then it has a log.
                Some(words) if !more_memory => Err(words),
                _ => Ok(Exit {
                    code,
                    memory: more_memory,
                }),
            }));
        });
        Ok(Began {
            log,
            end,
            kill,
            stop_signal: config.stop_signal(),
        })
    }

    /// Waits until the program runs, or has run and is over already.
    async fn has_begun(&self, run: &RunId, began: &Began) -> Result<(), Trouble> {
        let until = Instant::now() + BEGIN;
        loop {
            if let Some(end) = began.end.borrow().clone() {
                return match end {
                    Ok(_) => Ok(()),
                    Err(words) if is_of_the_command(&words) => Err(Trouble::Start(words)),
                    Err(words) => Err(here(words)),
                };
            }
            let mut state = self.runsc(&["state", run.as_str()]);
            let state = ask(&mut state, SOON).await.map_err(here)?;
            let says: serde_json::Value = serde_json::from_slice(&state.out).unwrap_or_default();
            if state.code == 0 && says["status"] == "running" {
                return Ok(());
            }
            if Instant::now() > until {
                return Err(here("gVisor has not started the program in time"));
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
    }

    async fn signal(&self, run: &RunId, signal: &str) {
        let mut kill = self.runsc(&["kill", run.as_str(), signal]);
        if let Err(e) = must(&mut kill, SOON).await {
            // It may have ended a moment before.
            tracing::debug!(%run, error = %e, "gVisor did not pass a signal on");
        }
    }

    /// Ends what is left of a run, by the kernel.
    async fn end(&self, group: &Group, began: Option<&Began>) -> Result<(), Trouble> {
        group.kill().map_err(here)?;
        if let Some(began) = began {
            let mut end = began.end.clone();
            let over = tokio::time::timeout(Duration::from_secs(10), end.wait_for(Option::is_some));
            if over.await.is_err() {
                began.kill.notify_one();
            }
        }
        Ok(())
    }

    /// Whether the card of a run is empty again; if not even a new start of it helps, nobody gets it any more.
    async fn empty_the_card(&self, card: &Card) {
        for _ in 0..10 {
            if card::is_empty(&self.settings, card).await == Ok(true) {
                return;
            }
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
        let done = card::reset(&self.settings, card).await;
        if done.is_err() || card::is_empty(&self.settings, card).await != Ok(true) {
            tracing::error!(
                ?done,
                "a graphics card could not be emptied, no program gets it any more"
            );
            self.broken.lock().insert(card.uuid.clone());
        }
    }
}

fn cards_of(runs: &[Arc<Run>]) -> HashSet<String> {
    let cards = runs.iter().filter_map(|r| r.card.as_ref());
    cards.map(|c| c.uuid.clone()).collect()
}

fn too_large(order: &Order) -> Trouble {
    let need = needs_mib(order);
    Trouble::Image(format!(
        "unpacked it needs more than {need} MB, which is the most for an image of its size"
    ))
}

/// Whether another computer could not unpack it either. Its bytes are the right ones, so that is only what is
/// wrong inside of them. A disk that is full or broken says "failed to extract layer" as well; what is not known
/// is not blamed on the image, for then another computer tries it.
fn is_of_the_image(words: &str) -> bool {
    let words = words.to_ascii_lowercase();
    let has = |all: &[&str]| all.iter().any(|w| words.contains(w));
    let of_the_disk = [
        "no space left",
        "input/output error",
        "quota exceeded",
        "read-only file system",
        "structure needs cleaning",
    ];
    let of_the_image = [
        "no match for platform",
        "unexpected media type",
        "no processor for media-type",
        "wrong diff id",
        "mismatched image rootfs",
        "number of layers and diffids",
        "archive/tar: ",
        "gzip: invalid",
        "flate: corrupt",
        "magic number mismatch",
    ];
    !has(&of_the_disk) && has(&of_the_image)
}

/// Whether the command of the image is at fault.
fn is_of_the_command(words: &str) -> bool {
    let words = words.to_ascii_lowercase();
    // Everything before that is done by this computer.
    words.contains("starting root container")
        && [
            "no such file or directory",
            "$path",
            "executable",
            "permission denied",
            "exec format error",
            "failed to load",
            "is a directory",
            "not a directory",
        ]
        .iter()
        .any(|w| words.contains(w))
}

/// Why gVisor could not do it: the last error in its log.
fn failure(log: &Path) -> Option<String> {
    let text = fs::read_to_string(log).ok()?;
    let errors = text
        .lines()
        .filter_map(|l| serde_json::from_str::<serde_json::Value>(l).ok());
    let error = errors.rev().find(|l| l["level"] == "error")?;
    let words: String = error["msg"].as_str()?.chars().take(400).collect();
    Some(words)
}

#[async_trait]
impl Place for Gvisor {
    fn name(&self) -> &'static str {
        "gvisor"
    }

    async fn offer(&self) -> Result<Offer, String> {
        if UnixStream::connect(&self.settings.containerd)
            .await
            .is_err()
        {
            return Err(
                "The part of ioGrid that fetches programs does not run. It starts again by itself."
                    .into(),
            );
        }
        let trouble = |e| format!("ioGrid cannot read how much space is free: {e}");
        let files = self.files().map_err(trouble)?;
        if files.0 < kept_files(files) {
            // With each question an image goes that nobody uses, until there are enough.
            if let Ok(_turn) = self.unpacking.try_lock() {
                self.forget_an_image().await;
            }
            return Err("Hardly any new file fits on the disk of this computer.".into());
        }
        let free = free_mib(&self.settings.disk).map_err(trouble)?;
        let least = self.settings.to_begin_mib;
        if free.saturating_add(self.used_mib.load(Relaxed)) < least {
            return Err(format!(
                "Programs need {} GB of free disk space, and this computer has {} GB.",
                least / 1024,
                free / 1024
            ));
        }
        let held = self.held();
        let left = self.left(&held)?;
        let memory_mib = some(left.memory_mib);
        if memory_mib < LEAST_MEMORY_MIB && held.is_empty() {
            return Err("Too little memory is free on this computer for a program.".into());
        }
        let held = cards_of(&held);
        let card = match self.cards().await {
            Ok(cards) => cards
                .iter()
                .filter(|c| !held.contains(&c.uuid))
                .map(Card::offers)
                .max(),
            Err(e) => {
                tracing::warn!(error = %e, "no graphics card is offered");
                None
            }
        };
        Ok(Offer {
            processor: self.processor,
            cpus: some(left.cpus),
            memory_mib,
            card_memory_mib: card.unwrap_or(0),
            disk_mib: some(left.disk_mib + self.unused_mib()),
            // Not before it is shown on a real computer that a program reaches neither it nor its home.
            internet: false,
            ai: Vec::new(),
        })
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        if order.processor != self.processor {
            return Err(here("it has other processors"));
        }
        if order.internet {
            return Err(here("programs have no internet here"));
        }
        image::digest(&order.image)?;
        let id = &order.run_id;
        let new = |disk_mib, card, coming| {
            Arc::new(Run {
                cpus: order.cpus,
                memory_mib: order.memory_mib,
                disk_mib,
                image: order.image.clone(),
                image_mib: needs_mib(order),
                coming,
                unpacks: AtomicBool::new(false),
                gives_way: Notify::new(),
                card,
                group: Group::of(&self.settings.group, id.as_str()),
                began: Mutex::new(None),
            })
        };
        let coming = self.coming(&order.image);
        let run = {
            let _one = self.choosing.lock().await;
            let card = match order.card_memory_mib {
                0 => None,
                _ => Some(self.free_card(order).await?),
            };
            if let Some(card) = &card {
                let has_it = |r: &Run| r.card.as_ref().is_some_and(|c| c.uuid == card.uuid);
                while self.one_gives_way(id, has_it) {}
            }
            let run = {
                let mut runs = self.runs.lock();
                let is_here = self.images.lock().contains(&order.image);
                let most = if is_here { writes_mib } else { needs_mib };
                let run = new(most(order), card, Some(Arc::clone(&coming)));
                runs.insert(id.clone(), Arc::clone(&run));
                run
            };
            self.make_room(id).await?;
            run
        };
        let fetched = async {
            let _one = coming.one.lock().await;
            self.fetch(order, &coming, &run).await?;
            {
                let mut images = self.images.lock();
                images.retain(|i| i != &order.image);
                images.push(order.image.clone());
            }
            self.config(&order.image).await
        };
        tokio::select! {
            biased;
            () = run.gives_way.notified() => return Err(gave_way()),
            done = tokio::time::timeout(FETCH, fetched) => {
                done.map_err(|_| here("its image has not come within three hours"))??
            }
        };
        // The image is there now, and is counted there.
        let mut runs = self.runs.lock();
        let now = runs.get_mut(id).ok_or_else(gave_way)?;
        *now = new(writes_mib(order), now.card.clone(), None);
        Ok(())
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        let id = &order.run_id;
        let run = self.run(id)?;
        let config = self.config(&order.image).await?;
        let (memory, disk) = (self.run_folder(id.as_str()), self.disk_folder(id.as_str()));
        folder(&memory).map_err(here)?;
        let root = disk.join("image");
        folder(&root).map_err(here)?;
        let (platform, at) = (
            format!("linux/{}", self.processor.word()),
            root.display().to_string(),
        );
        let mount = [
            "images",
            "mount",
            // gVisor makes the places for its mounts in it, for example /etc/hosts, which many small images do not
            // have. What the program writes does not go there.
            "--rw",
            "--expiration",
            LEASE,
            "--platform",
            &platform,
            &order.image,
            &at,
        ];
        must(&mut self.ctr(&mount), SOON).await.map_err(here)?;

        self.write_the_spec(order, &run, &config, run.card.as_ref())
            .await?;
        run.group.make(order).map_err(here)?;
        let began = self.begin(order, &config).map_err(here)?;
        *run.began.lock() = Some(began.clone());
        self.has_begun(id, &began).await
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let began = self.began(run)?;
        if began.end.borrow().is_some() {
            return Err(Trouble::Gone);
        }
        let number = self.connections.fetch_add(1, Relaxed);
        let socket = self.run_folder(run.as_str()).join(format!("c{number}"));
        let listener = UnixListener::bind(&socket).map_err(here)?;
        let at = socket.display().to_string();
        // gVisor connects to the socket, passes it in, and copies between it and the port.
        let mut forward = self.runsc(&[
            "port-forward",
            "--stream",
            &at,
            run.as_str(),
            &port.to_string(),
        ]);
        let done = async {
            must(&mut forward, CONNECT).await?;
            let way = tokio::time::timeout(CONNECT, listener.accept()).await;
            way.map_err(|e| e.to_string())?.map_err(|e| e.to_string())
        };
        let done = done.await;
        let _ = fs::remove_file(&socket);
        match done {
            Ok((way, _)) => Ok(Box::new(way)),
            Err(_) if began.end.borrow().is_some() => Err(Trouble::Gone),
            Err(e) => Err(here(e)),
        }
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        let mut end = self.began(run)?.end;
        let end = end
            .wait_for(Option::is_some)
            .await
            .map_err(|_| Trouble::Gone)?
            .clone();
        end.ok_or(Trouble::Gone)?.map_err(here)
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        let log = self.began(run)?.log;
        let part = log.lock().from(from);
        Ok(part)
    }

    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble> {
        let Ok(began) = self.began(run) else {
            return Ok(());
        };
        let mut end = began.end.clone();
        if end.borrow().is_some() {
            return Ok(());
        }
        self.signal(run, &began.stop_signal).await;
        if tokio::time::timeout(grace, end.wait_for(Option::is_some))
            .await
            .is_ok()
        {
            return Ok(());
        }
        self.signal(run, "SIGKILL").await;
        let group = Group::of(&self.settings.group, run.as_str());
        if tokio::time::timeout(Duration::from_secs(3), end.wait_for(Option::is_some))
            .await
            .is_err()
        {
            self.end(&group, Some(&began)).await?;
        }
        Ok(())
    }

    async fn clean(&self, run: &RunId) -> Result<(), Trouble> {
        let id = run.as_str();
        let known = self.run(run).ok();
        let began = known.as_ref().and_then(|r| r.began.lock().clone());
        let group = Group::of(&self.settings.group, id);
        self.end(&group, began.as_ref()).await?;
        if self.settings.run.join("runsc").exists() {
            // It says that there is none if it is gone already.
            let _ = ask(&mut self.runsc(&["delete", "--force", id]), SOON).await;
        }
        group
            .remove()
            .await
            .map_err(|e| here(format!("the group of a run: {e}")))?;

        let (memory, disk) = (self.run_folder(id), self.disk_folder(id));
        let root = disk.join("image");
        let at = root.display().to_string();
        if self.is_mounted(&root) {
            // Without --rm: that gives the lease back at once, and containerd forgets the mount some time later.
            must(&mut self.ctr(&["images", "unmount", &at]), SOON)
                .await
                .map_err(here)?;
        }
        if self.is_mounted(&root) {
            return Err(here("the image of a run is still in use"));
        }
        if disk.exists() {
            // They are not there if the image was never mounted. With the lease goes all that hangs on it, and
            // --sync waits for that.
            let _ = ask(&mut self.ctr(&["snapshots", "rm", &at]), SOON).await;
            let _ = ask(&mut self.ctr(&["leases", "rm", "--sync", &at]), SOON).await;
        }
        let folders = tokio::task::spawn_blocking(move || {
            remove_folder(&memory)?;
            remove_folder(&disk)
        });
        folders.await.map_err(here)?.map_err(here)?;

        if let (Some(_), Some(card)) = (began, known.and_then(|r| r.card.clone())) {
            // It stays with this run until it is empty.
            self.empty_the_card(&card).await;
        }
        if self.runs.lock().remove(run).is_some() {
            self.measure().await;
        }
        Ok(())
    }

    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        let mut names = group::names(&self.settings.group);
        for part in [&self.settings.disk, &self.settings.run] {
            for entry in fs::read_dir(part.join("runs")).map_err(here)?.flatten() {
                names.extend(entry.file_name().into_string());
            }
        }
        names.extend(self.runs.lock().keys().map(|r| r.as_str().to_string()));
        names.sort();
        names.dedup();
        // What was fetched before stays, and is the first to go. Without containerd there is nothing to clean.
        if self.images.lock().is_empty() {
            let there = self.images_here().await.map_err(here)?;
            *self.images.lock() = there;
        }
        Ok(names
            .into_iter()
            .filter_map(|n| RunId::try_from(n).ok())
            .collect())
    }
}

#[cfg(test)]
mod tests;
