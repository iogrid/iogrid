//! Orders for Android, from the image to the end of a build. The machine is a stand-in
//! (`stand-in/linux`), and so is all that comes from the internet: no test may accept
//! Google's licence or fetch its kit.

use super::*;
use crate::android::{image_name, Archive, Kit, Linux, BASE, RECIPE};
use crate::api::Assignment;
use crate::platform::Platform::{Android, Ios};
use crate::scripts::Pattern;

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
    assert_eq!((record.platform, record.recipe), (Android, 1));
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
    // The machine for the iPhone is as it was.
    let set = format!("set iogridd-ios-{ONE} --memory 8192 --cpu 4\n");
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
    let mut asks_for_many = build(ONE, UNTIL_GO);
    asks_for_many["cpu"] = 64.into();
    let service = Service::new(vec![asks_for_many]).await;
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

    // The iPhone can have the processors that it can have alone.
    let calls = mac.read("calls");
    for set in [
        format!("set {iphone} --memory 8192 --cpu 6"),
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
            mac.write("free-gb", "45");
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
            "disk" => {
                std::fs::create_dir_all(mac.path("faults")).unwrap();
                mac.write("faults/fail-growpart", "9");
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
    let name = image_name(RECIPE);
    assert!(images.of(Android, &name).is_some());
    std::fs::remove_dir_all(mac.image_for_android()).unwrap();
    // The two recipes count by themselves, so their numbers meet.
    let [iphone] = images.here().try_into().unwrap();
    let mut record: Record = iphone.record;
    record.recipe = RECIPE;
    let folder = mac.path("state/tart/vms").join(iphone.name);
    record.write(&folder).unwrap();
    assert!(images.of(Android, &name).is_none());
}

// The service asks for the older one until the Macs have the new one.
#[tokio::test]
async fn an_image_for_android_does_not_take_the_place_of_an_older_one() {
    let (mac, settings) = a_mac_for_both().await;
    let images = Images::new(&settings);
    let older = mac.image_for_android();
    let mut record = Record::read(&older).unwrap();
    record.recipe = RECIPE - 1;
    record.write(&older).unwrap();
    let job = images.wanted(Android).await.unwrap();
    assert!(matches!(job, Some(Job::Android)), "{job:?}");
    make(&settings).await.unwrap();
    images.sweep().await;
    let names = images.names_of(&images.offered_now().await);
    for recipe in [RECIPE - 1, RECIPE] {
        assert!(names.contains(&image_name(recipe)), "{names:?}");
    }
    // What a build has asked for, or nothing.
    let chosen = images
        .of_a_build(Android, &image_name(RECIPE - 1))
        .await
        .unwrap();
    images.delete(&chosen.name).await.unwrap();
    assert_eq!(images.as_it_is_now(&chosen).name, chosen.name);
    // Nobody asks it about CocoaPods or an iPhone.
    let list = image::list(&settings).await.join("\n");
    assert!(list.contains("Android (iogrid-android:1)"), "{list}");
    assert!(
        !list.contains("CocoaPods") && !list.contains("simulator"),
        "{list}"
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
        list.contains("Android (iogrid-android:1), made here from"),
        "{list}"
    );
    assert!(list.contains("26.5"), "{list}");
    image::delete(&settings, Some("android")).await.unwrap();
    assert_eq!(mac.images(), [HAS]);
}
