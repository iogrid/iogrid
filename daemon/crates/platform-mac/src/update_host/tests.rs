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
free() {
    set -- "$root"/usr/local/iogrid/update/*.pkg
    [ ! -e "$1" ] || cat "$root/free-with-it" 2>/dev/null || cat "$root/free" 2>/dev/null || echo 90000000
    [ -e "$1" ] || cat "$root/free" 2>/dev/null || echo 90000000
}
line() { sed -n "s/^$1=//p" "$2"; }
case "$name $1" in
  "curl -fsSL")
    [ ! -e "$root/curl-ends" ] || { echo "curl: it broke" >&2; echo half >"${last%%:*}.x" 2>/dev/null
        while [ "$1" != -o ]; do shift; done; echo half >>"$2"; exit "$(cat "$root/curl-ends")"; }
    while [ "$1" != -o ]; do shift; done
    [ ! -e "$root/curl-breaks" ] || { mv "$root/curl-breaks" "$root/curl-broke"; echo half >>"$2"
        echo "curl: (92) it broke" >&2; exit 92; }
    [ ! -e "$root/meanwhile" ] || mv "$root/meanwhile" "$root/private/var/iogrid/update-wanted"
    file=$root/releases/$(basename "$(dirname "$last")").pkg
    [ -e "$file" ] || { echo "curl: (22) 404" >&2; exit 22; }
    cp "$file" "$2" ;;
  "curl -fsS") [ -e "$root/line" ] ;;
  "curl -sS") [ -e "$root/line" ] || exit 7; printf 401 ;;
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
  # What nobody can delete, is here what nobody can write into.
  "chflags -R") chmod -R u+w "$last" ;;
  "launchctl print") [ -e "$root/stays-${2#system/}" ] || [ -e "$root/runs-${2#system/}" ] || exit 113 ;;
  "launchctl bootout") [ ! -e "$root/stays-${2#system/}" ] || exit 5
    rm -f "$root/runs-${2#system/}"
    [ "$2" != system/org.iogrid.daemon ] || rm -f "$root/answer" ;;
  "launchctl bootstrap")
    label=$(basename "$3" .plist)
    [ ! -e "$root/refuses-$label" ] && [ ! -e "$root/runs-$label" ] || exit 5
    : >"$root/runs-$label"
    case "$3" in *org.iogrid.daemon.plist) [ ! -e "$root/no-start" ] || { rm "$root/runs-$label"; exit 5; }
        sed -n 's/^#says \(..*\)/\1/p' "$root/usr/local/iogrid/iogridd" >"$root/answer" ;; esac ;;
  "sh "*) exec /bin/sh "$@" ;;
  "stat -f") echo 501 ;;
  "df -Pk")
    echo "Filesystem 1024-blocks Used Available Capacity Mounted on"
    echo "/dev/disk3s5 482797652 300000000 $(free) 77% /System/Volumes/Data" ;;
  "pgrep "*) exit 1 ;;
esac
"##;

/// The installer that a new program carries, as far as it matters here.
const INSTALLER: &str = r##"#!/bin/sh
root=${0%/usr/local/*}
[ "$1" = update ] && [ "$IOGRID_BIN_DIR" = /usr/local/iogrid ] && [ -z "$WHAT" ] || exit 9
[ ! -e "$root/in-the-way" ] || { : >"$root/busy"; echo "[iogrid] Something else uses port 7070. Then run this again."; exit 1; }
"$root/bin/launchctl" bootout system/org.iogrid.daemon
[ ! -e "$root/meanwhile" ] || mv "$root/meanwhile" "$root/private/var/iogrid/update-wanted"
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
            "usr/bin/chflags",
            "usr/bin/dscl",
            "usr/bin/stat",
            "bin/df",
            "bin/launchctl",
            "bin/sh",
        ] {
            test.put_program(name, TOOLS);
        }
        for name in [
            "calls",
            "line",
            "releases/x",
            "private/var/iogrid/x",
            "private/var/run/x",
        ] {
            test.put(name, "");
        }
        for name in ["daemon", "vm-host", "tools", "update"] {
            let file = format!("Library/LaunchDaemons/org.iogrid.{name}.plist");
            test.put(&file, "old");
        }
        test.put("Library/LaunchDaemons/com.example.plist", "of somebody");
        test.put("Applications/iogridd.app/of", TEAM);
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
                // It is busy for a moment.
                if fs::remove_file(answer.with_file_name("busy")).is_ok() {
                    continue;
                }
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

    /// After a pause between two tries to go back.
    fn later(&self) {
        let tries = self.path("private/var/run/org.iogrid.update");
        if let Ok(file) = fs::File::options().write(true).open(tries) {
            let long_ago = std::time::SystemTime::now() - Duration::from_secs(9 * 60);
            file.set_modified(long_ago).unwrap();
        }
    }

    fn said(&self) -> Option<Said> {
        crate::update::said(&self.path("Library/Application Support/iogrid/update.json"))
    }

    fn step(&self, wish: &str) -> (Step, String) {
        let said = self.wish(wish).unwrap();
        (said.step, said.why)
    }

    /// The change to 0.1.8 takes longer than a proof may, because nobody can say how it is. Then
    /// our service answers it.
    fn waits_for_its_proof(&self) {
        let (meanwhile, end) = std::thread::scope(|scope| {
            let job = scope.spawn(|| self.step("install 0.1.8"));
            let begun = Instant::now();
            while self.runs() != "0.1.8" && begun.elapsed() < Duration::from_secs(60) {
                std::thread::sleep(Duration::from_millis(5));
            }
            std::thread::sleep(Duration::from_secs(1));
            let meanwhile = (self.runs(), self.said().unwrap().step);
            let reached = "{\"version\":\"0.1.8\",\"reached\":true,\"up\":900}";
            self.put("answer", reached);
            (meanwhile, job.join().unwrap())
        });
        assert_eq!(meanwhile, ("0.1.8".into(), Step::Installing));
        assert_eq!(end, (Step::Done, String::new()));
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
        assert_eq!(self.read("Applications/iogridd.app/of"), TEAM);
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
        (
            "",
            "0.1.8",
            "the package is not signed by us. macOS says: Status: no signature",
        ),
        (
            &*format!("team={theirs}\nprogram={TEAM}\n"),
            "0.1.8",
            "the package is not signed by us. macOS says: Status: signed by a developer",
        ),
        // A certificate that somebody has made himself, with our name on it.
        (
            &*format!("{}homemade=yes\n", ours()),
            "0.1.8",
            "the package is not signed by us. macOS says: Status: signed by untrusted certificate",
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
    // Each time iogridd waits longer.
    let last = "refused 0.1.8\n";
    assert_eq!(test.read("usr/local/iogrid/update/counts"), last.repeat(7));
    assert_eq!(test.wish("fetch 0.1.8").unwrap().times, 8);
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
    test.waits_for_its_proof();
}

/// Our database is away: the program hears that, and root's question, which needs none, does not.
#[test]
fn a_service_that_cannot_answer_now_does_not_count_against_it() {
    let test = Test::new();
    let says = "{\"version\":\"0.1.8\",\"reached\":false,\"up\":70,\"away\":true}";
    test.release("0.1.8", "0.1.8", says, &ours());
    test.wish("fetch 0.1.8");
    test.waits_for_its_proof();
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
    let words = ". Not all of the old version is back: launchd does not take org.iogrid.daemon";
    assert!(why.contains(words), "{why}");
    // Whatever is wanted now has to wait, and the next start of the Mac puts it right.
    test.release_well("0.1.9");
    test.wish("install 0.1.9");
    assert!(test
        .read("usr/local/iogrid/update/old/iogridd")
        .contains("0.1.7"));
    fs::remove_file(test.path("no-start")).unwrap();
    // Not all the time.
    test.wish("");
    assert_eq!(test.runs(), "nothing");
    test.later();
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
    for name in ["daemon", "vm-host", "tools"] {
        let _ = fs::remove_file(test.path(&format!("runs-org.iogrid.{name}")));
    }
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
    for step in [Step::Later, Step::Later, Step::Failed] {
        test.put("private/var/iogrid/update-wanted", "install 0.1.8\n");
        cut_the_power(&test);
        test.host().run();
        assert_eq!(test.said().unwrap().step, step);
    }
    let why = test.said().unwrap().why;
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
        let all = host.check(version).unwrap();
        assert!(host.run_the_installer_in(&all).is_ok());
        let journal = "{\"version\":\"0.1.8\",\"from\":\"0.1.7\",\"in_place\":true}";
        test.put("usr/local/iogrid/update/journal", journal);
        if says.is_empty() {
            fs::remove_file(test.path("answer")).unwrap();
        }
        assert!(host.go_on());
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

/// It is only "ready" when the change would begin: else no new customers come, for nothing.
#[test]
fn what_would_not_fit_is_not_ready() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("free", "1100000");
    test.put("free-with-it", "900000");
    let why = "not enough room on the disk: 1000 MB are needed, and 900 MB are free";
    for _ in 0..2 {
        assert_eq!(test.step("fetch 0.1.8"), (Step::Later, why.into()));
    }
    // It is here, and is not unpacked again as long as there is no room.
    let calls = test.read("calls");
    assert_eq!(calls.matches("--expand-full").count(), 1, "{calls}");
    fs::remove_file(test.path("free-with-it")).unwrap();
    assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
    assert_eq!(test.read("calls").matches("curl -fsSL").count(), 1);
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

/// One service that does not end, or that launchd does not take, must not keep iogridd away.
#[test]
fn the_old_program_runs_again_whatever_else_is_wrong() {
    for wrong in ["stays-org.iogrid.vm-host", "refuses-org.iogrid.tools"] {
        let test = Test::new();
        test.release("0.1.8", "0.1.8", "", &ours());
        test.wish("fetch 0.1.8");
        test.put(wrong, "");
        let (step, why) = test.step("install 0.1.8");
        assert_eq!(step, Step::Failed, "{wrong}: {why}");
        assert!(
            why.starts_with("The new program does not come up."),
            "{why}"
        );
        assert_eq!(test.runs(), "0.1.7", "{wrong}: {why}");
        assert!(test.read("usr/local/iogrid/iogridd").contains("0.1.7"));
        // launchd starts the job again, and it does the rest as soon as it can. The customers
        // of the program that runs hear nothing of it.
        fs::remove_file(test.path(wrong)).unwrap();
        let calls = test.read("calls").len();
        test.later();
        test.put("private/var/iogrid/update-wanted", "");
        test.host().run();
        test.is_as_before();
        let calls = &test.read("calls")[calls..];
        let iogridd = "bootout system/org.iogrid.daemon";
        assert!(!calls.contains(iogridd), "{wrong}: {calls}");
        assert!(!test.path("usr/local/iogrid/update/journal").exists());
        assert!(test.path("runs-org.iogrid.tools").exists());
        // And this version stays away.
        assert_eq!(test.step("fetch 0.1.8").0, Step::Failed);
    }
}

/// A full disk took the last word of root, or the Mac went off before the journal was there.
#[test]
fn no_word_says_for_ever_that_root_is_at_work() {
    for step in ["installing", "fetching"] {
        let test = Test::new();
        let said = format!("{{\"version\":\"0.1.8\",\"step\":\"{step}\",\"why\":\"\"}}");
        test.put("Library/Application Support/iogrid/update.json", &said);
        test.host().run();
        let said = test.said().unwrap();
        assert_eq!((said.step, &*said.why), (Step::Later, "it broke off"));
    }
}

#[test]
fn what_is_in_the_way_of_the_installer_may_pass() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("in-the-way", "");
    for _ in 0..3 {
        assert_eq!(test.step("fetch 0.1.8").0, Step::Ready);
        let (step, why) = test.step("install 0.1.8");
        assert_eq!(step, Step::Later, "{why}");
        assert_eq!(why, "Something else uses port 7070. Then run this again.");
        test.is_as_before();
    }
    // Nothing was changed, so nobody was cut off.
    assert!(!test.read("calls").contains("bootout"));
    fs::remove_file(test.path("in-the-way")).unwrap();
    test.wish("fetch 0.1.8");
    assert_eq!(test.step("install 0.1.8").0, Step::Done);

    // Also when the disk is full just then.
    let test = Test::new();
    test.release_well("0.1.8");
    test.wish("fetch 0.1.8");
    test.put("usr/local/iogrid/update/install.sh/x", "");
    assert_eq!(test.step("install 0.1.8").0, Step::Later);
    test.is_as_before();
    assert!(!test.read("calls").contains("bootout"));

    // But not for ever.
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("in-the-way", "");
    let tries = (0..30).find(|_| {
        test.wish("fetch 0.1.8");
        test.step("install 0.1.8").0 == Step::Failed
    });
    assert!(tries.is_some_and(|n| n >= 3), "{tries:?}");
    test.is_as_before();
}

/// Every administrator can put something else into /Applications without a password.
#[test]
fn root_brings_back_no_icon_of_a_stranger() {
    let test = Test::new();
    test.put("Applications/iogridd.app/of", "SOMEBODY22");
    test.release("0.1.8", "0.1.8", "", &ours());
    test.wish("fetch 0.1.8");
    assert_eq!(test.step("install 0.1.8").0, Step::Failed);
    assert_eq!(test.runs(), "0.1.7");
    assert_eq!(test.read("Applications/iogridd.app/of"), "new\n");
    let shown = "launchctl kickstart -k gui/";
    assert!(!test.read("calls").contains(shown), "nothing has changed");
}

/// Every administrator can put something there that ditto does not copy.
#[test]
fn an_icon_that_cannot_be_copied_keeps_no_version_away() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("Applications/iogridd.app/no", "");
    let no = test.path("Applications/iogridd.app/no");
    fs::set_permissions(&no, fs::Permissions::from_mode(0o000)).unwrap();
    test.wish("fetch 0.1.8");
    assert_eq!(test.step("install 0.1.8"), (Step::Done, String::new()));
    assert_eq!(test.runs(), "0.1.8");
}

/// Nor one of a stranger with a file that is protected from being deleted.
#[test]
fn an_icon_that_cannot_be_deleted_keeps_no_version_away() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("Applications/iogridd.app/of", "SOMEBODY22");
    test.put("Applications/iogridd.app/no/file", "");
    let no = test.path("Applications/iogridd.app/no");
    fs::set_permissions(&no, fs::Permissions::from_mode(0o555)).unwrap();
    test.wish("fetch 0.1.8");
    let said = test.step("install 0.1.8");
    fs::set_permissions(&no, fs::Permissions::from_mode(0o755)).unwrap();
    assert_eq!(said, (Step::Done, String::new()));
}

/// The Mac went off after it had copied such an icon, and before it could free the copy.
#[test]
fn a_copy_that_cannot_be_deleted_keeps_no_version_away() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("usr/local/iogrid/update/old/iogridd.app/no/file", "");
    let no = test.path("usr/local/iogrid/update/old/iogridd.app/no");
    fs::set_permissions(&no, fs::Permissions::from_mode(0o555)).unwrap();
    test.wish("fetch 0.1.8");
    let said = test.step("install 0.1.8");
    let _ = fs::set_permissions(&no, fs::Permissions::from_mode(0o755));
    assert_eq!(said, (Step::Done, String::new()));
}

/// Two bad ones in turn: each is tried once.
#[test]
fn every_version_that_failed_is_remembered() {
    let test = Test::new();
    for version in ["0.1.8", "0.1.9"] {
        test.release(version, version, "", &ours());
        test.wish(&format!("fetch {version}"));
        assert_eq!(test.step(&format!("install {version}")).0, Step::Failed);
    }
    let calls = test.read("calls");
    for version in ["0.1.8", "0.1.9"] {
        assert_eq!(test.step(&format!("fetch {version}")).0, Step::Failed);
    }
    assert_eq!(test.read("calls"), calls);
}

#[test]
fn a_file_without_an_end_does_not_fill_the_disk() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("curl-ends", "63");
    for _ in 0..2 {
        test.step("fetch 0.1.8");
        assert!(!test.path("usr/local/iogrid/update/0.1.8.part").exists());
    }
}

/// The Mac went off after the change. The job that sees the new version prove itself is still that
/// of the old one.
#[test]
fn after_a_proof_the_old_job_takes_no_wish() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.release_well("0.1.9");
    test.wish("fetch 0.1.9");
    let host = test.host();
    let version = "0.1.9".parse().unwrap();
    host.keep_old().unwrap();
    let all = host.check(version).unwrap();
    assert!(host.run_the_installer_in(&all).is_ok());
    let journal = "{\"version\":\"0.1.9\",\"from\":\"0.1.7\",\"in_place\":true}";
    test.put("usr/local/iogrid/update/journal", journal);
    for wish in ["fetch 0.1.8", "install 0.1.8"] {
        test.wish(wish);
        assert_eq!(test.runs(), "0.1.9", "{wish}");
        assert_eq!(test.said().unwrap().version.to_string(), "0.1.9", "{wish}");
        test.put("usr/local/iogrid/update/journal", journal);
    }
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

/// A laptop may be awake for a few minutes only, and the next look is ten minutes away.
#[test]
fn after_a_line_that_broke_it_goes_on_at_once() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.put("curl-breaks", "");
    assert_eq!(test.step("fetch 0.1.8"), (Step::Ready, String::new()));
    let calls = test.read("calls");
    let gets = calls
        .lines()
        .filter(|it| it.starts_with("curl -fsSL -C - --http1.1 "));
    assert_eq!(gets.count(), 2);
    // Not for ever, and not at all where nothing comes.
    fs::remove_file(test.path("usr/local/iogrid/update/0.1.8.pkg")).unwrap();
    test.put("curl-ends", "56");
    assert_eq!(test.step("fetch 0.1.8").0, Step::Later);
    assert_eq!(test.read("calls").matches("curl -fsSL").count(), 2 + 5);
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

/// launchd starts the job for a change of the file, and forgets a change while the job runs.
#[test]
fn a_wish_that_comes_while_root_works_is_not_lost() {
    let test = Test::new();
    test.release_well("0.1.8");
    test.release_well("0.1.9");
    test.put("meanwhile", "fetch 0.1.9\n");
    let said = test.wish("fetch 0.1.8").unwrap();
    assert!(!test.path("meanwhile").exists());
    assert_eq!(
        (said.version.to_string(), said.step),
        ("0.1.9".into(), Step::Ready)
    );

    // After a change the job of the old program does nothing more: it does not know that it is
    // the old one, and 0.1.8 would be a newer one for it.
    test.put("meanwhile", "install 0.1.8\n");
    test.wish("install 0.1.9");
    assert!(!test.path("meanwhile").exists());
    assert_eq!(test.runs(), "0.1.9");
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

/// Nobody of us sees that Mac: its own words are all that we get.
#[test]
fn a_refusal_carries_the_words_of_macos() {
    let broken = "Package \"x\":\n   Status: package is invalid (checksum did not verify)\n";
    assert_eq!(
        what_it_says(broken),
        "Status: package is invalid (checksum did not verify)"
    );
    assert_eq!(
        what_it_says("one\n  could not open it \n"),
        "could not open it"
    );
    assert_eq!(what_it_says(""), "nothing");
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

    // Apple has given somebody a certificate, it has not seen his package, and he has made the
    // certificate for himself. In its name there can be ends of lines.
    let right = "Status: signed by a developer certificate issued by Apple for distribution
   Notarization: trusted by the Apple notary service
    1. Developer ID Installer: Somebody (OURTEAM001)";
    let accepted = words.replace("Node.js Foundation", "%");
    let unseen = accepted.replace("   Notarization: trusted by the Apple notary service\n", "");
    let homemade = unseen
        .replace(
            "a developer certificate issued by Apple for distribution",
            "untrusted certificate",
        )
        .replace("Developer ID Installer: % (HX7739G8FX)", "%");
    assert!(homemade.contains("untrusted") && homemade.contains("1. %\n"));
    for said in [&accepted, &unseen, &homemade] {
        for name in [
            "Evil".to_string(),
            right.to_string(),
            format!("Evil\n{right}"),
            format!("\n{right}"),
            format!("{right}\nEvil"),
            format!("Evil\r\n{right}\r\n"),
        ] {
            let named = said.replace('%', &name);
            // Before the words of macOS too, and after them.
            let (before, after) = (format!("{right}\n{named}"), format!("{named}{right}\n"));
            for said in [&named, &before, &after] {
                assert!(!signed_by(said, TEAM), "he has only said it:\n{said}");
            }
        }
    }
}
