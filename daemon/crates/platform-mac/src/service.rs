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
#[derive(Debug, Clone, Default)]
pub struct Mac {
    root: PathBuf,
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
    /// has put something else into it.
    fn empty(&self, state: &Path, left: &mut Vec<String>, say: &mut dyn FnMut(String)) {
        let state = self.at(state);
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
        use std::os::unix::process::CommandExt;
        let Some((uid, gid)) = who_can_change(folder).filter(|_| me == 0) else {
            return Ok(if is_home {
                self.remove_agent(folder, &me.to_string(), say)
            } else {
                remove_files(folder, say)
            });
        };
        let mut again = Command::new(program);
        again.current_dir("/").env_remove("IOGRID_STATE_DIR");
        if is_home {
            again.env("HOME", folder);
        } else {
            again.arg("--state-dir").arg(folder);
        }
        let done = again.arg(CLEAN_UP).uid(uid).gid(gid).status()?;
        match done.code() {
            Some(0) => Ok(true),
            Some(NOTHING) => Ok(false),
            _ => Err(std::io::Error::other(format!(
                "cleaning up in {} ended with {done}",
                folder.display()
            ))),
        }
    }

    /// Take away what older versions left in the account of a person, but nothing that is
    /// not iogridd's.
    /// Returns whether there was anything.
    pub fn remove_agent(&self, home: &Path, uid: &str, say: &mut dyn FnMut(String)) -> bool {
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
            if remove(&file, &mut Vec::new()) {
                say(format!("removed {}", file.display()));
            }
        }
        remove_files(&home.join(".iogrid"), say) || found
    }
}

/// The first account, from the top, that is not root and can put something else in the
/// place of this folder or of one above it: by its name, and where that leads.
#[cfg(unix)]
fn who_can_change(folder: &Path) -> Option<(u32, u32)> {
    use std::os::unix::fs::MetadataExt;
    let mut path: Vec<PathBuf> = Vec::new();
    for folder in [Some(folder.to_owned()), folder.canonicalize().ok()] {
        let above = path.len();
        path.extend(
            folder
                .iter()
                .flat_map(|it| it.ancestors())
                .map(Path::to_owned),
        );
        path[above..].reverse();
    }
    path.into_iter().find_map(|folder| {
        // A link counts itself, not where it leads: its owner can change it.
        let it = std::fs::symlink_metadata(folder).ok()?;
        (it.uid() != 0).then(|| (it.uid(), it.gid()))
    })
}

/// Take iogridd's own files out of a folder where others may lie too. Returns whether
/// there were any.
pub fn remove_files(folder: &Path, say: &mut dyn FnMut(String)) -> bool {
    let mut gone = false;
    for name in FILES {
        gone |= std::fs::remove_file(folder.join(name)).is_ok();
    }
    for name in FOLDERS {
        let inside = folder.join(name);
        gone |= if name == "run" {
            std::fs::remove_dir(inside).is_ok()
        } else {
            std::fs::remove_dir_all(inside).is_ok()
        };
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
        left.push(path.display().to_string());
    }
    gone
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
        test.mac().remove_agent(&test.path("home"), "501", &mut say);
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
        assert!(remove_files(&test.path("home/.iogrid"), &mut |_| {}));
        assert!(!remove_files(&test.path("home/.iogrid"), &mut |_| {}));
        assert!(!test.path("home/.iogrid").exists());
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
            test.mac()
                .clean_up(folder, is_home, me, &program, &mut |_| {})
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

        // A link of a person is a place of the person, wherever it leads. A link of root is
        // one when it leads to a person. This needs a folder of root where all may write.
        assert_eq!(who_can_change(Path::new("/etc/passwd")), None);
        #[cfg(target_os = "linux")]
        {
            let link = PathBuf::from(format!("/dev/shm/iogrid-link-{}", std::process::id()));
            std::os::unix::fs::symlink("/etc", &link).unwrap();
            let who = who_can_change(&link);
            std::fs::remove_file(&link).unwrap();
            assert!(who.is_some());
            assert!(who_can_change(Path::new("/proc/self")).is_some());
        }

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
