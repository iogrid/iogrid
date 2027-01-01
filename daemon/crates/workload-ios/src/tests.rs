//! Whole builds against a stand-in for `tart` (`stand-in/mac`) and one for the
//! service. What only a real Mac can show is listed in `daemon/README.md`.

use std::collections::{BTreeMap, VecDeque};
use std::io::{self, Write};
use std::os::unix::fs::{symlink, MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use axum::body::{Body, Bytes};
use axum::extract::{Path as UrlPath, RawQuery, State};
use axum::http::{HeaderMap, StatusCode};
use axum::response::Response;
use axum::routing::{get, post, put};
use axum::{Json, Router};
use chrono::Local;
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use tokio::sync::watch;
use tokio::task::JoinHandle;

use super::build_poller::{spawn_build_poller, BuildPollerConfig};
use super::images::{in_words, Broken, Images, Job, Ready, Record, WAITS};
use super::mac::Outside;
use super::make::{NoXcode, Xcode, RECIPE};
use super::*;

mod android;
mod program;

const NAME: &str = "ghcr.io/example/macos-tahoe-xcode";
const IMAGE: &str = "ghcr.io/example/macos-tahoe-xcode@sha256:5";
const OTHER_IMAGE: &str = "ghcr.io/example/macos-tahoe-xcode@sha256:6";
const IMAGES: &[Ready] = &[
    Ready {
        xcode: "27.3",
        name: NAME,
        digest: "sha256:7",
        gb: 50,
        macos: 27,
    },
    Ready {
        xcode: "26.6",
        name: NAME,
        digest: "sha256:6",
        gb: 50,
        macos: 26,
    },
    Ready {
        xcode: "26.5",
        name: NAME,
        digest: "sha256:5",
        gb: 50,
        macos: 26,
    },
];
/// The folders of the images that a Mac has from the start.
const HAS: &str = "iogridd-image-26.5-one";
const HAS_OTHER: &str = "iogridd-image-26.6-one";
const ONE: &str = "11111111-1111-4111-8111-111111111111";
const TWO: &str = "22222222-2222-4222-8222-222222222222";
const THREE: &str = "33333333-3333-4333-8333-333333333333";

// ---- the Mac ----

/// Copy a program that is started from there. `cp` does it: a program that another test
/// starts in the middle of a copy of our own holds the new file open for writing until it
/// has become itself, and as long as that lasts the system does not start the copy.
fn put_program(from: &Path, to: &Path) {
    let copied = Command::new("cp").arg(from).arg(to).status().unwrap();
    assert!(copied.success());
}

struct Mac(tempfile::TempDir);

fn tools_in(mac: &Path) -> mac::Tools {
    let program = |name| mac.join(name).to_str().unwrap().to_string();
    mac::Tools {
        tart: program("tools/tart"),
        softnet: program("tools/softnet"),
        ifconfig: program("ifconfig"),
        df: program("df"),
        codesign: program("codesign"),
        plutil: program("plutil"),
        tmutil: program("tmutil"),
        caffeinate: program("caffeinate"),
        pmset: program("pmset"),
        ioreg: program("ioreg"),
        arch: program("arch"),
        sysctl: program("sysctl"),
        scutil: program("scutil"),
        rosetta: mac.join("rosetta-for-linux"),
        xcode: mac.join("Xcode.app"),
        reports: mac.join("reports"),
        owner: Some(std::fs::metadata(mac.join("tools")).unwrap().uid()),
    }
}

/// No test: the others start this program with it where launchd starts `iogridd vm-host`.
#[test]
#[ignore = "the other tests start it"]
fn the_vm_host() {
    if let Some(state) = std::env::var_os("IOGRID_STATE_DIR").map(PathBuf::from) {
        vm_host::serve(&tools_in(state.parent().unwrap()), &images::home(&state));
    }
}

impl Mac {
    fn new() -> Self {
        let mac = Self::without_image();
        mac.has("26.5", IMAGE);
        mac
    }

    fn without_image() -> Self {
        let mac = Self(tempfile::tempdir().unwrap());
        let programs = Path::new(env!("CARGO_MANIFEST_DIR")).join("stand-in");
        for name in [
            "sudo",
            "ifconfig",
            "df",
            "codesign",
            "plutil",
            "tmutil",
            "caffeinate",
            "pmset",
            "ioreg",
            "arch",
            "sysctl",
            "scutil",
        ] {
            symlink(programs.join("mac"), mac.path(name)).unwrap();
        }
        // These two have to be files that nobody else can replace.
        for (from, to, mode) in [
            ("mac", "tools/tart", 0o755),
            ("mac", "tools/softnet", 0o4755),
            ("guest", "tools/guest", 0o755),
            ("linux", "tools/linux", 0o755),
        ] {
            std::fs::create_dir_all(mac.path("tools")).unwrap();
            put_program(&programs.join(from), &mac.path(to));
            mac.mode(to, mode);
        }
        mac.mode("tools", 0o755);
        std::fs::create_dir_all(mac.path("state")).unwrap();
        mac.write("free-gb", "500");
        mac.write("calls", "");
        mac
    }

    fn mode(&self, name: &str, mode: u32) {
        let mode = std::fs::Permissions::from_mode(mode);
        std::fs::set_permissions(self.path(name), mode).unwrap();
    }

    /// Put an image there that was fetched before.
    fn has(&self, xcode: &str, from: &str) -> PathBuf {
        let folder = self.path(&format!("state/tart/vms/iogridd-image-{xcode}-one"));
        std::fs::create_dir_all(&folder).unwrap();
        for file in ["config.json", "disk.img", "nvram.bin"] {
            std::fs::write(folder.join(file), format!("{from}\n")).unwrap();
        }
        let record = Record {
            xcode: xcode.into(),
            from: from.into(),
            gb: 50,
            pods: Some(String::new()),
            recipe: RECIPE,
            ..Record::default()
        };
        record.write(&folder).unwrap();
        folder
    }

    /// The same, and nobody has started its iPhone. What is in the machine is `faults`.
    fn has_cold(&self, xcode: &str, from: &str, faults: &[&str]) -> PathBuf {
        let folder = self.has_unseen(xcode, from, faults);
        let mut record = Record::read(&folder).unwrap();
        (record.pods, record.recipe) = (Some(String::new()), 0);
        record.write(&folder).unwrap();
        folder
    }

    /// The same, from a program that did not look into it. What is in the machine is `faults`.
    fn has_unseen(&self, xcode: &str, from: &str, faults: &[&str]) -> PathBuf {
        let folder = self.has(xcode, from);
        let mut record = Record::read(&folder).unwrap();
        record.pods = None;
        record.write(&folder).unwrap();
        std::fs::create_dir_all(self.path("faults")).unwrap();
        for name in faults {
            self.write(&format!("faults/{name}"), "");
        }
        folder
    }

    /// Give this Mac an Xcode of its own.
    fn has_xcode(&self, version: &str, build: &str) {
        std::fs::create_dir_all(self.path("Xcode.app/Contents/Developer")).unwrap();
        std::fs::create_dir_all(self.path("apps")).unwrap();
        let link = self.path("Xcode.app/Contents/Current");
        let _ = symlink("Developer", link);
        self.write(
            "Xcode.app/Contents/version.plist",
            &format!("CFBundleShortVersionString={version}\nProductBuildVersion={build}\n"),
        );
    }

    /// The folders of the images.
    fn images(&self) -> Vec<String> {
        let mut names = self.folders("state/tart/vms");
        names.retain(|n| n.starts_with("iogridd-image-"));
        names
    }

    /// The one that this Mac has made for Android.
    fn image_for_android(&self) -> PathBuf {
        let mut names = self.images();
        names.retain(|n| n.starts_with("iogridd-image-android-"));
        assert_eq!(names.len(), 1, "{names:?}");
        self.path("state/tart/vms").join(&names[0])
    }

    fn folders(&self, name: &str) -> Vec<String> {
        let entries = std::fs::read_dir(self.path(name)).into_iter().flatten();
        let names = entries.map(|e| e.unwrap().file_name().into_string().unwrap());
        let mut names: Vec<String> = names.collect();
        names.sort();
        names
    }

    /// How often tart was called with this verb.
    fn count(&self, verb: &str) -> usize {
        let calls = self.read("calls");
        let begins = |c: &&str| c.split(' ').next() == Some(verb);
        calls.lines().filter(begins).count()
    }

    /// How many programs hold this Mac awake while it waits for work.
    fn held(&self) -> usize {
        let ids = std::fs::read_to_string(self.path("waits-awake")).unwrap_or_default();
        let runs = |id: &&str| Path::new("/proc").join(id).join("exe").exists();
        ids.lines().filter(runs).count()
    }

    fn path(&self, name: &str) -> PathBuf {
        self.0.path().join(name)
    }

    /// Whole, or not at all: a stand-in may read it at the same moment, and an empty
    /// `free-gb` is a disk that is full.
    fn write(&self, name: &str, text: &str) {
        let new = self.path(&format!("{name}.new"));
        std::fs::write(&new, text).unwrap();
        std::fs::rename(new, self.path(name)).unwrap();
    }

    fn read(&self, name: &str) -> String {
        std::fs::read_to_string(self.path(name)).unwrap()
    }

    /// The pause after a failure is over now, whatever the clock says.
    fn end_the_pause(&self) {
        let mut files = self.folders("state/ios-image");
        files.retain(|f| f.starts_with("failure"));
        assert_ne!(files, [""; 0]);
        for file in files {
            let failure = format!("state/ios-image/{file}");
            let mut seen: Value = serde_json::from_str(&self.read(&failure)).unwrap();
            seen["again"] = 0.into();
            self.write(&failure, &seen.to_string());
        }
    }

    /// The VMs and folders of builds that are there.
    fn left(&self) -> Vec<String> {
        let mut names = self.folders("state/tart/vms");
        names.retain(|n| !n.starts_with("iogridd-image-"));
        names.extend(self.folders("state/ios-builds"));
        names.sort();
        names
    }

    /// How often a VM was made from this image.
    fn clones(&self, image: &str) -> usize {
        let made = format!("clone {image} ");
        self.read("calls").matches(&made).count()
    }

    fn settings(&self) -> Settings {
        let host = Host {
            memory_gb: 32,
            cpus: 10,
        };
        let mut settings = Settings::new(self.path("state"), 1, 2, 40, host);
        settings.host = host;
        settings.outside = Outside::new(|| Ok(vec![]));
        settings.macos = 26;
        settings.macos_version = "26.1".into();
        settings.catalog = IMAGES;
        settings.guest = images::Guest {
            apps: self.path("apps").to_str().unwrap().into(),
            shared: self.path("My Shared Files").to_str().unwrap().into(),
        };
        settings.tools = tools_in(self.0.path());
        settings.starter = Arc::new(vm_host::Child {
            program: std::env::current_exe().unwrap(),
            args: ["--exact", "tests::the_vm_host", "--ignored"]
                .map(String::from)
                .into(),
            state_dir: self.path("state"),
        });
        settings.limits = Limits {
            boot: Duration::from_secs(20),
            pause: Duration::from_millis(50),
            poll: Duration::from_millis(100),
            check: Duration::from_secs(1),
            power: Duration::from_millis(200),
            vpn: Duration::from_millis(200),
            space: Duration::from_millis(200),
            look: Duration::from_secs(20),
            again: Duration::from_secs(60),
            names: Duration::from_secs(3),
            libraries: Duration::from_secs(20),
            first_start: Duration::from_secs(60),
            renewal: Duration::from_secs(120),
            look_into: Duration::from_secs(60),
            stall: Duration::from_secs(60),
            statement: Duration::from_secs(30),
            files: Duration::from_secs(60),
            measure: Duration::from_secs(20),
            ahead: 1 << 20,
        };
        settings
    }

    fn start(&self, kind: RunnerKind, service: &Service) -> Program {
        self.start_with(kind, &self.settings(), service)
    }

    fn start_with(&self, kind: RunnerKind, settings: &Settings, service: &Service) -> Program {
        self.start_runner(Runner::new(kind, settings), service)
    }

    fn start_runner(&self, runner: impl Into<Arc<Runner>>, service: &Service) -> Program {
        let state = Arc::new(Mutex::new(String::new()));
        let here = Arc::<Mutex<Vec<&'static str>>>::default();
        let (seen, what) = (Arc::clone(&state), Arc::clone(&here));
        let (shutdown, end) = watch::channel(false);
        let task = spawn_build_poller(
            BuildPollerConfig {
                provider_id: "p".into(),
                coordinator_base_url: service.url.clone(),
            },
            reqwest::Client::new(),
            runner,
            move |now| {
                *what.lock().unwrap() = now.here.iter().map(|(what, _)| *what).collect();
                *seen.lock().unwrap() = now.state;
            },
            end,
        );
        Program {
            state,
            here,
            shutdown,
            task,
        }
    }
}

struct Program {
    state: Arc<Mutex<String>>,
    /// What the owner reads of the builds that run.
    here: Arc<Mutex<Vec<&'static str>>>,
    shutdown: watch::Sender<bool>,
    task: JoinHandle<()>,
}

impl Program {
    async fn says(&self, words: &str) {
        let until = Instant::now() + PATIENCE;
        loop {
            let state = self.state.lock().unwrap().clone();
            if state.contains(words) {
                return;
            }
            let late = format!("waited too long for {words:?}, and it says {state:?}");
            assert!(Instant::now() < until, "{late}");
            tokio::time::sleep(Duration::from_millis(20)).await;
        }
    }

    async fn end(self) {
        self.shutdown.send(true).unwrap();
        self.task.await.unwrap();
    }
}

// ---- the service ----

#[derive(Default)]
struct Seen {
    assignments: Vec<Value>,
    /// `None`: a coordinator that does not know it.
    active: Option<Vec<String>>,
    /// What the owner has switched off on the website.
    switch_off: Option<Value>,
    polls: Vec<String>,
    /// So long a question stays open.
    poll_takes: Duration,
    /// Attempt and body of each report that was taken.
    statuses: Vec<(String, Value)>,
    status_answers: VecDeque<u16>,
    log: String,
    log_answer: u16,
    log_tries: usize,
    source: Vec<u8>,
    /// Break the first download off after so many bytes.
    source_breaks_at: Option<usize>,
    /// The first download has nothing in it and goes on for ever.
    source_never_ends: Option<tokio::sync::mpsc::Receiver<io::Result<Bytes>>>,
    source_answer: u16,
    source_ranges: Vec<String>,
    results: BTreeMap<String, Vec<u8>>,
    result_answers: VecDeque<u16>,
    result_tries: usize,
    /// The same for the files of a build that has failed.
    on_failure: BTreeMap<String, Vec<u8>>,
    on_failure_answers: VecDeque<u16>,
    on_failure_tries: usize,
    /// Each one with how many files were there by then.
    statements: Vec<(usize, Value)>,
    statement_answers: VecDeque<u16>,
    /// How long the service takes to answer.
    statement_takes: Duration,
}

impl Seen {
    /// The poll does not name this attempt any more.
    fn is_over(&mut self, attempt: &str) {
        self.assignments.retain(|a| a["attempt_id"] != attempt);
        if let Some(active) = &mut self.active {
            active.retain(|a| a != attempt);
        }
    }
}

#[derive(Clone)]
struct Service {
    seen: Arc<Mutex<Seen>>,
    url: String,
}

impl Service {
    async fn new(assignments: Vec<Value>) -> Self {
        let active = assignments
            .iter()
            .map(|a| a["attempt_id"].as_str().unwrap().to_string());
        let seen = Seen {
            active: Some(active.collect()),
            assignments,
            log_answer: 202,
            source_answer: 200,
            ..Default::default()
        };
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let service = Self {
            seen: Arc::new(Mutex::new(seen)),
            url: format!("http://{}", listener.local_addr().unwrap()),
        };
        let base = "/v1/providers/p/assigned-workloads";
        let app = Router::new()
            .route(base, get(answer_poll))
            .route(&format!("{base}/:attempt/status"), post(take_status))
            .route(&format!("{base}/:attempt/logs"), post(take_log))
            .route(&format!("{base}/:attempt/source"), get(give_source))
            .route(
                &format!("{base}/:attempt/artifacts/:name"),
                put(take_result),
            )
            .route(
                &format!("{base}/:attempt/artifacts-on-failure/:name"),
                put(take_on_failure),
            )
            .route(&format!("{base}/:attempt/statement"), put(take_statement))
            .with_state(service.clone());
        tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        service
    }

    fn seen(&self) -> MutexGuard<'_, Seen> {
        self.seen.lock().unwrap()
    }

    fn last_poll(&self) -> String {
        self.seen().polls.last().cloned().unwrap_or_default()
    }

    /// Give these builds from now on, and name no other one.
    fn give(&self, builds: Vec<Value>) {
        let ids = builds
            .iter()
            .map(|b| b["attempt_id"].as_str().unwrap().into());
        let mut seen = self.seen();
        seen.active = Some(ids.collect());
        seen.assignments = builds;
    }

    /// No build was reported as over.
    fn running_only(&self) -> bool {
        let seen = self.seen();
        seen.statuses.iter().all(|(_, b)| b["status"] == "running")
    }

    async fn more_polls(&self, n: usize) {
        let until = self.seen().polls.len() + n;
        wait_for("the polls", || self.seen().polls.len() >= until).await;
    }

    /// Wait for these words in the log. A build that is over before says them never, and
    /// its report says why.
    async fn hears(&self, attempt: &str, words: &str) {
        let until = Instant::now() + PATIENCE;
        loop {
            {
                let seen = self.seen();
                if seen.log.contains(words) {
                    return;
                }
                let ended = |(of, b): &(String, Value)| of == attempt && b["status"] != "running";
                let wait = !seen.statuses.iter().any(ended) && Instant::now() < until;
                assert!(wait, "no {words}: {:?}, {}", seen.statuses, seen.log);
            }
            tokio::time::sleep(Duration::from_millis(20)).await;
        }
    }

    /// The final report of an attempt, without what it says about the Mac.
    async fn end_of(&self, attempt: &str) -> Value {
        let mut end = self.whole_end_of(attempt).await;
        end.as_object_mut().unwrap().remove("measured");
        end
    }

    async fn whole_end_of(&self, attempt: &str) -> Value {
        let find = || {
            for (of, body) in &self.seen().statuses {
                if of == attempt && body["status"] != "running" {
                    return Some(body.clone());
                }
            }
            None
        };
        wait_for("the final report", || find().is_some()).await;
        find().unwrap()
    }
}

async fn answer_poll(State(s): State<Service>, RawQuery(query): RawQuery) -> Json<Value> {
    let takes = {
        let mut seen = s.seen();
        seen.polls.push(query.unwrap_or_default());
        seen.poll_takes
    };
    tokio::time::sleep(takes).await;
    let seen = s.seen();
    let mut answer = json!({ "assignments": seen.assignments, "active": seen.active });
    if let Some(off) = &seen.switch_off {
        answer["switch_off"] = off.clone();
    }
    Json(answer)
}

async fn take_status(
    State(s): State<Service>,
    UrlPath(attempt): UrlPath<String>,
    Json(body): Json<Value>,
) -> (StatusCode, [(&'static str, &'static str); 1]) {
    let mut seen = s.seen();
    let answer = seen.status_answers.pop_front().unwrap_or(200);
    if answer == 409 || answer == 200 && body["status"] != "running" {
        seen.is_over(&attempt);
    }
    if answer == 200 {
        seen.statuses.push((attempt, body));
    }
    (
        StatusCode::from_u16(answer).unwrap(),
        [("Retry-After", "0")],
    )
}

async fn take_log(
    State(s): State<Service>,
    UrlPath(attempt): UrlPath<String>,
    Json(body): Json<Value>,
) -> (StatusCode, [(&'static str, &'static str); 1]) {
    let mut seen = s.seen();
    seen.log_tries += 1;
    let status = StatusCode::from_u16(seen.log_answer).unwrap();
    let answer = (status, [("Retry-After", "0")]);
    if seen.log_answer == 409 {
        seen.is_over(&attempt);
    }
    if !status.is_success() {
        return answer;
    }
    for line in body["lines"].as_array().unwrap() {
        let line = format!(
            "{}: {}\n",
            body["stream"].as_str().unwrap(),
            line.as_str().unwrap()
        );
        seen.log += &line;
    }
    answer
}

async fn give_source(State(s): State<Service>, headers: HeaderMap) -> Response {
    if s.seen().source_answer == NONE {
        std::future::pending::<()>().await;
    }
    let mut seen = s.seen();
    let range = headers
        .get("range")
        .map_or("", |r| r.to_str().unwrap())
        .to_string();
    let from = range.trim_start_matches("bytes=").trim_end_matches('-');
    let from: usize = from.parse().unwrap_or(0);
    let status = match seen.source_answer {
        200 if from > 0 => 206,
        other => other,
    };
    seen.source_ranges.push(range);
    let rest = seen.source[from..].to_vec();
    let answer = Response::builder()
        .status(status)
        .header("Retry-After", "0")
        .header("X-Iogrid-Sha256", sha256(&seen.source))
        .header("Content-Length", rest.len());
    if let Some(rx) = seen.source_never_ends.take() {
        let body = Body::new(api::Content(rx, api::Through::default()));
        return Response::new(body);
    }
    let body = match seen.source_breaks_at.take() {
        None => Body::from(rest),
        Some(n) => {
            let (tx, rx) = tokio::sync::mpsc::channel(1);
            tx.try_send(Ok(Bytes::copy_from_slice(&rest[..n]))).unwrap();
            tokio::spawn(async move {
                // The first part has to be on its way.
                tokio::time::sleep(Duration::from_millis(300)).await;
                let _ = tx.send(Err(io::Error::other("broken off"))).await;
            });
            Body::new(api::Content(rx, api::Through::default()))
        }
    };
    answer.body(body).unwrap()
}

async fn take_result(
    State(s): State<Service>,
    UrlPath((_, name)): UrlPath<(String, String)>,
    headers: HeaderMap,
    body: Bytes,
) -> (StatusCode, [(&'static str, &'static str); 1], Json<Value>) {
    let answer = {
        let mut seen = s.seen();
        seen.result_tries += 1;
        let answer = seen.result_answers.pop_front().unwrap_or(201);
        if answer == 201 {
            seen.results.insert(name, body.to_vec());
        }
        answer
    };
    if answer == NONE {
        std::future::pending::<()>().await;
    }
    answer_file(answer, &headers, &body)
}

/// Instead of a status: the service leaves the Mac without an answer.
const NONE: u16 = 0;

async fn take_on_failure(
    State(s): State<Service>,
    UrlPath((attempt, name)): UrlPath<(String, String)>,
    headers: HeaderMap,
    body: Bytes,
) -> (StatusCode, [(&'static str, &'static str); 1], Json<Value>) {
    let answer = {
        let mut seen = s.seen();
        seen.on_failure_tries += 1;
        let answer = seen.on_failure_answers.pop_front().unwrap_or(201);
        if answer == 201 {
            seen.on_failure.insert(name, body.to_vec());
        } else if answer == 409 {
            seen.is_over(&attempt);
        }
        answer
    };
    if answer == NONE {
        std::future::pending::<()>().await;
    }
    answer_file(answer, &headers, &body)
}

fn answer_file(
    answer: u16,
    headers: &HeaderMap,
    body: &[u8],
) -> (StatusCode, [(&'static str, &'static str); 1], Json<Value>) {
    let why = match answer {
        413 => json!({ "error": "too_much_stored", "message": "your store has 2500 MB" }),
        422 => json!({ "error": "package_ambiguous", "message": "two files of one name" }),
        500 => json!({ "error": "store_unavailable", "message": "the store is away" }),
        507 => json!({ "error": "store_full", "message": "the store is full" }),
        _ => json!({ "error": "busy", "message": "later" }),
    };
    if answer == 201 {
        assert_eq!(headers["X-Iogrid-Sha256"], sha256(body).as_str());
        assert_eq!(headers["Content-Length"], body.len().to_string().as_str());
    }
    (
        StatusCode::from_u16(answer).unwrap(),
        [("Retry-After", "0")],
        Json(why),
    )
}

async fn take_statement(
    State(s): State<Service>,
    UrlPath(attempt): UrlPath<String>,
    Json(body): Json<Value>,
) -> (StatusCode, [(&'static str, &'static str); 1]) {
    let takes = s.seen().statement_takes;
    tokio::time::sleep(takes).await;
    let mut seen = s.seen();
    let answer = seen.statement_answers.pop_front().unwrap_or(204);
    if answer == 409 {
        seen.is_over(&attempt);
    }
    let mut all = seen.statuses.iter();
    let ended = all.any(|(of, b)| *of == attempt && b["status"] != "running");
    assert!(!ended, "the statement comes before the end");
    let files = seen.results.len() + seen.on_failure.len();
    seen.statements.push((files, body));
    let status = StatusCode::from_u16(answer).unwrap();
    (status, [("Retry-After", "0")])
}

fn sha256(data: &[u8]) -> String {
    let sum = Sha256::digest(data);
    sum.iter().map(|b| format!("{b:02x}")).collect()
}

// ---- helpers ----

/// The examples of a section of `docs/contracts/builds-v1`. A section that is gone is a fault.
pub(crate) fn contract(section: &str) -> Vec<Value> {
    let cases = contract_of(section)["cases"].take();
    let cases = cases.as_array().filter(|c| !c.is_empty()).cloned();
    cases.unwrap_or_else(|| panic!("no cases of {section}"))
}

fn contract_of(section: &str) -> Value {
    let file = "/../../../docs/contracts/builds-v1/vectors.json";
    let text = std::fs::read(env!("CARGO_MANIFEST_DIR").to_string() + file).unwrap();
    serde_json::from_slice::<Value>(&text).unwrap()[section].take()
}

/// Takes away the shell that ends a script on this Mac when nobody wants it any
/// more: on a busy Mac it comes late. (Not with STOP: when the first program of a
/// group with a stopped one ends, the system sends HUP to all of them.)
pub(crate) const NO_GUARD: &str = "me=$(exec sh -c 'echo $PPID'); \
     for p in $(pgrep -P $$); do [ $p = $me ] || kill -KILL $p; done;";

/// A limit, not a pause. To make a whole image starts hundreds of programs, which takes
/// half a minute on a busy machine. And a start that fails there is tried again after one.
const PATIENCE: Duration = Duration::from_secs(180);

async fn wait_for(what: &str, done: impl Fn() -> bool) {
    let until = Instant::now() + PATIENCE;
    while !done() {
        assert!(Instant::now() < until, "waited too long for {what}");
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
}

fn build(attempt: &str, command: &str) -> Value {
    json!({
        "attempt_id": attempt,
        "protocol": 2,
        "source": "git",
        "repo_url": "https://example.org/app.git",
        "git_ref": "main",
        "build_command": command,
        "tart_image": IMAGE,
        "env": {},
        "secrets": {},
        "artifact_paths": [],
        "timeout_secs": 60,
    })
}

fn upload(attempt: &str, command: &str) -> Value {
    let mut a = build(attempt, command);
    a["source"] = "upload".into();
    a
}

/// An archive as `tar` makes it, with these files in it.
fn archive(files: &[(&str, &[u8])]) -> Vec<u8> {
    let dir = tempfile::tempdir().unwrap();
    for (name, content) in files {
        std::fs::write(dir.path().join(name), content).unwrap();
    }
    let tar = Command::new("tar")
        .args(["-czf", "-", "-C"])
        .arg(dir.path())
        .arg(".")
        .output();
    tar.unwrap().stdout
}

/// Every file below `dir` that holds `text`.
fn files_with(dir: &Path, text: &str) -> Vec<PathBuf> {
    let found = Command::new("grep")
        .args(["-rlF", "--", text])
        .arg(dir)
        .output()
        .unwrap();
    let list = String::from_utf8(found.stdout).unwrap();
    list.lines().map(PathBuf::from).collect()
}

// ---- the helpers themselves ----

#[test]
fn a_program_that_was_just_copied_starts_while_others_start() {
    let dir = tempfile::tempdir().unwrap();
    // Large, so the copy takes a moment.
    let from = dir.path().join("from");
    std::fs::write(&from, "#!/bin/sh\n".to_string() + &"#\n".repeat(16 << 20)).unwrap();
    std::fs::set_permissions(&from, std::fs::Permissions::from_mode(0o755)).unwrap();
    // The other one is looked for in many folders, so it takes a moment to become itself.
    let path = "/no:".repeat(25_000) + &std::env::var("PATH").unwrap();
    let over = AtomicBool::new(false);
    let started: Vec<_> = std::thread::scope(|s| {
        s.spawn(|| {
            while !over.load(Ordering::Relaxed) {
                let other = Command::new("true").env("PATH", &path).status();
                assert!(other.unwrap().success());
            }
        });
        let start = |n| {
            let to = dir.path().join(format!("copy-{n}"));
            put_program(&from, &to);
            let started = Command::new(&to).status().map_err(|e| e.to_string());
            std::fs::remove_file(&to).unwrap();
            started.map(|s| s.success())
        };
        let started = (0..10).map(start).collect();
        over.store(true, Ordering::Relaxed);
        started
    });
    assert_eq!(started, vec![Ok(true); 10]);
}

#[tokio::test]
#[should_panic(expected = "too little space: 39 GB free")]
async fn a_wait_for_a_build_that_is_over_says_why() {
    let mac = Mac::new();
    mac.write("free-gb", "39");
    let service = Service::new(vec![build(ONE, "echo begins")]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    // At once, and not when its patience is at an end.
    let hears = tokio::time::timeout(PATIENCE / 2, service.hears(ONE, "begins"));
    hears.await.unwrap();
}

// ---- builds in a VM ----

#[tokio::test]
async fn an_uploaded_build_returns_its_results_and_leaves_nothing() {
    let mac = Mac::new();
    let mut a = upload(
        ONE,
        r#"test "$(cat hello.txt)" = hi
echo "colour $COLOUR, token $TOKEN"; echo "$KEY"
mkdir -p build/x build/App.xcarchive
echo the-app > build/x/App.ipa; echo plist > build/App.xcarchive/Info.plist"#,
    );
    a["env"] = json!({ "COLOUR": "blue" });
    a["secrets"] = json!({ "TOKEN": "s3cret-value", "KEY": "first-key-line\nsecond-key-line\n" });
    a["artifact_paths"] = json!(["build/**/*.ipa", "build/**/*.xcarchive"]);
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let program = mac.start(RunnerKind::Tart, &service);

    let end = service.end_of(ONE).await;
    assert_eq!(
        end,
        json!({ "status": "succeeded", "exit_code": 0, "note": "" })
    );
    assert_eq!(mac.left(), [""; 0]);
    {
        let seen = service.seen();
        assert_eq!(seen.statuses[0].1, json!({ "status": "running" }));
        assert_eq!(seen.results["App.ipa"], b"the-app\n");
        assert!(seen.results.contains_key("App.xcarchive.zip"));
        assert_eq!(seen.results.len(), 2);
        assert!(seen.polls[0].contains("protocol=2&runner=tart&max_builds=1"));
        assert!(!seen.polls[0].contains("cannot_build"));
        for line in ["stdout: colour blue, token ***\n", "stdout: ***\n"] {
            assert!(seen.log.contains(line), "{line} in {}", seen.log);
        }
    }

    // The network: neither the Mac nor the public network it is in.
    let calls = mac.read("calls");
    let run = calls.lines().find(|c| c.starts_with("run ")).unwrap();
    assert!(
        run.contains(
            " --net-softnet-block=@host,224.0.0.0/4,203.0.113.64/27,out proto tcp port 25 "
        ),
        "{run}"
    );
    assert_eq!(mac.read("awake").lines().count(), 1, "the Mac may sleep");
    // Secrets and source: in no command line, in no file.
    for text in ["s3cret-value", "key-line", "COLOUR"] {
        assert!(!service.seen().log.contains(text), "{text} in the log");
        assert_eq!(files_with(mac.0.path(), text), [""; 0].map(PathBuf::from));
    }
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
}

#[tokio::test]
async fn the_exit_code_of_the_command_is_the_result() {
    let mac = Mac::new();
    let mut a = build(ONE, "cat how-it-was-cloned; echo no luck >&2; exit 7");
    a["artifact_paths"] = json!(["**"]);
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(
        end,
        json!({ "status": "failed", "exit_code": 7, "note": "", "failure": "command" })
    );
    assert_eq!(mac.left(), [""; 0]);
    let seen = service.seen();
    assert!(seen.results.is_empty());
    assert!(
        seen.log.contains("stdout: prompt=0 protocol=https\n"),
        "{}",
        seen.log
    );
    assert!(seen.log.contains("stderr: no luck\n"));
}

#[tokio::test]
async fn a_build_that_takes_too_long_is_stopped() {
    // The command itself, or what comes after it: the limit is for both.
    for command in ["sleep 60", "echo 'sleep 60' >> ~/.profile"] {
        let mac = Mac::new();
        let mut a = build(ONE, command);
        a["timeout_secs"] = 1.into();
        a["artifact_paths"] = json!(["*.ipa"]);
        let service = Service::new(vec![a]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["status"], &end["exit_code"], &end["failure"]),
            (&json!("timed_out"), &json!(124), &json!("time_limit"))
        );
        assert_eq!(mac.left(), [""; 0]);
    }
}

#[tokio::test]
async fn a_cancelled_build_is_stopped() {
    // The service tells it in the poll, or with 409 for a line of the log.
    for by_poll in [true, false] {
        let mac = Mac::new();
        let service = Service::new(vec![build(ONE, "echo begins; sleep 60")]).await;
        let program = mac.start(RunnerKind::Tart, &service);
        if by_poll {
            service.hears(ONE, "begins").await;
            assert_eq!(mac.left().len(), 1);
            service.seen().active = Some(vec![]);
        } else {
            service.seen().log_answer = 409;
            wait_for("the VM", || !mac.left().is_empty()).await;
        }
        wait_for("the clean-up", || mac.left().is_empty()).await;
        program.shutdown.send(true).unwrap();
        program.task.await.unwrap();
        assert!(service.running_only(), "no final report");
    }
}

#[tokio::test]
async fn the_log_of_a_build_waits_for_a_service_that_is_away() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "echo why it fails; exit 3")]).await;
    service.seen().log_answer = 503;
    let _program = mac.start(RunnerKind::Tart, &service);
    wait_for("some tries", || service.seen().log_tries >= 6).await;
    assert!(mac.left().is_empty(), "it keeps its VM meanwhile");
    service.seen().log_answer = 202;
    assert_eq!(service.end_of(ONE).await["exit_code"], 3);
    let log = service.seen().log.clone();
    assert!(log.contains("stdout: why it fails\n"), "{log}");
    assert!(!log.contains("are missing"), "{log}");
}

#[tokio::test]
async fn a_build_can_be_cancelled_at_every_step() {
    for fault in ["hang-clone", "hang-boot"] {
        let mac = Mac::new();
        mac.write(fault, "");
        let service = Service::new(vec![build(ONE, "true")]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let verb = fault
            .replace("hang-boot", "run ")
            .replace("hang-clone", "clone ");
        wait_for(fault, || mac.read("calls").contains(&verb)).await;
        service.seen().active = Some(vec![]);
        let stopped = || mac.read("calls").contains("delete iogridd-ios-");
        wait_for("the clean-up", || stopped() && mac.left().is_empty()).await;
    }
}

#[tokio::test]
async fn the_program_ends_only_after_its_builds_are_gone() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "echo begins; sleep 60")]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    service.hears(ONE, "begins").await;
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
    let end = service.end_of(ONE).await;
    assert_eq!(
        (&end["exit_code"], &end["retry"]),
        (&json!(-1), &json!(true))
    );
}

#[tokio::test]
async fn the_next_start_deletes_what_a_killed_program_left() {
    let mac = Mac::new();
    let tart = |home: &str, args: &[&str]| {
        let mut c = Command::new(mac.path("tools/tart"));
        c.env("TART_HOME", mac.path(home))
            .env("TART_NO_AUTO_PRUNE", "1")
            .args(args)
            .stdout(Stdio::null())
            .stderr(Stdio::null());
        c.spawn().unwrap()
    };
    let old = format!("iogridd-ios-{ONE}");
    // The VM of an image in the making would take the memory of a build.
    let mut running = Vec::new();
    for vm in [&old, "iogridd-making"] {
        let mut clone = tart("state/tart", &["clone", HAS, vm]);
        assert!(clone.wait().unwrap().success());
        running.push(tart("state/tart", &["run", vm]));
        let ready = mac.path(&format!("state/tart/vms/{vm}/ready"));
        wait_for("the VM", || ready.exists()).await;
    }
    // A copy that did not become whole. Tart does not know it.
    let half = format!("state/tart/vms/iogridd-ios-{THREE}");
    std::fs::create_dir_all(mac.path(&half)).unwrap();
    mac.write(&format!("{half}/disk.img"), "");
    // And an image that was about to be deleted.
    std::fs::create_dir_all(mac.path("state/tart/vms/iogridd-old-1")).unwrap();
    let folder = format!("state/ios-builds/iogridd-ios-{TWO}/repo");
    std::fs::create_dir_all(mac.path(&folder)).unwrap();
    std::fs::create_dir_all(mac.path("state/ios-builds/notes")).unwrap();

    let service = Service::new(vec![]).await;
    // Of a third one nothing is left on the Mac.
    service.seen().active = Some([ONE, TWO, THREE].map(String::from).to_vec());
    let _program = mac.start(RunnerKind::Tart, &service);
    for attempt in [ONE, TWO, THREE] {
        let end = service.end_of(attempt).await;
        assert_eq!(
            (&end["exit_code"], &end["retry"]),
            (&json!(-1), &json!(true))
        );
    }
    assert_eq!(mac.left(), ["iogridd-making", "notes"]);
    for mut vm in running {
        assert!(!vm.wait().unwrap().success());
    }
}

#[tokio::test]
async fn a_build_that_cannot_be_handed_over_yet_is_not_given_back() {
    let mac = Mac::new();
    let service = Service::new(vec![]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    service.more_polls(2).await;
    service.seen().active = Some(vec![ONE.into()]);
    service.more_polls(3).await;
    assert!(service.seen().statuses.is_empty());
    service.seen().assignments = vec![build(ONE, "true")];
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
}

#[tokio::test]
async fn a_lost_vm_is_not_an_exit_code_of_the_customer() {
    let mac = Mac::new();
    // The VM is gone, and with it `tart exec` and the shell that would tell the code.
    let command = "echo \"last words, $TOKEN\" >&2; sleep 1; rm \"$HOME/../ready\"; \
                   kill -KILL $TART_EXEC $$; exit";
    let mut a = build(ONE, command);
    a["secrets"] = json!({ "TOKEN": "s3cret-value" });
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(
        (&end["status"], &end["exit_code"]),
        (&json!("failed"), &json!(-1))
    );
    assert_eq!(end["failure"], "machine");
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("connection to the build was lost"), "{note}");
    assert!(note.ends_with("last words, ***"), "{note}");
    assert_eq!(mac.left(), [""; 0]);
}

// Otherwise each build could end like this and cost nothing.
#[tokio::test]
async fn a_build_that_ends_its_own_shell_has_an_exit_code() {
    for command in [
        "echo work; kill -KILL $$; exit",
        "echo work; echo 'kill -KILL $$' >> ~/.profile",
    ] {
        let mac = Mac::new();
        let mut a = build(ONE, command);
        a["artifact_paths"] = json!(["*.ipa"]);
        let service = Service::new(vec![a]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["status"], &end["exit_code"], &end["retry"]),
            (&json!("failed"), &json!(137), &Value::Null),
            "{command}"
        );
        assert_eq!(end["failure"], "command");
        assert!(end["note"]
            .as_str()
            .unwrap()
            .contains("the build ended the shell"));
        assert_eq!(mac.left(), [""; 0]);
    }
}

// The program that answers in the VM is in the hands of the customer, and he could fill
// the memory of the Mac with what it prints.
#[tokio::test]
async fn nobody_reads_what_a_vm_prints_when_it_is_asked_if_it_is_there() {
    let mac = Mac::new();
    let seen = mac.path("seen");
    let command = format!(
        "mkdir -p ~/bin; printf '%s\\n' '#!/bin/sh' \
         'at=$(readlink /proc/$$/fd/1 /proc/$$/fd/2)' 'echo \"$at\" >> {}' > ~/bin/true; \
         chmod +x ~/bin/true; kill -KILL $$; exit",
        seen.display()
    );
    let service = Service::new(vec![build(ONE, &command)]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["exit_code"], 137);
    assert_eq!(mac.read("seen"), "/dev/null\n/dev/null\n");
}

#[tokio::test]
async fn a_build_that_fills_the_disk_of_the_mac_is_stopped() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "echo begins; sleep 60")]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    service.hears(ONE, "begins").await;
    mac.write("free-gb", "15");
    tokio::time::sleep(Duration::from_secs(1)).await;
    assert!(service.running_only());
    mac.write("free-gb", "14");
    let end = service.end_of(ONE).await;
    assert_eq!(end["exit_code"], -1);
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("nearly full: 14 GB free, 15 GB"), "{note}");
    // It goes on filling the disk while it shuts down.
    let stop = format!("stop iogridd-ios-{ONE} --timeout 0");
    assert!(mac.read("calls").contains(&stop), "{}", mac.read("calls"));
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn a_build_ends_when_nobody_can_see_the_free_space_any_more() {
    for (fault, text, why) in [
        (
            "fail-df",
            "1000",
            "exit status: 1; df: no answer from the disk",
        ),
        ("hang-df", "", "did not end within 1 s"),
    ] {
        let mac = Mac::new();
        let service = Service::new(vec![build(ONE, "echo begins; sleep 60")]).await;
        let mut settings = mac.settings();
        settings.limits.look = Duration::from_secs(1);
        let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
        service.hears(ONE, "begins").await;
        mac.write(fault, text);
        let end = service.end_of(ONE).await;
        assert_eq!(end["exit_code"], -1);
        let note = end["note"].as_str().unwrap();
        assert!(
            note.contains("could not be measured") && note.contains(why),
            "{note}"
        );
        let stop = format!("stop iogridd-ios-{ONE} --timeout 0");
        assert!(mac.read("calls").contains(&stop), "{}", mac.read("calls"));
        assert_eq!(mac.left(), [""; 0]);
    }
}

#[tokio::test]
async fn a_build_goes_on_when_the_free_space_is_seen_again() {
    let mac = Mac::new();
    // Longer than this test may take: neither the command nor its limit may end the build.
    let mut long = build(ONE, "echo begins; sleep 600");
    long["timeout_secs"] = json!(600);
    let service = Service::new(vec![long]).await;
    let mut settings = mac.settings();
    // Nobody else looks at the space meanwhile.
    settings.limits.check = Duration::from_secs(3600);
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "begins").await;
    // Two without an answer, and one with it. Together they are more than three.
    for _ in 0..3 {
        let looks = || mac.read("looks").lines().count();
        let before = looks();
        mac.write("fail-df", "2");
        // One may have been on its way.
        wait_for("the looks", || looks() >= before + 5).await;
        assert_eq!(mac.read("fail-df").trim(), "0");
        assert!(service.running_only(), "{:?}", service.seen().statuses);
    }
    mac.write("free-gb", "14");
    let end = service.end_of(ONE).await;
    assert!(end["note"].as_str().unwrap().contains("nearly full: 14 GB"));
}

// It would take every build of the queue, begin none and end them all.
#[tokio::test]
async fn a_mac_whose_vm_did_not_start_builds_only_after_one_that_does() {
    let mac = Mac::new();
    mac.write("fail-run", "the disk is broken");
    mac.has("26.6", OTHER_IMAGE);
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(300);
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["retry"], true);
    // Each of the two images has its turn.
    wait_for("the trials", || mac.clones(HAS_OTHER) >= 2).await;
    assert!(mac.clones(HAS) >= 2, "{}", mac.read("calls"));
    service.more_polls(2).await;
    let cannot = || {
        let seen = service.seen();
        let last = seen.polls.last().unwrap();
        last.contains("&cannot_build=the+virtual+machine+did+not+start")
    };
    assert!(cannot(), "{:?}", service.seen().polls.last());

    let cannot_start = || {
        let seen = service.seen();
        seen.polls.last().unwrap().contains("&cannot_start=")
    };

    std::fs::remove_file(mac.path("fail-run")).unwrap();
    // The first trial that works may be the one with the other image. Until the image of the
    // build has had its turn too, the service keeps such builds from this Mac.
    let ready = || !cannot() && !cannot_start();
    wait_for("trials that work", ready).await;
    service.give(vec![build(TWO, "true")]);
    let end = service.end_of(TWO).await;
    assert_eq!(end["status"], "succeeded", "{end}");
    assert_eq!(mac.left(), [""; 0]);
}

// A customer chooses the image. One that does not start must not stop the builds of the
// others.
#[tokio::test]
async fn a_broken_image_stops_only_its_own_builds() {
    for before in [true, false] {
        let mac = Mac::new();
        mac.has("26.6", OTHER_IMAGE);
        mac.write("fail-image", OTHER_IMAGE);
        let mut first = vec![];
        let mut bad = build(TWO, "true");
        bad["tart_image"] = OTHER_IMAGE.into();
        if before {
            first.push(build(ONE, "true"));
        } else {
            first.push(bad.clone());
        }
        let service = Service::new(first).await;
        let mut settings = mac.settings();
        settings.limits.again = Duration::from_millis(300);
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        if before {
            assert_eq!(service.end_of(ONE).await["status"], "succeeded");
            service.give(vec![bad]);
        }
        assert_eq!(service.end_of(TWO).await["retry"], true);
        // The trial takes the other image, and then the Mac is ready again.
        let says = "&cannot_start=ghcr.io%2Fexample%2Fmacos-tahoe-xcode%3A26.6%2C\
                    ghcr.io%2Fexample%2Fmacos-tahoe-xcode%40sha256%3A6";
        let ready = || service.last_poll().ends_with(says);
        wait_for("a Mac that builds with other images", ready).await;
        assert!(mac.clones(HAS) >= 1);
        program.says(OTHER_IMAGE).await;
        let state = program.state.lock().unwrap().clone();
        assert!(state.starts_with("ready"), "{state}");
        service.give(vec![build(THREE, "true")]);
        assert_eq!(service.end_of(THREE).await["status"], "succeeded");

        // It is tried again now and then, and never at the cost of a build.
        std::fs::remove_file(mac.path("fail-image")).unwrap();
        wait_for("a trial that works", || {
            !service
                .seen()
                .polls
                .last()
                .unwrap()
                .contains("cannot_start")
        })
        .await;
        assert_eq!(
            service
                .seen()
                .statuses
                .iter()
                .filter(|(a, _)| a == TWO)
                .count(),
            1
        );
    }
}

// Tart says nothing when it is killed or crashes, and only on its standard output why a
// machine has stopped by itself. The reason is all that anybody hears from that Mac.
#[tokio::test]
async fn a_vm_that_ends_without_a_word_says_how() {
    let report = r#"{"app_name":"tart"}
        {"procName":"tart","exception":{"type":"EXC_CRASH"},"asi":{"x":["abort() called"]},
         "threads":[{"triggered":true,"frames":[{"symbol":"abort"},{"symbol":"_RegisterApplication"}]}]}"#;
    let stopped = "echo 'guest has stopped the virtual machine due to error: it is gone'; exit 0";
    for (ends, report, expected) in [
        ("kill -ABRT $$", "", "it said nothing (SIGABRT; macOS 26.1)"),
        (
            "kill -ABRT $$",
            report,
            "it said nothing (SIGABRT; macOS 26.1; tart, EXC_CRASH, abort() called, _RegisterApplication)",
        ),
        ("kill -KILL $$", "", "it said nothing (SIGKILL; macOS 26.1)"),
        ("exit 0", "", "it said nothing (exit code 0; macOS 26.1)"),
        ("exit 7", "", "it said nothing (exit code 7; macOS 26.1)"),
        (
            stopped,
            "",
            "guest has stopped the virtual machine due to error: it is gone (exit code 0; macOS 26.1)",
        ),
        (
            "echo 'the network is gone'; die 'softnet: no rights'",
            "",
            "the protection of the home network did not start: softnet: no rights (exit code 1; macOS 26.1)",
        ),
        ("die \"$(printf 'x%.0s' {1..900})\"", "", "xx (exit code 1; macOS 26.1)"),
    ] {
        let mac = Mac::new();
        // It is written after the end.
        if !report.is_empty() {
            std::fs::create_dir(mac.path("reports")).unwrap();
            mac.write("report", report);
        }
        let copy = "( sleep 0.4; cp \"$here/report\" \"$here/reports/tart-1.ips\" ) > /dev/null 2>&1 &";
        let copy = if report.is_empty() { "" } else { copy };
        mac.write("run-ends", &format!("{copy}\n{ends}"));
        let service = Service::new(vec![build(ONE, "true")]).await;
        let program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        let note = end["note"].as_str().unwrap();
        assert!(note.contains(expected), "{note}");
        assert!(note.contains("did not start: "), "{note}");
        assert!(note.chars().count() < 330, "{note}");
        assert_eq!(end["retry"], true);
        // It is the only image, so no order can begin here, and nobody calls that ready.
        let says = || service.last_poll().contains("&cannot_build=the+");
        wait_for("the reason in the question", says).await;
        assert!(!service.last_poll().contains("&images="));
        program.says("cannot build: the ").await;
    }
}

// The trials go on, and the first one that works makes it ready.
#[tokio::test]
async fn a_mac_whose_only_image_starts_again_is_ready() {
    let mac = Mac::new();
    mac.write("run-ends", "kill -SEGV $$");
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(300);
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.end_of(ONE).await;
    let cannot = || service.last_poll().contains("&cannot_build=");
    wait_for("the reason in the question", cannot).await;
    let clones = mac.count("clone");
    wait_for("trials", || mac.count("clone") >= clones + 2).await;
    assert!(cannot());
    std::fs::remove_file(mac.path("run-ends")).unwrap();
    wait_for("a trial that works", || !cannot()).await;
    assert!(!service.last_poll().contains("cannot_start"));
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
}

/// Wait until no look is due for a day: an order that meets one goes back into the line.
async fn the_looks_pause(settings: &Settings) {
    let images = Images::new(settings);
    let look = Job::Look(IMAGES[2]);
    let day = || images.pause_left(&look) > Duration::from_secs(3600);
    wait_for("the last look", day).await;
}

// A Mac offers builds for the iPhone only after a machine with macOS has started on it once.
#[tokio::test]
async fn a_mac_on_which_no_machine_ever_started_takes_no_build() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &[]);
    mac.write("fail-run", "Failed to create new HostKey");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(300);
    settings.limits.check = Duration::from_millis(100);
    let closed = |service: &Service| {
        let polls = service.seen().polls.clone();
        let open = polls.iter().find(|p| !p.contains("&cannot_build="));
        assert_eq!(open, None);
    };
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("cannot build: ").await;
    program.says("no key for its hardware").await;
    // Not even when the looks have a pause of a day.
    the_looks_pause(&settings).await;
    service.more_polls(5).await;
    let state = program.state.lock().unwrap().clone();
    assert!(state.contains("no key for its hardware"), "{state}");
    // A service that gives it a build all the same gets it back, and nothing was tried with it.
    service.give(vec![build(ONE, "true")]);
    let end = service.end_of(ONE).await;
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("no key for its hardware"), "{note}");
    assert_eq!(end["retry"], true);
    closed(&service);
    program.end().await;

    // A new start of the program does not open it either.
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("no key for its hardware").await;
    service.more_polls(5).await;
    closed(&service);

    // It finds out by itself that they start now.
    std::fs::remove_file(mac.path("fail-run")).unwrap();
    let open = || !service.last_poll().contains("&cannot_build=");
    wait_for("a machine that starts", open).await;
    assert!(!service.last_poll().contains("cannot_start"));
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    program.end().await;
}

#[tokio::test]
async fn a_mac_whose_first_look_failed_once_goes_on_by_itself() {
    let mac = Mac::without_image();
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("fail-run", "Failed to create new HostKey");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_secs(2);
    settings.limits.check = Duration::from_millis(100);
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    // It has fetched the image itself, and the look belongs to that.
    program.says("no key for its hardware").await;
    assert!(service.last_poll().contains("&cannot_build="));
    std::fs::remove_file(mac.path("fail-run")).unwrap();
    // A trial may open it before the next look, and an order that meets a look goes back.
    let images = Images::new(&settings);
    let looked = || images.here().iter().any(|i| i.record.pods.is_some());
    wait_for("a look that works", looked).await;
    service.more_polls(2).await;
    program.says("ready, each build").await;
    service.give(vec![build(ONE, "true")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    program.end().await;
}

// Whatever is wrong now: it has worked here, and one image alone says nothing about the Mac.
#[tokio::test]
async fn a_mac_that_has_looked_before_is_not_closed_by_a_new_start() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &[]);
    let images = Images::new(&mac.settings());
    assert!(!images.has_started_macos());
    let job = images.to_better().await.unwrap();
    images.run(&job, |_| {}).await.unwrap();
    // Another image, into which nobody can look, and the first one is gone.
    std::fs::remove_dir_all(mac.path("state/tart/vms").join(HAS)).unwrap();
    mac.has_unseen("26.6", OTHER_IMAGE, &[]);
    mac.write("fail-run", "no memory");
    let runner = Runner::new(RunnerKind::Tart, &mac.settings());
    assert!(runner.ready().await.unwrap().cannot_start.is_empty());

    // An older program wrote nothing down but what it did with an image.
    for has in [Mac::has, |mac: &Mac, xcode: &str, from: &str| {
        mac.has_cold(xcode, from, &[])
    }] {
        let mac = Mac::without_image();
        has(&mac, "26.5", IMAGE);
        mac.has_unseen("26.6", OTHER_IMAGE, &[]);
        let runner = Runner::new(RunnerKind::Tart, &mac.settings());
        assert!(runner.ready().await.unwrap().cannot_start.is_empty());
    }
}

// One broken image must not keep the Mac closed when it has another one.
#[tokio::test]
async fn the_first_machine_is_tried_with_each_image() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &[]);
    mac.has_unseen("26.6", OTHER_IMAGE, &[]);
    let mut settings = mac.settings();
    settings.limits.again = Duration::ZERO;
    let runner = Runner::new(RunnerKind::Tart, &settings);
    let tried = || runner.tart.trial().unwrap().name;
    let (one, two, three) = (tried(), tried(), tried());
    assert_ne!(one, two);
    assert_eq!(one, three);
}

#[tokio::test]
async fn a_new_mac_goes_on_after_a_broken_image() {
    let mac = Mac::without_image();
    mac.has("26.6", OTHER_IMAGE);
    mac.write("fail-image", OTHER_IMAGE);
    let mut bad = build(ONE, "true");
    bad["tart_image"] = OTHER_IMAGE.into();
    let service = Service::new(vec![bad.clone()]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["retry"], true);
    // The service hands it the next one all the same.
    bad["attempt_id"] = TWO.into();
    service.give(vec![bad]);
    let end = service.end_of(TWO).await;
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("did not start: a broken image"), "{note}");
    assert_eq!((&end["retry"], mac.clones(HAS_OTHER)), (&json!(true), 1));

    mac.has("26.5", IMAGE);
    service.give(vec![build(THREE, "true")]);
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");
    let state = || program.state.lock().unwrap().clone();
    wait_for("the state", || state().contains("none starts with")).await;
}

// An older service names the tag, a newer one the digest behind it.
#[tokio::test]
async fn an_image_has_the_names_that_the_service_gives_it() {
    let mac = Mac::new();
    let mut a = build(ONE, "true");
    a["tart_image"] = format!("{NAME}:26.5").into();
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    let says = "&images=ghcr.io%2Fexample%2Fmacos-tahoe-xcode%3A26.5%2C\
                ghcr.io%2Fexample%2Fmacos-tahoe-xcode%40sha256%3A5";
    let poll = service.last_poll();
    assert!(poll.ends_with(says), "{poll}");
    assert!(poll.contains("&cannot_fetch="), "{poll}");
}

#[tokio::test]
async fn a_trial_start_ends_with_the_program() {
    let mac = Mac::new();
    mac.write("fail-run", "the disk is broken");
    mac.has("26.6", OTHER_IMAGE);
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(300);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.end_of(ONE).await;
    mac.write("hang-clone", "");
    let clones = mac.read("calls").matches("clone ").count();
    let trial = || mac.read("calls").matches("clone ").count() > clones;
    wait_for("the trial", trial).await;
    let asked = Instant::now();
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
    // It is told to end, and not cut off when the program has waited long enough for it.
    assert!(asked.elapsed() < Duration::from_secs(10), "it went on");
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn a_vm_that_does_not_start_is_the_fault_of_the_mac() {
    let limit = "The number of VMs exceeds the maximum supported number of active virtual machines";
    let of_tart = "The number of VMs exceeds the system limit (other running VMs: one, two)";
    for (fault, text, expected) in [
        ("fail-run", limit, "two virtual machines"),
        ("fail-run", of_tart, "two virtual machines"),
        (
            "fail-run",
            "Failed to create new HostKey",
            "no key for its hardware",
        ),
        (
            "fail-run",
            "softnet: operation not permitted",
            "protection of the home network",
        ),
        ("hang-boot", "", "did not answer within 1 s"),
    ] {
        let mac = Mac::new();
        mac.write(fault, text);
        let service = Service::new(vec![build(ONE, "true")]).await;
        let mut settings = mac.settings();
        settings.limits.boot = Duration::from_secs(1);
        let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["exit_code"], &end["retry"]),
            (&json!(-1), &json!(true))
        );
        let note = end["note"].as_str().unwrap();
        assert!(note.contains(expected), "{note}");
        // The customer pays from `running` on.
        assert_eq!(service.seen().statuses.len(), 1);
        assert_eq!(mac.left(), [""; 0]);
    }
}

#[tokio::test]
async fn a_mac_that_cannot_build_says_so_and_does_not_begin() {
    enum Why {
        File(&'static str, &'static str),
        Mode(&'static str, u32),
        NoImage,
    }
    use Why::{File, Mode, NoImage};
    for (what, expected) in [
        (
            File("free-gb", "39"),
            "too little space: 39 GB free, 40 GB needed",
        ),
        (NoImage, "too little space: 80 GB free, 90 GB needed"),
        (
            Mode("tools/softnet", 0o755),
            "has no administrator rights; run the install command",
        ),
        (Mode("tools/softnet", 0o4775), "could be replaced by others"),
        (Mode("tools", 0o775), "could be replaced by others"),
        (File("tools/old-softnet", ""), "Softnet is older than 0.23"),
        (File("tools/old-tart", ""), "Tart is older than 2.32"),
    ] {
        let mac = Mac::new();
        mac.write("free-gb", "80");
        match what {
            File(name, text) => mac.write(name, text),
            Mode(name, mode) => mac.mode(name, mode),
            NoImage => std::fs::remove_dir_all(mac.path("state/tart")).unwrap(),
        }
        let service = Service::new(vec![]).await;
        let program = mac.start(RunnerKind::Tart, &service);
        wait_for("the state", || {
            program.state.lock().unwrap().contains(expected)
        })
        .await;
        assert!(service.seen().polls[0].contains("&cannot_build="));
        // A service that does not know this yet gives it a build all the same.
        service.give(vec![build(ONE, "true")]);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["exit_code"], &end["retry"]),
            (&json!(-1), &json!(true))
        );
        let note = end["note"].as_str().unwrap();
        assert!(note.contains(expected), "{note}");
        assert_eq!((mac.count("clone"), mac.count("pull")), (0, 0));
    }
}

// macOS gives a VM no key for its hardware when this program starts it.
#[tokio::test]
async fn launchd_starts_the_vm() {
    let mac = Mac::new();
    let (state, socket) = (mac.path("state"), mac.path("state/vm.sock"));
    let mut settings = mac.settings();
    let args = ["--exact", "tests::the_vm_host", "--ignored"];
    settings.starter = Arc::new(vm_host::Launchd(socket.clone()));
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says("the service that starts virtual machines is not here")
        .await;
    assert_eq!(mac.count("clone"), 0);
    program.end().await;

    let launchd = std::os::unix::net::UnixListener::bind(&socket).unwrap();
    std::thread::spawn(move || {
        for connection in launchd.incoming() {
            let mut vm_host = Command::new("setsid");
            vm_host.arg(std::env::current_exe().unwrap()).args(args);
            vm_host.env("IOGRID_STATE_DIR", &state);
            vm_host.stdin(std::os::fd::OwnedFd::from(connection.unwrap()));
            let mut vm_host = vm_host.stdout(Stdio::null()).spawn().unwrap();
            std::thread::spawn(move || vm_host.wait());
        }
    });
    let service = Service::new(vec![build(ONE, "true")]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!((mac.count("run"), mac.left()), (1, vec![]));

    // Tart's own words come back through the connection.
    mac.write(
        "fail-run",
        "Error Domain=VZErrorDomain Code=-9 Failed to create new HostKey",
    );
    service.give(vec![build(TWO, "true")]);
    let end = service.end_of(TWO).await;
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("no key for its hardware"), "{note}");
}

#[tokio::test]
async fn a_vm_that_cannot_be_deleted_stops_further_builds() {
    let mac = Mac::new();
    mac.write("refuse-delete", "");
    let service = Service::new(vec![build(ONE, "true")]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    let cannot = || program.state.lock().unwrap().contains("cannot be deleted");
    wait_for("the state", cannot).await;
    // It is deleted as soon as that works.
    std::fs::remove_file(mac.path("refuse-delete")).unwrap();
    service.seen().active = Some(vec![TWO.into()]);
    service.seen().assignments = vec![build(TWO, "true")];
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    assert_eq!(mac.left(), [""; 0]);
}

// Deleting an old VM must leave the VM of the other build alone.
#[tokio::test]
async fn two_builds_at_a_time_do_not_touch_each_other() {
    let mac = Mac::new();
    let mut settings = mac.settings();
    settings.max_builds = 2;
    let command = "echo begins; until [ -e go ]; do sleep 0.05; done";
    let service = Service::new(vec![build(ONE, command)]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "begins").await;
    mac.write("refuse-delete", "");
    let give = |attempt: &str| {
        service.seen().active = Some(vec![ONE.into(), attempt.into()]);
        service.seen().assignments = vec![build(attempt, "true")];
    };
    give(TWO);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    std::fs::remove_file(mac.path("refuse-delete")).unwrap();
    give(THREE);
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");
    let first = format!("state/tart/vms/iogridd-ios-{ONE}");
    assert!(
        mac.path(&format!("{first}/ready")).exists(),
        "it was stopped"
    );
    mac.write(&format!("{first}/home/build/repo/go"), "");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn one_build_at_a_time() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "sleep 1"), build(TWO, "sleep 1")]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    service.end_of(ONE).await;
    service.end_of(TWO).await;
    let calls = mac.read("calls");
    let own = |c: &&str| c.contains("iogridd-ios-") && !c.starts_with("exec");
    let verbs: Vec<&str> = calls
        .lines()
        .filter(own)
        .filter_map(|c| c.split(' ').next())
        .collect();
    let once = ["clone", "set", "run", "stop", "delete"];
    assert_eq!(verbs, [once, once].concat());
}

#[tokio::test]
async fn a_broken_download_goes_on_where_it_stopped() {
    let mac = Mac::new();
    // Something that does not get small in the archive.
    let noise: Vec<u8> = (0..20_000_u32)
        .flat_map(|n| Sha256::digest(n.to_le_bytes()))
        .collect();
    let command = format!("[ \"$(shasum < noise)\" = '{}  -' ]", sha256(&noise));
    let service = Service::new(vec![upload(ONE, &command)]).await;
    {
        let mut seen = service.seen();
        seen.source = archive(&[("noise", &noise)]);
        seen.source_breaks_at = Some(100_000);
    }
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(service.seen().source_ranges, ["", "bytes=100000-"]);
}

/// The machine of this Mac for a build answers from now on.
fn answers(mac: &Mac) {
    let vms = mac.folders("state/tart/vms");
    let vm = vms.iter().find(|n| n.starts_with("iogridd-ios-")).unwrap();
    mac.write(&format!("state/tart/vms/{vm}/ready"), "");
}

#[tokio::test]
async fn the_source_comes_while_the_machine_starts() {
    // Something that does not get small in the archive.
    let noise = |size| {
        let mut noise = vec![0; size];
        getrandom::getrandom(&mut noise).unwrap();
        noise
    };
    let (small, large) = (noise(600_000), noise(40 << 20));
    // All of it, one that goes into the machine in two parts, a part of it, one that broke
    // off before the machine was there, and none.
    for (noise, most, breaks_at, answer, after) in [
        (&small, 1 << 20, None, 200, None),
        (&large, 64 << 20, None, 200, None),
        (&small, 1, None, 200, Some("bytes=")),
        (&small, 1 << 20, Some(100_000), 200, Some("bytes=100000-")),
        (&small, 1 << 20, None, 503, Some("")),
    ] {
        let mac = Mac::new();
        mac.write("hang-boot", "");
        let command = format!("[ \"$(shasum < noise)\" = '{}  -' ]", sha256(noise));
        let service = Service::new(vec![upload(ONE, &command)]).await;
        {
            let mut seen = service.seen();
            seen.source = archive(&[("noise", noise)]);
            seen.source_breaks_at = breaks_at;
            seen.source_answer = answer;
        }
        let mut settings = mac.settings();
        settings.limits.ahead = most;
        let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
        let runs = || mac.path("calls").exists() && mac.read("calls").contains("run ");
        wait_for("the start of the machine", runs).await;
        wait_for("the question", || !service.seen().source_ranges.is_empty()).await;
        tokio::time::sleep(Duration::from_millis(600)).await; // longer than the one that breaks off
        assert_eq!(service.seen().source_ranges, [""]);
        assert!(service.seen().statuses.is_empty(), "nobody pays for this");
        service.seen().source_answer = 200;
        answers(&mac);

        assert_eq!(service.end_of(ONE).await["status"], "succeeded");
        let asked = service.seen().source_ranges.get(1).cloned();
        assert_eq!(service.seen().source_ranges.len(), 1 + after.iter().len());
        assert!(
            asked.iter().zip(after).all(|(a, b)| a.starts_with(b)),
            "{asked:?}"
        );
    }
}

#[tokio::test]
async fn a_build_that_nobody_wants_any_more_fetches_nothing_more() {
    let mac = Mac::new();
    mac.write("hang-boot", "");
    let service = Service::new(vec![upload(ONE, "true")]).await;
    let gone = {
        let mut seen = service.seen();
        seen.source = archive(&[("hello.txt", b"hi\n")]);
        let (tx, rx) = tokio::sync::mpsc::channel::<io::Result<Bytes>>(1);
        seen.source_never_ends = Some(rx);
        tx
    };
    let _program = mac.start(RunnerKind::Tart, &service);
    wait_for("the question", || !service.seen().source_ranges.is_empty()).await;
    let runs = || mac.path("calls").exists() && mac.read("calls").contains("run ");
    wait_for("the start of the machine", runs).await;
    assert!(!gone.is_closed());
    service.seen().active = Some(vec![]);
    let from = Instant::now();
    wait_for("the end of the download", || gone.is_closed()).await;
    // By itself it would end too, after a minute of silence.
    assert!(from.elapsed() < Duration::from_secs(30));
    wait_for("the clean-up", || mac.left().is_empty()).await;
}

#[tokio::test]
async fn a_source_that_may_not_be_had_or_is_wrong_ends_the_build() {
    for (answer, source, exit_code, expected) in [
        (403, archive(&[]), -1, "may not have the source"),
        (410, archive(&[]), -1, "does not give the source: 410"),
        (200, b"no archive".to_vec(), 1, "is not a tar.gz"),
    ] {
        let mac = Mac::new();
        let service = Service::new(vec![upload(ONE, "true")]).await;
        service.seen().source_answer = answer;
        service.seen().source = source;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(end["exit_code"], exit_code);
        assert_eq!(end["failure"], "source");
        let note = end["note"].as_str().unwrap();
        assert!(note.contains(expected), "{note}");
        assert_eq!(mac.left(), [""; 0]);
    }
}

#[tokio::test]
async fn a_damaged_source_is_not_built() {
    let mac = Mac::new();
    let mut a = upload(ONE, "true");
    a["source_sha256"] = "0".repeat(64).into();
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["exit_code"], -1);
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("did not arrive whole"), "{note}");
}

// A machine with macOS 15 loses what this Mac has not taken yet, from 256 KB on, and says nothing.
#[tokio::test]
async fn nothing_that_a_machine_says_is_lost() {
    let mac = Mac::new();
    mac.write("loses", include_str!("../stand-in/socket.pl"));
    // Of the log more than 20,000 lines never wait, so these are few and long.
    let command = "seq 1 200000 > numbers.txt; seq -f 'out %0100.0f' 1 8000 &
seq -f 'err %0100.0f' 1 8000 >&2; wait; echo over";
    let mut a = upload(ONE, command);
    a["artifact_paths"] = json!(["numbers.txt"]);
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["status"], "succeeded", "{end}");
    let seen = service.seen();
    let numbers: Vec<u8> = (1..=200_000)
        .flat_map(|n| format!("{n}\n").into_bytes())
        .collect();
    assert!(numbers.len() > 1_000_000);
    assert!(
        seen.results["numbers.txt"] == numbers,
        "the file is another one"
    );
    assert_eq!(seen.result_tries, 1);
    assert!(seen.log.contains("stdout: over\n"));
    for of in ["stdout: out ", "stderr: err "] {
        let lines = seen.log.lines().filter_map(|l| l.strip_prefix(of));
        let numbers: Vec<u32> = lines.map(|n| n.parse().unwrap()).collect();
        assert!(
            numbers.into_iter().eq(1..=8000),
            "a line of {of} is missing"
        );
    }
    assert!(!seen.log.contains("Error"), "an answer came too late");
}

#[tokio::test]
async fn a_result_that_does_not_come_out_ends_the_order() {
    let mac = Mac::new();
    // The file is there, and from then on nobody can read it to its end.
    let command = "echo the-app > App.ipa
printf '#!/bin/bash\\n[ \"$1\" = result ] || exec /bin/cat \"$@\"\\nhead -c 3 result; HOW\\n' > \"$HOME/bin/cat\"; chmod +x \"$HOME/bin/cat\"";
    for (how, why) in [
        ("exec sleep 20", "in 3 tries: nothing came for 2 s."),
        ("exit 1", "in 3 tries: it broke off."),
    ] {
        let mut a = build(ONE, &command.replace("HOW", how));
        a["artifact_paths"] = json!(["*.ipa"]);
        let service = Service::new(vec![a]).await;
        let program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        let note = end["note"].as_str().unwrap();
        assert!(note.contains("App.ipa could not be read"), "{end}");
        assert!(note.contains(why), "{end}");
        assert_eq!(end["failure"], "results", "{end}");
        assert!(service.seen().results.is_empty());
        program.end().await;
    }
}

/// In spite of all that is done against it a part is lost between the machine and this Mac.
fn loses_from(mac: &Mac, word: &str, cut: &str) {
    let mut program = include_str!("../stand-in/socket.pl").to_string();
    for (name, value) in [("$word = ", word), ("$cut  = ", cut)] {
        let empty = format!("my {name}'';");
        assert!(program.contains(&empty));
        program = program.replace(&empty, &format!("my {name}'{value}';"));
    }
    mac.write("loses", &program);
}

// After a short end nothing more comes at all. With a long one the machine waits for answers, and
// the customer would pay until his time limit. So it would be when something that he has left behind
// keeps the streams open, and when all is lost that may be on the way while his command still talks.
#[tokio::test]
async fn an_end_that_is_lost_is_not_the_fault_of_the_customer() {
    for (before, more, cut) in [
        ("", "", ""),
        ("", "; seq 1 15000", ""),
        ("", "; seq 1 15000", "half"),
        ("sleep 60 & ", "", ""),
        ("", "; seq 1 60000", ""),
    ] {
        let mac = Mac::new();
        loses_from(&mac, "the-last-words", cut);
        let command = format!("echo work; {before}sleep 0.3; echo the-last-words{more}");
        let service = Service::new(vec![build(ONE, &command)]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = tokio::time::timeout(Duration::from_secs(15), service.end_of(ONE)).await;
        let end = end.unwrap_or_else(|_| panic!("no end: {command}"));
        assert_eq!(
            (&end["exit_code"], &end["failure"]),
            (&json!(-1), &json!("machine")),
            "{end}"
        );
        let note = end["note"].as_str().unwrap();
        assert!(note.contains("was lost: a part of what"), "{note}");
    }
}

// The end came whole. What something says that he has left behind changes nothing of it.
#[tokio::test]
async fn an_end_that_is_known_stays_so_when_something_later_is_lost() {
    let mac = Mac::new();
    loses_from(&mac, "the-last-words", "");
    let command = "(sleep 0.5; echo the-last-words; sleep 0.6; echo more) >&2 & echo good; exit 6";
    let service = Service::new(vec![build(ONE, command)]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["exit_code"], 6, "{end}");
    let log = service.seen().log.clone();
    assert!(log.contains("stdout: good\n"), "{log}");
    assert!(
        log.contains("stdout: [iogrid] a part of what came after the end"),
        "{log}"
    );
}

// `kill 0` reaches all that runs in the group of the build, but not the shell that says how it ended.
// The bash of macOS ends well after a signal in its own `trap`, a newer one by the signal.
#[tokio::test]
async fn an_end_that_the_build_makes_for_its_whole_group_is_its_own() {
    for (command, codes) in [
        ("trap 'kill 0' EXIT; sleep 60 & echo good", [0, 143]),
        ("echo good; sh -c 'kill -TERM $PPID'; sleep 5", [143, 143]),
    ] {
        let mac = Mac::new();
        let service = Service::new(vec![build(ONE, command)]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        let code = end["exit_code"].as_i64().unwrap();
        assert!(codes.contains(&code), "{command}: {end}");
        assert!(!end.to_string().contains("ended the shell"), "{end}");
        let log = service.seen().log.clone();
        assert!(log.contains("stdout: good\n"), "{log}");
    }
}

#[tokio::test]
async fn a_result_of_which_a_part_is_lost_ends_the_order() {
    for (more, cut) in [("", ""), ("; seq 1 15000", "half"), ("", "ends")] {
        let mac = Mac::new();
        loses_from(&mac, "the-last-words", cut);
        let command = format!("(echo the-app; echo the-last-words{more}) > App.ipa");
        let mut a = build(ONE, &command);
        a["artifact_paths"] = json!(["*.ipa"]);
        let service = Service::new(vec![a]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        let note = end["note"].as_str().unwrap();
        assert!(note.contains("in 3 tries: a part of what"), "{more}: {end}");
        assert_eq!(end["failure"], "results", "{end}");
        assert!(service.seen().results.is_empty());
    }
}

#[tokio::test]
async fn a_result_is_sent_again_until_the_service_has_it() {
    let mac = Mac::new();
    let mut a = upload(ONE, "echo the-app > App.ipa");
    a["artifact_paths"] = json!(["*.ipa"]);
    let service = Service::new(vec![a.clone()]).await;
    // While the service is updated, its answer can be that it knows nothing of this.
    service.seen().source_answer = 404;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    service.seen().result_answers = VecDeque::from([503, 429, 400, 401, 404]);
    let _program = mac.start(RunnerKind::Tart, &service);
    wait_for("the question", || !service.seen().source_ranges.is_empty()).await;
    service.seen().source_answer = 200;
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(service.seen().results["App.ipa"], b"the-app\n");

    a["source"] = "git".into();

    // What nobody should unpack, or what is larger than this customer may have, is the
    // work of the build: it ends at once, and he reads why.
    for (answer, why) in [
        (413, "your store has 2500 MB (too_much_stored)"),
        (422, "two files of one name (package_ambiguous)"),
    ] {
        let service = Service::new(vec![a.clone()]).await;
        service.seen().result_answers = VecDeque::from([answer]);
        let program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["status"], &end["exit_code"], &end["failure"]),
            (&json!("failed"), &json!(1), &json!("results"))
        );
        let note = end["note"].as_str().unwrap();
        let says = format!("App.ipa cannot be returned: {why}");
        assert!(note.contains(&says), "{note}");
        assert_eq!(service.seen().result_tries, 1);
        program.end().await;
    }

    // It may be away for a moment only.
    let service = Service::new(vec![a.clone()]).await;
    service.seen().result_answers = VecDeque::from([500; 8]);
    let program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    program.end().await;

    // The store of the service is full or stays away: that is not his fault, and ten
    // minutes of tries would only keep this Mac from the next build.
    for (answer, why, tries) in [(507, "the store is full", 1), (500, "the store is away", 9)] {
        let service = Service::new(vec![a.clone()]).await;
        service.seen().result_answers = VecDeque::from([answer; 20]);
        let program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["exit_code"], &end["retry"], &end["failure"]),
            (&json!(-1), &Value::Null, &json!("results"))
        );
        let note = end["note"].as_str().unwrap();
        assert!(note.contains(why), "{note}");
        assert_eq!(service.seen().result_tries, tries);
        program.end().await;
    }
}

#[tokio::test]
async fn results_that_do_not_fit_the_patterns_are_explained() {
    let many = "for n in $(seq 51); do echo > $n.txt; done";
    for (command, status, expected) in [
        ("true", "succeeded", "no file matches"),
        (many, "failed", "more than 50 files match artifact_paths"),
    ] {
        let mac = Mac::new();
        let mut a = build(ONE, command);
        a["artifact_paths"] = json!(["*.txt"]);
        let service = Service::new(vec![a]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(end["status"], status);
        assert!(end["note"].as_str().unwrap().contains(expected), "{end}");
    }
}

/// What is said in an envelope that this Mac has signed.
fn statement_of(mac: &Mac, envelope: &Value) -> Value {
    use base64::engine::general_purpose::STANDARD;
    use base64::Engine;
    use ed25519_dalek::{Signature, VerifyingKey};
    let bytes = |v: &Value| STANDARD.decode(v.as_str().unwrap()).unwrap();
    let text = public_key(&mac.path("state")).unwrap();
    let lines: Vec<&str> = text.lines().collect();
    let key = STANDARD.decode(lines[1]).unwrap();
    let key = VerifyingKey::try_from(&key[key.len() - 32..]).unwrap();
    let signature = &envelope["signatures"][0];
    assert_eq!(
        format!("# {}", signature["keyid"].as_str().unwrap()),
        lines[3]
    );
    let payload = bytes(&envelope["payload"]);
    let mut all = format!("DSSEv1 28 application/vnd.in-toto+json {} ", payload.len()).into_bytes();
    all.extend_from_slice(&payload);
    let signature = Signature::from_slice(&bytes(&signature["sig"])).unwrap();
    key.verify_strict(&all, &signature).unwrap();
    serde_json::from_slice(&payload).unwrap()
}

// The build changes its commit and its archive, and what it says of itself. The statement
// says what this Mac has seen before that.
#[tokio::test]
async fn what_a_build_returns_is_signed() {
    let mac = Mac::new();
    let forge = "echo ffffffffffffffffffffffffffffffffffffffff > commit
echo other > ../source.tar.gz; export COLOUR=red
echo the-app > App.ipa; echo the-log > Log.txt";
    let mut a = build(ONE, forge);
    a["build_id"] = "b-1".into();
    a["env"] = json!({ "COLOUR": "blue" });
    a["secrets"] = json!({ "TOKEN": "s3cret-value" });
    a["artifact_paths"] = json!(["*.ipa", "*.txt"]);
    a["xcode_version"] = "26.5".into();
    let source = archive(&[("main.swift", b"hi\n")]);
    let mut b = a.clone();
    b["attempt_id"] = TWO.into();
    b["build_id"] = "b-2".into();
    b["source"] = "upload".into();
    b["source_sha256"] = sha256(&source).to_uppercase().into();
    b["nonce"] = "of-this-order".into();
    let service = Service::new(vec![a]).await;
    service.seen().source = source.clone();
    // It may be away for a moment.
    service.seen().statement_answers = VecDeque::from([503, 404]);
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(service.seen().statements.len(), 3);
    let log = service.seen().log.clone();
    assert!(
        log.contains("signed the results with the key SHA256:"),
        "{log}"
    );
    let commit = "0123456789abcdef0123456789abcdef01234567";
    let mut said = Vec::new();
    for (id, attempt, digest) in [
        ("b-1", ONE, json!({ "gitCommit": commit })),
        ("b-2", TWO, json!({ "sha256": sha256(&source) })),
    ] {
        if attempt == TWO {
            service.seen().results.clear();
            service.give(vec![b.clone()]);
            assert_eq!(service.end_of(TWO).await["status"], "succeeded");
        }
        let (files, envelope) = service.seen().statements.pop().unwrap();
        assert_eq!(files, 2, "it comes when all files are there");
        let s = statement_of(&mac, &envelope);
        let file = |name: &str, content: &[u8]| {
            json!({
                "name": name,
                "digest": { "sha256": sha256(content) },
                "annotations": { "size": content.len() },
            })
        };
        assert_eq!(
            s["subject"],
            json!([file("App.ipa", b"the-app\n"), file("Log.txt", b"the-log\n")])
        );
        let build = &s["predicate"]["buildDefinition"];
        assert_eq!(build["resolvedDependencies"][0]["digest"], digest);
        assert_eq!(build["resolvedDependencies"][1]["digest"]["sha256"], "5");
        assert_eq!(build["externalParameters"]["env"]["COLOUR"], "blue");
        assert_eq!(build["externalParameters"]["command"], forge);
        let nonce = if attempt == TWO {
            json!("of-this-order")
        } else {
            Value::Null
        };
        assert_eq!(build["externalParameters"]["nonce"], nonce);
        assert_eq!(build["internalParameters"]["image"]["xcode"], "26.5");
        let metadata = &s["predicate"]["runDetails"]["metadata"];
        assert_eq!(metadata["invocationId"], format!("{id}/{attempt}"));
        let time = |name: &str| metadata[name].as_str().unwrap().to_string();
        assert!(time("startedOn") <= time("finishedOn"));
        assert!(!s.to_string().contains("s3cret-value"));
        said.push(s);
    }
    assert_ne!(said[0], said[1]);
    let key = std::fs::read_to_string(mac.path("state/signing.key")).unwrap();
    let key = key.lines().next().unwrap();
    assert!(!format!("{said:?}{}", service.seen().log).contains(key));
}

// The files are at the service when their statement goes out, so nothing takes them away
// any more: not the limit of the build, and not the end of the program.
#[tokio::test]
async fn what_is_delivered_does_not_wait_for_its_statement() {
    let mut a = build(ONE, "echo the-app > App.ipa");
    a["build_id"] = "b-1".into();
    a["artifact_paths"] = json!(["*.ipa"]);
    a["timeout_secs"] = 12.into();
    let mac = Mac::new();
    let service = Service::new(vec![a.clone()]).await;
    service.seen().statement_takes = Duration::from_secs(13);
    let program = mac.start(RunnerKind::Tart, &service);
    wait_for("the file", || !service.seen().results.is_empty()).await;
    wait_for("the end of the VM", || mac.left().is_empty()).await;
    assert!(service.running_only(), "it keeps its VM meanwhile");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    let log = service.seen().log.clone();
    assert!(log.contains("signed the results with the key"), "{log}");
    program.end().await;

    let mac = Mac::new();
    let service = Service::new(vec![a]).await;
    service.seen().statement_answers = VecDeque::from(vec![503; 1_000_000]);
    let program = mac.start(RunnerKind::Tart, &service);
    wait_for("some tries", || service.seen().statements.len() > 2).await;
    program.end().await;
    let end = service.end_of(ONE).await;
    assert_eq!(
        (&end["status"], &end["retry"]),
        (&json!("succeeded"), &Value::Null)
    );
}

// The clock runs by itself here, because nothing else happens.
#[tokio::test(start_paused = true)]
async fn a_statement_that_nobody_takes_is_given_up_after_two_minutes() {
    let nobody = "http://127.0.0.1:1/v1/providers/p/assigned-workloads";
    let attempt = Attempt::new(reqwest::Client::new(), nobody, Uuid::nil());
    let signed = statement::Signed {
        envelope: json!({}),
        key: String::new(),
    };
    let (logs, stop) = (Logs::nowhere(), Stop::default());
    let began = tokio::time::Instant::now();
    let limit = Limits::default().statement;
    let end = build::send_statement(Ok(signed), "x", limit, &attempt, &logs, &stop).await;
    assert_eq!(end, Ok(()));
    let waited = began.elapsed().as_secs();
    assert!((120..=135).contains(&waited), "{waited} s");
}

// The customer reads the version from the statement. No Mac could build what fits both.
#[tokio::test]
async fn an_order_that_does_not_fit_its_image_is_refused() {
    let mac = Mac::new();
    let mut a = build(ONE, "true");
    a["xcode_version"] = "16.2".into();
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(
        (&end["status"], &end["exit_code"], &end["retry"]),
        (&json!("failed"), &json!(-1), &Value::Null)
    );
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("Xcode 16.2 with an image that has Xcode 26.5"));
    assert_eq!(service.seen().statuses.len(), 1, "it never began");
    assert_eq!(mac.clones(HAS), 0);
}

#[tokio::test]
async fn what_is_not_signed() {
    let with = |command: &str, id: &str| {
        let mut a = build(ONE, command);
        a["build_id"] = id.into();
        a["artifact_paths"] = json!(["*.ipa"]);
        a["native_allowed"] = true.into();
        a
    };
    let mut failed_for_older = failing(ONE, "exit 7");
    failed_for_older["build_id"] = "".into();
    for (what, a, kind, status) in [
        (
            "the command failed, and nobody asked for its files",
            with("echo x > App.ipa; exit 1", "b-1"),
            RunnerKind::Tart,
            "failed",
        ),
        (
            "the command failed, and the service is older",
            failed_for_older,
            RunnerKind::Tart,
            "failed",
        ),
        (
            "nothing came back",
            with("true", "b-1"),
            RunnerKind::Tart,
            "succeeded",
        ),
        (
            "the service is older",
            with("echo x > App.ipa", ""),
            RunnerKind::Tart,
            "succeeded",
        ),
        // This build could have read the key.
        (
            "there is no VM",
            with("echo x > App.ipa", "b-1"),
            RunnerKind::Native,
            "succeeded",
        ),
    ] {
        let mac = Mac::new();
        let mut a = a;
        if kind == RunnerKind::Native {
            a["source"] = "upload".into();
        }
        let service = Service::new(vec![a]).await;
        service.seen().source = archive(&[("hello.txt", b"hi\n")]);
        let program = mac.start(kind, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(end["status"], status, "{what}: {end}");
        assert!(service.seen().statements.is_empty(), "{what}");
        let log = service.seen().log.clone();
        let says = log.contains("not signed: this Mac builds without a virtual machine");
        assert_eq!(says, kind == RunnerKind::Native, "{what}: {log}");
        if says {
            assert!(!mac.path("state/signing.key").exists());
        }
        program.end().await;
    }
}

// The files are at the service by then, and whoever needs a signature sees that there is
// none.
#[tokio::test]
async fn a_build_does_not_fail_for_want_of_a_signature() {
    let mut a = build(ONE, "echo the-app > App.ipa");
    a["build_id"] = "b-1".into();
    a["artifact_paths"] = json!(["*.ipa"]);
    let well = json!({ "status": "succeeded", "exit_code": 0, "note": "" });
    let failed = json!({ "status": "failed", "exit_code": 7, "note": "", "failure": "command" });
    for (a, end, files) in [
        (a, well, "the results"),
        (
            failing(ONE, "exit 7"),
            failed,
            "the files of the failed build",
        ),
    ] {
        for (key, answer, why) in [
            (None, 400, "the service refused the statement: 400"),
            (Some("no key"), 204, "this Mac cannot use its key"),
        ] {
            let mac = Mac::new();
            if let Some(text) = key {
                mac.write("state/signing.key", text);
            }
            let service = Service::new(vec![a.clone()]).await;
            service.seen().statement_answers = VecDeque::from([answer]);
            let program = mac.start(RunnerKind::Tart, &service);
            assert_eq!(service.end_of(ONE).await, end);
            let log = service.seen().log.clone();
            let line = format!("{files} are not signed: {why}\n");
            assert!(log.contains(&line), "{log}");
            program.end().await;
        }
        // Another Mac has the build now.
        let mac = Mac::new();
        let service = Service::new(vec![a]).await;
        service.seen().statement_answers = VecDeque::from([409]);
        let program = mac.start(RunnerKind::Tart, &service);
        wait_for("the statement", || !service.seen().statements.is_empty()).await;
        wait_for("the clean-up", || mac.left().is_empty()).await;
        program.end().await;
        assert!(service.running_only());
    }
}

// In the VM the customer rules, so what is said there about a file proves nothing.
#[tokio::test]
async fn a_checksum_from_the_vm_is_not_believed() {
    let mac = Mac::new();
    let lie = "echo the-app > App.ipa; rm ~/bin/shasum
printf '#!/bin/sh\\necho %064d\\n' 7 > ~/bin/shasum; chmod +x ~/bin/shasum";
    let mut a = build(ONE, lie);
    a["build_id"] = "b-1".into();
    a["artifact_paths"] = json!(["*.ipa"]);
    let service = Service::new(vec![a]).await;
    // A service that takes anything.
    service.seen().result_answers = VecDeque::from([200, 413]);
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "failed");
    assert_eq!(service.seen().result_tries, 2);
    assert!(service.seen().statements.is_empty());

    let mac = Mac::new();
    let service = Service::new(vec![failing(ONE, &format!("{lie}\nexit 7"))]).await;
    service.seen().on_failure_answers = VecDeque::from([200, 413, 200, 413, 200, 413]);
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["exit_code"], 7);
    assert!(service.seen().on_failure_tries >= 4);
    assert!(service.seen().statements.is_empty());
}

// The customer writes the patterns and names the files. Nothing of that may keep the
// program from asking for builds, from stopping one and from deleting its VM.
#[tokio::test]
async fn a_build_can_be_cancelled_while_its_results_are_listed() {
    let mac = Mac::new();
    let name = "a".repeat(250);
    let command =
        format!("echo 'while :; do echo \"f ./build/{name}\"; done' >> ~/.profile; echo written");
    let mut a = build(ONE, &command);
    a["artifact_paths"] = json!([format!("build/{}b", "*a".repeat(20))]);
    let service = Service::new(vec![a]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    service.hears(ONE, "written").await;
    service.more_polls(5).await;
    assert_eq!(mac.left().len(), 1);
    service.give(vec![]);
    wait_for("the clean-up", || mac.left().is_empty()).await;
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
    assert!(service.running_only());
}

#[tokio::test]
async fn invented_results_end_the_build() {
    let mac = Mac::new();
    let invent =
        r#"echo 'n=0; while :; do n=$((n + 1)); echo "f ./build/$n.ipa"; done' >> ~/.profile"#;
    let mut a = build(ONE, invent);
    a["artifact_paths"] = json!(["build/**/*.ipa"]);
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["exit_code"], 1);
    assert!(end["note"].as_str().unwrap().contains("more than 50 files"));
    assert_eq!(mac.left(), [""; 0]);
}

// #843: nobody else knows how a build ended. Only "over" is final: every other
// refusal passes.
#[tokio::test]
async fn a_report_is_sent_again_until_it_is_answered() {
    let long = [vec![200], vec![503; 300], vec![200]].concat();
    for (answers, taken) in [
        (vec![200, 503, 503, 200], 2),
        (vec![200, 503, 503, 409], 1),
        (vec![404, 200, 404, 200], 2),
        (vec![403, 200, 400, 401, 200], 2),
        (long, 2),
    ] {
        let mac = Mac::new();
        let service = Service::new(vec![build(ONE, "true")]).await;
        service.seen().status_answers = VecDeque::from(answers.clone());
        let _program = mac.start(RunnerKind::Tart, &service);
        wait_for("the reports", || service.seen().status_answers.is_empty()).await;
        service.more_polls(3).await;
        let seen = service.seen();
        assert_eq!(seen.statuses.len(), taken, "{answers:?}");
        if taken == 2 {
            assert_eq!(seen.statuses[1].1["status"], "succeeded", "{answers:?}");
        }
    }
}

#[tokio::test]
async fn a_build_that_is_over_only_here_is_reported_again() {
    let mac = Mac::new();
    let mut a = build(ONE, "exit 7");
    a["secrets"] = json!({ "TOKEN": "s3cret-value" });
    let service = Service::new(vec![a, build(TWO, "echo begins; sleep 60")]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    // The service has lost the report.
    service.hears(TWO, "begins").await;
    service.seen().statuses.clear();
    service.seen().active = Some(vec![ONE.into(), TWO.into()]);
    assert_eq!(service.end_of(ONE).await, end);

    // It wants no log of the second one, so that one is stopped without a report. But it
    // still counts on it.
    service.seen().active = Some(vec![]);
    wait_for("the clean-up", || mac.left().is_empty()).await;
    service.more_polls(2).await;
    assert!(!service.seen().statuses.iter().any(|(of, _)| of == TWO));
    service.seen().active = Some(vec![TWO.into()]);
    let end = service.end_of(TWO).await;
    assert_eq!(
        (&end["exit_code"], &end["retry"]),
        (&json!(-1), &json!(true))
    );
}

// ---- the images ----

#[tokio::test]
async fn a_mac_without_an_image_fetches_one_and_then_builds() {
    let mac = Mac::without_image();
    mac.write("slow-pull", "");
    let service = Service::new(vec![]).await;
    let mut settings = mac.settings();
    settings.limits.check = Duration::from_millis(100);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    // Until then it gets no builds, and its owner sees why.
    program
        .says("this Mac has no image yet: fetching the image for Xcode 26.5 (")
        .await;
    assert!(service
        .last_poll()
        .contains("&cannot_build=preparing%3A+this+Mac+has+no+image+yet"));
    // An older service gives it one all the same. That one does not wait here, and
    // whatever becomes of it, the download goes on.
    service.give(vec![build(ONE, "true")]);
    assert_eq!(service.end_of(ONE).await["retry"], true);
    program.says("ready").await;
    assert_eq!(mac.images().len(), 1);
    assert_eq!(mac.count("pull"), 1);
    assert!(
        mac.read("calls").contains(&format!("pull {IMAGE}\n")),
        "a movable tag"
    );
    assert_eq!(
        mac.folders("state/tart-incoming/cache/OCIs/ghcr.io/example/macos-tahoe-xcode"),
        [""; 0]
    );
    let excluded = mac.read("not-in-backup");
    assert!(excluded.contains("state/tart\n") && excluded.contains("state/tart-incoming\n"));
    assert!(excluded.lines().all(|l| l.starts_with("addexclusion ")));
    service.give(vec![build(TWO, "true")]);
    let end = service.end_of(TWO).await;
    assert_eq!(end["status"], "succeeded", "{end}");
}

// Tart deletes what lies in its temporary folder with every command but `pull`.
#[tokio::test]
async fn a_download_that_broke_off_goes_on_where_it_was() {
    let mac = Mac::without_image();
    mac.write("break-pull", "50");
    let service = Service::new(vec![]).await;
    let mut settings = mac.settings();
    settings.limits.check = Duration::from_millis(100);
    settings.limits.again = Duration::from_secs(3600);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says("could not be fetched: the network is gone")
        .await;
    service.more_polls(3).await;
    assert_eq!(mac.count("pull"), 1, "no pause after a failure");
    std::fs::remove_file(mac.path("break-pull")).unwrap();
    // A command for a VM meanwhile.
    let stop = Command::new(mac.path("tools/tart"))
        .env("TART_HOME", mac.path("state/tart"))
        .args(["stop", "nothing"])
        .stderr(Stdio::null())
        .status();
    assert!(!stop.unwrap().success());
    mac.end_the_pause();
    program.says("ready").await;
    assert_eq!(mac.read("pulls"), "0\n50\n");
}

// Tart says how far it is in one stream and what is wrong in the other, and a computer that
// is busy reads both at once, in any order.
#[tokio::test]
async fn a_download_that_broke_off_says_why() {
    let mac = Mac::without_image();
    mac.write("break-pull", "50");
    let images = Images::new(&mac.settings());
    let busy = tokio::spawn(async {
        loop {
            std::thread::sleep(Duration::from_millis(40));
            tokio::time::sleep(Duration::from_millis(1)).await;
        }
    });
    for _ in 0..20 {
        let broken = images.run(&Job::Fetch(IMAGES[2]), |_| {}).await;
        let why = broken.unwrap_err().why().to_string();
        assert!(why.ends_with(": the network is gone"), "{why}");
        // Each try is the first one.
        std::fs::remove_file(mac.path("state/ios-image/failure.json")).unwrap();
    }
    busy.abort();
}

#[tokio::test]
async fn a_download_that_stands_still_is_ended() {
    let mac = Mac::without_image();
    mac.write("hang-pull", "25");
    let mut settings = mac.settings();
    settings.limits.stall = Duration::from_secs(1);
    let images = Images::new(&settings);
    let job = Job::Fetch(IMAGES[2]);
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    let Broken::Off(why) = broken else {
        panic!("{broken:?}")
    };
    assert!(why.contains("nothing more came"), "{why}");
    // One that only takes its time is not.
    std::fs::remove_file(mac.path("hang-pull")).unwrap();
    mac.write("slow-pull", "");
    settings.limits.stall = Duration::from_millis(1100);
    let images = Images::new(&settings);
    images.run(&job, |_| {}).await.unwrap();
    assert_eq!(mac.read("pulls"), "0\n25\n");
    assert_eq!(mac.read("awake").lines().count(), 2, "the Mac may sleep");
}

#[tokio::test]
async fn a_download_that_never_works_costs_the_home_no_more() {
    let mac = Mac::without_image();
    mac.write("break-pull", "25");
    let mut settings = mac.settings();
    settings.limits.check = Duration::from_millis(20);
    settings.limits.again = Duration::from_millis(1);
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("tries brought nothing").await;
    let pulls = mac.count("pull");
    assert!((10..13).contains(&pulls), "{pulls}");
    assert!(!mac.path("state/tart-incoming").exists(), "its space");
    service.more_polls(10).await;
    assert_eq!(mac.count("pull"), pulls);
    program.end().await;
    // A new start does not bring the next one forward.
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("tries brought nothing").await;
    service.more_polls(10).await;
    assert_eq!(mac.count("pull"), pulls);
    program.end().await;
    // Another program may do better.
    settings.program += 1;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    wait_for("the next try", || mac.count("pull") > pulls).await;
}

#[tokio::test]
async fn what_broke_off_goes_on_when_the_program_starts() {
    let mac = Mac::without_image();
    mac.write("break-pull", "25");
    let mut settings = mac.settings();
    settings.limits.check = Duration::from_millis(20);
    settings.limits.again = Duration::from_secs(3600);
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    wait_for("the end of the first try", || {
        mac.path("state/ios-image/failure.json").exists()
    })
    .await;
    service.more_polls(5).await;
    assert_eq!(mac.count("pull"), 1);
    program.end().await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    wait_for("the next try", || mac.count("pull") == 2).await;
    service.more_polls(5).await;
    assert_eq!(mac.count("pull"), 2);
}

#[tokio::test]
async fn only_one_job_at_a_time() {
    let mac = Mac::without_image();
    mac.write("hang-pull", "0");
    let settings = mac.settings();
    let images = Images::new(&settings);
    let job = Job::Fetch(IMAGES[2]);
    let first = images.run(&job, |_| {});
    let second = async {
        wait_for("the download", || mac.count("pull") == 1).await;
        // Another process, as far as the locks can tell.
        let other = Images::new(&settings);
        other.run(&Job::Fetch(IMAGES[1]), |_| {}).await
    };
    let broken = tokio::select! {
        done = first => panic!("{done:?}"),
        done = second => done.unwrap_err(),
    };
    assert!(
        broken.why().contains("only one job at a time: fetching"),
        "{broken:?}"
    );
    assert_eq!(mac.count("pull"), 1);
}

#[tokio::test]
async fn a_job_fetches_nothing_that_has_come_meanwhile() {
    let mac = Mac::new();
    let images = Images::new(&mac.settings());
    let image = images.run(&Job::Fetch(IMAGES[2]), |_| {}).await.unwrap();
    assert_eq!(image.record.from, IMAGE);
    assert_eq!(mac.count("pull"), 0);
}

// Such a build has to wait for another Mac instead of failing here.
#[tokio::test]
async fn a_mac_gets_only_builds_for_the_images_it_has() {
    let mac = Mac::new();
    let mut a = build(ONE, "true");
    a["tart_image"] = OTHER_IMAGE.into();
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["retry"], true);
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("does not have the image ghcr.io/"), "{note}");
    let poll = service.last_poll();
    assert!(
        poll.contains("&cannot_fetch=") && poll.contains("%3A26.5"),
        "{poll}"
    );
    assert!(!poll.contains("26.6"), "{poll}");
    assert_eq!(mac.count("pull"), 0);
}

#[tokio::test]
async fn a_disk_that_fills_up_ends_a_job_and_gives_its_space_back() {
    let mac = Mac::without_image();
    mac.write("hang-pull", "25");
    let settings = mac.settings();
    let images = Images::new(&settings);
    let job = Job::Fetch(IMAGES[2]);
    let run = images.run(&job, |_| {});
    let fill = async {
        wait_for("the download", || mac.path("pulls").exists()).await;
        mac.write("free-gb", "14");
        std::future::pending::<()>().await;
    };
    let broken = tokio::select! {
        done = run => done.unwrap_err(),
        () = fill => unreachable!(),
    };
    assert!(matches!(&broken, Broken::ForGood(why) if why.contains("nearly full: 14 GB")));
    assert!(!mac.path("state/tart-incoming").exists());
}

// The half that is there has cost the home a long download.
#[tokio::test]
async fn a_job_goes_on_later_when_nobody_can_see_the_free_space() {
    let mac = Mac::without_image();
    mac.write("hang-pull", "25");
    let images = Images::new(&mac.settings());
    let job = Job::Fetch(IMAGES[2]);
    let run = images.run(&job, |_| {});
    let half = mac.path("state/tart-incoming/tmp/half");
    let has_half = || std::fs::read_to_string(&half).is_ok_and(|t| t.trim() == "25");
    let blind = async {
        wait_for("the half", has_half).await;
        mac.write("fail-df", "3");
        std::future::pending::<()>().await;
    };
    let broken = tokio::select! {
        done = run => done.unwrap_err(),
        () = blind => unreachable!(),
    };
    assert!(matches!(&broken, Broken::Off(why) if why.contains("could not be measured")));
    std::fs::remove_file(mac.path("hang-pull")).unwrap();
    mac.end_the_pause();
    images.run(&job, |_| {}).await.unwrap();
    assert_eq!(mac.read("pulls"), "0\n25\n");
}

#[tokio::test]
async fn only_as_many_images_stay_as_the_owner_wants() {
    let mac = Mac::new();
    mac.has("26.6", OTHER_IMAGE);
    let images = Images::new(&mac.settings());
    // The other one was needed last.
    images.mark_used(&images.of(Platform::Ios, IMAGE).unwrap());
    tokio::time::sleep(Duration::from_millis(20)).await;
    images.mark_used(&images.of(Platform::Ios, OTHER_IMAGE).unwrap());
    // One that the service does not name any more.
    mac.has("26.5", "ghcr.io/example/macos-tahoe-xcode@sha256:4");
    assert!(images.of(Platform::Ios, IMAGE).is_none());
    images.run(&Job::Fetch(IMAGES[2]), |_| {}).await.unwrap();
    assert_eq!(images.here().len(), 2);
    assert!(!mac.images().contains(&HAS.to_string()));

    let mut settings = mac.settings();
    settings.keep_images = 1;
    let mut catalog = IMAGES.to_vec();
    catalog[0].macos = 26;
    settings.catalog = catalog.leak();
    let images = Images::new(&settings);
    images
        .run(&Job::Fetch(settings.catalog[0]), |_| {})
        .await
        .unwrap();
    let here = images.here();
    assert_eq!((here.len(), here[0].record.xcode.as_str()), (1, "27.3"));
}

// ---- does CocoaPods work in a ready-made one? ----

/// What was called in the machine of the image with this name.
fn calls_in(mac: &Mac, image: &str) -> String {
    let calls = mac.path(&format!("state/tart/vms/{image}/home/guest-calls"));
    std::fs::read_to_string(calls).unwrap_or_default()
}

const TAKES_JSON_AWAY: &str = "gem uninstall json --version >= 3 --executables";

#[tokio::test]
async fn cocoapods_is_repaired_in_an_image_that_was_fetched() {
    let mac = Mac::without_image();
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/json-3", "");
    let service = Service::new(vec![]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    let looked = || {
        let images = Images::new(&mac.settings());
        let here = images.here();
        here.iter().any(|i| i.record.recipe > 0) && images.job().is_none()
    };
    wait_for("the look into the image", looked).await;
    program.says("ready").await;
    let images = mac.images();
    assert_eq!((images.len(), mac.count("pull")), (1, 1), "{images:?}");
    let record = Record::read(&mac.path("state/tart/vms").join(&images[0])).unwrap();
    assert_eq!(
        (record.pods.as_deref(), record.from.as_str()),
        (Some(""), IMAGE)
    );
    let calls = calls_in(&mac, &images[0]);
    assert_eq!(calls.matches(TAKES_JSON_AWAY).count(), 1, "{calls}");
    // What is written has to be on its disk, after the look and after the first start.
    let outside = mac.read("calls");
    let ends = calls.lines().filter(|c| *c == "shutdown -h now");
    assert_eq!(ends.count(), 2, "{calls}");
    assert!(!outside.contains("stop iogridd-making"), "{outside}");
    // It reaches no more than a build, and gets nothing of this Mac.
    let run = outside.lines().find(|c| c.starts_with("run ")).unwrap();
    assert!(run.contains("--net-softnet-block=@host,"), "{run}");
    assert!(!run.contains("--dir"), "{run}");

    let command = r#"[ ! -e ~/json-3 ] && ruby -e 'require "active_support/json"'"#;
    service.give(vec![build(ONE, command)]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    // One look, the first start of the iPhone, a trial of that, and the build.
    assert_eq!((mac.count("run"), mac.left()), (4, vec![]));
}

#[tokio::test]
async fn an_image_from_an_older_program_is_looked_into_once() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &["json-3"]);
    mac.has("26.6", OTHER_IMAGE);
    let settings = mac.settings();
    let images = Images::new(&settings);
    let list = image::list(&settings).await.concat();
    let words = "nobody has looked yet whether CocoaPods works in it";
    assert_eq!(list.matches(words).count(), 1, "{list}");
    // A copy that a killed program left is no image that was begun.
    let making = mac.path("state/tart/vms/iogridd-making");
    std::fs::create_dir_all(&making).unwrap();
    let left = Record {
        xcode: "26.5".into(),
        from: IMAGE.into(),
        ..Record::default()
    };
    left.write(&making).unwrap();

    let service = Service::new(vec![]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let new = || images.of(Platform::Ios, IMAGE).filter(|i| i.name != HAS);
    wait_for("the new image", || {
        new().is_some() && images.job().is_none()
    })
    .await;
    assert_eq!(mac.images().len(), 2, "{:?}", mac.images());
    assert!(mac.images().contains(&HAS_OTHER.to_string()));
    assert!(calls_in(&mac, &new().unwrap().name).contains(TAKES_JSON_AWAY));
    let list = image::list(&settings).await.concat();
    assert!(!list.contains("CocoaPods"), "{list}");
    assert!(images.to_better().await.is_none());
    service.more_polls(3).await;
    let made = (mac.count("run"), mac.count("pull"), mac.left());
    assert_eq!(made, (1, 0, vec![]));
}

#[tokio::test]
async fn an_image_in_which_cocoapods_works_stays_as_it_is() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &[]);
    let images = Images::new(&mac.settings());
    let job = images.to_better().await.unwrap();
    let image = images.run(&job, |_| {}).await.unwrap();
    assert_eq!((image.name.as_str(), mac.images()), (HAS, vec![HAS.into()]));
    assert_eq!(images.here()[0].record.pods.as_deref(), Some(""));
    assert_eq!((mac.count("run"), mac.left()), (1, vec![]));
    assert!(images.to_better().await.is_none());
}

#[tokio::test]
async fn a_mac_builds_with_an_image_in_which_cocoapods_cannot_be_repaired() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &["json-3", "no-json"]);
    let settings = mac.settings();
    let images = Images::new(&settings);
    let job = images.to_better().await.unwrap();
    let (said, say) = listener();
    let image = images.run(&job, say).await.unwrap();
    let why = "unknown keyword: quirks_mode (ArgumentError)";
    let said = said.lock().unwrap().clone();
    assert!(
        said.contains(&format!("CocoaPods does not work: {why}")),
        "{said}"
    );
    // Whatever was tried is not in the image.
    assert_eq!((image.name.as_str(), mac.images()), (HAS, vec![HAS.into()]));
    assert_eq!(mac.left(), [""; 0]);
    let list = image::list(&settings).await.concat();
    let words = format!("; CocoaPods does not work in it: exit 1, {why}");
    assert!(list.contains(&words), "{list}");
    assert!(images.to_better().await.is_none());
    let service = Service::new(vec![build(ONE, "true")]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
}

#[tokio::test]
async fn a_look_that_brings_no_answer_costs_no_builds() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &["hang-ruby"]);
    let mut settings = mac.settings();
    settings.limits.look_into = Duration::from_secs(2);
    settings.limits.again = Duration::from_millis(1);
    let images = Images::new(&settings);
    let job = images.to_better().await.unwrap();
    for n in 1..=3 {
        let broken = images.run(&job, |_| {}).await.unwrap_err();
        assert!(broken.why().contains("nobody could look into the image"));
        assert_eq!(matches!(broken, Broken::ForGood(_)), n == 3, "{broken:?}");
        assert_eq!((mac.images(), mac.left()), (vec![HAS.into()], vec![]));
    }
    // The next try comes a day later, and builds do not wait for it.
    assert_eq!(in_words(images.pause_left(&job)), "24 hours");
    let service = Service::new(vec![build(ONE, "true")]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(images.here()[0].record.pods, None);
}

#[tokio::test]
async fn a_download_is_no_less_good_when_nobody_can_look_into_it() {
    let mac = Mac::without_image();
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/hang-ruby", "");
    let mut settings = mac.settings();
    settings.limits.look_into = Duration::from_secs(2);
    let images = Images::new(&settings);
    let (said, say) = listener();
    let image = images.run(&Job::Fetch(IMAGES[2]), say).await.unwrap();
    let said = said.lock().unwrap().clone();
    assert!(said.contains("nobody could look into the image"), "{said}");
    assert_eq!((mac.images(), mac.left()), (vec![image.name], vec![]));
    // The look comes again, and it has its own tries.
    let job = images.to_better().await.unwrap();
    assert!(
        matches!(job, Job::Look(_)) && !images.pauses(&job),
        "{job:?}"
    );
    assert!(job.what().contains("looking into the image for Xcode 26.5"));
}

#[tokio::test]
async fn an_image_with_a_new_version_goes_when_the_program_was_killed() {
    let mac = Mac::without_image();
    let old = mac.has_unseen("26.5", IMAGE, &[]);
    let new = old.with_file_name("iogridd-image-26.5-new");
    std::fs::rename(&old, &new).unwrap();
    let mut record = Record::read(&new).unwrap();
    record.pods = Some(String::new());
    record.write(&new).unwrap();
    let images = Images::new(&mac.settings());
    // Nobody has looked into this one, and there is no other.
    mac.has_unseen("26.6", OTHER_IMAGE, &[]);
    for old in [Mac::has_unseen, Mac::has_cold] {
        old(&mac, "26.5", IMAGE, &[]);
        assert_eq!(mac.images().len(), 3);
        images.sweep().await;
        assert_eq!(mac.images(), ["iogridd-image-26.5-new", HAS_OTHER]);
    }
}

#[tokio::test]
async fn a_look_has_no_build_beside_it() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &[]);
    let images = Images::new(&mac.settings());
    let job = images.to_better().await.unwrap();
    let build = images.place_for_a_build().unwrap();
    let look = images.run(&job, |_| {});
    let builds = async {
        tokio::time::sleep(Duration::from_millis(500)).await;
        assert_eq!(mac.count("clone"), 0);
        // One more may begin meanwhile, and the look waits for that one too.
        let another = images.place_for_a_build().unwrap();
        drop(build);
        tokio::time::sleep(Duration::from_millis(500)).await;
        assert_eq!(mac.count("clone"), 0);
        drop(another);
    };
    let (looked, ()) = tokio::join!(look, builds);
    looked.unwrap();
    assert_eq!(mac.count("clone"), 1);
}

// Else a build that comes in between would have to go to another Mac.
#[tokio::test]
async fn no_build_gets_a_fetched_image_before_the_look() {
    let mac = Mac::without_image();
    let images = Images::new(&mac.settings());
    let fetched = tokio::spawn({
        let images = Images::new(&mac.settings());
        async move { images.run(&Job::Fetch(IMAGES[2]), |_| {}).await }
    });
    let mut early = 0;
    while !fetched.is_finished() {
        let unseen = images.here().iter().any(|i| i.record.pods.is_none());
        early += usize::from(unseen && images.place_for_a_build().is_ok());
        tokio::time::sleep(Duration::from_millis(1)).await;
    }
    fetched.await.unwrap().unwrap();
    // With the last look at the record it may have been seen meanwhile.
    assert!(early <= 1, "{early} times");
}

#[tokio::test]
async fn an_own_image_that_was_begun_stays_before_all_looks() {
    let mac = Mac::without_image();
    mac.has_unseen("26.6", OTHER_IMAGE, &[]);
    let making = mac.path("state/tart/vms/iogridd-making");
    std::fs::create_dir_all(&making).unwrap();
    let begun = Record {
        xcode: "26.5".into(),
        build: "17F42".into(),
        ..Record::default()
    };
    begun.write(&making).unwrap();
    let images = Images::new(&mac.settings());
    assert!(images.to_better().await.is_none());
    std::fs::remove_dir_all(&making).unwrap();
    assert!(images.to_better().await.is_some());
}

#[tokio::test]
async fn nobody_looks_into_an_image_without_the_space_for_a_copy() {
    let mac = Mac::without_image();
    mac.has_unseen("26.5", IMAGE, &[]);
    let images = Images::new(&mac.settings());
    mac.write("free-gb", "43");
    assert!(images.to_better().await.is_none());
    mac.write("free-gb", "44");
    assert!(images.to_better().await.is_some());
}

// A Mac with an Xcode of its own can have a ready-made image for another version.
#[tokio::test]
async fn an_own_image_comes_before_the_look_into_another_one() {
    let mac = a_mac_with_faults(&[("json-3", "")]);
    mac.has_unseen("26.6", OTHER_IMAGE, &[]);
    let images = Images::new(&mac.settings());
    let mut own = 0;
    let next = async || match images.wanted(Platform::Ios).await.unwrap() {
        Some(own) => Some(own),
        None => images.to_better().await,
    };
    while let Some(job) = next().await {
        images.run(&job, |_| {}).await.unwrap();
        own += usize::from(matches!(job, Job::Make(_)));
    }
    // The first image, and the copy of it with the iPhone.
    assert_eq!(own, 2);
    let here = images.here();
    assert_eq!(here.len(), 2);
    for image in here {
        assert_eq!(image.record.pods.as_deref(), Some(""), "{image:?}");
        let calls = calls_in(&mac, &image.name);
        assert_eq!(calls.matches(TAKES_JSON_AWAY).count(), 1, "{calls}");
    }
}

// ---- the first start of the iPhone in a ready-made one ----

/// A Mac with this many places for builds. Nobody has started the iPhone of its image.
fn a_mac_with_a_cold_image(places: usize, faults: &[&str]) -> (Mac, Settings) {
    let mac = Mac::without_image();
    mac.has_cold("26.5", IMAGE, faults);
    let mut settings = mac.settings();
    settings.max_builds = places;
    settings.limits.check = Duration::from_millis(100);
    (mac, settings)
}

/// The image got its first start, and nothing goes on any more.
fn is_warm(images: &Images) -> bool {
    let warm = |i: Image| i.record.recipe == RECIPE;
    images.of(Platform::Ios, IMAGE).is_some_and(warm) && images.job().is_none()
}

/// A build that runs until the file `go` is on the Mac.
fn until_go(mac: &Mac, attempt: &str) -> Value {
    let go = mac.path("go");
    let wait = format!("until [ -e {} ]; do sleep 0.05; done", go.display());
    build(attempt, &format!("echo {attempt} runs; {wait}"))
}

/// The iPhone in the copy is in its first start.
fn is_starting(mac: &Mac) -> bool {
    mac.path(MAKING_HOME).join("iphone").exists()
}

#[tokio::test]
async fn a_ready_made_image_gets_its_first_start_beside_a_build() {
    let (mac, settings) = a_mac_with_a_cold_image(2, &["hang-iphone"]);
    let images = Images::new(&settings);
    let words = "; a build waits longer for its simulator: its iPhone has not started yet";
    let list = image::list(&settings).await.concat();
    assert!(list.ends_with(words), "{list}");
    let service = Service::new(vec![until_go(&mac, ONE)]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, &format!("{ONE} runs")).await;
    wait_for("the first start", || is_starting(&mac)).await;
    // The second place is there for it, and the first one for builds.
    service.more_polls(5).await;
    assert!(is_starting(&mac) && service.running_only());
    program.says("building (1 at the moment)").await;
    assert_eq!(*program.here.lock().unwrap(), ["an iOS build"]);
    std::fs::remove_file(mac.path("faults/hang-iphone")).unwrap();
    std::fs::remove_file(mac.path(MAKING_HOME).join("hang-iphone")).unwrap();
    // The one that hangs. The next try is a new copy.
    let old = images.of(Platform::Ios, IMAGE).unwrap();
    program.end().await;
    assert_eq!((mac.left(), mac.images()), (vec![], vec![old.name.clone()]));
    assert_eq!(images.pausing(Platform::Ios), [""; 0]);

    let service = Service::new(vec![until_go(&mac, TWO)]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(TWO, &format!("{TWO} runs")).await;
    wait_for("the warm image", || is_warm(&images)).await;
    assert!(service.running_only());
    mac.write("go", "");
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    // It took the place of the old one, and the next build has it.
    let new = images.of(Platform::Ios, IMAGE).unwrap();
    assert_eq!(mac.images(), std::slice::from_ref(&new.name));
    assert_ne!(new.name, old.name);
    let calls = calls_in(&mac, &new.name);
    assert!(calls.contains("dyld_shared_cache update"), "{calls}");
    service.give(vec![build(THREE, "echo the iPhone is $(cat ~/iphone)")]);
    service.hears(THREE, "the iPhone is whole").await;
    wait_for("the last build to be over", || {
        program.here.lock().unwrap().is_empty()
    })
    .await;
    let list = image::list(&settings).await.concat();
    assert!(!list.contains("simulator"), "{list}");
    assert_eq!(mac.count("pull"), 0);
}

#[tokio::test]
async fn a_build_ends_the_first_start_when_it_needs_its_place() {
    for places in [1, 2] {
        let (mac, settings) = a_mac_with_a_cold_image(places, &["hang-iphone"]);
        let images = Images::new(&settings);
        let service = Service::new(vec![]).await;
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        program.says("ready").await;
        let mut builds = vec![until_go(&mac, ONE), until_go(&mac, TWO)];
        builds.truncate(places);
        let last = [ONE, TWO][places - 1];
        if places == 2 {
            service.give(vec![builds[0].clone()]);
            service.hears(ONE, &format!("{ONE} runs")).await;
        }
        wait_for("the first start", || is_starting(&mac)).await;
        service.give(builds);
        service.hears(last, &format!("{last} runs")).await;
        // Its machine was gone before that of the build came.
        let calls = mac.read("calls");
        let vm = format!("iogridd-ios-{last}");
        let is_run = |c: &str| c.starts_with("run ") && c.contains(&vm);
        let run = calls.lines().position(is_run).unwrap();
        let gone = calls.lines().position(|c| c == "delete iogridd-making");
        assert!(gone.is_some_and(|gone| gone < run), "{calls}");
        // And there is none beside as many builds as this Mac carries.
        let clones = mac.count("clone");
        service.more_polls(10).await;
        assert_eq!(mac.count("clone"), clones);
        assert!(!is_starting(&mac) && service.running_only());
        assert_eq!(images.pausing(Platform::Ios), [""; 0], "that is no failure");
        // It comes again when a build is over.
        std::fs::remove_file(mac.path("faults/hang-iphone")).unwrap();
        mac.write("go", "");
        assert_eq!(service.end_of(last).await["status"], "succeeded");
        wait_for("the warm image", || is_warm(&images)).await;
        assert_eq!(mac.images().len(), 1);
    }
}

#[tokio::test]
async fn an_iphone_that_does_not_start_costs_a_ready_made_image_nothing() {
    let (mac, settings) = a_mac_with_a_cold_image(1, &["no-iphone-in-a-copy"]);
    let images = Images::new(&settings);
    for pause in ["24 hours", "48 hours"] {
        let job = images.to_better().await.unwrap();
        assert!(matches!(job, Job::Warm(_)), "{job:?}");
        let broken = images.run(&job, |_| {}).await.unwrap_err();
        assert!(broken.why().contains("Unable to boot"), "{broken:?}");
        assert_eq!((mac.images(), mac.left()), (vec![HAS.into()], vec![]));
        // Not at once again.
        assert_eq!(in_words(images.pause_left(&job)), pause);
        assert!(images.to_better().await.is_none());
        if pause == "24 hours" {
            mac.end_the_pause();
        }
    }
    let clones = mac.count("clone");
    let service = Service::new(vec![]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.more_polls(10).await;
    assert_eq!(mac.count("clone"), clones, "a restart is no reason");
    let list = image::list(&settings).await;
    let words = "the last try: the iPhone in the image is not ready: ";
    assert!(list[1].starts_with(words), "{list:?}");
    service.give(vec![build(ONE, "true")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
}

// The owner may run machines of his own, and a Mac carries two.
#[tokio::test]
async fn a_full_mac_keeps_the_first_start_only_from_beginning() {
    let (mac, settings) = a_mac_with_a_cold_image(1, &[]);
    let images = Images::new(&settings);
    let full = "The number of VMs exceeds the system limit (other running VMs: one, two)";
    mac.write("fail-run", full);
    for _ in 0..4 {
        let job = images.to_better().await.unwrap();
        assert!(matches!(job, Job::Warm(_)), "{job:?}");
        let broken = images.run(&job, |_| {}).await.unwrap_err();
        assert!(matches!(&broken, Broken::Off(why) if why.contains("two virtual machines run")));
        assert_eq!((mac.images(), mac.left()), (vec![HAS.into()], vec![]));
        // Soon again, however often it was so.
        assert_eq!(images.pause_left(&job).as_secs().div_ceil(60), 1);
        assert!(images.to_better().await.is_none());
        mac.end_the_pause();
    }
    std::fs::remove_file(mac.path("fail-run")).unwrap();
    let job = images.to_better().await.unwrap();
    images.run(&job, |_| {}).await.unwrap();
    assert!(is_warm(&images));
}

#[tokio::test]
async fn an_image_whose_iphone_does_not_start_holds_up_no_other_one() {
    let (mac, settings) = a_mac_with_a_cold_image(1, &["no-iphone-in-a-copy"]);
    mac.has_cold("26.6", OTHER_IMAGE, &[]);
    let images = Images::new(&settings);
    let first = images.to_better().await.unwrap();
    images.run(&first, |_| {}).await.unwrap_err();
    std::fs::remove_file(mac.path("faults/no-iphone-in-a-copy")).unwrap();
    let second = images.to_better().await.unwrap();
    let image = images.run(&second, |_| {}).await.unwrap();
    assert_eq!(image.record.recipe, RECIPE);
    assert_ne!(first.what(), second.what());
    // And that it worked with the other one ends no pause.
    assert_eq!(in_words(images.pause_left(&first)), "24 hours");
    assert!(images.to_better().await.is_none());
    assert_eq!(mac.images().len(), 2);
}

// Between the choice of a build and its copy, a new version can take the place of the image.
#[tokio::test]
async fn a_build_gets_the_image_that_took_the_place_of_its_own() {
    let (mac, settings) = a_mac_with_a_cold_image(2, &[]);
    let runner = Runner::new(RunnerKind::Tart, &settings);
    let images = &runner.tart.images;
    let chosen = images.of(Platform::Ios, IMAGE).unwrap();
    let job = images.to_better().await.unwrap();
    // Somebody copies the old one right now.
    let copying = images.copying.read().await;
    let warm = images.run(&job, |_| {});
    let copied = async {
        wait_for("the new one", || mac.images().len() == 2).await;
        tokio::time::sleep(Duration::from_millis(300)).await;
        assert!(mac.images().contains(&chosen.name));
        drop(copying);
    };
    let (new, ()) = tokio::join!(warm, copied);
    let new = new.unwrap();
    assert_eq!(mac.images(), std::slice::from_ref(&new.name));
    runner.trial(&chosen, &Stop::default()).await;
    assert_eq!(mac.clones(&new.name), 1);
    assert_eq!(runner.tart.trouble_with(&chosen), None);
}

#[tokio::test]
async fn a_build_finds_an_image_while_a_new_version_takes_its_place() {
    let mac = Mac::new();
    let runner = Runner::new(RunnerKind::Tart, &mac.settings());
    runner.ready().await.unwrap();
    let images = &runner.tart.images;
    let is_changing = images.copying.write().await;
    let soon = Duration::from_millis(500);
    let ready = tokio::time::timeout(soon, runner.ready()).await;
    assert!(ready.is_err(), "{ready:?}");
    let of = tokio::time::timeout(soon, images.of_a_build(Platform::Ios, IMAGE)).await;
    assert!(of.is_err(), "{of:?}");
    drop(is_changing);
    runner.ready().await.unwrap();
    assert_eq!(
        images.of_a_build(Platform::Ios, IMAGE).await.unwrap().name,
        HAS
    );
}

// It had its name already, and the old one was not gone yet.
#[tokio::test]
async fn a_first_start_that_was_stopped_at_its_end_is_not_done_again() {
    let (mac, settings) = a_mac_with_a_cold_image(1, &[]);
    let images = Images::new(&settings);
    let job = images.to_better().await.unwrap();
    let copying = images.copying.read().await;
    tokio::select! {
        done = images.run(&job, |_| {}) => panic!("{done:?}"),
        () = wait_for("the new one", || mac.images().len() == 2) => {}
    }
    drop(copying);
    // Somebody asks at the same moment whether a job runs.
    let lock = std::fs::File::open(mac.path("state/ios-image/job.lock")).unwrap();
    lock.lock_shared().unwrap();
    let asks = async {
        tokio::time::sleep(Duration::from_millis(200)).await;
        lock.unlock().unwrap();
    };
    tokio::join!(images.forget_the_copy(), asks);
    let left = mac.images();
    assert_eq!((left.len(), mac.left()), (1, vec![]));
    assert_ne!(left, [HAS]);
    assert!(images.to_better().await.is_none());
}

#[tokio::test]
async fn an_owner_reads_that_the_first_start_has_too_little_space() {
    let (mac, settings) = a_mac_with_a_cold_image(1, &[]);
    let images = Images::new(&settings);
    mac.write("free-gb", "51");
    assert!(images.to_better().await.is_none());
    let why = "no newer one can be made: too little space: 51 GB free, 52 GB needed";
    assert_eq!(image::list(&settings).await[1], why);
    mac.write("free-gb", "52");
    assert_eq!(image::list(&settings).await.len(), 1);
    assert!(images.to_better().await.is_some());
}

#[tokio::test]
async fn no_iphone_starts_while_no_machine_does() {
    let (mac, settings) = a_mac_with_a_cold_image(1, &[]);
    let runner = Runner::new(RunnerKind::Tart, &settings);
    let image = runner.tart.images.of(Platform::Ios, IMAGE).unwrap();
    runner.trial(&image, &Stop::default()).await;
    mac.write("fail-run", "no memory");
    runner.trial(&image, &Stop::default()).await;
    assert!(runner.tart.trouble().is_some());
    assert!(runner.tart.job().await.is_none());
    std::fs::remove_file(mac.path("fail-run")).unwrap();
    runner.trial(&image, &Stop::default()).await;
    let job = runner.tart.job().await;
    assert!(matches!(job, Some(Job::Warm(_))), "{job:?}");
}

#[tokio::test]
async fn an_owner_who_pauses_his_mac_ends_the_first_start_too() {
    let (mac, settings) = a_mac_with_a_cold_image(2, &["hang-iphone"]);
    let paused = mac.path("paused");
    let why = move || paused.exists().then(|| "the owner has paused it".into());
    let runner = Runner::new(RunnerKind::Tart, &settings).pause_when(why);
    let service = Service::new(vec![]).await;
    let _program = mac.start_runner(runner, &service);
    wait_for("the first start", || is_starting(&mac)).await;
    mac.write("paused", "");
    let making = mac.path("state/tart/vms/iogridd-making");
    wait_for("its end", || !making.exists()).await;
    let clones = mac.count("clone");
    service.more_polls(5).await;
    assert_eq!((mac.count("clone"), mac.left()), (clones, vec![]));
}

// The service answers a question after some seconds when it has nothing. Nobody waits for that
// when he pauses his Mac, or lets it go on.
#[tokio::test]
async fn a_pause_ends_the_question_that_waits() {
    let mac = Mac::new();
    let (paused, wanted) = (mac.path("paused"), mac.path("paused"));
    let why = move || paused.exists().then(|| "the owner has paused it".into());
    let runner = Runner::new(RunnerKind::Tart, &mac.settings())
        .pause_when(why)
        .moves_when(move || wanted.exists());
    let service = Service::new(vec![]).await;
    let _program = mac.start_runner(runner, &service);
    service.more_polls(2).await;
    service.seen().poll_takes = Duration::from_secs(12);
    service.more_polls(1).await;
    let moves = || service.last_poll().contains("&renews=true");
    assert!(!service.last_poll().contains("cannot_build") && !moves());
    let begun = Instant::now();
    mac.write("paused", "");
    let says = || service.last_poll().contains("&cannot_build=");
    wait_for("the pause", says).await;
    assert!(moves(), "a phone here is not told of the pause");
    std::fs::remove_file(mac.path("paused")).unwrap();
    wait_for("the end of the pause", || !says()).await;
    assert!(!moves());
    let took = begun.elapsed();
    assert!(took < Duration::from_secs(8), "{took:?}");
    // And while nothing changes the question stays open.
    let polls = service.seen().polls.len();
    tokio::time::sleep(Duration::from_millis(900)).await;
    assert_eq!(service.seen().polls.len(), polls);
}

// An administrator can stop a Mac. It takes nothing new then, and whoever has a phone open there keeps it.
#[tokio::test]
async fn phones_move_only_when_its_owner_wants_his_mac_back() {
    let mac = Mac::new();
    let (stopped, wanted) = (mac.path("stopped"), mac.path("wanted-back"));
    let why = move || stopped.exists().then(|| "ioGrid has stopped it".into());
    let runner = Runner::new(RunnerKind::Tart, &mac.settings())
        .pause_when(why)
        .moves_when(move || wanted.exists());
    let service = Service::new(vec![]).await;
    let _program = mac.start_runner(runner, &service);
    let says = |word: &str| service.last_poll().contains(word);
    mac.write("stopped", "");
    wait_for("the stop", || says("&cannot_build=")).await;
    service.more_polls(3).await;
    assert!(!says("&renews=true"), "a stop closes the phones here");
    mac.write("wanted-back", "");
    wait_for("the word of its owner", || says("&renews=true")).await;
    assert!(says("&cannot_build="));
    std::fs::remove_file(mac.path("wanted-back")).unwrap();
    wait_for("the end of that", || !says("&renews=true")).await;
    assert!(says("&cannot_build="));
}

// A MacBook on its battery with the lid closed wakes for a minute now and then and sleeps
// again in the middle of a build. On the mains it is held awake, but not while it is paused.
#[tokio::test]
async fn a_mac_that_only_dozes_takes_nothing() {
    let mac = Mac::new();
    mac.write("on-battery", "");
    mac.write("lid-closed", "");
    let paused = mac.path("paused");
    let why = move || paused.exists().then(|| "the owner has paused it".into());
    let runner = Runner::new(RunnerKind::Tart, &mac.settings()).pause_when(why);
    let service = Service::new(vec![build(ONE, "true")]).await;
    let program = mac.start_runner(runner, &service);
    service.more_polls(3).await;
    let says = |what: &str| service.last_poll().contains(what);
    assert!(
        says("cannot_build=preparing%3A+it+runs+on+its+battery"),
        "{}",
        service.last_poll()
    );
    // The order that came all the same goes back at once, to another Mac.
    let end = service.end_of(ONE).await;
    assert_eq!(end["retry"], json!(true), "{end}");
    assert_eq!(mac.count("clone"), 0);
    assert_eq!(mac.held(), 0, "held awake for nothing");
    // He opens it: it builds, and on its battery macOS still decides when it sleeps.
    std::fs::remove_file(mac.path("lid-closed")).unwrap();
    wait_for("the open lid", || !says("cannot_build")).await;
    service.give(vec![build(TWO, "true")]);
    wait_for("the build", || mac.count("clone") == 1).await;
    wait_for("its hold", || mac.held() == 1).await;
    mac.write("paused", "");
    wait_for("the pause", || mac.held() == 0).await;
    std::fs::remove_file(mac.path("paused")).unwrap();
    wait_for("the end of the pause", || mac.held() == 1).await;
    drop(program);
}

// The firewall of the VPN refuses all that a virtual machine sends.
#[tokio::test]
async fn a_mac_with_its_vpn_on_takes_no_builds() {
    let mac = Mac::new();
    mac.write("vpn-is-on", "");
    let service = Service::new(vec![build(ONE, "true")]).await;
    let runner = Runner::new(RunnerKind::Tart, &mac.settings());
    let program = mac.start_runner(runner, &service);
    // The order that came all the same goes back at once, to another Mac.
    let end = service.end_of(ONE).await;
    assert_eq!(end["retry"], json!(true), "{end}");
    assert_eq!(mac.count("clone"), 0);
    wait_for("its owner reads why", || {
        program
            .state
            .lock()
            .unwrap()
            .contains("the VPN of this Mac is on")
    })
    .await;
    let says = |what: &str| service.last_poll().contains(what);
    wait_for("the service hears it", || says("cannot_build=")).await;
    assert!(
        says("has+no+internet") && !says("VPN"),
        "{}",
        service.last_poll()
    );
    // He switches it off, and on again in the middle of a build.
    std::fs::remove_file(mac.path("vpn-is-on")).unwrap();
    wait_for("the end of the VPN", || !says("cannot_build")).await;
    service.give(vec![build(TWO, "echo begins; sleep 600")]);
    service.hears(TWO, "begins").await;
    mac.write("vpn-is-on", "");
    let end = service.end_of(TWO).await;
    // It had begun, so nobody else begins it again without being asked.
    assert_eq!(
        (&end["exit_code"], &end["retry"]),
        (&json!(-1), &Value::Null)
    );
    let said = end.to_string();
    assert!(
        said.contains(tart::NO_INTERNET) && !said.contains("VPN"),
        "{said}"
    );
    assert_eq!(mac.left(), [""; 0]);
}

// Its owner lets it sleep between two orders. While it builds it stays awake all the same.
#[tokio::test]
async fn a_mac_that_may_sleep_is_held_for_a_build_only() {
    let mac = Mac::new();
    let sleeps = mac.path("may-sleep");
    let runner = Runner::new(RunnerKind::Tart, &mac.settings());
    let runner = runner.sleeps_when(move || sleeps.exists());
    let service = Service::new(Vec::new()).await;
    let program = mac.start_runner(runner, &service);
    wait_for("its hold", || mac.held() == 1).await;
    mac.write("may-sleep", "");
    wait_for("the word of its owner", || mac.held() == 0).await;
    assert!(!mac.path("awake").exists());
    service.give(vec![build(ONE, "true")]);
    let end = service.end_of(ONE).await;
    assert_eq!(end["status"], json!("succeeded"), "{end}");
    let holds = mac.read("awake").lines().count();
    assert_eq!(holds, 1, "it could sleep in the middle of a build");
    assert_eq!(mac.held(), 0, "held awake against his word");
    std::fs::remove_file(mac.path("may-sleep")).unwrap();
    wait_for("his other word", || mac.held() == 1).await;
    drop(program);
}

// He pauses it while an order is already on its way to it.
#[tokio::test]
async fn an_order_for_a_mac_that_was_just_paused_goes_back() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "true")]).await;
    let asked = service.clone();
    let why = move || (!asked.seen().polls.is_empty()).then(|| "the owner has paused it".into());
    let runner = Runner::new(RunnerKind::Tart, &mac.settings()).pause_when(why);
    let _program = mac.start_runner(runner, &service);
    let end = service.end_of(ONE).await;
    assert!(!service.seen().polls[0].contains("cannot_build"));
    assert_eq!(
        (&end["status"], &end["retry"]),
        (&json!("failed"), &json!(true)),
        "{end}"
    );
    assert_eq!(mac.count("clone"), 0, "{}", mac.read("calls"));
}

#[tokio::test]
async fn a_large_image_needs_all_its_space() {
    let mac = Mac::without_image();
    let mut settings = mac.settings();
    let large = Ready {
        gb: 84,
        ..settings.catalog[0]
    };
    settings.catalog = Box::leak(Box::new([large]));
    let images = Images::new(&settings);
    // 84 GB for the image and 40 for a build.
    mac.write("free-gb", "123");
    let broken = images.run(&Job::Fetch(large), |_| {}).await.unwrap_err();
    assert_eq!(broken.why(), "too little space: 123 GB free, 124 GB needed");
    assert_eq!(mac.count("pull"), 0);
    mac.write("free-gb", "124");
    images.run(&Job::Fetch(large), |_| {}).await.unwrap();
}

#[tokio::test]
async fn an_image_that_was_fetched_by_hand_is_not_fetched_again() {
    let mac = Mac::without_image();
    let folder = mac.path("state/tart/cache/OCIs/ghcr.io/example/macos-tahoe-xcode/sha256:5");
    std::fs::create_dir_all(&folder).unwrap();
    for file in ["config.json", "disk.img", "nvram.bin"] {
        std::fs::write(folder.join(file), format!("{IMAGE}\n")).unwrap();
    }
    // Its space is not needed a second time.
    mac.write("free-gb", "88");
    let images = Images::new(&mac.settings());
    assert!(images
        .wanted(Platform::Ios)
        .await
        .unwrap_err()
        .contains("88 GB free, 90 GB needed"));
    let half = folder.join("more");
    let mut fill = Command::new("fallocate");
    fill.args(["-l", "2G"]).arg(&half);
    assert!(fill.status().unwrap().success());
    assert!(images.wanted(Platform::Ios).await.unwrap().is_some());
    std::fs::remove_file(half).unwrap();
    mac.write("free-gb", "90");
    let service = Service::new(vec![]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    program.says("ready").await;
    assert_eq!(mac.count("pull"), 0);
    assert!(!mac.path("state/tart/cache").exists());
    service.give(vec![build(ONE, "true")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
}

// ---- making one ----

/// Collects what a job says to the owner.
fn listener() -> (
    Arc<Mutex<String>>,
    impl Fn(&str) + Send + Sync + Clone + 'static,
) {
    let said = Arc::new(Mutex::new(String::new()));
    let to = Arc::clone(&said);
    let say = move |line: &str| *to.lock().unwrap() += &format!("{line}\n");
    (said, say)
}

async fn xcode_of(images: &Images) -> Job {
    let app = images.tools.xcode.clone();
    Job::Make(Xcode::of_this_mac(images, &app).await.unwrap())
}

#[tokio::test]
async fn a_mac_with_xcode_makes_its_own_image_and_builds_with_it() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    let service = Service::new(vec![]).await;
    let mut settings = mac.settings();
    settings.limits.check = Duration::from_millis(100);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("ready").await;
    // It builds with the first image. A copy of that gets the first start of the iPhone.
    let images = Images::new(&settings);
    let whole = || images.here().iter().all(|i| !i.record.is_older()) && images.job().is_none();
    wait_for("the image with the iPhone", whole).await;

    let calls = mac.read("calls");
    let base = "pull ghcr.io/cirruslabs/macos-tahoe-base@sha256:\
                f747a1980f560701c3f91ea5559371df4d12d2ff78a4b0bf34ba2d48135bb51a";
    assert!(calls.contains(base) && mac.count("pull") == 1, "{calls}");
    assert!(
        !calls.contains("stop iogridd-making"),
        "it shuts down: {calls}"
    );
    let set = calls
        .lines()
        .find(|c| c.starts_with("set iogridd-making"))
        .unwrap();
    assert!(
        set.contains("--disk-size 90") && set.contains("--memory 8192"),
        "{set}"
    );
    // It has nothing to do in the home network either, and reads the Mac's Xcode only.
    let run = calls.lines().find(|c| c.starts_with("run ")).unwrap();
    assert!(run.contains("--net-softnet-block=@host,"), "{run}");
    let lent = format!("--dir=xcode:{}:ro", mac.path("Xcode.app").display());
    assert!(run.contains(&lent), "{run}");

    let images = mac.images();
    assert_eq!(images.len(), 1);
    let folder = mac.path("state/tart/vms").join(&images[0]);
    let record = Record::read(&folder).unwrap();
    assert_eq!(record.xcode, "26.5");
    assert_eq!(record.build, "17F42");
    assert_eq!(record.runtime, "iOS 26.5 (26.5 - 23F77)");
    assert_eq!(record.macos, "26.5");
    assert_eq!(record.recipe, RECIPE);
    assert!(record.from.contains("macos-tahoe-base@sha256:"));
    // Links stay links.
    let link = std::fs::read_link(mac.path("apps/Xcode_26.5.app/Contents/Current"));
    assert_eq!(link.unwrap(), Path::new("Developer"));
    let done = std::fs::read_to_string(folder.join("home/guest-calls")).unwrap();
    // Nobody but Ruby needs it, and no later `brew uninstall` may take it.
    let gmp = std::fs::read_to_string(folder.join("home/brew/gmp")).unwrap();
    assert_eq!(gmp, "asked\n");
    assert!(!folder.join("home/brew/gcc").exists());
    let mut rest = done.as_str();
    for step in [
        "brew uninstall --force --ignore-dependencies awscli",
        "tar -xpf - --hfsCompression",
        "codesign --verify --strict -R=(anchor apple",
        "xcodebuild -license accept",
        "xcodebuild -runFirstLaunch",
        "xcodebuild -downloadPlatform iOS",
        "gem install cocoapods",
        "simctl runtime dyld_shared_cache update --all",
        "simctl erase AA00-2",
        "simctl bootstatus AA00-2 -b",
        "simctl listapps AA00-2",
        "simctl shutdown AA00-2",
        "shutdown -h now",
    ] {
        let at = rest
            .find(step)
            .unwrap_or_else(|| panic!("{step} in {done}"));
        rest = &rest[at..];
    }
    // The download of the base takes no space any more.
    assert!(!mac.path("state/tart-incoming/cache").exists());

    // The service knows the image under the name of the ready-made one.
    let offered = || {
        service
            .last_poll()
            .contains("macos-tahoe-xcode%40sha256%3A5")
    };
    wait_for("the offer of the new image", offered).await;
    service.give(vec![build(ONE, "xcodebuild -version")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert!(service.seen().log.contains("Build version 17F42"));
    assert_eq!(mac.count("pull"), 1);
}

#[tokio::test]
async fn making_goes_on_with_the_step_at_which_it_broke_off() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/hang-gem", "");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(50);
    let images = Images::new(&settings);
    let job = xcode_of(&images).await;
    let (said, say) = listener();
    let killed = async {
        wait_for("CocoaPods", || {
            images.job().is_some_and(|j| j.contains("CocoaPods"))
        })
        .await;
    };
    tokio::select! {
        done = images.run(&job, say) => panic!("{done:?}"),
        () = killed => {}
    }
    let said = said.lock().unwrap().clone();
    for line in [
        "copying Xcode: ",
        "the iOS platform from Apple: ",
        " GB are free on this Mac",
    ] {
        assert!(said.contains(line), "{line} in {said}");
    }
    let home = mac.path("state/tart/vms/iogridd-making/home");
    std::fs::remove_file(home.join("hang-gem")).unwrap();
    // An image that was begun may lack a library of Ruby. The step that saw it is done.
    std::fs::remove_file(home.join("brew/gmp")).unwrap();
    let image = images.run(&job, |_| {}).await.unwrap();
    assert!(image.record.done.is_empty());
    let calls = mac
        .path("state/tart/vms")
        .join(&image.name)
        .join("home/guest-calls");
    let calls = std::fs::read_to_string(calls).unwrap();
    let once = |step: &str| assert_eq!(calls.matches(step).count(), 1, "{step} in {calls}");
    once("sudo -n tar -xpf - --hfsCompression");
    once("xcodebuild -downloadPlatform");
    // Whoever has waited for this job finds the image, once nothing is missing in it.
    let whole = images.run(&job, |_| {}).await.unwrap();
    let again = images.run(&job, |_| {}).await.unwrap();
    assert_eq!(again.name, whole.name);
    assert_eq!(mac.count("pull"), 1);
}

#[tokio::test]
async fn a_ruby_that_does_not_start_is_seen_before_xcode_comes_in() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/fail-ruby", "999");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(50);
    let images = Images::new(&settings);
    let job = xcode_of(&images).await;
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    let why = "removing what no build of an iPhone app needs failed: exit 1, ruby:";
    assert!(
        matches!(&broken, Broken::Off(words) if words.contains(why)),
        "{broken:?}"
    );
    let calls = mac.read("state/tart/vms/iogridd-making/home/guest-calls");
    assert!(!calls.contains("--hfsCompression"), "{calls}");
}

#[tokio::test]
async fn an_image_with_which_no_build_would_work_does_not_count() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    // The first call is in the making, the next one in the copy that is tried.
    mac.write("faults/fail-node", "0 999");
    let images = Images::new(&mac.settings());
    let job = xcode_of(&images).await;
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert!(
        matches!(&broken, Broken::Off(why) if why.contains("a build would not work")),
        "{broken:?}"
    );
    assert_eq!(mac.images(), [""; 0]);
    assert!(mac.path("state/tart/vms/iogridd-making").exists());
}

#[test]
fn a_build_gets_the_image_that_was_made_here() {
    let mac = Mac::without_image();
    let folder = mac.has("26.5", "a base");
    let own = folder.with_file_name("iogridd-image-26.5-own");
    std::fs::rename(&folder, &own).unwrap();
    let mut record = Record::read(&own).unwrap();
    record.build = "17F42".into();
    record.write(&own).unwrap();
    let mut file = std::fs::File::options();
    let file = file.write(true).open(own.join("iogrid.json")).unwrap();
    file.set_modified(std::time::UNIX_EPOCH).unwrap();
    mac.has("26.5", IMAGE);
    let images = Images::new(&mac.settings());
    // The other one was needed last.
    let from: Vec<String> = images.here().into_iter().map(|i| i.record.from).collect();
    assert_eq!(from, [IMAGE, "a base"]);
    let image = images.of(Platform::Ios, &format!("{NAME}:26.5")).unwrap();
    assert_eq!(image.record.from, "a base");
}

#[tokio::test]
async fn a_step_that_loads_and_fails_costs_nothing_that_is_there() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    // -license, -runFirstLaunch and -version come before the download. Three tries are
    // made at once, and one more fails in the next turn.
    mac.write("faults/fail-xcodebuild", "0 0 0 4");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(50);
    let images = Images::new(&settings);
    let job = xcode_of(&images).await;
    let (said, say) = listener();
    let broken = images.run(&job, say).await.unwrap_err();
    assert!(
        matches!(&broken, Broken::Off(why) if why.contains("the iOS platform from Apple failed")),
        "{broken:?}"
    );
    let said = said.lock().unwrap().clone();
    assert!(said.contains("; it goes on in a minute"), "{said}");
    let image = images.run(&job, |_| {}).await.unwrap();
    let calls = format!("state/tart/vms/{}/home/guest-calls", image.name);
    let calls = mac.read(&calls);
    assert_eq!(calls.matches("sudo -n tar -xpf -").count(), 1, "{calls}");
    assert_eq!(calls.matches("-downloadPlatform").count(), 5, "{calls}");
    assert_eq!(mac.count("pull"), 1);
}

#[tokio::test]
async fn an_owner_reads_that_the_machine_finds_no_internet() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/fail-curl", "999");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(50);
    let images = Images::new(&settings);
    let job = xcode_of(&images).await;
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    let why = "no internet in the virtual machine: www.apple.com does not answer";
    assert!(
        matches!(&broken, Broken::Off(words) if words.contains(why)),
        "{broken:?}"
    );
    // Apple's program would have said something else.
    let calls = mac.read("state/tart/vms/iogridd-making/home/guest-calls");
    assert!(!calls.contains("-downloadPlatform"), "{calls}");
}

#[tokio::test]
async fn an_image_that_is_not_done_after_two_days_gives_its_space_back() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/fail-xcodebuild", "0 0 0 999");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(1);
    let images = Images::new(&settings);
    let job = xcode_of(&images).await;
    let failure = mac.path("state/ios-image/failure.json");
    // The line was away for hours before that. Now the first steps are done.
    let before = json!({"why": "", "times": 7, "for_good": 0, "again": 0, "bytes": 1_u64 << 50});
    std::fs::create_dir_all(failure.parent().unwrap()).unwrap();
    std::fs::write(&failure, before.to_string()).unwrap();
    images.run(&job, |_| {}).await.unwrap_err();
    let text = std::fs::read_to_string(&failure).unwrap();
    let mut seen: Value = serde_json::from_str(&text).unwrap();
    assert_eq!(seen["times"], 1);
    // As after two nights of tries.
    seen["times"] = 46.into();
    std::fs::write(&failure, seen.to_string()).unwrap();
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(broken, Broken::Off(_)), "{broken:?}");
    assert!(mac.path("state/tart/vms/iogridd-making").exists());
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(broken, Broken::ForGood(_)), "{broken:?}");
    assert_eq!(mac.left(), [""; 0]);
    assert_eq!(mac.images(), [""; 0]);
    assert!(!mac.path("state/tart/vms/iogridd-making").exists());
    // Long enough that the next download does not annoy anybody.
    assert_eq!(in_words(images.pause_left(&job)), "24 hours");
    let tomorrow = Local::now() + Duration::from_secs(24 * 3600);
    let day = tomorrow.format(" on %-d %B").to_string();
    let why = images.pausing(Platform::Ios).remove(0);
    assert!(why.contains("; the next try is at "), "{why}");
    assert!(why.ends_with(&day), "{why}");
}

#[tokio::test]
async fn no_image_is_made_from_what_does_not_fit() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    let images = Images::new(&mac.settings());
    let app = mac.path("Xcode.app");
    let job = xcode_of(&images).await;

    mac.write("not-of-apple", "");
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(&broken, Broken::ForGood(why) if why.contains("not as Apple made it")));
    std::fs::remove_file(mac.path("not-of-apple")).unwrap();

    // 62 GB on the way and 15 that stay free, or 50 in the end and 40 for a build.
    mac.write("free-gb", "89");
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert_eq!(broken.why(), "too little space: 89 GB free, 90 GB needed");
    assert_eq!(mac.count("pull"), 0);
    mac.write("free-gb", "500");

    mac.has_xcode("26.7", "17H1");
    let why = Xcode::of_this_mac(&images, &app).await.unwrap_err();
    assert!(
        matches!(&why, NoXcode::None(why) if why.contains("no builds for Xcode 26.7")),
        "{why:?}"
    );
    let mut settings = mac.settings();
    settings.macos = 15;
    let why = Xcode::of_this_mac(&Images::new(&settings), &app).await;
    let why = why.unwrap_err();
    assert!(
        matches!(&why, NoXcode::None(why) if why.contains("only macOS 15")),
        "{why:?}"
    );
}

// macOS updates it, or answers late. Another image is a big download, and would take the
// place of the one that is half done.
#[tokio::test]
async fn a_mac_that_cannot_look_at_its_xcode_waits() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    let settings = mac.settings();
    let images = Images::new(&settings);
    let plist = mac.path("Xcode.app/Contents/version.plist");
    let whole = mac.read("Xcode.app/Contents/version.plist");
    for text in [
        None,
        Some(""),
        Some("CFBundleShortVersionString=26.5\n"),
        Some("CFBundleShortVersionString=26.5\nProductBuildVersion=17F42; reboot\n"),
    ] {
        std::fs::remove_file(&plist).unwrap();
        if let Some(text) = text {
            std::fs::write(&plist, text).unwrap();
        }
        let why = images.wanted(Platform::Ios).await.unwrap_err();
        assert!(why.contains("cannot see which Xcode is in"), "{why}");
        std::fs::write(&plist, &whole).unwrap();
    }

    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/fail-gem", "999");
    let mut short = mac.settings();
    short.limits.again = Duration::from_millis(50);
    let making = Images::new(&short);
    let job = xcode_of(&making).await;
    let broken = making.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(broken, Broken::Off(_)), "{broken:?}");
    let (app, away) = (mac.path("Xcode.app"), mac.path("away"));
    std::fs::rename(&app, &away).unwrap();
    let begun = "the image for Xcode 26.5 (17F42) is begun and waits";
    let why = images.wanted(Platform::Ios).await.unwrap_err();
    assert!(why.contains(begun), "{why}");
    let why = images.fetch("26.5").unwrap_err();
    assert!(why.contains(begun), "{why}");
    let failure = mac.read("state/ios-image/failure.json");
    let ready = Job::Fetch(settings.catalog[0]);
    let broken = images.run(&ready, |_| {}).await.unwrap_err();
    assert!(broken.why().contains(begun), "{broken:?}");
    assert_eq!(mac.read("state/ios-image/failure.json"), failure);

    std::fs::rename(&away, &app).unwrap();
    std::fs::remove_file(mac.path("state/tart/vms/iogridd-making/home/fail-gem")).unwrap();
    making.run(&job, |_| {}).await.unwrap();
    assert_eq!(mac.count("pull"), 1);
}

#[tokio::test]
async fn a_begun_image_without_its_xcode_waits_two_days() {
    let mac = Mac::without_image();
    let making = mac.path("state/tart/vms/iogridd-making");
    std::fs::create_dir_all(&making).unwrap();
    let record = Record {
        xcode: "26.5".into(),
        build: "17F42".into(),
        ..Record::default()
    };
    record.write(&making).unwrap();
    let images = Images::new(&mac.settings());
    images.wanted(Platform::Ios).await.unwrap_err();
    let file = std::fs::File::options()
        .write(true)
        .open(making.join("iogrid.json"));
    let days = Duration::from_secs(49 * 3600);
    file.unwrap()
        .set_modified(std::time::SystemTime::now() - days)
        .unwrap();
    let job = images.wanted(Platform::Ios).await.unwrap();
    assert!(matches!(job, Some(Job::Fetch(_))), "{job:?}");
    images.run(&job.unwrap(), |_| {}).await.unwrap();
    assert!(!making.exists());
}

// A Mac with 16 GB cannot run the VM of a build and that one.
#[tokio::test]
async fn an_image_is_made_only_while_no_build_runs() {
    let mac = Mac::new();
    let command = "echo begins; until [ -e go ]; do sleep 0.05; done";
    let service = Service::new(vec![build(ONE, command)]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    service.hears(ONE, "begins").await;
    mac.has_xcode("26.5", "17F42");
    let images = Images::new(&mac.settings());
    let job = xcode_of(&images).await;
    let waits = || images.job().is_some_and(|j| j.contains(WAITS));
    let build_ends = async {
        wait_for("the making", waits).await;
        // It keeps nobody away while it waits.
        images.place_for_a_build().unwrap();
        assert!(!mac.read("calls").contains(
            "run --no-graphics --no-clipboard --no-audio \
             --net-softnet-block=@host,224.0.0.0/4,203.0.113.64/27,out proto tcp port 25 --dir"
        ));
        mac.write(
            &format!("state/tart/vms/iogridd-ios-{ONE}/home/build/repo/go"),
            "",
        );
        service.end_of(ONE).await
    };
    let (made, end) = tokio::join!(images.run(&job, |_| {}), build_ends);
    assert_eq!(end["status"], "succeeded");
    made.unwrap();
    // It takes the place of the ready-made one for this version.
    assert_eq!(mac.images().len(), 1);
    images.place_for_a_build().unwrap();
}

/// A Mac that will make its image in a machine with these faults.
fn a_mac_with_faults(faults: &[(&str, &str)]) -> Mac {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    for (name, how) in faults {
        mac.write(&format!("faults/{name}"), how);
    }
    mac
}

/// The home folder in the machine that becomes an image.
const MAKING_HOME: &str = "state/tart/vms/iogridd-making/home";

/// The first image of a Mac. The job is what comes next: a copy of it gets the first start of
/// the iPhone.
async fn a_first_image(images: &Images) -> (Image, Job) {
    let job = xcode_of(images).await;
    let (said, say) = listener();
    let done = images.run(&job, say).await;
    let said = said.lock().unwrap().clone();
    let image = done.unwrap_or_else(|e| panic!("{e:?}, {said}"));
    assert!(image.record.cold, "{said}");
    assert_eq!(image.record.slow, "its iPhone has not started yet");
    let next = images.wanted(Platform::Ios).await.unwrap().unwrap();
    assert!(matches!(next, Job::Make(_)), "{next:?}");
    (image, next)
}

// Whatever is wrong with the iPhone, a Mac has its first image as soon as it can have it.
#[tokio::test]
async fn the_first_image_comes_before_anything_touches_an_iphone() {
    let mac = a_mac_with_faults(&[
        ("hang-iphone", ""),
        ("slow-list", "999"),
        ("busy-looks", "999"),
        ("iphone-stays-on", ""),
        ("writes-nothing-down", ""),
        ("no-iphone-in-a-copy", ""),
    ]);
    let images = Images::new(&mac.settings());
    let (image, job) = a_first_image(&images).await;
    let home = format!("state/tart/vms/{}/home", image.name);
    let calls = mac.read(&format!("{home}/guest-calls"));
    assert!(calls.contains("dyld_shared_cache update"), "{calls}");
    for touch in ["bootstatus", "erase", "listapps", "simctl shutdown"] {
        assert!(!calls.contains(touch), "{touch} in {calls}");
    }
    assert!(!mac.path(&home).join("iphone").exists());
    // Builds use it, and its copy has no pause to wait for.
    images.place_for_a_build().unwrap();
    assert!(!images.pauses(&job));
    let lines = image::list(&mac.settings()).await;
    let line = "; a build waits longer for its simulator: its iPhone has not started yet; \
                builds use it until this Mac has made a newer one";
    assert!(lines[0].ends_with(line), "{lines:?}");
}

// Without this each build does it again, and that takes minutes.
#[tokio::test]
async fn the_simulator_of_an_image_has_been_started() {
    let mac = a_mac_with_faults(&[("busy-looks", "4"), ("slow-list", "2")]);
    let images = Images::new(&mac.settings());
    let (_, job) = a_first_image(&images).await;
    let (said, say) = listener();
    let image = images.run(&job, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    // It waits as long as something works, and says for what.
    assert!(
        said.contains("still at work: diskimagesiod 90.1, simdiskimaged 75.0"),
        "{said}"
    );
    let (making, copy) = said.split_once("a copy of it answers").unwrap();
    for line in [
        "  the first start of a simulated iPhone: ",
        "  until it named its programs: ",
        "  until it was calm: ",
        "  its end: ",
    ] {
        assert!(making.contains(line), "{line} in {said}");
    }
    let home = format!("state/tart/vms/{}/home", image.name);
    let calls = mac.read(&format!("{home}/guest-calls"));
    // Twice its list was without Safari and Settings.
    assert_eq!(calls.matches("simctl listapps").count(), 2 + 1, "{calls}");
    assert_eq!(calls.matches("top -l 2").count(), 4 + 3, "{calls}");
    // Nothing may take away again what is there now.
    let mut about = calls.lines().filter(|c| c.contains("CoreSimulator"));
    assert!(about.all(|c| c.contains("du -sm ")), "{calls}");
    assert!(mac.path(&home).join("libraries-of-ios").exists());
    // One iPhone that has started once and was shut down, and nothing was opened in it.
    assert_eq!(mac.read(&format!("{home}/iphone")), "whole\n");
    let runs = mac.path(&home).join("iphone-runs");
    assert!(!runs.exists(), "it was cut off");
    assert_eq!(calls.matches("simctl bootstatus").count(), 1, "{calls}");
    for other in ["launch", "openurl", "install", "location"] {
        assert!(!calls.contains(&format!("simctl {other}")), "{calls}");
    }
    // The owner reads what a build will wait for.
    assert!(copy.contains("  quickly\n"), "{said}");
    let line = "  the next start of the iPhone, in a copy: ";
    assert!(copy.contains(line), "{said}");
}

#[tokio::test]
async fn a_simulator_that_never_rests_costs_no_image() {
    let mac = a_mac_with_faults(&[("busy-looks", "999")]);
    let images = Images::new(&mac.settings());
    let (_, job) = a_first_image(&images).await;
    let (said, say) = listener();
    let done = images.run(&job, say).await;
    let said = said.lock().unwrap().clone();
    assert!(!done.unwrap().record.cold, "{said}");
    assert!(said.contains("  it never was calm: "), "{said}");
}

// iOS makes the list of its programs in the first start of an iPhone, or never.
#[tokio::test]
async fn an_iphone_that_was_cut_in_its_first_start_starts_anew() {
    // The image of which it is a copy may be gone when it goes on: the owner can delete it.
    for stays in [true, false] {
        let mac = a_mac_with_faults(&[("hang-iphone", "")]);
        let images = Images::new(&mac.settings());
        let (first, job) = a_first_image(&images).await;
        let iphone = mac.path(MAKING_HOME).join("iphone-runs");
        tokio::select! {
            done = images.run(&job, |_| {}) => panic!("{done:?}"),
            () = wait_for("the first start", || iphone.exists()) => {}
        }
        std::fs::remove_file(mac.path(MAKING_HOME).join("hang-iphone")).unwrap();
        if !stays {
            images.delete(&first.name).await.unwrap();
        }
        let image = images.run(&job, |_| {}).await.unwrap();
        let iphone = mac.read(&format!("state/tart/vms/{}/home/iphone", image.name));
        assert_eq!(iphone, "whole\n");
        assert!(!image.record.is_older());
        assert_eq!((mac.images(), mac.count("pull")), (vec![image.name], 1));
    }
}

#[tokio::test]
async fn an_iphone_that_does_not_name_its_programs_gets_into_no_image() {
    let mac = a_mac_with_faults(&[("slow-list", "999")]);
    let images = Images::new(&mac.settings());
    let (first, job) = a_first_image(&images).await;
    let (said, say) = listener();
    let done = images.run(&job, say).await;
    let said = said.lock().unwrap().clone();
    let Err(Broken::Off(why)) = done else {
        panic!("{done:?}, {said}")
    };
    let line = "the iPhone does not name Safari and Settings";
    assert!(why.contains(line), "{why}");
    assert!(!said.contains("a copy of it answers"), "{said}");
    assert_eq!(mac.images(), [first.name]);
}

#[tokio::test]
async fn an_iphone_that_does_not_end_gets_into_no_image() {
    let mac = a_mac_with_faults(&[("iphone-stays-on", "")]);
    let images = Images::new(&mac.settings());
    let (first, job) = a_first_image(&images).await;
    // Nor does it when it cannot be made new.
    for what in ["the iPhone did not end", "Unable to erase"] {
        let (said, say) = listener();
        let done = images.run(&job, say).await;
        let said = said.lock().unwrap().clone();
        let Err(Broken::Off(why)) = done else {
            panic!("{done:?}, {said}")
        };
        assert!(why.contains(what), "{why}");
        assert_eq!(mac.images(), std::slice::from_ref(&first.name));
    }
}

// Only a copy shows it: while it was made, all looked right.
#[tokio::test]
async fn an_iphone_that_forgot_its_programs_gets_into_no_image() {
    let mac = a_mac_with_faults(&[("writes-nothing-down", "")]);
    let images = Images::new(&mac.settings());
    let (first, job) = a_first_image(&images).await;
    let (said, say) = listener();
    let done = images.run(&job, say).await;
    let said = said.lock().unwrap().clone();
    assert!(said.contains("a copy of it answers"), "{said}");
    let Err(Broken::Off(why)) = done else {
        panic!("{done:?}, {said}")
    };
    let line = "the iPhone does not name Safari and Settings";
    assert!(why.contains(line), "{why}");
    assert_eq!(mac.images(), [first.name]);

    // It never names them again, so the next try takes a new one.
    let fault = mac.path(MAKING_HOME).join("writes-nothing-down");
    std::fs::remove_file(fault).unwrap();
    let image = images.run(&job, |_| {}).await.unwrap();
    let iphone = mac.read(&format!("state/tart/vms/{}/home/iphone", image.name));
    assert_eq!(iphone, "whole\n");
}

// The one for demos, by the same rule as the program that shows them.
#[test]
fn the_iphone_of_an_image_is_the_plain_one_of_the_newest_ios() {
    let chosen = |list: &str| {
        let script = format!(
            "set -eo pipefail\nxcrun() {{ cat; }}\n{}printf %s \"$phone\"",
            crate::make::PHONE
        );
        let mut bash = Command::new("bash");
        bash.args(["-c", &script]).stdin(Stdio::piped());
        bash.stdout(Stdio::piped()).stderr(Stdio::piped());
        let mut bash = bash.spawn().unwrap();
        let mut stdin = bash.stdin.take().unwrap();
        stdin.write_all(list.as_bytes()).unwrap();
        drop(stdin);
        let done = bash.wait_with_output().unwrap();
        let of = |bytes: Vec<u8>| String::from_utf8(bytes).unwrap();
        (of(done.stdout), of(done.stderr))
    };
    let newest = "== Devices ==
-- iOS 18.6 --
    iPhone 16 (0A-1) (Shutdown)
    iPhone 99 (0A-2) (Shutdown)
-- iOS 26.10 --
    iPhone 17 Pro (1A-1) (Shutdown)
    iPhone 17 Pro Max (1A-2) (Shutdown)
    iPhone 17e (1A-3) (Shutdown)
    iPhone Air (1A-4) (Shutdown)
    iPhone 9 (1A-5) (Shutdown)
    iPhone 17 (1A-6) (Booted)
    iPhone 16 (1A-7) (Shutdown)
    iPad (A16) (1A-8) (Shutdown)
-- iOS 26.9 --
    iPhone 18 (2A-1) (Shutdown)
-- watchOS 27.0 --
    Apple Watch Series 11 (46mm) (3A-1) (Shutdown)
";
    assert_eq!(chosen(newest).0, "1A-6");
    let no_plain_one = "-- iOS 26.5 --
    iPad mini (A17 Pro) (A-0) (Shutdown)
    iPhone SE (3rd generation) (A-2) (Shutdown)
    iPhone 17 Pro (A-1) (Shutdown)
";
    assert_eq!(chosen(no_plain_one).0, "A-1");
    let none = "== Devices ==\n-- iOS 26.5 --\n    iPad (A16) (A-1) (Shutdown) \n";
    assert_eq!(chosen(none).1, "there is no simulated iPhone\n");
}

/// The words with which this Mac tells its owner that it can build.
fn owner_reads(program: &Program) -> String {
    program.state.lock().unwrap().clone()
}

// It only saves time. Then the first start of an iPhone puts them together.
#[tokio::test]
async fn an_image_comes_without_the_libraries_of_ios_and_says_so() {
    let slow = "the libraries of iOS are missing, 0 MB";
    for (fault, line) in [
        // An older Xcode does not know the command, and a newer one may drop it.
        (
            "older-xcode",
            "did not prepare the libraries of iOS: exit 64",
        ),
        (
            "hang-libraries",
            "did not prepare the libraries of iOS: exit 142",
        ),
        // It says that all is well, and wrote nothing.
        (
            "empty-libraries",
            "  the libraries of iOS for the simulator: ",
        ),
    ] {
        let mac = a_mac_with_faults(&[(fault, "")]);
        let mut settings = mac.settings();
        settings.limits.libraries = Duration::from_secs(1);
        let images = Images::new(&settings);
        let job = xcode_of(&images).await;
        let (said, say) = listener();
        let done = images.run(&job, say).await;
        let said = said.lock().unwrap().clone();
        assert!(done.is_ok(), "{fault}: {done:?}, {said}");
        assert!(said.contains(line), "{said}");
        // Its iPhone starts all the same, and then there is nothing to do later.
        let image = images.run(&job, |_| {}).await.unwrap();
        assert_eq!(
            (image.record.cold, image.record.slow.as_str()),
            (false, slow)
        );
        let iphone = mac.read(&format!("state/tart/vms/{}/home/iphone", image.name));
        assert_eq!(iphone, "whole\n");
        assert!(
            images.wanted(Platform::Ios).await.unwrap().is_none(),
            "{fault}"
        );
        // The owner reads it, in both places.
        let words = format!("; a build waits longer for its simulator: {slow}");
        let lines = image::list(&settings).await;
        assert!(lines[0].ends_with(&words), "{lines:?}");
        let service = Service::new(vec![]).await;
        let program = mac.start(RunnerKind::Tart, &service);
        program.says("ready").await;
        assert!(owner_reads(&program).ends_with(&words));
        program.end().await;
    }
}

/// The first image of a Mac on which no iPhone works. Its copy has had its tries.
async fn an_image_whose_iphone_does_not_start(mac: &Mac, settings: &Settings, what: &str) -> Image {
    let images = Images::new(settings);
    let (image, job) = a_first_image(&images).await;
    for pause in ["a minute", "2 minutes", "24 hours"] {
        let (said, say) = listener();
        let broken = images.run(&job, say).await.unwrap_err();
        let said = said.lock().unwrap().clone();
        assert!(broken.why().contains(what), "{broken:?}, {said}");
        // Builds come first now.
        assert_eq!(in_words(images.pause_left(&job)), pause);
        images.place_for_a_build().unwrap();
    }
    // The image stays as it was. An iPhone that was cut gets into none.
    assert_eq!(mac.images(), std::slice::from_ref(&image.name));
    let home = mac.path("state/tart/vms").join(&image.name).join("home");
    assert!(!home.join("iphone").exists());
    assert!(!home.join("iphone-runs").exists());
    assert_eq!(mac.count("pull"), 1);
    image
}

// It only saves time, so it does not keep a Mac from its builds.
#[tokio::test]
async fn an_iphone_that_does_not_start_in_its_time_costs_no_builds() {
    let mac = a_mac_with_faults(&[("hang-iphone", "")]);
    let mut settings = mac.settings();
    settings.limits.first_start = Duration::from_secs(1);
    settings.limits.check = Duration::from_millis(100);
    let what = "the iPhone did not start within 1 s";
    let cold = an_image_whose_iphone_does_not_start(&mac, &settings, what).await;
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program.says("ready").await;
    let words = owner_reads(&program);
    let slow = "; a build waits longer for its simulator: its iPhone has not started yet";
    assert!(words.ends_with(slow), "{words}");
    service.give(vec![build(ONE, "xcodebuild -version")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    let lines = image::list(&settings).await;
    let line = "; builds use it until this Mac has made a newer one";
    assert!(lines[0].ends_with(line), "{lines:?}");
    assert!(lines[1].starts_with("the last try: "), "{lines:?}");
    assert!(lines[1].contains(what), "{lines:?}");
    program.end().await;

    // The day after it does not work either. One try, and then builds have two days.
    let images = Images::new(&settings);
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(broken, Broken::ForGood(_)), "{broken:?}");
    assert!(broken.why().ends_with(what), "{broken:?}");
    assert_eq!(in_words(images.pause_left(&job)), "48 hours");
    assert_eq!(mac.images(), std::slice::from_ref(&cold.name));

    // And then it works: a copy gets the start, and nothing else is done again.
    let home = mac.path("state/tart/vms").join(&cold.name).join("home");
    std::fs::remove_file(home.join("hang-iphone")).unwrap();
    std::fs::remove_file(home.join("guest-calls")).unwrap();
    mac.end_the_pause();
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let renewed = || !mac.images().contains(&cold.name) && images.job().is_none();
    wait_for("the new image", renewed).await;
    let warm = images.here().remove(0);
    assert_eq!((warm.record.cold, warm.record.slow.as_str()), (false, ""));
    let home = mac.path("state/tart/vms").join(&warm.name).join("home");
    let read = |file: &str| std::fs::read_to_string(home.join(file)).unwrap();
    assert_eq!(read("iphone"), "whole\n");
    let calls = read("guest-calls");
    for done in ["tar ", "-downloadPlatform", "gem install", "brew "] {
        assert!(!calls.contains(done), "{done} in {calls}");
    }
    assert_eq!(mac.count("pull"), 1);
}

// Whatever it is that does not work: the machine may even say nothing any more.
#[tokio::test]
async fn an_iphone_that_does_not_work_costs_no_builds() {
    for (fault, how, what) in [
        ("slow-list", "999", "does not name Safari and Settings"),
        ("hang-iphone", "", "nothing more happened in its VM"),
        // These two show it only in the copy. It is a copy that a build gets.
        (
            "writes-nothing-down",
            "",
            "does not name Safari and Settings",
        ),
        ("no-iphone-in-a-copy", "", "Unable to boot the device"),
    ] {
        let mac = a_mac_with_faults(&[(fault, how)]);
        let mut settings = mac.settings();
        settings.limits.stall = Duration::from_secs(10);
        an_image_whose_iphone_does_not_start(&mac, &settings, what).await;
    }
}

// No build runs beside the machine of the new image.
#[tokio::test]
async fn a_renewal_that_takes_too_long_gives_way_to_builds() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let fault = mac.path(&format!("state/tart/vms/{old}/home/hang-iphone"));
    std::fs::write(&fault, "").unwrap();
    let mut settings = mac.settings();
    settings.limits.renewal = Duration::from_secs(3);
    let images = Images::new(&settings);
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    let why = "the new image was not ready after a minute";
    assert_eq!(broken, Broken::Off(why.into()));
    images.place_for_a_build().unwrap();
    let pid = mac.read("state/tart/vms/iogridd-making/pid");
    let runs = || {
        let mut kill = Command::new("kill");
        kill.args(["-0", pid.trim()]).stderr(Stdio::null());
        kill.status().unwrap().success()
    };
    wait_for("the end of its machine", || !runs()).await;
    assert_eq!(mac.images(), [old]);
}

// Each build has a machine of its own: what a customer does to the iPhone is gone with it.
#[tokio::test]
async fn no_build_changes_the_iphone_of_the_image() {
    let mac = a_mac_with_faults(&[]);
    let images = Images::new(&mac.settings());
    let (_, job) = a_first_image(&images).await;
    let image = images.run(&job, |_| {}).await.unwrap();
    let service = Service::new(vec![]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    program.says("ready").await;
    let command = "grep -x whole ../../iphone && echo of-a-customer > ../../iphone";
    for attempt in [ONE, TWO] {
        service.give(vec![build(attempt, command)]);
        assert_eq!(service.end_of(attempt).await["status"], "succeeded");
    }
    let iphone = mac.read(&format!("state/tart/vms/{}/home/iphone", image.name));
    assert_eq!(iphone, "whole\n");
}

/// Makes the image of this Mac look like one that version 0.1.4 has made first: nobody has
/// started its simulator.
fn age(mac: &Mac, image: &str) {
    let folder = mac.path("state/tart/vms").join(image);
    let mut record: Value =
        serde_json::from_str(&std::fs::read_to_string(folder.join("iogrid.json")).unwrap())
            .unwrap();
    for new in ["recipe", "cold", "slow"] {
        record.as_object_mut().unwrap().remove(new);
    }
    std::fs::write(folder.join("iogrid.json"), record.to_string()).unwrap();
    std::fs::remove_file(folder.join("home/libraries-of-ios")).unwrap();
    std::fs::remove_file(folder.join("home/guest-calls")).unwrap();
}

async fn a_mac_with_an_older_image() -> (Mac, String) {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    let images = Images::new(&mac.settings());
    let image = images.run(&xcode_of(&images).await, |_| {}).await.unwrap();
    age(&mac, &image.name);
    (mac, image.name)
}

#[tokio::test]
async fn an_older_image_is_renewed_without_a_download() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let images = Images::new(&mac.settings());
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
    assert!(matches!(job, Job::Make(_)), "{job:?}");
    let settings = mac.settings();
    let lines = image::list(&settings).await;
    let line = "; builds use it until this Mac has made a newer one";
    assert!(lines[0].ends_with(line), "{lines:?}");
    let (said, say) = listener();
    let new = images.run(&job, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    assert!(said.contains("a copy of it gets what is new"), "{said}");

    // Only the new step ran, in a copy, and the copy took the place of the old one.
    assert_eq!(mac.count("pull"), 1);
    let home = format!("state/tart/vms/{}/home", new.name);
    let calls = mac.read(&format!("{home}/guest-calls"));
    assert!(calls.contains("dyld_shared_cache update"), "{calls}");
    for done in ["tar ", "-downloadPlatform", "gem install", "brew "] {
        assert!(!calls.contains(done), "{done} in {calls}");
    }
    assert_eq!(mac.images(), std::slice::from_ref(&new.name));
    assert_ne!(new.name, old);
    assert_eq!(new.record.recipe, RECIPE);
    assert_eq!(new.record.build, "17F42");
    assert_eq!(new.record.runtime, "iOS 26.5 (26.5 - 23F77)");
    assert!(new.record.done.is_empty());
    assert!(images.wanted(Platform::Ios).await.unwrap().is_none());
    let lines = image::list(&settings).await;
    assert!(!lines[0].contains("until this Mac"), "{lines:?}");
}

#[tokio::test]
async fn by_hand_a_mac_gets_both_images_one_after_the_other() {
    let mac = a_mac_with_faults(&[]);
    let (said, say) = listener();
    image::make(&mac.settings(), None, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    let (first, then) = said.split_once("a copy of it gets what is new").unwrap();
    let line = "its iPhone has not started yet";
    assert!(first.contains(line) && !then.contains(line), "{said}");
    assert_eq!((mac.images().len(), mac.count("pull")), (1, 1));
    let images = Images::new(&mac.settings());
    assert!(images.wanted(Platform::Ios).await.unwrap().is_none());
}

#[tokio::test]
async fn by_hand_an_older_image_is_renewed_too() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let (said, say) = listener();
    image::make(&mac.settings(), None, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    assert!(said.contains("a copy of it gets what is new"), "{said}");
    assert!(!mac.images().contains(&old));
    // And only once.
    let (said, say) = listener();
    image::make(&mac.settings(), None, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    assert!(said.contains("it is here already"), "{said}");
}

// What is in it would be from the other base, and its record would name this one.
#[tokio::test]
async fn an_image_from_another_base_is_not_copied() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let file = format!("state/tart/vms/{old}/iogrid.json");
    let mut record: Value = serde_json::from_str(&mac.read(&file)).unwrap();
    record["from"] = json!("ghcr.io/example/base@sha256:0");
    std::fs::write(mac.path(&file), record.to_string()).unwrap();
    let images = Images::new(&mac.settings());
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
    images.run(&job, |_| {}).await.unwrap();
    assert_eq!(mac.count("pull"), 2, "it takes the base of this program");
}

// The old one is good for builds: a Mac that renews it, or cannot, goes on with it.
#[tokio::test]
async fn a_mac_builds_with_the_older_image_until_the_new_one_is_there() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let fault = mac.path(&format!("state/tart/vms/{old}/home/slow-list"));
    std::fs::write(&fault, "999").unwrap();
    let clones = mac.clones(&old);
    let service = Service::new(vec![]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    let images = Images::new(&mac.settings());
    // It cannot be renewed now. Until the next try there is time for builds.
    let failed = || !images.pausing(Platform::Ios).is_empty();
    wait_for("the first try", failed).await;
    program.says("ready").await;
    service.give(vec![build(ONE, "xcodebuild -version")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(
        mac.clones(&old),
        clones + 2,
        "one to renew it, one for the build"
    );
    program.end().await;

    // No build runs during a try, so there are three and then a day of rest. What was
    // begun gives its space back, and the old one stays. None of them brings an iPhone that
    // has not started: there is an image for builds.
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(1);
    let images = Images::new(&settings);
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
    let second = images.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(second, Broken::Off(_)), "{second:?}");
    let third = images.run(&job, |_| {}).await.unwrap_err();
    assert!(matches!(third, Broken::ForGood(_)), "{third:?}");
    assert_eq!(in_words(images.pause_left(&job)), "24 hours");
    assert!(!mac.path("state/tart/vms/iogridd-making").exists());
    assert_eq!(mac.images(), std::slice::from_ref(&old));
    let program = mac.start(RunnerKind::Tart, &service);
    program.says("ready").await;
    service.give(vec![build(TWO, "xcodebuild -version")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    program.end().await;

    // The day after, and it works.
    std::fs::remove_file(&fault).unwrap();
    std::fs::remove_file(mac.path("state/ios-image/failure.json")).unwrap();
    let mut settings = mac.settings();
    settings.limits.check = Duration::from_millis(100);
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    wait_for("the new image", || {
        !mac.images().contains(&old) && images.job().is_none()
    })
    .await;
    service.give(vec![build(THREE, "cat ../../libraries-of-ios")]);
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");
    assert_eq!(mac.images().len(), 1);
    assert_eq!(mac.count("pull"), 1);
}

#[cfg(target_os = "linux")]
#[tokio::test]
async fn an_older_image_stays_where_there_is_no_room_for_a_copy() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let images = Images::new(&mac.settings());
    // 12 GB for what is new and 40 that a build needs. The stand-in's image has 50.
    mac.write("free-gb", "101");
    assert!(images.wanted(Platform::Ios).await.unwrap().is_none());
    assert_eq!(images.here()[0].name, old);
    mac.write("free-gb", "102");
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();

    // A copy that was begun shares its files with the old one, so they are no space that
    // it has already.
    let making = mac.path("state/tart/vms/iogridd-making");
    std::fs::create_dir_all(&making).unwrap();
    let disk = making.join("disk.img");
    let mut gb = Command::new("fallocate");
    let taken = gb.args(["-l", "1G"]).arg(&disk).status();
    assert!(taken.unwrap().success());
    let olds = mac.path("state/tart/vms").join(&old).join("disk.img");
    std::fs::remove_file(&olds).unwrap();
    std::fs::hard_link(&disk, &olds).unwrap();
    assert!(images.wanted(Platform::Ios).await.unwrap().is_some());
    mac.write("free-gb", "101");
    assert!(images.wanted(Platform::Ios).await.unwrap().is_none());
    let why = "too little space: 51 GB free, 52 GB needed";
    let lines = image::list(&mac.settings()).await;
    assert_eq!(lines[1], format!("no newer one can be made: {why}"));
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert_eq!(broken.why(), why);
}

#[tokio::test]
async fn an_older_image_that_was_left_goes_at_the_next_start() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let vms = mac.path("state/tart/vms");
    let copy = |from: PathBuf, to: PathBuf| {
        let done = Command::new("cp").arg("-a").arg(from).arg(to).status();
        assert!(done.unwrap().success());
    };
    copy(vms.join(&old), mac.path("kept"));
    let images = Images::new(&mac.settings());
    let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
    let new = images.run(&job, |_| {}).await.unwrap();
    // The program was killed before it had deleted the old one.
    copy(mac.path("kept"), vms.join(&old));
    assert_eq!(mac.images().len(), 2);
    let service = Service::new(vec![]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    program.says("ready").await;
    assert_eq!(mac.images(), std::slice::from_ref(&new.name));
}

#[tokio::test]
async fn an_image_that_was_cut_before_its_new_name_does_no_step_again() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    // Once the copy in which it was tried is gone, nothing in that folder gets a new name.
    let closes = r#"$a [ "$verb" != delete ] || chmod 555 "$tart/vms""#;
    let mut sed = Command::new("sed");
    let closed = sed.args(["-i", closes]).arg(mac.path("tools/tart"));
    assert!(closed.status().unwrap().success());
    let images = Images::new(&mac.settings());
    let job = xcode_of(&images).await;
    let broken = images.run(&job, |_| {}).await.unwrap_err();
    assert!(broken.why().contains("iogridd-image-"), "{broken:?}");
    mac.mode("state/tart/vms", 0o755);
    let tart = Path::new(env!("CARGO_MANIFEST_DIR")).join("stand-in/mac");
    put_program(&tart, &mac.path("tools/tart"));
    let (said, say) = listener();
    let image = images.run(&job, say).await.unwrap();
    let said = said.lock().unwrap().clone();
    assert!(said.contains("a copy of it answers"), "{said}");
    assert!(!said.contains("; the image has "), "{said}");
    let record = Record::read(&mac.path("state/tart/vms").join(&image.name));
    assert!(record.unwrap().done.is_empty());
}

#[tokio::test]
async fn an_older_image_of_another_xcode_waits_for_no_newer_one() {
    let (mac, _) = a_mac_with_an_older_image().await;
    mac.has_xcode("26.6", "17G1");
    let lines = image::list(&mac.settings()).await;
    assert!(!lines[0].contains("until this Mac"), "{lines:?}");
}

// macOS does it then, if Apple's command has not. The making took longer, a build does not.
#[tokio::test]
async fn an_image_whose_libraries_came_with_the_first_start_is_not_slow() {
    let mac = a_mac_with_faults(&[("older-xcode", ""), ("first-start-prepares", "")]);
    let images = Images::new(&mac.settings());
    let (_, job) = a_first_image(&images).await;
    let image = images.run(&job, |_| {}).await.unwrap();
    assert_eq!((image.record.cold, image.record.slow.as_str()), (false, ""));
}

// Each try takes the Mac from its builds.
#[tokio::test]
async fn a_renewal_that_had_its_tries_gets_one_after_each_pause() {
    let (mac, old) = a_mac_with_an_older_image().await;
    let fault = mac.path(&format!("state/tart/vms/{old}/home/slow-list"));
    std::fs::write(&fault, "999").unwrap();
    let mut settings = mac.settings();
    settings.limits.names = Duration::from_secs(1);
    let images = Images::new(&settings);
    let mut pauses = Vec::new();
    for _ in 0..5 {
        let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
        images.run(&job, |_| {}).await.unwrap_err();
        pauses.push(in_words(images.pause_left(&job)));
        mac.end_the_pause();
    }
    let must = ["a minute", "2 minutes", "24 hours", "48 hours", "96 hours"];
    assert_eq!(pauses, must);
    assert_eq!(mac.images(), [old]);
}

#[tokio::test]
async fn a_new_xcode_does_not_wait_for_the_pause_of_the_old_one() {
    let mac = a_mac_with_faults(&[("hang-iphone", "")]);
    let mut settings = mac.settings();
    settings.limits.first_start = Duration::from_secs(1);
    settings.limits.check = Duration::from_millis(100);
    let what = "the iPhone did not start within 1 s";
    an_image_whose_iphone_does_not_start(&mac, &settings, what).await;
    let images = Images::new(&settings);
    let old = images.wanted(Platform::Ios).await.unwrap().unwrap();
    assert!(images.pauses(&old));
    std::fs::remove_file(mac.path("faults/hang-iphone")).unwrap();
    mac.has_xcode("26.6", "17G1");
    let service = Service::new(vec![]).await;
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let new = || images.here().iter().any(|i| i.record.build == "17G1");
    wait_for("the image for the new Xcode", new).await;
}

// The program was updated while an image was in the making.
#[tokio::test]
async fn an_image_that_an_older_program_began_gets_what_is_new() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    // The first call is in the making, the next one in the copy that is tried.
    mac.write("faults/fail-pod", "0 999");
    let images = Images::new(&mac.settings());
    let job = xcode_of(&images).await;
    images.run(&job, |_| {}).await.unwrap_err();
    age(&mac, "iogridd-making");
    let record = mac.path("state/tart/vms/iogridd-making/iogrid.json");
    let mut older: Value =
        serde_json::from_str(&std::fs::read_to_string(&record).unwrap()).unwrap();
    older["done"]
        .as_array_mut()
        .unwrap()
        .push("simulator".into());
    std::fs::write(&record, older.to_string()).unwrap();
    std::fs::remove_file(mac.path("state/tart/vms/iogridd-making/home/fail-pod")).unwrap();
    let image = images.run(&job, |_| {}).await.unwrap();
    assert_eq!(image.record.recipe, RECIPE);
    let calls = mac.read(&format!("state/tart/vms/{}/home/guest-calls", image.name));
    assert!(calls.contains("dyld_shared_cache update"), "{calls}");
    assert!(!calls.contains("gem install"), "{calls}");
    // And it is a first image as every other.
    assert!(
        image.record.cold && !calls.contains("bootstatus"),
        "{calls}"
    );
}

#[tokio::test]
async fn an_image_of_which_a_file_is_missing_is_none() {
    for file in ["config.json", "disk.img", "nvram.bin"] {
        let mac = Mac::new();
        std::fs::remove_file(mac.path("state/tart/vms").join(HAS).join(file)).unwrap();
        let images = Images::new(&mac.settings());
        assert!(images.here().is_empty(), "{file}");
        let job = images.wanted(Platform::Ios).await.unwrap().unwrap();
        let image = images.run(&job, |_| {}).await.unwrap();
        assert_eq!(mac.images(), [image.name]);
    }
}

#[tokio::test]
async fn an_image_does_not_go_on_with_another_xcode() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/hang-gem", "");
    let images = Images::new(&mac.settings());
    let job = xcode_of(&images).await;
    let begun = || images.job().is_some_and(|j| j.contains("CocoaPods"));
    tokio::select! {
        done = images.run(&job, |_| {}) => panic!("{done:?}"),
        () = wait_for("CocoaPods", begun) => {}
    }
    std::fs::remove_dir_all(mac.path("faults")).unwrap();
    std::fs::remove_dir_all(mac.path("apps")).unwrap();
    // The App Store has brought another one meanwhile.
    mac.has_xcode("26.5", "17F99");
    let image = images.run(&xcode_of(&images).await, |_| {}).await.unwrap();
    assert_eq!(image.record.build, "17F99");
    assert_eq!(mac.count("pull"), 2);
}

// ---- the owner ----

/// A virtual machine and what runs in it take his memory.
#[tokio::test]
async fn a_pause_ends_the_virtual_machines_of_an_image() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/hang-gem", "");
    let paused = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let is = Arc::clone(&paused);
    let set = |on| paused.store(on, std::sync::atomic::Ordering::Relaxed);
    let runner = Runner::new(RunnerKind::Tart, &mac.settings()).pause_when(move || {
        let is = is.load(std::sync::atomic::Ordering::Relaxed);
        is.then(|| "you have paused this machine".to_string())
    });
    let service = Service::new(vec![]).await;
    let program = mac.start_runner(runner, &service);
    let vm = |name: &str| mac.path("state/tart/vms").join(name);
    let process = |name: &str| std::fs::read_to_string(vm(name).join("pid")).unwrap_or_default();
    let runs = |pid: &str| {
        let mut kill = Command::new("kill");
        kill.args(["-0", pid.trim()]).stderr(Stdio::null());
        kill.status().unwrap().success()
    };
    let images = Images::new(&mac.settings());
    let does = |what: &'static str| images.job().is_some_and(|j| j.contains(what));

    wait_for("CocoaPods", || does("CocoaPods")).await;
    let making = process("iogridd-making");
    assert!(runs(&making));
    set(true);
    wait_for("the end of its process", || !runs(&making)).await;

    // The copy in which the image is tried ends too, and it is not there any more.
    std::fs::remove_file(vm("iogridd-making").join("home/hang-gem")).unwrap();
    set(false);
    // While the first one is cleared away there is no number, but still its `ready`.
    let another = |pid: String| !pid.is_empty() && pid != making;
    let again =
        || vm("iogridd-making").join("ready").exists() && another(process("iogridd-making"));
    wait_for("the next machine", again).await;
    mac.write("hang-boot", "");
    let copies = || {
        let mut names = mac.folders("state/tart/vms");
        names.retain(|n| n.starts_with(Platform::Ios.prefix()));
        names
    };
    let copy = || copies().first().map(|n| process(n)).unwrap_or_default();
    wait_for("the copy", || !copy().is_empty()).await;
    let copy = copy();
    set(true);
    wait_for("the end of the copy", || !runs(&copy)).await;
    wait_for("its space", || copies().is_empty()).await;
    std::fs::remove_file(mac.path("hang-boot")).unwrap();
    set(false);
    program.says("ready").await;
    assert_eq!(mac.count("pull"), 1);
}

/// Panics once, in the first task that is not the poller's own.
fn fault() -> impl Fn() + Send + Sync + 'static {
    let poller = std::sync::OnceLock::new();
    let done = std::sync::atomic::AtomicBool::new(false);
    move || {
        let Some(me) = tokio::task::try_id() else {
            return;
        };
        if *poller.get_or_init(|| me) != me {
            let again = done.swap(true, std::sync::atomic::Ordering::Relaxed);
            assert!(again, "a fault of the program");
        }
    }
}

#[tokio::test]
async fn a_build_that_breaks_off_in_the_program_is_over() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "true")]).await;
    let fault = fault();
    let runner = Runner::new(RunnerKind::Tart, &mac.settings()).pause_when(move || {
        fault();
        None
    });
    let program = mac.start_runner(runner, &service);
    assert_eq!(service.end_of(ONE).await["retry"], true);
    program.says("ready").await;
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
}

#[tokio::test]
async fn an_image_that_breaks_off_in_the_program_goes_on() {
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_secs(3600);
    let fault = fault();
    settings.outside = Outside::new(move || {
        fault();
        Ok(vec![])
    });
    let service = Service::new(vec![]).await;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says("a fault of this program; the next try is at")
        .await;
    mac.end_the_pause();
    program.says("ready").await;
    assert_eq!(mac.count("pull"), 1);
}

#[tokio::test]
async fn a_pause_stops_the_taking_of_builds_and_a_download() {
    let mac = Mac::new();
    let paused = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let is = Arc::clone(&paused);
    let set = |on| paused.store(on, std::sync::atomic::Ordering::Relaxed);
    let command = "echo begins; until [ -e go ]; do sleep 0.05; done";
    let service = Service::new(vec![build(ONE, command)]).await;
    let runner = |settings: &Settings| {
        let is = Arc::clone(&is);
        let why = move || {
            let is = is.load(std::sync::atomic::Ordering::Relaxed);
            is.then(|| "you have paused this machine".to_string())
        };
        Runner::new(RunnerKind::Tart, settings).pause_when(why)
    };
    let program = mac.start_runner(runner(&mac.settings()), &service);
    service.hears(ONE, "begins").await;
    set(true);
    let says = || {
        service
            .last_poll()
            .contains("&cannot_build=you+have+paused+this+machine")
    };
    wait_for("the pause", says).await;
    // What has begun goes on to its end.
    mac.write(
        &format!("state/tart/vms/iogridd-ios-{ONE}/home/build/repo/go"),
        "",
    );
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    program.says("cannot build: you have paused").await;
    service.give(vec![build(TWO, "true")]);
    let end = service.end_of(TWO).await;
    assert_eq!(end["retry"], true);
    assert!(end["note"].as_str().unwrap().contains("paused"), "{end}");
    set(false);
    program.says("ready").await;
    service.give(vec![build(THREE, "true")]);
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");

    // The line belongs to the owner again, and the half stays.
    let mac = Mac::without_image();
    mac.write("hang-pull", "50");
    let service = Service::new(vec![]).await;
    let program = mac.start_runner(runner(&mac.settings()), &service);
    let half = mac.path("state/tart-incoming/tmp/half");
    let has_half = || std::fs::read_to_string(&half).is_ok_and(|t| t.trim() == "50");
    wait_for("the half", has_half).await;
    let images = Images::new(&mac.settings());
    let says = || images.job().is_some_and(|j| j.ends_with(" (50%)"));
    wait_for("how far it is", says).await;
    set(true);
    wait_for("the end of it", || images.job().is_none()).await;
    std::fs::remove_file(mac.path("hang-pull")).unwrap();
    service.more_polls(3).await;
    assert_eq!(mac.count("pull"), 1);
    set(false);
    program.says("ready").await;
    assert_eq!(mac.read("pulls"), "0\n50\n");
}

/// An owner who changes something, as `iogrid_core::connect` hears it.
#[derive(Default)]
struct Owner {
    waits: std::sync::atomic::AtomicBool,
    /// Whoever is here may stay.
    stays: std::sync::atomic::AtomicBool,
    orders: Mutex<Vec<SwitchOff>>,
}

impl Changes for Owner {
    fn why_none(&self) -> Option<String> {
        let waits = self.waits.load(std::sync::atomic::Ordering::Relaxed);
        waits.then(|| "it updates itself".into())
    }
    fn moves(&self) -> bool {
        self.why_none().is_some() && !self.stays.load(std::sync::atomic::Ordering::Relaxed)
    }
    fn last_order(&self) -> u64 {
        self.orders.lock().unwrap().last().map_or(0, |o| o.order)
    }
    fn switch_off(&self, off: SwitchOff) {
        self.orders.lock().unwrap().push(off);
        self.waits.store(true, std::sync::atomic::Ordering::Relaxed);
    }
}

#[tokio::test]
async fn the_owner_switches_something_off_on_the_website() {
    let mac = Mac::new();
    let owner = Arc::new(Owner::default());
    let service = Service::new(vec![]).await;
    let runner = Runner::new(RunnerKind::Tart, &mac.settings()).with_changes(owner.clone());
    let _program = mac.start_runner(runner, &service);
    service.more_polls(2).await;
    let last = service.last_poll();
    assert!(!last.contains("renews") && last.starts_with("off_done=0&"));
    // An older program does not know every word of a newer service.
    service.seen().switch_off =
        Some(json!({ "order": 3, "platforms": ["ios", "connection", "ships"] }));
    let done = || service.last_poll().starts_with("off_done=3&renews=true&");
    wait_for("the answer to it", done).await;
    let first = owner.orders.lock().unwrap()[0];
    let wanted = SwitchOff {
        order: 3,
        iphone: true,
        android: false,
        connection: true,
    };
    assert_eq!(first, wanted);
}

#[tokio::test]
async fn a_new_version_waits_for_the_customer_who_is_here() {
    use std::sync::atomic::Ordering::Relaxed;
    let mac = Mac::new();
    let owner = Arc::new(Owner::default());
    let command = "echo begins; until [ -e go ]; do sleep 0.05; done";
    let service = Service::new(vec![build(ONE, command)]).await;
    let runner = Runner::new(RunnerKind::Tart, &mac.settings()).with_changes(owner.clone());
    let program = mac.start_runner(runner, &service);
    service.hears(ONE, "begins").await;
    owner.stays.store(true, Relaxed);
    owner.waits.store(true, Relaxed);
    // The next customers read that this Mac is being prepared, and nobody moves the one here.
    let why = "&cannot_build=preparing%3A+it+updates+itself";
    wait_for("the reason", || service.last_poll().contains(why)).await;
    assert!(!service.last_poll().contains("renews"));
    let go = format!("state/tart/vms/iogridd-ios-{ONE}/home/build/repo/go");
    mac.write(&go, "");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    service.give(vec![build(TWO, "true")]);
    service.more_polls(3).await;
    assert!(!mac
        .path(&format!("state/tart/vms/iogridd-ios-{TWO}"))
        .exists());
    owner.waits.store(false, Relaxed);
    program.says("ready").await;
}

// What the router has open to the outside is open to the inside too.
#[tokio::test]
async fn the_address_of_the_home_is_closed_to_a_build() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    settings.outside = Outside::new(|| Ok(vec![[198, 51, 100, 9].into(), [192, 0, 2, 7].into()]));
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    let calls = mac.read("calls");
    let run = calls.lines().find(|c| c.starts_with("run ")).unwrap();
    for blocked in [",192.0.2.0/24,", ",198.51.100.0/24,", ",203.0.113.64/27,"] {
        assert!(run.contains(blocked), "{run}");
    }
}

/// The home as the program knows it, and a way to change that.
fn home(settings: &mut Settings) -> Arc<Mutex<Option<Vec<Ipv4Addr>>>> {
    let known = Arc::new(Mutex::new(None));
    let now = Arc::clone(&known);
    settings.outside = Outside::new(move || {
        let now = now.lock().unwrap().clone();
        now.ok_or_else(|| "it sees 10.42.0.1, which is not this home's".into())
    });
    known
}

#[tokio::test]
async fn no_build_begins_before_the_address_of_the_home_is_known() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    // It looks again as soon as the address is known.
    settings.limits.check = Duration::from_secs(3600);
    let known = home(&mut settings);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let why = "cannot build: a build must not reach this home, and the ioGrid server does \
               not tell the address of this home on the internet: it sees 10.42.0.1";
    program.says(why).await;
    assert!(service.seen().polls[0].contains("&cannot_build=a+build+must+not+reach+this+home"));
    let end = service.end_of(ONE).await;
    assert_eq!(
        (&end["exit_code"], &end["retry"]),
        (&json!(-1), &json!(true))
    );
    let tart = Tart::new(&settings);
    let (image, mut vm) = (
        tart.images.here().remove(0),
        tart.vm(Platform::Ios, Uuid::new_v4()),
    );
    let size = Size {
        cpus: 4,
        memory_mib: 8192,
    };
    let why = tart.start(&image, size, &mut vm, &Logs::nowhere()).await;
    assert!(why.unwrap_err().contains("must not reach this home"));
    assert_eq!(mac.count("clone"), 0);

    *known.lock().unwrap() = Some(vec![[198, 51, 100, 9].into()]);
    program.says("ready").await;
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");

    // An image has no programs of strangers in it, so it does not wait.
    let mac = Mac::without_image();
    mac.has_xcode("26.5", "17F42");
    let mut settings = mac.settings();
    let _unknown = home(&mut settings);
    let images = Images::new(&settings);
    images.run(&xcode_of(&images).await, |_| {}).await.unwrap();
}

// He knows whose apps his Mac builds.
#[tokio::test]
async fn an_owner_can_do_without_the_address_of_his_home() {
    let mac = Mac::new();
    let service = Service::new(vec![]).await;
    let mut settings = mac.settings();
    let known = home(&mut settings);
    settings.outside.needed = false;
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    program
        .says("Builds could reach it, and the owner allows")
        .await;
    let command = "echo begins; until [ -e go ]; do sleep 0.05; done";
    service.give(vec![build(ONE, command)]);
    service.hears(ONE, "begins").await;
    // Now it is told. This build has rules without it.
    *known.lock().unwrap() = Some(vec![[192, 0, 2, 7].into()]);
    tokio::time::sleep(settings.limits.space * 3).await;
    assert!(service.running_only());
    mac.write(
        &format!("state/tart/vms/iogridd-ios-{ONE}/home/build/repo/go"),
        "",
    );
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    // The next one gets them.
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");
    let calls = mac.read("calls");
    let runs: Vec<_> = calls.lines().filter(|c| c.starts_with("run ")).collect();
    let closed = runs.iter().map(|run| run.contains(",192.0.2.0/24,"));
    assert_eq!(closed.collect::<Vec<_>>(), [false, true], "{runs:?}");
}

#[tokio::test]
async fn a_build_ends_when_the_home_gets_another_address() {
    let mac = Mac::new();
    let command = "echo begins; until [ -e go ]; do sleep 0.05; done";
    let service = Service::new(vec![build(ONE, command)]).await;
    let mut settings = mac.settings();
    let known = home(&mut settings);
    *known.lock().unwrap() = Some(vec![[198, 51, 100, 9].into()]);
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.hears(ONE, "begins").await;
    // The service is silent, and then the line has a neighbouring address.
    for now in [None, Some(vec![[198, 51, 100, 200].into()])] {
        *known.lock().unwrap() = now;
        tokio::time::sleep(settings.limits.space * 5).await;
        assert_eq!(mac.count("stop"), 0);
    }
    *known.lock().unwrap() = Some(vec![[198, 51, 100, 9].into(), [192, 0, 2, 7].into()]);
    let end = service.end_of(ONE).await;
    // It had begun, so nobody else begins it again without being asked.
    assert_eq!(
        (&end["exit_code"], &end["retry"]),
        (&json!(-1), &Value::Null)
    );
    let note = end["note"].as_str().unwrap();
    assert!(
        note.contains("got another address on the internet"),
        "{note}"
    );
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn an_owner_can_see_and_delete_his_images() {
    let mac = Mac::new();
    let settings = mac.settings();
    let list = image::list(&settings).await;
    assert!(list[0].starts_with("Xcode 26.5, ghcr.io/"), "{list:?}");
    assert!(list[0].contains(HAS), "{list:?}");
    assert!(image::delete(&settings, Some("26.6")).await.is_err());
    image::delete(&settings, None).await.unwrap();
    assert_eq!(mac.images(), [""; 0]);
    assert_eq!(image::list(&settings).await, ["no image is here"]);

    let (said, say) = listener();
    let say = Arc::new(say);
    let to = move |line: &str| say(line);
    image::fetch(&settings, "26.6", to.clone()).await.unwrap();
    assert!(said.lock().unwrap().contains("Xcode 26.6, ghcr.io/"));
    image::fetch(&settings, "26.6", to.clone()).await.unwrap();
    assert!(said.lock().unwrap().contains("is here already"));
    assert_eq!(mac.count("pull"), 1);
    for (version, why) in [("9", "there are: 27.3, 26.6"), ("27.3", "needs macOS 27")] {
        let refused = image::fetch(&settings, version, to.clone()).await;
        assert!(refused.unwrap_err().contains(why));
    }
}

#[tokio::test]
async fn the_signing_key_goes_into_a_keychain_of_the_vm() {
    let mac = Mac::new();
    // "the certificate" and "the profile" in base64.
    let mut a = build(
        ONE,
        r#"cat ~/guest-calls; [ "$(cat ~/imported)" = "the certificate" ]
ls ~/Library/*/"Provisioning Profiles"; env"#,
    );
    a["secrets"] = json!({
        "IOS_CERTIFICATE_P12": "dGhlIGNlcnRpZmljYXRl",
        "IOS_CERTIFICATE_PASSWORD": "pass-of-certificate",
        "IOS_PROVISIONING_PROFILE": "dGhlIHByb2ZpbGU=",
    });
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    let seen = service.seen();
    assert!(
        seen.log
            .contains("security import certificate.p12 -P *** -A"),
        "{}",
        seen.log
    );
    assert!(seen.log.contains("the-uuid-of-the-profile.mobileprovision"));
    assert!(!seen.log.contains("pass-of-certificate") && !seen.log.contains("IOS_CERT"));
}

#[tokio::test]
async fn an_older_coordinator_still_gets_its_builds() {
    let mac = Mac::new();
    let old = json!({
        "attempt_id": ONE, "workload_id": "wl-1", "repo_url": "https://example.org/app.git",
        "git_ref": "main", "build_command": "echo built", "tart_image": IMAGE, "cpu": 4,
    });
    let service = Service::new(vec![old]).await;
    service.seen().active = None;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert!(service.seen().log.contains("stdout: built\n"));
}

// ---- builds that fail ----

/// A build that ends in `ending`, and leaves behind what somebody looks for then.
fn failing(attempt: &str, ending: &str) -> Value {
    let leaves = "mkdir -p logs/Test.xcresult; echo it broke > logs/run.log; \
                  echo shot > logs/Test.xcresult/data; echo half > App.ipa; echo written";
    let mut a = build(attempt, &format!("{leaves}; {ending}"));
    a["build_id"] = "b-1".into();
    a["artifact_paths"] = json!(["*.ipa"]);
    a["artifact_paths_on_failure"] = json!(["logs/*", "*.ipa"]);
    a
}

/// Of the files of a failed build, exactly those that the service has are signed, and as
/// what they are. The service has a statement if it has a file.
fn only_what_came_is_signed(mac: &Mac, service: &Service, exit_code: i32, failure: &str) {
    let seen = service.seen();
    let Some((files, envelope)) = seen.statements.last() else {
        assert!(
            seen.on_failure.is_empty(),
            "nobody has signed: {}",
            seen.log
        );
        return;
    };
    assert_eq!(*files, seen.on_failure.len(), "it comes after the files");
    let s = statement_of(mac, envelope);
    let subject = |(name, content): (&String, &Vec<u8>)| {
        json!({
            "name": name,
            "digest": { "sha256": sha256(content) },
            "annotations": { "size": content.len() },
        })
    };
    let mut signed = s["subject"].as_array().unwrap().clone();
    signed.sort_by_key(|f| f["name"].as_str().unwrap().to_string());
    assert_eq!(
        signed,
        seen.on_failure.iter().map(subject).collect::<Vec<_>>()
    );
    let build = &s["predicate"]["buildDefinition"];
    // Whoever knows only the type of good results refuses it.
    let kind = build["buildType"].as_str().unwrap();
    assert!(kind.ends_with("#ios-build-that-failed-v1"), "{kind}");
    let order = &build["externalParameters"];
    assert!(order["results_on_failure"].is_array(), "{order}");
    let metadata = &s["predicate"]["runDetails"]["metadata"];
    assert_eq!(metadata["iogrid_exit_code"], exit_code);
    assert_eq!(metadata["iogrid_failure"], failure);
    assert_eq!(metadata["invocationId"], format!("b-1/{ONE}"));
    let time = |name: &str| metadata[name].as_str().unwrap().to_string();
    assert!(time("startedOn") <= time("finishedOn"));
    assert!(time("startedOn").as_str() > "2026", "{metadata}");
    let says = "signed the files of the failed build with the key SHA256:";
    assert!(seen.log.contains(says), "{}", seen.log);
}

#[tokio::test]
async fn a_failed_build_returns_what_was_asked_for_that_case() {
    for (kind, ending, secs, status, exit_code, failure) in [
        (RunnerKind::Tart, "exit 7", 60, "failed", 7, "command"),
        (
            RunnerKind::Tart,
            "sleep 60",
            5,
            "timed_out",
            124,
            "time_limit",
        ),
        (
            RunnerKind::Tart,
            "kill -KILL $$; exit",
            60,
            "failed",
            137,
            "command",
        ),
        (RunnerKind::Native, "exit 7", 60, "failed", 7, "command"),
        (
            RunnerKind::Native,
            "sleep 60",
            5,
            "timed_out",
            124,
            "time_limit",
        ),
    ] {
        let what = format!("{ending} {}", kind == RunnerKind::Native);
        let mac = Mac::new();
        let mut a = failing(ONE, ending);
        a["timeout_secs"] = secs.into();
        if kind == RunnerKind::Native {
            a["native_allowed"] = true.into();
            a["source"] = "upload".into();
        }
        let service = Service::new(vec![a]).await;
        service.seen().source = archive(&[("hello.txt", b"hi\n")]);
        // The service may be away for a moment.
        service.seen().on_failure_answers = VecDeque::from([503, 404]);
        let program = mac.start(kind, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["status"], &end["exit_code"], &end["failure"]),
            (&json!(status), &json!(exit_code), &json!(failure)),
            "{what}"
        );
        assert_eq!(mac.left(), [""; 0]);
        if kind == RunnerKind::Tart {
            only_what_came_is_signed(&mac, &service, exit_code, failure);
        }
        {
            let seen = service.seen();
            let names: Vec<_> = seen.on_failure.keys().collect();
            // Only macOS has the program that packs a folder.
            let folder = (kind == RunnerKind::Tart).then_some("Test.xcresult.zip");
            let want = ["App.ipa"].into_iter().chain(folder).chain(["run.log"]);
            assert_eq!(names, want.collect::<Vec<_>>(), "{what}");
            assert_eq!(seen.on_failure["run.log"], b"it broke\n");
            // The app of a build that has failed is none of its results.
            assert!(seen.results.is_empty(), "{what}");
            // Without a VM the command could have read the key.
            let says = "the files of the failed build are not signed: this Mac builds without";
            let native = kind == RunnerKind::Native;
            assert_eq!(seen.log.contains(says), native, "{what}: {}", seen.log);
            assert_eq!(seen.statements.len(), usize::from(!native), "{what}");
            let says = "returning run.log (9 bytes) of the failed build\n";
            assert!(seen.log.contains(says), "{what}: {}", seen.log);
            let half = usize::from(failure == "time_limit");
            assert_eq!(seen.log.matches(HALF).count(), half, "{what}: {}", seen.log);
        }
        program.end().await;
    }
}

/// What the customer reads when the time was over and files come back.
const HALF: &str =
    "the time was over, so a file that the command was still writing is not complete\n";

// In a VM the command goes on when its time is over. What comes back is a copy, whole as it was
// at that moment, and the customer reads that it can be half of something.
#[tokio::test]
async fn a_file_that_still_grows_comes_back_as_it_was() {
    let mac = Mac::new();
    let mut a = failing(
        ONE,
        "while :; do echo more >> logs/run.log; sleep 0.01; done",
    );
    a["timeout_secs"] = 5.into();
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["failure"], "time_limit");
    only_what_came_is_signed(&mac, &service, 124, "time_limit");
    let seen = service.seen();
    let file = seen.on_failure.get("run.log");
    let file = String::from_utf8(file.expect(&seen.log).clone()).unwrap();
    assert!(file.starts_with("it broke\nmore\nmore\n"), "{file}");
    assert_eq!(seen.log.matches(HALF).count(), 1, "{}", seen.log);
}

// The limit holds for the results too. The command is done then, and the line does not say that
// it still ran.
#[tokio::test]
async fn results_that_take_too_long_are_no_command_that_still_runs() {
    let mac = Mac::new();
    let mut a = failing(ONE, "true");
    a["timeout_secs"] = 5.into();
    let service = Service::new(vec![a]).await;
    service.seen().result_answers = VecDeque::from([NONE]);
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["failure"], "time_limit");
    let seen = service.seen();
    assert!(
        seen.log.contains("returning App.ipa (5 bytes)\n"),
        "{}",
        seen.log
    );
    assert_eq!(seen.log.matches(HALF).count(), 1, "{}", seen.log);
}

// Without a file there is nothing that could be half.
#[tokio::test]
async fn no_file_is_not_half_a_file() {
    let mac = Mac::new();
    let mut a = failing(ONE, "sleep 60");
    a["timeout_secs"] = 5.into();
    a["artifact_paths_on_failure"] = json!(["*.png"]);
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["failure"], "time_limit");
    let seen = service.seen();
    let says = "no file matches \"*.png\" of artifact_paths_on_failure";
    assert!(seen.log.contains(says), "{}", seen.log);
    assert!(!seen.log.contains("not complete"), "{}", seen.log);
}

// Without a VM the files are fetched by further scripts beside the command, whose time is
// over. Nothing of it may live on.
#[tokio::test]
async fn a_command_ends_before_its_files_are_fetched() {
    let mac = Mac::new();
    let out = tempfile::tempdir().unwrap();
    let alive = out.path().join("alive");
    let goes_on = format!("(while :; do echo >> {alive:?}; sleep 0.1; done)");
    let mut a = failing(ONE, &goes_on);
    a["timeout_secs"] = 5.into();
    a["native_allowed"] = true.into();
    a["source"] = "upload".into();
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let program = mac.start(RunnerKind::Native, &service);
    assert_eq!(service.end_of(ONE).await["failure"], "time_limit");
    assert!(service.seen().on_failure.contains_key("run.log"));
    program.end().await;
    let size = || alive.metadata().unwrap().len();
    let before = size();
    assert!(before > 0);
    tokio::time::sleep(Duration::from_secs(1)).await;
    assert_eq!(size(), before, "the command goes on");
}

// Nothing about these files is an end of its own: the customer reads one line about it.
#[tokio::test]
async fn files_of_a_failure_change_no_end() {
    let away = [500; 40];
    // An account that can read every file, as in some containers.
    let ours = tempfile::tempdir().unwrap();
    let root = ours.path().metadata().unwrap().uid() == 0;
    let cases: [(&str, Value, &[u16], usize, &str); 9] = [
        (
            "exit 7",
            json!(["logs/*.log", "*.png"]),
            &[],
            1,
            "no file matches \"*.png\" of artifact_paths_on_failure",
        ),
        (
            "exit 7",
            json!(["../*", "logs/*.log"]),
            &[],
            1,
            "is no pattern of files",
        ),
        (
            "for n in $(seq 60); do echo > $n.txt; done; exit 7",
            json!(["*.txt"]),
            &[],
            50,
            "more than 50 files match artifact_paths_on_failure; some are left out",
        ),
        (
            "chmod 0 logs/run.log; exit 7",
            json!(["logs/*"]),
            &[],
            1 + usize::from(root),
            "returning Test.xcresult.zip",
        ),
        (
            "exit 7",
            json!(["logs/*"]),
            &[413],
            1,
            "cannot be returned: your store has 2500 MB",
        ),
        (
            "exit 7",
            json!(["logs/*"]),
            &[422],
            1,
            "cannot be returned: two files of one name",
        ),
        (
            "exit 7",
            json!(["logs/*"]),
            &[507],
            0,
            "the store is full (store_full); no more files",
        ),
        (
            "exit 7",
            json!(["logs/*"]),
            &away,
            0,
            "the store is away (store_unavailable); no more",
        ),
        // An older service has no place for them.
        (
            "exit 7",
            json!(["logs/*"]),
            &[404, 404, 404, 404, 404],
            0,
            "the service takes no files of a failed build yet; no more files come back",
        ),
    ];
    for (ending, patterns, answers, come, line) in cases {
        let mac = Mac::new();
        let mut a = failing(ONE, ending);
        a["artifact_paths_on_failure"] = patterns;
        let service = Service::new(vec![a]).await;
        service.seen().on_failure_answers = answers.iter().copied().collect();
        let program = mac.start(RunnerKind::Tart, &service);
        assert_eq!(
            service.end_of(ONE).await,
            json!({ "status": "failed", "exit_code": 7, "note": "", "failure": "command" }),
            "{line}"
        );
        {
            let seen = service.seen();
            assert_eq!(seen.on_failure.len(), come, "{line}: {}", seen.log);
            assert!(seen.log.contains(line), "{line}: {}", seen.log);
            let tries = if answers.first() == Some(&404) { 3 } else { 60 };
            assert!(seen.on_failure_tries <= tries, "{line}");
        }
        only_what_came_is_signed(&mac, &service, 7, "command");
        assert_eq!(mac.left(), [""; 0]);
        program.end().await;
    }
}

// There is nothing yet that the command could have written.
#[tokio::test]
async fn without_a_source_there_are_no_files_of_a_failure() {
    let mac = Mac::new();
    let mut a = failing(ONE, "true");
    a["source"] = "upload".into();
    a["timeout_secs"] = 2.into();
    a["artifact_paths_on_failure"] = json!(["**/*"]);
    let service = Service::new(vec![a]).await;
    service.seen().source_answer = NONE;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["failure"], "time_limit");
    let seen = service.seen();
    assert_eq!((seen.on_failure_tries, seen.statements.len()), (0, 0));
    let says = "the time was over before the source was there\n";
    assert!(seen.log.contains(says), "{}", seen.log);
}

// The files hold this Mac up, and nobody pays for that beyond the limit of the build. What
// has come by then is signed.
#[tokio::test]
async fn files_of_a_failure_have_to_stop() {
    for (what, line) in [
        ("the limit", "it took longer than 8 seconds"),
        ("the disk", "the disk of this Mac is nearly full"),
        (
            "the end of the program",
            "the program on the Mac was stopped",
        ),
        // The rules of the VM do not know the new address, and its command may still run.
        (
            "the home",
            "the home of this Mac got another address on the internet",
        ),
    ] {
        let mac = Mac::new();
        let service = Service::new(vec![failing(ONE, "exit 7")]).await;
        service.seen().on_failure_answers = VecDeque::from([201, NONE]);
        let mut settings = mac.settings();
        if what == "the limit" {
            // Time enough for the first file, also on a busy machine.
            settings.limits.files = Duration::from_secs(8);
        }
        let known = (what == "the home").then(|| home(&mut settings));
        let is_now = |address: [u8; 4]| {
            if let Some(known) = &known {
                *known.lock().unwrap() = Some(vec![address.into()]);
            }
        };
        is_now([198, 51, 100, 9]);
        let program = mac.start_with(RunnerKind::Tart, &settings, &service);
        wait_for("the second try", || service.seen().on_failure_tries > 1).await;
        is_now([192, 0, 2, 7]);
        if what == "the disk" {
            mac.write("free-gb", "14");
        }
        let mut program = Some(program);
        if what == "the end of the program" {
            program.take().unwrap().end().await;
        }
        assert_eq!(
            service.end_of(ONE).await,
            json!({ "status": "failed", "exit_code": 7, "note": "", "failure": "command" }),
            "{what}"
        );
        let log = service.seen().log.clone();
        let line = format!("no more files of the failed build come back: {line}");
        assert!(log.contains(&line), "{what}: {log}");
        assert_eq!(service.seen().statements.len(), 1, "{what}");
        only_what_came_is_signed(&mac, &service, 7, "command");
        assert_eq!(mac.left(), [""; 0]);
        if let Some(program) = program {
            program.end().await;
        }
    }
}

#[tokio::test]
async fn a_build_that_did_not_fail_by_itself_returns_no_files() {
    // Cancelled while its command runs, and while its files are on their way: the Mac hears it
    // as the answer to a file, or with its next question while the file hangs.
    for (ending, answers, tries) in [
        ("sleep 60", vec![], 0),
        ("exit 7", vec![201, 409], 2),
        ("exit 7", vec![201, NONE], 2),
    ] {
        let what = format!("{ending}, {answers:?}");
        let mac = Mac::new();
        let service = Service::new(vec![failing(ONE, ending)]).await;
        let by_file = answers.contains(&409);
        service.seen().on_failure_answers = answers.into();
        let program = mac.start(RunnerKind::Tart, &service);
        wait_for("the build", || {
            let seen = service.seen();
            seen.log.contains("written") && seen.on_failure_tries == tries
        })
        .await;
        if !by_file {
            service.seen().active = Some(vec![]);
        }
        wait_for("the clean-up", || mac.left().is_empty()).await;
        program.end().await;
        assert!(service.running_only(), "{what}");
        assert_eq!(service.seen().on_failure_tries, tries, "{what}");
        assert!(service.seen().statements.is_empty(), "{what}");
    }
    // It went well, its results cannot go back, its source does not come, its Mac stops.
    for what in ["well", "results", "source", "stop"] {
        let mac = Mac::new();
        let mut a = failing(ONE, if what == "stop" { "sleep 60" } else { "true" });
        a["source"] = if what == "source" { "upload" } else { "git" }.into();
        let service = Service::new(vec![a]).await;
        if what == "results" {
            service.seen().result_answers = VecDeque::from([413]);
        }
        let program = mac.start(RunnerKind::Tart, &service);
        if what == "stop" {
            wait_for("the build", || service.seen().log.contains("written")).await;
            program.end().await;
        }
        let end = service.end_of(ONE).await;
        let failure = match what {
            "well" => Value::Null,
            "stop" => json!("machine"),
            other => json!(other),
        };
        assert_eq!(end["failure"], failure, "{what}: {end}");
        assert_eq!(service.seen().on_failure_tries, 0, "{what}");
    }
}

#[tokio::test]
async fn an_order_that_cannot_be_carried_out_is_refused() {
    for (field, value) in [
        ("artifact_paths", json!(["../x"])),
        ("git_ref", json!("-x")),
    ] {
        let mac = Mac::new();
        let mut a = build(ONE, "true");
        a[field] = value;
        let service = Service::new(vec![a]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.end_of(ONE).await;
        assert_eq!(
            (&end["exit_code"], &end["failure"]),
            (&json!(1), &json!("refused")),
            "{end}"
        );
    }
}

// An older service names no such paths, and does not hear anything new but in the report.
#[tokio::test]
async fn an_older_service_asks_for_no_files_of_a_failure() {
    let mac = Mac::new();
    let mut a = failing(ONE, "exit 7");
    a.as_object_mut()
        .unwrap()
        .remove("artifact_paths_on_failure");
    let mut b = failing(TWO, "exit 7");
    b["artifact_paths_on_failure"] = Value::Null;
    let service = Service::new(vec![a, b]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    for attempt in [ONE, TWO] {
        assert_eq!(service.end_of(attempt).await["exit_code"], 7);
    }
    let seen = service.seen();
    assert_eq!(seen.on_failure_tries, 0);
    assert!(!seen.log.contains("on_failure"), "{}", seen.log);
}

// What the customer got, and not what the order says or the customer's command makes of it.
#[tokio::test]
async fn a_build_says_what_it_was_made_with() {
    let forge = "echo 1 > commit; printf '#!/bin/sh\\necho 99\\n' > ~/bin/sw_vers";
    let source = archive(&[("hello.txt", b"hi\n")]);
    for (upload, ending) in [(false, "true"), (true, "exit 7")] {
        let mac = Mac::new();
        // The stand-in puts what is in `faults` into each new home folder: here an Xcode
        // that is selected, and its simulators.
        mac.has("26.5", IMAGE);
        mac.has_xcode("26.5", "17F42");
        std::fs::create_dir_all(mac.path("faults")).unwrap();
        mac.write("faults/runtime", "");
        let developer = mac.path("Xcode.app/Contents/Developer");
        mac.write("faults/selected", developer.to_str().unwrap());

        let mut a = build(ONE, &format!("{forge}; {ending}"));
        a["xcode_version"] = "26.5".into();
        if upload {
            a["source"] = "upload".into();
        }
        let service = Service::new(vec![a]).await;
        service.seen().source = source.clone();
        let _program = mac.start(RunnerKind::Tart, &service);
        let end = service.whole_end_of(ONE).await;
        let mut want = json!({
            "xcode": "26.5",
            "xcode_build": "17F42",
            "ios_sdk": "26.5",
            "macos": "26.5",
            "macos_build": "25F71",
            "image": IMAGE,
            "simulators": [
                { "name": "iPhone 17 Pro", "os": "iOS 26.5" },
                { "name": "iPhone 17", "os": "iOS 26.5" },
            ],
        });
        if upload {
            want["source_sha256"] = sha256(&source).into();
        } else {
            want["commit"] = "0123456789abcdef0123456789abcdef01234567".into();
        }
        assert_eq!(end["measured"], want, "{end}");
    }
}

// It is for the customer to read, and no build may wait or end for want of it.
#[tokio::test]
async fn a_build_does_not_wait_for_what_it_is_made_with() {
    let mac = Mac::new();
    std::fs::create_dir_all(mac.path("faults")).unwrap();
    mac.write("faults/hang-xcodebuild", "");
    let mut a = build(ONE, "true");
    let service = Service::new(vec![a.clone()]).await;
    let mut settings = mac.settings();
    settings.limits.measure = Duration::from_secs(2);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    let end = service.whole_end_of(ONE).await;
    assert_eq!(end["status"], "succeeded");
    // What came before is there.
    assert_eq!(end["measured"]["macos_build"], "25F71", "{end}");
    assert_eq!(end["measured"]["xcode"], Value::Null, "{end}");
    program.end().await;

    // Without a virtual machine there is no image to name.
    let mac = Mac::new();
    a["source"] = "upload".into();
    a["native_allowed"] = true.into();
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let _program = mac.start(RunnerKind::Native, &service);
    let end = service.whole_end_of(ONE).await;
    assert_eq!(end["measured"]["image"], Value::Null, "{end}");
    assert!(end["measured"]["source_sha256"].is_string(), "{end}");
}

// ---- builds without a VM ----

#[tokio::test]
async fn a_native_build_has_its_own_folder_and_it_is_removed() {
    let mac = Mac::new();
    let command = "echo begins; echo x > \"$TMPDIR/scratch\"; echo the-app > App.ipa; \
                   mkdir locked; touch locked/file; chmod -w locked; sleep 1";
    let mut a = upload(ONE, command);
    a["artifact_paths"] = json!(["*.ipa"]);
    a["native_allowed"] = true.into();
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let program = mac.start(RunnerKind::Native, &service);
    service.hears(ONE, "begins").await;
    let folder = mac.path(&format!("state/ios-builds/iogridd-ios-{ONE}"));
    for dir in [mac.path("state/ios-builds"), folder] {
        let mode = std::fs::metadata(dir).unwrap().permissions().mode();
        assert_eq!(mode & 0o777, 0o700);
    }
    let end = service.end_of(ONE).await;
    assert_eq!(end["status"], "succeeded", "{end}");
    assert_eq!(service.seen().results["App.ipa"], b"the-app\n");
    assert_eq!(mac.left(), [""; 0]);
    assert!(service.seen().polls[0].contains("runner=native"));
    let ready = || program.state.lock().unwrap().contains("ready, straight on");
    wait_for("the state", ready).await;
    assert_eq!(mac.count("clone"), 0);
}

#[tokio::test]
async fn a_native_build_ends_with_everything_it_started() {
    let mac = Mac::new();
    let alive = mac.path("alive");
    let command = format!(
        "{NO_GUARD} date > '{0}'; echo begins; \
         for n in $(seq 400); do date +%s%N > '{0}'; sleep 0.05; done",
        alive.display()
    );
    let mut a = upload(ONE, &command);
    a["native_allowed"] = true.into();
    let service = Service::new(vec![a]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let program = mac.start(RunnerKind::Native, &service);
    service.hears(ONE, "begins").await;
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
    let before = std::fs::read_to_string(&alive).unwrap();
    tokio::time::sleep(Duration::from_millis(500)).await;
    assert_eq!(std::fs::read_to_string(&alive).unwrap(), before);
}

// The memory for virtual machines is no limit where there are none.
#[tokio::test]
async fn two_native_builds_run_at_the_same_time() {
    let mac = Mac::new();
    let meets = |attempt: &str, other: &str| {
        let (here, there) = (mac.path(attempt), mac.path(other));
        let command = format!(
            "touch '{}'; for n in $(seq 400); do [ -e '{}' ] && exit 0; sleep 0.05; done; exit 1",
            here.display(),
            there.display()
        );
        let mut a = upload(attempt, &command);
        a["native_allowed"] = true.into();
        a
    };
    let service = Service::new(vec![meets(ONE, TWO), meets(TWO, ONE)]).await;
    service.seen().source = archive(&[("hello.txt", b"hi\n")]);
    let mut settings = mac.settings();
    settings.max_builds = 2;
    settings.host = Host {
        memory_gb: 16,
        cpus: 8,
    };
    let _program = mac.start_with(RunnerKind::Native, &settings, &service);
    for attempt in [ONE, TWO] {
        let end = service.end_of(attempt).await;
        assert_eq!(end["status"], "succeeded", "{end}");
    }
}

#[tokio::test]
async fn a_native_mac_takes_no_build_of_a_stranger() {
    let mac = Mac::new();
    // Private code goes only to trusted Macs, but that says nothing about this.
    let mut private = upload(TWO, "true");
    private["secrets"] = json!({ "TOKEN": "s3cret-value" });
    // And no signing key either: there is no VM that it could die with.
    let mut signed = upload(THREE, "true");
    signed["native_allowed"] = true.into();
    signed["secrets"] = json!({ "IOS_CERTIFICATE_P12": "dGhlIGNlcnRpZmljYXRl" });
    let service = Service::new(vec![build(ONE, "true"), private, signed]).await;
    let _program = mac.start(RunnerKind::Native, &service);
    for (attempt, expected) in [
        (ONE, "only builds of its owner"),
        (TWO, "only builds of its owner"),
        (THREE, "only into a virtual machine"),
    ] {
        let end = service.end_of(attempt).await;
        assert_eq!(
            (&end["exit_code"], &end["retry"]),
            (&json!(-1), &json!(true))
        );
        assert!(end["note"].as_str().unwrap().contains(expected), "{end}");
    }
    assert_eq!(service.seen().statuses.len(), 3, "none has begun");
    assert_eq!(mac.left(), [""; 0]);
}

// ---- which runner ----

#[test]
fn a_mac_builds_only_when_its_owner_said_yes() {
    let host = |macos_major, apple_silicon, xcode| HostTools {
        macos_major,
        apple_silicon,
        xcode,
    };
    // Nothing that is on a Mac makes it take builds.
    assert!(RunnerChoice::Off.resolve(host(26, true, true)).is_err());
    assert_eq!(
        RunnerChoice::Tart.resolve(host(26, true, false)),
        Ok(RunnerKind::Tart)
    );
    assert!(RunnerChoice::Tart.resolve(host(14, true, true)).is_err());
    assert!(RunnerChoice::Tart.resolve(host(26, false, true)).is_err());
    assert_eq!(
        RunnerChoice::Native.resolve(host(14, false, true)),
        Ok(RunnerKind::Native)
    );
    assert!(RunnerChoice::Native.resolve(host(15, true, false)).is_err());
    assert!(RunnerChoice::Native.resolve(host(0, true, true)).is_err());
}

#[test]
fn runner_choice_reads_what_the_installer_passes() {
    assert_eq!("native".parse(), Ok(RunnerChoice::Native));
    assert_eq!(" Tart ".parse(), Ok(RunnerChoice::Tart));
    // What the installer of an earlier release wrote without a question.
    assert_eq!("auto".parse(), Ok(RunnerChoice::Off));
    assert_eq!("off".parse(), Ok(RunnerChoice::Off));
    assert!("docker".parse::<RunnerChoice>().is_err());
    assert_eq!(RunnerChoice::default(), RunnerChoice::Off);
}

// A VM takes 8 GB and at least four processors, and Apple allows two.
#[test]
fn a_mac_carries_as_many_vms_as_its_memory_allows() {
    let settings = |wanted, memory_gb, cpus| {
        let host = Host { memory_gb, cpus };
        let mut settings = Settings::new("/nowhere".into(), wanted, 2, 40, host);
        settings.host = host;
        settings
    };
    for (wanted, memory_gb, cpus, vms, cpus_of_each) in [
        (0, 64, 16, 1, 14),
        (1, 64, 16, 1, 14),
        (2, 64, 16, 2, 7),
        (9, 64, 16, 2, 7),
        (2, 32, 10, 2, 4),
        (2, 32, 8, 1, 6),
        (2, 24, 12, 2, 5),
        (2, 24, 10, 2, 4),
        // Nobody has asked for two.
        (1, 24, 12, 1, 10),
        (2, 23, 12, 1, 10),
        (2, 16, 12, 1, 10),
        (2, 16, 8, 1, 6),
    ] {
        let s = settings(wanted, memory_gb, cpus);
        assert_eq!(
            s.host.most_vms().map(|most| most.min(wanted.max(1))),
            Ok(vms)
        );
        assert_eq!(
            (s.vms(), s.cpus_of_a_vm()),
            (vms, cpus_of_each),
            "{memory_gb} GB, {cpus} processors"
        );
    }
    let why = settings(1, 16, 4).host.most_vms().unwrap_err();
    assert_eq!(why, "this Mac has 4 processors, and builds need 6");
}

// 4 GB stay for macOS and the owner, and a phone takes 4.
#[test]
fn a_mac_below_16_gb_carries_phones_and_nothing_else() {
    let phones = |gb: u64| {
        format!("this Mac has {gb} GB: it runs Android phones. Building apps and iPhones need 16")
    };
    for (wanted, memory_gb, cpus, vms, cpus_of_each, memory) in [
        (1, 8, 8, 1, 6, 4096),
        // Its owner may ask for two, and only one fits.
        (2, 8, 8, 1, 6, 4096),
        (1, 8, 6, 1, 4, 4096),
        (1, 12, 8, 1, 6, 8192),
        (2, 12, 8, 1, 6, 8192),
        (2, 15, 12, 1, 10, 11264),
    ] {
        let host = Host { memory_gb, cpus };
        let mut s = Settings::new("/nowhere".into(), wanted, 2, 40, host).with_android(true);
        s.host = host;
        s.platforms = vec![Platform::Android];
        let what = format!("{wanted} wanted, {memory_gb} GB, {cpus} processors");
        assert!(s.is_for_phones_only(), "{what}");
        assert_eq!(host.most_vms(), Err(phones(memory_gb)), "{what}");
        let is = (s.vms(), s.cpus_of_a_vm(), s.memory());
        assert_eq!(is, (vms, cpus_of_each, memory), "{what}");
        assert!(vms as u64 * 4096 + MEMORY_FOR_THE_OWNER <= memory_gb * 1024);
        let fewer = (vms < wanted).then_some("this Mac carries only one phone at a time");
        assert_eq!(s.fewer_than_wanted(), fewer, "{what}");
        // What the service would have to order for a build, never fits.
        assert!(s.memory() < 12288, "{what}");
        assert!(Images::new(&s).memory_mib <= s.memory(), "{what}");
    }
    for (memory_gb, cpus, why) in [
        (
            7,
            8,
            "this Mac has 7 GB of memory. Android phones need 8, building apps and iPhones 16",
        ),
        (8, 5, "this Mac has 5 processors, and builds need 6"),
    ] {
        let host = Host { memory_gb, cpus };
        assert!(!host.is_for_phones_only());
        assert_eq!(host.carries_a_phone(), Err(why.into()));
        assert_eq!(host.most_vms(), Err(why.into()));
    }
    for memory_gb in [16, 24, 64] {
        let host = Host { memory_gb, cpus: 8 };
        assert!(!host.is_for_phones_only() && host.carries_a_phone().is_ok());
    }
}

// The owner's yes counts for what it was given for, also where only one of them is possible.
#[test]
fn a_small_mac_does_only_what_its_owner_has_switched_on() {
    use RunnerChoice::{Native, Off, Tart};
    let mac = HostTools {
        macos_major: 26,
        apple_silicon: true,
        xcode: true,
    };
    let small = Host {
        memory_gb: 8,
        cpus: 8,
    };
    let plan = |host: Host, android, choice: RunnerChoice, tools| {
        let mut s = Settings::new("/nowhere".into(), 1, 2, 40, host).with_android(android);
        s.host = host;
        s.plan(choice, tools)
    };
    let phones = Ok((RunnerKind::Tart, vec![Platform::Android]));
    assert_eq!(plan(small, true, Off, mac), phones);
    // Settings from another Mac, or by hand.
    assert_eq!(plan(small, true, Tart, mac), phones);
    for choice in [Off, Tart] {
        let why = plan(small, false, choice, mac).unwrap_err();
        assert_eq!(
            why,
            "this Mac has 8 GB: it runs Android phones. Building apps and iPhones need 16. To \
             switch the phones on: iogridd connect"
        );
    }
    // The owner's own builds need no virtual machine.
    let own = Ok((RunnerKind::Native, vec![Platform::Ios]));
    assert_eq!(plan(small, false, Native, mac), own);
    // What no Mac can do without, this one cannot either.
    let old = HostTools {
        macos_major: 14,
        ..mac
    };
    let intel = HostTools {
        apple_silicon: false,
        ..mac
    };
    for (tools, why) in [
        (old, "they need macOS 15 or newer"),
        (intel, "they need a Mac with an Apple processor"),
        (HostTools::default(), "not a Mac"),
    ] {
        assert_eq!(plan(small, true, Off, tools), Err(why.into()));
        assert_eq!(plan(small, true, Tart, tools), Err(why.into()));
    }
    let large = Host {
        memory_gb: 16,
        cpus: 8,
    };
    let both = vec![Platform::Ios, Platform::Android];
    assert_eq!(plan(large, true, Tart, mac), Ok((RunnerKind::Tart, both)));
    let why = "off; the install command with IOGRID_IOS_RUNNER=tart turns them on";
    assert_eq!(plan(large, false, Off, mac), Err(why.into()));
}

// A machine for Android has the memory that its order says, and Apple does not count it.
#[test]
fn a_mac_carries_one_for_android_beside_the_iphone() {
    let settings = |platforms: &[Platform], wanted, memory_gb, cpus| {
        let host = Host { memory_gb, cpus };
        let mut settings = Settings::new("/nowhere".into(), wanted, 2, 40, host);
        settings.host = host;
        settings.platforms = platforms.to_vec();
        settings
    };
    let both = [Platform::Ios, Platform::Android];
    for (wanted, memory_gb, cpus, iphones, vms, cpus_of_each, memory) in [
        // Nobody has asked for two.
        (1, 16, 8, 1, 1, 6, 12288),
        (1, 32, 8, 1, 1, 6, 28672),
        // Both together have what the Mac has, and never more.
        (2, 16, 8, 1, 2, 4, 12288),
        (2, 16, 12, 1, 2, 5, 12288),
        // Memory for two iPhones, and too few processors for them.
        (2, 24, 8, 1, 2, 4, 16383),
        (2, 32, 8, 1, 2, 4, 16383),
        (2, 24, 10, 2, 2, 4, 20480),
        (2, 32, 10, 2, 2, 4, 28672),
    ] {
        let s = settings(&both, wanted, memory_gb, cpus);
        let what = format!("{wanted} wanted, {memory_gb} GB, {cpus} processors");
        let is = (s.vms(), s.cpus_of_a_vm(), s.memory());
        assert_eq!(is, (vms, cpus_of_each, memory), "{what}");
        assert!(vms * cpus_of_each <= cpus, "{what}");
        // The memory alone keeps a second iPhone away, and never the demo beside the first.
        let two_iphones = vms == 2 && memory >= 2 * IPHONE_MIB;
        assert_eq!(two_iphones, iphones == 2, "{what}");
        assert!(vms == 1 || memory >= IPHONE_MIB + 4096, "{what}");
        let fewer = "this Mac carries only one build for the iPhone at a time, and beside it \
                     one for Android that fits into the memory";
        let fewer = (iphones < wanted).then_some(fewer);
        assert_eq!(s.fewer_than_wanted(), fewer, "{what}");
    }
    let s = settings(&[Platform::Ios], 2, 16, 8);
    let only_one = Some("this Mac carries only one build at a time");
    assert_eq!((s.vms(), s.fewer_than_wanted()), (1, only_one));
    let s = settings(&[Platform::Android], 2, 16, 8);
    assert_eq!((s.vms(), s.fewer_than_wanted()), (2, None));
    // Too few processors for two of any kind.
    let s = settings(&both, 2, 16, 7);
    let is = (s.vms(), s.cpus_of_a_vm(), s.fewer_than_wanted());
    assert_eq!(is, (1, 5, only_one));
}

// A customer may ask for more than the owner wants to give, and 0 says nothing: it gets what
// there is for one machine.
#[tokio::test]
async fn two_processors_stay_free_for_the_owner() {
    for (asked, given) in [
        (64, "--cpu 8"),
        (5, "--cpu 5"),
        (1, "--cpu 4"),
        (0, "--cpu 8"),
    ] {
        let mac = Mac::new();
        let mut a = build(ONE, "true");
        a["cpu"] = asked.into();
        let service = Service::new(vec![a]).await;
        let _program = mac.start(RunnerKind::Tart, &service);
        assert_eq!(service.end_of(ONE).await["status"], "succeeded");
        let calls = mac.read("calls");
        let set = calls.lines().find(|c| c.starts_with("set ")).unwrap();
        assert!(
            set.contains("--memory 8192") && set.contains(given),
            "{set}"
        );
    }
}

/// ioGrid's own AI programs have all of a Mac or nothing, and whatever else there is comes first.
#[tokio::test]
async fn the_whole_mac_is_one_place_until_something_else_needs_it() {
    let (mac, settings) = a_mac_with_a_cold_image(2, &[]);
    let runner = Arc::new(Runner::new(RunnerKind::Tart, &settings));
    let images = &runner.tart.images;
    let whole = WholeMac::beside(&runner);
    let service = Service::new(vec![]).await;
    let program = mac.start_runner(Arc::clone(&runner), &service);
    program.says("ready").await;
    wait_for("a warm image", || is_warm(images)).await;
    wait_for("the whole Mac", || whole.is_free()).await;

    let all = whole.enter().unwrap();
    assert!(!whole.is_free() && whole.enter().is_none());
    // Builds do not know of it, and wait only until it has left.
    service.give(vec![until_go(&mac, ONE)]);
    let asked = tokio::time::timeout(PATIENCE, all.leaves()).await;
    assert!(asked.is_ok(), "nobody asks it to leave");
    drop(all);
    service.hears(ONE, &format!("{ONE} runs")).await;
    assert!(!whole.is_free() && whole.enter().is_none());
    mac.write("go", "");
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    wait_for("the whole Mac again", || whole.is_free()).await;

    // Another program of this Mac makes an image: that waits too, and it is asked too.
    let all = whole.enter().unwrap();
    let again = tokio::time::timeout(Duration::from_millis(300), all.leaves()).await;
    assert!(
        again.is_err(),
        "who has asked before does not count any more"
    );
    let file = |name| {
        std::fs::File::options()
            .write(true)
            .open(mac.path("state/ios-image").join(name))
            .unwrap()
    };
    let vm = file("vm.lock");
    assert!(vm.try_lock().is_err());
    let job = file("job.lock");
    job.lock().unwrap();
    let asked = tokio::time::timeout(PATIENCE, all.leaves()).await;
    assert!(
        asked.is_ok(),
        "the making of an image does not ask it to leave"
    );
    drop(all);
    assert!(vm.try_lock().is_ok());
    assert!(whole.enter().is_none());
    program.end().await;
}
