//! A stand-in for the machine, for tests on a computer that cannot start one. It speaks as the machine does, but
//! nothing is locked in: the program is an ordinary process of the test, in the network of the test.
//!
//! In front of it, and of a real machine in an emulator, stands [`Tart`], with the faults of the real one.

use std::fs::{self, File};
use std::io::{self, Read, Write};
use std::net::Shutdown;
use std::os::fd::OwnedFd;
use std::os::unix::net::{UnixListener, UnixStream};
use std::os::unix::process::CommandExt;
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{mpsc, Arc, Mutex, OnceLock, PoisonError};
use std::thread;
use std::time::Duration;

use nix::sys::signal::{killpg, Signal};
use nix::unistd::Pid;

use crate::serve::{serve, Inside};
use crate::unpack::unpack;
use crate::user;
use crate::{No, Start};

/// What passes the lines of a machine on to a socket of the Mac. It has the two faults that Tart 2.32.1 has there
/// ([`crate`]), and each time: the real one ends only now and then when a machine closes a line, and there it takes
/// some thousand lines that iogridd has closed until nobody can open one more.
pub struct Tart {
    door: OwnedFd,
    /// Both sides of each line.
    lines: Mutex<Vec<Arc<[UnixStream; 2]>>>,
    many: AtomicUsize,
    is_over: AtomicBool,
    has_crashed: AtomicBool,
}

impl Tart {
    /// Listens on this socket. `dials` opens a line in the machine, or says that nobody listens there yet.
    pub fn listen(
        socket: UnixListener,
        dials: impl Fn() -> io::Result<UnixStream> + Send + Sync + 'static,
    ) -> io::Result<Arc<Self>> {
        let tart = Arc::new(Self {
            door: socket.try_clone()?.into(),
            lines: Mutex::default(),
            many: AtomicUsize::new(0),
            is_over: AtomicBool::new(false),
            has_crashed: AtomicBool::new(false),
        });
        let it = Arc::clone(&tart);
        let dials = Arc::new(dials);
        thread::spawn(move || {
            while let Ok((mac, _)) = socket.accept() {
                let (it, dials) = (Arc::clone(&it), Arc::clone(&dials));
                thread::spawn(move || {
                    if let Ok(machine) = dials() {
                        it.passes(mac, machine);
                    }
                });
            }
        });
        Ok(tart)
    }

    fn passes(&self, mac: UnixStream, machine: UnixStream) {
        let line = Arc::new([mac, machine]);
        self.many.fetch_add(1, Ordering::SeqCst);
        self.all(|lines| lines.push(Arc::clone(&line)));
        if self.is_over() {
            self.end();
        }
        let [mac, machine] = &*line;
        thread::scope(|threads| {
            // The end of this direction is told to nobody: the second fault.
            threads.spawn(|| copy(mac, machine));
            copy(machine, mac);
            // The machine has closed it: the first one.
            if !self.is_over() {
                self.crash();
            }
        });
    }

    fn all<T>(&self, does: impl FnOnce(&mut Vec<Arc<[UnixStream; 2]>>) -> T) -> T {
        does(&mut self.lines.lock().unwrap_or_else(PoisonError::into_inner))
    }

    /// It ends in the middle of all, and the machine with it.
    pub fn crash(&self) {
        self.has_crashed.store(true, Ordering::SeqCst);
        self.end();
    }

    /// The machine is off, or it goes off with this: nothing is open any more, and nobody listens.
    pub fn end(&self) {
        self.is_over.store(true, Ordering::SeqCst);
        let _ = rustix::net::shutdown(&self.door, rustix::net::Shutdown::Both);
        for line in self.all(std::mem::take) {
            for side in &*line {
                let _ = side.shutdown(Shutdown::Both);
            }
        }
    }

    fn is_over(&self) -> bool {
        self.is_over.load(Ordering::SeqCst)
    }

    /// Whether the machine has closed a line.
    pub fn has_crashed(&self) -> bool {
        self.has_crashed.load(Ordering::SeqCst)
    }

    /// How many lines there were. Until the end all of them stay open.
    pub fn lines(&self) -> usize {
        self.many.load(Ordering::SeqCst)
    }
}

fn copy(mut from: &UnixStream, mut to: &UnixStream) {
    let mut bytes = vec![0; 64 << 10];
    loop {
        match from.read(&mut bytes) {
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Ok(0) | Err(_) => return,
            Ok(n) => {
                // Nobody takes it any more. What the other side does then is what counts.
                let _ = to.write_all(&bytes[..n]);
            }
        }
    }
}

/// The stand-in.
pub struct StandIn {
    folder: PathBuf,
    archive: PathBuf,
    program: OnceLock<Pid>,
    off: AtomicBool,
    tart: Arc<Tart>,
}

impl StandIn {
    /// Listens on this socket, with this disk of the image. It unpacks into `folder`.
    pub fn listen(
        socket: UnixListener,
        folder: PathBuf,
        archive: PathBuf,
        lease: Duration,
    ) -> io::Result<Arc<Self>> {
        let (comes, accepts) = mpsc::channel();
        let tart = Tart::listen(socket, move || {
            let (ours, its) = UnixStream::pair()?;
            comes.send(its).map_err(io::Error::other)?;
            Ok(ours)
        })?;
        let it = Arc::new(Self {
            folder,
            archive,
            program: OnceLock::new(),
            off: AtomicBool::new(false),
            tart,
        });
        let machine = Arc::clone(&it);
        thread::spawn(move || serve(machine, lease, || accepts.recv().map_err(io::Error::other)));
        Ok(it)
    }

    /// Whether the machine is off: by itself, or because Tart is no more.
    pub fn is_off(&self) -> bool {
        self.off.load(Ordering::SeqCst) || self.tart.has_crashed()
    }

    /// What passes its lines on.
    pub fn tart(&self) -> &Tart {
        &self.tart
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
        for folder in start.folders.iter().chain([&start.cwd]) {
            fs::create_dir_all(root.join(folder.trim_start_matches('/'))).map_err(here)?;
        }
        let cwd = root.join(start.cwd.trim_start_matches('/'));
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
        self.tart.end();
    }
}
