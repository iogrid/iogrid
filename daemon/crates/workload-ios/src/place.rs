//! Where a build lives, its VM or its folder on this Mac, and how a script runs
//! there.
//!
//! A script goes in over standard input, because it holds the customer's
//! settings and secrets: a command line can be read by every program on the Mac.

use std::convert::Infallible;
use std::ffi::OsString;
use std::io;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::atomic::{AtomicI32, Ordering};
use std::sync::{Arc, OnceLock};
use std::time::Duration;

use bytes::Bytes;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWriteExt};
use tokio::process::{Child, ChildStdin, Command};
use tokio::sync::{mpsc, watch};
use tokio::time::Instant;
use uuid::Uuid;

use crate::logs::Masker;
use crate::mac::{self, Tools};

/// The end of a script is a line of its own with a random word (`$0`) and the
/// exit code. `tart exec` also ends with 1 when it loses the VM, so without that
/// line nobody knows how the script ended. A script that ends its whole group (`kill 0`)
/// must not end this shell too. The shell in brackets does not take the `trap` over.
const VM_SHELL: &str = r#"script="$(cat)"; exec </dev/null
mkdir -p "$HOME/build" && cd "$HOME/build" || exit 1
trap : HUP INT TERM
( eval "$script" ); printf '\n%s %s\n' "$0" "$?""#;

/// On the Mac itself nothing deletes what a script leaves running. So standard
/// input stays open while the build is wanted. When it closes, also because this
/// program was killed, the whole process group dies.
const FOLDER_SHELL: &str = r#"IFS= read -r -d '' script; exec 3<&0 </dev/null
( cat <&3 >/dev/null 2>&1; kill -KILL 0 ) >/dev/null 2>&1 &
( exec 3<&-; eval "$script" ); printf '\n%s %s\n' "$0" "$?""#;

/// Runs a command in a VM and has it wait for this Mac, so that nothing it says is lost. It
/// is for the Perl of the VM, so nothing has to be put into an image.
const FLOW: &str = include_str!("flow.pl");
/// So much of it may be on the way. From twice as much on a VM with macOS 15 loses bytes.
pub(crate) const ON_THE_WAY: usize = 128 * 1024;
/// The longest piece of it, without its head.
const PIECE: usize = 16 * 1024;
/// One answer of this Mac is for so much.
pub(crate) const ANSWERED: usize = 16 * 1024;
/// The command is over: so many seconds without an answer, and the VM asks whether all has come.
const ASKS_AFTER: &str = if cfg!(test) { "0.7" } else { "10" };
/// A file of which nothing comes for so long does not come any more.
const STILL: Duration = Duration::from_secs(if cfg!(test) { 2 } else { 30 });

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
                let mut c = in_vm(tools, home, name);
                c.args(["/bin/bash", "-lc", VM_SHELL, &marker]);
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
        let in_vm = matches!(self, Self::Vm { .. });
        let (came, coming) = watch::channel(0);
        let came = |n| {
            if in_vm {
                came.send_modify(|all| *all += n);
            }
        };
        // At the same time: a login shell may print before it reads.
        let said = tokio::select! {
            said = read_output(&mut child, in_vm, &marker, masker, came, line) => said,
            never = feed(stdin, script, coming) => match never {},
        };
        let status = tokio::time::timeout(AFTER_END, child.wait()).await;
        drop(child);
        self.end().await;
        let (code, last_words) = said?;
        // The last words are the customer's, so they never stand alone: that would be `LOST`.
        code.ok_or_else(|| match status {
            // A shell that ends well has said its code before that.
            Ok(Ok(s)) if in_vm && s.success() => LOST.into(),
            Ok(Ok(s)) => format!("{s}; {last_words}"),
            _ => format!("it does not end; {last_words}"),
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

    /// Read `file`, a fixed name in the build's folder, as a stream of `size` bytes. When they
    /// do not all come through the stream ends with an error, and `why` has it too.
    pub(crate) fn read(
        &self,
        file: &'static str,
        size: u64,
        why: Arc<OnceLock<String>>,
    ) -> Result<mpsc::Receiver<io::Result<Bytes>>, String> {
        let mut command = match self {
            Self::Vm { tools, home, name } => {
                let mut c = in_vm(tools, home, name);
                c.args(["/bin/bash", "-c", &in_build(&format!("cat {file}"))]);
                c.stdin(Stdio::piped());
                c
            }
            Self::Folder { .. } => {
                let mut c = self.plain(&format!("cat {file}"), false);
                c.stdin(Stdio::null());
                c
            }
        };
        let mut child = spawn(command.stdout(Stdio::piped()).stderr(Stdio::null()))?;
        let mut stdout = child.stdout.take().ok_or("no output")?;
        let mut pieces = matches!(self, Self::Vm { .. }).then(Pieces::default);
        let (came, coming) = watch::channel(0);
        let answers = child.stdin.take();
        let (tx, rx) = mpsc::channel(8);
        let pass = async move {
            let mut left = size;
            loop {
                let mut chunk = vec![0; 128 * 1024];
                match tokio::time::timeout(STILL, stdout.read(&mut chunk)).await {
                    Ok(Ok(0)) => break,
                    Ok(Ok(n)) => {
                        chunk.truncate(n);
                        let mut whole = true;
                        if let Some(pieces) = &mut pieces {
                            let mut of_file = Vec::with_capacity(n);
                            whole = pieces.feed(&chunk, |is_err, part| {
                                if !is_err {
                                    of_file.extend_from_slice(part);
                                }
                            });
                            chunk = of_file;
                        }
                        if whole {
                            left = left.saturating_sub(chunk.len() as u64);
                            // A head alone has nothing for the file.
                            if !chunk.is_empty() && tx.send(Ok(Bytes::from(chunk))).await.is_err() {
                                return; // the upload is over, `child` is killed on drop
                            }
                            came.send_modify(|all| *all += n);
                            continue;
                        }
                        let _ = why.set(LOST.into());
                    }
                    Ok(Err(e)) => _ = why.set(e.to_string()),
                    Err(_) => _ = why.set(format!("nothing came for {} s", STILL.as_secs())),
                }
                let _ = tx.send(Err(io::Error::other("it broke off"))).await;
                return;
            }
            let ended_well = child.wait().await.is_ok_and(|s| s.success());
            if !ended_well || left > 0 {
                let _ = why.set(if ended_well { LOST } else { "it broke off" }.into());
                let _ = tx.send(Err(io::Error::other("it broke off"))).await;
            }
        };
        tokio::spawn(async move {
            tokio::select! {
                () = pass => {}
                never = feed(answers, "", coming) => match never {},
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
                c.args([name, "/bin/bash", "-c", &in_build(text)]);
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

fn in_build(text: &str) -> String {
    format!("cd \"$HOME/build\" && {text}")
}

/// `tart exec` for a command that says much. The command follows.
pub(crate) fn in_vm(tools: &Tools, home: &Path, name: &str) -> Command {
    let mut c = tools.tart_child(home);
    c.args(["exec", "-i", name, "/usr/bin/perl", "-e", FLOW]);
    c.args([ON_THE_WAY, ANSWERED].map(|n| n.to_string()));
    c.arg(ASKS_AFTER);
    c
}

/// Hand the script over, and then say how much has come, for that is what a VM waits for:
/// `coming` has the number of all bytes until now. An error is not reported here: then the line
/// with the exit code is missing. The input stays open until this is dropped.
pub(crate) async fn feed(
    stdin: Option<ChildStdin>,
    script: &str,
    mut coming: watch::Receiver<usize>,
) -> Infallible {
    if let Some(mut pipe) = stdin {
        // A zero byte is the end of it, so there can be none in it.
        let script: Vec<u8> = script.bytes().filter(|b| *b != 0).chain([0]).collect();
        let _ = pipe.write_all(&script).await;
        let mut said = 0;
        while coming.changed().await.is_ok() {
            let answers = *coming.borrow_and_update() / ANSWERED;
            let _ = pipe.write_all(&vec![b'+'; answers - said]).await;
            said = answers;
        }
        std::future::pending::<()>().await;
    }
    std::future::pending().await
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
/// last line of the error stream. Of a VM both come in pieces on the first one, and
/// the second one has only what Tart says itself. The error is `LOST` and no other.
async fn read_output(
    child: &mut Child,
    in_vm: bool,
    marker: &str,
    masker: &Masker,
    came: impl Fn(usize),
    line: impl FnMut(&'static str, &[u8]),
) -> Result<(Option<i32>, String), String> {
    let (mut out, mut err) = (child.stdout.take(), child.stderr.take());
    let mut pieces = in_vm.then(Pieces::default);
    let mut out_chunk = vec![0; 16 * 1024];
    let mut err_chunk = vec![0; 16 * 1024];
    let mut said = Said {
        marker,
        masker,
        line,
        out: Lines::default(),
        err: Lines::default(),
        code: None,
        until: Instant::now(),
        last_words: String::new(),
    };
    while out.is_some() || err.is_some() {
        tokio::select! {
            n = read_some(&mut out, &mut out_chunk), if out.is_some() => {
                came(n);
                let chunk = &out_chunk[..n];
                if n == 0 {
                    out = None;
                } else if let Some(pieces) = &mut pieces {
                    if !pieces.feed(chunk, |is_err, part| said.take(is_err, part)) {
                        if said.code.is_none() {
                            return Err(LOST.into());
                        }
                        // How the script ended came whole, and that stays so.
                        (said.line)("stdout", LOST_AFTER_END.as_bytes());
                        break;
                    }
                } else {
                    said.take(false, chunk);
                }
            }
            n = read_some(&mut err, &mut err_chunk), if err.is_some() => {
                if n == 0 {
                    err = None;
                } else {
                    said.take(true, &err_chunk[..n]);
                }
            }
            // Something the build left running can keep the streams open.
            () = tokio::time::sleep_until(said.until), if said.code.is_some() => break,
        }
        // However fast the output comes, a stop and the time limit get their turn.
        tokio::task::yield_now().await;
    }
    if out.is_none() {
        said.ends(false);
    }
    if err.is_none() {
        said.ends(true);
    }
    Ok((said.code, said.last_words))
}

/// What a script has said until now, on either stream.
struct Said<'a, L> {
    marker: &'a str,
    masker: &'a Masker,
    line: L,
    out: Lines,
    err: Lines,
    code: Option<i32>,
    /// With a code: until then something may still come.
    until: Instant,
    last_words: String,
}

impl<L: FnMut(&'static str, &[u8])> Said<'_, L> {
    fn take(&mut self, is_err: bool, bytes: &[u8]) {
        self.hears(is_err, Some(bytes));
    }

    fn ends(&mut self, is_err: bool) {
        self.hears(is_err, None);
    }

    /// Nothing means that this stream is over.
    fn hears(&mut self, is_err: bool, bytes: Option<&[u8]>) {
        let take = |raw: &[u8], masked: &[u8]| {
            if is_err {
                if !masked.is_empty() {
                    self.last_words = String::from_utf8_lossy(masked).into_owned();
                }
                (self.line)("stderr", masked);
            } else if let Some(code) = end_of_script(raw, self.marker) {
                self.code = Some(code);
                self.until = Instant::now() + AFTER_END;
            } else {
                (self.line)("stdout", masked);
            }
        };
        let lines = if is_err { &mut self.err } else { &mut self.out };
        match bytes {
            Some(bytes) => lines.feed(bytes, self.masker, take),
            None => lines.finish(self.masker, take),
        }
    }
}

/// Why nothing more is taken from a VM of which a piece is missing. That is never the fault of
/// the customer.
pub(crate) const LOST: &str =
    "a part of what the virtual machine said was lost on the way to this Mac";

/// A line for the log, when that happens to what something says that the script has left behind.
const LOST_AFTER_END: &str =
    "[iogrid] a part of what came after the end of the build was lost on the way to this Mac";

/// Takes apart what `flow.pl` has made of the two streams of its command: pieces with a
/// head, which has the stream, the length and a sum over all until there.
#[derive(Default)]
pub(crate) struct Pieces {
    rest: Vec<u8>,
    sum: u32,
}

impl Pieces {
    /// Gives each piece that is whole, and whether it is of the error stream. False means
    /// that something is missing or is not as it was sent.
    pub(crate) fn feed(&mut self, chunk: &[u8], mut piece: impl FnMut(bool, &[u8])) -> bool {
        self.rest.extend_from_slice(chunk);
        let mut start = 0;
        while let Some(([kind, l0, l1, l2, l3, sum @ ..], rest)) =
            self.rest[start..].split_first_chunk::<9>()
        {
            let length = u32::from_be_bytes([*l0, *l1, *l2, *l3]);
            let size = length as usize;
            if !matches!(kind, b'o' | b'e' | b'-') || size > PIECE {
                return false;
            }
            let Some(bytes) = rest.get(..size) else {
                break;
            };
            let all = bytes.iter().map(|b| u32::from(*b));
            self.sum = all.fold(self.sum.wrapping_add(length), u32::wrapping_add);
            if self.sum != u32::from_be_bytes(*sum) {
                return false;
            }
            if *kind != b'-' {
                piece(*kind == b'e', bytes);
            }
            start += 9 + size;
        }
        self.rest.drain(..start);
        true
    }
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

    /// As `flow.pl` sends them.
    fn pieces(parts: &[(u8, &[u8])]) -> Vec<Vec<u8>> {
        let mut sum = 0u32;
        let piece = |(kind, bytes): &(u8, &[u8])| {
            let length = u32::try_from(bytes.len()).unwrap();
            sum = sum.wrapping_add(length + bytes.iter().map(|b| u32::from(*b)).sum::<u32>());
            [
                &[*kind][..],
                &length.to_be_bytes(),
                &sum.to_be_bytes(),
                bytes,
            ]
            .concat()
        };
        parts.iter().map(piece).collect()
    }

    fn taken(chunks: &[&[u8]]) -> (bool, String) {
        let (mut pieces, mut seen) = (Pieces::default(), String::new());
        let whole = chunks.iter().all(|chunk| {
            pieces.feed(chunk, |is_err, bytes| {
                let kind = if is_err { "e" } else { "o" };
                seen += &format!("{kind}:{} ", String::from_utf8_lossy(bytes));
            })
        });
        (whole, seen)
    }

    #[test]
    fn a_piece_that_is_missing_is_noticed() {
        let sent = pieces(&[(b'o', b"one"), (b'e', b"two"), (b'o', b"three")]);
        let all = sent.concat();
        for at in 0..all.len() {
            let (first, second) = all.split_at(at);
            let seen = taken(&[first, second]);
            assert_eq!(seen, (true, "o:one e:two o:three ".into()), "cut at {at}");
            // One byte is another one: if not noticed at once, then something is still missing.
            let mut other = all.clone();
            other[at] ^= 1;
            let (whole, seen) = taken(&[&other]);
            assert!(!whole || seen != "o:one e:two o:three ", "byte {at}");
        }
        assert_eq!(taken(&[&sent[0], &sent[2]]), (false, "o:one ".into()));
        assert_eq!(taken(&[&sent[1]]), (false, String::new()));
        assert_eq!(taken(&[b"Error: something else"]), (false, String::new()));
    }

    // What comes at last when no answer comes: nothing for anybody, but it fills what is missing.
    #[test]
    fn a_piece_for_the_sum_alone_shows_what_is_missing() {
        let sent = pieces(&[(b'o', b"one"), (b'-', &[0; PIECE]), (b'e', b"two")]);
        assert_eq!(taken(&[&sent.concat()]), (true, "o:one e:two ".into()));
        assert_eq!(taken(&[&sent[1]]), (false, String::new()));
        for here in 1..sent[0].len() {
            let seen = taken(&[&sent[0][..here], &sent[1]]);
            assert!(!seen.0, "only {here} bytes have come, and nobody sees it");
        }
    }

    /// `flow.pl` as in a VM, with a command of bash. A build host is not ended with it.
    fn flow(command: &str) -> Child {
        let mut perl = Command::new("/usr/bin/perl");
        perl.args(["-e", FLOW, &ON_THE_WAY.to_string(), &ANSWERED.to_string()]);
        perl.args([ASKS_AFTER, "/bin/bash", "-c", command]);
        perl.stdin(Stdio::piped()).stdout(Stdio::piped());
        perl.stderr(Stdio::piped()).process_group(0);
        spawn(&mut perl).unwrap()
    }

    // A Mac that sends a file on answers late. It is asked each time that nothing more may leave, and gets
    // every byte and the code all the same. A command that only says nothing is not asked for.
    #[tokio::test]
    async fn a_slow_mac_is_asked_and_gets_every_byte() {
        let mut perl = flow("sleep 1.6; seq 1 40000; seq 1 40000; exit 3");
        let (mut stdin, mut stdout) = (perl.stdin.take().unwrap(), perl.stdout.take().unwrap());
        stdin.write_all(&[0]).await.unwrap();
        let (mut all, mut kinds, mut chunk) = (Vec::new(), Vec::new(), vec![0; 65536]);
        let (mut at, mut answered) = (0, 0);
        loop {
            let n = tokio::time::timeout(Duration::from_secs(10), stdout.read(&mut chunk)).await;
            let n = n.expect("it stands still").unwrap();
            if n == 0 {
                break;
            }
            all.extend_from_slice(&chunk[..n]);
            while let Some(&[kind, l0, l1, l2, l3]) = all[at..].first_chunk::<5>() {
                let next = at + 9 + u32::from_be_bytes([l0, l1, l2, l3]) as usize;
                if next > all.len() {
                    break;
                }
                at = next;
                kinds.push(kind);
                if kind == b'-' {
                    let now = all.len() / ANSWERED;
                    let answers = vec![b'+'; now - answered];
                    stdin.write_all(&answers).await.unwrap();
                    answered = now;
                }
            }
        }
        assert_eq!(kinds[0], b'o');
        assert!(kinds.iter().filter(|k| **k == b'-').count() >= 3);
        let mut said = 0;
        assert!(Pieces::default().feed(&all, |_, part| said += part.len()));
        assert_eq!(said, 457_788);
        assert_eq!(perl.wait().await.unwrap().code(), Some(3));
    }

    // `trap` and `kill 0` are how some builds end what they have started.
    #[tokio::test]
    async fn a_command_that_ends_its_group_is_still_heard() {
        let mut perl = flow("trap 'echo heard; echo end 4; exit 4' INT; kill -INT 0; sleep 5");
        let stdin = perl.stdin.take();
        let (came, coming) = watch::channel(0);
        let came = |n| came.send_modify(|all| *all += n);
        let mut seen = Vec::new();
        let line = |_: &'static str, l: &[u8]| seen.push(String::from_utf8_lossy(l).into_owned());
        let masker = Masker::default();
        tokio::select! {
            said = read_output(&mut perl, true, "end", &masker, came, line) => {
                assert_eq!(said, Ok((Some(4), String::new())));
            }
            never = feed(stdin, "", coming) => match never {},
        }
        assert_eq!(perl.wait().await.unwrap().code(), Some(4));
        assert_eq!(seen, ["heard"]);
    }

    // The shell of a machine may greet before it reads, and a script may be long.
    #[tokio::test]
    async fn neither_side_waits_for_the_other() {
        let mut perl = flow("seq 1 100000; wc -c; echo end 0; exit 3");
        let stdin = perl.stdin.take();
        let script = "x".repeat(1_000_000);
        let (came, coming) = watch::channel(0);
        let came = |n| came.send_modify(|all| *all += n);
        let mut seen = Vec::new();
        let line = |_: &'static str, l: &[u8]| seen.push(String::from_utf8_lossy(l).into_owned());
        let masker = Masker::default();
        tokio::select! {
            said = read_output(&mut perl, true, "end", &masker, came, line) => {
                assert_eq!(said, Ok((Some(0), String::new())));
            }
            never = feed(stdin, &script, coming) => match never {},
            () = tokio::time::sleep(Duration::from_secs(20)) => panic!("both wait"),
        }
        assert_eq!(perl.wait().await.unwrap().code(), Some(3));
        assert_eq!(seen.len(), 100_001);
        assert_eq!(seen[100_000].trim(), "1000000");
    }

    #[tokio::test]
    async fn each_byte_that_came_counts_for_an_answer() {
        let mut cat = Command::new("/bin/cat");
        let mut cat = spawn(cat.stdin(Stdio::piped()).stdout(Stdio::piped())).unwrap();
        let mut out = cat.stdout.take().unwrap();
        let (came, coming) = watch::channel(0);
        let comes = async {
            for _ in 0..10 {
                came.send_modify(|all| *all += 10_000);
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
            std::future::pending().await
        };
        let mut heard = [0; 8];
        tokio::select! {
            () = comes => {}
            read = out.read_exact(&mut heard) => assert_eq!(read.unwrap(), 8),
            never = feed(cat.stdin.take(), "x", coming) => match never {},
            () = tokio::time::sleep(Duration::from_secs(10)) => {}
        }
        assert_eq!(&heard, b"x\0++++++");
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
        let size = data.len() as u64;
        let mut stream = place.read("source.tar.gz", size, Arc::default()).unwrap();
        let mut back = Vec::new();
        while let Some(chunk) = stream.recv().await {
            back.extend_from_slice(&chunk.unwrap());
        }
        assert!(back == data);
        // A missing file is an error, not an empty one.
        let mut stream = place.read("result", 0, Arc::default()).unwrap();
        assert!(stream.recv().await.unwrap().is_err());
    }
}
