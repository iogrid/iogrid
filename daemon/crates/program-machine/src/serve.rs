//! The side of the machine on each line.

use std::collections::BTreeMap;
use std::io::{self, Read, Write};
use std::net::{Ipv4Addr, Ipv6Addr, Shutdown, SocketAddr, TcpStream};
use std::os::unix::net::UnixStream;
use std::os::unix::process::ExitStatusExt;
use std::process::Child;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{mpsc, Arc, Mutex, MutexGuard, PoisonError};
use std::thread;
use std::time::Duration;

use serde::de::DeserializeOwned;
use serde::Serialize;

use crate::{frame, read_head, words, Ask, Kind, No, Say, Start, Tell, HEAD, LONGEST, LONGEST_ASK};

/// So much goes out at once. Above 32 KB Linux hands a packet over in several parts, and not everybody on the other
/// side of a virtual machine reads more than the first one (vhost-device-vsock 0.4.0 loses the packet without a word).
const PIECE: usize = 16 << 10;
/// So long a program may be busy when somebody comes. The kernel knocks again after 1, 3 and 7 seconds, and iogridd waits 10.
const KNOCKS: Duration = Duration::from_secs(8);

/// What stands behind the lines: the machine itself, or a stand-in where there is none.
pub trait Inside: Send + Sync + 'static {
    /// Unpacks the files and starts the program. What it writes goes to `log`.
    fn start(&self, start: &Start, log: io::PipeWriter) -> Result<Child, No>;
    /// Asks the program to end.
    fn ask_to_end(&self);
    /// Ends it.
    fn end(&self);
    /// Whether it has ended for want of memory.
    fn wanted_memory(&self) -> bool;
    /// Takes the calling thread into the network of the program.
    fn enter_network(&self) -> io::Result<()>;
    /// Switches the machine off.
    fn off(&self);
}

/// Answers on each line. Comes back when there can be no more. `lease` is [`crate::LEASE`], and shorter in a test.
pub fn serve(
    inside: Arc<impl Inside>,
    lease: Duration,
    mut accept: impl FnMut() -> io::Result<UnixStream>,
) -> io::Error {
    let machine = Arc::new(Machine {
        inside,
        lease,
        started: AtomicBool::new(false),
        ways: Mutex::default(),
    });
    loop {
        // Its thread is there first: a line that nobody can answer on would have to be closed.
        let answers = machine.one_who_answers();
        let line = loop {
            match accept() {
                Ok(line) => break line,
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(e) => return e,
            }
        };
        let _ = answers.send(line);
    }
}

/// What all lines have together.
struct Machine<I> {
    inside: Arc<I>,
    lease: Duration,
    started: AtomicBool,
    /// Those that are open, by their number.
    ways: Mutex<BTreeMap<u64, Arc<TcpStream>>>,
}

impl<I: Inside> Machine<I> {
    /// A thread for the next line. The program can have taken all of them for a moment.
    fn one_who_answers(self: &Arc<Self>) -> mpsc::Sender<UnixStream> {
        loop {
            let (gives, takes) = mpsc::channel::<UnixStream>();
            let machine = Arc::clone(self);
            let answers = thread::Builder::new().spawn(move || {
                let Ok(line) = takes.recv() else { return };
                // It has no end but that of the machine: nobody closes one ([`crate`]).
                let _ = machine.answer(&line);
                machine.inside.off();
            });
            if answers.is_ok() {
                return gives;
            }
            thread::sleep(Duration::from_millis(100));
        }
    }

    fn answer(self: &Arc<Self>, line: &UnixStream) -> io::Result<()> {
        say(line, &Say::Hello)?;
        loop {
            match read_words(line, LONGEST_ASK)? {
                Ask::Connect { port, way } => self.connect(line, port, way)?,
                Ask::Start(_) if self.started.swap(true, Ordering::SeqCst) => {
                    let no = No::Here("this machine has a program already".into());
                    say(line, &Say::No(no))?;
                }
                Ask::Start(start) => return self.run(line, &start),
            }
        }
    }

    /// The program from its start to its end. Comes back when the machine is off.
    fn run(self: &Arc<Self>, line: &UnixStream, start: &Start) -> io::Result<()> {
        let (log, writes) = io::pipe()?;
        let child = match self.inside.start(start, writes) {
            Ok(child) => child,
            Err(no) => {
                say(line, &Say::No(no))?;
                self.hear(line);
                return Ok(());
            }
        };
        say(line, &Say::Runs)?;
        thread::scope(|threads| {
            let tells = || {
                if self.tell(line, log, child).is_err() {
                    self.inside.off();
                }
            };
            thread::Builder::new().spawn_scoped(threads, tells)?;
            self.hear(line);
            Ok(())
        })
    }

    /// What the program writes, and how it has ended.
    fn tell(&self, line: &UnixStream, mut log: io::PipeReader, mut child: Child) -> io::Result<()> {
        let mut bytes = vec![0; PIECE];
        loop {
            match log.read(&mut bytes)? {
                0 => break,
                n => send(line, Kind::Data, &bytes[..n])?,
            }
        }
        let status = child.wait()?;
        let code = status.code().or(status.signal().map(|s| 128 + s));
        let ended = Say::Ended {
            code: code.unwrap_or(255),
            memory: self.inside.wanted_memory(),
        };
        say(line, &ended)
    }

    /// Hears that iogridd is there, and what it wants. Silence is the end of the machine, and so is all else.
    fn hear(&self, line: &UnixStream) {
        // Only reading is meant: a log that nobody takes for a while is no reason to end.
        if line.set_read_timeout(Some(self.lease)).is_ok() {
            while let Ok(tell) = read_words(line, LONGEST) {
                match tell {
                    Tell::Here => {}
                    Tell::Leave(way) => {
                        // It may be over since. The one that brings it something ends with it.
                        if let Some(program) = self.ways().get(&way) {
                            let _ = program.shutdown(Shutdown::Both);
                        }
                    }
                    Tell::Stop(grace) => {
                        self.inside.ask_to_end();
                        let inside = Arc::clone(&self.inside);
                        let end = thread::Builder::new().spawn(move || {
                            thread::sleep(Duration::from_millis(grace));
                            inside.end();
                        });
                        if end.is_err() {
                            break;
                        }
                    }
                }
            }
        }
        self.inside.off();
    }

    fn ways(&self) -> MutexGuard<'_, BTreeMap<u64, Arc<TcpStream>>> {
        self.ways.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// A way from its beginning to its end. After it the line is free.
    fn connect(&self, line: &UnixStream, port: u16, way: u64) -> io::Result<()> {
        let there = self.inside.enter_network().and_then(|()| {
            let to = |ip: std::net::IpAddr| {
                TcpStream::connect_timeout(&SocketAddr::new(ip, port), KNOCKS)
            };
            // Most listen on all addresses or on this one; some only on the other. One that is only busy is here.
            match to(Ipv4Addr::LOCALHOST.into()) {
                Err(e) if e.kind() == io::ErrorKind::ConnectionRefused => {
                    to(Ipv6Addr::LOCALHOST.into())
                }
                there => there,
            }
        });
        let program = match there {
            Ok(program) => Arc::new(program),
            Err(e) => {
                let no = No::Start(format!("nothing answers at the port: {}", e.kind()));
                return say(line, &Say::No(no));
            }
        };
        let _ = program.set_nodelay(true);
        self.ways().insert(way, Arc::clone(&program));
        let over = pass(line, &program);
        self.ways().remove(&way);
        over
    }
}

/// Copies between a line and the program until both sides have said that the way is over. An error is one of the line.
fn pass(line: &UnixStream, program: &TcpStream) -> io::Result<()> {
    let mut out = program;
    thread::scope(|threads| {
        let brings = thread::Builder::new().spawn_scoped(threads, || {
            let is_over = bring(line, program);
            // The other direction ends with it.
            let _ = program.shutdown(Shutdown::Both);
            is_over
        });
        let Ok(brings) = brings else {
            let no = No::Here("it has no thread to spare".into());
            return say(line, &Say::No(no));
        };
        say(line, &Say::Open)?;
        let mut bytes = vec![0; PIECE];
        let has_ended = loop {
            match out.read(&mut bytes) {
                Ok(0) => break true,
                Ok(n) => send(line, Kind::Data, &bytes[..n])?,
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(_) => break false,
            }
        };
        // One that has only ended still listens. When it has broken off, that is all there is to say.
        send(line, if has_ended { Kind::End } else { Kind::Bye }, b"")?;
        let mut is_over = brings
            .join()
            .unwrap_or_else(|_| Err(io::Error::other("broke off")))?;
        if has_ended {
            send(line, Kind::Bye, b"")?;
        }
        // What is still on its way to a program that takes nothing any more.
        while !is_over {
            is_over = read_frame(line, 0)?.0 == Kind::Bye;
        }
        Ok(())
    })
}

/// What the other side sends, to the program: until the word that the way is over (`true`), or until the program
/// takes no more.
fn bring(line: &UnixStream, mut program: &TcpStream) -> io::Result<bool> {
    loop {
        let taken = match read_frame(line, 0)? {
            (Kind::Data, bytes) => program.write_all(&bytes),
            // It still listens, until it says that it is gone.
            (Kind::End, _) => program.shutdown(Shutdown::Write),
            (Kind::Bye, _) => return Ok(true),
            (Kind::Words, _) => return Err(io::ErrorKind::InvalidData.into()),
        };
        if taken.is_err() {
            return Ok(false);
        }
    }
}

fn send(mut line: &UnixStream, kind: Kind, bytes: &[u8]) -> io::Result<()> {
    line.write_all(&frame(kind, bytes))
}

fn say(mut line: &UnixStream, it: &impl Serialize) -> io::Result<()> {
    line.write_all(&words(it)?)
}

fn read_frame(mut line: &UnixStream, longest: usize) -> io::Result<(Kind, Vec<u8>)> {
    let mut head = [0; HEAD];
    line.read_exact(&mut head)?;
    let (kind, length) = read_head(head, longest)?;
    let mut bytes = vec![0; length];
    line.read_exact(&mut bytes)?;
    Ok((kind, bytes))
}

fn read_words<T: DeserializeOwned>(line: &UnixStream, longest: usize) -> io::Result<T> {
    match read_frame(line, longest)? {
        (Kind::Words, bytes) => Ok(serde_json::from_slice(&bytes)?),
        _ => Err(io::ErrorKind::InvalidData.into()),
    }
}
