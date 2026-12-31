//! A computer in a folder. The tools of its system are scripts; a new version is a script too, with
//! our list beside it.

use std::os::unix::fs::{symlink, MetadataExt, PermissionsExt};
use std::time::Duration;

use base64::engine::general_purpose::STANDARD;
use base64::Engine;
use iogrid_update::{said, Said, Step};
use ring::signature::{Ed25519KeyPair, KeyPair};

use super::*;

const SYSTEM: &str = "linux-amd64";

/// The tools. `$root/calls` holds what they were asked.
const TOOLS_OF_THE_SYSTEM: &str = r##"#!/bin/sh
root=$(dirname "$(dirname "$0")")
name=$(basename "$0")
echo "$name $*" >>"$root/calls"
eval "last=\${$#}"
says() { sed -n 's/^#says \(..*\)/\1/p' "$1"; }
case "$name $1" in
  "curl -fsSL")
    while [ "$1" != -o ]; do shift; done
    [ ! -e "$root/curl-ends" ] || { echo "curl: it broke" >&2; echo half >>"$2"; exit "$(cat "$root/curl-ends")"; }
    [ ! -e "$root/meanwhile" ] || mv "$root/meanwhile" "$root/state/update-wanted"
    file=$root/releases/${last#https://releases.iogrid.org/}
    [ -e "$file" ] || { echo "curl: (22) 404" >&2; exit 22; }
    cat "$file" >>"$2" ;;
  "curl -sS") [ -e "$root/line" ] || exit 7; printf 401 ;;
  "df -Pk")
    echo "Filesystem 1024-blocks Used Available Capacity Mounted on"
    echo "/dev/sda1 482797652 300000000 $(cat "$root/free" 2>/dev/null || echo 90000000) 77% /" ;;
  "getent passwd") echo "alice:x:1000:1000:Alice,,,:$root/home/alice:/bin/sh" ;;
  "runuser -u")
    [ "$2" = alice ] && [ "$3" = -- ] || exit 9
    shift 3; IOGRID_AS=alice exec "$@" ;;
  systemctl*)
    of=system
    [ "$1" != --user ] || { of=user; shift; [ "$IOGRID_AS$XDG_RUNTIME_DIR" = alice/run/user/1000 ] || exit 9; }
    case "$1 $2" in
      "stop $last" | "disable --now")
        rm -f "$root/runs-$last"
        [ "$last" != iogridd.service ] || rm -f "$root/state/program.sock" ;;
      "restart $last")
        [ ! -e "$root/refuses-$last" ] || { echo "Job for $last failed."; exit 1; }
        : >"$root/runs-$last"
        [ "$last" != iogridd.service ] || says "$root/usr/local/bin/iogridd" >"$root/state/program.sock" ;;
      "enable $last" | daemon-reload*) ;;
      *) exit 9 ;;
    esac ;;
  sync*) ;;
esac
"##;

/// The installer that a new program carries, as far as it matters here.
const INSTALLER: &str = r##"#!/bin/sh
root=${0%/usr/local/*}
[ "$1" = update ] && [ "$IOGRID_BIN_DIR" = "$root/usr/local/bin" ] && [ "$IOGRID_STATE_DIR" = "$root/state" ] || exit 9
[ "$HOME" = /root ] && [ -z "${WHAT-}${XDG_RUNTIME_DIR-}" ] && [ "${SUDO_USER-}" = "$(cat "$root/person")" ] || exit 9
[ ! -e "$root/in-the-way" ] || { echo "[iogrid] Something else uses port 7070. Then run this again."; exit 1; }
if [ -n "${SUDO_USER-}" ]; then units=$root/home/alice/.config/systemd/user; else units=$root/etc/systemd/system; fi
systemctl stop iogridd.service
[ ! -e "$root/meanwhile" ] || mv "$root/meanwhile" "$root/state/update-wanted"
cp "$2/iogridd" "$root/usr/local/bin/iogridd.new" && mv "$root/usr/local/bin/iogridd.new" "$root/usr/local/bin/iogridd"
echo new >"$units/iogridd.service"
echo new >"$root/etc/systemd/system/iogrid-update.service"
echo new >"$root/etc/systemd/system/iogrid-network.service"
if [ -d "$root/usr/local/lib/iogrid-programs" ]; then
    mv "$root/usr/local/lib/iogrid-programs" "$root/usr/local/lib/iogrid-programs.old"
    [ ! -e "$root/power" ] || kill -9 "$PPID"
    mkdir "$root/usr/local/lib/iogrid-programs"
    echo new >"$root/usr/local/lib/iogrid-programs/made-of"
    systemctl restart iogrid-programs.service
    rm -r "$root/usr/local/lib/iogrid-programs.old"
fi
[ ! -e "$root/power" ] || { kill -9 "$PPID"; exit; }
systemctl restart iogridd.service
if [ ! -s "$root/state/program.sock" ]; then
    echo "[iogrid] The new program does not come up."; echo "[iogrid] Going back to how it was."; exit 3
fi
"##;

struct Test {
    root: tempfile::TempDir,
    key: Ed25519KeyPair,
}

impl Test {
    /// A computer with 0.1.7 as a service of the system, whose installer has put all in its place.
    fn new() -> Self {
        let test = Self {
            root: tempfile::tempdir_in("/var/tmp").unwrap(),
            key: key(),
        };
        for name in ["curl", "df", "getent", "runuser", "systemctl", "sync"] {
            test.put_program(&format!("tools/{name}"), TOOLS_OF_THE_SYSTEM);
        }
        for name in ["calls", "line", "releases/x", "run/x", "person"] {
            test.put(name, "");
        }
        for name in [
            "iogridd.service",
            "iogrid-programs.service",
            "iogrid-update.service",
            "iogrid-update.path",
            "iogrid-update.timer",
        ] {
            test.put(&format!("etc/systemd/system/{name}"), "old\n");
        }
        test.put("etc/systemd/system/other.service", "of somebody\n");
        test.put("usr/local/lib/iogrid-programs/made-of", "old\n");
        test.put("usr/local/lib/iogrid-programs/bin/runsc", "old\n");
        let says = "{\"version\":\"0.1.7\",\"reached\":true,\"up\":900}";
        let old = format!("#!/bin/sh\n#says {says}\n");
        test.put_program("usr/local/bin/iogridd", &old);
        test.put_program("usr/local/bin/iogrid-update", &old);
        test.put("state/program.sock", says);
        own_folder(&test.host().file("")).unwrap();
        test
    }

    /// The same as the service of a person.
    fn of_alice() -> Self {
        let test = Self::new();
        test.put("person", "alice\n");
        for name in ["iogridd.service", "iogrid-programs.service"] {
            fs::remove_file(test.path(&format!("etc/systemd/system/{name}"))).unwrap();
        }
        fs::remove_dir_all(test.path("usr/local/lib/iogrid-programs")).unwrap();
        test.put(ALICES_UNIT, "of alice\n");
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
    fn release(&self, version: &str, inside: &str, says: &str) {
        let program = format!(
            "#!/bin/sh\ncase \"$1\" in\nversion) echo 'iogridd {inside} (abc on linux)' ;;\n\
             update-host) [ \"$2\" = --can ] ;;\n\
             installer) cat <<'END'\n{INSTALLER}END\n;;\nesac\n#says {says}\n#{}\n",
            // Its size is the limit for all that curl writes, also into "calls".
            "-".repeat(100_000)
        );
        let file = format!("releases/v{version}/iogridd-{SYSTEM}");
        self.put(&file, &program);
        self.sign(version, version, SYSTEM);
    }

    fn release_well(&self, version: &str) {
        let says = format!("{{\"version\":\"{version}\",\"reached\":true,\"up\":70}}");
        self.release(version, version, &says);
    }

    /// The list for what lies there under `version`, as one of `inside` for `system`.
    fn sign(&self, version: &str, inside: &str, system: &str) {
        let program = self.read(&format!("releases/v{version}/iogridd-{SYSTEM}"));
        let sum = ring::digest::digest(&ring::digest::SHA256, program.as_bytes());
        let sum: String = sum.as_ref().iter().map(|b| format!("{b:02x}")).collect();
        self.list(
            version,
            &format!(
                "{{\"version\":\"{inside}\",\"files\":[{{\"system\":\"{system}\",\
                 \"name\":\"iogridd-{SYSTEM}\",\"size\":{},\"sha256\":\"{sum}\"}}]}}\n",
                program.len()
            ),
            &self.key,
        );
    }

    fn list(&self, version: &str, list: &str, key: &Ed25519KeyPair) {
        let signature = STANDARD.encode(key.sign(list.as_bytes()));
        self.put(&format!("releases/v{version}/{LIST}"), list);
        self.put(&format!("releases/v{version}/{SIGNATURE}"), &signature);
    }

    fn host(&self) -> Host {
        let mut host = Self::host_in(self.root.path());
        host.keys = Keys::of([&*STANDARD.encode(self.key.public_key())]);
        host
    }

    fn host_in(root: &Path) -> Host {
        let path = format!("{}/tools:/usr/bin:/bin", root.display());
        let person = fs::read_to_string(root.join("person")).unwrap();
        let person = person.trim();
        Host {
            root: root.into(),
            path: path.into(),
            programs: root.join("usr/local/bin"),
            state: root.join("state"),
            person: (!person.is_empty()).then(|| person.into()),
            own: "0.1.7".parse().unwrap(),
            keys: Keys::default(),
            system: SYSTEM.into(),
            releases: RELEASES.into(),
            service: SERVICE.into(),
            patience: Patience {
                look: Duration::from_millis(5),
                proof: Duration::from_millis(400),
                ..PATIENCE
            },
            // Here a file stands for the socket. What believes only our program has its own test.
            ask: |socket, _| fs::read_to_string(socket).ok(),
        }
    }

    /// What iogridd wants, and what root says at the end.
    fn wish(&self, wish: &str) -> Option<Said> {
        self.put("state/update-wanted", &format!("{wish}\n"));
        self.host().run();
        self.said()
    }

    fn said(&self) -> Option<Said> {
        said(&self.path("usr/local/lib/iogrid-update/update.json"))
    }

    fn step(&self, wish: &str) -> (Step, String) {
        let said = self.wish(wish).unwrap();
        (said.step, said.why)
    }

    /// After a pause between two tries to go back.
    fn later(&self) {
        if let Ok(file) = File::options().write(true).open(self.path(&TRIES[1..])) {
            let long_ago = std::time::SystemTime::now() - Duration::from_secs(9 * 60);
            file.set_modified(long_ago).unwrap();
        }
    }

    fn runs(&self) -> String {
        let answer = self.read("state/program.sock");
        let program: Option<Program> = serde_json::from_str(&answer).ok();
        program.map_or_else(|| "nothing".into(), |it| it.version)
    }

    fn units(&self) -> Vec<(String, String)> {
        let mut all = files_in(&self.path("etc/systemd/system"));
        all.sort();
        let all = all.iter().map(|file| {
            let text = fs::read_to_string(file).unwrap();
            (name_of(file), text.trim().to_string())
        });
        all.collect()
    }

    /// All is as it was with 0.1.7.
    fn is_as_before(&self) {
        assert_eq!(self.runs(), "0.1.7");
        for name in ["iogridd", "iogrid-update"] {
            let program = self.read(&format!("usr/local/bin/{name}"));
            assert!(program.contains("0.1.7"), "{name}: {program}");
        }
        let person = !self.read("person").is_empty();
        let mut before = vec![
            ("iogrid-programs.service", "old"),
            ("iogrid-update.path", "old"),
            ("iogrid-update.service", "old"),
            ("iogrid-update.timer", "old"),
            ("iogridd.service", "old"),
            ("other.service", "of somebody"),
        ];
        if person {
            before.retain(|(name, _)| !["iogrid-programs.service", SYSTEMD_UNIT].contains(name));
            assert_eq!(self.read(ALICES_UNIT), "of alice\n");
        } else {
            let tools = "usr/local/lib/iogrid-programs";
            assert_eq!(self.read(&format!("{tools}/made-of")), "old\n");
            assert_eq!(self.read(&format!("{tools}/bin/runsc")), "old\n");
        }
        let before: Vec<_> = before
            .into_iter()
            .map(|(name, text)| (name.to_string(), text.to_string()))
            .collect();
        assert_eq!(self.units(), before);
        for more in ["new", "old"] {
            let more = format!("usr/local/lib/iogrid-programs.{more}");
            assert!(!self.path(&more).exists(), "{more}");
        }
        assert_eq!(files_in(&self.path("usr/local/bin")).len(), 2);
    }
}

const ALICES_UNIT: &str = "home/alice/.config/systemd/user/iogridd.service";

fn key() -> Ed25519KeyPair {
    let new = Ed25519KeyPair::generate_pkcs8(&ring::rand::SystemRandom::new()).unwrap();
    Ed25519KeyPair::from_pkcs8(new.as_ref()).unwrap()
}

#[test]
fn a_new_version_comes_by_itself() {
    for test in [Test::new(), Test::of_alice()] {
        test.release_well("0.1.8");
        assert_eq!(test.step("fetch 0.1.8"), (Step::Ready, String::new()));
        // The customers go on, and only root sees what has come.
        test.is_as_before();
        let calls = test.read("calls");
        assert!(!calls.contains("systemctl"), "{calls}");
        for name in ["iogridd-linux-amd64", "iogridd.json", "iogridd.json.sig"] {
            let address = format!("https://releases.iogrid.org/v0.1.8/{name}\n");
            assert!(calls.contains(&address), "{calls}");
        }
        let folder = test.host().file("").metadata().unwrap();
        assert_eq!(folder.permissions().mode() & 0o777, 0o700);
        // It is here, so it is not fetched again.
        assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
        assert_eq!(test.read("calls").matches("curl -fsSL").count(), 3);

        assert_eq!(test.step("install 0.1.8"), (Step::Done, String::new()));
        assert_eq!(test.runs(), "0.1.8");
        // With the unit that only the new one has, and the new one updates from now on.
        let new = ("iogrid-network.service".to_string(), "new".to_string());
        assert!(test.units().contains(&new), "{:?}", test.units());
        assert!(test.read("usr/local/bin/iogrid-update").contains("0.1.8"));
        assert_eq!(files_in(&test.host().file("")).len(), 0);
        assert_eq!(files_in(&test.path("usr/local/bin")).len(), 2);
    }
}

#[test]
fn what_is_not_ours_is_refused() {
    let test = Test::new();
    let says = "{\"version\":\"0.1.8\",\"reached\":true,\"up\":70}";
    let program = format!("releases/v0.1.8/iogridd-{SYSTEM}");
    let list = format!("releases/v0.1.8/{LIST}");
    let right = || test.release("0.1.8", "0.1.8", says);
    let refused = |why: &str| {
        for (wish, step) in [
            ("fetch 0.1.8", Step::Refused),
            ("install 0.1.8", Step::Later),
        ] {
            let (is, words) = test.step(wish);
            assert_eq!(is, step, "{why}: {words}");
            assert!(step == Step::Later || words.starts_with(why), "{words}");
        }
        test.is_as_before();
    };

    // Another key has signed it, or nobody.
    right();
    test.list("0.1.8", &test.read(&list), &key());
    refused("its list is not signed by us");
    right();
    test.put(&format!("releases/v0.1.8/{SIGNATURE}"), "");
    refused("its list is not signed by us");
    // Our own list, and somebody has changed a number in it.
    right();
    test.put(&list, &test.read(&list).replace("\"size\":", "\"size\":1"));
    refused("its list is not signed by us");
    // Our own, of an older version: the way back to a fault that is repaired.
    right();
    test.sign("0.1.8", "0.1.6", SYSTEM);
    refused("its list is that of 0.1.6");
    // Our own, for another system.
    right();
    test.sign("0.1.8", "0.1.8", "linux-arm64");
    refused("there is no program for linux-amd64 in its list");
    // Another program than the one in the list, as long as it, shorter and longer.
    for (text, why) in [
        ("rm -rf /   #", "its SHA-256 is not the one in its list"),
        ("", "it has "),
        (
            "more than there may be     ",
            "iogridd-linux-amd64 is larger",
        ),
    ] {
        right();
        let other = test.read(&program).replacen("case \"$1\" in", text, 1);
        test.put(&program, &other);
        refused(why);
    }
    // A list that is none, and one without an end.
    right();
    test.list("0.1.8", "nonsense", &test.key);
    refused("this program does not understand its list");
    let long = " ".repeat(usize::try_from(LONGEST).unwrap() + 1);
    test.list("0.1.8", &long, &test.key);
    refused("iogridd.json is larger than it may be");
    // All is right with it but the version that it says itself.
    for inside in ["0.1.6", "0.1.80"] {
        test.release("0.1.8", inside, says);
        refused(&format!("it is another version: iogridd {inside} "));
    }
    // One without our key could never take another one.
    right();
    let keyless = "[ \"$2\" = no ] || { echo 'this build does not update itself'; exit 1; }";
    let other = test.read(&program).replace("[ \"$2\" = --can ]", keyless);
    test.put(&program, &other);
    test.sign("0.1.8", "0.1.8", SYSTEM);
    refused("this build does not update itself");
    // A program that cannot run here.
    let long = " ".repeat(100_000);
    test.put(
        &program,
        &format!("#!/bin/sh\necho 'no such C library'; exit 1\n{long}"),
    );
    test.sign("0.1.8", "0.1.8", SYSTEM);
    refused("it does not run on this computer: no such C library");

    // None of them has begun a change, and each time iogridd waits longer.
    assert!(!test.read("calls").contains("systemctl"));
    let times = test.wish("fetch 0.1.8").unwrap().times;
    assert_eq!(times, 15);
    // The next try gets the right one.
    right();
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
}

#[test]
fn never_an_older_one_and_never_without_our_key() {
    let test = Test::new();
    for version in ["0.1.7", "0.1.6", "0.0.99"] {
        test.release_well(version);
        for wish in ["fetch", "install"] {
            assert_eq!(test.wish(&format!("{wish} {version}")), None);
        }
    }
    test.release_well("0.1.8");
    test.put("state/update-wanted", "fetch 0.1.8\n");
    let mut host = test.host();
    host.keys = Keys::default();
    host.run();
    let said = test.said().unwrap();
    assert_eq!(
        (said.step, &*said.why),
        (Step::Refused, "this build does not update itself")
    );
    assert!(!test.read("calls").contains("curl"));
    test.is_as_before();
}

#[test]
fn one_that_does_not_start_goes_and_is_not_tried_again() {
    for test in [Test::new(), Test::of_alice()] {
        test.release("0.1.8", "0.1.8", "");
        assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
        let (step, why) = test.step("install 0.1.8");
        assert_eq!(
            (step, &*why),
            (Step::Failed, "The new program does not come up.")
        );
        test.is_as_before();
        // Also not after a new start, and although it works by now.
        test.release_well("0.1.8");
        let calls = test.read("calls");
        for wish in ["fetch 0.1.8", "install 0.1.8"] {
            assert_eq!(test.step(wish), (Step::Failed, why.clone()));
        }
        assert_eq!(test.read("calls"), calls, "nothing happens any more");
        // A newer one is another matter.
        test.release_well("0.1.9");
        assert_eq!(test.step("fetch 0.1.9").0, Step::Ready);
        assert_eq!(test.step("install 0.1.9").0, Step::Done);
        assert_eq!(test.runs(), "0.1.9");
    }
}

#[test]
fn one_that_does_not_reach_our_service_goes() {
    let mute = "{\"version\":\"0.1.8\",\"reached\":false,\"up\":70}";
    let why = "it does not reach our service, and this computer does";
    let test = Test::new();
    test.release("0.1.8", "0.1.8", mute);
    test.wish("fetch 0.1.8");
    assert_eq!(test.step("install 0.1.8"), (Step::Failed, why.into()));
    test.is_as_before();
}

/// One unit that systemd does not start must not keep iogridd away, and what is saved stays until
/// all of the old version is back.
#[test]
fn the_old_program_runs_again_whatever_else_is_wrong() {
    for (wrong, runs) in [
        ("iogrid-programs.service", "0.1.7"),
        (SYSTEMD_UNIT, "nothing"),
    ] {
        let test = Test::new();
        test.release("0.1.8", "0.1.8", "");
        test.wish("fetch 0.1.8");
        test.put(&format!("refuses-{wrong}"), "");
        let (step, why) = test.step("install 0.1.8");
        let words = format!(
            ". Not all of the old version is back: systemd does not start {wrong}: Job for {wrong} \
             failed.. It tries again by itself"
        );
        assert_eq!(step, Step::Failed);
        assert!(why.ends_with(&words), "{why}");
        assert_eq!(test.runs(), runs);
        assert!(test.read("usr/local/bin/iogridd").contains("0.1.7"));
        // Whatever is wanted now has to wait, and it does not try all the time.
        test.release_well("0.1.9");
        test.wish("install 0.1.9");
        fs::remove_file(test.path(&format!("refuses-{wrong}"))).unwrap();
        test.wish("");
        assert!(test.host().file("journal").exists());
        test.later();
        test.wish("");
        test.is_as_before();
        assert!(!test.host().file("journal").exists());
        // And this version stays away.
        assert_eq!(test.step("fetch 0.1.8").0, Step::Failed);
        assert_eq!(test.step("fetch 0.1.9").0, Step::Ready);
    }
}

/// The installer has put the old version back itself. A customer may be there already.
#[test]
fn going_back_ends_nothing_that_is_as_it_was() {
    for test in [Test::new(), Test::of_alice()] {
        let host = test.host();
        host.keep_old().unwrap();
        fs::write(test.path("calls"), "").unwrap();
        assert_eq!(host.put_back(), [""; 0]);
        let calls = test.read("calls");
        assert!(!calls.contains("systemctl"), "{calls}");
        // Nor when it is only busy for a moment.
        let answer = test.read("state/program.sock");
        fs::remove_file(test.path("state/program.sock")).unwrap();
        std::thread::scope(|scope| {
            let mut host = test.host();
            host.patience.look = Duration::from_millis(300);
            let back = scope.spawn(move || host.put_back());
            std::thread::sleep(Duration::from_millis(100));
            test.put("state/program.sock", &answer);
            assert_eq!(back.join().unwrap(), [""; 0]);
        });
        assert!(!test.read("calls").contains("systemctl"));
        test.is_as_before();
    }
}

/// Nothing is copied where a second name does it, so a full disk keeps no old version away.
#[test]
fn what_is_saved_needs_no_room() {
    let test = Test::new();
    test.host().keep_old().unwrap();
    for (saved, file) in [
        ("iogridd", "usr/local/bin/iogridd"),
        ("tools/bin/runsc", "usr/local/lib/iogrid-programs/bin/runsc"),
    ] {
        let saved = test.host().file("old").join(saved);
        assert!(is_one_file(&saved, &test.path(file)), "{file}");
    }
    // And one on another disk is copied whole.
    let (one, other) = (test.path("usr/local/bin/iogridd"), Path::new("/dev/shm"));
    if other.metadata().unwrap().dev() != one.metadata().unwrap().dev() {
        let folder = tempfile::tempdir_in(other).unwrap();
        let copy = folder.path().join("iogridd");
        put(&one, &copy).unwrap();
        assert!(same(&one, &copy) && !is_one_file(&one, &copy));
        assert_eq!(copy.metadata().unwrap().permissions().mode() & 0o777, 0o755);
        assert_eq!(files_in(folder.path()).len(), 1);
    }
}

/// The power goes while the installer of the new version works: this process dies with it, and
/// systemd starts another one with the computer.
#[test]
#[ignore = "another test starts it"]
fn the_job() {
    let root = std::env::var("ROOT").unwrap();
    let mut host = Test::host_in(Path::new(&root));
    host.keys = Keys::of([&*std::env::var("KEY").unwrap()]);
    host.run();
}

#[test]
fn after_a_power_cut_the_old_one_is_back_and_it_tries_again() {
    // Of a person nothing is at the tools, so there the power goes a bit later.
    for test in [Test::new(), Test::of_alice()] {
        test.release_well("0.1.8");
        test.wish("fetch 0.1.8");
        for last in [Step::Later, Step::Later, Step::Failed] {
            test.put("state/update-wanted", "install 0.1.8\n");
            test.put("power", "");
            let mut job = Command::new(std::env::current_exe().unwrap());
            job.args(["--exact", "update_host::tests::the_job", "--ignored"]);
            job.env("KEY", STANDARD.encode(test.key.public_key()));
            let ended = job.env("ROOT", test.root.path()).output().unwrap();
            assert_eq!(ended.status.code(), None, "{ended:?}");
            fs::remove_file(test.path("power")).unwrap();
            // The computer starts, and systemd what it finds.
            assert!(test.read("usr/local/bin/iogridd").contains("0.1.8"));
            let _ = fs::remove_file(test.path("state/program.sock"));
            // First without the wish, to see what is there then.
            fs::remove_file(test.path("state/update-wanted")).unwrap();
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
    let test = Test::new();
    test.release_well("0.1.8");
    test.wish("fetch 0.1.8");
    let journal = "{\"version\":\"0.1.8\",\"from\":\"0.1.7\",\"in_place\":false}";
    test.host().keep_old().unwrap();
    fs::write(test.host().file("journal"), journal).unwrap();
    assert_eq!(test.step("install 0.1.8").0, Step::Later);
    assert_eq!(test.step("install 0.1.8").0, Step::Done);
}

#[test]
fn a_power_cut_after_the_change_leaves_the_new_one_to_prove_itself() {
    for (proves_itself, step, runs) in [(true, Step::Done, "0.1.8"), (false, Step::Failed, "0.1.7")]
    {
        let test = Test::new();
        test.release_well("0.1.8");
        test.wish("fetch 0.1.8");
        let host = test.host();
        host.keep_old().unwrap();
        let new = host.check("0.1.8".parse().unwrap()).unwrap();
        assert_eq!(host.change(&new), Ok(()));
        let journal = "{\"version\":\"0.1.8\",\"from\":\"0.1.7\",\"in_place\":true}";
        fs::write(host.file("journal"), journal).unwrap();
        if !proves_itself {
            fs::remove_file(test.path("state/program.sock")).unwrap();
        }
        assert!(host.go_on());
        assert_eq!((test.said().unwrap().step, &*test.runs()), (step, runs));
    }
}

#[test]
fn what_is_in_the_way_changes_nothing() {
    let test = Test::new();
    test.release_well("0.1.8");
    let full = "not enough room on the disk: 600 MB are needed, and 400 MB are free";
    test.put("free", "400000");
    assert_eq!(test.step("fetch 0.1.8"), (Step::Later, full.into()));
    assert!(!test.read("calls").contains("curl"));
    fs::remove_file(test.path("free")).unwrap();
    test.wish("fetch 0.1.8");
    test.put("in-the-way", "");
    let port = "Something else uses port 7070. Then run this again.";
    assert_eq!(test.step("install 0.1.8"), (Step::Later, port.into()));
    test.is_as_before();
    assert!(!test.read("calls").contains("systemctl"));
    fs::remove_file(test.path("in-the-way")).unwrap();
    assert_eq!(test.step("install 0.1.8").0, Step::Done);
}

#[test]
fn a_line_that_breaks_costs_only_what_is_missing() {
    let test = Test::new();
    test.release_well("0.1.8");
    let part = test.host().file("0.1.8/part");
    // The list is here, and half of the program.
    test.wish("fetch 0.1.8");
    fs::rename(part.with_file_name("iogridd"), &part).unwrap();
    let whole = fs::read(&part).unwrap();
    fs::write(&part, &whole[..100]).unwrap();
    let file = format!("releases/v0.1.8/iogridd-{SYSTEM}");
    let rest = std::str::from_utf8(&whole[100..]).unwrap();
    // The server is asked for the rest only, and here it has only that.
    test.put(&file, rest);
    assert_eq!(test.step("fetch 0.1.8"), (Step::Ready, String::new()));
    assert!(test.read("calls").contains("curl -fsSL -C - "));

    // What is left of another version goes, and a server that has nothing is asked again later.
    let said = test.step("fetch 0.1.9");
    let why = "the download did not work: curl: (22) 404";
    assert_eq!(said, (Step::Later, why.into()));
    assert!(!test.host().file("0.1.8").exists());
    test.is_as_before();
}

/// The system itself ends what does not end, whatever the server says of its size.
#[test]
fn a_file_without_an_end_does_not_fill_the_disk() {
    let test = Test::new();
    test.release_well("0.1.8");
    let endless = "#!/bin/sh\nwhile [ \"$1\" != -o ]; do shift; done\nexec cat /dev/zero >\"$2\"\n";
    test.put_program("tools/curl", endless);
    let part = test.path("part");
    let version = "0.1.8".parse().unwrap();
    let got = test.host().get(version, LIST, 5000, &part);
    let why = "iogridd.json is larger than it may be";
    assert_eq!(got, Err(No::Refused(why.into())));
    assert_eq!(part.metadata().unwrap().len(), 5001);
}

#[test]
fn root_takes_two_words_from_a_plain_file() {
    let test = Test::new();
    test.release_well("0.1.8");
    for text in [
        "",
        "fetch",
        "fetch 0.1.8 now",
        "fetch ../0.1.8",
        "remove 0.1.8",
    ] {
        assert_eq!(test.wish(text), None, "{text}");
    }
    // Not the file of somebody else.
    let file = test.path("state/update-wanted");
    fs::remove_file(&file).unwrap();
    test.put("secret", "fetch 0.1.8\n");
    symlink(test.path("secret"), &file).unwrap();
    test.host().run();
    assert_eq!(test.said(), None);
    assert_eq!(test.read("calls"), "");
}

/// systemd starts the job for a change of the file, and not again for one while the job runs.
#[test]
fn a_wish_that_comes_while_root_works_is_not_lost() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.release_well("0.1.9");
    test.put("meanwhile", "fetch 0.1.9\n");
    let said = test.wish("fetch 0.1.8").unwrap();
    assert_eq!(
        (said.version.to_string(), said.step),
        ("0.1.9".into(), Step::Ready)
    );
}

#[test]
fn iogridd_knows_whether_root_listens_to_it() {
    let test = Test::new();
    let listens = |state: &str| watches(test.root.path(), Path::new(state));
    assert!(!listens("/var/lib/iogrid"));
    let unit = "[Path]\nPathChanged=/var/lib/iogrid/update-wanted\n";
    test.put(&WATCH[1..], unit);
    assert!(listens("/var/lib/iogrid"));
    // The job is that of another account here.
    assert!(!listens("/home/user/.iogrid") && !listens("/var/lib"));
}
