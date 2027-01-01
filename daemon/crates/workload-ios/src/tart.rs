//! A fresh Tart VM for each build, deleted afterwards.

use std::collections::{BTreeMap, BTreeSet};
use std::net::Ipv4Addr;
use std::path::Path;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::Duration;

use tokio::process::{Child, Command};
use tokio::time::Instant;
use uuid::Uuid;

use crate::ended::{self, End};
use crate::images::{vms_of_builds, Image, Images, Job};
use crate::logs::{Logs, Masker};
use crate::mac::{self, Blocked};
use crate::place::Place;
use crate::platform::Platform;
use crate::vm_host::{Order, Running};
use crate::Settings;

/// A macOS guest does not start with fewer.
pub(crate) const FEWEST_CPUS: usize = 4;
pub(crate) const CLONE_LIMIT: Duration = Duration::from_secs(600);
pub(crate) const COMMAND_LIMIT: Duration = Duration::from_secs(60);
const EXEC_LIMIT: Duration = Duration::from_secs(20);
/// Seconds a VM gets to shut down before Tart kills it.
pub(crate) const STOP_GRACE: &str = "5";
/// How long the VM of an image that was made may take to shut down by itself.
const END_LIMIT: Duration = Duration::from_secs(180);
/// The longest pause before something that failed is tried again.
const LONGEST_PAUSE: Duration = Duration::from_secs(1800);
/// The same for an image that does not start while others do.
const LONGEST_PAUSE_OF_IMAGE: Duration = Duration::from_secs(8 * 3600);

/// Times, and one size, that a test makes short.
#[derive(Debug, Clone, Copy)]
pub(crate) struct Limits {
    /// Until a VM answers.
    pub(crate) boot: Duration,
    /// Between two tries of the same thing.
    pub(crate) pause: Duration,
    /// Between two questions for new builds.
    pub(crate) poll: Duration,
    /// Between two looks at this Mac.
    pub(crate) check: Duration,
    /// Between two looks at its cable and its lid.
    pub(crate) power: Duration,
    /// Between two looks at its VPN while something runs in a virtual machine.
    pub(crate) vpn: Duration,
    /// Between two looks at the free space while a build or a job runs. A build can write
    /// more than a GB in a second.
    pub(crate) space: Duration,
    /// For one of these looks. While none brings an answer, nobody watches the disk.
    pub(crate) look: Duration,
    /// Before the first trial of what failed; the next pauses are longer.
    pub(crate) again: Duration,
    /// For so long a simulated iPhone may name no programs after its first start. The
    /// program that shows an app in the browser waits as long.
    pub(crate) names: Duration,
    /// The command that puts the libraries of iOS together.
    pub(crate) libraries: Duration,
    /// The first start of an iPhone.
    pub(crate) first_start: Duration,
    /// All that the virtual machines of a new image may take while there is an older one:
    /// they stand in the way of builds.
    pub(crate) renewal: Duration,
    /// The look into a ready-made image. No build runs beside it either.
    pub(crate) look_into: Duration,
    /// A download that brings nothing for so long has broken off.
    pub(crate) stall: Duration,
    /// How long the service may be away when it has all files of a build and only the
    /// statement about them is missing.
    pub(crate) statement: Duration,
    /// How long the files of a build that has failed may take, also beyond the limit of the
    /// build. The next one waits for this Mac meanwhile, and workloads-svc gives a build up
    /// that is not reported 20 minutes after its limit.
    pub(crate) files: Duration,
    /// How long the programs of Apple may take to say which ones they are. The first call in
    /// a new VM is slow, and the customer's command would wait for it otherwise.
    pub(crate) measure: Duration,
    /// So many bytes of a source wait in the memory of this program until the VM is there.
    /// The rest of a larger one comes after that.
    pub(crate) ahead: usize,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            boot: Duration::from_secs(600),
            pause: Duration::from_secs(2),
            poll: Duration::from_secs(10),
            check: Duration::from_secs(60),
            power: Duration::from_secs(30),
            vpn: Duration::from_secs(3),
            space: Duration::from_secs(1),
            look: Duration::from_secs(5),
            again: Duration::from_secs(60),
            names: Duration::from_secs(120),
            // It took 54 to 80 seconds.
            libraries: Duration::from_secs(300),
            // 48 to 53 seconds with the libraries, and 422 without them.
            first_start: Duration::from_secs(900),
            // About seven minutes are expected.
            renewal: Duration::from_secs(1800),
            // Less than a minute is expected. The VM alone may take ten.
            look_into: Duration::from_secs(900),
            stall: Duration::from_secs(600),
            statement: Duration::from_secs(120),
            files: Duration::from_secs(300),
            measure: Duration::from_secs(60),
            // The program that shows a phone and its apps have 5 to 60 MB.
            ahead: 64 * 1024 * 1024,
        }
    }
}

/// What this Mac has for builds. The service gives it only what fits.
#[derive(Debug, Default)]
pub(crate) struct Offer {
    /// The images that are here, in the words of the service. A build that needs another
    /// one waits for a Mac that has it: no build waits here for a download of 70 GB.
    pub(crate) images: Vec<String>,
    /// Why there are no others.
    pub(crate) cannot_fetch: Option<String>,
    /// Images with which no VM starts here, while the Mac can do it with others.
    pub(crate) cannot_start: Vec<String>,
    /// The same with the reasons, for the owner.
    pub(crate) broken: Vec<String>,
    /// Why a simulator starts later in a build than it could, and why there is no Android
    /// phone, for the owner.
    pub(crate) slow: Vec<String>,
}

/// Why this Mac can build nothing now.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum NotReady {
    /// It is getting ready by itself: an image is on its way.
    Preparing(String),
    Trouble(String),
    /// See [`mac::has_vpn`].
    VpnIsOn,
}

/// What others hear while the owner's VPN is on. That he uses one is his own business.
pub(crate) const NO_INTERNET: &str = "a virtual machine has no internet on this Mac now";

impl NotReady {
    pub(crate) fn why(&self) -> &str {
        match self {
            Self::Preparing(why) | Self::Trouble(why) => why,
            Self::VpnIsOn => {
                "the VPN of this Mac is on, and a virtual machine has no internet then; \
                 it goes on when you switch the VPN off"
            }
        }
    }

    /// The same for the service and the customer.
    pub(crate) fn for_others(&self) -> &str {
        match self {
            Self::VpnIsOn => NO_INTERNET,
            other => other.why(),
        }
    }
}

impl From<String> for NotReady {
    fn from(why: String) -> Self {
        Self::Trouble(why)
    }
}

impl From<NotReady> for String {
    fn from(why: NotReady) -> Self {
        match why {
            NotReady::Preparing(why) | NotReady::Trouble(why) => why,
            NotReady::VpnIsOn => why.why().into(),
        }
    }
}

/// Something that failed on this Mac, and when it is tried again.
#[derive(Debug)]
struct Trouble {
    why: String,
    pause: Duration,
    again: Instant,
}

impl Trouble {
    /// The first pause is `first`, and each one after it twice as long.
    fn new(why: &str, last: Option<&Self>, first: Duration, longest: Duration) -> Self {
        let pause = last.map_or(first, |t| (t.pause * 2).min(longest));
        Self {
            why: why.to_string(),
            pause,
            again: Instant::now() + pause,
        }
    }
}

/// An image with which the last VM did not start.
#[derive(Debug)]
struct Failed {
    trouble: Trouble,
    times: u32,
}

/// What the VMs that this program has started say about the Mac and about each image.
#[derive(Debug, Default)]
struct Starts {
    /// Images with which one has started, by the names of their folders.
    good: BTreeSet<String>,
    /// This Mac begins no build with these. Only a trial that works takes one out: a
    /// customer's build is not there to find it out.
    failed: BTreeMap<String, Failed>,
    /// No VM starts at all, as far as can be seen. Only one that starts clears it: a Mac
    /// that takes builds and cannot begin them would use up the whole queue.
    none: Option<Trouble>,
    /// As long as no VM with macOS has ever started here: why, empty before one has failed, and
    /// when the next one is tried. It says nothing about Android.
    first: Option<Trouble>,
    /// How often each image was tried for that, by the names of their folders.
    first_tries: BTreeMap<String, u32>,
}

/// How large a VM is.
#[derive(Debug, Clone, Copy)]
pub(crate) struct Size {
    /// 0 when nobody has said it: as many as this Mac gives to one VM.
    pub(crate) cpus: u32,
    pub(crate) memory_mib: u64,
}

#[derive(Debug)]
pub(crate) struct Tart {
    pub(crate) images: Images,
    starts: Mutex<Starts>,
    /// This program has looked what an earlier run of it left. No build starts before
    /// that.
    looked: tokio::sync::Mutex<bool>,
}

/// The name of a VM in which something is built or tried. When whoever has it goes away
/// without having deleted the VM, [`Tart::sweep`] does that.
#[derive(Debug)]
pub(crate) struct VmName {
    name: String,
    left: Arc<Mutex<BTreeSet<String>>>,
}

impl VmName {
    pub(crate) fn as_str(&self) -> &str {
        &self.name
    }

    /// The VM is gone.
    pub(crate) fn forget(mut self) {
        self.name.clear();
    }
}

impl Drop for VmName {
    fn drop(&mut self) {
        if !self.name.is_empty() {
            lock(&self.left).insert(std::mem::take(&mut self.name));
        }
    }
}

/// The VM of one build. It is deleted by [`Tart::remove`], in every case.
pub(crate) struct Vm {
    name: VmName,
    run: Option<Running>,
    /// What it may not reach.
    blocked: Option<Blocked>,
    /// Do not wait until it has shut down: it fills the disk of the Mac.
    pub(crate) at_once: bool,
    /// See [`Images::place_for_a_build`].
    _place: Option<crate::images::Lock>,
    /// See [`mac::awake`].
    _awake: Option<Child>,
}

impl Tart {
    pub(crate) fn new(settings: &Settings) -> Self {
        Self {
            images: Images::new(settings),
            starts: Mutex::default(),
            looked: tokio::sync::Mutex::new(false),
        }
    }

    /// The VM for a build. It is not there yet.
    pub(crate) fn vm(&self, platform: Platform, build: Uuid) -> Vm {
        Vm {
            name: self.images.vm_name(platform, build),
            run: None,
            blocked: None,
            at_once: false,
            _place: None,
            _awake: None,
        }
    }

    /// Can a VM be started on this Mac, whatever is in it?
    pub(crate) async fn can_start(&self) -> Result<(), NotReady> {
        let tools = &self.images.tools;
        mac::protection(tools)?;
        mac::versions(tools).await?;
        self.images.starter.ready()?;
        // Before the look at the free space, which old VMs take.
        self.sweep().await
    }

    /// An error says why no VM can start now.
    pub(crate) async fn ready(&self) -> Result<Offer, NotReady> {
        self.can_start().await?;
        let here = self.images.offered_now().await;
        let job = self.images.job();
        // While an image is made that takes the memory, and it is what the owner has to read. So
        // does a phone that runs: whoever waits for the next one waits for the end of that phone.
        if job.is_none() && vms_of_builds(&self.images.home).is_empty() {
            self.images.owner_has_memory().await?;
        }
        if here.is_empty() {
            return Err(self.without_image(job).await);
        }
        let (free, needed) = (self.free_gb().await?, self.images.min_free_gb);
        if free < needed {
            return Err(mac::too_little_space(free, needed).into());
        }
        self.images.outside.for_a_build()?;
        // Only a look: each build takes a place of its own.
        self.images.place_for_a_build()?;
        let failed = here
            .iter()
            .filter_map(|i| Some((i, String::from(self.trouble_with(i)?))));
        let failed: Vec<(&Image, String)> = failed.collect();
        // The owner who has switched on both reads why only one of them works.
        let mut lacks = None;
        for platform in self.images.platforms.iter().copied() {
            if job.is_none() && !here.iter().any(|i| i.record.platform == platform) {
                lacks = lacks.or(self.images.wanted(platform).await.err());
            }
        }
        let only = || "this Mac has only these images".into();
        Ok(Offer {
            images: self.images.names_of(&here),
            cannot_fetch: Some(job.or(lacks).unwrap_or_else(only)),
            cannot_start: self.images.names_of(failed.iter().map(|(i, _)| *i)),
            broken: self.broken(&here, &failed),
            slow: here.iter().filter_map(|i| i.record.slow_words()).collect(),
        })
    }

    /// What the owner reads about the images that have `failed` of those that are `here`.
    fn broken(&self, here: &[Image], failed: &[(&Image, String)]) -> Vec<String> {
        let for_the_iphone = |i: &Image| i.record.platform == Platform::Ios;
        let works = |i: &Image| !failed.iter().any(|(f, _)| f.name == i.name);
        if !here.iter().any(|i| for_the_iphone(i) && works(i)) {
            if let Some((_, why)) = failed.iter().find(|(i, _)| for_the_iphone(i)) {
                return vec![format!("no iPhone builds: {why}")];
            }
        }
        let words = |(i, why): &(&Image, String)| {
            let names = self.images.names_of([*i]).join(", ");
            format!("none starts with {names}: {why}")
        };
        failed.iter().map(words).collect()
    }

    /// Why there is no image at all, for the first platform that has a reason. The Mac is
    /// getting ready if one of them can have its image.
    async fn without_image(&self, job: Option<String>) -> NotReady {
        let none = |why| format!("this Mac has no image yet: {why}");
        if let Some(job) = job {
            return NotReady::Preparing(none(job));
        }
        let mut trouble = None;
        for platform in self.images.platforms.iter().copied() {
            let why = match self.images.pausing(platform).pop() {
                Some(why) => why,
                None => match self.images.wanted(platform).await {
                    Err(why) => why,
                    Ok(_) => return NotReady::Preparing(none("it begins to get one".into())),
                },
            };
            trouble.get_or_insert(why);
        }
        NotReady::Trouble(none(trouble.unwrap_or_default()))
    }

    async fn free_gb(&self) -> Result<u64, String> {
        mac::free_gb(&self.images.tools.df, &self.images.home, mac::ASK).await
    }

    /// The image that this Mac should get now, if it can.
    pub(crate) async fn job(&self) -> Option<Job> {
        let images = &self.images;
        if images.job().is_some() || self.can_start().await.is_err() {
            return None;
        }
        if images.owner_has_memory().await.is_err() {
            return None;
        }
        for platform in images.platforms.iter().copied() {
            // What stands in the way of one is none of the other's business.
            let job = images.wanted(platform).await.ok().flatten();
            if let Some(job) = job.filter(|job| !images.pauses(job)) {
                return Some(job);
            }
        }
        // They would only fail while no VM starts here, and only builds for the iPhone have
        // something of them.
        if self.trouble().is_some() || !images.platforms.contains(&Platform::Ios) {
            return None;
        }
        images.to_better().await
    }

    /// Why this Mac starts no VM.
    pub(crate) fn trouble(&self) -> Option<String> {
        lock(&self.starts).none.as_ref().map(|t| t.why.clone())
    }

    /// Why it starts none with any image that it has: whatever is at fault, no order can
    /// begin here. The trials go on.
    pub(crate) fn trouble_with_all(&self) -> Option<NotReady> {
        let whys = self.images.offered().into_iter();
        let whys: Option<Vec<NotReady>> = whys.map(|i| self.trouble_with(&i)).collect();
        // One that failed says more than one that is still to be tried.
        let failed = |why: &NotReady| matches!(why, NotReady::Trouble(_));
        whys?.into_iter().max_by_key(failed)
    }

    /// Why it starts none with this image. As long as no VM with macOS has started here, it
    /// begins no build for the iPhone to find that out.
    pub(crate) fn trouble_with(&self, image: &Image) -> Option<NotReady> {
        let first = {
            let starts = lock(&self.starts);
            if let Some(failed) = starts.failed.get(&image.name) {
                return Some(NotReady::Trouble(failed.trouble.why.clone()));
            }
            starts.first.as_ref().map(|t| t.why.clone())
        };
        if !self.is_first(image) {
            return None;
        }
        let tried = first.filter(|why| !why.is_empty());
        Some(match tried.or_else(|| self.images.why_not_seen(image)) {
            Some(why) => NotReady::Trouble(why),
            None => NotReady::Preparing(
                "it tries whether a virtual machine with macOS starts on this Mac".into(),
            ),
        })
    }

    /// Whether a VM with this image would be the first one with macOS on this Mac.
    fn is_first(&self, image: &Image) -> bool {
        image.record.platform == Platform::Ios && !self.images.has_started_macos()
    }

    /// An image that has to show whether a VM with macOS starts here, when it is time for one:
    /// each time another one, for one of them may be broken.
    fn first(&self) -> Option<Image> {
        let mut there = self.images.offered();
        there.retain(|i| self.is_first(i));
        let starts = lock(&self.starts);
        let waits = |t: &Trouble| Instant::now() < t.again;
        if starts.first.as_ref().is_some_and(waits) {
            return None;
        }
        let tries = |i: &Image| starts.first_tries.get(&i.name).copied();
        there.into_iter().min_by_key(tries)
    }

    /// The image for a trial start, when it is time for one. When no VM starts, it is
    /// each time another one of all that are here: a broken image must not stop all
    /// builds.
    pub(crate) fn trial(&self) -> Option<Image> {
        let now = Instant::now();
        let first = self.first();
        let due = {
            let starts = lock(&self.starts);
            match &starts.none {
                Some(t) => now >= t.again,
                None => first.is_some() || starts.failed.values().any(|f| now >= f.trouble.again),
            }
        };
        if !due {
            return None;
        }
        let there = self.images.offered();
        let mut starts = lock(&self.starts);
        let Starts {
            good,
            failed,
            none,
            first: last,
            first_tries,
        } = &mut *starts;
        // One that is gone says nothing any more.
        failed.retain(|name, _| there.iter().any(|i| i.name == *name));
        let Some(none) = none else {
            if let Some(image) = first {
                let again = self.images.limits.again;
                let last = last.get_or_insert_with(|| Trouble::new("", None, again, again));
                last.again = now + last.pause;
                *first_tries.entry(image.name.clone()).or_default() += 1;
                return Some(image);
            }
            let (name, f) = failed.iter_mut().find(|(_, f)| now >= f.trouble.again)?;
            f.trouble.again = now + f.trouble.pause;
            return there.into_iter().find(|i| i.name == *name);
        };
        none.again = now + none.pause;
        // One that has started a VM comes before one of which nothing is known.
        let image = there.into_iter().min_by_key(|image| {
            let (unknown, f) = (!good.contains(&image.name), failed.get(&image.name));
            let times = f.map_or(0, |f| f.times) + u32::from(unknown);
            (times, unknown, f.map(|f| f.trouble.again))
        });
        if image.is_none() {
            // Nothing is left to try, so the next build has to show it.
            starts.none = None;
        }
        image
    }

    /// Clone the image, start the VM and wait until it answers.
    pub(crate) async fn start(
        &self,
        image: &Image,
        size: Size,
        vm: &mut Vm,
        logs: &Logs,
    ) -> Result<Place, String> {
        let tools = &self.images.tools;
        let ports = mac::versions(tools).await?;
        let outside = self.images.outside.for_a_build()?;
        let blocked = mac::blocked(&tools.ifconfig, &outside, ports).await?;
        vm._place = Some(self.images.place_for_a_build()?);
        vm._awake = mac::awake(tools);
        let place = self.boot(image, size, vm, &blocked, logs).await;
        vm.blocked = Some(blocked);
        match &place {
            Ok(_) => {
                let mut starts = lock(&self.starts);
                starts.good.insert(image.name.clone());
                starts.failed.remove(&image.name);
                starts.none = None;
            }
            Err(why) => {
                let only = self.images.offered().iter().all(|i| i.name == image.name);
                self.did_not_start(&image.name, why, only, self.is_first(image));
            }
        }
        place
    }

    /// Ends when this home has an address that the running `vm` may reach: its rules stay
    /// those of its start.
    pub(crate) async fn home_moves(&self, vm: &Vm) -> String {
        let covered = |a: &Ipv4Addr| vm.blocked.as_ref().is_some_and(|b| b.covers(*a));
        loop {
            tokio::time::sleep(self.images.limits.space).await;
            let now = self.images.outside.addresses().unwrap_or_default();
            if self.images.outside.needed && !now.iter().all(covered) {
                return "the home of this Mac got another address on the internet".into();
            }
        }
    }

    /// The image or the Mac? The next trials tell, with other images. If this is the
    /// `only` one here, that cannot be told, and the Mac goes on with builds for others.
    /// `is_first`: none with macOS has ever started here.
    fn did_not_start(&self, image: &str, why: &str, only: bool, is_first: bool) {
        tracing::warn!(image, why, "a virtual machine did not start");
        let mut starts = lock(&self.starts);
        let first = self.images.limits.again;
        if is_first && starts.none.is_none() {
            let last = starts.first.as_ref().filter(|t| !t.why.is_empty());
            starts.first = Some(Trouble::new(why, last, first, LONGEST_PAUSE));
            return;
        }
        let last = starts.failed.get(image);
        let failed = Failed {
            trouble: Trouble::new(why, last.map(|f| &f.trouble), first, LONGEST_PAUSE_OF_IMAGE),
            times: last.map_or(0, |f| f.times) + 1,
        };
        let may_be_the_image = last.is_some() || only && !starts.good.contains(image);
        if starts.none.is_some() || !may_be_the_image {
            let none = Trouble::new(why, starts.none.as_ref(), first, LONGEST_PAUSE);
            starts.none = Some(none);
        }
        starts.failed.insert(image.to_string(), failed);
    }

    async fn boot(
        &self,
        image: &Image,
        size: Size,
        vm: &mut Vm,
        blocked: &Blocked,
        logs: &Logs,
    ) -> Result<Place, String> {
        let images = &self.images;
        let name = vm.name.as_str();
        {
            let _nobody_deletes_it = images.copying.read().await;
            let image = images.as_it_is_now(image);
            images.mark_used(&image);
            let clone = ["clone", &image.name, name];
            images.call(&clone, CLONE_LIMIT).await?;
        }
        let most = images.cpus.max(FEWEST_CPUS);
        let cpus = match size.cpus as usize {
            0 => most,
            asked => asked.clamp(FEWEST_CPUS, most),
        };
        let (cpus, memory) = (cpus.to_string(), size.memory_mib.to_string());
        let set = ["set", name, "--memory", &memory, "--cpu", &cpus];
        images.call(&set, COMMAND_LIMIT).await?;

        logs.say("starting the virtual machine");
        let run = vm.run.insert(images.run_vm(name, blocked, None).await?);
        images.boots(name, run).await
    }

    /// Delete the VM of a build that is over, however it ended.
    pub(crate) async fn remove(&self, vm: Vm) {
        let images = &self.images;
        let grace = if vm.at_once { "0" } else { STOP_GRACE };
        let name = vm.name.as_str();
        let deleted = images.delete_vm(&images.home, name, vm.run, grace).await;
        match deleted {
            Ok(()) => vm.name.forget(),
            Err(_) => tracing::error!(vm = name, "no new build until this VM is deleted"),
        }
    }

    /// Delete the VMs of builds that are over: those of an earlier run of this
    /// program, which was killed or ended with the Mac, and those that could not
    /// be deleted at once. Only names that this program gives.
    pub(crate) async fn sweep(&self) -> Result<(), NotReady> {
        let images = &self.images;
        let mut looked = self.looked.lock().await;
        if !*looked {
            // While an image is made, a VM of that name may belong to it.
            let _nobody_makes_one = images.place_for_a_build()?;
            images.sweep().await;
            // A VM outlives a program that is killed. The next job goes on with its disk.
            for making in [Platform::Ios.making(), Platform::Android.making()] {
                if images.vm(making).exists() {
                    images.stop(making).await;
                }
            }
            lock(&images.left).extend(vms_of_builds(&images.home));
            *looked = true;
        }
        loop {
            let Some(name) = lock(&images.left).first().cloned() else {
                return Ok(());
            };
            tracing::warn!(vm = %name, "deleting the VM of an old build");
            images
                .delete_vm(&images.home, &name, None, STOP_GRACE)
                .await?;
            lock(&images.left).remove(&name);
        }
    }
}

/// What builds and the making of an image do with VMs.
impl Images {
    pub(crate) fn vm_name(&self, platform: Platform, build: Uuid) -> VmName {
        VmName {
            name: format!("{}{build}", platform.prefix()),
            left: Arc::clone(&self.left),
        }
    }

    pub(crate) async fn call(&self, args: &[&str], limit: Duration) -> Result<String, String> {
        mac::output(&mut self.command(args), limit).await
    }

    fn command(&self, args: &[&str]) -> Command {
        let mut command = self.tools.tart_child(&self.home);
        command.args(args);
        command
    }

    /// Start a VM that cannot reach what `blocked` names. It may read `xcode`.
    pub(crate) async fn run_vm(
        &self,
        name: &str,
        blocked: &Blocked,
        xcode: Option<&Path>,
    ) -> Result<Running, String> {
        self.starter.start(&Order::new(name, blocked, xcode)).await
    }

    /// Wait until a VM answers, and give it what it needs before anything else, name servers
    /// above all: without them it finds nothing.
    pub(crate) async fn boots(&self, name: &str, run: &mut Running) -> Result<Place, String> {
        let place = self.answers(name, run).await?;
        let mut last = String::new();
        let no_secrets = Masker::default();
        let line = |_, l: &[u8]| last = String::from_utf8_lossy(l).trim().to_string();
        let platform = Platform::of_vm(name).unwrap_or_default();
        let (what, script) = platform.set_up(&self.linux);
        let set_up = place.run(&script, &no_secrets, line);
        let why = match tokio::time::timeout(COMMAND_LIMIT, set_up).await {
            Ok(Ok(0)) => {
                if platform == Platform::Ios {
                    self.macos_starts();
                }
                return Ok(place);
            }
            Ok(Ok(code)) => format!("exit {code}, {last}"),
            Ok(Err(e)) => e,
            Err(_) => "it was not ready in time".into(),
        };
        Err(format!("{what} of the virtual machine: {why}"))
    }

    async fn answers(&self, name: &str, run: &mut Running) -> Result<Place, String> {
        let until = Instant::now() + self.limits.boot;
        loop {
            if run.has_ended() {
                return Err(self.why_it_ended(name, run, ended::REPORT_LIMIT).await);
            }
            let place = Place::Vm {
                tools: Box::new(self.tools.clone()),
                home: self.home.clone(),
                name: name.to_string(),
            };
            if place.answers_now(EXEC_LIMIT).await {
                return Ok(place);
            }
            if Instant::now() > until {
                let limit = self.limits.boot.as_secs();
                return Err(format!(
                    "the virtual machine did not answer within {limit} s"
                ));
            }
            tokio::time::sleep(self.limits.pause).await;
        }
    }

    /// Why a VM has ended that nobody has stopped. Something is always said. For so long it waits for the report of
    /// a crash.
    pub(crate) async fn why_it_ended(
        &self,
        name: &str,
        run: &mut Running,
        waits: Duration,
    ) -> String {
        let (words, end) = (run.last_words(), run.end().await);
        let mut how: Vec<String> = end.iter().map(End::to_string).collect();
        if !self.macos_version.is_empty() {
            how.push(format!("macOS {}", self.macos_version));
        }
        // macOS writes it only after the end.
        let until = Instant::now() + waits;
        let crash = loop {
            let crash = ended::crash(&self.tools.reports, run.since);
            let may_come = matches!(crash, Ok(None)) && end.is_none_or(End::is_strange);
            if !may_come || Instant::now() >= until {
                break crash;
            }
            tokio::time::sleep(self.limits.pause).await;
        };
        tracing::warn!(
            vm = name,
            words,
            ?end,
            ?crash,
            "a virtual machine has ended"
        );
        match crash {
            Ok(crash) => how.extend(crash),
            Err(e) if e.kind() == std::io::ErrorKind::PermissionDenied => {
                how.push("its crash report cannot be read".into());
            }
            Err(_) => {}
        }
        explain(&words, &how.join("; "))
    }

    /// Stop a VM if it runs.
    pub(crate) async fn stop(&self, name: &str) {
        let args = ["stop", name, "--timeout", STOP_GRACE];
        let stopped = self.call(&args, COMMAND_LIMIT).await;
        tracing::debug!(vm = name, ?stopped, "stop");
    }

    /// Wait until a VM has shut down by itself.
    pub(crate) async fn ends(&self, name: &str, mut run: Running) {
        let ended = tokio::time::timeout(END_LIMIT, run.ended()).await;
        if ended.is_err() {
            tracing::warn!(vm = name, "it does not shut down by itself");
            let stop = ["stop", name, "--timeout", "30"];
            let _ = self.call(&stop, COMMAND_LIMIT).await;
            let _ = tokio::time::timeout(Duration::from_secs(5), run.ended()).await;
        }
    }

    /// Delete a VM of this program, running or not.
    pub(crate) async fn delete_vm(
        &self,
        home: &Path,
        name: &str,
        mut run: Option<Running>,
        grace: &str,
    ) -> Result<(), String> {
        let folder = home.join("vms").join(name);
        for attempt in 0..3 {
            if attempt > 0 {
                tokio::time::sleep(self.limits.pause).await;
            }
            // Tart does not delete a VM that runs. An error of these two says
            // nothing: what counts is whether the VM is still there.
            for args in [
                &["stop", name, "--timeout", grace][..],
                &["delete", name][..],
            ] {
                if args[0] == "delete" {
                    if let Some(mut run) = run.take() {
                        run.kill();
                        let _ = tokio::time::timeout(Duration::from_secs(5), run.ended()).await;
                    }
                }
                let mut command = self.tools.tart_child(home);
                let done = mac::output(command.args(args), COMMAND_LIMIT).await;
                tracing::debug!(vm = name, ?done, "{}", args[0]);
            }
            // Tart does not know one that is not whole, and leaves it.
            if folder.exists() && !folder.join("config.json").exists() {
                let _ = crate::images::remove(folder.clone()).await;
            }
            if !folder.exists() {
                return Ok(());
            }
            tracing::warn!(vm = name, "the VM is still there");
        }
        Err("the virtual machine of an old build cannot be deleted".into())
    }
}

/// What is in there is a whole at any time, so a panic elsewhere does not matter.
pub(crate) fn lock<T>(slot: &Mutex<T>) -> MutexGuard<'_, T> {
    slot.lock().unwrap_or_else(PoisonError::into_inner)
}

/// The service keeps so much of a reason.
const LONGEST_REASON: usize = 300;

/// No machine more can start on this Mac now. It may be one of its owner, and it passes.
pub(crate) const FULL: &str =
    "two virtual machines run on this Mac already, and Apple allows no more";

/// Tart's words for the three faults that the owner can do something about. For all others
/// also `how` it ended.
fn explain(words: &str, how: &str) -> String {
    let has = |parts: &[&str]| parts.iter().any(|p| words.contains(p));
    if has(&[
        "virtualMachineLimitExceeded",
        "maximum supported number",
        "exceeds the system limit",
    ]) {
        return FULL.into();
    }
    // See `vm_host`.
    if has(&[
        "HostKey",
        "host key",
        "Security Server",
        "generate keypair",
        "SecKeyCreateRandomKey",
    ]) {
        return "macOS gave the virtual machine no key for its hardware; run the install command \
                again"
            .into();
    }
    let mut last = crate::place::last_line(words.as_bytes());
    if last.is_empty() {
        last = "it said nothing".into();
    }
    let what = if has(&["softnet", "Softnet"]) {
        "the protection of the home network"
    } else {
        "the virtual machine"
    };
    // Tart's words can be long, and how it ended must not be lost behind them.
    let how: String = how.chars().take(LONGEST_REASON * 2 / 3).collect();
    let how = format!(" ({how})");
    let words = format!("{what} did not start: {last}");
    let left = LONGEST_REASON - how.chars().count();
    words.chars().take(left).collect::<String>() + &how
}
