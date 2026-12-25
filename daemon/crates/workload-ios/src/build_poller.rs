//! Asks the service for builds and reports on them (#705).
//!
//! The network edge in front of the service drops what the service pushes over
//! the dispatch stream, so this program asks: `GET
//! /v1/providers/{id}/assigned-workloads` every ten seconds. The contract is in
//! `docs/adr/0003-ios-build-delivery.md`.

use std::collections::{HashMap, HashSet};
use std::future::Future;
use std::sync::Arc;
use std::time::Duration;

use serde_json::Value;
use tokio::sync::{watch, OwnedSemaphorePermit, Semaphore};
use tokio::task::{self, JoinHandle, JoinSet};
use tokio::time::Instant;
use uuid::Uuid;

use crate::api::{Assignment, Assignments, Attempt, PROTOCOL, REQUEST_TIMEOUT};
use crate::build::End;
use crate::images::{Broken, Job};
use crate::logs::{Logs, Masker};
use crate::tart::{NotReady, Offer};
use crate::{Runner, RunnerKind, Stop, StopReason};

/// How long a final status is reported to a service that does not take it (#843).
/// Before that the service gives up the build itself, after eight hours, and says so.
const REPORT_LIMIT: Duration = Duration::from_secs(12 * 3600);
/// More of them are kept only while the service counts on them.
const REPORTS_KEPT: usize = 200;
/// Time for the last lines of a log to go out: as long as a result may take when the
/// service is away. There is no other build for this Mac meanwhile.
const LAST_LINES: Duration = Duration::from_secs(600);
/// The same when the program ends. macOS kills it soon after.
const LAST_LINES_AT_SHUTDOWN: Duration = Duration::from_secs(3);
/// Time for the running builds to end and to clean up when the program ends.
const SHUTDOWN_LIMIT: Duration = Duration::from_secs(35);

/// Config for the build poller.
#[derive(Debug, Clone)]
pub struct BuildPollerConfig {
    /// Provider UUID — appears in the GET URL.
    pub provider_id: String,
    /// Coordinator base URL, e.g. `https://api.iogrid.org`.
    pub coordinator_base_url: String,
}

/// Start asking for builds. `on_state` gets a short text for the owner each time
/// the state changes. When `shutdown` turns true, running builds are stopped and
/// cleaned up, and then the task ends.
pub fn spawn_build_poller(
    config: BuildPollerConfig,
    http: reqwest::Client,
    runner: Runner,
    on_state: impl Fn(String) + Send + Sync + 'static,
    shutdown: watch::Receiver<bool>,
) -> JoinHandle<()> {
    let base = config.coordinator_base_url.trim_end_matches('/');
    let url = format!(
        "{base}/v1/providers/{}/assigned-workloads",
        config.provider_id
    );
    let poller = Poller {
        http,
        url,
        free: Arc::new(Semaphore::new(runner.max_builds)),
        runner: Arc::new(runner),
        answered: false,
        begun: HashSet::new(),
        running: HashMap::new(),
        reports: HashMap::new(),
        trial: None,
        job: None,
        gives_way: None,
        paused: None,
        home_known: false,
        tasks: JoinSet::new(),
        work: HashMap::new(),
        problem: None,
        offer: Offer::default(),
        check_at: Instant::now(),
    };
    tokio::spawn(poller.run(on_state, shutdown))
}

struct Poller {
    http: reqwest::Client,
    url: String,
    runner: Arc<Runner>,
    free: Arc<Semaphore>,
    /// The service has answered a poll of this program.
    answered: bool,
    /// Attempts that this program has taken. The service lists one until it has
    /// read the first report.
    begun: HashSet<Uuid>,
    running: HashMap<Uuid, Stop>,
    /// The final reports of the builds that are over here, for a service that has lost one.
    reports: HashMap<Uuid, Value>,
    /// A trial start of a virtual machine that runs now.
    trial: Option<Stop>,
    /// An image that is being made or fetched now.
    job: Option<Stop>,
    /// The same if that has the place of a build. A build that finds none ends it.
    gives_way: Option<Stop>,
    /// Why the owner wants no builds now.
    paused: Option<String>,
    /// See [`crate::mac::Outside::for_a_build`].
    home_known: bool,
    /// A build ends with its final report, if there is one.
    tasks: JoinSet<Option<Value>>,
    /// What each task does. One that breaks off cannot say it.
    work: HashMap<task::Id, Work>,
    /// Why this Mac cannot build now.
    problem: Option<NotReady>,
    offer: Offer,
    check_at: Instant,
}

/// What a task does.
enum Work {
    Build(Uuid),
    Trial,
    Job(Job),
}

impl Poller {
    async fn run(mut self, on_state: impl Fn(String), mut shutdown: watch::Receiver<bool>) {
        tracing::info!(url = %self.url, "asking for iOS builds");
        tokio::select! {
            biased;
            () = ended(&mut shutdown) => return,
            () = self.runner.sweep() => {}
        }
        self.runner.tart.images.program_starts();
        let mut ticker = tokio::time::interval(self.runner.poll_interval());
        ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        let mut state = String::new();
        loop {
            let answer = tokio::select! {
                biased;
                () = ended(&mut shutdown) => break,
                answer = async {
                    ticker.tick().await;
                    self.check().await;
                    self.poll().await
                } => answer,
            };
            match answer {
                Ok(answer) => self.take(answer),
                Err(e) => tracing::warn!(error = %e, "no answer to the poll, trying again"),
            }
            let now = self.state();
            if now != state {
                tracing::info!(state = %now, "iOS builds");
                on_state(now.clone());
                state = now;
            }
        }
        for stop in self.running.values().chain(&self.trial).chain(&self.job) {
            stop.now(StopReason::Shutdown);
        }
        let all = async { while self.tasks.join_next().await.is_some() {} };
        if tokio::time::timeout(SHUTDOWN_LIMIT, all).await.is_err() {
            tracing::error!("builds are not cleaned up yet; the next start does it");
        }
    }

    /// Look again whether this Mac can build, now and then and after each build.
    async fn check(&mut self) {
        while let Some(done) = self.tasks.try_join_next_with_id() {
            let (id, report, fault) = match done {
                Ok((id, report)) => (id, report, None),
                Err(e) => (e.id(), None, Some(e)),
            };
            if let Some(e) = &fault {
                tracing::error!(error = %e, "a fault of this program");
            }
            match self.work.remove(&id) {
                // Without a report the service hears that it was interrupted.
                Some(Work::Build(build)) => {
                    self.running.remove(&build);
                    self.reports.extend(report.map(|r| (build, r)));
                }
                Some(Work::Trial) => self.trial = None,
                Some(Work::Job(job)) => {
                    (self.job, self.gives_way) = (None, None);
                    if fault.is_some() {
                        // The next try has its pause, as after every fault.
                        let broken = Broken::Off("a fault of this program".into());
                        self.runner.tart.images.failed(&broken, &job).await;
                    }
                }
                None => {}
            }
            self.check_at = Instant::now();
        }
        let paused = (self.runner.paused)();
        let home_known = self.runner.tart.images.outside.for_a_build().is_ok();
        if (&paused, home_known) != (&self.paused, self.home_known) {
            (self.paused, self.home_known) = (paused, home_known);
            self.check_at = Instant::now();
        }
        if Instant::now() < self.check_at {
            return;
        }
        (self.offer, self.problem) = match self.runner.ready().await {
            Ok(offer) => (offer, None),
            Err(why) => (Offer::default(), Some(why)),
        };
        self.check_at = Instant::now() + self.runner.limits.check;
        if self.runner.kind != RunnerKind::Tart {
            return;
        }
        if self.paused.is_some() {
            // Whoever pauses his Mac wants his line and his memory back. The job goes on
            // later from where it is.
            for stop in self.trial.iter().chain(&self.job) {
                stop.now(StopReason::Over);
            }
            return;
        }
        if self.trial.is_none() {
            if let Some(image) = self.runner.tart.trial() {
                let stop = Stop::default();
                self.trial = Some(stop.clone());
                let (runner, free) = (Arc::clone(&self.runner), Arc::clone(&self.free));
                self.spawn(Work::Trial, async move {
                    let _place = free.acquire().await;
                    runner.trial(&image, &stop).await;
                    None
                });
            }
        }
        if self.job.is_none() {
            if let Some(job) = self.runner.tart.job().await {
                self.begin_job(job);
            }
        }
    }

    fn begin_job(&mut self, job: Job) {
        let stop = Stop::default();
        let mut place = None;
        if job.gives_way() {
            // Builds have all places. The next look comes when one of them is over.
            let Ok(free) = Arc::clone(&self.free).try_acquire_owned() else {
                return;
            };
            place = Some(free);
            self.gives_way = Some(stop.clone());
        }
        self.job = Some(stop.clone());
        let runner = Arc::clone(&self.runner);
        self.spawn(Work::Job(job.clone()), async move {
            get_an_image(&runner, &job, &stop, place).await;
            None
        });
    }

    async fn poll(&self) -> Result<Assignments, String> {
        let runner = match self.runner.kind {
            RunnerKind::Tart => "tart",
            RunnerKind::Native => "native",
        };
        let mut query = vec![
            ("protocol", PROTOCOL.to_string()),
            ("runner", runner.to_string()),
            ("max_builds", self.runner.max_builds.to_string()),
        ];
        if let Some(problem) = &self.problem {
            let why = match problem {
                // The customer reads that a Mac is being prepared (ADR 0003 section 3).
                NotReady::Preparing(why) => format!("preparing: {why}"),
                NotReady::Trouble(why) => why.clone(),
            };
            query.push(("cannot_build", why));
        }
        if let Some(why) = &self.offer.cannot_fetch {
            query.push(("cannot_fetch", why.clone()));
            query.push(("images", self.offer.images.join(",")));
        }
        if !self.offer.cannot_start.is_empty() {
            query.push(("cannot_start", self.offer.cannot_start.join(",")));
        }
        let request = self.http.get(&self.url).query(&query);
        let response = request.timeout(REQUEST_TIMEOUT).send().await;
        let response = response.and_then(reqwest::Response::error_for_status);
        let answer = response.map_err(|e| e.to_string())?.json().await;
        answer.map_err(|e| e.to_string())
    }

    fn take(&mut self, answer: Assignments) {
        // Everything in `running` was there before this question was asked.
        if let Some(active) = &answer.active {
            for (build, stop) in &self.running {
                if !active.contains(build) {
                    stop.now(StopReason::Over);
                }
            }
        }
        let first = !std::mem::replace(&mut self.answered, true);
        let mut others = answer.active.unwrap_or_default();
        if self.reports.len() > REPORTS_KEPT {
            self.reports.retain(|build, _| others.contains(build));
        }
        for value in answer.assignments {
            let id = value["attempt_id"].as_str();
            let Some(build) = id.and_then(|s| s.parse::<Uuid>().ok()) else {
                continue;
            };
            if self.begun.contains(&build) {
                continue;
            }
            others.remove(&build);
            let attempt = self.attempt(build);
            match serde_json::from_value::<Assignment>(value) {
                Ok(a) => {
                    tracing::info!(attempt_id = %build, "took an iOS build");
                    // It may need the place, and a trial can wait.
                    if let Some(trial) = &self.trial {
                        trial.now(StopReason::Over);
                    }
                    let (runner, free) = (Arc::clone(&self.runner), Arc::clone(&self.free));
                    let places = Places {
                        free,
                        gives_way: self.gives_way.clone(),
                    };
                    self.begin(build, |stop| async move {
                        let masker = Arc::new(Masker::new(&a.secrets));
                        let end = build_it(&runner, &a, &attempt, &masker, &stop, &places).await;
                        tracing::info!(attempt_id = %build, "the iOS build is over");
                        let body = end.report(&masker)?;
                        report_final(&attempt, &body, &stop).await;
                        Some(body)
                    });
                }
                Err(e) => {
                    tracing::error!(attempt_id = %build, error = %e, "cannot read this build");
                    let why = "the program on the Mac is too old".into();
                    self.only_report(build, End::NotBegun(why));
                }
            }
        }
        for build in others {
            if self.running.contains_key(&build) {
                continue;
            }
            // It is over here, and this question was asked after its end. So the service
            // has not kept the report.
            if let Some(body) = self.reports.get(&build).cloned() {
                self.report(build, body);
            } else if first || self.begun.contains(&build) {
                // It ran when the program was killed, or was stopped without a report, and
                // nobody else can tell it. Any other one is a build that the service cannot
                // hand over at the moment.
                tracing::warn!(attempt_id = %build, "this build was interrupted");
                self.only_report(build, End::Stopped(StopReason::Shutdown));
            }
        }
    }

    fn only_report(&mut self, build: Uuid, end: End) {
        if let Some(body) = end.report(&Masker::default()) {
            self.report(build, body);
        }
    }

    fn report(&mut self, build: Uuid, body: Value) {
        let attempt = self.attempt(build);
        self.begin(build, |stop| async move {
            report_final(&attempt, &body, &stop).await;
            Some(body)
        });
    }

    fn attempt(&self, build: Uuid) -> Attempt {
        Attempt::new(self.http.clone(), &self.url, build)
    }

    fn begin<F>(&mut self, build: Uuid, work: impl FnOnce(Stop) -> F)
    where
        F: Future<Output = Option<Value>> + Send + 'static,
    {
        let stop = Stop::default();
        let work = work(stop.clone());
        self.begun.insert(build);
        self.running.insert(build, stop);
        self.spawn(Work::Build(build), work);
    }

    fn spawn(&mut self, work: Work, task: impl Future<Output = Option<Value>> + Send + 'static) {
        let id = self.tasks.spawn(task).id();
        self.work.insert(id, work);
    }

    fn state(&self) -> String {
        if !self.running.is_empty() {
            return format!("building ({} at the moment)", self.running.len());
        }
        match (&self.problem, self.runner.kind) {
            (Some(problem), _) => format!("cannot build: {}", problem.why()),
            (None, RunnerKind::Tart) => {
                let mut ready = "ready, each build in its own virtual machine".to_string();
                if let Some(job) = self.runner.tart.images.job() {
                    ready += &format!("; {job}");
                }
                if let Some(slow) = &self.offer.slow {
                    ready += &format!("; {slow}");
                }
                if !self.offer.cannot_start.is_empty() {
                    let images = self.offer.cannot_start.join(", ");
                    ready += &format!("; none starts with {images}");
                }
                if let Err(why) = self.runner.tart.images.outside.addresses() {
                    ready += &format!("; {why}. Builds could reach it, and the owner allows that");
                }
                ready
            }
            (None, RunnerKind::Native) => "ready, straight on this Mac".into(),
        }
    }
}

/// Resolves when the program is to end.
async fn ended(shutdown: &mut watch::Receiver<bool>) {
    let _ = shutdown.wait_for(|end| *end).await;
}

/// The places for builds on this Mac.
struct Places {
    free: Arc<Semaphore>,
    /// Ends the job that has one of them.
    gives_way: Option<Stop>,
}

impl Places {
    /// A place for a build, at once or when there is one.
    async fn take(&self) -> Option<OwnedSemaphorePermit> {
        let free = || Arc::clone(&self.free);
        if let Ok(place) = free().try_acquire_owned() {
            return Some(place);
        }
        if let Some(job) = &self.gives_way {
            job.now(StopReason::Over);
        }
        free().acquire_owned().await.ok()
    }
}

/// Make or fetch an image. It belongs to this program and not to a build. If it has the
/// `place` of a build, nothing of it runs any more when that is free again.
async fn get_an_image(
    runner: &Runner,
    job: &Job,
    stop: &Stop,
    place: Option<OwnedSemaphorePermit>,
) {
    let what = job.what();
    tracing::info!("{what}");
    let work = runner.tart.images.run(job, |line| tracing::info!("{line}"));
    tokio::select! {
        biased;
        _ = stop.wait() => tracing::info!("{what}: stopped, it goes on later"),
        done = work => match done {
            Ok(image) => tracing::info!(image = image.name, "{what}: done"),
            Err(broken) => tracing::warn!(?broken, "{what}: not done"),
        },
    }
    if job.gives_way() {
        runner.tart.images.forget_the_copy().await;
    }
    // The copy in which it was tried takes no space while the owner has a pause.
    if let Err(why) = runner.tart.sweep().await {
        tracing::warn!(why = why.why(), "cannot delete what it has left");
    }
    drop(place);
}

/// Wait for a free place on this Mac, then build. Everything of the build is
/// gone when this returns.
async fn build_it(
    runner: &Runner,
    a: &Assignment,
    attempt: &Attempt,
    masker: &Arc<Masker>,
    stop: &Stop,
    places: &Places,
) -> End {
    let _place = tokio::select! {
        biased;
        why = stop.wait() => return End::Stopped(why),
        place = places.take() => place,
    };
    let (logs, mut sending) = Logs::start(attempt.clone(), Arc::clone(masker), stop.clone());
    let end = runner.build(a, attempt, &logs, stop).await;
    if let End::Refused(why) | End::Fault(why) | End::NotBegun(why) = &end {
        logs.say(why);
    }
    drop(logs);
    let late = async {
        tokio::select! {
            _ = stop.wait() => tokio::time::sleep(LAST_LINES_AT_SHUTDOWN).await,
            () = tokio::time::sleep(LAST_LINES) => {}
        }
    };
    tokio::select! {
        biased;
        _ = &mut sending => {}
        () = late => sending.abort(),
    }
    end
}

/// Report how a build ended until the service has it or does not want it any more
/// (#843): nobody else knows it. The service ignores a repeated report.
async fn report_final(attempt: &Attempt, body: &Value, stop: &Stop) {
    tracing::info!(%body, "reporting how the iOS build ended");
    let until = Instant::now() + REPORT_LIMIT;
    let mut tries = 0;
    while let Some(pause) = attempt.status(body).await.pause(tries) {
        tries += 1;
        tokio::select! {
            biased;
            // One more try is not worth the time that is left.
            _ = stop.wait() => break,
            () = tokio::time::sleep_until(until) => break,
            () = tokio::time::sleep(pause) => {}
        }
    }
}
