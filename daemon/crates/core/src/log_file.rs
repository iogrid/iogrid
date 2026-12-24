//! Keeps the log of the service on a Mac short.
//!
//! launchd opens the file once and appends to it as long as the service runs. macOS's own
//! `newsyslog` gives a log another name and makes a new file: the service would go on writing
//! into the old one. So the service, to which the file belongs, takes the old lines out.

use std::fs::File;
use std::io::{self, Read, Seek, SeekFrom, Write};
use std::path::Path;
use std::time::Duration;

/// A longer log is cut.
const MOST: u64 = 20 * 1024 * 1024;
/// So much of its end stays.
const KEPT: u64 = 5 * 1024 * 1024;
const LOOK_AGAIN: Duration = Duration::from_secs(600);

/// Look at `log` now and then, until this future is dropped.
#[cfg_attr(not(target_os = "macos"), allow(dead_code))]
pub(crate) async fn keep_short(log: &Path) {
    loop {
        match cut(log, MOST, KEPT) {
            Ok(true) => tracing::info!("the older lines of this log are gone"),
            Ok(false) => {}
            // Not the service of this Mac: it has no such log.
            Err(e) => return tracing::debug!(error = %e, "the log cannot be cut"),
        }
        tokio::time::sleep(LOOK_AGAIN).await;
    }
}

/// Leave the last `kept` bytes, from the begin of a line, of a file with more than `most`.
/// It stays the same file, for whoever appends to it.
fn cut(log: &Path, most: u64, kept: u64) -> io::Result<bool> {
    let mut file = File::options().read(true).append(true).open(log)?;
    let size = file.metadata()?.len();
    if size <= most {
        return Ok(false);
    }
    file.seek(SeekFrom::Start(size - kept))?;
    let mut end = Vec::new();
    file.read_to_end(&mut end)?;
    let begin = end.iter().position(|b| *b == b'\n').map_or(0, |at| at + 1);
    file.set_len(0)?;
    file.write_all(&end[begin..])?;
    Ok(true)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_long_log_keeps_its_end_and_goes_on() {
        let folder = tempfile::tempdir().unwrap();
        let log = folder.path().join("iogridd.log");
        // As launchd has it.
        let open = File::options().create(true).append(true).open(&log);
        let mut service = open.unwrap();
        for n in 100..200 {
            writeln!(service, "line {n}").unwrap();
        }
        assert!(!cut(&log, 900, 50).unwrap());
        assert!(cut(&log, 899, 50).unwrap());
        writeln!(service, "line 200").unwrap();
        let text = std::fs::read_to_string(&log).unwrap();
        assert_eq!(
            text,
            "line 195\nline 196\nline 197\nline 198\nline 199\nline 200\n"
        );
        assert!(cut(&folder.path().join("none"), 1, 1).is_err());
    }
}
