//! What the job of the system does on a Windows computer alone (docs/adr/0030): look at our own
//! signature for whose a program is, and change the service. The way through it is [`System::run`].
//!
//! `installer/install.ps1` puts the job here: the service `iogrid-update`. It stays, and asks iogridd
//! what it wants, because the account of iogridd may start no service. What the job knows of this
//! computer it knows from where its own program lies, and only administrators write there.
//!
//! What only Windows can do stands in [`Windows`], so that the rest is tested everywhere.

use std::cell::Cell;
use std::fs::{self, File};
use std::io;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::{Duration, Instant};

pub use iogrid_update::ours::takes_updates;
use iogrid_update::ours::{program_in, Ours};
#[cfg(windows)]
use iogrid_update::tools::own_folder;
use iogrid_update::tools::{files_in, remove, rename, same, words_of, write_whole};
use iogrid_update::{
    by_its_installer, room, No, Not, Patience, Program, System, Version, Wish, PROGRAM,
};
use serde::Deserialize;

/// In MB: the new program, the old one, what is copied beside them, and something for the system
/// itself.
const ROOM: u64 = 600;
/// So often the job looks for what is left to do, also when iogridd wants nothing.
const AGAIN: Duration = Duration::from_secs(10 * 60);
/// In the folder of the program: what the job says to everybody, and the folder `job`.
const FOLDER: &str = "update";
/// The tools of Windows that the job calls. All are in its folder `System32`.
const CURL: &str = "curl.exe";
const SHELL: &str = r"WindowsPowerShell\v1.0\powershell.exe";

/// What this computer does for the job.
pub trait Windows {
    /// A tool of Windows. Nothing that a person or iogridd has set gets in.
    fn tool(&self, name: &str) -> Command;
    /// The same for a program that lies in the folder of the job.
    fn call(&self, program: &Path) -> Command;
    /// So many MB are free where this folder is.
    fn free(&self, folder: &Path) -> Option<u64>;
    /// The line that the process of the service iogridd says of itself, and no other process.
    fn says(&self) -> Option<String>;
    /// Whether the service iogridd runs this program, in its own account, from every start on.
    fn is_set(&self, program: &Path) -> bool;
    /// End the service iogridd, also when it does not listen any more.
    fn stop(&self) -> Result<(), String>;
    /// Set the service iogridd as this version knows it, and start it.
    fn start(&self, program: &Path) -> Result<(), String>;
}

/// The job of the system.
#[derive(Debug)]
pub struct Host<W> {
    windows: W,
    /// The folder of the program. Only administrators can change it.
    programs: PathBuf,
    own: Version,
    ours: Ours,
    patience: Patience,
    /// Another program has taken the place of this one.
    gone: Cell<bool>,
}

/// The program of the job.
fn job_in(programs: &Path) -> PathBuf {
    programs.join(format!("{PROGRAM}{}", std::env::consts::EXE_SUFFIX))
}

/// The folder of the program that asks.
fn beside() -> PathBuf {
    let me = std::env::current_exe().unwrap_or_default();
    me.parent().map(Path::to_path_buf).unwrap_or_default()
}

/// Where everybody may read how far the job is.
pub fn said_file() -> PathBuf {
    beside().join(FOLDER).join("update.json")
}

/// Whether the job listens to this iogridd: only to the one that Windows has started, and it changes
/// only the program beside its own.
#[cfg(windows)]
pub fn listens() -> bool {
    use crate::this_computer::{runs_as_the_service, starts_the_job};
    takes_updates() && job_in(&beside()).exists() && runs_as_the_service() && starts_the_job()
}

/// `update-host --can`: whether this program would get new versions here. If not, why.
#[cfg(windows)]
pub fn can() -> Result<(), String> {
    if !takes_updates() {
        return Err("this build does not update itself".into());
    }
    for tool in [CURL, SHELL] {
        if !iogrid_update::tools::of_windows(tool).exists() {
            return Err(format!("this Windows has no {tool}"));
        }
    }
    Ok(())
}

/// The work of the service `iogrid-update`. It returns when the new version should take over, which
/// Windows starts then.
#[cfg(windows)]
pub fn stay() -> io::Result<()> {
    let programs = beside();
    let job = programs.join(FOLDER).join("job");
    own_folder(&job)?;
    crate::this_computer::end_with_me()?;
    crate::this_computer::write_into(&programs.join(FOLDER).join("update.log"))?;
    let windows = crate::this_computer::ThisComputer::new(&job)?;
    let host = Host {
        windows,
        programs,
        own: Version::own(),
        ours: Ours::of_this_build(),
        patience: iogrid_update::PATIENCE,
        gone: Cell::new(false),
    };
    println!("{} looks for new versions", host.own);
    host.stay();
    Ok(())
}

/// Take the job away: its service, its folder and its program.
#[cfg(windows)]
pub fn remove_the_job() -> io::Result<()> {
    crate::this_computer::delete_the_job()?;
    let programs = beside();
    let program = job_in(&programs);
    if !program.exists() {
        // Somebody may ask this of a program in another folder, and nothing there is ours.
        return Ok(());
    }
    let until = Instant::now() + Duration::from_secs(30);
    // The program goes last, so whatever breaks off can be done again.
    for part in [programs.join(FOLDER), program] {
        // A program that has just ended may still be held for a moment.
        while let Err(e) = remove(&part) {
            if Instant::now() > until {
                return Err(io::Error::other(format!("{}: {e}", part.display())));
            }
            std::thread::sleep(Duration::from_millis(500));
        }
    }
    Ok(())
}

impl<W: Windows> Host<W> {
    fn folder(&self) -> PathBuf {
        self.programs.join(FOLDER)
    }

    fn stay(&self) {
        // This file is about the time since the last start.
        let _ = remove(&self.tries_file());
        while !self.gone.get() {
            // Before the work, so that a wish that comes meanwhile is heard.
            let wish = self.wish();
            self.tidy();
            self.run();
            let until = Instant::now() + AGAIN;
            while !self.gone.get() && self.wish() == wish && Instant::now() < until {
                std::thread::sleep(self.patience.look);
            }
        }
    }

    /// Programs that ran when another one took their place. Windows removes no program that runs.
    fn tidy(&self) {
        for file in files_in(&self.file("aside")) {
            let _ = remove(&file);
        }
    }

    /// This program under that name. A program that runs cannot be written over, but it can get
    /// another name. When the computer goes off between the two, nothing lies there, and
    /// [`System::put_back`] sees that.
    fn put(&self, program: &Path, to: &Path) -> io::Result<()> {
        if same(program, to) {
            return Ok(());
        }
        // Copied in that folder, so that it gets the rights that are usual there.
        let new = to.with_extension("coming");
        remove(&new)?;
        fs::copy(program, &new)?;
        File::options().write(true).open(&new)?.sync_all()?;
        let aside = self.file("aside");
        fs::create_dir_all(&aside)?;
        self.tidy();
        let mut names = (0..=u32::MAX).map(|number| aside.join(number.to_string()));
        let free = names.find(|name| !name.exists());
        let aside = free.ok_or(io::ErrorKind::AlreadyExists)?;
        let was = to.exists();
        if was {
            rename(to, &aside)?;
        }
        if let Err(e) = rename(&new, to) {
            if was {
                let _ = rename(&aside, to);
            }
            return Err(e);
        }
        self.tidy();
        Ok(())
    }

    fn curl(&self) -> Command {
        let mut curl = self.windows.tool(CURL);
        // Some networks do not let a computer ask whether a certificate was taken back, and then
        // nothing would come. Our own signature says what is taken.
        curl.arg("--ssl-no-revoke");
        curl
    }

    /// It may be busy for a moment.
    fn runs_again(&self, version: &str, tries: u32) -> bool {
        (0..tries).any(|_| {
            let runs = self.program().is_some_and(|it| it.version == version);
            if !runs {
                std::thread::sleep(self.patience.look);
            }
            runs
        })
    }
}

/// This text in a command for PowerShell.
fn quoted(path: &Path) -> String {
    format!("'{}'", path.display().to_string().replace('\'', "''"))
}

impl<W: Windows> System for Host<W> {
    const MACHINE: &'static str = "computer";

    fn own(&self) -> Version {
        self.own
    }

    /// A .msi changes only iogridd, so that may be newer than the job. The file says it: over the
    /// pipe the account of iogridd says what it wants.
    fn newest(&self) -> Version {
        let mut asks = self.windows.call(&program_in(&self.programs));
        asks.arg("version");
        let words = words_of(asks, self.patience.answer).unwrap_or_default();
        let version = words.strip_prefix("iogridd ");
        // A trial version like 0.1.8-rc1 counts as 0.1.8.
        let version = version.and_then(|it| it.split([' ', '-']).next()?.parse().ok());
        version.map_or(self.own, |it| self.own.max(it))
    }

    fn patience(&self) -> Patience {
        self.patience
    }

    fn file(&self, name: &str) -> PathBuf {
        self.folder().join("job").join(name)
    }

    fn wish(&self) -> Option<Wish> {
        #[derive(Deserialize)]
        struct Wants {
            wish: String,
        }
        let it: Wants = serde_json::from_str(&self.windows.says()?).ok()?;
        // A file could hold the half of a line, and this cannot.
        format!("{}\n", it.wish).parse().ok()
    }

    fn said_file(&self) -> PathBuf {
        self.folder().join("update.json")
    }

    fn tries_file(&self) -> PathBuf {
        self.file("tries")
    }

    fn package(&self, version: Version) -> PathBuf {
        self.file(&version.to_string())
    }

    fn look_for_room(&self) -> Result<(), No> {
        room(self.windows.free(&self.file("")), ROOM)
    }

    fn load(&self, version: Version) -> Result<(), No> {
        self.ours.load(version, &self.file(""), |_| self.curl())
    }

    fn check(&self, version: Version) -> Result<PathBuf, No> {
        let call = |program: &Path| self.windows.call(program);
        let patience = self.patience.answer;
        self.ours.check(version, &self.file(""), call, patience)
    }

    /// The program is all there is: how the service is set, this version knows itself.
    fn keep_old(&self) -> io::Result<()> {
        let old = self.file("old");
        remove(&old)?;
        fs::create_dir_all(&old)?;
        // A second copy, and not a second name: that would be the same file with other rights.
        fs::copy(program_in(&self.programs), program_in(&old))?;
        let saved = File::options().write(true).open(program_in(&old))?;
        saved.sync_all()?;
        // Not always the version of the job: a .msi changes only the other program.
        let runs = self.program().map(|it| it.version);
        let version = runs.unwrap_or_else(|| self.own.to_string());
        write_whole(&old.join("whole"), version.as_bytes())
    }

    fn change(&self, new: &Path) -> Result<(), Not> {
        let script = ("install.ps1", "# Installs or updates the iogrid");
        by_its_installer(self, &program_in(new), script, |script| {
            let mut shell = self.windows.tool(SHELL);
            shell.args(["-NoProfile", "-NonInteractive", "-Command"]);
            // As a text and not as a file: a computer may forbid files with scripts.
            shell.arg(format!(
                "& ([scriptblock]::Create([IO.File]::ReadAllText({}))) -Update {}",
                quoted(script),
                quoted(new)
            ));
            shell
        })
    }

    fn put_back(&self) -> Vec<String> {
        let old = self.file("old");
        let Ok(version) = fs::read_to_string(old.join("whole")) else {
            return vec!["nothing was saved".into()];
        };
        let (saved, program) = (program_in(&old), program_in(&self.programs));
        if same(&saved, &program) && self.windows.is_set(&program) && self.runs_again(&version, 3) {
            return Vec::new();
        }
        // Whatever goes wrong, the rest is done: this computer should have a program that runs.
        let wrong = [
            self.windows.stop(),
            self.put(&saved, &program).map_err(|e| e.to_string()),
            self.windows.start(&program),
        ];
        let mut wrong: Vec<String> = wrong.into_iter().filter_map(Result::err).collect();
        let until = Instant::now() + self.patience.proof;
        while wrong.is_empty() && !self.runs_again(&version, 1) {
            if Instant::now() > until {
                wrong.push("it does not start".into());
            }
        }
        wrong
    }

    fn take_over(&self) -> io::Result<()> {
        self.put(&program_in(&self.programs), &job_in(&self.programs))?;
        self.gone.set(true);
        Ok(())
    }

    fn program(&self) -> Option<Program> {
        serde_json::from_str(&self.windows.says()?).ok()
    }

    fn is_our_service_there(&self) -> bool {
        let patience = self.patience.answer;
        self.ours.is_our_service_there(self.curl(), patience)
    }
}

#[cfg(all(test, unix))]
mod tests;
