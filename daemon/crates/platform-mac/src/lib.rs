//! macOS-specific bits.
//!
//! Responsibilities:
//!  * Idle detection — reads `HIDIdleTime` from `ioreg` (safe subprocess) so
//!    we don't need IOKit FFI / `unsafe` blocks in the static binary.
//!  * The service that `installer/install.sh` sets up, and how it is taken away again
//!    ([`service`]), and the part in the session of the person ([`agent`]).
//!  * How a Mac gets a new version by itself ([`update`]), and the job of root for that
//!    (`update_host`).
//!  * macOS version and Xcode detection for the iOS-build runner.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

#[cfg(unix)]
pub mod agent;
pub mod service;
pub mod update;
#[cfg(unix)]
pub mod update_host;

/// Return the number of seconds the user has been idle (no HID activity).
///
/// On non-mac targets returns `u64::MAX` ("treat as idle"). On macOS we
/// shell out to `ioreg -c IOHIDSystem -d 4 | awk '/HIDIdleTime/ {print $NF/1000000000; exit}'`.
pub fn idle_seconds() -> u64 {
    #[cfg(target_os = "macos")]
    {
        if let Some(secs) = idle_from_ioreg() {
            return secs;
        }
        u64::MAX
    }
    #[cfg(not(target_os = "macos"))]
    {
        u64::MAX
    }
}

#[cfg(target_os = "macos")]
fn idle_from_ioreg() -> Option<u64> {
    // It reads the registry of the kernel and needs no session on the screen.
    let out = std::process::Command::new("/usr/sbin/ioreg")
        .args(["-c", "IOHIDSystem", "-d", "4"])
        .output()
        .ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout);
    for line in s.lines() {
        if let Some(idx) = line.find("HIDIdleTime") {
            // Format: "        | "HIDIdleTime" = 12345678901234"
            let after = &line[idx..];
            let last = after.rsplit('=').next()?.trim();
            let ns: u128 = last.trim_end_matches('}').trim().parse().ok()?;
            return Some((ns / 1_000_000_000) as u64);
        }
    }
    None
}

/// True if this binary was compiled for macOS.
pub const fn is_supported() -> bool {
    cfg!(target_os = "macos")
}

/// Detect the host macOS major version (e.g. `15` for Sequoia, `14` for
/// Sonoma). Shells out to `sw_vers -productVersion` and parses the first
/// dotted component. Returns `None` if `sw_vers` is unavailable or the
/// output cannot be parsed (this also happens on non-macOS targets, where
/// the function unconditionally returns `None`).
///
/// Used by the iOS-build workload runner (Tart requires Sequoia or newer)
/// and by the supervisor's eligible-workload-types advertisement.
pub fn macos_major_version() -> Option<u32> {
    macos_version()?.split('.').next()?.parse().ok()
}

/// The same as people know it, for example `15.6.1`.
pub fn macos_version() -> Option<String> {
    #[cfg(target_os = "macos")]
    {
        let out = std::process::Command::new("/usr/bin/sw_vers")
            .arg("-productVersion")
            .output()
            .ok()?;
        if !out.status.success() {
            return None;
        }
        Some(String::from_utf8_lossy(&out.stdout).trim().to_string())
    }
    #[cfg(not(target_os = "macos"))]
    {
        None
    }
}

/// `true` when a local Xcode toolchain is selected (`xcode-select -p` exits
/// 0). The native (no-VM) iOS-build runner's host requirement.
pub fn xcode_present() -> bool {
    std::process::Command::new("/usr/bin/xcode-select")
        .arg("-p")
        .stdout(std::process::Stdio::null())
        .stderr(std::process::Stdio::null())
        .status()
        .map(|s| s.success())
        .unwrap_or(false)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn idle_returns_unsigned() {
        let _ = idle_seconds();
    }

    #[test]
    fn is_supported_matches_target() {
        assert_eq!(is_supported(), cfg!(target_os = "macos"));
    }

    #[test]
    fn macos_major_version_matches_target() {
        let v = macos_major_version();
        #[cfg(not(target_os = "macos"))]
        assert!(v.is_none());
        #[cfg(target_os = "macos")]
        {
            // On macOS we should get *some* number; nothing we can assert
            // beyond "parses to u32".
            assert!(v.is_some());
        }
    }
}
