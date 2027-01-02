//! What the job of root of [`crate::update`] does on a Mac alone: ask macOS whose a package is, and
//! change the services of launchd. The way through it is [`System::run`].

use std::fs;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use iogrid_update::tools::{
    self, files_in, heard, is_one_file, own_folder, remove, wish_in, write_whole,
};
pub use iogrid_update::Program;
use iogrid_update::{by_its_installer, room, No, Not, Patience, System, Wish, PATIENCE};
use serde::Deserialize;

use crate::service::Mac;
use crate::update::{said_file, Version, PROGRAM, WISH};
#[cfg(all(test, target_os = "linux"))]
use crate::update::{Said, Step};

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

/// In MB: the package, what is in it, the old version beside it, what the installer needs, and
/// something for the Mac itself. All of it together is some 300 MB.
const ROOM: u64 = 1000;

/// A line for each try to go back that did not work. macOS empties this folder when it starts: so
/// a restart of the Mac tries at once.
const TRIES: &str = "/private/var/run/org.iogrid.update";

/// No package of ours has more bytes.
const LARGEST: u64 = 500_000_000;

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
    /// Whether macOS says that this program has this name and our signature.
    fn is_ours(&self, file: &Path, name: &str) -> io::Result<bool> {
        let Some(team) = &self.team else {
            return Ok(false);
        };
        let mut look = self.mac.call(CODESIGN, &["--verify", "--strict"]);
        look.arg(format!("-R={}", only_ours(name, team))).arg(file);
        Ok(heard(look, self.patience.answer)?.0 == Some(0))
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

    /// The saved file in the place of `to`, which is there at every moment.
    fn link(&self, saved: &Path, to: &Path) -> io::Result<()> {
        tools::link(saved, &self.file("back"), to)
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

    fn run_the_installer_in(&self, all: &Path) -> Result<(), Not> {
        let program = all.join("usr/local/iogrid/package/iogridd");
        by_its_installer(self, &program, ("install.sh", "#!/bin/sh"), |script| {
            let mut shell = self.mac.call("/bin/sh", &[]);
            shell.arg(script).arg("update").arg(all);
            // Nothing of launchd gets in, only what root has everywhere.
            shell.env_clear().current_dir("/");
            shell.env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin");
            shell.env("HOME", "/private/var/root");
            shell.env("IOGRID_BIN_DIR", &self.programs);
            shell
        })
    }
}

impl System for Host {
    const MACHINE: &'static str = "Mac";

    fn own(&self) -> Version {
        self.own
    }

    fn patience(&self) -> Patience {
        self.patience
    }

    fn file(&self, name: &str) -> PathBuf {
        self.mac.at(&self.programs).join("update").join(name)
    }

    fn wish(&self) -> Option<Wish> {
        wish_in(&self.mac.at(self.state.join(WISH)))
    }

    fn said_file(&self) -> PathBuf {
        self.mac.at(said_file())
    }

    fn tries_file(&self) -> PathBuf {
        self.mac.at(TRIES)
    }

    fn package(&self, version: Version) -> PathBuf {
        self.file(&format!("{version}.pkg"))
    }

    fn look_for_room(&self) -> Result<(), No> {
        let mut df = self.mac.call("/bin/df", &["-Pk"]);
        df.arg(self.mac.at(&self.programs));
        room(tools::free(df, self.patience.answer)?, ROOM)
    }

    fn load(&self, version: Version) -> Result<(), No> {
        let folder = self.file("");
        own_folder(&folder)?;
        let package = self.package(version);
        let part = self.file(&format!("{version}.part"));
        // Of other versions nothing is needed any more.
        for file in files_in(&folder) {
            let old = file.extension().is_some_and(|e| e == "pkg" || e == "part");
            if old && file != part {
                fs::remove_file(file)?;
            }
        }
        let curl = || self.mac.call("/usr/bin/curl", &[]);
        let address = format!("{RELEASES}/v{version}/iogrid.pkg");
        tools::load(curl, PROTOCOL, &address, LARGEST, &part)?;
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

    fn change(&self, new: &Path) -> Result<(), Not> {
        self.run_the_installer_in(new)
    }

    fn take_over(&self) -> io::Result<()> {
        let programs = self.mac.at(&self.programs);
        self.link(&programs.join("iogridd"), &programs.join(PROGRAM))
    }

    fn program(&self) -> Option<Program> {
        self.mac.program()
    }

    fn is_our_service_there(&self) -> bool {
        let curl = self.mac.call("/usr/bin/curl", &[]);
        tools::is_there(curl, PROTOCOL, SERVICE, self.patience.answer)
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

    /// It works on a full disk: nothing is copied. Whatever goes wrong, the rest is done: this Mac
    /// should have a program that runs.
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

/// Whether macOS says that this package was signed by the team and accepted by Apple. Whoever
/// makes a certificate chooses the name in it, also one with ends of lines and with these very
/// words, and `pkgutil` prints it as it is. But it always says its own words too: so there is
/// one line of each kind, and a second one means that somebody else speaks.
fn signed_by(words: &str, team: &str) -> bool {
    let only = |begin: &str| {
        let mut all = words
            .lines()
            .map(str::trim)
            .filter(|l| l.starts_with(begin));
        match (all.next(), all.next()) {
            (Some(line), None) => line,
            _ => "",
        }
    };
    let first = only("1."); // of the chain
    only("Status:").starts_with("Status: signed by a developer certificate issued by Apple")
        && only("Notarization:").starts_with("Notarization: trusted by the Apple notary service")
        && first.starts_with("1. Developer ID Installer: ")
        && first.ends_with(&format!(" ({team})"))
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
