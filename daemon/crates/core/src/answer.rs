//! What this program says of itself to the job of the system that gets new versions, on Linux
//! (docs/adr/0029) and on Windows (docs/adr/0030). On a Mac the control socket does that.

use std::io;
use std::sync::Arc;
use std::time::Duration;

use serde::Serialize;
use tokio::io::AsyncWriteExt;

use crate::program::{Itself, Program};

#[cfg(target_os = "linux")]
mod door {
    use std::path::Path;

    use iogrid_platform_linux::answer::SOCKET;
    use tokio::net::{UnixListener, UnixStream};

    use super::io;

    /// Where the job calls.
    #[derive(Debug)]
    pub struct Door(UnixListener);

    impl Door {
        /// The socket is a file in the state folder, because every account can take a name without
        /// a file. The one of the last run is still there.
        pub fn open(state_dir: &Path) -> io::Result<Self> {
            let socket = state_dir.join(SOCKET);
            match std::fs::remove_file(&socket) {
                Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
                _ => UnixListener::bind(socket).map(Self),
            }
        }

        pub(super) async fn next(&mut self) -> io::Result<UnixStream> {
            self.0.accept().await.map(|(call, _)| call)
        }
    }
}

#[cfg(windows)]
mod door {
    use std::path::Path;

    use iogrid_platform_windows::answer::pipe_of;
    use tokio::net::windows::named_pipe::{NamedPipeServer, ServerOptions};

    use super::io;

    /// Where the job calls.
    #[derive(Debug)]
    pub struct Door {
        name: String,
        pipe: NamedPipeServer,
    }

    impl Door {
        /// Only the account of the service can make this pipe. Whoever has it, the job believes only
        /// this process.
        pub fn open(_: &Path) -> io::Result<Self> {
            Self::at(pipe_of(std::process::id()))
        }

        pub(super) fn at(name: String) -> io::Result<Self> {
            let pipe = one(&name, true)?;
            Ok(Self { name, pipe })
        }

        pub(super) async fn next(&mut self) -> io::Result<NamedPipeServer> {
            // One that has gone again already leaves a pipe that takes nobody else.
            let came = self.pipe.connect().await;
            let call = std::mem::replace(&mut self.pipe, one(&self.name, false)?);
            came.map(|()| call)
        }
    }

    /// Everybody may read what it says, and nobody can write.
    fn one(name: &str, first: bool) -> io::Result<NamedPipeServer> {
        let mut how = ServerOptions::new();
        how.first_pipe_instance(first).access_inbound(false);
        how.create(name)
    }
}

pub use door::Door;

/// The line. The job of Windows opens no file that this program could change, so it hears here what
/// this program wants. On Linux the system looks at a file for that.
#[derive(Serialize)]
struct Line {
    #[serde(flatten)]
    itself: Itself,
    wish: String,
}

fn line(program: &Program) -> String {
    let wish = program.wish().map(|wish| wish.to_string());
    let line = Line {
        itself: program.itself(),
        wish: wish.unwrap_or_default(),
    };
    let mut line = serde_json::to_string(&line).unwrap_or_default();
    line.push('\n');
    line
}

/// One line for everybody who calls, until this future is dropped.
pub async fn serve(mut door: Door, program: Arc<Program>) {
    loop {
        match door.next().await {
            Ok(mut call) => {
                // So short a line fits in whether somebody reads it or not.
                let _ = call.write_all(line(&program).as_bytes()).await;
            }
            Err(e) => {
                tracing::warn!(error = %e, "the job for new versions cannot ask this program how it is");
                tokio::time::sleep(Duration::from_secs(1)).await;
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::renewal::Renewal;

    #[cfg(target_os = "linux")]
    fn open(state: &std::path::Path) -> Door {
        Door::open(state).unwrap()
    }

    /// This test runs in another account than the service, so its pipe has another name.
    #[cfg(windows)]
    fn name() -> String {
        format!(r"\\.\pipe\iogridd-test-{}", std::process::id())
    }

    #[cfg(windows)]
    fn open(_: &std::path::Path) -> Door {
        // Windows closes the pipe of the last one a moment after it has gone.
        let until = std::time::Instant::now() + Duration::from_secs(10);
        loop {
            match Door::at(name()) {
                Err(e) if std::time::Instant::now() > until => panic!("{e}"),
                Err(_) => std::thread::sleep(Duration::from_millis(20)),
                Ok(door) => return door,
            }
        }
    }

    /// As the job does it.
    #[cfg(target_os = "linux")]
    fn ask(state: &std::path::Path) -> Option<String> {
        let me = std::env::current_exe().unwrap();
        let socket = state.join(iogrid_platform_linux::answer::SOCKET);
        iogrid_platform_linux::answer::ask(&socket, &me)
    }

    #[cfg(windows)]
    fn ask(_: &std::path::Path) -> Option<String> {
        iogrid_platform_windows::answer::ask_at(&name(), std::process::id())
    }

    #[cfg(windows)]
    #[tokio::test(flavor = "multi_thread")]
    async fn a_program_that_says_nothing_holds_up_nobody() {
        let name = format!("{}-silent", name());
        let _silent = Door::at(name.clone()).unwrap();
        let from = std::time::Instant::now();
        let ask = move || iogrid_platform_windows::answer::ask_at(&name, std::process::id());
        assert_eq!(tokio::task::spawn_blocking(ask).await.unwrap(), None);
        assert!(from.elapsed() < Duration::from_secs(10));
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn the_job_hears_how_this_program_is() {
        let state = tempfile::tempdir().unwrap();
        let program = Arc::new(Program::new(Arc::new(Renewal::new(Arc::default()))));
        // Twice: what the last one has left there is in nobody's way.
        for _ in 0..2 {
            let door = open(state.path());
            let runs = tokio::spawn(serve(door, program.clone()));
            // And one after the other.
            for _ in 0..3 {
                let state = state.path().to_path_buf();
                let line = tokio::task::spawn_blocking(move || ask(&state)).await;
                let line = line.unwrap().unwrap();
                // What the job of an older version wants to read.
                let said: iogrid_update::Program = serde_json::from_str(&line).unwrap();
                assert_eq!(said.version, env!("CARGO_PKG_VERSION"));
                assert!(!said.reached && !said.away);
                assert!(line.contains("\"wish\":\"\""), "{line}");
            }
            runs.abort();
            let _ = runs.await;
        }
    }
}
