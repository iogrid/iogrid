//! What the job of root does on a Linux computer alone (docs/adr/0029): look at our own signature
//! for whose a program is, and change the units of systemd. The way through it is [`System::run`].
//!
//! `installer/install.sh` puts the job here: `iogrid-update.service`, and a `.path` and a `.timer`
//! that start it. What the job knows of this computer stands in that unit, where only root writes.

use std::ffi::OsString;
use std::fs::{self, File};
use std::io;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::Instant;

use iogrid_update::signed::{self, Keys, Listed, LIST, LONGEST, SIGNATURE};
use iogrid_update::tools::{self, files_in, heard, is_one_file, own_folder, remove, write_whole};
use iogrid_update::{
    by_its_installer, room, No, Not, Patience, Program, System, Version, PATIENCE, PROGRAM, WISH,
};

use crate::answer::{ask, SOCKET};
use crate::{is_from_a_package, SYSTEMD_UNIT};

#[cfg(all(feature = "update-kit", not(debug_assertions)))]
compile_error!("update-kit is for a trial, not for a release");

/// The unit that starts the job when iogridd writes what it wants.
pub const WATCH: &str = "/etc/systemd/system/iogrid-update.path";
/// Where systemd has the units of the system.
const UNITS: &str = "/etc/systemd/system";
/// What the job says to everybody is here, and what only root sees is in the folder `job` in it.
pub const FOLDER: &str = "/usr/local/lib/iogrid-update";
/// What locks the programs of customers in: many files that a new version may exchange.
const TOOLS: &str = "/usr/local/lib/iogrid-programs";
/// A line for each try to go back that did not work. This folder is empty after a start.
const TRIES: &str = "/run/iogrid-update.tries";
/// The tools of the system, as root has them.
const PATH: &str = "/usr/sbin:/usr/bin:/sbin:/bin";

/// Where the versions are.
const RELEASES: &str = "https://releases.iogrid.org";
/// What iogridd asks our service, here for a machine that there is not. As long as the service is
/// there it says that it does not know who asks.
const SERVICE: &str =
    "https://api.iogrid.org/api/v1/providers/00000000-0000-0000-0000-000000000000/program";
const PROTOCOL: &str = if cfg!(feature = "update-kit") {
    "=http,https"
} else {
    "=https"
};

/// In MB: the new program, what the installer needs, new tools for the programs of customers, and
/// something for the system itself. The old ones need no room: they get a second name.
const ROOM: u64 = 600;

/// The job of root.
#[derive(Debug)]
pub struct Host {
    /// The folder with all that is the system's: `/`, except in a test.
    root: PathBuf,
    /// Where its tools are found.
    path: OsString,
    /// The folder of the program. Only root can change it.
    programs: PathBuf,
    /// The state folder of iogridd.
    state: PathBuf,
    /// Whose service it is. `None`: it is one of the system.
    person: Option<String>,
    own: Version,
    keys: Keys,
    system: String,
    releases: String,
    service: String,
    patience: Patience,
    ask: fn(&Path, &Path) -> Option<String>,
}

/// Whether this program would take a new version. One that was built without our key does not.
pub fn takes_updates() -> bool {
    !Keys::of_this_build().is_empty()
}

/// Whether the job of root listens to this iogridd, with this state folder. It changes only the program beside its own.
pub fn listens(state: &Path) -> bool {
    let beside = std::env::current_exe().is_ok_and(|me| me.with_file_name(PROGRAM).exists());
    takes_updates() && beside && !is_from_a_package() && watches(Path::new("/"), state)
}

fn watches(root: &Path, state: &Path) -> bool {
    let watch = fs::read_to_string(at(root, WATCH)).unwrap_or_default();
    let wish = format!("PathChanged={}", state.join(WISH).display());
    watch.lines().any(|line| line == wish)
}

/// Where everybody may read how far the job is.
pub fn said_file() -> PathBuf {
    Path::new(FOLDER).join("update.json")
}

/// `iogrid-update update-host`: do what is left of the last time, and what iogridd wants.
pub fn host(state: &Path) -> io::Result<()> {
    let me = std::env::current_exe()?;
    let of_the_unit = |name: &str| std::env::var(name).ok().filter(|it| !it.is_empty());
    let programs = of_the_unit("IOGRID_BIN_DIR").map(PathBuf::from);
    let host = Host {
        root: "/".into(),
        path: PATH.into(),
        programs: programs
            .or_else(|| me.parent().map(Path::to_path_buf))
            .unwrap_or_default(),
        state: state.to_path_buf(),
        // As sudo says it, because the installer asks so too.
        person: of_the_unit("SUDO_USER").filter(|it| it != "root"),
        own: Version::own(),
        keys: Keys::of_this_build(),
        system: signed::system(),
        releases: kit("IOGRID_KIT_RELEASES", RELEASES),
        service: kit("IOGRID_KIT_SERVICE", SERVICE),
        patience: PATIENCE,
        ask,
    };
    own_folder(&host.file(""))?;
    host.run();
    Ok(())
}

/// In a trial (installer/test/updates.sh) the environment says something else. A release knows
/// only what stands here.
fn kit(name: &str, usual: &str) -> String {
    let other = std::env::var(name).ok();
    let other = other.filter(|_| cfg!(feature = "update-kit"));
    other.unwrap_or_else(|| usual.into())
}

fn at(root: &Path, path: &str) -> PathBuf {
    root.join(path.trim_start_matches('/'))
}

fn name_of(file: &Path) -> String {
    let name = file.file_name().unwrap_or_default();
    name.to_string_lossy().into_owned()
}

/// Whether two files say the same.
fn same(one: &Path, other: &Path) -> bool {
    fs::read(one).is_ok_and(|it| fs::read(other).is_ok_and(|o| it == o))
}

/// This file under that name, which is there whole at every moment. It is one file with two names
/// where that is possible, so it needs no room.
fn put(file: &Path, to: &Path) -> io::Result<()> {
    let beside = to.with_extension("beside");
    remove(&beside)?;
    if fs::hard_link(file, &beside).is_err() {
        // On another disk.
        fs::copy(file, &beside)?;
        File::open(&beside)?.sync_all()?;
    }
    fs::rename(&beside, to)?;
    // Two names for one file already: then the one beside it has stayed.
    remove(&beside)
}

impl Host {
    fn at(&self, path: &str) -> PathBuf {
        at(&self.root, path)
    }

    /// A tool of the system. Nothing of the environment gets in, only what root has everywhere.
    fn tool(&self, name: &str) -> Command {
        let mut tool = Command::new(name);
        tool.env_clear().env("PATH", &self.path);
        tool.current_dir("/").stdin(Stdio::null());
        tool
    }

    /// Its words, or why it did not work.
    fn words_of(&self, tool: Command) -> Result<String, String> {
        match heard(tool, self.patience.answer) {
            Ok((Some(0), words)) => Ok(words),
            Ok((None, _)) => Err("it takes too long".into()),
            Ok((_, words)) => Err(words.trim().lines().last().unwrap_or("no word").into()),
            Err(e) => Err(e.to_string()),
        }
    }

    fn systemctl(&self, args: &[&str]) -> Result<(), String> {
        let mut tool = self.tool("systemctl");
        tool.args(args);
        self.words_of(tool).map(drop)
    }

    /// Get a file of this version. One that is larger does not fill the disk: the system ends
    /// curl then. An older curl looks only at what the server says of the size.
    fn get(&self, version: Version, name: &str, most: u64, part: &Path) -> Result<(), No> {
        let curl = || {
            let mut curl = self.tool("prlimit");
            curl.arg(format!("--fsize={}", most + 1)).arg("curl");
            curl
        };
        let address = format!("{}/v{version}/{name}", self.releases);
        let got = tools::load(curl, PROTOCOL, &address, most, part);
        if part.metadata().is_ok_and(|it| it.len() > most) {
            return Err(No::Refused(format!("{name} is larger than it may be")));
        }
        got
    }

    /// What the list of this version says of the program for this computer, if the list is here
    /// and ours.
    fn listed(&self, version: Version) -> Result<Listed, No> {
        if self.keys.is_empty() {
            return Err(No::Refused("this build does not update itself".into()));
        }
        let read = |name: &str| fs::read(self.package(version).join(name));
        let (Ok(list), Ok(signature)) = (read(LIST), read(SIGNATURE)) else {
            return Err(No::Later("it is not here".into()));
        };
        let its = self
            .keys
            .program(&list, &signature, version, &self.system)
            .map_err(No::Refused)?;
        Ok(its)
    }

    /// The units of ours, also one that only a newer version has. iogridd last: it wants the
    /// others.
    fn units(&self) -> Vec<PathBuf> {
        let mut all = files_in(&self.at(UNITS));
        all.retain(|file| {
            let kind = file.extension().unwrap_or_default().to_string_lossy();
            name_of(file).starts_with("iogrid") && ["service", "path", "timer"].contains(&&*kind)
        });
        all.sort_by_key(|file| (name_of(file) == SYSTEMD_UNIT, file.clone()));
        all
    }

    /// Whose service it is, as the system knows him.
    fn person(&self) -> Result<Option<Person<'_>>, String> {
        let Some(name) = &self.person else {
            return Ok(None);
        };
        let mut ask = self.tool("getent");
        ask.args(["passwd", name]);
        let line = self.words_of(ask)?;
        let mut parts = line.trim().split(':').skip(2);
        let (Some(number), Some(home)) = (parts.next(), parts.nth(2)) else {
            return Err(format!("the system does not know {name}"));
        };
        Ok(Some(Person {
            host: self,
            name,
            number: number.into(),
            home: home.into(),
        }))
    }

    /// Whether all that was saved is in its place, and runs.
    fn is_back(&self, old: &Path) -> bool {
        let saved = files_in(&old.join("units"));
        let units = self.units();
        let same_units = units.len() == saved.len()
            && units
                .iter()
                .all(|unit| same(unit, &old.join("units").join(name_of(unit))));
        let (tools, made_of) = (self.at(TOOLS), Path::new("tools/made-of"));
        let same_tools = !tools.exists() && !old.join("tools").exists()
            || is_one_file(&old.join(made_of), &tools.join("made-of"));
        let same_person = match self.person() {
            Ok(Some(person)) => {
                person.unit().ok().as_deref().map(str::as_bytes) == {
                    fs::read(old.join("person")).ok().as_deref()
                }
            }
            Ok(None) => true,
            Err(_) => false,
        };
        // It may be busy for a moment.
        let runs = || {
            (0..3).any(|_| {
                let it = self.program().map(|it| it.version);
                let runs = it == Some(self.own.to_string());
                if !runs {
                    std::thread::sleep(self.patience.look);
                }
                runs
            })
        };
        same_units && same_tools && same_person && runs()
    }

    /// Whatever goes wrong, the rest is done: this computer should have a program that runs.
    fn bring_back(&self, old: &Path) -> Vec<String> {
        let mut wrong = Vec::new();
        let mut done = |what: &str, it: Result<(), String>| {
            wrong.extend(it.err().map(|why| format!("{what}: {why}")));
        };
        let person = self.person().unwrap_or_else(|why| {
            done("the service of the person", Err(why));
            None
        });
        let of_the_job = |unit: &Path| name_of(unit).starts_with(PROGRAM);
        // One that does not end shows itself when it should start again.
        if let Some(person) = &person {
            let _ = person.systemctl(&["stop", SYSTEMD_UNIT]);
        }
        for unit in self.units().iter().rev().filter(|unit| !of_the_job(unit)) {
            let _ = self.systemctl(&["stop", &name_of(unit)]);
        }

        let program = self.programs.join("iogridd");
        let back = put(&old.join("iogridd"), &program).map_err(|e| e.to_string());
        done(&program.display().to_string(), back);
        done(TOOLS, self.bring_tools_back(&old.join("tools")));
        for unit in self.units() {
            let name = name_of(&unit);
            if !old.join("units").join(&name).exists() {
                let _ = self.systemctl(&["disable", "--now", &name]);
                done(&name, remove(&unit).map_err(|e| e.to_string()));
            }
        }
        // By their words and not as one file with two names: a file in the folder of systemd has
        // to look like the others there, also to SELinux.
        for saved in files_in(&old.join("units")) {
            let name = name_of(&saved);
            let unit = self.at(UNITS).join(&name);
            if !same(&saved, &unit) {
                let back = fs::read(&saved).and_then(|it| write_whole(&unit, &it));
                done(&name, back.map_err(|e| e.to_string()));
            }
        }
        if let Some(person) = &person {
            let back = File::open(old.join("person")).map_err(|e| e.to_string());
            done(SYSTEMD_UNIT, back.and_then(|it| person.put_unit(it)));
        }

        done("systemd", self.systemctl(&["daemon-reload"]));
        let units = self.units();
        let start = units.iter().map(|unit| name_of(unit));
        // This is the one that runs now. The others start it.
        for name in start.filter(|name| *name != format!("{PROGRAM}.service")) {
            let _ = self.systemctl(&["enable", &name]);
            let started = self.systemctl(&["restart", &name]);
            done(&format!("systemd does not start {name}"), started);
        }
        if let Some(person) = &person {
            let _ = person.systemctl(&["daemon-reload"]);
            let _ = person.systemctl(&["enable", SYSTEMD_UNIT]);
            let started = person.systemctl(&["restart", SYSTEMD_UNIT]);
            done(&format!("systemd does not start {SYSTEMD_UNIT}"), started);
        }
        wrong
    }

    /// The installer leaves old tools beside the new ones until the new program is up.
    fn bring_tools_back(&self, saved: &Path) -> Result<(), String> {
        let tools = self.at(TOOLS);
        let (new, old) = (tools.with_extension("new"), tools.with_extension("old"));
        let away = |it: &Path| remove(it).map_err(|e| e.to_string());
        away(&new)?;
        if !saved.exists() {
            away(&tools)?;
        } else if !is_one_file(&saved.join("made-of"), &tools.join("made-of")) {
            self.second_names(saved, &new)?;
            away(&tools)?;
            fs::rename(&new, &tools).map_err(|e| e.to_string())?;
        }
        away(&old)
    }

    /// A folder with the same files in it, which so needs no room.
    fn second_names(&self, folder: &Path, to: &Path) -> Result<(), String> {
        let mut cp = self.tool("cp");
        cp.arg("-al").arg(folder).arg(to);
        self.words_of(cp).map(drop)
    }
}

/// Somebody whose service iogridd is. His files are his: root reads and writes them only in his
/// name, so nothing that he puts in the way leads root anywhere.
struct Person<'a> {
    host: &'a Host,
    name: &'a str,
    number: String,
    home: String,
}

impl Person<'_> {
    fn call(&self, args: &[&str]) -> Command {
        let mut call = self.host.tool("runuser");
        call.args(["-u", self.name, "--", "env"]);
        call.arg(format!("HOME={}", self.home));
        call.arg(format!("XDG_RUNTIME_DIR=/run/user/{}", self.number));
        call.args(args);
        call
    }

    fn systemctl(&self, args: &[&str]) -> Result<(), String> {
        let call = self.call(&[&["systemctl", "--user"], args].concat());
        self.host.words_of(call).map(drop)
    }

    fn unit(&self) -> Result<String, String> {
        let unit = format!("{}/.config/systemd/user/{SYSTEMD_UNIT}", self.home);
        self.host.words_of(self.call(&["cat", &unit]))
    }

    fn put_unit(&self, saved: File) -> Result<(), String> {
        let unit = format!("{}/.config/systemd/user/{SYSTEMD_UNIT}", self.home);
        let write = "cat >\"$1.writing\" && mv \"$1.writing\" \"$1\"";
        let mut call = self.call(&["sh", "-c", write, "-", &unit]);
        call.stdin(saved);
        self.host.words_of(call).map(drop)
    }
}

impl System for Host {
    const MACHINE: &'static str = "computer";

    fn own(&self) -> Version {
        self.own
    }

    fn patience(&self) -> Patience {
        self.patience
    }

    fn file(&self, name: &str) -> PathBuf {
        self.at(FOLDER).join("job").join(name)
    }

    fn wish_file(&self) -> PathBuf {
        self.state.join(WISH)
    }

    fn said_file(&self) -> PathBuf {
        self.at(FOLDER).join("update.json")
    }

    fn tries_file(&self) -> PathBuf {
        self.at(TRIES)
    }

    fn package(&self, version: Version) -> PathBuf {
        self.file(&version.to_string())
    }

    fn look_for_room(&self) -> Result<(), No> {
        let mut df = self.tool("df");
        df.arg("-Pk").arg(self.file(""));
        room(tools::free(df, self.patience.answer)?, ROOM)
    }

    /// The list first, and only what a list of ours says.
    fn load(&self, version: Version) -> Result<(), No> {
        let folder = self.package(version);
        // Of other versions nothing is needed any more.
        for file in files_in(&self.file("")) {
            if name_of(&file).parse::<Version>().is_ok() && file != folder {
                remove(&file)?;
            }
        }
        if !self.keys.is_empty() {
            fs::create_dir_all(&folder)?;
            for name in [LIST, SIGNATURE] {
                let new = folder.join("new");
                remove(&new)?;
                self.get(version, name, LONGEST, &new)?;
                fs::rename(new, folder.join(name))?;
            }
        }
        let its = self.listed(version)?;
        let part = folder.join("part");
        self.get(version, &its.name, its.size, &part)?;
        Ok(fs::rename(part, folder.join("iogridd"))?)
    }

    /// First whose the list is, then whether the program is the one in it. Only then it may say
    /// itself which version it is, and whether it runs here at all.
    fn check(&self, version: Version) -> Result<PathBuf, No> {
        let refused = |why: String| Err(No::Refused(why));
        let its = self.listed(version)?;
        let folder = self.package(version);
        let program = folder.join("iogridd");
        if !program.exists() {
            return Err(No::Later("it is not here".into()));
        }
        if let Err(why) = its.is(&program)? {
            return refused(why);
        }
        let rights = std::os::unix::fs::PermissionsExt::from_mode(0o755);
        fs::set_permissions(&program, rights)?;
        let mut asks = self.tool(&program.to_string_lossy());
        asks.arg("version");
        let words = match self.words_of(asks) {
            Ok(words) => words,
            Err(why) => return refused(format!("it does not run on this computer: {why}")),
        };
        if !words.starts_with(&format!("iogridd {version} ")) {
            let it = words.lines().next().unwrap_or_default();
            return refused(format!("it is another version: {it}"));
        }
        // It would be the last one that comes here.
        let mut asks = self.tool(&program.to_string_lossy());
        asks.args(["update-host", "--can"]);
        if let Err(why) = self.words_of(asks) {
            return refused(why);
        }
        Ok(folder)
    }

    /// The program, the tools for the programs of customers, and all that systemd knows of us.
    fn keep_old(&self) -> io::Result<()> {
        let old = self.file("old");
        remove(&old)?;
        fs::create_dir_all(old.join("units"))?;
        put(&self.programs.join("iogridd"), &old.join("iogridd"))?;
        for unit in self.units() {
            write_whole(&old.join("units").join(name_of(&unit)), &fs::read(&unit)?)?;
        }
        if let Some(person) = self.person().map_err(io::Error::other)? {
            let unit = person.unit().map_err(io::Error::other)?;
            write_whole(&old.join("person"), unit.as_bytes())?;
        }
        if self.at(TOOLS).is_dir() {
            let saved = self.second_names(&self.at(TOOLS), &old.join("tools"));
            saved.map_err(io::Error::other)?;
        }
        // It counts only when all of it is on the disk.
        self.words_of(self.tool("sync")).map_err(io::Error::other)?;
        write_whole(&old.join("whole"), b"")
    }

    fn change(&self, new: &Path) -> Result<(), Not> {
        by_its_installer(self, &new.join("iogridd"), |script| {
            let mut shell = self.tool("sh");
            shell.arg(script).arg("update").arg(new);
            shell.env("HOME", "/root");
            shell.env("IOGRID_BIN_DIR", &self.programs);
            shell.env("IOGRID_STATE_DIR", &self.state);
            shell.envs(self.person.as_ref().map(|person| ("SUDO_USER", person)));
            shell
        })
    }

    fn put_back(&self) -> Vec<String> {
        let old = self.file("old");
        if !old.join("whole").exists() {
            return vec!["nothing was saved".into()];
        }
        if self.is_back(&old) {
            return Vec::new();
        }
        let mut wrong = self.bring_back(&old);
        let until = Instant::now() + self.patience.proof;
        while wrong.is_empty() && self.program().is_none() {
            if Instant::now() > until {
                wrong.push("it does not start".into());
            }
            std::thread::sleep(self.patience.look);
        }
        wrong
    }

    fn take_over(&self) -> io::Result<()> {
        put(&self.programs.join("iogridd"), &self.programs.join(PROGRAM))
    }

    fn program(&self) -> Option<Program> {
        let line = (self.ask)(&self.state.join(SOCKET), &self.programs.join("iogridd"))?;
        serde_json::from_str(&line).ok()
    }

    fn is_our_service_there(&self) -> bool {
        let curl = self.tool("curl");
        tools::is_there(curl, PROTOCOL, &self.service, self.patience.answer)
    }
}

#[cfg(test)]
mod tests;
