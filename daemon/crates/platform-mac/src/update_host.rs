//! The job of root of [`crate::update`]: it fetches a version, checks whose it is, puts it in
//! the place of the old one, and takes it back when it does not work.

use std::fs;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};

use crate::service::Mac;
use crate::update::{said_file, Said, Step, Version, Wish, PROGRAM, WISH};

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
/// It answers as long as our service is there, and asks for no name.
const SERVICE: &str = match option_env!("IOGRID_KIT_SERVICE") {
    Some(address) if cfg!(feature = "update-kit") => address,
    _ => "https://api.iogrid.org/api/v1/providers/address",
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
}

const PATIENCE: Patience = Patience {
    look: Duration::from_secs(5),
    proof: Duration::from_secs(10 * 60),
    up: 60,
    install: Duration::from_secs(30 * 60),
    answer: Duration::from_secs(5 * 60),
};

/// In MB: the package, what is in it, the old version beside it, what the installer needs, and
/// something for the Mac itself. All of it together is some 300 MB.
const ROOM: u64 = 1000;

/// After so many power cuts in the middle it is the update.
const CUTS: usize = 3;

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
    fn run(&self) {
        self.go_on();
        // The old version is not back yet, and what is saved of it is the only one there is.
        if self.file("journal").exists() {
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
                // Then another program may be in our place, and this one knows only the version
                // of the old one: it could take an older one for a newer one.
                Wish::Install(version) => return self.install(version),
            }
            before = Some(wish);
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
        println!("{version}: {step:?} {why}");
        let said = Said {
            version,
            step,
            why: why.chars().take(300).collect(),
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
        let failed = fs::read(self.file("failed")).unwrap_or_default();
        match serde_json::from_slice::<Said>(&failed) {
            Ok(it) if it.version == version => {
                self.say(version, Step::Failed, &it.why);
                false
            }
            _ => true,
        }
    }

    fn fetch(&self, version: Version) {
        if !self.may(version) {
            return;
        }
        self.say(version, Step::Fetching, "");
        // It may be here since the last time.
        let done = match self.check(version) {
            Ok(_) => Ok(()),
            Err(_) => self
                .load(version)
                .and_then(|()| self.check(version).map(drop)),
        };
        match done {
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
                self.say(version, Step::Refused, &why);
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
        self.look_for_room()?;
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
            if matches!(code, Some(22 | 33 | 36)) {
                let _ = fs::remove_file(&part);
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
        if code != Some(0) || !signed_by(&words, team) {
            return refused("the package is not signed by us".into());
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
        for (file, name) in [
            (&program, "org.iogrid.daemon"),
            (
                &all.join("Applications/iogridd.app"),
                "org.iogrid.statusbar",
            ),
        ] {
            let mut look = self.mac.call(CODESIGN, &["--verify", "--strict"]);
            look.arg(format!("-R={}", only_ours(name, team))).arg(file);
            if heard(look, self.patience.answer)?.0 != Some(0) {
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

    fn install(&self, version: Version) {
        if !self.may(version) {
            return;
        }
        let all = match self.look_for_room().and_then(|()| self.check(version)) {
            Ok(all) => all,
            Err(no) => return self.not(version, no),
        };
        self.say(version, Step::Installing, "");
        let journal = Journal {
            version,
            from: self.own,
            in_place: false,
        };
        if let Err(e) = self.keep_old().and_then(|()| self.note(&journal)) {
            let why = format!("the old program could not be saved: {e}");
            return self.say(version, Step::Later, &why);
        }
        if let Err(why) = self.run_the_installer_in(&all) {
            return self.go_back(&journal, &why);
        }
        let journal = Journal {
            in_place: true,
            ..journal
        };
        match self.note(&journal) {
            Ok(()) => self.prove(&journal),
            Err(e) => self.go_back(&journal, &e.to_string()),
        }
    }

    /// What was in the middle when the Mac went off.
    fn go_on(&self) {
        let journal = fs::read(self.file("journal")).unwrap_or_default();
        let Ok(journal) = serde_json::from_slice::<Journal>(&journal) else {
            return;
        };
        if journal.in_place {
            return self.prove(&journal);
        }
        let cuts = self.file("cuts");
        let one = fs::OpenOptions::new().create(true).append(true).open(&cuts);
        let _ = one.and_then(|mut file| writeln!(file, "{}", journal.version));
        let all = fs::read_to_string(&cuts).unwrap_or_default();
        let this = journal.version.to_string();
        if all.lines().filter(|line| *line == this).count() >= CUTS {
            return self.go_back(&journal, "this Mac went off in the middle, again and again");
        }
        let why = match self.put_back() {
            Ok(()) => {
                let _ = fs::remove_file(self.file("journal"));
                "this Mac went off in the middle".into()
            }
            Err(why) => why,
        };
        self.say(journal.version, Step::Later, &why);
    }

    fn note(&self, journal: &Journal) -> io::Result<()> {
        write_whole(&self.file("journal"), &serde_json::to_vec(journal)?)
    }

    /// The new program does the rest itself, with the installer that it carries: only that
    /// knows what the new version needs. So nothing of root runs that is not in a signed program.
    fn run_the_installer_in(&self, all: &Path) -> Result<(), String> {
        let words = |e: io::Error| e.to_string();
        let mut ask = Command::new(all.join("usr/local/iogrid/package/iogridd"));
        ask.arg("installer").current_dir("/").stdin(Stdio::null());
        let out = ask.output().map_err(words)?;
        if !out.status.success() || !out.stdout.starts_with(b"#!/bin/sh") {
            return Err("the new program has no installer".into());
        }
        let script = self.file("install.sh");
        write_whole(&script, &out.stdout).map_err(words)?;
        let mut shell = self.mac.call("/bin/sh", &[]);
        shell.arg(&script).arg("update").arg(all);
        // Nothing of launchd gets in, only what root has everywhere.
        shell.env_clear().current_dir("/");
        shell.env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin");
        shell.env("HOME", "/private/var/root");
        shell.env("IOGRID_BIN_DIR", &self.programs);
        let (code, said) = heard(shell, self.patience.install).map_err(words)?;
        println!("{said}");
        if code == Some(0) {
            return Ok(());
        }
        let mut lines = said
            .lines()
            .rev()
            .map(|l| l.trim_start_matches("[iogrid] "));
        let why = lines.find(|l| l.contains("does not come up") || l.contains("Nothing was"));
        Err(why.unwrap_or("it could not be installed").to_string())
    }

    /// Wait until the new program has shown that it works: it runs, and our service has answered
    /// it. As long as nobody here reaches our service, that says nothing about the program.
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
                Some(_) if !self.is_our_service_there() => continue,
                Some(_) => why = "it does not reach our service, and this Mac does",
                None => {}
            }
            bad += from.elapsed();
            if bad >= self.patience.proof {
                return self.go_back(journal, why);
            }
        }
    }

    fn is_our_service_there(&self) -> bool {
        let mut curl = self.mac.call("/usr/bin/curl", &["-fsS", "-m", "15"]);
        curl.args(["--proto", PROTOCOL, "-o", "/dev/null", SERVICE]);
        heard(curl, self.patience.answer).is_ok_and(|(code, _)| code == Some(0))
    }

    fn done(&self, journal: &Journal) {
        // From now on the new one does this job.
        let programs = self.mac.at(&self.programs);
        if let Err(e) = self.link(&programs.join("iogridd"), &programs.join(PROGRAM)) {
            println!("the old {PROGRAM} stays: {e}");
        }
        let _ = fs::remove_file(self.file("journal"));
        for name in ["old", "new", "cuts", "failed", "install.sh"] {
            let _ = remove(&self.file(name));
        }
        let _ = fs::remove_file(self.package(journal.version));
        self.say(journal.version, Step::Done, "");
    }

    /// The new version failed on this Mac. It is not tried again. When the old one does not come
    /// back either, the journal stays, and the next start of the Mac tries that again.
    fn go_back(&self, journal: &Journal, why: &str) {
        println!("going back to {}: {why}", journal.from);
        // When the Mac goes off now, the next start does it again.
        let again = Journal {
            in_place: false,
            ..journal.clone()
        };
        let _ = self.note(&again);
        let mut why = why.to_string();
        let back = self.put_back();
        if let Err(more) = &back {
            why += &format!(". The old version is not back either: {more}");
        }
        let failed = Said {
            version: journal.version,
            step: Step::Failed,
            why: why.clone(),
        };
        let failed = serde_json::to_vec(&failed).unwrap_or_default();
        if let Err(e) = write_whole(&self.file("failed"), &failed) {
            println!("{e}");
        }
        let _ = fs::remove_file(self.package(journal.version));
        for name in ["new", "cuts", "install.sh"] {
            let _ = remove(&self.file(name));
        }
        if back.is_ok() {
            let _ = fs::remove_file(self.file("journal"));
        }
        self.say(journal.version, Step::Failed, &why);
    }

    fn apps(&self) -> PathBuf {
        self.mac.at("/Applications/iogridd.app")
    }

    /// The program, the icon and all that launchd knows of us.
    fn keep_old(&self) -> io::Result<()> {
        let old = self.file("old");
        remove(&old)?;
        fs::create_dir_all(old.join("services"))?;
        self.copy(
            &self.mac.at(&self.programs).join("iogridd"),
            &old.join("iogridd"),
        )?;
        if self.apps().exists() {
            self.copy(&self.apps(), &old.join("iogridd.app"))?;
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
            (Some(0), _) => Ok(()),
            (_, words) => Err(io::Error::other(words.trim().to_string())),
        }
    }

    /// The old version, whatever lies there now. The installer of the new one has often done
    /// it already, and then this changes nothing. It works on a full disk: nothing is copied.
    fn put_back(&self) -> Result<(), String> {
        let old = self.file("old");
        if !old.join("whole").exists() {
            return Err("nothing was saved".into());
        }
        let words = |e: io::Error| e.to_string();
        let services: Vec<PathBuf> = files_in(&old.join("services"));
        self.mac.end_services()?;
        let program = self.mac.at(&self.programs).join("iogridd");
        self.link(&old.join("iogridd"), &program).map_err(words)?;
        for file in self.mac.services() {
            fs::remove_file(file).map_err(words)?;
        }
        for saved in &services {
            let name = saved.file_name().unwrap_or_default();
            self.link(saved, &self.mac.launch_daemons().join(name))
                .map_err(words)?;
        }
        if old.join("iogridd.app").exists() {
            // Without the icon the rest works.
            let _ = remove(&self.apps());
            if let Err(e) = fs::rename(old.join("iogridd.app"), self.apps()) {
                println!("the icon is not back: {e}");
            }
            self.mac.show_icon_again();
        }
        self.mac.start_services()?;
        let until = Instant::now() + self.patience.proof;
        while self.mac.program().is_none() {
            if Instant::now() > until {
                return Err("it does not start".into());
            }
            std::thread::sleep(self.patience.look);
        }
        Ok(())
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

    fn end_services(&self) -> Result<(), String> {
        for file in self.services().iter().rev() {
            self.end_service(&label_of(file))?;
        }
        self.end_account()
    }

    fn start_services(&self) -> Result<(), String> {
        for file in self.services() {
            let label = label_of(&file);
            self.works("/bin/launchctl", &["enable", &format!("system/{label}")]);
            // Right after it was stopped, launchd refuses the same service for a moment.
            let file = file.to_string_lossy();
            let start = || self.works("/bin/launchctl", &["bootstrap", "system", &file]);
            if !(0..10).any(|i| i > 0 && pause() || start()) {
                return Err(format!("launchd does not take {label}"));
            }
        }
        Ok(())
    }

    /// The icon of the person at the screen, if he has one.
    fn show_icon_again(&self) {
        let person = self.call("/usr/bin/stat", &["-f", "%u", "/dev/console"]);
        let person = heard(person, PATIENCE.answer).map(|(_, words)| words);
        let icon = format!(
            "gui/{}/io.iogrid.statusbar",
            person.unwrap_or_default().trim()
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
