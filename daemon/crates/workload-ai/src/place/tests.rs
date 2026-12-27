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
struct Pretended(JoinSet<()>, watch::Sender<Option<i32>>);
const MEMORY: i32 = -1;

#[async_trait]
impl Program for Pretended {
    fn end(&mut self) {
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
    fn neural(&self, model: &Model) -> bool {
        model.neural.is_some()
    }
    fn begin(
        &self,
        _: &'static Model,
        _: Option<bool>,
        run: &str,
        words: Words,
    ) -> Result<Box<dyn Program>, String> {
        let socket = UnixListener::bind(self.scratch(run).join(SOCKET)).unwrap();
        words("ready");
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
                            let path = r.uri().path().to_string();
                            if path == READY {
                                return Ok::<_, Infallible>(Response::new(Full::from("ok")));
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
        Ok(Box::new(Pretended(all, exit)))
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
    let engine = Engine::new();
    let mac = Shared2::default();
    let (taken, waits) = (Arc::clone(&mac.taken), Arc::clone(&mac.waits));
    let exits = Exits::default();
    let host = Hosts(Arc::clone(&engine), Arc::clone(&exits));
    Set {
        engine,
        place: Arc::new(AiPlace::new(Arc::new(host), Arc::new(mac), room_mib)),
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
        let (place, run) = (Arc::clone(&self.place), order.run_id.clone());
        let path = list::of_image(&order.image).unwrap().kind.path();
        let words = words.to_string();
        tokio::spawn(async move { ask(&place, &run, path, words).await })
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
}

async fn ask(place: &AiPlace, run: &RunId, path: &str, words: String) -> (StatusCode, Value) {
    let body: Body = Full::from(words).map_err(|e| match e {}).boxed();
    let r = Request::post(path).header("host", "x").body(body).unwrap();
    let answer = request(place, run, PORT, r).await.unwrap();
    let status = answer.status();
    let body = answer.into_body().collect().await.unwrap().to_bytes();
    (status, serde_json::from_slice(&body).unwrap_or_default())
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
    // Not a second copy of one program, and not more than fits beside it.
    assert_eq!(set.place.could_take(), [small[1], small[3], small[4]]);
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

#[tokio::test]
async fn a_mac_measures_itself_and_a_build_comes_first() {
    let set = set(8000);
    let pack = tempfile::tempdir().unwrap();
    std::fs::write(pack.path().join("sample.wav"), "RIFF").unwrap();
    std::fs::write(pack.path().join("sample.txt"), "The lamp was lit.").unwrap();
    set.engine.gate.add_permits(6);
    let sound = list::find("whisper-small.en").unwrap();
    let measured = set.place.measure(sound, false, pack.path()).await;
    let m = measured.unwrap().unwrap();
    assert_eq!((m.work, m.wrong_percent), (20_500, Some(25)));
    assert!(m.middle_ms <= m.slowest_ms && !m.neural);
    assert!(!set.taken.load(SeqCst));

    let measures = set.place.measure(sound, false, pack.path());
    let build = async {
        set.until(7).await;
        assert!(set.taken.load(SeqCst));
        set.waits.send_replace(true);
    };
    assert_eq!(tokio::join!(measures, build).0, None);
    assert!(!set.taken.load(SeqCst));
}
