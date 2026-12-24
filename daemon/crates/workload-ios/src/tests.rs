//! Whole builds against a stand-in for `tart` (`stand-in/mac`) and one for the
//! service. What only a real Mac can show is listed in `daemon/README.md`.

use std::collections::{BTreeMap, VecDeque};
use std::io;
use std::os::unix::fs::{symlink, PermissionsExt};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::Duration;

use axum::body::{Body, Bytes};
use axum::extract::{Path as UrlPath, RawQuery, State};
use axum::http::{HeaderMap, StatusCode};
use axum::response::Response;
use axum::routing::{get, post, put};
use axum::{Json, Router};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use tokio::sync::watch;
use tokio::task::JoinHandle;

use super::build_poller::{spawn_build_poller, BuildPollerConfig};
use super::*;

const IMAGE: &str = "ghcr.io/example/macos-xcode:26.5";
const OTHER_IMAGE: &str = "ghcr.io/example/macos-xcode:26.6";
const ONE: &str = "11111111-1111-4111-8111-111111111111";
const TWO: &str = "22222222-2222-4222-8222-222222222222";
const THREE: &str = "33333333-3333-4333-8333-333333333333";

// ---- the Mac ----

struct Mac(tempfile::TempDir);

impl Mac {
    fn new() -> Self {
        let mac = Self(tempfile::tempdir().unwrap());
        let program = Path::new(env!("CARGO_MANIFEST_DIR")).join("stand-in/mac");
        for name in ["tart", "softnet", "sudo", "ifconfig", "df", "launchctl"] {
            symlink(&program, mac.path(name)).unwrap();
        }
        std::fs::create_dir_all(mac.path("vms")).unwrap();
        std::fs::create_dir_all(mac.path("state")).unwrap();
        mac.write("images", &format!("{IMAGE}\n"));
        mac.write("free-gb", "500");
        mac.write("calls", "");
        mac
    }

    fn path(&self, name: &str) -> PathBuf {
        self.0.path().join(name)
    }

    fn write(&self, name: &str, text: &str) {
        std::fs::write(self.path(name), text).unwrap();
    }

    fn read(&self, name: &str) -> String {
        std::fs::read_to_string(self.path(name)).unwrap()
    }

    /// The VMs and folders of builds that are there.
    fn left(&self) -> Vec<String> {
        let folders = ["vms", "state/ios-builds"].map(|d| std::fs::read_dir(self.path(d)));
        let entries = folders.into_iter().flatten().flatten().flatten();
        let mut names: Vec<String> = entries
            .map(|e| e.file_name().into_string().unwrap())
            .collect();
        names.sort();
        names
    }

    /// How often a VM was made from this image.
    fn clones(&self, image: &str) -> usize {
        let made = format!("clone {image} ");
        self.read("calls").matches(&made).count()
    }

    fn settings(&self) -> Settings {
        let program = |name| self.path(name).to_str().unwrap().to_string();
        let mut settings = Settings::new(self.path("state"), 1, 2, 40);
        settings.tools = mac::Tools {
            tart: program("tart"),
            softnet: program("softnet"),
            sudo: program("sudo"),
            ifconfig: program("ifconfig"),
            df: program("df"),
            launchctl: program("launchctl"),
            tart_home: self.path(".tart"),
        };
        settings.limits = Limits {
            boot: Duration::from_secs(20),
            pause: Duration::from_millis(50),
            poll: Duration::from_millis(100),
            space: Duration::from_millis(200),
            again: Duration::from_secs(60),
        };
        settings
    }

    fn start(&self, kind: RunnerKind, service: &Service) -> Program {
        self.start_with(kind, &self.settings(), service)
    }

    fn start_with(&self, kind: RunnerKind, settings: &Settings, service: &Service) -> Program {
        let state = Arc::new(Mutex::new(String::new()));
        let seen = Arc::clone(&state);
        let (shutdown, end) = watch::channel(false);
        let task = spawn_build_poller(
            BuildPollerConfig {
                provider_id: "p".into(),
                coordinator_base_url: service.url.clone(),
            },
            reqwest::Client::new(),
            Runner::new(kind, settings),
            move |s| *seen.lock().unwrap() = s,
            end,
        );
        Program {
            state,
            shutdown,
            task,
        }
    }
}

struct Program {
    state: Arc<Mutex<String>>,
    shutdown: watch::Sender<bool>,
    task: JoinHandle<()>,
}

// ---- the service ----

#[derive(Default)]
struct Seen {
    assignments: Vec<Value>,
    /// `None`: a coordinator that does not know it.
    active: Option<Vec<String>>,
    polls: Vec<String>,
    /// Attempt and body of each report that was taken.
    statuses: Vec<(String, Value)>,
    status_answers: VecDeque<u16>,
    log: String,
    log_answer: u16,
    source: Vec<u8>,
    /// Break the first download off after so many bytes.
    source_breaks_at: Option<usize>,
    source_answer: u16,
    source_ranges: Vec<String>,
    results: BTreeMap<String, Vec<u8>>,
    result_answers: VecDeque<u16>,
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
            .with_state(service.clone());
        tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        service
    }

    fn seen(&self) -> MutexGuard<'_, Seen> {
        self.seen.lock().unwrap()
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

    /// The final report of an attempt.
    async fn end_of(&self, attempt: &str) -> Value {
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
    let mut seen = s.seen();
    seen.polls.push(query.unwrap_or_default());
    Json(json!({ "assignments": seen.assignments, "active": seen.active }))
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
) -> StatusCode {
    let mut seen = s.seen();
    if seen.log_answer == 409 {
        seen.is_over(&attempt);
    }
    for line in body["lines"].as_array().unwrap() {
        let line = format!(
            "{}: {}\n",
            body["stream"].as_str().unwrap(),
            line.as_str().unwrap()
        );
        seen.log += &line;
    }
    StatusCode::from_u16(seen.log_answer).unwrap()
}

async fn give_source(State(s): State<Service>, headers: HeaderMap) -> Response {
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
            Body::new(api::Content(rx))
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
    let mut seen = s.seen();
    let answer = seen.result_answers.pop_front().unwrap_or(201);
    let why = json!({ "error": "package_ambiguous", "message": "two files of one name" });
    if answer == 201 {
        assert_eq!(headers["X-Iogrid-Sha256"], sha256(&body).as_str());
        assert_eq!(headers["Content-Length"], body.len().to_string().as_str());
        seen.results.insert(name, body.to_vec());
    }
    (
        StatusCode::from_u16(answer).unwrap(),
        [("Retry-After", "0")],
        Json(why),
    )
}

fn sha256(data: &[u8]) -> String {
    let sum = Sha256::digest(data);
    sum.iter().map(|b| format!("{b:02x}")).collect()
}

// ---- helpers ----

/// Takes away the shell that ends a script on this Mac when nobody wants it any
/// more: on a busy Mac it comes late. (Not with STOP: when the first program of a
/// group with a stopped one ends, the system sends HUP to all of them.)
pub(crate) const NO_GUARD: &str = "me=$(exec sh -c 'echo $PPID'); \
     for p in $(pgrep -P $$); do [ $p = $me ] || kill -KILL $p; done;";

async fn wait_for(what: &str, done: impl Fn() -> bool) {
    for _ in 0..1500 {
        if done() {
            return;
        }
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
    panic!("waited too long for {what}");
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
        run.contains(" --net-softnet-block=@host,203.0.113.64/27 "),
        "{run}"
    );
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
        json!({ "status": "failed", "exit_code": 7, "note": "" })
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
            (&end["status"], &end["exit_code"]),
            (&json!("timed_out"), &json!(124))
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
            wait_for("the build", || service.seen().log.contains("begins")).await;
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
    wait_for("the build", || service.seen().log.contains("begins")).await;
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
    let tart = |args: &[&str]| {
        let mut c = Command::new(mac.path("tart"));
        c.args(args).stdout(Stdio::null()).stderr(Stdio::null());
        c.spawn().unwrap()
    };
    let old = format!("iogridd-ios-{ONE}");
    let owners = ["iogridd-ios-of-mine", "sequoia"];
    for name in [old.as_str(), owners[0], owners[1]] {
        assert!(tart(&["clone", IMAGE, name]).wait().unwrap().success());
    }
    let mut running = tart(&["run", &old]);
    wait_for("the VM", || mac.path(&format!("vms/{old}/ready")).exists()).await;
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
    assert_eq!(mac.left(), ["iogridd-ios-of-mine", "notes", "sequoia"]);
    assert!(!running.wait().unwrap().success());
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
        assert!(end["note"]
            .as_str()
            .unwrap()
            .contains("the build ended the shell"));
        assert_eq!(mac.left(), [""; 0]);
    }
}

#[tokio::test]
async fn a_build_that_fills_the_disk_of_the_mac_is_stopped() {
    let mac = Mac::new();
    let service = Service::new(vec![build(ONE, "echo begins; sleep 60")]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    wait_for("the build", || service.seen().log.contains("begins")).await;
    mac.write("free-gb", "15");
    tokio::time::sleep(Duration::from_secs(1)).await;
    assert!(service.running_only());
    mac.write("free-gb", "14");
    let end = service.end_of(ONE).await;
    assert_eq!(end["exit_code"], -1);
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("nearly full: 14 GB free, 15 GB"), "{note}");
    assert_eq!(mac.left(), [""; 0]);
}

// It would take every build of the queue, begin none and end them all.
#[tokio::test]
async fn a_mac_whose_vm_did_not_start_builds_only_after_one_that_does() {
    let mac = Mac::new();
    mac.write("fail-run", "the disk is broken");
    mac.write("images", &format!("{IMAGE}\n{OTHER_IMAGE}\n"));
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(300);
    let _program = mac.start_with(RunnerKind::Tart, &settings, &service);
    assert_eq!(service.end_of(ONE).await["retry"], true);
    // Each of the two images has its turn.
    wait_for("the trials", || mac.clones(OTHER_IMAGE) >= 2).await;
    assert!(mac.clones(IMAGE) >= 2, "{}", mac.read("calls"));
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
// others, whoever has fetched the image that works.
#[tokio::test]
async fn a_broken_image_stops_only_its_own_builds() {
    for before in [true, false] {
        let mac = Mac::new();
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
        // The trial takes the image of the owner, and then the Mac is ready again.
        let says = format!("&cannot_start={}", OTHER_IMAGE.replace(['/', ':'], "%"));
        let ready = || {
            let polls = &service.seen().polls;
            let last = polls
                .last()
                .unwrap()
                .replace("%2F", "%")
                .replace("%3A", "%");
            last.ends_with(&says)
        };
        wait_for("a Mac that builds with other images", ready).await;
        assert!(mac.clones(IMAGE) >= 1);
        let state = || program.state.lock().unwrap().clone();
        wait_for("the state", || state().ends_with(OTHER_IMAGE)).await;
        assert!(state().starts_with("ready"), "{}", state());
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

#[tokio::test]
async fn a_new_mac_goes_on_after_a_broken_image() {
    let mac = Mac::new();
    mac.write("images", "");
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
    assert!(note.contains("cannot build with ghcr.io/"), "{note}");
    assert_eq!((&end["retry"], mac.clones(OTHER_IMAGE)), (&json!(true), 1));

    service.give(vec![build(THREE, "true")]);
    assert_eq!(service.end_of(THREE).await["status"], "succeeded");
    let state = || program.state.lock().unwrap().clone();
    wait_for("the state", || state().contains("none starts with")).await;
}

// Tart lists a tag and the digest behind it. That is one image.
#[tokio::test]
async fn an_image_with_two_names_is_the_only_one() {
    let mac = Mac::new();
    let cache = mac.path(".tart/cache/OCIs/ghcr.io/example/macos-xcode");
    std::fs::create_dir_all(cache.join("sha256:1")).unwrap();
    symlink("sha256:1", cache.join("26.5")).unwrap();
    let digest = "ghcr.io/example/macos-xcode@sha256:1";
    mac.write("images", &format!("{digest}\n{IMAGE}\n"));
    mac.write("fail-image", IMAGE);
    let service = Service::new(vec![build(ONE, "true")]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["retry"], true);
    service.more_polls(3).await;
    let last = service.seen().polls.last().unwrap().clone();
    assert!(
        last.contains("&cannot_start=") && !last.contains("cannot_build"),
        "{last}"
    );
}

#[tokio::test]
async fn a_trial_start_ends_with_the_program() {
    let mac = Mac::new();
    mac.write("fail-run", "the disk is broken");
    mac.write("images", &format!("{IMAGE}\n{OTHER_IMAGE}\n"));
    let service = Service::new(vec![build(ONE, "true")]).await;
    let mut settings = mac.settings();
    settings.limits.again = Duration::from_millis(300);
    let program = mac.start_with(RunnerKind::Tart, &settings, &service);
    service.end_of(ONE).await;
    mac.write("hang-clone", "");
    let clones = mac.read("calls").matches("clone ").count();
    let trial = || mac.read("calls").matches("clone ").count() > clones;
    wait_for("the trial", trial).await;
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
}

#[tokio::test]
async fn a_vm_that_does_not_start_is_the_fault_of_the_mac() {
    let limit = "The number of VMs exceeds the maximum supported number of active virtual machines";
    for (fault, text, expected) in [
        ("fail-run", limit, "two virtual machines"),
        (
            "fail-run",
            "Failed to generate keypair",
            "log in on the screen",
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
    for (name, text, expected) in [
        (
            "free-gb",
            "39",
            "too little space: 39 GB free, 40 GB needed",
        ),
        ("images", "", "too little space: 80 GB free, 90 GB needed"),
        ("no-session", "", "nobody is logged in on the screen"),
        ("no-rights", "", "has no administrator rights"),
        ("old-softnet", "", "Softnet is older than 0.19"),
        ("old-tart", "", "Tart is older than 2.30"),
    ] {
        let mac = Mac::new();
        mac.write("free-gb", "80");
        mac.write(name, text);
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
        assert!(!mac.read("calls").contains("clone"));
    }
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
    wait_for("the build", || service.seen().log.contains("begins")).await;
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
    let first = format!("vms/iogridd-ios-{ONE}");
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

    let service = Service::new(vec![a.clone()]).await;
    service.seen().result_answers = VecDeque::from([413]);
    let program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["exit_code"], -1);
    assert!(end["note"]
        .as_str()
        .unwrap()
        .contains("larger than a result may be"));
    drop(program);

    // An archive that nobody should unpack is the work of the build: it ends at once,
    // and the customer reads why.
    let service = Service::new(vec![a]).await;
    service.seen().result_answers = VecDeque::from([422]);
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["status"], "failed");
    assert_eq!(end["exit_code"], 1);
    let note = end["note"].as_str().unwrap();
    assert!(
        note.contains("App.ipa cannot be returned: two files of one name (package_ambiguous)"),
        "{note}"
    );
}

#[tokio::test]
async fn results_that_do_not_fit_the_patterns_are_explained() {
    let many = "for n in $(seq 51); do echo > $n.txt; done";
    for (command, status, expected) in [
        ("true", "succeeded", "no file matches"),
        (many, "failed", "more than 50 files match"),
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
    wait_for("the build", || service.seen().log.contains("written")).await;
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
    wait_for("the build", || service.seen().log.contains("begins")).await;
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

#[tokio::test]
async fn only_images_that_this_program_fetched_are_deleted() {
    let mac = Mac::new();
    let (own, old, older) = ("ghcr.io/a/own:1", "ghcr.io/a/old:1", "ghcr.io/a/older:1");
    // The owner has deleted these two himself, and fetched the first one again.
    let (again, gone) = ("ghcr.io/a/again@sha256:12", "ghcr.io/a/gone:1");
    let folder = mac.path(".tart/cache/OCIs/ghcr.io/a/again/sha256:12");
    std::fs::create_dir_all(&folder).unwrap();
    let another = mac::file_number(&folder).unwrap() + 1;
    mac.write("images", &format!("{own}\n{old}\n{older}\n{again}\n"));
    mac.write(
        "state/ios-images",
        &format!("200 0 {old}\n100 0 {older}\n50 {another} {again}\n10 0 {gone}\n"),
    );
    let service = Service::new(vec![]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    service.more_polls(1).await;
    assert_eq!(
        mac.read("state/ios-images"),
        format!("100 0 {older}\n200 0 {old}\n")
    );
    service.give(vec![build(ONE, "true")]);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert_eq!(
        mac.read("images"),
        format!("{own}\n{old}\n{again}\n{IMAGE}\n")
    );
    let fetched = mac.read("state/ios-images");
    assert!(fetched.contains(old) && !fetched.contains(older));
    let folder = mac.path(".tart/cache/OCIs/ghcr.io/example/macos-xcode/26.5");
    let ours = format!(" {} {IMAGE}\n", mac::file_number(&folder).unwrap());
    assert!(fetched.ends_with(&ours), "{fetched}");
}

#[tokio::test]
async fn an_old_image_makes_room_for_a_new_one() {
    let mac = Mac::new();
    mac.write("state/ios-images", &format!("100 0 {IMAGE}\n"));
    mac.write("free-gb", "80");
    let mut a = build(ONE, "true");
    a["tart_image"] = OTHER_IMAGE.into();
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    assert_eq!(service.end_of(ONE).await["status"], "succeeded");
    assert!(!service.seen().polls.concat().contains("cannot_fetch"));
    assert_eq!(mac.read("images"), format!("{OTHER_IMAGE}\n"));
    assert_eq!(mac.read("free-gb").trim(), "80");
}

// Such a build has to wait for another Mac instead of failing here.
#[tokio::test]
async fn a_mac_without_room_for_another_image_says_so() {
    let mac = Mac::new();
    mac.write("free-gb", "80"); // and the image belongs to the owner
    let mut a = build(ONE, "true");
    a["tart_image"] = OTHER_IMAGE.into();
    let service = Service::new(vec![a]).await;
    let program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    assert_eq!(end["retry"], true);
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("80 GB free, 90 GB needed"), "{note}");
    let says = "&cannot_fetch=too+little+space%3A+80+GB+free%2C+90+GB+needed\
                &images=ghcr.io%2Fexample%2Fmacos-xcode%3A26.5";
    assert!(
        service.seen().polls[0].ends_with(says),
        "{}",
        service.seen().polls[0]
    );
    // It still builds with the image it has.
    let ready = || program.state.lock().unwrap().starts_with("ready");
    wait_for("the state", ready).await;
    service.give(vec![build(TWO, "true")]);
    assert_eq!(service.end_of(TWO).await["status"], "succeeded");

    // An image that cannot be fetched for another reason is not asked for each time.
    mac.write("free-gb", "500");
    mac.write("fail-pull", "no such image");
    let mut a = build(THREE, "true");
    a["tart_image"] = OTHER_IMAGE.into();
    service.give(vec![a]);
    assert_eq!(service.end_of(THREE).await["retry"], true);
    let says = || {
        let seen = service.seen();
        let last = seen.polls.last().unwrap();
        last.contains("&cannot_fetch=") && last.contains("no+such+image")
    };
    wait_for("the reason", says).await;
    assert!(ready());
}

#[tokio::test]
async fn a_vm_of_the_owner_is_not_an_image() {
    let mac = Mac::new();
    mac.write("images", "sequoia\n");
    let mut a = build(ONE, "true");
    a["tart_image"] = "sequoia".into();
    let service = Service::new(vec![a]).await;
    let _program = mac.start(RunnerKind::Tart, &service);
    let end = service.end_of(ONE).await;
    let note = end["note"].as_str().unwrap();
    assert!(note.contains("not the name of an image"), "{end}");
    // No Mac can do it.
    assert_eq!(
        (&end["exit_code"], &end["retry"]),
        (&json!(1), &Value::Null)
    );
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
    wait_for("the build", || service.seen().log.contains("begins")).await;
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
    assert!(!mac.read("calls").contains("clone"));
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
    wait_for("the build", || service.seen().log.contains("begins")).await;
    program.shutdown.send(true).unwrap();
    program.task.await.unwrap();
    assert_eq!(mac.left(), [""; 0]);
    let before = std::fs::read_to_string(&alive).unwrap();
    tokio::time::sleep(Duration::from_millis(500)).await;
    assert_eq!(std::fs::read_to_string(&alive).unwrap(), before);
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
fn native_runs_only_when_the_owner_chose_it() {
    let host = |macos_major, tart, xcode| HostTools {
        macos_major,
        tart,
        xcode,
    };
    // Xcode alone never makes a Mac take builds: not with auto, not with tart.
    assert!(RunnerChoice::Auto.resolve(host(15, false, true)).is_err());
    assert!(RunnerChoice::Tart.resolve(host(15, false, true)).is_err());
    assert_eq!(
        RunnerChoice::Native.resolve(host(14, false, true)),
        Ok(RunnerKind::Native)
    );
    // A chosen native stays native when Tart is there too, and the other way round.
    assert_eq!(
        RunnerChoice::Native.resolve(host(15, true, true)),
        Ok(RunnerKind::Native)
    );
    assert_eq!(
        RunnerChoice::Auto.resolve(host(15, true, true)),
        Ok(RunnerKind::Tart)
    );
    assert_eq!(
        RunnerChoice::Tart.resolve(host(26, true, false)),
        Ok(RunnerKind::Tart)
    );
    assert!(RunnerChoice::Auto.resolve(host(14, true, true)).is_err());
    assert!(RunnerChoice::Native.resolve(host(15, true, false)).is_err());
    assert!(RunnerChoice::Native.resolve(host(0, true, true)).is_err());
}

#[test]
fn runner_choice_reads_what_the_installer_passes() {
    assert_eq!("native".parse(), Ok(RunnerChoice::Native));
    assert_eq!(" Tart ".parse(), Ok(RunnerChoice::Tart));
    assert_eq!("auto".parse(), Ok(RunnerChoice::Auto));
    assert!("docker".parse::<RunnerChoice>().is_err());
    assert_eq!(RunnerChoice::default(), RunnerChoice::Auto);
}

#[test]
fn apple_allows_two_vms() {
    let dir = PathBuf::from("/nowhere");
    for (wanted, allowed) in [(0, 1), (1, 1), (2, 2), (9, 2)] {
        assert_eq!(
            Settings::new(dir.clone(), wanted, 2, 40).max_builds,
            allowed
        );
    }
}
