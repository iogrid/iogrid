//! ioGrid's own programs for AI on this Mac (docs/adr/0019), and beside them the place for customers' programs.
//!
//! The owner has one switch for both, `programs` in the settings ([`crate::run_programs`]). When it is on, this
//! part fetches what the Mac has room for, measures each model once after an update of iogridd or of macOS, and
//! tells the service and the owner how it is. **Nothing is offered that this Mac has not measured itself**: a
//! program that the sandbox, the driver or the chip does not let work never gets a customer.

use std::collections::BTreeMap;
use std::io;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use iogrid_workload_ai::files::Files;
use iogrid_workload_ai::list::{find, How, Kind, Model};
use iogrid_workload_ai::look::{self, Chip};
use iogrid_workload_ai::marks::{Marks, WENT_DOWN};
use iogrid_workload_ai::measure::Measured;
use iogrid_workload_ai::owner;
use iogrid_workload_ai::place::{room_mib, AiPlace, Keepers, Mac, Stay};
use iogrid_workload_ios::{Programs, Whole, WholeMac};
use iogrid_workload_program::{worker::Allowed, Place};
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};

use crate::{kept, run_programs};

/// Before the next try when something else has this Mac, or its owner has paused it.
const SOON: Duration = Duration::from_secs(60);
/// Before the next try when something is missing: space on the disk, or our releases do not answer.
const LATER: Duration = Duration::from_secs(3600);
/// How often it asks which listeners it shall have, and how long it waits for the answer.
const ASKS: Duration = Duration::from_secs(300);
const ANSWER: Duration = Duration::from_secs(30);
/// How often it looks whether the owner still allows it.
const LOOK: Duration = Duration::from_secs(1);
/// Between the owner's no and the end of the files: what fetches or runs has gone by then.
const GONE: Duration = Duration::from_secs(5);
/// Of 100 words that were said, more wrong ones than this are no transcript but a fault of this Mac.
const TOO_MANY_WRONG: u32 = 20;
/// A Mac that cannot write down so much sound in the time of a call is too slow for a model.
const SHORTEST: Duration = Duration::from_secs(60);
/// Longer than this, in ms, nobody shall wait for a program that begins again, if there is another way.
const LOADS_LONG: u32 = 120_000;

/// All of this Mac, beside its builds and phones.
pub(crate) struct Beside(pub WholeMac);

struct Ours(Whole);

impl Mac for Beside {
    fn enter(&self) -> Option<Arc<dyn Stay>> {
        self.0.enter().map(|whole| Arc::new(Ours(whole)) as _)
    }
    fn is_free(&self) -> bool {
        self.0.is_free()
    }
}

#[async_trait]
impl Stay for Ours {
    async fn leaves(&self) {
        self.0.leaves().await;
    }
}

// ---- customers' programs beside them ----

/// The virtual machines of this Mac, for customers' programs (docs/adr/0027).
pub(crate) struct Machines {
    pub runner: Option<Arc<iogrid_workload_ios::Runner>>,
    /// Why there is no runner. While root gets the tools for one, this says so.
    pub why_none: Arc<Mutex<String>>,
    /// What every machine starts from.
    pub disk: crate::program_machine::Disk,
}

impl Machines {
    /// Whether customers' programs run here, or can.
    pub fn are_here(&self, config: &crate::DaemonConfig) -> bool {
        run_programs::of_others(config) && self.runner.as_ref().is_some_and(|r| r.has_machines())
    }

    /// The place for them. An error is for the owner.
    fn place(&self, config: &crate::DaemonConfig) -> Result<Arc<dyn Place>, String> {
        let Some(runner) = &self.runner else {
            return Err(self.why_none.lock().clone());
        };
        if !runner.has_machines() {
            return Err("builds run straight on this Mac (ios_runner = \"native\"), and nobody counts what they \
                 take"
                .into());
        }
        let machines = Arc::new(Programs::beside(runner, Box::new(self.disk.clone())));
        let images = Programs::images_in(&config.state_dir);
        let home = Arc::new(for_images(config));
        // Builds need as much, and the owner reads it before his yes.
        let free_gb = config.ios_min_free_gb;
        let place = iogrid_workload_program::mac::Mac::new(machines, images, home, free_gb)?;
        Ok(Arc::new(place))
    }
}

/// Keeps every registry out of this home. As on Linux it is a guard of its own, for what is fetched for a customer
/// needs no yes to the use of the line: that is about their traffic.
fn for_images(config: &crate::DaemonConfig) -> iogrid_routing::EgressGuard {
    let by_hand = config.vpn.public_ip.trim().parse().ok();
    let home = iogrid_routing::EgressGuard::new(&config.coordinator_url, by_hand);
    home.share(true);
    home
}

/// So the line about them begins.
pub(crate) const OF_OTHERS: &str = "programs of other people: ";
/// The one about our own models, and the ones about what is missing for them. [`crate::services`] reads them again.
pub(crate) const ON_THE_CHIP: &str = "AI models on the graphics chip: ";
pub(crate) const NOT_READY: &str = "AI models: ";
pub(crate) const NONE_YET: &str = "none is ready yet";
pub(crate) const UNWANTED: &str = "you have switched them off";

// ---- what the owner reads ----

/// Sentences for `iogridd status`, put together from what each part says.
pub(crate) struct Words {
    parts: Mutex<Parts>,
    tell: Box<dyn Fn(String) + Send + Sync>,
}

#[derive(Default)]
struct Parts {
    /// Of the programs that run.
    state: String,
    /// Of customers' programs. Empty: the owner has not said yes to those.
    others: String,
    /// The owner wants none of our own ones here ([`crate::DaemonConfig::ai_models`]).
    unwanted: bool,
    /// Of our own ones, how many models are ready.
    ready: usize,
    /// What is done at this moment.
    now: String,
    missing: Vec<String>,
}

impl Words {
    pub(crate) fn new(tell: impl Fn(String) + Send + Sync + 'static) -> Self {
        Self {
            parts: Mutex::default(),
            tell: Box::new(tell),
        }
    }

    fn change(&self, what: impl FnOnce(&mut Parts)) {
        let mut parts = self.parts.lock();
        let before = parts.text();
        what(&mut parts);
        let now = parts.text();
        drop(parts);
        if now != before {
            (self.tell)(now);
        }
    }

    pub(crate) fn state(&self, state: String, others: String) {
        self.change(|p| (p.state, p.others) = (state, others));
    }
}

impl Parts {
    fn text(&self) -> String {
        let mut text = self.state.clone();
        if !self.others.is_empty() {
            text += &format!("\n{OF_OTHERS}{}", self.others);
        }
        if self.unwanted {
            return text + &format!("\n{ON_THE_CHIP}{UNWANTED}");
        }
        let ready = match self.ready {
            0 => NONE_YET.to_string(),
            1 => "1 is ready".to_string(),
            n => format!("{n} are ready"),
        };
        text += &format!("\n{ON_THE_CHIP}{ready}");
        if !self.now.is_empty() {
            text += &format!("; {}", self.now);
        }
        for missing in &self.missing {
            text += &format!("\n{NOT_READY}{missing}");
        }
        text
    }
}

// ---- what this Mac has measured ----

/// `measured.json` in the folder of the models: what this Mac needs with this version of iogridd and of macOS.
/// Another version of one of them measures again.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
struct Kept {
    version: String,
    chip: Chip,
    measured: Vec<Measured>,
}

/// What the service hears (`AIReport` in providers-svc).
#[derive(Debug, Serialize)]
struct Report<'a> {
    version: &'a str,
    #[serde(flatten)]
    chip: &'a Chip,
    models: Vec<&'static str>,
    missing: &'a [String],
    measured: Vec<Said<'a>>,
}

#[derive(Debug, Serialize)]
struct Said<'a> {
    #[serde(flatten)]
    numbers: &'a Measured,
    /// In seconds; 0: it writes nothing down.
    longest_sound_s: u64,
    #[serde(skip_serializing_if = "str::is_empty")]
    why: &'a str,
}

/// Of the two ways to run a model the one that is to be used; `None`: neither. The slowest call counts first,
/// because a customer waits for each one and not for the middle of five. macOS turns the half for the Neural
/// Engine into its own form when it loads it, which can take minutes.
fn faster(all: &[Measured], model: &str) -> Option<How> {
    let ways = all.iter().filter(|m| m.model == model && right(m));
    ways.min_by_key(|m| {
        (
            m.loaded_ms > LOADS_LONG,
            m.slowest_ms,
            m.middle_ms,
            m.neural,
        )
    })
    .map(Measured::how)
}

/// Whether it writes down what was said, and in time. A fault of a chip or of its driver can also be words that
/// nobody said.
fn right(m: &Measured) -> bool {
    m.wrong_percent.unwrap_or(0) <= TOO_MANY_WRONG && !too_slow(m)
}

fn too_slow(m: &Measured) -> bool {
    m.how().longest_sound < SHORTEST
}

fn nothing(model: &Model, neural: bool) -> Measured {
    Measured {
        model: model.name.into(),
        kind: model.kind,
        neural,
        loaded_ms: 0,
        middle_ms: 0,
        slowest_ms: 0,
        first_ms: 0,
        work: 0,
        long_ms: 0,
        long_work: 0,
        wrong_percent: None,
    }
}

/// Deletes the programs and the models. The owner has said no, or never yes. Not what he has kept.
pub(crate) fn away(state_dir: &std::path::Path) {
    if kept::spares(state_dir, kept::What::Models) {
        return;
    }
    let folder = state_dir.join("ai");
    match std::fs::remove_dir_all(&folder) {
        Ok(()) => tracing::info!("the AI models are deleted: programs are switched off"),
        Err(e) if e.kind() == io::ErrorKind::NotFound => {}
        Err(e) => {
            tracing::warn!(error = %e, "the AI models are switched off and still on the disk")
        }
    }
}

// ---- getting ready ----

/// What writes speech down, the best one first. A Mac has one of them, unless an operator names others for it.
/// `installer/install.sh` tells the owner how much of his disk all of it takes (`ai_gb`).
const LISTENERS: [&str; 2] = ["cohere-transcribe-2.0", "whisper-small.en"];
/// So much of the disk, in GB. `ai_gb` in `installer/install.sh` says the same.
pub(crate) fn disk_gb(memory_gb: u64) -> u8 {
    if memory_gb < 16 {
        2
    } else {
        5
    }
}
/// So much of the disk the models leave free, in GB: as the builds on this Mac, because else they take the space
/// that those wait for, or wait for more. Never less than a build leaves that already runs, whatever the owner has
/// said for the start of one: the models stay for months.
pub(crate) fn stays_free_gb(config: &crate::DaemonConfig) -> u64 {
    config.ios_min_free_gb.max(iogrid_workload_ios::RESERVE_GB)
}
/// What speaks.
const VOICE: &str = "zonos3-mini";

/// The models of a Mac that has so much memory for them, in the order in which it gets them, and a sentence for
/// each one that it shall have and cannot. Each listener has to fit beside the voice.
fn ours(wants: &[String], room_mib: u32) -> (Vec<&'static Model>, Vec<String>) {
    let voice = find(VOICE);
    let beside = room_mib.saturating_sub(voice.map_or(0, |v| v.memory_mib));
    let fits = |m: &&Model| m.memory_mib <= beside;
    let mut missing = Vec::new();
    let mut ours = Vec::new();
    for name in wants {
        match find(name).filter(|m| m.kind == Kind::Transcription) {
            Some(m) if fits(&m) => ours.push(m),
            Some(m) => missing.push(format!(
                "{name} needs {} MB of memory beside the voice, and this Mac has {beside} MB for it",
                m.memory_mib
            )),
            None => missing.push(format!("this version of iogridd does not know {name}")),
        }
    }
    if ours.is_empty() {
        ours.extend(LISTENERS.iter().copied().filter_map(find).find(fits));
    }
    ours.extend(voice.filter(|v| v.memory_mib <= room_mib));
    (ours, missing)
}

/// The service's answer to which listeners this Mac shall have. None: it decides itself.
#[derive(Deserialize)]
struct Wants {
    #[serde(default)]
    listeners: Vec<String>,
}

/// What was possible in one go.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Went {
    /// Every model for which there is room is ready, or cannot work here.
    Ready,
    /// Something else has this Mac.
    Busy,
    /// Something is missing that may come by itself.
    Missing,
}

/// Brings the models of this Mac here and lets them in once they are measured.
pub(crate) struct GetReady {
    pub files: Files,
    pub keepers: Arc<Keepers>,
    pub place: Arc<AiPlace>,
    /// The client for the service, with the credential of this Mac, and the address of the report.
    pub service: (reqwest::Client, String),
    pub words: Arc<Words>,
    pub allowed: Arc<dyn Fn() -> Allowed + Send + Sync>,
    /// The last report that the service has: the same one is not sent again.
    pub told: Mutex<String>,
    /// What Metal has said, in MiB. It is asked once.
    pub graphics: Mutex<Option<u64>>,
    /// The listeners that the service has named last.
    pub wants: Mutex<Vec<String>>,
}

impl GetReady {
    /// Goes on for as long as this program runs.
    pub(crate) async fn run(self) {
        self.files.tidy();
        // Why a model does not work here. It is tried again with the next start.
        let mut faults = BTreeMap::new();
        loop {
            let went = tokio::select! {
                biased;
                () = self.until(false) => Went::Busy,
                went = self.once(&mut faults) => went,
            };
            self.words.change(|p| p.now.clear());
            let rest = tokio::time::sleep(match went {
                Went::Busy => SOON,
                Went::Ready | Went::Missing => LATER,
            });
            tokio::select! {
                () = rest => {}
                () = self.others_wanted() => {}
                // A file of it was wrong and has to come again, or it does not work here any more.
                () = self.place.one_broke() => {}
            }
            self.until(true).await;
        }
    }

    /// The listeners that the service wants here. `None`: it does not answer now.
    async fn wanted(&self) -> Option<Vec<String>> {
        let (http, url) = &self.service;
        let answer = http.get(url).timeout(ANSWER).send().await.ok()?;
        if matches!(answer.status().as_u16(), 404 | 405) {
            return Some(Vec::new()); // a service that does not know the question
        }
        let wants = answer.error_for_status().ok()?.json::<Wants>().await.ok()?;
        Some(wants.listeners)
    }

    /// Returns when the service wants other listeners than before.
    async fn others_wanted(&self) {
        loop {
            tokio::time::sleep(ASKS).await;
            if self.wanted().await.is_some_and(|w| w != *self.wants.lock()) {
                return;
            }
        }
    }

    /// Returns when the owner allows something new, or no longer.
    async fn until(&self, allows: bool) {
        while (self.allowed)().nothing_new.is_none() != allows {
            tokio::time::sleep(LOOK).await;
        }
    }

    /// Fetches something as long as no build and no phone is here: they need the disk and the line. What has come
    /// stays, and the next time goes on there. `None`: one of them has come.
    async fn in_quiet<T>(&self, fetches: impl std::future::Future<Output = T>) -> Option<T> {
        let taken = async {
            while self.place.is_quiet() {
                tokio::time::sleep(LOOK).await;
            }
        };
        tokio::select! {
            biased;
            () = taken => None,
            done = fetches => Some(done),
        }
    }

    async fn once(&self, faults: &mut BTreeMap<(&'static str, bool), String>) -> Went {
        let words = Arc::clone(&self.words);
        let says = move |now: String| words.change(|p| p.now = now);
        // Without it nothing is fetched and nothing deleted: it could be the wrong one.
        let Some(wants) = self.wanted().await else {
            says("waiting for ioGrid to say which models this Mac shall have".into());
            return Went::Busy;
        };
        self.wants.lock().clone_from(&wants);
        let mut chip = look::chip().await;
        if look::swap_is_open().await {
            let why =
                "this Mac would write what is in its memory to the disk without encrypting it";
            self.say(&chip, &[], &BTreeMap::new(), &[why.into()]).await;
            return Went::Missing;
        }
        match self.in_quiet(self.files.fetch_pack(&says)).await {
            None => return Went::Busy,
            Some(Ok(())) => {}
            Some(Err(why)) => {
                self.say(&chip, &[], &BTreeMap::new(), &[why]).await;
                return Went::Missing;
            }
        }
        let known = *self.graphics.lock();
        let graphics = async {
            if let Some(mib) = known {
                return Ok(mib);
            }
            let _mark = self.keepers.marks.begin("graphics", "looks")?;
            let mib = look::graphics_mib(&self.files).await;
            mib.map_err(|e| format!("this Mac does not let them use its graphics chip: {e}"))
        };
        match self.in_quiet(graphics).await {
            None => return Went::Busy,
            Some(Ok(mib)) => {
                *self.graphics.lock() = Some(mib);
                chip.graphics_mib = mib;
            }
            Some(Err(why)) => {
                self.say(&chip, &[], &BTreeMap::new(), &[why]).await;
                return Went::Missing;
            }
        }
        let room = room_mib(chip.memory_mib, chip.graphics_mib);
        self.place.set_room(room);
        let mut kept = self.kept(&chip);
        let (ours, mut missing) = ours(&wants, room);
        let mine = |name: &str| ours.iter().any(|m| m.name == name);
        self.keepers.measured.lock().retain(|name, _| mine(name));
        self.files.keep_only(&ours);
        let mut busy = false;
        for model in &ours {
            if self.keepers.marks.went_down(model.name) {
                missing.push(format!("{} is not used: {WENT_DOWN}", model.name));
                continue;
            }
            if let Some(rests) = self.rests(model, &mut kept) {
                missing.push(rests);
                continue;
            }
            let half = async {
                self.files.fetch_model(model, false, &says).await?;
                // Without its other half it runs on the graphics chip alone.
                Ok(match &model.neural {
                    Some(_) => self.files.fetch_model(model, true, &says).await,
                    None => Err(String::new()),
                })
            };
            let both: Result<(), String> = match self.in_quiet(half).await {
                None => {
                    busy = true;
                    continue;
                }
                Some(Ok(both)) => both,
                Some(Err(why)) => {
                    missing.push(why);
                    continue;
                }
            };
            for neural in [false, true] {
                let done = kept.measured.iter().any(|m| {
                    // What was measured counts for this one: the list says what the numbers are of.
                    m.model == model.name && m.neural == neural
                });
                if done || (neural && both.is_err()) || faults.contains_key(&(model.name, neural)) {
                    continue;
                }
                says(format!(
                    "measuring how fast this Mac is with {}",
                    model.name
                ));
                let sample = self.files.pack();
                match self.place.measure(model, neural, &sample).await {
                    None => busy = true,
                    Some(Ok(m)) => {
                        tracing::info!(measured = ?m, "this Mac has measured a model");
                        kept.measured.push(m);
                        self.write(&kept);
                    }
                    Some(Err(why)) => {
                        tracing::warn!(model = model.name, neural, %why, "a model does not work on this Mac");
                        faults.insert((model.name, neural), why);
                    }
                }
            }
            if !busy && faster(&kept.measured, model.name).is_none() {
                missing.push(no_good(model, &kept.measured, faults));
            }
            self.say(&chip, &kept.measured, faults, &missing).await;
        }
        // All of them when all are measured, and not each by itself: customers of the first one would wait for the
        // measurements of the others, because this Mac works on one call at a time.
        for model in ours.iter().filter(|_| !busy) {
            if self.place.gave_up(model).is_some() {
                continue; // it rests, or it has broken again since it was measured
            }
            if let Some(how) = faster(&kept.measured, model.name) {
                self.keepers.measured.lock().insert(model.name, how);
            }
        }
        self.say(&chip, &kept.measured, faults, &missing).await;
        match (busy, missing.is_empty()) {
            (true, _) => Went::Busy,
            (_, true) => Went::Ready,
            (_, false) => Went::Missing,
        }
    }

    /// Takes a model that breaks again and again from the customers, until it is measured anew. `Some`: it is too
    /// early for that, and a sentence for the owner.
    fn rests(&self, model: &'static Model, kept: &mut Kept) -> Option<String> {
        let gave_up = self.place.gave_up(model)?;
        self.keepers.measured.lock().remove(model.name);
        // On the disk too: another start of iogridd measures it first as well.
        kept.measured.retain(|m| m.model != model.name);
        self.write(kept);
        let hours = gave_up.rests.as_secs().div_ceil(3600);
        (hours > 0).then(|| {
            format!(
                "{} does not work on this Mac: {}. ioGrid tries it again in {hours} h",
                model.name, gave_up.why
            )
        })
    }

    /// Tells the owner and the service how it is.
    async fn say(
        &self,
        chip: &Chip,
        measured: &[Measured],
        faults: &BTreeMap<(&'static str, bool), String>,
        missing: &[String],
    ) {
        let ready = self.keepers.measured.lock().clone();
        self.words.change(|p| {
            p.ready = ready.len();
            p.missing = missing.to_vec();
        });
        let failed: Vec<(Measured, &str)> = faults
            .iter()
            .filter_map(|((name, neural), why)| Some((nothing(find(name)?, *neural), why.as_str())))
            .collect();
        let right = measured.iter().map(|m| Said {
            numbers: m,
            longest_sound_s: longest_sound_s(m),
            why: "",
        });
        let wrong = failed.iter().map(|(m, why)| Said {
            numbers: m,
            longest_sound_s: 0,
            why,
        });
        let report = Report {
            version: env!("CARGO_PKG_VERSION"),
            chip,
            models: ready.keys().copied().collect(),
            missing,
            measured: right.chain(wrong).collect(),
        };
        let report = serde_json::to_string(&report).unwrap_or_default();
        if *self.told.lock() == report {
            return;
        }
        let (http, url) = &self.service;
        let ask = http.post(url).header("content-type", "application/json");
        let sent = ask.body(report.clone()).send().await;
        match sent.and_then(reqwest::Response::error_for_status) {
            Ok(_) => *self.told.lock() = report,
            Err(e) => {
                tracing::warn!(error = %e.without_url(), "the service has not heard how fast this Mac is");
            }
        }
    }

    fn place_of_kept(&self) -> PathBuf {
        self.files.folder().join("measured.json")
    }

    /// What was measured with this version on this system, without the models that took this Mac down since then.
    fn kept(&self, chip: &Chip) -> Kept {
        let new = Kept {
            version: env!("CARGO_PKG_VERSION").into(),
            chip: chip.clone(),
            measured: Vec::new(),
        };
        let old = std::fs::read(self.place_of_kept()).ok();
        let old = old.and_then(|text| serde_json::from_slice::<Kept>(&text).ok());
        let same = old.filter(|k| (&k.version, &k.chip) == (&new.version, &new.chip));
        let mut kept = same.unwrap_or(new);
        let marks = &self.keepers.marks;
        kept.measured.retain(|m| !marks.went_down(&m.model));
        kept
    }

    fn keep(&self, kept: &Kept) -> io::Result<()> {
        std::fs::create_dir_all(self.files.folder())?;
        std::fs::write(self.place_of_kept(), serde_json::to_vec_pretty(kept)?)
    }

    fn write(&self, kept: &Kept) {
        if let Err(e) = self.keep(kept) {
            tracing::warn!(error = %e, "what this Mac has measured is not kept");
        }
    }
}

fn longest_sound_s(m: &Measured) -> u64 {
    match m.kind {
        Kind::Transcription => m.longest_sound().as_secs(),
        Kind::Speech | Kind::Chat => 0,
    }
}

/// Why a model that is here gets no customers, in one sentence for the owner.
fn no_good(
    model: &Model,
    measured: &[Measured],
    faults: &BTreeMap<(&'static str, bool), String>,
) -> String {
    let name = model.name;
    let mut its = measured.iter().filter(|m| m.model == name);
    if let Some(m) = its.clone().find(|m| too_slow(m)) {
        return format!(
            "{name} is not used: this Mac needs {} seconds for {} seconds of sound",
            m.long_ms / 1000,
            m.long_work / 1000
        );
    }
    let heard = its.find(|m| !right(m));
    if let (Kind::Transcription, Some(m)) = (model.kind, heard) {
        return format!(
            "{name} is not used: of 100 words it writes down {} wrong on this Mac",
            m.wrong_percent.unwrap_or_default()
        );
    }
    let why = [false, true]
        .iter()
        .find_map(|neural| faults.get(&(name, *neural)));
    let why = why.map_or("it says no reason", String::as_str);
    format!("{name} does not work on this Mac: {why}")
}

// ---- all of it together ----

/// The marks lie beside the models, which are deleted when the owner switches them off.
fn marks_of(state_dir: &std::path::Path, boot: &str) -> io::Result<Marks> {
    Marks::open(state_dir.join("ai-marks"), env!("CARGO_PKG_VERSION"), boot)
}

/// Begins to get the models ready and to ask for programs. It ends, with everything that runs here, when `true`
/// is sent.
pub(crate) fn spawn(
    config: &crate::DaemonConfig,
    http: reqwest::Client,
    machines: Machines,
    scheduler: iogrid_scheduler::SchedulerHandle,
    renewal: Arc<crate::renewal::Renewal>,
    the_line: iogrid_line::Share,
    tell: impl Fn(String) + Send + Sync + 'static,
) -> (
    tokio::sync::watch::Sender<bool>,
    tokio::task::JoinHandle<()>,
) {
    use std::sync::atomic::{AtomicBool, Ordering::Relaxed};

    use iogrid_workload_ai::both::Both;
    use iogrid_workload_ai::place::Alone;
    use iogrid_workload_program::{poll::Service, worker::Worker};

    use crate::renewal::Work;
    use crate::run_programs::watch_the_yes;

    let (end, ends) = tokio::sync::watch::channel(false);
    let config = config.clone();
    let task = tokio::spawn(async move {
        let models = config.ai_models;
        if !models {
            away(&config.state_dir);
        }
        let marks = match marks_of(&config.state_dir, &look::boot().await) {
            Ok(marks) => marks,
            Err(e) => {
                tell(format!("{NOT_READY}they do not start, because iogridd cannot read whether this Mac went down with one of them: {e}"));
                return;
            }
        };
        // Not that of the service: our releases lie somewhere else, and must not see the credential of this Mac.
        let plain = reqwest::Client::builder()
            .user_agent(format!("iogridd/{}", env!("CARGO_PKG_VERSION")))
            .build()
            .unwrap_or_default();
        let files = Files::new(config.state_dir.join("ai"), plain.clone());
        let machine = Files::new(Programs::machine_in(&config.state_dir), plain);
        let iogridd = std::env::current_exe().unwrap_or_else(|_| "iogridd".into());
        let files = files.keeps_free(stays_free_gb(&config));
        let keepers = Arc::new(Keepers {
            iogridd,
            files: files.clone(),
            measured: Mutex::default(),
            marks,
        });
        let mac: Arc<dyn Mac> = match &machines.runner {
            Some(runner) => Arc::new(Beside(WholeMac::beside(runner))),
            None => Arc::new(Alone),
        };
        // Without room until it is known how much the graphics chip may use.
        let ai = Arc::new(AiPlace::new(keepers.clone(), mac, 0));
        // Customers' programs have the second seat, when the owner has said yes to those too.
        let of_others = run_programs::of_others(&config);
        let seat = of_others.then(|| machines.place(&config));
        let place = Arc::new(Both::new(ai.clone(), seat.and_then(Result::ok)));
        let (disk, are_here) = (machines.disk.clone(), machines.are_here(&config));
        let gets_the_machine = async {
            if are_here {
                disk.keep(machine).await;
            }
        };
        let others = {
            let place = Arc::clone(&place);
            let config = config.clone();
            move || match machines.are_here(&config) {
                _ if !of_others => String::new(),
                true => place.why_no_programs().map_or_else(
                    || "this Mac is ready for them".into(),
                    |why| format!("none now: {why}"),
                ),
                false => machines
                    .place(&config)
                    .err()
                    .map(|why| format!("none: {why}"))
                    .unwrap_or_default(),
            }
        };

        let yes = Arc::new(AtomicBool::new(true));
        let needs = Arc::new(Mutex::new(None));
        let allows: Arc<dyn Fn() -> Allowed + Send + Sync> = {
            let (yes, renewal, internet) = (yes.clone(), renewal.clone(), config.share_connection);
            let builds = crate::wants_builds(&config);
            let needs = Arc::clone(&needs);
            Arc::new(move || {
                let paused = crate::why_paused(&scheduler);
                // On battery, and when somebody needs its memory, all of this Mac is his.
                let paused = paused.or_else(|| needs.lock().map(Into::into));
                run_programs::allowed(yes.load(Relaxed), paused, &renewal, internet, builds)
            })
        };
        let owner_first = async {
            let mut looks = owner::Needs::default();
            loop {
                let now = looks.look().await;
                *needs.lock() = now;
                tokio::time::sleep(owner::LOOK).await;
            }
        };
        let words = Arc::new(Words::new(tell));
        words.change(|p| p.unwanted = !models);
        let service = Service::new(http.clone(), &config.coordinator_url, &config.provider_id);
        let asks = Arc::clone(&allows);
        let worker = Worker::new(place, service, move || asks(), the_line.stands());
        let base = config.coordinator_url.trim_end_matches('/');
        let ready = GetReady {
            files,
            keepers: keepers.clone(),
            place: ai,
            service: (
                http,
                format!("{base}/api/v1/providers/{}/ai", config.provider_id),
            ),
            words: words.clone(),
            allowed: allows,
            told: Mutex::default(),
            graphics: Mutex::default(),
            wants: Mutex::default(),
        };
        renewal.set_work(Work::Programs, 0, false);
        let door = worker.door();
        // The line stays open until the last call here is over.
        let (end_line, line_ends) = tokio::sync::watch::channel(false);
        let line = the_line.serves(door, line_ends);
        let worker_ends = ends.clone();
        let work = worker.run(
            |now| {
                words.state(now.state, others());
                renewal.set_here(Work::Programs, now.here);
                renewal.set_work(Work::Programs, now.running, now.at_rest);
            },
            worker_ends,
        );
        let watch = async {
            watch_the_yes(&config.state_dir, &yes, run_programs::is_on).await;
            tokio::time::sleep(GONE).await;
            away(&config.state_dir);
        };
        // Off for customers' programs alone counts at once as well. They end, and with the next start all goes that
        // was here for them.
        let watch_others = async {
            if of_others {
                let of_others = AtomicBool::new(true);
                watch_the_yes(&config.state_dir, &of_others, run_programs::of_others).await;
                renewal.ask();
            }
        };
        // Without them nothing is fetched and nothing measured, so this Mac offers none. A no while they are here
        // counts when the call that is worked on is over: then this program starts again.
        let ours = async {
            if models {
                ready.run().await;
            }
        };
        let watch_ours = async {
            if models {
                let wanted = AtomicBool::new(true);
                watch_the_yes(&config.state_dir, &wanted, |c| c.ai_models).await;
                renewal.ask();
            }
        };
        let mut told_to_end = ends.clone();
        let ordinary = async {
            let _ = told_to_end.wait_for(|end| *end).await;
            keepers.marks.ordinary_end();
        };
        let beside = async {
            tokio::join!(
                ordinary,
                watch,
                watch_others,
                watch_ours,
                gets_the_machine,
                ours
            );
        };
        let work = async {
            tokio::select! {
                () = work => {}
                () = beside => {}
                () = owner_first => {}
            }
            end_line.send_replace(true);
        };
        tokio::join!(work, line);
    });
    (end, task)
}

#[cfg(test)]
mod tests {
    use iogrid_workload_ai::place::Host;

    use super::*;

    fn marks(state_dir: &std::path::Path, boot: &str) -> Marks {
        marks_of(state_dir, boot).unwrap()
    }

    #[test]
    fn our_models_leave_for_a_new_version() {
        use crate::renewal::{Hold, Renewal};
        let renewal = Renewal::new(Arc::default());
        let now = || run_programs::allowed(true, None, &renewal, false, false);
        assert_eq!(now(), Allowed::default());
        renewal.hold(Hold::New);
        // A customer's program stays until it has ended.
        assert!(now().nothing_of_ours && now().nothing_new.is_some() && !now().nothing_at_all);
        renewal.hold(Hold::No);
        assert_eq!(now(), Allowed::default());
    }

    #[test]
    fn the_owner_reads_how_it_is_with_programs_of_others() {
        let now = Arc::new(Mutex::new(String::new()));
        let hears = Arc::clone(&now);
        let words = Words::new(move |text| *hears.lock() = text);
        words.state("ready".into(), String::new());
        assert!(!now.lock().contains(OF_OTHERS));
        words.state("ready".into(), "none now: it is busy".into());
        let second = now.lock().lines().nth(1).unwrap().to_string();
        assert_eq!(second, "programs of other people: none now: it is busy");
        words.change(|p| p.unwanted = true);
        let third = now.lock().lines().nth(2).unwrap().to_string();
        assert_eq!(
            third,
            "AI models on the graphics chip: you have switched them off"
        );
    }

    /// The owner's two words, and the machines: without one of the three no customer's program comes.
    #[test]
    fn who_has_a_place_for_programs_of_others() {
        use iogrid_workload_ios::RunnerChoice;
        let folder = tempfile::tempdir().unwrap();
        let config = |programs, programs_of_others| crate::DaemonConfig {
            state_dir: folder.path().into(),
            programs,
            programs_of_others,
            ..Default::default()
        };
        for (programs, of_others) in [(false, false), (true, false), (false, true)] {
            let config = config(programs, of_others);
            // On Linux the first word is the one for these.
            assert_eq!(run_programs::of_others(&config), programs);
            let settings = config.ios_settings();
            assert!(!format!("{settings:?}").contains("programs: true"));
        }
        let config = config(true, true);
        assert!(format!("{:?}", config.ios_settings()).contains("programs: true"));
        // An image comes also where the owner does not share his connection.
        assert!(!config.share_connection && *for_images(&config).shared().borrow());
        let machines = |runner| Machines {
            runner,
            why_none: Arc::new(Mutex::new("the tools come".into())),
            disk: Default::default(),
        };
        let none = machines(None);
        assert!(!none.are_here(&config));
        assert_eq!(none.place(&config).err().unwrap(), "the tools come");
        // This machine is no Mac.
        assert!(
            iogrid_workload_ios::runner_for(RunnerChoice::Off, &config.ios_settings()).is_err()
        );
    }

    fn ready(state_dir: &std::path::Path, boot: &str) -> GetReady {
        let files = Files::new(state_dir.join("ai"), reqwest::Client::new());
        let keepers = Arc::new(Keepers {
            iogridd: "iogridd".into(),
            files: files.clone(),
            measured: Mutex::default(),
            marks: marks(state_dir, boot),
        });
        let mac = Arc::new(iogrid_workload_ai::place::Alone);
        GetReady {
            files,
            keepers: keepers.clone(),
            place: Arc::new(AiPlace::new(keepers, mac, 0)),
            service: (reqwest::Client::new(), String::new()),
            words: Arc::new(Words::new(|_| {})),
            allowed: Arc::new(Allowed::default),
            told: Mutex::default(),
            graphics: Mutex::default(),
            wants: Mutex::default(),
        }
    }

    fn numbers(model: &str, neural: bool, middle_ms: u32, slowest_ms: u32, wrong: u32) -> Measured {
        Measured {
            model: model.into(),
            kind: Kind::Transcription,
            neural,
            loaded_ms: 900,
            middle_ms,
            slowest_ms,
            first_ms: middle_ms,
            work: 20_000,
            long_ms: 30_000,
            long_work: 120_000,
            wrong_percent: Some(wrong),
        }
    }

    #[test]
    fn the_faster_way_is_kept_and_a_wrong_one_is_none() {
        let graphics = numbers("w", false, 500, 900, 0);
        let other = numbers("x", true, 1, 1, 0);
        for (neural, want) in [
            (numbers("w", true, 450, 700, 2), Some(true)),
            // The middle one is shorter, and somebody waits longer.
            (numbers("w", true, 400, 1200, 0), Some(false)),
            (numbers("w", true, 500, 900, 0), Some(false)),
            // Fast, and not what was said.
            (numbers("w", true, 20, 30, 80), Some(false)),
        ] {
            let way = faster(&[other.clone(), graphics.clone(), neural], "w");
            assert_eq!(way.map(|w| w.neural), want);
        }
        let way = |all: &[Measured]| faster(all, "w").map(|w| w.neural);
        // Faster, and four minutes until it begins.
        let mut slow = numbers("w", true, 100, 200, 0);
        slow.loaded_ms = 240_000;
        assert_eq!(way(&[graphics.clone(), slow.clone()]), Some(false));
        assert_eq!(way(&[slow]), Some(true));
        assert_eq!(way(&[numbers("w", false, 9, 9, 90)]), None);
        assert_eq!(way(&[other]), None);
        // How long a sound may be is of the way that is used: here 5.5 minutes, and not 11.
        let mut neural = numbers("w", true, 600, 1000, 0);
        neural.long_ms = 15_000;
        let how = faster(&[neural, graphics.clone()], "w").unwrap();
        assert_eq!(how.longest_sound, Duration::from_secs(330));
        // One that cannot write down a minute in the time of a call has no customers.
        let mut slow = graphics;
        slow.long_ms = 170_000;
        assert_eq!(way(&[slow]), None);
    }

    #[test]
    fn one_plain_sentence_for_each_thing() {
        let told = Arc::new(Mutex::new(Vec::new()));
        let hears = Arc::clone(&told);
        let words = Words::new(move |text| hears.lock().push(text));
        words.state("ready".into(), String::new());
        words.state("ready".into(), String::new());
        words.change(|p| p.now = "fetching a model: 3 %".into());
        words.change(|p| {
            p.now.clear();
            p.ready = 2;
            p.missing = vec!["there is not enough space on the disk".into()];
        });
        assert_eq!(
            *told.lock(),
            [
                "ready\nAI models on the graphics chip: none is ready yet",
                "ready\nAI models on the graphics chip: none is ready yet; fetching a model: 3 %",
                "ready\nAI models on the graphics chip: 2 are ready\nAI models: there is not enough space on the disk",
            ]
        );
    }

    #[test]
    fn why_a_model_is_not_used() {
        let model = iogrid_workload_ai::list::find("whisper-small.en").unwrap();
        let deaf = [numbers(model.name, false, 9, 9, 90)];
        let mut faults = BTreeMap::new();
        assert!(no_good(model, &deaf, &faults).contains("of 100 words it writes down 90 wrong"));
        let mut slow = [numbers(model.name, false, 9, 9, 0)];
        slow[0].long_ms = 170_500;
        assert_eq!(
            no_good(model, &slow, &faults),
            "whisper-small.en is not used: this Mac needs 170 seconds for 120 seconds of sound"
        );
        faults.insert((model.name, true), "no such device".to_string());
        assert_eq!(
            no_good(model, &[], &faults),
            "whisper-small.en does not work on this Mac: no such device"
        );
    }

    /// The names of the fields are those that providers-svc reads.
    #[test]
    fn the_report_has_the_words_of_the_service() {
        let numbers = numbers("w", true, 500, 900, 1);
        let failed = nothing(
            iogrid_workload_ai::list::find("zonos3-mini").unwrap(),
            false,
        );
        let report = Report {
            version: "1.2.3",
            chip: &Chip {
                chip: "Apple M1".into(),
                macos: "15.7".into(),
                cores: 8,
                fast_cores: 4,
                graphics_cores: 8,
                memory_mib: 8192,
                graphics_mib: 5461,
            },
            models: vec!["w"],
            missing: &["space".into()],
            measured: vec![
                Said {
                    numbers: &numbers,
                    longest_sound_s: longest_sound_s(&numbers),
                    why: "",
                },
                Said {
                    numbers: &failed,
                    longest_sound_s: longest_sound_s(&failed),
                    why: "no such device",
                },
            ],
        };
        assert_eq!(
            serde_json::to_value(&report).unwrap(),
            serde_json::json!({
                "version": "1.2.3", "chip": "Apple M1", "macos": "15.7", "cores": 8, "fast_cores": 4,
                "graphics_cores": 8, "memory_mib": 8192, "graphics_mib": 5461, "models": ["w"], "missing": ["space"],
                "measured": [
                    {"model": "w", "kind": "transcription", "neural": true, "loaded_ms": 900, "middle_ms": 500,
                     "slowest_ms": 900, "first_ms": 500, "work": 20000, "wrong_percent": 1,
                     "long_ms": 30000, "long_work": 120_000, "longest_sound_s": 330},
                    {"model": "zonos3-mini", "kind": "speech", "neural": false, "loaded_ms": 0, "middle_ms": 0,
                     "slowest_ms": 0, "first_ms": 0, "work": 0, "wrong_percent": null,
                     "long_ms": 0, "long_work": 0, "longest_sound_s": 0, "why": "no such device"},
                ],
            })
        );
    }

    /// The owner switches it off: the models go. That this Mac went down with one of them stays.
    #[test]
    fn off_and_on_again_does_not_try_what_took_the_mac_down() {
        let folder = tempfile::tempdir().unwrap();
        let state = folder.path();
        std::fs::create_dir_all(state.join("ai/models")).unwrap();
        std::mem::forget(marks(state, "boot-1").begin("zonos3-mini", "a").unwrap());
        away(state);
        assert!(!state.join("ai").exists());
        away(state);
        assert!(marks(state, "boot-2").went_down("zonos3-mini"));
    }

    /// It was measured and it was good. Then the Mac went down in the middle of a customer's call.
    #[test]
    fn a_model_that_took_the_mac_down_is_not_offered_again() {
        let folder = tempfile::tempdir().unwrap();
        let chip = Chip::default();
        let before = ready(folder.path(), "boot-1");
        let mut kept = before.kept(&chip);
        for model in ["whisper-small.en", "zonos3-mini"] {
            kept.measured.push(numbers(model, false, 500, 900, 0));
        }
        before.keep(&kept).unwrap();
        std::mem::forget(before.keepers.marks.begin("zonos3-mini", "a").unwrap());

        let after = ready(folder.path(), "boot-2");
        let kept = after.kept(&chip);
        assert!(faster(&kept.measured, "whisper-small.en").is_some());
        assert_eq!(faster(&kept.measured, "zonos3-mini"), None);
        // Nor does it come in by another way.
        let model = iogrid_workload_ai::list::find("zonos3-mini").unwrap();
        let how = How::default();
        after.keepers.measured.lock().insert(model.name, how);
        assert!(!after.keepers.has(model));
        assert_eq!(after.keepers.risk(model, "b").err().unwrap(), WENT_DOWN);
    }

    /// It breaks three times, one soon after the other. The owner reads why, and it comes back only when this Mac
    /// has measured it anew.
    #[tokio::test(start_paused = true)]
    async fn a_model_that_breaks_again_and_again_is_taken_away() {
        use iogrid_workload_program::Place;
        let folder = tempfile::tempdir().unwrap();
        // Its program iogridd is not there, so nothing starts.
        let ready = ready(folder.path(), "boot-1");
        let model = iogrid_workload_ai::list::find("whisper-small.en").unwrap();
        let chip = Chip::default();
        let mut kept = ready.kept(&chip);
        kept.measured.push(numbers(model.name, false, 500, 900, 0));
        ready.keep(&kept).unwrap();
        ready
            .keepers
            .measured
            .lock()
            .insert(model.name, How::default());
        std::fs::create_dir_all(ready.files.pack()).unwrap();
        std::fs::write(ready.files.pack().join("files.sha256"), "").unwrap();
        let its = ready.files.model(model, false);
        std::fs::create_dir_all(&its).unwrap();
        for f in model.files {
            // It has the length, and takes no room.
            let file = std::fs::File::create(its.join(f.name)).unwrap();
            file.set_len(f.bytes).unwrap();
        }
        ready.place.set_room(4000);
        let order: iogrid_workload_program::Order = serde_json::from_value(serde_json::json!({
            "run_id": format!("{:032x}", 1), "program_id": "p", "copy": 1, "image": model.image(),
            "processor": "arm64", "cpus": 1, "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0,
            "port": 8080, "ready": "/health",
        }))
        .unwrap();
        for rest in [60, 300, 3600] {
            assert_eq!(ready.rests(model, &mut kept), None);
            assert_eq!(ready.place.could_take(), [model.name]);
            ready.place.prepare(&order).await.unwrap();
            assert!(ready.place.start(&order).await.is_err());
            ready.place.clean(&order.run_id).await.unwrap();
            assert!(ready.place.could_take().is_empty());
            if rest < 3600 {
                tokio::time::advance(Duration::from_secs(rest)).await;
            }
        }
        // GetReady hears of it at once.
        ready.place.one_broke().await;
        let says = ready.rests(model, &mut kept).unwrap();
        assert!(
            says.starts_with(
                "whisper-small.en does not work on this Mac: iogridd cannot start the keeper"
            ),
            "{says}"
        );
        assert!(
            says.ends_with("3 times one soon after the other. ioGrid tries it again in 1 h"),
            "{says}"
        );
        assert!(kept.measured.is_empty() && ready.kept(&chip).measured.is_empty());
        // Nor does the owner read that it is ready.
        assert!(ready.keepers.measured.lock().is_empty());
        tokio::time::advance(Duration::from_secs(3600)).await;
        // Now it may be measured, and no customer gets it before that.
        assert_eq!(ready.rests(model, &mut kept), None);
        assert!(ready.place.could_take().is_empty());
    }

    /// With 8 and with 16 GB of memory.
    const ROOMS: [(u64, u64); 2] = [(8 << 10, 5461), (16 << 10, 10_922)];

    fn names(wants: &[&str], room: u32) -> (Vec<&'static str>, Vec<String>) {
        let wants: Vec<String> = wants.iter().map(ToString::to_string).collect();
        let (ours, missing) = ours(&wants, room);
        (ours.iter().map(|m| m.name).collect(), missing)
    }

    #[test]
    fn one_listener_unless_an_operator_names_others() {
        let [small, large] = ROOMS.map(|(memory, graphics)| room_mib(memory, graphics));
        assert_eq!(names(&[], small).0, ["whisper-small.en", VOICE]);
        assert_eq!(names(&[], large).0, ["cohere-transcribe-2.0", VOICE]);
        // The first one first.
        let two = ["whisper-large-v3", "cohere-transcribe-2.0"];
        assert_eq!(names(&two, large).0, [two[0], two[1], VOICE]);
        // What it cannot have it says, and it does not stay without one.
        let (has, missing) = names(&["cohere-transcribe-2.0", "whisper-9", VOICE], small);
        assert_eq!(has, ["whisper-small.en", VOICE]);
        assert_eq!(missing.len(), 3, "{missing:?}");
        assert!(missing[0].contains("needs"), "{missing:?}");
        assert!(missing[1].contains("does not know whisper-9"));
        // Nothing is known about its graphics chip and there is no memory: nothing comes.
        assert_eq!(names(&[], 0).0, [""; 0]);
    }

    /// Without a setting the models and the builds keep the same as ever. A Mac whose owner wants its last
    /// space for a build does not give that to the models.
    #[test]
    fn one_number_says_how_much_stays_free() {
        let mut config = crate::DaemonConfig::default();
        let usual = stays_free_gb(&config);
        assert_eq!(usual << 30, iogrid_workload_ai::files::STAYS_FREE);
        for (says, stays) in [(36, 36), (16, 16), (15, 15), (14, 15), (0, 15)] {
            config.ios_min_free_gb = says;
            assert_eq!(stays_free_gb(&config), stays, "{says}");
        }
    }

    /// Only a Mac gets as far as a download, so this looks whether `spawn` still hands the number on: the line can
    /// be lost when two branches are joined, and then nothing else notices.
    #[test]
    fn one_number_reaches_what_fetches_the_models() {
        let all = include_str!("run_ai.rs");
        let from = all.find("pub(crate) fn spawn(").unwrap();
        let spawn = &all[from..all.find("mod tests {").unwrap()];
        let place = |words: &str| {
            spawn
                .find(words)
                .unwrap_or_else(|| panic!("{words} is not there"))
        };
        let new = place("let files = Files::new(config.state_dir.join(\"ai\")");
        let number = place("let files = files.keeps_free(stays_free_gb(&config));");
        assert!(new < number && number < place("= GetReady {"));
        assert!(number < place("Arc::new(Keepers {"));
    }

    /// What the installer says before the owner's yes, in GB: 2 with 8 GB of memory, 5 with 16. That counts for
    /// every single listener that an operator can name.
    #[test]
    fn the_owner_has_read_how_much_of_his_disk_it_takes() {
        for ((memory, graphics), gb) in ROOMS.into_iter().zip([2.2, 5.0]) {
            for wants in iogrid_workload_ai::list::MODELS {
                let (ours, _) = ours(&[wants.name.into()], room_mib(memory, graphics));
                assert_eq!(ours.len(), 2, "{}", wants.name);
                let files = ours.iter().flat_map(|m| m.files.iter().chain(&m.neural));
                let pack = &iogrid_workload_ai::list::PACK.archive;
                let all: u64 = files.chain([pack]).map(|f| f.bytes).sum();
                assert!(all as f64 / 1e9 < gb, "{}: {all} bytes", wants.name);
            }
        }
    }

    /// An operator names another listener: the one before goes, because the disk is the owner's, and its numbers
    /// stay. A service that does not answer changes nothing.
    #[tokio::test]
    async fn the_service_says_which_listeners() {
        let answers = Arc::new(Mutex::new((200, r#"{"listeners":["b","a"],"more":1}"#)));
        let says = Arc::clone(&answers);
        let app = axum::Router::new().route(
            "/ai",
            axum::routing::get(move || async move {
                let (status, text) = *says.lock();
                (axum::http::StatusCode::from_u16(status).unwrap(), text)
            }),
        );
        let service = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let folder = tempfile::tempdir().unwrap();
        let mut ready = ready(folder.path(), "boot-1");
        ready.service.1 = format!("http://{}/ai", service.local_addr().unwrap());
        tokio::spawn(async move { axum::serve(service, app).await });
        assert_eq!(ready.wanted().await.unwrap(), ["b", "a"]);
        for (answer, want) in [
            ((200, r#"{"listeners":[]}"#), Some(0)),
            ((404, ""), Some(0)),
            ((503, ""), None),
            ((200, "<html>"), None),
        ] {
            *answers.lock() = answer;
            let got = ready.wanted().await.map(|w| w.len());
            assert_eq!(got, want, "{answer:?}");
        }

        let models = folder.path().join("ai/models");
        for name in ["whisper-small.en", "whisper-small.en.neural", VOICE] {
            std::fs::create_dir_all(models.join(name)).unwrap();
        }
        let (now, _) = ours(&["whisper-large-v3".into()], 12 << 10);
        ready.files.keep_only(&now);
        let left: Vec<_> = std::fs::read_dir(&models).unwrap().flatten().collect();
        assert_eq!(left.len(), 1, "{left:?}");
        *answers.lock() = (503, "");
        let went = ready.once(&mut BTreeMap::new()).await;
        assert_eq!(went, Went::Busy);
        assert!(models.join(VOICE).is_dir());
    }

    /// Another version of iogridd or of macOS measures again.
    #[test]
    fn what_was_measured_counts_for_one_version() {
        let folder = tempfile::tempdir().unwrap();
        let ready = ready(folder.path(), "boot-1");
        let chip = Chip {
            macos: "15.7".into(),
            ..Chip::default()
        };
        let mut kept = ready.kept(&chip);
        assert!(kept.measured.is_empty());
        kept.measured.push(numbers("w", false, 1, 2, 0));
        ready.keep(&kept).unwrap();
        assert_eq!(ready.kept(&chip), kept);
        let newer = Chip {
            macos: "15.8".into(),
            ..chip
        };
        assert!(ready.kept(&newer).measured.is_empty());
        std::fs::write(ready.place_of_kept(), "{").unwrap();
        assert!(ready.kept(&newer).measured.is_empty());
    }

    /// All of it on a real Mac: fetches the pack and the models from `AI_TRY_FROM` into `AI_TRY_FOLDER`, measures
    /// them with the program `AI_TRY_IOGRIDD`, prints what the service would hear, and lets each model that works
    /// answer a call as one of an order. images/ai-mac/try.sh has the rest.
    #[tokio::test]
    #[ignore = "needs a Mac and a server with the files: images/ai-mac/try.sh"]
    async fn everything_on_a_mac() {
        use iogrid_workload_program::Place;
        use tokio::io::{AsyncReadExt, AsyncWriteExt};

        let at = |name: &str| std::env::var(name).unwrap_or_else(|_| panic!("{name} is missing"));
        let hears = axum::routing::post(
            |axum::Json(said): axum::Json<serde_json::Value>| async move {
                println!("THE SERVICE HEARS {said}");
            },
        );
        let service = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = format!("http://{}/ai", service.local_addr().unwrap());
        // Which listeners, with commas between; none: those of this Mac.
        let listeners: Vec<String> = std::env::var("AI_TRY_LISTENERS")
            .iter()
            .flat_map(|names| names.split(',').map(String::from))
            .collect();
        let wants = axum::Json(serde_json::json!({ "listeners": listeners }));
        let says = axum::routing::get(move || async move { wants });
        let app = axum::Router::new().route("/ai", hears.merge(says));
        tokio::spawn(async move { axum::serve(service, app).await });

        let http = reqwest::Client::new();
        let files = Files::new(at("AI_TRY_FOLDER"), http.clone()).from(&at("AI_TRY_FROM"), 1 << 30);
        let keepers = Arc::new(Keepers {
            iogridd: at("AI_TRY_IOGRIDD").into(),
            files: files.clone(),
            measured: Mutex::default(),
            marks: {
                let boot = look::boot().await;
                assert!(!boot.is_empty(), "this Mac does not say its boot session");
                Marks::open(files.folder().join("../ai-marks"), "try", &boot).unwrap()
            },
        });
        let mac = Arc::new(iogrid_workload_ai::place::Alone);
        let place = Arc::new(AiPlace::new(keepers.clone(), mac, 0));
        let ready = GetReady {
            files,
            keepers,
            place: place.clone(),
            service: (http, address),
            words: Arc::new(Words::new(|text| {
                if !text.contains('%') {
                    println!("STATUS {}", text.replace('\n', " | "));
                }
            })),
            allowed: Arc::new(Allowed::default),
            told: Mutex::default(),
            graphics: Mutex::default(),
            wants: Mutex::default(),
        };
        let mut faults = BTreeMap::new();
        println!("WENT {:?}, {faults:?}", ready.once(&mut faults).await);

        let models = place.could_take();
        println!("OFFERED {models:?}");
        for name in ready.wants.lock().iter() {
            assert!(models.contains(&name.as_str()), "{name} is missing");
        }
        for (n, name) in models.into_iter().enumerate() {
            let model = iogrid_workload_ai::list::find(name).unwrap();
            let order = serde_json::from_value(serde_json::json!({
                "run_id": format!("{n:032x}"), "program_id": "p", "copy": 1, "image": model.image(),
                "processor": "arm64", "cpus": 1, "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0,
                "port": 8080, "ready": "/health",
            }));
            let order: iogrid_workload_program::Order = order.unwrap();
            place.prepare(&order).await.unwrap();
            place.start(&order).await.unwrap();
            let call = |whose: &str, line: &str, form: &str, body: Vec<u8>| {
                let (place, run) = (place.clone(), order.run_id.clone());
                let head = format!(
                    "{line} HTTP/1.1\r\nHost: x\r\nIogrid-For: {whose}\r\nConnection: close\r\nContent-Type: {form}\r\nContent-Length: {}\r\n\r\n",
                    body.len()
                );
                async move {
                    let mut way = place.connect(&run, 8080).await.ok()?;
                    way.write_all(&[head.as_bytes(), &body].concat())
                        .await
                        .ok()?;
                    let mut answer = Vec::new();
                    way.read_to_end(&mut answer).await.ok()?;
                    Some(answer)
                }
            };
            let began = std::time::Instant::now();
            loop {
                let health = call("a", "GET /health", "text/plain", Vec::new()).await;
                if health.is_some_and(|a| a.starts_with(b"HTTP/1.1 200")) {
                    break;
                }
                assert!(
                    began.elapsed() < Duration::from_secs(300),
                    "{name} is not ready"
                );
                tokio::time::sleep(Duration::from_millis(500)).await;
            }
            println!("{name} is ready after {:?}", began.elapsed());
            let json = "application/json";
            let (form, body) = match model.kind {
                Kind::Transcription => {
                    let sound = std::fs::read(ready.files.pack().join("sample.wav")).unwrap();
                    let head = "--e\r\nContent-Disposition: form-data; name=\"file\"; filename=\"s\"\r\n\r\n";
                    let body = [head.as_bytes(), &sound, b"\r\n--e--\r\n"].concat();
                    ("multipart/form-data; boundary=e", body)
                }
                Kind::Speech => {
                    let asks =
                        serde_json::json!({"input": "Good evening.", "voice": model.voices[0]});
                    (json, asks.to_string().into_bytes())
                }
                Kind::Chat => {
                    let asks = r#"{"max_tokens":40,"messages":[{"role":"user","content":"Name three rivers of Europe. Only the names."}]}"#;
                    (json, asks.as_bytes().to_vec())
                }
            };
            // The second call of a customer finds the program warm. The first one of another customer waits until a fresh
            // one is loaded: ten seconds, because the other one may come back, and then as long as that takes.
            for whose in ["a", "a", "b"] {
                let began = std::time::Instant::now();
                let line = format!("POST {}", model.kind.path());
                let answer = call(whose, &line, form, body.clone()).await.unwrap();
                let words = String::from_utf8_lossy(&answer);
                let shown: String = words
                    .chars()
                    .filter(|c| !c.is_control())
                    .take(900)
                    .collect();
                println!(
                    "{name} answers {whose} after {:?} with {} bytes: {shown}",
                    began.elapsed(),
                    answer.len()
                );
                assert!(answer.starts_with(b"HTTP/1.1 200"));
                let scratch = ready.files.scratch(order.run_id.as_str());
                for one in std::fs::read_dir(scratch).unwrap() {
                    let one = one.unwrap();
                    println!("IN ITS FOLDER {:?} {:?}", one.file_name(), one.file_type());
                    assert!(
                        !one.file_type().unwrap().is_file() || one.metadata().unwrap().len() == 0
                    );
                }
            }
            place
                .stop(&order.run_id, Duration::from_secs(5))
                .await
                .unwrap();
            println!("{name} ended: {:?}", place.ended(&order.run_id).await);
            place.clean(&order.run_id).await.unwrap();
        }
        assert!(place.leftovers().await.unwrap().is_empty());
    }
}
