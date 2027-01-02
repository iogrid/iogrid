//! iogridd core supervisor.
//!
//! Owns the tokio runtime and the lifecycle of every subsystem (transport,
//! routing, ui-bridge, scheduler, anti-abuse, workload runners).  Other
//! crates deliberately depend on this crate's public types for events /
//! config / state so the daemon binary stays a thin assembly.
//!
//! Concrete responsibilities:
//!
//! 1. Load `DaemonConfig` from `config.toml` in the state folder (creating defaults
//!    on first boot).
//! 2. Initialise the scheduler + anti-abuse filter + ui-bridge state.
//! 3. Spawn the platform-specific idle-detection / sysinfo poller.
//! 4. Spawn the transport reconnect loop + heartbeat publisher.
//! 5. Spawn the ui-bridge listener on 127.0.0.1:7777.
//! 6. Park on `tokio::signal::ctrl_c` until shutdown, then JoinSet-graceful.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

#[cfg(any(target_os = "linux", windows))]
pub mod answer;
mod awake;
mod bad_hosts;
pub mod capability_report;
pub mod connect;
#[cfg(target_os = "linux")]
pub mod container;
#[cfg(unix)]
pub mod control;
#[cfg(unix)]
mod does;
pub mod host;
pub mod ios_image;
pub mod kept;
#[cfg(unix)]
mod log_file;
mod model;
#[cfg(unix)]
#[cfg_attr(not(target_os = "linux"), allow(dead_code))]
pub mod modules;
pub mod pair;
pub mod program;
#[cfg(unix)]
#[cfg_attr(not(target_os = "macos"), allow(dead_code))]
mod program_machine;
#[cfg(unix)]
pub mod reader;
pub mod renewal;
#[cfg(unix)]
#[cfg_attr(not(target_os = "macos"), allow(dead_code))]
mod run_ai;
pub mod run_programs;
#[cfg(unix)]
pub mod services;
pub mod sharing;
pub mod status;
mod the_line;
pub mod tunnel;
pub mod vpn_wiring;
pub mod workloads;

use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use iogrid_workload_ios::host_macos_major;
use serde::{Deserialize, Serialize};
use tokio::task::JoinSet;

pub use iogrid_anti_abuse::{Filter, InMemoryFilter, RulesetSnapshot};
pub use iogrid_scheduler::{PauseReason as SchedPauseReason, SchedulerConfig, SchedulerHandle};
pub use iogrid_transport::ConnectConfig as TransportConfig;
pub use iogrid_transport::DispatchFrame;
pub use iogrid_ui_bridge::{
    AuditEvent, BridgeState, DaemonStateView, EarningsView, PairHandler, PairRequest, PairResponse,
};
pub use workloads::WorkloadRouter;

use renewal::Work;

pub mod pair_handler;

pub use pair_handler::SupervisorPairHandler;

/// Top-level supervisor state. Mirrors the public dashboard chip in the web UI.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum SupervisorState {
    /// Process has started but has not yet paired with the coordinator.
    Starting,
    /// Connected, idle — workloads will be accepted if scheduler says Active.
    Connected,
    /// Currently executing one or more workloads.
    Active,
    /// Scheduler says Paused — see [`PauseReason`] for the cause.
    Paused,
    /// Fatal error — daemon will exit after flushing audit log.
    Faulted,
}

/// Reasons the scheduler may pause the daemon. Re-exposed here so external
/// callers don't need to depend on the scheduler crate directly.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum PauseReason {
    /// Bandwidth cap reached for the current billing window.
    BandwidthCapReached,
    /// CPU cap reached.
    CpuCapReached,
    /// User is currently active (idle-only mode).
    UserActive,
    /// Outside the provider's configured active calendar window.
    OutsideCalendarWindow,
    /// Provider toggled "paused" from the web UI.
    ManuallyPaused,
}

/// Daemon configuration loaded from disk on startup and hot-reloadable from
/// the UI bridge.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DaemonConfig {
    /// Provider id assigned at pairing time (empty on first boot).
    #[serde(default)]
    pub provider_id: String,
    /// How the owner recognises his account, for example "al…@example.com". It came with the
    /// code that paired this machine, and an older one had none.
    #[serde(default)]
    pub account: String,
    /// Coordinator URL (gRPC over mTLS).
    pub coordinator_url: String,
    /// Daemon state dir — holds cert.pem, key.pem, config.toml, ledger.
    pub state_dir: PathBuf,
    /// UI bridge listen address (loopback only).
    pub ui_listen: std::net::SocketAddr,
    /// SOCKS5 acceptor address (bound to the WireGuard interface in prod).
    pub socks_listen: std::net::SocketAddr,
    /// The website, where the owner connects this machine with his account.
    #[serde(default = "default_web_url")]
    pub web_url: String,
    /// Whether customers use the internet through this machine's connection: proxy and VPN.
    /// Only `iogridd configure` on the machine itself switches it on, for the next start; off
    /// counts at once ([`unshare_when_he_says`]).
    #[serde(default)]
    pub share_connection: bool,
    /// Bandwidth cap, gigabytes per billing window.
    pub bandwidth_cap_gb: u64,
    /// CPU cap, percent of total system CPU.
    pub cpu_cap_pct: u8,
    /// Percent of the memory that iogridd itself may have; what other programs use does not count.
    pub memory_cap_pct: u8,
    /// Only accept work when user has been idle for at least this many seconds.
    pub idle_threshold_secs: u64,
    /// If true, idle-detection gate is enforced.
    pub idle_only: bool,
    /// Heartbeat cadence (seconds).
    pub heartbeat_secs: u64,
    /// How often the lists of bad hosts are asked for while the owner shares (seconds).
    pub filter_refresh_secs: u64,
    /// How this Mac builds iOS apps for others: `off`, `tart` or `native`.
    #[serde(default)]
    pub ios_runner: iogrid_workload_ios::RunnerChoice,
    /// Whether this Mac also builds Android apps for others, each in a virtual machine with
    /// Linux. The owner's yes to iOS builds is none to these, and it works without those.
    #[serde(default)]
    pub android_builds: bool,
    /// Whether customers' own programs run on this computer, each locked in. The owner's yes to builds is none
    /// to these. Only `iogridd configure` on the computer itself switches it on, for the next start; off counts
    /// at once ([`run_programs`]).
    #[serde(default)]
    pub programs: bool,
    /// Whether customers' own programs run on this Mac too, each in a virtual machine of its own
    /// (docs/adr/0027). It counts beside a yes to `programs` alone, which on a Mac is one to ioGrid's own AI
    /// models: that was given to a text that says so. Only at the Mac itself, as the other.
    #[serde(default)]
    pub programs_of_others: bool,
    /// Whether ioGrid's own AI models are among the programs of this Mac. Normally yes, for a yes to `programs`
    /// is one to them. Without them it runs customers' programs alone, and fetches and measures no model.
    #[serde(default = "yes")]
    pub ai_models: bool,
    /// The last order of the owner on the website to switch something off that is in these
    /// settings (`iogrid_workload_ios::SwitchOff`).
    #[serde(default)]
    pub last_switch_off: u64,
    /// The owner has switched something off, and the next start gives him its space back.
    #[serde(default)]
    pub give_space_back: bool,
    /// The owner has moved the switch of `programs`, or has answered the question about it that comes by itself on a
    /// Mac: it does not come again. Another account is asked anew.
    #[serde(default)]
    pub asked_about_models: bool,
    /// Builds at the same time, for iOS and Android together: 1, or 2, which is Apple's
    /// limit for VMs with macOS. The Mac's memory says which two run beside each other.
    #[serde(default = "default_ios_max_builds")]
    pub ios_max_builds: usize,
    /// How many VM images with macOS the daemon keeps, 50 to 85 GB each. For Android there is
    /// one, 5 GB.
    #[serde(default = "default_ios_keep_images")]
    pub ios_keep_images: usize,
    /// Builds also run while nobody has told the address of this home, which they could
    /// reach then. For an owner who knows whose apps his Mac builds.
    #[serde(default)]
    pub ios_without_home_address: bool,
    /// No build starts with less free disk space than this, in GB. Our AI models leave as much free when they are
    /// fetched, and 15 at least.
    #[serde(default = "default_ios_min_free_gb")]
    pub ios_min_free_gb: u64,
    /// Keep the machine awake while the daemon runs. macOS only, and only on
    /// mains power.
    #[serde(default)]
    pub keep_awake: bool,
    /// The owner has said that this Mac may sleep although it takes builds: it hears of no order then. `false` in
    /// `keep_awake` does not say that, because every file has it.
    #[serde(default)]
    pub may_sleep: bool,
    /// Visitors of a demo may connect straight to this Mac, and can then see the address of this home. Its owner
    /// says no at this Mac, and nobody says it for him. A file from before this has no line for it: yes.
    #[serde(default = "default_demo_direct")]
    pub demo_direct: bool,
    /// VPN-542 (#542): VPN module configuration. `None` means
    /// disabled — pure SOCKS5 mode (the legacy default). The CLI
    /// flags `--vpn-svc / --vpn-listen-addr / --stun-server /
    /// --region` populate this when present.
    #[serde(default)]
    pub vpn: VpnConfig,
}

fn default_web_url() -> String {
    "https://iogrid.org".into()
}
fn yes() -> bool {
    true
}
fn default_demo_direct() -> bool {
    true
}
fn default_ios_max_builds() -> usize {
    1
}
fn default_ios_keep_images() -> usize {
    2
}
fn default_ios_min_free_gb() -> u64 {
    40
}

/// VPN-side configuration. Populated from the `--vpn-svc` etc. CLI
/// flags or from `config.toml`'s `[vpn]` table. When `vpn_svc_url`
/// is empty the supervisor skips spawning the VPN modules entirely.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct VpnConfig {
    /// vpn-svc base URL (e.g. `https://api.iogrid.org`). Empty
    /// string disables the VPN modules.
    #[serde(default)]
    pub vpn_svc_url: String,
    /// UDP address the boringtun WG server binds to. Defaults to
    /// `0.0.0.0:51820` (the IANA-registered WG port).
    #[serde(default = "default_vpn_listen_addr")]
    pub vpn_listen_addr: String,
    /// Region slug we advertise on register + health POSTs. Empty
    /// string defaults to `us-east-1` at register time.
    #[serde(default)]
    pub region: String,
    /// #557: the public IP to publish for the VPN instead of the address our
    /// server sees this home under. For a daemon behind a UDP load balancer
    /// or a port-forward with another address. Customers cannot reach it
    /// through this home. Empty = disabled.
    #[serde(default)]
    pub public_ip: String,
    /// #529 path c: Linux WAN interface the TunForwardSink installs
    /// iptables MASQUERADE on. Empty = `eth0` (matches stock GH runner
    /// + most Hetzner provider images).
    ///
    /// Set this when the provider host has a different uplink (e.g.
    /// `wlan0` on a residential box, `enp4s0` on a workstation).
    #[serde(default)]
    pub wan_iface: String,
    /// #529 path c: name of the TUN device the daemon creates for
    /// inner-packet forwarding. Empty = `iogrid-tun0`. Override only
    /// if the host already has an interface with that name.
    #[serde(default)]
    pub tun_ifname: String,
}

/// The default of earlier releases. No route serves this host, but their first
/// start wrote it into `config.toml`.
const RETIRED_COORDINATOR_URL: &str = "https://coordinator.iogrid.org:443";

fn default_vpn_listen_addr() -> String {
    "0.0.0.0:51820".to_string()
}

impl Default for VpnConfig {
    fn default() -> Self {
        Self {
            vpn_svc_url: String::new(),
            vpn_listen_addr: default_vpn_listen_addr(),
            region: String::new(),
            public_ip: String::new(),
            wan_iface: String::new(),
            tun_ifname: String::new(),
        }
    }
}

impl Default for DaemonConfig {
    fn default() -> Self {
        let home = std::env::var_os("HOME")
            .or_else(|| std::env::var_os("USERPROFILE"))
            .map(PathBuf::from)
            .unwrap_or_else(|| PathBuf::from("/var/lib/iogrid"));
        Self {
            provider_id: String::new(),
            account: String::new(),
            coordinator_url: iogrid_transport::DEFAULT_COORDINATOR_URL.to_string(),
            state_dir: home.join(".iogrid"),
            ui_listen: "127.0.0.1:7777".parse().expect("static loopback"),
            socks_listen: "127.0.0.1:7878".parse().expect("static loopback"),
            web_url: default_web_url(),
            share_connection: false,
            bandwidth_cap_gb: 50,
            cpu_cap_pct: 30,
            memory_cap_pct: 25,
            idle_threshold_secs: 300,
            idle_only: true,
            heartbeat_secs: 5,
            filter_refresh_secs: 300,
            ios_runner: iogrid_workload_ios::RunnerChoice::default(),
            android_builds: false,
            programs: false,
            programs_of_others: false,
            ai_models: true,
            last_switch_off: 0,
            give_space_back: false,
            asked_about_models: false,
            ios_max_builds: default_ios_max_builds(),
            ios_keep_images: default_ios_keep_images(),
            ios_without_home_address: false,
            ios_min_free_gb: default_ios_min_free_gb(),
            keep_awake: false,
            may_sleep: false,
            demo_direct: default_demo_direct(),
            vpn: VpnConfig::default(),
        }
    }
}

impl DaemonConfig {
    /// Path of the config TOML file on disk.
    pub fn config_path(&self) -> PathBuf {
        self.state_dir.join("config.toml")
    }

    /// The config in `state_dir`, or the defaults if there is none. Unlike
    /// [`Self::load_or_init`] it writes nothing: a command that only looks, or a pairing
    /// that fails, must not leave a half-made state folder.
    pub fn read(state_dir: &Path) -> anyhow::Result<Self> {
        if state_dir.join("config.toml").exists() {
            return Self::load_or_init(state_dir);
        }
        Ok(Self {
            state_dir: state_dir.to_path_buf(),
            ..Self::default()
        })
    }

    /// What the owner has said about a Mac on its charger: it stays awake, or it may sleep. `None`: nothing, and
    /// then it stays awake as long as it takes builds.
    pub fn stays_awake(&self) -> Option<bool> {
        match (self.keep_awake, self.may_sleep) {
            (true, _) => Some(true),
            (false, true) => Some(false),
            (false, false) => None,
        }
    }

    /// The same as [`Self::stays_awake`], from now on.
    pub fn stay_awake(&mut self, on: bool) {
        self.keep_awake = on;
        self.may_sleep = !on;
    }

    /// [`Self::demo_direct`] as it is stored now, so that a word of the owner counts without a new start. While
    /// the settings are not to be read the address of his home stays hidden: that costs a visitor speed only.
    fn demo_direct_now(state_dir: &Path) -> bool {
        match Self::read(state_dir) {
            Ok(config) => config.demo_direct,
            Err(e) => {
                tracing::warn!("the settings cannot be read, no visitor connects straight: {e:#}");
                false
            }
        }
    }

    /// Whether it takes builds.
    pub(crate) fn builds(&self) -> bool {
        self.ios_runner != iogrid_workload_ios::RunnerChoice::Off || self.android_builds
    }

    /// What the builds on this machine get.
    pub fn ios_settings(&self) -> iogrid_workload_ios::Settings {
        iogrid_workload_ios::Settings::new(
            self.state_dir.clone(),
            self.ios_max_builds,
            self.ios_keep_images,
            self.ios_min_free_gb,
            host::HostFacts::read().for_builds(),
        )
        .with_android(self.android_builds)
        .with_programs(self.programs && self.programs_of_others)
    }

    /// The owner's word on `programs`. A no takes that on programs of others back: a later yes to our own models
    /// is none to those. And it is one to the models again, whatever stood here before.
    pub fn switch_programs(&mut self, on: bool) {
        self.programs = on;
        if !on {
            self.switch_programs_of_others(false);
            self.ai_models = true;
        }
    }

    /// The owner's word on customers' programs on a Mac. What they needed goes with the next start.
    pub fn switch_programs_of_others(&mut self, on: bool) {
        self.give_space_back |= self.programs_of_others && !on;
        self.programs_of_others = on;
    }

    /// Load config from disk; if missing, write defaults and return them.
    ///
    /// In addition, when the `IOGRID_SCHEDULER_PROFILE` environment variable
    /// is set to a recognised value (currently `headless`), the scheduler
    /// fields are overridden with that profile's defaults and the result is
    /// persisted back to `config.toml`. This means subsequent boots on the
    /// same machine pick up the correct profile even without re-setting the
    /// env var. Unrecognised values are ignored (laptop defaults stick).
    /// See iogrid#268.
    ///
    /// A saved [`RETIRED_COORDINATOR_URL`] counts as the present default. The
    /// file is not rewritten for that, so a host where it is read-only starts as
    /// before; the next save (pairing, for one) writes the new address. Any other
    /// address is the operator's choice and stays.
    pub fn load_or_init(state_dir: &Path) -> anyhow::Result<Self> {
        std::fs::create_dir_all(state_dir)?;
        let path = state_dir.join("config.toml");
        let (mut cfg, existed) = if path.exists() {
            let body = std::fs::read_to_string(&path)?;
            let mut cfg: DaemonConfig = toml::from_str(&body)?;
            if cfg.coordinator_url.trim_end_matches('/') == RETIRED_COORDINATOR_URL {
                cfg.coordinator_url = iogrid_transport::DEFAULT_COORDINATOR_URL.to_string();
            }
            (cfg, true)
        } else {
            let cfg = DaemonConfig {
                state_dir: state_dir.to_path_buf(),
                ..DaemonConfig::default()
            };
            (cfg, false)
        };
        // Whoever has it on needs no question, also when he switches it off with the next word.
        cfg.asked_about_models |= cfg.programs;
        // The folder the config lies in is the state folder, whatever an
        // older config.toml says: a copied or moved folder must keep working.
        cfg.state_dir = state_dir.to_path_buf();

        // Apply IOGRID_SCHEDULER_PROFILE override (if set + recognised).
        // We do this after the on-disk load so that a one-shot env-var run
        // permanently flips the persisted scheduler fields, matching the
        // contract described in iogrid#268.
        let profile_changed = match std::env::var("IOGRID_SCHEDULER_PROFILE") {
            Ok(p) => cfg.apply_scheduler_profile(&p),
            Err(_) => false,
        };

        if !existed || profile_changed {
            cfg.save()?;
        }
        Ok(cfg)
    }

    /// Overlay the scheduler-related fields from a profile (e.g. `"headless"`).
    ///
    /// Returns `true` if any of the four scheduler fields actually changed,
    /// so the caller can decide whether to re-persist `config.toml`.
    /// Unrecognised / empty profile names are no-ops and return `false`.
    pub fn apply_scheduler_profile(&mut self, profile: &str) -> bool {
        // Only flip the four scheduler-owned fields. Everything else
        // (coordinator URL, listen addresses, provider id) stays
        // exactly as loaded so we don't clobber operator overrides.
        let sched = SchedulerConfig::default_for_profile(profile);

        // `default_for_profile` returns laptop defaults for any unrecognised
        // value, but we don't want to silently re-stamp a config that the
        // operator may have hand-edited. So bail unless the caller asked for
        // an explicitly-recognised non-default profile.
        let recognised = matches!(profile, "headless");
        if !recognised {
            return false;
        }

        let mut changed = false;
        if self.bandwidth_cap_gb != sched.bandwidth_cap_gb {
            self.bandwidth_cap_gb = sched.bandwidth_cap_gb;
            changed = true;
        }
        if self.cpu_cap_pct != sched.cpu_cap_pct {
            self.cpu_cap_pct = sched.cpu_cap_pct;
            changed = true;
        }
        if self.memory_cap_pct != sched.memory_cap_pct {
            self.memory_cap_pct = sched.memory_cap_pct;
            changed = true;
        }
        if self.idle_threshold_secs != sched.idle_threshold_secs {
            self.idle_threshold_secs = sched.idle_threshold_secs;
            changed = true;
        }
        if self.idle_only != sched.idle_only {
            self.idle_only = sched.idle_only;
            changed = true;
        }
        changed
    }

    /// Persist this config to `state_dir/config.toml`, whole or not at all: on a full disk
    /// the one before stays. Without it the program does not know which machine this is.
    pub fn save(&self) -> anyhow::Result<()> {
        let body = toml::to_string_pretty(self)?;
        iogrid_transport::identity::write_private(&self.config_path(), body.as_bytes())?;
        Ok(())
    }

    /// Derive a scheduler config from the daemon config.
    pub fn scheduler(&self) -> SchedulerConfig {
        SchedulerConfig {
            bandwidth_cap_gb: self.bandwidth_cap_gb,
            cpu_cap_pct: self.cpu_cap_pct,
            memory_cap_pct: self.memory_cap_pct,
            idle_threshold_secs: self.idle_threshold_secs,
            idle_only: self.idle_only,
            calendar: Vec::new(),
        }
    }
}

/// Platform-specific idle source for the scheduler poller.
#[derive(Debug, Default, Clone, Copy)]
pub struct PlatformIdleSource;

impl iogrid_scheduler::IdleSource for PlatformIdleSource {
    fn idle_seconds(&self) -> u64 {
        #[cfg(target_os = "linux")]
        {
            iogrid_platform_linux::idle_seconds()
        }
        #[cfg(target_os = "macos")]
        {
            iogrid_platform_mac::idle_seconds()
        }
        #[cfg(target_os = "windows")]
        {
            iogrid_platform_windows::idle_seconds()
        }
        #[cfg(not(any(target_os = "linux", target_os = "macos", target_os = "windows")))]
        {
            u64::MAX
        }
    }
}

/// Workload-type slugs this daemon advertises in its `DaemonHello`: `BANDWIDTH` when its
/// owner shares his connection, and a Mac whose owner allows a runner that works there
/// takes its `builds` too (`iogrid_workload_ios::Runner::workload_types`).
pub fn eligible_workload_types(shares: bool, builds: &[&str]) -> Vec<String> {
    let types = shares.then_some(&"BANDWIDTH").into_iter().chain(builds);
    types.map(|t| (*t).to_string()).collect()
}

/// Supervisor — owns the tokio runtime and subsystem joinset.
pub struct Supervisor {
    config: DaemonConfig,
    state: SupervisorState,
    scheduler: SchedulerHandle,
    filter: Arc<InMemoryFilter>,
    /// The one guard that every path of customer traffic asks: the proxy tunnels, the VPN
    /// exit and the virtual machines of builds.
    guard: Arc<iogrid_routing::EgressGuard>,
    bridge: BridgeState,
    /// The runner for builds, until the poller takes it.
    ios: Option<iogrid_workload_ios::Runner>,
    /// What it builds, as workload types.
    builds: Vec<&'static str>,
    shutdown: Arc<tokio::sync::Notify>,
    renewal: Arc<renewal::Renewal>,
    program: Arc<program::Program>,
    connector: Arc<connect::Connector>,
    // Holds the dispatch-bridge watch sender for the lifetime of the
    // supervisor so the bridge's `run_with_reconnect` cancel-receiver
    // doesn't see a closed channel and spin-loop. See #482.
    dispatch_cancel: Option<tokio::sync::watch::Sender<bool>>,
    // #705: the iOS-build poller and what stops it. None until spawned.
    build_poller: Option<(
        tokio::sync::watch::Sender<bool>,
        tokio::task::JoinHandle<()>,
    )>,
    /// Why customers' programs have no virtual machine here, as long as there is no runner for one.
    no_machines: Arc<parking_lot::Mutex<String>>,
    /// The same for customers' programs.
    programs: Option<(
        tokio::sync::watch::Sender<bool>,
        tokio::task::JoinHandle<()>,
    )>,
}

impl std::fmt::Debug for Supervisor {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Supervisor")
            .field("state", &self.state)
            .field("coordinator", &self.config.coordinator_url)
            .field("ui_listen", &self.config.ui_listen)
            .finish()
    }
}

impl Supervisor {
    /// Build a supervisor with the supplied config.
    pub fn new(config: DaemonConfig) -> Self {
        let public_ip = config.vpn.public_ip.trim().parse().ok();
        let guard = iogrid_routing::EgressGuard::new(&config.coordinator_url, public_ip);
        guard.share(config.share_connection);
        let guard = Arc::new(guard);
        let settings = settings_for_builds(&config, &guard);
        let ios = iogrid_workload_ios::runner_for(config.ios_runner, &settings);
        let no_machines = Arc::new(parking_lot::Mutex::new(
            ios.as_ref().err().cloned().unwrap_or_default(),
        ));
        let no_builds = match &ios {
            Err(why) => Some(why.clone()),
            // It is here for customers' programs alone.
            Ok(runner) if runner.workload_types().is_empty() => {
                settings.why_no_builds(config.ios_runner)
            }
            Ok(_) => None,
        };
        let ios_builds = match no_builds {
            Some(_) if host_macos_major() == 0 => String::new(),
            Some(why) if !wants_builds(&config) => why,
            Some(why) => format!("none: {why}"),
            None => "not asked for any yet".into(),
        };
        let scheduler = SchedulerHandle::new(config.scheduler());
        scheduler.keep_manual_pause_in(config.state_dir.join("paused"));
        let shutdown = Arc::new(tokio::sync::Notify::new());
        let renewal = Arc::new(renewal::Renewal::new(shutdown.clone()));
        let paused = scheduler.clone();
        let why = move || why_paused(&paused);
        let wanted = scheduler.clone();
        let connector = Arc::new(connect::Connector::new(&config, renewal.clone()));
        let changes = connector.clone();
        let awake = connector.awake().clone();
        let may_sleep = move || awake.may_sleep();
        let settings_in = config.state_dir.clone();
        let direct = move || DaemonConfig::demo_direct_now(&settings_in);
        let ios = ios.ok().map(|r| {
            r.pause_when(why)
                .moves_when(move || wanted.wanted_back())
                .sleeps_when(may_sleep)
                .direct_when(direct)
                .with_changes(changes)
        });
        let builds = ios.as_ref().map(|r| r.workload_types());
        let filter = Arc::new(InMemoryFilter::new());
        let bridge = BridgeState::default()
            .with_scheduler(scheduler.clone())
            .with_filter(filter.clone());
        // #438 piece 3 — supervisor PairHandler. POST /pair now mints +
        // persists a bearer + flips per-route enforcement instead of
        // returning 503.
        let pair_handler = Arc::new(SupervisorPairHandler::new(
            config.state_dir.clone(),
            bridge.bearer_token.clone(),
        ));
        let bridge = bridge.with_pair_handler(pair_handler);
        // #438 piece 4 — re-arm bearer enforcement on startup. If a
        // previous pair persisted bearer.txt next to cert.pem / key.pem,
        // load it back into the BridgeState so /state /config /earnings
        // /audit/* enforce immediately instead of falling
        // back to pre-pair pass-through. I/O failures don't fail the
        // boot — they just leave enforcement off until the next pair.
        match iogrid_transport::identity::IdentityBundle::load_bearer(&config.state_dir) {
            Ok(Some(token)) => {
                bridge.set_bearer_token(Some(token));
                tracing::info!(state_dir = %config.state_dir.display(), "bearer re-armed from disk");
            }
            Ok(None) => {
                tracing::info!(
                    state_dir = %config.state_dir.display(),
                    "no persisted bearer — UI bridge runs pre-pair pass-through",
                );
            }
            Err(e) => {
                tracing::warn!(error = %e, state_dir = %config.state_dir.display(), "failed to load persisted bearer; UI bridge runs pre-pair pass-through");
            }
        }
        bridge.set(DaemonStateView {
            state: "starting".into(),
            version: env!("CARGO_PKG_VERSION").to_string(),
            provider_id: config.provider_id.clone(),
            coordinator_url: config.coordinator_url.clone(),
            ios_builds,
            programs: run_programs::first_words(&config),
            ..Default::default()
        });
        Self {
            config,
            state: SupervisorState::Starting,
            scheduler,
            filter,
            guard,
            bridge,
            ios,
            no_machines,
            builds: builds.unwrap_or_default(),
            shutdown,
            program: Arc::new(program::Program::new(renewal.clone())),
            renewal,
            connector,
            dispatch_cancel: None,
            build_poller: None,
            programs: None,
        }
    }

    /// Current state.
    pub fn state(&self) -> SupervisorState {
        self.state
    }

    /// Borrowed config.
    pub fn config(&self) -> &DaemonConfig {
        &self.config
    }

    /// Borrowed scheduler handle.
    pub fn scheduler(&self) -> &SchedulerHandle {
        &self.scheduler
    }

    /// Borrowed filter.
    pub fn filter(&self) -> Arc<InMemoryFilter> {
        self.filter.clone()
    }

    /// Borrowed UI bridge state.
    pub fn bridge(&self) -> &BridgeState {
        &self.bridge
    }

    /// `notify_one` on this ends [`Self::run`]. For callers that get no
    /// signal: the Windows service, the macOS menu bar.
    pub fn shutdown_handle(&self) -> Arc<tokio::sync::Notify> {
        self.shutdown.clone()
    }

    /// Says after [`Self::run`] whether the system has to start this program again.
    pub fn renewal(&self) -> Arc<renewal::Renewal> {
        self.renewal.clone()
    }

    /// Everybody on the machine reaches the local web interface, and it cannot see who
    /// asks. Where the control socket does, only a program that may read the state folder
    /// gets in there, and a browser with the secret that the control socket has given out.
    #[cfg_attr(windows, allow(dead_code))]
    fn close_the_local_port(&mut self) -> anyhow::Result<()> {
        self.bridge.pair_handler = None;
        self.bridge.door = Some(self.connector.clone());
        if self.bridge.bearer_snapshot().is_none() {
            let bearer = BridgeState::generate_bearer();
            iogrid_transport::identity::IdentityBundle::save_bearer(
                &self.config.state_dir,
                &bearer,
            )?;
            self.bridge.set_bearer_token(Some(bearer));
        }
        Ok(())
    }

    /// The page of that name, and what helps with signing in.
    #[cfg(unix)]
    #[cfg_attr(not(target_os = "macos"), allow(dead_code))]
    fn what_this_mac_does(&self) -> Arc<services::Services> {
        let reader = Arc::new(reader::Reader::default());
        let scheduler = self.scheduler.clone();
        let paused = move || why_paused(&scheduler).is_some();
        let state_dir = &self.config.state_dir;
        let help = iogrid_sign_in_help::Help::open(state_dir, reader.clone(), paused);
        Arc::new(services::Services::new(
            &self.config,
            self.connector.clone(),
            self.renewal.clone(),
            self.scheduler.clone(),
            self.bridge.view.clone(),
            Arc::new(help),
            reader,
        ))
    }

    /// Drive the supervisor to completion. Returns when shutdown is
    /// requested (SIGINT / SIGTERM on Unix, Ctrl+C on Windows, or `quit` on
    /// the control socket of the macOS service).
    pub async fn run(mut self) -> anyhow::Result<()> {
        tracing::info!(
            coordinator = %self.config.coordinator_url,
            ui_listen = %self.config.ui_listen,
            socks_listen = %self.config.socks_listen,
            "iogridd supervisor starting",
        );
        // First of all, because it also keeps a second daemon from starting
        // on the same machine.
        let ui_listener = tokio::net::TcpListener::bind(self.config.ui_listen)
            .await
            .map_err(|e| {
                anyhow::anyhow!(
                    "{} is taken ({e}); is another iogridd running?",
                    self.config.ui_listen
                )
            })?;
        self.state = SupervisorState::Connected;
        let mut tasks: JoinSet<anyhow::Result<()>> = JoinSet::new();

        let awake = self.connector.awake().clone();
        tasks.spawn(async move {
            awake.run().await;
            Ok(())
        });

        // Help with signing in, which only the service of a Mac has.
        #[cfg(target_os = "macos")]
        let mut help: Option<Arc<dyn iogrid_line::Helps>> = None;
        // Only the service of macOS may write into the folder of this socket.
        #[cfg(target_os = "macos")]
        {
            use iogrid_platform_mac::service;
            match control::listen(&service::socket()) {
                Ok(listener) => {
                    self.close_the_local_port()?;
                    let files = program::Files::of_the_service(&self.config.state_dir);
                    self.program.use_files(files);
                    let services = self.what_this_mac_does();
                    help = Some(services.help.clone());
                    let tries = services.help.clone();
                    tasks.spawn(async move {
                        tries.try_again().await;
                        Ok(())
                    });
                    self.bridge.services = Some(services.clone());
                    let control = control::Control {
                        services: Some(services),
                        parts: None,
                        state_dir: self.config.state_dir.clone(),
                        scheduler: self.scheduler.clone(),
                        shutdown: self.shutdown.clone(),
                        connector: self.connector.clone(),
                        program: self.program.clone(),
                        people: control::People {
                            installed_by: service::installed_by(),
                            admins: Some(service::ADMINS),
                        },
                    };
                    tasks.spawn(async move {
                        control::serve(listener, Arc::new(control)).await;
                        Ok(())
                    });
                }
                Err(e) => tracing::warn!(
                    error = %e,
                    "not the service of this Mac: nobody can pause this program"
                ),
            }
        }

        // The service of the package, which the application of the VPN has added (docs/adr/0036).
        #[cfg(target_os = "linux")]
        if let Some(socket) = iogrid_platform_linux::own_control_socket() {
            match control::listen(&socket) {
                Ok(listener) => {
                    self.close_the_local_port()?;
                    let parts = modules::Parts::new(
                        &self.config,
                        self.scheduler.clone(),
                        self.bridge.view.clone(),
                    );
                    let control = control::Control {
                        services: None,
                        parts: Some(parts),
                        state_dir: self.config.state_dir.clone(),
                        scheduler: self.scheduler.clone(),
                        shutdown: self.shutdown.clone(),
                        connector: self.connector.clone(),
                        program: self.program.clone(),
                        people: control::People {
                            installed_by: iogrid_platform_linux::INSTALLED_BY.into(),
                            admins: None,
                        },
                    };
                    tasks.spawn(async move {
                        control::serve(listener, Arc::new(control)).await;
                        Ok(())
                    });
                }
                Err(e) => tracing::warn!(
                    error = %e,
                    "the application of the VPN cannot ask this program how it is"
                ),
            }
        }

        let renewal = self.renewal.clone();
        self.bridge.here = Some(Arc::new(move || renewal.here()));
        #[cfg(not(target_os = "macos"))]
        {
            let program = self.program.clone();
            self.bridge.update = Some(Arc::new(move || program.press()));
            let program = self.program.clone();
            self.bridge.free = Some(Arc::new(move || program.make_free()));
        }
        // On a Mac the control socket says it.
        #[cfg(target_os = "linux")]
        {
            self.bridge.does = Some(does::whenever_asked(&self.config.state_dir));
        }
        #[cfg(any(target_os = "linux", windows))]
        match answer::Door::open(&self.config.state_dir) {
            Ok(door) => {
                let program = self.program.clone();
                let state = self.config.state_dir.clone();
                program.use_files(program::Files::of_the_service(&state));
                let answers = answer::serve(door, program.clone());
                tasks.spawn(async {
                    answers.await;
                    Ok(())
                });
                // The installer sets up the job for new versions when this program has proved itself.
                tasks.spawn(async move {
                    loop {
                        tokio::time::sleep(Duration::from_secs(60)).await;
                        program.use_files(program::Files::of_the_service(&state));
                    }
                });
            }
            Err(e) => tracing::warn!(
                error = %e,
                "nobody can ask this program how it is, so no new version comes by itself"
            ),
        }

        #[cfg(target_os = "macos")]
        tasks.spawn(async {
            log_file::keep_short(iogrid_platform_mac::service::LOG_FILE.as_ref()).await;
            Ok(())
        });

        // Idle + sysinfo poller.
        let h_poll = iogrid_scheduler::spawn_poller(
            self.scheduler.clone(),
            PlatformIdleSource,
            Duration::from_secs(5),
        );
        tasks.spawn(async move {
            h_poll.await.map_err(anyhow::Error::from)?;
            Ok(())
        });

        // UI bridge.
        let bridge = self.bridge.clone();
        tasks.spawn(async move {
            iogrid_ui_bridge::serve(ui_listener, bridge)
                .await
                .map_err(anyhow::Error::from)
        });

        // Heartbeat pump.
        //
        // #311: when the daemon has a paired identity + reachable
        // coordinator URL, route heartbeats over a real bidi gRPC stream
        // (`SchedulingService.StreamHeartbeats`) so the coordinator's
        // providers-svc can UPDATE `providers.last_seen_at` on every
        // tick. Without this, the row stayed frozen at `registered_at`
        // and `/admin/providers` showed paired daemons as "offline"
        // forever (the founder DoD bug under #309).
        //
        // First-boot / unpaired daemons fall back to the in-memory
        // [`MemSink`] — there is no identity bundle to mTLS with yet,
        // so the heartbeats can't leave the box anyway.
        let provider_id = if self.config.provider_id.is_empty() {
            "unpaired".to_string()
        } else {
            self.config.provider_id.clone()
        };
        if let Some(hb_cfg) = live_transport_config(&self.config) {
            let live = iogrid_transport::spawn_live_heartbeats(hb_cfg);
            let h_hb = iogrid_transport::spawn_heartbeat_pump(
                provider_id.clone(),
                self.scheduler.clone(),
                live.sink.clone(),
                Duration::from_secs(self.config.heartbeat_secs),
            );
            tasks.spawn(async move {
                h_hb.await.map_err(anyhow::Error::from)?;
                Ok(())
            });

            // Consume server-side acks and apply them to the scheduler.
            // `operations_pause`: the owner has paused this machine on
            // the website, or ioGrid has stopped it.
            // `config_changed` is logged for now — the SchedulingConfig
            // refresh wire is owned by a separate follow-up; the daemon
            // currently rereads on next boot.
            let scheduler_for_ack = self.scheduler.clone();
            let iogrid_transport::LiveHeartbeatHandle {
                sink: _,
                ack_rx,
                cancel_tx,
                task,
            } = live;
            let mut ack_rx = ack_rx;
            tasks.spawn(async move {
                while let Some(ack) = ack_rx.recv().await {
                    scheduler_for_ack
                        .set_operations_pause(ack.operations_pause, ack.paused_by_owner);
                    if ack.config_changed {
                        tracing::info!("coordinator signalled config_changed in heartbeat ack");
                    }
                }
                Ok(())
            });

            // Bridge task runs until process exit. Keep the cancel sender
            // alive in the task so the watch channel stays open without
            // tying up another JoinSet entry; wiring `cancel_tx` to the
            // supervisor shutdown path is a follow-up alongside the
            // dispatch-bridge shutdown wire.
            tasks.spawn(async move {
                let _keep = cancel_tx;
                task.await.map_err(anyhow::Error::from)?;
                Ok(())
            });
            tracing::info!(
                provider_id = %provider_id,
                "live heartbeat bridge spawned (SchedulingService.StreamHeartbeats)"
            );
        } else {
            let sink = Arc::new(iogrid_transport::MemSink::default());
            let h_hb = iogrid_transport::spawn_heartbeat_pump(
                provider_id.clone(),
                self.scheduler.clone(),
                sink.clone(),
                Duration::from_secs(self.config.heartbeat_secs),
            );
            tasks.spawn(async move {
                h_hb.await.map_err(anyhow::Error::from)?;
                Ok(())
            });
            tracing::info!("heartbeat pump using MemSink (no paired identity yet)");
        }

        // Customers only come once this daemon is paired, so only then does it
        // have to know its outside address.
        let guard = self.guard.clone();
        if !self.config.provider_id.trim().is_empty() {
            let guard = guard.clone();
            tasks.spawn(async move {
                guard.keep_current().await;
                Ok(())
            });
        }
        let pauses = self.scheduler.clone();
        let sharing = Arc::new(sharing::Sharing::new(
            &self.config.state_dir,
            guard.clone(),
            Arc::new(sharing::System),
            self.filter.clone(),
            move || why_paused(&pauses).is_some(),
        ));
        let shares = self.config.share_connection;
        let runs = eligible_workload_types(shares, &self.builds);
        let (offer, offered_types) = tokio::sync::watch::channel(types_on_offer(&runs, false));
        tasks.spawn(keep_offer_current(
            runs,
            guard.known(),
            guard.shared(),
            self.renewal.held(),
            offer,
        ));
        if shares {
            let (state_dir, guard) = (self.config.state_dir.clone(), guard.clone());
            tasks.spawn(async move {
                unshare_when_he_says(&state_dir, &guard).await;
                Ok(())
            });
        }

        // Workload dispatch router — wires either:
        //   * the real bidi gRPC stream (`iogrid_transport::spawn_live_dispatch`)
        //     when the daemon has a paired identity bundle on disk + a non-
        //     placeholder coordinator URL, OR
        //   * an in-process loopback (`iogrid_transport::dispatch_loopback`)
        //     for unit tests + first-boot/unpaired state where the daemon has
        //     nothing to talk to yet.
        //
        // The router itself doesn't care which side it's wired to — the
        // DispatchChannel shape is identical. The loopback `_coord_side` is
        // dropped intentionally so test code that needs to drive the other
        // end calls `dispatch_loopback()` directly.
        let no_runner = self.ios.is_none();
        #[cfg_attr(not(target_os = "macos"), allow(unused_mut))]
        let mut others_run_here = false;
        let daemon_side = match live_transport_config(&self.config) {
            Some(mut connect_cfg) => {
                // #253: pre-resolve the coordinator's IP HERE — on the
                // supervisor task, BEFORE any reconnect loop spawns. The
                // resulting `Arc<RwLock<SocketAddr>>` is stashed on
                // `ConnectConfig` so every per-attempt `Channel::connect`
                // reads the cached IP instead of running `lookup_host`
                // inside the per-attempt future tonic / tower can drop.
                //
                // If pre-resolve fails (no network at boot, captive
                // portal, DNS daemon not yet up), we *still* spawn the
                // live bridge — `Channel::connect` falls back to the
                // legacy in-loop resolver path (PR #251) and the
                // reconnect loop's backoff covers the transient.
                // The supervisor isn't a viable place to block boot on
                // DNS: the operator may have brought up iogridd before
                // their VPN / wifi.
                match iogrid_transport::pre_resolve_addr(&connect_cfg.coordinator_url).await {
                    Ok(arc) => {
                        connect_cfg.resolved_addr = Some(arc.clone());
                        // Hourly refresh — picks up coordinator LB IP
                        // rotations even when the daemon stays healthy.
                        // The cancel watch is wired into the JoinSet's
                        // shutdown path via the Drop on the sender.
                        let (refresh_cancel_tx, refresh_cancel_rx) =
                            tokio::sync::watch::channel(false);
                        let refresh_handle = iogrid_transport::spawn_addr_refresh(
                            connect_cfg.coordinator_url.clone(),
                            arc,
                            Duration::from_secs(3600),
                            refresh_cancel_rx,
                        );
                        // Keep the sender alive until shutdown by
                        // moving it into the joinset task; when the
                        // joinset is shutdown(), the task drops the
                        // sender and the refresh loop exits.
                        tasks.spawn(async move {
                            let _keep = refresh_cancel_tx;
                            refresh_handle.await.map_err(anyhow::Error::from)?;
                            Ok(())
                        });
                    }
                    Err(e) => {
                        tracing::warn!(
                            coordinator = %connect_cfg.coordinator_url,
                            error = %e,
                            "supervisor pre-resolve failed; falling back to per-attempt resolver (PR #251)"
                        );
                    }
                }
                // #253: single-permit semaphore. Phase 0 only the
                // dispatch loop dials, so it's a no-op today; once
                // heartbeat + ruleset become real gRPC streams the
                // permit prevents three parallel connect attempts
                // racing through the same blocking-getaddrinfo pool.
                connect_cfg.connect_semaphore = Some(Arc::new(tokio::sync::Semaphore::new(1)));

                let hello = iogrid_transport::DispatchHello {
                    provider_id: self.config.provider_id.clone(),
                    // BANDWIDTH, so that the proxy-gateway SOCKS5 path can route
                    // customer traffic, as long as the owner shares his connection
                    // and its address is known (see `types_on_offer`).
                    // IOS_BUILD and ANDROID_BUILD are added when
                    // this Mac has a runner its owner allows. workloads-svc's scheduler hard-
                    // filters `ios_build` to providers that both advertise the
                    // type AND report Platform=macos, so non-Macs that somehow
                    // advertised it would still be rejected. (DOCKER/GPU get
                    // added by their respective runner wires.)
                    supported_types: offered_types,
                    max_concurrent: 4,
                    // #737: advertise the host macOS major version so the
                    // scheduler can reject iOS-build jobs whose required
                    // Xcode/guest-macOS image this host is too old to run.
                    host_macos_version: host_macos_major(),
                };
                let handle = iogrid_transport::spawn_live_dispatch(connect_cfg, hello);
                tracing::info!(
                    coordinator = %self.config.coordinator_url,
                    "live dispatch bridge spawned"
                );
                // #746: refresh the providers-svc capability record on
                // startup. Pairing only writes the CSR/display-name; the
                // capabilities (supported_types, ios_build_enabled,
                // host_macos_version) were never populated afterwards, so a
                // Mac that gains iOS-build capability after first pairing
                // stayed stale in the admin/provider dashboard. Fire-and-
                // forget on a detached task so a cold edge never blocks
                // boot; best-effort, retried next startup.
                if !self.config.provider_id.trim().is_empty() {
                    let mut report = capability_report::CapabilityReport {
                        coordinator_base_url: self.config.coordinator_url.clone(),
                        provider_id: self.config.provider_id.clone(),
                        supported_types: eligible_workload_types(shares, &self.builds),
                        host_macos_version: host_macos_major(),
                        host: host::HostFacts::read(),
                        programs: None,
                    };
                    let http = coordinator_http(&self.config);
                    let config = self.config.clone();
                    tokio::spawn(async move {
                        report.programs = run_programs::report(&config).await;
                        if let Err(e) = capability_report::report_capabilities(&report, &http).await
                        {
                            tracing::warn!(
                                error = %e,
                                "providers-svc capability refresh failed (#746); \
                                 dispatch is unaffected, retried next startup"
                            );
                        }
                    });
                }
                // #705: poll-based iOS-build dispatch. The dispatch stream's
                // server→client Assignment push is dropped by the edge for a
                // REMOTE daemon; the poller fetches assignments over a plain
                // GET (which traverses the edge, like the VPN binder) and
                // runs them. Only spawned on a host that can actually build
                // iOS (advertises the type); this branch has a provider id.
                let runner = self.ios.take().map(Arc::new);
                // The owner's own devices, customers' programs and help with signing in share the one line of this computer.
                #[cfg(not(target_os = "macos"))]
                let help = None;
                let (line, keeps) = the_line::of_this_computer(
                    &self.config,
                    guard.clone(),
                    self.scheduler.clone(),
                    help,
                );
                tasks.spawn(async move {
                    keeps.await;
                    Ok(())
                });
                let (keeps, view) = (sharing.clone(), self.bridge.view.clone());
                tasks.spawn(async move {
                    keeps.keep(move |words| view.lock().sharing = words).await;
                    Ok(())
                });
                let lists = bad_hosts::keep(self.config.clone(), self.filter.clone());
                tasks.spawn(async move {
                    lists.await;
                    Ok(())
                });
                let direct = the_line::direct_way(
                    self.config.clone(),
                    guard.clone(),
                    self.filter.clone(),
                    sharing.clone(),
                );
                tasks.spawn(async move {
                    direct.await;
                    Ok(())
                });
                #[cfg(target_os = "macos")]
                if run_programs::is_on(&self.config) {
                    let view = self.bridge.view.clone();
                    let machines = run_ai::Machines {
                        runner: runner.clone(),
                        why_none: self.no_machines.clone(),
                        disk: Default::default(),
                    };
                    others_run_here = machines.are_here(&self.config);
                    self.programs = Some(run_ai::spawn(
                        &self.config,
                        coordinator_http(&self.config),
                        machines,
                        self.scheduler.clone(),
                        self.renewal.clone(),
                        line.clone(),
                        move |words| view.lock().programs = words,
                    ));
                } else {
                    let state_dir = self.config.state_dir.clone();
                    tokio::task::spawn_blocking(move || run_ai::away(&state_dir));
                }
                if let Some(runner) = runner.filter(|r| !r.workload_types().is_empty()) {
                    let (tx, rx) = tokio::sync::watch::channel(false);
                    let (view, renewal) = (self.bridge.view.clone(), self.renewal.clone());
                    renewal.set_work(Work::Builds, 0, false);
                    let task = iogrid_workload_ios::build_poller::spawn_build_poller(
                        iogrid_workload_ios::build_poller::BuildPollerConfig {
                            provider_id: self.config.provider_id.clone(),
                            coordinator_base_url: self.config.coordinator_url.clone(),
                        },
                        coordinator_http(&self.config),
                        runner,
                        move |now| {
                            view.lock().ios_builds = now.state;
                            renewal.set_here(Work::Builds, now.here);
                            renewal.set_work(Work::Builds, now.customers, now.at_rest);
                        },
                        rx,
                    );
                    self.build_poller = Some((tx, task));
                    tracing::info!(
                        provider_id = %self.config.provider_id,
                        "iOS-build poller spawned (#705 poll-based dispatch)"
                    );
                }
                #[cfg(target_os = "linux")]
                if run_programs::is_on(&self.config) {
                    let view = self.bridge.view.clone();
                    self.programs = Some(run_programs::spawn(
                        &self.config,
                        coordinator_http(&self.config),
                        self.scheduler.clone(),
                        self.renewal.clone(),
                        line.clone(),
                        move |words| view.lock().programs = words,
                    ));
                }
                // Keep `cancel_tx` alive on the supervisor stack for the
                // lifetime of the daemon. Dropping the watch sender closes
                // the channel; the bridge's `run_with_reconnect` then sees
                // `cancel.changed().await` return Err on every poll and
                // races the connect-future to cancellation, producing the
                // sub-millisecond spin-loop diagnosed via #482. Mirrors
                // the heartbeat side at L508 which already pins its sender.
                let iogrid_transport::LiveDispatchHandle {
                    daemon_side,
                    cancel_tx,
                    task: _,
                } = handle;
                self.dispatch_cancel = Some(cancel_tx);
                daemon_side
            }
            None => {
                let (daemon_side, _coord_side) = iogrid_transport::dispatch_loopback();
                tracing::info!(
                    "dispatch loopback active (no paired identity / placeholder coordinator URL)"
                );
                daemon_side
            }
        };
        // The owner has said yes in his browser, and what a virtual machine needs belongs to
        // root.
        if host_macos_major() > 0 {
            let choice = self.config.ios_runner;
            let settings = self.config.ios_settings();
            let builds = wants_builds(&self.config).then(|| self.bridge.view.clone());
            let programs = self.no_machines.clone();
            let tell = move |words: String| {
                if let Some(view) = &builds {
                    view.lock().ios_builds.clone_from(&words);
                }
                *programs.lock() = words;
            };
            let renewal = self.renewal.clone();
            tasks.spawn(async move {
                get_tools(choice, &settings, no_runner.then_some(&tell), &renewal).await;
                Ok(())
            });
        }
        // The poller clears up after interrupted builds before it asks for new
        // ones. A Mac that builds no more has to do it too.
        if self.build_poller.is_none() && host_macos_major() > 0 {
            let settings = self.config.ios_settings();
            tokio::spawn(async move { iogrid_workload_ios::sweep(&settings).await });
        }
        if host_macos_major() > 0 {
            let connector = self.connector.clone();
            let settings = self.config.ios_settings();
            let gives_back = self.config.give_space_back;
            tokio::spawn(async move {
                // Those that run here are cleaned up after by whoever runs them. The tools go last.
                if !others_run_here {
                    if let Err(why) = iogrid_workload_ios::forget_programs(&settings).await {
                        tracing::error!(why, "something of customers' programs is still here");
                        return;
                    }
                }
                if gives_back {
                    connector.give_space_back().await;
                }
            });
        }
        let router = Arc::new(WorkloadRouter::new(
            daemon_side.tx.clone(),
            self.scheduler.clone(),
        ));
        // TunnelManager: routes TunnelOpen/Data/Close from coordinator
        // to per-attempt TCP pumps; needed for BANDWIDTH workload bytes
        // to flow end-to-end. Without it, the workloads-svc forwarder
        // sends TunnelOpen down the bidi stream and the daemon silently
        // drops it — the proxy-gateway side then waits forever for
        // upstream bytes. See iogrid/iogrid#482.
        let tunnel_manager = Arc::new(tunnel::TunnelManager::new(
            daemon_side.tx.clone(),
            4, // matches DaemonHello.max_concurrent advertised above
            self.filter.clone(),
            guard.clone(),
        ));
        tasks.spawn(route_frames(
            daemon_side.rx,
            router,
            tunnel_manager.clone(),
            guard.clone(),
        ));

        if let Some(why) = why_not_live(&self.config) {
            if !self.config.provider_id.trim().is_empty() {
                tracing::warn!(
                    why,
                    "this computer is paired, but this program tells our service nothing: no work and no new version comes"
                );
            }
        } else {
            let (program, view) = (self.program.clone(), self.bridge.view.clone());
            let http = coordinator_http(&self.config);
            let (base, id) = (
                self.config.coordinator_url.clone(),
                self.config.provider_id.clone(),
            );
            tasks.spawn(async move {
                let traffic = || tunnel_manager.open_now();
                let tell = |words| view.lock().update = words;
                program.keep_current(&http, &base, &id, traffic, tell).await;
                Ok(())
            });
        }

        // The scheduler looks at its sensors only when somebody asks it to.
        let scheduler_for_watch = self.scheduler.clone();
        tasks.spawn(async move {
            let mut last_active = matches!(
                scheduler_for_watch.refresh(),
                iogrid_scheduler::State::Active
            );
            let mut ticker = tokio::time::interval(Duration::from_secs(1));
            loop {
                ticker.tick().await;
                let now_active = matches!(
                    scheduler_for_watch.refresh(),
                    iogrid_scheduler::State::Active
                );
                if last_active && !now_active {
                    tracing::info!("scheduler flipped to paused");
                }
                last_active = now_active;
            }
        });

        // Block on Ctrl+C / SIGTERM / status-bar Quit. We don't kill
        // VPN-542 (#542): spin up the VPN modules — boringtun WG
        // server + register + health + ICE + peer-binder — if the
        // operator passed --vpn-svc (or set [vpn] vpn_svc_url in
        // config.toml). Disabled by default so pure-SOCKS5 deployments
        // are unaffected.
        let vpn_handles = vpn_wiring::spawn_vpn_modules(&self.config, guard).await;

        // in-flight workloads — the JoinSet drains on drop and tasks
        // see the cancellation token.
        wait_for_shutdown(self.shutdown.clone()).await;
        tracing::info!("iogridd shutdown requested");
        // Their devices hear at once that this computer is gone, and guests are out.
        self.guard.let_own_devices(false);
        sharing.end();
        for (cancel, _) in self.build_poller.iter().chain(&self.programs) {
            let _ = cancel.send(true);
        }
        // Signal the VPN modules to exit; the BoringTun pump and all
        // 3 reporter loops watch this `watch::Sender<bool>`.
        if let Some(handles) = vpn_handles {
            handles.stop().await;
            // We don't await `handles.task_handles` — each task has a
            // bounded shutdown path (offline POST budget = 3 s on the
            // health loop, instant on the others); the JoinSet drain
            // below catches any straggler the tokio runtime tracks.
        }
        // Its running builds delete their VMs; it has its own time limit.
        for (_, task) in self
            .build_poller
            .take()
            .into_iter()
            .chain(self.programs.take())
        {
            let _ = task.await;
        }
        tasks.shutdown().await;
        Ok(())
    }
}

/// Decide whether the supervisor should attempt a real coordinator dispatch
/// stream this boot. Returns `Some(ConnectConfig)` when *every* prerequisite
/// is satisfied:
///
///  * `coordinator_url` is an `https://` URL (rules out the unpaired-default
///    placeholder check by the caller — see also [`DaemonConfig::default`]).
///  * `provider_id` is non-empty (i.e. pairing completed).
///  * `cert.pem` AND `key.pem` exist under `state_dir`.
///
/// All three guards must hold; otherwise the supervisor falls back to the
/// in-process loopback so first-boot/unpaired daemons (and unit tests that
/// don't write an identity bundle) stay self-contained.
///
/// Environment override: setting `IOGRID_FORCE_LOOPBACK=1` keeps the
/// loopback path regardless of identity / URL — useful for the
/// integration tests that drive the dispatch oneself via
/// [`iogrid_transport::dispatch_loopback`].
pub fn live_transport_config(cfg: &DaemonConfig) -> Option<TransportConfig> {
    if why_not_live(cfg).is_some() {
        return None;
    }
    Some(TransportConfig {
        coordinator_url: cfg.coordinator_url.clone(),
        cert_pem: cfg.state_dir.join("cert.pem"),
        key_pem: cfg.state_dir.join("key.pem"),
        ca_pem: test_ca(),
        max_backoff: Duration::from_secs(60),
        initial_backoff: Duration::from_secs(1),
        // `Supervisor::run` populates both of these after this builder
        // returns — see the live-dispatch branch above. They stay None
        // here so tests and other callers that take this struct on the
        // first-boot path see the same shape as PR #251.
        resolved_addr: None,
        connect_semaphore: None,
        provider_token: provider_token(cfg),
    })
}

/// What [`live_transport_config`] misses, for the log. `None`: nothing.
fn why_not_live(cfg: &DaemonConfig) -> Option<&'static str> {
    let is_there = |name: &str| cfg.state_dir.join(name).exists();
    if std::env::var_os("IOGRID_FORCE_LOOPBACK").is_some() {
        Some("IOGRID_FORCE_LOOPBACK is set")
    } else if cfg.provider_id.trim().is_empty() {
        Some("it is not paired")
    } else if !cfg.coordinator_url.starts_with("https://") {
        Some("the address of our service does not begin with https://")
    } else if !is_there("cert.pem") || !is_there("key.pem") {
        Some("its cert.pem or key.pem is not there")
    } else {
        None
    }
}

/// The certificate authority of a test, whose services have no public name.
fn test_ca() -> Option<PathBuf> {
    let file = std::env::var_os("IOGRID_TEST_CA")?;
    cfg!(any(feature = "stand-in-mac", feature = "update-kit")).then(|| file.into())
}

/// The credential of this host, or `None` (with an error in the log) when it
/// has not been paired: the coordinator then refuses everything it sends.
fn provider_token(cfg: &DaemonConfig) -> Option<String> {
    match iogrid_transport::identity::provider_token(&cfg.state_dir, &cfg.provider_id) {
        Ok(token) => Some(token),
        Err(e) => {
            tracing::error!(
                error = %e,
                provider_id = %cfg.provider_id,
                "no provider credential, the coordinator will refuse this host; \
                 get a command for it at https://iogrid.org/onboard"
            );
            None
        }
    }
}

/// The header with the credential of this host.
pub(crate) fn authorization(cfg: &DaemonConfig) -> Option<reqwest::header::HeaderValue> {
    let token = provider_token(cfg)?;
    let mut value = reqwest::header::HeaderValue::from_str(&format!("Bearer {token}")).ok()?;
    value.set_sensitive(true);
    Some(value)
}

/// HTTP client for the coordinator. It sends the provider credential with
/// every request, so it must not be used for any other server.
pub(crate) fn coordinator_http(cfg: &DaemonConfig) -> reqwest::Client {
    use reqwest::header::{HeaderMap, AUTHORIZATION};
    let mut headers = HeaderMap::new();
    if let Some(value) = authorization(cfg) {
        headers.insert(AUTHORIZATION, value);
    }
    let mut client = reqwest::Client::builder()
        .user_agent(format!("iogridd/{}", env!("CARGO_PKG_VERSION")))
        .default_headers(headers);
    if let Some(pem) = test_ca().and_then(|file| std::fs::read(file).ok()) {
        if let Ok(ca) = reqwest::Certificate::from_pem(&pem) {
            client = client.add_root_certificate(ca);
        }
    }
    #[cfg(windows)]
    if let Some(proxy) = iogrid_routing::beside_vpn::proxy() {
        client = client.proxy(proxy);
    }
    client.build().unwrap_or_else(|_| reqwest::Client::new())
}

/// What iOS builds get here. They begin only while `guard` knows the address of this home,
/// unless the owner has said that he does not need that.
fn settings_for_builds(
    config: &DaemonConfig,
    guard: &Arc<iogrid_routing::EgressGuard>,
) -> iogrid_workload_ios::Settings {
    let guard = guard.clone();
    let settings = config.ios_settings();
    let needed = !config.ios_without_home_address;
    settings.seen_from_outside(move || guard.own_addresses(), needed)
}

/// The workload types on offer: all this machine `runs`, but the proxy only while the
/// egress guard lets customers out (`serves`).
fn types_on_offer(runs: &[String], serves: bool) -> Vec<String> {
    let mut types = runs.to_vec();
    types.retain(|t| serves || t != "BANDWIDTH");
    types
}

/// The owner can switch it off while the program runs, on the website or with `iogridd
/// configure`: both write it into the settings. Comes back when customers are off his
/// connection. Also when the settings cannot be read, if that is no moment in which
/// somebody writes them.
async fn unshare_when_he_says(state_dir: &Path, guard: &iogrid_routing::EgressGuard) {
    let mut unreadable = 0;
    while unreadable < 3 {
        tokio::time::sleep(Duration::from_secs(1)).await;
        match DaemonConfig::read(state_dir) {
            Ok(config) if config.share_connection => unreadable = 0,
            Ok(_) => break,
            Err(_) => unreadable += 1,
        }
    }
    guard.share(false);
    tracing::info!("this connection is no longer shared: no customer uses it from now on");
}

/// Keep `offer` in step with what is known about `home`, whether it is `shared`, and whether
/// this machine is `held` free for a new version.
async fn keep_offer_current(
    runs: Vec<String>,
    mut home: tokio::sync::watch::Receiver<Option<std::net::Ipv4Addr>>,
    mut shared: tokio::sync::watch::Receiver<bool>,
    mut held: tokio::sync::watch::Receiver<renewal::Hold>,
    offer: tokio::sync::watch::Sender<Vec<String>>,
) -> anyhow::Result<()> {
    loop {
        let known = home.borrow_and_update().is_some();
        let free = *held.borrow_and_update() == renewal::Hold::No;
        let types = types_on_offer(&runs, known && *shared.borrow_and_update() && free);
        offer.send_if_modified(|now| {
            let changed = *now != types;
            *now = types;
            changed
        });
        let changed = tokio::select! {
            changed = home.changed() => changed,
            changed = shared.changed() => changed,
            changed = held.changed() => changed,
        };
        if changed.is_err() {
            return Ok(());
        }
    }
}

/// Hand every frame of the coordinator to the one it is for.
async fn route_frames(
    mut frames: tokio::sync::mpsc::Receiver<DispatchFrame>,
    router: Arc<WorkloadRouter>,
    tunnels: Arc<tunnel::TunnelManager>,
    guard: Arc<iogrid_routing::EgressGuard>,
) -> anyhow::Result<()> {
    while let Some(frame) = frames.recv().await {
        guard.heard();
        match frame {
            DispatchFrame::TunnelOpen {
                attempt_id,
                target_host_port,
            } => {
                // The id of the workload is not known here: billing-svc matches the bytes on
                // the attempt.
                tunnels
                    .open(String::new(), attempt_id, target_host_port)
                    .await;
            }
            DispatchFrame::TunnelData {
                attempt_id,
                payload,
            } => {
                tunnels.data(&attempt_id, payload).await;
            }
            DispatchFrame::TunnelClose { attempt_id, error } => {
                tunnels.close(&attempt_id, error).await;
            }
            DispatchFrame::CoordinatorHello { .. } => {
                // A new stream: the line may have reconnected, with another
                // address.
                guard.ask_again();
            }
            other => router.handle(other).await,
        }
    }
    Ok(())
}

/// Park until any of the recognised shutdown triggers fires:
///   * SIGTERM / SIGINT (Unix, including macOS)
///   * Ctrl+C (Windows)
///   * [`Supervisor::shutdown_handle`] — fired by the Windows service
///     control handler and by `quit` on the control socket of macOS.
async fn wait_for_shutdown(shutdown: Arc<tokio::sync::Notify>) {
    let notified = shutdown.notified();
    tokio::pin!(notified);

    #[cfg(unix)]
    {
        use tokio::signal::unix::{signal, SignalKind};
        let mut term = signal(SignalKind::terminate()).expect("install SIGTERM handler");
        let mut intr = signal(SignalKind::interrupt()).expect("install SIGINT handler");
        tokio::select! {
            _ = term.recv() => {}
            _ = intr.recv() => {}
            _ = notified => {}
        }
    }
    #[cfg(not(unix))]
    {
        tokio::select! {
            _ = tokio::signal::ctrl_c() => {}
            _ = notified => {}
        }
    }
}

/// Why this machine takes no builds now, if its owner or the service has paused it.
///
/// The other rules of the scheduler (only while nobody uses the machine, the limits
/// for processors, memory and traffic) are about proxy traffic: a build takes more
/// than those limits by itself and can last an hour, so it would stop itself.
fn why_paused(scheduler: &SchedulerHandle) -> Option<String> {
    use iogrid_scheduler::{PauseReason, State};
    match scheduler.current() {
        State::Paused(PauseReason::ManuallyPaused) => Some("you have paused this machine".into()),
        State::Paused(PauseReason::OperationsPause) => {
            Some("iogrid has paused this machine".into())
        }
        _ => None,
    }
}

/// Whether the owner has said yes to builds or phones of a kind.
fn wants_builds(config: &DaemonConfig) -> bool {
    config.ios_runner != iogrid_workload_ios::RunnerChoice::Off || config.android_builds
}

/// Let root get what the owner's choice needs. `waits`: without it there is no runner, so the
/// program starts again when it is here, and until then the owner reads how it is.
async fn get_tools(
    choice: iogrid_workload_ios::RunnerChoice,
    settings: &iogrid_workload_ios::Settings,
    waits: Option<&(dyn Fn(String) + Send + Sync)>,
    renewal: &renewal::Renewal,
) {
    let tell = |words: String| {
        if let Some(waits) = waits {
            waits(words);
        }
    };
    let mut pause = Duration::from_secs(60);
    while let Some(order) = settings.missing(choice).await {
        tracing::info!(?order, "getting the tools for virtual machines");
        tell("none yet: this Mac gets the tools for virtual machines".into());
        let Err(why) = settings.get_tools(order).await else {
            if waits.is_some() {
                renewal.ask();
            }
            return;
        };
        tracing::warn!(why, "no tools for virtual machines");
        let minutes = pause.as_secs() / 60;
        tell(format!("none: {why}; it tries again in {minutes} minutes"));
        tokio::time::sleep(pause).await;
        pause = (2 * pause).min(Duration::from_secs(3600));
    }
}

/// What gets into the log: `RUST_LOG`, or `info`. The library of the line writes down at `trace` all that goes over
/// it, with the key of the next line and the place of [help with signing in](iogrid_sign_in_help), so it says
/// nothing below `info`, whatever `RUST_LOG` wants.
pub fn log_filter() -> tracing_subscriber::EnvFilter {
    let filter = tracing_subscriber::EnvFilter::try_from_default_env()
        .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info"));
    let never =
        ["tungstenite=info", "tokio_tungstenite=info"].map(|d| d.parse().expect("a directive"));
    never
        .into_iter()
        .fold(filter, tracing_subscriber::EnvFilter::add_directive)
}

/// Initialise structured logging, see [`log_filter`]. `to_stderr` is for a
/// command whose standard output is saved to a file: no line of the log may be in it.
pub fn init_tracing(to_stderr: bool) {
    let log = tracing_subscriber::fmt()
        .with_env_filter(log_filter())
        .json();
    let _ = if to_stderr {
        log.with_writer(std::io::stderr).try_init()
    } else {
        log.try_init()
    };
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The owner reads it before he says yes to programs of others and to our models.
    #[test]
    fn as_much_of_the_disk_stays_free_as_his_page_says() {
        let page = include_str!("../../ui-bridge/src/services/services.html");
        let page = page.split_whitespace().collect::<Vec<_>>().join(" ");
        let free = DaemonConfig::default().ios_min_free_gb;
        for says in [
            format!(" {free} GB of the disk stay free."),
            format!("only if <span id=\"models-free\">{free}</span> GB stay free after that"),
        ] {
            assert!(page.contains(&says), "{says}");
        }
    }

    #[test]
    fn config_defaults_are_sane() {
        let c = DaemonConfig::default();
        assert!(c.bandwidth_cap_gb > 0);
        assert!(c.cpu_cap_pct <= 100);
        assert!(c.memory_cap_pct <= 100);
        assert!(c.ui_listen.ip().is_loopback());
        assert!(c.socks_listen.ip().is_loopback());
        assert!(c.coordinator_url.starts_with("https://"));
    }

    #[test]
    fn supervisor_starts_in_starting_state() {
        let sup = Supervisor::new(DaemonConfig::default());
        assert_eq!(sup.state(), SupervisorState::Starting);
    }

    // An update or a restart of the machine must not end it.
    #[test]
    fn a_pause_outlives_the_program() {
        let dir = tempfile::tempdir().unwrap();
        let start = || Supervisor::new(DaemonConfig::load_or_init(dir.path()).unwrap());
        start().scheduler().set_manual_pause(true);
        let again = start();
        assert!(why_paused(again.scheduler())
            .unwrap()
            .contains("you have paused"));
        again.scheduler().set_manual_pause(false);
        assert_eq!(why_paused(start().scheduler()), None);
    }

    // The sign beside the clock runs in the account of the person, and the program often in one of its own.
    #[cfg(target_os = "linux")]
    #[tokio::test]
    async fn everybody_on_this_computer_may_read_what_it_does() {
        let dir = tempfile::tempdir().unwrap();
        let bridge = BridgeState {
            does: Some(does::whenever_asked(dir.path())),
            ..BridgeState::default()
        };
        bridge.set_bearer_token(Some("only for the owner".into()));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}/does", listener.local_addr().unwrap());
        tokio::spawn(iogrid_ui_bridge::serve(listener, bridge));
        let http = reqwest::Client::builder().no_proxy().build().unwrap();
        let ask = || async {
            let answer = http.get(&url).send().await.unwrap();
            answer.json::<serde_json::Value>().await.unwrap()
        };
        let nothing = ask().await;
        assert!(nothing
            .as_object()
            .unwrap()
            .values()
            .all(|it| *it == serde_json::json!(false)));
        // It looks each time.
        std::fs::write(dir.path().join("share-internet-yes"), "router").unwrap();
        assert_eq!(ask().await["share_internet"], true);
        // A page of the internet that has given its name this address reads nothing.
        let other = http.get(&url).header("host", "example.com:7777");
        assert_eq!(other.send().await.unwrap().status(), 404);
    }

    // The service of a Mac is asked through its socket, which knows who asks.
    #[tokio::test]
    async fn the_local_port_of_a_service_is_closed() {
        use iogrid_transport::identity::IdentityBundle;
        let dir = tempfile::tempdir().unwrap();
        let mut service = Supervisor::new(DaemonConfig::load_or_init(dir.path()).unwrap());
        assert_eq!(service.bridge.bearer_snapshot(), None);
        service.close_the_local_port().unwrap();
        let bearer = IdentityBundle::load_bearer(dir.path()).unwrap().unwrap();
        assert_eq!(service.bridge.bearer_snapshot(), Some(bearer.clone()));

        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        tokio::spawn(iogrid_ui_bridge::serve(listener, service.bridge.clone()));
        let pause = serde_json::json!({ "manual_pause": true });
        let http = reqwest::Client::builder().no_proxy().build().unwrap();
        let ask = |path: &str, body: &serde_json::Value| {
            http.post(format!("{url}{path}")).json(body).send()
        };
        let pair = serde_json::json!({ "pairing_token": "x" });
        assert_eq!(ask("/pair", &pair).await.unwrap().status(), 503);
        assert_eq!(ask("/config", &pause).await.unwrap().status(), 401);
        assert_eq!(why_paused(service.scheduler()), None);
        let mine = http.post(format!("{url}/config")).bearer_auth(bearer);
        assert!(mine
            .json(&pause)
            .send()
            .await
            .unwrap()
            .status()
            .is_success());
        assert!(why_paused(service.scheduler()).is_some());
    }

    #[test]
    fn a_pause_is_for_builds_too() {
        let scheduler = SchedulerHandle::new(DaemonConfig::default().scheduler());
        scheduler.set_sensors(iogrid_scheduler::SensorSnapshot {
            cpu_used_pct: 100,
            idle_secs: 0,
            ..Default::default()
        });
        assert_eq!(why_paused(&scheduler), None);
        scheduler.set_manual_pause(true);
        assert!(why_paused(&scheduler).unwrap().contains("you have paused"));
        scheduler.set_operations_pause(true, true);
        assert!(why_paused(&scheduler)
            .unwrap()
            .contains("iogrid has paused"));
        scheduler.set_manual_pause(false);
        scheduler.set_operations_pause(false, false);
        assert_eq!(why_paused(&scheduler), None);
    }

    // Who had `auto` in his settings was never asked.
    #[test]
    fn nobody_builds_without_having_said_yes() {
        let dir = tempfile::tempdir().unwrap();
        let mut cfg = DaemonConfig::load_or_init(dir.path()).unwrap();
        assert_eq!(cfg.ios_runner, iogrid_workload_ios::RunnerChoice::Off);
        assert!(!cfg.android_builds);
        cfg.ios_runner = iogrid_workload_ios::RunnerChoice::Tart;
        cfg.save().unwrap();
        let path = dir.path().join("config.toml");
        let body = std::fs::read_to_string(&path).unwrap();
        assert!(body.contains("ios_runner = \"tart\""));
        // A yes to the one is none to the other.
        assert!(body.contains("android_builds = false"));
        std::fs::write(&path, body.replace("\"tart\"", "\"auto\"")).unwrap();
        let cfg = DaemonConfig::load_or_init(dir.path()).unwrap();
        assert_eq!(cfg.ios_runner, iogrid_workload_ios::RunnerChoice::Off);
    }

    #[test]
    fn eligible_types_are_what_the_owner_has_switched_on() {
        let none: [&str; 0] = [];
        assert_eq!(eligible_workload_types(false, &[]), none);
        assert_eq!(eligible_workload_types(true, &[]), ["BANDWIDTH"]);
        let builds = ["IOS_BUILD", "ANDROID_BUILD"];
        assert_eq!(eligible_workload_types(false, &builds), builds);
        assert_eq!(
            eligible_workload_types(true, &builds),
            ["BANDWIDTH", "IOS_BUILD", "ANDROID_BUILD"]
        );
    }

    #[tokio::test]
    async fn customers_use_the_connection_only_while_its_owner_shares_it() {
        let dir = tempfile::tempdir().unwrap();
        let shares = |config: DaemonConfig| *Supervisor::new(config).guard.shared().borrow();
        let mut config = DaemonConfig::load_or_init(dir.path()).unwrap();
        assert!(!config.share_connection && !shares(config.clone()));
        config.share_connection = true;
        config.save().unwrap();
        let on = DaemonConfig::load_or_init(dir.path()).unwrap();
        assert!(shares(on.clone()));
        // The settings of an earlier release do not have the line.
        let path = dir.path().join("config.toml");
        let body = std::fs::read_to_string(&path).unwrap();
        std::fs::write(&path, body.replace("share_connection = true\n", "")).unwrap();
        let older = DaemonConfig::load_or_init(dir.path()).unwrap();
        assert!(older.web_url == on.web_url && !shares(older));
    }

    #[tokio::test(start_paused = true)]
    async fn the_owner_stops_sharing_while_the_program_runs() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("config.toml");
        let set = |yes| {
            let config = DaemonConfig {
                share_connection: yes,
                state_dir: dir.path().to_path_buf(),
                ..DaemonConfig::default()
            };
            config.save().unwrap();
        };
        let guard = iogrid_routing::EgressGuard::new("http://127.0.0.1:1", None);
        let ends_in = |seconds| {
            let end = unshare_when_he_says(dir.path(), &guard);
            tokio::time::timeout(Duration::from_secs(seconds), end)
        };
        set(true);
        guard.share(true);
        assert!(ends_in(60).await.is_err() && *guard.shared().borrow());
        set(false);
        ends_in(2).await.unwrap();
        assert!(!*guard.shared().borrow());
        // One look at a file that is just being written says nothing.
        guard.share(true);
        std::fs::write(&path, "").unwrap();
        assert!(ends_in(2).await.is_err() && *guard.shared().borrow());
        ends_in(4).await.unwrap();
        assert!(!*guard.shared().borrow());
    }

    #[test]
    fn a_moved_state_folder_is_used_where_it_lies() {
        let old = tempfile::tempdir().unwrap();
        let new = tempfile::tempdir().unwrap();
        DaemonConfig::load_or_init(old.path()).unwrap();
        std::fs::copy(
            old.path().join("config.toml"),
            new.path().join("config.toml"),
        )
        .unwrap();
        let cfg = DaemonConfig::load_or_init(new.path()).unwrap();
        assert_eq!(cfg.state_dir, new.path());
    }

    #[test]
    fn a_config_from_before_the_new_settings_still_loads() {
        let dir = tempfile::tempdir().unwrap();
        let mut cfg = DaemonConfig::load_or_init(dir.path()).unwrap();
        cfg.ios_runner = iogrid_workload_ios::RunnerChoice::Native;
        cfg.keep_awake = true;
        cfg.android_builds = true;
        cfg.share_connection = true;
        cfg.ios_max_builds = 2;
        cfg.demo_direct = false;
        cfg.save().unwrap();
        let path = dir.path().join("config.toml");
        let body = std::fs::read_to_string(&path).unwrap();
        assert!(body.contains("ios_runner = \"native\"") && body.contains("keep_awake = true"));
        assert!(!DaemonConfig::demo_direct_now(dir.path()));
        let old: String = body
            .lines()
            .filter(|l| {
                let new = ["ios_", "android_", "keep_awake", "share_", "demo_"];
                !new.iter().any(|begin| l.starts_with(begin))
            })
            .map(|l| format!("{l}\n"))
            .collect();
        // This table went with 0.1.7.
        let updater =
            "[updater]\nchannel = \"stable\"\ndisabled = true\npoll_interval_secs = 21600\n";
        std::fs::write(&path, old + updater).unwrap();
        let cfg = DaemonConfig::load_or_init(dir.path()).unwrap();
        assert_eq!(cfg.ios_runner, iogrid_workload_ios::RunnerChoice::Off);
        assert_eq!((cfg.ios_max_builds, cfg.ios_keep_images), (1, 2));
        assert!(!cfg.keep_awake && !cfg.android_builds && !cfg.share_connection);
        assert!(cfg.demo_direct && DaemonConfig::demo_direct_now(dir.path()));
        std::fs::write(&path, "demo_direct = \"what").unwrap();
        assert!(!DaemonConfig::demo_direct_now(dir.path()));
    }

    #[tokio::test]
    async fn the_proxy_is_on_offer_only_while_the_home_serves() {
        let (home, known) = tokio::sync::watch::channel(None);
        let (share, shared) = tokio::sync::watch::channel(true);
        let renewal = renewal::Renewal::new(Arc::default());
        let runs = eligible_workload_types(true, &["IOS_BUILD"]);
        let (offer, mut offered) = tokio::sync::watch::channel(runs.clone());
        let held = renewal.held();
        let task = tokio::spawn(keep_offer_current(runs.clone(), known, shared, held, offer));
        let proxy = |types: &Vec<String>| types.iter().any(|t| t == "BANDWIDTH");
        let wait = Duration::from_secs(5);
        for address in [None, Some([93, 184, 215, 14]), None] {
            home.send_replace(address.map(std::net::Ipv4Addr::from));
            let told = offered.wait_for(|types| proxy(types) == address.is_some());
            let told = tokio::time::timeout(wait, told).await;
            let told = told.expect("told").unwrap().clone();
            // Whatever else this machine can run stays on offer.
            let rest = if address.is_some() { &runs } else { &runs[1..] };
            assert_eq!(told, rest);
        }
        // Another address is no other offer.
        home.send_replace(Some([93, 184, 215, 14].into()));
        offered.wait_for(proxy).await.unwrap();
        for yes in [false, true] {
            share.send_replace(yes);
            offered.wait_for(|types| proxy(types) == yes).await.unwrap();
        }
        // It stays free for a new version.
        for (hold, yes) in [(renewal::Hold::New, false), (renewal::Hold::No, true)] {
            renewal.hold(hold);
            offered.wait_for(|types| proxy(types) == yes).await.unwrap();
        }
        home.send_replace(Some([80, 5, 6, 7].into()));
        drop(home);
        task.await.unwrap().unwrap();
        assert!(!offered.has_changed().unwrap_or(false));
    }

    /// Plays the coordinator's question for the home's address.
    async fn address_service() -> (String, Arc<std::sync::atomic::AtomicUsize>) {
        use std::sync::atomic::{AtomicUsize, Ordering};
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let asked = Arc::new(AtomicUsize::new(0));
        let count = asked.clone();
        tokio::spawn(async move {
            while let Ok((mut sock, _)) = listener.accept().await {
                let mut request = [0u8; 1024];
                let n = sock.read(&mut request).await.unwrap_or(0);
                if request[..n].starts_with(b"GET /api/v1/providers/address ") {
                    count.fetch_add(1, Ordering::SeqCst);
                }
                let body = r#"{"address":"93.184.215.14"}"#;
                let len = body.len();
                let answer = format!(
                    "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: {len}\r\n\r\n{body}"
                );
                let _ = sock.write_all(answer.as_bytes()).await;
            }
        });
        (url, asked)
    }

    async fn asked_at_least(asked: &std::sync::atomic::AtomicUsize, times: usize) {
        let met = async {
            while asked.load(std::sync::atomic::Ordering::SeqCst) < times {
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        };
        tokio::time::timeout(Duration::from_secs(5), met)
            .await
            .expect("asked for the address");
    }

    #[tokio::test]
    async fn a_paired_daemon_asks_for_its_address_from_the_start() {
        for (provider_id, asks) in [("00000000-0000-0000-0000-000000000001", true), ("", false)] {
            let (url, asked) = address_service().await;
            let dir = tempfile::tempdir().unwrap();
            let sup = Supervisor::new(DaemonConfig {
                provider_id: provider_id.into(),
                coordinator_url: url,
                state_dir: dir.path().to_path_buf(),
                ui_listen: "127.0.0.1:0".parse().unwrap(),
                socks_listen: "127.0.0.1:0".parse().unwrap(),
                ..DaemonConfig::default()
            });
            if asks {
                tokio::select! {
                    ended = sup.run() => panic!("the daemon ended: {ended:?}"),
                    () = asked_at_least(&asked, 1) => {}
                }
            } else {
                let _ = tokio::time::timeout(Duration::from_millis(300), sup.run()).await;
                assert_eq!(asked.load(std::sync::atomic::Ordering::SeqCst), 0);
            }
        }
    }

    #[tokio::test]
    async fn builds_know_the_home_by_the_same_guard() {
        let (url, _) = address_service().await;
        let by_hand = [192, 0, 2, 7].into();
        let guard = Arc::new(iogrid_routing::EgressGuard::new(&url, Some(by_hand)));
        let settings = settings_for_builds(&DaemonConfig::default(), &guard);
        // The address set by hand does not stand for the answer of our server.
        assert!(format!("{settings:?}").contains("has not answered"));
        assert!(format!("{settings:?}").contains("needed: true"));
        assert!(guard.refresh().await);
        let known = "Ok([93.184.215.14, 192.0.2.7])";
        let now = format!("{settings:?}");
        assert!(now.contains(known), "{now}");
        let said = DaemonConfig {
            ios_without_home_address: true,
            ..DaemonConfig::default()
        };
        assert!(format!("{:?}", settings_for_builds(&said, &guard)).contains("needed: false"));
    }

    /// The line may have reconnected, with another address.
    #[tokio::test]
    async fn a_new_stream_to_the_coordinator_asks_for_the_address_again() {
        let (url, asked) = address_service().await;
        let guard = Arc::new(iogrid_routing::EgressGuard::new(&url, None));
        let asking = guard.clone();
        let keep = tokio::spawn(async move { asking.keep_current().await });
        asked_at_least(&asked, 1).await;
        guard.known().wait_for(Option::is_some).await.unwrap();

        let (frames, rx) = tokio::sync::mpsc::channel(8);
        let (out, _out_rx) = tokio::sync::mpsc::channel(8);
        let sup = Supervisor::new(DaemonConfig::default());
        let filter = sup.filter.clone();
        let router = WorkloadRouter::new(out.clone(), sup.scheduler.clone());
        let tunnels = tunnel::TunnelManager::new(out, 4, filter, guard.clone());
        let route = route_frames(rx, Arc::new(router), Arc::new(tunnels), guard.clone());
        let route = tokio::spawn(route);
        assert!(!guard.hears());
        let hello = DispatchFrame::CoordinatorHello {
            provider_id: "p".into(),
            accepted_at: "now".into(),
        };
        frames.send(hello).await.unwrap();
        // Well before the next regular question.
        asked_at_least(&asked, 2).await;
        assert!(guard.hears());
        keep.abort();
        route.abort();
    }

    /// Held by every test that loads a configuration, because one of them sets
    /// IOGRID_SCHEDULER_PROFILE for the whole process.
    static PROFILE_ENV: parking_lot::Mutex<()> = parking_lot::Mutex::new(());

    #[test]
    fn config_round_trips_through_toml() {
        let _turn = PROFILE_ENV.lock();
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path();
        let cfg1 = DaemonConfig::load_or_init(p).unwrap();
        assert!(p.join("config.toml").exists());
        let cfg2 = DaemonConfig::load_or_init(p).unwrap();
        assert_eq!(cfg1.bandwidth_cap_gb, cfg2.bandwidth_cap_gb);
        assert_eq!(cfg1.state_dir, p);
    }

    #[test]
    fn saved_retired_address_becomes_the_default() {
        let _turn = PROFILE_ENV.lock();
        let default = iogrid_transport::DEFAULT_COORDINATOR_URL;
        let custom = "https://custom.example.com:443";
        let other_port = "https://coordinator.iogrid.org:8443";
        for (saved, want) in [
            (RETIRED_COORDINATOR_URL, default),
            ("https://coordinator.iogrid.org:443/", default),
            (custom, custom),
            (other_port, other_port),
        ] {
            let dir = tempfile::tempdir().unwrap();
            let installed = DaemonConfig {
                provider_id: "00000000-0000-0000-0000-000000000001".into(),
                coordinator_url: saved.into(),
                state_dir: dir.path().to_path_buf(),
                bandwidth_cap_gb: 77,
                ..DaemonConfig::default()
            };
            installed.save().unwrap();
            let before = std::fs::read(installed.config_path()).unwrap();

            let cfg = DaemonConfig::load_or_init(dir.path()).unwrap();
            assert_eq!(cfg.coordinator_url, want, "saved as {saved}");
            // Nothing else of the installed daemon changes, on disk neither.
            assert_eq!(cfg.provider_id, installed.provider_id);
            assert_eq!(cfg.bandwidth_cap_gb, 77);
            assert_eq!(std::fs::read(cfg.config_path()).unwrap(), before);

            cfg.save().unwrap();
            let body = std::fs::read_to_string(cfg.config_path()).unwrap();
            assert!(body.contains(want), "the next save keeps {want}");
        }
    }

    #[test]
    fn the_settings_are_replaced_and_never_written_over() {
        let dir = tempfile::tempdir().unwrap();
        let mut config = DaemonConfig {
            provider_id: "00000000-0000-0000-0000-000000000001".into(),
            state_dir: dir.path().to_path_buf(),
            ..DaemonConfig::default()
        };
        config.save().unwrap();
        let before = std::fs::read(config.config_path()).unwrap();
        // Another name for the same file: whatever is written into it, is seen here too.
        let same = dir.path().join("same");
        std::fs::hard_link(config.config_path(), &same).unwrap();

        config.android_builds = true;
        config.save().unwrap();
        assert!(
            std::fs::read(&same).unwrap() == before,
            "it was written over"
        );
        assert!(DaemonConfig::read(dir.path()).unwrap().android_builds);
        assert_eq!(std::fs::read_dir(dir.path()).unwrap().count(), 2);
    }

    #[test]
    fn provider_token_is_made_with_the_pairing_key() {
        let dir = tempfile::tempdir().unwrap();
        let cfg = DaemonConfig {
            provider_id: "00000000-0000-0000-0000-000000000001".into(),
            state_dir: dir.path().to_path_buf(),
            ..DaemonConfig::default()
        };
        assert!(provider_token(&cfg).is_none(), "not paired, no token");

        let key = rcgen::KeyPair::generate_for(&rcgen::PKCS_ECDSA_P256_SHA256).unwrap();
        std::fs::write(dir.path().join("key.pem"), key.serialize_pem()).unwrap();
        let token = provider_token(&cfg).expect("a paired host has a token");
        let signature = token
            .strip_prefix("iogridp1.00000000-0000-0000-0000-000000000001.")
            .expect("version and provider id come first");
        // Hex of an ASN.1 SEQUENCE, which is what the coordinator verifies.
        assert!(signature.starts_with("30") && signature.len() > 120);
        assert!(signature.bytes().all(|b| b.is_ascii_hexdigit()));
    }

    #[test]
    fn live_transport_off_when_unpaired() {
        let dir = tempfile::tempdir().unwrap();
        let cfg = DaemonConfig {
            provider_id: String::new(),
            coordinator_url: iogrid_transport::DEFAULT_COORDINATOR_URL.into(),
            state_dir: dir.path().to_path_buf(),
            ..DaemonConfig::default()
        };
        assert!(live_transport_config(&cfg).is_none());
    }

    #[test]
    fn live_transport_off_without_identity_bundle() {
        let dir = tempfile::tempdir().unwrap();
        let cfg = DaemonConfig {
            provider_id: "00000000-0000-0000-0000-000000000001".into(),
            coordinator_url: iogrid_transport::DEFAULT_COORDINATOR_URL.into(),
            state_dir: dir.path().to_path_buf(),
            ..DaemonConfig::default()
        };
        assert!(live_transport_config(&cfg).is_none());
    }

    #[test]
    fn live_transport_on_when_paired_and_bundle_present() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::write(
            dir.path().join("cert.pem"),
            b"-----BEGIN CERTIFICATE-----\nfake\n-----END CERTIFICATE-----\n",
        )
        .unwrap();
        std::fs::write(
            dir.path().join("key.pem"),
            b"-----BEGIN PRIVATE KEY-----\nfake\n-----END PRIVATE KEY-----\n",
        )
        .unwrap();
        let cfg = DaemonConfig {
            provider_id: "00000000-0000-0000-0000-000000000001".into(),
            coordinator_url: iogrid_transport::DEFAULT_COORDINATOR_URL.into(),
            state_dir: dir.path().to_path_buf(),
            ..DaemonConfig::default()
        };
        // The env override forces loopback irrespective of pairing.
        // SAFETY: tests run single-threaded under cargo-nextest per workspace
        // policy; this is the only test that pokes that env var.
        std::env::remove_var("IOGRID_FORCE_LOOPBACK");
        let live = live_transport_config(&cfg).expect("should choose live");
        assert_eq!(live.coordinator_url, cfg.coordinator_url);
        // It says nothing over a line that others can read, and the log says why.
        let plain = DaemonConfig {
            coordinator_url: "http://127.0.0.1:1".into(),
            ..cfg.clone()
        };
        assert!(live_transport_config(&plain).is_none());
        assert!(why_not_live(&plain).unwrap().contains("https://"));
        std::env::set_var("IOGRID_FORCE_LOOPBACK", "1");
        assert!(live_transport_config(&cfg).is_none());
        std::env::remove_var("IOGRID_FORCE_LOOPBACK");
    }

    #[test]
    fn scheduler_handle_reflects_config() {
        let cfg = DaemonConfig {
            bandwidth_cap_gb: 123,
            cpu_cap_pct: 42,
            ..Default::default()
        };
        let sup = Supervisor::new(cfg);
        let s = sup.scheduler().config();
        assert_eq!(s.bandwidth_cap_gb, 123);
        assert_eq!(s.cpu_cap_pct, 42);
    }

    // ---- iogrid#268: IOGRID_SCHEDULER_PROFILE env override ----

    #[test]
    fn apply_scheduler_profile_headless_flips_fields_and_reports_change() {
        let mut cfg = DaemonConfig::default();
        // Sanity: laptop defaults are baked in.
        assert!(cfg.idle_only);
        assert_eq!(cfg.cpu_cap_pct, 30);

        let changed = cfg.apply_scheduler_profile("headless");
        assert!(changed, "headless must flip at least one field");
        assert!(!cfg.idle_only);
        assert_eq!(cfg.cpu_cap_pct, 80);
        assert_eq!(cfg.memory_cap_pct, 80);
        assert_eq!(cfg.idle_threshold_secs, 0);
    }

    #[test]
    fn apply_scheduler_profile_headless_twice_is_idempotent() {
        let mut cfg = DaemonConfig::default();
        let first = cfg.apply_scheduler_profile("headless");
        let second = cfg.apply_scheduler_profile("headless");
        assert!(first);
        assert!(!second, "second apply must be a no-op (no field changed)");
    }

    #[test]
    fn apply_scheduler_profile_unknown_is_no_op() {
        let mut cfg = DaemonConfig::default();
        let before_cpu = cfg.cpu_cap_pct;
        let before_idle_only = cfg.idle_only;
        let changed = cfg.apply_scheduler_profile("totally-bogus");
        assert!(!changed);
        assert_eq!(cfg.cpu_cap_pct, before_cpu);
        assert_eq!(cfg.idle_only, before_idle_only);
    }

    #[test]
    fn apply_scheduler_profile_preserves_non_scheduler_fields() {
        let mut cfg = DaemonConfig {
            provider_id: "00000000-0000-0000-0000-000000000042".into(),
            coordinator_url: "https://custom.example.com:443".into(),
            ..DaemonConfig::default()
        };
        cfg.apply_scheduler_profile("headless");
        assert_eq!(cfg.provider_id, "00000000-0000-0000-0000-000000000042");
        assert_eq!(cfg.coordinator_url, "https://custom.example.com:443");
    }

    #[test]
    fn load_or_init_headless_env_persists_and_subsequent_boots_keep_it() {
        let _turn = PROFILE_ENV.lock();
        // This is the only test in the module that touches
        // IOGRID_SCHEDULER_PROFILE; the env mutation is bounded by set/remove
        // pairs.

        // --- Laptop (no env var) path: defaults stay laptop. ---
        std::env::remove_var("IOGRID_SCHEDULER_PROFILE");
        let dir_laptop = tempfile::tempdir().unwrap();
        let p_l = dir_laptop.path();
        let cfg_l = DaemonConfig::load_or_init(p_l).unwrap();
        assert!(cfg_l.idle_only);
        assert_eq!(cfg_l.cpu_cap_pct, 30);
        assert_eq!(cfg_l.memory_cap_pct, 25);
        assert_eq!(cfg_l.idle_threshold_secs, 300);

        // --- Headless env path: flips fields + persists. ---
        let dir_hl = tempfile::tempdir().unwrap();
        let p_h = dir_hl.path();
        std::env::set_var("IOGRID_SCHEDULER_PROFILE", "headless");
        let cfg_h1 = DaemonConfig::load_or_init(p_h).unwrap();
        std::env::remove_var("IOGRID_SCHEDULER_PROFILE");

        assert!(!cfg_h1.idle_only);
        assert_eq!(cfg_h1.cpu_cap_pct, 80);
        assert_eq!(cfg_h1.memory_cap_pct, 80);
        assert_eq!(cfg_h1.idle_threshold_secs, 0);

        // Subsequent boot without env var still reads headless values
        // because they were persisted to disk on the first boot.
        let cfg_h2 = DaemonConfig::load_or_init(p_h).unwrap();
        assert!(!cfg_h2.idle_only);
        assert_eq!(cfg_h2.cpu_cap_pct, 80);
        assert_eq!(cfg_h2.memory_cap_pct, 80);
        assert_eq!(cfg_h2.idle_threshold_secs, 0);
    }
}
