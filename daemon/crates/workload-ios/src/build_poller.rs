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

use tokio::sync::{watch, Semaphore};
use tokio::task::{JoinHandle, JoinSet};
use tokio::time::Instant;
use uuid::Uuid;

use crate::api::{Answer, Assignment, Assignments, Attempt, PROTOCOL, REQUEST_TIMEOUT};
use crate::build::End;
use crate::logs::{Logs, Masker};
use crate::{Runner, RunnerKind, Stop, StopReason};

/// How often this Mac looks whether it can still build.
const CHECK_INTERVAL: Duration = Duration::from_secs(60);
/// Tries to deliver a final status, an hour with the usual pause (#843).
const REPORT_TRIES: u32 = 240;
/// Time for the last lines of a log to go out.
const LAST_LINES: Duration = Duration::from_secs(60);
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
        tasks: JoinSet::new(),
        problem: None,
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
    tasks: JoinSet<Uuid>,
    /// Why this Mac cannot build now.
    problem: Option<String>,
    check_at: Instant,
}

impl Poller {
    async fn run(mut self, on_state: impl Fn(String), mut shutdown: watch::Receiver<bool>) {
        tracing::info!(url = %self.url, "asking for iOS builds");
        tokio::select! {
            biased;
            () = ended(&mut shutdown) => return,
            () = self.runner.sweep() => {}
        }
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
        for stop in self.running.values() {
            stop.now(StopReason::Shutdown);
        }
        let all = async { while self.tasks.join_next().await.is_some() {} };
        if tokio::time::timeout(SHUTDOWN_LIMIT, all).await.is_err() {
            tracing::error!("builds are not cleaned up yet; the next start does it");
        }
    }

    /// Look again whether this Mac can build, now and then and after each build.
    async fn check(&mut self) {
        while let Some(done) = self.tasks.try_join_next() {
            if let Ok(build) = done {
                self.running.remove(&build);
                self.check_at = Instant::now();
            }
        }
        if Instant::now() >= self.check_at {
            self.problem = self.runner.ready().await.err();
            self.check_at = Instant::now() + CHECK_INTERVAL;
        }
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
        if let Some(why) = &self.problem {
            query.push(("cannot_build", why.clone()));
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
        // What the first answer names but does not offer ran when the program was
        // killed. Nobody else can tell what became of it. In a later answer it is a
        // build that the service cannot hand over at the moment.
        let first = !std::mem::replace(&mut self.answered, true);
        let mut lost = answer.active.unwrap_or_default();
        for value in answer.assignments {
            let id = value["attempt_id"].as_str();
            let Some(build) = id.and_then(|s| s.parse::<Uuid>().ok()) else {
                continue;
            };
            lost.remove(&build);
            if self.begun.contains(&build) {
                continue;
            }
            let attempt = self.attempt(build);
            match serde_json::from_value::<Assignment>(value) {
                Ok(a) => {
                    tracing::info!(attempt_id = %build, "took an iOS build");
                    let (runner, free) = (Arc::clone(&self.runner), Arc::clone(&self.free));
                    self.begin(build, |stop| async move {
                        let masker = Arc::new(Masker::new(&a.secrets));
                        let end = build_it(&runner, &a, &attempt, &masker, &stop, &free).await;
                        tracing::info!(attempt_id = %build, "the iOS build is over");
                        report_final(&attempt, &end, &masker, &stop).await;
                    });
                }
                Err(e) => {
                    tracing::error!(attempt_id = %build, error = %e, "cannot read this build");
                    let why = "the program on the Mac is too old".into();
                    self.only_report(build, End::NotBegun(why));
                }
            }
        }
        for build in lost {
            if first && !self.begun.contains(&build) {
                tracing::warn!(attempt_id = %build, "this build was interrupted");
                self.only_report(build, End::Stopped(StopReason::Shutdown));
            }
        }
    }

    fn only_report(&mut self, build: Uuid, end: End) {
        let attempt = self.attempt(build);
        self.begin(build, |stop| async move {
            report_final(&attempt, &end, &Masker::default(), &stop).await;
        });
    }

    fn attempt(&self, build: Uuid) -> Attempt {
        Attempt::new(self.http.clone(), &self.url, build)
    }

    fn begin<F>(&mut self, build: Uuid, work: impl FnOnce(Stop) -> F)
    where
        F: Future<Output = ()> + Send + 'static,
    {
        let stop = Stop::default();
        let work = work(stop.clone());
        self.begun.insert(build);
        self.running.insert(build, stop);
        self.tasks.spawn(async move {
            work.await;
            build
        });
    }

    fn state(&self) -> String {
        if !self.running.is_empty() {
            return format!("building ({} at the moment)", self.running.len());
        }
        match (&self.problem, self.runner.kind) {
            (Some(why), _) => format!("cannot build: {why}"),
            (None, RunnerKind::Tart) => "ready, each build in its own virtual machine".into(),
            (None, RunnerKind::Native) => "ready, straight on this Mac".into(),
        }
    }
}

/// Resolves when the program is to end.
async fn ended(shutdown: &mut watch::Receiver<bool>) {
    let _ = shutdown.wait_for(|end| *end).await;
}

/// Wait for a free place on this Mac, then build. Everything of the build is
/// gone when this returns.
async fn build_it(
    runner: &Runner,
    a: &Assignment,
    attempt: &Attempt,
    masker: &Arc<Masker>,
    stop: &Stop,
    free: &Semaphore,
) -> End {
    let _place = tokio::select! {
        biased;
        why = stop.wait() => return End::Stopped(why),
        place = free.acquire() => place,
    };
    let (logs, mut sending) = Logs::start(attempt.clone(), Arc::clone(masker), stop.clone());
    let end = runner.build(a, attempt, &logs, stop).await;
    if let End::Refused(why) | End::Fault(why) | End::NotBegun(why) = &end {
        logs.say(why);
    }
    drop(logs);
    let limit = match end {
        End::Stopped(_) => LAST_LINES_AT_SHUTDOWN,
        _ => LAST_LINES,
    };
    if tokio::time::timeout(limit, &mut sending).await.is_err() {
        sending.abort();
    }
    end
}

/// Report how a build ended until the service has answered (#843): nobody else
/// knows it. The service ignores a repeated report.
async fn report_final(attempt: &Attempt, end: &End, masker: &Masker, stop: &Stop) {
    let Some(body) = end.report(masker) else {
        return;
    };
    // `end` itself may hold a secret, the report does not.
    tracing::info!(%body, "reporting how the iOS build ended");
    for _ in 0..REPORT_TRIES {
        let Answer::Later(pause) = attempt.status(&body).await else {
            return;
        };
        tokio::select! {
            // One more try is not worth the time that is left.
            _ = stop.wait() => break,
            () = tokio::time::sleep(pause) => {}
        }
    }
    tracing::error!("the final status of a build could not be delivered");
}
