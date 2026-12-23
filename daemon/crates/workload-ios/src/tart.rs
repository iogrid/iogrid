//! A fresh Tart VM for each build, deleted afterwards.

use std::collections::BTreeSet;
use std::path::PathBuf;
use std::process::Stdio;
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::process::{Child, Command};
use uuid::Uuid;

use crate::logs::{Logs, Masker};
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

/// Times that a test makes short.
#[derive(Debug, Clone, Copy)]
pub(crate) struct Limits {
    /// Until a VM answers.
    pub(crate) boot: Duration,
    /// Between two tries of the same thing.
    pub(crate) pause: Duration,
    /// Between two questions for new builds.
    pub(crate) poll: Duration,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            boot: Duration::from_secs(600),
            pause: Duration::from_secs(2),
            poll: Duration::from_secs(10),
        }
    }
}

#[derive(Debug)]
pub(crate) struct Tart {
    tools: Tools,
    limits: Limits,
    keep_images: usize,
    min_free_gb: u64,
    /// The images this program has fetched, each with the time of its last use.
    /// Only these are ever deleted.
    fetched: PathBuf,
    images: tokio::sync::Mutex<()>,
    /// VMs of builds that are over which still have to be deleted. `None` until
    /// this program has looked what an earlier run of it left. No build starts
    /// before that.
    old: tokio::sync::Mutex<Option<BTreeSet<String>>>,
}

/// The VM of one build. It is deleted by [`Tart::remove`], in every case.
pub(crate) struct Vm {
    name: String,
    run: Option<Child>,
}

impl Vm {
    pub(crate) fn new(build: Uuid) -> Self {
        Self {
            name: format!("{PREFIX}{build}"),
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
            old: tokio::sync::Mutex::new(None),
        }
    }

    /// An error says why no VM can start now.
    pub(crate) async fn ready(&self) -> Result<(), String> {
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
        let an_image = !self.names("oci").await?.is_empty();
        let more = if an_image { 0 } else { IMAGE_GB };
        self.enough_space(self.min_free_gb + more).await
    }

    async fn enough_space(&self, needed: u64) -> Result<(), String> {
        let free = mac::free_gb(&self.tools.df, &self.tools.tart_home).await?;
        if free < needed {
            return Err(mac::too_little_space(free, needed));
        }
        Ok(())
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
        self.clone_image(image, &vm.name, logs).await?;
        let mut set = vec!["set", vm.name.as_str(), "--memory", MEMORY];
        let cpus = cpus_for(cpus);
        if let Some(cpus) = &cpus {
            set.extend(["--cpu", cpus.as_str()]);
        }
        self.call(&set, COMMAND_LIMIT).await?;

        logs.say("starting the virtual machine");
        let last_words = Arc::new(Mutex::new(Vec::new()));
        vm.run = Some(self.run(&vm.name, &blocked, &last_words)?);
        self.wait_for_boot(vm, &last_words).await?;

        let place = Place::Vm {
            tart: self.tools.tart.clone(),
            name: vm.name.clone(),
        };
        let nothing = Masker::default();
        let line = |stream, l: &[u8]| logs.line(stream, l);
        let set_up = place.run(scripts::name_servers(), &nothing, line);
        match tokio::time::timeout(COMMAND_LIMIT, set_up).await {
            Ok(Ok(0)) => Ok(place),
            Ok(Ok(code)) => Err(format!("the network of the virtual machine: exit {code}")),
            Ok(Err(e)) => Err(format!("the network of the virtual machine: {e}")),
            Err(_) => Err("the network of the virtual machine was not ready in time".into()),
        }
    }

    /// Fetch the image if this Mac does not have it, and clone it.
    async fn clone_image(&self, image: &str, name: &str, logs: &Logs) -> Result<(), String> {
        // Without a slash it would be a VM of the owner.
        let known = |c: char| c.is_ascii_alphanumeric() || "._-/:@".contains(c);
        if !image.contains('/') || image.starts_with('-') || !image.chars().all(known) {
            return Err(format!("{image:?} is not the name of an image"));
        }
        let _one_at_a_time = self.images.lock().await;
        let there = self.names("oci").await?;
        let mut fetched = self.fetched_images();
        if !there.iter().any(|t| t == image) {
            fetched.retain(|(_, i)| there.contains(i));
            // Before the pull, so that there is never one more than allowed.
            while fetched.len() >= self.keep_images {
                let (_, oldest) = fetched.remove(0);
                self.call(&["delete", &oldest], COMMAND_LIMIT).await?;
                tracing::info!(image = %oldest, "deleted an image that was not used for longest");
            }
            self.enough_space(self.min_free_gb + IMAGE_GB).await?;
            logs.say(&format!("fetching the image {image}, once for this Mac"));
            self.call(&["pull", image], PULL_LIMIT).await?;
            fetched.push((0, image.to_string()));
        }
        if let Some(entry) = fetched.iter_mut().find(|(_, i)| i == image) {
            let now = SystemTime::now().duration_since(UNIX_EPOCH);
            entry.0 = now.map_or(0, |d| d.as_secs());
            self.store_fetched(&mut fetched)?;
        }
        self.call(&["clone", image, name], CLONE_LIMIT).await?;
        Ok(())
    }

    /// The one that was not used for longest comes first.
    fn fetched_images(&self) -> Vec<(u64, String)> {
        let text = std::fs::read_to_string(&self.fetched).unwrap_or_default();
        let mut images: Vec<(u64, String)> = text
            .lines()
            .filter_map(|l| l.split_once(' '))
            .filter_map(|(time, image)| Some((time.parse().ok()?, image.to_string())))
            .collect();
        images.sort();
        images
    }

    fn store_fetched(&self, images: &mut [(u64, String)]) -> Result<(), String> {
        images.sort();
        let lines: Vec<String> = images.iter().map(|(t, i)| format!("{t} {i}\n")).collect();
        std::fs::write(&self.fetched, lines.concat())
            .map_err(|e| format!("{}: {e}", self.fetched.display()))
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
        if self.delete(&vm.name, vm.run).await.is_err() {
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
