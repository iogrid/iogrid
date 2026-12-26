//! Gets the tools for virtual machines once the owner has said yes.
//!
//! Tart, Softnet and, for Android, Apple's Rosetta belong to root, and iogridd is not root.
//! So there is a third service beside it, `org.iogrid.tools`: launchd listens to its socket
//! and starts `iogridd tools-host` as root for each connection. That knows the three words of
//! [`Order`] and nothing else, and what it does is the part `vm-tools` of
//! `installer/install.sh`, which this program carries with it: the installer gets the same
//! tools in the same way, with the same fixed versions and checksums.

use std::path::Path;

use serde::{Deserialize, Serialize};

use crate::{mac, HostTools, RunnerChoice, RunnerKind, Settings};

/// Where launchd listens. Only the account of the service may connect.
/// `installer/install.sh` has it too.
pub(crate) const SOCKET: &str = "/Library/Application Support/iogrid/tools.sock";

/// What root does.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Order {
    /// Fetch Tart and Softnet, if they are not here in the right version.
    Put,
    /// The same, and Rosetta.
    PutWithRosetta,
    /// Delete Tart and Softnet: the owner has switched off all that needs them.
    Remove,
}

/// Let root delete them.
pub(crate) async fn remove() -> Result<(), String> {
    ask(Path::new(SOCKET), Order::Remove).await
}

/// The last line of the answer. Before it come the words of the installer.
#[cfg_attr(not(unix), allow(dead_code))]
#[derive(Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct End {
    done: bool,
}

impl Settings {
    /// What this Mac needs from root for the choice of its owner. `None`: nothing, or it can
    /// do nothing with it.
    pub async fn missing(&self, choice: RunnerChoice) -> Option<Order> {
        let plan = choice.with_android(self.android, HostTools::detect());
        if !matches!(plan, Ok((RunnerKind::Tart, _))) || self.host.most_vms().is_err() {
            return None;
        }
        self.missing_now().await.err().map(|(order, _)| order)
    }

    /// The order for it, and why.
    async fn missing_now(&self) -> Result<(), (Order, String)> {
        if self.android && !mac::has_rosetta(&self.tools).await {
            return Err((Order::PutWithRosetta, "Apple's Rosetta is not here".into()));
        }
        mac::protection(&self.tools).map_err(|why| (Order::Put, why))
    }

    /// Let root do it. An error says why it did not work.
    pub async fn get_tools(&self, order: Order) -> Result<(), String> {
        ask(Path::new(SOCKET), order).await?;
        self.missing_now().await.map_err(|(_, why)| why)
    }
}

#[cfg(unix)]
pub(crate) use unix::*;

#[cfg(unix)]
mod unix {
    use std::io::{self, BufRead, Read, Write};
    use std::os::fd::{AsFd, OwnedFd};
    use std::os::unix::net::UnixStream;
    use std::process::{Command, Stdio};
    use std::time::Duration;

    use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};

    use super::*;

    /// The installer of this version.
    const INSTALLER: &str = include_str!("../../../../installer/install.sh");
    /// An order is never longer.
    const LONGEST: u64 = 1024;
    const ORDER_LIMIT: Duration = Duration::from_secs(10);
    /// 40 MB over a slow line, and Rosetta from Apple.
    const LIMIT: Duration = Duration::from_secs(30 * 60);

    /// Ask root, and return its last words if it did not work.
    pub(super) async fn ask(socket: &Path, order: Order) -> Result<(), String> {
        let connection = tokio::net::UnixStream::connect(socket).await.map_err(|_| {
            "the service that gets the tools for virtual machines is not here; run the install \
             command again"
                .to_string()
        })?;
        talk(connection, order).await
    }

    pub(super) async fn talk(
        connection: tokio::net::UnixStream,
        order: Order,
    ) -> Result<(), String> {
        let mut last = String::new();
        let work = async {
            let mut connection = BufReader::new(connection);
            let order = serde_json::to_string(&order)? + "\n";
            connection.get_mut().write_all(order.as_bytes()).await?;
            let mut lines = connection.lines();
            while let Some(line) = lines.next_line().await? {
                if let Ok(End { done }) = serde_json::from_str(&line) {
                    return Ok(done);
                }
                tracing::info!(line, "the tools for virtual machines");
                let words = line.trim_start_matches("[iogrid] ").trim();
                if !words.is_empty() {
                    last = words.to_string();
                }
            }
            io::Result::Ok(false)
        };
        match tokio::time::timeout(LIMIT, work).await {
            Ok(Ok(true)) => Ok(()),
            Ok(Ok(false)) if !last.is_empty() => Err(last),
            Ok(Ok(false)) => Err("it ended without a word".into()),
            Ok(Err(e)) => Err(e.to_string()),
            Err(_) => Err(format!("it took too long; the last word was: {last}")),
        }
    }

    /// Take one order from the standard input and do it. Whoever asked reads the words.
    pub(crate) fn serve(shell: &mut Command) {
        let Ok(connection) = io::stdin().as_fd().try_clone_to_owned() else {
            return;
        };
        let connection = UnixStream::from(connection);
        let done = match read_order(&connection) {
            Ok(order) => run(shell, order, &connection),
            Err(e) => Err(e),
        };
        if let Err(e) = &done {
            let _ = writeln!(&connection, "{e}");
        }
        let end = End {
            done: done.unwrap_or(false),
        };
        let _ = writeln!(
            &connection,
            "{}",
            serde_json::to_string(&end).unwrap_or_default()
        );
    }

    fn read_order(connection: &UnixStream) -> io::Result<Order> {
        connection.set_nonblocking(false)?;
        connection.set_read_timeout(Some(ORDER_LIMIT))?;
        let mut line = String::new();
        io::BufReader::new(connection.take(LONGEST)).read_line(&mut line)?;
        Ok(serde_json::from_str(&line)?)
    }

    /// `sh -s vm-tools <word>`, with the installer on its standard input.
    fn run(shell: &mut Command, order: Order, connection: &UnixStream) -> io::Result<bool> {
        shell.args(["-s", "vm-tools"]);
        shell.arg(match order {
            Order::Put => "put",
            Order::PutWithRosetta => "put-with-rosetta",
            Order::Remove => "remove",
        });
        // Nothing of launchd or of whoever asks gets in, only what root has everywhere.
        shell.env_clear();
        shell.env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin");
        shell.current_dir("/");
        let mut child = shell
            .stdin(Stdio::piped())
            .stdout(OwnedFd::from(connection.try_clone()?))
            .stderr(OwnedFd::from(connection.try_clone()?))
            .spawn()?;
        if let Some(mut to) = child.stdin.take() {
            to.write_all(INSTALLER.as_bytes())?;
        }
        Ok(child.wait()?.success())
    }
}

#[cfg(not(unix))]
async fn ask(_: &Path, _: Order) -> Result<(), String> {
    Err("virtual machines with macOS need a Mac".into())
}

#[cfg(all(test, unix))]
mod tests {
    use std::os::fd::OwnedFd;
    use std::os::unix::net::UnixStream;
    use std::process::{Command, Stdio};

    use super::*;

    /// What launchd starts, with a shell that is none of root's: it says what it got.
    #[test]
    #[ignore = "another test starts it"]
    fn the_host() {
        let mut shell = Command::new("/bin/sh");
        // The first script counts, and it reads the installer.
        shell.args(["-c", &std::env::var("WHAT").unwrap(), "sh"]);
        serve(&mut shell);
        std::process::exit(0);
    }

    fn host(what: &str) -> (UnixStream, std::process::Child) {
        let (ours, theirs) = UnixStream::pair().unwrap();
        let child = Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "tools_job::tests::the_host", "--ignored"])
            .args(["--nocapture", "--test-threads=1"])
            .env("WHAT", what)
            .stdin(OwnedFd::from(theirs))
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .unwrap();
        (ours, child)
    }

    async fn order(what: &str, order: Order) -> Result<(), String> {
        let (ours, mut child) = host(what);
        ours.set_nonblocking(true).unwrap();
        let said = talk(tokio::net::UnixStream::from_std(ours).unwrap(), order).await;
        child.wait().unwrap();
        said
    }

    #[tokio::test]
    async fn root_runs_the_installer_with_one_word_of_three() {
        let right = "script=$(cat); case \"$*:$script\" in \
            \"-s vm-tools put:#!/bin/sh\"*'main \"$@\" </dev/null') echo ok ;; \
            *) echo \"[iogrid] wrong: $*\"; exit 1 ;; esac";
        assert_eq!(order(right, Order::Put).await, Ok(()));
        let words = order(right, Order::PutWithRosetta).await.unwrap_err();
        assert_eq!(words, "wrong: -s vm-tools put-with-rosetta");
        let words = order(right, Order::Remove).await.unwrap_err();
        assert_eq!(words, "wrong: -s vm-tools remove");
        // Its last words are the reason, and only its exit code counts.
        let failed =
            "cat >/dev/null; echo '[iogrid] one'; echo '[iogrid] The download failed' >&2; exit 2";
        let words = order(failed, Order::Put).await.unwrap_err();
        assert_eq!(words, "The download failed");
        // Nothing of the one who asks gets in.
        let clean = "cat >/dev/null; [ -z \"${WHAT:-}\" ] && [ \"$PWD\" = / ]";
        assert_eq!(order(clean, Order::Put).await, Ok(()));
    }

    #[test]
    fn root_knows_no_other_word() {
        use std::io::{BufRead, BufReader, Write};
        for word in ["\"uninstall\"", "{\"put\":\"/etc\"}", "put", ""] {
            let (ours, mut child) = host("echo ran");
            writeln!(&ours, "{word}").unwrap();
            let lines: Vec<String> = BufReader::new(&ours)
                .lines()
                .map_while(Result::ok)
                .collect();
            assert_eq!(
                lines.last().unwrap(),
                "{\"done\":false}",
                "{word}: {lines:?}"
            );
            assert!(!lines.contains(&"ran".to_string()), "{word}");
            child.wait().unwrap();
        }
    }
}
