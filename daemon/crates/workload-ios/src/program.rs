//! A customer's own program on this Mac (docs/adr/0014, docs/contracts/programs-v1.md): the place "tart".
//!
//! Each run gets a Linux machine of its own, a copy of the one that Android phones have ([`crate::android`]),
//! so a Mac makes and keeps one image for both. The machine is the wall. In it the program is a container,
//! which gives it what its image asks for and no more than was ordered.
//!
//! 1. [`Place::prepare`] starts the machine with the network that every build has: closed to this Mac and to
//!    the home. The machine fetches the image itself, so nothing of it is unpacked on the Mac, and shuts down.
//! 2. [`Place::start`] starts the same machine again, with the processors and the memory of the order, and
//!    without `internet` with a network that lets nothing through ([`Blocked::everything`]).
//! 3. [`Place::connect`] goes through `tart exec` and `gate.pl`, so it needs no network either.
//!
//! What a Mac gives to one program ([`TABLE`]); 4 GB of its memory always stay for its owner:
//!
//! | Memory of the Mac | Processors | Memory | Disk |
//! |---|---|---|---|
//! | 8 GB | 2 | 3 GB | 20 GB |
//! | 16 GB | 4 | 8 GB | 40 GB |
//! | 24 GB | 6 | 16 GB | 40 GB |
//! | 32 GB | 8 | 24 GB | 40 GB |
//! | 64 GB | 12 | 48 GB | 40 GB |
//!
//! A machine of a program counts as one of the two that a Mac may run, in the same [`crate::build_poller::Room`]
//! as builds and phones. **A build or a phone comes first:** at the prices of today each of its first minutes
//! earns more than any program that fits on a Mac. So the poll for builds does not speak of programs, and a
//! build that finds no place takes that of the newest one ([`Programs`]), whose copy goes on elsewhere.
//!
//! The machine has the name of one for an Android order. So every version of this program, an older one too,
//! deletes it at its start when nobody else could.

use std::collections::{HashMap, VecDeque};
use std::io;
use std::pin::Pin;
use std::process::Stdio;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll};
use std::time::Duration;

use async_trait::async_trait;
use bytes::Bytes;
use iogrid_workload_program::{Exit, Log, Offer, Order, Place, Processor, RunId, Stream, Trouble};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, DuplexStream, ReadBuf};
use tokio::process::Child;
use tokio::sync::{mpsc, oneshot, watch};
use tokio::time::Instant;
use uuid::Uuid;

use crate::android;
use crate::build_poller::InRoom;
use crate::images::{in_words, no_space, Image, Images, NoSpace};
use crate::logs::{Logs, Masker};
use crate::mac::{self, Blocked};
use crate::place::{feed, in_vm, spawn, Pieces, Place as Guest, ANSWERED, LOST, ON_THE_WAY};
use crate::platform::Platform;
use crate::scripts::sh_quote;
use crate::tart::{lock, Limits, Size, Vm};
use crate::{Runner, RunnerKind};

/// The most that one program can have.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct Most {
    cpus: u32,
    memory_mib: u32,
    disk_mib: u32,
}

const fn most(cpus: u32, memory_gb: u32, disk_gb: u32) -> Most {
    Most {
        cpus,
        memory_mib: memory_gb * 1024,
        disk_mib: disk_gb * 1024,
    }
}

/// By the memory of the Mac in GB, the largest first. The disk of the machine has 60 GB, of which Linux and
/// the image take less than 15.
const TABLE: [(u64, Most); 5] = [
    (64, most(12, 48, 40)),
    (32, most(8, 24, 40)),
    (24, most(6, 16, 40)),
    (16, most(4, 8, 40)),
    (8, most(2, 3, 20)),
];

/// Memory of a machine that its program does not have: for Linux, Docker and what we run there.
const MACHINE_MIB: u32 = 1024;
/// The least memory that is worth an offer.
const LEAST_MIB: u32 = 512;
/// The contract: the image three times, and this much for what the program writes.
const DISK_FOR_THE_PROGRAM_MIB: u32 = 2048;
/// Docker's own default is no limit, and then a program could fill the machine with processes.
const PROCESSES: u32 = 4096;

/// To fetch an image, with a slow line.
const FETCH_LIMIT: Duration = Duration::from_secs(3600);
/// To make the container and start it.
const START_LIMIT: Duration = Duration::from_secs(120);
/// For `docker stop`, beyond the time that the program has for its end.
const STOP_LIMIT: Duration = Duration::from_secs(10);
/// What a program has for its end when something else needs its place.
const GRACE: Duration = Duration::from_secs(10);
const CONNECT_LIMIT: Duration = Duration::from_secs(20);
/// A closed connection ends by itself in the machine. After this it is cut.
const CLOSE_LIMIT: Duration = Duration::from_secs(2);
/// So much of a log is kept.
const LOG: usize = 1024 * 1024;

/// How the scripts say that the image is at fault, or its command.
const IMAGE: i32 = 3;
const COMMAND: i32 = 4;

const TAKEN: &str = "a build, a phone or another program has the place on this Mac";
const GIVES_WAY: &str = "a build or a phone needs the place on this Mac";
const NO_MACHINE: &str = "this Mac has no Linux machine yet, the one for Android phones";

// ---- the scripts in the machine ----

/// Docker keeps all that is of the customer on a disk of its own, which has an end: the image, what the
/// program writes, and its log. The machine is thrown away, so the line in fstab hurts nobody.
const FETCH: &str = r#"
disk="$root/var/lib/iogrid-program.img" at="$root/var/lib/iogrid-program"
sudo -n systemctl stop docker.socket docker.service
sudo -n mkdir -p "$at"
sudo -n truncate -s {disk}M "$disk"
sudo -n mkfs.ext4 -q -F -m 0 "$disk"
sudo -n mount -o loop "$disk" "$at"
printf '%s %s ext4 loop 0 0\n' "$disk" "$at" | sudo -n tee -a "$root/etc/fstab" > /dev/null
printf '{"data-root": "%s"}\n' "$at" | put /etc/docker/daemon.json
sudo -n systemctl start docker.service
sudo -n docker pull -q --platform linux/arm64 {image} > /dev/null
if [ "$(sudo -n docker image inspect --format '{{.Architecture}}' {image})" != arm64 ]; then
  echo "it is not made for arm64" >&2
  exit 3
fi
sync
"#;

/// Docker's words for the start hold the customer's command, so nobody hears them.
const START: &str = r#"
sudo -n systemctl start docker.service
sudo -n docker image inspect {image} > /dev/null
{
  sudo -n docker create --name program --hostname program --pull never --network {network} \
    --cpus {cpus} --memory {memory}m --memory-swap {memory}m --pids-limit {processes} \
    --log-driver json-file --log-opt max-size=2m --log-opt max-file=2 {settings} {image} {arguments} &&
    sudo -n docker start program
} > /dev/null 2>&1 || exit 4
net="$(sudo -n docker inspect --format '{{.NetworkSettings.SandboxKey}}' program)"
if [ -n "$net" ]; then sudo -n ln -sfn "$net" "$root/run/iogrid-program"; fi
"#;

/// Says all that the program writes, and at last, on the other stream, how it ended.
const LISTEN: &str = r#"
sudo -n docker logs -f --tail "$0" program 2>&1
code="$(sudo -n docker wait program)"
echo "ended $code $(sudo -n docker inspect --format '{{.State.OOMKilled}}' program)" >&2
"#;

/// The network of the program, whichever it has, is the one of its container.
const GATE: &str = include_str!("gate.pl");
const ENTER: &str = r#"exec sudo -n nsenter --net=/run/iogrid-program /usr/bin/perl -e "$0" "$@""#;

fn fetch(images: &Images, order: &Order, disk_mib: u32) -> String {
    let script = FETCH
        .replace("{disk}", &disk_mib.to_string())
        .replace("{image}", &sh_quote(&order.image));
    android::begin(&images.linux) + &script
}

/// The customer's words go in last, so that nothing in them is taken for a gap.
fn start(images: &Images, order: &Order) -> String {
    let network = if order.internet { "bridge" } else { "none" };
    let setting =
        |(name, value): (&String, &String)| format!("-e {}", sh_quote(&format!("{name}={value}")));
    let settings: Vec<String> = order.settings.0.iter().map(setting).collect();
    let arguments: Vec<String> = order.arguments.0.iter().map(|a| sh_quote(a)).collect();
    let script = START
        .replace("{network}", network)
        .replace("{cpus}", &order.cpus.to_string())
        .replace("{memory}", &order.memory_mib.to_string())
        .replace("{processes}", &PROCESSES.to_string());
    let image = sh_quote(&order.image);
    let (before, rest) = script.split_once("{settings}").unwrap_or_default();
    let (_, after) = rest.split_once("{arguments}").unwrap_or_default();
    [
        &android::begin(&images.linux),
        &before.replace("{image}", &image),
        &settings.join(" "),
        " ",
        &image,
        " ",
        &arguments.join(" "),
        after,
    ]
    .concat()
}

/// Why an image did not come: another computer would fare no better, or it may.
fn why_no_image(code: i32, words: String) -> Trouble {
    let of_the_image = [
        "manifest unknown",
        "no matching manifest",
        "not found",
        "does not exist",
        "denied",
        "unauthorized",
        "invalid reference",
        "unsupported",
        "no space left on device",
    ];
    // This home has asked too often. That is no answer about the image.
    let too_often = words.contains("toomanyrequests");
    if code == IMAGE || !too_often && of_the_image.iter().any(|w| words.contains(w)) {
        return Trouble::Image(words);
    }
    Trouble::Here(format!("the image did not come: {words}"))
}

// ---- who comes first ----

/// Why a run ends before its own end.
#[derive(Debug, Clone, Copy)]
enum Ask {
    /// The worker says so. The program has so long to end by itself.
    Stop(Duration),
    /// Something that comes first needs the place.
    GiveWay,
}

type Asked = watch::Sender<Option<Ask>>;

/// The first one counts.
fn ask(asked: &Asked, what: Ask) {
    asked.send_if_modified(|now| {
        let first = now.is_none();
        now.get_or_insert(what);
        first
    });
}

/// The programs that run on this Mac, for whatever comes before them.
#[derive(Debug, Default)]
pub(crate) struct Programs(Mutex<Vec<Program>>);

/// What one of them has.
#[derive(Debug)]
struct Program {
    asked: Asked,
    /// It is on its way out, for something that waits for its place already.
    leaves: bool,
    memory_mib: u64,
    disk_mib: u32,
}

/// One of [`Programs`], for as long as this value is there.
#[derive(Debug)]
struct Listed {
    programs: Arc<Programs>,
    asked: Asked,
}

impl Drop for Listed {
    fn drop(&mut self) {
        lock(&self.programs.0).retain(|p| !p.asked.same_channel(&self.asked));
    }
}

impl Programs {
    fn enter(self: &Arc<Self>, asked: &Asked, memory_mib: u64, disk_mib: u32) -> Listed {
        lock(&self.0).push(Program {
            asked: asked.clone(),
            leaves: false,
            memory_mib,
            disk_mib,
        });
        Listed {
            programs: Arc::clone(self),
            asked: asked.clone(),
        }
    }

    /// Something needs one place and so much memory, and now only `free` is there: the newest programs go,
    /// as many as it takes.
    pub(crate) fn give_way(&self, free: (usize, u64), memory_mib: u64) {
        let (mut places, mut memory) = free;
        for program in lock(&self.0).iter_mut().rev().filter(|p| !p.leaves) {
            if places > 0 && memory >= memory_mib {
                return;
            }
            program.leaves = true;
            ask(&program.asked, Ask::GiveWay);
            (places, memory) = (places + 1, memory.saturating_add(program.memory_mib));
        }
    }

    /// The making of an image needs this Mac for itself, and a program may stay for weeks.
    pub(crate) fn all_give_way(&self) {
        self.give_way((0, 0), u64::MAX);
    }

    /// Space that they may still fill.
    fn disk_mib(&self) -> u32 {
        lock(&self.0).iter().map(|p| p.disk_mib).sum()
    }
}

// ---- all of this Mac ----

/// This Mac for something that is no virtual machine: ioGrid's own programs for AI, which run natively
/// (docs/adr/0019). They have all of it or nothing, and like the programs of customers they go when a build,
/// a phone or the making of an image needs it.
#[derive(Clone)]
pub struct WholeMac(Arc<Runner>);

/// It, as long as this value is there.
pub struct Whole {
    asked: Asked,
    _listed: Listed,
    _room: InRoom,
}

impl WholeMac {
    /// Beside the builds and phones of this runner.
    pub fn beside(runner: &Arc<Runner>) -> Self {
        Self(Arc::clone(runner))
    }

    /// Whether [`WholeMac::enter`] would give it now.
    pub fn is_free(&self) -> bool {
        self.0.why_none().is_none() && self.0.tart.images.job().is_none() && self.0.room.is_empty()
    }

    /// Takes it, or gives `None` while something else has a part of it.
    pub fn enter(&self) -> Option<Whole> {
        if !self.is_free() {
            return None;
        }
        let room = self.0.room.try_all()?;
        let asked = Asked::new(None);
        let programs = &self.0.tart.images.programs;
        Some(Whole {
            _listed: programs.enter(&asked, u64::MAX, 0),
            asked,
            _room: room,
        })
    }
}

impl Whole {
    /// Returns when something that comes first waits for it.
    pub async fn leaves(&self) {
        let _ = self.asked.subscribe().wait_for(Option::is_some).await;
    }
}

// ---- one run ----

/// Its machine, the room for it on this Mac, and its name in the list of [`Programs`].
struct Machine {
    vm: Vm,
    _room: InRoom,
    _listed: Listed,
}

struct Run {
    asked: Asked,
    /// From [`Place::prepare`] until its end.
    machine: tokio::sync::Mutex<Option<Machine>>,
    /// Its program was started, and [`attend`] is with it.
    begun: AtomicBool,
    log: Mutex<Tail>,
    /// `Some` when it is over. An error says what was wrong here.
    over: watch::Sender<Option<Result<Exit, String>>>,
}

impl Default for Run {
    fn default() -> Self {
        Self {
            asked: watch::Sender::new(None),
            machine: tokio::sync::Mutex::default(),
            begun: AtomicBool::new(false),
            log: Mutex::default(),
            over: watch::Sender::new(None),
        }
    }
}

impl Run {
    /// Returns when it has to end.
    async fn asked(&self) -> Ask {
        let mut asked = self.asked.subscribe();
        let what = asked.wait_for(Option::is_some).await;
        match what.ok().and_then(|a| *a) {
            Some(what) => what,
            None => std::future::pending().await, // the sender is `self`
        }
    }

    /// The same for work that is only on its way to a program.
    async fn not_wanted(&self) -> Trouble {
        match self.asked().await {
            Ask::Stop(_) => Trouble::Gone,
            Ask::GiveWay => Trouble::Here(GIVES_WAY.into()),
        }
    }

    async fn ended(&self) -> Result<Exit, Trouble> {
        let mut over = self.over.subscribe();
        let over = over.wait_for(Option::is_some).await;
        let over = over.ok().and_then(|o| o.clone());
        over.ok_or(Trouble::Gone)?.map_err(Trouble::Here)
    }
}

/// The end of what a program has written.
#[derive(Debug, Default)]
struct Tail {
    kept: VecDeque<u8>,
    /// How much there was in all.
    all: u64,
}

impl Tail {
    fn push(&mut self, part: &[u8]) {
        self.kept.extend(part);
        self.all += part.len() as u64;
        let over = self.kept.len().saturating_sub(LOG);
        self.kept.drain(..over);
    }

    fn from(&self, at: u64) -> Log {
        let gone = self.all - self.kept.len() as u64;
        let skip = at.clamp(gone, self.all) - gone;
        let skip = usize::try_from(skip).unwrap_or(usize::MAX);
        Log {
            bytes: self.kept.iter().skip(skip).copied().collect(),
            next: self.all,
        }
    }
}

// ---- the place ----

/// The place for the programs of customers on a Mac. See the top of this file.
pub struct TartPlace {
    runner: Arc<Runner>,
    most: Most,
    runs: Mutex<HashMap<RunId, Arc<Run>>>,
    /// The last look at this Mac: its free space in GB, or why nothing can run.
    seen: tokio::sync::Mutex<Option<(Instant, Result<u64, String>)>>,
}

impl TartPlace {
    /// Beside the builds and phones of `runner`, which get their place first. An error says why no program
    /// can run on this Mac.
    pub fn beside(runner: &Arc<Runner>) -> Result<Self, String> {
        if runner.kind != RunnerKind::Tart || !runner.platforms().contains(&Platform::Android) {
            return Err(
                "programs need what Android phones need on this Mac, and those are off".into(),
            );
        }
        let gb = runner.host.memory_gb;
        let row = TABLE.iter().find(|(from, _)| gb >= *from);
        let (_, most) = row.ok_or_else(|| format!("this Mac has only {gb} GB of memory"))?;
        let cpus = u32::try_from(runner.tart.images.cpus).unwrap_or(u32::MAX);
        Ok(Self {
            most: Most {
                cpus: most.cpus.min(cpus),
                ..*most
            },
            runner: Arc::clone(runner),
            runs: Mutex::default(),
            seen: tokio::sync::Mutex::default(),
        })
    }

    fn images(&self) -> &Images {
        &self.runner.tart.images
    }

    fn run(&self, run: &RunId) -> Result<Arc<Run>, Trouble> {
        lock(&self.runs).get(run).cloned().ok_or(Trouble::Gone)
    }

    /// The image of the machine, if one starts with it.
    async fn image(&self) -> Result<Image, String> {
        let image = self.images().of_a_build(Platform::Android, android::NAME);
        let image = image.await.ok_or(NO_MACHINE)?;
        let trouble = self.runner.tart.trouble_with(&image);
        trouble.map_or(Ok(image), Err)
    }

    /// The free space of this Mac in GB, if a machine could start on it. Each look asks several programs,
    /// and the poll comes every ten seconds.
    async fn looks(&self) -> Result<u64, String> {
        let mut last = self.seen.lock().await;
        if let Some((at, seen)) = &*last {
            if at.elapsed() < self.runner.limits.check {
                return seen.clone();
            }
        }
        let look = async {
            self.runner.ready().await?;
            self.image().await?;
            self.runner.tart.free_gb().await
        };
        let seen = look.await;
        *last = Some((Instant::now(), seen.clone()));
        seen
    }

    /// The disk for an order, or why this Mac does not take it.
    fn disk_for(&self, order: &Order) -> Result<u32, String> {
        let most = self.most;
        let disk = match order.image_mib {
            0 => most.disk_mib,
            image => image
                .saturating_mul(3)
                .saturating_add(DISK_FOR_THE_PROGRAM_MIB),
        };
        let has_digest = order.image.contains("@sha256:") && !order.image.starts_with('-');
        for (wrong, why) in [
            (
                order.processor != Processor::Arm64,
                "programs here are for arm64",
            ),
            (
                order.card_memory_mib > 0,
                "this Mac gives no graphics card away",
            ),
            (
                order.cpus == 0 || order.cpus > most.cpus,
                "too many processors for this Mac",
            ),
            (
                order.memory_mib > most.memory_mib,
                "too much memory for this Mac",
            ),
            (disk > most.disk_mib, "too large an image for this Mac"),
            (!has_digest, "the order has no digest for its image"),
        ] {
            if wrong {
                return Err(why.into());
            }
        }
        Ok(disk)
    }

    /// Phase 1, see the top of this file.
    async fn fetch(&self, order: &Order, disk_mib: u32, vm: &mut Vm) -> Result<(), Trouble> {
        let images = self.images();
        let image = self.image().await.map_err(Trouble::Here)?;
        let size = Size {
            cpus: 0,
            memory_mib: machine_mib(order),
        };
        let nobody = Logs::nowhere();
        let started = self.runner.tart.start(&image, size, vm, &nobody);
        let guest = started.await.map_err(Trouble::Here)?;
        let script = fetch(images, order, disk_mib);
        let fetched = run_script(&guest, &script, FETCH_LIMIT).await;
        let (code, words) = fetched.map_err(Trouble::Here)?;
        if code != 0 {
            return Err(why_no_image(code, words));
        }
        // Not `tart stop`: what is written has to be on the disk.
        let end = run_script(&guest, "sudo -n /sbin/shutdown -h now", mac::ASK);
        let _ = end.await;
        if let Some(run) = vm.run.take() {
            images.ends(vm.name.as_str(), run).await;
        }
        Ok(())
    }

    /// Phase 2.
    async fn begin(&self, order: &Order, vm: &mut Vm) -> Result<Guest, Trouble> {
        let images = self.images();
        let machine = async {
            let blocked = if order.internet {
                let ports = mac::versions(&images.tools).await?;
                let outside = images.outside.for_a_build()?;
                mac::blocked(&images.tools.ifconfig, &outside, ports).await?
            } else {
                Blocked::everything()
            };
            let name = vm.name.as_str();
            let (cpus, memory) = (order.cpus.to_string(), machine_mib(order).to_string());
            let set = ["set", name, "--memory", &memory, "--cpu", &cpus];
            images.call(&set, mac::ASK).await?;
            let run = vm.run.insert(images.run_vm(name, &blocked, None).await?);
            vm.blocked = Some(blocked);
            let guest = images.boots(name, run).await?;
            let started = run_script(&guest, &start(images, order), START_LIMIT).await?;
            Ok::<_, String>((guest, started))
        };
        match machine.await.map_err(Trouble::Here)? {
            (guest, (0, _)) => Ok(guest),
            (_, (COMMAND, _)) => Err(Trouble::Start(
                "the image has no such command, or a setting does not fit".into(),
            )),
            (_, (code, words)) => Err(Trouble::Here(format!("exit {code}, {words}"))),
        }
    }
}

/// Memory of the machine for an order, in MiB.
fn machine_mib(order: &Order) -> u64 {
    u64::from(order.memory_mib) + u64::from(MACHINE_MIB)
}

/// The machine of a run is called like one for an Android order with this number.
fn number(run: &RunId) -> Uuid {
    // 32 hex digits are always one.
    Uuid::parse_str(run.as_str()).unwrap_or_default()
}

#[async_trait]
impl Place for TartPlace {
    fn name(&self) -> &'static str {
        "tart"
    }

    async fn offer(&self) -> Result<Offer, String> {
        if let Some(why) = self.runner.why_none() {
            return Err(why.into());
        }
        let free_gb = self.looks().await?;
        // It needs this Mac for itself in the end.
        if let Some(job) = self.images().job() {
            return Err(job);
        }
        let (places, memory) = self.runner.room.free();
        let memory = u32::try_from(memory).unwrap_or(u32::MAX);
        let memory = memory.saturating_sub(MACHINE_MIB).min(self.most.memory_mib);
        if places == 0 || memory < LEAST_MIB {
            return Err(TAKEN.into());
        }
        // Twice what builds leave: they are not to end because a program fills the disk.
        let free = free_gb.saturating_sub(2 * self.runner.reserve_gb) * 1024;
        let free = u32::try_from(free).unwrap_or(u32::MAX);
        let free = free.saturating_sub(self.images().programs.disk_mib());
        Ok(Offer {
            processor: Processor::Arm64,
            cpus: self.most.cpus,
            memory_mib: memory,
            card_memory_mib: 0,
            disk_mib: free.min(self.most.disk_mib),
            internet: true,
            ai: Vec::new(),
        })
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        let disk_mib = self.disk_for(order).map_err(Trouble::Here)?;
        let run = Arc::new(Run::default());
        {
            let mut runs = lock(&self.runs);
            if runs.contains_key(&order.run_id) {
                return Err(Trouble::Here("this run is here already".into()));
            }
            runs.insert(order.run_id.clone(), Arc::clone(&run));
        }
        let memory_mib = machine_mib(order);
        let room = self.runner.room.try_enter(memory_mib);
        let room = room.ok_or_else(|| Trouble::Here(TAKEN.into()))?;
        let programs = &self.images().programs;
        let mut machine = Machine {
            vm: self
                .runner
                .tart
                .vm(Platform::Android, number(&order.run_id)),
            _listed: programs.enter(&run.asked, memory_mib, disk_mib),
            _room: room,
        };
        let fetched = tokio::select! {
            biased;
            why = run.not_wanted() => Err(why),
            why = too_full(&self.runner) => Err(Trouble::Here(why)),
            done = self.fetch(order, disk_mib, &mut machine.vm) => done,
        };
        if fetched.is_err() {
            remove(&self.runner, machine).await;
        } else {
            *run.machine.lock().await = Some(machine);
        }
        fetched
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        let run = self.run(&order.run_id)?;
        let mut machine = run.machine.lock().await;
        let vm = &mut machine.as_mut().ok_or(Trouble::Gone)?.vm;
        let guest = tokio::select! {
            biased;
            why = run.not_wanted() => Err(why),
            guest = self.begin(order, vm) => guest,
        };
        let guest = match guest {
            Ok(guest) => guest,
            Err(why) => {
                // Whoever waits for the place gets it now, and not with the call for `clean`.
                if let Some(machine) = machine.take() {
                    remove(&self.runner, machine).await;
                }
                return Err(why);
            }
        };
        let blocked = vm.blocked.clone();
        drop(machine);
        run.begun.store(true, Ordering::Relaxed);
        tokio::spawn(attend(Arc::clone(&self.runner), run, guest, blocked));
        Ok(())
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let id = run;
        let run = self.run(id)?;
        if !run.begun.load(Ordering::Relaxed) || run.over.borrow().is_some() {
            return Err(Trouble::Gone);
        }
        let images = self.images();
        let name = format!("{}{}", Platform::Android.prefix(), number(id));
        let mut gate = images.tools.tart_child(&images.home);
        gate.args(["exec", "-i", &name, "/bin/bash", "-c", ENTER, GATE]);
        gate.args([port.into(), ON_THE_WAY, ANSWERED].map(|n: usize| n.to_string()));
        gate.stdin(Stdio::piped()).stdout(Stdio::piped());
        let gate = spawn(gate.stderr(Stdio::null())).map_err(Trouble::Here)?;
        let way = Way::through(gate);
        let way = tokio::time::timeout(CONNECT_LIMIT, way).await;
        way.unwrap_or(None).map_or_else(
            || Err(Trouble::Here("nothing answers at this port".into())),
            |way| Ok(Box::new(way) as Box<dyn Stream>),
        )
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        self.run(run)?.ended().await
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        let run = self.run(run)?;
        let log = lock(&run.log).from(from);
        Ok(log)
    }

    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble> {
        let Ok(run) = self.run(run) else {
            return Ok(());
        };
        ask(&run.asked, Ask::Stop(grace));
        if run.begun.load(Ordering::Relaxed) {
            let _ = run.ended().await;
        }
        Ok(())
    }

    async fn clean(&self, run: &RunId) -> Result<(), Trouble> {
        if let Ok(run) = self.run(run) {
            ask(&run.asked, Ask::Stop(Duration::ZERO));
            if run.begun.load(Ordering::Relaxed) {
                let _ = run.ended().await;
            }
            // `attend` may be about to remove it, and then this waits for that.
            if let Some(machine) = run.machine.lock().await.take() {
                remove(&self.runner, machine).await;
            }
        }
        let images = self.images();
        let name = format!("{}{}", Platform::Android.prefix(), number(run));
        if images.vm(&name).exists() {
            let deleted = images.delete_vm(&images.home, &name, None, "0").await;
            deleted.map_err(Trouble::Here)?;
        }
        lock(&self.runs).remove(run);
        Ok(())
    }

    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        // The first look of this program deletes every machine of an earlier one, whatever ran in it.
        let swept = self.runner.tart.sweep().await;
        swept.map_err(|why| Trouble::Here(why.into()))?;
        let runs = lock(&self.runs).keys().cloned().collect();
        Ok(runs)
    }
}

/// Run a script in the machine. Gives its exit code and the last line that it wrote.
async fn run_script(guest: &Guest, script: &str, limit: Duration) -> Result<(i32, String), String> {
    let mut last = String::new();
    let line = |_, line: &[u8]| {
        let line = String::from_utf8_lossy(line).trim().to_string();
        if !line.is_empty() {
            last = line;
        }
    };
    let no_secrets = Masker::default();
    let run = tokio::time::timeout(limit, guest.run(script, &no_secrets, line)).await;
    let code = run.map_err(|_| format!("it was not done after {}", in_words(limit)))??;
    Ok((code, last))
}

/// Nothing in it is wanted any more, so it gets no time.
async fn remove(runner: &Runner, mut machine: Machine) {
    machine.vm.at_once = true;
    runner.tart.remove(machine.vm).await;
}

/// Ends when a program has to go because the disk of this Mac is nearly full: before a build has to. What a
/// program can write is known and was free at its start, so a look now and then is enough.
async fn too_full(runner: &Runner) -> String {
    let limits = Limits {
        space: runner.limits.check,
        ..runner.limits
    };
    let reserve = runner.reserve_gb + runner.reserve_gb / 2;
    match no_space(&runner.df, &runner.disk, reserve, &limits).await {
        NoSpace::Little(why) | NoSpace::Unseen(why) => why,
    }
}

/// With a program from its start to its end. Then its machine goes, and its place is free.
async fn attend(runner: Arc<Runner>, run: Arc<Run>, guest: Guest, blocked: Option<Blocked>) {
    let over = live(&runner, &run, &guest, blocked.as_ref()).await;
    tracing::info!(?over, "a program is over");
    // `clean` waits here until all is gone.
    let mut machine = run.machine.lock().await;
    run.over.send_replace(Some(over));
    if let Some(machine) = machine.take() {
        remove(&runner, machine).await;
    }
}

async fn live(
    runner: &Runner,
    run: &Run,
    guest: &Guest,
    blocked: Option<&Blocked>,
) -> Result<Exit, String> {
    let ends = listen_to_its_end(runner, run, guest);
    tokio::pin!(ends);
    let what = tokio::select! {
        biased;
        end = &mut ends => return end,
        what = run.asked() => what,
        why = runner.tart.home_moves(blocked) => return Err(why),
        why = too_full(runner) => return Err(why),
    };
    let grace = match what {
        Ask::Stop(grace) => grace,
        Ask::GiveWay => GRACE,
    };
    let stop = format!(
        "sudo -n docker stop -t {} program > /dev/null",
        grace.as_secs()
    );
    let limit = grace + STOP_LIMIT;
    let both = async { tokio::join!(run_script(guest, &stop, limit), &mut ends).1 };
    // Without an answer it ends with its machine.
    let end = match tokio::time::timeout(limit, both).await {
        Ok(Ok(exit)) => exit,
        Ok(Err(_)) | Err(_) => Exit {
            code: 137,
            memory: false,
        },
    };
    match what {
        Ask::Stop(_) => Ok(end),
        Ask::GiveWay => Err(GIVES_WAY.into()),
    }
}

/// Keeps what the program writes, until it has ended.
async fn listen_to_its_end(runner: &Runner, run: &Run, guest: &Guest) -> Result<Exit, String> {
    let mut tail = "all";
    loop {
        match listen(guest, tail, |part| lock(&run.log).push(part)).await {
            Ok(words) => {
                if let Some(exit) = how_it_ended(&words) {
                    return Ok(exit);
                }
            }
            Err(why) => tracing::warn!(why, "cannot hear a program"),
        }
        if !guest.answers().await {
            return Err("the virtual machine of the program has ended".into());
        }
        // It goes on, and only this Mac did not hear it.
        lock(&run.log).push(b"\n[iogrid] a part of the output is missing here\n");
        tail = "0";
        tokio::time::sleep(runner.limits.pause).await;
    }
}

/// `ended <code> <whether it wanted too much memory>`
fn how_it_ended(words: &str) -> Option<Exit> {
    let line = words.lines().rfind(|l| l.starts_with("ended "))?;
    let mut words = line.split_whitespace().skip(1);
    let code = words.next()?.parse().ok()?;
    // A program may live on when one of its helpers was ended for that.
    let memory = words.next() == Some("true") && code != 0;
    Some(Exit { code, memory })
}

/// Passes on what the program writes, and returns what [`LISTEN`] itself said.
async fn listen(guest: &Guest, tail: &str, mut part: impl FnMut(&[u8])) -> Result<String, String> {
    let Guest::Vm { tools, home, name } = guest else {
        return Err("a program runs only in a virtual machine".into());
    };
    let mut command = in_vm(tools, home, name);
    command.args(["/bin/bash", "-c", LISTEN, tail]);
    command.stdin(Stdio::piped()).stdout(Stdio::piped());
    let mut child = spawn(command.stderr(Stdio::null()))?;
    let (stdin, stdout) = (child.stdin.take(), child.stdout.take());
    let mut stdout = stdout.ok_or("no output")?;
    let (came, coming) = watch::channel(0);
    let mut words = Vec::new();
    let hears = async {
        let mut pieces = Pieces::default();
        let mut chunk = vec![0; 64 * 1024];
        loop {
            let n = stdout.read(&mut chunk).await.map_err(|e| e.to_string())?;
            if n == 0 {
                return Ok(());
            }
            let whole = pieces.feed(&chunk[..n], |is_err, bytes| {
                if is_err {
                    mac::keep_end(&mut words, bytes);
                } else {
                    part(bytes);
                }
            });
            if !whole {
                return Err(LOST.to_string());
            }
            came.send_modify(|all| *all += n);
            // However much comes, a stop gets its turn.
            tokio::task::yield_now().await;
        }
    };
    tokio::select! {
        heard = hears => heard?,
        never = feed(stdin, "", coming) => match never {},
    }
    Ok(String::from_utf8_lossy(&words).into_owned())
}

// ---- a connection ----

/// One connection to a port of a program, through `gate.pl`.
struct Way {
    /// What the program says. An error is a break, and no end.
    says: mpsc::UnboundedReceiver<io::Result<Bytes>>,
    rest: Bytes,
    /// How much of it was read here. The gate sends no more than [`ON_THE_WAY`] beyond that.
    taken: watch::Sender<usize>,
    /// What the program hears.
    hears: DuplexStream,
}

impl Way {
    /// `None`: nothing listens there.
    async fn through(gate: Child) -> Option<Self> {
        let (say, says) = mpsc::unbounded_channel();
        let (hears, ours) = tokio::io::duplex(64 * 1024);
        let (taken, takes) = watch::channel(0);
        let (open, opened) = oneshot::channel();
        tokio::spawn(carry(gate, open, say, ours, takes));
        opened.await.ok()?;
        Some(Self {
            says,
            rest: Bytes::new(),
            taken,
            hears,
        })
    }
}

/// Carries both ways between a [`Way`] and its gate until one of them closes.
async fn carry(
    mut gate: Child,
    open: oneshot::Sender<()>,
    say: mpsc::UnboundedSender<io::Result<Bytes>>,
    ours: DuplexStream,
    taken: watch::Receiver<usize>,
) {
    let (Some(stdin), Some(stdout)) = (gate.stdin.take(), gate.stdout.take()) else {
        return;
    };
    tokio::select! {
        ended = from_the_gate(stdout, open, &say, taken.clone()) => {
            if let Err(why) = ended {
                let _ = say.send(Err(io::Error::other(why)));
            }
        }
        // The gate reads nothing more, or nobody is at our end.
        ended = to_the_gate(stdin, ours, taken) => {
            if let Err(why) = ended {
                let _ = say.send(Err(why));
            }
        }
    }
    // Its input is closed now, and that is its end.
    let _ = tokio::time::timeout(CLOSE_LIMIT, gate.wait()).await;
}

async fn from_the_gate(
    mut stdout: impl AsyncRead + Unpin,
    open: oneshot::Sender<()>,
    say: &mpsc::UnboundedSender<io::Result<Bytes>>,
    taken: watch::Receiver<usize>,
) -> Result<(), &'static str> {
    let (mut open, mut pieces) = (Some(open), Pieces::default());
    let (mut chunk, mut all) = (vec![0; 64 * 1024], 0);
    loop {
        let n = stdout.read(&mut chunk).await.unwrap_or(0);
        if n == 0 {
            return Err("the connection to the program broke off");
        }
        let mut end = None;
        let whole = pieces.feed(&chunk[..n], |is_word, bytes| match (is_word, bytes) {
            (false, bytes) => {
                all += bytes.len();
                let _ = say.send(Ok(Bytes::copy_from_slice(bytes)));
            }
            (true, b"open") => {
                if let Some(open) = open.take() {
                    let _ = open.send(());
                }
            }
            (true, b"end") => end = Some(Ok(())),
            (true, _) => end = Some(Err("the program has cut the connection")),
        });
        if let Some(end) = end {
            return end;
        }
        // What is in the machine is in the hands of the customer, and may not wait for our answers.
        if !whole || all.saturating_sub(*taken.borrow()) > 2 * ON_THE_WAY {
            return Err(LOST);
        }
    }
}

async fn to_the_gate(
    mut stdin: impl AsyncWrite + Unpin,
    mut ours: DuplexStream,
    mut taken: watch::Receiver<usize>,
) -> io::Result<()> {
    let head = |kind: u8, n: usize| {
        let n = u32::try_from(n).unwrap_or(u32::MAX).to_be_bytes();
        [&[kind][..], &n].concat()
    };
    let (mut chunk, mut whole, mut answers) = (vec![0; 64 * 1024], false, 0);
    loop {
        tokio::select! {
            changed = taken.changed() => {
                if changed.is_err() {
                    return Ok(());
                }
                let now = *taken.borrow_and_update() / ANSWERED;
                if now > answers {
                    stdin.write_all(&head(b'a', now - answers)).await?;
                    answers = now;
                }
            }
            n = ours.read(&mut chunk), if !whole => {
                let n = n?;
                whole = n == 0;
                let mut frame = head(if whole { b'e' } else { b'd' }, n);
                frame.extend_from_slice(&chunk[..n]);
                stdin.write_all(&frame).await?;
            }
        }
        stdin.flush().await?;
    }
}

impl AsyncRead for Way {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        into: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        while self.rest.is_empty() {
            match std::task::ready!(self.says.poll_recv(cx)) {
                Some(next) => self.rest = next?,
                None => return Poll::Ready(Ok(())),
            }
        }
        let n = self.rest.len().min(into.remaining());
        into.put_slice(&self.rest.split_to(n));
        self.taken.send_modify(|all| *all += n);
        Poll::Ready(Ok(()))
    }
}

impl AsyncWrite for Way {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        bytes: &[u8],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.hears).poll_write(cx, bytes)
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.hears).poll_flush(cx)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.hears).poll_shutdown(cx)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn what_a_mac_gives_leaves_four_gb_to_its_owner() {
        for (gb, most) in TABLE {
            let machine = u64::from(most.memory_mib + MACHINE_MIB);
            assert!(machine + crate::MEMORY_FOR_THE_OWNER <= gb * 1024, "{gb}");
            assert!(most.disk_mib <= 40 * 1024, "{gb}");
        }
        assert!(TABLE.is_sorted_by(|a, b| a.0 > b.0 && a.1.memory_mib > b.1.memory_mib));
    }

    #[test]
    fn a_log_keeps_its_end() {
        let mut tail = Tail::default();
        tail.push(b"hello ");
        tail.push(b"world");
        let log = tail.from(6);
        assert_eq!((&log.bytes[..], log.next), (&b"world"[..], 11));
        let log = tail.from(99);
        assert_eq!((log.bytes.len(), log.next), (0, 11));
        tail.push(&vec![b'x'; LOG]);
        let log = tail.from(0);
        assert_eq!((log.bytes.len(), log.next), (LOG, 11 + LOG as u64));
        assert!(log.bytes.iter().all(|b| *b == b'x'));
    }

    #[test]
    fn docker_says_who_is_at_fault() {
        for (words, image) in [
            (
                "Error response from daemon: manifest for x not found: manifest unknown",
                true,
            ),
            ("pull access denied for x, repository does not exist", true),
            (
                "no matching manifest for linux/arm64/v8 in the manifest list entries",
                true,
            ),
            ("write /a: no space left on device", true),
            (
                "toomanyrequests: You have reached your pull rate limit, access denied",
                false,
            ),
            ("dial tcp: lookup x on 1.1.1.1:53: no such host", false),
            ("net/http: TLS handshake timeout", false),
        ] {
            let why = why_no_image(1, words.into());
            assert_eq!(matches!(why, Trouble::Image(_)), image, "{words}");
        }
        assert!(matches!(
            why_no_image(IMAGE, String::new()),
            Trouble::Image(_)
        ));
    }

    #[test]
    fn how_a_program_ended_is_read_from_the_last_line() {
        let exit = |code, memory| Some(Exit { code, memory });
        for (words, how) in [
            ("ended 0 false\n", exit(0, false)),
            ("ended 137 true\n", exit(137, true)),
            ("Error: x\nended 0 true\n", exit(0, false)),
            ("ended  \n", None),
            ("", None),
        ] {
            assert_eq!(how_it_ended(words), how, "{words}");
        }
    }

    #[test]
    fn the_newest_programs_go_and_no_more_than_needed() {
        let programs = Arc::new(Programs::default());
        let asked = [(); 3].map(|()| Asked::new(None));
        let listed: Vec<Listed> = asked.iter().map(|a| programs.enter(a, 3000, 10)).collect();
        assert_eq!(programs.disk_mib(), 30);
        let gone = || {
            asked
                .iter()
                .map(|a| a.borrow().is_some())
                .collect::<Vec<_>>()
        };
        programs.give_way((1, 4096), 4096);
        assert_eq!(gone(), [false, false, false]);
        programs.give_way((0, 1500), 4096);
        assert_eq!(gone(), [false, false, true]);
        // What is on its way out is for somebody else already.
        programs.give_way((0, 0), 3000);
        assert_eq!(gone(), [false, true, true]);
        programs.all_give_way();
        assert_eq!(gone(), [true, true, true]);
        drop(listed);
        assert_eq!(programs.disk_mib(), 0);
    }

    /// Half an answer is never taken for a whole one.
    #[cfg(unix)]
    #[tokio::test]
    async fn a_connection_that_breaks_is_no_end() {
        const OPEN: &str = r"printf 'e\000\000\000\004\000\000\001\266open';";
        const X: &str = r"printf 'o\000\000\000\001\000\000\002\057x';";
        const END: &str = r"printf 'e\000\000\000\003\000\000\003\151end';";
        const LIVES: &str = "cat > /dev/null";
        for (says, whole) in [
            ([OPEN, X, END, LIVES], Some(true)),
            ([OPEN, X, "", ""], Some(false)),
            // A piece is missing, and the next one says so.
            ([OPEN, END, "", LIVES], Some(false)),
            (
                [
                    r"printf 'e\000\000\000\002\000\000\000\337no';",
                    "",
                    "",
                    LIVES,
                ],
                None,
            ),
            (["", "", "", ""], None),
        ] {
            let mut gate = tokio::process::Command::new("/bin/sh");
            gate.arg("-c").arg(says.concat());
            gate.stdin(Stdio::piped()).stdout(Stdio::piped());
            let way = Way::through(spawn(&mut gate).unwrap()).await;
            assert_eq!(way.is_some(), whole.is_some(), "{says:?}");
            let Some(mut way) = way else { continue };
            let mut heard = Vec::new();
            let read = way.read_to_end(&mut heard).await;
            assert_eq!(Some(read.is_ok()), whole, "{says:?}: {read:?}");
        }
    }
}
