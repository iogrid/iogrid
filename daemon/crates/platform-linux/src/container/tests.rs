//! A container in a folder. Its curl is a script; a program is a script too, and a new one has our list beside it.

use std::sync::Arc;

use base64::engine::general_purpose::STANDARD;
use base64::Engine;
use iogrid_update::signed::{Keys, LIST, SIGNATURE};
use iogrid_update::{said, Step};
use ring::signature::{Ed25519KeyPair, KeyPair};

use super::*;

const SYSTEM: &str = "linux-musl-amd64";

/// The releases and our service.
const CURL: &str = r#"#!/bin/sh
root=$(dirname "$(dirname "$0")")
eval "last=\${$#}"
[ "$1" != -sS ] || { printf 401; exit; }
while [ "$1" != -o ]; do shift; done
cat "$root/releases/${last#https://releases.iogrid.org/}" >>"$2"
"#;

struct Test {
    root: tempfile::TempDir,
    key: Ed25519KeyPair,
}

fn key() -> Ed25519KeyPair {
    let new = Ed25519KeyPair::generate_pkcs8(&ring::rand::SystemRandom::new()).unwrap();
    Ed25519KeyPair::from_pkcs8(new.as_ref()).unwrap()
}

fn version(text: &str) -> Version {
    text.parse().unwrap()
}

/// What a program says of itself once it runs.
fn well(version: &str) -> String {
    format!("{{\"version\":\"{version}\",\"reached\":true,\"up\":70}}")
}

impl Test {
    fn new() -> Self {
        let test = Self {
            root: tempfile::tempdir_in("/var/tmp").unwrap(),
            key: key(),
        };
        test.put_program("tools/curl", CURL);
        for image in ["0.1.7", "0.1.9"] {
            let program = test.program(image, &well(image));
            test.put_program(&format!("image-{image}/iogridd"), &program);
        }
        fs::create_dir_all(test.path("state")).unwrap();
        test
    }

    fn path(&self, name: &str) -> PathBuf {
        self.root.path().join(name)
    }

    fn put(&self, name: &str, text: &str) {
        fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
        fs::write(self.path(name), text).unwrap();
    }

    /// Not written by this process: another test may start a program just then, and as long as that holds the open
    /// file, nobody can start this one.
    fn put_program(&self, name: &str, text: &str) {
        self.put("program", text);
        fs::create_dir_all(self.path(name).parent().unwrap()).unwrap();
        let mut install = Command::new("/usr/bin/install");
        install.args(["-m", "755"]).arg(self.path("program"));
        assert!(install.arg(self.path(name)).status().unwrap().success());
    }

    fn program(&self, version: &str, says: &str) -> String {
        format!(
            "#!/bin/sh\ncase \"$1\" in\nversion) echo 'iogridd {version} (abc on linux)' ;;\n\
             update-host) [ \"$2\" = --can ] ;;\nesac\n#says {says}\n"
        )
    }

    /// Give out a version whose program says `says` of itself, signed with this key.
    fn release(&self, version: &str, says: &str, key: &Ed25519KeyPair) {
        let program = self.program(version, says);
        let sum = ring::digest::digest(&ring::digest::SHA256, program.as_bytes());
        let sum: String = sum.as_ref().iter().map(|b| format!("{b:02x}")).collect();
        let name = format!("iogridd-{SYSTEM}");
        let list = format!(
            "{{\"version\":\"{version}\",\"files\":[{{\"system\":\"{SYSTEM}\",\"name\":\"{name}\",\
             \"size\":{},\"sha256\":\"{sum}\"}}]}}\n",
            program.len()
        );
        let signature = STANDARD.encode(key.sign(list.as_bytes()));
        for (name, text) in [(&*name, &program), (LIST, &list), (SIGNATURE, &signature)] {
            self.put(&format!("releases/v{version}/{name}"), text);
        }
    }

    /// The container starts, from this image.
    fn start_of(&self, image: &str) -> Arc<Host> {
        let host = Arc::new_cyclic(|host: &std::sync::Weak<Host>| {
            let host = host.clone();
            let image = (version(image), self.path(&format!("image-{image}/iogridd")));
            Host {
                state: self.path("state"),
                runs: Mutex::new(image.clone()),
                image,
                process: AtomicI32::new(0),
                // Here the program that is started runs at once.
                renew: Box::new(move || {
                    host.upgrade().unwrap().program_to_start();
                }),
                path: format!("{}/tools:/usr/bin:/bin", self.root.path().display()).into(),
                ours: Ours::new(
                    Keys::of([&*STANDARD.encode(self.key.public_key())]),
                    SYSTEM.into(),
                ),
                patience: Patience {
                    look: Duration::from_millis(5),
                    proof: Duration::from_millis(300),
                    ..PATIENCE
                },
                // What believes only the program that lies there has its own test.
                ask: |_, program| {
                    let text = fs::read_to_string(program).ok()?;
                    let says = text.lines().last()?.strip_prefix("#says ")?;
                    Some(says.to_string())
                },
            }
        });
        host.begin().unwrap();
        host.program_to_start();
        host
    }

    fn start(&self) -> Arc<Host> {
        self.start_of("0.1.7")
    }

    fn step(&self, host: &Host, wish: &str) -> Step {
        self.put("state/update-wanted", &format!("{wish}\n"));
        host.run();
        said(&host.said_file()).unwrap().step
    }

    /// As iogridd asks for it.
    fn take(&self, host: &Host, version: &str) -> Step {
        assert_eq!(self.step(host, &format!("fetch {version}")), Step::Ready);
        self.step(host, &format!("install {version}"))
    }
}

fn runs(host: &Host) -> String {
    host.running().0.to_string()
}

#[test]
fn a_new_version_comes_into_the_volume_and_stays() {
    let test = Test::new();
    for number in ["0.1.8", "0.1.9"] {
        test.release(number, &well(number), &test.key);
    }
    let host = test.start();
    assert_eq!(test.step(&host, "fetch 0.1.8"), Step::Ready);
    assert_eq!(runs(&host), "0.1.7", "nobody has asked for the change yet");
    assert_eq!(test.step(&host, "install 0.1.8"), Step::Done);
    assert_eq!(runs(&host), "0.1.8");
    assert!(host.program().is_some(), "{:?}", host.running().1);

    // The next start, and a new container with the same volume.
    let host = test.start();
    assert_eq!(runs(&host), "0.1.8");
    // Never an older one.
    test.step(&host, "fetch 0.1.7");
    assert_eq!(runs(&host), "0.1.8");
    assert_eq!(test.take(&host, "0.1.9"), Step::Done);
    let host = test.start();
    assert_eq!(runs(&host), "0.1.9");
    // Nothing is left of the one before.
    let left = files_in(&test.path("state/update/kept"));
    assert_eq!(left, [test.path("state/update/kept/0.1.9")]);
    assert!(!test.path("state/update/0.1.9").exists());
}

#[test]
fn what_somebody_puts_into_the_volume_does_not_start() {
    type Spoil = fn(&Test);
    let spoil: [(&str, Spoil); 4] = [
        ("another program", |test| {
            let other = test.program("0.1.8", "");
            test.put_program("state/update/kept/0.1.8/iogridd", &other);
        }),
        ("another key", |test| {
            test.release("0.1.8", "", &key());
            for name in [LIST, SIGNATURE, "iogridd"] {
                let from = if name == "iogridd" {
                    "iogridd-linux-musl-amd64"
                } else {
                    name
                };
                fs::copy(
                    test.path(&format!("releases/v0.1.8/{from}")),
                    test.path(&format!("state/update/kept/0.1.8/{name}")),
                )
                .unwrap();
            }
        }),
        ("a version that is not there", |test| {
            test.put("state/update/now", "0.1.10\n");
        }),
        ("a way out of the folder", |test| {
            test.put("state/update/now", "../../image-0.1.9\n");
        }),
    ];
    for (what, spoil) in spoil {
        let test = Test::new();
        test.release("0.1.8", &well("0.1.8"), &test.key);
        assert_eq!(test.take(&test.start(), "0.1.8"), Step::Done, "{what}");
        spoil(&test);
        let host = test.start();
        assert_eq!(host.running(), host.image, "{what}");
        // It may come again, from us.
        test.release("0.1.8", &well("0.1.8"), &test.key);
        assert_eq!(test.take(&host, "0.1.8"), Step::Done, "{what}");
    }
}

#[test]
fn one_that_does_not_work_goes_and_is_not_tried_again() {
    let test = Test::new();
    test.release("0.1.8", &well("0.1.8"), &test.key);
    let unheard = "{\"version\":\"0.1.9\",\"reached\":false,\"up\":70}";
    test.release("0.1.9", unheard, &test.key);
    test.release("0.1.10", "", &test.key);
    // Back to the one of the image, and later to the one of the volume.
    let host = test.start();
    assert_eq!(test.take(&host, "0.1.10"), Step::Failed);
    assert_eq!(runs(&host), "0.1.7");
    assert_eq!(test.take(&host, "0.1.8"), Step::Done);
    assert_eq!(test.take(&host, "0.1.9"), Step::Failed);
    for host in [host, test.start()] {
        assert_eq!(runs(&host), "0.1.8");
        assert_eq!(test.step(&host, "fetch 0.1.9"), Step::Failed);
    }
}

#[test]
fn a_newer_image_takes_the_place_of_the_volume() {
    let test = Test::new();
    test.release("0.1.8", &well("0.1.8"), &test.key);
    assert_eq!(test.take(&test.start(), "0.1.8"), Step::Done);
    // In the middle of a change, too.
    test.put(
        "state/update/journal",
        "{\"version\":\"0.1.8\",\"from\":\"0.1.7\",\"in_place\":true}",
    );
    let host = test.start_of("0.1.9");
    assert_eq!(runs(&host), "0.1.9");
    assert!(!host.go_on(), "nothing is in the middle any more");
    assert!(files_in(&test.path("state/update/kept")).is_empty());
}

#[test]
fn a_container_that_ends_in_the_middle_goes_on() {
    let test = Test::new();
    test.release("0.1.8", &well("0.1.8"), &test.key);
    let begin = |in_place: bool| {
        let host = test.start();
        assert_eq!(test.step(&host, "fetch 0.1.8"), Step::Ready);
        host.keep_old().unwrap();
        let journal =
            format!("{{\"version\":\"0.1.8\",\"from\":\"0.1.7\",\"in_place\":{in_place}}}");
        test.put("state/update/journal", &journal);
    };
    // Before the change: the old one goes on, and the same version may come later.
    begin(false);
    let host = test.start();
    assert!(host.go_on());
    assert_eq!(runs(&host), "0.1.7");
    // After it: the new one proves itself.
    begin(true);
    test.put("state/update/now", "0.1.8\n");
    let host = test.start();
    assert_eq!(runs(&host), "0.1.8");
    assert!(!host.give_up(), "the job is at it");
    assert!(host.go_on());
    assert_eq!(runs(&test.start()), "0.1.8");
}

#[test]
fn one_that_ends_again_and_again_makes_room_for_the_image() {
    let test = Test::new();
    test.release("0.1.8", &well("0.1.8"), &test.key);
    let host = test.start();
    assert!(!host.give_up(), "there is nothing before the image");
    assert_eq!(test.take(&host, "0.1.8"), Step::Done);
    assert!(host.give_up());
    host.program_to_start();
    assert_eq!(runs(&host), "0.1.7");
}

#[test]
fn it_names_what_the_command_lacks() {
    assert_eq!(missing(true, true, true), None);
    let all = "--cap-add NET_ADMIN --device /dev/net/tun --sysctl net.ipv4.ip_forward=1";
    assert_eq!(missing(false, false, false).as_deref(), Some(all));
    let one = missing(true, false, true);
    assert_eq!(one.as_deref(), Some("--device /dev/net/tun"));
}

#[test]
fn the_way_out_is_the_one_of_the_usual_route() {
    let head = "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n";
    let near = "eth0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n";
    let second = "wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n";
    let first = "enp3s0\t00000000\t010011AC\t0003\t0\t0\t100\t00000000\t0\t0\t0\n";
    let way = way_out_in(&[head, near, second, first].concat());
    assert_eq!(way.as_deref(), Some("enp3s0"));
    assert_eq!(way_out_in(&[head, near].concat()), None);
}

#[test]
fn a_volume_is_what_was_mounted_there() {
    let mounts = "700 600 0:60 / / ro,relatime - overlay overlay ro\n\
                  701 700 8:1 /volumes/iogrid/_data /var/lib/iogrid rw,relatime - ext4 /dev/sda1 rw\n";
    assert!(is_mounted(mounts, Path::new("/var/lib/iogrid")));
    assert!(!is_mounted(mounts, Path::new("/var/lib")));
}

#[test]
fn it_names_only_the_cards_that_it_may_use() {
    let test = Test::new();
    assert!(cards_in(test.root.path()).is_empty());
    for (place, number) in [
        ("0000:01:00.0", 1),
        ("0000:02:00.0", 0),
        ("0000:03:00.0", 2),
    ] {
        let text = format!(
            "Model: \t\t NVIDIA Card {number}\nIRQ:   \t\t 180\nBus Location: \t {place}\nDevice Minor: \t {number}\n"
        );
        test.put(
            &format!("proc/driver/nvidia/gpus/{place}/information"),
            &text,
        );
    }
    test.put("dev/nvidia1", "");
    test.put("dev/nvidia0", "");
    let cards = cards_in(test.root.path());
    assert_eq!(cards, ["NVIDIA Card 0", "NVIDIA Card 1"]);
}

#[test]
fn it_finds_what_has_ended_and_was_not_heard() {
    let mut child = Command::new("/bin/true").spawn().unwrap();
    let number = i32::try_from(child.id()).unwrap();
    let from = Instant::now();
    while !ended_children().contains(&number) {
        assert!(from.elapsed() < Duration::from_secs(20));
        std::thread::sleep(Duration::from_millis(5));
    }
    child.wait().unwrap();
    assert!(!ended_children().contains(&number));
}
