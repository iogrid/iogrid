//! Asks for programs, runs them in the place of this computer, and says how it is with them
//! (docs/contracts/programs-v1.md, section 4). It knows no place: gVisor, a virtual machine, or a made-up one.

use std::collections::{BTreeSet, HashMap, HashSet};
use std::sync::Arc;
use std::time::{Duration, SystemTime};

use parking_lot::Mutex;
use serde_json::{json, Value};
use tokio::sync::watch;
use tokio::task::{Id, JoinSet};
use tokio::time::{sleep, timeout, Instant, MissedTickBehavior};

use crate::order::{End, Failure, Offer, Order, Report, RunId, Stage};
use crate::place::{is_ready, Exit, OpenDoor, Place, Trouble};
use crate::poll::{Answer, Said, Service, Told};

/// How often it asks.
const ASK: Duration = Duration::from_secs(10);
/// How often it looks whether the owner has said something else while a question waits.
const LOOK: Duration = Duration::from_millis(250);
/// So long the service may give no answer until the owner hears of it. One question can get lost.
const SILENCE: Duration = Duration::from_secs(60);
/// How long a program may take until it is ready.
const READY: Duration = Duration::from_secs(600);
/// What it has to end when its customer or its time ends it.
const GRACE: Duration = Duration::from_secs(10);
/// The same when the owner wants his computer back.
const GRACE_OF_THE_OWNER: Duration = Duration::from_secs(30);
/// How often its log is looked at. Nothing waits longer than two seconds.
const LOG: Duration = Duration::from_secs(1);
/// For the last lines of a log when the program is over.
const LAST_LINES: Duration = Duration::from_secs(30);
/// How long the end of a run is reported to a service that does not answer.
const REPORT: Duration = Duration::from_secs(12 * 3600);
/// For all runs to end when this program ends: [`GRACE`], the report and the cleaning.
const SHUTDOWN: Duration = Duration::from_secs(40);
/// Of one request with a part of a log.
const BYTES: usize = 256 << 10;
/// Ends that are kept for a service that has lost one.
const ENDS_KEPT: usize = 200;

/// What the owner allows at this moment.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Allowed {
    /// Why nothing new begins; `None`: programs may come.
    pub nothing_new: Option<String>,
    /// He wants his computer back: what runs here ends.
    pub nothing_at_all: bool,
    /// ioGrid's own models end here too, also when a customer's program stays.
    pub nothing_of_ours: bool,
    /// No program that never ends comes, and one that is here goes on on another computer: something else waits for
    /// its end.
    pub nothing_that_stays: bool,
    /// He has said yes to the use of his line.
    pub internet: bool,
}

/// How it is with the programs of this computer.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Now {
    /// A short text for the owner.
    pub state: String,
    /// So many run here.
    pub running: usize,
    /// What they are and since when, for the owner. The oldest one first.
    pub here: Vec<(&'static str, SystemTime)>,
    /// None runs, and the service knows that none can begin.
    pub at_rest: bool,
}

/// The runs that take requests, each with its port.
type Ready = Arc<Mutex<HashMap<RunId, u16>>>;

/// The attempts that have not ended here. Every question names them, for no other one has a sign of life by it.
type Going = Arc<Mutex<BTreeSet<String>>>;

/// How a run has ended here. The service may hear it late, and counts the time only until then.
#[derive(Debug, Clone)]
struct Over {
    body: Value,
    at: Instant,
}

impl Over {
    fn now(body: Value) -> Self {
        let at = Instant::now();
        Self { body, at }
    }

    /// The report, as it is at this moment.
    fn report(&self) -> Value {
        late(&self.body, self.at.elapsed())
    }
}

/// The report about an end so long ago.
fn late(body: &Value, ago: Duration) -> Value {
    let mut body = body.clone();
    body["ended_secs_ago"] = json!(ago.as_secs());
    body
}

/// See the top of this file.
pub struct Worker<P> {
    place: Arc<P>,
    service: Service,
    allowed: Arc<dyn Fn() -> Allowed + Send + Sync>,
    /// Whether requests can come in. Without the line this computer takes no program.
    line: watch::Receiver<bool>,
    ready: Ready,
    going: Going,
    runs: HashMap<String, Stop>,
    /// What each task does. One that breaks off cannot say it.
    tasks: JoinSet<Over>,
    attempts: HashMap<Id, String>,
    /// What the runs here are, and since when. Not one of which only its end is reported.
    here: HashMap<String, (&'static str, SystemTime)>,
    /// How runs have ended here.
    ends: HashMap<String, Over>,
    /// When the service gave its last answer.
    answered: Option<Instant>,
    /// Since then this program lives. What an earlier one had has ended before.
    began: Instant,
}

/// Ends a run.
struct Stop {
    /// Which one the place has for it. `None`: only its end is reported.
    run: Option<RunId>,
    /// It is one of ioGrid's own models.
    ours: bool,
    /// It is a customer's and does not end by itself.
    stays: bool,
    why: watch::Sender<Option<Why>>,
}

impl Stop {
    /// The first reason counts.
    fn ask(&self, why: Why) {
        self.why
            .send_if_modified(|now| now.is_none() && now.replace(why).is_none());
    }
}

/// Why a run ends otherwise than by itself.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Why {
    /// The service does not count on it any more.
    Service,
    /// The owner wants his computer back.
    Owner,
    /// This program ends.
    Shutdown,
}

impl<P: Place> Worker<P> {
    /// `line` says whether the line for requests stands.
    pub fn new(
        place: Arc<P>,
        service: Service,
        allowed: impl Fn() -> Allowed + Send + Sync + 'static,
        line: watch::Receiver<bool>,
    ) -> Self {
        Self {
            place,
            service,
            allowed: Arc::new(allowed),
            line,
            ready: Ready::default(),
            going: Going::default(),
            runs: HashMap::new(),
            tasks: JoinSet::new(),
            attempts: HashMap::new(),
            here: HashMap::new(),
            ends: HashMap::new(),
            answered: None,
            began: Instant::now(),
        }
    }

    /// Where the line brings its requests.
    pub fn door(&self) -> Arc<OpenDoor<P>> {
        let ready = Arc::clone(&self.ready);
        Arc::new(OpenDoor {
            place: Arc::clone(&self.place),
            port: Box::new(move |run| ready.lock().get(run).copied()),
        })
    }

    /// Goes on until `end` is true, and takes everything away before it returns.
    pub async fn run(mut self, on_state: impl Fn(Now) + Send, mut end: watch::Receiver<bool>) {
        let mut last = Now::default();
        let mut tell = |now: Now| {
            if now != last {
                tracing::info!(state = %now.state, "programs");
                on_state(now.clone());
                last = now;
            }
        };
        // What an earlier program has left holds the memory and the disk of the owner.
        loop {
            let clear = tokio::select! {
                biased;
                _ = end.wait_for(|e| *e) => return,
                clear = self.clear() => clear,
            };
            let Err(why) = clear else { break };
            tracing::warn!(error = %why, "old programs are not cleaned away yet");
            tell(Now {
                state:
                    "not now: ioGrid cannot clean up after earlier programs yet, and tries it again"
                        .into(),
                running: 0,
                here: Vec::new(),
                at_rest: true,
            });
            tokio::select! {
                biased;
                _ = end.wait_for(|e| *e) => return,
                () = sleep(ASK) => {}
            }
        }
        let mut ticker = tokio::time::interval(ASK);
        ticker.set_missed_tick_behavior(MissedTickBehavior::Delay);
        loop {
            let allowed = (self.allowed)();
            let asked = async {
                ticker.tick().await;
                self.place.tidy().await;
                let offer = self.offer(&allowed).await;
                let going: Vec<String> = self.going.lock().iter().cloned().collect();
                let query = match &offer {
                    Ok(offer) => offer.query(&going),
                    Err(_) => nothing().query(&going),
                };
                (offer, self.service.ask(&query).await)
            };
            let (offer, answer) = tokio::select! {
                biased;
                _ = end.wait_for(|e| *e) => break,
                asked = asked => asked,
                // The service hears it at once. An order that was on its way comes again with the next answer.
                () = self.changes(&allowed) => {
                    ticker.reset_immediately();
                    self.owner_wants_it_back();
                    continue;
                }
            };
            self.owner_wants_it_back();
            self.gather();
            let heard = answer.is_ok();
            match answer {
                Ok(answer) => self.take(answer, offer.as_ref().ok()),
                Err(e) => tracing::warn!(error = %e, "no answer about programs, trying again"),
            }
            let silent = self.answered.is_none_or(|at| at.elapsed() > SILENCE);
            let running = self.runs.len();
            let mut here: Vec<_> = self.here.values().copied().collect();
            here.sort_by_key(|(_, since)| *since);
            tell(Now {
                at_rest: running == 0 && heard && offer.is_err(),
                state: match (running, offer) {
                    (0, Ok(_)) if silent => {
                        "not now: ioGrid gives no answer at the moment. This computer asks again by itself"
                            .into()
                    }
                    (0, Ok(_)) => "ready".into(),
                    (0, Err(why)) => format!("not now: {why}"),
                    (1, _) => "1 program runs".into(),
                    (n, _) => format!("{n} programs run"),
                },
                running,
                here,
            });
        }
        for stop in self.runs.values() {
            stop.why.send_replace(Some(Why::Shutdown));
        }
        let all = async { while self.tasks.join_next().await.is_some() {} };
        if timeout(SHUTDOWN, all).await.is_err() {
            tracing::error!("programs are not cleaned away yet; the next start does it");
        }
    }

    async fn clear(&self) -> Result<(), Trouble> {
        for run in self.place.leftovers().await? {
            tracing::info!(%run, "cleaning away what is left of an earlier program");
            self.place.clean(&run).await?;
        }
        Ok(())
    }

    /// Returns when the owner allows something else, or the line comes or goes.
    async fn changes(&self, before: &Allowed) {
        let up = *self.line.borrow();
        while (self.allowed)() == *before && *self.line.borrow() == up {
            sleep(LOOK).await;
        }
    }

    /// What this computer can take now, or why nothing.
    async fn offer(&self, allowed: &Allowed) -> Result<Offer, String> {
        if let Some(why) = &allowed.nothing_new {
            return Err(why.clone());
        }
        let mut offer = self.place.offer().await?;
        offer.internet &= allowed.internet;
        offer.only_ends |= allowed.nothing_that_stays;
        if !*self.line.borrow() {
            return Err(
                "ioGrid has no line for requests at the moment. It opens it again by itself".into(),
            );
        }
        Ok(offer)
    }

    fn owner_wants_it_back(&self) {
        let now = (self.allowed)();
        for stop in self.runs.values() {
            if now.nothing_at_all
                || stop.ours && now.nothing_of_ours
                || stop.stays && now.nothing_that_stays
            {
                stop.ask(Why::Owner);
            }
        }
    }

    /// Takes the runs that are over from the list.
    fn gather(&mut self) {
        while let Some(done) = self.tasks.try_join_next_with_id() {
            let (id, end) = match done {
                Ok((id, end)) => (id, Some(end)),
                Err(e) => {
                    tracing::error!(error = %e, "a fault of this program");
                    (e.id(), None)
                }
            };
            if let Some(attempt) = self.attempts.remove(&id) {
                self.runs.remove(&attempt);
                self.here.remove(&attempt);
                self.going.lock().remove(&attempt);
                self.ends.extend(end.map(|e| (attempt, e)));
            }
        }
    }

    fn take(&mut self, answer: Answer, offer: Option<&Offer>) {
        let first = self.answered.replace(Instant::now()).is_none();
        let told: HashSet<String> = answer.orders.iter().map(|o| o.attempt.clone()).collect();
        if let Some(active) = answer.active {
            for (attempt, stop) in &self.runs {
                if !active.contains(attempt) {
                    stop.ask(Why::Service);
                }
            }
            if self.ends.len() > ENDS_KEPT {
                self.ends.retain(|attempt, _| active.contains(attempt));
            }
            let unknown = |a: &&String| !self.runs.contains_key(*a) && !told.contains(*a);
            let unknown: Vec<String> = active.iter().filter(unknown).cloned().collect();
            for attempt in unknown {
                if let Some(end) = self.ends.get(&attempt).cloned() {
                    // The service has not kept the report.
                    self.only_report(attempt, end);
                } else if first {
                    // It ran when this program was killed, and nobody else can tell it.
                    tracing::warn!(%attempt, "this program was interrupted");
                    let body = end_of(End::Failed(Failure::Owner), false);
                    let at = self.began;
                    self.only_report(attempt, Over { body, at });
                }
            }
        }
        for Told { attempt, order } in answer.orders {
            if self.runs.contains_key(&attempt) {
                continue;
            }
            if let Some(end) = self.ends.get(&attempt).cloned() {
                self.only_report(attempt, end);
                continue;
            }
            let fits = |o: &Order| offer.is_some_and(|offer| fits(o, offer));
            let Some(order) = order.filter(fits) else {
                tracing::error!(%attempt, "gave a program back that this computer cannot take");
                let end = Over::now(end_of(End::Failed(Failure::Owner), true));
                self.only_report(attempt, end);
                continue;
            };
            // Our service orders a run once, and nothing here can see that it always will. A place knows a program by its
            // run, so cleaning after a second one would end the first: it waits. The service names an order with each
            // answer until it hears of it.
            let same = |stop: &Stop| stop.run.as_ref() == Some(&order.run_id);
            if self.runs.values().any(same) {
                tracing::info!(%attempt, run = %order.run_id, "a program waits until the one before it has ended");
                continue;
            }
            tracing::info!(%attempt, run = %order.run_id, "took a program");
            let kind = order.own_ai().map_or("a program", |_| "an AI model");
            self.here.insert(attempt.clone(), (kind, SystemTime::now()));
            let (why, stopped) = watch::channel(None);
            let ours = order.own_ai().is_some();
            let stays = !ours && order.ends_after().is_none();
            let stop = Stop {
                run: Some(order.run_id.clone()),
                ours,
                stays,
                why,
            };
            let run = Run {
                place: Arc::clone(&self.place),
                service: self.service.clone(),
                attempt: attempt.clone(),
                order,
                ready: Arc::clone(&self.ready),
                going: Arc::clone(&self.going),
                stopped,
            };
            self.going.lock().insert(attempt.clone());
            self.begin(attempt, stop, run.whole());
        }
    }

    fn only_report(&mut self, attempt: String, end: Over) {
        let (why, _) = watch::channel(None);
        let (service, name) = (self.service.clone(), attempt.clone());
        let stop = Stop {
            run: None,
            ours: false,
            stays: false,
            why,
        };
        self.begin(attempt, stop, async move {
            report_the_end(&service, &name, &end).await;
            end
        });
    }

    fn begin(
        &mut self,
        attempt: String,
        stop: Stop,
        task: impl std::future::Future<Output = Over> + Send + 'static,
    ) {
        self.runs.insert(attempt.clone(), stop);
        self.attempts.insert(self.tasks.spawn(task).id(), attempt);
    }
}

/// The question of a computer that takes nothing. The service still hears that it is there, and says which of
/// its programs are to end.
fn nothing() -> Offer {
    Offer {
        processor: crate::Processor::of_this_computer().unwrap_or(crate::Processor::Amd64),
        cpus: 0,
        memory_mib: 0,
        card_memory_mib: 0,
        disk_mib: 0,
        internet: false,
        ai: Vec::new(),
        only_ends: false,
    }
}

/// The longest program where something else waits for the end of all of them, a build above all. The service keeps
/// to the same (docs/contracts/programs-v1.md, 4).
const ENDS_SOON: Duration = Duration::from_secs(3600);

fn fits(order: &Order, offer: &Offer) -> bool {
    if let Some(model) = order.own_ai() {
        return offer.ai.iter().any(|m| m == model);
    }
    order.processor == offer.processor
        && (1..=offer.cpus).contains(&order.cpus)
        && (1..=offer.memory_mib).contains(&order.memory_mib)
        && order.card_memory_mib <= offer.card_memory_mib
        && (offer.internet || !order.internet)
        && (!offer.only_ends || order.ends_after().is_some_and(|end| end <= ENDS_SOON))
}

/// The last report. `back`: the fault is here, and nothing of it was ready yet.
fn end_of(end: End, back: bool) -> Value {
    let mut body = Report::End(end).body();
    if back {
        body["retry"] = json!(true);
    }
    body
}

async fn report_the_end(service: &Service, attempt: &str, end: &Over) {
    tracing::info!(%attempt, body = %end.body, "a program is over");
    let until = Instant::now() + REPORT;
    while let Said::Later(pause) = service.report(attempt, &end.report()).await {
        if Instant::now() + pause > until {
            return;
        }
        sleep(pause).await;
    }
}

/// One program, from the order to the end.
struct Run<P> {
    place: Arc<P>,
    service: Service,
    attempt: String,
    order: Order,
    ready: Ready,
    going: Going,
    stopped: watch::Receiver<Option<Why>>,
}

impl<P: Place> Run<P> {
    async fn whole(mut self) -> Over {
        let (body, began) = self.work().await;
        let end = Over::now(body);
        self.going.lock().remove(&self.attempt);
        let id = &self.order.run_id;
        self.ready.lock().remove(id);
        if let Some(log) = began {
            // The service takes no line of a run that is over.
            let _ = timeout(LAST_LINES, self.last_lines(log)).await;
        }
        // The next one need not wait until the service has heard it.
        tokio::join!(
            report_the_end(&self.service, &self.attempt, &end),
            self.clean()
        );
        end
    }

    async fn clean(&self) {
        let mut pause = Duration::from_secs(1);
        while let Err(e) = self.place.clean(&self.order.run_id).await {
            tracing::error!(run = %self.order.run_id, error = %e, "a program is not cleaned away yet");
            sleep(pause).await;
            pause = (pause * 2).min(Duration::from_secs(300));
        }
    }

    /// Says how far it is, again and again until the service has it. `false`: it does not want the run.
    async fn say(&self, stage: Stage) -> bool {
        let body = Report::Stage(stage).body();
        loop {
            match self.service.report(&self.attempt, &body).await {
                Said::Taken => return true,
                Said::Over => return false,
                Said::Later(pause) => sleep(pause).await,
            }
        }
    }

    /// Its last report, and the log if it has begun.
    async fn work(&mut self) -> (Value, Option<Written>) {
        let mut stopped = self.stopped.clone();
        let why = async move {
            let why = stopped.wait_for(Option::is_some).await;
            why.ok().and_then(|w| *w).unwrap_or(Why::Shutdown)
        };
        tokio::pin!(why);
        let begin = async {
            let fetching = self.place.prepare(&self.order);
            tokio::pin!(fetching);
            let heard = self.say(Stage::Fetching);
            tokio::pin!(heard);
            let mut wanted = None;
            loop {
                tokio::select! {
                    done = &mut fetching => break done?,
                    said = &mut heard, if wanted.is_none() => {
                        wanted = Some(said);
                        if !said {
                            break;
                        }
                    }
                }
            }
            if wanted.is_none() {
                // So that no report overtakes the one before it. A service that is away holds nothing up.
                wanted = timeout(Duration::from_secs(20), heard).await.ok();
            }
            if wanted == Some(false) {
                return Ok(false);
            }
            self.place.start(&self.order).await?;
            Ok::<_, Trouble>(true)
        };
        let begun = tokio::select! {
            biased;
            why = &mut why => {
                let end = if why == Why::Service { End::Stopped } else { End::Failed(Failure::Owner) };
                return (end_of(end, why != Why::Service), None);
            }
            begun = begin => begun,
        };
        match begun {
            Ok(true) => {}
            Ok(false) => return (end_of(End::Stopped, false), None),
            Err(why) => return (fault(&why, &self.order, false), None),
        }

        let mut written = Written::default();
        let mut was_ready = false;
        let end = {
            let run = self.while_it_runs(&mut was_ready);
            let log = self.pass_on(&mut written);
            tokio::select! {
                biased;
                why = &mut why => Err(why),
                end = run => Ok(end),
                () = log => Err(Why::Service),
            }
        };
        let end = match end {
            Ok(Ok(end)) => end_of(end, false),
            Ok(Err(why)) => fault(&why, &self.order, was_ready),
            Err(why) => {
                self.ready.lock().remove(&self.order.run_id);
                let grace = if why == Why::Owner {
                    GRACE_OF_THE_OWNER
                } else {
                    GRACE
                };
                self.stop(grace).await;
                match why {
                    Why::Service => end_of(End::Stopped, false),
                    _ => end_of(End::Failed(Failure::Owner), !was_ready),
                }
            }
        };
        (end, Some(written))
    }

    /// Until it is over by itself, by its time, or because it does not become ready.
    async fn while_it_runs(&self, was_ready: &mut bool) -> Result<End, Trouble> {
        let id = &self.order.run_id;
        let place = self.place.as_ref();
        let ended = place.ended(id);
        tokio::pin!(ended);
        let ready = async {
            self.say(Stage::Starting).await;
            loop {
                match is_ready(place, &self.order).await {
                    Ok(true) => return,
                    // It has ended, and that says how.
                    Err(_) => std::future::pending().await,
                    Ok(false) => sleep(Duration::from_millis(500)).await,
                }
            }
        };
        let is_ready = tokio::select! {
            biased;
            () = ready => true,
            exit = &mut ended => return exit.map(exited),
            () = sleep(READY) => false,
        };
        if !is_ready {
            self.stop(GRACE).await;
            return Ok(End::Failed(Failure::Ready));
        }
        *was_ready = true;
        if self.order.port > 0 {
            self.ready.lock().insert(id.clone(), self.order.port);
        }
        tracing::info!(run = %id, "a program is ready");
        let time = async {
            match self.order.ends_after() {
                Some(time) => sleep(time).await,
                None => std::future::pending().await,
            }
        };
        let said = self.say(Stage::Ready);
        tokio::pin!(said);
        let mut says = true;
        let end = async {
            tokio::select! {
                biased;
                exit = &mut ended => exit.map(exited),
                () = time => {
                    self.ready.lock().remove(id);
                    self.stop(GRACE).await;
                    Ok(End::Failed(Failure::Time))
                }
            }
        };
        tokio::pin!(end);
        let end = loop {
            tokio::select! {
                biased;
                end = &mut end => break end,
                _ = &mut said, if says => says = false,
            }
        };
        if says {
            // It is charged from ready on, also when it was over a moment later.
            let _ = timeout(Duration::from_secs(5), said).await;
        }
        end
    }

    async fn stop(&self, grace: Duration) {
        if let Err(e) = self.place.stop(&self.order.run_id, grace).await {
            tracing::warn!(run = %self.order.run_id, error = %e, "a program was not asked to end");
        }
    }

    /// Passes the log on. Returns only when the service does not want the run any more.
    async fn pass_on(&self, written: &mut Written) {
        loop {
            sleep(LOG).await;
            // A place that cannot tell it now may do so in a moment, and the end is told elsewhere.
            if let Ok(part) = self.place.log(&self.order.run_id, written.from).await {
                written.add(&part.bytes, part.next);
            }
            loop {
                let (text, used) = written.part(false);
                if text.is_empty() {
                    break;
                }
                let said = self.service.log(&self.attempt, written.before, &text);
                match said.await {
                    Said::Taken => written.forget(&text, used),
                    Said::Over => return,
                    Said::Later(pause) => {
                        sleep(pause).await;
                        break;
                    }
                }
            }
        }
    }

    async fn last_lines(&self, mut written: Written) {
        if let Ok(part) = self.place.log(&self.order.run_id, written.from).await {
            written.add(&part.bytes, part.next);
        }
        loop {
            let (text, used) = written.part(true);
            if text.is_empty() {
                return;
            }
            let said = self.service.log(&self.attempt, written.before, &text);
            match said.await {
                Said::Taken => written.forget(&text, used),
                Said::Over => return,
                Said::Later(pause) => sleep(pause).await,
            }
        }
    }
}

fn exited(exit: Exit) -> End {
    if exit.memory {
        End::Failed(Failure::Memory)
    } else {
        End::Exited(exit.code)
    }
}

/// What the log of this computer says of it: its owner reads that. What is wrong with an image or a command is
/// the matter of the customer, and can have a part of the command in it. An image is not named either.
fn for_the_log(why: &Trouble, order: &Order) -> String {
    match why {
        Trouble::Image(_) => "its image".into(),
        Trouble::Start(_) => "its command".into(),
        Trouble::Here(_) | Trouble::Gone => without_its_name(&why.to_string(), &order.image),
    }
}

/// These words without the name of the image, also where it stands without its digest.
pub(crate) fn without_its_name(words: &str, image: &str) -> String {
    let name = image.split('@').next().unwrap_or(image);
    let words = words.replace(image, "its image");
    words.replace(name, "its image")
}

/// The report about something that could not be done.
fn fault(why: &Trouble, order: &Order, was_ready: bool) -> Value {
    let error = for_the_log(why, order);
    tracing::warn!(run = %order.run_id, error, "a program could not go on");
    match why {
        Trouble::Image(_) => end_of(End::Failed(Failure::Image), false),
        Trouble::Start(_) => end_of(End::Failed(Failure::Start), false),
        Trouble::Here(_) | Trouble::Gone => end_of(End::Failed(Failure::Owner), !was_ready),
    }
}

/// What a program has written and the service has not yet.
#[derive(Default)]
struct Written {
    /// Where the place goes on.
    from: u64,
    /// So much text of the run was before what waits.
    before: u64,
    waiting: Vec<u8>,
}

impl Written {
    fn add(&mut self, bytes: &[u8], next: u64) {
        self.from = next;
        self.waiting.extend_from_slice(bytes);
        // A service that is away for long does not fill the memory of the owner.
        let much = self.waiting.len().saturating_sub(4 << 20);
        self.waiting.drain(..much);
        self.before += much as u64;
    }

    /// The next text, and how many bytes it was. A letter of which only the beginning is there waits for the
    /// rest, but not at `the_end`.
    fn part(&self, the_end: bool) -> (String, usize) {
        let mut used = self.waiting.len().min(BYTES);
        if !the_end || used < self.waiting.len() {
            used -= begun_letter(&self.waiting[..used]);
        }
        let text = String::from_utf8_lossy(&self.waiting[..used]).into_owned();
        (text, used)
    }

    /// The service has this part.
    fn forget(&mut self, text: &str, used: usize) {
        self.before += text.len() as u64;
        self.waiting.drain(..used);
    }
}

/// How many bytes at the end are the beginning of one letter.
fn begun_letter(bytes: &[u8]) -> usize {
    let begins = |n: &usize| {
        let end = std::str::from_utf8(&bytes[bytes.len() - n..]);
        end.is_err_and(|e| e.valid_up_to() == 0 && e.error_len().is_none())
    };
    (1..=bytes.len().min(3)).find(begins).unwrap_or(0)
}

#[cfg(test)]
mod tests;
