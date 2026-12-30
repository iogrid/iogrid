//! The side of the machine on each connection.

use std::io::{self, Read, Write};
use std::net::{Ipv4Addr, Ipv6Addr, Shutdown, SocketAddr, TcpStream};
use std::os::unix::net::UnixStream;
use std::os::unix::process::ExitStatusExt;
use std::process::Child;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread;
use std::time::Duration;

use serde::de::DeserializeOwned;

use crate::{frame, read_head, words, Ask, Kind, No, Say, Start, Tell, HEAD, LONGEST, LONGEST_ASK};

/// So much goes out at once. Above 32 KB Linux hands a packet over in several parts, and not everybody on the other
/// side of a virtual machine reads more than the first one (vhost-device-vsock 0.4.0 loses the packet without a word).
const PIECE: usize = 16 << 10;

/// What stands behind the connections: the machine itself, or a stand-in where there is none.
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

/// Answers each connection. Comes back when there can be no more. `lease` is [`crate::LEASE`], and shorter in a
/// test.
pub fn serve(
    inside: Arc<impl Inside>,
    lease: Duration,
    mut accept: impl FnMut() -> io::Result<UnixStream>,
) -> io::Error {
    let started = Arc::new(AtomicBool::new(false));
    loop {
        let stream = match accept() {
            Ok(stream) => stream,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return e,
        };
        let (inside, started) = (Arc::clone(&inside), Arc::clone(&started));
        // Without a thread to spare the connection closes, and the program goes on.
        let _ = thread::Builder::new().spawn(move || {
            // Only the first one is the right to run. To another one an error is its own end.
            let _ = one(&inside, stream, &started, lease);
        });
    }
}

fn one(
    inside: &Arc<impl Inside>,
    mut stream: UnixStream,
    started: &AtomicBool,
    lease: Duration,
) -> io::Result<()> {
    stream.write_all(&words(&Say::Hello)?)?;
    match read_words(&mut stream, LONGEST_ASK)? {
        Ask::Connect(port) => connect(inside.as_ref(), stream, port),
        Ask::Start(_) if started.swap(true, Ordering::SeqCst) => {
            let no = No::Here("this machine has a program already".into());
            stream.write_all(&words(&Say::No(no))?)
        }
        Ask::Start(start) => {
            let ran = run(inside, &mut stream, &start, lease);
            if ran.is_err() {
                inside.off();
            }
            ran
        }
    }
}

fn run(
    inside: &Arc<impl Inside>,
    stream: &mut UnixStream,
    start: &Start,
    lease: Duration,
) -> io::Result<()> {
    let (mut log, writes) = io::pipe()?;
    let mut child = match inside.start(start, writes) {
        Ok(child) => child,
        Err(no) => return stream.write_all(&words(&Say::No(no))?),
    };
    stream.write_all(&words(&Say::Runs)?)?;
    let (mut tells, its) = (stream.try_clone()?, Arc::clone(inside));
    // Only reading is meant: a log that nobody takes for a while is no reason to end.
    tells.set_read_timeout(Some(lease))?;
    thread::Builder::new().spawn(move || {
        // Everything else is the end of the machine: that of the connection, and silence.
        while let Ok(tell) = read_words(&mut tells, LONGEST) {
            let Tell::Stop(grace) = tell else {
                continue;
            };
            its.ask_to_end();
            let its = Arc::clone(&its);
            let end = thread::Builder::new().spawn(move || {
                thread::sleep(Duration::from_millis(grace));
                its.end();
            });
            if end.is_err() {
                break;
            }
        }
        its.off();
    })?;
    let mut bytes = vec![0; PIECE];
    loop {
        match log.read(&mut bytes)? {
            0 => break,
            n => stream.write_all(&frame(Kind::Data, &bytes[..n]))?,
        }
    }
    let status = child.wait()?;
    let code = status.code().or(status.signal().map(|s| 128 + s));
    let ended = Say::Ended {
        code: code.unwrap_or(255),
        memory: inside.wanted_memory(),
    };
    stream.write_all(&words(&ended)?)
}

fn connect(inside: &impl Inside, mut stream: UnixStream, port: u16) -> io::Result<()> {
    let there = inside.enter_network().and_then(|()| {
        // Most listen on all addresses or on this one; some only on the other.
        let to = |ip: std::net::IpAddr| {
            TcpStream::connect_timeout(&SocketAddr::new(ip, port), Duration::from_secs(5))
        };
        to(Ipv4Addr::LOCALHOST.into()).or_else(|_| to(Ipv6Addr::LOCALHOST.into()))
    });
    let mut program = match there {
        Ok(program) => program,
        Err(e) => {
            let no = No::Start(format!("nothing answers at the port: {}", e.kind()));
            return stream.write_all(&words(&Say::No(no))?);
        }
    };
    let _ = program.set_nodelay(true);
    stream.write_all(&words(&Say::Open)?)?;
    let (mut from, mut to) = (stream.try_clone()?, program.try_clone()?);
    thread::Builder::new().spawn(move || {
        if bring(&mut from, &mut to).is_err() {
            // The other half ends with it.
            let _ = to.shutdown(Shutdown::Both);
        }
    })?;
    let mut bytes = vec![0; PIECE];
    let last = loop {
        match program.read(&mut bytes) {
            Ok(0) => break Kind::End,
            Ok(n) => stream.write_all(&frame(Kind::Data, &bytes[..n]))?,
            Err(_) => break Kind::Bye,
        }
    };
    stream.write_all(&frame(last, b""))
}

/// What the other side sends, to the program. An error is the end of both directions.
fn bring(from: &mut UnixStream, to: &mut TcpStream) -> io::Result<()> {
    loop {
        match read_frame(from, 0)? {
            (Kind::Data, bytes) => to.write_all(&bytes)?,
            // It still listens, until it says that it is gone.
            (Kind::End, _) => to.shutdown(Shutdown::Write)?,
            (Kind::Bye | Kind::Words, _) => {
                return Err(io::ErrorKind::ConnectionAborted.into());
            }
        }
    }
}

fn read_frame(from: &mut impl Read, longest: usize) -> io::Result<(Kind, Vec<u8>)> {
    let mut head = [0; HEAD];
    from.read_exact(&mut head)?;
    let (kind, length) = read_head(head, longest)?;
    let mut bytes = vec![0; length];
    from.read_exact(&mut bytes)?;
    Ok((kind, bytes))
}

fn read_words<T: DeserializeOwned>(from: &mut impl Read, longest: usize) -> io::Result<T> {
    match read_frame(from, longest)? {
        (Kind::Words, bytes) => Ok(serde_json::from_slice(&bytes)?),
        _ => Err(io::ErrorKind::InvalidData.into()),
    }
}
