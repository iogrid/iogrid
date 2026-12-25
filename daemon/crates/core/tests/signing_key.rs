//! The owner of a Mac saves what `iogridd signing-key` prints and gives it to customers.

use std::process::{Command, Output};

fn iogridd(what: &str) -> Output {
    let dir = tempfile::tempdir().unwrap();
    Command::new(env!("CARGO_BIN_EXE_iogridd"))
        .arg("--state-dir")
        .arg(dir.path())
        .arg(what)
        .env("RUST_LOG", "debug")
        .output()
        .unwrap()
}

/// This machine is not set up, so there is no key. What counts is where the log goes: one
/// line of it in the file, and `iogrid build --signed-by` refuses the file.
#[test]
fn the_log_is_not_beside_the_key() {
    let begins = |out: &[u8]| String::from_utf8_lossy(out).contains("iogridd begins");
    let asked = iogridd("signing-key");
    assert!(begins(&asked.stderr), "{asked:?}");
    assert!(asked.stdout.is_empty(), "{asked:?}");
    // Elsewhere it stays where the services read it.
    assert!(begins(&iogridd("version").stdout));
}
