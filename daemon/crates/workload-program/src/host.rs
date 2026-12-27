//! The service of root that has the place on Linux (`iogridd place-host`): it starts our containerd, makes the
//! network that leads nowhere, and answers the program of ioGrid over a socket. On the internet it asks the
//! registries that the images are in, and before that ioGrid's server which address this home has, for no
//! registry may lead there.
//!
//! The programs of all customers here live and die with this service. So a fault in the work for one of them
//! ends that work and nothing else, and for that the program has to be built with `panic = "unwind"`.

use std::fs;
use std::io;
use std::net::Ipv4Addr;
use std::os::unix::fs::MetadataExt;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::Arc;
use std::time::Duration;

use iogrid_routing::EgressGuard;
use tokio::net::UnixStream;
use tokio::process::{Child, Command};
use tokio::signal::unix::{signal, SignalKind};

use crate::gvisor::{make_room, own_group, Gvisor, Settings};
use crate::place::Place;
use crate::socket::{listen, serve};

const _: () = assert!(
    cfg!(panic = "unwind"),
    "one fault would end the programs of all customers on a computer"
);

/// The folder in memory. The unit makes it.
pub const RUN: &str = "/run/iogrid-programs";
/// Images and what programs write. The installer makes it.
pub const DISK: &str = "/var/lib/iogrid-programs";
/// gVisor and containerd, of root.
pub const TOOLS: &str = "/usr/local/lib/iogrid-programs";
/// Where the program of ioGrid finds the place.
pub const SOCKET: &str = "/run/iogrid-programs/place.sock";
/// The network that leads nowhere.
const NETWORK: &str = "iogrid-programs";

/// Only images. Nothing of Kubernetes, and nothing of a containerd that the owner has himself: without the empty
/// list it would read his /etc/containerd/conf.d, and the last two know folders in his /opt.
const CONTAINERD: &str = r#"version = 3
imports = []
disabled_plugins = [
  "io.containerd.grpc.v1.cri",
  "io.containerd.cri.v1.images",
  "io.containerd.cri.v1.runtime",
  "io.containerd.nri.v1.nri",
  "io.containerd.internal.v1.opt",
  "io.containerd.image-verifier.v1.bindir",
]
"#;

/// Where it works. A trial has its own folders.
#[derive(Debug, Clone)]
pub struct Host {
    /// See [`TOOLS`].
    pub tools: PathBuf,
    /// See [`DISK`].
    pub disk: PathBuf,
    /// See [`RUN`].
    pub run: PathBuf,
    /// The account of the program of ioGrid, the only one beside root that may ask.
    pub account: String,
    /// ioGrid's server, which sees this home from outside.
    pub server: String,
    /// One more address of this home that the owner has named.
    pub public_ip: Option<Ipv4Addr>,
}

impl Host {
    /// Works until somebody ends it. An error is one sentence.
    pub async fn work(self) -> Result<(), String> {
        if fs::metadata("/proc/self").map(|m| m.uid()).ok() != Some(0) {
            return Err("The part for programs has to be started by root.".into());
        }
        let missing = ["runsc", "ctr", "containerd"]
            .into_iter()
            .find(|t| !self.tools.join(t).is_file());
        if let Some(tool) = missing {
            return Err(format!(
                "{tool} is missing in {}. Please run the install command again.",
                self.tools.display()
            ));
        }
        let (user, group) = person(&self.account)
            .ok_or_else(|| format!("There is no account {} on this computer.", self.account))?;
        let groups = Path::new("/sys/fs/cgroup");
        let own = own_group(groups).and_then(|own| make_room(&own).map(|()| own));
        let own =
            own.map_err(|e| format!("This system cannot hold programs to their limits: {e}"))?;
        no_network().await?;

        let settings = Settings::of_the_service(&self.tools, &self.disk, &self.run, own);
        let mut containerd = self.containerd().map_err(|e| format!("containerd: {e}"))?;
        for _ in 0..300 {
            if UnixStream::connect(&settings.containerd).await.is_ok() {
                break;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        // What is fetched for a customer needs no yes to the use of the line: that is about their traffic.
        let home = EgressGuard::new(&self.server, self.public_ip);
        home.share(true);
        let place = Arc::new(Gvisor::new(settings, Arc::new(home))?);
        for card in place.cards().await.unwrap_or_default() {
            tracing::info!(
                name = card.name,
                driver = card.driver,
                cannot = card.cannot,
                "a graphics card"
            );
        }
        let socket = self.run.join("place.sock");
        let listener = listen(&socket, group).map_err(|e| format!("{}: {e}", socket.display()))?;
        tracing::info!(socket = %socket.display(), "programs can run on this computer");

        let mut term = signal(SignalKind::terminate()).map_err(|e| e.to_string())?;
        let mut interrupt = signal(SignalKind::interrupt()).map_err(|e| e.to_string())?;
        let why = tokio::select! {
            _ = term.recv() => Ok(()),
            _ = interrupt.recv() => Ok(()),
            status = containerd.wait() => Err(format!("containerd has ended: {status:?}")),
            e = serve(listener, Arc::clone(&place), vec![0, user]) => Err(format!("{}: {e}", socket.display())),
        };
        // While containerd is there. What does not go now goes at the next start.
        if why.is_ok() {
            for run in place.leftovers().await.unwrap_or_default() {
                if let Err(e) = place.clean(&run).await {
                    tracing::warn!(%run, error = %e, "a program is not cleaned away yet");
                }
            }
        }
        let _ = fs::remove_file(&socket);
        if let Some(pid) = containerd
            .id()
            .and_then(|id| rustix::process::Pid::from_raw(id as i32))
        {
            let _ = rustix::process::kill_process(pid, rustix::process::Signal::TERM);
            let _ = tokio::time::timeout(Duration::from_secs(10), containerd.wait()).await;
        }
        why
    }

    pub(crate) fn containerd(&self) -> io::Result<Child> {
        let config = self.run.join("containerd.toml");
        fs::write(&config, CONTAINERD)?;
        let _ = fs::remove_file(self.run.join("containerd.sock"));
        Command::new(self.tools.join("containerd"))
            .arg("--config")
            .arg(config)
            .arg("--address")
            .arg(self.run.join("containerd.sock"))
            .arg("--root")
            .arg(self.disk.join("containerd"))
            .arg("--state")
            .arg(self.run.join("containerd"))
            .arg("--log-level=warn")
            .env_clear()
            .env("PATH", "/usr/sbin:/usr/bin:/sbin:/bin")
            .stdin(Stdio::null())
            .kill_on_drop(true)
            .spawn()
    }
}

/// Number and group of an account of this computer.
fn person(name: &str) -> Option<(u32, u32)> {
    let all = fs::read_to_string("/etc/passwd").ok()?;
    let line = all.lines().find(|l| l.split(':').next() == Some(name))?;
    let part: Vec<&str> = line.split(':').collect();
    Some((part.get(2)?.parse().ok()?, part.get(3)?.parse().ok()?))
}

/// Of the package iproute2; the same path on every system that has systemd.
pub const IP: &str = "/sbin/ip";

/// Makes the network that leads nowhere: its own loopback and no more. Without that one gVisor would take no
/// request in.
async fn no_network() -> Result<(), String> {
    let ip = |words: &'static [&'static str]| async move {
        let done = Command::new(IP)
            .args(words)
            .stdin(Stdio::null())
            .output()
            .await;
        let done = done.map_err(|e| format!("The program ip is missing on this computer: {e}"))?;
        if done.status.success() {
            Ok(())
        } else {
            Err(format!(
                "ip {}: {}",
                words.join(" "),
                String::from_utf8_lossy(&done.stderr).trim()
            ))
        }
    };
    // One from before may be only a name, without a network behind it.
    let _ = ip(&["netns", "delete", NETWORK]).await;
    ip(&["netns", "add", NETWORK]).await?;
    ip(&["-n", NETWORK, "link", "set", "lo", "up"]).await
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_account_is_found_by_its_whole_name() {
        assert_eq!(person("root"), Some((0, 0)));
        assert_eq!(person("roo"), None);
        assert_eq!(person(""), None);
    }

    #[tokio::test]
    async fn without_root_it_says_so() {
        if fs::metadata("/proc/self").unwrap().uid() == 0 {
            return;
        }
        let host = Host {
            tools: TOOLS.into(),
            disk: DISK.into(),
            run: RUN.into(),
            account: "nobody".into(),
            server: String::new(),
            public_ip: None,
        };
        assert!(host.work().await.unwrap_err().contains("root"));
    }
}
