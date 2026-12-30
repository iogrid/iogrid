//! A stand-in for the machine, for tests on a computer that cannot start one. It speaks as the machine does, but
//! nothing is locked in: the program is an ordinary process of the test, in the network of the test.

use std::fs::{self, File};
use std::io;
use std::os::unix::net::UnixListener;
use std::os::unix::process::CommandExt;
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, OnceLock};
use std::time::Duration;

use nix::sys::signal::{killpg, Signal};
use nix::unistd::Pid;

use crate::serve::{serve, Inside};
use crate::unpack::unpack;
use crate::user;
use crate::{No, Start};

/// The stand-in.
pub struct StandIn {
    folder: PathBuf,
    archive: PathBuf,
    program: OnceLock<Pid>,
    off: AtomicBool,
}

impl StandIn {
    /// Listens on this socket, as `tart run` does, with this disk of the image. It unpacks into `folder`.
    pub fn listen(
        socket: UnixListener,
        folder: PathBuf,
        archive: PathBuf,
        lease: Duration,
    ) -> Arc<Self> {
        let it = Arc::new(Self {
            folder,
            archive,
            program: OnceLock::new(),
            off: AtomicBool::new(false),
        });
        let machine = Arc::clone(&it);
        std::thread::spawn(move || {
            serve(machine, lease, || socket.accept().map(|(stream, _)| stream))
        });
        it
    }

    /// Whether the machine has switched itself off.
    pub fn is_off(&self) -> bool {
        self.off.load(Ordering::SeqCst)
    }

    fn signal(&self, signal: Signal) {
        if let Some(program) = self.program.get() {
            let _ = killpg(*program, signal);
        }
    }
}

impl Inside for StandIn {
    fn start(&self, start: &Start, log: io::PipeWriter) -> Result<Child, No> {
        let here = |e: io::Error| No::Here(e.to_string());
        let root = self.folder.join("root");
        fs::create_dir_all(&root).map_err(here)?;
        let archive = File::open(&self.archive).map_err(here)?;
        unpack(&archive, &start.layers, &root)?;
        let table = |name: &str| fs::read_to_string(root.join(name)).unwrap_or_default();
        user::find(&start.user, &table("etc/passwd"), &table("etc/group")).map_err(No::Start)?;
        let first = start.args.first().ok_or(No::Start("no command".into()))?;
        let cwd = root.join(start.cwd.trim_start_matches('/'));
        fs::create_dir_all(&cwd).map_err(here)?;
        // One of the image, and otherwise one of this computer.
        let its = root.join(first.trim_start_matches('/'));
        let program = if its.exists() { its } else { first.into() };
        let mut program = Command::new(program);
        program
            .args(&start.args[1..])
            .env_clear()
            .envs(start.env.iter().filter_map(|e| e.split_once('=')))
            .current_dir(cwd)
            .stdin(Stdio::null())
            .stdout(log.try_clone().map_err(here)?)
            .stderr(log)
            .process_group(0);
        let child = loop {
            match program.spawn() {
                // Another thread of the test starts a program at this moment, and that one still has the file open
                // which was just unpacked.
                Err(e) if e.kind() == io::ErrorKind::ExecutableFileBusy => {
                    std::thread::sleep(Duration::from_millis(5));
                }
                child => break child.map_err(|e| No::Start(e.to_string()))?,
            }
        };
        let _ = self.program.set(Pid::from_raw(child.id() as i32));
        Ok(child)
    }

    fn ask_to_end(&self) {
        self.signal(Signal::SIGTERM);
    }

    fn end(&self) {
        self.signal(Signal::SIGKILL);
    }

    fn wanted_memory(&self) -> bool {
        // The program of a test says so with a file.
        self.folder.join("root/wanted-memory").exists()
    }

    fn enter_network(&self) -> io::Result<()> {
        Ok(())
    }

    fn off(&self) {
        self.end();
        self.off.store(true, Ordering::SeqCst);
    }
}
