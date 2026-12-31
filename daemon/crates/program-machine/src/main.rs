//! The only program in the small machine (docs/adr/0027). Its kernel starts it first; it starts itself twice
//! more, to lock the customer's program in.

#![forbid(unsafe_code)]

use std::process::ExitCode;

#[cfg(target_os = "linux")]
fn main() -> ExitCode {
    use iogrid_program_machine::inside;

    match std::env::args().nth(1).as_deref() {
        Some("lock") => inside::lock(),
        Some("begin") => inside::begin(),
        _ if std::process::id() == 1 => inside::first(),
        _ => other(),
    }
}

#[cfg(not(target_os = "linux"))]
fn main() -> ExitCode {
    other()
}

fn other() -> ExitCode {
    eprintln!("This program works only as the first one of a small Linux machine (docs/adr/0025).");
    ExitCode::from(2)
}
