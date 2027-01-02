//! Orders for Android, from the image to the end of a build. The machine is a stand-in
//! (`stand-in/linux`), and so is all that comes from the internet: no test may accept
//! Google's licence or fetch its kit.

use super::*;
use crate::android::{Archive, Kit, Linux, BASE, NAME, NUMBER, RECIPE};
use crate::api::Assignment;
use crate::platform::Platform::{Android, Ios};
use crate::scripts::Pattern;

/// Where a machine has our help for React Native, from the home of the stand-in.
const HERMES: &str = "root/usr/local/bin/iogrid-hermesc";
const FOR_GRADLE: &str = ".gradle/init.d/iogrid.gradle";

/// What the machines find outside: Java and Node, and a kit with one file in each part.
const INTERNET: &str = r##"
import io, sys, tarfile, zipfile
folder = sys.argv[1] + "/"
def program(text): return ("#!/bin/bash\n" + text + "\n").encode()
def tar(name, path, text):
    with tarfile.open(folder + name, "w:gz") as t:
        i = tarfile.TarInfo(path); i.size = len(program(text)); i.mode = 0o755
        t.addfile(i, io.BytesIO(program(text)))
def zip(name, path, text):
    with zipfile.ZipFile(folder + name, "w") as z:
        i = zipfile.ZipInfo(path); i.external_attr = 0o755 << 16
        z.writestr(i, program(text))
tar("java.tar.gz", "jdk-17/bin/java", "echo 'openjdk version \"17.0.21\"' >&2")
tar("node.tar.gz", "node-v22/bin/node", "echo v22.24.0")
tar("phone.tar.gz", "iogrid-phone/iogrid-phone", sys.argv[2])
zip("tools.zip", "platform-tools/adb", "echo adb")
zip("platform.zip", "platform-36/android.jar", "echo jar")
zip("build-tools.zip", "android-16/aapt2", "echo 'Android Asset Packaging Tool'")
"##;
/// As Google writes it, and as its own tool reads that.
const LICENCE: &str = "Terms &amp; conditions\n   of   a kit\n\n  1. No &lt;copies&gt;\n";
const LICENCE_READ: &str = "Terms & conditions of a kit\n\n1. No <copies>";

/// A phone as the contract wants it. What it was asked is in its log.
const PHONE: &str = r#"
echo "$*" >> "$HOME/phone-calls"
[ "$1" != start ] || [ ! -e "$HOME/broken-phone" ] || exit "$(cat "$HOME/broken-phone")"
[ "$1" != picture ] || echo a-picture > "$2"
"#;

fn internet(mac: &Mac) -> Linux {
    let folder = mac.path("internet");
    std::fs::create_dir_all(&folder).unwrap();
    let python = ["-I", "-c", INTERNET, folder.to_str().unwrap(), PHONE];
    assert!(Command::new("python3")
        .args(python)
        .status()
        .unwrap()
        .success());
    mac.write("internet/list.xml", &list(LICENCE));
    mac.write("licence", LICENCE_READ);
    let sum = Command::new("sha1sum").arg(mac.path("licence")).output();
    let sum = String::from_utf8(sum.unwrap().stdout).unwrap();
    let archive = |folder: &str, file: &str| Archive {
        folder: folder.into(),
        sha256: sha256(&std::fs::read(mac.path("internet").join(file)).unwrap()),
        address: format!("https://example.org/{file}"),
    };
    Linux {
        root: "$HOME/root".into(),
        tools: vec![
            archive("/opt/java-17", "java.tar.gz"),
            archive("/opt/node-22", "node.tar.gz"),
            archive("/opt/iogrid-phone", "phone.tar.gz"),
        ],
        kit: Kit {
            list: "https://example.org/list.xml".into(),
            licence: sum[..40].into(),
            parts: vec![
                archive("platform-tools", "tools.zip"),
                archive("platforms/android-36", "platform.zip"),
                archive("build-tools/36.0.0", "build-tools.zip"),
            ],
        },
        phone: Linux::default().phone,
    }
}

fn list(licence: &str) -> String {
    let other = "<license id=\"android-googletv-license\" type=\"text\">other</license>";
    format!(
        "<sdk>{other}<license id=\"android-sdk-license\" type=\"text\">{licence}</license></sdk>"
    )
}

/// The owner allows builds for these.
fn settings_for(mac: &Mac, platforms: &[Platform]) -> Settings {
    let mut settings = mac.settings();
    settings.platforms = platforms.to_vec();
    settings.linux = internet(mac);
    settings
}

/// A Mac that has made its image for Android, and has one for the iPhone too.
async fn a_mac_for_both() -> (Mac, Settings) {
    let mac = Mac::new();
    let settings = settings_for(&mac, &[Ios, Android]);
    make(&settings).await.unwrap();
    (mac, settings)
}

async fn make(settings: &Settings) -> Result<Image, String> {
    let (said, say) = listener();
    let made = Images::new(settings).run(&Job::Android, say).await;
    made.map_err(|e| format!("{e:?}, {}", said.lock().unwrap()))
}

fn order(attempt: &str, command: &str) -> Value {
    json!({
        "attempt_id": attempt,
        "protocol": 2,
        "platform": "android",
        "source": "upload",
        "build_command": command,
        "image": "iogrid-android:1",
        "memory_mib": 12288,
        "cpu": 6,
        "env": {},
        "secrets": {},
        "artifact_paths": [],
        "timeout_secs": 60,
    })
}

// ---- the contract ----

#[test]
fn an_order_is_read_as_the_contract_says() {
    for case in contract("assignments") {
        let name = case["name"].as_str().unwrap();
        let allowed: Vec<Platform> = serde_json::from_value(case["allowed"].clone()).unwrap();
        let read = serde_json::from_value::<Assignment>(case["assignment"].clone());
        let taken = read.ok().filter(|a| a.refusal(&allowed).is_none());
        match case["does"].as_str().unwrap() {
            "give_back" => assert!(taken.is_none(), "{name}"),
            "build" => {
                let a = taken.unwrap_or_else(|| panic!("{name}"));
                assert_eq!(a.platform.word(), case["platform"], "{name}");
                let (image, memory) = match a.platform {
                    Ios => (&case["assignment"]["tart_image"], 8192),
                    Android => (&case["assignment"]["image"], 12288),
                };
                assert_eq!((a.image(), a.memory()), (image.as_str().unwrap(), memory));
            }
            other => panic!("{name}: the contract has a new word: {other}"),
        }
    }
}

#[test]
fn the_usual_results_of_android_are_found() {
    // Those of a build that went well, and those of one that failed.
    for (patterns, found) in [
        ("patterns", "found"),
        ("patterns_on_failure", "found_on_failure"),
    ] {
        let patterns = contract_of("results")[patterns].take();
        let patterns: Vec<String> = serde_json::from_value(patterns).unwrap();
        assert!(!patterns.is_empty());
        let patterns: Vec<Pattern> = patterns
            .iter()
            .map(|p| Pattern::parse(p).unwrap())
            .collect();
        for case in contract("results") {
            let path = case["path"].as_str().unwrap();
            // A folder that fits is a result too, with all that is in it.
            let parts = path.match_indices('/').map(|(at, _)| &path[..at]);
            let fits = parts
                .chain([path])
                .any(|p| patterns.iter().any(|q| q.matches(p)));
            assert_eq!(case[found], fits, "{found}: {path}");
        }
    }
}

// ---- the image and a build ----

#[tokio::test]
async fn a_mac_makes_the_image_for_android_and_builds_with_it() {
    let mac = Mac::without_image();
    mac.write("disk-gb", "60");
    let mut settings = settings_for(&mac, &[Android]);
    settings.limits.check = Duration::from_millis(100);
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("ready").await;

    let calls = mac.read("calls");
    assert!(calls.contains(&format!("pull {BASE}")), "{calls}");
    assert_eq!(mac.count("pull"), 1, "{calls}");
    let line = |begin: &str| {
        let line = calls.lines().find(|c| c.starts_with(begin));
        line.unwrap_or_else(|| panic!("no {begin} in {calls}"))
    };
    let set = line("set iogridd-making-android ");
    for option in [" --disk-size 60", " --memory 8192", " --random-mac"] {
        assert!(set.contains(option), "{option} in {set}");
    }
    let run = line("run ");
    for option in [" --net-softnet-block=@host,", " --rosetta=rosetta "] {
        assert!(run.contains(option), "{option} in {run}");
    }
    assert!(!run.contains("--dir"), "{run}");
    assert!(!calls.contains("stop iogridd-making-android"), "{calls}");

    let image = mac.image_for_android();
    let record = Record::read(&image).unwrap();
    assert_eq!((record.platform, record.recipe), (Android, NUMBER));
    assert_eq!(record.android_recipe, RECIPE);
    assert_eq!((record.from.as_str(), record.slow.as_str()), (BASE, ""));
    let home = image.join("home");
    let read = |name: &str| std::fs::read_to_string(home.join(name)).unwrap();
    let done = read("guest-calls");
    let mut rest = done.as_str();
    for step in [
        "mount -t virtiofs rosetta ",
        "dpkg --add-architecture amd64",
        "apt-get ",
        "resize2fs /dev/vda1",
        "curl ",
        "systemctl mask --now ssh.service ssh.socket",
        "docker pull -q docker.io/redroid/redroid@sha256:46478a567194",
        "docker tag ",
        "modprobe binder_linux devices=binder,hwbinder,vndbinder",
        "shutdown -h now",
    ] {
        let at = rest.find(step);
        let at = at.unwrap_or_else(|| panic!("{step} in {done}"));
        rest = &rest[at..];
    }
    assert!(installs_a_compiler(&done), "{done}");
    // The file for Gradle names the program by the place where it is.
    assert_eq!(read(HERMES), include_str!("../../android/iogrid-hermesc"));
    let gradle = read(FOR_GRADLE);
    assert_eq!(gradle, include_str!("../../android/iogrid.gradle"));
    let there = HERMES.strip_prefix("root").unwrap();
    assert!(gradle.contains(&format!("set('{there}')")), "{gradle}");
    let agent = "root/etc/systemd/system/tart-guest-agent.service.d/iogrid.conf";
    assert_eq!(read(agent), "[Service]\nOOMPolicy=continue\n");
    // The phone has shown a picture, and it has ended.
    let phone = read("phone-calls");
    assert!(phone.starts_with("start\npicture "), "{phone}");
    assert!(phone.ends_with("stop\n"), "{phone}");
    // The phone is the program that the image has, and not the text of this version.
    let phone = home.join("root/usr/local/bin/iogrid-phone");
    let to = std::fs::read_link(phone).unwrap();
    assert!(to.ends_with("opt/iogrid-phone/iogrid-phone"), "{to:?}");
    assert!(read("root/opt/iogrid-phone/iogrid-phone").contains("phone-calls"));
    // Google's kit was tried in a copy, and the image has nothing of it.
    let kit = std::fs::read_dir(home.join("root/opt/android-kit")).unwrap();
    assert_eq!(kit.count(), 0);
    assert_eq!(mac.left(), [""; 0]);
    assert!(!mac.path("state/ios-image/android-incoming/cache").exists());

    // 32 GB, without what stays for the owner.
    let offer = "platforms=android&memory_mib=28672&machines_mib=28672&images=iogrid-android%3A1";
    wait_for("the offer", || service.last_poll().contains(offer)).await;
    let mut a = order(
        ONE,
        r#"test "$(cat hello.txt)" = hi && test "$PWD" = "$HOME/build/repo"
echo "for $IOGRID_PLATFORM, phone at $ANDROID_SERIAL, $COLOUR, $TOKEN"
java -version; "$ANDROID_HOME/build-tools/36.0.0/aapt2" version
test "$ANDROID_HOME" = "$ANDROID_SDK_ROOT"; cat "$ANDROID_HOME/licenses/android-sdk-license"
mkdir -p app/build/outputs/apk/debug app/build/reports/tests
echo the-app > app/build/outputs/apk/debug/app-debug.apk
echo it-went-well > app/build/reports/tests/index.html"#,
    );
    a["env"] = json!({ "COLOUR": "blue" });
    a["secrets"] = json!({ "TOKEN": "s3cret-value" });
    a["artifact_paths"] = json!(["**/build/outputs/apk/**/*.apk", "app/build/reports"]);
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    service.give(vec![a]);
    let end = service.end_of(ONE).await;
    let well = json!({ "status": "succeeded", "exit_code": 0, "note": "" });
    let log = service.seen().log.clone();
    assert_eq!(end, well, "{log}");
    for words in [
        "for android, phone at 127.0.0.1:5555, blue, ***\n",
        "openjdk version \"17.0.21\"\n",
        "Android Asset Packaging Tool\n",
        &settings.linux.kit.licence,
    ] {
        assert!(log.contains(words), "{words} in {log}");
    }
    {
        let seen = service.seen();
        assert_eq!(seen.results["app-debug.apk"], b"the-app\n");
        assert!(seen.results["reports.zip"].starts_with(b"PK"));
    }
    let calls = mac.read("calls");
    let vm = format!("iogridd-android-{ONE}");
    assert!(
        calls.contains(&format!("set {vm} --memory 12288 --cpu 6\n")),
        "{calls}"
    );
    let run = calls
        .lines()
        .find(|c| c.starts_with("run ") && c.ends_with(&vm));
    let run = run.unwrap();
    assert!(
        run.contains("@host,224.0.0.0/4,203.0.113.64/27,out proto tcp port 25 --rosetta=rosetta"),
        "{run}"
    );
    // Everything of it is gone, and no file has its secret.
    assert_eq!(mac.left(), [""; 0]);
    assert_eq!(
        files_with(mac.0.path(), "s3cret-value"),
        [""; 0].map(PathBuf::from)
    );
    program.end().await;
}

// What the tests have written is what somebody looks for then: the film above all. Apple's
// programs are in no machine for Android, and nobody waits for them.
#[tokio::test]
async fn a_failed_build_for_android_returns_what_its_tests_wrote() {
    let (mac, mut settings) = a_mac_for_both().await;
    // Asked for them, the build would not come to its end in time.
    settings.limits.measure = Duration::from_secs(600);
    let mut a = order(
        ONE,
        r"mkdir -p build/reports/tests app/build/test-results/debug app/build/outputs/apk
echo the-film > build/reports/phone.mp4; echo it-broke > build/reports/tests/index.html
echo '<testsuite/>' > app/build/test-results/debug/TEST-Shop.xml
echo half > app/build/outputs/apk/app-debug.apk; exit 7",
    );
    a["build_id"] = "b-1".into();
    a["nonce"] = "of-this-order".into();
    a["artifact_paths"] = contract_of("results")["patterns"].take();
    a["artifact_paths_on_failure"] = contract_of("results")["patterns_on_failure"].take();
    let source = archive(&[("hello.txt", b"hi\n")]);
    let service = Service::new(vec![]).await;
    service.seen().source = source.clone();
    service.give(vec![a]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let end = service.whole_end_of(ONE).await;
    let log = service.seen().log.clone();
    assert_eq!(
        (&end["status"], &end["exit_code"], &end["failure"]),
        (&json!("failed"), &json!(7), &json!("command")),
        "{log}"
    );
    assert_eq!(
        end["measured"],
        json!({ "image": BASE, "source_sha256": sha256(&source) })
    );
    {
        let seen = service.seen();
        assert!(seen.results.is_empty(), "{log}");
        // The app of a build that has failed is asked for by nobody.
        let names: Vec<_> = seen.on_failure.keys().collect();
        assert_eq!(names, ["TEST-Shop.xml", "phone.mp4", "tests.zip"], "{log}");
        assert_eq!(seen.on_failure["phone.mp4"], b"the-film\n");
        let [(3, envelope)] = &seen.statements[..] else {
            panic!("one statement when all files are there: {log}");
        };
        let s = statement_of(&mac, envelope);
        assert_eq!(s["subject"].as_array().unwrap().len(), 3);
        let build = &s["predicate"]["buildDefinition"];
        let kind = build["buildType"].as_str().unwrap();
        assert!(kind.ends_with("#android-build-that-failed-v1"), "{kind}");
        assert_eq!(build["externalParameters"]["platform"], "android");
        assert_eq!(build["externalParameters"]["nonce"], "of-this-order");
        assert_eq!(
            build["internalParameters"]["image"],
            json!({ "name": "iogrid-android:1", "made_on_this_mac": true })
        );
    }
    assert_eq!(mac.left(), [""; 0]);
    program.end().await;
}

#[tokio::test]
async fn builds_for_both_run_one_after_the_other() {
    let (mac, settings) = a_mac_for_both().await;
    let says = r#"echo "for $IOGRID_PLATFORM""#;
    let service = Service::new(vec![
        build(
            ONE,
            &format!("{says}; while [ ! -e go ]; do sleep 0.05; done"),
        ),
        order(TWO, says),
    ])
    .await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "for ios").await;
    // One machine at a time is what the owner has said, and what waits counts too.
    let left = "platforms=ios%2Candroid&memory_mib=8192&";
    wait_for("the poll", || service.last_poll().contains(left)).await;
    assert_eq!(mac.left(), [format!("iogridd-ios-{ONE}")]);
    let repo = format!("state/tart/vms/iogridd-ios-{ONE}/home/build/repo/go");
    mac.write(&repo, "");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    assert!(service.seen().log.contains("for android"));
    let calls = mac.read("calls");
    let run = |vm: &str| {
        calls
            .lines()
            .any(|c| c.starts_with("run ") && c.contains(vm))
    };
    assert!(run(ONE) && run(TWO));
    // The order for the iPhone names no processors: all but the owner's two.
    let set = format!("set iogridd-ios-{ONE} --memory 8192 --cpu 8\n");
    assert!(calls.contains(&set), "{calls}");
    let all = "memory_mib=28672&";
    wait_for("the memory", || service.last_poll().contains(all)).await;
    assert_eq!(mac.left(), [""; 0]);
    program.end().await;
}

// Its making, the look at a copy and a build: nobody reaches the home from any of them, also
// when it is seen under two addresses.
#[tokio::test]
async fn the_machines_for_android_may_not_reach_what_those_for_the_iphone_may_not() {
    let mac = Mac::new();
    let mut settings = settings_for(&mac, &[Ios, Android]);
    settings.outside = Outside::new(|| Ok(vec![[198, 51, 100, 9].into(), [192, 0, 2, 7].into()]));
    make(&settings).await.unwrap();
    let service = Service::new(vec![build(ONE, "true"), order(TWO, "true")]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    for id in [ONE, TWO] {
        assert_eq!(service.end_of(id).await["status"], "succeeded");
    }
    program.end().await;
    let calls = mac.read("calls");
    let closed = " --net-softnet-block=@host,224.0.0.0/4,192.0.2.0/24,198.51.100.0/24,\
                  203.0.113.64/27,out proto tcp port 25 ";
    let runs: Vec<_> = calls.lines().filter(|c| c.starts_with("run ")).collect();
    assert_eq!(runs.len(), 4, "{calls}");
    for run in runs {
        assert!(run.contains(closed), "{run}");
    }
}

#[tokio::test]
async fn a_build_waits_until_there_is_memory_for_its_machine() {
    let (mac, mut settings) = a_mac_for_both().await;
    settings.max_builds = 2;
    let wait = "echo begins; while [ ! -e go ]; do sleep 0.05; done";
    let mut orders = vec![order(ONE, wait), order(TWO, "echo second-one")];
    for a in &mut orders {
        a["memory_mib"] = 16384.into();
    }
    let service = Service::new(orders).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "begins").await;
    let nothing_left = "max_builds=2&platforms=ios%2Candroid&memory_mib=0&";
    wait_for("the poll", || service.last_poll().contains(nothing_left)).await;
    service.more_polls(5).await;
    assert_eq!(mac.left(), [format!("iogridd-android-{ONE}")]);
    mac.write(
        &format!("state/tart/vms/iogridd-android-{ONE}/home/build/repo/go"),
        "",
    );
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    // The second got its machine when the first one was gone.
    let calls = mac.read("calls");
    let at = |call: String| {
        calls
            .find(&call)
            .unwrap_or_else(|| panic!("{call} in {calls}"))
    };
    let gone = at(format!("delete iogridd-android-{ONE}"));
    assert!(gone < at(format!("set iogridd-android-{TWO} ")), "{calls}");
    // Two that fit run side by side.
    std::fs::create_dir_all(mac.path("both")).unwrap();
    let meet = |mine: &str, other: &str| {
        let both = mac.path("both").display().to_string();
        format!("touch {both}/{mine}; while [ ! -e {both}/{other} ]; do sleep 0.05; done")
    };
    let mut iphone = build(ONE, &meet("a", "b"));
    iphone["attempt_id"] = "44444444-4444-4444-8444-444444444444".into();
    let mut android = order(THREE, &meet("b", "a"));
    android["memory_mib"] = 20480.into();
    service.give(vec![iphone, android]);
    let four = "44444444-4444-4444-8444-444444444444";
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");
    assert_eq!(service.end_of(four).await["status"], "succeeded");
    program.end().await;
}

/// A Mac with 8 processors, whose owner wants two at a time.
async fn a_mac_with(memory_gb: u64) -> (Mac, Settings) {
    let (mac, mut settings) = a_mac_for_both().await;
    settings.max_builds = 2;
    settings.host = Host { memory_gb, cpus: 8 };
    (mac, settings)
}

/// An app on the phone, for somebody who tries it.
fn demo(attempt: &str, command: &str) -> Value {
    let mut a = order(attempt, command);
    (a["memory_mib"], a["cpu"]) = (4096.into(), 4.into());
    a["env"] = json!({ "DEMO_ID": "d-1" });
    a
}

/// One more, beside those that run.
fn give_also(service: &Service, order: Value) {
    let mut seen = service.seen();
    let id = order["attempt_id"].as_str().unwrap().to_string();
    seen.active.as_mut().unwrap().push(id);
    seen.assignments.push(order);
}

const UNTIL_GO: &str = "echo $IOGRID_PLATFORM begins; while [ ! -e go ]; do sleep 0.05; done";

/// Lets the build in this machine end.
fn go(mac: &Mac, machine: &str) {
    let go = format!("state/tart/vms/{machine}/home/build/repo/go");
    mac.write(&go, "");
}

#[tokio::test]
async fn with_16_gb_an_iphone_and_an_android_phone_run_side_by_side() {
    let (mac, settings) = a_mac_with(16).await;
    let service = Service::new(vec![build(ONE, UNTIL_GO)]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "ios begins").await;
    let says = |memory: u64| {
        let both = "max_builds=2&platforms=ios%2Candroid";
        let poll = format!("{both}&memory_mib={memory}&machines_mib=12288&");
        service.last_poll().contains(&poll)
    };
    // Enough for the demo, and not for one more iPhone.
    wait_for("the poll", || says(4096)).await;

    give_also(&service, demo(TWO, UNTIL_GO));
    service.hears(TWO, "android begins").await;
    wait_for("the poll", || says(0)).await;
    program.says("building (2 at the moment)").await;
    let iphone = format!("iogridd-ios-{ONE}");
    let android = format!("iogridd-android-{TWO}");
    assert_eq!(mac.left(), [android.clone(), iphone.clone()]);
    go(&mac, &android);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    go(&mac, &iphone);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");

    // The order for the iPhone names no processors: it has half of the Mac's.
    let calls = mac.read("calls");
    for set in [
        format!("set {iphone} --memory 8192 --cpu 4"),
        format!("set {android} --memory 4096 --cpu 4"),
    ] {
        assert!(calls.contains(&set), "{set} in {calls}");
    }
    program.end().await;
}

// A service that does not look at the memory may send two. 24 GB are enough for them, but
// 8 processors are not.
#[tokio::test]
async fn two_iphones_never_run_side_by_side_on_such_a_mac() {
    for memory_gb in [16, 24] {
        let (mac, settings) = a_mac_with(memory_gb).await;
        let service = Service::new(vec![build(ONE, UNTIL_GO)]).await;
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        service.hears(ONE, "ios begins").await;
        give_also(&service, build(TWO, "true"));
        program.says("building (2 at the moment)").await;
        service.more_polls(10).await;
        let first = format!("iogridd-ios-{ONE}");
        assert_eq!(mac.left(), std::slice::from_ref(&first), "{memory_gb} GB");
        go(&mac, &first);
        assert_eq!(service.end_of(ONE).await["status"], "succeeded");
        assert_eq!(service.end_of(TWO).await["status"], "succeeded");
        program.end().await;
    }
}

// An image with which no machine started is tried again. Beside an iPhone there is no memory
// for that, and an order for which there is enough must not wait behind it.
#[tokio::test]
async fn a_trial_that_waits_for_memory_keeps_none_from_an_order() {
    let (mac, mut settings) = a_mac_with(16).await;
    mac.has("26.6", OTHER_IMAGE);
    mac.write("fail-image", OTHER_IMAGE);
    settings.limits.again = Duration::from_millis(300);
    settings.limits.check = Duration::from_millis(100);
    let mut broken = build(THREE, "true");
    broken["tart_image"] = OTHER_IMAGE.into();
    let service = Service::new(vec![broken]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(THREE).await["retry"], true);
    let ready = || service.last_poll().contains("&cannot_start=");
    wait_for("a Mac that builds with the other image", ready).await;
    give_also(&service, build(ONE, UNTIL_GO));
    service.hears(ONE, "ios begins").await;
    // By now the next trial is due, and it cannot begin.
    let trials = mac.clones(HAS_OTHER);
    tokio::time::sleep(settings.limits.again * 10).await;
    assert_eq!(mac.clones(HAS_OTHER), trials);

    give_also(&service, demo(TWO, "true"));
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    let iphone = format!("iogridd-ios-{ONE}");
    assert!(mac.left().contains(&iphone));
    go(&mac, &iphone);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    // It has its turn when there is memory again.
    wait_for("the trial", || mac.clones(HAS_OTHER) > trials).await;
    program.end().await;
}

// That no machine with macOS starts there is no matter of Android.
#[tokio::test]
async fn a_mac_without_a_first_iphone_machine_builds_for_android() {
    let (mac, mut settings) = a_mac_for_both().await;
    settings.limits.again = Duration::from_millis(300);
    settings.limits.check = Duration::from_millis(100);
    std::fs::remove_dir_all(mac.path("state/tart/vms").join(HAS)).unwrap();
    mac.has_unseen("26.5", IMAGE, &[]);
    mac.write("fail-image", IMAGE);
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("; also for Android; no iPhone builds: ").await;
    program.says("a broken image").await;
    the_looks_pause(&settings).await;
    service.more_polls(5).await;
    service.give(vec![order(ONE, "true")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["retry"], true);
    for poll in &service.seen().polls {
        // A look into an image needs the Mac for itself.
        if !poll.contains("&cannot_build=preparing") {
            assert!(!poll.contains("&cannot_build="), "{poll}");
            assert!(poll.contains("&platforms=ios%2Candroid&"), "{poll}");
            assert!(poll.contains("&cannot_start="), "{poll}");
        }
    }
    std::fs::remove_file(mac.path("fail-image")).unwrap();
    let open = || !service.last_poll().contains("cannot_start");
    wait_for("a machine that starts", open).await;
    service.give(vec![build(THREE, "true")]);
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");
    program.end().await;
}

#[tokio::test]
async fn an_order_that_this_mac_cannot_take_goes_back() {
    let (mac, mut settings) = a_mac_for_both().await;
    settings.host.memory_gb = 16;
    let mut large = order(ONE, "echo begins");
    large["memory_mib"] = 12289.into();
    let mut unknown = order(TWO, "echo begins");
    unknown["platform"] = "watch".into();
    let mut newer = order(THREE, "echo begins");
    newer["image"] = "iogrid-android:2".into();
    let service = Service::new(vec![large, unknown, newer]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    for (attempt, why) in [
        (
            ONE,
            "needs 12289 MiB of memory, and this Mac has 12288 for it",
        ),
        (TWO, "too old"),
        (THREE, "iogrid-android:2"),
    ] {
        let end = service.end_of(attempt).await;
        assert_eq!(
            (&end["status"], &end["exit_code"]),
            (&json!("failed"), &json!(-1))
        );
        assert_eq!(end["retry"], true, "{end}");
        assert!(
            end["note"].as_str().unwrap().contains(why),
            "{why} in {end}"
        );
    }
    program.end().await;

    // And none at all where the owner has not said yes, though the image is there.
    settings.platforms = vec![Ios];
    let service = Service::new(vec![order(ONE, "echo begins")]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["retry"], true, "{end}");
    let poll = service.last_poll();
    assert!(
        !poll.contains("platforms") && !poll.contains("memory_mib"),
        "{poll}"
    );
    assert!(!poll.contains("android"), "{poll}");
    assert!(!service.seen().log.contains("begins"));
    program.end().await;
}

// ---- Google's kit ----

#[tokio::test]
async fn a_build_does_not_begin_without_googles_kit() {
    let (mac, settings) = a_mac_for_both().await;
    let list_of = |licence: &str| list(licence);
    for (what, note, stays) in [
        ("away", "could not be fetched: exit 1", true),
        (
            "licence",
            "another licence than the one that iogrid has accepted",
            false,
        ),
        ("file", "another file than the one that iogrid knows", false),
    ] {
        let mut settings = settings.clone();
        settings.linux = internet(&mac);
        // As if each came with another version of the program.
        settings.program += u64::from(what == "file");
        match what {
            "away" => std::fs::remove_file(mac.path("internet/platform.zip")).unwrap(),
            "licence" => mac.write("internet/list.xml", &list_of("Other terms")),
            _ => mac.write("internet/build-tools.zip", "another file"),
        }
        let service = Service::new(vec![order(ONE, "echo begins")]).await;
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["exit_code"], &end["retry"]),
            (&json!(-1), &json!(true))
        );
        assert!(
            end["note"].as_str().unwrap().contains(note),
            "{what}: {end}"
        );
        // The customer has paid for nothing.
        assert!(!service
            .seen()
            .statuses
            .iter()
            .any(|(_, b)| b["status"] == "running"));
        assert!(!service.seen().log.contains("begins"));
        if stays {
            service.more_polls(2).await;
            assert!(service.last_poll().contains("platforms=ios%2Candroid&"));
        } else {
            let only = || service.last_poll().contains("platforms=ios&");
            wait_for("the poll without Android", only).await;
            program.says("no Android builds: Google's kit").await;
        }
        assert_eq!(mac.left(), [""; 0], "{what}");
        program.end().await;
    }
    // The next version of the program knows what is new.
    let mut settings = settings;
    settings.program += 2;
    settings.linux = internet(&mac);
    let service = Service::new(vec![order(ONE, "echo begins")]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    program.end().await;
}

#[tokio::test]
async fn a_build_can_be_cancelled_while_its_kit_comes() {
    let (mac, settings) = a_mac_for_both().await;
    std::fs::write(mac.image_for_android().join("home/hang-curl"), "").unwrap();
    let service = Service::new(vec![order(ONE, "echo begins")]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "fetching Google's kit").await;
    service.give(vec![]);
    wait_for("the end of its machine", || mac.left().is_empty()).await;
    assert!(service.running_only());
    program.end().await;
}

#[tokio::test]
async fn a_demo_needs_no_kit() {
    let (mac, settings) = a_mac_for_both().await;
    std::fs::remove_file(mac.path("internet/list.xml")).unwrap();
    // This is the second start with its phone, and nothing has written over that program.
    let mut demo = order(ONE, r#"ls "$ANDROID_HOME" | wc -l; iogrid-phone start"#);
    demo["memory_mib"] = 4096.into();
    demo["env"] = json!({ "DEMO_ID": "d-1" });
    let service = Service::new(vec![demo]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["status"], "succeeded", "{}", service.seen().log);
    let log = service.seen().log.clone();
    assert!(
        log.contains("stdout: 0\n") && !log.contains("Google"),
        "{log}"
    );
    program.end().await;
}

/// Its owner has the last word on it, for a phone and for nothing else.
#[tokio::test]
async fn visitors_come_straight_to_this_mac_only_while_its_owner_lets_them() {
    let (mac, settings) = a_mac_for_both().await;
    let hidden = mac.path("hidden");
    let runner = Runner::new(RunnerKind::Tart, &settings).direct_when(move || !hidden.exists());
    let service = Service::new(Vec::new()).await;
    service.seen().source = archive(&[]);
    let program = mac.start_runner(runner, &service);
    let command = r#"echo "$IOGRID_PLATFORM: ${DEMO_DIRECT-nothing}""#;
    let mut number = 0;
    let mut says = async |platform: Platform, env: Value, secrets: Value| {
        number += 1;
        let id = format!("{number:08}-1111-4111-8111-111111111111");
        let mut a = match platform {
            Ios => upload(&id, command),
            Android => demo(&id, command),
        };
        (a["env"], a["secrets"]) = (env, secrets);
        service.seen().log.clear();
        service.give(vec![a]);
        let end = service.end_of(&id).await;
        let log = service.seen().log.clone();
        assert_eq!(end["status"], "succeeded", "{end}, {log}");
        let begin = format!("stdout: {}: ", platform.word());
        let mut lines = log.lines().filter_map(|l| l.strip_prefix(&begin));
        lines.next().expect(&log).to_string()
    };
    let phone = json!({ "DEMO_ID": "d-1" });
    let asks = json!({ "DEMO_ID": "d-1", "DEMO_DIRECT": "on" });
    let both = [Ios, Android];
    for platform in both {
        assert_eq!(says(platform, phone.clone(), json!({})).await, "nothing");
    }
    // It counts from the next phone on, whatever the order says.
    mac.write("hidden", "");
    for platform in both {
        assert_eq!(says(platform, phone.clone(), json!({})).await, "off");
        assert_eq!(says(platform, asks.clone(), json!({})).await, "off");
        let secret = json!({ "DEMO_DIRECT": "a-secret-on" });
        assert_eq!(says(platform, phone.clone(), secret).await, "off");
    }
    // An ordinary build is as it was ordered.
    assert_eq!(says(Ios, json!({}), json!({})).await, "nothing");
    let its_own = json!({ "DEMO_DIRECT": "its-own" });
    assert_eq!(says(Ios, its_own, json!({})).await, "its-own");
    std::fs::remove_file(mac.path("hidden")).unwrap();
    assert_eq!(says(Ios, phone, json!({})).await, "nothing");
    program.end().await;
}

// ---- when something is not as it should be ----

#[tokio::test]
async fn without_rosetta_a_mac_takes_no_builds_for_android() {
    let mac = Mac::new();
    mac.write("no-rosetta", "");
    let mut settings = settings_for(&mac, &[Ios, Android]);
    settings.limits.check = Duration::from_millis(100);
    let service = Service::new(vec![build(ONE, "true")]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says("no Android builds: Apple's Rosetta is not on this Mac")
        .await;
    assert!(service.last_poll().contains("platforms=ios&"));
    // It is no trouble for the others.
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(mac.count("pull"), 0);
    // A macOS without programs for Intel can have it all the same.
    mac.write("rosetta-for-linux", "");
    program.says("; also for Android").await;
    let both = "platforms=ios%2Candroid&";
    wait_for("both", || service.last_poll().contains(both)).await;
    let image = "iogrid-android%3A1";
    wait_for("the image", || service.last_poll().contains(image)).await;
    program.end().await;

    // Where only Android is allowed, the owner reads that nothing goes.
    let mac = Mac::new();
    mac.write("no-rosetta", "");
    let service = Service::new(vec![]).await;
    let settings = settings_for(&mac, &[Android]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("Apple's Rosetta is not on this Mac").await;
    service.more_polls(1).await;
    let poll = service.last_poll();
    assert!(
        poll.contains("platforms=&") && poll.contains("cannot_build="),
        "{poll}"
    );
    program.end().await;
}

#[tokio::test]
async fn an_owner_reads_why_there_is_no_image_for_android() {
    for (fault, why) in [
        ("disk", "no Android builds: too little space"),
        ("base", "no Android builds: "),
    ] {
        let mac = Mac::new();
        if fault == "disk" {
            // Enough for a build, and not for one more image.
            mac.write("free-gb", "44");
        } else {
            mac.write("fail-pull", "the registry says no");
        }
        let mut settings = settings_for(&mac, &[Ios, Android]);
        settings.limits.check = Duration::from_millis(100);
        let service = Service::new(vec![build(ONE, "true")]).await;
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        assert_eq!(service.end_of(ONE).await["status"], "succeeded", "{fault}");
        program.says(why).await;
        wait_for("the poll", || {
            service.last_poll().contains("platforms=ios&")
        })
        .await;
        program.end().await;
    }
}

#[tokio::test]
async fn an_image_whose_phone_does_not_start_is_good_for_builds() {
    for (fault, why) in [
        (("broken-phone", "1"), "it does not start: exit 1"),
        (("no-phone", ""), "this version of iogridd brings none"),
        (
            ("broken-phone", "5"),
            "an app could reach the machine through it",
        ),
        (("no-binder", ""), "this Linux has no binder"),
    ] {
        let mac = Mac::without_image();
        std::fs::create_dir_all(mac.path("faults")).unwrap();
        mac.write(&format!("faults/{}", fault.0), fault.1);
        let mut settings = settings_for(&mac, &[Android]);
        settings.limits.check = Duration::from_millis(100);
        if fault.0 == "no-phone" {
            settings.linux.tools.pop();
        }
        let image = make(&settings).await.unwrap();
        assert_eq!(image.record.slow, why);
        let words = format!("Android builds have no phone here: {why}");
        assert_eq!(image.record.slow_words(), Some(words));
        let asked = std::fs::read_to_string(mac.image_for_android().join("home/phone-calls"));
        let ends = asked.unwrap_or_default().ends_with("stop\n");
        assert_eq!(ends, fault.0 == "broken-phone", "{why}");
    }
}

#[tokio::test]
async fn an_image_for_android_goes_on_where_it_broke_off() {
    let mac = Mac::new();
    let mut settings = settings_for(&mac, &[Ios, Android]);
    settings.limits.again = Duration::from_millis(50);
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    // The first one more often than it is tried.
    mac.write("faults/fail-docker", "99");
    mac.write("faults/fail-apt-get", "1");
    let why = make(&settings).await.unwrap_err();
    assert!(
        why.contains("Android from its open sources failed"),
        "{why}"
    );
    assert!(
        why.contains("the packages of Debian failed, trying again"),
        "{why}"
    );
    // What one job had to bear is nothing to the other one.
    let failure = |p: Platform| mac.path("state/ios-image").join(p.failure()).exists();
    assert!(failure(Android) && !failure(Ios));

    let home = mac.path("state/tart/vms/iogridd-making-android/home");
    let before = std::fs::read_to_string(home.join("guest-calls")).unwrap();
    std::fs::remove_file(home.join("fail-docker")).unwrap();
    make(&settings).await.unwrap();
    assert!(!failure(Android));
    let calls = mac.image_for_android().join("home/guest-calls");
    let calls = std::fs::read_to_string(calls).unwrap();
    let after = calls.strip_prefix(&before).unwrap();
    assert!(!after.contains("apt-get install"), "{after}");
    assert!(!after.contains("resize2fs"), "{after}");
    assert_eq!(mac.count("pull"), 1);
    // The one for the iPhone was there all the time.
    assert!(mac.images().contains(&HAS.to_string()));
}

#[tokio::test]
async fn an_image_with_which_no_android_build_would_work_does_not_count() {
    for (fault, words) in [
        ("licence", "another licence"),
        ("java", "a build would not work"),
        ("make", "a build would not work"),
        ("g++", "a build would not work"),
        ("disk", "the larger disk failed"),
        ("sum", "this is not the file that iogrid knows"),
    ] {
        let mac = Mac::without_image();
        let mut settings = settings_for(&mac, &[Android]);
        settings.limits.again = Duration::from_millis(50);
        match fault {
            "licence" => mac.write("internet/list.xml", &list("Other terms")),
            "java" => {
                // A Java that is none, with the right sum.
                let other = archive(&[("java", b"")]);
                std::fs::write(mac.path("internet/java.tar.gz"), &other).unwrap();
                settings.linux.tools[0].sha256 = sha256(&other);
            }
            "disk" | "make" | "g++" => {
                let program = if fault == "disk" { "growpart" } else { fault };
                std::fs::create_dir_all(mac.path("faults")).unwrap();
                mac.write(&format!("faults/fail-{program}"), "9");
            }
            _ => mac.write("internet/node.tar.gz", "another file"),
        }
        let why = make(&settings).await.unwrap_err();
        assert!(why.contains(words), "{fault}: {why}");
        assert_eq!(mac.images(), [""; 0]);
        let images = Images::new(&settings);
        // Only another kit takes a new program. The rest may come right.
        assert_eq!(images.can_do_android().await.is_err(), fault == "licence");
        let mut left = mac.left();
        left.retain(|n| n != "iogridd-making-android");
        assert_eq!(left, [""; 0], "{fault}");
    }
}

#[tokio::test]
async fn the_next_start_deletes_what_a_killed_program_left_of_android() {
    let (mac, settings) = a_mac_for_both().await;
    let image = mac.image_for_android();
    for name in [
        format!("iogridd-android-{ONE}"),
        "iogridd-making-android".into(),
    ] {
        let to = mac.path("state/tart/vms").join(&name);
        let copied = Command::new("cp").arg("-a").arg(&image).arg(&to).status();
        assert!(copied.unwrap().success());
    }
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let left = ["iogridd-making-android".to_string()];
    wait_for("the end of the old machine", || mac.left() == left).await;
    let offer = "images=ghcr.io";
    wait_for("the offer", || service.last_poll().contains(offer)).await;
    assert!(service.last_poll().contains("iogrid-android%3A1"));
    // The making goes on with that disk, so nothing else may run on it.
    let calls = mac.read("calls");
    assert!(calls.contains("stop iogridd-making-android"), "{calls}");
    program.end().await;
}

#[tokio::test]
async fn an_image_for_the_iphone_is_never_one_for_android() {
    let (mac, settings) = a_mac_for_both().await;
    let images = Images::new(&settings);
    assert!(images.of(Android, NAME).is_some());
    std::fs::remove_dir_all(mac.image_for_android()).unwrap();
    // The two recipes count by themselves, so their numbers meet.
    let [iphone] = images.here().try_into().unwrap();
    let mut record: Record = iphone.record;
    (record.recipe, record.android_recipe) = (NUMBER, RECIPE);
    let folder = mac.path("state/tart/vms").join(iphone.name);
    record.write(&folder).unwrap();
    assert!(images.of(Android, NAME).is_none());
}

// ---- another recipe ----

/// A Mac whose image for Android was made by 0.1.4 or 0.1.5: their record knows one number,
/// and their image has nothing of what came later. The name of that image is the last value.
async fn a_mac_with_an_older_one(platforms: &[Platform]) -> (Mac, Settings, String) {
    let mac = if platforms.contains(&Ios) {
        Mac::new()
    } else {
        Mac::without_image()
    };
    let mut settings = settings_for(&mac, platforms);
    make(&settings).await.unwrap();
    settings.limits.check = Duration::from_millis(100);
    let made = mac.image_for_android();
    let old = "iogridd-image-android-1-0ld0ld00".to_string();
    std::fs::rename(made, mac.path("state/tart/vms").join(&old)).unwrap();
    from_before(&mac, &old);
    (mac, settings, old)
}

fn from_before(mac: &Mac, folder: &str) {
    let folder = format!("state/tart/vms/{folder}");
    let file = format!("{folder}/iogrid.json");
    let mut record: Value = serde_json::from_str(&mac.read(&file)).unwrap();
    let new = record.as_object_mut().unwrap().remove("android_recipe");
    assert_eq!(new, Some(json!(RECIPE)));
    assert_eq!(record["recipe"], 1);
    mac.write(&file, &record.to_string());
    for new in [HERMES, FOR_GRADLE, "guest-calls"] {
        std::fs::remove_file(mac.path(&folder).join("home").join(new)).unwrap();
    }
}

/// Whether a machine was asked for what npm packages with a part in C++ need.
fn installs_a_compiler(calls: &str) -> bool {
    let mut installs = calls.lines().filter(|c| c.contains(" install -y "));
    installs.any(|c| c.contains(" make ") && c.contains(" g++ "))
}

fn starts_of_the_making(mac: &Mac) -> usize {
    let calls = mac.read("calls");
    let runs = calls.lines().filter(|c| c.starts_with("run "));
    runs.filter(|c| c.contains("iogridd-making-android"))
        .count()
}

fn calls_in(mac: &Mac, vm: &str) -> String {
    mac.read(&format!("state/tart/vms/{vm}/home/guest-calls"))
}

// The service knows one name for this machine. A Mac whose program is new builds with the
// image that it has until it has made a new one, and says the same all the time.
#[tokio::test]
async fn a_mac_builds_for_android_with_the_older_image_until_the_new_one_is_there() {
    let (mac, settings, old) = a_mac_with_an_older_one(&[Android]).await;
    let images = Images::new(&settings);
    assert_eq!(images.names_of(&images.offered_now().await), [NAME]);
    let list = image::list(&settings).await.join("\n");
    let line = "Android (recipe 1), made here from";
    let until = "; builds use it until this Mac has made a newer one";
    assert!(list.contains(line) && list.contains(until), "{list}");
    // Nobody asks it about CocoaPods or an iPhone.
    assert!(!list.contains("CocoaPods"), "{list}");
    assert!(!list.contains("simulator"), "{list}");

    // It cannot be renewed now. Until the next try there is time for builds.
    mac.write("fail-pull", "the registry says no");
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let failed = || !images.pausing(Android).is_empty();
    wait_for("the first try", failed).await;
    let offer = "platforms=android&memory_mib=28672&machines_mib=28672&images=iogrid-android%3A1";
    wait_for("the offer", || service.last_poll().contains(offer)).await;
    assert!(!service.last_poll().contains("cannot_start"));
    // The machine of a build gets what this program brings, whatever its image is.
    let finds = format!("test -x ~/{HERMES} && test -s ~/{FOR_GRADLE}");
    service.give(vec![order(ONE, &finds)]);
    let end = service.end_of(ONE).await;
    assert_eq!(end["status"], "succeeded", "{}", service.seen().log);
    assert_eq!(mac.clones(&old), 1);

    std::fs::remove_file(mac.path("fail-pull")).unwrap();
    mac.end_the_pause();
    wait_for("the new image", || {
        !mac.images().contains(&old) && images.job().is_none()
    })
    .await;
    wait_for("the offer", || service.last_poll().contains(offer)).await;
    service.give(vec![order(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    program.end().await;
    let [new] = mac.images().try_into().unwrap();
    assert_eq!(mac.clones(&new), 1);
    assert!(new.starts_with("iogridd-image-android-2-"), "{new}");
    assert!(installs_a_compiler(&calls_in(&mac, &new)));
    let list = image::list(&settings).await.join("\n");
    assert!(
        list.contains("Android (recipe 2), made here from"),
        "{list}"
    );
    assert!(!list.contains("until this Mac"), "{list}");

    // A Mac may go back to 0.1.4 or 0.1.5. They take an image for theirs if it says this, and
    // make one if none does.
    let record = mac.read(&format!("state/tart/vms/{new}/iogrid.json"));
    let record: Value = serde_json::from_str(&record).unwrap();
    assert_eq!(record["platform"], "android");
    assert_eq!(record["recipe"], 1);
    assert_eq!(record["from"], BASE);
}

#[tokio::test]
async fn the_new_image_for_android_takes_the_place_of_the_older_one_and_of_no_other() {
    for keep in [1, 2] {
        let (mac, mut settings, old) = a_mac_with_an_older_one(&[Ios, Android]).await;
        settings.keep_images = keep;
        let images = Images::new(&settings);
        // An order may have come before the new image, and begin after it.
        let chosen = images.of_a_build(Android, NAME).await.unwrap();
        assert_eq!(chosen.name, old);
        let new = make(&settings).await.unwrap();
        assert_ne!(new.name, old);
        assert_eq!(mac.images(), [HAS.to_string(), new.name.clone()]);
        assert_eq!(images.as_it_is_now(&chosen).name, new.name);
        let iphone = images.here().into_iter().find(|i| i.name == HAS).unwrap();
        assert_eq!(images.as_it_is_now(&iphone).name, HAS);
        assert!(images.wanted(Android).await.unwrap().is_none());
    }
}

// A demo or a build has its machine to the end, and the making has the Mac afterwards.
#[tokio::test]
async fn no_image_for_android_is_made_while_an_order_runs() {
    for (attempt, running) in [
        (ONE, demo(ONE, UNTIL_GO)),
        (TWO, order(TWO, UNTIL_GO)),
        (THREE, build(THREE, UNTIL_GO)),
    ] {
        let (mac, settings, old) = a_mac_with_an_older_one(&[Ios, Android]).await;
        let platform = if attempt == THREE { Ios } else { Android }.word();
        let before = starts_of_the_making(&mac);
        let images = Images::new(&settings);
        mac.write("fail-pull", "the registry says no");
        let service = Service::new(vec![]).await;
        service.seen().source = archive(&[]);
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        let failed = || !images.pausing(Android).is_empty();
        wait_for("the first try", failed).await;
        program.says("ready").await;
        service.give(vec![running]);
        service.hears(attempt, &format!("{platform} begins")).await;
        std::fs::remove_file(mac.path("fail-pull")).unwrap();
        mac.end_the_pause();
        let job = || images.job().is_some_and(|now| now.contains(WAITS));
        wait_for("the job", job).await;
        service.more_polls(5).await;
        assert_eq!(starts_of_the_making(&mac), before, "{platform}");
        assert!(mac.images().contains(&old), "{platform}");
        go(&mac, &format!("iogridd-{platform}-{attempt}"));
        assert_eq!(service.end_of(attempt).await["status"], "succeeded");
        wait_for("the new image", || !mac.images().contains(&old)).await;
        assert!(starts_of_the_making(&mac) > before, "{platform}");
        program.end().await;
    }
}

// Nobody knows when a phone ends. The new image waits for it, and nothing else does.
#[tokio::test]
async fn beside_a_phone_that_does_not_end_orders_go_on_while_the_new_image_waits() {
    let (mac, mut settings, old) = a_mac_with_an_older_one(&[Ios, Android]).await;
    settings.max_builds = 2;
    settings.host.memory_gb = 24;
    let before = starts_of_the_making(&mac);
    let images = Images::new(&settings);
    mac.write("fail-pull", "the registry says no");
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    wait_for("the first try", || !images.pausing(Android).is_empty()).await;
    program.says("ready").await;
    service.give(vec![demo(ONE, UNTIL_GO)]);
    service.hears(ONE, "android begins").await;
    std::fs::remove_file(mac.path("fail-pull")).unwrap();
    mac.end_the_pause();
    let waits = || images.job().is_some_and(|now| now.contains(WAITS));
    wait_for("the job", waits).await;
    // The owner reads it.
    let owner = format!("building (1 at the moment); {WAITS}");
    program.says(&owner).await;

    let since = service.seen().polls.len();
    for n in 1..=6 {
        let attempt = format!("44444444-4444-4444-8444-44444444444{n}");
        let next = match n % 2 {
            0 => order(&attempt, "true"),
            _ => build(&attempt, "true"),
        };
        give_also(&service, next);
        assert_eq!(service.end_of(&attempt).await["status"], "succeeded");
        assert!(waits(), "{n}");
    }
    let polls = service.seen().polls.split_off(since);
    let away = polls.iter().find(|p| p.contains("&cannot_build="));
    assert_eq!(away, None);
    let phone = format!("iogridd-android-{ONE}");
    assert!(mac.left().contains(&phone));
    assert_eq!(starts_of_the_making(&mac), before);
    assert!(mac.images().contains(&old));

    // Its owner ends it, and the image is made. Now this Mac takes nothing.
    go(&mac, &phone);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    wait_for("the new image", || !mac.images().contains(&old)).await;
    let preparing = |p: &String| p.contains("&cannot_build=preparing");
    assert!(service.seen().polls.iter().any(preparing));
    program.end().await;
}

// The program was updated while an image was in the making. What the older one had done would
// leave out what is new.
#[tokio::test]
async fn an_image_for_android_that_an_older_program_began_is_begun_anew() {
    let mac = Mac::without_image();
    let mut settings = settings_for(&mac, &[Android]);
    settings.limits.again = Duration::from_millis(50);
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/fail-docker", "99");
    make(&settings).await.unwrap_err();
    let making = "iogridd-making-android";
    assert!(installs_a_compiler(&calls_in(&mac, making)));
    from_before(&mac, making);
    std::fs::remove_dir_all(mac.path("faults")).unwrap();
    let image = make(&settings).await.unwrap();
    assert!(installs_a_compiler(&calls_in(&mac, &image.name)));
}

// Two programs may use one Mac's folder one after the other, and the newer one was here first.
#[tokio::test]
async fn an_image_for_android_of_a_later_recipe_stays() {
    let (mac, settings) = a_mac_for_both().await;
    let later = mac.image_for_android();
    let mut record = Record::read(&later).unwrap();
    record.android_recipe = RECIPE + 1;
    record.write(&later).unwrap();
    let images = Images::new(&settings);
    assert!(images.wanted(Android).await.unwrap().is_none());
    images.sweep().await;
    assert_eq!(mac.image_for_android(), later);
    let found = images.of(Android, NAME).unwrap();
    assert_eq!(mac.path("state/tart/vms").join(found.name), later);
}

#[cfg(target_os = "linux")]
#[tokio::test]
async fn an_older_image_for_android_stays_where_there_is_no_room_for_a_new_one() {
    let (mac, settings, old) = a_mac_with_an_older_one(&[Android]).await;
    let images = Images::new(&settings);
    assert!(images.wanted(Android).await.unwrap().is_some());
    mac.write("free-gb", "60");
    assert!(images.wanted(Android).await.unwrap().is_none());
    images.android_now().await.unwrap();
    assert_eq!(images.names_of(&images.offered_now().await), [NAME]);
    let lines = image::list(&settings).await;
    let why = "too little space: 10 GB free, ";
    let line = format!("no newer one can be made: {why}");
    assert!(lines[1].starts_with(&line), "{lines:?}");
    // Whoever asks for it by hand hears the same, and not that all is well.
    let said = image::make_android(&settings, |_| {}).await.unwrap_err();
    assert!(said.contains(why), "{said}");
    assert_eq!(mac.images(), [old]);
}

// A finished image had 4,355 MB on a real Mac (30 December 2026). On the way it needs more, with less left free.
#[tokio::test]
async fn the_image_for_android_needs_5_gb_beside_what_stays_free() {
    let mac = Mac::without_image();
    let mut images = Images::new(&settings_for(&mac, &[Android]));
    for (stays_free, needed) in [(40, 45), (36, 41), (15, 27)] {
        images.min_free_gb = stays_free;
        let free = needed - 1;
        mac.write("free-gb", &free.to_string());
        let why = images.room_for(&Job::Android).await.unwrap_err();
        let says = format!("too little space: {free} GB free, {needed} GB needed");
        assert_eq!(why, says);
        mac.write("free-gb", &needed.to_string());
        images.room_for(&Job::Android).await.unwrap();
    }
}

// Each try takes the Mac from its builds.
#[tokio::test]
async fn a_failed_renewal_for_android_has_the_pauses_of_every_other() {
    let (mac, settings, old) = a_mac_with_an_older_one(&[Android]).await;
    mac.write("fail-pull", "the registry says no");
    let images = Images::new(&settings);
    let mut pauses = Vec::new();
    for _ in 0..5 {
        let job = images.wanted(Android).await.unwrap().unwrap();
        images.run(&job, |_| {}).await.unwrap_err();
        pauses.push(in_words(images.pause_left(&job)));
        mac.end_the_pause();
    }
    let must = ["a minute", "2 minutes", "24 hours", "48 hours", "96 hours"];
    assert_eq!(pauses, must);
    assert_eq!(mac.images(), [old]);
}

#[tokio::test]
async fn an_older_image_for_android_that_was_left_goes_at_the_next_start() {
    let (mac, settings, old) = a_mac_with_an_older_one(&[Ios, Android]).await;
    let vms = mac.path("state/tart/vms");
    let copy = |from: PathBuf, to: PathBuf| {
        let done = Command::new("cp").arg("-a").arg(from).arg(to).status();
        assert!(done.unwrap().success());
    };
    copy(vms.join(&old), mac.path("kept"));
    let new = make(&settings).await.unwrap();
    // The program was killed before it had deleted the old one.
    copy(mac.path("kept"), vms.join(&old));
    let images = Images::new(&settings);
    assert_eq!(images.of(Android, NAME).unwrap().name, new.name);
    assert_eq!(mac.images().len(), 3);
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("ready").await;
    // The ready-made one for the iPhone has no recipe either, and is nobody's older one.
    wait_for("the end of the old one", || {
        mac.images() == [HAS.to_string(), new.name.clone()]
    })
    .await;
    program.end().await;
}

#[tokio::test]
async fn what_is_switched_off_gives_its_space_back() {
    let (mac, settings) = a_mac_for_both().await;
    let android = mac.image_for_android();
    let half = mac.path("state/tart-incoming/tmp/half");
    std::fs::create_dir_all(half.parent().unwrap()).unwrap();
    std::fs::write(&half, "50").unwrap();
    let settings = settings.with_android(true);
    let before = mac.images();
    assert_eq!(before.len(), 2);
    let back = async |choice, settings: &Settings, stays: &[Platform]| {
        give_space_back(choice, settings, |p| stays.contains(&p))
            .await
            .unwrap();
    };
    back(RunnerChoice::Tart, &settings, &[]).await;
    assert_eq!(mac.images(), before, "nothing is switched off");
    let without = settings.clone().with_android(false);
    back(RunnerChoice::Off, &without, &[Ios, Android]).await;
    assert_eq!(mac.images(), before, "both were kept for him");
    assert!(half.exists());
    let (phones, robots) = (downloads(&settings, Ios), downloads(&settings, Android));
    assert_eq!(phones.len(), 2, "{phones:?}");
    assert!(robots.contains(&android), "{robots:?}");
    back(RunnerChoice::Off, &settings, &[]).await;
    assert!(android.exists() && !half.exists());
    assert_eq!(mac.images().len(), 1);
    back(RunnerChoice::Off, &without, &[]).await;
    assert_eq!(mac.images(), [""; 0]);
}

#[tokio::test]
async fn a_mac_with_room_for_android_alone_says_what_the_iphone_needs() {
    let mac = Mac::without_image();
    let settings = settings_for(&mac, &[Ios, Android]);
    make(&settings).await.unwrap();
    mac.write("free-gb", "110");
    let service = Service::new(vec![]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let why = "&cannot_fetch=too+little+space%3A+60+GB+free%2C+90+GB+needed";
    wait_for("an offer", || service.last_poll().contains("images=")).await;
    let poll = service.last_poll();
    assert!(
        poll.contains(why) && !poll.contains("cannot_build"),
        "{poll}"
    );
}

#[tokio::test]
async fn an_image_for_the_iphone_that_was_begun_does_not_hold_up_that_for_android() {
    let mac = Mac::new();
    let settings = settings_for(&mac, &[Ios, Android]);
    let making = mac.path("state/tart/vms/iogridd-making");
    std::fs::create_dir_all(&making).unwrap();
    let begun = Record {
        xcode: "26.6".into(),
        build: "17G1".into(),
        ..Record::default()
    };
    begun.write(&making).unwrap();
    make(&settings).await.unwrap();
    assert!(making.exists());
}

#[tokio::test]
async fn each_platform_has_pauses_of_its_own() {
    let (mac, mut settings) = a_mac_with_a_cold_image(1, &["no-iphone-in-a-copy"]);
    settings.platforms = vec![Ios, Android];
    settings.linux = internet(&mac);
    let images = Images::new(&settings);
    let warm = images.to_better().await.unwrap();
    images.run(&warm, |_| {}).await.unwrap_err();
    mac.write("fail-pull", "the registry says no");
    make(&settings).await.unwrap_err();
    // The owner reads both, and builds for Android wait only for their own.
    let list = image::list(&settings).await.join("\n");
    for words in [
        "\nthe last try: the iPhone in the image is not ready: ",
        "\nthe last try for Android: ",
    ] {
        assert_eq!(list.matches(words).count(), 1, "{list}");
    }
    assert_eq!(list.matches("\nthe last try").count(), 2, "{list}");
    let why = images.android_now().await.unwrap_err();
    assert!(why.contains("the registry says no"), "{why}");
    std::fs::remove_file(mac.path("fail-pull")).unwrap();
    make(&settings).await.unwrap();
    images.android_now().await.unwrap();
    assert_eq!(images.pausing(Android), [""; 0]);
    assert_eq!(in_words(images.pause_left(&warm)), "24 hours");
}

// ---- beside the first start of an iPhone ----

/// A Mac with an image for each, two places for builds and 20 GB for their machines. Nobody
/// has started its iPhone, and the first start does not come to an end.
async fn a_mac_that_starts_its_iphone() -> (Mac, Settings) {
    let (mac, mut settings) = a_mac_with_a_cold_image(2, &["hang-iphone"]);
    settings.platforms = vec![Ios, Android];
    settings.linux = internet(&mac);
    settings.host.memory_gb = 24;
    make(&settings).await.unwrap();
    (mac, settings)
}

#[tokio::test]
async fn the_first_start_of_an_iphone_gives_way_to_a_build_that_needs_its_memory() {
    let (mac, settings) = a_mac_that_starts_its_iphone().await;
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    wait_for("the first start", || is_starting(&mac)).await;
    // It takes nothing from builds, so the service may send one for all of the memory.
    let all = "max_builds=2&platforms=ios%2Candroid&memory_mib=20480&";
    wait_for("the poll", || service.last_poll().contains(all)).await;

    // With 12 GB there is room for both.
    let wait = "echo begins; while [ ! -e go ]; do sleep 0.05; done";
    service.give(vec![order(ONE, wait)]);
    service.hears(ONE, "begins").await;
    service.more_polls(5).await;
    assert!(is_starting(&mac) && service.running_only());
    let go = format!("state/tart/vms/iogridd-android-{ONE}/home/build/repo/go");
    mac.write(&go, "");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert!(is_starting(&mac));

    // With 16 GB there is a place, and not the memory.
    let mut large = order(TWO, "echo begins");
    large["memory_mib"] = 16384.into();
    service.give(vec![large]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    let calls = mac.read("calls");
    let vm = format!("iogridd-android-{TWO}");
    let is_run = |c: &str| c.starts_with("run ") && c.contains(&vm);
    let run = calls.lines().position(is_run).unwrap();
    let gone = calls.lines().position(|c| c == "delete iogridd-making");
    assert!(gone.is_some_and(|gone| gone < run), "{calls}");
    assert_eq!(Images::new(&settings).pausing(Ios), [""; 0]);
    // It comes again.
    wait_for("the next first start", || is_starting(&mac)).await;
    program.end().await;
}

#[tokio::test]
async fn no_iphone_starts_where_only_android_is_allowed() {
    let (mac, mut settings) = a_mac_that_starts_its_iphone().await;
    let job = Runner::new(RunnerKind::Tart, &settings).tart.job().await;
    assert!(matches!(job, Some(Job::Warm(_))), "{job:?}");
    settings.platforms = vec![Android];
    let job = Runner::new(RunnerKind::Tart, &settings).tart.job().await;
    assert!(job.is_none(), "{job:?}");
    drop(mac);
}

// ---- the owner ----

#[test]
fn builds_for_android_need_a_word_of_their_own() {
    let mac = HostTools {
        macos_major: 26,
        apple_silicon: true,
        xcode: true,
    };
    let linux = HostTools::default();
    let both = vec![Ios, Android];
    for (choice, android, host, expected) in [
        (
            RunnerChoice::Tart,
            false,
            mac,
            Some((RunnerKind::Tart, vec![Ios])),
        ),
        (
            RunnerChoice::Tart,
            true,
            mac,
            Some((RunnerKind::Tart, both)),
        ),
        (
            RunnerChoice::Off,
            true,
            mac,
            Some((RunnerKind::Tart, vec![Android])),
        ),
        (RunnerChoice::Off, false, mac, None),
        (
            RunnerChoice::Native,
            true,
            mac,
            Some((RunnerKind::Native, vec![Ios])),
        ),
        (RunnerChoice::Off, true, linux, None),
        (RunnerChoice::Tart, true, linux, None),
    ] {
        let plan = choice.with_android(android, host).ok();
        assert_eq!(plan, expected, "{choice:?} {android}");
    }
}

#[test]
fn a_mac_says_what_it_builds() {
    let mac = Mac::new();
    for (platforms, words) in [
        (&[Ios][..], &["IOS_BUILD"][..]),
        (&[Android], &["ANDROID_BUILD"]),
        (&[Ios, Android], &["IOS_BUILD", "ANDROID_BUILD"]),
    ] {
        let mut settings = mac.settings();
        settings.platforms = platforms.to_vec();
        assert_eq!(
            Runner::new(RunnerKind::Tart, &settings).workload_types(),
            words
        );
    }
}

#[tokio::test]
async fn an_owner_makes_sees_and_deletes_the_image_for_android() {
    let mac = Mac::new();
    // By hand it needs no word in the settings.
    let settings = settings_for(&mac, &[Ios]);
    let (said, say) = listener();
    image::make_android(&settings, say.clone()).await.unwrap();
    image::make_android(&settings, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    assert!(said.contains("the image for Android is ready"), "{said}");
    assert!(
        said.contains("the image for Android is here already"),
        "{said}"
    );
    let list = image::list(&settings).await.join("\n");
    assert!(
        list.contains("Android (recipe 2), made here from"),
        "{list}"
    );
    assert!(list.contains("26.5"), "{list}");
    image::delete(&settings, Some("android")).await.unwrap();
    assert_eq!(mac.images(), [HAS]);
}

// ---- a Mac with 8 GB ----

/// Its owner has switched on phones for Android, and nothing is on it yet.
fn a_small_mac() -> (Mac, Settings) {
    let mac = Mac::without_image();
    mac.write("disk-gb", "60");
    let mut settings = settings_for(&mac, &[Android]).with_android(true);
    settings.host = Host {
        memory_gb: 8,
        cpus: 8,
    };
    settings.limits.check = Duration::from_millis(100);
    (mac, settings)
}

const ONLY_PHONES: &str =
    "this Mac has 8 GB: it runs Android phones. Building apps and iPhones need 16";

#[tokio::test]
async fn a_mac_with_8_gb_makes_its_image_and_runs_one_phone() {
    let (mac, mut settings) = a_small_mac();
    // It does not help to ask for two.
    settings.max_builds = 2;
    // Google's kit is for builds, so this Mac fetches none.
    std::fs::remove_file(mac.path("internet/list.xml")).unwrap();
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says(&format!(
            "ready, each in its own virtual machine; {ONLY_PHONES}"
        ))
        .await;
    assert!(!program.state.lock().unwrap().contains("also for Android"));

    // Never more than the owner leaves, from the first machine on.
    let calls = mac.read("calls");
    let making = "set iogridd-making-android --random-mac --disk-size 60 --cpu 6 --memory 4096";
    assert!(calls.contains(making), "{calls}");
    let phone = mac.image_for_android().join("home/phone-calls");
    let phone = std::fs::read_to_string(phone).unwrap();
    assert!(phone.starts_with("start\npicture ") && phone.ends_with("stop\n"));

    let offer = |free: u64| {
        let all = "max_builds=1&platforms=android";
        format!("{all}&memory_mib={free}&machines_mib=4096&images=iogrid-android%3A1")
    };
    wait_for("the offer", || service.last_poll().contains(&offer(4096))).await;
    assert!(!service.last_poll().contains("cannot_build"));

    service.seen().source = archive(&[]);
    service.give(vec![demo(ONE, UNTIL_GO)]);
    service.hears(ONE, "android begins").await;
    program.says("in use (1 at the moment)").await;
    wait_for("the poll", || service.last_poll().contains(&offer(0))).await;
    // No service gives it a second one now. One that does has it wait, and nothing begins.
    give_also(&service, demo(TWO, "echo second"));
    service.more_polls(5).await;
    let first = format!("iogridd-android-{ONE}");
    assert_eq!(mac.left(), std::slice::from_ref(&first));
    go(&mac, &first);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    let calls = mac.read("calls");
    for set in calls.lines().filter(|c| c.starts_with("set ")) {
        assert!(set.contains(" --memory 4096"), "{set}");
    }
    program.end().await;
}

#[tokio::test]
async fn a_small_mac_gives_back_whatever_is_no_phone() {
    // Whoever has 12 GB leaves 8 for others, and that is no build either.
    for (memory_gb, mib) in [(8, 12288), (8, 4096), (12, 8192)] {
        let (mac, mut settings) = a_small_mac();
        settings.host.memory_gb = memory_gb;
        make(&settings).await.unwrap();
        let mut large = order(ONE, "echo begins");
        large["memory_mib"] = mib.into();
        let service = Service::new(vec![large, build(TWO, "echo begins")]).await;
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        for (attempt, why) in [
            (
                ONE,
                format!("this Mac has {memory_gb} GB: it runs Android phones."),
            ),
            (TWO, "takes no builds for iOS".into()),
        ] {
            let end = service.end_of(attempt).await;
            assert_eq!(
                (&end["exit_code"], &end["retry"]),
                (&json!(-1), &json!(true))
            );
            assert!(
                end["note"].as_str().unwrap().contains(&why),
                "{why} in {end}"
            );
        }
        assert!(!service.seen().log.contains("begins"));
        // And it goes on.
        service.seen().source = archive(&[]);
        give_also(&service, demo(THREE, "true"));
        assert_eq!(service.end_of(THREE).await["status"], "succeeded");
        program.end().await;
    }
}

// A phone that runs is a customer's, and nobody takes it away.
#[tokio::test]
async fn no_phone_begins_while_the_owner_needs_the_memory() {
    let (mac, settings) = a_small_mac();
    let short = "this Mac needs its memory for itself now";
    mac.write("memory-level", "2");
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    // Its image waits for that too.
    program.says(&format!("not now: {short}")).await;
    service.more_polls(3).await;
    assert_eq!(mac.count("pull"), 0);
    let poll = service.last_poll();
    assert!(
        poll.contains("cannot_build=this+Mac+needs+its+memory"),
        "{poll}"
    );
    mac.write("memory-level", "1");
    program.says("ready, each in").await;

    service.seen().source = archive(&[]);
    service.give(vec![demo(ONE, UNTIL_GO)]);
    service.hears(ONE, "android begins").await;
    mac.write("memory-level", "4");
    program.says("in use (1 at the moment)").await;
    service.more_polls(8).await;
    // Who waits for the next one waits for this phone, and for no fault of the Mac.
    let poll = service.last_poll();
    assert!(!poll.contains("cannot_build"), "{poll}");
    assert!(poll.contains("memory_mib=0&"), "{poll}");
    assert!(service.running_only());
    go(&mac, &format!("iogridd-android-{ONE}"));
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    program.says(&format!("not now: {short}")).await;
    // Should macOS ever call it something else, that keeps nothing back.
    mac.write("memory-level", "normal");
    program.says("ready, each in").await;
    program.end().await;

    // A Mac with 16 GB is asked nothing of that.
    let (mac, settings) = a_mac_with(16).await;
    mac.write("memory-level", "4");
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says("ready, each build in its own virtual machine; also")
        .await;
    assert!(!mac.path("asks-for-memory").exists());
    program.end().await;
}

// What the owner reads while the Mac makes its image is that, though the making takes memory.
#[tokio::test]
async fn an_owner_of_a_small_mac_reads_how_far_its_image_is() {
    let (mac, settings) = a_small_mac();
    mac.write("hang-pull", "50");
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("not now: this Mac has no image yet: ").await;
    wait_for("the download", || mac.count("pull") == 1).await;
    mac.write("memory-level", "2");
    service.more_polls(5).await;
    let poll = service.last_poll();
    assert!(
        poll.contains("cannot_build=preparing%3A+this+Mac+has+no+image+yet"),
        "{poll}"
    );
    program.end().await;
}

// For builds such an image is good, and this Mac runs none.
#[tokio::test]
async fn an_image_whose_phone_does_not_start_is_none_for_a_small_mac() {
    let (mac, settings) = a_small_mac();
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/broken-phone", "1");
    let why = make(&settings).await.unwrap_err();
    assert!(
        why.contains("the phone in it does not work: it does not start: exit 1"),
        "{why}"
    );
    assert_eq!(mac.images(), [""; 0]);
    let begun = mac.path("state/tart/vms/iogridd-making-android");
    let record = Record::read(&begun).unwrap();
    assert!(record.slow.is_empty() && !record.done.iter().any(|d| d == "first-start"));
    // The next try does only what is missing.
    std::fs::remove_file(begun.join("home/broken-phone")).unwrap();
    make(&settings).await.unwrap();
    assert_eq!(mac.count("pull"), 1);
    assert!(Record::read(&mac.image_for_android())
        .unwrap()
        .slow
        .is_empty());
}

#[tokio::test]
async fn by_hand_a_small_mac_makes_only_the_image_for_android() {
    let (mac, settings) = a_small_mac();
    let (_, say) = listener();
    let why = image::make(&settings, None, say.clone()).await.unwrap_err();
    assert_eq!(why, ONLY_PHONES);
    let why = image::fetch(&settings, "26.5", say.clone())
        .await
        .unwrap_err();
    assert_eq!(why, ONLY_PHONES);
    image::make_android(&settings, say).await.unwrap();
    assert!(mac.image_for_android().exists());
}

// ---- React Native ----

/// The files of a customer. Each `hermesc` says where it lies and what it was asked.
fn an_app(files: &[&str], links: &[(&str, &str)]) -> tempfile::TempDir {
    let app = tempfile::tempdir().unwrap();
    let place = |name: &str| {
        let path = app.path().join(name);
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        path
    };
    for name in files {
        let path = place(name);
        let text = format!("#!/bin/bash\necho \"{name}\"\nprintf '[%s]' \"$@\"\nexit 7\n");
        std::fs::write(&path, text).unwrap();
        std::fs::set_permissions(&path, PermissionsExt::from_mode(0o755)).unwrap();
    }
    for (name, to) in links {
        symlink(app.path().join(to), place(name)).unwrap();
    }
    app
}

/// Our program, as Gradle's plugin of React Native starts a compiler: in the folder of the app.
fn hermesc(at: &Path, own: Option<&Path>) -> (i32, String, String) {
    let program = Path::new(env!("CARGO_MANIFEST_DIR")).join("android/iogrid-hermesc");
    let mut command = Command::new("bash");
    command
        .arg(program)
        .args(["-emit-binary", "-out", "a file"]);
    command.current_dir(at);
    command.env_remove("REACT_NATIVE_OVERRIDE_HERMES_DIR");
    if let Some(own) = own {
        command.env("REACT_NATIVE_OVERRIDE_HERMES_DIR", own);
    }
    let end = command.output().unwrap();
    let text = |bytes: &[u8]| String::from_utf8(bytes.to_vec()).unwrap();
    (
        end.status.code().unwrap(),
        text(&end.stdout),
        text(&end.stderr),
    )
}

const REACT_NATIVE: &str = "node_modules/react-native/package.json";
/// Until 0.82.
const IN_REACT_NATIVE: &str = "node_modules/react-native/sdks/hermesc/linux64-bin/hermesc";
/// Since 0.83.
const IN_ITS_PACKAGE: &str = "node_modules/hermes-compiler/hermesc/linux64-bin/hermesc";

#[test]
fn the_compiler_of_hermes_is_found_wherever_react_native_has_it() {
    let from_source =
        "node_modules/react-native/ReactAndroid/hermes-engine/build/hermes/bin/hermesc";
    let of_the_app = "apps/app/node_modules/react-native/sdks/hermesc/linux64-bin/hermesc";
    // pnpm: what a package needs lies beside its real folder, and the app has only a link.
    let store = "node_modules/.pnpm/react-native@0.83.10/node_modules";
    let react_native = format!("{store}/react-native");
    let of_pnpm = "node_modules/.pnpm/hermes-compiler@1.0.0";
    let in_pnpm = format!("{of_pnpm}/{IN_ITS_PACKAGE}");
    let beside = format!("{store}/hermes-compiler");
    let compiler = format!("{of_pnpm}/node_modules/hermes-compiler");
    let links = [
        ("apps/app/node_modules/react-native", react_native.as_str()),
        (beside.as_str(), compiler.as_str()),
    ];
    let package = format!("{react_native}/package.json");
    for (files, links, start, found) in [
        (vec![IN_REACT_NATIVE], &links[..0], "", IN_REACT_NATIVE),
        (
            vec![REACT_NATIVE, IN_ITS_PACKAGE],
            &links[..0],
            "",
            IN_ITS_PACKAGE,
        ),
        // 0.82 has both, and its own bytecode is that of the first.
        (
            vec![IN_ITS_PACKAGE, IN_REACT_NATIVE],
            &links[..0],
            "",
            IN_REACT_NATIVE,
        ),
        (
            vec![IN_REACT_NATIVE, from_source],
            &links[..0],
            "",
            from_source,
        ),
        // The packages of a workspace lie above the app, but for those that it has itself.
        (
            vec![IN_REACT_NATIVE],
            &links[..0],
            "apps/app",
            IN_REACT_NATIVE,
        ),
        (
            vec![REACT_NATIVE, IN_ITS_PACKAGE],
            &links[..0],
            "apps/app",
            IN_ITS_PACKAGE,
        ),
        (
            vec![IN_REACT_NATIVE, of_the_app],
            &links[..0],
            "apps/app",
            of_the_app,
        ),
        (
            vec![package.as_str(), in_pnpm.as_str()],
            &links[..],
            "apps/app",
            in_pnpm.as_str(),
        ),
    ] {
        let app = an_app(&files, links);
        let at = app.path().join(start);
        std::fs::create_dir_all(&at).unwrap();
        // It gets each word as it was, and its end is the end.
        let said = format!("{found}\n[-emit-binary][-out][a file]");
        assert_eq!(hermesc(&at, None), (7, said, String::new()), "{files:?}");
    }
}

// The plugin goes by this variable too, so what it names goes first here as well.
#[test]
fn a_compiler_of_hermes_that_an_order_names_goes_first() {
    let app = an_app(&[IN_REACT_NATIVE, "own/build/bin/hermesc"], &[]);
    let own = app.path().join("own");
    let (_, said, _) = hermesc(app.path(), Some(&own));
    assert!(said.starts_with("own/build/bin/hermesc\n"), "{said}");
    let (_, said, _) = hermesc(app.path(), Some(&app.path().join("nothing")));
    assert!(said.starts_with(IN_REACT_NATIVE), "{said}");
}

#[test]
fn a_customer_reads_why_there_is_no_compiler_of_hermes() {
    for (files, words) in [
        (vec![], vec!["no node_modules/react-native in "]),
        (
            // The package of 0.82 is an empty one.
            vec![REACT_NATIVE, "node_modules/hermes-compiler/package.json"],
            vec!["none of these is there:", IN_REACT_NATIVE, IN_ITS_PACKAGE],
        ),
    ] {
        let app = an_app(&files, &[]);
        let (code, said, why) = hermesc(app.path(), None);
        assert_eq!((code, said.as_str()), (1, ""), "{why}");
        let begin = "iogrid: Hermes' compiler was not found: ";
        assert!(why.starts_with(begin), "{why}");
        for words in words.into_iter().chain(["react { hermesCommand = "]) {
            assert!(why.contains(words), "{words} in {why}");
        }
    }
}
