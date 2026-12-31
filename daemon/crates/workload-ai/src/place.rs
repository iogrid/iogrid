//! The place "native": our own programs for AI on a Mac, as one more [`Place`] beside the virtual machines.
//!
//! It takes an order only when its image is the name of a model of the list ([`crate::list::of_image`]) and
//! everything else in it is as it has to be: no arguments, no settings, no internet. Several models may stay in
//! memory, as many as fit, and one that hears or speaks twice, for two customers who speak at the same time; the
//! calls to all of them go one after the other over the whole Mac. While a build, a phone or a customer's own
//! program has the Mac nothing begins here, and when one comes the call that is worked on gets its end, then all of
//! this leaves, and the copies go on elsewhere or wait in the queue of the service.

use std::any::Any;
use std::collections::{BTreeMap, HashMap};
use std::io;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU32, Ordering::Relaxed};
use std::sync::{Arc, Weak};
use std::time::Duration;

use async_trait::async_trait;
use iogrid_workload_program::{Exit, Log, Offer, Order, Place, Processor, RunId, Stream, Trouble};
use parking_lot::Mutex;
use tokio::sync::watch;
use tokio::time::Instant;

use crate::brake::{Brake, GaveUp};
use crate::files::{remove, Files};
use crate::front::{Front, Together};
use crate::keeper::Kept;
use crate::list::{self, How, Kind, Model, MODELS, PORT, READY, SOCKET};
use crate::marks::Marks;

/// Whatever else may have this Mac, and comes first: builds, phones and customers' own programs.
pub trait Mac: Send + Sync + 'static {
    /// Takes the whole Mac, or `None` while something else has it.
    fn enter(&self) -> Option<Arc<dyn Stay>>;
    /// Whether [`Mac::enter`] would give it now.
    fn is_free(&self) -> bool;
}

/// This Mac is ours as long as this value is there.
#[async_trait]
pub trait Stay: Send + Sync + 'static {
    /// Returns when something that comes first waits for it.
    async fn leaves(&self);
}

/// A Mac that nothing else uses.
#[derive(Debug, Clone, Copy)]
pub struct Alone;

#[async_trait]
impl Stay for Alone {
    async fn leaves(&self) {
        std::future::pending().await
    }
}

impl Mac for Alone {
    fn enter(&self) -> Option<Arc<dyn Stay>> {
        Some(Arc::new(Self))
    }
    fn is_free(&self) -> bool {
        true
    }
}

/// Starts the programs.
pub trait Host: Send + Sync + 'static {
    /// Whether the programs and all files of the model are on this Mac, and it has shown that they work.
    fn has(&self, model: &Model) -> bool;
    /// How this Mac runs it, by its own measurement.
    fn how(&self, model: &Model) -> How;
    /// Says on the disk that the model is at work now, until the value is dropped. An error: it must not.
    fn risk(&self, model: &Model, run: &str) -> Result<Risk, String>;
    /// Starts the program of a model in a new folder `scratch`, where its socket will be. `words` gets what it
    /// says.
    fn begin(
        &self,
        model: &'static Model,
        how: How,
        run: &str,
        words: Words,
    ) -> Result<Box<dyn Program>, String>;
    /// The folder of a run.
    fn scratch(&self, run: &str) -> PathBuf;
}

/// A program is at work on the graphics chip as long as this is there: see [`crate::marks`].
pub type Risk = Box<dyn Any + Send + Sync>;

/// Takes what a program says, line by line.
pub type Words = Box<dyn Fn(&str) + Send + Sync>;

/// One that runs. It ends when this is dropped.
#[async_trait]
pub trait Program: Send + 'static {
    /// Asks it to end.
    fn end(&mut self);
    /// Returns when it is over.
    async fn ended(&mut self) -> Exit;
}

/// The real one: each program in the sandbox, with a keeper of its own.
#[derive(Debug)]
pub struct Keepers {
    /// This program, which is started again as `ai-host`.
    pub iogridd: PathBuf,
    /// The files on this Mac.
    pub files: Files,
    /// The models that this Mac has measured, and how it runs them best: only they are offered.
    pub measured: Mutex<BTreeMap<&'static str, How>>,
    /// Which of them this Mac went down with.
    pub marks: Marks,
}

impl Host for Keepers {
    fn has(&self, model: &Model) -> bool {
        let how = self.measured.lock().get(model.name).copied();
        how.is_some_and(|how| {
            !self.marks.went_down(model.name)
                && self.files.has_pack()
                && (model.files.is_empty() || self.files.has(model, how.neural))
        })
    }

    fn how(&self, model: &Model) -> How {
        let measured = self.measured.lock().get(model.name).copied();
        measured.unwrap_or_default()
    }

    fn risk(&self, model: &Model, run: &str) -> Result<Risk, String> {
        let mark = self.marks.begin(model.name, run)?;
        Ok(Box::new(mark))
    }

    fn begin(
        &self,
        model: &'static Model,
        how: How,
        run: &str,
        words: Words,
    ) -> Result<Box<dyn Program>, String> {
        let kept = Kept::start(&self.iogridd, &self.files, model, how, run, words)?;
        Ok(Box::new(kept))
    }

    fn scratch(&self, run: &str) -> PathBuf {
        self.files.scratch(run)
    }
}

#[async_trait]
impl Program for Kept {
    fn end(&mut self) {
        Kept::end(self);
    }
    async fn ended(&mut self) -> Exit {
        Kept::ended(self).await
    }
}

/// A program that ends when this is dropped, and what is given back only when it has ended.
pub(crate) struct Held(Option<(Box<dyn Program>, Box<dyn Any + Send + Sync>)>);

impl Held {
    pub(crate) fn new(program: Box<dyn Program>, after: impl Any + Send + Sync) -> Self {
        Self(Some((program, Box::new(after))))
    }

    pub(crate) fn program(&mut self) -> &mut dyn Program {
        // It goes only with `drop`.
        &mut *self.0.as_mut().expect("a program until the end").0
    }

    /// Its program has ended: what is given back after it goes now, and not some moments later.
    pub(crate) fn over(mut self) {
        self.0.take();
    }
}

impl Drop for Held {
    fn drop(&mut self) {
        let runtime = tokio::runtime::Handle::try_current();
        if let (Some((mut program, after)), Ok(runtime)) = (self.0.take(), runtime) {
            runtime.spawn(async move {
                program.end();
                program.ended().await;
                drop(after);
            });
        }
    }
}

/// What the call that is worked on has for its end when a build waits. Most take some seconds.
const GRACE: Duration = Duration::from_secs(60);
/// A program that is not ready after so long does not get ready here. Without this the service would stop it a
/// minute later, and nobody would know that it was a fault.
const LOADS_FOR_EVER: Duration = Duration::from_secs(9 * 60);
/// So much of what a program says is kept.
const LOG: usize = 64 << 10;

/// So many programs with one model may be here, each for a customer of its own. Two who speak at the same time, each
/// in the pauses of the other, would otherwise wait for a fresh program again and again ([`crate::gate`]). A chat
/// model is too large for a second one. How many there are says who orders them, and never this Mac.
fn at_most(kind: Kind) -> usize {
    match kind {
        Kind::Transcription | Kind::Speech => 2,
        Kind::Chat => 1,
    }
}

const TAKEN: &str = "a build, a phone or a customer's program has this Mac";
const GIVES_WAY: &str = "a build or a phone needs this Mac";

/// The place.
pub struct AiPlace {
    pub(crate) host: Arc<dyn Host>,
    mac: Arc<dyn Mac>,
    /// Memory for models, in MiB.
    room_mib: AtomicU32,
    pub(crate) together: Arc<Together>,
    pub(crate) brake: Arc<Brake>,
    runs: Mutex<HashMap<RunId, Arc<Run>>>,
    /// The models that are measured now, each with a program that no order knows of. Something joins it only while
    /// `runs` is locked.
    measures: Arc<Mutex<Vec<&'static Model>>>,
    stay: Shared,
}

/// A measurement counts among the programs as long as this is there.
pub(crate) struct Counted {
    model: &'static Model,
    all: Arc<Mutex<Vec<&'static Model>>>,
}

impl Drop for Counted {
    fn drop(&mut self) {
        let mut all = self.all.lock();
        if let Some(at) = all.iter().position(|m| m.name == self.model.name) {
            all.swap_remove(at);
        }
    }
}

/// The stay of everything that runs here. `None` once it leaves: then nothing new joins it.
type Shared = Arc<Mutex<Option<Weak<dyn Stay>>>>;

struct Run {
    id: RunId,
    model: &'static Model,
    how: How,
    front: Arc<Front>,
    /// From [`Place::prepare`] to [`Place::start`]; then [`attend`] has it.
    stay: Mutex<Option<Arc<dyn Stay>>>,
    begun: watch::Sender<bool>,
    /// It has to end, and has so long for the call that is worked on.
    stop: watch::Sender<Option<Duration>>,
    log: Arc<Mutex<Tail>>,
    /// `Some` when it is over. An error says what was wrong here.
    over: watch::Sender<Option<Result<Exit, String>>>,
}

impl Run {
    /// Starts its program, the first one or a fresh one. The mark stands while it loads.
    fn begin(&self, host: &dyn Host) -> Result<(Risk, Box<dyn Program>), String> {
        let id = self.id.as_str();
        new_folder(&host.scratch(id))
            .map_err(|e| format!("the folder of a program cannot be made: {e}"))?;
        let log = Arc::clone(&self.log);
        let words = Box::new(move |line: &str| log.lock().push(line));
        let risk = host.risk(self.model, id)?;
        Ok((risk, host.begin(self.model, self.how, id, words)?))
    }
}

impl AiPlace {
    /// `room_mib` is the memory that models may take here, see [`room_mib`].
    pub fn new(host: Arc<dyn Host>, mac: Arc<dyn Mac>, room_mib: u32) -> Self {
        Self {
            host,
            mac,
            room_mib: room_mib.into(),
            together: Arc::default(),
            brake: Arc::default(),
            runs: Mutex::default(),
            measures: Arc::default(),
            stay: Arc::default(),
        }
    }

    /// So much memory may models take from now on. What runs stays.
    pub fn set_room(&self, room_mib: u32) {
        self.room_mib.store(room_mib, Relaxed);
    }

    /// Why a model that breaks here again and again gets no customers, and when it may be measured again. `None`:
    /// it is no such model.
    pub fn gave_up(&self, model: &Model) -> Option<GaveUp> {
        self.brake.gave_up(model.name)
    }

    /// Returns when one of the programs has ended by a fault since the last call.
    pub async fn one_broke(&self) {
        self.brake.one_broke().await;
    }

    /// Whether nothing else works on this Mac: no build, no phone, no making of an image.
    pub fn is_quiet(&self) -> bool {
        self.mac.is_free() || self.shared().is_some()
    }

    /// The models that it could begin with now. A poll names them, and gets no other.
    pub fn could_take(&self) -> Vec<&'static str> {
        if !self.is_quiet() {
            return Vec::new();
        }
        let runs = self.runs.lock();
        let here = |m: &&Model| self.why_not(m, &runs).is_none();
        MODELS.iter().filter(here).map(|m| m.name).collect()
    }

    /// Why one more program with this model would be too much beside those that are here: the runs, and what is
    /// measured now.
    fn too_much(&self, model: &Model, runs: &HashMap<RunId, Arc<Run>>) -> Option<String> {
        let measures = self.measures.lock();
        let here = || {
            runs.values()
                .map(|r| r.model)
                .chain(measures.iter().copied())
        };
        if here().filter(|m| m.name == model.name).count() >= at_most(model.kind) {
            return Some(format!("{} runs here already", model.name));
        }
        let taken: u32 = here().map(|m| m.memory_mib).sum();
        let too_large = taken + model.memory_mib > self.room_mib.load(Relaxed);
        too_large.then(|| format!("there is no memory left for {}", model.name))
    }

    /// A place among the programs for a measurement. `None`: there is none now.
    pub(crate) fn counted(&self, model: &'static Model) -> Option<Counted> {
        let runs = self.runs.lock();
        if self.too_much(model, &runs).is_some() {
            return None;
        }
        self.measures.lock().push(model);
        let all = Arc::clone(&self.measures);
        Some(Counted { model, all })
    }

    fn why_not(&self, model: &Model, runs: &HashMap<RunId, Arc<Run>>) -> Option<String> {
        if let Some(why) = self.too_much(model, runs) {
            return Some(why);
        }
        if self.brake.holds(model.name) {
            return Some(format!("{} has just broken here, and rests", model.name));
        }
        (!self.host.has(model)).then(|| format!("the files of {} are not here yet", model.name))
    }

    /// The stay of what runs here already.
    fn shared(&self) -> Option<Arc<dyn Stay>> {
        self.stay.lock().as_ref()?.upgrade()
    }

    /// This Mac for one more.
    pub(crate) fn enter(&self) -> Option<Arc<dyn Stay>> {
        if let Some(stay) = self.shared() {
            return Some(stay);
        }
        let stay = self.mac.enter()?;
        *self.stay.lock() = Some(Arc::downgrade(&stay));
        Some(stay)
    }

    fn run(&self, run: &RunId) -> Result<Arc<Run>, Trouble> {
        self.runs.lock().get(run).cloned().ok_or(Trouble::Gone)
    }
}

/// What stays for the owner of a Mac and for macOS, in MiB.
pub(crate) const FOR_THE_OWNER: u64 = 4096;

/// Memory for models on a Mac: what its graphics chip may use, and never so much that less than 4 GB stay for
/// its owner. 0 `graphics_mib` is "not known".
pub fn room_mib(memory_mib: u64, graphics_mib: u64) -> u32 {
    let graphics = if graphics_mib == 0 {
        memory_mib / 2
    } else {
        graphics_mib
    };
    let room = memory_mib.saturating_sub(FOR_THE_OWNER).min(graphics);
    u32::try_from(room).unwrap_or(u32::MAX)
}

/// The model of an order. An order for a model can say nothing but its name.
fn checked(order: &Order) -> Result<&'static Model, String> {
    let model = list::of_image(&order.image)
        .ok_or("this Mac starts no program natively but those of ioGrid's own list")?;
    for (wrong, why) in [
        (order.processor != Processor::Arm64, "it is for arm64"),
        (!order.arguments.0.is_empty(), "it takes no arguments"),
        (!order.settings.0.is_empty(), "it takes no settings"),
        (order.internet, "it gets no internet"),
        (order.port != PORT, "its port is 8080"),
        (order.ready != READY, "its path for ready is /health"),
    ] {
        if wrong {
            return Err(format!("{} is ioGrid's own program: {why}", model.name));
        }
    }
    Ok(model)
}

#[async_trait]
impl Place for AiPlace {
    fn name(&self) -> &'static str {
        "native"
    }

    /// Nothing for customers' own programs.
    async fn offer(&self) -> Result<Offer, String> {
        let ai: Vec<String> = self.could_take().iter().map(|m| (*m).into()).collect();
        if ai.is_empty() {
            return Err(TAKEN.into());
        }
        Ok(Offer {
            processor: Processor::Arm64,
            cpus: 0,
            memory_mib: 0,
            card_memory_mib: 0,
            disk_mib: 0,
            internet: false,
            ai,
            only_ends: false,
        })
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        let model = checked(order).map_err(Trouble::Start)?;
        let id = &order.run_id;
        let stay = self.enter().ok_or_else(|| Trouble::Here(TAKEN.into()))?;
        let mut runs = self.runs.lock();
        // The program of the first one would go on without its place in the list: no pause would reach it, and nobody
        // would count it.
        if runs.contains_key(id) {
            return Err(Trouble::Here("this run is here already".into()));
        }
        if let Some(why) = self.why_not(model, &runs) {
            return Err(Trouble::Here(why));
        }
        let scratch = self.host.scratch(id.as_str());
        let how = self.host.how(model);
        let (host, name) = (Arc::clone(&self.host), id.clone());
        let risk = move || match host.risk(model, name.as_str()) {
            Ok(risk) => Some(risk),
            Err(why) => {
                // The disk is full, for instance. The customer waits for an answer, and not for this.
                tracing::warn!(%why, "a call goes on without a mark");
                None
            }
        };
        let together = Arc::clone(&self.together);
        let front = Front::new(scratch.join(SOCKET), model, how, together, Arc::new(risk));
        let run = Run {
            id: id.clone(),
            model,
            how,
            front: Arc::new(front),
            stay: Mutex::new(Some(stay)),
            begun: watch::Sender::new(false),
            stop: watch::Sender::new(None),
            log: Arc::default(),
            over: watch::Sender::new(None),
        };
        runs.insert(id.clone(), Arc::new(run));
        Ok(())
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        let run = self.run(&order.run_id)?;
        let begun = run.begin(&*self.host).map_err(|why| {
            self.brake.broke(run.model.name, Duration::ZERO, &why);
            Trouble::Here(why)
        })?;
        run.begun.send_replace(true);
        let (stay, brake) = (Arc::clone(&self.stay), Arc::clone(&self.brake));
        tokio::spawn(attend(run, Arc::clone(&self.host), begun, stay, brake));
        Ok(())
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let run = self.run(run)?;
        if port != PORT || !*run.begun.borrow() || run.over.borrow().is_some() {
            return Err(Trouble::Gone);
        }
        Ok(Box::new(run.front.open()))
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        ended(&*self.run(run)?).await
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        let run = self.run(run)?;
        let log = run.log.lock().from(from);
        Ok(log)
    }

    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble> {
        let Ok(run) = self.run(run) else {
            return Ok(());
        };
        run.stop.send_modify(|s| {
            s.get_or_insert(grace);
        });
        if *run.begun.borrow() {
            let _ = ended(&run).await;
        }
        Ok(())
    }

    async fn clean(&self, id: &RunId) -> Result<(), Trouble> {
        if let Ok(run) = self.run(id) {
            run.stop.send_replace(Some(Duration::ZERO));
            if *run.begun.borrow() {
                let _ = ended(&run).await;
            }
            self.runs.lock().remove(id);
        }
        remove(&self.host.scratch(id.as_str()))
            .map_err(|e| Trouble::Here(format!("the folder of a program stays: {e}")))
    }

    /// The folders of an earlier start are deleted by [`Files::tidy`], and its programs have ended with it.
    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        Ok(self.runs.lock().keys().cloned().collect())
    }
}

async fn ended(run: &Run) -> Result<Exit, Trouble> {
    let mut over = run.over.subscribe();
    let over = over.wait_for(Option::is_some).await;
    let over = over.ok().and_then(|o| o.clone());
    over.ok_or(Trouble::Gone)?.map_err(Trouble::Here)
}

/// With a run until it is over, and with one program after the other of it.
async fn attend(
    run: Arc<Run>,
    host: Arc<dyn Host>,
    (risk, mut program): (Risk, Box<dyn Program>),
    shared: Shared,
    brake: Arc<Brake>,
) {
    let stay = run.stay.lock().take();
    let began = Instant::now();
    let broke = |why: &str| brake.broke(run.model.name, began.elapsed(), why);
    let mut risk = Some(risk);
    let mut stop = run.stop.subscribe();
    let (grace, why) = loop {
        let leaves = async {
            match &stay {
                Some(stay) => stay.leaves().await,
                None => std::future::pending().await,
            }
        };
        // Whether the program is still a good one when this is over.
        let works = async {
            let loaded = tokio::time::timeout(LOADS_FOR_EVER, run.front.loaded()).await;
            risk = None;
            if loaded.is_ok() {
                run.front.gate.serve().await;
            }
            loaded.is_ok()
        };
        tokio::select! {
        biased;
        exit = program.ended() => {
            // Our own program has a fault here. Another Mac may do better: nobody orders the copy again.
            let name = run.model.name;
            let last = run.log.lock().last_line();
            let why = if exit.memory {
                format!("{name} needed too much memory")
            } else if matches!(last.as_str(), "" | "ready") {
                format!("{name} has ended by itself with {}", exit.code)
            } else {
                format!("{name} has ended by itself with {}: {last}", exit.code)
            };
            broke(&why);
            drop(risk);
            finish(&run, stay, Err(why));
            return;
        }
        asked = stop.wait_for(Option::is_some) => {
            break (asked.ok().and_then(|s| *s).unwrap_or_default(), None);
        }
        () = leaves => {
            shared.lock().take();
            break (GRACE, Some(GIVES_WAY.to_string()));
        }
        () = run.front.broken() => {
            let why = format!("{} does not answer any more", run.model.name);
            broke(&why);
            break (Duration::ZERO, Some(why));
        }
        good = works => {
            if !good {
                let why = format!("{} was not ready after {} minutes", run.model.name, LOADS_FOR_EVER.as_secs() / 60);
                broke(&why);
                break (Duration::ZERO, Some(why));
            }
        }
        }
        // It belongs to a customer who has gone, or makes way for another one. All of it goes, with its memory.
        program.end();
        program.ended().await;
        match run.begin(&*host) {
            Ok(fresh) => {
                tracing::debug!(model = run.model.name, "a fresh program for AI begins");
                (risk, program) = (Some(fresh.0), fresh.1);
            }
            Err(why) => {
                broke(&why);
                finish(&run, stay, Err(why));
                return;
            }
        }
    };
    // The call that is worked on, unless the program ends before it.
    let _ = tokio::time::timeout(grace, async {
        tokio::select! {
            () = run.front.close() => {}
            _ = program.ended() => {}
        }
    })
    .await;
    program.end();
    let exit = program.ended().await;
    drop(risk);
    finish(&run, stay, why.map_or(Ok(exit), Err));
}

/// The Mac is free for others before anybody hears that the run is over.
fn finish(run: &Run, stay: Option<Arc<dyn Stay>>, over: Result<Exit, String>) {
    tracing::info!(model = run.model.name, ?over, "a program for AI is over");
    run.front.shut();
    drop(stay);
    run.over.send_replace(Some(over));
}

pub(crate) fn new_folder(folder: &Path) -> io::Result<()> {
    use std::os::unix::fs::DirBuilderExt;
    remove(folder)?;
    // Only for this account: whoever opens the sockets in it could ask the program.
    std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(folder)
}

/// The end of what a program has said.
#[derive(Debug, Default)]
struct Tail {
    kept: Vec<u8>,
    all: u64,
}

impl Tail {
    fn push(&mut self, line: &str) {
        // Each fresh program says that it is ready. How often that is belongs into no log.
        if line == self.last_line() {
            return;
        }
        self.kept.extend(line.as_bytes());
        self.kept.push(b'\n');
        self.all += line.len() as u64 + 1;
        let over = self.kept.len().saturating_sub(LOG);
        self.kept.drain(..over);
    }

    /// It is one of ours, and never one of a customer.
    fn last_line(&self) -> String {
        let all = String::from_utf8_lossy(&self.kept);
        all.lines()
            .last()
            .unwrap_or_default()
            .chars()
            .take(200)
            .collect()
    }

    fn from(&self, at: u64) -> Log {
        let gone = self.all - self.kept.len() as u64;
        let skip = usize::try_from(at.clamp(gone, self.all) - gone).unwrap_or(usize::MAX);
        Log {
            bytes: self.kept.iter().skip(skip).copied().collect(),
            next: self.all,
        }
    }
}

#[cfg(test)]
mod tests;
