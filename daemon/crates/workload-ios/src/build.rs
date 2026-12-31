//! One build from its source to its results, the same in a VM and on the Mac.

use std::sync::{Arc, OnceLock};
use std::time::Duration;

use bytes::BytesMut;
use chrono::Utc;
use tokio::sync::Notify;
use tokio::task::JoinHandle;
use tokio::time::Instant;

use crate::api::{checksum, Answer, Assignment, Attempt, NotTaken, Source};
use crate::logs::{Logs, Masker};
use crate::measured::{self, Measured};
use crate::place::{Place, LOST};
use crate::platform::Platform;
use crate::scripts::{self, Pattern, Results};
use crate::statement::{Failed, File, Made, Signed};
use crate::{Stop, StopReason};

/// Limit for a build when the service names none.
const BUILD_LIMIT: u64 = 3600;
const LISTING_LIMIT: Duration = Duration::from_secs(300);
/// How long the service may be away when a build is to begin. After that another Mac
/// can have it.
const BEGIN_LIMIT: Duration = Duration::from_secs(600);
/// What a shell says of a program that was ended with SIGKILL.
const KILLED: i32 = 137;
/// What `timeout` says of a program whose time was over.
const OUT_OF_TIME: i32 = 124;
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
/// Tries to get a file out of the build's place. It does not depend on the service, so more of
/// them would only cost the customer time.
const TRIES_TO_READ: u32 = 3;
/// Tries with a service that does not know files of a failed build, or is being updated.
const TRIES_WITHOUT_ROUTE: u32 = 3;

/// The program in the machine offers no visitor a direct way then (docs/contracts/demo-v1).
const HIDES: &str = "export DEMO_DIRECT=off\n";

/// The two lists of files that a build can return. Each is the last but one part of the
/// address under which the service takes a file.
const RESULTS: &str = "artifacts";
const ON_FAILURE: &str = "artifacts-on-failure";

/// Who has failed, when it was neither the command nor the time limit.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Who {
    /// The order cannot be carried out as it is.
    Order,
    /// The source did not come, or is not what it should be.
    Source,
    /// This Mac, its VM, or the service.
    Machine,
    /// The command went well, but its results could not be returned.
    Results,
}

/// How a build ended. Not `Debug`: a note may hold the last words of the build,
/// and with them a secret. [`End::report`] masks them.
pub(crate) enum End {
    /// The command ran to its end: its exit code, and a remark.
    Exited(i32, String),
    /// The build ran out of time.
    TimedOut,
    /// The customer asked for something that does not work.
    Refused(Who, String),
    /// This Mac could not do its part.
    Fault(Who, String),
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
            Self::TimedOut => ("timed_out", OUT_OF_TIME, out_of_time, false),
            Self::Refused(_, note) => ("failed", 1, note.as_str(), false),
            Self::Fault(_, note) => ("failed", -1, note.as_str(), false),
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
        if let Some(word) = self.failure() {
            body["failure"] = word.into();
        }
        Some(body)
    }

    /// Who has failed, in the word that the customer reads. The service adds "cancelled".
    fn failure(&self) -> Option<&'static str> {
        Some(match self {
            Self::Exited(..) | Self::TimedOut => return self.failed().map(|f| f.word),
            Self::Refused(who, _) | Self::Fault(who, _) => match who {
                Who::Order => "refused",
                Who::Source => "source",
                Who::Machine => "machine",
                Who::Results => "results",
            },
            Self::NotBegun(_) | Self::Stopped(_) => "machine",
        })
    }

    /// How the customer's command has failed, if the place in which it ran is still there:
    /// `artifact_paths_on_failure` is for that.
    pub(crate) fn failed(&self) -> Option<Failed> {
        let (exit_code, word) = match self {
            Self::TimedOut => (OUT_OF_TIME, "time_limit"),
            Self::Exited(code, _) if *code != 0 => (*code, "command"),
            _ => return None,
        };
        Some(Failed { exit_code, word })
    }
}

/// Source, signing, command, results, in a place that is ready. `Err` is an end before or
/// after the command. `made` gets the source when it is there, and the files when the service
/// has taken all of them. `measured` becomes what this Mac has found before the command, if
/// it answers within `patience`.
pub(crate) async fn steps(
    place: &Place,
    Job {
        a,
        attempt,
        ahead,
        direct,
    }: Job<'_>,
    logs: &Logs,
    made: &mut Made,
    measured: &mut Measured,
    patience: Duration,
) -> Result<End, End> {
    let in_vm = matches!(place, Place::Vm { .. });
    let refused = |why| End::Refused(Who::Order, why);
    let patterns = a.artifact_paths.iter().map(|p| Pattern::parse(p));
    let patterns: Vec<Pattern> = patterns.collect::<Result<_, _>>().map_err(refused)?;
    let mut prelude = a.platform.setting();
    if !in_vm {
        prelude += &scripts::own_xcode(&a.xcode_version);
    }
    // Not in the settings of the order: behind them and its secrets, so that the word of this Mac's owner is the
    // last one, and what is signed about the order stays as it came.
    let hides = a.is_a_demo() && !direct();
    let own = if hides { HIDES } else { "" };
    let command = format!("{own}{}", a.build_command);
    let command = scripts::build(&prelude, &a.env, &a.secrets, &command);
    let command = command.map_err(refused)?;
    let signing = a.platform.signing(&a.secrets);
    if signing.is_some() && !in_vm {
        let why = "a certificate goes only into a virtual machine, and this Mac builds without";
        return Err(End::NotBegun(why.into()));
    }

    // Apple's programs are not in a machine for Android; its image says all. Who waits for a
    // demo waits for its picture.
    if a.platform == Platform::Ios && !a.is_a_demo() {
        measure(place, &prelude, measured, patience).await;
    }
    report_begin(attempt).await?;
    // The customer pays from here to the end, so the limit is for all of it.
    let limit = if a.timeout_secs > 0 {
        a.timeout_secs
    } else {
        BUILD_LIMIT
    };
    let work = async {
        made.began = Utc::now();
        made.source = fetch_source(place, a, attempt, ahead, logs).await?;
        let what = match a.source {
            Source::Git => "commit",
            Source::Upload => "source_sha256",
        };
        measured.set(what, &made.source);
        if let Some(script) = signing {
            if run(place, &script, logs).await? != 0 {
                let why = "the signing certificate or the profile could not be loaded, see the log";
                return Err(End::Refused(Who::Order, why.into()));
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
        let files = return_results(place, a.platform, &patterns, attempt, logs).await?;
        if files.is_empty() {
            let note = "no file matches artifact_paths, nothing is returned";
            logs.say(note);
            return Ok(End::Exited(0, note.into()));
        }
        made.files = files;
        made.ended = Utc::now();
        Ok(End::Exited(0, String::new()))
    };
    tokio::time::timeout(Duration::from_secs(limit), work)
        .await
        .unwrap_or(Ok(End::TimedOut))
}

/// Ask the place what is in it, as long as nothing of the customer has run there. No build
/// ends by that.
async fn measure(place: &Place, prelude: &str, measured: &mut Measured, patience: Duration) {
    let nothing = Masker::default();
    let script = format!("{prelude}{}", measured::SCRIPT);
    let asked = place.run(&script, &nothing, |stream, line| {
        if stream == "stdout" {
            measured.read(line);
        }
    });
    let asked = tokio::time::timeout(patience, asked).await;
    if !matches!(asked, Ok(Ok(0))) {
        tracing::warn!(
            ?asked,
            "not all is known about what this build is made with"
        );
    }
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
    let note = format!("the connection to the build was lost: {why}");
    End::Fault(Who::Machine, note)
}

/// A script ended without its exit code, after the build command had begun. Then the VM
/// was in the customer's hands: only if it is gone, or something was lost on the way from it,
/// is that the fault of this Mac.
async fn broken(place: &Place, why: String) -> End {
    if why == LOST || !place.answers().await {
        return lost(why);
    }
    let note = format!("the build ended the shell that ran it: {why}");
    End::Exited(KILLED, note)
}

/// What is to be built: the order, the service it comes from, and its source as far as it
/// has come already.
pub(crate) struct Job<'a> {
    pub(crate) a: &'a Assignment,
    pub(crate) attempt: &'a Attempt,
    pub(crate) ahead: Ahead,
    /// See [`crate::Runner::direct_when`].
    pub(crate) direct: &'a (dyn Fn() -> bool + Send + Sync),
}

/// The source of a build, on its way while the machine for it starts. Dropped, it stops.
/// The customer does not pay for that time, and nothing of it is written to this Mac.
#[derive(Default)]
pub(crate) struct Ahead(Option<JoinHandle<Begun>>);

/// What there is of the source.
#[derive(Default)]
struct Begun {
    /// What the service has said, empty if it did not come to that.
    sha256: String,
    bytes: BytesMut,
    whole: bool,
}

impl Ahead {
    pub(crate) fn of(a: &Assignment, attempt: &Attempt, most: usize) -> Self {
        let attempt = attempt.clone();
        let task = async move { begin(&attempt, most).await };
        Self((a.source == Source::Upload).then(|| tokio::spawn(task)))
    }

    async fn take(mut self) -> Begun {
        match &mut self.0 {
            Some(task) => task.await.unwrap_or_default(),
            None => Begun::default(),
        }
    }
}

impl Drop for Ahead {
    fn drop(&mut self) {
        if let Some(task) = &self.0 {
            task.abort();
        }
    }
}

/// One try, and nothing is an error here: [`download`] goes on where this has stopped, and
/// says what is wrong.
async fn begin(attempt: &Attempt, most: usize) -> Begun {
    let mut begun = Begun::default();
    let Ok(mut response) = attempt.source(0).await else {
        return begun;
    };
    begun.sha256 = checksum(&response).unwrap_or_default();
    let size = response.content_length().unwrap_or(0);
    begun.bytes.reserve(most.min(size as usize)); // else it is copied each time it grows
    while begun.bytes.len() < most {
        match tokio::time::timeout(SILENCE, response.chunk()).await {
            Ok(Ok(Some(chunk))) => begun.bytes.extend_from_slice(&chunk),
            Ok(Ok(None)) => {
                begun.whole = true;
                break;
            }
            _ => break,
        }
    }
    begun
}

/// Returns what the source is: the commit, or the SHA-256 of the archive. Nothing of the
/// customer has run by then, so it is true whatever the build does later.
async fn fetch_source(
    place: &Place,
    a: &Assignment,
    attempt: &Attempt,
    ahead: Ahead,
    logs: &Logs,
) -> Result<String, End> {
    let fault = |why: String| End::Fault(Who::Source, why);
    if a.source == Source::Git {
        let script = scripts::clone(&a.repo_url, &a.git_ref);
        let script = script.map_err(|why| End::Refused(Who::Order, why))?;
        logs.say("cloning the repository");
        if run(place, &script, logs).await? != 0 {
            return Err(fault(
                "the repository could not be cloned, see the log".into(),
            ));
        }
        let (mut commit, nothing) = (None, Masker::default());
        let asked = place.run(scripts::COMMIT, &nothing, |stream, l| {
            if stream == "stdout" {
                commit = scripts::commit(l).or(commit.take());
            }
        });
        asked.await.map_err(lost)?;
        let unknown = "the repository was cloned, but Git does not say at which commit";
        return commit.ok_or_else(|| fault(unknown.into()));
    }
    logs.say("fetching the uploaded source");
    let sha256 = download(place, &a.source_sha256, attempt, ahead.take().await).await?;
    match run(place, &scripts::unpack(a.platform, &sha256), logs).await? {
        0 => Ok(sha256.to_ascii_lowercase()),
        scripts::DAMAGED => Err(fault("the source did not arrive whole".into())),
        _ => {
            let why = "the uploaded source is not a tar.gz";
            Err(End::Refused(Who::Source, why.into()))
        }
    }
}

/// Bring the archive into the build's place without a file on this Mac: what has `begun`,
/// and the rest. A broken download goes on where it stopped. Returns the checksum it must have.
async fn download(
    place: &Place,
    sha256: &str,
    attempt: &Attempt,
    begun: Begun,
) -> Result<String, End> {
    let fault = |why: String| End::Fault(Who::Source, why);
    let mut sha256 = sha256.to_string();
    if sha256.is_empty() {
        sha256 = begun.sha256;
    }
    let mut part = begun.bytes;
    let mut received = part.len() as u64;
    while part.len() >= PART {
        let full = part.split_to(PART).freeze();
        place.append(scripts::SOURCE, full).await.map_err(lost)?;
    }
    if begun.whole {
        let last = part.freeze();
        place.append(scripts::SOURCE, last).await.map_err(lost)?;
        return Ok(sha256);
    }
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
                return Err(fault("this Mac may not have the source any more".into()));
            }
            Err(Answer::Refused(code)) => {
                return Err(fault(format!(
                    "the service does not give the source: {code}"
                )));
            }
            Err(Answer::Later(pause)) => pause,
            Err(Answer::Taken) => Duration::ZERO,
        };
        failures += 1;
        if failures >= TRIES {
            return Err(fault("the source could not be fetched".into()));
        }
        tracing::warn!(
            received,
            "the download of the source broke off, trying again"
        );
        tokio::time::sleep(pause).await;
    }
}

/// Send everything that matches. Returns what the service has taken.
async fn return_results(
    place: &Place,
    platform: Platform,
    patterns: &[Pattern],
    attempt: &Attempt,
    logs: &Logs,
) -> Result<Vec<File>, End> {
    let (results, wrong) = match find(place, patterns).await {
        Ok(found) => found,
        Err(why) => return Err(broken(place, why).await),
    };
    if let Some(why) = wrong {
        let why = format!("{why} artifact_paths");
        return Err(End::Refused(Who::Results, why));
    }
    let mut returned = Vec::new();
    for (name, result) in results.named() {
        let packed = match pack(place, &result.pack(platform), logs).await {
            Ok(packed) => packed,
            Err(why) => return Err(broken(place, why).await),
        };
        let Some((size, sha256)) = packed else {
            let why = format!("{name} could not be packed, see the log");
            return Err(End::Refused(Who::Results, why));
        };
        logs.say(&format!("returning {name} ({size} bytes)"));
        send_result(place, attempt, RESULTS, &name, size, &sha256).await?;
        returned.push(File { name, size, sha256 });
    }
    Ok(returned)
}

/// Send what `artifact_paths_on_failure` names, when the command has ended with something
/// else than 0 or the time is over. That stays the end of the build: whatever goes wrong
/// with one of these files is a line in the log. An error is another matter: nobody wants
/// the build any more. `made` gets each file that the service has taken, so it has them also
/// when somebody ends this before its time.
pub(crate) async fn return_on_failure(
    place: &Place,
    a: &Assignment,
    attempt: &Attempt,
    logs: &Logs,
    made: &mut Made,
) -> Result<(), StopReason> {
    if made.source.is_empty() {
        logs.say(
            "nothing comes back for artifact_paths_on_failure: the time was over before the \
             source was there",
        );
        return Ok(());
    }
    // Without a VM the shell ends the command when its time is over (FOLDER_SHELL). Wait until
    // it is gone: it could still write.
    place.end().await;
    let (mut patterns, mut texts) = (Vec::new(), Vec::new());
    for text in &a.artifact_paths_on_failure {
        match Pattern::parse(text) {
            Ok(p) => {
                patterns.push(p);
                texts.push(text);
            }
            Err(why) => logs.say(&why),
        }
    }
    let (results, wrong) = match find(place, &patterns).await {
        Ok(found) => found,
        Err(why) => {
            logs.say(&format!(
                "nothing comes back for artifact_paths_on_failure: the build does not answer: {why}"
            ));
            return Ok(());
        }
    };
    if let Some(why) = wrong {
        logs.say(&format!(
            "{why} artifact_paths_on_failure; some are left out"
        ));
    } else {
        for (place, text) in texts.iter().enumerate() {
            if !results.has_match(place) {
                logs.say(&format!(
                    "no file matches {text:?} of artifact_paths_on_failure"
                ));
            }
        }
    }
    let mut files = results.named();
    files.truncate(scripts::MAX_RESULTS);
    if !files.is_empty() && made.failed.is_some_and(|f| f.word == "time_limit") {
        logs.say("the time was over, so a file that the command was still writing is not complete");
    }
    for (name, file) in files {
        let (size, sha256) = match pack(place, &file.copy(a.platform), logs).await {
            Ok(Some(packed)) => packed,
            Ok(None) => {
                logs.say(&format!(
                    "{name} could not be packed and does not come back"
                ));
                continue;
            }
            Err(why) => {
                logs.say(&format!("no more files come back: {why}"));
                return Ok(());
            }
        };
        logs.say(&format!(
            "returning {name} ({size} bytes) of the failed build"
        ));
        match send_result(place, attempt, ON_FAILURE, &name, size, &sha256).await {
            Ok(()) => {
                made.files.push(File { name, size, sha256 });
                made.ended = Utc::now();
            }
            Err(End::Stopped(why)) => return Err(why),
            // It is this one file: it is too large, or nobody should unpack it.
            Err(End::Refused(_, why)) => logs.say(&why),
            Err(End::Fault(_, why)) => {
                logs.say(&format!("{why}; no more files come back"));
                return Ok(());
            }
            Err(_) => return Ok(()),
        }
    }
    Ok(())
}

/// What matches the patterns, and why that is not all: a text that ends before the name of
/// the list in the order. An error means that the place did not answer.
async fn find(place: &Place, patterns: &[Pattern]) -> Result<(Results, Option<String>), String> {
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
        Ok(Err(why)) => return Err(why),
        Err(_) => wrong = Some("5 minutes were not enough to list the files for".into()),
    }
    Ok((results, wrong))
}

/// Run a script of [`scripts::Found`]. Returns size and checksum, `None` if it could not do it. An
/// error means that the place did not answer.
async fn pack(place: &Place, script: &str, logs: &Logs) -> Result<Option<(u64, String)>, String> {
    let mut about = None;
    let mut said = Vec::new();
    let nothing = Masker::default();
    let packing = place.run(script, &nothing, |stream, l| {
        match scripts::packed(l).filter(|_| stream == "stdout") {
            Some(p) => about = Some(p),
            None if said.len() < 20 => said.push(String::from_utf8_lossy(l).into_owned()),
            None => {}
        }
    });
    let code = packing.await?;
    for line in said.iter().filter(|l| !l.is_empty()) {
        logs.say(line);
    }
    Ok(about.filter(|_| code == 0))
}

/// Hand over what this Mac has signed about a build that is done and whose files are at the
/// service: `what` they are. So nothing that goes wrong here changes how it ended: whoever
/// needs a signature refuses files that have none. An error is another matter: nobody wants
/// the build any more. It has a time of its own, `limit`.
pub(crate) async fn send_statement(
    signed: Result<Signed, String>,
    what: &str,
    limit: Duration,
    attempt: &Attempt,
    logs: &Logs,
    stop: &Stop,
) -> Result<(), StopReason> {
    let Signed { envelope, key } = match signed {
        Ok(signed) => signed,
        Err(why) => {
            tracing::error!(why, "the files of a build are not signed");
            logs.say(&format!(
                "{what} are not signed: this Mac cannot use its key"
            ));
            return Ok(());
        }
    };
    let until = Instant::now() + limit;
    let why = loop {
        let pause = match attempt.statement(&envelope).await {
            Answer::Taken => {
                logs.say(&format!("signed {what} with the key {key}"));
                return Ok(());
            }
            Answer::Over => return Err(StopReason::Over),
            Answer::Refused(code) => break format!("the service refused the statement: {code}"),
            Answer::Later(pause) => pause,
        };
        tokio::select! {
            biased;
            why = stop.wait() => match why {
                StopReason::Over => return Err(why),
                StopReason::Shutdown => break "the program on the Mac was stopped".into(),
            },
            () = tokio::time::sleep_until(until) => {
                break "the service did not take the statement in time".into();
            }
            () = tokio::time::sleep(pause) => {}
        }
    };
    tracing::warn!(why, "the files of a build are not signed");
    logs.say(&format!("{what} are not signed: {why}"));
    Ok(())
}

async fn send_result(
    place: &Place,
    attempt: &Attempt,
    folder: &str,
    name: &str,
    size: u64,
    sha256: &str,
) -> Result<(), End> {
    let no = |why: String| format!("{name} cannot be returned: {why}");
    let fault = |why| Err(End::Fault(Who::Results, why));
    let (mut without_store, mut without_route, mut half) = (0, 0, 0);
    for _ in 0..TRIES {
        let broke = Arc::new(OnceLock::new());
        let content = place.read(scripts::RESULT, size, Arc::clone(&broke));
        let content = content.map_err(lost)?;
        let sent = attempt.result(folder, name, size, sha256, content).await;
        let pause = match (sent, broke.get()) {
            (Ok(Answer::Taken), _) => return Ok(()),
            (Ok(Answer::Over), _) => return Err(End::Stopped(StopReason::Over)),
            // Whatever the service says of half a file is not the reason.
            (_, Some(why)) => {
                half += 1;
                tracing::warn!(
                    name,
                    why,
                    half,
                    "a result does not come out of its build whole"
                );
                if half >= TRIES_TO_READ {
                    return fault(format!(
                        "{name} could not be read out of the virtual machine whole, in \
                         {TRIES_TO_READ} tries: {why}. This is the fault of this Mac, not of the build"
                    ));
                }
                // The service has nothing to do with it, so nobody waits for that.
                Duration::from_secs(1)
            }
            // It broke off on the way or arrived damaged.
            (Ok(Answer::Refused(400)), _) => Duration::from_secs(1),
            (Ok(Answer::Refused(code)), _) => {
                return fault(format!("the service refused {name}: {code}"));
            }
            (Ok(Answer::Later(pause)), _) => pause,
            (Err(NotTaken::Unknown(pause)), _) if folder == ON_FAILURE => {
                without_route += 1;
                if without_route >= TRIES_WITHOUT_ROUTE {
                    return fault("the service takes no files of a failed build yet".into());
                }
                pause
            }
            (Err(NotTaken::Unknown(pause)), _) => pause,
            // It is what the build has made, so another try or another Mac changes nothing.
            (Err(NotTaken::Wrong(why)), _) => return Err(End::Refused(Who::Results, no(why))),
            (Err(NotTaken::Full(why)), _) => return fault(no(why)),
            (Err(NotTaken::Away(why, pause)), _) => {
                without_store += 1;
                if without_store >= TRIES_WITHOUT_STORE {
                    return fault(no(why));
                }
                pause
            }
        };
        tokio::time::sleep(pause).await;
    }
    fault(format!("{name} could not be delivered"))
}
