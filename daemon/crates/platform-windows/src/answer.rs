//! How the job of the system asks the iogridd that runs how it is, and what it wants: iogridd says it
//! to whoever opens its named pipe.
//!
//! Every account can make a pipe with any name. The job believes only the process that Windows has
//! started as the service iogridd, and Windows says whose the pipe is. So the job opens nothing in
//! the state folder, which the account of iogridd can change.

use std::fs::OpenOptions;
use std::io::{BufRead, BufReader, Read};
use std::os::windows::fs::OpenOptionsExt;
use std::os::windows::io::AsRawHandle;
use std::sync::mpsc;
use std::time::Duration;

use windows_sys::Win32::System::Pipes::GetNamedPipeServerProcessId;

/// For a line of a program that is busy.
const LIMIT: Duration = Duration::from_secs(5);
/// Whoever has the pipe, he does not hear who calls, and can do nothing in the name of the system.
const SECURITY_ANONYMOUS: u32 = 0;

/// The pipe of the iogridd that is this process.
pub fn pipe_of(process: u32) -> String {
    format!(r"\\.\pipe\iogridd-{process}")
}

/// The line that this process says there. The job writes nothing: whatever listens, it gets no word.
pub fn ask(process: u32) -> Option<String> {
    let mut how = OpenOptions::new();
    how.read(true).security_qos_flags(SECURITY_ANONYMOUS);
    let call = how.open(pipe_of(process)).ok()?;
    let mut whose = 0;
    // SAFETY: the pipe is open, and the call writes one number.
    let ok = unsafe { GetNamedPipeServerProcessId(call.as_raw_handle(), &mut whose) };
    if ok == 0 || whose != process {
        return None;
    }
    // A read has no limit of its own here.
    let (say, hear) = mpsc::channel();
    std::thread::spawn(move || {
        let mut line = String::new();
        if BufReader::new(call.take(4096)).read_line(&mut line).is_ok() {
            let _ = say.send(line);
        }
    });
    hear.recv_timeout(LIMIT).ok()
}
