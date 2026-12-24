//! A fresh Tart VM for each build, deleted afterwards.

use std::collections::{BTreeMap, BTreeSet, HashSet};
use std::path::PathBuf;
use std::process::Stdio;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::process::{Child, Command};
use tokio::time::Instant;
use uuid::Uuid;

use crate::logs::Logs;
use crate::mac::{self, Tools};
use crate::place::{spawn, Place};
use crate::{ours, scripts, Settings, PREFIX};

/// Memory of a VM, in MB.
const MEMORY: &str = "8192";
/// A macOS guest does not start with fewer.
const FEWEST_CPUS: usize = 4;
/// Space an image with Xcode takes, in GB.
const IMAGE_GB: u64 = 50;
const PULL_LIMIT: Duration = Duration::from_secs(3 * 3600);
const CLONE_LIMIT: Duration = Duration::from_secs(600);
const COMMAND_LIMIT: Duration = Duration::from_secs(60);
const EXEC_LIMIT: Duration = Duration::from_secs(20);
/// Seconds a VM gets to shut down before Tart kills it.
const STOP_GRACE: &str = "5";
/// The longest pause before something that failed is tried again.
const LONGEST_PAUSE: Duration = Duration::from_secs(1800);
/// The same for an image that does not start while others do.
const LONGEST_PAUSE_OF_IMAGE: Duration = Duration::from_secs(8 * 3600);

/// Times that a test makes short.
#[derive(Debug, Clone, Copy)]
pub(crate) struct Limits {
    /// Until a VM answers.
    pub(crate) boot: Duration,
    /// Between two tries of the same thing.
    pub(crate) pause: Duration,
    /// Between two questions for new builds.
    pub(crate) poll: Duration,
    /// Between two looks at the free space while a build runs.
    pub(crate) space: Duration,
    /// Before the first trial of what failed; the next pauses are longer.
    pub(crate) again: Duration,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            boot: Duration::from_secs(600),
            pause: Duration::from_secs(2),
            poll: Duration::from_secs(10),
            space: Duration::from_secs(5),
            again: Duration::from_secs(60),
        }
    }
}

/// What this Mac has for builds. The service gives it only what fits.
#[derive(Debug, Default)]
pub(crate) struct Offer {
    /// The images that are here.
    pub(crate) images: Vec<String>,
    /// Why it cannot fetch another one.
    pub(crate) cannot_fetch: Option<String>,
    /// Images with which no VM starts here, while the Mac can do it with others.
    pub(crate) cannot_start: Vec<String>,
}

/// An image that this program has fetched.
#[derive(Debug)]
struct Fetched {
    /// When a build needed it last.
    used: u64,
    /// See [`Tart::copy_of`].
    copy: u64,
    name: String,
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
    /// See [`Tart::copy_of`].
    copy: u64,
}

/// What the VMs that this program has started say about the Mac and about each image.
#[derive(Debug, Default)]
struct Starts {
    /// Images with which one has started.
    good: BTreeSet<String>,
    /// This Mac begins no build with these. Only a trial that works takes one out: a
    /// customer's build is not there to find it out.
    failed: BTreeMap<String, Failed>,
    /// No VM starts at all, as far as can be seen. Only one that starts clears it: a Mac
    /// that takes builds and cannot begin them would use up the whole queue.
    none: Option<Trouble>,
}

#[derive(Debug)]
pub(crate) struct Tart {
    tools: Tools,
    limits: Limits,
    keep_images: usize,
    min_free_gb: u64,
    /// The file with the images that this program has fetched. Only these are ever
    /// deleted.
    fetched: PathBuf,
    /// Held while images come and go.
    images: tokio::sync::Mutex<()>,
    /// The images of the VMs that are there now.
    in_use: Mutex<Vec<String>>,
    /// The last image could not be fetched.
    no_image: Mutex<Option<Trouble>>,
    starts: Mutex<Starts>,
    /// VMs of builds that are over which still have to be deleted. `None` until
    /// this program has looked what an earlier run of it left. No build starts
    /// before that.
    old: tokio::sync::Mutex<Option<BTreeSet<String>>>,
}

/// The VM of one build. It is deleted by [`Tart::remove`], in every case.
pub(crate) struct Vm {
    name: String,
    image: Option<String>,
    run: Option<Child>,
}

impl Vm {
    pub(crate) fn new(build: Uuid) -> Self {
        Self {
            name: format!("{PREFIX}{build}"),
            image: None,
            run: None,
        }
    }
}

impl Tart {
    pub(crate) fn new(settings: &Settings) -> Self {
        Self {
            tools: settings.tools.clone(),
            limits: settings.limits,
            keep_images: settings.keep_images,
            min_free_gb: settings.min_free_gb,
            fetched: settings.state_dir.join("ios-images"),
            images: tokio::sync::Mutex::new(()),
            in_use: Mutex::default(),
            no_image: Mutex::default(),
            starts: Mutex::default(),
            old: tokio::sync::Mutex::new(None),
        }
    }

    /// An error says why no VM can start now.
    pub(crate) async fn ready(&self) -> Result<Offer, String> {
        let tools = self.tools.clone();
        tokio::task::spawn_blocking(move || mac::protection(&tools))
            .await
            .map_err(|e| e.to_string())??;
        // Before the look at the free space, which old VMs take.
        self.sweep().await?;
        if !mac::desktop_session(&self.tools).await {
            return Err(
                "nobody is logged in on the screen of this Mac, and macOS starts \
                        virtual machines only then"
                    .into(),
            );
        }
        let images = self.names("oci").await?;
        let free = self.free_gb().await?;
        let an_image = if images.is_empty() { IMAGE_GB } else { 0 };
        let needed = self.min_free_gb + an_image;
        if free < needed {
            return Err(mac::too_little_space(free, needed));
        }
        let cannot_fetch = self.cannot_fetch(&images, free);
        let cannot_start = lock(&self.starts).failed.keys().cloned().collect();
        Ok(Offer {
            images,
            cannot_fetch,
            cannot_start,
        })
    }

    async fn free_gb(&self) -> Result<u64, String> {
        mac::free_gb(&self.tools.df, &self.tools.tart_home).await
    }

    fn cannot_fetch(&self, there: &[String], free: u64) -> Option<String> {
        let Ok(_nobody_fetches) = self.images.try_lock() else {
            return Some("it is fetching another image".into());
        };
        let fetched = self.fetched_images(there);
        let trouble = lock(&self.no_image);
        if let Some(t) = trouble.as_ref().filter(|t| Instant::now() < t.again) {
            return Some(t.why.clone());
        }
        let in_use = lock(&self.in_use);
        let unused = fetched.iter().filter(|f| !in_use.contains(&f.name)).count();
        let needed = self.min_free_gb + IMAGE_GB;
        let most = free + unused as u64 * IMAGE_GB;
        (most < needed).then(|| mac::too_little_space(free, needed))
    }

    /// Why this Mac starts no VM.
    pub(crate) fn trouble(&self) -> Option<String> {
        lock(&self.starts).none.as_ref().map(|t| t.why.clone())
    }

    /// Why it starts none with this image.
    pub(crate) fn trouble_with(&self, image: &str) -> Option<String> {
        let starts = lock(&self.starts);
        starts.failed.get(image).map(|f| f.trouble.why.clone())
    }

    /// The image for a trial start, when it is time for one. When no VM starts, it is
    /// each time another one of all that are here, those of the owner too: a broken image
    /// must not stop all builds.
    pub(crate) async fn trial(&self) -> Option<String> {
        let now = Instant::now();
        let due = {
            let starts = lock(&self.starts);
            match &starts.none {
                Some(t) => now >= t.again,
                None => starts.failed.values().any(|f| now >= f.trouble.again),
            }
        };
        if !due {
            return None;
        }
        let mut there = self.names("oci").await.ok()?;
        let mut starts = lock(&self.starts);
        let Starts { good, failed, none } = &mut *starts;
        // One that is gone or was fetched again says nothing any more.
        failed.retain(|image, f| there.contains(image) && f.copy == self.copy_of(image));
        let Some(none) = none else {
            let (image, f) = failed.iter_mut().find(|(_, f)| now >= f.trouble.again)?;
            f.trouble.again = now + f.trouble.pause;
            return Some(image.clone());
        };
        none.again = now + none.pause;
        let mut places = HashSet::new();
        there.retain(|image| places.insert(self.real_place(image)));
        // One that has started a VM comes before one of which nothing is known.
        let image = there.into_iter().min_by_key(|image| {
            let (unknown, f) = (!good.contains(image), failed.get(image));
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
        image: &str,
        cpus: u32,
        vm: &mut Vm,
        logs: &Logs,
    ) -> Result<Place, String> {
        let blocked = mac::blocked(&self.tools.ifconfig).await?;
        self.fetch(image, vm, logs).await?;
        let place = self.boot(image, cpus, vm, &blocked, logs).await;
        match &place {
            Ok(_) => {
                let mut starts = lock(&self.starts);
                starts.good.insert(image.to_string());
                starts.failed.remove(image);
                starts.none = None;
            }
            Err(why) => {
                let there = self.names("oci").await;
                let same = |other: &String| self.real_place(other) == self.real_place(image);
                let only = there.is_ok_and(|there| there.iter().all(same));
                self.did_not_start(image, why, only);
            }
        }
        place
    }

    /// The image or the Mac? The next trials tell, with other images. If this is the
    /// `only` one here, that cannot be told, and the Mac goes on with builds for others.
    fn did_not_start(&self, image: &str, why: &str, only: bool) {
        tracing::warn!(image, why, "a virtual machine did not start");
        let mut starts = lock(&self.starts);
        let first = self.limits.again;
        let last = starts.failed.get(image);
        let failed = Failed {
            trouble: Trouble::new(why, last.map(|f| &f.trouble), first, LONGEST_PAUSE_OF_IMAGE),
            times: last.map_or(0, |f| f.times) + 1,
            copy: self.copy_of(image),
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
        image: &str,
        cpus: u32,
        vm: &mut Vm,
        blocked: &str,
        logs: &Logs,
    ) -> Result<Place, String> {
        self.call(&["clone", image, &vm.name], CLONE_LIMIT).await?;
        let mut set = vec!["set", vm.name.as_str(), "--memory", MEMORY];
        let cpus = cpus_for(cpus);
        if let Some(cpus) = &cpus {
            set.extend(["--cpu", cpus.as_str()]);
        }
        self.call(&set, COMMAND_LIMIT).await?;

        logs.say("starting the virtual machine");
        let last_words = Arc::new(Mutex::new(Vec::new()));
        vm.run = Some(self.run(&vm.name, blocked, &last_words)?);
        self.wait_for_boot(vm, &last_words).await?;

        let place = Place::Vm {
            tart: self.tools.tart.clone(),
            name: vm.name.clone(),
        };
        let line = |stream, l: &[u8]| logs.line(stream, l);
        let set_up = place.run(scripts::name_servers(), logs.masker(), line);
        match tokio::time::timeout(COMMAND_LIMIT, set_up).await {
            Ok(Ok(0)) => Ok(place),
            Ok(Ok(code)) => Err(format!("the network of the virtual machine: exit {code}")),
            Ok(Err(e)) => Err(format!("the network of the virtual machine: {e}")),
            Err(_) => Err("the network of the virtual machine was not ready in time".into()),
        }
    }

    /// Fetch the image if this Mac does not have it.
    async fn fetch(&self, image: &str, vm: &mut Vm, logs: &Logs) -> Result<(), String> {
        if !is_image(image) {
            return Err(format!("{image:?} is not the name of an image"));
        }
        let _one_at_a_time = self.images.lock().await;
        let there = self.names("oci").await?;
        let mut fetched = self.fetched_images(&there);
        if !there.iter().any(|t| t == image) {
            let pulled = self.pull(image, &mut fetched, logs).await;
            {
                let mut slot = lock(&self.no_image);
                let first = self.limits.again;
                let new = |why: &String| Trouble::new(why, slot.as_ref(), first, LONGEST_PAUSE);
                *slot = pulled.as_ref().err().map(new);
            }
            pulled?;
            fetched.push(Fetched {
                used: 0,
                copy: self.copy_of(image),
                name: image.to_string(),
            });
        }
        if let Some(entry) = fetched.iter_mut().find(|f| f.name == image) {
            let now = SystemTime::now().duration_since(UNIX_EPOCH);
            entry.used = now.map_or(0, |d| d.as_secs());
            self.store_images(&fetched)?;
        }
        vm.image = Some(image.to_string());
        lock(&self.in_use).push(image.to_string());
        Ok(())
    }

    /// Make room and fetch the image. Of the images that this program has fetched and no
    /// VM uses now, those that no build needed for longest have to go.
    async fn pull(
        &self,
        image: &str,
        fetched: &mut Vec<Fetched>,
        logs: &Logs,
    ) -> Result<(), String> {
        let needed = self.min_free_gb + IMAGE_GB;
        loop {
            let free = self.free_gb().await?;
            let room = free >= needed;
            // Before the pull, so that there is not one more than allowed.
            if room && fetched.len() < self.keep_images {
                break;
            }
            let unused = {
                let in_use = lock(&self.in_use);
                fetched.iter().position(|f| !in_use.contains(&f.name))
            };
            match unused {
                Some(n) => {
                    let old = fetched.remove(n).name;
                    self.call(&["delete", &old], COMMAND_LIMIT).await?;
                    tracing::info!(image = %old, "deleted an image to make room for another");
                }
                None if room => break,
                None => return Err(mac::too_little_space(free, needed)),
            }
        }
        logs.say(&format!("fetching the image {image}, once for this Mac"));
        self.call(&["pull", image], PULL_LIMIT).await?;
        Ok(())
    }

    /// The images of this program that are still there. An image that the owner has
    /// deleted, or fetched again himself, is not one of them any more.
    fn fetched_images(&self, there: &[String]) -> Vec<Fetched> {
        let mut images = self.stored_images();
        let all = images.len();
        images.retain(|f| there.contains(&f.name) && f.copy == self.copy_of(&f.name));
        if images.len() < all {
            if let Err(e) = self.store_images(&images) {
                tracing::warn!(error = %e, "cannot store which images are ours");
            }
        }
        images
    }

    /// The one that was not used for longest comes first.
    fn stored_images(&self) -> Vec<Fetched> {
        let text = std::fs::read_to_string(&self.fetched).unwrap_or_default();
        let read = |line: &str| {
            let mut words = line.splitn(3, ' ');
            Some(Fetched {
                used: words.next()?.parse().ok()?,
                copy: words.next()?.parse().ok()?,
                name: words.next()?.to_string(),
            })
        };
        let mut images: Vec<Fetched> = text.lines().filter_map(read).collect();
        images.sort_by_key(|f| f.used);
        images
    }

    fn store_images(&self, images: &[Fetched]) -> Result<(), String> {
        let line = |f: &Fetched| format!("{} {} {}\n", f.used, f.copy, f.name);
        let lines: String = images.iter().map(line).collect();
        std::fs::write(&self.fetched, lines).map_err(|e| format!("{}: {e}", self.fetched.display()))
    }

    /// Tells a copy of an image from one that is fetched later under the same name: the
    /// number of the link or folder in which Tart keeps it. 0 if it is not where it is
    /// expected.
    fn copy_of(&self, image: &str) -> u64 {
        mac::file_number(&self.place(image)).unwrap_or(0)
    }

    /// Where Tart keeps an image.
    fn place(&self, image: &str) -> PathBuf {
        let cache = self.tools.tart_home.join("cache/OCIs");
        // ghcr.io/a/b:tag is in ghcr.io/a/b/tag, and ghcr.io/a/b@sha256:1 in .../sha256:1.
        let (folder, name) = image.rsplit_once('/').unwrap_or(("", image));
        cache.join(folder).join(name.replacen(['@', ':'], "/", 1))
    }

    /// The same for all names of one image: Tart lists a tag and the digest behind it.
    fn real_place(&self, image: &str) -> PathBuf {
        let place = self.place(image);
        place.canonicalize().unwrap_or(place)
    }

    fn run(
        &self,
        name: &str,
        blocked: &str,
        last_words: &Arc<Mutex<Vec<String>>>,
    ) -> Result<Child, String> {
        let block = format!("--net-softnet-block={blocked}");
        let quiet = ["run", "--no-graphics", "--no-clipboard", "--no-audio"];
        let mut command = self.command(&quiet);
        command.args([block.as_str(), name]);
        command.stdin(Stdio::null()).stdout(Stdio::null());
        let mut child = spawn(command.stderr(Stdio::piped()))?;
        if let Some(stderr) = child.stderr.take() {
            let last_words = Arc::clone(last_words);
            tokio::spawn(async move {
                let mut lines = BufReader::new(stderr).lines();
                while let Ok(Some(line)) = lines.next_line().await {
                    if let Ok(mut words) = last_words.lock() {
                        words.push(line);
                        let over = words.len().saturating_sub(20);
                        words.drain(..over);
                    }
                }
            });
        }
        Ok(child)
    }

    async fn wait_for_boot(
        &self,
        vm: &mut Vm,
        last_words: &Mutex<Vec<String>>,
    ) -> Result<(), String> {
        let until = tokio::time::Instant::now() + self.limits.boot;
        loop {
            let ended = vm.run.as_mut().map(Child::try_wait);
            if let Some(Ok(Some(_)) | Err(_)) = ended {
                // Its last lines may still be on their way.
                tokio::time::sleep(Duration::from_millis(100)).await;
                let words = last_words.lock().map(|w| w.join("\n")).unwrap_or_default();
                return Err(explain(&words));
            }
            if self
                .call(&["exec", &vm.name, "true"], EXEC_LIMIT)
                .await
                .is_ok()
            {
                return Ok(());
            }
            if tokio::time::Instant::now() > until {
                let limit = self.limits.boot.as_secs();
                return Err(format!(
                    "the virtual machine did not answer within {limit} s"
                ));
            }
            tokio::time::sleep(self.limits.pause).await;
        }
    }

    /// Delete the VM of a build that is over, however it ended.
    pub(crate) async fn remove(&self, vm: Vm) {
        let deleted = self.delete(&vm.name, vm.run).await;
        {
            let mut in_use = lock(&self.in_use);
            if let Some(n) = in_use.iter().position(|i| vm.image.as_ref() == Some(i)) {
                in_use.swap_remove(n);
            }
        }
        if deleted.is_err() {
            tracing::error!(vm = %vm.name, "no new build until this VM is deleted");
            self.old
                .lock()
                .await
                .get_or_insert_default()
                .insert(vm.name);
        }
    }

    async fn delete(&self, name: &str, mut run: Option<Child>) -> Result<(), String> {
        for attempt in 0..3 {
            if attempt > 0 {
                tokio::time::sleep(self.limits.pause).await;
            }
            // Tart does not delete a VM that runs. An error of these two says
            // nothing: what counts is whether the VM is still listed.
            let stop = ["stop", name, "--timeout", STOP_GRACE];
            let _ = self.call(&stop, COMMAND_LIMIT).await;
            if let Some(mut child) = run.take() {
                let _ = child.start_kill();
                let _ = tokio::time::timeout(Duration::from_secs(5), child.wait()).await;
            }
            let deleted = self.call(&["delete", name], COMMAND_LIMIT).await;
            match self.names("local").await {
                Ok(names) if !names.iter().any(|n| n == name) => return Ok(()),
                _ => tracing::warn!(vm = name, ?deleted, "the VM is still there"),
            }
        }
        Err("the virtual machine of an old build cannot be deleted".into())
    }

    /// Delete the VMs of builds that are over: those of an earlier run of this
    /// program, which was killed or ended with the Mac, and those that could not
    /// be deleted at once. Only names that this program gives.
    pub(crate) async fn sweep(&self) -> Result<(), String> {
        let mut old = self.old.lock().await;
        if old.is_none() {
            let mut names = self.names("local").await?;
            names.retain(|n| ours(n).is_some());
            *old = Some(names.into_iter().collect());
        }
        while let Some(name) = old.as_ref().and_then(|o| o.first()).cloned() {
            tracing::warn!(vm = %name, "deleting the VM of an old build");
            self.delete(&name, None).await?;
            old.get_or_insert_default().remove(&name);
        }
        Ok(())
    }

    /// The images (`oci`) or VMs (`local`) that Tart has.
    async fn names(&self, source: &str) -> Result<Vec<String>, String> {
        let list = ["list", "--source", source, "--quiet"];
        let text = self.call(&list, COMMAND_LIMIT).await?;
        Ok(text.lines().map(|l| l.trim().to_string()).collect())
    }

    async fn call(&self, args: &[&str], limit: Duration) -> Result<String, String> {
        mac::output(&mut self.command(args), limit).await
    }

    fn command(&self, args: &[&str]) -> Command {
        let mut command = Command::new(&self.tools.tart);
        // Else Tart deletes images of the owner when it needs space.
        command.env("TART_NO_AUTO_PRUNE", "1").args(args);
        command
    }
}

/// What is in there is a whole at any time, so a panic elsewhere does not matter.
fn lock<T>(slot: &Mutex<T>) -> MutexGuard<'_, T> {
    slot.lock().unwrap_or_else(PoisonError::into_inner)
}

/// Can this be an image? Without a slash it would be a VM of the owner.
pub(crate) fn is_image(name: &str) -> bool {
    let known = |c: char| c.is_ascii_alphanumeric() || "._-/:@".contains(c);
    name.contains('/') && !name.starts_with('-') && name.chars().all(known)
}

/// `None` leaves what the image says.
fn cpus_for(wanted: u32) -> Option<String> {
    let host = std::thread::available_parallelism().map_or(FEWEST_CPUS, usize::from);
    let most = host.max(FEWEST_CPUS);
    (wanted > 0).then(|| (wanted as usize).clamp(FEWEST_CPUS, most).to_string())
}

/// Tart's words for the three faults that the owner can do something about.
fn explain(words: &str) -> String {
    let has = |parts: &[&str]| parts.iter().any(|p| words.contains(p));
    if has(&["virtualMachineLimitExceeded", "maximum supported number"]) {
        return "two virtual machines run on this Mac already, and Apple allows no more".into();
    }
    if has(&[
        "Security Server",
        "generate keypair",
        "SecKeyCreateRandomKey",
    ]) {
        return "macOS gave the virtual machine no keys: log in on the screen of this Mac".into();
    }
    let last = crate::place::last_line(words.as_bytes());
    if has(&["softnet", "Softnet"]) {
        return format!("the protection of the home network did not start: {last}");
    }
    format!("the virtual machine did not start: {last}")
}
