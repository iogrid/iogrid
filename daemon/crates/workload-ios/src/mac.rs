//! What this Mac offers for builds: free space, a desktop session, and the
//! protection of the owner's home network (ADR 0001, Addendum 12).

use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::Duration;

use tokio::process::Command;

use crate::place::last_line;

/// Limit for a question to a program of macOS or Homebrew.
const ASK: Duration = Duration::from_secs(20);

/// The programs a build needs. A test puts its own in their place.
#[derive(Debug, Clone)]
pub(crate) struct Tools {
    pub(crate) tart: String,
    pub(crate) softnet: String,
    pub(crate) sudo: String,
    pub(crate) ifconfig: String,
    pub(crate) df: String,
    pub(crate) launchctl: String,
    /// Where Tart keeps its images and VMs.
    pub(crate) tart_home: PathBuf,
}

impl Default for Tools {
    fn default() -> Self {
        let home = std::env::var_os("HOME").map_or_else(|| PathBuf::from("/"), PathBuf::from);
        let tart_home = std::env::var_os("TART_HOME").map(PathBuf::from);
        // The stand-ins of a test are in its PATH.
        let system = |folder: &str, name: &str| {
            if cfg!(feature = "stand-in-mac") {
                name.to_string()
            } else {
                format!("{folder}/{name}")
            }
        };
        Self {
            tart: "tart".into(),
            softnet: "softnet".into(),
            sudo: system("/usr/bin", "sudo"),
            ifconfig: system("/sbin", "ifconfig"),
            df: system("/bin", "df"),
            launchctl: system("/bin", "launchctl"),
            tart_home: tart_home.unwrap_or_else(|| home.join(".tart")),
        }
    }
}

/// Run a program to its end and return what it printed. An error is its last
/// line on the error stream.
pub(crate) async fn output(command: &mut Command, limit: Duration) -> Result<String, String> {
    let program = command
        .as_std()
        .get_program()
        .to_string_lossy()
        .into_owned();
    let run = command.stdin(Stdio::null()).kill_on_drop(true).output();
    match tokio::time::timeout(limit, run).await {
        Ok(Ok(out)) if out.status.success() => Ok(String::from_utf8_lossy(&out.stdout).into()),
        Ok(Ok(out)) => Err(format!(
            "{program}: {}; {}",
            out.status,
            last_line(&out.stderr)
        )),
        Ok(Err(e)) => Err(format!("{program}: {e}")),
        Err(_) => Err(format!(
            "{program} did not end within {} s",
            limit.as_secs()
        )),
    }
}

/// Free space for `dir` in GB.
pub(crate) async fn free_gb(df: &str, dir: &Path) -> Result<u64, String> {
    // `dir` may not exist yet.
    let there = dir.ancestors().find(|d| d.exists()).unwrap_or(dir);
    let text = output(Command::new(df).arg("-Pk").arg(there), ASK).await?;
    available_gb(&text).ok_or_else(|| format!("{df} printed something unexpected"))
}

fn available_gb(df: &str) -> Option<u64> {
    let words: Vec<&str> = df.lines().last()?.split_whitespace().collect();
    // The name of a disk can hold spaces; the number stands before the percentage.
    let percent = words.iter().position(|w| w.ends_with('%'))?;
    let kib: u64 = words.get(percent.checked_sub(1)?)?.parse().ok()?;
    Some(kib / 1024 / 1024)
}

pub(crate) fn too_little_space(free: u64, needed: u64) -> String {
    format!("too little space: {free} GB free, {needed} GB needed")
}

/// Whether somebody is logged in on the screen. macOS gives a virtual machine
/// the keys it needs only inside such a session.
pub(crate) async fn desktop_session(tools: &Tools) -> bool {
    let dir = tools.tart_home.ancestors().find(|d| d.exists());
    let Some((uid, _)) = dir.and_then(owner_and_mode) else {
        return false;
    };
    let mut command = Command::new(&tools.launchctl);
    command.arg("print").arg(format!("gui/{uid}"));
    output(&mut command, ASK).await.is_ok()
}

/// Whether a VM can be kept away from this Mac and the owner's home network. An
/// error says what is missing.
pub(crate) fn protection(tools: &Tools) -> Result<(), String> {
    let missing = |what: &str| Err(format!("{what}; run the install command again"));
    let help = |program: &str, args: &[&str]| {
        let run = std::process::Command::new(program)
            .args(args)
            .stdin(Stdio::null())
            .output();
        run.map(|o| String::from_utf8_lossy(&[o.stdout, o.stderr].concat()).into_owned())
    };
    match help(&tools.tart, &["run", "--help"]) {
        Err(_) => return missing("Tart is not installed"),
        Ok(text) if !text.contains("--net-softnet-block") => {
            return missing("Tart is older than 2.30 and cannot protect the home network");
        }
        Ok(_) => {}
    }
    match help(&tools.softnet, &["--help"]) {
        Err(_) => return missing("Softnet, which protects the home network, is not installed"),
        Ok(text) if !text.contains("@host") => {
            return missing("Softnet is older than 0.19 and cannot protect this Mac");
        }
        Ok(_) => {}
    }
    if has_root_rights(&tools.softnet) || sudo_without_password(tools) {
        return Ok(());
    }
    missing("Softnet, which protects the home network, has no administrator rights")
}

/// The same two ways that Tart itself knows.
fn sudo_without_password(tools: &Tools) -> bool {
    let Some(softnet) = find_program(&tools.softnet) else {
        return false;
    };
    let status = std::process::Command::new(&tools.sudo)
        .args(["-n".as_ref(), softnet.as_os_str(), "--help".as_ref()])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status();
    status.is_ok_and(|s| s.success())
}

fn has_root_rights(program: &str) -> bool {
    let file = find_program(program).and_then(|p| owner_and_mode(&p));
    file.is_some_and(|(uid, mode)| uid == 0 && mode & 0o4000 != 0)
}

/// The number of a file, folder or link on its disk.
#[cfg(unix)]
pub(crate) fn file_number(file: &Path) -> Option<u64> {
    use std::os::unix::fs::MetadataExt;
    Some(std::fs::symlink_metadata(file).ok()?.ino())
}

#[cfg(not(unix))]
pub(crate) fn file_number(_: &Path) -> Option<u64> {
    None
}

#[cfg(unix)]
fn owner_and_mode(file: &Path) -> Option<(u32, u32)> {
    use std::os::unix::fs::MetadataExt;
    let m = std::fs::metadata(file).ok()?;
    Some((m.uid(), m.mode()))
}

#[cfg(not(unix))]
fn owner_and_mode(_: &Path) -> Option<(u32, u32)> {
    None
}

fn find_program(name: &str) -> Option<PathBuf> {
    if name.contains('/') {
        return Some(PathBuf::from(name));
    }
    let path = std::env::var_os("PATH")?;
    std::env::split_paths(&path)
        .map(|dir| dir.join(name))
        .find(|p| p.is_file())
}

/// What the VM may not reach, for Softnet's `--block`: this Mac, and the networks
/// it is in. Softnet keeps private networks away by itself, so only the others
/// are named here.
pub(crate) async fn blocked(ifconfig: &str) -> Result<String, String> {
    let text = output(&mut Command::new(ifconfig), ASK).await?;
    let mut list = vec!["@host".to_string()];
    list.extend(public_networks(&text));
    Ok(list.join(","))
}

fn public_networks(ifconfig: &str) -> Vec<String> {
    let mut networks = Vec::new();
    for line in ifconfig.lines() {
        let words: Vec<&str> = line.split_whitespace().collect();
        let after = |name| {
            let at = words.iter().position(|w| *w == name)?;
            words.get(at + 1).copied()
        };
        let Some(address) = after("inet").and_then(|a| a.parse::<Ipv4Addr>().ok()) else {
            continue;
        };
        // An unknown mask blocks at least the address.
        let mask = after("netmask")
            .and_then(|m| u32::from_str_radix(m.trim_start_matches("0x"), 16).ok())
            .unwrap_or(u32::MAX);
        let shared = address.octets()[0] == 100 && address.octets()[1] & 0xc0 == 64;
        if address.is_private() || address.is_loopback() || address.is_link_local() || shared {
            continue;
        }
        let network = Ipv4Addr::from(u32::from(address) & mask);
        networks.push(format!("{network}/{}", mask.count_ones()));
    }
    networks.sort();
    networks.dedup();
    networks
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn free_space_is_read_from_df() {
        let mac = "Filesystem   1024-blocks      Used Available Capacity  Mounted on\n\
                   /dev/disk3s5   482797652 377487360  83886080    82%    /System/Volumes/Data\n";
        assert_eq!(available_gb(mac), Some(80));
        let spaces = "Filesystem 1024-blocks Used Available Capacity Mounted on\n\
                      my big disk 482797652 1 1048576 1% /Volumes/my big disk\n";
        assert_eq!(available_gb(spaces), Some(1));
        assert_eq!(available_gb("df: no such file"), None);
        assert_eq!(available_gb(""), None);
    }

    #[test]
    fn only_networks_that_softnet_would_allow_are_named() {
        let text = "lo0: flags=8049<UP> mtu 16384\n\
                    \tinet 127.0.0.1 netmask 0xff000000\n\
                    en0: flags=8863<UP> mtu 1500\n\
                    \tinet6 fe80::1%en0 prefixlen 64\n\
                    \tinet 192.168.1.20 netmask 0xffffff00 broadcast 192.168.1.255\n\
                    en1: flags=8863<UP> mtu 1500\n\
                    \tinet 203.0.113.77 netmask 0xffffffe0 broadcast 203.0.113.95\n\
                    utun3: flags=8051<UP> mtu 1380\n\
                    \tinet 100.100.1.2 --> 100.100.1.2 netmask 0xffffffff\n\
                    utun4: flags=8051<UP> mtu 1380\n\
                    \tinet 198.51.100.9 --> 198.51.100.10 netmask 0xffffffff\n";
        assert_eq!(
            public_networks(text),
            ["198.51.100.9/32", "203.0.113.64/27"]
        );
    }
}
