//! Where a build lives, its VM or its folder on this Mac, and how a script runs
//! there.
//!
//! A script goes in over standard input, because it holds the customer's
//! settings and secrets: a command line can be read by every program on the Mac.

use std::ffi::OsString;
use std::io;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::atomic::{AtomicI32, Ordering};
use std::time::Duration;

use bytes::Bytes;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWriteExt};
use tokio::process::{Child, ChildStdin, Command};
use tokio::sync::mpsc;
use tokio::time::Instant;
use uuid::Uuid;

use crate::logs::Masker;
use crate::mac::{self, Tools};

/// The end of a script is a line of its own with a random word (`$0`) and the
/// exit code. `tart exec` also ends with 1 when it loses the VM, so without that
/// line nobody knows how the script ended.
const VM_SHELL: &str = r#"script="$(cat)"; exec </dev/null
mkdir -p "$HOME/build" && cd "$HOME/build" || exit 1
( eval "$script" ); printf '\n%s %s\n' "$0" "$?""#;

/// On the Mac itself nothing deletes what a script leaves running. So standard
/// input stays open while the build is wanted. When it closes, also because this
/// program was killed, the whole process group dies.
const FOLDER_SHELL: &str = r#"IFS= read -r -d '' script; exec 3<&0 </dev/null
( cat <&3 >/dev/null 2>&1; kill -KILL 0 ) >/dev/null 2>&1 &
( exec 3<&-; eval "$script" ); printf '\n%s %s\n' "$0" "$?""#;

/// How long output may still come after the script has ended.
const AFTER_END: Duration = Duration::from_secs(2);
/// Limit for the question whether a VM still answers, and the pause before the next
/// try. A build can end the program in the VM that answers; macOS starts it again.
const ANSWER_LIMIT: Duration = Duration::from_secs(20);
const ANSWER_PAUSE: Duration = Duration::from_secs(5);

/// Where a build lives.
#[derive(Debug)]
pub(crate) enum Place {
    /// A running VM; scripts start in `~/build`.
    Vm {
        /// The programs of this Mac.
        tools: Box<Tools>,
        /// Where Tart has the VM.
        home: PathBuf,
        /// The VM's name.
        name: String,
    },
    /// A folder on this Mac.
    Folder {
        /// The folder, only for this build.
        dir: PathBuf,
        /// The process group of the script that runs, 0 for none.
        group: AtomicI32,
    },
}

impl Place {
    pub(crate) fn folder(dir: &Path) -> Self {
        Self::Folder {
            dir: dir.to_path_buf(),
            group: AtomicI32::new(0),
        }
    }

    /// Run `script`, pass on each line of its output without the secrets, and give its
    /// exit code. An error means that nobody knows how it ended.
    pub(crate) async fn run(
        &self,
        script: &str,
        masker: &Masker,
        line: impl FnMut(&'static str, &[u8]),
    ) -> Result<i32, String> {
        let marker = format!("iogrid-exit-{}", Uuid::new_v4().simple());
        let mut command = match self {
            Self::Vm { tools, home, name } => {
                let mut c = tools.tart_child(home);
                c.args(["exec", "-i", name, "/bin/bash", "-lc", VM_SHELL, &marker]);
                c
            }
            Self::Folder { dir, .. } => {
                let mut c = host_shell(dir);
                c.args(["-lc", FOLDER_SHELL, &marker]);
                #[cfg(unix)]
                c.process_group(0);
                c
            }
        };
        command.stdout(Stdio::piped()).stderr(Stdio::piped());
        let mut child = spawn(command.stdin(Stdio::piped()))?;
        if let Self::Folder { group, .. } = self {
            let id = child.id().and_then(|id| i32::try_from(id).ok());
            group.store(id.unwrap_or(0), Ordering::Relaxed);
        }
        let stdin = child.stdin.take();
        // At the same time: a login shell may print before it reads.
        let (stdin, (code, last_words)) = tokio::join!(
            self.send_script(stdin, script),
            read_output(&mut child, &marker, masker, line)
        );
        drop(stdin);
        let status = tokio::time::timeout(AFTER_END, child.wait()).await;
        drop(child);
        self.end().await;
        code.ok_or_else(|| match status {
            Ok(Ok(s)) => format!("{s}; {last_words}"),
            _ => last_words,
        })
    }

    /// Whether scripts can still run here.
    pub(crate) async fn answers(&self) -> bool {
        for pause in [Duration::ZERO, ANSWER_PAUSE, ANSWER_PAUSE] {
            tokio::time::sleep(pause).await;
            if self.answers_now(ANSWER_LIMIT).await {
                return true;
            }
        }
        false
    }

    pub(crate) async fn answers_now(&self, limit: Duration) -> bool {
        let Self::Vm { tools, home, name } = self else {
            return true;
        };
        let mut command = tools.tart_child(home);
        // The program that answers is in the hands of the customer.
        mac::succeeds(command.args(["exec", name, "true"]), limit).await
    }

    /// End what the last script left running on this Mac, and wait until it is
    /// gone: it could still write. A VM takes its programs with it.
    pub(crate) async fn end(&self) {
        #[cfg(unix)]
        if let Self::Folder { group, .. } = self {
            let id = group.swap(0, Ordering::Relaxed);
            if id > 1 {
                end_group(nix::unistd::Pid::from_raw(id)).await;
            }
        }
    }

    /// Hand the script over. An error is not reported here: then the line with
    /// the exit code is missing.
    async fn send_script(&self, stdin: Option<ChildStdin>, script: &str) -> Option<ChildStdin> {
        let mut pipe = stdin?;
        let _ = pipe.write_all(script.as_bytes()).await;
        match self {
            Self::Vm { .. } => None,
            Self::Folder { .. } => {
                let _ = pipe.write_all(b"\0").await;
                Some(pipe)
            }
        }
    }

    /// Append `data` to `file`, a fixed name in the build's folder.
    pub(crate) async fn append(&self, file: &'static str, data: Bytes) -> Result<(), String> {
        let mut command = self.plain(&format!("cat >> {file}"), true);
        command.stdout(Stdio::null()).stderr(Stdio::piped());
        let mut child = spawn(command.stdin(Stdio::piped()))?;
        let pipe = child.stdin.take();
        let write = async move {
            if let Some(mut pipe) = pipe {
                let _ = pipe.write_all(&data).await;
            }
        };
        let ((), said) = tokio::join!(write, mac::end_of(child.stderr.take()));
        let status = child.wait().await.map_err(|e| e.to_string())?;
        if status.success() {
            return Ok(());
        }
        Err(format!("{status}; {}", last_line(&said)))
    }

    /// Read `file`, a fixed name in the build's folder, as a stream. The stream
    /// ends with an error when the file did not come through whole.
    pub(crate) fn read(
        &self,
        file: &'static str,
    ) -> Result<mpsc::Receiver<io::Result<Bytes>>, String> {
        let mut command = self.plain(&format!("cat {file}"), false);
        command.stdout(Stdio::piped()).stderr(Stdio::null());
        let mut child = spawn(command.stdin(Stdio::null()))?;
        let mut stdout = child.stdout.take().ok_or("no output")?;
        let (tx, rx) = mpsc::channel(8);
        tokio::spawn(async move {
            loop {
                let mut chunk = vec![0; 128 * 1024];
                let item = match stdout.read(&mut chunk).await {
                    Ok(0) => break,
                    Ok(n) => {
                        chunk.truncate(n);
                        Ok(Bytes::from(chunk))
                    }
                    Err(e) => Err(e),
                };
                if tx.send(item).await.is_err() {
                    return; // the upload is over, `child` is killed on drop
                }
            }
            match child.wait().await {
                Ok(s) if s.success() => {}
                _ => {
                    let _ = tx
                        .send(Err(io::Error::other("reading stopped early")))
                        .await;
                }
            }
        });
        Ok(rx)
    }

    /// A command without anything of the customer in it.
    fn plain(&self, text: &str, stdin: bool) -> Command {
        match self {
            Self::Vm { tools, home, name } => {
                let mut c = tools.tart_child(home);
                c.arg("exec");
                if stdin {
                    c.arg("-i");
                }
                let text = format!("cd \"$HOME/build\" && {text}");
                c.args([name, "/bin/bash", "-c", &text]);
                c
            }
            Self::Folder { dir, .. } => {
                let mut c = host_shell(dir);
                c.args(["-c", text]);
                c
            }
        }
    }
}

const HOMEBREW: &str = "/opt/homebrew/bin:/usr/local/bin";

/// A shell on this Mac in the build's folder. Of this program's own settings it
/// gets only what a login shell needs.
fn host_shell(dir: &Path) -> Command {
    let mut c = Command::new("/bin/bash");
    c.current_dir(dir).env_clear();
    if let Some(home) = home_for(dir, std::env::var_os("HOME")) {
        // Apple's programs take the folder of the account, which nobody can write in for
        // that of a service, unless this names another one.
        c.env("HOME", &home).env("CFFIXED_USER_HOME", home);
    }
    for name in ["USER", "LOGNAME", "SHELL", "PATH", "LANG"] {
        if let Some(value) = std::env::var_os(name) {
            c.env(name, value);
        }
    }
    // The owner's own build finds what he has installed. The service itself does not.
    let path = std::env::var("PATH").unwrap_or_default();
    c.env("PATH", format!("{HOMEBREW}:{path}"));
    c.env("TMPDIR", dir.join("tmp"));
    c
}

/// The home folder for a build in `dir`: that of the person who runs this program. The one
/// of the service is its state folder, with its key, so a build gets its own there.
fn home_for(dir: &Path, home: Option<OsString>) -> Option<OsString> {
    let state_dir = dir.parent().and_then(Path::parent);
    if home.is_some() && home.as_deref().map(Path::new) == state_dir {
        return Some(dir.join("home").into());
    }
    home
}

#[cfg(unix)]
async fn end_group(group: nix::unistd::Pid) {
    use nix::sys::signal::{killpg, Signal};
    for _ in 0..500 {
        // An error means that nobody is left.
        if killpg(group, Signal::SIGKILL).is_err() {
            return;
        }
        tokio::time::sleep(Duration::from_millis(10)).await;
    }
    tracing::error!(%group, "programs of a build do not end");
}

/// Start a program that dies with the future that waits for it.
pub(crate) fn spawn(command: &mut Command) -> Result<Child, String> {
    let started = command.kill_on_drop(true).spawn();
    started.map_err(|e| {
        let program = command.as_std().get_program().to_string_lossy();
        format!("{program}: {e}")
    })
}

/// Read both streams up to the line with the exit code. Returns the code and the
/// last line of the error stream.
async fn read_output(
    child: &mut Child,
    marker: &str,
    masker: &Masker,
    mut line: impl FnMut(&'static str, &[u8]),
) -> (Option<i32>, String) {
    let (mut out, mut err) = (child.stdout.take(), child.stderr.take());
    let (mut out_lines, mut err_lines) = (Lines::default(), Lines::default());
    let mut out_chunk = vec![0; 16 * 1024];
    let mut err_chunk = vec![0; 16 * 1024];
    let mut code = None;
    let mut last_words = String::new();
    let mut until = Instant::now();
    while out.is_some() || err.is_some() {
        tokio::select! {
            n = read_some(&mut out, &mut out_chunk), if out.is_some() => {
                let take = |raw: &[u8], masked: &[u8]| match end_of_script(raw, marker) {
                    Some(c) => {
                        code = Some(c);
                        until = Instant::now() + AFTER_END;
                    }
                    None => line("stdout", masked),
                };
                if n == 0 {
                    out = None;
                    out_lines.finish(masker, take);
                } else {
                    out_lines.feed(&out_chunk[..n], masker, take);
                }
            }
            n = read_some(&mut err, &mut err_chunk), if err.is_some() => {
                let take = |_: &[u8], masked: &[u8]| {
                    if !masked.is_empty() {
                        last_words = String::from_utf8_lossy(masked).into_owned();
                    }
                    line("stderr", masked);
                };
                if n == 0 {
                    err = None;
                    err_lines.finish(masker, take);
                } else {
                    err_lines.feed(&err_chunk[..n], masker, take);
                }
            }
            // Something the build left running can keep the streams open.
            () = tokio::time::sleep_until(until), if code.is_some() => break,
        }
        // However fast the output comes, a stop and the time limit get their turn.
        tokio::task::yield_now().await;
    }
    (code, last_words)
}

/// 0 means that the stream is over.
async fn read_some(stream: &mut Option<impl AsyncRead + Unpin>, chunk: &mut [u8]) -> usize {
    match stream {
        Some(s) => s.read(chunk).await.unwrap_or(0),
        None => 0,
    }
}

/// The build knows the word too (`$0`), so it can only say what a shell can.
fn end_of_script(line: &[u8], marker: &str) -> Option<i32> {
    let line = std::str::from_utf8(line).ok()?;
    let code: u8 = line.strip_prefix(marker)?.trim().parse().ok()?;
    Some(code.into())
}

/// The last line with text in `output`.
pub(crate) fn last_line(output: &[u8]) -> String {
    String::from_utf8_lossy(output)
        .lines()
        .map(str::trim)
        .rfind(|l| !l.is_empty())
        .unwrap_or_default()
        .to_string()
}

/// Cuts a stream into lines, and gives each of them as it came and without secrets.
#[derive(Default)]
struct Lines {
    rest: Vec<u8>,
    /// So many bytes of `rest` belong to a secret that began in a part of this line
    /// which has already gone out.
    hidden: usize,
}

impl Lines {
    fn feed(&mut self, chunk: &[u8], masker: &Masker, mut line: impl FnMut(&[u8], &[u8])) {
        let mut searched = self.rest.len();
        // A log has no zero bytes. Between the letters of a secret, as in UTF-16, they
        // would keep the masker from seeing it.
        self.rest.extend(chunk.iter().filter(|b| **b != 0));
        let mut start = 0;
        while let Some(n) = self.rest[searched..].iter().position(|b| *b == b'\n') {
            let end = searched + n;
            let raw = trim_cr(&self.rest[start..end]);
            line(raw, &masker.hide(raw, std::mem::take(&mut self.hidden)));
            start = end + 1;
            searched = start;
        }
        self.rest.drain(..start);
        // A line without end is passed on in parts.
        while let Some(front) = masker.cut(&self.rest, self.hidden) {
            line(&self.rest[..front.len], &front.masked);
            self.hidden = front.hidden;
            let len = front.len;
            self.rest.drain(..len);
        }
    }

    fn finish(&mut self, masker: &Masker, mut line: impl FnMut(&[u8], &[u8])) {
        if !self.rest.is_empty() {
            let raw = trim_cr(&self.rest);
            line(raw, &masker.hide(raw, self.hidden));
            self.rest.clear();
        }
    }
}

fn trim_cr(line: &[u8]) -> &[u8] {
    line.strip_suffix(b"\r").unwrap_or(line)
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;
    use crate::tests::NO_GUARD;

    fn folder() -> (tempfile::TempDir, Place) {
        let dir = tempfile::tempdir().unwrap();
        std::fs::create_dir(dir.path().join("tmp")).unwrap();
        let place = Place::folder(dir.path());
        (dir, place)
    }

    async fn run(place: &Place, script: &str) -> (Result<i32, String>, Vec<String>) {
        let mut seen = Vec::new();
        let code = place
            .run(script, &Masker::default(), |stream, l| {
                seen.push(format!("{stream}: {}", String::from_utf8_lossy(l)));
            })
            .await;
        (code, seen)
    }

    #[test]
    fn a_build_in_the_service_does_not_write_beside_its_key() {
        let state = Path::new("/private/var/iogrid");
        let dir = state.join("ios-builds/one");
        let of = |home: &str| home_for(&dir, Some(home.into())).unwrap();
        assert_eq!(of("/private/var/iogrid"), dir.join("home"));
        assert_eq!(of("/Users/me"), "/Users/me");
        assert_eq!(home_for(&dir, None), None);
    }

    #[test]
    fn the_owners_own_build_finds_what_he_has_installed() {
        let shell = host_shell(Path::new("/x"));
        let mut set = shell.as_std().get_envs();
        let path = set.find_map(|(name, value)| (name == "PATH").then_some(value?));
        let path = path.unwrap().to_str().unwrap();
        assert!(
            path.starts_with("/opt/homebrew/bin:/usr/local/bin:"),
            "{path}"
        );
    }

    #[tokio::test]
    async fn the_exit_code_and_both_streams_come_back() {
        let (_dir, place) = folder();
        let (code, seen) = run(&place, "echo out; echo err >&2; printf last; exit 7").await;
        assert_eq!(code, Ok(7));
        for expected in ["stdout: out", "stderr: err", "stdout: last"] {
            assert!(seen.iter().any(|l| l == expected), "{expected} in {seen:?}");
        }
        assert!(!seen.iter().any(|l| l.contains("iogrid-exit-")), "{seen:?}");
    }

    #[tokio::test]
    async fn a_build_can_only_tell_the_exit_code_of_a_shell() {
        let (_dir, place) = folder();
        let (code, _) = run(&place, "echo \"$0 -1\"; echo \"$0 4711\"; exit 3").await;
        assert_eq!(code, Ok(3));
    }

    // Some programs write UTF-16.
    #[tokio::test]
    async fn a_secret_with_zero_bytes_between_its_letters_is_masked() {
        let (_dir, place) = folder();
        let masker = Masker::new(
            &[("A".to_string(), "hunter22".to_string())]
                .into_iter()
                .collect(),
        );
        let mut seen = Vec::new();
        let script = r"printf 'x=h\0u\0n\0t\0e\0r\0002\0002\0\n\0'; printf 'h\0u\0n\0ter22' >&2";
        let line = |_, l: &[u8]| seen.push(String::from_utf8_lossy(l).into_owned());
        assert_eq!(place.run(script, &masker, line).await, Ok(0));
        seen.retain(|l| !l.is_empty());
        seen.sort();
        assert_eq!(seen, ["***", "x=***"]);
    }

    #[tokio::test]
    async fn a_shell_that_dies_is_not_an_exit_code() {
        let (_dir, place) = folder();
        let (code, _) = run(&place, "echo help >&2; kill -KILL 0").await;
        assert!(code.unwrap_err().contains("help"));
    }

    // Standard input closes when the build is not wanted any more, and also when
    // this program is killed. Nothing of the build may go on then.
    #[tokio::test]
    async fn nothing_goes_on_when_the_build_is_dropped() {
        let (dir, place) = folder();
        let alive = dir.path().join("alive");
        let script = "( for n in $(seq 400); do date +%s%N > alive; sleep 0.05; done ) & wait";
        let begun = async {
            while !alive.exists() {
                tokio::time::sleep(Duration::from_millis(20)).await;
            }
        };
        tokio::select! {
            ended = run(&place, script) => panic!("{ended:?}"),
            () = begun => {}
        }
        for _ in 0..20 {
            let before = std::fs::read_to_string(&alive).unwrap();
            tokio::time::sleep(Duration::from_millis(500)).await;
            if std::fs::read_to_string(&alive).unwrap() == before {
                return;
            }
        }
        panic!("it goes on");
    }

    #[tokio::test]
    async fn nothing_goes_on_after_the_end_of_a_script() {
        let (dir, place) = folder();
        let script = format!(
            "{NO_GUARD}
             ( for n in $(seq 400); do date +%s%N > alive; sleep 0.05; done ) &
             until [ -e alive ]; do sleep 0.05; done; exit 3"
        );
        assert_eq!(run(&place, &script).await.0, Ok(3));
        let alive = dir.path().join("alive");
        let before = std::fs::read_to_string(&alive).unwrap();
        tokio::time::sleep(Duration::from_millis(500)).await;
        assert_eq!(std::fs::read_to_string(&alive).unwrap(), before);
    }

    #[tokio::test]
    async fn a_build_does_not_get_the_settings_of_this_program() {
        let (_dir, place) = folder();
        let (_, seen) = run(&place, "env").await;
        assert!(std::env::var_os("CARGO_PKG_NAME").is_some());
        assert!(
            !seen.iter().any(|l| l.contains("CARGO_PKG_NAME")),
            "{seen:?}"
        );
    }

    #[tokio::test]
    async fn files_go_in_and_come_out_whole() {
        let (_dir, place) = folder();
        let data: Vec<u8> = (0..300_000_u32).map(|n| (n % 251) as u8).collect();
        for part in data.chunks(170_000) {
            place
                .append("source.tar.gz", Bytes::copy_from_slice(part))
                .await
                .unwrap();
        }
        let mut stream = place.read("source.tar.gz").unwrap();
        let mut back = Vec::new();
        while let Some(chunk) = stream.recv().await {
            back.extend_from_slice(&chunk.unwrap());
        }
        assert!(back == data);
        // A missing file is an error, not an empty one.
        let mut stream = place.read("result").unwrap();
        assert!(stream.recv().await.unwrap().is_err());
    }
}
