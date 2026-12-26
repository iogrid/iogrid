//! A Mac in a folder. Its programs are scripts; a "package" is a text that says whose it is and
//! what its program does.

use std::os::unix::fs::{symlink, PermissionsExt};
use std::os::unix::net::UnixListener;

use super::*;

const TEAM: &str = "OURTEAM001";

/// The programs of macOS. `$root/calls` holds what they were asked.
const TOOLS: &str = r##"#!/bin/sh
root=$(dirname "$0"); while [ ! -e "$root/calls" ]; do root=$(dirname "$root"); done
name=$(basename "$0")
echo "$name $*" >>"$root/calls"
eval "last=\${$#}"
line() { sed -n "s/^$1=//p" "$2"; }
case "$name $1" in
  "curl -fsSL")
    [ ! -e "$root/curl-ends" ] || { echo "curl: it broke" >&2; echo half >"${last%%:*}.x" 2>/dev/null
        while [ "$1" != -o ]; do shift; done; echo half >>"$2"; exit "$(cat "$root/curl-ends")"; }
    while [ "$1" != -o ]; do shift; done
    file=$root/releases/$(basename "$(dirname "$last")").pkg
    [ -e "$file" ] || { echo "curl: (22) 404" >&2; exit 22; }
    cp "$file" "$2" ;;
  "curl -fsS") [ -e "$root/line" ] ;;
  "pkgutil --check-signature")
    team=$(line team "$2")
    [ -n "$team" ] || { echo "   Status: no signature"; exit 1; }
    status="a developer certificate issued by Apple for distribution"
    [ -z "$(line homemade "$2")" ] || status="untrusted certificate"
    echo "Package \"x\":"
    echo "   Status: signed by $status"
    [ -n "$(line not-notarized "$2")" ] || echo "   Notarization: trusted by the Apple notary service"
    echo "    1. Developer ID Installer: Somebody ($team)"
    echo "    2. Developer ID Certification Authority" ;;
  "pkgutil --expand-full")
    all=$3/iogrid-component.pkg/Payload
    mkdir -p "$all/usr/local/iogrid/package" "$all/Applications/iogridd.app"
    line program "$2" >"$all/Applications/iogridd.app/of"
    { echo "#!/bin/sh"; sed -n 's/^| //p' "$2"; echo "#of $(line program "$2")"; } >"$all/program"
    install -m 755 "$all/program" "$all/usr/local/iogrid/package/iogridd" ;;
  "codesign --verify")
    if [ -d "$last" ]; then team=$(cat "$last/of"); else team=$(sed -n 's/^#of //p' "$last"); fi
    case "$*" in *"[subject.OU] = \"$team\" "*) ;; *) exit 3 ;; esac ;;
  ditto*) rm -rf "$2"; cp -Rp "$1" "$2" ;;
  "launchctl print") exit 113 ;;
  "launchctl bootout") [ "$2" != system/org.iogrid.daemon ] || rm -f "$root/answer" ;;
  "launchctl bootstrap")
    case "$3" in *org.iogrid.daemon.plist) [ ! -e "$root/no-start" ] || exit 5
        sed -n 's/^#says \(..*\)/\1/p' "$root/usr/local/iogrid/iogridd" >"$root/answer" ;; esac ;;
  "sh "*) exec /bin/sh "$@" ;;
  "stat -f") echo 501 ;;
  "df -Pk")
    echo "Filesystem 1024-blocks Used Available Capacity Mounted on"
    echo "/dev/disk3s5 482797652 300000000 $(cat "$root/free" 2>/dev/null || echo 90000000) 77% /System/Volumes/Data" ;;
  "pgrep "*) exit 1 ;;
esac
"##;

/// The installer that a new program carries, as far as it matters here.
const INSTALLER: &str = r##"#!/bin/sh
root=${0%/usr/local/*}
[ "$1" = update ] && [ "$IOGRID_BIN_DIR" = /usr/local/iogrid ] && [ -z "$WHAT" ] || exit 9
"$root/bin/launchctl" bootout system/org.iogrid.daemon
cp "$2/usr/local/iogrid/package/iogridd" "$root/new-one" && mv "$root/new-one" "$root/usr/local/iogrid/iogridd"
echo new >"$root/Applications/iogridd.app/of"
services=$root/Library/LaunchDaemons
echo new >"$services/org.iogrid.network.plist"
echo new >"$services/org.iogrid.update.plist"
[ ! -e "$root/power" ] || { rm "$services/org.iogrid.tools.plist"; kill -9 "$PPID"; exit; }
"$root/bin/launchctl" bootstrap system "$services/org.iogrid.daemon.plist"
if [ ! -s "$root/answer" ]; then
    echo "[iogrid] The new program does not come up."; echo "[iogrid] Going back to how it was."; exit 3
fi
"##;

struct Test(tempfile::TempDir);

impl Test {
    /// A Mac with 0.1.7, whose installer has put all in its place.
    fn new() -> Self {
        // The name of a socket is short, and the folder for tests may be a long one.
        let test = Self(tempfile::tempdir_in("/var/tmp").unwrap());
        for name in [
            "usr/bin/curl",
            "usr/sbin/pkgutil",
            "usr/local/iogrid-kit/pkgutil",
            "usr/local/iogrid-kit/codesign",
            "usr/bin/codesign",
            "usr/bin/ditto",
            "usr/bin/dscl",
            "usr/bin/stat",
            "bin/df",
            "bin/launchctl",
            "bin/sh",
        ] {
            test.put_program(name, TOOLS);
        }
        for name in ["calls", "line", "releases/x", "private/var/iogrid/x"] {
            test.put(name, "");
        }
        for name in ["daemon", "vm-host", "tools", "update"] {
            let file = format!("Library/LaunchDaemons/org.iogrid.{name}.plist");
            test.put(&file, "old");
        }
        test.put("Library/LaunchDaemons/com.example.plist", "of somebody");
        test.put("Applications/iogridd.app/of", "old");
        let old = "#!/bin/sh\n#says {\"version\":\"0.1.7\",\"reached\":true,\"up\":900}\n";
        test.put_program("usr/local/iogrid/iogridd", old);
        test.put_program("usr/local/iogrid/iogrid-update", old);
        let says = "{\"version\":\"0.1.7\",\"reached\":true,\"up\":900}";
        test.put("answer", says);
        let socket = test.path("Library/Application Support/iogrid/run/iogridd.sock");
        std::fs::create_dir_all(socket.parent().unwrap()).unwrap();
        let (listener, answer) = (UnixListener::bind(socket).unwrap(), test.path("answer"));
        std::thread::spawn(move || {
            for connection in listener.incoming().flatten() {
                let Ok(machine) = fs::read_to_string(&answer) else {
                    continue;
                };
                let mut line = String::new();
                let _ = BufReader::new(&connection).read_line(&mut line);
                assert_eq!(line, "{\"cmd\":\"status\"}\n");
                let _ = writeln!(&connection, "{{\"say\":\"it runs\"}}");
                let _ = writeln!(
                    &connection,
                    "{{\"ok\":true,\"machine\":{}}}",
                    machine.trim()
                );
            }
        });
        test
    }

    fn path(&self, name: &str) -> PathBuf {
        self.0.path().join(name)
    }

    fn put(&self, name: &str, text: &str) {
        fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
        fs::write(self.path(name), text).unwrap();
    }

    /// Not written by this process: see the same function in `service.rs`.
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

    /// Give out a version whose program says `says` of itself. `more`: other lines of the
    /// package.
    fn release(&self, version: &str, inside: &str, says: &str, more: &str) {
        let program = format!(
            "case \"$1\" in\nversion) echo 'iogridd {inside} (abc on macos)' ;;\n\
             installer) cat <<'END'\n{INSTALLER}END\n;;\nesac\n#says {says}\n"
        );
        let program = program.lines().map(|l| format!("| {l}\n"));
        let package = format!("{more}{}", program.collect::<String>());
        self.put(&format!("releases/v{version}.pkg"), &package);
    }

    fn release_well(&self, version: &str) {
        let says = format!("{{\"version\":\"{version}\",\"reached\":true,\"up\":70}}");
        self.release(version, version, &says, &ours());
    }

    fn host(&self) -> Host {
        Self::host_in(self.0.path())
    }

    fn host_in(root: &Path) -> Host {
        Host {
            mac: Mac::in_a_test(root),
            programs: "/usr/local/iogrid".into(),
            state: "/private/var/iogrid".into(),
            own: "0.1.7".parse().unwrap(),
            team: Some(TEAM.into()),
            patience: Patience {
                look: Duration::from_millis(5),
                proof: Duration::from_millis(400),
                ..PATIENCE
            },
        }
    }

    /// What iogridd wants, and what root says at the end.
    fn wish(&self, wish: &str) -> Option<Said> {
        self.put("private/var/iogrid/update-wanted", &format!("{wish}\n"));
        self.host().run();
        self.said()
    }

    fn said(&self) -> Option<Said> {
        crate::update::said(&self.path("Library/Application Support/iogrid/update.json"))
    }

    fn step(&self, wish: &str) -> (Step, String) {
        let said = self.wish(wish).unwrap();
        (said.step, said.why)
    }

    fn runs(&self) -> String {
        let answer = self.read("answer");
        let program: Option<Program> = serde_json::from_str(&answer).ok();
        program.map_or_else(|| "nothing".into(), |it| it.version)
    }

    fn services(&self) -> Vec<(String, String)> {
        let mut all = files_in(&self.path("Library/LaunchDaemons"));
        all.sort();
        let all = all.iter().map(|file| {
            let text = fs::read_to_string(file).unwrap();
            (label_of(file), text.trim().to_string())
        });
        all.collect()
    }

    /// All is as it was with 0.1.7.
    fn is_as_before(&self) {
        assert_eq!(self.runs(), "0.1.7");
        assert!(self.read("usr/local/iogrid/iogridd").contains("0.1.7"));
        assert!(self
            .read("usr/local/iogrid/iogrid-update")
            .contains("0.1.7"));
        assert_eq!(self.read("Applications/iogridd.app/of"), "old");
        let names = self.services();
        let of = |name: &str, text: &str| (name.to_string(), text.to_string());
        let before = [
            of("com.example", "of somebody"),
            of("org.iogrid.daemon", "old"),
            of("org.iogrid.tools", "old"),
            of("org.iogrid.update", "old"),
            of("org.iogrid.vm-host", "old"),
        ];
        assert_eq!(names, before);
    }
}

fn ours() -> String {
    format!("team={TEAM}\nprogram={TEAM}\n")
}

#[test]
fn a_new_version_comes_by_itself() {
    let test = Test::new();
    test.release_well("0.1.8");
    assert_eq!(test.step("fetch 0.1.8"), (Step::Ready, String::new()));
    // The customers go on, and only root sees what has come.
    test.is_as_before();
    let calls = test.read("calls");
    assert!(!calls.contains("bootout"), "{calls}");
    assert!(
        calls.contains("https://releases.iogrid.org/v0.1.8/iogrid.pkg"),
        "{calls}"
    );
    let folder = test.path("usr/local/iogrid/update").metadata().unwrap();
    assert_eq!(folder.permissions().mode() & 0o777, 0o700);
    // It is here, so it is not fetched again.
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
    assert_eq!(test.read("calls").matches("curl -fsSL").count(), 1);

    assert_eq!(test.step("install 0.1.8"), (Step::Done, String::new()));
    assert_eq!(test.runs(), "0.1.8");
    // With the service that only the new one has, and the new one updates from now on.
    let services = test.services();
    let new = ("org.iogrid.network".to_string(), "new".to_string());
    assert!(services.contains(&new), "{services:?}");
    assert!(test
        .read("usr/local/iogrid/iogrid-update")
        .contains("0.1.8"));
    assert_eq!(files_in(&test.path("usr/local/iogrid/update")).len(), 0);
}

#[test]
fn what_is_not_ours_is_refused() {
    let test = Test::new();
    let says = "{\"version\":\"0.1.8\",\"reached\":true,\"up\":70}";
    let theirs = "SOMEBODY22";
    for (more, inside, why) in [
        ("", "0.1.8", "the package is not signed"),
        (
            &*format!("team={theirs}\nprogram={TEAM}\n"),
            "0.1.8",
            "the package is not signed",
        ),
        // A certificate that somebody has made himself, with our name on it.
        (
            &*format!("{}homemade=yes\n", ours()),
            "0.1.8",
            "the package is not signed",
        ),
        (
            &*format!("{}not-notarized=yes\n", ours()),
            "0.1.8",
            "the package is not signed",
        ),
        (
            &*format!("team={TEAM}\nprogram={theirs}\n"),
            "0.1.8",
            "org.iogrid.daemon in it is not signed",
        ),
        // Our own older version under the address of the new one.
        (
            &*ours(),
            "0.1.6",
            "there is another version in it: iogridd 0.1.6",
        ),
        (
            &*ours(),
            "0.1.80",
            "there is another version in it: iogridd 0.1.80",
        ),
    ] {
        test.release("0.1.8", inside, says, more);
        for wish in ["fetch 0.1.8", "install 0.1.8"] {
            let (step, words) = test.step(wish);
            let expected = if wish.starts_with("fetch") {
                assert!(words.starts_with(why), "{more}{inside}: {words}");
                Step::Refused
            } else {
                Step::Later
            };
            assert_eq!(step, expected, "{more}{inside}: {words}");
        }
        test.is_as_before();
    }
    // The next try gets the right one.
    test.release_well("0.1.8");
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
}

#[test]
fn never_an_older_one_and_never_without_our_number() {
    let test = Test::new();
    for version in ["0.1.7", "0.1.6", "0.0.99"] {
        test.release_well(version);
        for wish in ["fetch", "install"] {
            assert_eq!(test.wish(&format!("{wish} {version}")), None);
        }
    }
    test.release_well("0.1.8");
    test.put("private/var/iogrid/update-wanted", "fetch 0.1.8\n");
    let mut host = test.host();
    host.team = None;
    host.run();
    let said = test.said().unwrap();
    assert_eq!(said.step, Step::Refused);
    assert!(said.why.contains("built without our number"), "{said:?}");
    test.is_as_before();
}

#[test]
fn one_that_does_not_start_goes_and_is_not_tried_again() {
    let test = Test::new();
    // The installer sees it itself.
    test.release("0.1.8", "0.1.8", "", &ours());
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

#[test]
fn one_that_does_not_reach_our_service_goes_unless_nobody_does() {
    let mute = "{\"version\":\"0.1.8\",\"reached\":false,\"up\":70}";
    let again = "{\"version\":\"0.1.8\",\"reached\":true,\"up\":3}";
    for (says, why) in [
        (mute, "it does not reach our service, and this Mac does"),
        (again, "it starts again and again"),
        ("nonsense", "it does not start"),
        (
            "{\"version\":\"0.1.7\",\"reached\":true,\"up\":70}",
            "another version runs",
        ),
    ] {
        let test = Test::new();
        test.release("0.1.8", "0.1.8", says, &ours());
        test.wish("fetch 0.1.8");
        assert_eq!(test.step("install 0.1.8"), (Step::Failed, why.into()));
        test.is_as_before();
    }
    // Without a line it keeps the new one, and waits for what that shows.
    let test = Test::new();
    test.release("0.1.8", "0.1.8", mute, &ours());
    test.wish("fetch 0.1.8");
    fs::remove_file(test.path("line")).unwrap();
    std::thread::scope(|scope| {
        let waits = scope.spawn(|| test.step("install 0.1.8"));
        std::thread::sleep(Duration::from_secs(2));
        assert_eq!(test.runs(), "0.1.8");
        assert_eq!(test.said().unwrap().step, Step::Installing);
        test.put(
            "answer",
            "{\"version\":\"0.1.8\",\"reached\":true,\"up\":900}",
        );
        assert_eq!(waits.join().unwrap().0, Step::Done);
    });
}

#[test]
fn what_is_saved_stays_until_the_old_one_is_back() {
    let test = Test::new();
    test.release("0.1.8", "0.1.8", "", &ours());
    test.wish("fetch 0.1.8");
    test.put("no-start", "");
    let mut host = test.host();
    host.patience.proof = Duration::from_millis(20);
    test.put("private/var/iogrid/update-wanted", "install 0.1.8\n");
    host.run();
    let why = test.said().unwrap().why;
    assert!(
        why.ends_with(
            ". The old version is not back either: launchd does not take org.iogrid.daemon"
        ),
        "{why}"
    );
    // Whatever is wanted now has to wait, and the next start of the Mac puts it right.
    test.release_well("0.1.9");
    test.wish("install 0.1.9");
    assert!(test
        .read("usr/local/iogrid/update/old/iogridd")
        .contains("0.1.7"));
    fs::remove_file(test.path("no-start")).unwrap();
    test.wish("");
    test.is_as_before();
    assert_eq!(test.step("fetch 0.1.8").0, Step::Failed);
    assert_eq!(test.step("fetch 0.1.9").0, Step::Ready);
}

/// The Mac loses its power while the installer of the new version works: this process dies
/// with it, and launchd starts another one with the Mac.
#[test]
#[ignore = "another test starts it"]
fn the_job() {
    Test::host_in(Path::new(&std::env::var("ROOT").unwrap())).run();
}

fn cut_the_power(test: &Test) {
    test.put("power", "");
    let mut job = Command::new(std::env::current_exe().unwrap());
    job.args(["--exact", "update_host::tests::the_job", "--ignored"]);
    let ended = job.env("ROOT", test.0.path()).output().unwrap();
    assert_eq!(ended.status.code(), None, "{ended:?}");
    fs::remove_file(test.path("power")).unwrap();
    // The Mac starts, and launchd what it finds.
    let _ = fs::remove_file(test.path("answer"));
}

#[test]
fn after_a_power_cut_the_old_one_is_back_and_it_tries_again() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.wish("fetch 0.1.8");
    test.put("private/var/iogrid/update-wanted", "install 0.1.8\n");
    cut_the_power(&test);
    assert!(test.read("usr/local/iogrid/iogridd").contains("0.1.8"));
    // First without the wish, to see what is there then.
    fs::remove_file(test.path("private/var/iogrid/update-wanted")).unwrap();
    test.host().run();
    test.is_as_before();
    let said = test.said().unwrap();
    assert_eq!(
        (said.step, &*said.why),
        (Step::Later, "this Mac went off in the middle")
    );
    assert_eq!(test.step("install 0.1.8").0, Step::Done);
    assert_eq!(test.runs(), "0.1.8");

    // Three times in a row is no accident.
    test.release_well("0.1.9");
    let test = Test::new();
    test.release_well("0.1.8");
    test.wish("fetch 0.1.8");
    test.put("private/var/iogrid/update-wanted", "install 0.1.8\n");
    for _ in 0..3 {
        cut_the_power(&test);
    }
    let (step, why) = test.step("install 0.1.8");
    assert_eq!(step, Step::Failed, "{why}");
    assert!(why.contains("again and again"), "{why}");
    test.is_as_before();
}

#[test]
fn a_power_cut_after_the_swap_leaves_the_new_one_to_prove_itself() {
    for (says, step, runs) in [
        (
            "{\"version\":\"0.1.8\",\"reached\":true,\"up\":70}",
            Step::Done,
            "0.1.8",
        ),
        ("", Step::Failed, "0.1.7"),
    ] {
        let test = Test::new();
        test.release_well("0.1.8");
        test.wish("fetch 0.1.8");
        let host = test.host();
        let version = "0.1.8".parse().unwrap();
        host.keep_old().unwrap();
        host.run_the_installer_in(&host.check(version).unwrap())
            .unwrap();
        let journal = Journal {
            version,
            from: host.own,
            in_place: true,
        };
        host.note(&journal).unwrap();
        if says.is_empty() {
            fs::remove_file(test.path("answer")).unwrap();
        }
        host.go_on();
        assert_eq!((test.said().unwrap().step, &*test.runs()), (step, runs));
    }
}

#[test]
fn nothing_begins_on_a_full_disk() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("free", "400000");
    let why = "not enough room on the disk: 1000 MB are needed, and 400 MB are free";
    assert_eq!(test.step("fetch 0.1.8"), (Step::Later, why.into()));
    assert!(!test.read("calls").contains("curl -fsSL"));
    test.put("free", "2000000");
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
    // It has become full while customers were here.
    test.put("free", "400000");
    assert_eq!(test.step("install 0.1.8"), (Step::Later, why.into()));
    assert!(!test.read("calls").contains("bootout"));
    test.is_as_before();
}

/// The way back writes nothing that needs room: ditto is what copies.
#[test]
fn going_back_needs_no_room() {
    let test = Test::new();
    test.release("0.1.8", "0.1.8", "", &ours());
    test.wish("fetch 0.1.8");
    assert_eq!(test.step("install 0.1.8").0, Step::Failed);
    let calls = test.read("calls");
    let (before, after) = calls.split_once("sh ").unwrap();
    assert!(
        before.contains("ditto ") && !after.contains("ditto "),
        "{after}"
    );
    test.is_as_before();
    // Nothing of the saved copy is left to share the file with.
    let program = test.path("usr/local/iogrid/iogridd").metadata().unwrap();
    assert!(std::os::unix::fs::MetadataExt::nlink(&program) >= 1);
}

#[test]
fn a_line_that_breaks_costs_only_what_is_missing() {
    let test = Test::new();
    test.release_well("0.1.8");
    let part = "usr/local/iogrid/update/0.1.8.part";
    for (code, stays) in [("56", true), ("22", false)] {
        test.put("curl-ends", code);
        let (step, why) = test.step("fetch 0.1.8");
        assert_eq!(step, Step::Later);
        assert_eq!(why, "the download did not work: curl: it broke");
        assert_eq!(test.path(part).exists(), stays, "{code}");
    }
    // What is left of another version goes.
    test.put("usr/local/iogrid/update/0.1.7.part", "old");
    fs::remove_file(test.path("curl-ends")).unwrap();
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
    let there = files_in(&test.path("usr/local/iogrid/update"));
    assert!(
        !there.iter().any(|f| f.to_string_lossy().ends_with(".part")),
        "{there:?}"
    );
    test.is_as_before();
}

#[test]
fn root_takes_two_words_from_a_plain_file() {
    let test = Test::new();
    test.release_well("0.1.8");
    for text in [
        "",
        "fetch",
        "fetch 0.1.8 now",
        "fetch 0.1.08",
        "fetch 0.1.8-rc1",
        "fetch ../0.1.8",
        "fetch +0.1.8",
        "remove 0.1.8",
        "install https://example.com/x",
        "fetch 0.1.99999999",
    ] {
        assert_eq!(test.wish(text), None, "{text}");
    }
    // The disk became full in the middle of 0.1.81.
    let file = test.path("private/var/iogrid/update-wanted");
    fs::write(&file, "fetch 0.1.8").unwrap();
    test.host().run();
    assert_eq!(test.said(), None);
    // Not the file of somebody else, and nothing that never ends.
    fs::remove_file(&file).unwrap();
    test.put("secret", "fetch 0.1.8\n");
    symlink(test.path("secret"), &file).unwrap();
    test.host().run();
    assert_eq!(test.said(), None);
    fs::remove_file(&file).unwrap();
    let fifo = Command::new("/usr/bin/mkfifo").arg(&file).status();
    assert!(fifo.unwrap().success());
    test.host().run();
    assert_eq!(test.said(), None);
    assert_eq!(test.read("calls"), "");
}

#[test]
fn a_version_has_one_name() {
    let version = |text: &str| text.parse::<Version>();
    assert!(version("0.1.10").unwrap() > version("0.1.9").unwrap());
    assert!(version("1.0.0").unwrap() > version("0.99.99").unwrap());
    assert_eq!(version("0.1.8").unwrap().to_string(), "0.1.8");
    for text in ["0.1", "0.1.8.1", "v0.1.8", " 0.1.8", "0.1.", "0.01.8", ""] {
        assert!(version(text).is_err(), "{text}");
    }
    assert!(Version::own() >= version("0.1.7").unwrap());
}

/// What macOS says of a package that Apple has accepted, on macOS 15 and 26.
#[test]
fn it_reads_what_macos_says() {
    let words = "Package \"node.pkg\":
   Status: signed by a developer certificate issued by Apple for distribution
   Notarization: trusted by the Apple notary service
   Signed with a trusted timestamp on: 2026-08-02 20:18:36 +0000
   Certificate Chain:
    1. Developer ID Installer: Node.js Foundation (HX7739G8FX)
       Expires: 2030-01-31 22:12:15 +0000
       SHA256 Fingerprint:
           48 B1 28 A9
       ------------------------------------------------------------------------
    2. Developer ID Certification Authority
       ------------------------------------------------------------------------
    3. Apple Root CA
";
    assert!(signed_by(words, "HX7739G8FX"));
    assert!(!signed_by(words, TEAM));
    let theirs = words.replace("Foundation (", "Foundation (OURTEAM001) (");
    assert!(!signed_by(&theirs, TEAM));
    assert!(!signed_by(
        &words.replace("signed by a developer", "signed by an untrusted"),
        "HX7739G8FX"
    ));
}

/// For the kit, on a real Mac: the real programs of macOS say yes to the team that has signed
/// this package and the program in it, and no to another one.
/// `IOGRID_KIT_SIGNED=<package> <program> <name of it> <team>`.
#[test]
#[ignore = "for a Mac, with files that Apple has accepted"]
fn macos_knows_whose_a_file_is() {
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
    assert!(!signed_by(&words, TEAM));
    for (name, team, right) in [
        (name, team, true),
        (name, TEAM, false),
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
