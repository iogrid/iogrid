//! Linux-specific bits.
//!
//! Idle detection strategy (in order of preference):
//!  1. `xprintidle(1)` subprocess — works on X11 desktops without pulling X
//!     bindings into our static binary.
//!  2. `loginctl show-session $XDG_SESSION_ID -p IdleSinceHint` — works on
//!     systemd-logind-managed sessions (covers Wayland + GNOME / KDE).
//!  3. Read mtime of `/dev/input/event*` — fallback for desktops without the
//!     above utilities.
//!  4. Headless servers (no display, no logind, no input dev) report
//!     `u64::MAX` — effectively "always idle".
//!
//! No X11/Wayland C bindings — keeps the static-musl build trivial.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

use std::path::{Path, PathBuf};

#[cfg(target_os = "linux")]
pub mod answer;
#[cfg(target_os = "linux")]
pub mod container;
#[cfg(target_os = "linux")]
mod folders;
#[cfg(target_os = "linux")]
pub mod update_host;
#[cfg(target_os = "linux")]
pub use folders::{is_mine_alone, remove_folder};
#[cfg(target_os = "linux")]
use std::time::{Duration, SystemTime};

/// Name of the systemd unit. The same one as in `installer/install.sh`.
pub const SYSTEMD_UNIT: &str = "iogridd.service";

/// Where the system unit of a VPN exit machine lies.
pub const SYSTEM_UNIT_PATH: &str = "/etc/systemd/system/iogridd.service";

/// The same where OpenRC starts the services, as on Alpine.
pub const OPENRC_PATH: &str = "/etc/init.d/iogridd";

/// Only our .deb and .rpm bring this file.
pub const PACKAGE_UNIT: &str = "/usr/lib/systemd/user/iogridd.service";

/// Whether the program is one of the package manager. It would put its own back.
pub fn is_from_a_package() -> bool {
    Path::new(PACKAGE_UNIT).exists()
}

/// The file of the service that belongs to the system. Where there is none, the one of systemd.
pub fn system_service() -> PathBuf {
    let openrc = PathBuf::from(OPENRC_PATH);
    if openrc.exists() {
        openrc
    } else {
        SYSTEM_UNIT_PATH.into()
    }
}

/// Idle seconds — see crate docs.
///
/// Always returns *some* value: on platforms / desktops where we cannot
/// detect idle we return `u64::MAX` which is the "treat as idle" semantic.
pub fn idle_seconds() -> u64 {
    #[cfg(target_os = "linux")]
    {
        if let Some(secs) = idle_from_xprintidle() {
            return secs;
        }
        if let Some(secs) = idle_from_loginctl() {
            return secs;
        }
        if let Some(secs) = idle_from_input_devices() {
            return secs;
        }
        u64::MAX
    }
    #[cfg(not(target_os = "linux"))]
    {
        u64::MAX
    }
}

#[cfg(target_os = "linux")]
fn idle_from_xprintidle() -> Option<u64> {
    let out = std::process::Command::new("xprintidle").output().ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout);
    let ms: u64 = s.trim().parse().ok()?;
    Some(ms / 1000)
}

#[cfg(target_os = "linux")]
fn idle_from_loginctl() -> Option<u64> {
    let session = std::env::var("XDG_SESSION_ID").ok()?;
    let out = std::process::Command::new("loginctl")
        .args(["show-session", &session, "-p", "IdleSinceHint"])
        .output()
        .ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout);
    let v = s
        .split('=')
        .nth(1)
        .map(str::trim)
        .and_then(|x| x.parse::<u64>().ok())?;
    if v == 0 {
        return None;
    }
    let now_us = SystemTime::now()
        .duration_since(SystemTime::UNIX_EPOCH)
        .ok()?
        .as_micros() as u64;
    Some(now_us.saturating_sub(v) / 1_000_000)
}

#[cfg(target_os = "linux")]
fn idle_from_input_devices() -> Option<u64> {
    let mut newest: Option<SystemTime> = None;
    for entry in std::fs::read_dir("/dev/input").ok()?.flatten() {
        let p = entry.path();
        if !p
            .file_name()
            .and_then(|n| n.to_str())
            .map(|n| n.starts_with("event"))
            .unwrap_or(false)
        {
            continue;
        }
        if let Ok(meta) = entry.metadata() {
            if let Ok(mtime) = meta.modified() {
                if newest.map(|n| mtime > n).unwrap_or(true) {
                    newest = Some(mtime);
                }
            }
        }
    }
    let mtime = newest?;
    Some(
        SystemTime::now()
            .duration_since(mtime)
            .unwrap_or_else(|_| Duration::from_secs(0))
            .as_secs(),
    )
}

/// True if this binary was compiled for Linux.
pub const fn is_supported() -> bool {
    cfg!(target_os = "linux")
}

/// Resolve `$HOME` → systemd user unit absolute path.
pub fn systemd_unit_path() -> Option<PathBuf> {
    let home = std::env::var_os("HOME").map(PathBuf::from)?;
    Some(home.join(".config/systemd/user").join(SYSTEMD_UNIT))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn is_supported_matches_target() {
        assert_eq!(is_supported(), cfg!(target_os = "linux"));
    }

    #[test]
    fn idle_seconds_returns_a_value() {
        // We only assert that it doesn't panic; the exact value depends on
        // the test runner's environment (CI is headless => u64::MAX).
        let _ = idle_seconds();
    }
}
