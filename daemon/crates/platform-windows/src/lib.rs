//! Windows-specific bits.
//!
//! Idle detection uses `GetLastInputInfo` from `user32.dll` (Windows-only
//! crate target). `installer/install.ps1` and the .msi register the service;
//! this crate only knows its name and where the daemon keeps its state.
//!
//! A service runs in session 0, where `GetLastInputInfo` does not see the
//! keyboard and mouse of the signed-in person: there the daemon always looks
//! idle.
//!
//! [`update_host`] is the job that gets new versions of iogridd.

// `forbid(unsafe_code)` would block the calls of Windows. Each `unsafe` is one of them.
#![cfg_attr(not(target_os = "windows"), forbid(unsafe_code))]
#![deny(missing_docs)]

use std::path::PathBuf;

#[cfg(windows)]
pub mod answer;
#[cfg(windows)]
mod this_computer;
// Elsewhere only its tests use it.
#[cfg_attr(not(windows), allow(dead_code))]
pub mod update_host;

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

/// The number for the kind of case (laptop, tower, ...), and the names of the maker and of the model, as the
/// maker of this computer wrote them into it (SMBIOS). 0 and an empty text are "not known".
#[cfg(target_os = "windows")]
pub fn case_and_maker() -> (u8, String) {
    use windows_sys::Win32::System::SystemInformation::{GetSystemFirmwareTable, RSMB};
    // SAFETY: without a buffer the call only says how many bytes there are.
    let size = unsafe { GetSystemFirmwareTable(RSMB, 0, std::ptr::null_mut(), 0) };
    let mut table = vec![0; size as usize];
    // SAFETY: `table` is owned and has `size` bytes; the call writes no more than that.
    unsafe { GetSystemFirmwareTable(RSMB, 0, table.as_mut_ptr(), size) };
    in_table(&table)
}

/// The table has serial numbers too: only these two leave this function.
///
/// Eight bytes, then one entry after the other. An entry: its kind, its length, a number of two bytes, its
/// fields; then its texts, each with a zero at the end, and one zero more. A field with a text has its number.
#[cfg(any(target_os = "windows", test))]
fn in_table(table: &[u8]) -> (u8, String) {
    const COMPUTER: u8 = 1;
    const CASE: u8 = 3;
    let (mut case, mut maker) = (0, String::new());
    let mut rest = table.get(8..).unwrap_or_default();
    while let [kind, length, ..] = *rest {
        let Some((fields, after)) = rest.split_at_checked(length.into()) else {
            break;
        };
        let Some(end) = after.windows(2).position(|two| two == [0, 0]) else {
            break;
        };
        let field = |at: usize| fields.get(at).copied().unwrap_or(0);
        let text = |at| {
            let before = usize::from(field(at)).checked_sub(1)?;
            let text = after[..end].split(|byte| *byte == 0).nth(before)?;
            Some(String::from_utf8_lossy(text))
        };
        match kind {
            COMPUTER => maker = [text(4), text(5)].map(Option::unwrap_or_default).join(" "),
            // The highest bit says whether it has a lock.
            CASE if case == 0 => case = field(5) & 0x7f,
            _ => {}
        }
        rest = &after[end + 2..];
    }
    (case, maker)
}

/// The router behind which this computer reaches the internet, and its hardware address. It can take some seconds when
/// the router does not answer.
#[cfg(target_os = "windows")]
pub fn router() -> Option<(std::net::Ipv4Addr, [u8; 6])> {
    use windows_sys::Win32::NetworkManagement::IpHelper::{
        GetBestRoute, SendARP, MIB_IPFORWARDROW,
    };
    // An address of the documentation, which nobody has. Nothing is sent there. Both calls want the four bytes as they
    // stand in a packet.
    let outside = u32::from_ne_bytes([192, 0, 2, 1]);
    // SAFETY: a plain struct of numbers, for which zeros are a value.
    let mut way: MIB_IPFORWARDROW = unsafe { std::mem::zeroed() };
    // SAFETY: `way` is owned, and the call writes one such struct.
    if unsafe { GetBestRoute(outside, 0, &mut way) } != 0 {
        return None;
    }
    let gateway = way.dwForwardNextHop;
    if gateway == 0 {
        return None;
    }
    // The call wants a buffer of whole words.
    let (mut mac, mut length) = ([0u32; 2], 8);
    // SAFETY: `mac` is owned and has the eight bytes that `length` says; the call writes no more than that.
    let failed = unsafe { SendARP(gateway, 0, mac.as_mut_ptr().cast(), &mut length) };
    let [a, b, c, d] = mac[0].to_ne_bytes();
    let [e, f, ..] = mac[1].to_ne_bytes();
    let mac = [a, b, c, d, e, f];
    let known = failed == 0 && length == 6 && mac != [0; 6];
    known.then(|| (gateway.to_ne_bytes().into(), mac))
}

/// Whether this computer runs on its battery, or nobody knows that, and whether it has one.
#[cfg(target_os = "windows")]
pub fn power() -> (bool, bool) {
    use windows_sys::Win32::System::Power::{GetSystemPowerStatus, SYSTEM_POWER_STATUS};
    const CHARGER: u8 = 1;
    const NO_BATTERY: u8 = 128;
    const UNKNOWN: u8 = 255;
    // SAFETY: a plain struct of numbers, for which zeros are a value.
    let mut is: SYSTEM_POWER_STATUS = unsafe { std::mem::zeroed() };
    // SAFETY: `is` is owned, and the call writes one such struct.
    if unsafe { GetSystemPowerStatus(&mut is) } == 0 {
        return (true, true);
    }
    let has_battery = is.BatteryFlag == UNKNOWN || is.BatteryFlag & NO_BATTERY == 0;
    (has_battery && is.ACLineStatus != CHARGER, has_battery)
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

    /// One entry: the bytes after its number, and its texts.
    fn entry(kind: u8, fields: &[u8], texts: &str) -> Vec<u8> {
        let length = u8::try_from(4 + fields.len()).unwrap();
        let end: &[u8] = if texts.is_empty() { b"\0\0" } else { b"\0" };
        [&[kind, length, 7, 0], fields, texts.as_bytes(), end].concat()
    }

    #[test]
    fn the_case_and_the_maker_are_found_and_no_serial_number() {
        let bios = entry(0, &[1, 2, 0, 0], "Maker\0F.21\0");
        let computer = entry(1, &[1, 2, 0, 3], "LENOVO\0E14 Gen 2\0SERIAL-1\0");
        let case = entry(3, &[1, 0x80 | 10, 0, 2], "LENOVO\0SERIAL-2\0");
        let dock = entry(3, &[0, 12], "");
        let end = entry(127, &[], "");
        let table = [vec![0; 8], bios, computer, case, dock, end].concat();
        assert_eq!(in_table(&table), (10, "LENOVO E14 Gen 2".into()));
        // A table that is cut anywhere, or is none, is no reason to stop.
        for length in 0..table.len() {
            let (case, maker) = in_table(&table[..length]);
            assert!(case == 0 || case == 10);
            assert!(!maker.contains("SERIAL"), "{maker}");
        }
        assert_eq!(in_table(&[0; 64]), (0, String::new()));
        assert_eq!(in_table(&[255; 64]), (0, String::new()));
    }

    #[test]
    fn a_case_without_texts_is_read_too() {
        let table = [vec![0; 8], entry(1, &[0, 9], ""), entry(3, &[0, 23], "")].concat();
        assert_eq!(in_table(&table), (23, " ".into()));
    }
}
