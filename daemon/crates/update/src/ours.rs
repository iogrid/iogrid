//! A new version where our own signature says whose it is ([`crate::signed`]): the one address it
//! comes from, and what is looked at before it may run. Linux and Windows do this in the same way.

use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use crate::signed::{self, Keys, Listed, LIST, LONGEST, SIGNATURE};
use crate::tools::{self, files_in, remove, rename, words_of};
use crate::{No, Version};

#[cfg(all(feature = "update-kit", not(debug_assertions)))]
compile_error!("update-kit is for a trial, not for a release");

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

/// Whether this program would take a new version. One that was built without our key does not.
pub fn takes_updates() -> bool {
    !Keys::of_this_build().is_empty()
}

/// The name of the program in a folder.
pub fn program_in(folder: &Path) -> PathBuf {
    folder.join(format!("iogridd{}", std::env::consts::EXE_SUFFIX))
}

/// Whose versions this computer takes, and from where.
#[derive(Debug, Clone)]
pub struct Ours {
    /// Who may sign them.
    pub keys: Keys,
    system: String,
    releases: String,
    service: String,
}

impl Ours {
    /// What this program was built with.
    pub fn of_this_build() -> Self {
        Self::new(Keys::of_this_build(), signed::system())
    }

    /// Versions with a list of one of `keys`, and in it the program for `system`.
    pub fn new(keys: Keys, system: String) -> Self {
        Self {
            keys,
            system,
            releases: kit("IOGRID_KIT_RELEASES", RELEASES),
            service: kit("IOGRID_KIT_SERVICE", SERVICE),
        }
    }

    /// Get a file of this version. One that is larger does not fill the disk: what loads it ends
    /// then. `curl` makes the call for a file of at most so many bytes.
    fn get(
        &self,
        version: Version,
        name: &str,
        most: u64,
        part: &Path,
        curl: &impl Fn(u64) -> Command,
    ) -> Result<(), No> {
        let address = format!("{}/v{version}/{name}", self.releases);
        let got = tools::load(|| curl(most), PROTOCOL, &address, most, part);
        if part.metadata().is_ok_and(|it| it.len() > most) {
            return Err(No::Refused(format!("{name} is larger than it may be")));
        }
        got
    }

    /// What the list of this version says of the program for this computer, if the list is here
    /// and ours.
    fn listed(&self, version: Version, folder: &Path) -> Result<Listed, No> {
        if self.keys.is_empty() {
            return Err(No::Refused("this build does not update itself".into()));
        }
        let read = |name: &str| fs::read(folder.join(name));
        let (Ok(list), Ok(signature)) = (read(LIST), read(SIGNATURE)) else {
            return Err(No::Later("it is not here".into()));
        };
        self.keys
            .program(&list, &signature, version, &self.system)
            .map_err(No::Refused)
    }

    /// Fetch this version into its folder, which lies in the one of the job. The list first, and
    /// only what a list of ours says.
    pub fn load(
        &self,
        version: Version,
        job: &Path,
        curl: impl Fn(u64) -> Command,
    ) -> Result<(), No> {
        let folder = job.join(version.to_string());
        // Of other versions nothing is needed any more.
        for file in files_in(job) {
            let name = file.file_name().unwrap_or_default().to_string_lossy();
            if name.parse::<Version>().is_ok() && file != folder {
                remove(&file)?;
            }
        }
        if !self.keys.is_empty() {
            fs::create_dir_all(&folder)?;
            for name in [LIST, SIGNATURE] {
                let new = folder.join("new");
                remove(&new)?;
                self.get(version, name, LONGEST, &new, &curl)?;
                rename(&new, &folder.join(name))?;
            }
        }
        let its = self.listed(version, &folder)?;
        let part = folder.join("part");
        self.get(version, &its.name, its.size, &part, &curl)?;
        Ok(rename(&part, &program_in(&folder))?)
    }

    /// First whose the list is, then whether the program is the one in it. Only then it may say
    /// itself which version it is, and whether it runs here at all. `call` calls a program.
    pub fn check(
        &self,
        version: Version,
        job: &Path,
        call: impl Fn(&Path) -> Command,
        patience: Duration,
    ) -> Result<PathBuf, No> {
        let refused = |why: String| Err(No::Refused(why));
        let folder = job.join(version.to_string());
        let its = self.listed(version, &folder)?;
        let program = program_in(&folder);
        if !program.exists() {
            return Err(No::Later("it is not here".into()));
        }
        if let Err(why) = its.is(&program)? {
            return refused(why);
        }
        #[cfg(unix)]
        fs::set_permissions(
            &program,
            std::os::unix::fs::PermissionsExt::from_mode(0o755),
        )?;
        let mut asks = call(&program);
        asks.arg("version");
        let words = match words_of(asks, patience) {
            Ok(words) => words,
            Err(why) => return refused(format!("it does not run on this computer: {why}")),
        };
        if !words.starts_with(&format!("iogridd {version} ")) {
            let it = words.lines().next().unwrap_or_default();
            return refused(format!("it is another version: {it}"));
        }
        // It would be the last one that comes here.
        let mut asks = call(&program);
        asks.args(["update-host", "--can"]);
        if let Err(why) = words_of(asks, patience) {
            return refused(why);
        }
        Ok(folder)
    }

    /// Whether this computer reaches our service without iogridd.
    pub fn is_our_service_there(&self, curl: Command, patience: Duration) -> bool {
        tools::is_there(curl, PROTOCOL, &self.service, patience)
    }
}

/// In a trial (`installer/test/updates.sh` and `updates.ps1`) the environment says something else.
/// A release knows only what stands here.
fn kit(name: &str, usual: &str) -> String {
    let other = std::env::var(name).ok();
    let other = other.filter(|_| cfg!(feature = "update-kit"));
    other.unwrap_or_else(|| usual.into())
}
