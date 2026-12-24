//! What this Mac offers for builds: free space, its tools, and the protection of the
//! owner's home network (ADR 0001, Addendum 12).

use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::{Mutex, PoisonError};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tokio::io::{AsyncRead, AsyncReadExt};
use tokio::process::{Child, Command};
use tokio::time::Instant;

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
/// How long the home's own address counts, and the pause after a question that failed.
const ADDRESS_LASTS: Duration = Duration::from_secs(600);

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
    /// The Mac's own Xcode.
    pub(crate) xcode: PathBuf,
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
            xcode: XCODE.into(),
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
        let mut command = self.tart(home);
        #[cfg(unix)]
        command.process_group(0);
        command
    }
}

/// Run a program to its end and return what it printed. An error is its last
/// line on the error stream. Neither can grow without end.
pub(crate) async fn output(command: &mut Command, limit: Duration) -> Result<String, String> {
    let program = name_of(command);
    command.stdin(Stdio::null()).kill_on_drop(true);
    let child = command.stdout(Stdio::piped()).stderr(Stdio::piped());
    let mut child = child.spawn().map_err(|e| format!("{program}: {e}"))?;
    let (out, err) = (child.stdout.take(), child.stderr.take());
    let run = async {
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

/// Space that the files below `dir` really take, in bytes.
pub(crate) fn taken(dir: &Path) -> u64 {
    let Ok(entries) = std::fs::read_dir(dir) else {
        return 0;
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
    let mut command = Command::new(&tools.caffeinate);
    // `-w` ends it with this program, however that ends.
    command.args(["-i", "-s", "-w", &std::process::id().to_string()]);
    command.stdin(Stdio::null()).stdout(Stdio::null());
    let child = command.stderr(Stdio::null()).kill_on_drop(true).spawn();
    if let Err(e) = &child {
        tracing::warn!(error = %e, "cannot keep this Mac awake");
    }
    child.ok()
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
    outside: Option<Ipv4Addr>,
    ports: bool,
) -> Result<Blocked, String> {
    let text = output(&mut Command::new(ifconfig), ASK).await?;
    let mut networks = public_networks(&text);
    // The router answers there, and what is open on it. The neighbours too: some lines
    // have a small network of their own.
    networks.extend(outside.map(|a| network(a, 24)));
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

/// Asks the service under which address it sees this home. A VM could reach the
/// home's router there, and what its owner has opened on it.
#[derive(Debug)]
pub(crate) struct Outside {
    /// `None` for a program that does not know the service.
    question: Option<String>,
    http: Option<reqwest::Client>,
    known: Mutex<(Option<Ipv4Addr>, Option<Instant>)>,
}

impl Outside {
    pub(crate) fn new(coordinator_url: Option<&str>) -> Self {
        let http = reqwest::Client::builder()
            .user_agent(concat!("iogridd/", env!("CARGO_PKG_VERSION")))
            // The way the traffic of a VM goes: IPv4, no proxy, a new connection.
            .local_address(std::net::IpAddr::from(Ipv4Addr::UNSPECIFIED))
            .no_proxy()
            .pool_max_idle_per_host(0)
            .timeout(ASK);
        let question = |url: &str| {
            let url = url.trim_end_matches('/');
            format!("{url}/api/v1/providers/address")
        };
        Self {
            question: coordinator_url.map(question),
            http: http.build().ok(),
            known: Mutex::default(),
        }
    }

    /// The last address that is known. An older service does not know the question.
    pub(crate) async fn address(&self) -> Option<Ipv4Addr> {
        let known = || self.known.lock().unwrap_or_else(PoisonError::into_inner);
        let (address, asked) = *known();
        if asked.is_some_and(|at| at.elapsed() < ADDRESS_LASTS) {
            return address;
        }
        let answer = self.ask().await;
        if let Err(why) = &answer {
            tracing::warn!(why, ?address, "cannot ask for the address of this home");
        }
        let address = answer.ok().or(address);
        *known() = (address, Some(Instant::now()));
        address
    }

    async fn ask(&self) -> Result<Ipv4Addr, String> {
        #[derive(Deserialize)]
        struct Answer {
            address: Ipv4Addr,
        }
        let (Some(question), Some(http)) = (&self.question, &self.http) else {
            return Err("the service is not known".into());
        };
        let answer = http.get(question).send().await;
        let answer = answer.and_then(reqwest::Response::error_for_status);
        let answer = answer.map_err(|e| e.to_string())?.json::<Answer>().await;
        let address = answer.map_err(|e| e.to_string())?.address;
        // Behind another router the service may see a private one.
        is_public(address)
            .then_some(address)
            .ok_or_else(|| format!("{address} is not a public address"))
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
