//! How a machine came to its end when Tart itself does not say it: what macOS tells about the
//! process, and what it wrote down about a crash. A program that crashes says nothing on its
//! error stream.

use std::fmt;
use std::io::{self, Read};
use std::path::Path;
use std::time::{Duration, SystemTime};

use serde_json::Value;

/// Where macOS puts the report of a program that has crashed.
pub(crate) const REPORTS: &str = "/Library/Logs/DiagnosticReports";
/// Tart, and the program of macOS in which its machine runs.
const PROGRAMS: [&str; 2] = ["tart", "com.apple.Virtualization"];
/// It took macOS some seconds to write one.
pub(crate) const REPORT_LIMIT: Duration = Duration::from_secs(5);
/// One has 30 to 200 KB.
const LONGEST: u64 = 4 * 1024 * 1024;
/// So many functions are named, the last one first.
const FUNCTIONS: usize = 4;
/// These are in every crash of their kind.
const OF_EACH: [&str; 3] = ["__pthread_kill", "pthread_kill", "abort"];

/// How a process ended, as the kernel says it: the status of `wait`, and on a Mac above it
/// why macOS itself has ended it (`NOTE_EXIT_DETAIL`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct End(pub(crate) i32);

impl End {
    fn signal(self) -> Option<i32> {
        Some(self.0 & 0x7f).filter(|n| *n != 0)
    }

    /// Nobody has said why: it was killed or has crashed, or its machine stopped by itself.
    pub(crate) fn is_strange(self) -> bool {
        self.0 & 0xffff == 0 || self.signal().is_some()
    }
}

impl fmt::Display for End {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self.signal() {
            Some(n) => f.write_str(&name_of(n))?,
            None => write!(f, "exit code {}", self.0 >> 8 & 0xff)?,
        }
        for (bit, why) in [
            (0x1_0000, "macOS could not decrypt it"),
            (0x2_0000, "macOS had no memory for it"),
            (0x4_0000, "macOS refused its signature"),
        ] {
            if self.0 & bit != 0 {
                write!(f, ", {why}")?;
            }
        }
        Ok(())
    }
}

fn name_of(signal: i32) -> String {
    #[cfg(unix)]
    if let Ok(known) = nix::sys::signal::Signal::try_from(signal) {
        return known.as_str().into();
    }
    format!("signal {signal}")
}

/// The newest report in `folder` about a machine that began at `since`, in a few words.
pub(crate) fn crash(folder: &Path, since: SystemTime) -> io::Result<Option<String>> {
    let mut newest = None;
    for entry in std::fs::read_dir(folder)? {
        let entry = entry?;
        let name = entry.file_name();
        let name = name.to_string_lossy();
        if !name.ends_with(".ips") || !PROGRAMS.iter().any(|p| name.starts_with(p)) {
            continue;
        }
        let written = entry.metadata()?.modified()?;
        if written >= since && newest.as_ref().is_none_or(|(t, _)| written > *t) {
            newest = Some((written, entry.path()));
        }
    }
    let Some((_, path)) = newest else {
        return Ok(None);
    };
    let mut text = String::new();
    std::fs::File::open(&path)?
        .take(LONGEST)
        .read_to_string(&mut text)?;
    // It may be half written.
    Ok(in_words(&text))
}

/// The kind of the crash, what the program said about it, and where it was. A report is a line
/// of JSON and then the rest of it. Nothing else is taken: there are names of folders in it.
fn in_words(report: &str) -> Option<String> {
    let report: Value = serde_json::from_str(report.split_once('\n')?.1).ok()?;
    let text = |v: &Value| v.as_str().map(String::from);
    let mut words: Vec<String> = text(&report["procName"]).into_iter().collect();
    words.extend(text(&report["exception"]["type"]));
    let said = report["asi"]
        .as_object()
        .into_iter()
        .flat_map(|a| a.values());
    let said = said.filter_map(Value::as_array).flatten().filter_map(text);
    words.extend(said.filter(|s| !s.contains('/')).take(2));
    let threads = report["threads"].as_array();
    let crashed = threads.and_then(|t| t.iter().find(|t| t["triggered"] == true));
    let frames = crashed.and_then(|t| t["frames"].as_array());
    let functions = frames
        .into_iter()
        .flatten()
        .filter_map(|f| text(&f["symbol"]));
    let mut functions = functions.filter(|f| !OF_EACH.contains(&f.as_str()));
    words.extend(functions.by_ref().take(FUNCTIONS));
    let short = |w: String| w.chars().take(60).map(plain).collect::<String>();
    let words: Vec<String> = words.into_iter().map(short).collect();
    (!words.is_empty()).then(|| words.join(", "))
}

fn plain(c: char) -> char {
    if c.is_control() {
        ' '
    } else {
        c
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const REPORT: &str = r#"{"app_name":"tart","timestamp":"2026-12-26 18:08:56.00 +0400","bug_type":"309"}
{
  "procName" : "tart",
  "procPath" : "/usr/local/libexec/iogrid/tart.app/Contents/MacOS/tart",
  "userID" : 450,
  "exception" : {"codes":"0x0000000000000000, 0x0000000000000000","type":"EXC_CRASH","signal":"SIGABRT"},
  "asi" : {"libsystem_c.dylib":["abort() called"],"x":["in /private/var/iogrid/x"]},
  "threads" : [
    {"id":1,"frames":[{"symbol":"start_wqthread"}]},
    {"triggered":true,"id":2,"frames":[{"symbol":"__pthread_kill"},{"symbol":"pthread_kill"},
     {"symbol":"abort"},{"symbol":"_RegisterApplication.cold.1"},{"imageOffset":7},
     {"symbol":"_RegisterApplication"},{"symbol":"GetCurrentProcess"},{"symbol":"a\nb"},{"symbol":"no more"}]}
  ]
}"#;

    #[test]
    fn a_report_is_told_in_a_few_words() {
        assert_eq!(
            in_words(REPORT).unwrap(),
            "tart, EXC_CRASH, abort() called, _RegisterApplication.cold.1, \
             _RegisterApplication, GetCurrentProcess, a b"
        );
        let long = REPORT.replace("GetCurrentProcess", &"x".repeat(500));
        assert!(in_words(&long).unwrap().len() < 300);
        // One that is not whole, or that is none.
        assert_eq!(in_words(&REPORT[..REPORT.len() - 9]), None);
        for strange in [
            "",
            "{}",
            "{}\n[]",
            "{}\n{}",
            "{}\n{\"threads\":7,\"asi\":[1]}",
        ] {
            assert_eq!(in_words(strange), None, "{strange}");
        }
    }

    #[test]
    fn only_a_new_report_about_a_machine_counts() {
        let dir = tempfile::tempdir().unwrap();
        let begun = SystemTime::now() - Duration::from_secs(60);
        let put = |name: &str, about: &str, age: u64| {
            let path = dir.path().join(name);
            std::fs::write(&path, REPORT.replace("\"tart\"", &format!("{about:?}"))).unwrap();
            let file = std::fs::File::options().write(true).open(path).unwrap();
            let at = SystemTime::now() - Duration::from_secs(age);
            file.set_modified(at).unwrap();
        };
        put("tart-1.ips", "of yesterday", 86400);
        put("Safari-1.ips", "of the owner", 1);
        put("tart-2.txt", "no report", 1);
        assert_eq!(crash(dir.path(), begun).unwrap(), None);
        put("tart-2.ips", "tart", 30);
        put(
            "com.apple.Virtualization.VirtualMachine-1.ips",
            "machine",
            10,
        );
        let found = crash(dir.path(), begun).unwrap().unwrap();
        assert!(found.starts_with("machine, EXC_CRASH"), "{found}");
        assert!(crash(&dir.path().join("none"), begun).is_err());
    }

    #[test]
    fn an_end_is_told_as_people_know_it() {
        for (status, words, strange) in [
            (0, "exit code 0", true),
            (1 << 8, "exit code 1", false),
            (255 << 8, "exit code 255", false),
            (6, "SIGABRT", true),
            (0x80 | 5, "SIGTRAP", true),
            (0x4_0000 | 9, "SIGKILL, macOS refused its signature", true),
            (0x2_0000 | 9, "SIGKILL, macOS had no memory for it", true),
        ] {
            let end = End(status);
            assert_eq!(
                (end.to_string().as_str(), end.is_strange()),
                (words, strange)
            );
        }
    }
}
