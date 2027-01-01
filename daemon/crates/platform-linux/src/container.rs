//! ioGrid in a container (docs/adr/0034): the one right that the VPN needs, what is missing for it, and the job that
//! brings new versions.
//!
//! Nobody in a container is root, and its root cannot be written. So the first process does that job. It is the
//! program of the image, which nobody in there can change, and a newer one lies in the volume with its list and its
//! signature. Both are looked at before every start. The way through the job is [`System::run`], as everywhere.

use std::ffi::OsString;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::atomic::{AtomicI32, Ordering::SeqCst};
use std::sync::{Mutex, PoisonError};
use std::time::{Duration, Instant, SystemTime};

use iogrid_update::ours::{program_in, takes_updates, Ours};
use iogrid_update::tools::{files_in, own_folder, remove, rename, wish_in, write_whole};
use iogrid_update::{room, No, Not, Patience, Program, System, Version, Wish, PATIENCE, WISH};
use rustix::process::{kill_process, waitpid, Pid, Signal, WaitOptions};
use rustix::thread::{
    capabilities, configure_capability_in_ambient_set, set_capabilities, set_no_new_privs,
    CapabilitySet,
};

use crate::answer::{ask, SOCKET};

/// In the environment of every program of our image.
pub const CONTAINER: &str = "IOGRID_CONTAINER";
/// What the first process says to the program that it starts. The one of an old image starts newer programs, so this
/// name and the files below stay.
pub const KEEPER: &str = "IOGRID_KEEPER";

/// The folder of the job, in the state folder.
const FOLDER: &str = "update";
/// The version that should run, if it is not the one of the image.
const NOW: &str = "now";
/// The version that runs now has proved itself in here. What is fetched lies beside this folder.
const KEPT: &str = "kept";
/// The tools of the image.
const PATH: &str = "/usr/sbin:/usr/bin:/sbin:/bin";
/// In MB: a new program, and something for the settings.
const ROOM: u64 = 200;
/// What is left to do is done after so long, as systemd does it elsewhere.
const EVERY: Duration = Duration::from_secs(10 * 60);
/// Between two looks whether iogridd wants something.
const LOOK: Duration = Duration::from_secs(2);

/// Whether this program runs in our image.
pub fn is_here() -> bool {
    std::env::var_os(CONTAINER).is_some()
}

/// Where the program reads how far a new version is, if it is kept by the first process of a container.
pub fn said_file(state: &Path) -> Option<PathBuf> {
    let kept = is_here() && std::env::var_os(KEEPER).is_some();
    (kept && takes_updates()).then(|| state.join(FOLDER).join("update.json"))
}

/// Take the right to set up the network of the container, if it was given to the file of this program, and let the
/// tools have it that this program starts. After that nothing here gets more, whatever file it starts.
///
/// Before there is a second thread: each thread has its own rights.
pub fn take_rights() -> io::Result<()> {
    let it = CapabilitySet::NET_ADMIN;
    let mut mine = capabilities(None)?;
    if mine.permitted.contains(it) {
        mine.effective |= it;
        mine.inheritable |= it;
        set_capabilities(None, mine)?;
        configure_capability_in_ambient_set(it, true)?;
    }
    Ok(set_no_new_privs(true)?)
}

/// What the command that made this container has to name for the VPN, and did not. `None`: everything is there.
pub fn the_vpn_misses() -> Option<String> {
    let mut open = fs::OpenOptions::new();
    let tunnel = open.read(true).write(true).open("/dev/net/tun");
    let right = capabilities(None).is_ok_and(|it| it.effective.contains(CapabilitySet::NET_ADMIN));
    let forward = fs::read_to_string("/proc/sys/net/ipv4/ip_forward");
    let forward = forward.is_ok_and(|it| it.trim() == "1");
    missing(right, tunnel.is_ok(), forward)
}

fn missing(right: bool, tunnel: bool, forward: bool) -> Option<String> {
    let all = [
        (right, "--cap-add NET_ADMIN"),
        (tunnel, "--device /dev/net/tun"),
        (forward, "--sysctl net.ipv4.ip_forward=1"),
    ];
    let missing: Vec<&str> = all
        .iter()
        .filter(|(there, _)| !there)
        .map(|it| it.1)
        .collect();
    (!missing.is_empty()).then(|| missing.join(" "))
}

/// The interface by which this container reaches the internet. Docker calls it `eth0`, Podman as on the computer.
pub fn way_out() -> Option<String> {
    way_out_in(&fs::read_to_string("/proc/net/route").ok()?)
}

fn way_out_in(routes: &str) -> Option<String> {
    let all = routes.lines().skip(1).filter_map(|line| {
        let parts: Vec<&str> = line.split_whitespace().collect();
        let (to, mask) = (parts.get(1)?, parts.get(7)?);
        let metric: u32 = parts.get(6)?.parse().ok()?;
        (*to == "00000000" && *mask == "00000000").then(|| (metric, parts[0].to_string()))
    });
    all.min().map(|(_, name)| name)
}

/// Whether this folder is a volume or a folder of the computer, and not one of the container, which goes with it.
pub fn has_a_volume(folder: &Path) -> bool {
    let mounts = fs::read_to_string("/proc/self/mountinfo").unwrap_or_default();
    is_mounted(&mounts, folder)
}

fn is_mounted(mounts: &str, folder: &Path) -> bool {
    let mut places = mounts.lines().filter_map(|line| line.split(' ').nth(4));
    places.any(|it| Path::new(it) == folder)
}

/// Say to a program that it should end.
pub fn ask_to_end(process: u32) {
    if let Some(process) = process.try_into().ok().and_then(Pid::from_raw) {
        let _ = kill_process(process, Signal::TERM);
    }
}

/// The graphics cards of NVIDIA that were given to this container, by their names.
pub fn cards() -> Vec<String> {
    cards_in(Path::new("/"))
}

/// Its driver says which cards the computer has. The container may use those whose device it has too.
fn cards_in(root: &Path) -> Vec<String> {
    let mut all: Vec<(u32, String)> = files_in(&root.join("proc/driver/nvidia/gpus"))
        .iter()
        .filter_map(|card| {
            let text = fs::read_to_string(card.join("information")).ok()?;
            let word = |name: &str| {
                let mut lines = text.lines().filter_map(|line| line.split_once(':'));
                lines.find(|it| it.0.trim() == name).map(|it| it.1.trim())
            };
            let number: u32 = word("Device Minor")?.parse().ok()?;
            let device = root.join(format!("dev/nvidia{number}"));
            device
                .exists()
                .then(|| (number, word("Model").unwrap_or("NVIDIA").to_string()))
        })
        .collect();
    all.sort();
    all.into_iter().map(|it| it.1).collect()
}

/// A program, and which version it is.
type Which = (Version, PathBuf);

/// The job in a container.
pub struct Host {
    /// The state folder of iogridd. The folder of the job is in it.
    state: PathBuf,
    /// The program of the image.
    image: Which,
    /// The one that was started last.
    runs: Mutex<Which>,
    /// Its process.
    process: AtomicI32,
    /// Ends it. Whoever keeps it starts the one that [`Host::program_to_start`] says then.
    renew: Box<dyn Fn() + Send + Sync>,
    path: OsString,
    ours: Ours,
    patience: Patience,
    ask: fn(&Path, &Path) -> Option<String>,
}

impl Host {
    /// For the first process, which is the program of the image. `renew` ends the program that runs now.
    pub fn new(state: &Path, renew: impl Fn() + Send + Sync + 'static) -> io::Result<Self> {
        let image = (Version::own(), std::env::current_exe()?);
        let host = Self {
            state: state.to_path_buf(),
            runs: Mutex::new(image.clone()),
            image,
            process: AtomicI32::new(0),
            renew: Box::new(renew),
            path: PATH.into(),
            ours: Ours::of_this_build(),
            patience: PATIENCE,
            ask,
        };
        host.begin()?;
        Ok(host)
    }

    fn begin(&self) -> io::Result<()> {
        own_folder(&self.file(""))?;
        // With a newer image all of this is over.
        if self.version_in(NOW).is_some_and(|it| it <= self.image.0) {
            for name in ["journal", "old", KEPT, NOW] {
                remove(&self.file(name))?;
            }
        }
        // A start tries at once.
        remove(&self.tries_file())
    }

    /// Nothing of the environment gets in.
    fn tool(&self, name: impl AsRef<std::ffi::OsStr>) -> Command {
        let mut tool = Command::new(name);
        tool.env_clear().env("PATH", &self.path);
        tool.current_dir("/").stdin(Stdio::null());
        tool
    }

    fn running(&self) -> Which {
        let it = self.runs.lock();
        it.unwrap_or_else(PoisonError::into_inner).clone()
    }

    fn set_running(&self, it: &Which) {
        let mut runs = self.runs.lock().unwrap_or_else(PoisonError::into_inner);
        runs.clone_from(it);
    }

    fn version_in(&self, name: &str) -> Option<Version> {
        let text = fs::read_to_string(self.file(name)).ok()?;
        text.trim().parse().ok()
    }

    /// This version in the volume, if it is ours and whole.
    fn in_the_volume(&self, version: Version) -> Result<PathBuf, No> {
        let kept = self.file(KEPT);
        let of_it = if kept.join(version.to_string()).is_dir() {
            kept
        } else {
            self.file("")
        };
        let call = |program: &Path| self.tool(program);
        let folder = self
            .ours
            .check(version, &of_it, call, self.patience.answer)?;
        Ok(program_in(&folder))
    }

    /// The program for the next start: the one in the volume where it is newer than the one of the image, and ours. It
    /// is looked at each time as when it came, because whoever gets into the program once can write there.
    pub fn program_to_start(&self) -> PathBuf {
        let wanted = self.version_in(NOW).filter(|it| *it > self.image.0);
        let found = wanted.and_then(|version| match self.in_the_volume(version) {
            Ok(program) => Some((version, program)),
            Err(No::Later(why) | No::Refused(why)) => {
                println!("{version} in the volume does not start: {why}. The program of the image goes on");
                self.forget(version);
                None
            }
        });
        let it = found.unwrap_or_else(|| self.image.clone());
        self.set_running(&it);
        it.1
    }

    /// From the next start on it is the program of the image. This one has to come anew.
    fn forget(&self, version: Version) {
        let kept = self.file(KEPT).join(version.to_string());
        for it in [self.file(NOW), kept] {
            if let Err(e) = remove(&it) {
                println!("{}: {e}", it.display());
            }
        }
    }

    /// This process runs it now.
    pub fn started(&self, process: u32) {
        self.process.store(process.try_into().unwrap_or(0), SeqCst);
    }

    /// The program of the volume ends again and again: the one of the image takes its place. Not while the job is at
    /// it, which brings back the one before. Returns whether that is so.
    pub fn give_up(&self) -> bool {
        let version = self.running().0;
        let gives_up = version != self.image.0 && !self.file("journal").exists();
        if gives_up {
            self.forget(version);
        }
        gives_up
    }

    /// Do the job for as long as the container runs. It begins once the program was started.
    pub fn work(&self) {
        loop {
            let wished = self.wished();
            reap(self.process.load(SeqCst));
            self.run();
            let from = Instant::now();
            while from.elapsed() < EVERY && self.wished() == wished {
                std::thread::sleep(LOOK);
            }
        }
    }

    fn wished(&self) -> Option<SystemTime> {
        let file = self.state.join(WISH).metadata().ok()?;
        file.modified().ok()
    }
}

/// A process whose parent has ended belongs to the first one of the container, and stays in the list until that one
/// has heard how it ended. Not `but`, which its keeper waits for.
fn reap(but: i32) {
    for process in ended_children().into_iter().filter(|it| *it != but) {
        let _ = waitpid(Pid::from_raw(process), WaitOptions::NOHANG);
    }
}

fn ended_children() -> Vec<i32> {
    let me = std::process::id().to_string();
    let all = files_in(Path::new("/proc")).into_iter();
    let ended = all.filter_map(|process| {
        let number = process.file_name()?.to_str()?.parse().ok()?;
        let line = fs::read_to_string(process.join("stat")).ok()?;
        // The name of the program is in brackets, and it may have some itself.
        let mut words = line.rsplit_once(") ")?.1.split(' ');
        (words.next()? == "Z" && words.next()? == me).then_some(number)
    });
    ended.collect()
}

impl System for Host {
    const MACHINE: &'static str = "container";

    /// The one that runs, and not this one: the one of the image stays until its owner takes a newer image.
    fn own(&self) -> Version {
        self.running().0
    }

    fn patience(&self) -> Patience {
        self.patience
    }

    fn file(&self, name: &str) -> PathBuf {
        self.state.join(FOLDER).join(name)
    }

    fn wish(&self) -> Option<Wish> {
        wish_in(&self.state.join(WISH))
    }

    fn said_file(&self) -> PathBuf {
        self.file("update.json")
    }

    fn tries_file(&self) -> PathBuf {
        self.file("tries")
    }

    fn package(&self, version: Version) -> PathBuf {
        self.file(&version.to_string())
    }

    fn look_for_room(&self) -> Result<(), No> {
        let disk = rustix::fs::statvfs(self.file("")).map_err(io::Error::from)?;
        room(Some(disk.f_bavail * disk.f_frsize / 1_000_000), ROOM)
    }

    fn load(&self, version: Version) -> Result<(), No> {
        self.ours
            .load(version, &self.file(""), |_| self.tool("curl"))
    }

    fn check(&self, version: Version) -> Result<PathBuf, No> {
        let call = |program: &Path| self.tool(program);
        let patience = self.patience.answer;
        self.ours.check(version, &self.file(""), call, patience)
    }

    /// The program itself stays where it is, in the image or in the volume. So only its version is noted.
    fn keep_old(&self) -> io::Result<()> {
        write_whole(
            &self.file("old"),
            format!("{}\n", self.running().0).as_bytes(),
        )
    }

    fn change(&self, new: &Path) -> Result<(), Not> {
        let version = new.file_name().unwrap_or_default().to_string_lossy();
        write_whole(&self.file(NOW), format!("{version}\n").as_bytes())
            .map_err(|e| Not::Begun(e.to_string()))?;
        (self.renew)();
        Ok(())
    }

    fn put_back(&self) -> Vec<String> {
        let Some(old) = self.version_in("old") else {
            return vec!["nothing was saved".into()];
        };
        // The image may be newer by now.
        let starts = |it: Option<Version>| it.max(Some(self.image.0));
        let back = starts(Some(old)).unwrap_or(old).to_string();
        let runs = || self.program().is_some_and(|it| it.version == back);
        if starts(self.version_in(NOW)) == starts(Some(old)) && runs() {
            return Vec::new();
        }
        if let Err(e) = write_whole(&self.file(NOW), format!("{old}\n").as_bytes()) {
            return vec![e.to_string()];
        }
        (self.renew)();
        let from = Instant::now();
        while !runs() {
            if from.elapsed() > self.patience.proof {
                return vec!["it does not start".into()];
            }
            std::thread::sleep(self.patience.look);
        }
        Vec::new()
    }

    /// It gets a place where the next one that is fetched does not put it away.
    fn take_over(&self) -> io::Result<()> {
        let (version, program) = self.running();
        let kept = self.file(KEPT);
        let to = kept.join(version.to_string());
        if program.starts_with(&kept) {
            return Ok(());
        }
        remove(&kept)?;
        own_folder(&kept)?;
        rename(&self.package(version), &to)?;
        self.set_running(&(version, program_in(&to)));
        Ok(())
    }

    fn program(&self) -> Option<Program> {
        let line = (self.ask)(&self.state.join(SOCKET), &self.running().1)?;
        serde_json::from_str(&line).ok()
    }

    fn is_our_service_there(&self) -> bool {
        self.ours
            .is_our_service_there(self.tool("curl"), self.patience.answer)
    }
}

#[cfg(test)]
mod tests;
