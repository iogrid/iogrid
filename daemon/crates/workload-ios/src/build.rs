//! One build from its source to its results, the same in a VM and on the Mac.

use std::time::Duration;

use bytes::BytesMut;
use tokio::sync::Notify;

use crate::api::{checksum, Answer, Assignment, Attempt, NotTaken, Source};
use crate::logs::{Logs, Masker};
use crate::place::Place;
use crate::platform::Platform;
use crate::scripts::{self, Pattern, Results};
use crate::StopReason;

/// Limit for a build when the service names none.
const BUILD_LIMIT: u64 = 3600;
const LISTING_LIMIT: Duration = Duration::from_secs(300);
/// How long the service may be away when a build is to begin. After that another Mac
/// can have it.
const BEGIN_LIMIT: Duration = Duration::from_secs(600);
/// What a shell says of a program that was ended with SIGKILL.
const KILLED: i32 = 137;
/// The source goes into the VM in parts of this size. `tart exec` reads all it
/// gets into memory, however slowly the VM takes it.
const PART: usize = 32 * 1024 * 1024;
/// A download that is silent for so long is broken.
const SILENCE: Duration = Duration::from_secs(60);
/// Tries without any progress: ten minutes with the usual pause. The service may
/// be restarting, and that must not cost a finished build its results.
const TRIES: u32 = 40;
/// Tries while the store of the service does not answer: two minutes with that pause.
const TRIES_WITHOUT_STORE: u32 = 9;

/// How a build ended. Not `Debug`: a note may hold the last words of the build,
/// and with them a secret. [`End::report`] masks them.
pub(crate) enum End {
    /// The command ran to its end: its exit code, and a remark.
    Exited(i32, String),
    /// The build ran out of time.
    TimedOut,
    /// The customer asked for something that does not work.
    Refused(String),
    /// This Mac could not do its part.
    Fault(String),
    /// This Mac did not even begin, another one can.
    NotBegun(String),
    /// Somebody stopped it.
    Stopped(StopReason),
}

impl End {
    /// The final report, `None` when nobody wants one. Exit code -1 means that this Mac
    /// could not do its part. Who pays is decided elsewhere (ADR 0004).
    pub(crate) fn report(&self, masker: &Masker) -> Option<serde_json::Value> {
        let interrupted = "the program on the Mac was stopped during the build";
        let out_of_time = "the build ran out of time; timeout_secs is for the source, the \
                           command and the results together";
        let (status, exit_code, note, again) = match self {
            Self::Exited(0, note) => ("succeeded", 0, note.as_str(), false),
            Self::Exited(code, note) => ("failed", *code, note.as_str(), false),
            Self::TimedOut => ("timed_out", 124, out_of_time, false),
            Self::Refused(note) => ("failed", 1, note.as_str(), false),
            Self::Fault(note) => ("failed", -1, note.as_str(), false),
            Self::NotBegun(note) => ("failed", -1, note.as_str(), true),
            Self::Stopped(StopReason::Shutdown) => ("failed", -1, interrupted, true),
            Self::Stopped(StopReason::Over) => return None,
        };
        let mut body = serde_json::json!({
            "status": status,
            "exit_code": exit_code,
            "note": masker.mask(note),
        });
        if again {
            // Another Mac, or this one later, can do it.
            body["retry"] = true.into();
        }
        Some(body)
    }
}

/// Source, signing, command, results, in a place that is ready. `Err` is an end
/// before or after the command.
pub(crate) async fn steps(
    place: &Place,
    a: &Assignment,
    attempt: &Attempt,
    logs: &Logs,
) -> Result<End, End> {
    let in_vm = matches!(place, Place::Vm { .. });
    let patterns = a.artifact_paths.iter().map(|p| Pattern::parse(p));
    let patterns: Vec<Pattern> = patterns.collect::<Result<_, _>>().map_err(End::Refused)?;
    let mut prelude = a.platform.setting();
    if !in_vm {
        prelude += &scripts::own_xcode(&a.xcode_version);
    }
    let command = scripts::build(&prelude, &a.env, &a.secrets, &a.build_command);
    let command = command.map_err(End::Refused)?;
    let signing = a.platform.signing(&a.secrets);
    if signing.is_some() && !in_vm {
        let why = "a certificate goes only into a virtual machine, and this Mac builds without";
        return Err(End::NotBegun(why.into()));
    }

    report_begin(attempt).await?;
    // The customer pays from here to the end, so the limit is for all of it.
    let limit = if a.timeout_secs > 0 {
        a.timeout_secs
    } else {
        BUILD_LIMIT
    };
    let work = async {
        fetch_source(place, a, attempt, logs).await?;
        if let Some(script) = signing {
            if run(place, &script, logs).await? != 0 {
                let why = "the signing certificate or the profile could not be loaded, see the log";
                return Err(End::Refused(why.into()));
            }
        }

        logs.say("running the build command");
        let line = |stream, l: &[u8]| logs.line(stream, l);
        let code = match place.run(&command, logs.masker(), line).await {
            Ok(code) => code,
            Err(why) => return Err(broken(place, why).await),
        };
        if code != 0 || patterns.is_empty() {
            return Ok(End::Exited(code, String::new()));
        }
        let note = return_results(place, a.platform, &patterns, attempt, logs).await?;
        Ok(End::Exited(0, note))
    };
    tokio::time::timeout(Duration::from_secs(limit), work)
        .await
        .unwrap_or(Ok(End::TimedOut))
}

/// From this report on the customer pays. So it comes after the image and the
/// start of the VM.
async fn report_begin(attempt: &Attempt) -> Result<(), End> {
    let body = serde_json::json!({ "status": "running" });
    let report = async {
        for tries in 0.. {
            let answer = attempt.status(&body).await;
            match answer.pause(tries) {
                Some(pause) => tokio::time::sleep(pause).await,
                None if answer == Answer::Over => return Err(End::Stopped(StopReason::Over)),
                None => break,
            }
        }
        Ok(())
    };
    tokio::time::timeout(BEGIN_LIMIT, report)
        .await
        .unwrap_or_else(|_| Err(End::NotBegun("the service could not be reached".into())))
}

/// Run a script whose output the customer sees.
async fn run(place: &Place, script: &str, logs: &Logs) -> Result<i32, End> {
    let line = |stream, l: &[u8]| logs.line(stream, l);
    place.run(script, logs.masker(), line).await.map_err(lost)
}

fn lost(why: String) -> End {
    End::Fault(format!("the connection to the build was lost: {why}"))
}

/// A script ended without its exit code, after the build command had begun. Then the VM
/// was in the customer's hands: only if it is gone is that the fault of this Mac.
async fn broken(place: &Place, why: String) -> End {
    if !place.answers().await {
        return lost(why);
    }
    let note = format!("the build ended the shell that ran it: {why}");
    End::Exited(KILLED, note)
}

async fn fetch_source(
    place: &Place,
    a: &Assignment,
    attempt: &Attempt,
    logs: &Logs,
) -> Result<(), End> {
    if a.source == Source::Git {
        let script = scripts::clone(&a.repo_url, &a.git_ref).map_err(End::Refused)?;
        logs.say("cloning the repository");
        return match run(place, &script, logs).await? {
            0 => Ok(()),
            _ => Err(End::Fault(
                "the repository could not be cloned, see the log".into(),
            )),
        };
    }
    logs.say("fetching the uploaded source");
    let sha256 = download(place, &a.source_sha256, attempt).await?;
    match run(place, &scripts::unpack(a.platform, &sha256), logs).await? {
        0 => Ok(()),
        scripts::DAMAGED => Err(End::Fault("the source did not arrive whole".into())),
        _ => Err(End::Refused("the uploaded source is not a tar.gz".into())),
    }
}

/// Bring the archive into the build's place without a file on this Mac. A broken
/// download goes on where it stopped. Returns the checksum it must have.
async fn download(place: &Place, sha256: &str, attempt: &Attempt) -> Result<String, End> {
    let mut sha256 = sha256.to_string();
    let mut part = BytesMut::new();
    let mut received = 0_u64;
    let mut failures = 0;
    loop {
        let pause = match attempt.source(received).await {
            Ok(mut response) => {
                if let Some(sum) = checksum(&response).filter(|_| sha256.is_empty()) {
                    sha256 = sum;
                }
                // The service sent the whole file again: skip what is here.
                let ranged = response.status() == reqwest::StatusCode::PARTIAL_CONTENT;
                let mut skip = if ranged { 0 } else { received };
                loop {
                    match tokio::time::timeout(SILENCE, response.chunk()).await {
                        Ok(Ok(Some(chunk))) => {
                            let known = skip.min(chunk.len() as u64);
                            skip -= known;
                            let new = &chunk[known as usize..];
                            if !new.is_empty() {
                                failures = 0;
                            }
                            received += new.len() as u64;
                            part.extend_from_slice(new);
                            if part.len() >= PART {
                                let full = part.split().freeze();
                                place.append(scripts::SOURCE, full).await.map_err(lost)?;
                            }
                        }
                        Ok(Ok(None)) => {
                            let last = part.split().freeze();
                            place.append(scripts::SOURCE, last).await.map_err(lost)?;
                            return Ok(sha256);
                        }
                        _ => break,
                    }
                }
                Duration::from_secs(1)
            }
            Err(Answer::Over) => return Err(End::Stopped(StopReason::Over)),
            Err(Answer::Refused(403)) => {
                return Err(End::Fault(
                    "this Mac may not have the source any more".into(),
                ));
            }
            Err(Answer::Refused(code)) => {
                return Err(End::Fault(format!(
                    "the service does not give the source: {code}"
                )));
            }
            Err(Answer::Later(pause)) => pause,
            Err(Answer::Taken) => Duration::ZERO,
        };
        failures += 1;
        if failures >= TRIES {
            return Err(End::Fault("the source could not be fetched".into()));
        }
        tracing::warn!(
            received,
            "the download of the source broke off, trying again"
        );
        tokio::time::sleep(pause).await;
    }
}

/// Send everything that matches. Returns a remark for the customer.
async fn return_results(
    place: &Place,
    platform: Platform,
    patterns: &[Pattern],
    attempt: &Attempt,
    logs: &Logs,
) -> Result<String, End> {
    // A name must stay as it is, so nothing is masked here.
    let nothing = Masker::default();
    let mut results = Results::default();
    let mut wrong = None;
    let enough = Notify::new();
    let list = scripts::list(patterns);
    let listing = place.run(&list, &nothing, |stream, l| {
        if stream == "stdout" && wrong.is_none() {
            wrong = results.add(l, patterns).err();
            if wrong.is_some() {
                enough.notify_one();
            }
        }
    });
    let listed = tokio::time::timeout(LISTING_LIMIT, async {
        tokio::select! {
            biased;
            () = enough.notified() => Ok(0),
            code = listing => code,
        }
    });
    match listed.await {
        Ok(Ok(_)) => {}
        Ok(Err(why)) => return Err(broken(place, why).await),
        Err(_) => {
            wrong = Some("the files for artifact_paths could not be listed in 5 minutes".into());
        }
    }
    if let Some(why) = wrong {
        return Err(End::Refused(why));
    }
    let results = results.named();
    if results.is_empty() {
        let note = "no file matches artifact_paths, nothing is returned";
        logs.say(note);
        return Ok(note.into());
    }
    for (name, result) in results {
        let mut about = None;
        let mut said = Vec::new();
        let pack = result.pack(platform);
        let packing = place.run(&pack, &nothing, |stream, l| {
            match scripts::packed(l).filter(|_| stream == "stdout") {
                Some(p) => about = Some(p),
                None if said.len() < 20 => said.push(String::from_utf8_lossy(l).into_owned()),
                None => {}
            }
        });
        let code = match packing.await {
            Ok(code) => code,
            Err(why) => return Err(broken(place, why).await),
        };
        for line in said.iter().filter(|l| !l.is_empty()) {
            logs.say(line);
        }
        let (0, Some((size, sha256))) = (code, about) else {
            return Err(End::Refused(format!(
                "{name} could not be packed, see the log"
            )));
        };
        logs.say(&format!("returning {name} ({size} bytes)"));
        send_result(place, attempt, &name, size, &sha256).await?;
    }
    Ok(String::new())
}

async fn send_result(
    place: &Place,
    attempt: &Attempt,
    name: &str,
    size: u64,
    sha256: &str,
) -> Result<(), End> {
    let no = |why: String| format!("{name} cannot be returned: {why}");
    let mut without_store = 0;
    for _ in 0..TRIES {
        let content = place.read(scripts::RESULT).map_err(lost)?;
        let pause = match attempt.result(name, size, sha256, content).await {
            Ok(Answer::Taken) => return Ok(()),
            Ok(Answer::Over) => return Err(End::Stopped(StopReason::Over)),
            // It broke off on the way or arrived damaged.
            Ok(Answer::Refused(400)) => Duration::from_secs(1),
            Ok(Answer::Refused(code)) => {
                return Err(End::Fault(format!("the service refused {name}: {code}")));
            }
            Ok(Answer::Later(pause)) => pause,
            // It is what the build has made, so another try or another Mac changes nothing.
            Err(NotTaken::Wrong(why)) => return Err(End::Refused(no(why))),
            Err(NotTaken::Full(why)) => return Err(End::Fault(no(why))),
            Err(NotTaken::Away(why, pause)) => {
                without_store += 1;
                if without_store >= TRIES_WITHOUT_STORE {
                    return Err(End::Fault(no(why)));
                }
                pause
            }
        };
        tokio::time::sleep(pause).await;
    }
    Err(End::Fault(format!("{name} could not be delivered")))
}
