//! The programs that this place calls.

use std::future::Future;
use std::io;
use std::path::Path;
use std::process::{Output, Stdio};
use std::time::Duration;

use tokio::process::{ChildStdin, Command};

/// More of an answer than this nobody needs, and a customer's image can make one long.
const LONGEST_ANSWER: usize = 8 << 20;

/// What one of them has answered.
#[derive(Debug, Default)]
pub(super) struct Answer {
    pub(super) code: i32,
    pub(super) out: Vec<u8>,
    /// The end of what it says about its trouble.
    pub(super) err: String,
}

impl Answer {
    pub(super) fn text(&self) -> String {
        String::from_utf8_lossy(&self.out).into_owned()
    }
}

/// With an empty environment: nothing of ours is passed on. It ends with whoever waits for it.
pub(super) fn command(program: &Path) -> Command {
    let mut command = Command::new(program);
    command
        .env_clear()
        .env(
            "PATH",
            "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
        )
        .env("LC_ALL", "C")
        .stdin(Stdio::null())
        .kill_on_drop(true);
    command
}

/// Waits for the end, whatever its code is. An error is one of this computer.
pub(super) async fn ask(command: &mut Command, within: Duration) -> Result<Answer, String> {
    let name = name(command);
    command.stdout(Stdio::piped()).stderr(Stdio::piped());
    let done = tokio::time::timeout(within, command.output()).await;
    let done = done.map_err(|_| late(&name, within))?;
    answer(&name, done)
}

/// The same, while `write` writes into it. What became of that comes back as well: when it stops, the program
/// reads the end, and when the program ends, `write` is told at its next byte.
pub(super) async fn feed<W, F: Future<Output = W>>(
    command: &mut Command,
    within: Duration,
    write: impl FnOnce(ChildStdin) -> F,
) -> Result<(W, Answer), String> {
    let name = name(command);
    command.stdin(Stdio::piped());
    command.stdout(Stdio::piped()).stderr(Stdio::piped());
    let both = async {
        let mut child = command.spawn()?;
        let its = child.stdin.take().ok_or(io::ErrorKind::BrokenPipe)?;
        let (written, done) = tokio::join!(write(its), child.wait_with_output());
        Ok::<_, io::Error>((written, done?))
    };
    let done = tokio::time::timeout(within, both).await;
    let done = done.map_err(|_| late(&name, within))?;
    let (written, done) = done.map_err(|e| format!("{name}: {e}"))?;
    Ok((written, answer(&name, Ok(done))?))
}

fn name(command: &Command) -> String {
    let name = Path::new(command.as_std().get_program()).file_name();
    name.unwrap_or_default().to_string_lossy().into_owned()
}

fn late(name: &str, within: Duration) -> String {
    format!("{name} has not answered within {} s", within.as_secs())
}

fn answer(name: &str, done: io::Result<Output>) -> Result<Answer, String> {
    let done = done.map_err(|e| format!("{name}: {e}"))?;
    if done.stdout.len() > LONGEST_ANSWER {
        return Err(format!("{name} answers with too much"));
    }
    Ok(Answer {
        // Without a code a signal has ended it.
        code: done.status.code().unwrap_or(-1),
        out: done.stdout,
        err: last_words(&done.stderr),
    })
}

/// The same, and any code but 0 is an error.
pub(super) async fn must(command: &mut Command, within: Duration) -> Result<Answer, String> {
    let answer = ask(command, within).await?;
    if answer.code == 0 {
        return Ok(answer);
    }
    Err(if answer.err.is_empty() {
        format!("it ended with {}", answer.code)
    } else {
        answer.err
    })
}

/// The last line that says something, not longer than a line should be. The reason stands at its end, after
/// names and folders that can be long.
pub(super) fn last_words(err: &[u8]) -> String {
    let text = String::from_utf8_lossy(err);
    let last = text.lines().map(str::trim).rfind(|l| !l.is_empty());
    let last: Vec<char> = last.unwrap_or_default().chars().collect();
    if last.len() <= 400 {
        return last.into_iter().collect();
    }
    let (first, end) = (&last[..100], &last[last.len() - 295..]);
    first
        .iter()
        .chain(&[' ', '.', '.', '.', ' '])
        .chain(end)
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_reason_at_the_end_of_a_long_line_is_kept() {
        assert_eq!(last_words(b"one\n two \n\n"), "two");
        let long = format!("ctr: failed {}: no space left on device", "x".repeat(900));
        let words = last_words(long.as_bytes());
        assert_eq!(words.chars().count(), 400);
        assert!(words.starts_with("ctr: failed xx") && words.ends_with("no space left on device"));
    }

    #[tokio::test]
    async fn a_program_that_reads_ends_with_whoever_writes() {
        use tokio::io::AsyncWriteExt;
        let run = |script: &'static str, many: usize| async move {
            let mut sh = command(Path::new("sh"));
            sh.args(["-c", script]);
            let write =
                |mut its: ChildStdin| async move { its.write_all(&vec![b'x'; many]).await.is_ok() };
            let (written, answer) = feed(&mut sh, Duration::from_secs(20), write).await.unwrap();
            (written, answer.code, answer.text().trim().to_string())
        };
        assert_eq!(run("wc -c", 300_000).await, (true, 0, "300000".into()));
        // It stops first, and what it says still comes.
        assert_eq!(
            run("echo no; exit 3", 9 << 20).await,
            (false, 3, "no".into())
        );
    }
}
