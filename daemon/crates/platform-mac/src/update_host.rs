//! The job of root of [`crate::update`]: it fetches a version, checks whose it is, puts it in
//! the place of the old one, and takes it back when it does not work.

use std::fs;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};

use crate::service::Mac;
use crate::update::{said, said_file, Said, Step, Version, Wish, PROGRAM, WISH};

#[cfg(all(feature = "update-kit", not(debug_assertions)))]
compile_error!("update-kit is for a Mac that is thrown away, not for a release");

/// The service that this runs in.
pub const LABEL: &str = "org.iogrid.update";

/// Our number at Apple. A program that was built without it takes no update.
const TEAM: Option<&str> = option_env!("IOGRID_APPLE_TEAM");

/// Where the versions are.
const RELEASES: &str = match option_env!("IOGRID_KIT_RELEASES") {
    Some(address) if cfg!(feature = "update-kit") => address,
    _ => "https://releases.iogrid.org",
};
/// What iogridd asks our service, here for a machine that there is not. As long as the service is
/// there it says that it does not know who asks.
const SERVICE: &str = match option_env!("IOGRID_KIT_SERVICE") {
    Some(address) if cfg!(feature = "update-kit") => address,
    _ => "https://api.iogrid.org/api/v1/providers/00000000-0000-0000-0000-000000000000/program",
};
const PROTOCOL: &str = if cfg!(feature = "update-kit") {
    "=http,https"
} else {
    "=https"
};
/// They say who has signed a file. In the kit programs of the kit stand there, because its
/// package has no signature of Apple.
const PKGUTIL: &str = if cfg!(feature = "update-kit") {
    "/usr/local/iogrid-kit/pkgutil"
} else {
    "/usr/sbin/pkgutil"
};
const CODESIGN: &str = if cfg!(feature = "update-kit") {
    "/usr/local/iogrid-kit/codesign"
} else {
    "/usr/bin/codesign"
};

/// The icon at the top of the screen, as it is signed.
const ICON: &str = "org.iogrid.statusbar";

/// Why something ended without the new version.
#[derive(Debug, PartialEq, Eq)]
enum No {
    Later(String),
    Refused(String),
}

impl From<io::Error> for No {
    fn from(e: io::Error) -> Self {
        Self::Later(e.to_string())
    }
}

/// What root needs to know when the Mac comes back in the middle.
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

/// Why the installer of the new version did not do it.
#[derive(Debug, PartialEq, Eq)]
enum Not {
    /// Something was in the way. The old program runs as before.
    Begun(String),
    Done(String),
}

/// What iogridd says of itself on its socket ([`Mac::program`]).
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
struct Patience {
    /// Between two looks.
    look: Duration,
    /// The new program has so long to start and to reach our service.
    proof: Duration,
    /// It has to run for so many seconds.
    up: u64,
    /// The installer.
    install: Duration,
    /// Whatever only answers.
    answer: Duration,
    /// Between the first two tries to go back, and then longer each time.
    again: Duration,
}

const PATIENCE: Patience = Patience {
    look: Duration::from_secs(5),
    proof: Duration::from_secs(10 * 60),
    up: 60,
    install: Duration::from_secs(30 * 60),
    answer: Duration::from_secs(5 * 60),
    // launchd starts this every ten minutes.
    again: Duration::from_secs(8 * 60),
};

/// In MB: the package, what is in it, the old version beside it, what the installer needs, and
/// something for the Mac itself. All of it together is some 300 MB.
const ROOM: u64 = 1000;

/// After so many power cuts in the middle it is the update.
const CUTS: u32 = 3;
/// So often something may be in the way of the installer. iogridd asks after 10, 20, 40 ...
/// minutes, at most a day, so this is five days.
const IN_THE_WAY: u32 = 12;

/// A line for each try to go back that did not work. macOS empties this folder when it starts: so
/// a restart of the Mac tries at once.
const TRIES: &str = "/private/var/run/org.iogrid.update";

/// The job of root.
#[derive(Debug)]
pub struct Host {
    mac: Mac,
    /// The folder of the program. Only root can change it.
    programs: PathBuf,
    /// The state folder of iogridd.
    state: PathBuf,
    own: Version,
    team: Option<String>,
    patience: Patience,
}

/// `iogrid-update update-host`: do what is left of the last time, and what iogridd wants.
pub fn host(state: &Path) -> io::Result<()> {
    let me = std::env::current_exe()?;
    let team = TEAM.filter(|team| !team.is_empty()).map(str::to_string);
    Host {
        mac: Mac::default(),
        programs: me.parent().map(Path::to_path_buf).unwrap_or_default(),
        state: state.to_path_buf(),
        own: Version::own(),
        team,
        patience: PATIENCE,
    }
    .run();
    Ok(())
}

impl Host {
    /// launchd starts this with the Mac, when iogridd wants something, and every ten minutes for
    /// what is left to do.
    fn run(&self) {
        // Either another program is in our place now, and this one knows only the version of the
        // old one: it could take an older one for a newer one. Or the old version is not back yet,
        // and what is saved of it is the only one there is.
        if self.go_on() {
            return;
        }
        let mut before = None;
        while let Some(wish) = self.wish() {
            // launchd starts this when the file changes, and forgets a change that comes while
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
        match said(&self.mac.at(said_file())) {
            Some(it) if matches!(it.step, Step::Fetching | Step::Installing) => {
                self.say(it.version, Step::Later, "it broke off");
            }
            _ => {}
        }
    }

    /// iogridd owns the file, so root opens nothing but a plain file there, and reads a line.
    fn wish(&self) -> Option<Wish> {
        use std::os::unix::fs::OpenOptionsExt;
        let mut how = fs::OpenOptions::new();
        how.read(true)
            .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
        let file = how.open(self.mac.at(self.state.join(WISH))).ok()?;
        let mut text = String::new();
        let plain = file.metadata().is_ok_and(|it| it.is_file());
        file.take(64).read_to_string(&mut text).ok()?;
        text.parse().ok().filter(|_| plain)
    }

    /// In the folder of root for this.
    fn file(&self, name: &str) -> PathBuf {
        self.mac.at(&self.programs).join("update").join(name)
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
        let file = self.mac.at(said_file());
        if let Err(e) = write_whole(&file, &serde_json::to_vec(&said).unwrap_or_default()) {
            println!("{}: {e}", file.display());
        }
    }

    /// Whether this version may be tried here. If not, everybody hears why.
    fn may(&self, version: Version) -> bool {
        if version <= self.own {
            println!("{version} is not newer than {}", self.own);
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

    /// The versions that did not run on this Mac.
    fn failed(&self) -> Vec<Said> {
        let failed = fs::read(self.file("failed")).unwrap_or_default();
        serde_json::from_slice(&failed).unwrap_or_default()
    }

    /// Count one more `what` with this version. Returns how many it are.
    fn count(&self, what: &str, version: Version) -> u32 {
        let (file, line) = (self.file("counts"), format!("{what} {version}"));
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
        let get = || match self.check(version) {
            Ok(_) => Ok(()),
            Err(_) => self
                .load(version)
                .and_then(|()| self.check(version).map(drop)),
        };
        // Room for the change is needed beside it: this Mac takes nobody new when it is ready.
        let room = || self.look_for_room();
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
                let _ = fs::remove_file(self.package(version));
                let times = self.count("refused", version);
                self.say_again(version, Step::Refused, &why, times);
            }
        }
    }

    fn package(&self, version: Version) -> PathBuf {
        self.file(&format!("{version}.pkg"))
    }

    /// Nothing begins on a disk that would be full in the middle.
    fn look_for_room(&self) -> Result<(), No> {
        let mut df = self.mac.call("/bin/df", &["-Pk"]);
        df.arg(self.mac.at(&self.programs));
        let (_, words) = heard(df, self.patience.answer)?;
        let free = words
            .lines()
            .last()
            .and_then(|line| line.split_whitespace().nth(3));
        let free = free
            .and_then(|free| free.parse::<u64>().ok())
            .map(|free| free / 1000);
        match free {
            Some(free) if free < ROOM => Err(No::Later(format!(
                "not enough room on the disk: {ROOM} MB are needed, and {free} MB are free"
            ))),
            _ => Ok(()),
        }
    }

    /// The one address there is. A line that breaks costs only what is missing.
    fn load(&self, version: Version) -> Result<(), No> {
        let folder = self.file("");
        fs::create_dir_all(&folder)?;
        close_folder(&folder)?;
        let package = self.package(version);
        let part = self.file(&format!("{version}.part"));
        // Of other versions nothing is needed any more.
        for entry in fs::read_dir(&folder)?.flatten() {
            let name = entry.file_name();
            let ours = [&package, &part].map(|p| p.file_name() == Some(&name));
            let old = Path::new(&name).extension();
            let old = old.is_some_and(|e| e == "pkg" || e == "part");
            if old && ours != [false, true] {
                fs::remove_file(entry.path())?;
            }
        }
        let mut curl = self.mac.call("/usr/bin/curl", &["-fsSL", "-C", "-"]);
        curl.args(["--proto", PROTOCOL, "--connect-timeout", "20"]);
        // Slower than this for two minutes is as good as gone.
        curl.args(["--speed-limit", "1000", "--speed-time", "120"]);
        curl.args(["--max-filesize", "500000000"]).arg("-o");
        curl.arg(&part)
            .arg(format!("{RELEASES}/v{version}/iogrid.pkg"));
        let (code, words) = heard(curl, Duration::from_secs(4 * 3600))?;
        if code != Some(0) {
            // The server refused, also to send the rest: then the next try begins anew.
            if matches!(code, Some(22 | 33 | 36 | 63)) {
                let _ = fs::remove_file(&part);
            }
            if code == Some(63) {
                return Err(No::Refused("the file has no end".into()));
            }
            let last = words.lines().last().unwrap_or("it broke off").trim();
            return Err(No::Later(format!("the download did not work: {last}")));
        }
        Ok(fs::rename(part, package)?)
    }

    /// Whether the package of this version is here and ours. Returns what is in it.
    ///
    /// First the whole package: Apple has accepted it and it is of our team. So what unpacks
    /// it gets no file of a stranger. Then the program and the icon in it, by an exit code of
    /// macOS and not by words. Then its version, which nothing else says: our own older package
    /// under this address would pass all the rest.
    fn check(&self, version: Version) -> Result<PathBuf, No> {
        let refused = |why: String| Err(No::Refused(why));
        let Some(team) = &self.team else {
            return refused("this program was built without our number at Apple".into());
        };
        let package = self.package(version);
        if !package.exists() {
            return Err(No::Later("it is not here".into()));
        }
        let mut signature = self.mac.call(PKGUTIL, &["--check-signature"]);
        signature.arg(&package);
        let (code, words) = heard(signature, self.patience.answer)?;
        if code.is_none() {
            return Err(No::Later("macOS did not say whose the package is".into()));
        }
        if code != Some(0) || !signed_by(&words, team) {
            let it = what_it_says(&words);
            return refused(format!("the package is not signed by us. macOS says: {it}"));
        }
        let new = self.file("new");
        remove(&new)?;
        let mut unpack = self.mac.call("/usr/sbin/pkgutil", &["--expand-full"]);
        unpack.arg(&package).arg(&new);
        let (code, words) = heard(unpack, self.patience.answer)?;
        if code != Some(0) {
            return Err(No::Later(format!("it was not unpacked: {}", words.trim())));
        }
        let all = new.join("iogrid-component.pkg/Payload");
        let program = all.join("usr/local/iogrid/package/iogridd");
        let icon = all.join("Applications/iogridd.app");
        for (file, name) in [(&program, "org.iogrid.daemon"), (&icon, ICON)] {
            if !self.is_ours(file, name)? {
                return refused(format!("{name} in it is not signed by us"));
            }
        }
        let mut ask = Command::new(&program);
        ask.arg("version").current_dir("/").stdin(Stdio::null());
        let (code, words) = heard(ask, self.patience.answer)
            .map_err(|e| No::Refused(format!("it does not run on this Mac: {e}")))?;
        if code != Some(0) {
            return refused(format!("it does not run on this Mac: {}", words.trim()));
        }
        if !words.starts_with(&format!("iogridd {version} ")) {
            let it = words.lines().next().unwrap_or_default();
            return refused(format!("there is another version in it: {it}"));
        }
        Ok(all)
    }

    /// Whether macOS says that this program has this name and our signature.
    fn is_ours(&self, file: &Path, name: &str) -> io::Result<bool> {
        let Some(team) = &self.team else {
            return Ok(false);
        };
        let mut look = self.mac.call(CODESIGN, &["--verify", "--strict"]);
        look.arg(format!("-R={}", only_ours(name, team))).arg(file);
        Ok(heard(look, self.patience.answer)?.0 == Some(0))
    }

    fn install(&self, version: Version) {
        if !self.may(version) {
            return;
        }
        // First of all: as long as this stands there, iogridd lets nobody in.
        self.say(version, Step::Installing, "");
        let all = match self.look_for_room().and_then(|()| self.check(version)) {
            Ok(all) => all,
            Err(no) => return self.not(version, no),
        };
        let journal = Journal {
            version,
            from: self.own,
            in_place: false,
            ends: None,
        };
        if let Err(e) = self.keep_old().and_then(|()| self.note(&journal)) {
            let why = format!("the old program could not be saved: {e}");
            return self.say(version, Step::Later, &why);
        }
        match self.run_the_installer_in(&all) {
            Ok(()) => {}
            Err(Not::Begun(why)) => {
                let _ = fs::remove_file(self.file("journal"));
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

    /// What was in the middle when the Mac went off, or did not work the last time. Returns
    /// whether there was anything.
    fn go_on(&self) -> bool {
        let journal = fs::read(self.file("journal")).unwrap_or_default();
        let Ok(journal) = serde_json::from_slice::<Journal>(&journal) else {
            return false;
        };
        if journal.in_place {
            self.prove(&journal);
        } else if let Some(ends) = &journal.ends {
            if self.is_time() {
                self.end_with(ends);
            }
        } else if self.count("cut", journal.version) < CUTS {
            self.go_back(&journal, Step::Later, "this Mac went off in the middle");
        } else {
            let why = "this Mac went off in the middle, again and again";
            self.go_back(&journal, Step::Failed, why);
        }
        true
    }

    /// Whether the next try to go back may begin: after 10, 20, 40 and then every 80 minutes.
    fn is_time(&self) -> bool {
        let tries = self.mac.at(TRIES);
        let times = fs::read_to_string(&tries).map_or(0, |all| all.lines().count());
        let last = tries.metadata().and_then(|it| it.modified()).ok();
        let since = last.and_then(|last| last.elapsed().ok());
        // A clock that was set back does not make it wait.
        since.is_none_or(|since| since >= self.patience.again * [1, 1, 2, 4, 8][times.min(4)])
    }

    fn note(&self, journal: &Journal) -> io::Result<()> {
        write_whole(&self.file("journal"), &serde_json::to_vec(journal)?)
    }

    /// The new program does the rest itself, with the installer that it carries: only that
    /// knows what the new version needs. So nothing of root runs that is not in a signed program.
    fn run_the_installer_in(&self, all: &Path) -> Result<(), Not> {
        // Before the shell begins, nothing is changed.
        let not_yet = |e: io::Error| Not::Begun(e.to_string());
        let before = self.program();
        let mut ask = Command::new(all.join("usr/local/iogrid/package/iogridd"));
        ask.arg("installer").current_dir("/").stdin(Stdio::null());
        let out = ask.output().map_err(not_yet)?;
        if !out.status.success() || !out.stdout.starts_with(b"#!/bin/sh") {
            return Err(Not::Begun("the new program has no installer".into()));
        }
        let script = self.file("install.sh");
        write_whole(&script, &out.stdout).map_err(not_yet)?;
        let mut shell = self.mac.call("/bin/sh", &[]);
        shell.arg(&script).arg("update").arg(all);
        // Nothing of launchd gets in, only what root has everywhere.
        shell.env_clear().current_dir("/");
        shell.env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin");
        shell.env("HOME", "/private/var/root");
        shell.env("IOGRID_BIN_DIR", &self.programs);
        let said = heard(shell, self.patience.install);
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
        let after = self.program();
        let goes_on = before.zip(after);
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
    fn program(&self) -> Option<Program> {
        (0..3).find_map(|_| {
            let it = self.mac.program();
            if it.is_none() {
                std::thread::sleep(self.patience.look);
            }
            it
        })
    }

    /// Wait until the new program has shown that it works: it runs, and our service has answered
    /// it. As long as nobody here reaches our service, or it cannot answer, that says nothing
    /// about the program.
    fn prove(&self, journal: &Journal) {
        let version = journal.version;
        self.say(version, Step::Installing, "");
        let mut bad = Duration::ZERO;
        let mut why = "it does not start";
        loop {
            let from = Instant::now();
            std::thread::sleep(self.patience.look);
            match self.mac.program() {
                Some(it) if it.version != version.to_string() => why = "another version runs",
                Some(it) if it.reached && it.up >= self.patience.up => return self.done(journal),
                Some(it) if it.reached => why = "it starts again and again",
                Some(it) if it.away || !self.is_our_service_there() => continue,
                Some(_) => why = "it does not reach our service, and this Mac does",
                None => {}
            }
            bad += from.elapsed();
            if bad >= self.patience.proof {
                return self.go_back(journal, Step::Failed, why);
            }
        }
    }

    fn is_our_service_there(&self) -> bool {
        let mut curl = self.mac.call("/usr/bin/curl", &["-sS", "-m", "15"]);
        curl.args(["--proto", PROTOCOL, "-o", "/dev/null"]);
        curl.args(["-w", "%{http_code}", "-X", "POST", SERVICE]);
        let answer = heard(curl, self.patience.answer);
        answer.is_ok_and(|(_, words)| ["401", "403", "404"].contains(&words.trim()))
    }

    fn done(&self, journal: &Journal) {
        // From now on the new one does this job.
        let programs = self.mac.at(&self.programs);
        if let Err(e) = self.link(&programs.join("iogridd"), &programs.join(PROGRAM)) {
            println!("the old {PROGRAM} stays: {e}");
        }
        let _ = fs::remove_file(self.file("journal"));
        for name in ["old", "new", "counts", "failed", "stuck", "install.sh"] {
            let _ = remove(&self.file(name));
        }
        let _ = fs::remove_file(self.package(journal.version));
        self.say(journal.version, Step::Done, "");
    }

    /// Back to the old version. `Failed`: the new one is not tried again on this Mac.
    fn go_back(&self, journal: &Journal, step: Step, why: &str) {
        println!("going back to {}: {why}", journal.from);
        let ends = Said {
            version: journal.version,
            step,
            why: why.into(),
            times: 0,
        };
        // When the Mac goes off now, the next start does it again.
        let _ = self.note(&Journal {
            in_place: false,
            ends: Some(ends.clone()),
            ..journal.clone()
        });
        let _ = fs::remove_file(self.mac.at(TRIES));
        self.end_with(&ends);
    }

    /// Put the old version back and say this. When not all of it comes back, the journal stays,
    /// and this is tried again.
    fn end_with(&self, ends: &Said) {
        let (version, step, why) = (ends.version, ends.step, &ends.why);
        if step == Step::Failed {
            self.note_failed(version, why);
        }
        for name in ["new", "install.sh"] {
            let _ = remove(&self.file(name));
        }
        let wrong = self.put_back();
        let tries = self.mac.at(TRIES);
        if wrong.is_empty() {
            let _ = fs::remove_file(self.file("journal"));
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
        if let Err(e) = write_whole(&self.file("failed"), &all) {
            println!("{e}");
        }
        let _ = fs::remove_file(self.package(version));
    }

    fn apps(&self) -> PathBuf {
        self.mac.at(crate::service::APP)
    }

    /// A file that nobody can delete is one in a copy too, also for root.
    fn free(&self, copy: &Path) {
        let mut free = self.mac.call("/usr/bin/chflags", &["-R"]);
        free.arg("nouchg,noschg,nouappnd,nosappnd").arg(copy);
        let _ = heard(free, self.patience.answer);
    }

    /// The program, the icon and all that launchd knows of us.
    fn keep_old(&self) -> io::Result<()> {
        let old = self.file("old");
        // Also what a Mac that went off while it saved the icon has left.
        self.free(&old);
        remove(&old)?;
        fs::create_dir_all(old.join("services"))?;
        self.copy(
            &self.mac.at(&self.programs).join("iogridd"),
            &old.join("iogridd"),
        )?;
        // Every administrator can put something else there, also while this copies it.
        let icon = old.join("iogridd.app");
        if self.apps().is_dir() && !self.apps().is_symlink() {
            let copied = self.copy(&self.apps(), &icon);
            self.free(&icon);
            // Without the icon the rest works.
            if copied.is_err() || !self.is_ours(&icon, ICON)? {
                remove(&icon)?;
            }
        }
        for service in self.mac.service_files() {
            if let Some(name) = service.file_name() {
                self.copy(&service, &old.join("services").join(name))?;
            }
        }
        // It counts only when all of it is on the disk.
        write_whole(&old.join("whole"), b"")
    }

    /// The saved file in the place of `to`, which is there at every moment.
    fn link(&self, saved: &Path, to: &Path) -> io::Result<()> {
        let beside = self.file("back");
        remove(&beside)?;
        fs::hard_link(saved, &beside)?;
        fs::rename(&beside, to)?;
        // Two names for one file: then the first one has stayed.
        remove(&beside)
    }

    fn copy(&self, from: &Path, to: &Path) -> io::Result<()> {
        let mut ditto = self.mac.call("/usr/bin/ditto", &[]);
        ditto.arg(from).arg(to);
        match heard(ditto, self.patience.answer)? {
            (Some(0), _) if to.is_file() => fs::File::open(to)?.sync_all(),
            (Some(0), _) => Ok(()),
            (_, words) => Err(io::Error::other(words.trim().to_string())),
        }
    }

    /// The old version, whatever lies there now. It works on a full disk: nothing is copied.
    ///
    /// Whatever goes wrong, the rest is done: this Mac should have a program that runs. Returns
    /// what went wrong. The next try ends nothing that is as it was before: a customer may be
    /// there again.
    fn put_back(&self) -> Vec<String> {
        let old = self.file("old");
        if !old.join("whole").exists() {
            return vec!["nothing was saved".into()];
        }
        let mut wrong = Vec::new();
        let mut put = |saved: &Path, to: &Path| {
            if let Err(e) = self.link(saved, to) {
                wrong.push(format!("{}: {e}", to.display()));
            }
        };
        let program = self.mac.at(&self.programs).join("iogridd");
        let to = |saved: &PathBuf| {
            let name = saved.file_name().unwrap_or_default();
            self.mac.launch_daemons().join(name)
        };
        let services = files_in(&old.join("services"));
        let is_back = is_one_file(&old.join("iogridd"), &program)
            && services.iter().all(|saved| is_one_file(saved, &to(saved)));
        // Those that did not end the last time.
        let stuck = self.file("stuck");
        let mut ends = fs::read_to_string(&stuck).unwrap_or_default();
        if !is_back {
            ends.clear();
            for file in self.mac.services().iter().rev() {
                ends += &(label_of(file) + "\n");
            }
        }
        let mut stay = String::new();
        let mut why_not = Vec::new();
        for label in ends.lines() {
            if let Err(why) = self.mac.end_service(label) {
                why_not.push(why);
                stay += &format!("{label}\n");
            }
        }
        let _ = fs::write(&stuck, stay);
        if !is_back {
            why_not.extend(self.mac.end_account().err());
            put(&old.join("iogridd"), &program);
            for file in self.mac.services() {
                if !services.iter().any(|saved| to(saved) == file) {
                    let _ = fs::remove_file(file);
                }
            }
            for saved in &services {
                put(saved, &to(saved));
            }
        }
        if old.join("iogridd.app").exists() {
            // Without the icon the rest works.
            let _ = remove(&self.apps());
            if let Err(e) = fs::rename(old.join("iogridd.app"), self.apps()) {
                println!("the icon is not back: {e}");
            }
            self.mac.show_icon_again();
        }
        wrong.extend(why_not);
        wrong.extend(self.mac.start_services());
        let until = Instant::now() + self.patience.proof;
        while wrong.is_empty() && self.mac.program().is_none() {
            if Instant::now() > until {
                wrong.push("it does not start".into());
            }
            std::thread::sleep(self.patience.look);
        }
        wrong
    }
}

/// Whether macOS says that this package was signed by the team and accepted by Apple. It
/// knows the chain only up to Apple, so nobody else can bring these lines.
fn signed_by(words: &str, team: &str) -> bool {
    let has = |is: &dyn Fn(&str) -> bool| words.lines().any(|line| is(line.trim()));
    has(&|l| l.starts_with("Status: signed by a developer certificate issued by Apple"))
        && has(&|l| l.starts_with("Notarization: trusted by the Apple notary service"))
        && has(&|l| {
            l.starts_with("1. Developer ID Installer: ") && l.ends_with(&format!(" ({team})"))
        })
}

/// What macOS says of a package, in its own words: a broken file, an unknown signature and a
/// missing yes of Apple are three different faults, and nobody of us sees that Mac.
fn what_it_says(words: &str) -> String {
    let lines = words.lines().map(str::trim);
    let says: Vec<_> = lines
        .filter(|l| l.starts_with("Status: ") || l.starts_with("Notarization: "))
        .collect();
    match (&says[..], words.trim().lines().last()) {
        ([], None) => "nothing".into(),
        ([], Some(last)) => last.trim().into(),
        _ => says.join("; "),
    }
}

/// The rule for `codesign`: a program of this name, with a Developer ID of this team from Apple.
fn only_ours(name: &str, team: &str) -> String {
    format!(
        "identifier \"{name}\" and anchor apple generic \
         and certificate 1[field.1.2.840.113635.100.6.2.6] exists \
         and certificate leaf[field.1.2.840.113635.100.6.1.13] exists \
         and certificate leaf[subject.OU] = \"{team}\""
    )
}

/// Run it, and hear its words and its exit code. `None`: it took too long.
fn heard(mut command: Command, patience: Duration) -> io::Result<(Option<i32>, String)> {
    use std::os::unix::process::CommandExt;
    let (mut from, to) = io::pipe()?;
    // Its own group, so that nothing of it stays when it takes too long.
    let mut child = command
        .stdout(to.try_clone()?)
        .stderr(to)
        .process_group(0)
        .spawn()?;
    // This holds the other end of the pipe too.
    drop(command);
    let words = std::thread::spawn(move || {
        let mut words = Vec::new();
        // The last ones say what went wrong.
        let _ = from.read_to_end(&mut words);
        String::from_utf8_lossy(&words[words.len().saturating_sub(64 * 1024)..]).into_owned()
    });
    let until = Instant::now() + patience;
    let code = loop {
        if let Some(status) = child.try_wait()? {
            break Some(status.code().unwrap_or(-1));
        }
        if Instant::now() > until {
            let _ = Command::new("/bin/kill")
                .args(["-KILL", "--", &format!("-{}", child.id())])
                .status();
            child.wait()?;
            break None;
        }
        std::thread::sleep(Duration::from_millis(50));
    };
    // What it has left in the background may hold the pipe.
    let until = Instant::now() + Duration::from_secs(5);
    while !words.is_finished() && Instant::now() < until {
        std::thread::sleep(Duration::from_millis(20));
    }
    let words = words.is_finished().then(|| words.join().ok()).flatten();
    Ok((code, words.unwrap_or_default()))
}

/// The file is whole at every moment, also when the power goes.
fn write_whole(file: &Path, content: &[u8]) -> io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    let new = file.with_extension("writing");
    let mut to = fs::File::create(&new)?;
    to.write_all(content)?;
    to.set_permissions(fs::Permissions::from_mode(0o644))?;
    to.sync_all()?;
    fs::rename(new, file)?;
    fs::File::open(file.parent().unwrap_or(file))?.sync_all()
}

fn close_folder(folder: &Path) -> io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    fs::set_permissions(folder, fs::Permissions::from_mode(0o700))
}

/// A file or a folder. One that is not there is fine.
fn remove(path: &Path) -> io::Result<()> {
    let removed = if path.is_dir() && !path.is_symlink() {
        fs::remove_dir_all(path)
    } else {
        fs::remove_file(path)
    };
    match removed {
        Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}

/// Whether it is one file with two names.
fn is_one_file(one: &Path, other: &Path) -> bool {
    use std::os::unix::fs::MetadataExt;
    let which = |file: &Path| file.symlink_metadata().map(|it| (it.dev(), it.ino())).ok();
    which(one).is_some_and(|it| which(other) == Some(it))
}

fn files_in(folder: &Path) -> Vec<PathBuf> {
    let entries = fs::read_dir(folder).into_iter().flatten().flatten();
    entries.map(|entry| entry.path()).collect()
}

impl Mac {
    fn launch_daemons(&self) -> PathBuf {
        self.at("/Library/LaunchDaemons")
    }

    /// The files of our services, also of one that only a newer version has.
    fn service_files(&self) -> Vec<PathBuf> {
        let mut all = files_in(&self.launch_daemons());
        all.retain(|path| {
            let name = path.file_name().unwrap_or_default().to_string_lossy();
            name.starts_with("org.iogrid.") && name.ends_with(".plist")
        });
        // iogridd itself last: it wants the others.
        all.sort_by_key(|path| (path.ends_with("org.iogrid.daemon.plist"), path.clone()));
        all
    }

    /// All but the one that this runs in.
    fn services(&self) -> Vec<PathBuf> {
        let mut all = self.service_files();
        all.retain(|path| label_of(path) != LABEL);
        all
    }

    /// Start those that do not run. Returns what went wrong.
    fn start_services(&self) -> Vec<String> {
        let mut wrong = Vec::new();
        for file in self.services() {
            let label = label_of(&file);
            if self.is_loaded(&label) {
                continue;
            }
            self.works("/bin/launchctl", &["enable", &format!("system/{label}")]);
            // Right after it was stopped, launchd refuses the same service for a moment.
            let file = file.to_string_lossy();
            let start = || self.works("/bin/launchctl", &["bootstrap", "system", &file]);
            if !(0..10).any(|i| i > 0 && pause() || start()) {
                wrong.push(format!("launchd does not take {label}"));
            }
        }
        wrong
    }

    /// The icon of the person at the screen, if he has one.
    fn show_icon_again(&self) {
        let person = self.call("/usr/bin/stat", &["-f", "%u", "/dev/console"]);
        let person = heard(person, PATIENCE.answer).map(|(_, words)| words);
        let icon = format!(
            "gui/{}/{}",
            person.unwrap_or_default().trim(),
            crate::service::ICON_LABEL
        );
        self.works("/bin/launchctl", &["kickstart", "-k", &icon]);
    }

    /// What iogridd says of itself, if it answers.
    pub fn program(&self) -> Option<Program> {
        #[derive(Deserialize)]
        struct Line {
            ok: Option<bool>,
            machine: Option<Program>,
        }
        let limit = Some(Duration::from_secs(20));
        let mut connection =
            std::os::unix::net::UnixStream::connect(self.at(crate::service::socket())).ok()?;
        connection.set_read_timeout(limit).ok()?;
        connection.set_write_timeout(limit).ok()?;
        connection.write_all(b"{\"cmd\":\"status\"}\n").ok()?;
        let lines = BufReader::new(connection.take(64 * 1024)).lines();
        let mut lines = lines.map_while(Result::ok);
        let last = lines.find_map(|line| {
            let line: Line = serde_json::from_str(&line).ok()?;
            line.ok.is_some().then_some(line)
        });
        last?.machine
    }
}

/// Always false, a second later.
fn pause() -> bool {
    std::thread::sleep(Duration::from_secs(1));
    false
}

fn label_of(file: &Path) -> String {
    file.file_stem()
        .unwrap_or_default()
        .to_string_lossy()
        .into_owned()
}

#[cfg(all(test, target_os = "linux"))]
mod tests;

#[cfg(test)]
mod tests_on_a_mac {
    use super::*;

    /// For the kit: the real programs of macOS say yes to the team that has signed this package
    /// and the program in it, and no to another one.
    /// `IOGRID_KIT_SIGNED=<package> <program> <name of it> <team>`.
    #[test]
    #[ignore = "for a Mac, with files that Apple has accepted"]
    fn macos_knows_whose_a_file_is() {
        const OTHER: &str = "OURTEAM001";
        let given = std::env::var("IOGRID_KIT_SIGNED").unwrap();
        let given: Vec<&str> = given.split(' ').collect();
        let [package, program, name, team] = given[..] else {
            panic!("{given:?}");
        };
        let mut look = Command::new("/usr/sbin/pkgutil");
        look.arg("--check-signature").arg(package);
        let (code, words) = heard(look, PATIENCE.answer).unwrap();
        println!("{words}");
        assert!(code == Some(0) && signed_by(&words, team));
        assert!(!signed_by(&words, OTHER));
        for (name, team, right) in [
            (name, team, true),
            (name, OTHER, false),
            ("org.iogrid.daemon", team, false),
        ] {
            let mut look = Command::new("/usr/bin/codesign");
            look.args(["--verify", "--strict"]);
            look.arg(format!("-R={}", only_ours(name, team)))
                .arg(program);
            let (code, words) = heard(look, PATIENCE.answer).unwrap();
            assert_eq!(code == Some(0), right, "{name} {team}: {words}");
        }
    }
}
