//! With a made-up place and a pretended service.

use super::*;
use crate::made_up::MadeUp;
use crate::{Body, Door};
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::routing::{get, post};
use axum::{Json, Router};
use http_body_util::{BodyExt, Empty};
use hyper::Request;
use std::sync::atomic::Ordering::SeqCst;
use tokio::task::JoinHandle;

/// The owner of the computer reads its log. A command can have a password in it.
#[test]
fn the_log_has_no_words_of_a_customer() {
    let image = format!("registry.example/their/app@sha256:{}", "0".repeat(64));
    let order: Order = serde_json::from_value(json!({
        "run_id": "a".repeat(32), "program_id": "p", "copy": 1, "image": image, "image_mib": 1,
        "processor": "amd64", "cpus": 1, "memory_mib": 256, "card_memory_mib": 0, "ends_after_secs": 0, "port": 0,
        "arguments": ["/bin/theirs"],
    }))
    .unwrap();
    let words = "failed to load /bin/theirs: no such file".to_string();
    for (why, says) in [
        (Trouble::Start(words.clone()), "its command"),
        (Trouble::Image(words), "its image"),
        (Trouble::Gone, "no such run"),
        (
            Trouble::Here(format!(
                "{image}: the disk is full, registry.example/their/app"
            )),
            "this computer: its image: the disk is full, its image",
        ),
    ] {
        assert_eq!(for_the_log(&why, &order), says);
    }
}

/// What the service has heard and what it says.
#[derive(Default)]
struct Office {
    polls: Vec<HashMap<String, String>>,
    /// Goes out with the next answer, once.
    orders: Vec<Value>,
    /// What it counts on; `None`: every attempt that was handed out.
    active: Option<Vec<String>>,
    handed_out: Vec<String>,
    reports: Vec<(String, Value)>,
    log: String,
    /// So often a part of a log is taken, and the answer to it lost.
    lost_answers: usize,
    /// So many reports are not taken.
    away: usize,
    /// The service takes no report at all.
    gone: bool,
    /// It answers no question.
    silent: bool,
}

type Shared = Arc<Mutex<Office>>;

async fn poll(
    State(o): State<Shared>,
    Query(q): Query<HashMap<String, String>>,
) -> Result<Json<Value>, StatusCode> {
    let mut o = o.lock();
    if o.silent {
        return Err(StatusCode::UNAUTHORIZED);
    }
    let takes = q["program_cpus"] != "0";
    o.polls.push(q);
    let orders = if takes {
        std::mem::take(&mut o.orders)
    } else {
        Vec::new()
    };
    for order in &orders {
        o.handed_out
            .push(order["attempt_id"].as_str().unwrap().into());
    }
    let active = o.active.clone().unwrap_or(o.handed_out.clone());
    Ok(Json(json!({"assignments": orders, "active": active})))
}

async fn status(
    State(o): State<Shared>,
    Path((_, attempt)): Path<(String, String)>,
    Json(body): Json<Value>,
) -> StatusCode {
    let mut o = o.lock();
    if o.away > 0 || o.gone {
        o.away = o.away.saturating_sub(1);
        return StatusCode::SERVICE_UNAVAILABLE;
    }
    if body["status"] != "running" {
        o.handed_out.retain(|a| *a != attempt);
    }
    o.reports.push((attempt, body));
    StatusCode::OK
}

async fn logs(State(o): State<Shared>, Json(body): Json<Value>) -> StatusCode {
    let mut o = o.lock();
    let from = usize::try_from(body["from"].as_u64().unwrap()).unwrap();
    assert!(from <= o.log.len(), "a part is missing");
    o.log.truncate(from);
    o.log += body["text"].as_str().unwrap();
    if o.lost_answers > 0 {
        o.lost_answers -= 1;
        return StatusCode::BAD_GATEWAY;
    }
    StatusCode::ACCEPTED
}

struct Trial {
    office: Shared,
    place: Arc<MadeUp>,
    door: Arc<OpenDoor<MadeUp>>,
    allowed: Arc<Mutex<Allowed>>,
    line: watch::Sender<bool>,
    states: Arc<Mutex<Vec<Now>>>,
    end: watch::Sender<bool>,
    work: JoinHandle<()>,
}

async fn begin(ready_after: Duration, office: Office) -> Trial {
    let office = Arc::new(Mutex::new(office));
    let of_a_computer = "/v1/providers/:computer/assigned-workloads";
    let routes = Router::new()
        .route(of_a_computer, get(poll))
        .route(&format!("{of_a_computer}/:attempt/status"), post(status))
        .route(&format!("{of_a_computer}/:attempt/logs"), post(logs))
        .with_state(Arc::clone(&office));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}/", listener.local_addr().unwrap());
    tokio::spawn(async move { axum::serve(listener, routes).await });
    let http = reqwest::Client::builder().no_proxy().build().unwrap();
    let mut place = MadeUp::new(ready_after);
    place.ai.push("words".into());
    let place = Arc::new(place);
    let allowed = Arc::<Mutex<Allowed>>::default();
    let (line, up) = watch::channel(true);
    let now = Arc::clone(&allowed);
    let service = Service::new(http, &base, "computer");
    let worker = Worker::new(Arc::clone(&place), service, move || now.lock().clone(), up);
    let door = worker.door();
    let states = Arc::<Mutex<Vec<Now>>>::default();
    let (end, ends) = watch::channel(false);
    let told = Arc::clone(&states);
    let work = tokio::spawn(worker.run(move |now| told.lock().push(now), ends));
    Trial {
        office,
        place,
        door,
        allowed,
        line,
        states,
        end,
        work,
    }
}

impl Trial {
    /// Waits until the service has heard the end of this attempt, and returns all its reports. How long ago it
    /// ended is taken off: here it is heard at once.
    async fn reports(&self, attempt: &str) -> Vec<Value> {
        let mut all = self.with_ago(attempt).await;
        let end = all.last_mut().unwrap().as_object_mut().unwrap();
        assert!(end.remove("ended_secs_ago").unwrap().as_u64().unwrap() < 20);
        all
    }

    async fn with_ago(&self, attempt: &str) -> Vec<Value> {
        self.until(|o| {
            o.reports
                .iter()
                .any(|(a, b)| a == attempt && b["status"] != "running")
        })
        .await;
        let office = self.office.lock();
        let of_it = office.reports.iter().filter(|(a, _)| a == attempt);
        of_it.map(|(_, b)| b.clone()).collect()
    }

    async fn until(&self, what: impl Fn(&Office) -> bool) {
        let wait = async {
            while !what(&self.office.lock()) {
                sleep(Duration::from_millis(20)).await;
            }
        };
        if timeout(Duration::from_secs(60), wait).await.is_err() {
            panic!("it did not come: {:?}", self.office.lock().reports);
        }
    }

    async fn is_empty(&self) {
        let wait = async {
            while !self.place.leftovers().await.unwrap().is_empty() {
                sleep(Duration::from_millis(20)).await;
            }
        };
        timeout(Duration::from_secs(5), wait)
            .await
            .expect("something is left");
    }
}

fn order(attempt: &str, image: &str, more: Value) -> Value {
    let run = format!(
        "{:032x}",
        attempt.bytes().fold(7u64, |all, b| all * 31 + u64::from(b))
    );
    let mut order = json!({
        "attempt_id": attempt, "platform": "program", "run_id": run, "program_id": "p", "copy": 1,
        "image": image, "processor": "amd64", "cpus": 1, "memory_mib": 512, "card_memory_mib": 0,
        "ends_after_secs": 0, "port": 8080, "ready": "/health", "arguments": null, "settings": {"KEY": "secret"},
    });
    for (k, v) in more.as_object().unwrap() {
        order[k] = v.clone();
    }
    order
}

fn with(orders: Vec<Value>) -> Office {
    Office {
        orders,
        ..Office::default()
    }
}

fn stages(reports: &[Value]) -> Vec<&str> {
    reports.iter().filter_map(|r| r["stage"].as_str()).collect()
}

#[tokio::test]
async fn a_program_that_stays_until_its_customer_stops_it() {
    let mut office = with(vec![order("a", "web", json!({}))]);
    office.lost_answers = 1;
    let it = begin(Duration::from_millis(300), office).await;
    it.until(|o| o.reports.iter().any(|(_, b)| b["stage"] == "ready"))
        .await;
    let run: RunId = order("a", "web", json!({}))["run_id"]
        .as_str()
        .unwrap()
        .to_string()
        .try_into()
        .unwrap();
    let ask = || {
        let body: Body = Empty::new().map_err(|e| match e {}).boxed();
        Request::get("/hello").body(body).unwrap()
    };
    let answer = it.door.request(&run, ask()).await.unwrap();
    assert_eq!(answer.status(), 200);
    it.until(|o| o.log.ends_with("GET /hello\n")).await;
    let log = it.office.lock().log.clone();
    assert!(log.starts_with("started\nGET /health\n"), "{log}");
    assert_eq!(log.matches("started").count(), 1);
    let here = |it: &Trial| {
        let states = it.states.lock();
        let here = states.last().unwrap().here.iter();
        here.map(|(what, _)| *what).collect::<Vec<_>>()
    };
    assert_eq!(here(&it), ["a program"], "what the owner reads");

    it.office.lock().active = Some(vec![]);
    let reports = it.reports("a").await;
    let polls = it.office.lock().polls.len();
    it.until(|o| o.polls.len() > polls + 1).await;
    assert_eq!(here(&it), [""; 0]);
    assert_eq!(stages(&reports), ["fetching", "starting", "ready"]);
    assert_eq!(reports[3], json!({"status": "cancelled", "exit_code": -1}));
    it.is_empty().await;
    assert!(matches!(
        it.door.request(&run, ask()).await,
        Err(Trouble::Gone)
    ));
    let first = &it.office.lock().polls[0];
    assert_eq!(
        (first["platforms"].as_str(), first["protocol"].as_str()),
        ("program", "2")
    );
    // The place could give the internet, and the owner has not said yes.
    assert_eq!(first["program_internet"], "false");
}

/// The service gives the same run a second time while the first one is here: that one goes on untouched, and the
/// second begins after it.
#[tokio::test]
async fn a_run_waits_for_the_one_before_it() {
    let first = order("a", "web", json!({}));
    let second = order("b", "web", json!({"run_id": first["run_id"]}));
    let it = begin(Duration::ZERO, with(vec![first])).await;
    let ready = |o: &Office, attempt: &str| {
        let ready = |(a, b): &(String, Value)| a == attempt && b["stage"] == "ready";
        o.reports.iter().any(ready)
    };
    it.until(|o| ready(o, "a")).await;
    // It asks at once when its owner changes something.
    let asks = |orders: Vec<Value>, active: Option<Vec<String>>| {
        let mut office = it.office.lock();
        (office.orders, office.active) = (orders, active);
        let mut allowed = it.allowed.lock();
        allowed.internet = !allowed.internet;
    };
    asks(vec![second.clone()], None);
    it.until(|o| o.orders.is_empty()).await;
    sleep(Duration::from_millis(500)).await;
    assert_eq!(it.place.leftovers().await.unwrap().len(), 1);
    let ended = |(a, b): &(String, Value)| a == "b" || b["status"] != "running";
    assert!(!it.office.lock().reports.iter().any(ended));

    // The service does not count on the first one any more, and names the second one again.
    asks(vec![], Some(vec!["b".into()]));
    it.reports("a").await;
    asks(vec![second], Some(vec!["b".into()]));
    it.until(|o| ready(o, "b")).await;
    asks(vec![], Some(vec![]));
    it.reports("b").await;
    it.is_empty().await;
}

#[tokio::test]
async fn each_end_has_its_words() {
    let mut office = with(vec![
        order("short", "short", json!({"port": 0})),
        order("greedy", "greedy", json!({"port": 0})),
        order("missing", "missing", json!({})),
        order("broken", "broken", json!({})),
        order("time", "web", json!({"ends_after_secs": 1})),
        order("large", "web", json!({"memory_mib": 1_000_000})),
        order("internet", "web", json!({"internet": true})),
        order("strange", "web", json!({"run_id": "../x"})),
    ]);
    // Reports go out again until they are taken.
    office.away = 2;
    let it = begin(Duration::from_millis(100), office).await;
    for (attempt, was_ready, want) in [
        (
            "short",
            true,
            json!({"status": "failed", "exit_code": 3, "failure": "program"}),
        ),
        (
            "greedy",
            true,
            json!({"status": "failed", "exit_code": -1, "failure": "memory"}),
        ),
        (
            "missing",
            false,
            json!({"status": "failed", "exit_code": -1, "failure": "image"}),
        ),
        (
            "broken",
            false,
            json!({"status": "failed", "exit_code": -1, "failure": "start"}),
        ),
        (
            "time",
            true,
            json!({"status": "timed_out", "exit_code": -1, "failure": "time"}),
        ),
        (
            "large",
            false,
            json!({"status": "failed", "exit_code": -1, "failure": "owner", "retry": true}),
        ),
        (
            "internet",
            false,
            json!({"status": "failed", "exit_code": -1, "failure": "owner", "retry": true}),
        ),
        (
            "strange",
            false,
            json!({"status": "failed", "exit_code": -1, "failure": "owner", "retry": true}),
        ),
    ] {
        let reports = it.reports(attempt).await;
        assert_eq!(reports.last(), Some(&want), "{attempt}");
        assert_eq!(
            stages(&reports).contains(&"ready"),
            was_ready,
            "{attempt}: {reports:?}"
        );
    }
    it.is_empty().await;
}

#[tokio::test]
async fn the_owner_takes_his_computer_back() {
    let it = begin(Duration::ZERO, with(vec![order("a", "web", json!({}))])).await;
    it.until(|o| o.reports.iter().any(|(_, b)| b["stage"] == "ready"))
        .await;
    *it.allowed.lock() = Allowed {
        nothing_new: Some("you have paused it".into()),
        nothing_at_all: true,
        internet: true,
        ..Allowed::default()
    };
    let reports = it.reports("a").await;
    // It was ready, so the copy begins anew elsewhere and this one is over.
    assert_eq!(
        reports.last().unwrap(),
        &json!({"status": "failed", "exit_code": -1, "failure": "owner"})
    );
    it.is_empty().await;
    it.until(|o| o.polls.last().unwrap()["program_cpus"] == "0")
        .await;
    // What lies there is tidied up all the same.
    let before = it.place.tidied.load(SeqCst);
    it.until(|_| it.place.tidied.load(SeqCst) > before + 1)
        .await;
    let paused = |s: &Now| s.at_rest && s.state == "not now: you have paused it";
    let wait = async {
        while !it.states.lock().iter().any(paused) {
            sleep(Duration::from_millis(20)).await;
        }
    };
    timeout(Duration::from_secs(20), wait).await.unwrap();
}

/// Without an answer no program can come, and the owner does not read that all is well.
#[tokio::test]
async fn it_is_not_ready_while_nobody_answers() {
    let office = Office {
        silent: true,
        ..Office::default()
    };
    let it = begin(Duration::ZERO, office).await;
    let says = async |words: &str| {
        let is = |now: &Now| now.state.starts_with(words);
        let wait = async {
            while !it.states.lock().last().is_some_and(is) {
                sleep(Duration::from_millis(20)).await;
            }
        };
        timeout(Duration::from_secs(30), wait).await.unwrap();
    };
    says("not now: ioGrid gives no answer").await;
    it.office.lock().silent = false;
    says("ready").await;
    assert_eq!(it.states.lock().len(), 2);
}

/// ioGrid's own models leave for a new version of iogridd, and what a customer has begun ends by itself.
#[tokio::test]
async fn our_own_end_alone() {
    let orders = vec![
        order("a", "iogrid.org/ai/words", json!({})),
        order("b", "web", json!({})),
    ];
    let it = begin(Duration::ZERO, with(orders)).await;
    it.until(|o| {
        o.reports
            .iter()
            .filter(|(_, b)| b["stage"] == "ready")
            .count()
            == 2
    })
    .await;
    *it.allowed.lock() = Allowed {
        nothing_new: Some("it updates itself".into()),
        nothing_of_ours: true,
        ..Allowed::default()
    };
    let end = it.reports("a").await.pop().unwrap();
    assert_eq!(end["failure"], "owner");
    it.until(|o| o.polls.last().unwrap()["runs"] == "b").await;
    sleep(Duration::from_millis(500)).await;
    let last = it.office.lock().polls.last().unwrap()["runs"].clone();
    assert_eq!(last, "b");
}

/// Something else waits for the end of all programs: those that have none go on elsewhere, and no other comes.
#[tokio::test]
async fn what_never_ends_makes_way() {
    let ends = || order("b", "web", json!({"ends_after_secs": 3600}));
    let orders = vec![
        order("a", "web", json!({})),
        ends(),
        order("c", "iogrid.org/ai/words", json!({})),
    ];
    let it = begin(Duration::ZERO, with(orders)).await;
    let ready = |o: &Office| o.reports.iter().filter(|r| r.1["stage"] == "ready").count();
    it.until(|o| ready(o) == 3).await;
    let asks = |o: &Office| o.polls.last().unwrap().get("program_stays").cloned();
    assert_eq!(asks(&it.office.lock()), None);
    *it.allowed.lock() = Allowed {
        nothing_that_stays: true,
        ..Allowed::default()
    };
    let end = json!({"status": "failed", "exit_code": -1, "failure": "owner"});
    assert_eq!(it.reports("a").await.last(), Some(&end));
    it.until(|o| o.polls.last().unwrap()["runs"] == "b,c").await;
    assert_eq!(asks(&it.office.lock()).as_deref(), Some("false"));

    // A service that does not know this yet sends one, and gets it back at once. So does one that would hold up a
    // build for hours.
    let more = [
        order("d", "web", json!({})),
        order("f", "web", json!({"ends_after_secs": 3601})),
        order("e", "web", json!({"ends_after_secs": 3600})),
    ];
    it.office.lock().orders.extend(more);
    let mut back = end;
    back["retry"] = true.into();
    for one in ["d", "f"] {
        assert_eq!(it.reports(one).await, [back.clone()], "{one}");
    }
    it.until(|o| ready(o) == 4).await;
    it.until(|o| o.polls.last().unwrap()["runs"] == "b,c,e")
        .await;
}

#[tokio::test]
async fn without_its_line_it_takes_nothing() {
    let it = begin(Duration::ZERO, Office::default()).await;
    it.line.send_replace(false);
    it.until(|o| o.polls.last().is_some_and(|p| p["program_cpus"] == "0"))
        .await;
    it.office.lock().orders = vec![order("a", "web", json!({}))];
    it.line.send_replace(true);
    it.until(|o| o.reports.iter().any(|(_, b)| b["stage"] == "ready"))
        .await;
}

/// The service is away when a program ends. Until it hears of the end, no question names the program, and the report
/// says how long ago it was.
#[tokio::test]
async fn an_end_that_is_heard_late() {
    let it = begin(Duration::ZERO, with(vec![order("a", "web", json!({}))])).await;
    it.until(|o| o.reports.iter().any(|(_, b)| b["stage"] == "ready"))
        .await;
    let asked = it.office.lock().polls.len();
    it.until(|o| o.polls.len() > asked).await;
    assert_eq!(it.office.lock().polls.last().unwrap()["runs"], "a");

    it.office.lock().gone = true;
    *it.allowed.lock() = Allowed {
        nothing_at_all: true,
        ..Allowed::default()
    };
    it.until(|o| o.polls.last().unwrap()["runs"].is_empty())
        .await;
    let since = Instant::now();
    sleep(Duration::from_secs(3)).await;
    it.office.lock().gone = false;
    let end = it.with_ago("a").await.pop().unwrap();
    let heard = since.elapsed().as_secs();
    let ago = end["ended_secs_ago"].as_u64().unwrap();
    assert!((2..=heard + 20).contains(&ago), "{end} after {heard} s");
    assert_eq!(end["failure"], "owner");
}

#[test]
fn a_late_report_is_that_of_the_contract() {
    let all: Value = serde_json::from_str(include_str!(
        "../../../../../docs/contracts/programs-v1/vectors.json"
    ))
    .unwrap();
    let late_ones = all["late"].as_array().unwrap();
    assert!(!late_ones.is_empty());
    for v in late_ones {
        let ago = Duration::from_secs(v["ago"].as_u64().unwrap());
        assert_eq!(late(&v["end"], ago), v["body"]);
    }
}

#[tokio::test]
async fn an_attempt_that_nobody_here_knows_is_reported_as_over() {
    let office = Office {
        active: Some(vec!["old".into()]),
        ..Office::default()
    };
    let it = begin(Duration::ZERO, office).await;
    let reports = it.reports("old").await;
    assert_eq!(
        reports,
        [json!({"status": "failed", "exit_code": -1, "failure": "owner"})]
    );
}

#[tokio::test]
async fn when_this_program_ends_nothing_is_left() {
    let it = begin(Duration::ZERO, with(vec![order("a", "web", json!({}))])).await;
    it.until(|o| o.reports.iter().any(|(_, b)| b["stage"] == "ready"))
        .await;
    it.end.send_replace(true);
    timeout(Duration::from_secs(20), it.work)
        .await
        .unwrap()
        .unwrap();
    assert!(it.place.leftovers().await.unwrap().is_empty());
    assert_eq!(
        it.office.lock().reports.last().unwrap().1["failure"],
        "owner"
    );
}

#[test]
fn a_letter_waits_for_its_rest() {
    let euro = "\u{20ac}".as_bytes();
    let mut written = Written::default();
    written.add(b"5 ", 2);
    written.add(&euro[..2], 4);
    let (text, used) = written.part(false);
    assert_eq!((text.as_str(), used), ("5 ", 2));
    written.forget(&text, used);
    assert_eq!(written.part(false).0, "");
    written.add(&euro[2..], 5);
    written.add(b"\n\xff", 7);
    let (text, used) = written.part(false);
    assert_eq!((text.as_str(), used), ("\u{20ac}\n\u{fffd}", 5));
    written.forget(&text, used);
    // It counts the text, as the service does.
    assert_eq!(written.before, 2 + 3 + 1 + 3);

    // Whatever is left at the end goes, and a long log goes in parts that fit together.
    written.add(&euro[..1], 8);
    assert_eq!(written.part(true).0, "\u{fffd}");
    let mut long = Written::default();
    long.add(&euro.repeat(BYTES / 2), 0);
    let mut all = String::new();
    loop {
        let (text, used) = long.part(true);
        if text.is_empty() {
            break;
        }
        assert_eq!(long.before, all.len() as u64);
        long.forget(&text, used);
        all += &text;
    }
    assert_eq!(all.as_bytes(), euro.repeat(BYTES / 2));
}

/// What the numbers of an order for one of our own models say does not matter, and its name does.
#[test]
fn our_own_models_go_by_their_name() {
    let order = |image: &str| -> Order {
        serde_json::from_value(order(
            "a",
            image,
            json!({"processor": "arm64", "cpus": 4, "arguments": []}),
        ))
        .unwrap()
    };
    let mut offer = nothing();
    offer.ai = vec!["zonos3-mini".into()];
    assert!(fits(&order("iogrid.org/ai/zonos3-mini"), &offer));
    for no in [
        "iogrid.org/ai/pip",
        "iogrid.org/ai/",
        "iogrid.org/ai/zonos3-mini/x",
        "zonos3-mini",
    ] {
        assert!(!fits(&order(no), &offer), "{no}");
    }
}
