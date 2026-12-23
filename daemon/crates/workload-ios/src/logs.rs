//! The live log of a build: secrets out, then in order to the service.

use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

use tokio::sync::mpsc;
use tokio::task::JoinHandle;

use crate::api::{Answer, Attempt};
use crate::{Secrets, Stop, StopReason};

/// A line longer than this is passed on in parts.
const LONG_LINE: usize = 64 * 1024;
/// Lines that wait for the network. More are dropped, so that a slow network
/// never stops a build.
const WAITING_LINES: usize = 20_000;
/// How long lines are collected for one request.
const COLLECT: Duration = Duration::from_millis(500);
const LINES_PER_REQUEST: usize = 500;
const BYTES_PER_REQUEST: usize = 256 * 1024;
const TRIES: u32 = 4;

/// Replaces the values of secrets by `***`.
#[derive(Default)]
pub(crate) struct Masker {
    /// The longest first: a short one may be a part of a long one.
    needles: Vec<Vec<u8>>,
}

impl Masker {
    pub(crate) fn new(secrets: &Secrets) -> Self {
        let mut needles = Vec::new();
        for value in secrets.values() {
            needles.push(value.trim_end().as_bytes().to_vec());
            if value.trim_end().contains('\n') {
                // A shorter part of a value would mask half of the log.
                let parts = value.lines().map(str::trim).filter(|l| l.len() >= 4);
                needles.extend(parts.map(|l| l.as_bytes().to_vec()));
            }
        }
        needles.retain(|n| !n.is_empty());
        needles.sort_by_key(|n| std::cmp::Reverse(n.len()));
        needles.dedup();
        Self { needles }
    }

    pub(crate) fn mask(&self, line: &[u8]) -> String {
        let mut out = Vec::with_capacity(line.len());
        let mut at = 0;
        while at < line.len() {
            match self.needles.iter().find(|n| line[at..].starts_with(n)) {
                Some(n) => {
                    out.extend_from_slice(b"***");
                    at += n.len();
                }
                None => {
                    out.push(line[at]);
                    at += 1;
                }
            }
        }
        String::from_utf8_lossy(&out).into_owned()
    }

    /// Where a line without end can be cut. `None`: it is not too long yet.
    pub(crate) fn cut(&self, line: &[u8]) -> Option<usize> {
        let longest = self.needles.first().map_or(0, Vec::len);
        if line.len() <= LONG_LINE + longest {
            return None;
        }
        // A secret of which only the beginning has come lies behind this.
        let mut cut = line.len() - longest;
        // And one that has come whole may lie across it.
        while let Some(start) = (cut.saturating_sub(longest)..cut).find(|at| {
            let across = |n: &Vec<u8>| at + n.len() > cut && line[*at..].starts_with(n);
            self.needles.iter().any(across)
        }) {
            cut = start;
        }
        Some(cut)
    }
}

/// Takes the lines of a build. Never waits for the network.
pub(crate) struct Logs {
    lines: mpsc::Sender<(&'static str, String)>,
    dropped: Arc<AtomicU64>,
    masker: Arc<Masker>,
}

impl Logs {
    /// Start the task that sends the lines on. It ends when every `Logs` of the
    /// build is gone.
    pub(crate) fn start(
        attempt: Attempt,
        masker: Arc<Masker>,
        stop: Stop,
    ) -> (Self, JoinHandle<()>) {
        let (lines, waiting) = mpsc::channel(WAITING_LINES);
        let dropped = Arc::new(AtomicU64::new(0));
        let task = tokio::spawn(send(attempt, waiting, Arc::clone(&dropped), stop));
        let logs = Self {
            lines,
            dropped,
            masker,
        };
        (logs, task)
    }

    pub(crate) fn masker(&self) -> &Masker {
        &self.masker
    }

    /// A line of the build.
    pub(crate) fn line(&self, stream: &'static str, line: &[u8]) {
        if line.is_empty() {
            return;
        }
        if self
            .lines
            .try_send((stream, self.masker.mask(line)))
            .is_err()
        {
            self.dropped.fetch_add(1, Ordering::Relaxed);
        }
    }

    /// A line of ours.
    pub(crate) fn say(&self, text: &str) {
        self.line("stdout", format!("[iogrid] {text}").as_bytes());
    }
}

async fn send(
    attempt: Attempt,
    mut waiting: mpsc::Receiver<(&'static str, String)>,
    dropped: Arc<AtomicU64>,
    stop: Stop,
) {
    while let Some(first) = waiting.recv().await {
        tokio::time::sleep(COLLECT).await;
        let mut bytes = first.1.len();
        let mut batch = vec![first];
        while batch.len() < LINES_PER_REQUEST && bytes < BYTES_PER_REQUEST {
            let Ok(line) = waiting.try_recv() else { break };
            bytes += line.1.len();
            batch.push(line);
        }
        // One request holds lines of one stream only.
        for run in batch.chunk_by(|a, b| a.0 == b.0) {
            let lines: Vec<&str> = run.iter().map(|l| l.1.as_str()).collect();
            if !deliver(&attempt, run[0].0, &lines, &stop).await {
                dropped.fetch_add(lines.len() as u64, Ordering::Relaxed);
            }
        }
        let lost = dropped.swap(0, Ordering::Relaxed);
        if lost > 0 {
            let text = format!("[iogrid] {lost} lines of the log are missing here");
            deliver(&attempt, "stderr", &[&text], &stop).await;
        }
    }
}

async fn deliver(attempt: &Attempt, stream: &str, lines: &[&str], stop: &Stop) -> bool {
    for _ in 0..TRIES {
        match attempt.logs(stream, lines).await {
            Answer::Taken => return true,
            Answer::Over => {
                stop.now(StopReason::Over);
                return false;
            }
            Answer::Refused(_) => return false,
            Answer::Later(pause) => tokio::time::sleep(pause.min(Duration::from_secs(5))).await,
        }
    }
    false
}

#[cfg(test)]
mod tests {
    use super::*;

    fn masker(values: &[&str]) -> Masker {
        let secrets = values
            .iter()
            .enumerate()
            .map(|(n, v)| (format!("S{n}"), v.to_string()));
        Masker::new(&secrets.collect())
    }

    #[test]
    fn every_value_of_a_secret_is_replaced() {
        let m = masker(&["hunter22", "hunter22-long", "one line\nsecond line\nab\n"]);
        let cases = [
            ("a hunter22 b hunter22", "a *** b ***"),
            ("x=hunter22-long", "x=***"),
            ("got second line here", "got *** here"),
            ("ab stays, it is too short", "ab stays, it is too short"),
        ];
        for (line, expected) in cases {
            assert_eq!(m.mask(line.as_bytes()), expected);
        }
    }

    #[test]
    fn a_line_without_end_is_never_cut_inside_a_secret() {
        let secret = "0123456789abcdef";
        let m = masker(&[secret, "z"]);
        assert_eq!(m.cut(&vec![b'x'; LONG_LINE]), None);
        // The secret in every position around the place of the cut.
        for before in LONG_LINE - 40..LONG_LINE + 40 {
            let mut line = vec![b'x'; before];
            line.extend_from_slice(secret.as_bytes());
            line.resize(LONG_LINE + 60, b'y');
            let cut = m.cut(&line).unwrap();
            let seen = m.mask(&line[..cut]) + &m.mask(&line[cut..]);
            assert_eq!(seen.matches("***").count(), 1, "secret at {before}");
            // Only a part of the secret has come: that part waits.
            let part = &line[..before + 5];
            if let Some(cut) = m.cut(part) {
                assert!(cut <= before, "cut {cut}, secret at {before}");
            }
        }
    }
}
