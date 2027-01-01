//! Scheduler — combined caps + calendar + idle-detect state machine.
//!
//! Three independent signals AND-combine to decide whether workloads are
//! accepted (`State::Active`) or rejected (`State::Paused(reason)`):
//!
//! 1. Resource caps (bandwidth GB-this-window, CPU%, memory%).
//! 2. Calendar window (active hours).
//! 3. Idle detection (user inactive for at least `idle_threshold_secs`).
//!
//! Mirrors the pseudo-code in `docs/TECH.md § Scheduling state machine`.
//!
//! In addition to the pure `decide()` function, this crate exposes a
//! [`SchedulerHandle`] type whose tokio task polls the platform crate for
//! idle seconds and `sysinfo` for CPU/MEM every 5 seconds and atomically
//! republishes the current state. The supervisor and workload runners read
//! the published state to gate work acceptance.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use chrono::{DateTime, Datelike, NaiveTime, Utc, Weekday};
use parking_lot::RwLock;
use serde::{Deserialize, Serialize};

/// Scheduler verdict.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum State {
    /// Workloads are accepted.
    Active,
    /// Workloads are rejected; see reason.
    Paused(PauseReason),
}

/// Why the scheduler is currently paused.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum PauseReason {
    /// Bandwidth GB-this-window cap reached.
    BandwidthCapReached,
    /// CPU% cap reached.
    CpuCapReached,
    /// Memory% cap reached.
    MemoryCapReached,
    /// User is active (idle-only mode is on).
    UserActive,
    /// Now is outside the configured calendar window.
    OutsideCalendarWindow,
    /// Operator pressed the "pause" button in the UI.
    ManuallyPaused,
    /// Coordinator pushed a directive (e.g. maintenance).
    OperationsPause,
}

impl PauseReason {
    /// Short stable slug used in proto + UI.
    pub fn slug(&self) -> &'static str {
        match self {
            PauseReason::BandwidthCapReached => "bandwidth_cap",
            PauseReason::CpuCapReached => "cpu_cap",
            PauseReason::MemoryCapReached => "memory_cap",
            PauseReason::UserActive => "user_active",
            PauseReason::OutsideCalendarWindow => "outside_calendar",
            PauseReason::ManuallyPaused => "manually_paused",
            PauseReason::OperationsPause => "operations_pause",
        }
    }
}

/// Configuration for the scheduler.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SchedulerConfig {
    /// GB allowed per billing window.
    pub bandwidth_cap_gb: u64,
    /// CPU percent cap (0–100).
    pub cpu_cap_pct: u8,
    /// Percent of the memory that iogridd itself may have (0–100). What the owner's own
    /// programs use does not count: a PC in use has far more than 25 percent taken.
    pub memory_cap_pct: u8,
    /// Only run when idle for at least this long.
    pub idle_threshold_secs: u64,
    /// If true, idle detection gate is enforced.
    pub idle_only: bool,
    /// Active calendar windows. Empty = always active.
    pub calendar: Vec<CalendarWindow>,
}

impl Default for SchedulerConfig {
    fn default() -> Self {
        Self {
            bandwidth_cap_gb: 50,
            cpu_cap_pct: 30,
            memory_cap_pct: 25,
            idle_threshold_secs: 300,
            idle_only: true,
            calendar: Vec::new(),
        }
    }
}

impl SchedulerConfig {
    /// Build a `SchedulerConfig` tailored to a deployment profile.
    ///
    /// * `"laptop"` (or any unrecognised / empty value): laptop-friendly
    ///   defaults — same as [`SchedulerConfig::default`]
    ///   (`idle_only=true`, `cpu_cap_pct=30`, `memory_cap_pct=25`,
    ///   `idle_threshold_secs=300`). These are correct for real Mac /
    ///   Windows providers where the daemon must yield to the user.
    /// * `"headless"`: busy-server defaults — no idle-only gate,
    ///   higher CPU / memory caps, suitable for CI / smoke / dedicated
    ///   headless boxes that run the daemon as a service.
    ///
    /// Wired into [`crate::Supervisor`] via the
    /// `IOGRID_SCHEDULER_PROFILE` env var read in
    /// `iogrid_core::DaemonConfig::load_or_init`. See iogrid#268.
    pub fn default_for_profile(profile: &str) -> SchedulerConfig {
        match profile {
            "headless" => SchedulerConfig {
                bandwidth_cap_gb: 50,
                cpu_cap_pct: 80,
                memory_cap_pct: 80,
                idle_threshold_secs: 0,
                idle_only: false,
                calendar: Vec::new(),
            },
            _ => SchedulerConfig::default(),
        }
    }
}

/// One active window on the weekly calendar.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CalendarWindow {
    /// Day of week this window applies to.
    pub weekday: Weekday,
    /// Window start (UTC).
    pub start_utc: NaiveTime,
    /// Window end (UTC).
    pub end_utc: NaiveTime,
}

impl CalendarWindow {
    /// Is `now` inside this window?
    pub fn contains(&self, now: &DateTime<Utc>) -> bool {
        if now.weekday() != self.weekday {
            return false;
        }
        let t = now.time();
        if self.start_utc <= self.end_utc {
            self.start_utc <= t && t < self.end_utc
        } else {
            // Wraps midnight.
            t >= self.start_utc || t < self.end_utc
        }
    }
}

/// Live sensor readings — fed in by the supervisor before each `decide()` call.
#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
pub struct SensorSnapshot {
    /// GB used this billing window.
    pub bandwidth_used_gb: u64,
    /// Bytes used this billing window (high-precision counter).
    pub bandwidth_used_bytes: u64,
    /// CPU usage percent (instantaneous).
    pub cpu_used_pct: u8,
    /// Memory usage percent of the whole machine (instantaneous).
    pub memory_used_pct: u8,
    /// The part of the memory that iogridd itself has, in percent (instantaneous).
    #[serde(default)]
    pub memory_own_pct: u8,
    /// Seconds since the user was last active (mouse / kbd / etc.).
    pub idle_secs: u64,
}

impl Default for SensorSnapshot {
    fn default() -> Self {
        Self {
            bandwidth_used_gb: 0,
            bandwidth_used_bytes: 0,
            cpu_used_pct: 0,
            memory_used_pct: 0,
            memory_own_pct: 0,
            idle_secs: u64::MAX,
        }
    }
}

/// So much of the memory in use means that the machine has none left, whoever uses it: then
/// customers wait, whatever the caps say.
pub const MEMORY_SCARCE_PCT: u8 = 95;

/// Decide the current scheduler state given config + sensors + wall-clock.
pub fn decide(cfg: &SchedulerConfig, sensors: SensorSnapshot, now: DateTime<Utc>) -> State {
    if sensors.bandwidth_used_gb >= cfg.bandwidth_cap_gb {
        return State::Paused(PauseReason::BandwidthCapReached);
    }
    if sensors.cpu_used_pct >= cfg.cpu_cap_pct {
        return State::Paused(PauseReason::CpuCapReached);
    }
    if sensors.memory_own_pct >= cfg.memory_cap_pct || sensors.memory_used_pct >= MEMORY_SCARCE_PCT
    {
        return State::Paused(PauseReason::MemoryCapReached);
    }
    if !cfg.calendar.is_empty() && !cfg.calendar.iter().any(|w| w.contains(&now)) {
        return State::Paused(PauseReason::OutsideCalendarWindow);
    }
    if cfg.idle_only && sensors.idle_secs < cfg.idle_threshold_secs {
        return State::Paused(PauseReason::UserActive);
    }
    State::Active
}

/// Provides the current "user has been idle this many seconds" reading.
///
/// Implemented by the platform crates so the scheduler is portable. The
/// no-op default returns `u64::MAX` (effectively "always idle") — useful
/// in tests and on headless servers.
pub trait IdleSource: Send + Sync + 'static {
    /// Current idle seconds.
    fn idle_seconds(&self) -> u64;
}

/// No-op idle source — used in tests and on headless servers.
#[derive(Debug, Default, Clone, Copy)]
pub struct AlwaysIdle;

impl IdleSource for AlwaysIdle {
    fn idle_seconds(&self) -> u64 {
        u64::MAX
    }
}

#[derive(Debug, Default)]
struct Shared {
    cfg: SchedulerConfig,
    sensors: SensorSnapshot,
    state: Option<State>,
    /// Total bandwidth used this billing window (bytes, monotonic — resets on
    /// the 1st of the month). The supervisor calls [`record_bytes`] from the
    /// routing tap.
    bandwidth_used_bytes: u64,
    /// UTC of the start of the current billing window.
    billing_window_start: Option<DateTime<Utc>>,
    /// Manual operator pause.
    manual_pause: bool,
    /// This file is there as long as the owner has paused the machine.
    manual_pause_file: Option<PathBuf>,
    /// Coordinator-pushed pause.
    operations_pause: bool,
    /// See [`SchedulerHandle::wanted_back`].
    paused_by_owner: bool,
}

/// Live, shared scheduler handle. Cheap to clone (Arc inside).
#[derive(Debug, Clone, Default)]
pub struct SchedulerHandle {
    inner: Arc<RwLock<Shared>>,
}

impl SchedulerHandle {
    /// New handle with the given config.
    pub fn new(cfg: SchedulerConfig) -> Self {
        let h = Self::default();
        h.set_config(cfg);
        // Initialise the billing window to start of current UTC month.
        let now = Utc::now();
        let start = chrono::TimeZone::with_ymd_and_hms(&Utc, now.year(), now.month(), 1, 0, 0, 0)
            .single()
            .unwrap_or(now);
        h.inner.write().billing_window_start = Some(start);
        h
    }

    /// Replace the config atomically.
    pub fn set_config(&self, cfg: SchedulerConfig) {
        self.inner.write().cfg = cfg;
    }

    /// Read the config.
    pub fn config(&self) -> SchedulerConfig {
        self.inner.read().cfg.clone()
    }

    /// Keep the owner's pause in `file`, and begin with what it says: a pause must not
    /// end because the machine or this program was started again.
    pub fn keep_manual_pause_in(&self, file: PathBuf) {
        let mut g = self.inner.write();
        // An error means that something is there which cannot be read.
        g.manual_pause = file.try_exists().unwrap_or(true);
        g.manual_pause_file = Some(file);
    }

    /// Pause / resume by operator.
    pub fn set_manual_pause(&self, paused: bool) {
        let mut g = self.inner.write();
        g.manual_pause = paused;
        let Some(file) = &g.manual_pause_file else {
            return;
        };
        let kept = if paused {
            std::fs::write(file, "")
        } else {
            match std::fs::remove_file(file) {
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(()),
                done => done,
            }
        };
        if let Err(e) = kept {
            tracing::error!(file = %file.display(), error = %e, paused, "a restart will forget this");
        }
    }

    /// Pause / resume from coordinator. `by_owner`: the owner has done it on the website, and not ioGrid alone.
    pub fn set_operations_pause(&self, paused: bool, by_owner: bool) {
        let mut g = self.inner.write();
        g.operations_pause = paused;
        g.paused_by_owner = by_owner;
    }

    /// The owner wants this machine for himself: he has paused it, here or on the website. When only ioGrid has
    /// stopped it, what is open here stays open.
    pub fn wanted_back(&self) -> bool {
        let g = self.inner.read();
        g.manual_pause || g.paused_by_owner
    }

    /// Record bytes that just flowed through the routing tap. Resets at the
    /// start of each calendar month.
    pub fn record_bytes(&self, bytes: u64) {
        let now = Utc::now();
        let mut g = self.inner.write();
        let needs_reset = match g.billing_window_start {
            Some(start) => start.month() != now.month() || start.year() != now.year(),
            None => true,
        };
        if needs_reset {
            g.bandwidth_used_bytes = 0;
            g.billing_window_start =
                chrono::TimeZone::with_ymd_and_hms(&Utc, now.year(), now.month(), 1, 0, 0, 0)
                    .single();
        }
        g.bandwidth_used_bytes = g.bandwidth_used_bytes.saturating_add(bytes);
        g.sensors.bandwidth_used_bytes = g.bandwidth_used_bytes;
        g.sensors.bandwidth_used_gb = g.bandwidth_used_bytes / 1_000_000_000;
    }

    /// Current sensors snapshot.
    pub fn sensors(&self) -> SensorSnapshot {
        self.inner.read().sensors
    }

    /// Replace the sensor reading wholesale (used by the polling task).
    pub fn set_sensors(&self, sensors: SensorSnapshot) {
        let mut g = self.inner.write();
        // Keep the bandwidth-bytes counter — only allow overwriting CPU/MEM/idle.
        let bytes = g.bandwidth_used_bytes;
        g.sensors = SensorSnapshot {
            bandwidth_used_bytes: bytes,
            bandwidth_used_gb: bytes / 1_000_000_000,
            ..sensors
        };
    }

    /// Decide the current state given the latest sensors + manual flags.
    pub fn current(&self) -> State {
        let g = self.inner.read();
        if g.operations_pause {
            return State::Paused(PauseReason::OperationsPause);
        }
        if g.manual_pause {
            return State::Paused(PauseReason::ManuallyPaused);
        }
        decide(&g.cfg, g.sensors, Utc::now())
    }

    /// Force-evaluate + cache the state (also returned).
    pub fn refresh(&self) -> State {
        let s = self.current();
        self.inner.write().state = Some(s.clone());
        s
    }
}

/// Spawn the 5-second polling task that updates sensors from sysinfo + idle source.
pub fn spawn_poller<I: IdleSource + 'static>(
    handle: SchedulerHandle,
    idle: I,
    interval: Duration,
) -> tokio::task::JoinHandle<()> {
    let idle = Arc::new(idle);
    tokio::spawn(async move {
        let mut sys = sysinfo::System::new();
        let own = sysinfo::get_current_pid().ok();
        let mut ticker = tokio::time::interval(interval);
        loop {
            ticker.tick().await;
            sys.refresh_cpu_usage();
            sys.refresh_memory();
            if let Some(own) = own {
                sys.refresh_processes_specifics(
                    sysinfo::ProcessesToUpdate::Some(&[own]),
                    false,
                    sysinfo::ProcessRefreshKind::new().with_memory(),
                );
            }
            let cpu = sys.global_cpu_usage().round().clamp(0.0, 100.0) as u8;
            let total = sys.total_memory().max(1);
            let part = |bytes: u64| {
                (bytes as f64 * 100.0 / total as f64)
                    .round()
                    .clamp(0.0, 100.0) as u8
            };
            let mem = part(sys.used_memory());
            let mem_own = own
                .and_then(|own| sys.process(own))
                .map_or(0, |process| part(process.memory()));
            let idle_secs = idle.idle_seconds();
            let prev = handle.sensors();
            handle.set_sensors(SensorSnapshot {
                bandwidth_used_gb: prev.bandwidth_used_gb,
                bandwidth_used_bytes: prev.bandwidth_used_bytes,
                cpu_used_pct: cpu,
                memory_used_pct: mem,
                memory_own_pct: mem_own,
                idle_secs,
            });
            let _ = handle.refresh();
        }
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::TimeZone;

    fn sensors(b: u64, c: u8, m: u8, i: u64) -> SensorSnapshot {
        SensorSnapshot {
            bandwidth_used_gb: b,
            bandwidth_used_bytes: b * 1_000_000_000,
            cpu_used_pct: c,
            memory_used_pct: m,
            memory_own_pct: 0,
            idle_secs: i,
        }
    }

    /// A PC whose owner has a browser open: 60 percent in use, and next to nothing of it is ours.
    #[test]
    fn the_memory_of_the_owners_programs_stops_nobody() {
        let cfg = SchedulerConfig::default();
        let now = Utc.with_ymd_and_hms(2026, 1, 1, 12, 0, 0).unwrap();
        let with = |used, own| SensorSnapshot {
            memory_own_pct: own,
            ..sensors(0, 0, used, 99999)
        };
        let waits = State::Paused(PauseReason::MemoryCapReached);
        for (used, own, want) in [
            (60, 1, State::Active),
            (94, 24, State::Active),
            (60, 25, waits.clone()),
            (95, 1, waits),
        ] {
            assert_eq!(
                decide(&cfg, with(used, own), now),
                want,
                "{used} in use, {own} ours"
            );
        }
    }

    #[test]
    fn bandwidth_cap_pauses() {
        let cfg = SchedulerConfig {
            bandwidth_cap_gb: 10,
            ..Default::default()
        };
        let now = Utc.with_ymd_and_hms(2026, 1, 1, 12, 0, 0).unwrap();
        let st = decide(&cfg, sensors(11, 0, 0, 99999), now);
        assert_eq!(st, State::Paused(PauseReason::BandwidthCapReached));
    }

    #[test]
    fn idle_only_pauses_when_user_active() {
        let cfg = SchedulerConfig {
            idle_only: true,
            idle_threshold_secs: 300,
            ..Default::default()
        };
        let now = Utc.with_ymd_and_hms(2026, 1, 1, 12, 0, 0).unwrap();
        let st = decide(&cfg, sensors(0, 0, 0, 10), now);
        assert_eq!(st, State::Paused(PauseReason::UserActive));
    }

    #[test]
    fn all_green_returns_active() {
        let cfg = SchedulerConfig::default();
        let now = Utc.with_ymd_and_hms(2026, 1, 1, 12, 0, 0).unwrap();
        let st = decide(&cfg, sensors(0, 0, 0, 99999), now);
        assert_eq!(st, State::Active);
    }

    #[test]
    fn outside_calendar_pauses() {
        let cfg = SchedulerConfig {
            idle_only: false,
            calendar: vec![CalendarWindow {
                weekday: Weekday::Mon,
                start_utc: NaiveTime::from_hms_opt(22, 0, 0).unwrap(),
                end_utc: NaiveTime::from_hms_opt(23, 0, 0).unwrap(),
            }],
            ..Default::default()
        };
        let now = Utc.with_ymd_and_hms(2026, 1, 1, 22, 30, 0).unwrap();
        let st = decide(&cfg, sensors(0, 0, 0, 0), now);
        assert_eq!(st, State::Paused(PauseReason::OutsideCalendarWindow));
    }

    #[test]
    fn handle_manual_pause_wins_over_active() {
        let h = SchedulerHandle::new(SchedulerConfig {
            idle_only: false,
            ..Default::default()
        });
        h.set_sensors(sensors(0, 0, 0, u64::MAX));
        assert_eq!(h.current(), State::Active);
        h.set_manual_pause(true);
        assert_eq!(h.current(), State::Paused(PauseReason::ManuallyPaused));
    }

    #[test]
    fn handle_operations_pause_overrides_manual() {
        let h = SchedulerHandle::new(SchedulerConfig {
            idle_only: false,
            ..Default::default()
        });
        h.set_manual_pause(true);
        h.set_operations_pause(true, true);
        assert_eq!(h.current(), State::Paused(PauseReason::OperationsPause));
    }

    /// The owner can pause it on the website too, and take that back there. What he has paused at
    /// the machine itself he ends only at the machine.
    #[test]
    fn handle_operations_pause_leaves_the_manual_one() {
        let h = SchedulerHandle::new(SchedulerConfig {
            idle_only: false,
            ..Default::default()
        });
        h.set_manual_pause(true);
        h.set_operations_pause(true, true);
        h.set_operations_pause(false, false);
        assert_eq!(h.current(), State::Paused(PauseReason::ManuallyPaused));
        h.set_manual_pause(false);
        h.set_sensors(sensors(0, 0, 0, u64::MAX));
        assert_eq!(h.current(), State::Active);
    }

    #[test]
    fn a_stop_by_iogrid_alone_does_not_give_it_back_to_its_owner() {
        let h = SchedulerHandle::new(SchedulerConfig::default());
        for (here, paused, by_owner, wanted) in [
            (false, false, false, false),
            (false, true, false, false), // stopped, or a server that does not say who
            (false, true, true, true),
            (true, false, false, true),
            (true, true, false, true),
            (false, false, false, false),
        ] {
            h.set_manual_pause(here);
            h.set_operations_pause(paused, by_owner);
            assert_eq!(h.wanted_back(), wanted, "{here} {paused} {by_owner}");
        }
    }

    #[test]
    fn record_bytes_accumulates_into_gb() {
        let h = SchedulerHandle::new(SchedulerConfig {
            bandwidth_cap_gb: 1,
            idle_only: false,
            ..Default::default()
        });
        h.record_bytes(500_000_000);
        h.record_bytes(600_000_000);
        let s = h.sensors();
        assert_eq!(s.bandwidth_used_gb, 1);
        assert!(s.bandwidth_used_bytes >= 1_100_000_000);
    }

    #[test]
    fn pause_reason_slugs_are_stable() {
        assert_eq!(PauseReason::BandwidthCapReached.slug(), "bandwidth_cap");
        assert_eq!(PauseReason::ManuallyPaused.slug(), "manually_paused");
    }

    #[test]
    fn default_for_profile_laptop_matches_default() {
        let laptop = SchedulerConfig::default_for_profile("laptop");
        let dflt = SchedulerConfig::default();
        assert_eq!(laptop.bandwidth_cap_gb, dflt.bandwidth_cap_gb);
        assert_eq!(laptop.cpu_cap_pct, dflt.cpu_cap_pct);
        assert_eq!(laptop.memory_cap_pct, dflt.memory_cap_pct);
        assert_eq!(laptop.idle_threshold_secs, dflt.idle_threshold_secs);
        assert_eq!(laptop.idle_only, dflt.idle_only);
        assert!(laptop.calendar.is_empty());
    }

    #[test]
    fn default_for_profile_headless_disables_idle_and_raises_caps() {
        let h = SchedulerConfig::default_for_profile("headless");
        assert!(!h.idle_only, "headless profile must NOT gate on idle-only");
        assert_eq!(h.cpu_cap_pct, 80);
        assert_eq!(h.memory_cap_pct, 80);
        assert_eq!(h.idle_threshold_secs, 0);
        assert_eq!(h.bandwidth_cap_gb, 50);
        assert!(h.calendar.is_empty());
    }

    #[test]
    fn default_for_profile_unknown_falls_back_to_laptop() {
        let unknown = SchedulerConfig::default_for_profile("totally-bogus");
        let dflt = SchedulerConfig::default();
        assert_eq!(unknown.idle_only, dflt.idle_only);
        assert_eq!(unknown.cpu_cap_pct, dflt.cpu_cap_pct);
        assert_eq!(unknown.memory_cap_pct, dflt.memory_cap_pct);
        assert_eq!(unknown.idle_threshold_secs, dflt.idle_threshold_secs);
    }

    #[test]
    fn default_for_profile_empty_falls_back_to_laptop() {
        let empty = SchedulerConfig::default_for_profile("");
        let dflt = SchedulerConfig::default();
        assert_eq!(empty.idle_only, dflt.idle_only);
        assert_eq!(empty.cpu_cap_pct, dflt.cpu_cap_pct);
    }

    #[test]
    fn headless_profile_is_active_on_a_busy_unattended_box() {
        // A bastion-like sensor reading: 50% CPU, 45% memory, user "active"
        // (idle_secs=0 because there is no real user).  Laptop defaults
        // would pause; headless defaults must stay Active.
        let s = sensors(0, 50, 45, 0);
        let now = Utc.with_ymd_and_hms(2026, 5, 20, 12, 0, 0).unwrap();
        let laptop = SchedulerConfig::default_for_profile("laptop");
        let headless = SchedulerConfig::default_for_profile("headless");
        assert!(matches!(decide(&laptop, s, now), State::Paused(_)));
        assert_eq!(decide(&headless, s, now), State::Active);
    }
}
