//! Windows-specific bits.
//!
//! Idle detection uses `GetLastInputInfo` from `user32.dll` (Windows-only
//! crate target). `installer/install.ps1` and the .msi register the service;
//! this crate only knows its name and where the daemon keeps its state.
//!
//! A service runs in session 0, where `GetLastInputInfo` does not see the
//! keyboard and mouse of the signed-in person: there the daemon always looks
//! idle.

// `forbid(unsafe_code)` would block the Win32 FFI call needed for
// GetLastInputInfo. We confine `unsafe` to the single FFI line and audit it.
#![cfg_attr(not(target_os = "windows"), forbid(unsafe_code))]
#![deny(missing_docs)]

use std::path::PathBuf;

/// Service name shown in `services.msc`.
pub const SERVICE_NAME: &str = "iogridd";

/// Idle seconds — see crate docs.
pub fn idle_seconds() -> u64 {
    #[cfg(target_os = "windows")]
    {
        get_last_input_idle_secs().unwrap_or(u64::MAX)
    }
    #[cfg(not(target_os = "windows"))]
    {
        u64::MAX
    }
}

#[cfg(target_os = "windows")]
fn get_last_input_idle_secs() -> Option<u64> {
    use windows_sys::Win32::System::SystemInformation::GetTickCount;
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{GetLastInputInfo, LASTINPUTINFO};
    let mut info = LASTINPUTINFO {
        cbSize: std::mem::size_of::<LASTINPUTINFO>() as u32,
        dwTime: 0,
    };
    // SAFETY: `info` is a properly-sized, owned struct. `GetLastInputInfo`
    // writes into `dwTime` only. No allocation, no pointer lifetimes
    // crossing the call boundary.
    let ok = unsafe { GetLastInputInfo(&mut info) };
    if ok == 0 {
        return None;
    }
    // SAFETY: `GetTickCount` reads a global counter, no pointer in/out.
    let now = unsafe { GetTickCount() };
    let elapsed_ms = now.wrapping_sub(info.dwTime);
    Some(u64::from(elapsed_ms) / 1000)
}

/// True if this binary was compiled for Windows.
pub const fn is_supported() -> bool {
    cfg!(target_os = "windows")
}

/// `%ProgramData%\iogrid`. The service has its own account, so the state
/// cannot lie in the profile of the person who pairs the machine: the service
/// and `iogridd pair` must use the same folder.
pub fn state_dir() -> PathBuf {
    std::env::var_os("ProgramData")
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(r"C:\ProgramData"))
        .join("iogrid")
}

/// Stop and delete the Windows Service via `sc.exe`.
pub fn uninstall_service() -> anyhow::Result<()> {
    let _ = std::process::Command::new("sc.exe")
        .args(["stop", SERVICE_NAME])
        .status();
    let st = std::process::Command::new("sc.exe")
        .args(["delete", SERVICE_NAME])
        .status()?;
    if !st.success() {
        anyhow::bail!("sc.exe delete failed: status {st:?}");
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn is_supported_matches_target() {
        assert_eq!(is_supported(), cfg!(target_os = "windows"));
    }

    #[test]
    fn idle_returns_value() {
        let _ = idle_seconds();
    }
}
