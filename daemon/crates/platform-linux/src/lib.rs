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

/// The unit for the system that the same packages bring. It is off until the application of the VPN has added
/// what this computer does for others (docs/adr/0036), and then it stands in [`SYSTEM_UNITS_ON`].
pub const PACKAGE_SYSTEM_UNIT: &str = "/usr/lib/systemd/system/iogridd.service";

/// Where systemd keeps a link to each unit that starts with the system.
const SYSTEM_UNITS_ON: &str = "/etc/systemd/system/multi-user.target.wants";

/// Where that service answers the people of this computer. systemd makes the folder for its account, and
/// everybody may open the socket.
pub const CONTROL_SOCKET: &str = "/run/iogrid/iogridd.sock";

/// A file of root with the number of the person who has set that service up.
pub const INSTALLED_BY: &str = "/etc/iogrid/installed-by";

/// The socket that this program is to open, if it is that service: systemd says which folder it has made.
pub fn own_control_socket() -> Option<PathBuf> {
    socket_in(std::env::var_os("RUNTIME_DIRECTORY")?.as_ref())
}

fn socket_in(folder: &Path) -> Option<PathBuf> {
    let socket = Path::new(CONTROL_SOCKET);
    let its = socket.parent()?.file_name();
    (folder.file_name() == its).then(|| folder.join(socket.file_name().unwrap_or_default()))
}

/// Whether the program is one of the package manager. It would put its own back.
pub fn is_from_a_package() -> bool {
    Path::new(PACKAGE_UNIT).exists()
}

/// The file of the service that belongs to the system. Where there is none, the one of systemd.
pub fn system_service() -> PathBuf {
    service_below(Path::new("/"))
}

fn service_below(root: &Path) -> PathBuf {
    let at = |path: &str| root.join(path.trim_start_matches('/'));
    let (openrc, own) = (at(OPENRC_PATH), at(SYSTEM_UNIT_PATH));
    if openrc.exists() {
        return openrc;
    }
    // One in /etc goes before that of a package, for systemd too.
    let package = at(PACKAGE_SYSTEM_UNIT);
    let on = at(SYSTEM_UNITS_ON).join(SYSTEMD_UNIT);
    if !own.exists() && package.exists() && on.symlink_metadata().is_ok() {
        return package;
    }
    own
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

    /// systemd makes one folder for the service of the package, and another one for that of a VPN exit, which
    /// has no such socket.
    #[test]
    fn only_the_service_of_the_package_has_the_socket() {
        let socket = |folder: &str| socket_in(Path::new(folder));
        assert_eq!(
            socket("/run/iogrid").as_deref(),
            Some(Path::new(CONTROL_SOCKET))
        );
        for other in ["/run/iogridd", "/run/iogrid-programs", "/run", ""] {
            assert_eq!(socket(other), None, "{other}");
        }
    }

    #[test]
    fn the_unit_of_the_package_counts_when_it_is_on() {
        let root = tempfile::tempdir().unwrap();
        let at = |path: &str| root.path().join(path.trim_start_matches('/'));
        let write = |path: &str| {
            std::fs::create_dir_all(at(path).parent().unwrap()).unwrap();
            std::fs::write(at(path), "").unwrap();
        };
        let service = || service_below(root.path());
        assert_eq!(service(), at(SYSTEM_UNIT_PATH));
        // The package alone brings it, and it is off.
        write(PACKAGE_SYSTEM_UNIT);
        assert_eq!(service(), at(SYSTEM_UNIT_PATH));
        write(&format!("{SYSTEM_UNITS_ON}/{SYSTEMD_UNIT}"));
        assert_eq!(service(), at(PACKAGE_SYSTEM_UNIT));
        // Whoever has a unit of his own means that one.
        write(SYSTEM_UNIT_PATH);
        assert_eq!(service(), at(SYSTEM_UNIT_PATH));
        write(OPENRC_PATH);
        assert_eq!(service(), at(OPENRC_PATH));
    }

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
