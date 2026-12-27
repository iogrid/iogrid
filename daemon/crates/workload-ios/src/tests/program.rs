//! The programs of customers, from the order to the end of their machines. Docker is a stand-in too
//! (`stand-in/program`), and the program in it is a real server on this computer. What only a real Mac can
//! show is in `tests/real-mac.sh`.

use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::Request;
use iogrid_workload_program::place::{is_ready, request};
use iogrid_workload_program::{Exit, Order, Place, Trouble};

use super::android::{demo, go, settings_for, UNTIL_GO};
use super::*;
use crate::android::{BASE, NUMBER, RECIPE};
use crate::platform::Platform::Android;

const MACHINE_IMAGE: &str = "iogridd-image-android-2-one";

/// A Mac whose owner allows Android phones. Its image is there, and it is of this recipe or an older one.
fn a_mac(memory_gb: u64, max_builds: usize, recipe: u32) -> (Mac, Settings) {
    let mac = Mac::without_image();
    let mut settings = settings_for(&mac, &[Android]);
    settings.host = Host { memory_gb, cpus: 8 };
    settings.max_builds = max_builds;
    let folder = mac.path("state/tart/vms").join(MACHINE_IMAGE);
    std::fs::create_dir_all(&folder).unwrap();
    for file in ["config.json", "disk.img", "nvram.bin"] {
        std::fs::write(folder.join(file), format!("{BASE}\n")).unwrap();
    }
    let record = Record {
        platform: Android,
        recipe: NUMBER,
        android_recipe: recipe,
        from: BASE.into(),
        gb: 8,
        ..Record::default()
    };
    record.write(&folder).unwrap();
    // The stand-in fills the machine with what it has when somebody first touches it.
    let set = Command::new(mac.path("tools/tart"))
        .args(["set", MACHINE_IMAGE])
        .env("TART_HOME", mac.path("state/tart"))
        .env("TART_NO_AUTO_PRUNE", "1")
        .status();
    assert!(set.unwrap().success());
    let program = Path::new(env!("CARGO_MANIFEST_DIR")).join("stand-in/program");
    for name in ["docker", "nsenter", "mkfs.ext4"] {
        let link = folder.join("home/bin").join(name);
        let _ = std::fs::remove_file(&link);
        symlink(&program, link).unwrap();
    }
    std::fs::create_dir(folder.join("home/root/run")).unwrap();
    mac.write("calls", "");
    (mac, settings)
}

fn a_place(settings: &Settings) -> (Arc<Runner>, TartPlace) {
    let runner = Arc::new(Runner::new(RunnerKind::Tart, settings));
    let place = TartPlace::beside(&runner).unwrap();
    (runner, place)
}

fn order(run: char, image: &str) -> Order {
    let free = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let port = free.local_addr().unwrap().port();
    serde_json::from_value(json!({
        "run_id": run.to_string().repeat(32),
        "program_id": "p",
        "copy": 1,
        "image": format!("example.org/{image}@sha256:{}", "0".repeat(64)),
        "image_mib": 100,
        "processor": "arm64",
        "cpus": 1,
        "memory_mib": 1024,
        "card_memory_mib": 0,
        "ends_after_secs": 0,
        "port": port,
        "ready": "/health",
        "arguments": ["--say", "it's {image}"],
        "settings": { "PORT": port.to_string(), "GREETING": "s3cret-value" },
    }))
    .unwrap()
}

/// The folder of its machine.
fn machine(mac: &Mac, order: &Order) -> PathBuf {
    let id = Uuid::parse_str(order.run_id.as_str()).unwrap();
    mac.path(&format!("state/tart/vms/iogridd-android-{id}"))
}

async fn runs(place: &TartPlace, order: &Order) {
    place.prepare(order).await.unwrap();
    place.start(order).await.unwrap();
    let until = Instant::now() + PATIENCE;
    while !is_ready(place, order).await.unwrap() {
        assert!(Instant::now() < until, "it is not ready");
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
}

async fn asks(place: &TartPlace, order: &Order, method: &str, path: &str, body: Bytes) -> Bytes {
    let ask = Request::builder().method(method).uri(path);
    let body = Full::new(body).map_err(|e| match e {}).boxed();
    let ask = ask.header("host", "x").header("connection", "close");
    let answer = request(place, &order.run_id, order.port, ask.body(body).unwrap());
    let answer = answer.await.unwrap();
    assert_eq!(answer.status(), 200);
    answer.into_body().collect().await.unwrap().to_bytes()
}

fn runs_of(mac: &Mac) -> Vec<String> {
    let calls = mac.read("calls");
    let runs = calls.lines().filter(|c| c.starts_with("run "));
    runs.map(String::from).collect()
}

const SECOND: Duration = Duration::from_secs(1);

#[tokio::test]
async fn a_program_runs_without_any_network_and_leaves_nothing() {
    let (mac, settings) = a_mac(8, 1, RECIPE);
    let (runner, place) = a_place(&settings);
    let offer = place.offer().await.unwrap();
    assert_eq!((offer.cpus, offer.memory_mib), (2, 3072));
    assert_eq!((offer.disk_mib, offer.card_memory_mib), (20 * 1024, 0));
    assert!(offer.internet);
    assert_eq!(offer.processor.word(), "arm64");

    let order = order('a', "web");
    runs(&place, &order).await;
    let name = machine(&mac, &order);
    let name = name.file_name().unwrap().to_str().unwrap();
    // It fetched its image as every build has the internet, and has none itself.
    let calls = mac.read("calls");
    let [fetches, serves] = &runs_of(&mac)[..] else {
        panic!("{calls}");
    };
    assert!(
        fetches.contains(
            " --net-softnet-block=@host,224.0.0.0/4,203.0.113.64/27,out proto tcp port 25 "
        ),
        "{fetches}"
    );
    assert!(
        serves.contains(" --net-softnet-block=@host,224.0.0.0/4,0.0.0.0/0 "),
        "{serves}"
    );
    assert!(
        calls.contains(&format!("set {name} --memory 2048 --cpu 1\n")),
        "{calls}"
    );
    let created = std::fs::read_to_string(machine(&mac, &order).join("home/container/created"));
    let created = created.unwrap();
    let words: Vec<&str> = created.lines().collect();
    for pair in [
        ["--network", "none"],
        ["--cpus", "1"],
        ["--memory", "1024m"],
        ["--memory-swap", "1024m"],
        ["--pids-limit", "4096"],
        ["-e", "GREETING=s3cret-value"],
        ["--say", "it's {image}"],
    ] {
        assert!(words.windows(2).any(|w| w == pair), "{pair:?} in {created}");
    }

    // Requests go in all the same, also many at once and large ones.
    let hello = asks(&place, &order, "POST", "/a?b=c", Bytes::from("hello")).await;
    assert_eq!(hello, "POST /a?b=c\nhello");
    let large: Bytes = (0..3_000_000_u32).map(|n| (n % 253) as u8).collect();
    let back = asks(&place, &order, "POST", "/", large.clone()).await;
    assert!(back.starts_with(b"POST /\n") && back.ends_with(&large));
    let many = (0..16).map(|_| asks(&place, &order, "GET", "/big", Bytes::new()));
    let big: Bytes = (0..251 * 12000_u32).map(|n| (n % 251) as u8).collect();
    for answer in futures_of(many).await {
        assert!(answer == big);
    }
    let nobody = place.connect(&order.run_id, 1).await;
    assert!(matches!(nobody, Err(Trouble::Here(_))));

    let log = place.log(&order.run_id, 0).await.unwrap();
    assert_eq!(log.bytes, "started, and s3cret-value\n");
    let rest = place.log(&order.run_id, log.next).await.unwrap();
    assert_eq!((rest.bytes.len(), rest.next), (0, log.next));
    // Outside of its place nothing has the customer's words.
    let inside = machine(&mac, &order);
    let has_it = files_with(mac.0.path(), "s3cret-value");
    assert!(
        !has_it.is_empty() && has_it.iter().all(|f| f.starts_with(&inside)),
        "{has_it:?}"
    );

    // One place, and it is taken.
    assert!(place.offer().await.unwrap_err().contains("has the place"));
    let second = place.prepare(&super::program::order('b', "web")).await;
    assert!(matches!(second, Err(Trouble::Here(_))));

    place.stop(&order.run_id, 10 * SECOND).await.unwrap();
    let exit = place.ended(&order.run_id).await.unwrap();
    assert_eq!(
        exit,
        Exit {
            code: 143,
            memory: false
        }
    );
    let late = place.connect(&order.run_id, order.port).await;
    assert!(matches!(late, Err(Trouble::Gone)));
    for _ in 0..2 {
        place.clean(&order.run_id).await.unwrap();
    }
    let gone = place.log(&order.run_id, 0).await;
    assert!(matches!(gone, Err(Trouble::Gone)));
    assert_eq!(mac.left(), [""; 0]);
    assert_eq!(runner.room.free(), (1, 4096));
}

async fn futures_of<T: Send + 'static>(
    all: impl Iterator<Item = impl std::future::Future<Output = T>>,
) -> Vec<T> {
    // The place is borrowed, so they are no tasks of their own.
    let mut all: Vec<_> = all.map(Box::pin).collect();
    let mut done: Vec<Option<T>> = all.iter().map(|_| None).collect();
    std::future::poll_fn(|cx| {
        for (one, done) in all.iter_mut().zip(&mut done) {
            if done.is_none() {
                if let std::task::Poll::Ready(t) = one.as_mut().poll(cx) {
                    *done = Some(t);
                }
            }
        }
        if done.iter().all(Option::is_some) {
            std::task::Poll::Ready(())
        } else {
            std::task::Poll::Pending
        }
    })
    .await;
    done.into_iter().flatten().collect()
}

#[tokio::test]
async fn a_program_with_internet_never_reaches_the_home() {
    let (mac, settings) = a_mac(16, 1, RECIPE);
    let (_, place) = a_place(&settings);
    let mut order = order('a', "web");
    order.internet = true;
    runs(&place, &order).await;
    for run in runs_of(&mac) {
        let block = " --net-softnet-block=@host,224.0.0.0/4,203.0.113.64/27,out proto tcp port 25 ";
        assert!(run.contains(block), "{run}");
    }
    let created = machine(&mac, &order).join("home/container/created");
    let created = std::fs::read_to_string(created).unwrap();
    assert!(created.contains("--network\nbridge\n"), "{created}");
    place.clean(&order.run_id).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn what_goes_wrong_has_its_reason() {
    let (mac, settings) = a_mac(16, 1, RECIPE);
    let (runner, place) = a_place(&settings);
    for (image, run) in [("missing", 'a'), ("busy", 'b'), ("intel", 'c')] {
        let order = order(run, image);
        let why = place.prepare(&order).await.unwrap_err();
        let of_the_image = matches!(why, Trouble::Image(_));
        assert_eq!(of_the_image, image != "busy", "{image}: {why}");
        // The next one need not wait for `clean`.
        assert_eq!((mac.left(), runner.room.free().0), (vec![], 1), "{image}");
        place.clean(&order.run_id).await.unwrap();
    }
    let broken = order('d', "broken");
    place.prepare(&broken).await.unwrap();
    let why = place.start(&broken).await.unwrap_err();
    assert!(matches!(why, Trouble::Start(_)), "{why}");
    // Docker's words have his arguments.
    assert!(!why.to_string().contains("it's"), "{why}");
    place.clean(&broken.run_id).await.unwrap();

    for (image, run, code, memory) in [("short", 'e', 3, false), ("greedy", 'f', 137, true)] {
        let order = order(run, image);
        place.prepare(&order).await.unwrap();
        place.start(&order).await.unwrap();
        let exit = place.ended(&order.run_id).await.unwrap();
        assert_eq!(exit, Exit { code, memory }, "{image}");
        // Its last words are there after its end.
        let log = place.log(&order.run_id, 0).await.unwrap();
        assert_eq!(log.bytes, "started, and s3cret-value\n", "{image}");
        place.clean(&order.run_id).await.unwrap();
    }
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn a_program_that_does_not_hear_is_ended() {
    let (mac, settings) = a_mac(16, 1, RECIPE);
    let (_, place) = a_place(&settings);
    let order = order('a', "deaf-and-talks");
    runs(&place, &order).await;
    let all = || async { place.log(&order.run_id, 0).await.unwrap() };
    let until = Instant::now() + PATIENCE;
    while !all().await.bytes.ends_with(b"\nit has said all\n") {
        assert!(Instant::now() < until, "the log does not come");
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    // More than is kept: its end is there, and nothing in it is missing.
    let log = all().await;
    let said = "started, and s3cret-value\n".len() + 251 * 12000 + "\nit has said all\n".len();
    assert_eq!((log.bytes.len(), log.next), (1 << 20, said as u64));
    let big = &log.bytes[..log.bytes.len() - "\nit has said all\n".len()];
    assert!(big
        .windows(2)
        .all(|w| (u32::from(w[0]) + 1) % 251 == u32::from(w[1])));

    let begun = Instant::now();
    place.stop(&order.run_id, SECOND).await.unwrap();
    assert!(begun.elapsed() >= SECOND);
    assert_eq!(place.ended(&order.run_id).await.unwrap().code, 137);
    place.clean(&order.run_id).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn a_program_goes_with_its_machine() {
    let (mac, settings) = a_mac(16, 1, RECIPE);
    let (runner, place) = a_place(&settings);
    let order = order('a', "web");
    runs(&place, &order).await;
    let pid = std::fs::read_to_string(machine(&mac, &order).join("pid")).unwrap();
    let killed = Command::new("kill").args(["-KILL", pid.trim()]).status();
    assert!(killed.unwrap().success());
    // As Tart does it when a machine stops.
    std::fs::remove_file(machine(&mac, &order).join("ready")).unwrap();
    let why = place.ended(&order.run_id).await.unwrap_err();
    assert!(matches!(why, Trouble::Here(_)), "{why}");
    wait_for("the place", || runner.room.free().0 == 1).await;
    place.clean(&order.run_id).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
}

/// Phones and builds do not know of programs, and wait for none.
#[tokio::test]
async fn a_phone_takes_the_place_of_a_program() {
    let (mac, settings) = a_mac(8, 1, RECIPE);
    let (runner, place) = a_place(&settings);
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_runner(Arc::clone(&runner), &service);
    program.says("ready").await;
    let ours = order('a', "web");
    runs(&place, &ours).await;
    let since = service.seen().polls.len();
    service.more_polls(5).await;
    let polls = service.seen().polls.split_off(since);
    let as_ever = |p: &String| p.contains("&memory_mib=4096&") && !p.contains("cannot_build");
    assert!(polls.iter().all(as_ever), "{polls:?}");

    service.give(vec![demo(ONE, UNTIL_GO)]);
    let why = place.ended(&ours.run_id).await.unwrap_err();
    assert!(why.to_string().contains("needs the place"), "{why}");
    service.hears(ONE, "android begins").await;
    assert!(!machine(&mac, &ours).exists());
    assert!(place.offer().await.unwrap_err().contains("has the place"));
    place.clean(&ours.run_id).await.unwrap();
    go(&mac, &format!("iogridd-android-{ONE}"));
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    // And the next program has it again.
    wait_for("the place", || runner.room.free().0 == 1).await;
    assert_eq!(place.offer().await.unwrap().memory_mib, 3072);
    program.end().await;
}

#[tokio::test]
async fn a_program_and_a_phone_run_side_by_side_where_both_fit() {
    let (mac, settings) = a_mac(16, 2, RECIPE);
    let (runner, place) = a_place(&settings);
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_runner(Arc::clone(&runner), &service);
    program.says("ready").await;
    // 16 GB, without 4 for the owner and 1 for the machine itself, and no more than the table.
    assert_eq!(place.offer().await.unwrap().memory_mib, 8192);
    let ours = order('a', "web");
    runs(&place, &ours).await;
    service.give(vec![demo(ONE, UNTIL_GO)]);
    service.hears(ONE, "android begins").await;
    assert!(is_ready(&place, &ours).await.unwrap());
    assert!(place.offer().await.unwrap_err().contains("has the place"));
    place.clean(&ours.run_id).await.unwrap();
    // Beside the phone there are 8 GB.
    assert_eq!(place.offer().await.unwrap().memory_mib, 7168);
    go(&mac, &format!("iogridd-android-{ONE}"));
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    program.end().await;
}

/// ioGrid's own AI models have all of a Mac or nothing, and a phone comes first.
#[tokio::test]
async fn the_whole_mac_is_one_place_until_a_phone_needs_it() {
    let (mac, settings) = a_mac(16, 2, RECIPE);
    let (runner, place) = a_place(&settings);
    let whole = WholeMac::beside(&runner);
    let service = Service::new(vec![]).await;
    service.seen().source = archive(&[]);
    let program = mac.start_runner(Arc::clone(&runner), &service);
    program.says("ready").await;

    let ours = order('a', "web");
    runs(&place, &ours).await;
    assert!(!whole.is_free() && whole.enter().is_none());
    place.clean(&ours.run_id).await.unwrap();
    wait_for("the whole Mac", || whole.is_free()).await;

    let all = whole.enter().unwrap();
    assert!(!whole.is_free() && whole.enter().is_none());
    assert!(place.offer().await.is_err());
    // Phones and builds do not know of it, and wait only until it has left.
    service.give(vec![demo(ONE, UNTIL_GO)]);
    let asked = tokio::time::timeout(PATIENCE, all.leaves()).await;
    assert!(asked.is_ok(), "nobody asks it to leave");
    drop(all);
    service.hears(ONE, "android begins").await;
    assert!(!whole.is_free() && whole.enter().is_none());
    go(&mac, &format!("iogridd-android-{ONE}"));
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    wait_for("the whole Mac again", || whole.is_free()).await;
    program.end().await;
}

#[tokio::test]
async fn a_new_image_does_not_wait_for_a_program_that_stays() {
    let (mac, settings) = a_mac(16, 1, RECIPE - 1);
    let (runner, place) = a_place(&settings);
    let ours = order('a', "web");
    runs(&place, &ours).await;
    let (said, say) = listener();
    let images = &runner.tart.images;
    let made = images.run(&Job::Android, say).await;
    assert!(made.is_ok(), "{made:?}, {}", said.lock().unwrap());
    let why = place.ended(&ours.run_id).await.unwrap_err();
    assert!(why.to_string().contains("needs the place"), "{why}");
    place.clean(&ours.run_id).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn what_is_dropped_or_left_over_is_cleaned_away() {
    let (mac, settings) = a_mac(16, 1, RECIPE);
    let (runner, place) = a_place(&settings);
    let slow = order('a', "slow");
    let calls = machine(&mac, &slow).join("home/guest-calls");
    let pulls = || std::fs::read_to_string(&calls).is_ok_and(|c| c.contains("docker pull"));
    tokio::select! {
        done = place.prepare(&slow) => panic!("{done:?}"),
        () = wait_for("the pull", pulls) => {}
    }
    assert_eq!(
        place.leftovers().await.unwrap(),
        std::slice::from_ref(&slow.run_id)
    );
    place.clean(&slow.run_id).await.unwrap();
    assert_eq!((mac.left(), runner.room.free().0), (vec![], 1));
    // One that is told to stop meanwhile.
    let (done, stopped) = tokio::join!(place.prepare(&slow), async {
        wait_for("the pull", pulls).await;
        place.stop(&slow.run_id, SECOND).await
    });
    assert!(matches!(done, Err(Trouble::Gone)), "{done:?}");
    stopped.unwrap();
    place.clean(&slow.run_id).await.unwrap();
    assert_eq!(mac.left(), [""; 0]);

    // This program is killed, and its machine runs on.
    let ours = order('b', "web");
    runs(&place, &ours).await;
    let pid = std::fs::read_to_string(machine(&mac, &ours).join("pid")).unwrap();
    let copy = mac.path("copy");
    let copied = Command::new("cp")
        .arg("-a")
        .arg(machine(&mac, &ours))
        .arg(&copy)
        .status();
    assert!(copied.unwrap().success());
    place.clean(&ours.run_id).await.unwrap();
    assert_ne!(pid, "");
    std::fs::remove_file(copy.join("pid")).unwrap();
    std::fs::rename(copy, machine(&mac, &ours)).unwrap();
    let (_, next) = a_place(&settings);
    assert_eq!(next.leftovers().await.unwrap(), []);
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn an_order_that_does_not_fit_goes_back() {
    let (mac, settings) = a_mac(8, 1, RECIPE);
    let (_, place) = a_place(&settings);
    type Change = fn(&mut Order);
    let changes: [(&str, Change); 7] = [
        ("processors", |o| o.cpus = 3),
        ("processors", |o| o.cpus = 0),
        ("memory", |o| o.memory_mib = 3073),
        ("card", |o| o.card_memory_mib = 1),
        ("image", |o| o.image_mib = 6145),
        ("arm64", |o| {
            o.processor = iogrid_workload_program::Processor::Amd64;
        }),
        ("digest", |o| o.image = "example.org/web:1".into()),
    ];
    for (word, change) in changes {
        let mut order = order('a', "web");
        change(&mut order);
        let why = place.prepare(&order).await.unwrap_err();
        assert!(matches!(why, Trouble::Here(_)), "{why}");
        assert!(why.to_string().contains(word), "{word}: {why}");
        place.clean(&order.run_id).await.unwrap();
    }
    assert_eq!(mac.read("calls"), "");
}

#[tokio::test]
async fn a_mac_offers_nothing_while_it_cannot() {
    let (mac, mut settings) = a_mac(16, 1, RECIPE);
    settings.limits.check = Duration::ZERO;
    let paused = Arc::new(AtomicBool::new(true));
    let why = Arc::clone(&paused);
    let why = move || {
        why.load(Ordering::Relaxed)
            .then(|| "paused by its owner".into())
    };
    let runner = Arc::new(Runner::new(RunnerKind::Tart, &settings).pause_when(why));
    let place = TartPlace::beside(&runner).unwrap();
    assert_eq!(place.offer().await.unwrap_err(), "paused by its owner");
    paused.store(false, Ordering::Relaxed);
    // A program takes no space that a build would miss: 30 GB stay.
    mac.write("free-gb", "50");
    assert_eq!(place.offer().await.unwrap().disk_mib, 20 * 1024);
    mac.write("free-gb", "39");
    assert!(place
        .offer()
        .await
        .unwrap_err()
        .contains("too little space"));
    mac.write("free-gb", "500");
    std::fs::remove_dir_all(mac.path("state/tart/vms").join(MACHINE_IMAGE)).unwrap();
    assert!(place.offer().await.unwrap_err().contains("no image yet"));

    settings.platforms = vec![Platform::Ios];
    let runner = Arc::new(Runner::new(RunnerKind::Tart, &settings));
    let why = TartPlace::beside(&runner).err().unwrap();
    assert!(why.contains("Android phones"), "{why}");
}
