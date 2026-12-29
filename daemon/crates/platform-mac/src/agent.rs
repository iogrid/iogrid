//! The part of iogridd in the session of the person who installed it: an agent of launchd, which asks macOS what it
//! says to nobody else (`crates/core/src/reader.rs`). It is there only while help with signing in is on, and all of
//! this runs in the account of that person: root writes nothing into his home folder.

use std::io;
use std::path::Path;
use std::time::Duration;

use crate::service::Mac;

/// Its name for launchd, and that of its file in `~/Library/LaunchAgents`.
pub const LABEL: &str = "org.iogrid.sign-in-help";
/// The command of iogridd that it runs.
pub const READER: &str = "sign-in-reader";

/// `program` is the path of iogridd.
fn file(program: &str) -> String {
    let program = program.replace('&', "&amp;").replace('<', "&lt;");
    format!(
        r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- iogridd puts this here while help with signing in is on, and takes it away with it. -->
<plist version="1.0">
<dict>
  <key>Label</key><string>{LABEL}</string>
  <key>ProgramArguments</key>
  <array>
    <string>{program}</string>
    <string>{READER}</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
</dict>
</plist>
"#
    )
}

impl Mac {
    /// Puts the agent into this home folder and starts it in the session of this account, also when it was there.
    #[cfg(unix)]
    pub fn put_agent(&self, home: &Path, uid: u32, program: &Path) -> io::Result<()> {
        use std::os::unix::fs::PermissionsExt;
        let error = |why: &str| io::Error::other(why.to_owned());
        let program = program.to_str().ok_or_else(|| error("no path"))?;
        let folder = home.join("Library/LaunchAgents");
        std::fs::create_dir_all(&folder)?;
        // launchd reads only what ends with .plist, so it never sees the half of it.
        let (new, its) = (
            folder.join(format!("{LABEL}.new")),
            folder.join(format!("{LABEL}.plist")),
        );
        std::fs::write(&new, file(program))?;
        std::fs::set_permissions(&new, std::fs::Permissions::from_mode(0o644))?;
        std::fs::rename(&new, &its)?;
        self.end_agent(uid);
        let (domain, its) = (format!("gui/{uid}"), its.display().to_string());
        // The one before may still be ending.
        for _ in 0..10 {
            if self.works("/bin/launchctl", &["bootstrap", &domain, &its]) {
                return Ok(());
            }
            std::thread::sleep(Duration::from_millis(if cfg!(test) { 1 } else { 500 }));
        }
        Err(error("launchd does not start it"))
    }

    /// Takes the agent away. It may be the one that calls this: then it does not return.
    pub fn take_agent(&self, home: &Path, uid: u32) -> io::Result<()> {
        let file = home.join(format!("Library/LaunchAgents/{LABEL}.plist"));
        let gone = match std::fs::remove_file(file) {
            Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
            _ => Ok(()),
        };
        self.end_agent(uid);
        gone
    }

    fn end_agent(&self, uid: u32) {
        self.works(
            "/bin/launchctl",
            &["bootout", &format!("gui/{uid}/{LABEL}")],
        );
    }
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    /// It writes down what it is asked, and begins to work at the third time.
    const LAUNCHCTL: &str = r#"#!/bin/sh
calls=$(dirname "$(dirname "$0")")/calls
echo "$*" >>"$calls"
[ "$1" != bootstrap ] || [ "$(grep -c bootstrap "$calls")" -ge 3 ]
"#;

    #[test]
    fn the_agent_comes_and_goes() {
        let dir = tempfile::tempdir().unwrap();
        let (home, bin) = (dir.path().join("home"), dir.path().join("bin"));
        std::fs::create_dir_all(&bin).unwrap();
        // Not written by this process, see the tests of the service.
        let script = dir.path().join("script");
        std::fs::write(&script, LAUNCHCTL).unwrap();
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
        let mut copy = std::process::Command::new("/bin/cp");
        let copied = copy
            .arg("-p")
            .arg(&script)
            .arg(bin.join("launchctl"))
            .status();
        assert!(copied.unwrap().success());
        let mac = Mac::in_a_test(dir.path());
        let calls = || std::fs::read_to_string(dir.path().join("calls")).unwrap_or_default();

        let agent = home.join("Library/LaunchAgents/org.iogrid.sign-in-help.plist");
        for _ in 0..2 {
            mac.put_agent(&home, 501, Path::new("/usr/local/a&b/iogridd"))
                .unwrap();
        }
        let text = std::fs::read_to_string(&agent).unwrap();
        assert!(text.contains(
            "<string>/usr/local/a&amp;b/iogridd</string>\n    <string>sign-in-reader</string>"
        ));
        let mode = agent.metadata().unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o644);
        let start = format!("bootstrap gui/501 {}\n", agent.display());
        let end = "bootout gui/501/org.iogrid.sign-in-help\n";
        assert_eq!(calls(), format!("{end}{start}{start}{start}{end}{start}"));
        let around = std::fs::read_dir(agent.parent().unwrap()).unwrap().count();
        assert_eq!(around, 1);

        for _ in 0..2 {
            mac.take_agent(&home, 501).unwrap();
            assert!(!agent.exists());
        }
        assert!(calls().ends_with(&format!("{start}{end}{end}")));
    }
}
