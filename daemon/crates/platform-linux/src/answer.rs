//! How root asks the iogridd that runs how it is: iogridd says it to whoever opens a socket in its
//! state folder.
//!
//! Its account owns that folder, so anybody in that account can put another socket there. Root
//! believes only the program that lies in the folder of the programs, where nobody but root writes:
//! the system says which process has made the socket, and which file that process runs. So an answer
//! also says that the program lying there now is the one that runs.

use std::fs;
use std::io::{BufRead, BufReader, Read};
use std::os::unix::fs::MetadataExt;
use std::os::unix::net::UnixStream;
use std::path::Path;
use std::time::Duration;

use rustix::net::{
    connect, socket_with, sockopt, AddressFamily, SocketAddrUnix, SocketFlags, SocketType,
};

/// In the state folder of iogridd.
pub const SOCKET: &str = "program.sock";

/// For a line of a program that is busy.
const LIMIT: Duration = Duration::from_secs(5);

/// The line that `program` says there. Root writes nothing: whatever listens, it gets no word.
pub fn ask(socket: &Path, program: &Path) -> Option<String> {
    // Without waiting: somebody may listen and never take a call.
    let how = SocketFlags::CLOEXEC | SocketFlags::NONBLOCK;
    let call = socket_with(AddressFamily::UNIX, SocketType::STREAM, how, None).ok()?;
    connect(&call, &SocketAddrUnix::new(socket).ok()?).ok()?;
    let who = sockopt::socket_peercred(&call).ok()?.pid;
    // This link of the system leads to the file itself, also when that has lost its name.
    let runs = fs::metadata(format!("/proc/{}/exe", who.as_raw_nonzero())).ok()?;
    let lies = program.symlink_metadata().ok()?;
    if (lies.dev(), lies.ino()) != (runs.dev(), runs.ino()) {
        return None;
    }
    let call = UnixStream::from(call);
    call.set_nonblocking(false).ok()?;
    call.set_read_timeout(Some(LIMIT)).ok()?;
    let mut line = String::new();
    BufReader::new(call.take(4096)).read_line(&mut line).ok()?;
    Some(line)
}

#[cfg(test)]
mod tests {
    use std::io::Write;
    use std::os::unix::net::UnixListener;

    use super::*;

    #[test]
    fn root_believes_only_the_program_that_lies_there() {
        // The name of a socket is short, and the folder for tests may be a long one.
        let folder = tempfile::tempdir_in("/var/tmp").unwrap();
        let at = |name: &str| folder.path().join(name);
        let listener = UnixListener::bind(at(SOCKET)).unwrap();
        std::thread::spawn(move || {
            for mut call in listener.incoming().flatten() {
                let _ = call.write_all(b"it runs\nand more\n");
            }
        });
        // This test is the program that runs.
        let me = std::env::current_exe().unwrap();
        assert_eq!(ask(&at(SOCKET), &me).as_deref(), Some("it runs\n"));
        // Another one lies there by now, or a link to it, or none.
        fs::copy(&me, at("iogridd")).unwrap();
        std::os::unix::fs::symlink(&me, at("link")).unwrap();
        for name in ["iogridd", "link", "none"] {
            assert_eq!(ask(&at(SOCKET), &at(name)), None, "{name}");
        }
        // Nobody listens, or it is no socket.
        drop(UnixListener::bind(at("left")).unwrap());
        fs::write(at("file"), "it runs\n").unwrap();
        for name in ["left", "file", "none"] {
            assert_eq!(ask(&at(name), &me), None, "{name}");
        }
    }

    #[test]
    fn somebody_who_takes_no_call_does_not_hold_root() {
        let folder = tempfile::tempdir_in("/var/tmp").unwrap();
        let socket = folder.path().join(SOCKET);
        let address = SocketAddrUnix::new(&socket).unwrap();
        let new = || {
            let how = SocketFlags::CLOEXEC | SocketFlags::NONBLOCK;
            socket_with(AddressFamily::UNIX, SocketType::STREAM, how, None).unwrap()
        };
        let listener = new();
        rustix::net::bind(&listener, &address).unwrap();
        rustix::net::listen(&listener, 1).unwrap();
        // Until no call gets in any more.
        let mut calls = vec![new()];
        while connect(calls.last().unwrap(), &address).is_ok() {
            calls.push(new());
        }
        assert_eq!(ask(&socket, &std::env::current_exe().unwrap()), None);
    }
}
