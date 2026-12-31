//! The place on a Mac: a small Linux machine for each run, which is switched off and deleted after it
//! (docs/adr/0027). Its kernel is the wall between a customer's program and the Mac.
//!
//! The image is fetched here ([`images`]) and lies packed in one file; the machine gets a copy of that file as a
//! disk that it can only read, and unpacks it itself. It has no network. What it is asked and what it says goes
//! over its own socket ([`talk`]).
//!
//! The machines themselves belong to whoever has those for builds and phones on this Mac ([`Machines`],
//! `iogrid-workload-ios`), for they all share its memory.

use std::any::Any;
use std::collections::{BTreeSet, HashMap};
use std::convert::Infallible;
use std::future::pending;
use std::io;
use std::path::PathBuf;
use std::sync::{Arc, Weak};
use std::time::Duration;

use async_trait::async_trait;
use iogrid_program_machine::Start;
pub use iogrid_program_machine::LINES;
use iogrid_routing::EgressGuard;
use parking_lot::Mutex;
use tokio::sync::Notify;
use tokio::time::{sleep, timeout};

use crate::fetch::coming::Coming;
use crate::fetch::here;
use crate::fetch::registry::Internet;
use crate::limits::*;
use crate::order::{Offer, Order, Processor, RunId};
use crate::place::{Exit, Log, Place, Stream, Trouble};

mod images;
mod talk;

use images::Images;
use talk::Life;

/// The kernel of a machine needs so much beside its program, and a sixteenth.
const KERNEL_MIB: u32 = 192;
/// So many MiB of a packed image a slow Mac unpacks in a second.
const UNPACKED: u32 = 32;
/// An image that no run has needed for so long goes.
const KEPT: Duration = Duration::from_secs(24 * 3600);

/// How large a machine may be.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Size {
    /// Processors.
    pub cpus: u32,
    /// All of its memory.
    pub memory_mib: u32,
}

/// The machine of a run.
#[derive(Debug, Clone)]
pub struct Machine {
    /// Its processors and memory.
    pub size: Size,
    /// The file that it gets a copy of, as a disk that it can only read.
    pub archive: PathBuf,
    /// The size of its other disk, which is empty.
    pub data_mib: u32,
}

/// The place that a machine takes on this Mac. It is free again when this is dropped.
pub type Held = Box<dyn Any + Send + Sync>;

/// What starts and deletes the machines.
#[async_trait]
pub trait Machines: Send + Sync + 'static {
    /// How large a machine for a program may be now, beside what else runs on this Mac. An error is a sentence
    /// for the owner that says why there can be none.
    async fn free(&self) -> Result<Size, String>;
    /// Takes a place with so much memory. ioGrid's own models leave for that, and a build does not.
    async fn enter(&self, memory_mib: u32) -> Option<Held>;
    /// Makes the machine of a run and switches it on. Whatever becomes of that, [`Machines::delete`] takes it
    /// away.
    async fn start(&self, run: &RunId, machine: &Machine) -> Result<Box<dyn Runs>, String>;
    /// Switches the machine of a run off and leaves nothing of it. Without one that is no error.
    async fn delete(&self, run: &RunId) -> Result<(), String>;
    /// Every run of which there is a machine, also from before a restart of this Mac.
    fn there(&self) -> Result<Vec<RunId>, String>;
    /// Where the machine of a run is reached.
    fn socket(&self, run: &RunId) -> PathBuf;
}

/// A machine that is switched on. It goes off with this value.
#[async_trait]
pub trait Runs: Send {
    /// Waits until it is off, and says why, without a word of the program.
    async fn ended(&mut self) -> String;
}

/// See the top of this file.
pub struct Mac {
    machines: Arc<dyn Machines>,
    images: Arc<Images>,
    internet: Internet,
    processor: Processor,
    runs: Arc<Mutex<HashMap<RunId, Run>>>,
    /// The images on their way, by their digest.
    coming: Mutex<HashMap<PathBuf, Weak<Coming>>>,
    /// One run is taken at a time, so that two that come at once never get the same place.
    choosing: tokio::sync::Mutex<()>,
    keep_free_mib: u32,
    to_begin_mib: u32,
    patience: Duration,
}

/// What a run has, from the moment that its image is fetched until it is cleaned.
struct Run {
    image: String,
    /// Still to come: its image, and what it writes.
    disk_mib: u32,
    /// `None`: it is here.
    coming: Option<Arc<Coming>>,
    /// Another program gets its space.
    gives_way: Arc<Notify>,
    /// Its place on this Mac. A late one has none.
    held: Option<Held>,
    life: Option<Arc<Life>>,
}

impl Run {
    /// What it holds is on offer. See [`crate::fetch::coming`].
    fn is_late(&self) -> bool {
        self.coming.as_ref().is_some_and(|c| c.late())
    }
}

/// The memory of a machine for a program with so much.
fn of_machine_mib(memory_mib: u32) -> u32 {
    let kernel = KERNEL_MIB + memory_mib.div_ceil(16);
    memory_mib.saturating_add(kernel)
}

/// The other way round.
fn of_program_mib(memory_mib: u32) -> u32 {
    some(i64::from(memory_mib.saturating_sub(KERNEL_MIB)) * 16 / 17)
}

/// Removes the image that was not used for longest, if no run needs it and none has for so long. No run begins to
/// meanwhile, for `runs` is locked. `false`: there is none.
fn forget_one(
    images: &Images,
    runs: &Mutex<HashMap<RunId, Run>>,
    unused_for: Duration,
) -> io::Result<bool> {
    let runs = runs.lock();
    let used: Vec<_> = runs.values().map(|r| r.image.clone()).collect();
    images.forget_one(&used, unused_for)
}

fn no_place() -> Trouble {
    here("its processors or its memory are not free any more")
}

impl Mac {
    /// The place, with its images in this folder. `home` says which addresses belong to this home. So many GB of the
    /// disk stay free: what builds need, and what the owner was told. An error is a sentence for the owner.
    pub fn new(
        machines: Arc<dyn Machines>,
        images: PathBuf,
        home: Arc<EgressGuard>,
        keep_free_gb: u64,
    ) -> Result<Self, String> {
        Self::with(machines, images, Internet::new(home)?, keep_free_gb)
    }

    fn with(
        machines: Arc<dyn Machines>,
        images: PathBuf,
        internet: Internet,
        keep_free_gb: u64,
    ) -> Result<Self, String> {
        let keep_free_mib = u32::try_from(keep_free_gb.saturating_mul(1024)).unwrap_or(u32::MAX);
        let processor = Processor::of_this_computer()
            .ok_or("ioGrid has no programs for the processor of this computer.")?;
        let at = images.display().to_string();
        Ok(Self {
            machines,
            images: Arc::new(Images::of(images).map_err(|e| format!("{at}: {e}"))?),
            internet,
            processor,
            runs: Arc::default(),
            coming: Mutex::default(),
            choosing: tokio::sync::Mutex::default(),
            keep_free_mib,
            // As far above it as on Linux, so that a program that has begun does not end soon.
            to_begin_mib: keep_free_mib.saturating_add(TO_BEGIN_MIB - KEEP_FREE_MIB),
            patience: PATIENCE,
        })
    }

    fn free_mib(&self) -> Result<u32, String> {
        free_mib(self.images.folder())
            .map_err(|e| format!("ioGrid cannot read how much space is free: {e}"))
    }

    /// What is left on the disk beside the runs that hold something, and beside the late ones too if `all`. Less
    /// than 0: more is promised than there is.
    fn left_mib(&self, all: bool) -> Result<i64, String> {
        let free = self.free_mib()?.saturating_add(self.images.coming_mib());
        let free = i64::from(free) - i64::from(self.keep_free_mib);
        let of_ours = i64::from(SPACE_MIB) - i64::from(self.images.all_mib());
        let runs = self.runs.lock();
        let held = runs.values().filter(|r| all || !r.is_late());
        Ok(free.min(of_ours) - held.map(|r| i64::from(r.disk_mib)).sum::<i64>())
    }

    /// Makes space for a run that has just been taken: first an image goes that nobody uses, then one that is
    /// late.
    fn make_space(&self, for_it: &RunId) -> Result<(), Trouble> {
        while self.left_mib(true).map_err(here)? < 0 {
            let one = forget_one(&self.images, &self.runs, Duration::ZERO).map_err(here)?;
            if !one && !self.one_gives_way(for_it) {
                return Err(here("there is not enough space for this image"));
            }
        }
        Ok(())
    }

    /// Ends the fetch of the run that is late for longest. `false`: there is none like that.
    fn one_gives_way(&self, for_it: &RunId) -> bool {
        let mut runs = self.runs.lock();
        let late = runs.iter().filter(|(id, r)| *id != for_it && r.is_late());
        let first = late.min_by_key(|(_, r)| r.coming.as_ref().map(|c| c.until()));
        let Some(id) = first.map(|(id, _)| id.clone()) else {
            return false;
        };
        tracing::info!(run = %id, %for_it, "a program whose image is late gives way");
        if let Some(run) = runs.remove(&id) {
            run.gives_way.notify_one();
        }
        true
    }

    /// The image of an order, on its way for one run or for several.
    fn coming(&self, archive: PathBuf) -> Arc<Coming> {
        let mut coming = self.coming.lock();
        coming.retain(|_, c| c.strong_count() > 0);
        if let Some(there) = coming.get(&archive).and_then(Weak::upgrade) {
            return there;
        }
        let new = Arc::new(Coming::new(self.patience));
        coming.insert(archive, Arc::downgrade(&new));
        new
    }

    /// Whether less is free than has to stay free, because somebody else has filled the disk. Before that is so, the
    /// images go that no run needs.
    fn is_full(&self) -> impl Fn() -> bool + Send + Sync + 'static {
        let (images, least) = (Arc::clone(&self.images), self.keep_free_mib);
        // A run has this itself, so it must not keep all of them.
        let runs = Arc::downgrade(&self.runs);
        move || {
            while free_mib(images.folder()).is_ok_and(|free| free < least) {
                let one = runs
                    .upgrade()
                    .map(|runs| forget_one(&images, &runs, Duration::ZERO));
                if !matches!(one, Some(Ok(true))) {
                    return true;
                }
            }
            false
        }
    }

    async fn unless_full(&self) -> Trouble {
        let is_full = self.is_full();
        while !is_full() {
            sleep(Duration::from_secs(1)).await;
        }
        here("the disk of this computer became full")
    }

    /// From when an image is late its run has no place: a build or another program can have it.
    async fn gives_back(&self, id: &RunId, coming: &Coming) -> Infallible {
        while !coming.late() {
            sleep(Duration::from_secs(1)).await;
        }
        if let Some(run) = self.runs.lock().get_mut(id) {
            run.held = None;
        }
        pending().await
    }

    /// Does this with a run that is here.
    fn with_run<T>(&self, id: &RunId, does: impl FnOnce(&mut Run) -> T) -> Result<T, Trouble> {
        self.runs.lock().get_mut(id).map(does).ok_or(Trouble::Gone)
    }

    fn life(&self, id: &RunId) -> Result<Arc<Life>, Trouble> {
        self.with_run(id, |run| run.life.clone())?
            .ok_or(Trouble::Gone)
    }
}

#[async_trait]
impl Place for Mac {
    fn name(&self) -> &'static str {
        "tart"
    }

    async fn offer(&self) -> Result<Offer, String> {
        let (free, least) = (self.free_mib()?, self.to_begin_mib);
        if free.saturating_add(self.images.all_mib()) < least {
            return Err(format!(
                "Programs need {} GB of free disk space, and this computer has {} GB.",
                least / 1024,
                free / 1024
            ));
        }
        let holds_one = self.runs.lock().values().any(|r| !r.is_late());
        let size = match self.machines.free().await {
            Ok(size) => size,
            // The owner reads what runs, and not why there is no second one.
            Err(_) if holds_one => Size::default(),
            Err(why) => return Err(why),
        };
        let memory_mib = of_program_mib(size.memory_mib);
        if memory_mib < LEAST_MEMORY_MIB && !holds_one {
            return Err("Too little memory is free on this computer for a program.".into());
        }
        let used: BTreeSet<_> = {
            let runs = self.runs.lock();
            runs.values().map(|r| r.image.clone()).collect()
        };
        let used = used.iter().map(|i| self.images.size_mib(i));
        let unused = self.images.all_mib().saturating_sub(used.sum());
        Ok(Offer {
            processor: self.processor,
            cpus: size.cpus,
            memory_mib,
            card_memory_mib: 0,
            disk_mib: some(self.left_mib(false)? + i64::from(unused)),
            // There is none in the machine, and none is ever made for it.
            internet: false,
            ai: Vec::new(),
            only_ends: false,
        })
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        if order.processor != self.processor {
            return Err(here("it has other processors"));
        }
        if order.internet {
            return Err(here("programs have no internet here"));
        }
        if order.card_memory_mib > 0 {
            return Err(here("programs have no graphics card here"));
        }
        let id = &order.run_id;
        let coming = self.coming(self.images.archive(&order.image)?);
        let gives_way = Arc::new(Notify::new());
        let memory_mib = of_machine_mib(order.memory_mib);
        {
            let _one = self.choosing.lock().await;
            let run = Run {
                image: order.image.clone(),
                disk_mib: needs_mib(order).saturating_sub(self.images.size_mib(&order.image)),
                coming: Some(Arc::clone(&coming)),
                gives_way: Arc::clone(&gives_way),
                held: None,
                life: None,
            };
            self.runs.lock().insert(id.clone(), run);
            self.make_space(id)?;
            let held = self.machines.enter(memory_mib).await.ok_or_else(no_place)?;
            self.with_run(id, |run| run.held = Some(held))?;
        }
        let fetched = async {
            let _one = coming.one.lock().await;
            if self.images.about(&order.image)?.is_none() {
                let fetch = self
                    .images
                    .fetch(&self.internet, self.processor, order, &coming);
                fetch.await?;
            }
            Ok::<_, Trouble>(())
        };
        tokio::select! {
            biased;
            () = gives_way.notified() => return Err(gave_way()),
            done = timeout(FETCH, fetched) => {
                done.map_err(|_| here("its image has not come within three hours"))??;
            }
            why = self.unless_full() => return Err(why),
            never = self.gives_back(id, &coming) => match never {},
        }
        let about = self.images.about(&order.image)?;
        let about = about.ok_or_else(|| here("its image is gone"))?;
        about.config()?.fits(self.processor)?;
        self.images.is_used(&order.image)?;

        let packed = self.images.size_mib(&order.image);
        let is_here = |run: &mut Run| {
            run.coming = None;
            run.disk_mib = needs_mib(order).saturating_sub(packed);
            run.held.is_some()
        };
        if self.with_run(id, is_here).map_err(|_| gave_way())? {
            return Ok(());
        }
        // It was late, and what it had was on offer since.
        let held = self.machines.enter(memory_mib).await.ok_or_else(gave_way)?;
        self.with_run(id, |run| run.held = Some(held))
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        let id = &order.run_id;
        let data_mib = self.with_run(id, |run| run.disk_mib)?;
        let about = self.images.about(&order.image)?;
        let about = about.ok_or_else(|| here("its image is gone"))?;
        let config = about.config()?;
        let command = config.command(order, &[])?;
        let env = command.env.into_iter();
        let start = Start {
            layers: about.layers,
            args: command.args,
            env: env.map(|(name, value)| format!("{name}={value}")).collect(),
            cwd: command.cwd,
            folders: config.folders()?,
            user: command.user,
            stop_signal: config.stop_signal(),
            memory_mib: order.memory_mib,
        };
        let machine = Machine {
            size: Size {
                cpus: order.cpus,
                memory_mib: of_machine_mib(order.memory_mib),
            },
            archive: self.images.archive(&order.image)?,
            data_mib,
        };
        let runs = self.machines.start(id, &machine).await.map_err(here)?;
        let unpacks = self.patience + Duration::from_secs((order.image_mib / UNPACKED).into());
        let socket = self.machines.socket(id);
        let life = Life::begin(runs, socket, start, unpacks, self.is_full()).await?;
        self.with_run(id, |run| run.life = Some(Arc::new(life)))
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let life = self.life(run)?;
        // A program that has ended is gone. A machine that has stopped before says why.
        let over = || match &*life.end.borrow() {
            None => None,
            Some(Ok(_)) => Some(Trouble::Gone),
            Some(Err(why)) => Some(here(why)),
        };
        if let Some(over) = over() {
            return Err(over);
        }
        let way = life.connect(port).await;
        way.map_err(|why| over().unwrap_or(why))
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        let mut end = self.life(run)?.end.clone();
        let end = end.wait_for(Option::is_some).await;
        let end = end.map_err(|_| Trouble::Gone)?.clone();
        end.ok_or(Trouble::Gone)?.map_err(here)
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        let life = self.life(run)?;
        let part = life.log.lock().from(from);
        Ok(part)
    }

    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble> {
        if let Ok(life) = self.life(run) {
            life.stop(grace).await;
        }
        Ok(())
    }

    async fn clean(&self, run: &RunId) -> Result<(), Trouble> {
        // The machine goes off with it.
        let life = self.with_run(run, |run| run.life.take());
        drop(life);
        self.machines.delete(run).await.map_err(here)?;
        // Only now its place is free.
        let mut runs = self.runs.lock();
        if let Some(run) = runs.remove(run) {
            // The time until its image goes begins now, if that has ever come.
            let _ = self.images.is_used(&run.image);
        }
        Ok(())
    }

    async fn tidy(&self) {
        let old = || forget_one(&self.images, &self.runs, KEPT);
        let done = loop {
            match old() {
                Ok(true) => tracing::info!("an image that nobody has used for a day is gone"),
                other => break other,
            }
        };
        if let Err(e) = done {
            tracing::warn!(error = %e, "an old image is not gone");
        }
        // Those that are left keep nothing from the owner and his builds, also when no program runs.
        self.is_full()();
    }

    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        let mut all = self.machines.there().map_err(here)?;
        all.extend(self.runs.lock().keys().cloned());
        all.sort();
        all.dedup();
        Ok(all)
    }
}

#[cfg(all(test, target_os = "linux"))]
mod tests;
