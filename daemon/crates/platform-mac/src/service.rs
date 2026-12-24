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

/// The services: iogridd itself, and the one that starts virtual machines.
pub const LABELS: [&str; 2] = ["org.iogrid.daemon", "org.iogrid.vm-host"];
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
const PUBLIC: &str = "/Library/Application Support/iogrid";
const LOGS: &str = "/private/var/log/iogrid";

/// Files of iogridd in the folder `~/.iogrid` of a person, where older versions ran. The
/// person's own files may lie beside them.
const FILES: [&str; 9] = [
    "config.toml",
    "cert.pem",
    "key.pem",
    "bearer.txt",
    "wg.key",
    "provider_id",
    "adopted-from",
    "paused",
    "run/iogridd.sock",
];
const FOLDERS: [&str; 2] = ["run", "ios-builds"];
/// What else the service has in its state folder. That is also the home of its account, and
/// the last two are what macOS puts there. `installer/install.sh` has all these names too.
const OF_THE_SERVICE: [&str; 7] = [
    "iogridd.log",
    "vm.sock",
    "ios-image",
    "tart",
    "tart-incoming",
    "Library",
    ".CFUserTextEncoding",
];

/// The command of iogridd that takes away what an older version left in the account that it
/// runs in.
pub const CLEAN_UP: &str = "clean-up";
/// Its exit code when there was nothing.
pub const NOTHING: i32 = 3;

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
    fn at(&self, path: impl AsRef<Path>) -> PathBuf {
        if self.root.as_os_str().is_empty() {
            return path.as_ref().to_path_buf();
        }
        self.root
            .join(path.as_ref().strip_prefix("/").unwrap_or(path.as_ref()))
    }

    fn call(&self, program: &str, args: &[&str]) -> Command {
        let mut command = Command::new(self.at(program));
        command.args(args).stdin(Stdio::null());
        command
    }

    fn works(&self, program: &str, args: &[&str]) -> bool {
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

    fn label_files(&self) -> [PathBuf; 2] {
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

    /// Take the service away: its processes, its folder `state`, its log, its account and
    /// its group. This needs root. `say` gets what is gone. An error names what is left.
    pub fn remove_service(&self, state: &Path, say: &mut dyn FnMut(String)) -> Result<(), String> {
        let mut left = Vec::new();
        for label in LABELS {
            let name = format!("system/{label}");
            let _ = self.works("/bin/launchctl", &["bootout", &name]);
            // It first deletes the virtual machines of its builds.
            let gone = || !self.works("/bin/launchctl", &["print", &name]);
            if !soon(60, gone) {
                return Err(format!("the service {label} does not end; run this again"));
            }
        }
        for file in self.label_files() {
            remove(&file, &mut left);
        }

        let user = format!("/Users/{ACCOUNT}");
        let id = self.known(&user, "UniqueID");
        // The installer makes it like this, and refuses any other one.
        let ours = id.as_ref().filter(|id| {
            id.parse().is_ok_and(|id: u32| (450..500).contains(&id))
                && self.known(&user, "UserShell").as_deref() == Some("/usr/bin/false")
        });
        if let Some(id) = ours {
            // A virtual machine outlives the service when that was killed.
            let none = || {
                self.works("/usr/bin/pkill", &["-KILL", "-U", id]);
                !self.works("/usr/bin/pgrep", &["-U", id])
            };
            if !soon(20, none) {
                return Err(format!(
                    "a program of {ACCOUNT} does not end; run this again"
                ));
            }
        }
        say("removed the service".into());
        self.empty(state, &mut left, say);
        for folder in [&self.at(PUBLIC), &self.at(LOGS)] {
            if folder.exists() && remove(folder, &mut left) {
                say(format!("removed {}", folder.display()));
            }
        }
        match (ours, &id) {
            (Some(_), _) => {
                if self.remove_account() {
                    say(format!("removed the account and the group {ACCOUNT}"));
                } else {
                    left.push(format!("the account {ACCOUNT}"));
                }
            }
            (None, Some(_)) => say(format!(
                "the account {ACCOUNT} is not one of iogrid, so it stays"
            )),
            (None, None) => {}
        }
        if left.is_empty() {
            return Ok(());
        }
        Err(format!("this could not be removed: {}", left.join(", ")))
    }

    /// Take what is iogridd's out of its state folder, and the folder too, unless somebody
    /// has put something else into it. As the installer, root does this only below folders that
    /// nobody else can change.
    fn empty(&self, state: &Path, left: &mut Vec<String>, say: &mut dyn FnMut(String)) {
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
                remove(&entry.path(), left);
            } else {
                others.push(name);
            }
        }
        let shown = state.display();
        if std::fs::remove_dir(&state).is_ok() {
            return say(format!("removed {shown}"));
        }
        // It was closed for everybody but the account that goes now.
        open_for_all(&state);
        say(format!(
            "removed what iogridd had in {shown}. The folder stays"
        ));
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
            // Its home is a folder of macOS.
            let args = ["-deleteUser", ACCOUNT, "-keepHome"];
            self.works("/usr/sbin/sysadminctl", &args);
        }
        if there(&group, "PrimaryGroupID") {
            self.works("/usr/bin/dscl", &[".", "-delete", &group]);
        }
        !there(&user, "UniqueID") && !there(&group, "PrimaryGroupID")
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
                    self.remove_agent(folder, &me.to_string(), &mut left, say)
                } else {
                    remove_files(folder, &mut left, say)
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

    /// By the name of the folder and where that leads, from the top.
    fn whose(&self, folder: &Path) -> Whose {
        for folder in [Some(folder.to_owned()), folder.canonicalize().ok()] {
            let above: Vec<&Path> = folder.iter().flat_map(|it| it.ancestors()).collect();
            for place in above.into_iter().rev() {
                match (self.owner_of)(place) {
                    Some(it) if it.uid != 0 => return Whose::Account(it.uid, it.gid),
                    Some(it) if it.others => return Whose::Others(place.to_owned()),
                    _ => {}
                }
            }
        }
        Whose::Root
    }

    /// Take away what older versions left in the account of a person, but nothing that is
    /// not iogridd's. What stays goes into `left`.
    /// Returns whether there was anything.
    #[cfg(unix)]
    fn remove_agent(
        &self,
        home: &Path,
        uid: &str,
        left: &mut Vec<String>,
        say: &mut dyn FnMut(String),
    ) -> bool {
        let mut found = false;
        for name in ["org.iogrid.daemon", "io.iogrid.daemon", "org.iogrid"] {
            let file = home.join(format!("Library/LaunchAgents/{name}.plist"));
            if !file.exists() {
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
        remove_files(&home.join(".iogrid"), left, say) || found
    }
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

/// Take iogridd's own files out of a folder where others may lie too. What cannot be removed
/// goes into `left`. Returns whether there were any.
#[cfg(unix)]
fn remove_files(folder: &Path, left: &mut Vec<String>, say: &mut dyn FnMut(String)) -> bool {
    let closed = |e: std::io::Error| e.kind() == std::io::ErrorKind::PermissionDenied;
    if std::fs::read_dir(folder).err().is_some_and(closed) {
        // Nobody knows what is in it.
        left.push(in_quotes(folder));
        return true;
    }
    let before = left.len();
    let mut gone = false;
    let mut try_it = |path: &Path, removed: std::io::Result<()>| match removed {
        Ok(()) => gone = true,
        Err(_) if path.symlink_metadata().is_ok() => left.push(in_quotes(path)),
        Err(_) => {}
    };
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
    if gone && std::fs::remove_dir(folder).is_ok() {
        say(format!("removed {}", folder.display()));
    } else if gone {
        say(format!(
            "removed what iogridd had in {}; other files are there, and they stay",
            folder.display()
        ));
    }
    gone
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
  "sysadminctl -deleteUser _iogrid -keepHome") sed -i '/^uid/d; /^shell/d' "$root/account" ;;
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
                "usr/sbin/sysadminctl",
            ] {
                test.put(name, PROGRAM);
                let mode = std::fs::Permissions::from_mode(0o755);
                std::fs::set_permissions(test.path(name), mode).unwrap();
            }
            test.put("calls", "");
            test.put("account", account);
            for name in [
                "Library/LaunchDaemons/org.iogrid.daemon.plist",
                "Library/LaunchDaemons/org.iogrid.vm-host.plist",
                "Library/LaunchDaemons/com.example.plist",
                "Library/Application Support/iogrid/installed-by",
                "private/var/log/iogrid/iogridd.log",
                "private/var/iogrid/key.pem",
                "private/var/iogrid/tart/vms/iogridd-image-26.5-one/disk.img",
            ] {
                test.put(name, "");
            }
            test
        }

        fn path(&self, name: &str) -> PathBuf {
            self.0.path().join(name)
        }

        fn put(&self, name: &str, text: &str) {
            std::fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
            std::fs::write(self.path(name), text).unwrap();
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
            let mut said = String::new();
            let state = Path::new("/private/var/iogrid");
            let done = self
                .mac()
                .remove_service(state, &mut |line| said += &(line + "\n"));
            (done, said)
        }
    }

    const OURS: &str = "uid 450\nshell /usr/bin/false\ngid 450\n";

    #[test]
    fn the_service_goes_with_all_that_belongs_to_it() {
        for refuse in [false, true] {
            let test = Test::new(OURS);
            if refuse {
                test.put("refuse", "");
            }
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
            assert!(!test.mac().has_service());
            assert!(test
                .path("Library/LaunchDaemons/com.example.plist")
                .exists());
            let calls = test.read("calls");
            // The services end before their files go, and every program of the account.
            for call in [
                "launchctl bootout system/org.iogrid.daemon",
                "launchctl bootout system/org.iogrid.vm-host",
                "pkill -KILL -U 450",
            ] {
                assert!(calls.contains(call), "{call}: {calls}");
            }
        }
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

    #[test]
    fn an_account_of_somebody_else_stays() {
        for account in [
            "uid 502\nshell /bin/zsh\ngid 20\n",
            "uid 460\nshell /bin/zsh\n",
        ] {
            let test = Test::new(account);
            let (done, said) = test.remove();
            assert_eq!(done, Ok(()));
            assert!(said.contains("so it stays"), "{said}");
            assert_eq!(test.read("account"), account);
            assert!(!test.read("calls").contains("pkill"));
        }
    }

    #[test]
    fn the_files_of_the_person_stay() {
        let test = Test::new("");
        let agents = "home/Library/LaunchAgents";
        for name in FILES {
            test.put(&format!("home/.iogrid/{name}"), "");
        }
        test.put("home/.iogrid/ios-builds/iogridd-ios-x/a", "");
        test.put("home/.iogrid/id_ed25519", "mine");
        test.put(&format!("{agents}/org.iogrid.daemon.plist"), "");
        test.put(&format!("{agents}/com.example.plist"), "");
        let mut said = String::new();
        let mut say = |line: String| said += &line;
        let mut left = Vec::new();
        let home = test.path("home");
        test.mac().remove_agent(&home, "501", &mut left, &mut say);
        assert_eq!(left, [""; 0]);
        assert!(said.contains("other files are there"), "{said}");
        assert!(test
            .read("calls")
            .contains("launchctl bootout gui/501/org.iogrid.daemon"));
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
        let again =
            |left: &mut Vec<String>| remove_files(&test.path("home/.iogrid"), left, &mut |_| {});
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
                .remove_service(Path::new(&state), &mut |_| {})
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
        test.put(
            "iogridd",
            "#!/bin/sh\ncd \"$(dirname \"$0\")\"\necho \"$HOME: $*\" >>calls\nexit \"$(cat code)\"\n",
        );
        let mode = std::fs::Permissions::from_mode(0o755);
        std::fs::set_permissions(&program, mode).unwrap();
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
            format!("LABEL={}\n", LABELS[0]),
            format!("VM_HOST={}\n", LABELS[1]),
            format!("STATE={STATE_DIR}\n"),
            format!("PUBLIC=\"{PUBLIC}\"\n"),
            format!("LOG={LOG_FILE}\n"),
        ] {
            assert!(installer.contains(&line), "{line}");
        }
        assert_eq!(
            SERVICE_FILE,
            format!("/Library/LaunchDaemons/{}.plist", LABELS[0])
        );
        assert!(LOG_FILE.starts_with(LOGS));
    }
}
