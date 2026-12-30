use std::fs;
use std::io::Write as _;
use std::os::unix::net::UnixListener;
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering::SeqCst};
use std::time::SystemTime;

use iogrid_program_machine::stand_in::StandIn;
use iogrid_program_machine::{frame, read_head, words, Ask, Kind, Say, Tell, HEAD, LEASE};
use serde_json::json;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio::sync::Semaphore;

use super::*;
use crate::fetch::registry::tests::{Image, Shop};
use crate::order::Hidden;

/// The other side of a socket, for a test that is the machine itself.
type Its = tokio::net::UnixStream;

/// A Mac that starts stand-ins of the machine.
struct Stands {
    folder: tempfile::TempDir,
    /// What a machine may have, or why there is none.
    free: Mutex<Result<Size, String>>,
    /// The machines that were started.
    started: Mutex<Vec<Machine>>,
    /// The memory that is taken.
    taken: Arc<AtomicU32>,
    /// Nobody answers on the socket but the test.
    by_hand: AtomicBool,
    off: Arc<AtomicU32>,
}

struct Took(Arc<AtomicU32>, u32);

impl Drop for Took {
    fn drop(&mut self) {
        self.0.fetch_sub(self.1, SeqCst);
    }
}

struct On(Arc<AtomicU32>, Option<Arc<StandIn>>);

impl Drop for On {
    fn drop(&mut self) {
        self.0.fetch_add(1, SeqCst);
    }
}

#[async_trait]
impl Runs for On {
    async fn ended(&mut self) -> String {
        while !self.1.as_ref().is_some_and(|m| m.is_off()) {
            sleep(Duration::from_millis(20)).await;
        }
        "the machine is off".into()
    }
}

#[async_trait]
impl Machines for Stands {
    async fn free(&self) -> Result<Size, String> {
        let taken = self.taken.load(SeqCst);
        self.free.lock().clone().map(|size| Size {
            memory_mib: size.memory_mib - taken,
            ..size
        })
    }
    async fn enter(&self, memory_mib: u32) -> Option<Held> {
        let free = self.free().await.ok()?;
        if free.memory_mib < memory_mib {
            return None;
        }
        self.taken.fetch_add(memory_mib, SeqCst);
        Some(Box::new(Took(Arc::clone(&self.taken), memory_mib)))
    }
    async fn start(&self, run: &RunId, machine: &Machine) -> Result<Box<dyn Runs>, String> {
        self.started.lock().push(machine.clone());
        let its = self.folder.path().join(run.as_str());
        fs::create_dir(&its).unwrap();
        let by_hand = self.by_hand.load(SeqCst);
        let machine = (!by_hand).then(|| {
            let socket = UnixListener::bind(self.socket(run)).unwrap();
            StandIn::listen(socket, its, machine.archive.clone(), LEASE)
        });
        Ok(Box::new(On(Arc::clone(&self.off), machine)))
    }
    async fn delete(&self, run: &RunId) -> Result<(), String> {
        match fs::remove_dir_all(self.folder.path().join(run.as_str())) {
            Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e.to_string()),
            _ => Ok(()),
        }
    }
    fn there(&self) -> Result<Vec<RunId>, String> {
        let all = fs::read_dir(self.folder.path()).unwrap().flatten();
        let names = all.map(|f| f.file_name().into_string().unwrap());
        Ok(names.filter_map(|n| RunId::try_from(n).ok()).collect())
    }
    fn socket(&self, run: &RunId) -> PathBuf {
        self.folder.path().join(run.as_str()).join("control.sock")
    }
}

/// A layer with one file, `hello`.
fn layer(size: usize) -> Vec<u8> {
    let mut tar = tar::Builder::new(Vec::new());
    let mut head = tar::Header::new_gnu();
    let text = [b"hi\n".as_slice(), &vec![b'x'; size]].concat();
    head.set_size(text.len() as u64);
    head.set_mode(0o644);
    head.set_cksum();
    tar.append_data(&mut head, "hello", text.as_slice())
        .unwrap();
    tar.into_inner().unwrap()
}

fn image(program: &str, size: usize) -> Image {
    let words = json!({"Cmd": ["sh", "-c", program], "Env": ["LANG=C"], "WorkingDir": "/w"});
    Image::of(words, layer(size), json!({}))
}

fn order(id: char, image: &Image) -> Order {
    Order {
        run_id: RunId::try_from(id.to_string().repeat(32)).unwrap(),
        program_id: "p".into(),
        copy: 1,
        image: image.name("web"),
        image_mib: 100,
        processor: Processor::of_this_computer().unwrap(),
        cpus: 2,
        memory_mib: 1024,
        card_memory_mib: 0,
        ends_after_secs: 0,
        port: 0,
        ready: String::new(),
        internet: false,
        arguments: Hidden::default(),
        settings: Hidden([("WHO".to_string(), "me".to_string())].into()),
    }
}

struct Test {
    place: Mac,
    stands: Arc<Stands>,
    images: tempfile::TempDir,
    shop: Shop,
}

/// Its registry has these images, and waits this long before it gives a layer out.
fn test(all: Vec<Image>, waits: Duration) -> Test {
    let shop = Shop::new(move |_, path, _| {
        let part = all.iter().find_map(|image| image.part(path));
        let part = part.unwrap().clone();
        if part.starts_with(b"hello") {
            std::thread::sleep(waits);
        }
        (200, vec![], part)
    });
    let stands = Arc::new(Stands {
        folder: tempfile::tempdir().unwrap(),
        free: Mutex::new(Ok(Size {
            cpus: 4,
            memory_mib: 4096,
        })),
        started: Mutex::default(),
        taken: Arc::default(),
        by_hand: AtomicBool::new(false),
        off: Arc::default(),
    });
    let images = tempfile::tempdir().unwrap();
    let mut place = Mac::with(
        Arc::clone(&stands) as Arc<dyn Machines>,
        images.path().join("programs"),
        shop.internet.clone(),
        40,
    )
    .unwrap();
    // What builds need, as he was told, and a program begins with 15 GB more.
    assert_eq!(
        (place.keep_free_mib, place.to_begin_mib),
        (40 * 1024, 55 * 1024)
    );
    // The disk of a test has whatever it has.
    (place.keep_free_mib, place.to_begin_mib) = (0, 0);
    Test {
        place,
        stands,
        images,
        shop,
    }
}

/// The files of the images.
fn stored(test: &Test) -> Vec<String> {
    let all = fs::read_dir(test.images.path().join("programs")).unwrap();
    let mut all: Vec<_> = all
        .map(|f| f.unwrap().file_name().into_string().unwrap())
        .collect();
    all.sort();
    all
}

fn log_of(log: &Log) -> String {
    String::from_utf8_lossy(&log.bytes).into_owned()
}

#[tokio::test]
async fn a_program_runs_in_a_machine_of_its_own_and_nothing_is_left() {
    let image = image("cat ../hello | head -1; echo $WHO $LANG; exit 7", 10);
    let test = test(vec![image.clone()], Duration::ZERO);
    let order = order('a', &image);
    let run = &order.run_id;
    test.place.prepare(&order).await.unwrap();
    let machine = 1024 + 192 + 64;
    assert_eq!(test.stands.taken.load(SeqCst), machine);
    assert!(test.stands.started.lock().is_empty());
    test.place.start(&order).await.unwrap();
    assert_eq!(
        test.place.ended(run).await.unwrap(),
        Exit {
            code: 7,
            memory: false
        }
    );
    let log = test.place.log(run, 0).await.unwrap();
    assert_eq!(log_of(&log), "hi\nme C\n");
    assert_eq!(
        log_of(&test.place.log(run, log.next - 5).await.unwrap()),
        "me C\n"
    );
    assert!(matches!(
        test.place.connect(run, 80).await,
        Err(Trouble::Gone)
    ));
    // Off before anybody hears of the end, and its place is its own until it is cleaned.
    assert_eq!(test.stands.off.load(SeqCst), 1);
    assert_eq!(test.stands.taken.load(SeqCst), machine);

    {
        let started = test.stands.started.lock();
        let size = Size {
            cpus: 2,
            memory_mib: machine,
        };
        assert_eq!((started.len(), started[0].size), (1, size));
        // What was ordered for the image and the program, without the packed image.
        assert_eq!(started[0].data_mib, 100 * 3 + 2048 - 1);
    }
    assert_eq!(
        test.place.leftovers().await.unwrap(),
        std::slice::from_ref(run)
    );
    test.place.clean(run).await.unwrap();
    assert_eq!(test.stands.taken.load(SeqCst), 0);
    assert!(test.place.leftovers().await.unwrap().is_empty());
    assert!(matches!(test.place.ended(run).await, Err(Trouble::Gone)));
    // Again, and of one that nobody knows.
    test.place.clean(run).await.unwrap();
    test.place.stop(run, Duration::ZERO).await.unwrap();

    // The image stays for the next run, and nothing of the order is in it.
    assert_eq!(stored(&test).len(), 2);
    for file in stored(&test) {
        let file = test.images.path().join("programs").join(file);
        let text = fs::read(&file).unwrap();
        assert!(!String::from_utf8_lossy(&text).contains("\"me\""));
    }
    let asked = test.shop.asked.lock().len();
    let next = self::order('b', &image);
    test.place.prepare(&next).await.unwrap();
    assert_eq!(test.shop.asked.lock().len(), asked);
}

#[tokio::test]
async fn a_program_is_asked_to_end_and_then_it_is_ended() {
    let image = image("trap '' TERM; echo on; while :; do sleep 1; done", 10);
    let test = test(vec![image.clone()], Duration::ZERO);
    let order = order('a', &image);
    let run = &order.run_id;
    test.place.prepare(&order).await.unwrap();
    test.place.start(&order).await.unwrap();
    while test.place.log(run, 0).await.unwrap().next == 0 {
        sleep(Duration::from_millis(20)).await;
    }
    let since = std::time::Instant::now();
    let grace = Duration::from_millis(500);
    test.place.stop(run, grace).await.unwrap();
    assert!(since.elapsed() >= grace && since.elapsed() < Duration::from_secs(3));
    assert_eq!(test.place.ended(run).await.unwrap().code, 137);
}

#[tokio::test]
async fn a_machine_that_cannot_begin_says_why() {
    let image = image("true", 10);
    let mut order = order('a', &image);
    let test = test(vec![image], Duration::ZERO);
    order.arguments = Hidden(vec!["/none".into()]);
    test.place.prepare(&order).await.unwrap();
    let why = test.place.start(&order).await.unwrap_err();
    assert!(matches!(why, Trouble::Start(_)), "{why:?}");
    test.place.clean(&order.run_id).await.unwrap();
    order.settings = Hidden([("LONG".to_string(), "\u{1}".repeat(200_000))].into());
    test.place.prepare(&order).await.unwrap();
    let why = test.place.start(&order).await.unwrap_err();
    assert!(matches!(why, Trouble::Start(_)), "{why:?}");
    test.place.clean(&order.run_id).await.unwrap();

    order.internet = true;
    let why = test.place.prepare(&order).await.unwrap_err();
    assert!(matches!(why, Trouble::Here(_)), "{why:?}");
    order.internet = false;
    order.image = "../../etc/passwd".into();
    let why = test.place.prepare(&order).await.unwrap_err();
    assert!(matches!(why, Trouble::Image(_)), "{why:?}");
}

/// Each side can end first, and both hear of it.
#[tokio::test]
async fn a_request_goes_in_and_its_answer_comes_out() {
    let image = image("while :; do sleep 1; done", 10);
    let test = test(vec![image.clone()], Duration::ZERO);
    let order = order('a', &image);
    let run = &order.run_id;
    test.place.prepare(&order).await.unwrap();
    test.place.start(&order).await.unwrap();
    let program = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = program.local_addr().unwrap().port();

    // More than any buffer between them, in both directions.
    let much: Vec<u8> = (0..700_000u32).flat_map(u32::to_le_bytes).collect();
    let its = async {
        let (mut its, _) = program.accept().await.unwrap();
        let mut asked = Vec::new();
        its.read_to_end(&mut asked).await.unwrap();
        its.write_all(&asked).await.unwrap();
        asked.len()
    };
    let ours = async {
        let way = test.place.connect(run, port).await.unwrap();
        let (mut from, mut to) = tokio::io::split(way);
        to.write_all(&much).await.unwrap();
        to.shutdown().await.unwrap();
        let mut answer = Vec::new();
        from.read_to_end(&mut answer).await.unwrap();
        answer
    };
    let (asked, answer) = tokio::join!(its, ours);
    assert_eq!(asked, much.len());
    assert!(answer == much);

    // Whoever asks goes in the middle: the program hears that.
    let its = async {
        let (mut its, _) = program.accept().await.unwrap();
        let mut asked = Vec::new();
        let read = its.read_to_end(&mut asked);
        let done = timeout(Duration::from_secs(5), read).await;
        assert!(done.is_ok(), "nobody told the program");
        its
    };
    let ours = async {
        let mut way = test.place.connect(run, port).await.unwrap();
        way.write_all(b"half of a").await.unwrap();
    };
    tokio::join!(its, ours);

    // Nobody listens there.
    drop(program);
    let why = test.place.connect(run, port).await.err();
    assert!(matches!(why, Some(Trouble::Start(_))));
    test.place.clean(run).await.unwrap();
    let why = test.place.connect(run, port).await.err();
    assert!(matches!(why, Some(Trouble::Gone)));
}

/// What passes a way on to the machine may keep it open. So a frame says that nobody is there any more.
#[tokio::test]
async fn a_way_in_that_is_left_says_so() {
    let folder = tempfile::tempdir().unwrap();
    let socket = folder.path().join("s");
    let machine = tokio::net::UnixListener::bind(&socket).unwrap();
    let its = async {
        let (mut its, _) = machine.accept().await.unwrap();
        its.write_all(&words(&Say::Hello).unwrap()).await.unwrap();
        let (_, asks) = hears(&mut its).await;
        assert!(matches!(
            serde_json::from_slice(&asks),
            Ok(Ask::Connect(80))
        ));
        its.write_all(&words(&Say::Open).unwrap()).await.unwrap();
        loop {
            match hears(&mut its).await.0 {
                Kind::Data => {}
                last => return last,
            }
        }
    };
    let ways = Arc::new(Semaphore::new(1));
    let ours = async {
        let turn = Arc::clone(&ways).try_acquire_owned().unwrap();
        let mut way = super::talk::connect(&socket, 80, turn).await.unwrap();
        way.write_all(b"half of a").await.unwrap();
    };
    let (last, ()) = tokio::join!(its, ours);
    assert_eq!(last, Kind::Bye);
}

/// The machine opens a way to a port and reads nothing of it.
async fn deaf(machine: &tokio::net::UnixListener) -> Its {
    let (mut its, _) = machine.accept().await.unwrap();
    its.write_all(&words(&Say::Hello).unwrap()).await.unwrap();
    hears(&mut its).await;
    its.write_all(&words(&Say::Open).unwrap()).await.unwrap();
    its
}

/// A visitor who has left keeps nothing open here, and until then he counts.
#[tokio::test]
async fn a_way_that_the_program_does_not_read_ends_when_it_is_left() {
    let test = test(vec![image("true", 10)], Duration::ZERO);
    let (order, _its) = by_hand(&test).await;
    let socket = test.stands.socket(&order.run_id);
    fs::remove_file(&socket).unwrap();
    let machine = tokio::net::UnixListener::bind(&socket).unwrap();
    let mut its = Vec::new();
    let mut ways = Vec::new();
    for _ in 0..super::talk::WAYS {
        let way = test.place.connect(&order.run_id, 80);
        let (one, way) = tokio::join!(deaf(&machine), way);
        its.push(one);
        ways.push(way.unwrap());
    }
    // One of them sends more than anything on the way holds, and goes in the middle.
    let much = vec![b'x'; 8 << 20];
    let mut way = ways.pop().unwrap();
    let all = timeout(Duration::from_millis(500), way.write_all(&much)).await;
    assert!(all.is_err(), "it was not blocked");
    let next = async {
        let since = std::time::Instant::now();
        let (one, way) = tokio::join!(deaf(&machine), test.place.connect(&order.run_id, 80));
        (one, way.unwrap(), since.elapsed())
    };
    let left = async {
        sleep(Duration::from_secs(1)).await;
        drop(way);
    };
    let ((_one, _way, waited), ()) =
        timeout(Duration::from_secs(9), async { tokio::join!(next, left) })
            .await
            .expect("what he has left is still open");
    assert!(waited >= Duration::from_secs(1), "nobody counts them");
    let mut its = its.pop().unwrap();
    let mut rest = Vec::new();
    let ends = timeout(Duration::from_secs(1), its.read_to_end(&mut rest)).await;
    assert!(ends.is_ok() && !rest.is_empty());
}

/// Says the same again and again, as fast as it can.
fn floods(its: Its, piece: Vec<u8>) -> std::thread::JoinHandle<()> {
    let mut its = its.into_std().unwrap();
    its.set_nonblocking(false).unwrap();
    std::thread::spawn(move || {
        let many = piece.repeat((1 << 16) / piece.len() + 1);
        while its.write_all(&many).is_ok() {}
    })
}

/// A program that has taken its machine over could do that, and never say that it has ended.
#[tokio::test(flavor = "multi_thread")]
async fn a_machine_that_never_stops_talking_is_stopped() {
    for piece in [&b""[..], b"x", &[b'x'; 60_000]] {
        let test = test(vec![image("true", 10)], Duration::ZERO);
        let (order, its) = by_hand(&test).await;
        let flood = floods(its, frame(Kind::Data, piece));
        sleep(Duration::from_millis(500)).await;
        let stop = test.place.stop(&order.run_id, Duration::ZERO);
        let stopped = timeout(Duration::from_secs(20), stop).await;
        assert!(stopped.is_ok(), "nobody can stop it");
        // It was heard that it does not end, and not only given up.
        let ended = timeout(Duration::ZERO, test.place.ended(&order.run_id)).await;
        assert!(matches!(ended, Ok(Err(Trouble::Here(_)))), "{ended:?}");
        assert_eq!(test.stands.off.load(SeqCst), 1);
        test.place.clean(&order.run_id).await.unwrap();
        flood.join().unwrap();
    }
}

/// No broken kernel is needed for that: each byte is a frame of its own.
#[tokio::test(flavor = "multi_thread")]
async fn a_program_that_writes_byte_after_byte_is_stopped() {
    let one = "dd if=/dev/zero bs=1 2>/dev/null &".repeat(4);
    let image = image(&format!("{one} wait"), 10);
    let test = test(vec![image.clone()], Duration::ZERO);
    let order = order('a', &image);
    test.place.prepare(&order).await.unwrap();
    test.place.start(&order).await.unwrap();
    sleep(Duration::from_secs(1)).await;
    let stop = test.place.stop(&order.run_id, Duration::from_millis(500));
    let stopped = timeout(Duration::from_secs(20), stop).await;
    assert!(stopped.is_ok(), "nobody can stop it");
    test.place.clean(&order.run_id).await.unwrap();
}

async fn hears(its: &mut Its) -> (Kind, Vec<u8>) {
    let mut head = [0; HEAD];
    its.read_exact(&mut head).await.unwrap();
    let (kind, length) = read_head(head, 1 << 20).unwrap();
    let mut bytes = vec![0; length];
    its.read_exact(&mut bytes).await.unwrap();
    (kind, bytes)
}

/// A run that has begun, and whose machine is the test.
async fn by_hand(test: &Test) -> (Order, Its) {
    let image = image("true", 10);
    let order = order('a', &image);
    test.stands.by_hand.store(true, SeqCst);
    test.place.prepare(&order).await.unwrap();
    let machine = async {
        let socket = test.stands.socket(&order.run_id);
        while !socket.parent().unwrap().exists() {
            sleep(Duration::from_millis(5)).await;
        }
        let its = tokio::net::UnixListener::bind(&socket).unwrap();
        let (mut its, _) = its.accept().await.unwrap();
        its.write_all(&words(&Say::Hello).unwrap()).await.unwrap();
        let (kind, bytes) = hears(&mut its).await;
        assert!(kind == Kind::Words && matches!(serde_json::from_slice(&bytes), Ok(Ask::Start(_))));
        its.write_all(&words(&Say::Runs).unwrap()).await.unwrap();
        its
    };
    let (started, its) = tokio::join!(test.place.start(&order), machine);
    started.unwrap();
    (order, its)
}

/// What a machine says that a program has taken over.
#[tokio::test]
async fn a_machine_that_keeps_to_no_form_is_ended() {
    let said = [
        // Longer than any frame.
        vec![b'd', 0xff, 0xff, 0xff, 0xff],
        vec![b'?', 0, 0, 0, 0],
        words(&Say::Runs).unwrap(),
        words(&Say::Ended {
            code: 256,
            memory: false,
        })
        .unwrap(),
        frame(Kind::Words, b"{\"ended\": \"a word of the customer\"}"),
        frame(Kind::End, b""),
    ];
    for said in said {
        let test = test(vec![image("true", 10)], Duration::ZERO);
        let (order, mut its) = by_hand(&test).await;
        its.write_all(&said).await.unwrap();
        let ended = timeout(Duration::from_secs(5), test.place.ended(&order.run_id));
        match ended.await.unwrap() {
            Err(Trouble::Here(why)) => assert!(!why.contains("customer"), "{why}"),
            other => panic!("{said:?}: {other:?}"),
        }
        assert_eq!(test.stands.off.load(SeqCst), 1);
    }
}

#[tokio::test]
async fn the_machine_hears_that_iogridd_is_there_and_goes_when_it_does_not_answer() {
    let test = test(vec![image("true", 10)], Duration::ZERO);
    let (order, mut its) = by_hand(&test).await;
    let here = |heard: (Kind, Vec<u8>)| {
        assert_eq!(
            serde_json::from_slice::<Tell>(&heard.1).unwrap(),
            Tell::Here
        );
    };
    here(hears(&mut its).await);
    tokio::time::pause();
    let since = tokio::time::Instant::now();
    for _ in 0..20 {
        here(hears(&mut its).await);
    }
    assert!((199..=201).contains(&since.elapsed().as_secs()));

    // It is asked to end the program, and says nothing any more.
    let (stop, tell) = tokio::join!(
        test.place.stop(&order.run_id, Duration::from_secs(5)),
        hears(&mut its)
    );
    stop.unwrap();
    let tell = serde_json::from_slice::<Tell>(&tell.1).unwrap();
    assert_eq!(tell, Tell::Stop(5000));
    assert!(since.elapsed().as_secs() < 215);
    let ended = test.place.ended(&order.run_id).await;
    assert!(matches!(ended, Err(Trouble::Here(_))));
    assert_eq!(test.stands.off.load(SeqCst), 1);
}

#[tokio::test]
async fn a_disk_that_somebody_else_fills_ends_the_program() {
    let mut test = test(vec![image("true", 10)], Duration::ZERO);
    let (order, _its) = by_hand(&test).await;
    let old = test.place.images.folder().join("0ld.tar");
    // First goes what no program needs, and only then the program.
    for (keep, is_full) in [(0, false), (u32::MAX, true)] {
        fs::write(&old, "x").unwrap();
        test.place.keep_free_mib = keep;
        assert_eq!(test.place.is_full()(), is_full);
        assert_eq!(old.exists(), !is_full);
        assert!(test.place.images.about(&order.image).unwrap().is_some());
    }
    test.place.clean(&order.run_id).await.unwrap();
    let why = test.place.prepare(&order).await.unwrap_err();
    assert!(why.to_string().contains("space"), "{why}");
    test.place.clean(&order.run_id).await.unwrap();
    // Without any program the space is the owner's as well.
    test.place.tidy().await;
    assert_eq!(stored(&test), [""; 0]);
}

#[tokio::test]
async fn an_image_goes_a_day_after_its_last_run() {
    let images = [image("one", 10), image("two", 20)];
    let test = test(images.to_vec(), Duration::ZERO);
    let [first, second] = [('a', 0), ('b', 1)].map(|(id, at)| order(id, &images[at]));
    let day = Duration::from_secs(24 * 3600);
    let used = |order: &Order, ago: Duration| {
        let archive = test.place.images.archive(&order.image).unwrap();
        let archive = fs::File::options().append(true).open(archive).unwrap();
        archive.set_modified(SystemTime::now() - ago).unwrap();
    };
    for order in [&first, &second] {
        test.place.prepare(order).await.unwrap();
        // It runs for longer than that.
        used(order, 3 * day);
    }
    test.place.tidy().await;
    assert_eq!(stored(&test).len(), 4);
    for order in [&first, &second] {
        test.place.clean(&order.run_id).await.unwrap();
    }
    used(&second, day - Duration::from_secs(60));
    test.place.tidy().await;
    assert_eq!(stored(&test).len(), 4);
    used(&second, day);
    test.place.tidy().await;
    assert_eq!(stored(&test).len(), 2);
    assert!(test.place.images.about(&first.image).unwrap().is_some());
}

/// Without the text beside it an archive is of no use, and nobody would ever ask for it.
#[tokio::test]
async fn an_image_that_is_not_whole_goes_at_once() {
    let image = image("true", 10);
    let test = test(vec![image.clone()], Duration::ZERO);
    let order = order('a', &image);
    let text = format!("{}.text", order.run_id);
    fs::create_dir(test.place.images.folder().join(&text)).unwrap();
    let why = test.place.prepare(&order).await.unwrap_err();
    assert!(matches!(why, Trouble::Here(_)), "{why:?}");
    assert_eq!(stored(&test), [text]);
}

/// The place of a late one is on offer, and only when it is still free does the program get it back.
#[tokio::test]
async fn an_image_that_is_late_gives_its_place_back() {
    for is_taken in [false, true] {
        let image = image("true", 10);
        let mut test = test(vec![image.clone()], Duration::ZERO);
        test.place.patience = Duration::from_millis(500);
        let order = order('a', &image);
        let coming = test
            .place
            .coming(test.place.images.archive(&order.image).unwrap());
        // Another run fetches the same image.
        let one = coming.one.lock().await;
        let others = async {
            while test.stands.taken.load(SeqCst) == 0 {
                sleep(Duration::from_millis(5)).await;
            }
            while test.stands.taken.load(SeqCst) > 0 {
                sleep(Duration::from_millis(5)).await;
            }
            let offer = test.place.offer().await.unwrap();
            assert_eq!(offer.memory_mib, of_program_mib(4096));
            if is_taken {
                *test.stands.free.lock() = Err("A build runs here.".into());
                assert_eq!(test.place.offer().await.unwrap_err(), "A build runs here.");
            }
            drop(one);
        };
        let (done, ()) = tokio::join!(test.place.prepare(&order), others);
        assert_eq!(done.is_err(), is_taken);
        assert_eq!(test.stands.taken.load(SeqCst) == 0, is_taken);
    }
}

#[tokio::test]
async fn images_go_for_new_ones_and_never_from_under_a_program() {
    let large = Image::of(json!({}), layer(1), json!({"size": 2u64 << 30}));
    let images = [
        image("one", 10),
        image("two", 20),
        image("three", 30),
        large,
    ];
    let test = test(images.to_vec(), Duration::ZERO);
    let [first, second, third] = ['a', 'b', 'c'].map(|id| {
        let at = usize::from(id as u8 - b'a');
        order(id, &images[at])
    });
    test.place.prepare(&first).await.unwrap();
    test.place.prepare(&second).await.unwrap();
    test.place.clean(&second.run_id).await.unwrap();
    assert_eq!(stored(&test).len(), 4);
    // Both are needed, or only the first one.
    let used =
        |orders: &[&Order]| -> Vec<String> { orders.iter().map(|o| o.image.clone()).collect() };
    let forget = |orders: &[&Order]| {
        let images = &test.place.images;
        images.forget_one(&used(orders), Duration::ZERO).unwrap()
    };
    assert!(!forget(&[&first, &second]));
    assert!(forget(&[&first]));
    assert!(test.place.images.about(&first.image).unwrap().is_some());
    assert!(test.place.images.about(&second.image).unwrap().is_none());
    test.place.prepare(&third).await.unwrap();
    test.place.images.is_used(&first.image).unwrap();
    assert!(forget(&[]));
    assert!(test.place.images.about(&first.image).unwrap().is_some());

    // More than its size may be: nothing of it stays.
    let large = order('d', &images[3]);
    let why = test.place.prepare(&large).await.unwrap_err();
    assert!(matches!(why, Trouble::Image(_)), "{why:?}");
    // What was begun before a restart goes, and what is whole stays.
    let folder = test.images.path().join("programs");
    for name in ["x.part", "x.text", "y.tar"] {
        fs::write(folder.join(name), "z").unwrap();
    }
    let before = stored(&test).len();
    Images::of(folder).unwrap();
    assert_eq!(stored(&test).len(), before - 3);
}

#[tokio::test]
async fn what_is_offered_is_what_a_machine_can_have() {
    let image = image("true", 10);
    let test = test(vec![image.clone()], Duration::ZERO);
    let offer = test.place.offer().await.unwrap();
    assert_eq!((offer.cpus, offer.memory_mib), (4, 3674));
    assert!(!offer.internet && offer.card_memory_mib == 0 && offer.ai.is_empty());
    for memory in 512..20_000 {
        let program = of_program_mib(memory);
        assert!(of_machine_mib(program) <= memory && of_machine_mib(program + 1) > memory);
    }
    *test.stands.free.lock() = Ok(Size {
        cpus: 4,
        memory_mib: 700,
    });
    assert!(test.place.offer().await.unwrap_err().contains("memory"));
    *test.stands.free.lock() = Err("A build runs here.".into());
    assert_eq!(test.place.offer().await.unwrap_err(), "A build runs here.");
    // Beside a program it says what is left.
    *test.stands.free.lock() = Ok(Size {
        cpus: 4,
        memory_mib: 1400,
    });
    let order = order('a', &image);
    test.place.prepare(&order).await.unwrap();
    let beside = test.place.offer().await.unwrap();
    assert_eq!(beside.memory_mib, 0);
    assert_eq!(offer.disk_mib, SPACE_MIB);
    assert_eq!(beside.disk_mib, SPACE_MIB - needs_mib(&order));
}
