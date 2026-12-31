//! How fast this Mac is with a model. It measures itself after an update, with a sound and with sentences that
//! are ours, so nothing of anybody is in the numbers, and nobody has to log in to the Mac of an owner.

use std::path::Path;
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::header::{CONTENT_TYPE, HOST};
use hyper::Request;
use hyper_util::rt::TokioIo;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::time::Instant;

use crate::list::{How, Kind, Model, LONGEST_SOUND, READY, SOCKET};
use crate::place::{new_folder, AiPlace, Counted, Held, Stay};

/// So many times the same call, after one that nobody counts: the first one makes the program ready.
const TIMES: usize = 5;
/// Then once a sound of this many times ours, about two minutes: how long a customer's sound may be here is taken
/// from that, and not from some seconds.
const LONG: usize = 6;
/// To load a model. The Neural Engine takes minutes when it sees one for the first time.
const LOADS: Duration = Duration::from_secs(600);
/// For one call.
const CALL: Duration = Duration::from_secs(120);
/// So much of an answer is no sound yet: a WAV begins with a head of less than this, and it comes earlier.
const HEAD: usize = 512;

/// The words before, as a customer sends them along with a sound: they take time as well.
const BEFORE: &str = "A talk with the keeper of a lighthouse. Words that may come up: cliff, bay, lamp, keeper, \
    fog, bell, boats, crews, rocks, tide, pilot, lens, storm, signal. The question was: what do you do in the \
    evening, and what changes when the fog comes in?";
/// What it speaks and answers.
const SENTENCE: &str = "The boats that are still outside turn slowly toward the sound, and their crews count the seconds.";
const QUESTION: &str = "Write one paragraph about how a lighthouse works.";
const TOKENS: u32 = 64;

/// What this Mac needs for one model.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Measured {
    /// Its name.
    pub model: String,
    /// What it does.
    pub kind: Kind,
    /// The first half ran on the Neural Engine, and not all of it on the graphics chip.
    pub neural: bool,
    /// From its start until it was ready, in milliseconds.
    pub loaded_ms: u32,
    /// The middle one of five calls, one after the other.
    pub middle_ms: u32,
    /// The slowest of them.
    pub slowest_ms: u32,
    /// Until the first piece of the answer came, the middle one.
    pub first_ms: u32,
    /// What one call was: milliseconds of sound that it wrote down or spoke, or tokens that it answered.
    pub work: u32,
    /// The call with a long sound, only of a model that writes down. A file of an older version does not have it,
    /// is no [`Measured`] then, and the model is measured again.
    pub long_ms: u32,
    /// And how long that sound was, in milliseconds.
    pub long_work: u32,
    /// Of 100 words that were said, how many it got wrong. Only of a model that writes down.
    pub wrong_percent: Option<u32>,
}

impl Measured {
    /// The longest sound that this Mac writes down within the time of a call, in half minutes. A quarter of the time
    /// is kept: for a sound in which more is said than in ours, and for a Mac that has become warm.
    pub fn longest_sound(&self) -> Duration {
        let time = u64::try_from(self.kind.longest().as_millis()).unwrap_or(u64::MAX) / 4 * 3;
        let fits = time * u64::from(self.long_work) / u64::from(self.long_ms.max(1));
        Duration::from_secs(fits / 30_000 * 30).min(LONGEST_SOUND)
    }

    /// How a customer's calls are to be answered, by these numbers.
    pub fn how(&self) -> How {
        How {
            neural: self.neural,
            longest_sound: match self.kind {
                Kind::Transcription => self.longest_sound(),
                Kind::Speech | Kind::Chat => LONGEST_SOUND,
            },
        }
    }
}

impl AiPlace {
    /// Measures a model. An error is a reason, in the program's own words where it has some. `None`: a build
    /// or something else needs this Mac now, or customers' programs leave no memory for one more. It counts like one
    /// of them until its program has ended. Customers of a model that is here already wait for one call of this, as
    /// for one of each other, and not for all of it.
    pub async fn measure(
        &self,
        model: &'static Model,
        neural: bool,
        sample: &Path,
    ) -> Option<Result<Measured, String>> {
        let stay = self.enter()?;
        let counted = self.counted(model)?;
        let run = format!("measures-{}", if neural { "neural" } else { "graphics" });
        let scratch = self.host.scratch(&run);
        let done = tokio::select! {
            biased;
            () = stay.leaves() => None,
            done = self.measured(model, neural, sample, &run, &scratch, (&stay, counted)) => Some(done),
        };
        let _ = crate::files::remove(&scratch);
        if matches!(done, Some(Ok(_))) {
            self.brake.measured(model.name);
        }
        done
    }

    async fn measured(
        &self,
        model: &'static Model,
        neural: bool,
        sample: &Path,
        run: &str,
        scratch: &Path,
        (stay, counted): (&Arc<dyn Stay>, Counted),
    ) -> Result<Measured, String> {
        new_folder(scratch).map_err(|e| e.to_string())?;
        let said = Arc::new(parking_lot::Mutex::new(String::new()));
        let last = Arc::clone(&said);
        let words = Box::new(move |line: &str| *last.lock() = line.chars().take(200).collect());
        let how = How {
            neural,
            ..How::default()
        };
        // One mark for all of it. When this is dropped, because a build comes or the owner says no, the program is
        // ended, and the mark, the Mac and its place among the programs are given back after it, and not before.
        let risk = self.host.risk(model, run)?;
        let program = self.host.begin(model, how, run, words)?;
        let mut held = Held::new(program, (risk, Arc::clone(stay), counted));
        let program = held.program();
        let socket = scratch.join(SOCKET);
        let call = Call::of(model, sample)?;
        let work = async {
            let began = Instant::now();
            while !ready(&socket).await {
                if began.elapsed() > LOADS {
                    return Err("it was not ready after ten minutes".to_string());
                }
                tokio::time::sleep(Duration::from_millis(200)).await;
            }
            let loaded_ms = ms(began);
            // Each of them has its turn like a customer's call.
            let once = |call: &Call| {
                let (body, socket) = (call.clone(), &socket);
                async move {
                    let turn = self.together.turn().await;
                    let answer = body.once(socket).await;
                    drop(turn);
                    answer
                }
            };
            once(&call).await?;
            let mut times = Vec::new();
            for _ in 0..TIMES {
                times.push(once(&call).await?);
            }
            let long = match call.long() {
                Some(long) => once(&long)
                    .await
                    .map_err(|why| format!("with a sound of {} minutes, {why}", LONG * 20 / 60))?,
                None => Answer::default(),
            };
            let middle = |of: &dyn Fn(&Answer) -> u32| {
                let mut all: Vec<u32> = times.iter().map(of).collect();
                all.sort_unstable();
                (all[TIMES / 2], all[TIMES - 1])
            };
            let (middle_ms, slowest_ms) = middle(&|a| a.whole_ms);
            Ok(Measured {
                model: model.name.into(),
                kind: model.kind,
                neural,
                loaded_ms,
                middle_ms,
                slowest_ms,
                first_ms: middle(&|a| a.first_ms).0,
                work: middle(&|a| a.work).0,
                long_ms: long.whole_ms,
                long_work: long.work,
                wrong_percent: times[0].wrong_percent,
            })
        };
        let done = tokio::select! {
            done = work => done,
            exit = program.ended() => Err(format!("it has ended with {}", exit.code)),
        };
        program.end();
        let _ = program.ended().await;
        held.over();
        let said = said.lock().clone();
        done.map_err(|why| match said.as_str() {
            "" | "ready" => why,
            said => format!("{why}: {said}"),
        })
    }
}

fn ms(since: Instant) -> u32 {
    u32::try_from(since.elapsed().as_millis()).unwrap_or(u32::MAX)
}

/// The call that is measured.
#[derive(Clone)]
struct Call {
    kind: Kind,
    form: String,
    body: Bytes,
    /// What is said in the sound.
    text: String,
    /// The sound itself.
    sound: Bytes,
}

#[derive(Default)]
struct Answer {
    first_ms: u32,
    whole_ms: u32,
    work: u32,
    wrong_percent: Option<u32>,
}

impl Call {
    fn of(model: &Model, sample: &Path) -> Result<Self, String> {
        let json = "application/json".to_string();
        let mut sound = Bytes::new();
        let (form, body, text) = match model.kind {
            Kind::Transcription => {
                let read = |name: &str| {
                    std::fs::read(sample.join(name)).map_err(|e| format!("{name} in the pack: {e}"))
                };
                sound = read("sample.wav")?.into();
                let text = String::from_utf8_lossy(&read("sample.txt")?).into_owned();
                let (form, body) = asks_for_words(&sound);
                (form, body, text)
            }
            Kind::Speech => {
                let body =
                    json!({"input": SENTENCE, "voice": model.voices[0], "response_format": "wav"});
                (json, body.to_string().into_bytes(), String::new())
            }
            Kind::Chat => {
                let body = json!({
                    "model": model.name, "max_tokens": TOKENS, "temperature": 0,
                    "messages": [{"role": "user", "content": QUESTION}],
                });
                (json, body.to_string().into_bytes(), String::new())
            }
        };
        Ok(Self {
            kind: model.kind,
            form,
            body: body.into(),
            text,
            sound,
        })
    }

    /// The same with a long sound; `None`: this one has no sound.
    fn long(&self) -> Option<Self> {
        let sound = many_times(&self.sound, LONG)?;
        let (form, body) = asks_for_words(&sound);
        Some(Self {
            kind: self.kind,
            form,
            body: body.into(),
            text: [self.text.as_str(); LONG].join(" "),
            sound: Bytes::new(),
        })
    }

    async fn once(&self, socket: &Path) -> Result<Answer, String> {
        let began = Instant::now();
        let request = Request::post(self.kind.path())
            .header(CONTENT_TYPE, &self.form)
            .body(Full::new(self.body.clone()))
            .map_err(|e| e.to_string())?;
        let asked = tokio::time::timeout(CALL, ask(socket, request)).await;
        let (status, body, first) = asked
            .map_err(|_| "a call took longer than two minutes".to_string())?
            .map_err(|e| format!("a call was not answered: {e}"))?;
        let whole_ms = ms(began);
        if !(200..300).contains(&status) {
            let words = String::from_utf8_lossy(&body);
            let words: String = words.chars().take(200).collect();
            return Err(format!("a call was answered with {status}: {words}"));
        }
        let first_ms = u32::try_from((first - began).as_millis()).unwrap_or(u32::MAX);
        let said: Value = serde_json::from_slice(&body).unwrap_or_default();
        let (work, wrong_percent) = match self.kind {
            Kind::Transcription => {
                let seconds = said["duration"].as_f64().unwrap_or_default();
                let heard = said["text"].as_str().unwrap_or_default();
                // A sound of our own, some seconds long.
                #[allow(clippy::cast_possible_truncation, clippy::cast_sign_loss)]
                let work = (seconds * 1000.0) as u32;
                (work, Some(wrong_percent(&self.text, heard)))
            }
            Kind::Speech => (sound_ms(&body), None),
            Kind::Chat => {
                let tokens = said["usage"]["completion_tokens"].as_u64();
                (
                    tokens.and_then(|t| t.try_into().ok()).unwrap_or_default(),
                    None,
                )
            }
        };
        if work == 0 {
            return Err("an answer was empty".into());
        }
        Ok(Answer {
            first_ms,
            whole_ms,
            work,
            wrong_percent,
        })
    }
}

type Said = (u16, Bytes, Instant);

async fn ask(
    socket: &Path,
    mut request: Request<Full<Bytes>>,
) -> Result<Said, Box<dyn std::error::Error + Send + Sync>> {
    let host = hyper::header::HeaderValue::from_static("localhost");
    request.headers_mut().insert(HOST, host);
    let way = tokio::net::UnixStream::connect(socket).await?;
    let (mut sender, connection) = hyper::client::conn::http1::handshake(TokioIo::new(way)).await?;
    let mut connections = tokio::task::JoinSet::new();
    connections.spawn(connection);
    let mut answer = sender.send_request(request).await?;
    let mut body = Vec::new();
    let mut first = None;
    while let Some(frame) = answer.frame().await {
        if let Some(data) = frame?.data_ref() {
            body.extend_from_slice(data);
            if body.len() > HEAD {
                first.get_or_insert_with(Instant::now);
            }
        }
    }
    let first = first.unwrap_or_else(Instant::now);
    Ok((answer.status().as_u16(), body.into(), first))
}

async fn ready(socket: &Path) -> bool {
    let Ok(request) = Request::get(READY).body(Full::default()) else {
        return false;
    };
    let asked = tokio::time::timeout(Duration::from_secs(4), ask(socket, request)).await;
    matches!(asked, Ok(Ok((200..300, ..))))
}

/// The form and the body of a call with a sound of ours.
fn asks_for_words(sound: &[u8]) -> (String, Vec<u8>) {
    let edge = "iogrid-measures-itself";
    let head = format!(
        "--{edge}\r\nContent-Disposition: form-data; name=\"language\"\r\n\r\nen\r\n--{edge}\r\n\
         Content-Disposition: form-data; name=\"prompt\"\r\n\r\n{BEFORE}\r\n--{edge}\r\n\
         Content-Disposition: form-data; name=\"file\"; filename=\"sound\"\r\n\r\n"
    );
    let tail = format!("\r\n--{edge}--\r\n");
    let body = [head.as_bytes(), sound, tail.as_bytes()].concat();
    (format!("multipart/form-data; boundary={edge}"), body)
}

/// The sound of a WAV so many times, one after the other. `None`: it is no WAV with a sound.
fn many_times(wav: &[u8], times: usize) -> Option<Vec<u8>> {
    let number = |at: usize| -> Option<usize> {
        let four = wav.get(at..at + 4)?.try_into().ok()?;
        usize::try_from(u32::from_le_bytes(four)).ok()
    };
    if wav.get(..4)? != b"RIFF" {
        return None;
    }
    // Behind RIFF, its length and WAVE come pieces, each with its name and its length.
    let mut at = 12;
    while wav.get(at..at + 4)? != b"data" {
        let long = number(at + 4)?;
        at += 8 + long + long % 2;
    }
    let sound = &wav[at + 8..(at + 8 + number(at + 4)?).min(wav.len())];
    let all = u32::try_from(sound.len() * times).ok()?;
    let head = u32::try_from(at).ok()?;
    let mut long = wav[..at + 8].to_vec();
    long[4..8].copy_from_slice(&(all + head).to_le_bytes());
    long[at + 4..].copy_from_slice(&all.to_le_bytes());
    long.extend(sound.repeat(times));
    (all > 0).then_some(long)
}

/// How long a WAV of one channel with 16 bits is.
fn sound_ms(wav: &[u8]) -> u32 {
    let Some(rate) = wav.get(24..28).and_then(|b| b.try_into().ok()) else {
        return 0;
    };
    let rate = u64::from(u32::from_le_bytes(rate)).max(1);
    let samples = (wav.len() as u64).saturating_sub(44) / 2;
    u32::try_from(samples * 1000 / rate).unwrap_or(u32::MAX)
}

/// Of 100 words of `said`, how many have to be changed, left out or put in to get `heard`.
fn wrong_percent(said: &str, heard: &str) -> u32 {
    let words = |text: &str| -> Vec<String> {
        text.split(|c: char| !c.is_alphanumeric() && c != '\'')
            .filter(|w| !w.is_empty())
            .map(str::to_lowercase)
            .collect()
    };
    let (said, heard) = (words(said), words(heard));
    let mut row: Vec<usize> = (0..=heard.len()).collect();
    for (i, word) in said.iter().enumerate() {
        let mut before = i;
        row[0] = i + 1;
        for (j, other) in heard.iter().enumerate() {
            let same = before + usize::from(word != other);
            before = row[j + 1];
            row[j + 1] = same.min(before + 1).min(row[j] + 1);
        }
    }
    let wrong = row[heard.len()] * 100 / said.len().max(1);
    u32::try_from(wrong).unwrap_or(u32::MAX)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn words_are_counted_and_not_their_form() {
        assert_eq!(
            wrong_percent("One, two three four.", "one two THREE four"),
            0
        );
        assert_eq!(wrong_percent("one two three four", "one two four"), 25);
        assert_eq!(
            wrong_percent("one two three four", "one two tree four five"),
            50
        );
        assert_eq!(wrong_percent("one two three four", ""), 100);
        assert_eq!(wrong_percent("", ""), 0);
    }

    /// The numbers of a trial: a sound of five minutes took 147 seconds. Fifteen minutes would have taken seven.
    #[test]
    fn a_slow_mac_takes_a_shorter_sound() {
        let took = |long_ms, long_work| Measured {
            model: "w".into(),
            kind: Kind::Transcription,
            neural: false,
            loaded_ms: 1,
            middle_ms: 1,
            slowest_ms: 1,
            first_ms: 1,
            work: 1,
            long_ms,
            long_work,
            wrong_percent: None,
        };
        for (ms, sound, longest) in [
            (147_300, 298_700, 150),
            (15_000, 123_000, 660),
            (6_000, 123_000, 900),
            (0, 123_000, 900),
            (82_000, 123_000, 120),
            (110_000, 60_000, 30),
            (110_000, 20_000, 0),
        ] {
            let measured = took(ms, sound);
            let longest = Duration::from_secs(longest);
            assert_eq!(measured.longest_sound(), longest, "{ms} ms for {sound}");
            assert_eq!(measured.how().longest_sound, longest);
            // And it is done in time.
            let needs = longest * ms / sound;
            assert!(needs <= Kind::Transcription.longest() / 4 * 3, "{needs:?}");
        }
        let voice = Measured {
            kind: Kind::Speech,
            ..took(0, 0)
        };
        assert_eq!(voice.how(), How::default());
    }

    #[test]
    fn a_long_sound_is_made_of_a_short_one() {
        // With a piece between the head and the sound, as ffmpeg writes it.
        let mut wav = b"RIFF\x34\0\0\0WAVEfmt \x10\0\0\0".to_vec();
        wav.extend([1, 0, 1, 0, 0x80, 0x3e, 0, 0, 0, 0x7d, 0, 0, 2, 0, 16, 0]);
        wav.extend(b"LIST\x03\0\0\0abc\0data\x04\0\0\0wxyz");
        let long = many_times(&wav, 3).unwrap();
        assert!(long.ends_with(b"abc\0data\x0c\0\0\0wxyzwxyzwxyz"));
        assert_eq!(long.len(), wav.len() + 8);
        assert_eq!(usize::from(long[4]), long.len() - 8);
        // The plain one of 44 bytes, which says its own length.
        let mut plain = wav[..36].to_vec();
        plain.extend(b"data\x04\0\0\0wxyz");
        assert_eq!(sound_ms(&many_times(&plain, 16_000).unwrap()), 2000);
        for wrong in [
            &b""[..],
            b"RIFF",
            b"RIFF....WAVE",
            b"OggS....WAVEdata\x01\0\0\0x",
            &wav[..56],
        ] {
            assert!(many_times(wrong, 2).is_none(), "{wrong:?}");
        }
    }

    #[test]
    fn a_sound_has_its_length() {
        let mut wav = vec![0; 44 + 22_050 * 2 / 2];
        wav[24..28].copy_from_slice(&22_050u32.to_le_bytes());
        assert_eq!(sound_ms(&wav), 500);
        assert_eq!(sound_ms(b"RIFF"), 0);
    }
}
