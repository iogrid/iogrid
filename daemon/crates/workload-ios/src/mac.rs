//! What this Mac offers for builds: free space, its tools, and the protection of the
//! owner's home network (ADR 0001, Addendum 12).

use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWriteExt};
use tokio::process::{Child, Command};

use crate::place::last_line;

/// Limit for a question to a program of macOS or to one of the tools.
pub(crate) const ASK: Duration = Duration::from_secs(20);
/// The folder of Tart and Softnet, the ones that the installer brings. It belongs to
/// root. A Tart of the owner is another one, which this program never uses.
pub const TOOLS: &str = "/usr/local/libexec/iogrid";
/// Where macOS has its own programs. What people install lies elsewhere, often in a folder of
/// their account, and nothing from there may run in the account of the service.
const OF_MACOS: &str = "/usr/bin:/bin:/usr/sbin:/sbin";
/// Where the Mac has its own Xcode.
const XCODE: &str = "/Applications/Xcode.app";
/// Older ones cannot do what this program asks of them.
const OLDEST_TART: Version = (2, 32, 0);
const OLDEST_SOFTNET: Version = (0, 23, 0);
/// The first Softnet that can refuse a port. It needs macOS 26.
const SOFTNET_WITH_PORTS: Version = (0, 25, 0);
/// Mail to other servers. Whoever sends spam from a home gets its line blocked.
const NO_MAIL: &str = "out proto tcp port 25";
/// Devices of the home listen to these groups.
const MULTICAST: &str = "224.0.0.0/4";

/// More than this is no answer to a question.
const MOST_OUTPUT: usize = 1024 * 1024;
/// So much of an error stream is kept, its end.
const LAST_WORDS: usize = 16 * 1024;

type Version = (u32, u32, u32);

/// The programs a build needs. A test puts its own in their place.
#[derive(Debug, Clone)]
pub(crate) struct Tools {
    pub(crate) tart: String,
    pub(crate) softnet: String,
    pub(crate) ifconfig: String,
    pub(crate) df: String,
    pub(crate) codesign: String,
    pub(crate) plutil: String,
    pub(crate) tmutil: String,
    pub(crate) caffeinate: String,
    pub(crate) pmset: String,
    pub(crate) ioreg: String,
    pub(crate) arch: String,
    pub(crate) sysctl: String,
    pub(crate) scutil: String,
    /// The Rosetta that macOS lends to a machine with Linux.
    pub(crate) rosetta: PathBuf,
    /// The Mac's own Xcode.
    pub(crate) xcode: PathBuf,
    /// See [`crate::ended::REPORTS`].
    pub(crate) reports: PathBuf,
    /// The user who has to own the tools: root. `None` asks for nothing.
    pub(crate) owner: Option<u32>,
}

impl Default for Tools {
    fn default() -> Self {
        // The stand-ins of a test are in its PATH.
        let stand_in = cfg!(feature = "stand-in-mac");
        let program = |folder: &str, name: &str| {
            if stand_in {
                name.to_string()
            } else {
                format!("{folder}/{name}")
            }
        };
        Self {
            tart: if stand_in {
                "tart".into()
            } else {
                format!("{TOOLS}/tart.app/Contents/MacOS/tart")
            },
            softnet: program(TOOLS, "softnet"),
            ifconfig: program("/sbin", "ifconfig"),
            df: program("/bin", "df"),
            codesign: program("/usr/bin", "codesign"),
            plutil: program("/usr/bin", "plutil"),
            tmutil: program("/usr/bin", "tmutil"),
            caffeinate: program("/usr/bin", "caffeinate"),
            pmset: program("/usr/bin", "pmset"),
            ioreg: program("/usr/sbin", "ioreg"),
            arch: program("/usr/bin", "arch"),
            sysctl: program("/usr/sbin", "sysctl"),
            scutil: program("/usr/sbin", "scutil"),
            rosetta: "/Library/Apple/usr/libexec/oah/RosettaLinux/rosetta".into(),
            xcode: XCODE.into(),
            reports: crate::ended::REPORTS.into(),
            owner: (!stand_in).then_some(0),
        }
    }
}

impl Tools {
    /// Tart with its VMs in `home`. It finds Softnet and `diskutil` through the PATH.
    pub(crate) fn tart(&self, home: &Path) -> Command {
        let mut command = Command::new(&self.tart);
        command.env("TART_HOME", home);
        // Else Tart deletes images when it needs space.
        command.env("TART_NO_AUTO_PRUNE", "1");
        if let Some(folder) = Path::new(&self.softnet).parent().filter(|f| f.is_dir()) {
            command.env("PATH", format!("{}:{OF_MACOS}", folder.display()));
        }
        command
    }

    /// The same as a child of this program. Ctrl-C is for this program only: Tart would
    /// throw a half download away. A process that launchd has started leads a session and
    /// can form no group, so what becomes Tart itself takes [`Self::tart`].
    pub(crate) fn tart_child(&self, home: &Path) -> Command {
        #[cfg_attr(not(unix), allow(unused_mut))]
        let mut command = self.tart(home);
        #[cfg(unix)]
        command.process_group(0);
        command
    }
}

/// Run a program to its end and return what it printed. An error is its last
/// line on the error stream. Neither can grow without end.
pub(crate) async fn output(command: &mut Command, limit: Duration) -> Result<String, String> {
    answer(command, "", limit).await
}

/// The same for a program that reads its question, a short one.
async fn answer(command: &mut Command, question: &str, limit: Duration) -> Result<String, String> {
    let program = name_of(command);
    let asked = if question.is_empty() {
        Stdio::null()
    } else {
        Stdio::piped()
    };
    command.stdin(asked).kill_on_drop(true);
    let child = command.stdout(Stdio::piped()).stderr(Stdio::piped());
    let mut child = child.spawn().map_err(|e| format!("{program}: {e}"))?;
    let (out, err) = (child.stdout.take(), child.stderr.take());
    let asks = child.stdin.take();
    let run = async {
        if let Some(mut asks) = asks {
            let asked = asks.write_all(question.as_bytes()).await;
            asked.map_err(|e| e.to_string())?;
        }
        let (out, err) = tokio::try_join!(all_of(out), async { Ok(end_of(err).await) })?;
        let status = child.wait().await.map_err(|e| e.to_string())?;
        if status.success() {
            return Ok(String::from_utf8_lossy(&out).into_owned());
        }
        Err(format!("{status}; {}", last_line(&err)))
    };
    match tokio::time::timeout(limit, run).await {
        Ok(answer) => answer.map_err(|e| format!("{program}: {e}")),
        Err(_) => Err(format!(
            "{program} did not end within {} s",
            limit.as_secs()
        )),
    }
}

/// Whether a program ends well. What it prints is not even read: a customer's
/// build may be the one that writes it.
pub(crate) async fn succeeds(command: &mut Command, limit: Duration) -> bool {
    command.stdin(Stdio::null()).kill_on_drop(true);
    let child = command.stdout(Stdio::null()).stderr(Stdio::null());
    match tokio::time::timeout(limit, child.status()).await {
        Ok(Ok(status)) => status.success(),
        _ => false,
    }
}

pub(crate) fn name_of(command: &Command) -> String {
    let program = command.as_std().get_program();
    program.to_string_lossy().into_owned()
}

async fn all_of(stream: Option<impl AsyncRead + Unpin>) -> Result<Vec<u8>, String> {
    let mut all = Vec::new();
    if let Some(stream) = stream {
        let mut stream = stream.take(MOST_OUTPUT as u64 + 1);
        let read = stream.read_to_end(&mut all).await;
        read.map_err(|e| e.to_string())?;
    }
    if all.len() > MOST_OUTPUT {
        return Err("it prints without end".into());
    }
    Ok(all)
}

/// Read a stream to its end and keep only its last words.
pub(crate) async fn end_of(stream: Option<impl AsyncRead + Unpin>) -> Vec<u8> {
    let mut kept = Vec::new();
    listen(stream, |new| keep_end(&mut kept, new)).await;
    kept
}

/// Pass on what comes until the stream ends.
pub(crate) async fn listen(stream: Option<impl AsyncRead + Unpin>, mut take: impl FnMut(&[u8])) {
    if let Some(mut stream) = stream {
        let mut chunk = [0; 8 * 1024];
        while let Ok(n @ 1..) = stream.read(&mut chunk).await {
            take(&chunk[..n]);
        }
    }
}

/// Append to the last words of a program.
pub(crate) fn keep_end(kept: &mut Vec<u8>, new: &[u8]) {
    kept.extend_from_slice(new);
    let over = kept.len().saturating_sub(LAST_WORDS);
    kept.drain(..over);
}

/// Free space for `dir` in GB.
pub(crate) async fn free_gb(df: &str, dir: &Path, limit: Duration) -> Result<u64, String> {
    // `dir` may not exist yet.
    let there = dir.ancestors().find(|d| d.exists()).unwrap_or(dir);
    let text = output(Command::new(df).arg("-Pk").arg(there), limit).await?;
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

/// Space that the files below `dir` really take, in bytes, or that one file.
pub(crate) fn taken(dir: &Path) -> u64 {
    let Ok(entries) = std::fs::read_dir(dir) else {
        return dir.symlink_metadata().map_or(0, |m| blocks(&m) * 512);
    };
    let one = |entry: std::fs::DirEntry| match entry.metadata() {
        Ok(m) if m.is_dir() => taken(&entry.path()),
        Ok(m) => blocks(&m) * 512,
        Err(_) => 0,
    };
    entries.flatten().map(one).sum()
}

#[cfg(unix)]
fn blocks(file: &std::fs::Metadata) -> u64 {
    std::os::unix::fs::MetadataExt::blocks(file)
}

#[cfg(not(unix))]
fn blocks(file: &std::fs::Metadata) -> u64 {
    file.len().div_ceil(512)
}

/// Keeps the Mac awake until it is dropped: a sleep ends downloads and builds. On
/// battery a laptop sleeps all the same when its lid is closed.
pub(crate) fn awake(tools: &Tools) -> Option<Child> {
    caffeinate(tools, &["-i", "-s"])
}

/// The same while the Mac only waits for work: on mains power alone, so that a laptop on its
/// battery sleeps as its owner is used to. The screen goes dark in both cases.
pub(crate) fn awake_on_mains(tools: &Tools) -> Option<Child> {
    caffeinate(tools, &["-s"])
}

/// Whether this Mac is awake for a minute only: it runs on its battery with the lid closed,
/// where nothing holds it, and macOS wakes it now and then for mail and updates. No answer
/// keeps nothing back.
pub(crate) async fn only_dozes(tools: &Tools) -> bool {
    let power = output(Command::new(&tools.pmset).args(["-g", "ps"]), ASK).await;
    if !power.is_ok_and(|said| said.contains("'Battery Power'")) {
        return false;
    }
    let ask = ["-r", "-k", "AppleClamshellState", "-d", "1"];
    let lid = output(Command::new(&tools.ioreg).args(ask), ASK).await;
    lid.is_ok_and(|said| said.contains("\"AppleClamshellState\" = Yes"))
}

/// Whether the owner has ioGrid's VPN on. Its firewall refuses all that a virtual machine sends. The
/// service of the VPN holds this entry (`names` in `vpn/computer/system_darwin.go`), and macOS takes
/// it away when that one ends. No answer keeps nothing back.
pub(crate) async fn has_vpn(tools: &Tools) -> bool {
    let question = "show State:/Network/Service/io.iogrid.vpn/DNS\n";
    let said = answer(&mut Command::new(&tools.scutil), question, ASK).await;
    said.is_ok_and(|said| said.contains("ServerAddresses"))
}

fn caffeinate(tools: &Tools, how: &[&str]) -> Option<Child> {
    let mut command = Command::new(&tools.caffeinate);
    // `-w` ends it with this program, however that ends.
    command
        .args(how)
        .args(["-w", &std::process::id().to_string()]);
    command.stdin(Stdio::null()).stdout(Stdio::null());
    let child = command.stderr(Stdio::null()).kill_on_drop(true).spawn();
    if let Err(e) = &child {
        tracing::warn!(error = %e, "cannot keep this Mac awake");
    }
    child.ok()
}

/// Whether this Mac lends Apple's Rosetta to a machine with Linux. The file is what the
/// machine gets. Should another macOS have it elsewhere, one that runs programs for Intel has
/// it too.
pub(crate) async fn has_rosetta(tools: &Tools) -> bool {
    let mut intel = Command::new(&tools.arch);
    tools.rosetta.exists() || succeeds(intel.args(["-x86_64", "/usr/bin/true"]), ASK).await
}

/// Whether macOS says that it is short of memory: 1 is normal, 2 a warning, and 4 the last one.
/// No answer keeps nothing back.
pub(crate) async fn is_short_of_memory(tools: &Tools) -> bool {
    let ask = ["-n", "kern.memorystatus_vm_pressure_level"];
    let said = output(Command::new(&tools.sysctl).args(ask), ASK).await;
    match said.as_ref().map(|level| level.trim().parse::<u32>()) {
        Ok(Ok(level)) => level > 1,
        _ => {
            tracing::debug!(?said, "macOS does not say whether it is short of memory");
            false
        }
    }
}

/// Whether a VM can be kept away from this Mac and the owner's home network, as
/// far as the files of the tools show it. An error says what is missing.
pub(crate) fn protection(tools: &Tools) -> Result<(), String> {
    let missing = |what: &str| Err(format!("{what}; run the install command again"));
    if find_program(&tools.tart).is_none_or(|p| !p.exists()) {
        return missing("Tart, which runs the virtual machines, is not installed");
    }
    let Some(softnet) = find_program(&tools.softnet).filter(|p| p.exists()) else {
        return missing("Softnet, which protects the home network, is not installed");
    };
    let Some(owner) = tools.owner else {
        return Ok(());
    };
    // With the rights of root it must be a file that only root can replace.
    let folder = softnet.parent().and_then(owner_and_mode);
    let of_root = |file: Option<(u32, u32)>| {
        file.is_some_and(|(uid, mode)| uid == owner && mode & 0o022 == 0)
    };
    let file = owner_and_mode(&softnet);
    if !of_root(folder) || !of_root(file) {
        return missing("Softnet, which protects the home network, could be replaced by others");
    }
    if file.is_none_or(|(_, mode)| mode & 0o4000 == 0) {
        return missing("Softnet, which protects the home network, has no administrator rights");
    }
    Ok(())
}

/// The versions of the tools: too old ones cannot protect the home network. Returns
/// whether Softnet can refuse a port.
pub(crate) async fn versions(tools: &Tools) -> Result<bool, String> {
    let of = |program: &str| {
        let mut command = Command::new(program);
        command.arg("--version");
        async move { output(&mut command, ASK).await.map(|text| version(&text)) }
    };
    let (tart, softnet) = tokio::try_join!(of(&tools.tart), of(&tools.softnet))?;
    for (name, found, oldest) in [
        ("Tart", tart, OLDEST_TART),
        ("Softnet", softnet, OLDEST_SOFTNET),
    ] {
        if found < Some(oldest) {
            return Err(format!(
                "{name} is older than {}.{} and cannot protect the home network; run the \
                 install command again",
                oldest.0, oldest.1
            ));
        }
    }
    Ok(softnet >= Some(SOFTNET_WITH_PORTS))
}

/// The first word in `text` that is a version. Tart says `2.32.1`, and Softnet says
/// `softnet 0.25.0-f9bdedb`.
fn version(text: &str) -> Option<Version> {
    let read = |word: &str| {
        let word = word.split('-').next()?;
        let mut parts = word.split('.').map(|p| p.parse().ok());
        let version = (parts.next()??, parts.next()??, parts.next()??);
        parts.next().is_none().then_some(version)
    };
    text.split_whitespace().find_map(read)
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

/// An IPv4 network: its address and the length of the prefix.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub(crate) struct Network(Ipv4Addr, u32);

impl std::fmt::Display for Network {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}/{}", self.0, self.1)
    }
}

/// What a VM may not reach: this Mac, the networks it is in, the home's own address
/// outside, the groups of its devices, and mail servers. Softnet keeps private networks
/// away by itself, so only the others are here. As text it is Softnet's `--block`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Blocked {
    networks: Vec<Network>,
    /// This Softnet can refuse a port.
    ports: bool,
}

impl std::fmt::Display for Blocked {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "@host,{MULTICAST}")?;
        for network in &self.networks {
            write!(f, ",{network}")?;
        }
        if self.ports {
            write!(f, ",{NO_MAIL}")?;
        }
        Ok(())
    }
}

impl Blocked {
    /// For a machine without any network.
    pub(crate) fn everything() -> Self {
        Self {
            networks: vec![Network(Ipv4Addr::UNSPECIFIED, 0)],
            ports: false,
        }
    }

    pub(crate) fn covers(&self, address: Ipv4Addr) -> bool {
        self.networks.iter().any(|n| network(address, n.1) == *n)
    }

    /// For one that comes from outside.
    pub(crate) fn check(&self) -> Result<(), String> {
        match self.networks.iter().find(|n| n.1 > 32) {
            Some(wrong) => Err(format!("{wrong} is no network")),
            None => Ok(()),
        }
    }
}

/// What a VM may not reach from this Mac now.
pub(crate) async fn blocked(
    ifconfig: &str,
    outside: &[Ipv4Addr],
    ports: bool,
) -> Result<Blocked, String> {
    let text = output(&mut Command::new(ifconfig), ASK).await?;
    let mut networks = public_networks(&text);
    // The router answers there, and what is open on it. The neighbours too: some lines
    // have a small network of their own.
    networks.extend(outside.iter().map(|a| network(*a, 24)));
    networks.sort();
    networks.dedup();
    Ok(Blocked { networks, ports })
}

fn network(address: Ipv4Addr, prefix: u32) -> Network {
    let mask = u32::MAX.checked_shl(32 - prefix).unwrap_or(0);
    Network(Ipv4Addr::from(u32::from(address) & mask), prefix)
}

fn public_networks(ifconfig: &str) -> Vec<Network> {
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
        if is_public(address) {
            networks.push(network(address, mask.count_ones()));
        }
    }
    networks
}

fn is_public(address: Ipv4Addr) -> bool {
    let shared = address.octets()[0] == 100 && address.octets()[1] & 0xc0 == 64;
    !(address.is_private()
        || address.is_loopback()
        || address.is_link_local()
        || address.is_unspecified()
        || shared)
}

/// The addresses, or why they are not known.
type Known = Result<Vec<Ipv4Addr>, String>;

/// Tells under which addresses the internet sees this home. A VM could reach the home's
/// router there, and what its owner has opened on it.
#[derive(Clone)]
pub(crate) struct Outside {
    ask: Arc<dyn Fn() -> Known + Send + Sync>,
    /// No build runs while they are not known.
    pub(crate) needed: bool,
}

impl Outside {
    pub(crate) fn new(ask: impl Fn() -> Known + Send + Sync + 'static) -> Self {
        Self {
            ask: Arc::new(ask),
            needed: true,
        }
    }

    pub(crate) fn addresses(&self) -> Known {
        (self.ask)().map_err(|why| {
            format!(
                "the ioGrid server does not tell the address of this home on the internet: {why}"
            )
        })
    }

    /// What is closed to a build that begins now.
    pub(crate) fn for_a_build(&self) -> Known {
        match self.addresses() {
            Err(why) if self.needed => Err(format!("a build must not reach this home, and {why}")),
            known => Ok(known.unwrap_or_default()),
        }
    }
}

impl std::fmt::Debug for Outside {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let mut outside = f.debug_struct("Outside");
        outside.field("addresses", &self.addresses());
        outside.field("needed", &self.needed).finish()
    }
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
            [
                Network(Ipv4Addr::new(203, 0, 113, 64), 27),
                Network(Ipv4Addr::new(198, 51, 100, 9), 32)
            ]
        );
        let of = |prefix| network(Ipv4Addr::new(198, 51, 100, 9), prefix).to_string();
        assert_eq!(
            (of(24), of(0)),
            ("198.51.100.0/24".into(), "0.0.0.0/0".into())
        );
    }

    // It looks there for Softnet and for `diskutil`.
    #[test]
    fn tart_looks_for_programs_only_beside_it_and_in_macos() {
        let dir = tempfile::tempdir().unwrap();
        let tools = Tools {
            softnet: dir.path().join("softnet").display().to_string(),
            ..Tools::default()
        };
        let tart = tools.tart(Path::new("/x"));
        let mut set = tart.as_std().get_envs();
        let path = set.find_map(|(name, value)| (name == "PATH").then_some(value?));
        let expected = format!("{}:/usr/bin:/bin:/usr/sbin:/sbin", dir.path().display());
        assert_eq!(path.unwrap(), expected.as_str());
    }

    #[test]
    fn a_version_is_read_from_what_a_program_says() {
        assert_eq!(version("2.32.1\n"), Some((2, 32, 1)));
        let softnet = version("softnet 0.25.0-f9bdedb\n");
        assert_eq!(softnet, Some((0, 25, 0)));
        assert!(softnet >= Some(SOFTNET_WITH_PORTS));
        assert!(version("softnet 0.9.1-0000000") < Some(OLDEST_SOFTNET));
        assert_eq!(version("SNAPSHOT 1.2"), None);
        assert!(version("") < Some(OLDEST_SOFTNET));
    }

    #[cfg(unix)]
    #[tokio::test]
    async fn a_program_that_prints_without_end_is_stopped() {
        let shell = |script: &str| {
            let mut c = Command::new("/bin/sh");
            c.args(["-c", script]);
            c
        };
        let minute = Duration::from_secs(60);
        // It gets no further than the bound, so `head` does not come to its end.
        let folder = tempfile::tempdir().unwrap();
        let end = folder.path().join("end");
        let script = format!("head -c 50000000 /dev/zero && : > '{}'", end.display());
        let flood = output(&mut shell(&script), minute).await;
        assert!(flood.unwrap_err().contains("without end"));
        assert!(!end.exists());
        // Only the end of an error stream is kept, and it is the last line of it.
        let script = "head -c 50000000 /dev/zero >&2; echo; echo why >&2; exit 3";
        let failed = output(&mut shell(script), minute).await.unwrap_err();
        assert!(failed.ends_with("why") && failed.len() < 20_000);
        let mut kept = vec![b'x'; LAST_WORDS];
        keep_end(&mut kept, b"the end");
        assert!(kept.len() == LAST_WORDS && kept.ends_with(b"the end"));
        // And of a guest that answers a question nothing at all.
        assert!(succeeds(&mut shell("head -c 50000000 /dev/zero"), minute).await);
        assert!(!succeeds(&mut shell("exit 1"), minute).await);
        assert!(!succeeds(&mut shell("sleep 60"), Duration::from_millis(100)).await);
    }
}
