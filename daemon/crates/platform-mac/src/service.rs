//! The service that `installer/install.sh` sets up on a Mac.
//!
//! iogridd is a LaunchDaemon in an account of its own, not an agent of the person: so it
//! runs with the screen locked and with nobody signed in, macOS gives its virtual machines
//! their keys, and what runs there for others is never one step away from the files of a
//! person (docs/adr/0001-ios-build-isolation.md, Addendum 15). A second service starts the
//! virtual machines, because macOS gives those keys only to what launchd itself starts.

use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::Duration;

/// The services: the one of root that updates iogridd, first because it could start the others
/// again; iogridd itself, the one that starts virtual machines, and the one of root that gets
/// the tools for them.
pub const LABELS: [&str; 4] = [
    "org.iogrid.update",
    "org.iogrid.daemon",
    "org.iogrid.vm-host",
    "org.iogrid.tools",
];
/// What launchd reads for iogridd.
pub const SERVICE_FILE: &str = "/Library/LaunchDaemons/org.iogrid.daemon.plist";
/// The state folder that the installer gives them.
pub const STATE_DIR: &str = "/private/var/iogrid";
/// Account and group of both.
pub const ACCOUNT: &str = "_iogrid";
/// Its log, which administrators may read.
pub const LOG_FILE: &str = "/private/var/log/iogrid/iogridd.log";
/// The number of the group of the administrators.
pub const ADMINS: u32 = 80;
/// What the person may see: the folder belongs to root, and `run` in it to the service.
pub(crate) const PUBLIC: &str = "/Library/Application Support/iogrid";
const LOGS: &str = "/private/var/log/iogrid";
/// The icon at the top of the screen. The package brings it, or an update.
pub(crate) const APP: &str = "/Applications/iogridd.app";
/// What launchd knows of it, in the session of the person.
#[cfg(unix)]
pub(crate) const ICON_LABEL: &str = "io.iogrid.statusbar";
/// The VPN, which has a package of its own (`installer/macos/vpn`) and the same icon.
const VPN: &str = "/Library/LaunchDaemons/io.iogrid.vpn.plist";

/// Files of iogridd in the folder `~/.iogrid` of a person, where older versions ran. The
/// person's own files may lie beside them.
const FILES: [&str; 10] = [
    "config.toml",
    "cert.pem",
    "key.pem",
    "bearer.txt",
    "wg.key",
    "signing.key",
    "provider_id",
    "adopted-from",
    "paused",
    "run/iogridd.sock",
];
const FOLDERS: [&str; 2] = ["run", "ios-builds"];
/// What else the service has in its state folder. That is also the home of its account, and
/// the last two are what macOS puts there. `installer/install.sh` has all these names too.
const OF_THE_SERVICE: [&str; 23] = [
    // Help with signing in (the crate sign-in-help).
    "sign-in-help.json",
    "connect.json",
    "iogridd.log",
    "update-wanted",
    "vm.sock",
    // Only on Linux.
    "program.sock",
    "ios-image",
    "tart",
    "tart-incoming",
    // Our own programs for AI and their models, and what this Mac went down with (the crate workload-ai).
    "ai",
    "ai-marks",
    // The yes to sharing the internet of this home, which a new installation may not find (the core's `sharing`).
    "share-internet-yes",
    "share-internet-limits.json",
    "share-internet-asks-again",
    "share-my-internet",
    "share-my-internet-limits.json",
    "share-my-internet-month.json",
    // The yes to the person's own devices, which a new installation may not find either, and the devices that
    // came (the crates line and home-vpn). The last one is there while the second is written.
    "own-devices",
    "own-devices.json",
    "own-devices.new",
    NOTE,
    "Library",
    ".CFUserTextEncoding",
];

/// What the person keeps is named in it, in the state folder and, for everybody to read, in [`PUBLIC`].
const NOTE: &str = "kept.json";

/// What stays of a state folder when the service goes.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Stays {
    /// From the state folder on.
    pub places: Vec<PathBuf>,
    /// The text of its note, for the next installation.
    pub note: String,
}

/// The command of iogridd that takes away what an older version left in the account that it
/// runs in.
pub const CLEAN_UP: &str = "clean-up";
/// Its exit code when there was nothing.
pub const NOTHING: i32 = 3;
/// The exit code of `remove-service` when all is gone but the account. The app goes on then (vpn/grow/remove.go).
pub const ONLY_THE_ACCOUNT: i32 = 4;

/// Where the person's `iogridd` and the menu bar app reach the service.
pub fn socket() -> PathBuf {
    Path::new(PUBLIC).join("run/iogridd.sock")
}

/// Holds the number of the person who installed iogridd.
pub fn installed_by() -> PathBuf {
    Path::new(PUBLIC).join("installed-by")
}

/// This Mac, or the folder that stands for it in a test.
#[derive(Debug, Clone)]
pub struct Mac {
    root: PathBuf,
    owner_of: fn(&Path) -> Option<Owner>,
}

impl Default for Mac {
    fn default() -> Self {
        Self {
            root: PathBuf::new(),
            owner_of,
        }
    }
}

/// Whose a file or a folder is, and who else may change it.
#[derive(Debug, Clone, Copy)]
struct Owner {
    uid: u32,
    gid: u32,
    others: bool,
}

/// A link counts itself, not where it leads, and it has no rights of its own.
#[cfg(unix)]
fn owner_of(path: &Path) -> Option<Owner> {
    use std::os::unix::fs::MetadataExt;
    let it = std::fs::symlink_metadata(path).ok()?;
    Some(Owner {
        uid: it.uid(),
        gid: it.gid(),
        others: !it.is_symlink() && it.mode() & 0o022 != 0,
    })
}

#[cfg(not(unix))]
fn owner_of(_: &Path) -> Option<Owner> {
    None
}

/// Who can put something else in the place of a folder, or of one above it.
#[derive(Debug, PartialEq, Eq)]
enum Whose {
    /// Only root.
    Root,
    /// This account, by its number and that of its group.
    Account(u32, u32),
    /// More than one account, in this folder of root.
    Others(PathBuf),
}

impl Mac {
    /// The one in this folder.
    #[cfg(all(test, target_os = "linux"))]
    pub(crate) fn in_a_test(root: &Path) -> Self {
        Self {
            root: root.into(),
            owner_of,
        }
    }

    pub(crate) fn at(&self, path: impl AsRef<Path>) -> PathBuf {
        if self.root.as_os_str().is_empty() {
            return path.as_ref().to_path_buf();
        }
        self.root
            .join(path.as_ref().strip_prefix("/").unwrap_or(path.as_ref()))
    }

    pub(crate) fn call(&self, program: &str, args: &[&str]) -> Command {
        let mut command = Command::new(self.at(program));
        command.args(args).stdin(Stdio::null());
        command
    }

    pub(crate) fn works(&self, program: &str, args: &[&str]) -> bool {
        let mut command = self.call(program, args);
        let status = command.stdout(Stdio::null()).stderr(Stdio::null()).status();
        status.is_ok_and(|s| s.success())
    }

    /// What `dscl` knows, for example the `UniqueID` of `/Users/_iogrid`.
    fn known(&self, who: &str, key: &str) -> Option<String> {
        let out = self
            .call("/usr/bin/dscl", &[".", "-read", who, key])
            .output();
        let out = out.ok().filter(|out| out.status.success())?;
        let text = String::from_utf8_lossy(&out.stdout).into_owned();
        Some(
            text.strip_prefix(key)?
                .strip_prefix(':')?
                .trim()
                .to_string(),
        )
    }

    /// The number of the account of the service. The installer makes it with one of 450 to 499
    /// and without a shell, and refuses another one of that name. There is one Mac or another
    /// where macOS gave it a number for a person; the installer keeps that one.
    pub fn account(&self) -> Option<u32> {
        let user = format!("/Users/{ACCOUNT}");
        let id = self.known(&user, "UniqueID")?.parse().ok()?;
        let closed = self.known(&user, "UserShell").as_deref() == Some("/usr/bin/false");
        (id >= 450 && closed).then_some(id)
    }

    fn label_files(&self) -> [PathBuf; LABELS.len()] {
        LABELS.map(|l| self.at(format!("/Library/LaunchDaemons/{l}.plist")))
    }

    /// Whether anything of the service is here.
    pub fn has_service(&self) -> bool {
        let here = |path: &PathBuf| path.exists();
        self.label_files().iter().any(here)
            || self.at(PUBLIC).exists()
            || self
                .known(&format!("/Users/{ACCOUNT}"), "UniqueID")
                .is_some()
    }

    /// The icon stays as long as the VPN does.
    fn has_vpn(&self) -> bool {
        self.at(VPN).exists()
    }

    /// Take the service away: its processes, its folder `state`, its log, its account and
    /// its group. This needs root. `say` gets what is gone. An error names what is left. The account alone is no
    /// error, because no second try would end otherwise: what comes back then says how the person deletes it.
    ///
    /// `stays` finds what the person keeps, as soon as nothing works on it any more. Before anything is deleted the
    /// note about it is on the disk, twice. So whatever stops this in the middle, nothing that he keeps is gone or
    /// forgotten, and the same once more ends it.
    pub fn remove_service(
        &self,
        state: &Path,
        stays: &dyn Fn(&Path) -> Result<Option<Stays>, String>,
        say: &mut dyn FnMut(String),
    ) -> Result<Option<String>, String> {
        let mut left = Vec::new();
        // Its name stands in its file only.
        let updater = self.updater();
        for label in LABELS {
            self.end_service(label)?;
            // What it has started has a group of its own, so launchd leaves it.
            if let Some(program) = updater.as_ref().filter(|_| label == LABELS[0]) {
                let started = format!("{}/", program.with_file_name("update").display());
                self.works("/usr/bin/pkill", &["-KILL", "-f", &started]);
            }
        }
        let ours = self.account();
        self.end_account()?;
        let keep = self.keep(state, stays)?;
        for file in self.label_files() {
            remove(&file, &mut left);
        }
        if let Some(program) = updater {
            remove(&program.with_file_name("update"), &mut left);
            remove(&program, &mut left);
        }
        say("removed the service".into());
        self.empty(state, &keep, &mut left, say);
        for folder in [PUBLIC, LOGS, APP] {
            if folder == APP && self.has_vpn() {
                continue;
            }
            let folder = &self.at(folder);
            if folder.exists() && remove_but(folder, &keep, &mut left) {
                say(format!("removed {}", folder.display()));
            }
        }
        let user = format!("/Users/{ACCOUNT}");
        let mut account = None;
        if ours.is_some() {
            if self.remove_account() {
                say(format!("removed the account and the group {ACCOUNT}"));
            } else {
                // Root is not enough for that, for example over ssh.
                account = Some(format!(
                    "the account {ACCOUNT}, which macOS lets nobody delete from here. It has no \
                     password and no shell. To delete it, type in the Terminal of this Mac: \
                     sudo dscl . -delete /Users/{ACCOUNT}; sudo dscl . -delete /Groups/{ACCOUNT}"
                ));
            }
        } else if self.known(&user, "UniqueID").is_some() {
            say(format!(
                "the account {ACCOUNT} is not one of iogrid, so it stays"
            ));
        }
        if left.is_empty() {
            return Ok(account.map(|it| format!("what is left is {it}")));
        }
        left.extend(account);
        Err(format!("this could not be removed: {}", left.join(", ")))
    }

    /// Write down what stays, and name it from the top of the disk on. From now on root alone gets into the state
    /// folder: the account goes, and its number may be given to somebody else.
    fn keep(
        &self,
        state: &Path,
        stays: &dyn Fn(&Path) -> Result<Option<Stays>, String>,
    ) -> Result<Vec<PathBuf>, String> {
        let state = self.at(state);
        let Some(Stays { places, note }) = stays(&state)? else {
            return Ok(Vec::new());
        };
        let nothing = |why: String| {
            format!("nothing was deleted, because what you keep has to be safe first: {why}")
        };
        if self.whose(state.parent().unwrap_or(&state)) != Whose::Root {
            return Err(nothing(format!(
                "others than root can change a folder above {}",
                state.display()
            )));
        }
        let public = self.at(PUBLIC);
        let write = || {
            write_down(&state.join(NOTE), &note, 0o600)?;
            std::fs::create_dir_all(&public)?;
            write_down(&public.join(NOTE), &note, 0o644)
        };
        let before = owner_of(&state);
        if let Err(e) = give(&state, 0, 0, 0o700).and_then(|()| write()) {
            // The service may start again with the Mac.
            if let Some(it) = before {
                let _ = give(&state, it.uid, it.gid, 0o700);
            }
            return Err(nothing(e.to_string()));
        }
        let mut keep: Vec<_> = places.iter().map(|place| state.join(place)).collect();
        keep.extend([state.join(NOTE), public.join(NOTE)]);
        Ok(keep)
    }

    /// Stop it, and wait until launchd knows it no more.
    pub(crate) fn end_service(&self, label: &str) -> Result<(), String> {
        let name = format!("system/{label}");
        let _ = self.works("/bin/launchctl", &["bootout", &name]);
        // It first deletes the virtual machines of its builds.
        soon(if cfg!(test) { 1 } else { 60 }, || !self.is_loaded(label))
            .then_some(())
            .ok_or_else(|| format!("the service {label} does not end; run this again"))
    }

    /// Whether launchd knows it.
    pub(crate) fn is_loaded(&self, label: &str) -> bool {
        self.works("/bin/launchctl", &["print", &format!("system/{label}")])
    }

    /// End what else runs in the account of the service: a virtual machine outlives it when it
    /// was killed.
    pub(crate) fn end_account(&self) -> Result<(), String> {
        let Some(id) = self.account().map(|id| id.to_string()) else {
            return Ok(());
        };
        let none = || {
            self.works("/usr/bin/pkill", &["-KILL", "-U", &id]);
            !self.works("/usr/bin/pgrep", &["-U", &id])
        };
        soon(20, none)
            .then_some(())
            .ok_or_else(|| format!("a program of {ACCOUNT} does not end; run this again"))
    }

    /// The program that updates iogridd. The installer has put it beside iogridd.
    fn updater(&self) -> Option<PathBuf> {
        let file = std::fs::read_to_string(&self.label_files()[0]).ok()?;
        let end = format!("/{}</string>", crate::update::PROGRAM);
        let line = file.lines().find(|line| line.ends_with(&end))?;
        let path = line.trim().strip_prefix("<string>")?;
        Some(self.at(path.strip_suffix("</string>")?))
    }

    /// Take what is iogridd's out of its state folder, and the folder too, unless somebody
    /// has put something else into it. As the installer, root does this only below folders that
    /// nobody else can change.
    fn empty(
        &self,
        state: &Path,
        keep: &[PathBuf],
        left: &mut Vec<String>,
        say: &mut dyn FnMut(String),
    ) {
        let state = self.at(state);
        let above = state.parent().unwrap_or(&state);
        if state.symlink_metadata().is_ok() && self.whose(above) != Whose::Root {
            left.push(format!(
                "{} (others than root can change a folder above it)",
                state.display()
            ));
            return;
        }
        let Ok(entries) = std::fs::read_dir(&state) else {
            return;
        };
        let mut others = Vec::new();
        for entry in entries.flatten() {
            let name = entry.file_name().to_string_lossy().into_owned();
            if is_ours(&name) {
                remove_but(&entry.path(), keep, left);
            } else {
                others.push(name);
            }
        }
        let shown = state.display();
        if std::fs::remove_dir(&state).is_ok() {
            return say(format!("removed {shown}"));
        }
        if keep.is_empty() {
            // It was closed for everybody but the account that goes now.
            open_for_all(&state);
            say(format!(
                "removed what iogridd had in {shown}. The folder stays"
            ));
        } else {
            say(format!(
                "what you keep stays in {shown}, and root alone can open it"
            ));
        }
        if !others.is_empty() {
            say(format!(
                "in it is what is not iogridd's: {}",
                others.join(", ")
            ));
        }
    }

    fn remove_account(&self) -> bool {
        let (user, group) = (format!("/Users/{ACCOUNT}"), format!("/Groups/{ACCOUNT}"));
        let there = |what: &str, key| self.known(what, key).is_some();
        self.works("/usr/bin/dscl", &[".", "-delete", &user]);
        if there(&user, "UniqueID") {
            // Its group stays with it, so that nobody else gets the number.
            return false;
        }
        if there(&group, "PrimaryGroupID") {
            self.works("/usr/bin/dscl", &[".", "-delete", &group]);
        }
        !there(&group, "PrimaryGroupID")
    }

    /// Take away what older versions left: with `is_home` in the account whose home folder
    /// that is, otherwise in this state folder. Returns whether there was anything.
    ///
    /// Root does not do it itself where a person can put a link, because it would follow
    /// that. It starts `program`, which is iogridd, in the account of that person. `me` is
    /// the number of the account that this runs in.
    #[cfg(unix)]
    pub fn clean_up(
        &self,
        folder: &Path,
        is_home: bool,
        me: u32,
        program: &Path,
        say: &mut dyn FnMut(String),
    ) -> std::io::Result<bool> {
        let shown = folder.display();
        let error = |why: String| Err(std::io::Error::other(why));
        let whose = if me == 0 {
            self.whose(folder)
        } else {
            Whose::Root
        };
        let account = match whose {
            Whose::Root => {
                let mut left = Vec::new();
                let found = if is_home {
                    self.remove_agent(folder, me, &mut left, say)
                } else {
                    self.remove_files(folder, me, &mut left, say)
                };
                if left.is_empty() {
                    return Ok(found);
                }
                return error(format!(
                    "this could not be removed: {0}. It is not needed any more. To delete it: sudo rm -r {0}",
                    left.join(" ")
                ));
            }
            Whose::Account(uid, gid) => (uid, gid),
            Whose::Others(place) => {
                return error(format!(
                    "others than root can change {}, so root removes nothing in {shown}. Run this without sudo",
                    place.display()
                ))
            }
        };
        let done = in_account(program, folder, is_home, account).status()?;
        match done.code() {
            Some(0) => Ok(true),
            Some(NOTHING) => Ok(false),
            _ => error(format!("cleaning up in {shown} ended with {done}")),
        }
    }

    fn whose(&self, folder: &Path) -> Whose {
        for place in way_to(folder) {
            match (self.owner_of)(&place) {
                Some(it) if it.uid != 0 => return Whose::Account(it.uid, it.gid),
                Some(it) if it.others => return Whose::Others(place),
                _ => {}
            }
        }
        Whose::Root
    }

    /// Whether this folder, or one above it, belongs to a person. sudo keeps `HOME` on a Mac,
    /// and what root writes there the person may not be able to delete.
    pub fn is_of_a_person(&self, folder: &Path) -> bool {
        // Accounts of macOS and of services have lower numbers, and so should the one of ours.
        match self.whose(folder) {
            Whose::Account(uid @ 500.., _) => self.account() != Some(uid),
            _ => false,
        }
    }

    /// Take away what older versions left in the account of a person, and what this one has
    /// there ([`crate::agent`] and the icon), but nothing that is not iogridd's. What stays goes
    /// into `left`. Returns whether there was anything.
    #[cfg(unix)]
    fn remove_agent(
        &self,
        home: &Path,
        uid: u32,
        left: &mut Vec<String>,
        say: &mut dyn FnMut(String),
    ) -> bool {
        let mut found = false;
        let agents = self.real(&home.join("Library/LaunchAgents"), uid);
        for name in [
            "org.iogrid.daemon",
            "io.iogrid.daemon",
            "org.iogrid",
            crate::agent::LABEL,
            ICON_LABEL,
        ] {
            let Some(agents) = &agents else { break };
            let file = agents.join(format!("{name}.plist"));
            if !file.exists() || (name == ICON_LABEL && self.has_vpn()) {
                continue;
            }
            found = true;
            // One of them does not have the name of its file.
            let label = if name == "org.iogrid" {
                "org.iogrid.iogridd"
            } else {
                name
            };
            self.works(
                "/bin/launchctl",
                &["bootout", &format!("gui/{uid}/{label}")],
            );
            if remove(&file, left) {
                say(format!("removed {}", file.display()));
            }
        }
        self.remove_files(&home.join(".iogrid"), uid, left, say) || found
    }

    /// A folder by its real name. A person may have it on another disk. But what a link leads
    /// to in the account of somebody else is not iogridd's, whatever its name is: then None.
    #[cfg(unix)]
    fn real(&self, folder: &Path, me: u32) -> Option<PathBuf> {
        let there = folder.canonicalize().ok()?;
        let is_mine = || (self.owner_of)(&there).is_some_and(|it| it.uid == me);
        (there == folder || is_mine()).then_some(there)
    }

    /// Take iogridd's own files out of a folder of the account `me`, where others may lie too.
    /// What cannot be removed goes into `left`. Returns whether there were any.
    #[cfg(unix)]
    fn remove_files(
        &self,
        folder: &Path,
        me: u32,
        left: &mut Vec<String>,
        say: &mut dyn FnMut(String),
    ) -> bool {
        use std::io::ErrorKind::{NotFound, PermissionDenied};
        let is_closed = |e: &std::io::Error| e.kind() == PermissionDenied;
        let link = folder;
        let Some(folder) = self.real(link, me) else {
            let there = link.canonicalize();
            let nothing = there.as_ref().is_err_and(|e| e.kind() == NotFound);
            return match there.or_else(|_| link.read_link()) {
                Ok(there) if !link.is_symlink() => {
                    say(stays(link, &there));
                    false
                }
                Ok(there) => {
                    if std::fs::remove_file(link).is_err() {
                        left.push(in_quotes(link));
                    } else if nothing {
                        say(format!("removed the link {}", link.display()));
                    } else {
                        say(format!("removed the link: {}", stays(link, &there)));
                    }
                    true
                }
                Err(e) if is_closed(&e) => {
                    left.push(in_quotes(link));
                    true
                }
                Err(_) => false,
            };
        };
        if std::fs::read_dir(&folder).is_err_and(|e| is_closed(&e)) {
            // Nobody knows what is in it.
            left.push(in_quotes(&folder));
            return true;
        }
        let before = left.len();
        let mut gone = false;
        let mut try_it = |path: &Path, removed: std::io::Result<()>| match removed {
            Ok(()) => gone = true,
            Err(_) if path.symlink_metadata().is_ok() => left.push(in_quotes(path)),
            Err(_) => {}
        };
        // First the links among them, so that no name below leads out of this folder.
        for name in FOLDERS {
            let inside = folder.join(name);
            if inside.is_symlink() {
                try_it(&inside, std::fs::remove_file(&inside));
            }
        }
        for name in FILES {
            let file = folder.join(name);
            try_it(&file, std::fs::remove_file(&file));
        }
        for name in FOLDERS {
            let inside = folder.join(name);
            if name == "run" {
                // Something of somebody else may be in it.
                let _ = std::fs::remove_dir(inside);
            } else {
                try_it(&inside, std::fs::remove_dir_all(&inside));
            }
        }
        if left.len() > before {
            return true;
        }
        if gone && std::fs::remove_dir(&folder).is_ok() {
            if link.is_symlink() {
                let _ = std::fs::remove_file(link);
            }
            say(format!("removed {}", folder.display()));
        } else if gone {
            say(format!(
                "removed what iogridd had in {}; other files are there, and they stay",
                folder.display()
            ));
        }
        gone
    }
}

/// All folders above this one and itself, from the top, also where each link on the way leads.
fn way_to(folder: &Path) -> Vec<PathBuf> {
    let above = folder.parent();
    let mut way = above.map(way_to).unwrap_or_default();
    way.push(folder.to_owned());
    // At the end of one that leads to nothing yet somebody can still make something. One that
    // leads in a circle has no end, and the system says so with another error.
    let ends = |e: std::io::Error| e.kind() == std::io::ErrorKind::NotFound;
    if folder.is_symlink() && folder.metadata().map_or_else(ends, |_| true) {
        if let (Some(above), Ok(to)) = (above, folder.read_link()) {
            way.extend(way_to(&above.join(to)));
        }
    }
    way
}

/// `program`, which is iogridd, cleans up in the account of a person: in the home folder, or
/// in this state folder.
#[cfg(unix)]
fn in_account(program: &Path, folder: &Path, is_home: bool, (uid, gid): (u32, u32)) -> Command {
    use std::os::unix::process::CommandExt;
    let mut again = Command::new(program);
    // Only what is named here, and not what the variable of whoever runs this names.
    again.current_dir("/").env_remove("IOGRID_STATE_DIR");
    if is_home {
        again.env("HOME", folder);
    } else {
        again.arg("--state-dir").arg(folder);
    }
    again.arg(CLEAN_UP).uid(uid).gid(gid);
    again
}

/// Whether something of this name in the state folder is iogridd's. A file that is being
/// written has an ending, `.tmp.<process>` from iogridd and `.back` from the installer.
fn is_ours(name: &str) -> bool {
    let name = name.split(".tmp.").next().unwrap_or(name);
    let name = name.strip_suffix(".back").unwrap_or(name);
    let mut ours = FILES.iter().chain(&FOLDERS).chain(&OF_THE_SERVICE);
    ours.any(|n| *n == name)
}

/// Whether it is gone now.
fn remove(path: &Path, left: &mut Vec<String>) -> bool {
    let removed = if path.is_dir() {
        std::fs::remove_dir_all(path)
    } else {
        std::fs::remove_file(path)
    };
    let gone = removed.is_ok() || !path.exists();
    if !gone {
        left.push(in_quotes(path));
    }
    gone
}

/// The same, without what is in `keep`. Returns whether nothing of it is left. No link is followed on the way down.
fn remove_but(path: &Path, keep: &[PathBuf], left: &mut Vec<String>) -> bool {
    if keep.iter().any(|kept| path.starts_with(kept)) {
        return false;
    }
    if !keep.iter().any(|kept| kept.starts_with(path)) {
        return remove(path, left);
    }
    let entries = match std::fs::read_dir(path) {
        Ok(entries) if !path.is_symlink() => entries,
        _ => return false,
    };
    for entry in entries.flatten() {
        remove_but(&entry.path(), keep, left);
    }
    false
}

/// Whole or not at all, and on the disk before this returns.
fn write_down(path: &Path, text: &str, mode: u32) -> std::io::Result<()> {
    use std::io::Write;
    let new = path.with_extension("json.tmp.new");
    let _ = std::fs::remove_file(&new);
    let write = || {
        let mut file = std::fs::File::create_new(&new)?;
        #[cfg(unix)]
        file.set_permissions(std::os::unix::fs::PermissionsExt::from_mode(mode))?;
        #[cfg(not(unix))]
        let _ = mode;
        file.write_all(text.as_bytes())?;
        file.sync_all()?;
        std::fs::rename(&new, path)
    };
    if let Err(e) = write() {
        let _ = std::fs::remove_file(&new);
        return Err(e);
    }
    #[cfg(unix)]
    std::fs::File::open(path.parent().unwrap_or(path))?.sync_all()?;
    Ok(())
}

/// The line about a folder that is not iogridd's.
#[cfg(unix)]
fn stays(folder: &Path, there: &Path) -> String {
    format!(
        "{} leads to {}, in another account, and all that is there stays",
        folder.display(),
        there.display()
    )
}

/// As a person can copy it into a command.
fn in_quotes(path: &Path) -> String {
    format!("'{}'", path.display())
}

#[cfg(unix)]
fn open_for_all(folder: &Path) {
    use std::os::unix::fs::PermissionsExt;
    // Only root may give it away.
    let _ = std::os::unix::fs::chown(folder, Some(0), Some(0));
    let _ = std::fs::set_permissions(folder, std::fs::Permissions::from_mode(0o755));
}

#[cfg(not(unix))]
fn open_for_all(_: &Path) {}

#[cfg(unix)]
fn give(folder: &Path, uid: u32, gid: u32, mode: u32) -> std::io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    // Only root may, and no test is root.
    if !cfg!(test) {
        std::os::unix::fs::chown(folder, Some(uid), Some(gid))?;
    }
    std::fs::set_permissions(folder, std::fs::Permissions::from_mode(mode))
}

#[cfg(not(unix))]
fn give(_: &Path, _: u32, _: u32, _: u32) -> std::io::Result<()> {
    Ok(())
}

fn soon(seconds: u32, done: impl Fn() -> bool) -> bool {
    for _ in 0..seconds * 4 {
        if done() {
            return true;
        }
        std::thread::sleep(Duration::from_millis(250));
    }
    done()
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    /// Knows an account in the file `account`, and writes down what it is asked.
    const PROGRAM: &str = r#"#!/bin/sh
root=$(dirname "$0"); while [ ! -e "$root/calls" ]; do root=$(dirname "$root"); done
name=$(basename "$0")
echo "$name $*" >> "$root/calls"
case "$name $*" in
  "launchctl print "*) exit 113 ;;
  "pgrep "*) exit 1 ;;
  "dscl . -read /Users/_iogrid UniqueID") sed -n 's/^uid /UniqueID: /p' "$root/account" | grep . ;;
  "dscl . -read /Users/_iogrid UserShell") sed -n 's/^shell /UserShell: /p' "$root/account" | grep . ;;
  "dscl . -read /Groups/_iogrid PrimaryGroupID") sed -n 's/^gid /PrimaryGroupID: /p' "$root/account" | grep . ;;
  "dscl . -delete /Users/_iogrid") [ ! -e "$root/refuse" ] || exit 40; sed -i '/^uid/d; /^shell/d' "$root/account" ;;
  "dscl . -delete /Groups/_iogrid") sed -i /^gid/d "$root/account" ;;
esac
"#;

    struct Test(tempfile::TempDir);

    /// In a test the name of a folder says whose it is: `of-501`, or `open` for one of root
    /// that others can change. All others are root's.
    fn by_name(path: &Path) -> Option<Owner> {
        let name = path.file_name()?.to_str()?;
        path.symlink_metadata().ok()?;
        let uid = name.strip_prefix("of-").map_or(0, |n| n.parse().unwrap());
        Some(Owner {
            uid,
            gid: uid + 1000,
            others: name == "open",
        })
    }

    /// Whoever runs this test is the person.
    fn all_mine(path: &Path) -> Option<Owner> {
        owner_of(path).filter(|it| it.uid != 0)
    }

    impl Test {
        fn new(account: &str) -> Self {
            let test = Self(tempfile::tempdir().unwrap());
            for name in [
                "bin/launchctl",
                "usr/bin/dscl",
                "usr/bin/pkill",
                "usr/bin/pgrep",
            ] {
                test.put_program(name, PROGRAM);
            }
            test.put("calls", "");
            test.put("account", account);
            for name in [
                "Library/LaunchDaemons/org.iogrid.daemon.plist",
                "Library/LaunchDaemons/org.iogrid.vm-host.plist",
                "Library/LaunchDaemons/org.iogrid.tools.plist",
                "Library/LaunchDaemons/com.example.plist",
                "usr/local/iogrid/iogridd",
                "usr/local/iogrid/iogrid-update",
                "usr/local/iogrid/update/0.1.8.pkg",
                "Library/Application Support/iogrid/installed-by",
                "private/var/log/iogrid/iogridd.log",
                "Applications/iogridd.app/Contents/MacOS/iogridd-statusbar",
                "Applications/Another.app/Contents/Info.plist",
                "private/var/iogrid/key.pem",
                "private/var/iogrid/tart/vms/iogridd-image-26.5-one/disk.img",
            ] {
                test.put(name, "");
            }
            test.put(
                "Library/LaunchDaemons/org.iogrid.update.plist",
                "  <array>\n    <string>/usr/local/iogrid/iogrid-update</string>\n",
            );
            test
        }

        fn path(&self, name: &str) -> PathBuf {
            self.0.path().join(name)
        }

        fn put(&self, name: &str, text: &str) {
            std::fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
            std::fs::write(self.path(name), text).unwrap();
        }

        /// What is started is not written by this process: a program that another test
        /// starts in that moment would hold it open, and then it does not start.
        fn put_program(&self, name: &str, text: &str) {
            self.put("program", text);
            let (from, to) = (self.path("program"), self.path(name));
            std::fs::create_dir_all(to.parent().unwrap()).unwrap();
            let copied = Command::new("/bin/cp").arg(from).arg(&to).status().unwrap();
            assert!(copied.success());
            std::fs::set_permissions(to, std::fs::Permissions::from_mode(0o755)).unwrap();
        }

        fn read(&self, name: &str) -> String {
            std::fs::read_to_string(self.path(name)).unwrap()
        }

        fn mac(&self) -> Mac {
            Mac {
                root: self.0.path().into(),
                owner_of: by_name,
            }
        }

        fn remove(&self) -> (Result<(), String>, String) {
            self.remove_and(&|_| Ok(None))
        }

        fn remove_and(
            &self,
            stays: &dyn Fn(&Path) -> Result<Option<Stays>, String>,
        ) -> (Result<(), String>, String) {
            let mut said = String::new();
            let state = Path::new("/private/var/iogrid");
            let mut say = |line: String| said += &(line + "\n");
            let done = self.mac().remove_service(state, stays, &mut say);
            let done = done.map(|account| assert_eq!(account, None));
            (done, said)
        }

        /// All files and links below this folder.
        fn all(&self, folder: &str) -> Vec<String> {
            let mut all = Vec::new();
            let mut folders = vec![self.path(folder)];
            while let Some(folder) = folders.pop() {
                for entry in std::fs::read_dir(folder).into_iter().flatten() {
                    let entry = entry.unwrap();
                    if entry.file_type().unwrap().is_dir() {
                        folders.push(entry.path());
                    } else {
                        let name = entry.path();
                        let name = name.strip_prefix(self.0.path()).unwrap();
                        all.push(name.to_str().unwrap().to_owned());
                    }
                }
            }
            all.sort();
            all
        }
    }

    const OURS: &str = "uid 450\nshell /usr/bin/false\ngid 450\n";

    #[test]
    fn the_service_goes_with_all_that_belongs_to_it() {
        // The second one macOS has numbered like a person.
        for number in ["450", "502"] {
            let test = Test::new(&OURS.replace("450", number));
            assert!(test.mac().has_service());
            let (done, said) = test.remove();
            assert_eq!(done, Ok(()), "{said}");
            assert!(
                said.contains("removed the account and the group _iogrid"),
                "{said}"
            );
            assert_eq!(test.read("account"), "");
            assert!(!test.path("private/var/iogrid").exists());
            assert!(!test.path("private/var/log/iogrid").exists());
            assert!(!test.path("Applications/iogridd.app").exists());
            assert!(test.path("Applications/Another.app").exists());
            assert!(!test.mac().has_service());
            // Of the programs only the one stays that the person has started.
            let programs = std::fs::read_dir(test.path("usr/local/iogrid")).unwrap();
            let programs: Vec<_> = programs.map(|e| e.unwrap().file_name()).collect();
            assert_eq!(programs, ["iogridd"]);
            assert!(test
                .path("Library/LaunchDaemons/com.example.plist")
                .exists());
            let calls = test.read("calls");
            // The services end before their files go, and every program of the account.
            for call in [
                "launchctl bootout system/org.iogrid.update",
                "launchctl bootout system/org.iogrid.daemon",
                "launchctl bootout system/org.iogrid.vm-host",
                "launchctl bootout system/org.iogrid.tools",
                &format!("pkill -KILL -U {number}"),
                // The installer of a new version, which the first service has started.
                "usr/local/iogrid/update/",
            ] {
                assert!(calls.contains(call), "{call}: {calls}");
            }
        }
    }

    const IMAGE: &str = "private/var/iogrid/tart/vms/iogridd-image-26.5-one/disk.img";

    /// A Mac with two images, models and what else there is, of which one image and the models stay.
    fn with_downloads() -> Test {
        let test = Test::new(OURS);
        for name in [
            "tart/vms/iogridd-image-26.4-old/disk.img",
            "tart/cache/OCIs/x",
            "tart-incoming/tmp/half",
            "ios-image/macos-has-started",
            "ios-image/report.json",
            "ai/models/one.gguf",
            "ai-marks/one",
            "share-internet-yes",
            "share-my-internet-month.json",
            "config.toml",
            "Library/Caches/x",
        ] {
            test.put(&format!("private/var/iogrid/{name}"), "");
        }
        test.put(IMAGE, "forty gigabytes");
        test
    }

    fn two(_: &Path) -> Result<Option<Stays>, String> {
        Ok(Some(Stays {
            places: [
                "tart/vms/iogridd-image-26.5-one",
                "ios-image/macos-has-started",
                "ai",
                NOTE,
            ]
            .map(PathBuf::from)
            .into(),
            note: "the note".into(),
        }))
    }

    const WHAT_STAYS: [&str; 5] = [
        "Library/Application Support/iogrid/kept.json",
        "private/var/iogrid/ai/models/one.gguf",
        "private/var/iogrid/ios-image/macos-has-started",
        "private/var/iogrid/kept.json",
        IMAGE,
    ];

    fn what_stays(test: &Test) -> Vec<String> {
        let mut all = test.all("Library/Application Support/iogrid");
        all.extend(test.all("private/var"));
        all
    }

    #[test]
    fn what_he_keeps_stays_where_it_is() {
        let test = with_downloads();
        // A link leads out of the folder. It goes, and not what it leads to.
        test.put("home/mine/two.jpg", "mine");
        let link = test.path("private/var/iogrid/tart/vms/away");
        std::os::unix::fs::symlink(test.path("home/mine"), link).unwrap();
        let plist = "Library/LaunchDaemons/org.iogrid.daemon.plist";
        let before = test.all("private/var");
        // It is asked when nothing works there any more, and nothing is gone yet.
        let (done, said) = test.remove_and(&|state| {
            assert!(test.read("calls").contains("pkill -KILL -U 450"));
            assert!(test.all("private/var") == before && test.path(plist).exists());
            two(state)
        });
        assert_eq!(done, Ok(()), "{said}");
        assert!(said.contains("what you keep stays in "), "{said}");
        assert_eq!(what_stays(&test), WHAT_STAYS);
        assert_eq!(test.read(IMAGE), "forty gigabytes");
        assert_eq!(test.read("home/mine/two.jpg"), "mine");
        for (name, mode) in [
            ("private/var/iogrid", 0o700),
            ("private/var/iogrid/kept.json", 0o600),
            ("Library/Application Support/iogrid/kept.json", 0o644),
        ] {
            let rights = test.path(name).metadata().unwrap().permissions();
            assert_eq!(rights.mode() & 0o777, mode, "{name}");
        }
        assert_eq!(test.read("account"), "");
        assert!(!test.path(plist).exists());

        // The same once more changes nothing, and without a word about it all of it goes.
        assert!(test.mac().has_service());
        assert_eq!(test.remove_and(&two).0, Ok(()));
        assert_eq!(what_stays(&test), WHAT_STAYS);
        assert_eq!(test.remove().0, Ok(()));
        assert_eq!(what_stays(&test), [""; 0]);
        assert!(!test.mac().has_service() && !test.path("private/var/iogrid").exists());
    }

    #[test]
    fn a_stop_in_the_middle_loses_nothing() {
        let all = |test: &Test| {
            let mut all = test.all("private/var/iogrid");
            all.retain(|name| !name.ends_with(NOTE));
            all
        };
        let whole = all(&with_downloads());

        // What works on it does not end, or nobody can say what there is, or write it down: nothing is deleted.
        let test = with_downloads();
        test.put_program("bin/launchctl", "#!/bin/sh\nexit 0\n");
        assert!(test.remove_and(&|_| panic!("too early")).0.is_err());
        assert_eq!(all(&test), whole);
        let test = with_downloads();
        assert!(test.remove_and(&|_| Err("no".into())).0.is_err());
        assert_eq!(all(&test), whole);
        let test = with_downloads();
        test.put("private/var/iogrid/kept.json/in the way", "");
        assert!(test.remove_and(&two).0.is_err());
        std::fs::remove_dir_all(test.path("private/var/iogrid/kept.json")).unwrap();
        assert_eq!(all(&test), whole);
        let plist = "Library/LaunchDaemons/org.iogrid.daemon.plist";
        assert!(test.path(plist).exists(), "it can be tried again");

        // Others can put something else in its place, so nobody can promise anything.
        let test = with_downloads();
        std::fs::rename(test.path("private/var"), test.path("private/open")).unwrap();
        let state = Path::new("/private/open/iogrid");
        let done = test.mac().remove_service(state, &two, &mut |_| {});
        assert!(done.unwrap_err().starts_with("nothing was deleted"));
        assert!(
            test.path(plist).exists()
                && test.path("private/open/iogrid/ai/models/one.gguf").exists()
        );

        // Each step deletes one thing more. After every one of them the notes are there, and the same once more
        // leaves what he keeps and nothing else.
        let steps = [
            "Library/LaunchDaemons",
            "usr/local/iogrid/iogrid-update",
            "private/var/iogrid/Library",
        ];
        for step in steps {
            let test = with_downloads();
            let stopped = test.path(step);
            let kept = test
                .mac()
                .keep(Path::new("/private/var/iogrid"), &two)
                .unwrap();
            remove_but(&stopped, &kept, &mut Vec::new());
            assert!(!stopped.exists());
            assert_eq!(test.read("private/var/iogrid/kept.json"), "the note");
            assert_eq!(test.remove_and(&two).0, Ok(()), "{step}");
            assert_eq!(what_stays(&test), WHAT_STAYS, "{step}");
        }
    }

    #[test]
    fn nothing_to_keep_is_as_it_was_without_a_word() {
        let test = with_downloads();
        let (done, said) = test.remove();
        assert_eq!(done, Ok(()), "{said}");
        assert_eq!(what_stays(&test), [""; 0]);
        assert!(!test.path("private/var/iogrid").exists());
    }

    #[test]
    fn the_icon_stays_as_long_as_the_vpn_does() {
        let test = Test::new(OURS);
        test.put("Library/LaunchDaemons/io.iogrid.vpn.plist", "");
        let icon = "home/Library/LaunchAgents/io.iogrid.statusbar.plist";
        test.put(icon, "");
        let (done, said) = test.remove();
        assert_eq!(done, Ok(()), "{said}");
        let (home, mut left) = (test.path("home"), Vec::new());
        test.mac().remove_agent(&home, 501, &mut left, &mut |_| {});
        assert_eq!(left, [""; 0]);
        assert!(test.path("Applications/iogridd.app").exists());
        assert!(test.path(icon).exists());
        assert!(!test.read("calls").contains("io.iogrid.statusbar"));
        assert!(!test.mac().has_service());
    }

    // Without the right to administer the computer not even root can delete an account.
    #[test]
    fn an_account_that_macos_keeps_is_named_with_the_line_to_type() {
        let test = Test::new(OURS);
        test.put("refuse", "");
        let state = Path::new("/private/var/iogrid");
        let remove = || {
            (test.mac()).remove_service(state, &|_| Ok(None), &mut |line| {
                assert!(!line.contains("removed the account"), "{line}");
            })
        };
        let line = "sudo dscl . -delete /Users/_iogrid; sudo dscl . -delete /Groups/_iogrid";
        // It holds up nothing, however often somebody tries.
        for _ in 0..2 {
            let account = remove().unwrap().unwrap();
            assert!(account.starts_with("what is left is the account _iogrid"));
            assert!(account.ends_with(line), "{account}");
        }
        // All else is gone, and its group still holds the number.
        assert!(!test.path("private/var/iogrid").exists());
        assert_eq!(test.read("account"), OURS);
        // With something else left it is one of two.
        test.put("private/open/iogrid/ai/one", "");
        let state = Path::new("/private/open/iogrid");
        let why = (test.mac()).remove_service(state, &|_| Ok(None), &mut |_| {});
        let why = why.unwrap_err();
        assert!(
            why.starts_with("this could not be removed: ") && why.ends_with(line),
            "{why}"
        );
    }

    #[test]
    fn what_somebody_else_has_in_the_state_folder_stays() {
        let test = Test::new(OURS);
        test.put("private/var/iogrid/photos/one.jpg", "mine");
        test.put("home/mine/two.jpg", "mine");
        for name in [
            "ios-image/now",
            "tart-incoming/x",
            "Library/Caches/x",
            "key.pem.tmp.42",
            "config.toml.back",
        ] {
            test.put(&format!("private/var/iogrid/{name}"), "");
        }
        // Not what it points to.
        let link = test.path("private/var/iogrid/run");
        std::os::unix::fs::symlink(test.path("home/mine"), link).unwrap();
        let state = test.path("private/var/iogrid");
        std::fs::set_permissions(&state, std::fs::Permissions::from_mode(0o700)).unwrap();
        let (done, said) = test.remove();
        assert_eq!(done, Ok(()), "{said}");
        assert!(said.contains("not iogridd's: photos"), "{said}");
        let names = std::fs::read_dir(&state).unwrap();
        let names: Vec<_> = names.map(|e| e.unwrap().file_name()).collect();
        assert_eq!(names, ["photos"]);
        assert_eq!(test.read("private/var/iogrid/photos/one.jpg"), "mine");
        assert_eq!(test.read("home/mine/two.jpg"), "mine");
        assert_eq!(
            state.metadata().unwrap().permissions().mode() & 0o777,
            0o755
        );
    }

    // It refuses a folder with any other name in it.
    #[test]
    fn the_installer_knows_the_same_names() {
        let script = include_str!("../../../../installer/install.sh");
        let line = script.lines().find_map(|l| l.strip_prefix("STATE_NAMES='"));
        let mut theirs: Vec<&str> = line.unwrap().trim_end_matches('\'').split(' ').collect();
        let ours = FILES.iter().chain(&FOLDERS).chain(&OF_THE_SERVICE);
        let mut ours: Vec<&str> = ours.filter(|n| !n.contains('/')).copied().collect();
        theirs.sort_unstable();
        ours.sort_unstable();
        assert_eq!(theirs, ours);
    }

    /// The source of the daemon without its tests.
    fn sources() -> Vec<(PathBuf, String)> {
        let mut folders = vec![Path::new(env!("CARGO_MANIFEST_DIR")).join("..")];
        let mut all = Vec::new();
        while let Some(folder) = folders.pop() {
            for one in std::fs::read_dir(folder).unwrap() {
                let path = one.unwrap().path();
                let name = path.file_name().unwrap().to_str().unwrap();
                if path.is_dir() && !["tests", "examples", "target"].contains(&name) {
                    folders.push(path);
                } else if name.ends_with(".rs") && name != "tests.rs" {
                    let text = std::fs::read_to_string(&path).unwrap();
                    all.push((path, without_tests(&text)));
                }
            }
        }
        all
    }

    fn without_tests(text: &str) -> String {
        let mut rest = String::new();
        let mut lines = text.lines().peekable();
        while let Some(line) = lines.next() {
            let begins = |next: &&str| next.contains("mod ") && next.ends_with('{');
            if (line.starts_with("#[cfg(test") || line.starts_with("#[cfg(all(test"))
                && lines.peek().is_some_and(begins)
            {
                lines.by_ref().find(|line| *line == "}");
            } else {
                rest += line;
                rest.push('\n');
            }
        }
        rest
    }

    fn in_quotes(text: &str) -> Vec<&str> {
        text.split('"').skip(1).step_by(2).collect()
    }

    /// The names behind what stands in the brackets of `state_dir.join(...)`. None or nothing: that cannot be read.
    fn names_of<'a>(
        word: &'a str,
        text: &'a str,
        all: &'a [(PathBuf, String)],
    ) -> Option<Vec<&'a str>> {
        if word.starts_with('"') {
            return Some(in_quotes(word));
        }
        if let Some((_, method)) = word.strip_suffix("()").and_then(|w| w.rsplit_once('.')) {
            let begins = format!("fn {method}(self) -> &'static str {{");
            let (_, body) = all.iter().find_map(|(_, text)| text.split_once(&begins))?;
            return Some(in_quotes(body.split("\n    }\n").next()?));
        }
        let name = word.rsplit("::").next()?.split('[').next()?;
        if name.contains(|c: char| !c.is_ascii_uppercase() && c != '_') {
            return None;
        }
        let value = |text: &'a str, begins: &str| -> Option<Vec<&'a str>> {
            let (_, after) = text.split_once(&format!("{begins}const {name}: "))?;
            let (_, value) = after.split_once('=')?;
            Some(in_quotes(value.split_once(';')?.0))
        };
        if let Some(own) = value(text, "") {
            return Some(own);
        }
        // Several files may have one of this name: the right one is in the module that this file names.
        let from = |(path, its): &'a (PathBuf, String)| {
            let module = format!("{}::", path.file_stem()?.to_str()?);
            let value = value(its, "pub ").or_else(|| value(its, "pub(crate) "))?;
            let is_inside = !value.first()?.starts_with('/');
            is_inside.then(|| (text.contains(&module), value))
        };
        let found: Vec<_> = all.iter().filter_map(from).collect();
        match &found[..] {
            [(_, only)] => Some(only.clone()),
            many => {
                let mut named = many.iter().filter(|(is_named, _)| *is_named);
                let (_, first) = named.next()?;
                named.next().is_none().then(|| first.clone())
            }
        }
    }

    // What the lists forget stays on the Mac after a removal, and a yes among it counts again after the next
    // installation. So this reads in the source what iogridd puts into its folder: each `state_dir.join(...)` and
    // `state.join(...)`.
    #[test]
    fn the_lists_know_every_name_that_the_program_uses() {
        // A word that stands for several names, which are found at their own places.
        let words = [
            ("core/src/kept.rs", "name"),
            ("core/src/lib.rs", "name"),
            ("core/src/sharing.rs", "file"),
            ("platform-mac/src/service.rs", "place"),
        ];
        // Only in a container on Linux, where all of the folder goes at once.
        let never_on_a_mac = ["container-choice", "update"];
        let all = sources();
        let (mut used, mut forgotten) = (std::collections::BTreeSet::new(), Vec::new());
        for (path, text) in &all {
            for (at, join) in text.match_indices(".join(") {
                let before = text[..at].trim_end().trim_end_matches("()");
                let word = |c: char| !c.is_ascii_alphanumeric() && c != '_';
                if !["state", "state_dir"].contains(&before.rsplit(word).next().unwrap()) {
                    continue;
                }
                let inside = &text[at + join.len()..];
                let end = inside.find(')').unwrap();
                // A method without arguments has brackets of its own.
                let end = end + usize::from(inside[..end].ends_with('('));
                let inside = inside[..end].trim();
                let names = names_of(inside, text, &all).unwrap_or_default();
                let is_a_word =
                    |(file, word): &(&str, &str)| path.ends_with(file) && *word == inside;
                if names.is_empty() && !words.iter().any(is_a_word) {
                    forgotten.push(format!("{}: {inside}?", path.display()));
                }
                for name in names {
                    let name = name.split('/').next().unwrap();
                    used.insert(name);
                    if !is_ours(name) && !never_on_a_mac.contains(&name) {
                        forgotten.push(format!("{}: {name}", path.display()));
                    }
                }
            }
        }
        assert!(forgotten.is_empty(), "no list has this: {forgotten:#?}");

        // And it does see them. These come another way: from the installer, from older versions, from home-vpn while it
        // writes, and from macOS.
        let others = [
            "adopted-from",
            "run",
            "run/iogridd.sock",
            "vm.sock",
            "own-devices.new",
            "Library",
            ".CFUserTextEncoding",
        ];
        let ours = FILES.iter().chain(&FOLDERS).chain(&OF_THE_SERVICE);
        let unused: Vec<_> = ours
            .filter(|name| !used.contains(**name) && !others.contains(name))
            .collect();
        assert!(unused.is_empty(), "nothing uses this: {unused:?}");
    }

    #[test]
    fn an_account_of_somebody_else_stays() {
        for account in [
            "uid 502\nshell /bin/zsh\ngid 20\n",
            "uid 460\nshell /bin/zsh\n",
            "uid 300\nshell /usr/bin/false\n",
        ] {
            let test = Test::new(account);
            let (done, said) = test.remove();
            assert_eq!(done, Ok(()));
            assert!(said.contains("so it stays"), "{said}");
            assert_eq!(test.read("account"), account);
            assert!(!test.read("calls").contains("pkill -KILL -U"));
        }
    }

    #[test]
    fn the_files_of_the_person_stay() {
        let test = Test::new("");
        let agents = "home/Library/LaunchAgents";
        for name in FILES {
            test.put(&format!("home/.iogrid/{name}"), "");
        }
        // It signs in the name of this Mac, so it may not be forgotten in the list.
        test.put("home/.iogrid/signing.key", "");
        test.put("home/.iogrid/ios-builds/iogridd-ios-x/a", "");
        test.put("home/.iogrid/id_ed25519", "mine");
        let ours = [
            "org.iogrid.daemon",
            "org.iogrid.sign-in-help",
            "io.iogrid.statusbar",
        ];
        for name in ours.iter().chain(&["com.example"]) {
            test.put(&format!("{agents}/{name}.plist"), "");
        }
        let mut said = String::new();
        let mut say = |line: String| said += &line;
        let mut left = Vec::new();
        let home = test.path("home");
        test.mac().remove_agent(&home, 501, &mut left, &mut say);
        assert_eq!(left, [""; 0]);
        assert!(said.contains("other files are there"), "{said}");
        for name in ours {
            let call = format!("launchctl bootout gui/501/{name}\n");
            assert!(test.read("calls").contains(&call), "{name}");
        }
        let there = |folder: &str| {
            let entries = std::fs::read_dir(test.path(folder)).unwrap();
            let names = entries.map(|e| e.unwrap().file_name().into_string().unwrap());
            names.collect::<Vec<_>>()
        };
        assert_eq!(there("home/.iogrid"), ["id_ed25519"]);
        assert_eq!(there(agents), ["com.example.plist"]);

        // Nothing but ours was in it.
        std::fs::remove_file(test.path("home/.iogrid/id_ed25519")).unwrap();
        test.put("home/.iogrid/key.pem", "");
        let state = test.path("home/.iogrid");
        let again =
            |left: &mut Vec<String>| test.mac().remove_files(&state, 501, left, &mut |_| {});
        assert!(again(&mut left));
        assert!(!again(&mut left));
        assert_eq!(left, [""; 0]);
        assert!(!test.path("home/.iogrid").exists());
    }

    // An older version that was once started with sudo has left files of root.
    #[test]
    fn it_says_what_it_cannot_remove() {
        let test = Test::new("");
        test.put("home/.iogrid/key.pem", "");
        test.put("home/.iogrid/run/iogridd.sock", "");
        let state = test.path("home/.iogrid");
        let clean_up = || {
            let mut say = |line: String| panic!("{line}");
            let done = test
                .mac()
                .clean_up(&test.path("home"), true, 501, Path::new("x"), &mut say);
            done.unwrap_err().to_string()
        };
        let mode = |mode| {
            std::fs::set_permissions(&state, std::fs::Permissions::from_mode(mode)).unwrap();
        };
        // It may only read there. Then the socket goes and the key stays.
        mode(0o555);
        let why = clean_up();
        let key = format!("sudo rm -r '{}'", state.join("key.pem").display());
        assert!(why.ends_with(&key), "{why}");
        // It may not even look.
        mode(0);
        let why = clean_up();
        mode(0o755);
        assert!(
            why.ends_with(&format!("sudo rm -r '{}'", state.display())),
            "{why}"
        );
        assert!(state.join("key.pem").exists());
    }

    #[test]
    fn a_link_of_the_person_to_a_folder_of_somebody_else_leads_nowhere() {
        let clean_up = |test: &Test| {
            let mut said = String::new();
            let mut say = |line: String| said += &(line + "\n");
            let home = test.path("home");
            let done = test
                .mac()
                .clean_up(&home, true, 501, Path::new("x"), &mut say);
            (done.map_err(|e| e.to_string()), said)
        };
        let link = |test: &Test, to: &str, name: &str| {
            let name = test.path(name);
            std::fs::create_dir_all(name.parent().unwrap()).unwrap();
            std::os::unix::fs::symlink(test.path(to), name).unwrap();
        };
        let rights = |test: &Test, name: &str, mode| {
            let mode = std::fs::Permissions::from_mode(mode);
            std::fs::set_permissions(test.path(name), mode).unwrap();
        };
        // The link goes. What it leads to stays, also when this account may delete there, and
        // one line says where that is. No command names anything there.
        for mode in [0o555, 0o755, 0] {
            let test = Test::new("");
            test.put("roots/x/key.pem", "");
            link(&test, "roots/x", "home/.iogrid");
            rights(&test, "roots", mode);
            let (done, said) = clean_up(&test);
            rights(&test, "roots", 0o755);
            assert_eq!(done, Ok(true), "{said}");
            assert_eq!(said.lines().count(), 1, "{said}");
            let there = test.path("roots/x").display().to_string();
            assert!(said.contains(&there) && said.contains("all that is there stays"));
            assert!(!test.path("home/.iogrid").is_symlink());
            assert!(test.path("roots/x/key.pem").exists());
        }
        // On another disk, but the person's own.
        let test = Test::new("");
        test.put("disk/of-501/key.pem", "");
        link(&test, "disk/of-501", "home/.iogrid");
        assert_eq!(clean_up(&test).0, Ok(true));
        assert!(!test.path("disk/of-501").exists());
        assert!(!test.path("home/.iogrid").is_symlink());
        // Something of the person is in it. Then that folder stays, and so does the link.
        test.put("disk/of-501/key.pem", "");
        test.put("disk/of-501/photo", "");
        link(&test, "disk/of-501", "home/.iogrid");
        assert_eq!(clean_up(&test).0, Ok(true));
        assert!(!test.path("home/.iogrid/key.pem").exists());
        assert!(test.path("home/.iogrid/photo").exists());
        // What it says to delete there is a name without the link.
        test.put("disk/of-501/key.pem", "");
        rights(&test, "disk/of-501", 0o555);
        let (done, _) = clean_up(&test);
        rights(&test, "disk/of-501", 0o755);
        let there = test.path("disk/of-501/key.pem");
        let command = format!("sudo rm -r '{}'", there.display());
        assert!(done.unwrap_err().ends_with(&command));
        // It leads to nothing, as after the folder of the service has gone.
        let test = Test::new("");
        link(&test, "gone", "home/.iogrid");
        let (done, said) = clean_up(&test);
        assert!(
            done == Ok(true) && !said.contains("another account"),
            "{said}"
        );
        assert!(!test.path("home/.iogrid").is_symlink());
        assert_eq!(clean_up(&test), (Ok(false), String::new()));
    }

    #[test]
    fn a_link_on_the_way_or_inside_leads_nowhere_either() {
        let test = Test::new("");
        for name in ["key.pem", "iogridd.sock", "org.iogrid.plist"] {
            test.put(&format!("roots/{name}"), "");
        }
        let link = |name: &str| {
            let name = test.path(name);
            std::fs::create_dir_all(name.parent().unwrap()).unwrap();
            std::os::unix::fs::symlink(test.path("roots"), name).unwrap();
        };
        link("home/Library/LaunchAgents");
        link("home/.iogrid/run");
        link("home/.iogrid/ios-builds");
        link("home/on-the-way");
        test.put("home/.iogrid/key.pem", "");
        std::fs::create_dir(test.path("roots/iogrid")).unwrap();
        test.put("roots/iogrid/key.pem", "");
        let mode = |mode| {
            for name in ["roots", "roots/iogrid"] {
                let mode = std::fs::Permissions::from_mode(mode);
                std::fs::set_permissions(test.path(name), mode).unwrap();
            }
        };
        mode(0o555);
        let mut said = String::new();
        let mut say = |line: String| said += &(line + "\n");
        let mac = test.mac();
        let mut clean_up = |folder: &str, is_home| {
            let folder = test.path(folder);
            let done = mac.clean_up(&folder, is_home, 501, Path::new("x"), &mut say);
            done.map_err(|e| e.to_string())
        };
        let home = clean_up("home", true);
        let state = clean_up("home/on-the-way/iogrid", false);
        mode(0o755);
        assert_eq!((home, state), (Ok(true), Ok(false)), "{said}");
        assert!(!test.path("home/.iogrid").exists());
        let there = test.path("roots/iogrid").display().to_string();
        assert!(said.contains(&format!("leads to {there}, in another account")));
        for name in [
            "key.pem",
            "iogridd.sock",
            "org.iogrid.plist",
            "iogrid/key.pem",
        ] {
            assert!(test.path(&format!("roots/{name}")).exists(), "{name}");
        }
    }

    #[test]
    fn root_writes_nothing_below_a_folder_of_a_person() {
        let test = Test::new("");
        for folder in ["of-501/x", "of-450", "roots"] {
            std::fs::create_dir_all(test.path(folder)).unwrap();
        }
        // The first two are not there yet.
        for (folder, is) in [
            ("of-501/.iogrid", true),
            ("roots/.iogrid", false),
            ("of-501/x", true),
            ("of-450", false),
        ] {
            assert_eq!(
                test.mac().is_of_a_person(&test.path(folder)),
                is,
                "{folder}"
            );
        }
        // macOS has numbered the account of the service like a person.
        let test = Test::new(&OURS.replace("450", "502"));
        for (folder, is) in [("of-502", false), ("of-501", true)] {
            std::fs::create_dir(test.path(folder)).unwrap();
            assert_eq!(test.mac().is_of_a_person(&test.path(folder)), is);
        }
    }

    #[test]
    fn root_asks_whose_every_folder_on_the_way_is() {
        let test = Test::new("");
        for folder in ["of-501/of-502/x", "open/of-501", "roots/x"] {
            std::fs::create_dir_all(test.path(folder)).unwrap();
        }
        let link = |to: &str, name: &str| {
            std::os::unix::fs::symlink(test.path(to), test.path(name)).unwrap();
        };
        link("roots/x", "of-501/link");
        link("of-502-not", "roots/dead");
        link("of-501/of-502", "roots/link");
        let whose = |folder: &str| test.mac().whose(&test.path(folder));
        // Not the folder itself, but one above it. The first from the top counts: it can change
        // all below it.
        assert_eq!(whose("of-501/of-502/x"), Whose::Account(501, 1501));
        assert_eq!(whose("open/of-501"), Whose::Others(test.path("open")));
        assert_eq!(whose("roots/x"), Whose::Root);
        // By the name, and where that leads.
        assert_eq!(whose("of-501/link"), Whose::Account(501, 1501));
        assert_eq!(whose("roots/link"), Whose::Account(501, 1501));
        assert_eq!(whose("roots/dead"), Whose::Root);
        // Also a link of the person in the middle, that leads to root.
        link("roots/x", "of-501/to-root");
        link("of-501/to-root", "roots/there-and-back");
        assert_eq!(whose("roots/there-and-back"), Whose::Account(501, 1501));
        // And one whose end is not there yet: he can make it.
        link("of-501/later", "roots/to-later");
        link("of-501/round", "of-501/circle");
        link("of-501/circle", "of-501/round");
        assert_eq!(whose("roots/to-later"), Whose::Account(501, 1501));
        assert_eq!(whose("of-501/circle"), Whose::Account(501, 1501));
        // What it really asks.
        assert_eq!(Mac::default().whose(Path::new("/etc/passwd")), Whose::Root);
        std::fs::create_dir(test.path("all")).unwrap();
        for (mode, others) in [(0o755, false), (0o775, true), (0o757, true)] {
            let mode = std::fs::Permissions::from_mode(mode);
            std::fs::set_permissions(test.path("all"), mode).unwrap();
            assert_eq!(owner_of(&test.path("all")).unwrap().others, others);
        }
        // Of a link it is the link that counts, and that has no rights.
        link("all", "to-all");
        assert!(!owner_of(&test.path("to-all")).unwrap().others);
    }

    #[test]
    fn a_state_folder_below_one_of_others_stays() {
        for above in ["open", "of-501"] {
            let test = Test::new(OURS);
            test.put(&format!("{above}/iogrid/key.pem"), "");
            let state = format!("/{above}/iogrid");
            let done = test
                .mac()
                .remove_service(Path::new(&state), &|_| Ok(None), &mut |_| {})
                .unwrap_err();
            assert!(done.contains("others than root can change"), "{done}");
            assert!(test.path(&format!("{above}/iogrid/key.pem")).exists());
            // All else is gone.
            assert!(!test.mac().has_service());
        }
    }

    #[test]
    fn root_takes_nothing_out_of_a_folder_of_a_person_itself() {
        let test = Test::new("");
        let program = test.path("iogridd");
        test.put_program(
            "iogridd",
            "#!/bin/sh\ncd \"$(dirname \"$0\")\"\necho \"$HOME: $*\" >>calls\nexit \"$(cat code)\"\n",
        );
        test.put("home/.iogrid/key.pem", "");
        let (home, state) = (test.path("home"), test.path("home/.iogrid"));
        let clean_up = |folder: &Path, is_home, me| {
            let mut mac = test.mac();
            mac.owner_of = all_mine;
            mac.clean_up(folder, is_home, me, &program, &mut |_| {})
                .ok()
        };
        // The owner of these folders stands for the person.
        for (code, found) in [("0", Some(true)), ("3", Some(false)), ("1", None)] {
            test.put("code", code);
            test.put("calls", "");
            assert_eq!(clean_up(&home, true, 0), found);
            let called = format!("{}: clean-up\n", home.display());
            assert_eq!(test.read("calls"), called);
            assert_eq!(clean_up(&state, false, 0), found);
            let named = format!(": --state-dir {} clean-up\n", state.display());
            assert!(test.read("calls").ends_with(&named));
        }
        assert!(test.path("home/.iogrid/key.pem").exists());

        // It is the account of the folder, and only root may start something there.
        test.put("of-4242/.iogrid/key.pem", "");
        let theirs = test.path("of-4242/.iogrid");
        let mut say = |_| {};
        let done = test
            .mac()
            .clean_up(&theirs, false, 0, &program, &mut say)
            .unwrap_err();
        assert_eq!(done.kind(), std::io::ErrorKind::PermissionDenied);
        // The person has named another folder in a variable. That is not this one.
        let command = in_account(&program, &home, true, (501, 20));
        let variables: Vec<_> = command.get_envs().collect();
        assert!(variables.contains(&("IOGRID_STATE_DIR".as_ref(), None)));
        // Where others can change something, root does nothing.
        test.put("open/.iogrid/key.pem", "");
        let done = test
            .mac()
            .clean_up(&test.path("open/.iogrid"), false, 0, &program, &mut say)
            .unwrap_err();
        assert!(done.to_string().contains("Run this without sudo"), "{done}");
        assert!(test.path("open/.iogrid/key.pem").exists());

        // In the account of the person it does it itself.
        assert_eq!(clean_up(&home, true, 501), Some(true));
        assert_eq!(clean_up(&home, true, 501), Some(false));
        assert!(!test.path("home/.iogrid").exists());
    }

    // The installer makes what this program looks for.
    #[test]
    fn the_installer_has_the_same_names() {
        let file = concat!(env!("CARGO_MANIFEST_DIR"), "/../../../installer/install.sh");
        let installer = std::fs::read_to_string(file).unwrap();
        for line in [
            format!("SERVICE_USER={ACCOUNT}\n"),
            format!("UPDATE_HOST={}\n", LABELS[0]),
            format!("LABEL={}\n", LABELS[1]),
            format!("VM_HOST={}\n", LABELS[2]),
            format!("TOOLS_HOST={}\n", LABELS[3]),
            format!("STATE={STATE_DIR}\n"),
            format!("PUBLIC=\"{PUBLIC}\"\n"),
            format!("LOG={LOG_FILE}\n"),
        ] {
            assert!(installer.contains(&line), "{line}");
        }
        assert_eq!(
            SERVICE_FILE,
            format!("/Library/LaunchDaemons/{}.plist", LABELS[1])
        );
        assert!(LOG_FILE.starts_with(LOGS));
    }
}
