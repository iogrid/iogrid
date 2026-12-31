//! The machines of customers' programs. The machine is a stand-in that does nothing: what happens in one is
//! tested in `iogrid-workload-program` and, with the real one, in `iogrid-program-machine`.

use iogrid_workload_program::mac::{Machine, Machines, Size as Room};
use iogrid_workload_program::RunId;

use super::*;
use crate::program::{name, sum_of, why_no_programs, ProgramDisk};

const MIB: u64 = 1 << 20;

/// The disk that the machines start from: the right one has these words in it.
struct Kernel(PathBuf);

impl Kernel {
    fn of(mac: &Mac) -> Box<Self> {
        Box::new(Self(mac.path("machine.img")))
    }
}

impl ProgramDisk for Kernel {
    fn place(&self) -> Result<(PathBuf, String), String> {
        let sum = "4fff0d3e643b3894c17a0738fbdc591953aa722c9d42774425090accc4377126";
        let there = self.0.exists().then(|| (self.0.clone(), sum.into()));
        there.ok_or("ioGrid fetches the machine for programs now.".into())
    }

    fn is_damaged(&self) {
        std::fs::remove_file(&self.0).unwrap();
    }
}

/// A Mac with 16 GB and 10 processors, and what programs have of it.
fn programs(mac: &Mac, builds: usize) -> (Arc<Runner>, Programs) {
    let mut settings = mac.settings();
    settings.host = Host {
        memory_gb: 16,
        cpus: 10,
    };
    settings.max_builds = builds;
    let runner = Arc::new(Runner::new(RunnerKind::Tart, &settings));
    let programs = Programs::beside(&runner, Kernel::of(mac)).on_macos(26);
    (runner, programs)
}

fn run(id: char) -> RunId {
    RunId::try_from(id.to_string().repeat(32)).unwrap()
}

/// The machine of a program with 1 GB and two processors.
fn machine(mac: &Mac) -> Machine {
    let archive = mac.path("the image.tar");
    std::fs::write(&archive, "an image").unwrap();
    std::fs::set_permissions(&archive, std::fs::Permissions::from_mode(0o600)).unwrap();
    Machine {
        size: Room {
            cpus: 2,
            memory_mib: 1280,
        },
        archive,
        data_mib: 3000,
    }
}

/// Whether the process of a machine is still there.
fn lives(pid: &str) -> bool {
    let stat = std::fs::read_to_string(format!("/proc/{}/stat", pid.trim()));
    // One that nobody has collected yet is none.
    stat.is_ok_and(|s| !s.contains(") Z "))
}

#[tokio::test]
async fn a_program_gets_a_machine_of_its_own_and_nothing_is_left() {
    let mac = Mac::without_image();
    let (_runner, programs) = programs(&mac, 1);
    assert_eq!(programs.there().unwrap(), []);
    let why = programs.free().await.unwrap_err();
    assert!(why.contains("fetches the machine"), "{why}");
    mac.write("machine.img", "a kernel");
    let all = Room {
        cpus: 8,
        memory_mib: 12 * 1024,
    };
    assert_eq!(programs.free().await, Ok(all));

    let (run, machine) = (run('a'), machine(&mac));
    let place = programs.enter(1280).await.unwrap();
    // Before anything of a customer comes.
    assert!(mac.read("not-in-backup").contains("state/tart"));
    let mut on = programs.start(&run, &machine).await.unwrap();
    let folder = format!("state/tart/vms/{}", name(&run));
    assert_eq!(programs.there().unwrap(), std::slice::from_ref(&run));
    let made = format!(
        "create --linux --disk-size=1 {0}\nset {0} --cpu 2 --memory 1280\nrun --no-graphics",
        name(&run)
    );
    wait_for("the machine", || mac.read("calls").contains(&made)).await;
    let options = format!("{folder}/options");
    wait_for("its options", || mac.path(&options).exists()).await;
    assert!(mac.read(&options).contains("4.0.0.0/4,0.0.0.0/0\n--root"));
    assert_eq!(
        programs.socket(&run),
        mac.path(&folder).join("control.sock")
    );

    // Its own copies, and nobody else on this Mac reads them.
    assert_eq!(mac.read(&format!("{folder}/disk.img")), "a kernel");
    assert_eq!(mac.read(&format!("{folder}/image.tar")), "an image");
    for (file, bytes) in [("image.tar", 8), ("data.img", 3000 * MIB)] {
        let file = std::fs::metadata(mac.path(&folder).join(file)).unwrap();
        let is = (file.len(), file.mode() & 0o777, file.nlink());
        assert_eq!(is, (bytes, 0o600, 1));
    }

    // Tart crashes. The program has to begin anew elsewhere, so nobody waits for the report of macOS about it, which
    // is not there yet.
    std::fs::create_dir_all(mac.path("reports")).unwrap();
    let pid = mac.read(&format!("{folder}/pid"));
    assert!(lives(&pid));
    let crash = ["-TRAP", pid.trim()];
    Command::new("kill").args(crash).status().unwrap();
    let at_once = Duration::from_secs(3);
    let ended = tokio::time::timeout(at_once, on.ended()).await.unwrap();
    assert!(ended.contains("SIGTRAP; macOS 26.1"), "{ended}");
    programs.delete(&run).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
    drop(place);
    assert_eq!(programs.free().await, Ok(all));
    // Again, and of one that never was.
    programs.delete(&run).await.unwrap();
}

/// It was the right one when `iogridd` last looked. No machine starts from another one, and it is fetched again.
#[tokio::test]
async fn a_damaged_disk_starts_no_machine() {
    let mac = Mac::without_image();
    mac.write("machine.img", "a Kernel");
    let (_runner, programs) = programs(&mac, 1);
    assert!(programs.free().await.is_ok());
    let why = programs.start(&run('a'), &machine(&mac)).await;
    let why = why.err().expect("a machine runs");
    assert!(why.contains("damaged"), "{why}");
    assert!(!mac.read("calls").contains("run --no-graphics"));
    let why = programs.free().await.unwrap_err();
    assert!(why.contains("fetches the machine"), "{why}");
    programs.delete(&run('a')).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
}

/// The disk has 75 MiB: before each run its owner's Mac reads as much.
#[test]
#[ignore = "says how long it takes: cargo test --release -- --ignored --nocapture how_long"]
fn how_long_the_sum_of_a_disk_takes() {
    let folder = tempfile::tempdir().unwrap();
    let file = folder.path().join("disk.img");
    std::fs::write(&file, vec![7; 78_643_200]).unwrap();
    for _ in 0..5 {
        let since = Instant::now();
        sum_of(&file).unwrap();
        println!("{:?}", since.elapsed());
    }
}

/// `iogridd` has ended in the middle, or the Mac has.
#[tokio::test]
async fn what_an_older_program_left_is_found_and_deleted() {
    let mac = Mac::without_image();
    mac.write("machine.img", "a kernel");
    let (_runner, old) = programs(&mac, 1);
    let on = old.start(&run('a'), &machine(&mac)).await.unwrap();
    std::mem::forget(on);
    let pid = format!("state/tart/vms/{}/pid", name(&run('a')));
    wait_for("the machine", || mac.path(&pid).exists()).await;
    let pid = mac.read(&pid);
    // Not whole: Tart does not know it.
    let half = format!("state/tart/vms/{}", name(&run('b')));
    std::fs::create_dir_all(mac.path(&half)).unwrap();
    mac.write(&format!("{half}/data.img"), "of a customer");
    // The machine of a build is not one of these.
    std::fs::create_dir_all(mac.path("state/tart/vms/iogridd-making")).unwrap();

    let (_runner, new) = programs(&mac, 1);
    let mut there = new.there().unwrap();
    there.sort();
    assert_eq!(there, [run('a'), run('b')]);
    assert!(lives(&pid));
    for run in there {
        new.delete(&run).await.unwrap();
    }
    assert!(!lives(&pid));
    assert_eq!(mac.left(), ["iogridd-making"]);
    // And what cannot be deleted is said.
    let _on = new.start(&run('c'), &machine(&mac)).await.unwrap();
    mac.write("refuse-delete", "");
    let why = new.delete(&run('c')).await.unwrap_err();
    assert!(why.contains("cannot be deleted"), "{why}");
}

/// One place on this Mac: whoever has it has it, and the others wait in line.
#[tokio::test]
async fn a_program_and_a_build_have_one_room() {
    let mac = Mac::new();
    mac.write("machine.img", "a kernel");
    let (runner, programs) = programs(&mac, 1);
    let service = Service::new(vec![]).await;
    let program = mac.start_runner(Arc::clone(&runner), &service);
    program.says("ready").await;

    // A program is here: no order for a build may come, for nobody knows when that would begin.
    let place = programs.enter(1280).await.unwrap();
    assert!(programs.enter(1280).await.is_none());
    let why = programs.free().await.unwrap_err();
    assert!(why.contains("wait"), "{why}");
    program.says("a customer's program runs here").await;
    service.more_polls(2).await;
    assert!(service.last_poll().contains("cannot_build=preparing"));
    drop(place);
    program.says("ready").await;
    service.more_polls(2).await;
    assert!(!service.last_poll().contains("cannot_build"));

    // And the other way round.
    service.give(vec![until_go(&mac, ONE)]);
    service.hears(ONE, &format!("{ONE} runs")).await;
    assert!(programs.free().await.is_err());
    assert!(programs.enter(1280).await.is_none());
    mac.write("go", "");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    wait_for("the place", || runner.room.free() > 0).await;

    // ioGrid's own model lies there, and goes for a program.
    let whole = WholeMac::beside(&runner);
    wait_for("the whole Mac", || whole.is_free()).await;
    let all = whole.enter().unwrap();
    assert_eq!(programs.free().await.unwrap().memory_mib, 12 * 1024);
    let leaves = async {
        all.leaves().await;
        drop(all);
    };
    let (place, ()) = tokio::join!(programs.enter(1280), leaves);
    assert!(place.is_some());
    assert!(!whole.is_free() && whole.enter().is_none());
    drop(place);

    // Nothing begins beside the making of an image.
    let job = std::fs::File::options()
        .write(true)
        .open(mac.path("state/ios-image/job.lock"))
        .unwrap();
    job.lock().unwrap();
    let why = programs.free().await.unwrap_err();
    assert!(why.contains("something else"), "{why}");
    program.end().await;
}

/// Where the trial on a real Mac was not green yet, none comes. A Mac that does not tell its macOS is such a one.
#[tokio::test]
async fn a_program_needs_a_macos_that_was_tried() {
    let mac = Mac::without_image();
    mac.write("machine.img", "a kernel");
    for (macos, is) in [(0, false), (15, false), (26, true), (27, true)] {
        let on = programs(&mac, 1).1.on_macos(macos);
        let free = on.free().await;
        assert_eq!(free.is_ok(), is, "{macos}");
        assert_eq!(free.err(), why_no_programs(macos));
    }
    let why = "Programs of other people need macOS 26 or newer, and this Mac has 15.";
    assert_eq!(why_no_programs(15).unwrap(), why);
}

/// Two places: the second one has what the first leaves.
#[tokio::test]
async fn two_at_a_time_share_the_memory() {
    let mac = Mac::without_image();
    mac.write("machine.img", "a kernel");
    let mut settings = mac.settings();
    settings.host.memory_gb = 24;
    settings.max_builds = 2;
    let runner = Arc::new(Runner::new(RunnerKind::Tart, &settings));
    let programs = Programs::beside(&runner, Kernel::of(&mac)).on_macos(26);
    // Two of the ten processors stay free, whatever runs beside it.
    let free = programs.free().await.unwrap();
    assert_eq!((free.cpus, free.memory_mib), (4, 20 * 1024));
    let place = programs.enter(5 * 1024).await.unwrap();
    assert_eq!(programs.free().await.unwrap().memory_mib, 15 * 1024);
    assert!(programs.enter(15 * 1024 + 1).await.is_none());
    let other = programs.enter(15 * 1024).await.unwrap();
    assert!(programs.free().await.is_err());
    drop((place, other));
    assert_eq!(programs.free().await.unwrap().memory_mib, 20 * 1024);
}

/// A socket in a longer folder cannot be opened on a Mac, and no program would ever begin there.
#[test]
fn the_address_of_a_machine_is_short_enough() {
    let home = crate::images::home(Path::new("/private/var/lib/iogrid"));
    let socket = home.join("vms").join(name(&run('a'))).join("control.sock");
    assert!(socket.as_os_str().len() <= 103, "{socket:?}");
}

/// The owner has switched them off. A build and its images stay.
#[tokio::test]
async fn without_the_owners_yes_nothing_of_programs_is_left() {
    let mac = Mac::without_image();
    mac.write("machine.img", "a kernel");
    let (_runner, on) = programs(&mac, 1);
    let machine = on.start(&run('a'), &machine(&mac)).await.unwrap();
    std::mem::forget(machine);
    let pid = format!("state/tart/vms/{}/pid", name(&run('a')));
    wait_for("the machine", || mac.path(&pid).exists()).await;
    let pid = mac.read(&pid);
    std::fs::create_dir_all(mac.path("state/tart/vms/iogridd-making")).unwrap();
    for folder in [
        Programs::images_in(&mac.path("state")),
        Programs::machine_in(&mac.path("state")),
    ] {
        std::fs::create_dir_all(&folder).unwrap();
        std::fs::write(folder.join("of a customer"), "x").unwrap();
    }

    forget_programs(&mac.settings()).await.unwrap();
    assert!(!lives(&pid));
    assert_eq!(mac.left(), ["iogridd-making"]);
    let mut left: Vec<_> = std::fs::read_dir(mac.path("state/tart"))
        .unwrap()
        .map(|e| e.unwrap().file_name().into_string().unwrap())
        .collect();
    left.retain(|name| name.starts_with("program"));
    assert_eq!(left, [""; 0]);
    // Most Macs never had any.
    forget_programs(&mac.settings()).await.unwrap();
}

/// A yes to programs is none to builds, and the other way round.
#[test]
fn programs_can_be_alone_on_a_mac() {
    let mac = HostTools {
        macos_major: 26,
        apple_silicon: true,
        xcode: true,
    };
    let of = |memory_gb, programs| {
        let host = Host {
            memory_gb,
            cpus: 10,
        };
        Settings::new("/nowhere".into(), 1, 2, 40, host).with_programs(programs)
    };
    let alone = Ok((RunnerKind::Tart, vec![]));
    for memory_gb in [8, 16] {
        assert_eq!(of(memory_gb, true).plan(RunnerChoice::Off, mac), alone);
        assert!(of(memory_gb, false).plan(RunnerChoice::Off, mac).is_err());
    }
    let builds = Ok((RunnerKind::Tart, vec![Platform::Ios]));
    assert_eq!(of(16, true).plan(RunnerChoice::Tart, mac), builds);
    // It is too small for the iPhone, and says so to whoever wants that.
    assert_eq!(of(8, true).plan(RunnerChoice::Tart, mac), alone);
    assert!(of(8, false).plan(RunnerChoice::Tart, mac).is_err());
    // Nobody counts what a build takes that runs straight on the Mac.
    let native = Ok((RunnerKind::Native, vec![Platform::Ios]));
    assert_eq!(of(16, true).plan(RunnerChoice::Native, mac), native);
    let runner = |kind| Runner::new(kind, &of(16, true));
    assert!(runner(RunnerKind::Tart).has_machines() && !runner(RunnerKind::Native).has_machines());
    // Without a system that carries a virtual machine there is none for a program either.
    let old = HostTools {
        macos_major: 14,
        ..mac
    };
    let intel = HostTools {
        apple_silicon: false,
        ..mac
    };
    for host in [old, intel] {
        assert!(of(16, true).plan(RunnerChoice::Off, host).is_err());
    }
}
