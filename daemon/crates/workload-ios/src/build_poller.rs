//! Asks the service for builds and reports on them (#705).
//!
//! The network edge in front of the service drops what the service pushes over
//! the dispatch stream, so this program asks: `GET
//! /v1/providers/{id}/assigned-workloads` every ten seconds. The contract is in
//! `docs/adr/0003-ios-build-delivery.md`.

use std::collections::{HashMap, HashSet};
use std::future::Future;
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime};

use serde_json::Value;
use tokio::process::Child;
use tokio::sync::{watch, OwnedSemaphorePermit, Semaphore};
use tokio::task::{self, JoinHandle, JoinSet};
use tokio::time::Instant;
use uuid::Uuid;

use crate::api::{Assignment, Assignments, Attempt, PROTOCOL, REQUEST_TIMEOUT};
use crate::build::End;
use crate::images::{Broken, Job};
use crate::logs::{Logs, Masker};
use crate::measured::Measured;
use crate::platform::{Platform, IPHONE_MIB};
use crate::tart::{lock, NotReady, Offer};
use crate::{mac, Runner, RunnerKind, Stop, StopReason, SwitchOff};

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

/// How it is with the builds of this Mac.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Now {
    /// A short text for the owner.
    pub state: String,
    /// So many builds and phones run here.
    pub customers: usize,
    /// What they are and since when, for the owner. The oldest one first.
    pub here: Vec<(&'static str, SystemTime)>,
    /// The last build has ended, and the service knows that this Mac takes none: its owner
    /// has paused it, or the program ends for something new.
    pub at_rest: bool,
}

/// Start asking for builds. `on_state` hears each change. When `shutdown` turns true, running
/// builds are stopped and cleaned up, and then the task ends.
pub fn spawn_build_poller(
    config: BuildPollerConfig,
    http: reqwest::Client,
    runner: impl Into<Arc<Runner>>,
    on_state: impl Fn(Now) + Send + Sync + 'static,
    shutdown: watch::Receiver<bool>,
) -> JoinHandle<()> {
    let base = config.coordinator_base_url.trim_end_matches('/');
    let url = format!(
        "{base}/v1/providers/{}/assigned-workloads",
        config.provider_id
    );
    let poller = Poller::new(http, url, runner);
    tokio::spawn(poller.run(on_state, shutdown))
}

/// How often the program looks for that while a question waits.
const LOOKS_FOR_A_PAUSE: Duration = Duration::from_millis(250);

struct Poller {
    http: reqwest::Client,
    url: String,
    runner: Arc<Runner>,
    room: Arc<Room>,
    /// The service has answered a poll of this program.
    answered: bool,
    /// Attempts that this program has taken. The service lists one until it has
    /// read the first report.
    begun: HashSet<Uuid>,
    running: HashMap<Uuid, Stop>,
    /// The final reports of the builds that are over here, for a service that has lost one.
    reports: HashMap<Uuid, Value>,
    /// What the machines of the builds here have or will have, in MiB: also of one that
    /// waits for its place.
    memory: HashMap<Uuid, u64>,
    /// What the builds here are, and since when.
    here: HashMap<Uuid, (&'static str, SystemTime)>,
    /// A trial start of a virtual machine that runs now.
    trial: Option<Stop>,
    /// An image that is being made or fetched now.
    job: Option<Stop>,
    /// The same if that is in the room for builds. A build that finds none there ends it.
    gives_way: Option<Stop>,
    /// Whether this Mac can do what its owner allows for Android. `None`: he does not.
    android: Option<Result<(), String>>,
    /// Why this Mac takes nothing now, see [`Runner::why_none`].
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
    /// Holds this Mac awake on mains power while it takes work, see [`mac::awake_on_mains`].
    awake: Option<Child>,
}

/// The room for builds on this Mac: so many at a time, and so much memory for their machines.
/// ioGrid's own AI programs have all of it or nothing ([`crate::WholeMac`]).
pub(crate) struct Room {
    places: Arc<Semaphore>,
    memory: Arc<Semaphore>,
    /// All of the memory, in MiB.
    most: u32,
    /// All of the places.
    count: u32,
    /// Tells whoever has all of it that somebody waits.
    wanted: Mutex<watch::Sender<bool>>,
    /// How many customers' programs are in it, and their memory in MiB.
    programs: Mutex<(usize, u64)>,
}

/// A place, and the memory for one machine in it. Both are free again when it is dropped.
pub(crate) type InRoom = [OwnedSemaphorePermit; 2];

/// The same for the machine of a program, which may have no end: orders for builds are told not to come.
#[cfg_attr(not(unix), allow(dead_code))]
pub(crate) struct OfAProgram {
    room: Arc<Room>,
    mib: u64,
    _both: InRoom,
}

impl Drop for OfAProgram {
    fn drop(&mut self) {
        let mut programs = lock(&self.room.programs);
        *programs = (programs.0 - 1, programs.1 - self.mib);
    }
}

impl Room {
    pub(crate) fn new(places: usize, memory: u64) -> Self {
        let most = u32::try_from(memory).unwrap_or(u32::MAX);
        Self {
            places: Arc::new(Semaphore::new(places)),
            memory: Arc::new(Semaphore::new(most as usize)),
            most,
            count: u32::try_from(places).unwrap_or(u32::MAX),
            wanted: Mutex::default(),
            programs: Mutex::default(),
        }
    }

    fn part(&self, mib: u64) -> u32 {
        u32::try_from(mib).unwrap_or(u32::MAX).min(self.most)
    }

    /// Both at once, or none of them.
    fn try_enter(&self, mib: u64) -> Option<InRoom> {
        let place = Arc::clone(&self.places).try_acquire_owned().ok()?;
        let memory = Arc::clone(&self.memory).try_acquire_many_owned(self.part(mib));
        Some([place, memory.ok()?])
    }

    /// Everything that there is, or nothing. The other half says when somebody waits for a part of it.
    pub(crate) fn try_all(&self) -> Option<(InRoom, watch::Receiver<bool>)> {
        // Whoever finds the room taken from now on also finds here who has it.
        let mut wanted = lock(&self.wanted);
        let places = Arc::clone(&self.places).try_acquire_many_owned(self.count);
        let memory = Arc::clone(&self.memory).try_acquire_many_owned(self.most);
        let all = [places.ok()?, memory.ok()?];
        let (says, hears) = watch::channel(false);
        *wanted = says;
        Some((all, hears))
    }

    /// Whether [`Room::try_all`] would give it now.
    pub(crate) fn is_empty(&self) -> bool {
        self.places.available_permits() >= self.count as usize
            && self.memory.available_permits() >= self.most as usize
    }

    /// The memory that one more machine can have now, in MiB. It is 0 when there is no place for one.
    #[cfg_attr(not(unix), allow(dead_code))]
    pub(crate) fn free(&self) -> u32 {
        let wanted = lock(&self.wanted);
        // ioGrid's own programs have all of it, and leave for the first who comes.
        if wanted.receiver_count() > 0 {
            return if *wanted.borrow() { 0 } else { self.most };
        }
        if self.places.available_permits() == 0 {
            return 0;
        }
        u32::try_from(self.memory.available_permits()).unwrap_or(u32::MAX)
    }

    /// [`Room::enter`] for a program.
    #[cfg_attr(not(unix), allow(dead_code))]
    pub(crate) async fn enter_for_a_program(self: &Arc<Self>, mib: u32) -> Option<OfAProgram> {
        let mib = u64::from(mib);
        let both = self.enter(mib).await?;
        let mut programs = lock(&self.programs);
        *programs = (programs.0 + 1, programs.1 + mib);
        Some(OfAProgram {
            room: Arc::clone(self),
            mib,
            _both: both,
        })
    }

    /// Wait for both.
    async fn enter(&self, mib: u64) -> Option<InRoom> {
        lock(&self.wanted).send_replace(true);
        let place = Arc::clone(&self.places).acquire_owned().await.ok()?;
        let memory = Arc::clone(&self.memory).acquire_many_owned(self.part(mib));
        Some([place, memory.await.ok()?])
    }
}

/// The room as a build sees it.
struct Places {
    room: Arc<Room>,
    /// Ends the job that is in it and gives way.
    gives_way: Option<Stop>,
}

impl Places {
    /// A place and memory for a build, at once or when there are both.
    async fn enter(&self, mib: u64) -> Option<InRoom> {
        if let Some(both) = self.room.try_enter(mib) {
            return Some(both);
        }
        if let Some(job) = &self.gives_way {
            job.now(StopReason::Over);
        }
        self.room.enter(mib).await
    }
}

/// What a task does.
enum Work {
    Build(Uuid),
    Trial,
    Job(Job),
}

impl Poller {
    fn new(http: reqwest::Client, url: String, runner: impl Into<Arc<Runner>>) -> Self {
        let runner = runner.into();
        Self {
            http,
            url,
            room: Arc::clone(&runner.room),
            runner,
            answered: false,
            begun: HashSet::new(),
            running: HashMap::new(),
            reports: HashMap::new(),
            memory: HashMap::new(),
            here: HashMap::new(),
            trial: None,
            job: None,
            gives_way: None,
            android: None,
            paused: None,
            home_known: false,
            tasks: JoinSet::new(),
            work: HashMap::new(),
            problem: None,
            offer: Offer::default(),
            check_at: Instant::now(),
            awake: None,
        }
    }

    async fn run(mut self, on_state: impl Fn(Now), mut shutdown: watch::Receiver<bool>) {
        let types = self.runner.workload_types();
        tracing::info!(url = %self.url, ?types, "asking for builds");
        tokio::select! {
            biased;
            () = ended(&mut shutdown) => return,
            () = self.runner.sweep() => {}
        }
        self.runner.tart.images.program_starts();
        let mut ticker = tokio::time::interval(self.runner.poll_interval());
        ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        let mut last = Now::default();
        loop {
            let answer = tokio::select! {
                biased;
                () = ended(&mut shutdown) => break,
                answer = async {
                    ticker.tick().await;
                    self.runner.look_at_power().await;
                    self.runner.look_at_vpn().await;
                    self.check().await;
                    self.stay_awake();
                    tokio::select! {
                        biased;
                        answer = self.poll() => Some(answer),
                        () = self.is_paused_or_goes_on() => None,
                    }
                } => answer,
            };
            // The service has to hear that now. Should an order have been on its way, the next
            // answer has it again.
            let Some(answer) = answer else {
                ticker.reset_immediately();
                continue;
            };
            // It may have slept since it asked.
            self.runner.look_at_power().await;
            self.runner.look_at_vpn().await;
            match answer {
                Ok(answer) => self.take(answer),
                Err(e) => tracing::warn!(error = %e, "no answer to the poll, trying again"),
            }
            let mut here: Vec<_> = self.here.values().copied().collect();
            here.sort_by_key(|(_, since)| *since);
            let now = Now {
                state: self.state(),
                customers: self.running.len(),
                here,
                // The poll above has said the same to the service.
                at_rest: self.paused.is_some() && self.running.is_empty(),
            };
            if now != last {
                tracing::info!(state = %now.state, "builds");
                on_state(now.clone());
                last = now;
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
                    self.memory.remove(&build);
                    self.here.remove(&build);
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
        let paused = self.runner.why_no_builds().map(String::from);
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
        self.android = if self.runner.platforms().contains(&Platform::Android) {
            Some(self.runner.tart.images.android_now().await)
        } else {
            None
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
                let (runner, room) = (Arc::clone(&self.runner), Arc::clone(&self.room));
                self.spawn(Work::Trial, async move {
                    // While it waits for a place it has none, and holds none back.
                    let _place = tokio::select! {
                        biased;
                        _ = stop.wait() => return None,
                        place = room.enter(image.record.platform.memory_of_a_trial()) => place,
                    };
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

    /// Between two builds nothing else holds a Mac, and one that sleeps hears of no order. Not
    /// for an owner who has paused it or lets it sleep, and not for a Mac that cannot build.
    fn stay_awake(&mut self) {
        let waits = self.paused.is_none()
            && !(self.runner.may_sleep)()
            && !matches!(self.problem, Some(NotReady::Trouble(_)));
        if !waits {
            self.awake = None;
        } else if self.awake.is_none() {
            self.awake = mac::awake_on_mains(&self.runner.tart.images.tools);
        }
    }

    fn begin_job(&mut self, job: Job) {
        let stop = Stop::default();
        let mut place = None;
        if job.gives_way() {
            // Builds have all places, or the memory. The next look comes when one of them is
            // over.
            let Some(free) = self.room.try_enter(IPHONE_MIB) else {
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

    /// The most memory that one more machine can have now, in MiB. A job that gives way to
    /// builds takes nothing from them.
    fn free_memory(&self) -> u64 {
        let taken: u64 = self.memory.values().sum();
        let programs = lock(&self.room.programs).1;
        self.runner.memory.saturating_sub(taken + programs)
    }

    /// Why this Mac can build nothing now.
    fn problem(&self) -> Option<NotReady> {
        self.problem.clone().or_else(|| {
            let (programs, mib) = *lock(&self.room.programs);
            let platforms = self.runner.platforms().iter();
            let least = platforms.map(|p| p.memory_of_a_trial()).min()?;
            let none = programs >= self.runner.max_builds || self.runner.memory < least + mib;
            // It goes on by itself, as after the making of an image.
            let why = "a customer's program runs here, and builds wait for its end";
            (programs > 0 && none).then(|| NotReady::Preparing(why.into()))
        })
    }

    /// What this Mac takes now, in the words of the service (ADR 0003 section 3, and
    /// `docs/contracts/builds-v1`, section 3).
    fn query(&self) -> Vec<(&'static str, String)> {
        let runner = match self.runner.kind {
            RunnerKind::Tart => "tart",
            RunnerKind::Native => "native",
        };
        // Also 0: so the service knows that this program hears what its owner switches off.
        let mut query = vec![("off_done", self.runner.changes.last_order().to_string())];
        if self.runner.moves() {
            query.push(("renews", "true".into()));
        }
        // The service counts what builds here, and knows nothing of the programs.
        let programs = lock(&self.room.programs).0;
        let max_builds = self.runner.max_builds.saturating_sub(programs).max(1);
        query.extend([
            ("protocol", PROTOCOL.to_string()),
            ("runner", runner.to_string()),
            ("max_builds", max_builds.to_string()),
        ]);
        if let Some(android) = &self.android {
            let can = |p: &&Platform| **p != Platform::Android || android.is_ok();
            let platforms = self.runner.platforms().iter().filter(can);
            let platforms: Vec<&str> = platforms.map(|p| p.word()).collect();
            query.push(("platforms", platforms.join(",")));
            query.push(("memory_mib", self.free_memory().to_string()));
            query.push(("machines_mib", self.runner.memory.to_string()));
            query.push(("images", self.offer.images.join(",")));
        }
        if let Some(problem) = self.problem() {
            let why = match problem {
                // The customer reads that a Mac is being prepared (ADR 0003 section 3).
                NotReady::Preparing(why) => format!("preparing: {why}"),
                other => other.for_others().into(),
            };
            query.push(("cannot_build", why));
        }
        if let Some(why) = &self.offer.cannot_fetch {
            query.push(("cannot_fetch", why.clone()));
            if self.android.is_none() {
                query.push(("images", self.offer.images.join(",")));
            }
        }
        if !self.offer.cannot_start.is_empty() {
            query.push(("cannot_start", self.offer.cannot_start.join(",")));
        }
        query
    }

    /// Ends when this Mac takes nothing any more, or takes something again. The service keeps
    /// a question open for some seconds when it has nothing for this Mac, and would give it an
    /// order meanwhile.
    async fn is_paused_or_goes_on(&self) {
        while self.runner.why_no_builds().is_some() == self.paused.is_some() {
            tokio::time::sleep(LOOKS_FOR_A_PAUSE).await;
        }
    }

    async fn poll(&self) -> Result<Assignments, String> {
        let request = self.http.get(&self.url).query(&self.query());
        let response = request.timeout(REQUEST_TIMEOUT).send().await;
        let response = response.and_then(reqwest::Response::error_for_status);
        let answer = response.map_err(|e| e.to_string())?.json().await;
        answer.map_err(|e| e.to_string())
    }

    fn take(&mut self, answer: Assignments) {
        if let Some(off) = &answer.switch_off {
            let is_off = |what: &str| off.platforms.iter().any(|word| word == what);
            self.runner.changes.switch_off(SwitchOff {
                order: off.order,
                iphone: is_off(Platform::Ios.word()),
                android: is_off(Platform::Android.word()),
                connection: is_off("connection"),
            });
        }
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
                    let platform = a.platform.name();
                    if let Some(why) = self.refusal(&a) {
                        tracing::error!(attempt_id = %build, platform, why, "gave a build back");
                        self.only_report(build, End::NotBegun(why));
                        continue;
                    }
                    tracing::info!(attempt_id = %build, platform, "took a build");
                    self.memory.insert(build, a.memory());
                    self.here.insert(build, (a.kind(), SystemTime::now()));
                    // It may need the place, and a trial can wait.
                    if let Some(trial) = &self.trial {
                        trial.now(StopReason::Over);
                    }
                    let (runner, room) = (Arc::clone(&self.runner), Arc::clone(&self.room));
                    let gives_way = self.gives_way.clone();
                    self.begin(build, |stop| async move {
                        let masker = Arc::new(Masker::new(&a.secrets));
                        let room = Places { room, gives_way };
                        let mut measured = Measured::default();
                        let work =
                            build_it(&runner, &a, &attempt, &masker, &stop, &room, &mut measured);
                        let end = work.await;
                        tracing::info!(attempt_id = %build, "the build is over");
                        let mut body = end.report(&masker)?;
                        if let Some(measured) = measured.report() {
                            body["measured"] = measured;
                        }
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

    /// Why this Mac gives a build back before anything of it has begun.
    fn refusal(&self, a: &Assignment) -> Option<String> {
        let refusal = a.refusal(self.runner.platforms());
        // Whatever memory such an order names.
        let small = self.runner.only_phones.clone();
        let refusal = refusal.or(small.filter(|_| !a.is_a_demo()));
        // One that fits only when another build is over waits for that, as for a place: the
        // service knows of that end a moment before this program does.
        let (needed, most) = (a.memory(), self.runner.memory);
        let much = a.platform == Platform::Android && needed > most;
        let much = much.then(|| {
            format!("the build needs {needed} MiB of memory, and this Mac has {most} for it")
        });
        refusal.or(much)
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
        let phones = self.runner.only_phones.as_ref();
        if !self.running.is_empty() {
            let what = if phones.is_some() {
                "in use"
            } else {
                "building"
            };
            let mut building = format!("{what} ({} at the moment)", self.running.len());
            // It may wait for these orders, and a phone can run for days.
            if let Some(job) = self.runner.tart.images.job() {
                building += &format!("; {job}");
            }
            return building;
        }
        match (&self.problem(), self.runner.kind) {
            (Some(problem), _) if phones.is_some() => format!("not now: {}", problem.why()),
            (Some(problem), _) => format!("cannot build: {}", problem.why()),
            (None, RunnerKind::Tart) => {
                let mut ready = "ready, each build in its own virtual machine".to_string();
                if let Some(why) = phones {
                    ready = format!("ready, each in its own virtual machine; {why}");
                }
                if let Some(job) = self.runner.tart.images.job() {
                    ready += &format!("; {job}");
                }
                match &self.android {
                    Some(Err(why)) => ready += &format!("; no Android builds: {why}"),
                    Some(Ok(())) if phones.is_none() && self.runner.tart.images.has_android() => {
                        ready += "; also for Android";
                    }
                    _ => {}
                }
                let wanted = self.runner.platforms().contains(&Platform::Ios) && phones.is_none();
                if wanted && !self.runner.tart.images.has_iphone() {
                    ready += "; no iPhone builds yet";
                }
                for words in self.offer.slow.iter().chain(&self.offer.broken) {
                    ready += &format!("; {words}");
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

/// Make or fetch an image. It belongs to this program and not to a build. If it has the
/// `place` of a build, nothing of it runs any more when that is free again.
async fn get_an_image(runner: &Runner, job: &Job, stop: &Stop, place: Option<InRoom>) {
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
    room: &Places,
    measured: &mut Measured,
) -> End {
    let _place = tokio::select! {
        biased;
        why = stop.wait() => return End::Stopped(why),
        place = room.enter(a.memory()) => place,
    };
    let (logs, mut sending) = Logs::start(attempt.clone(), Arc::clone(masker), stop.clone());
    let end = runner.build(a, attempt, &logs, stop, measured).await;
    if let End::Refused(_, why) | End::Fault(_, why) | End::NotBegun(why) = &end {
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
    tracing::info!(%body, "reporting how the build ended");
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

#[cfg(test)]
mod tests {
    use super::*;
    use crate::tests::contract;
    use crate::{Host, Settings};

    #[test]
    fn the_owner_hears_what_it_is() {
        let mut a = Assignment::default();
        assert_eq!(a.kind(), "an iOS build");
        a.platform = Platform::Android;
        assert_eq!(a.kind(), "an Android build");
        a.env.insert("DEMO_ID".into(), "one".into());
        assert_eq!(a.kind(), "a phone");
    }

    #[test]
    fn a_poll_says_what_the_contract_wants() {
        let cases = contract("polls");
        let mut seen = 0;
        for (name, memory_gb, platforms) in [
            ("a program of today", 16, vec![Platform::Ios]),
            ("both platforms", 16, vec![Platform::Ios, Platform::Android]),
            ("only android", 16, vec![Platform::Android]),
            (
                "only phones, on a Mac with 8 GB",
                8,
                vec![Platform::Android],
            ),
        ] {
            let case = cases.iter().find(|c| c["name"] == name).expect(name);
            let expected = case["query"].as_str().unwrap();
            let host = Host {
                memory_gb,
                cpus: 10,
            };
            let mut settings = Settings::new("/nonexistent".into(), 1, 2, 40, host);
            settings.host = host;
            settings.platforms = platforms.clone();
            let mut runner = Runner::new(RunnerKind::Tart, &settings);
            runner.max_builds = if expected.contains("max_builds=2") {
                2
            } else {
                1
            };
            let mut poller =
                Poller::new(reqwest::Client::new(), "http://localhost/".into(), runner);
            if platforms.contains(&Platform::Android) {
                poller.android = Some(Ok(()));
            }
            let images = case["images"].as_array().into_iter().flatten();
            poller.offer.images = images.map(|i| i.as_str().unwrap().into()).collect();
            let request = poller.http.get(&poller.url).query(&poller.query()).build();
            assert_eq!(request.unwrap().url().query(), Some(expected), "{name}");
            // What the service reads from it.
            assert_eq!(
                platforms.iter().map(|p| p.word()).collect::<Vec<_>>(),
                case["platforms"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .collect::<Vec<_>>()
            );
            seen += 1;
        }
        assert_eq!(seen, 4);
    }
}
