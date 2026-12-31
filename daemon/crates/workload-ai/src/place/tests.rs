use std::convert::Infallible;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering::SeqCst};

use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::service::service_fn;
use hyper::{Request, Response, StatusCode};
use hyper_util::rt::TokioIo;
use iogrid_workload_program::place::{is_ready, request};
use iogrid_workload_program::Body;
use serde_json::{json, Value};
use tokio::net::UnixListener;
use tokio::sync::Semaphore;
use tokio::task::JoinSet;

use super::*;

const LONG: Duration = Duration::from_secs(20);

/// Takes the place of all programs: it answers with what it was asked, when `gate` lets it.
struct Engine {
    folder: tempfile::TempDir,
    has: Mutex<Vec<&'static str>>,
    gate: Semaphore,
    now: AtomicUsize,
    most: AtomicUsize,
    /// Calls that nobody waited for any more.
    left: AtomicUsize,
    asked: Mutex<Vec<String>>,
    /// How it says no to the next calls, or another answer than the usual one.
    says: Mutex<Option<(StatusCode, String)>>,
    how: Mutex<How>,
    /// So many marks stand.
    marks: Arc<AtomicUsize>,
    /// It takes its time to end: somebody has to say when.
    ends_late: AtomicBool,
    told_to_end: AtomicUsize,
    /// What it says before it breaks.
    last_word: Mutex<Option<&'static str>>,
    /// It does not get ready.
    loads: AtomicBool,
    /// It does not begin at all.
    cannot_begin: AtomicBool,
}

struct Marked(Arc<AtomicUsize>);

impl Drop for Marked {
    fn drop(&mut self) {
        self.0.fetch_sub(1, SeqCst);
    }
}

impl Engine {
    fn new() -> Arc<Self> {
        Arc::new(Self {
            folder: tempfile::tempdir().unwrap(),
            has: Mutex::new(MODELS.iter().map(|m| m.name).collect()),
            gate: Semaphore::new(0),
            now: AtomicUsize::new(0),
            most: AtomicUsize::new(0),
            left: AtomicUsize::new(0),
            asked: Mutex::default(),
            says: Mutex::default(),
            how: Mutex::default(),
            marks: Arc::default(),
            ends_late: AtomicBool::new(false),
            told_to_end: AtomicUsize::new(0),
            last_word: Mutex::default(),
            loads: AtomicBool::new(false),
            cannot_begin: AtomicBool::new(false),
        })
    }

    async fn call(&self, path: &str, body: Bytes) -> Response<Full<Bytes>> {
        struct Left<'a>(&'a Engine, bool);
        impl Drop for Left<'_> {
            fn drop(&mut self) {
                self.0.now.fetch_sub(1, SeqCst);
                self.0.left.fetch_add(usize::from(self.1), SeqCst);
            }
        }
        let words = String::from_utf8_lossy(&body).into_owned();
        self.asked.lock().push(words.clone());
        let now = self.now.fetch_add(1, SeqCst) + 1;
        self.most.fetch_max(now, SeqCst);
        let mut left = Left(self, true);
        self.gate.acquire().await.unwrap().forget();
        left.1 = false;
        if let Some((status, words)) = self.says.lock().clone() {
            let mut answer = Response::new(Full::from(words));
            *answer.status_mut() = status;
            return answer;
        }
        let said = match path {
            "/v1/audio/transcriptions" => {
                json!({"duration": 20.5, "text": "the lamp is lit", "asked": words})
            }
            "/v1/chat/completions" => json!({"usage": {"completion_tokens": 64}}),
            _ => json!({"asked": words}),
        };
        Response::new(Full::from(said.to_string()))
    }
}

/// It ends with this code, or for memory with [`MEMORY`].
struct Pretended(JoinSet<()>, watch::Sender<Option<i32>>, Arc<Engine>);
const MEMORY: i32 = -1;

#[async_trait]
impl Program for Pretended {
    fn end(&mut self) {
        self.2.told_to_end.fetch_add(1, SeqCst);
        if self.2.ends_late.load(SeqCst) {
            return;
        }
        self.0.abort_all();
        self.1.send_if_modified(|e| e.replace(143).is_none());
    }
    async fn ended(&mut self) -> Exit {
        let mut over = self.1.subscribe();
        let code = over.wait_for(Option::is_some).await.unwrap().unwrap();
        Exit {
            code,
            memory: code == MEMORY,
        }
    }
}

/// How each program ends, in the order in which they began.
type Exits = Arc<Mutex<Vec<watch::Sender<Option<i32>>>>>;

struct Hosts(Arc<Engine>, Exits);

impl Host for Hosts {
    fn has(&self, model: &Model) -> bool {
        self.0.has.lock().contains(&model.name)
    }
    fn how(&self, model: &Model) -> How {
        How {
            neural: model.neural.is_some(),
            ..*self.0.how.lock()
        }
    }
    fn risk(&self, _: &Model, _: &str) -> Result<Risk, String> {
        self.0.marks.fetch_add(1, SeqCst);
        Ok(Box::new(Marked(Arc::clone(&self.0.marks))))
    }
    fn begin(
        &self,
        _: &'static Model,
        _: How,
        run: &str,
        words: Words,
    ) -> Result<Box<dyn Program>, String> {
        if self.0.cannot_begin.load(SeqCst) {
            return Err("no such device".into());
        }
        let socket = UnixListener::bind(self.scratch(run).join(SOCKET)).unwrap();
        words("ready");
        if let Some(last) = *self.0.last_word.lock() {
            words(last);
        }
        let engine = Arc::clone(&self.0);
        let mut all = JoinSet::new();
        all.spawn(async move {
            let mut ways = JoinSet::new();
            loop {
                let (way, _) = socket.accept().await.unwrap();
                let engine = Arc::clone(&engine);
                ways.spawn(async move {
                    let answer = service_fn(move |r: Request<hyper::body::Incoming>| {
                        let engine = Arc::clone(&engine);
                        async move {
                            assert!(!r.headers().contains_key("iogrid-for"));
                            let path = r.uri().path().to_string();
                            if path == READY {
                                let mut answer = Response::new(Full::from("ok"));
                                if engine.loads.load(SeqCst) {
                                    *answer.status_mut() = StatusCode::SERVICE_UNAVAILABLE;
                                }
                                return Ok::<_, Infallible>(answer);
                            }
                            let body = r.into_body().collect().await.unwrap().to_bytes();
                            Ok(engine.call(&path, body).await)
                        }
                    });
                    let _ = hyper::server::conn::http1::Builder::new()
                        .serve_connection(TokioIo::new(way), answer)
                        .await;
                });
            }
        });
        let exit = watch::Sender::new(None);
        self.1.lock().push(exit.clone());
        Ok(Box::new(Pretended(all, exit, Arc::clone(&self.0))))
    }
    fn scratch(&self, run: &str) -> PathBuf {
        self.0.folder.path().join(run)
    }
}

/// A Mac with builds: one thing at a time has it.
#[derive(Default)]
struct Shared2 {
    taken: Arc<AtomicBool>,
    waits: Arc<watch::Sender<bool>>,
}

struct Has(Arc<AtomicBool>, Arc<watch::Sender<bool>>);

#[async_trait]
impl Stay for Has {
    async fn leaves(&self) {
        let _ = self.1.subscribe().wait_for(|w| *w).await;
    }
}

impl Drop for Has {
    fn drop(&mut self) {
        self.0.store(false, SeqCst);
    }
}

impl Mac for Shared2 {
    fn enter(&self) -> Option<Arc<dyn Stay>> {
        let had = self.taken.swap(true, SeqCst);
        (!had).then(|| Arc::new(Has(Arc::clone(&self.taken), Arc::clone(&self.waits))) as _)
    }
    fn is_free(&self) -> bool {
        !self.taken.load(SeqCst)
    }
}

fn order(model: &str, run: u8) -> Order {
    let order = json!({
        "run_id": format!("{run:032x}"), "program_id": "p", "copy": 1, "image": format!("iogrid.org/ai/{model}"),
        "processor": "arm64", "cpus": 1, "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0,
        "port": 8080, "ready": "/health",
    });
    serde_json::from_value(order).unwrap()
}

struct Set {
    engine: Arc<Engine>,
    place: Arc<AiPlace>,
    taken: Arc<AtomicBool>,
    waits: Arc<watch::Sender<bool>>,
    exits: Exits,
}

fn set(room_mib: u32) -> Set {
    set_with(room_mib, Together::default())
}

fn set_with(room_mib: u32, together: Together) -> Set {
    let engine = Engine::new();
    let mac = Shared2::default();
    let (taken, waits) = (Arc::clone(&mac.taken), Arc::clone(&mac.waits));
    let exits = Exits::default();
    let host = Hosts(Arc::clone(&engine), Arc::clone(&exits));
    let mut place = AiPlace::new(Arc::new(host), Arc::new(mac), room_mib);
    place.together = Arc::new(together);
    Set {
        engine,
        place: Arc::new(place),
        taken,
        waits,
        exits,
    }
}

impl Set {
    async fn begin(&self, model: &str, run: u8) -> Order {
        let order = order(model, run);
        self.place.prepare(&order).await.unwrap();
        self.place.start(&order).await.unwrap();
        while !is_ready(&*self.place, &order).await.unwrap() {
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        order
    }

    /// A call on its way.
    fn call(&self, order: &Order, words: &str) -> tokio::task::JoinHandle<(StatusCode, Value)> {
        self.call_of("a", order, words)
    }

    /// The same, of this customer.
    fn call_of(
        &self,
        whose: &'static str,
        order: &Order,
        words: &str,
    ) -> tokio::task::JoinHandle<(StatusCode, Value)> {
        let (place, run) = (Arc::clone(&self.place), order.run_id.clone());
        let path = list::of_image(&order.image).unwrap().kind.path();
        let words = words.to_string();
        tokio::spawn(async move { read(whole_of(whose, &place, &run, path, words).await).await })
    }

    /// So many programs were begun.
    fn begun(&self) -> usize {
        self.exits.lock().len()
    }

    async fn until(&self, asked: usize) {
        tokio::time::timeout(LONG, async {
            while self.engine.asked.lock().len() < asked {
                tokio::time::sleep(Duration::from_millis(2)).await;
            }
        })
        .await
        .unwrap();
    }

    fn marks(&self) -> usize {
        self.engine.marks.load(SeqCst)
    }
}

async fn passes(time: Duration) {
    tokio::time::pause();
    tokio::time::advance(time).await;
    tokio::time::resume();
}

/// Looks again and again until it is so.
async fn becomes(what: &str, so: impl Fn() -> bool) {
    let looks = async {
        while !so() {
            tokio::time::sleep(Duration::from_millis(2)).await;
        }
    };
    let done = tokio::time::timeout(LONG, looks).await;
    done.unwrap_or_else(|_| panic!("never: {what}"));
}

async fn ask(place: &AiPlace, run: &RunId, path: &str, words: String) -> (StatusCode, Value) {
    read(whole(place, run, path, words).await).await
}

async fn read(answer: Response<Body>) -> (StatusCode, Value) {
    let status = answer.status();
    let body = answer.into_body().collect().await.unwrap().to_bytes();
    (status, serde_json::from_slice(&body).unwrap_or_default())
}

async fn whole(place: &AiPlace, run: &RunId, path: &str, words: String) -> Response<Body> {
    whole_of("a", place, run, path, words).await
}

async fn whole_of(
    whose: &str,
    place: &AiPlace,
    run: &RunId,
    path: &str,
    words: String,
) -> Response<Body> {
    let body: Body = Full::from(words).map_err(|e| match e {}).boxed();
    let r = Request::post(path).header("host", "x");
    let r = r.header("iogrid-for", whose).body(body).unwrap();
    request(place, run, PORT, r).await.unwrap()
}

/// What is left of a customer's words in the memory of a program never meets the next customer: all of it ends
/// before. The same customer does not wait for that.
#[tokio::test]
async fn another_customer_gets_a_fresh_program() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    let left = set.place.host.scratch(sound.run_id.as_str()).join("left");
    std::fs::write(&left, "words").unwrap();
    set.engine.gate.add_permits(4);
    for _ in 0..2 {
        let (status, _) = set.call_of("a", &sound, "of a").await.unwrap();
        assert_eq!((status, set.begun()), (StatusCode::OK, 1));
    }
    let other = set.call_of("b", &sound, "of b");
    tokio::time::sleep(Duration::from_millis(100)).await;
    assert_eq!(set.engine.asked.lock().len(), 2, "a may come back");
    assert!(left.exists() && set.engine.told_to_end.load(SeqCst) == 0);
    set.engine.loads.store(true, SeqCst);
    passes(Duration::from_secs(10)).await;
    becomes("a fresh one", || set.begun() == 2).await;
    assert!(!left.exists() && set.engine.told_to_end.load(SeqCst) == 1);
    becomes("a mark while it loads", || set.marks() == 1).await;
    assert_eq!(set.engine.asked.lock().len(), 2, "it is not ready yet");
    // For the service the run goes on.
    assert!(is_ready(&*set.place, &sound).await.unwrap());
    set.engine.loads.store(false, SeqCst);
    assert_eq!(other.await.unwrap().0, StatusCode::OK);
    assert_eq!(*set.engine.asked.lock(), ["of a", "of a", "of b"]);
    becomes("no mark after it", || set.marks() == 0).await;
    // How often a fresh one has begun stands in no log.
    let log = set.place.log(&sound.run_id, 0).await.unwrap();
    assert_eq!(&log.bytes[..], b"ready\n");
    // And when nobody comes any more nothing stays of the last one either.
    passes(Duration::from_secs(60)).await;
    becomes("a fresh one for nobody", || set.begun() == 3).await;
}

/// The place would lose the first one, and its program would go on outside the count and the pause.
#[tokio::test]
async fn a_run_that_is_here_does_not_come_a_second_time() {
    let set = set(8000);
    let first = set.begin("whisper-small.en", 1).await;
    let left = set.place.host.scratch(first.run_id.as_str()).join("left");
    std::fs::write(&left, "words").unwrap();
    for model in ["whisper-small.en", "zonos3-mini"] {
        let again = set.place.prepare(&order(model, 1)).await;
        assert!(matches!(again, Err(Trouble::Here(why)) if why == "this run is here already"));
    }
    set.engine.gate.add_permits(1);
    let (status, _) = set.call(&first, "goes on").await.unwrap();
    assert_eq!((status, set.begun()), (StatusCode::OK, 1));
    assert!(left.exists() && set.engine.told_to_end.load(SeqCst) == 0);
    // And a pause reaches it.
    set.place.stop(&first.run_id, GRACE).await.unwrap();
    assert_eq!(set.engine.told_to_end.load(SeqCst), 1);
    set.place.clean(&first.run_id).await.unwrap();
    assert!(set.place.leftovers().await.unwrap().is_empty());
    assert!(!set.taken.load(SeqCst));
}

/// A build comes first also in the moment in which a fresh program loads.
#[tokio::test]
async fn a_build_does_not_wait_for_a_program_that_loads() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    set.engine.gate.add_permits(1);
    set.call(&sound, "a sound").await.unwrap();
    set.engine.loads.store(true, SeqCst);
    passes(Duration::from_secs(60)).await;
    becomes("a fresh one", || set.begun() == 2).await;
    let waits = set.call(&sound, "waits");
    tokio::time::sleep(Duration::from_millis(50)).await;
    set.waits.send_replace(true);
    assert_eq!(waits.await.unwrap().0, StatusCode::SERVICE_UNAVAILABLE);
    let over = set.place.ended(&sound.run_id).await;
    assert!(matches!(over, Err(Trouble::Here(why)) if why == GIVES_WAY));
    assert!(!set.taken.load(SeqCst) && set.marks() == 0);
}

/// Whoever waits for a fresh program that does not come goes to another computer, and it is a fault like any other.
#[tokio::test]
async fn a_fresh_program_that_does_not_come_is_a_fault() {
    for loads_for_ever in [false, true] {
        let set = set(8000);
        let sound = set.begin("whisper-small.en", 1).await;
        set.engine.gate.add_permits(1);
        set.call(&sound, "a sound").await.unwrap();
        set.engine.loads.store(loads_for_ever, SeqCst);
        set.engine.cannot_begin.store(!loads_for_ever, SeqCst);
        let waits = set.call_of("b", &sound, "waits");
        tokio::time::sleep(Duration::from_millis(50)).await;
        passes(Duration::from_secs(10)).await;
        if loads_for_ever {
            becomes("a fresh one", || set.begun() == 2).await;
            passes(LOADS_FOR_EVER).await;
        }
        let (status, _) = waits.await.unwrap();
        assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
        let why = match set.place.ended(&sound.run_id).await {
            Err(Trouble::Here(why)) => why,
            other => panic!("{other:?}"),
        };
        let fault = [
            "no such device",
            "whisper-small.en was not ready after 9 minutes",
        ];
        assert_eq!(why, fault[usize::from(loads_for_ever)]);
        set.place.one_broke().await;
        set.place.clean(&sound.run_id).await.unwrap();
        assert!(!set.place.could_take().contains(&"whisper-small.en"));
        assert!(!set.taken.load(SeqCst) && set.marks() == 0);
    }
}

/// A power cut costs a Mac a model only when that is at work: loaded it is all day.
#[tokio::test]
async fn a_mark_stands_only_while_a_program_works() {
    let set = set(8000);
    let order = order("whisper-small.en", 1);
    set.place.prepare(&order).await.unwrap();
    assert_eq!(set.marks(), 0);
    set.place.start(&order).await.unwrap();
    assert_eq!(set.marks(), 1, "it loads");
    while !is_ready(&*set.place, &order).await.unwrap() {
        tokio::time::sleep(Duration::from_millis(5)).await;
    }
    assert_eq!(set.marks(), 0, "it only waits");
    let call = set.call(&order, "a sound");
    set.until(1).await;
    becomes("a mark for the call", || set.marks() == 1).await;
    set.engine.gate.add_permits(1);
    assert_eq!(call.await.unwrap().0, StatusCode::OK);
    becomes("no mark after the call", || set.marks() == 0).await;

    // One that ends before it is ready has none either.
    set.engine.loads.store(true, SeqCst);
    let second = super::tests::order("zonos3-mini", 2);
    set.place.prepare(&second).await.unwrap();
    set.place.start(&second).await.unwrap();
    assert!(!is_ready(&*set.place, &second).await.unwrap());
    assert_eq!(set.marks(), 1);
    set.exits.lock()[1].send_replace(Some(9));
    assert!(set.place.ended(&second.run_id).await.is_err());
    assert_eq!(set.marks(), 0);
}

/// Somebody else needs the Mac in the middle of a measurement. The program has some seconds to end, and until
/// then the Mac is not free, and could go down with it.
#[tokio::test]
async fn a_measurement_that_breaks_off_ends_its_program_first() {
    for owner_says_no in [false, true] {
        let set = set(8000);
        let pack = a_pack();
        set.engine.ends_late.store(true, SeqCst);
        let (place, at) = (Arc::clone(&set.place), pack.path().to_path_buf());
        let sound = list::find("whisper-small.en").unwrap();
        let measures = tokio::spawn(async move { place.measure(sound, false, &at).await });
        set.until(1).await;
        assert!(set.marks() == 1 && set.taken.load(SeqCst));
        if owner_says_no {
            measures.abort();
            assert!(measures.await.unwrap_err().is_cancelled());
        } else {
            set.waits.send_replace(true);
            assert_eq!(measures.await.unwrap(), None);
        }
        let told = || set.engine.told_to_end.load(SeqCst) == 1;
        becomes("it is told to end", told).await;
        assert!(set.marks() == 1 && set.taken.load(SeqCst));
        set.exits.lock()[0].send_replace(Some(143));
        becomes("the mark goes", || set.marks() == 0).await;
        becomes("the Mac is free", || !set.taken.load(SeqCst)).await;
    }
}

/// The program of a measurement takes memory like that of a customer. Until it has ended no order comes that would
/// not fit beside it, however it ends.
#[tokio::test]
async fn a_measurement_counts_until_its_program_has_ended() {
    let pack = a_pack();
    // Without room for a second one, and one of which there may be only one.
    for (model, room, why) in [
        (
            "whisper-small.en",
            2000,
            "there is no memory left for whisper-small.en",
        ),
        ("gemma-4-e2b", 12_000, "gemma-4-e2b runs here already"),
    ] {
        let measured = list::find(model).unwrap();
        for end in ["well", "a fault", "a build", "the owner"] {
            let set = set(room);
            set.engine.ends_late.store(true, SeqCst);
            let (place, at) = (Arc::clone(&set.place), pack.path().to_path_buf());
            let measures = tokio::spawn(async move { place.measure(measured, false, &at).await });
            set.until(1).await;
            let refused = || async {
                assert!(!set.place.could_take().contains(&model), "{end}: {model}");
                let refused = set.place.prepare(&order(model, 1)).await;
                assert!(
                    matches!(refused, Err(Trouble::Here(w)) if w == why),
                    "{end}"
                );
            };
            refused().await;
            match end {
                "well" => set.engine.gate.add_permits(8),
                "a fault" => {
                    let _ = set.exits.lock()[0].send_replace(Some(9));
                }
                "a build" => {
                    let _ = set.waits.send_replace(true);
                }
                _ => measures.abort(),
            }
            let told = || set.engine.told_to_end.load(SeqCst) > 0;
            becomes("it is told to end", told).await;
            if end != "a fault" {
                assert!(!set.place.could_take().contains(&model), "{end}: {model}");
                if end != "a build" {
                    refused().await;
                }
                set.exits.lock()[0].send_replace(Some(143));
            }
            match (end, measures.await) {
                ("well", Ok(Some(Ok(_)))) | ("a fault", Ok(Some(Err(_)))) => {
                    // At once: the other half is measured next.
                    assert!(set.place.measures.lock().is_empty(), "{end}");
                }
                ("a build", Ok(None)) => {}
                ("the owner", Err(e)) if e.is_cancelled() => {}
                (_, other) => panic!("{end}: {other:?}"),
            }
            becomes("its place is free", || {
                set.place.could_take().contains(&model)
            })
            .await;
            assert_eq!(set.marks(), 0);
        }
    }
}

/// And it does not begin where customers' programs leave no memory for it: together they would be too much.
#[tokio::test]
async fn a_measurement_waits_for_memory() {
    let set = set(2500);
    let (pack, sound) = (a_pack(), list::find("whisper-small.en").unwrap());
    let runs = set.begin("zonos3-mini", 1).await;
    assert_eq!(set.place.measure(sound, false, pack.path()).await, None);
    assert_eq!((set.begun(), set.marks()), (1, 0));
    set.place.clean(&runs.run_id).await.unwrap();
    // The two halves of a model are measured one right after the other: the first one is not in the way.
    for _ in 0..2 {
        set.engine.gate.add_permits(8);
        let measured = set.place.measure(sound, false, pack.path()).await;
        assert!(measured.expect("a place for it").is_ok());
    }
}

/// The numbers of this Mac decide how long a sound may be. Whoever sends a longer one reads that at once, and the
/// door asks a faster computer.
#[tokio::test]
async fn a_sound_that_is_too_long_here_says_how_long_it_may_be() {
    let set = set(8000);
    set.engine.how.lock().longest_sound = Duration::from_secs(150);
    let sound = set.begin("whisper-small.en", 1).await;
    let refused = |words: &str| json!({"error": {"message": words}}).to_string();
    let too_long = "A sound may be 2.5 minutes long. Please send it in parts.";
    for (status, words, says) in [
        (StatusCode::BAD_REQUEST, refused(too_long), Some("150")),
        (
            StatusCode::BAD_REQUEST,
            refused("language must be two small letters, like en."),
            None,
        ),
        (StatusCode::BAD_REQUEST, "no json".into(), None),
        (StatusCode::INTERNAL_SERVER_ERROR, refused(too_long), None),
    ] {
        *set.engine.says.lock() = Some((status, words.clone()));
        set.engine.gate.add_permits(1);
        let path = list::Kind::Transcription.path();
        let answer = whole(&set.place, &sound.run_id, path, "a sound".into()).await;
        assert_eq!(answer.status(), status);
        let header = answer.headers().get("iogrid-longest-sound-s");
        assert_eq!(header.map(|h| h.to_str().unwrap()), says, "{words}");
        assert_eq!(
            answer.into_body().collect().await.unwrap().to_bytes(),
            words
        );
    }
    becomes("the next call has its turn", || set.marks() == 0).await;
    // The door hears it with each transcript too, and nothing from a Mac that takes the longest one of all.
    *set.engine.says.lock() = Some((StatusCode::OK, "{}".into()));
    let usual = super::tests::set(8000);
    *usual.engine.says.lock() = Some((StatusCode::BAD_REQUEST, refused(too_long)));
    let theirs = usual.begin("whisper-small.en", 1).await;
    for (set, run, says) in [(&set, &sound, Some("150")), (&usual, &theirs, None)] {
        set.engine.gate.add_permits(1);
        let path = list::Kind::Transcription.path();
        let answer = whole(&set.place, &run.run_id, path, "a sound".into()).await;
        let header = answer.headers().get("iogrid-longest-sound-s");
        assert_eq!(header.map(|h| h.to_str().unwrap()), says);
    }
}

/// What waits lies in the memory of iogridd.
#[tokio::test]
async fn calls_that_wait_have_so_much_room_and_no_more() {
    let set = set_with(8000, Together::with(64, 1 << 20));
    let sound = set.begin("whisper-small.en", 1).await;
    let room = Arc::clone(&set.place.together.room);
    let others = Arc::clone(&room).acquire_many_owned(40).await.unwrap();
    let call = set.call(&sound, &"x".repeat(30 << 10));
    becomes("it waits for room", || room.available_permits() == 0).await;
    tokio::time::sleep(Duration::from_millis(50)).await;
    assert!(set.engine.asked.lock().is_empty());
    drop(others);
    set.until(1).await;
    // With a KiB for what is left over.
    assert_eq!(room.available_permits(), 64 - 31);
    set.engine.gate.add_permits(1);
    assert_eq!(call.await.unwrap().0, StatusCode::OK);
    becomes("all of the room is free", || room.available_permits() == 64).await;
}

/// An answer that nobody fetches does not fill it either, and half an answer never looks like a whole one.
#[tokio::test]
async fn answers_that_nobody_fetches_have_so_much_room_and_no_more() {
    let set = set_with(8000, Together::with(64, 1 << 20));
    let voice = set.begin("zonos3-mini", 1).await;
    let unread = Arc::clone(&set.place.together.unread);
    *set.engine.says.lock() = Some((StatusCode::OK, "x".repeat(16 << 20)));
    set.engine.gate.add_permits(2);
    let path = list::Kind::Speech.path();
    let answer = whole(&set.place, &voice.run_id, path, "a text".into()).await;
    assert_eq!(answer.status(), StatusCode::OK);
    // This Mac goes on: the next one gets its own answer.
    let next = whole(&set.place, &voice.run_id, path, "another".into()).await;
    assert!(answer.into_body().collect().await.is_err());
    drop(next);
    becomes("nothing is left of them", || unread.load(SeqCst) == 0).await;
}

/// It loads, and it never answers: the third call without a beginning ends it, and it rests.
#[tokio::test]
async fn a_program_that_is_silent_ends_and_rests() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    for n in 1..=3 {
        let call = set.call(&sound, "a sound");
        set.until(n).await;
        passes(list::Kind::Transcription.longest()).await;
        let (status, said) = call.await.unwrap();
        assert_eq!(status, StatusCode::GATEWAY_TIMEOUT, "{said}");
    }
    let why = "whisper-small.en does not answer any more";
    let over = set.place.ended(&sound.run_id).await;
    assert!(matches!(over, Err(Trouble::Here(w)) if w == why));
    set.place.clean(&sound.run_id).await.unwrap();
    assert!(!set.place.could_take().contains(&"whisper-small.en"));
    set.place.one_broke().await;
}

#[tokio::test]
async fn a_program_that_breaks_again_and_again_gets_no_customers() {
    let set = set(8000);
    let model = list::find("zonos3-mini").unwrap();
    for n in 1..=3 {
        *set.engine.last_word.lock() = (n == 3).then_some("no such device");
        let voice = set.begin("zonos3-mini", n).await;
        assert_eq!(set.place.gave_up(model), None);
        set.exits.lock()[usize::from(n) - 1].send_replace(Some(9));
        assert!(set.place.ended(&voice.run_id).await.is_err());
        set.place.clean(&voice.run_id).await.unwrap();
        assert!(!set.place.could_take().contains(&model.name), "it rests");
        let next = set.place.prepare(&order("zonos3-mini", 9)).await;
        assert!(matches!(next, Err(Trouble::Here(w)) if w.contains("rests")));
        if n < 3 {
            // As if the rest were over.
            set.place.brake.measured(model.name);
        }
    }
    let why = set.place.gave_up(model).unwrap().why;
    assert_eq!(
        why,
        "zonos3-mini has ended by itself with 9: no such device, 3 times one soon after the other"
    );
    // Giving way is no fault, however often it happens.
    let set = super::tests::set(8000);
    for n in 1..=5 {
        let voice = set.begin("zonos3-mini", n).await;
        set.place.stop(&voice.run_id, Duration::ZERO).await.unwrap();
        set.place.clean(&voice.run_id).await.unwrap();
        assert!(set.place.could_take().contains(&model.name));
    }
}

#[tokio::test]
async fn a_program_that_never_gets_ready_is_broken() {
    let set = set(8000);
    set.engine.loads.store(true, SeqCst);
    // Who ends it before that has another reason.
    for (run, minutes, broken) in [(1, 8, false), (2, 10, true)] {
        let voice = order("zonos3-mini", run);
        set.place.prepare(&voice).await.unwrap();
        set.place.start(&voice).await.unwrap();
        tokio::time::sleep(Duration::from_millis(5)).await;
        passes(Duration::from_secs(60 * minutes)).await;
        if broken {
            let over = set.place.ended(&voice.run_id).await;
            assert!(matches!(over, Err(Trouble::Here(w)) if w.contains("not ready")));
        }
        set.place.stop(&voice.run_id, Duration::ZERO).await.unwrap();
        set.place.clean(&voice.run_id).await.unwrap();
        let offered = set.place.could_take().contains(&"zonos3-mini");
        assert_eq!(offered, !broken, "after {minutes} minutes");
    }
}

#[test]
fn the_owner_reads_the_last_word_of_a_program() {
    let mut log = Tail::default();
    assert_eq!(log.last_line(), "");
    log.push("ready");
    log.push(&"no such device ".repeat(40));
    assert_eq!(log.last_line().len(), 200);
    assert!(log.last_line().starts_with("no such device"));
}

#[tokio::test]
async fn a_model_answers_like_any_program() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    set.engine.gate.add_permits(1);
    let (status, said) = set.call(&sound, "a sound").await.unwrap();
    assert_eq!(
        (status, &said["asked"]),
        (StatusCode::OK, &json!("a sound"))
    );
    // Its own words are the only ones in its log.
    let log = set.place.log(&sound.run_id, 0).await.unwrap();
    assert_eq!((&log.bytes[..], log.next), (&b"ready\n"[..], 6));
    for path in ["/", "/slots", "/v1/chat/completions", "/inference"] {
        let (status, _) = ask(&set.place, &sound.run_id, path, String::new()).await;
        assert_eq!(status, StatusCode::NOT_FOUND, "{path}");
    }
    let large = "x".repeat(list::Kind::Transcription.most() + 1);
    let (status, _) = set.call(&sound, &large).await.unwrap();
    assert_eq!(status, StatusCode::PAYLOAD_TOO_LARGE);
    assert_eq!(set.engine.asked.lock().len(), 1);
    // At the end nothing is there any more.
    set.place.stop(&sound.run_id, LONG).await.unwrap();
    assert_eq!(set.place.ended(&sound.run_id).await.unwrap().code, 143);
    set.place.clean(&sound.run_id).await.unwrap();
    assert!(!set.taken.load(SeqCst));
    assert!(!set.place.host.scratch(sound.run_id.as_str()).exists());
    assert!(matches!(
        set.place.connect(&sound.run_id, PORT).await,
        Err(Trouble::Gone)
    ));
}

/// The time is that of the work on the call itself: neither the calls before it are in it, nor its way here.
#[tokio::test]
async fn an_answer_says_how_long_this_mac_has_worked_on_it() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    let voice = set.begin("zonos3-mini", 2).await;
    let first = set.call(&sound, "first");
    set.until(1).await;
    let place = Arc::clone(&set.place);
    let second = tokio::spawn(async move {
        let body: Body = Full::from("second").map_err(|e| match e {}).boxed();
        let path = list::Kind::Speech.path();
        let r = Request::post(path).header("host", "x").body(body).unwrap();
        request(&*place, &voice.run_id, PORT, r).await.unwrap()
    });
    let waits = Duration::from_millis(1500);
    tokio::time::sleep(waits).await;
    set.engine.gate.add_permits(2);
    assert_eq!(first.await.unwrap().0, StatusCode::OK);
    let second = second.await.unwrap();
    let says = |name: &str| {
        second
            .headers()
            .get(name)
            .map(|v| v.to_str().unwrap().to_owned())
    };
    assert_eq!(says("iogrid-computed-on").as_deref(), Some("graphics"));
    let took: u128 = says("iogrid-first-sound-ms").unwrap().parse().unwrap();
    assert!(
        took < waits.as_millis() / 2,
        "{took} ms with the call before it"
    );
    assert_eq!(says("iogrid-compute-ms"), None);
}

#[tokio::test]
async fn one_call_at_a_time_and_the_next_waits_in_line() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    let voice = set.begin("zonos3-mini", 2).await;
    let mut calls = Vec::new();
    for n in 0..6 {
        let to = if n % 2 == 0 { &sound } else { &voice };
        calls.push(set.call(to, &n.to_string()));
        // So that they come in this order.
        tokio::time::sleep(Duration::from_millis(30)).await;
    }
    set.until(1).await;
    assert_eq!(set.engine.now.load(SeqCst), 1);
    set.engine.gate.add_permits(6);
    for call in calls {
        assert_eq!(call.await.unwrap().0, StatusCode::OK);
    }
    assert_eq!(set.engine.most.load(SeqCst), 1);
    assert_eq!(*set.engine.asked.lock(), ["0", "1", "2", "3", "4", "5"]);
}

#[tokio::test]
async fn whoever_has_gone_does_not_hold_up_the_next_one() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    let first = set.call(&sound, "first");
    set.until(1).await;
    let second = set.call(&sound, "second");
    let third = set.call(&sound, "third");
    tokio::time::sleep(Duration::from_millis(50)).await;
    first.abort();
    second.abort();
    set.until(2).await;
    assert_eq!(set.engine.left.load(SeqCst), 1);
    set.engine.gate.add_permits(1);
    assert_eq!(third.await.unwrap().0, StatusCode::OK);
    assert_eq!(*set.engine.asked.lock(), ["first", "third"]);
}

#[tokio::test]
async fn a_build_waits_for_one_call_and_no_more() {
    let set = set(8000);
    let sound = set.begin("whisper-small.en", 1).await;
    let voice = set.begin("zonos3-mini", 2).await;
    let works = set.call(&sound, "works");
    set.until(1).await;
    let waits = set.call(&voice, "waits");
    tokio::time::sleep(Duration::from_millis(50)).await;
    set.waits.send_replace(true);
    let (status, said) = waits.await.unwrap();
    assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    assert!(said["error"]["message"].is_string());
    assert!(set.taken.load(SeqCst), "the Mac is free too early");
    // Nothing begins in between.
    assert!(set.place.could_take().is_empty());
    let next = set.place.prepare(&order("whisper-large-v3-turbo", 3)).await;
    assert!(matches!(next, Err(Trouble::Here(why)) if why == TAKEN));
    set.engine.gate.add_permits(1);
    assert_eq!(works.await.unwrap().0, StatusCode::OK);
    for run in [&sound.run_id, &voice.run_id] {
        let over = set.place.ended(run).await;
        assert!(matches!(over, Err(Trouble::Here(why)) if why == GIVES_WAY));
    }
    assert!(!set.taken.load(SeqCst));
}

#[tokio::test]
async fn an_order_brings_nothing_but_a_name() {
    let set = set(8000);
    let with = |change: &dyn Fn(&mut Order)| {
        let mut order = order("zonos3-mini", 1);
        change(&mut order);
        order
    };
    for wrong in [
        with(&|o| o.image = "docker.io/library/busybox@sha256:00".into()),
        with(&|o| o.image = "iogrid.org/ai/../../bin/sh".into()),
        with(&|o| o.arguments.0 = vec!["--model".into(), "/etc/passwd".into()]),
        with(&|o| {
            o.settings
                .0
                .insert("DYLD_INSERT_LIBRARIES".into(), "x".into());
        }),
        with(&|o| o.internet = true),
        with(&|o| o.port = 22),
        with(&|o| o.ready = "/slots".into()),
        with(&|o| o.processor = Processor::Amd64),
    ] {
        let why = set.place.prepare(&wrong).await;
        assert!(matches!(why, Err(Trouble::Start(_))), "{wrong:?}");
    }
    assert!(!set.taken.load(SeqCst));
    assert!(set.place.leftovers().await.unwrap().is_empty());
}

#[tokio::test]
async fn a_mac_takes_what_fits_and_what_it_has() {
    let set = set(4000);
    let small = [
        "whisper-small.en",
        "zonos3-mini",
        "cohere-transcribe-2.0",
        "whisper-large-v3",
        "whisper-large-v3-turbo",
        "gemma-4-e2b",
    ];
    assert_eq!(set.place.could_take(), small);
    let _sound = set.begin("whisper-small.en", 1).await;
    // A second one of it too, and not more than fits beside the first.
    assert_eq!(
        set.place.could_take(),
        [small[0], small[1], small[3], small[4]]
    );
    set.engine.has.lock().retain(|m| *m != "zonos3-mini");
    assert!(!set.place.could_take().contains(&"zonos3-mini"));
    let why = set.place.prepare(&order("zonos3-mini", 2)).await;
    assert!(matches!(why, Err(Trouble::Here(w)) if w.contains("not here yet")));
    set.place.set_room(1000);
    assert!(set.place.could_take().is_empty());
    set.place.set_room(4000);
    let offer = set.place.offer().await.unwrap();
    assert!(offer.cpus == 0 && offer.ai == set.place.could_take());

    let busy = super::tests::set(4000);
    busy.taken.store(true, SeqCst);
    assert!(busy.place.could_take().is_empty() && busy.place.offer().await.is_err());
    assert!(busy.place.prepare(&order("zonos3-mini", 1)).await.is_err());
}

/// What hears and what speaks may be here twice, so that two customers need not take turns at one program.
#[tokio::test]
async fn a_mac_takes_two_of_a_model_that_hears_or_speaks() {
    let set = set(20_000);
    let offered = |model: &str| set.place.could_take().contains(&model);
    let mut runs = Vec::new();
    for (n, model) in ["cohere-transcribe-2.0", "zonos3-mini"].iter().enumerate() {
        for copy in 0..2 {
            assert!(offered(model), "{model}, {copy} here");
            runs.push(set.begin(model, u8::try_from(2 * n + copy).unwrap()).await);
        }
        assert!(!offered(model), "a third {model}");
        let third = set.place.prepare(&order(model, 9)).await;
        assert!(matches!(third, Err(Trouble::Here(w)) if w.contains("runs here already")));
    }
    // One goes, and there is room for one again.
    set.place.clean(&runs[0].run_id).await.unwrap();
    assert!(offered("cohere-transcribe-2.0") && !offered("zonos3-mini"));
    // A chat model needs its memory for itself.
    let chat = "gemma-4-e2b";
    assert!(offered(chat));
    set.begin(chat, 5).await;
    assert!(!offered(chat));
}

/// The second one counts like any other program: with 16 GB of memory there are two of each, with 8 GB one.
#[tokio::test]
async fn a_second_one_needs_its_own_memory() {
    for (memory, graphics, listener, copies) in [
        (16 << 10, 10_922, "cohere-transcribe-2.0", 2),
        (8 << 10, 5461, "whisper-small.en", 1),
    ] {
        let set = set(room_mib(memory, graphics));
        for n in 0..copies {
            set.begin(listener, n).await;
            set.begin("zonos3-mini", 2 + n).await;
        }
        assert!(set.place.could_take().is_empty(), "{memory} MiB");
        let one_more = set.place.prepare(&order("zonos3-mini", 9)).await;
        assert!(matches!(one_more, Err(Trouble::Here(_))));
    }
}

/// Two customers speak at the same time, each in the pauses of the other. At one program each of them would wait
/// for a fresh one at every turn. The Mac still does one call after the other.
#[tokio::test]
async fn two_customers_at_two_programs_wait_for_no_fresh_one() {
    let set = set(8000);
    let first = set.begin("zonos3-mini", 1).await;
    let second = set.begin("zonos3-mini", 2).await;
    set.engine.gate.add_permits(12);
    for _ in 0..3 {
        // One after the other, with a pause in which a single program would have changed its customer.
        for (whose, order) in [("a", &first), ("b", &second)] {
            let (status, _) = set.call_of(whose, order, whose).await.unwrap();
            assert_eq!((status, set.begun()), (StatusCode::OK, 2));
            passes(Duration::from_secs(11)).await;
        }
        // And both at once.
        let calls = [("a", &first), ("b", &second)].map(|(w, o)| set.call_of(w, o, w));
        for call in calls {
            assert_eq!(call.await.unwrap().0, StatusCode::OK);
        }
    }
    assert_eq!(set.engine.asked.lock().len(), 12);
    assert_eq!(set.engine.most.load(SeqCst), 1, "one call at a time");
    assert_eq!(set.begun(), 2);
    assert_eq!(set.engine.told_to_end.load(SeqCst), 0);
}

/// The other one of two goes on when one breaks, and no third one comes while the model rests.
#[tokio::test]
async fn one_of_two_breaks_and_the_other_goes_on() {
    let set = set(8000);
    let first = set.begin("zonos3-mini", 1).await;
    let second = set.begin("zonos3-mini", 2).await;
    set.exits.lock()[0].send_replace(Some(9));
    assert!(set.place.ended(&first.run_id).await.is_err());
    set.place.clean(&first.run_id).await.unwrap();
    assert!(!set.place.could_take().contains(&"zonos3-mini"), "it rests");
    set.engine.gate.add_permits(1);
    assert_eq!(set.call(&second, "a text").await.unwrap().0, StatusCode::OK);
    assert!(set.taken.load(SeqCst), "this Mac is still ours");
    set.place.brake.measured("zonos3-mini");
    set.begin("zonos3-mini", 3).await;
}

#[tokio::test]
async fn a_program_that_ends_by_itself_goes_elsewhere() {
    for (code, why) in [
        (0, "zonos3-mini has ended by itself with 0"),
        (MEMORY, "zonos3-mini needed too much memory"),
    ] {
        let set = set(8000);
        let voice = set.begin("zonos3-mini", 1).await;
        set.exits.lock()[0].send_replace(Some(code));
        let over = set.place.ended(&voice.run_id).await;
        assert!(matches!(over, Err(Trouble::Here(w)) if w == why));
        assert!(!set.taken.load(SeqCst));
    }
}

#[test]
fn four_gigabytes_stay_for_the_owner() {
    for (memory, graphics, room) in [
        (8192, 5461, 4096),
        (16384, 10922, 10922),
        (24576, 16384, 16384),
        (16384, 0, 8192),
        (4096, 2000, 0),
    ] {
        assert_eq!(room_mib(memory, graphics), room);
    }
}

/// The folder with our sound, and the words in it.
fn a_pack() -> tempfile::TempDir {
    let pack = tempfile::tempdir().unwrap();
    let mut wav = b"RIFF\x2c\0\0\0WAVEfmt \x10\0\0\0".to_vec();
    wav.extend([1, 0, 1, 0, 0x80, 0x3e, 0, 0, 0, 0x7d, 0, 0, 2, 0, 16, 0]);
    wav.extend(b"data\x08\0\0\0our lamp");
    std::fs::write(pack.path().join("sample.wav"), wav).unwrap();
    std::fs::write(pack.path().join("sample.txt"), "The lamp was lit.").unwrap();
    pack
}

#[tokio::test]
async fn a_mac_measures_itself_and_a_build_comes_first() {
    let set = set(8000);
    let pack = a_pack();
    set.engine.gate.add_permits(7);
    let sound = list::find("whisper-small.en").unwrap();
    let measured = set.place.measure(sound, false, pack.path()).await;
    let m = measured.unwrap().unwrap();
    assert_eq!((m.work, m.wrong_percent), (20_500, Some(25)));
    assert!(m.middle_ms <= m.slowest_ms && !m.neural);
    // The last call has a longer sound than the five before it.
    assert_eq!(m.long_work, 20_500);
    let sounds: Vec<usize> = {
        let asked = set.engine.asked.lock();
        asked
            .iter()
            .map(|a| a.matches("our lamp").count())
            .collect()
    };
    assert_eq!(sounds, [1, 1, 1, 1, 1, 1, 6]);
    becomes("the Mac is free", || !set.taken.load(SeqCst)).await;

    let measures = set.place.measure(sound, false, pack.path());
    let build = async {
        set.until(8).await;
        assert!(set.taken.load(SeqCst));
        set.waits.send_replace(true);
    };
    assert_eq!(tokio::join!(measures, build).0, None);
    becomes("the Mac is free", || !set.taken.load(SeqCst)).await;
}

/// A model is measured while another one has customers, or a copy of the same one: they wait for one call of it,
/// and not for all.
#[tokio::test]
async fn customers_do_not_wait_for_a_whole_measurement() {
    for has_customers in ["zonos3-mini", "whisper-small.en"] {
        let set = set(8000);
        let runs = set.begin(has_customers, 1).await;
        let pack = a_pack();
        let sound = list::find("whisper-small.en").unwrap();
        let (place, at) = (Arc::clone(&set.place), pack.path().to_path_buf());
        let measures = tokio::spawn(async move { place.measure(sound, false, &at).await });
        set.until(1).await;
        let customer = set.call(&runs, "good evening");
        tokio::time::sleep(Duration::from_millis(100)).await;
        // The end of the call that is measured now, and then the customer's.
        set.engine.gate.add_permits(2);
        assert_eq!(customer.await.unwrap().0, StatusCode::OK);
        assert!(!measures.is_finished());
        set.engine.gate.add_permits(6);
        assert!(measures.await.unwrap().unwrap().is_ok());
    }
}
