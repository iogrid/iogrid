//! How the job of the system asks the iogridd that runs how it is, and what it wants: iogridd says it
//! to whoever opens its named pipe.
//!
//! The job believes only the process that Windows has started as the service iogridd, and Windows
//! says whose the pipe is. So the job opens nothing in the state folder, which the account of
//! iogridd can change.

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

/// The pipe of the iogridd that is this process. Every account can make a pipe, but one with this
/// beginning only the account `LocalService`: so nobody else takes the name before iogridd. Microsoft
/// describes that nowhere, so `installer/test/updates.ps1` looks whether it is so.
pub fn pipe_of(process: u32) -> String {
    format!(r"\\.\pipe\ProtectedPrefix\LocalService\iogridd-{process}")
}

/// The line that this process says there.
pub fn ask(process: u32) -> Option<String> {
    ask_at(&pipe_of(process), process)
}

/// The same at any pipe. No call for it has a limit of its own, so a thread makes them all.
pub fn ask_at(pipe: &str, process: u32) -> Option<String> {
    let pipe = pipe.to_owned();
    let (say, hear) = mpsc::channel();
    std::thread::spawn(move || say.send(line_of(&pipe, process)));
    hear.recv_timeout(LIMIT).ok()?
}

/// The job writes nothing: whatever listens, it gets no word.
fn line_of(pipe: &str, process: u32) -> Option<String> {
    let mut how = OpenOptions::new();
    how.read(true).security_qos_flags(SECURITY_ANONYMOUS);
    let call = how.open(pipe).ok()?;
    let mut whose = 0;
    // SAFETY: the pipe is open, and the call writes one number.
    let ok = unsafe { GetNamedPipeServerProcessId(call.as_raw_handle(), &mut whose) };
    if ok == 0 || whose != process {
        return None;
    }
    let mut line = String::new();
    let read = BufReader::new(call.take(4096)).read_line(&mut line);
    read.is_ok().then_some(line)
}
