//! A computer in a folder. PowerShell, curl and the services are stand-ins; a new version is a script,
//! with our list beside it. A real Windows does it in `installer/test/updates.ps1`.

use std::io::Write;
use std::os::unix::fs::PermissionsExt;
use std::process::Stdio;

use base64::engine::general_purpose::STANDARD;
use base64::Engine;
use iogrid_update::signed::{Keys, LIST, SIGNATURE};
use iogrid_update::{said, Said, Step, PATIENCE};
use ring::signature::{Ed25519KeyPair, KeyPair};

use super::*;

const SYSTEM: &str = "windows-amd64";
const FILE: &str = "iogridd-windows-amd64.exe";

/// `$root/calls` holds what they were asked.
const CURL_HERE: &str = r##"#!/bin/sh
root=$(dirname "$(dirname "$0")")
echo "curl $*" >>"$root/calls"
eval "last=\${$#}"
[ "$1" = --ssl-no-revoke ] || exit 9
if [ "$2" = -sS ]; then [ -e "$root/line" ] || exit 7; printf 401; exit; fi
while [ "$1" != -o ]; do shift; done
file=$root/releases/${last#https://releases.iogrid.org/}
[ -e "$file" ] || { echo "curl: (22) 404" >&2; exit 22; }
cat "$file" >>"$2"
"##;

/// It understands the one command that there is.
const SHELL_HERE: &str = r##"#!/bin/sh
root=$(dirname "$(dirname "$0")")
echo "powershell $*" >>"$root/calls"
[ "$1 $2 $3" = "-NoProfile -NonInteractive -Command" ] || exit 9
script=$(echo "$4" | sed -n "s/^& (\[scriptblock\]::Create(\[IO\.File\]::ReadAllText('\([^']*\)'))) -Update '[^']*'$/\1/p")
exec sh "$script" "$(echo "$4" | sed "s/.* -Update '\([^']*\)'$/\1/")"
"##;

/// The installer that a new program carries, as far as it matters here.
const INSTALLER: &str = r##"# Installs or updates the iogrid provider program (iogridd) on Windows 10 and 11.
root=${1%/programs/update/job/*}
[ ! -e "$root/in-the-way" ] || { echo "[iogrid] Process 7 uses port 7070. Then run this again."; exit 1; }
rm -f "$root/runs"
echo "as the new one wants it" >"$root/service"
[ ! -e "$root/gap" ] || { rm "$root/programs/iogridd"; kill -9 "$PPID"; exit; }
cp "$1/iogridd" "$root/programs/iogridd.new" && mv "$root/programs/iogridd.new" "$root/programs/iogridd"
[ ! -e "$root/power" ] || { kill -9 "$PPID"; exit; }
sed -n 's/^#says \(..*\)/\1/p' "$root/programs/iogridd" >"$root/runs"
[ -s "$root/runs" ] || { echo "[iogrid] The program does not come up."; echo "[iogrid] Going back to how it was."; exit 3; }
"##;

/// Windows, as far as the job needs it.
#[derive(Debug, Clone)]
struct Made {
    root: PathBuf,
}

impl Made {
    fn read(&self, name: &str) -> String {
        fs::read_to_string(self.root.join(name)).unwrap_or_default()
    }

    fn note(&self, call: &str) {
        let calls = self.root.join("calls");
        let mut calls = File::options().append(true).open(calls).unwrap();
        writeln!(calls, "{call}").unwrap();
    }
}

impl Windows for Made {
    fn tool(&self, name: &str) -> Command {
        self.call(&self.root.join("tools").join(name))
    }

    fn call(&self, program: &Path) -> Command {
        let mut call = Command::new(program);
        call.env_clear().env("PATH", "/usr/bin:/bin");
        call.stdin(Stdio::null());
        call
    }

    fn free(&self, folder: &Path) -> Option<u64> {
        assert!(folder.is_dir());
        self.read("free").parse().ok()
    }

    fn says(&self) -> Option<String> {
        let line = self.read("runs");
        let wish = self.read("wish");
        let line = line.trim().strip_suffix('}')?;
        Some(format!("{line},\"wish\":\"{}\"}}", wish.trim()))
    }

    fn is_set(&self, _: &Path) -> bool {
        self.read("service") == "right"
    }

    fn stop(&self) -> Result<(), String> {
        self.note("stop");
        remove(&self.root.join("runs")).map_err(|e| e.to_string())
    }

    fn start(&self, program: &Path) -> Result<(), String> {
        self.note("start");
        if self.root.join("refuses").exists() {
            return Err("the service iogridd: it is marked for deletion".into());
        }
        fs::write(self.root.join("service"), "right").unwrap();
        let program = fs::read_to_string(program).map_err(|e| e.to_string())?;
        let says = program.lines().find_map(|line| line.strip_prefix("#says "));
        fs::write(self.root.join("runs"), says.unwrap_or_default()).unwrap();
        Ok(())
    }
}

struct Test {
    root: tempfile::TempDir,
    key: Ed25519KeyPair,
}

fn key() -> Ed25519KeyPair {
    let new = Ed25519KeyPair::generate_pkcs8(&ring::rand::SystemRandom::new()).unwrap();
    Ed25519KeyPair::from_pkcs8(new.as_ref()).unwrap()
}

impl Test {
    /// A computer where 0.1.7 runs.
    fn new() -> Self {
        let test = Self {
            root: tempfile::tempdir_in("/var/tmp").unwrap(),
            key: key(),
        };
        test.put_program("tools/curl.exe", CURL_HERE);
        test.put_program(&format!("tools/{SHELL}"), SHELL_HERE);
        for name in ["calls", "line", "wish"] {
            test.put(name, "");
        }
        let says = "{\"version\":\"0.1.7\",\"reached\":true,\"up\":900}";
        let old = format!("#!/bin/sh\n#says {says}\n");
        test.put_program("programs/iogridd", &old);
        test.put_program("programs/iogrid-update", &old);
        test.put("service", "right");
        test.put("runs", says);
        fs::create_dir_all(test.host().file("")).unwrap();
        test
    }

    fn path(&self, name: &str) -> PathBuf {
        self.root.path().join(name)
    }

    fn put(&self, name: &str, text: &str) {
        fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
        fs::write(self.path(name), text).unwrap();
    }

    /// Not written by this process: another test may start a program just then, and as long as that
    /// holds the open file, nobody can start this one.
    fn put_program(&self, name: &str, text: &str) {
        self.put("program", text);
        fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
        let mut install = Command::new("/usr/bin/install");
        install.args(["-m", "755"]).arg(self.path("program"));
        assert!(install.arg(self.path(name)).status().unwrap().success());
    }

    fn read(&self, name: &str) -> String {
        fs::read_to_string(self.path(name)).unwrap_or_default()
    }

    /// Give out a version whose program says `says` of itself.
    fn release(&self, version: &str, says: &str) {
        let program = format!(
            "#!/bin/sh\ncase \"$1\" in\nversion) echo 'iogridd {version} (abc on windows)' ;;\n\
             update-host) [ \"$2\" = --can ] ;;\n\
             installer) cat <<'END'\n{INSTALLER}END\n;;\nesac\n#says {says}\n"
        );
        self.put(&format!("releases/v{version}/{FILE}"), &program);
        self.sign(version, &self.key);
    }

    fn release_well(&self, version: &str) {
        let says = format!("{{\"version\":\"{version}\",\"reached\":true,\"up\":70}}");
        self.release(version, &says);
    }

    /// The list for what lies there.
    fn sign(&self, version: &str, key: &Ed25519KeyPair) {
        let program = fs::read(self.path(&format!("releases/v{version}/{FILE}"))).unwrap();
        let sum = ring::digest::digest(&ring::digest::SHA256, &program);
        let sum: String = sum.as_ref().iter().map(|b| format!("{b:02x}")).collect();
        let list = format!(
            "{{\"version\":\"{version}\",\"files\":[{{\"system\":\"{SYSTEM}\",\"name\":\"{FILE}\",\
             \"size\":{},\"sha256\":\"{sum}\"}}]}}\n",
            program.len()
        );
        let signature = STANDARD.encode(key.sign(list.as_bytes()));
        self.put(&format!("releases/v{version}/{LIST}"), &list);
        self.put(&format!("releases/v{version}/{SIGNATURE}"), &signature);
    }

    fn host(&self) -> Host<Made> {
        let key = STANDARD.encode(self.key.public_key());
        Self::host_in(self.root.path(), &key)
    }

    fn host_in(root: &Path, key: &str) -> Host<Made> {
        Host {
            windows: Made { root: root.into() },
            programs: root.join("programs"),
            own: "0.1.7".parse().unwrap(),
            ours: Ours::new(Keys::of([key]), SYSTEM.into()),
            patience: Patience {
                look: Duration::from_millis(5),
                proof: Duration::from_millis(400),
                ..PATIENCE
            },
            gone: Cell::new(false),
        }
    }

    /// What iogridd wants, and what the job says at the end.
    fn wish(&self, wish: &str) -> Option<Said> {
        self.put("wish", wish);
        self.host().run();
        self.said()
    }

    fn said(&self) -> Option<Said> {
        said(&self.path("programs/update/update.json"))
    }

    fn step(&self, wish: &str) -> (Step, String) {
        let said = self.wish(wish).unwrap();
        (said.step, said.why)
    }

    fn runs(&self) -> String {
        let program = self.host().program();
        program.map_or_else(|| "nothing".into(), |it| it.version)
    }

    fn has_begun_a_change(&self) -> bool {
        let calls = self.read("calls");
        ["powershell", "stop", "start"]
            .iter()
            .any(|call| calls.lines().any(|line| line.starts_with(call)))
    }

    /// All is as it was with 0.1.7.
    fn is_as_before(&self) {
        assert_eq!(self.runs(), "0.1.7");
        assert_eq!(self.read("service"), "right");
        for name in ["iogridd", "iogrid-update"] {
            let program = self.read(&format!("programs/{name}"));
            assert!(program.contains("0.1.7"), "{name}: {program}");
        }
        assert_eq!(files_in(&self.path("programs")).len(), 3);
    }
}

#[test]
fn a_new_version_comes_by_itself() {
    let test = Test::new();
    test.release_well("0.1.8");
    assert_eq!(test.step("fetch 0.1.8"), (Step::Ready, String::new()));
    // The customers go on.
    test.is_as_before();
    assert!(!test.has_begun_a_change());
    let calls = test.read("calls");
    for name in [FILE, LIST, SIGNATURE] {
        let address = format!("https://releases.iogrid.org/v0.1.8/{name}\n");
        assert!(calls.contains(&address), "{calls}");
    }

    assert_eq!(test.step("install 0.1.8"), (Step::Done, String::new()));
    assert_eq!(test.runs(), "0.1.8");
    // The new one updates from now on, and nothing of the old one is left.
    assert!(test.read("programs/iogrid-update").contains("0.1.8"));
    assert_eq!(files_in(&test.path("programs")).len(), 3);
    let left = files_in(&test.host().file(""));
    assert_eq!(left, [test.host().file("aside")]);
    assert_eq!(files_in(&left[0]).len(), 0);
}

/// The service itself: it hears a wish, and it ends when the new version should take over.
#[test]
fn it_stays_until_the_new_one_takes_over() {
    let test = Test::new();
    test.release_well("0.1.8");
    let host = test.host();
    let stays = std::thread::spawn(move || host.stay());
    for (wish, step) in [
        ("fetch 0.1.8", Step::Ready),
        ("", Step::Ready),
        ("install 0.1.8", Step::Done),
    ] {
        assert!(!stays.is_finished());
        // Whole at every moment, because the job may read it just now.
        test.put("wish.new", wish);
        fs::rename(test.path("wish.new"), test.path("wish")).unwrap();
        let until = Instant::now() + Duration::from_secs(60);
        while test.said().map(|it| it.step) != Some(step) {
            assert!(Instant::now() < until, "{wish}: {:?}", test.said());
            std::thread::sleep(Duration::from_millis(5));
        }
    }
    stays.join().unwrap();
    assert_eq!(test.runs(), "0.1.8");
}

/// A .msi changes only iogridd, so the job stays the one of 0.1.7.
#[test]
fn nothing_older_than_the_program_that_is_there_comes() {
    let test = Test::new();
    let says = "{\"version\":\"0.1.9\",\"reached\":true,\"up\":900}";
    for version in ["0.1.8", "0.1.9", "0.1.10"] {
        test.release_well(version);
    }
    let program = test.read(&format!("releases/v0.1.9/{FILE}"));
    test.put_program("programs/iogridd", &program);
    test.put("runs", says);
    for version in ["0.1.8", "0.1.9"] {
        for what in ["fetch", "install"] {
            assert_eq!(test.wish(&format!("{what} {version}")), None);
        }
    }
    assert!(!test.has_begun_a_change());
    assert_eq!(test.runs(), "0.1.9");
    assert_eq!(test.step("fetch 0.1.10").0, Step::Ready);
    assert_eq!(test.step("install 0.1.10").0, Step::Done);
    assert_eq!(test.runs(), "0.1.10");
}

#[test]
fn what_is_not_ours_is_refused() {
    let test = Test::new();
    // Another key has signed it.
    test.release_well("0.1.8");
    test.sign("0.1.8", &key());
    let refused = (Step::Refused, "its list is not signed by us".into());
    assert_eq!(test.step("fetch 0.1.8"), refused);
    // Another program lies there than the one in our list.
    test.sign("0.1.8", &test.key);
    let program = format!("releases/v0.1.8/{FILE}");
    let other = test.read(&program).replacen("case", "CASE", 1);
    test.put(&program, &other);
    let why = "its SHA-256 is not the one in its list";
    let (step, words) = test.step("fetch 0.1.8");
    assert!(step == Step::Refused && words.starts_with(why), "{words}");
    // It was right when it came, and somebody has changed it since.
    test.release_well("0.1.8");
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
    test.put("programs/update/job/0.1.8/iogridd", &other);
    assert_eq!(test.step("install 0.1.8").0, Step::Refused);
    // An older one, and the same.
    for version in ["0.1.6", "0.1.7"] {
        test.release_well(version);
        let before = test.said();
        assert_eq!(test.wish(&format!("fetch {version}")), before);
        assert_eq!(test.wish(&format!("install {version}")), before);
    }
    assert!(!test.has_begun_a_change());
    test.is_as_before();
}

#[test]
fn one_that_does_not_work_goes_and_is_not_tried_again() {
    let mute = "{\"version\":\"0.1.8\",\"reached\":false,\"up\":70}";
    let restless = "{\"version\":\"0.1.8\",\"reached\":true,\"up\":3}";
    for (says, words) in [
        ("", "The program does not come up."),
        (
            mute,
            "it does not reach our service, and this computer does",
        ),
        (restless, "it starts again and again"),
    ] {
        let test = Test::new();
        test.release("0.1.8", says);
        assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
        let failed = (Step::Failed, words.to_string());
        assert_eq!(test.step("install 0.1.8"), failed);
        test.is_as_before();
        // Also not when it works by now. A newer one is another matter.
        test.release_well("0.1.8");
        assert_eq!(test.step("fetch 0.1.8"), failed);
        test.release_well("0.1.9");
        assert_eq!(test.step("fetch 0.1.9").0, Step::Ready);
        assert_eq!(test.step("install 0.1.9").0, Step::Done);
    }
}

/// Without a line of its own nobody can say whether it is the program.
#[test]
fn one_that_reaches_nobody_here_stays() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.wish("fetch 0.1.8");
    fs::remove_file(test.path("line")).unwrap();
    let mute = "{\"version\":\"0.1.8\",\"reached\":false,\"up\":70}";
    let journal = "{\"version\":\"0.1.8\",\"from\":\"0.1.7\",\"in_place\":true}";
    test.host().keep_old().unwrap();
    fs::write(test.host().file("journal"), journal).unwrap();
    test.put("runs", mute);
    std::thread::scope(|scope| {
        let host = test.host();
        let waits = scope.spawn(move || host.run());
        std::thread::sleep(Duration::from_secs(2));
        assert!(!waits.is_finished());
        // Our service answers again.
        test.put("runs", &mute.replace("false", "true"));
    });
    assert_eq!(test.said().unwrap().step, Step::Done);
}

#[test]
fn going_back_ends_nothing_that_is_as_it_was() {
    let test = Test::new();
    test.host().keep_old().unwrap();
    assert_eq!(test.host().put_back(), [""; 0]);
    assert!(!test.has_begun_a_change());
    // The service of a newer version is another matter, although the program is the right one.
    test.put("service", "as the new one wants it");
    assert_eq!(test.host().put_back(), [""; 0]);
    assert!(test.has_begun_a_change());
    test.is_as_before();
}

/// A newer .msi leaves the program of the job as it was.
#[test]
fn going_back_is_to_the_program_that_ran() {
    let test = Test::new();
    let says = "{\"version\":\"0.1.8\",\"reached\":true,\"up\":900}";
    test.put_program("programs/iogridd", &format!("#!/bin/sh\n#says {says}\n"));
    test.put("runs", says);
    test.release("0.1.9", "");
    assert_eq!(test.step("fetch 0.1.9").0, Step::Ready);
    let failed = (Step::Failed, "The program does not come up.".into());
    assert_eq!(test.step("install 0.1.9"), failed);
    assert_eq!(test.runs(), "0.1.8");
}

#[test]
fn what_is_saved_stays_until_the_old_one_runs() {
    let test = Test::new();
    test.release("0.1.8", "");
    test.wish("fetch 0.1.8");
    test.put("refuses", "");
    let (step, why) = test.step("install 0.1.8");
    let words = "The program does not come up.. Not all of the old version is back: the service \
                 iogridd: it is marked for deletion. It tries again by itself";
    assert_eq!((step, &*why), (Step::Failed, words));
    assert!(test.read("programs/iogridd").contains("0.1.7"));
    fs::remove_file(test.path("refuses")).unwrap();
    // It does not try all the time, but at once after a start of the computer.
    test.wish("");
    assert!(test.host().file("journal").exists());
    let host = test.host();
    remove(&host.tries_file()).unwrap();
    host.run();
    test.is_as_before();
    assert!(!host.file("journal").exists());
}

/// The power goes while the installer of the new version works: this process dies with it, and
/// Windows starts another one with the computer.
#[test]
#[ignore = "another test starts it"]
fn the_job() {
    let read = |name: &str| std::env::var(name).unwrap();
    Test::host_in(Path::new(&read("ROOT")), &read("KEY")).run();
}

#[test]
fn after_a_power_cut_the_old_one_is_back_and_it_tries_again() {
    // While the new program lies there and nothing runs, and while no program lies there.
    for when in ["power", "gap"] {
        let test = Test::new();
        test.release_well("0.1.8");
        test.wish("fetch 0.1.8");
        for last in [Step::Later, Step::Later, Step::Failed] {
            test.put("wish", "install 0.1.8");
            test.put(when, "");
            let mut job = Command::new(std::env::current_exe().unwrap());
            job.args(["--exact", "update_host::tests::the_job", "--ignored"]);
            job.env("KEY", STANDARD.encode(test.key.public_key()));
            let ended = job.env("ROOT", test.root.path()).output().unwrap();
            assert_eq!(ended.status.code(), None, "{ended:?}");
            assert_eq!(test.runs(), "nothing");
            fs::remove_file(test.path(when)).unwrap();
            // iogridd does not run, so nobody wants anything.
            test.host().run();
            test.is_as_before();
            let said = test.said().unwrap();
            assert_eq!(said.step, last);
            let why = "this computer went off in the middle";
            assert!(said.why.starts_with(why), "{said:?}");
        }
        // Three times in a row is no accident. Before that it tries again.
        assert_eq!(test.step("install 0.1.8").0, Step::Failed);
    }
}

#[test]
fn what_is_in_the_way_changes_nothing() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("free", "400");
    let full = "not enough room on the disk: 600 MB are needed, and 400 MB are free";
    assert_eq!(test.step("fetch 0.1.8"), (Step::Later, full.into()));
    fs::remove_file(test.path("free")).unwrap();
    test.wish("fetch 0.1.8");
    test.put("in-the-way", "");
    let port = "Process 7 uses port 7070. Then run this again.";
    assert_eq!(test.step("install 0.1.8"), (Step::Later, port.into()));
    test.is_as_before();
    fs::remove_file(test.path("in-the-way")).unwrap();
    assert_eq!(test.step("install 0.1.8").0, Step::Done);
}

/// A folder may have such a name, and then it is no part of the command.
#[test]
fn a_name_stays_a_name_for_powershell() {
    assert_eq!(quoted(Path::new("C:\\a b")), "'C:\\a b'");
    let evil = Path::new("C:\\x'; calc; '");
    assert_eq!(quoted(evil), "'C:\\x''; calc; '''");
}

/// Windows writes over no program that runs. Here that shows only that it gets another name.
#[test]
fn a_program_that_runs_is_out_of_the_way() {
    let test = Test::new();
    let (host, program) = (test.host(), test.path("programs/iogridd"));
    // A shell runs under any name. Other tools of a system can be one program that goes by its name.
    let mut install = Command::new("/usr/bin/install");
    install.args(["-m", "755", "/bin/sh"]).arg(&program);
    assert!(install.status().unwrap().success());
    let mut runs = Command::new(&program)
        .args(["-c", "read line"])
        .stdin(Stdio::piped())
        .spawn()
        .unwrap();
    host.put(&test.path("programs/iogrid-update"), &program)
        .unwrap();
    assert!(test.read("programs/iogridd").contains("0.1.7"));
    assert!(runs.try_wait().unwrap().is_none());
    let mode = program.metadata().unwrap().permissions().mode();
    assert_eq!(mode & 0o777, 0o755);
    runs.kill().unwrap();
    runs.wait().unwrap();
    // Two that cannot go yet do not take the name of each other.
    for number in ["0", "1"] {
        fs::create_dir_all(host.file("aside").join(number)).unwrap();
        fs::write(host.file("aside").join(number).join("held"), "").unwrap();
    }
    fs::set_permissions(
        host.file("aside").join("0"),
        fs::Permissions::from_mode(0o500),
    )
    .unwrap();
    host.put(&test.path("service"), &program).unwrap();
    assert_eq!(test.read("programs/iogridd"), "right");
    fs::set_permissions(
        host.file("aside").join("0"),
        fs::Permissions::from_mode(0o700),
    )
    .unwrap();
}
