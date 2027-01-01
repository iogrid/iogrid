//! The job of root: it fetches a version, checks whose it is, puts it in the place of the old one,
//! and takes it back when it does not work.

use std::fs;
use std::io::{self, Write};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};

use crate::tools::{heard, output_of, remove, write_whole};
use crate::{said, Said, Step, Version, Wish};

/// Why something ended without the new version.
#[derive(Debug, PartialEq, Eq)]
pub enum No {
    /// The next try may work.
    Later(String),
    /// What is there is not ours, or cannot run here.
    Refused(String),
}

impl From<io::Error> for No {
    fn from(e: io::Error) -> Self {
        Self::Later(e.to_string())
    }
}

/// What root needs to know when the machine comes back in the middle.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
struct Journal {
    version: Version,
    /// The version before.
    from: Version,
    /// The new one is in its place whole, and has to prove itself. Before that nobody knows
    /// what lies where.
    in_place: bool,
    /// Only the way back is left. Then this is said.
    #[serde(default)]
    ends: Option<Said>,
}

/// Why the new version did not get into its place.
#[derive(Debug, PartialEq, Eq)]
pub enum Not {
    /// Something was in the way. The old program runs as before.
    Begun(String),
    /// Nobody knows what lies where now.
    Done(String),
}

/// What iogridd says of itself.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct Program {
    /// Its version.
    pub version: String,
    /// Our service has answered it since it began.
    pub reached: bool,
    /// Since so many seconds it runs.
    pub up: u64,
    /// The last word of our service was that it cannot answer now.
    #[serde(default)]
    pub away: bool,
}

/// How long things may take.
#[derive(Debug, Clone, Copy)]
pub struct Patience {
    /// Between two looks.
    pub look: Duration,
    /// The new program has so long to start and to reach our service.
    pub proof: Duration,
    /// It has to run for so many seconds.
    pub up: u64,
    /// The installer.
    pub install: Duration,
    /// Whatever only answers.
    pub answer: Duration,
    /// Between the first two tries to go back, and then longer each time.
    pub again: Duration,
}

/// Outside of a test.
pub const PATIENCE: Patience = Patience {
    look: Duration::from_secs(5),
    proof: Duration::from_secs(10 * 60),
    up: 60,
    install: Duration::from_secs(30 * 60),
    answer: Duration::from_secs(5 * 60),
    // The system starts this every ten minutes.
    again: Duration::from_secs(8 * 60),
};

/// After so many power cuts in the middle it is the update.
const CUTS: u32 = 3;
/// The installers that a new version brings along.
const SCRIPTS: [&str; 2] = ["install.sh", "install.ps1"];
/// So often something may be in the way of the installer. iogridd asks after 10, 20, 40 ...
/// minutes, at most a day, so this is five days.
const IN_THE_WAY: u32 = 12;

/// What a system does in its own manner. The way through it is the same everywhere:
/// [`System::run`].
pub trait System {
    /// What people call such a machine: `Mac`, `computer`.
    const MACHINE: &'static str;

    /// The version of this program.
    fn own(&self) -> Version;
    /// A new version has to be newer than this one. iogridd can be newer than this program.
    fn newest(&self) -> Version {
        self.own()
    }
    /// How long things may take here.
    fn patience(&self) -> Patience;
    /// In the folder of root for this. Nobody else can look into it.
    fn file(&self, name: &str) -> PathBuf;
    /// What iogridd wants. Its words are those of somebody else: nothing in them is believed but
    /// this.
    fn wish(&self) -> Option<Wish>;
    /// Where everybody may read how far it is.
    fn said_file(&self) -> PathBuf;
    /// For a line for each try to go back that did not work. It is gone when the machine starts,
    /// so that a restart tries at once.
    fn tries_file(&self) -> PathBuf;

    /// Where [`System::load`] puts this version: a file or a folder, in the folder of root.
    fn package(&self, version: Version) -> PathBuf;
    /// Whether there is room for a change.
    fn look_for_room(&self) -> Result<(), No>;
    /// Fetch this version from the one address there is.
    fn load(&self, version: Version) -> Result<(), No>;
    /// Whether this version is here, ours, whole, for this machine and the one it should be.
    /// Returns where the new files are.
    fn check(&self, version: Version) -> Result<PathBuf, No>;

    /// Save the old version, whole and on the disk, where only root can write.
    fn keep_old(&self) -> io::Result<()>;
    /// Put the new version from there in the place of the old one, and start it.
    fn change(&self, new: &Path) -> Result<(), Not>;
    /// The old version, whatever lies there now, also on a full disk. Returns what went wrong. The
    /// next try ends nothing that is as it was before: a customer may be there again.
    fn put_back(&self) -> Vec<String>;
    /// From now on the new version does this job.
    fn take_over(&self) -> io::Result<()>;

    /// What the iogridd that runs says of itself, if it answers.
    fn program(&self) -> Option<Program>;
    /// Whether this machine reaches our service without iogridd.
    fn is_our_service_there(&self) -> bool;

    /// The job. The system starts it with the machine, when iogridd wants something, and every ten
    /// minutes for what is left to do.
    fn run(&self)
    where
        Self: Sized,
    {
        Job(self).run();
    }

    /// Only what was in the middle when the machine went off, or did not work the last time.
    /// Returns whether there was anything.
    fn go_on(&self) -> bool
    where
        Self: Sized,
    {
        Job(self).go_on()
    }
}

/// Nothing begins on a disk that would be full in the middle. Both in MB, and `free` as `df` says
/// it ([`crate::tools::free`]).
pub fn room(free: Option<u64>, needed: u64) -> Result<(), No> {
    match free {
        Some(free) if free < needed => Err(No::Later(format!(
            "not enough room on the disk: {needed} MB are needed, and {free} MB are free"
        ))),
        _ => Ok(()),
    }
}

/// [`System::change`] by the new program itself, with the installer that it carries: only that
/// knows what the new version needs. So nothing of root runs that is not in a checked program.
///
/// The installer is a script with the name and the first words of `script`. `shell` makes the call
/// of the one that lies in this file. It gets nothing of what this process has got, only what
/// stands in that call.
pub fn by_its_installer<S: System>(
    system: &S,
    program: &Path,
    (name, begins): (&str, &str),
    shell: impl FnOnce(&Path) -> Command,
) -> Result<(), Not> {
    // Before the shell begins, nothing is changed.
    let not_yet = |e: io::Error| Not::Begun(e.to_string());
    let before = asked(system);
    let mut ask = Command::new(program);
    ask.arg("installer").current_dir("/").stdin(Stdio::null());
    let (code, installer) = output_of(ask, system.patience().answer).map_err(not_yet)?;
    if code != Some(0) || !installer.starts_with(begins.as_bytes()) {
        return Err(Not::Begun("the new program has no installer".into()));
    }
    let script = system.file(name);
    write_whole(&script, &installer).map_err(not_yet)?;
    let said = heard(shell(&script), system.patience().install);
    let (code, said) = said.map_err(|e| Not::Done(e.to_string()))?;
    println!("{said}");
    if code == Some(0) {
        return Ok(());
    }
    let mut lines = said
        .lines()
        .rev()
        .filter_map(|l| l.strip_prefix("[iogrid] "));
    // It says 1 or 2 when it did not even begin, and then the same program goes on.
    let goes_on = before.zip(asked(system));
    let goes_on = goes_on.is_some_and(|(b, a)| a.version == b.version && a.up >= b.up);
    if matches!(code, Some(1 | 2)) && goes_on {
        let why = lines.next().unwrap_or("something is in its way");
        return Err(Not::Begun(why.to_string()));
    }
    let why = lines.find(|l| l.contains("does not come up") || l.contains("Nothing was"));
    let why = why.unwrap_or("it could not be installed");
    Err(Not::Done(why.to_string()))
}

/// What iogridd says of itself. It may be busy for a moment.
fn asked<S: System>(system: &S) -> Option<Program> {
    (0..3).find_map(|_| {
        let it = system.program();
        if it.is_none() {
            std::thread::sleep(system.patience().look);
        }
        it
    })
}

/// The way, on one system.
struct Job<'a, S>(&'a S);

impl<S: System> Job<'_, S> {
    fn run(&self) {
        // Either another program is in our place now, and this one knows only the version of the
        // old one: it could take an older one for a newer one. Or the old version is not back yet,
        // and what is saved of it is the only one there is.
        if self.go_on() {
            return;
        }
        let mut before = None;
        while let Some(wish) = self.0.wish() {
            // The system starts this when the file changes, and forgets a change that comes while
            // this runs. So it looks again. What comes after the last look, iogridd says again.
            if before == Some(wish) {
                break;
            }
            match wish {
                Wish::Fetch(version) => self.fetch(version),
                Wish::Install(version) => return self.install(version),
            }
            before = Some(wish);
        }
        // Nobody is at work any more: this one ended in the middle, or could not write its last
        // word on a full disk.
        match said(&self.0.said_file()) {
            Some(it) if matches!(it.step, Step::Fetching | Step::Installing) => {
                self.say(it.version, Step::Later, "it broke off");
            }
            _ => {}
        }
    }

    fn say(&self, version: Version, step: Step, why: &str) {
        self.say_again(version, step, why, 0);
    }

    fn say_again(&self, version: Version, step: Step, why: &str, times: u32) {
        println!("{version}: {step:?} {why}");
        let said = Said {
            version,
            step,
            why: why.chars().take(300).collect(),
            times,
        };
        let file = self.0.said_file();
        if let Err(e) = write_whole(&file, &serde_json::to_vec(&said).unwrap_or_default()) {
            println!("{}: {e}", file.display());
        }
    }

    /// Whether this version may be tried here. If not, everybody hears why.
    fn may(&self, version: Version) -> bool {
        let newest = self.0.newest();
        if version <= newest {
            println!("{version} is not newer than {newest}");
            return false;
        }
        match self.failed().iter().find(|it| it.version == version) {
            Some(it) => {
                self.say(version, Step::Failed, &it.why);
                false
            }
            None => true,
        }
    }

    /// The versions that did not run on this machine.
    fn failed(&self) -> Vec<Said> {
        let failed = fs::read(self.0.file("failed")).unwrap_or_default();
        serde_json::from_slice(&failed).unwrap_or_default()
    }

    /// Count one more `what` with this version. Returns how many it are.
    fn count(&self, what: &str, version: Version) -> u32 {
        let (file, line) = (self.0.file("counts"), format!("{what} {version}"));
        let one = fs::OpenOptions::new().create(true).append(true).open(&file);
        let _ = one.and_then(|mut file| writeln!(file, "{line}"));
        let all = fs::read_to_string(&file).unwrap_or_default();
        let these = all.lines().filter(|it| *it == line).count();
        u32::try_from(these).unwrap_or(u32::MAX).max(1)
    }

    fn fetch(&self, version: Version) {
        if !self.may(version) {
            return;
        }
        self.say(version, Step::Fetching, "");
        // It may be here since the last time.
        let get = || match self.0.check(version) {
            Ok(_) => Ok(()),
            Err(_) => self
                .0
                .load(version)
                .and_then(|()| self.0.check(version).map(drop)),
        };
        // Room for the change is needed beside it: this machine takes nobody new when it is ready.
        let room = || self.0.look_for_room();
        match room().and_then(|()| get()).and_then(|()| room()) {
            Ok(()) => self.say(version, Step::Ready, ""),
            Err(no) => self.not(version, no),
        }
    }

    fn not(&self, version: Version, no: No) {
        match no {
            No::Later(why) => self.say(version, Step::Later, &why),
            No::Refused(why) => {
                // The next try gets another file.
                let _ = remove(&self.0.package(version));
                let times = self.count("refused", version);
                self.say_again(version, Step::Refused, &why, times);
            }
        }
    }

    fn install(&self, version: Version) {
        if !self.may(version) {
            return;
        }
        // First of all: as long as this stands there, iogridd lets nobody in.
        self.say(version, Step::Installing, "");
        let new = match self.0.look_for_room().and_then(|()| self.0.check(version)) {
            Ok(new) => new,
            Err(no) => return self.not(version, no),
        };
        let journal = Journal {
            version,
            from: self.0.own(),
            in_place: false,
            ends: None,
        };
        if let Err(e) = self.0.keep_old().and_then(|()| self.note(&journal)) {
            let why = format!("the old program could not be saved: {e}");
            return self.say(version, Step::Later, &why);
        }
        match self.0.change(&new) {
            Ok(()) => {}
            Err(Not::Begun(why)) => {
                let _ = fs::remove_file(self.0.file("journal"));
                let times = self.count("in the way", version);
                if times < IN_THE_WAY {
                    return self.say_again(version, Step::Later, &why, times);
                }
                self.note_failed(version, &why);
                return self.say(version, Step::Failed, &why);
            }
            Err(Not::Done(why)) => return self.go_back(&journal, Step::Failed, &why),
        }
        let journal = Journal {
            in_place: true,
            ..journal
        };
        match self.note(&journal) {
            Ok(()) => self.prove(&journal),
            Err(e) => self.go_back(&journal, Step::Failed, &e.to_string()),
        }
    }

    fn go_on(&self) -> bool {
        let journal = fs::read(self.0.file("journal")).unwrap_or_default();
        let Ok(journal) = serde_json::from_slice::<Journal>(&journal) else {
            return false;
        };
        let went_off = format!("this {} went off in the middle", S::MACHINE);
        if journal.in_place {
            self.prove(&journal);
        } else if let Some(ends) = &journal.ends {
            if self.is_time() {
                self.end_with(ends);
            }
        } else if self.count("cut", journal.version) < CUTS {
            self.go_back(&journal, Step::Later, &went_off);
        } else {
            let why = format!("{went_off}, again and again");
            self.go_back(&journal, Step::Failed, &why);
        }
        true
    }

    /// Whether the next try to go back may begin: after 10, 20, 40 and then every 80 minutes.
    fn is_time(&self) -> bool {
        let tries = self.0.tries_file();
        let times = fs::read_to_string(&tries).map_or(0, |all| all.lines().count());
        let last = tries.metadata().and_then(|it| it.modified()).ok();
        let since = last.and_then(|last| last.elapsed().ok());
        let again = self.0.patience().again;
        // A clock that was set back does not make it wait.
        since.is_none_or(|since| since >= again * [1, 1, 2, 4, 8][times.min(4)])
    }

    fn note(&self, journal: &Journal) -> io::Result<()> {
        write_whole(&self.0.file("journal"), &serde_json::to_vec(journal)?)
    }

    /// Wait until the new program has shown that it works: it runs, and our service has answered
    /// it. As long as nobody here reaches our service, or it cannot answer, that says nothing
    /// about the program.
    fn prove(&self, journal: &Journal) {
        let version = journal.version;
        self.say(version, Step::Installing, "");
        let patience = self.0.patience();
        let not_reached = format!(
            "it does not reach our service, and this {} does",
            S::MACHINE
        );
        let mut bad = Duration::ZERO;
        let mut why = "it does not start";
        loop {
            let from = Instant::now();
            std::thread::sleep(patience.look);
            match self.0.program() {
                Some(it) if it.version != version.to_string() => why = "another version runs",
                Some(it) if it.reached && it.up >= patience.up => return self.done(journal),
                Some(it) if it.reached => why = "it starts again and again",
                Some(it) if it.away || !self.0.is_our_service_there() => continue,
                Some(_) => why = &not_reached,
                None => {}
            }
            bad += from.elapsed();
            if bad >= patience.proof {
                return self.go_back(journal, Step::Failed, why);
            }
        }
    }

    fn done(&self, journal: &Journal) {
        if let Err(e) = self.0.take_over() {
            println!("the job of root stays that of {}: {e}", journal.from);
        }
        let _ = fs::remove_file(self.0.file("journal"));
        let others = ["old", "new", "counts", "failed", "stuck"];
        for name in others.into_iter().chain(SCRIPTS) {
            let _ = remove(&self.0.file(name));
        }
        let _ = remove(&self.0.package(journal.version));
        self.say(journal.version, Step::Done, "");
    }

    /// Back to the old version. `Failed`: the new one is not tried again on this machine.
    fn go_back(&self, journal: &Journal, step: Step, why: &str) {
        println!("going back to {}: {why}", journal.from);
        let ends = Said {
            version: journal.version,
            step,
            why: why.into(),
            times: 0,
        };
        // When the machine goes off now, the next start does it again.
        let _ = self.note(&Journal {
            in_place: false,
            ends: Some(ends.clone()),
            ..journal.clone()
        });
        let _ = fs::remove_file(self.0.tries_file());
        self.end_with(&ends);
    }

    /// Put the old version back and say this. When not all of it comes back, the journal stays,
    /// and this is tried again.
    fn end_with(&self, ends: &Said) {
        let (version, step, why) = (ends.version, ends.step, &ends.why);
        if step == Step::Failed {
            self.note_failed(version, why);
        }
        for name in ["new"].into_iter().chain(SCRIPTS) {
            let _ = remove(&self.0.file(name));
        }
        let wrong = self.0.put_back();
        let tries = self.0.tries_file();
        if wrong.is_empty() {
            let _ = fs::remove_file(self.0.file("journal"));
            let _ = fs::remove_file(tries);
            return self.say(version, step, why);
        }
        let one = fs::OpenOptions::new().create(true).append(true).open(tries);
        let _ = one.and_then(|mut file| writeln!(file, "{version}"));
        let wrong = wrong.join(", ");
        let why =
            format!("{why}. Not all of the old version is back: {wrong}. It tries again by itself");
        self.say(version, step, &why);
    }

    fn note_failed(&self, version: Version, why: &str) {
        let mut all = self.failed();
        all.retain(|it| it.version != version);
        all.push(Said {
            version,
            step: Step::Failed,
            why: why.into(),
            times: 0,
        });
        let all = serde_json::to_vec(&all).unwrap_or_default();
        if let Err(e) = write_whole(&self.0.file("failed"), &all) {
            println!("{e}");
        }
        let _ = remove(&self.0.package(version));
    }
}
