//! The live log of a build: secrets out, then in order to the service.

use std::borrow::Cow;
use std::collections::BTreeSet;
use std::ops::Range;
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

/// Replaces the values of secrets by `***`. build-gateway does the same once more
/// (`internal/builds/secrets.go`), so both have to find the same places.
#[derive(Default)]
pub(crate) struct Masker {
    needles: Vec<Needle>,
    /// The length of the longest one.
    longest: usize,
}

/// One text to hide. With the table of Knuth, Morris and Pratt one pass finds all its
/// places, also those that overlap.
struct Needle {
    text: Vec<u8>,
    /// With how much of the beginning of `text` its first `n + 1` bytes end.
    back: Vec<usize>,
}

impl Needle {
    fn new(text: &str) -> Self {
        let mut needle = Self {
            text: text.as_bytes().to_vec(),
            back: vec![0],
        };
        for n in 1..needle.text.len() {
            let same = needle.step(needle.back[n - 1], needle.text[n]);
            needle.back.push(same);
        }
        needle
    }

    /// How much of the text is there after one more byte.
    fn step(&self, mut have: usize, byte: u8) -> usize {
        while have == self.text.len() || have > 0 && self.text[have] != byte {
            have = self.back[have - 1];
        }
        have + usize::from(self.text[have] == byte)
    }
}

/// The front of a line whose end does not come.
pub(crate) struct Front<'a> {
    pub(crate) masked: Cow<'a, [u8]>,
    /// Bytes of the line that are in it.
    pub(crate) len: usize,
    /// Bytes behind it that belong to a secret which began in it.
    pub(crate) hidden: usize,
}

impl Masker {
    pub(crate) fn new(secrets: &Secrets) -> Self {
        let mut texts = BTreeSet::new();
        for value in secrets.values().map(|v| v.trim()) {
            texts.insert(value);
            if value.contains('\n') {
                // A shorter part of a value would mask half of the log.
                texts.extend(value.lines().map(str::trim).filter(|l| l.len() >= 4));
            }
        }
        texts.remove("");
        Self {
            longest: texts.iter().map(|t| t.len()).max().unwrap_or(0),
            needles: texts.into_iter().map(Needle::new).collect(),
        }
    }

    /// The text without the secrets.
    pub(crate) fn mask(&self, text: &str) -> String {
        String::from_utf8_lossy(&self.hide(text.as_bytes(), 0)).into_owned()
    }

    /// The line without the secrets. Its first `hidden` bytes are the rest of one that
    /// began in an earlier part.
    pub(crate) fn hide<'a>(&self, line: &'a [u8], hidden: usize) -> Cow<'a, [u8]> {
        let places = self.places(line, hidden);
        if places.is_empty() {
            return Cow::Borrowed(line);
        }
        let mut masked = Vec::with_capacity(line.len());
        let mut at = 0;
        for place in places {
            masked.extend_from_slice(&line[at..place.start]);
            masked.extend_from_slice(b"***");
            at = place.end;
        }
        masked.extend_from_slice(&line[at..]);
        Cow::Owned(masked)
    }

    /// Where secrets lie in the line. Those that overlap or touch are one place.
    fn places(&self, line: &[u8], hidden: usize) -> Vec<Range<usize>> {
        // For each place where secrets end, where the longest of them begins.
        let mut begins: Vec<usize> = Vec::new();
        let mut found = |begin: usize, end: usize| {
            if begins.is_empty() {
                begins.extend(0..=line.len());
            }
            begins[end] = begins[end].min(begin);
        };
        if hidden > 0 {
            found(0, hidden.min(line.len()));
        }
        for needle in &self.needles {
            let mut have = 0;
            for (at, byte) in line.iter().enumerate() {
                have = needle.step(have, *byte);
                if have == needle.text.len() {
                    found(at + 1 - have, at + 1);
                }
            }
        }
        let mut places = Vec::new();
        let mut at = begins.len().saturating_sub(1);
        while at > 0 {
            let (mut begin, end) = (begins[at], at);
            if begin == end {
                at -= 1;
                continue;
            }
            while at > begin {
                at -= 1;
                begin = begin.min(begins[at]);
            }
            places.push(begin..end);
        }
        places.reverse();
        places
    }

    /// Take the front off a line without end. `None`: it is not too long yet.
    pub(crate) fn cut<'a>(&self, line: &'a [u8], hidden: usize) -> Option<Front<'a>> {
        if line.len() <= LONG_LINE + self.longest {
            return None;
        }
        // A secret of which only the beginning has come lies behind this.
        let cut = line.len() - self.longest;
        let places = self.places(line, hidden);
        let (len, in_front, behind) = match places.iter().find(|p| p.contains(&cut)) {
            None => (cut, hidden, 0),
            Some(across) if across.start > 0 => (across.start, hidden, 0),
            // Secrets without a gap, from the beginning of the line on.
            Some(across) => (cut, cut, across.end - cut),
        };
        Some(Front {
            masked: self.hide(&line[..len], in_front),
            len,
            hidden: behind,
        })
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

    /// For a virtual machine without a build.
    pub(crate) fn nowhere() -> Self {
        Self {
            lines: mpsc::channel(1).0,
            dropped: Arc::default(),
            masker: Arc::default(),
        }
    }

    pub(crate) fn masker(&self) -> &Masker {
        &self.masker
    }

    /// A line of the build, already without its secrets.
    pub(crate) fn line(&self, stream: &'static str, masked: &[u8]) {
        if masked.is_empty() {
            return;
        }
        let text = String::from_utf8_lossy(masked).into_owned();
        if self.lines.try_send((stream, text)).is_err() {
            self.dropped.fetch_add(1, Ordering::Relaxed);
        }
    }

    /// A line of ours. The name of a file in it may hold a secret.
    pub(crate) fn say(&self, text: &str) {
        let line = self.masker.mask(&format!("[iogrid] {text}"));
        self.line("stdout", line.as_bytes());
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

    // The same cases are in secrets_test.go of build-gateway.
    #[test]
    fn every_value_of_a_secret_is_replaced() {
        let m = masker(&[
            "hunter22",
            "hunter22-long",
            " one line\n  second line\nab\n",
            " spaces around ",
            "abcdefgh",
            "efghijkl",
            "aaaa",
        ]);
        let cases = [
            ("a hunter22 b hunter22", "a *** b ***"),
            ("x=hunter22-long", "x=***"),
            ("got second line here", "got *** here"),
            ("ab stays, it is too short", "ab stays, it is too short"),
            ("<spaces around>", "<***>"),
            // Of two that overlap nothing stays.
            ("x abcdefghijkl y", "x *** y"),
            ("aaaaaaa, aaa", "***, aaa"),
        ];
        for (line, expected) in cases {
            assert_eq!(m.mask(line), expected);
        }
    }

    #[test]
    fn many_secrets_that_overlap_take_little_time() {
        let values: Vec<String> = (4..100).map(|n| "a".repeat(n)).collect();
        let m = masker(&values.iter().map(String::as_str).collect::<Vec<_>>());
        let began = std::time::Instant::now();
        assert_eq!(m.mask(&"a".repeat(LONG_LINE)), "***");
        assert!(began.elapsed() < Duration::from_secs(10));
    }

    const CHUNK: usize = 16 * 1024;

    /// The parts of a line without end that comes in chunks.
    fn parts(m: &Masker, line: &[u8]) -> Vec<String> {
        let (mut rest, mut hidden, mut out) = (Vec::new(), 0, Vec::new());
        for chunk in line.chunks(CHUNK) {
            rest.extend_from_slice(chunk);
            while let Some(front) = m.cut(&rest, hidden) {
                out.push(String::from_utf8(front.masked.into_owned()).unwrap());
                hidden = front.hidden;
                let len = front.len;
                rest.drain(..len);
            }
            assert!(rest.len() <= LONG_LINE + m.longest);
        }
        out.push(String::from_utf8(m.hide(&rest, hidden).into_owned()).unwrap());
        out
    }

    #[test]
    fn a_line_without_end_shows_no_part_of_a_secret() {
        let secret = "0123456789abcdef";
        let m = masker(&[secret, "zzzz"]);
        // The secret in every position around the first cut.
        let cut = 5 * CHUNK - secret.len();
        for before in cut - 40..cut + 40 {
            let mut line = vec![b'x'; before];
            line.extend_from_slice(secret.as_bytes());
            line.resize(3 * LONG_LINE, b'y');
            let out = parts(&m, &line);
            assert!(out.len() > 1);
            let all = out.concat();
            assert_eq!(all.matches("***").count(), 1, "secret at {before}");
            assert_eq!(all.len(), line.len() - secret.len() + 3, "{before}");
        }
    }

    // It has no gap where it could be cut.
    #[test]
    fn a_line_of_nothing_but_secrets_does_not_wait_for_its_end() {
        for (secrets, line) in [
            (vec!["hunter22"], "hunter22".repeat(LONG_LINE / 2)),
            (vec!["aaaa"], "a".repeat(4 * LONG_LINE)),
            (vec!["abcab", "cabcabca"], "abc".repeat(LONG_LINE) + "ab"),
        ] {
            let out = parts(&masker(&secrets), (line + "!").as_bytes());
            assert!(out.len() > 2, "{secrets:?}");
            assert_eq!(out.concat().trim_start_matches('*'), "!", "{secrets:?}");
        }
    }
}
