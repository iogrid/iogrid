//! The programs that this place calls.

use std::path::Path;
use std::process::Stdio;
use std::time::Duration;

use tokio::process::Command;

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
    let name = command.as_std().get_program().to_owned();
    let name = Path::new(&name).file_name().unwrap_or_default();
    let name = name.to_string_lossy().into_owned();
    command.stdout(Stdio::piped()).stderr(Stdio::piped());
    let done = tokio::time::timeout(within, command.output()).await;
    let done = done
        .map_err(|_| format!("{name} has not answered within {} s", within.as_secs()))?
        .map_err(|e| format!("{name}: {e}"))?;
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

/// The last line that says something, not longer than a line should be.
pub(super) fn last_words(err: &[u8]) -> String {
    let text = String::from_utf8_lossy(err);
    let last = text.lines().map(str::trim).rfind(|l| !l.is_empty());
    last.unwrap_or_default().chars().take(400).collect()
}
