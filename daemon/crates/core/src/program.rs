//! Which version of iogridd this machine should have, and the way to it (docs/adr/0012).
//!
//! Once a minute the program tells our service which version runs here and how far a new one
//! is, and hears which one we want here. That is all the service can say: a version and
//! whether it comes by itself. The rest is decided here and by root
//! (`update_host` in the crate of each system), which takes only what is signed by us.
//!
//! - A version that is only offered waits for the owner: the button on the website, in the menu
//!   at the top of his screen, or `iogridd update`.
//! - Then root fetches and checks it, while customers go on.
//! - Then this machine takes nothing new, and when the last customer has ended, root puts the
//!   new version in the place of this one. A phone may stay open for weeks: when the owner has asked for
//!   this version, it is saved and goes on on another Mac. A version that comes by itself does that after
//!   a day, and then a customer's program that never ends goes on on another computer too.
//!
//! Whoever runs the command of the installer by hand changes the program himself. The installer
//! asks for a machine that is free first ([`Program::make_free`]): the same rest, for as long as
//! it goes on asking, and the phones go on on another Mac.

use std::path::{Path, PathBuf};
#[cfg(target_os = "macos")]
use std::process::Stdio;
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime};

use chrono::{DateTime, Local, Utc};
use iogrid_ui_bridge::Free;
use iogrid_update::{said, want, Said, Step, Version, Wish, WISH};
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use tokio::sync::Notify;

use crate::renewal::{Hold, Renewal};

/// Between two looks at what root says.
const LOOK: Duration = Duration::from_secs(5);
/// For an answer of the service. Our edge says after 25 seconds that the service hangs.
const ANSWER: Duration = Duration::from_secs(30);
/// Between two questions, if nothing has changed.
const ASK: Duration = Duration::from_secs(60);
/// The poller may have asked for a build just before this machine began to stay free.
const SETTLED: Duration = Duration::from_secs(30);
/// A version that comes now gives phones so long: 80 seconds in which their users read that they move (`toMove` in
/// build-gateway, and one poll), and then three minutes to be saved.
const GRACE: Duration = Duration::from_secs(80 + 180);
/// Root has one try after the other. Longer than a download may take there.
const STUCK: Duration = Duration::from_secs(5 * 3600);
/// After a download that broke.
const AGAIN: Duration = Duration::from_secs(10 * 60);
/// After a file that was not ours. We have to put another one there first.
const REFUSED: Duration = Duration::from_secs(3600);
/// So long nobody comes after the installer has asked for that. It asks again and again while it waits, and when somebody has
/// ended it this machine works again by itself.
const FREE: Duration = Duration::from_secs(300);
/// No pause is longer than this, and nothing that never ends holds a new version up for longer.
const DAY: Duration = Duration::from_secs(24 * 3600);
/// Root is never at the change for so long: then its last word was lost, on a full disk for
/// example.
const CHANGE: Duration = Duration::from_secs(3600);
/// A MacBook with a closed lid wakes for seconds, a few times in an hour. No version comes in so short a time, so it
/// then stays awake for one try: the download, the change and the proof of the new one.
const AWAKE: Duration = Duration::from_secs(15 * 60);
/// From the beginning of one such try to the next.
const AWAKE_AGAIN: Duration = Duration::from_secs(3600);

/// The two files between this program and root. On Windows the first one is only the memory of this
/// program: the job there hears the wish with [`crate::answer`].
#[derive(Debug, Clone)]
pub struct Files {
    wish: PathBuf,
    said: PathBuf,
}

impl Files {
    /// Where the service of this computer has them, if root listens there.
    pub fn of_the_service(state_dir: &Path) -> Option<Self> {
        Some(Self {
            wish: state_dir.join(WISH),
            said: where_root_says(state_dir)?,
        })
    }

    /// What root says, and since when.
    fn word(&self) -> Option<(Said, Duration)> {
        let since = age(&self.said)?;
        said(&self.said).map(|it| (it, since))
    }

    /// Say it to root, and again when root does not react. What is written only by half is no
    /// wish, so this file needs no other care.
    fn put(&self, wish: Option<Wish>) -> std::io::Result<()> {
        let before = std::fs::read_to_string(&self.wish).unwrap_or_default();
        match wish {
            None if before.is_empty() => Ok(()),
            None => std::fs::write(&self.wish, ""),
            Some(wish) => {
                let same = before.parse() == Ok(wish);
                if same && age(&self.wish).is_some_and(|age| age < ASK) {
                    return Ok(());
                }
                tracing::info!(%wish, "asking root for a new version of this program");
                want(&self.wish, wish)
            }
        }
    }
}

#[cfg(target_os = "macos")]
fn where_root_says(_: &Path) -> Option<PathBuf> {
    let label = iogrid_platform_mac::update_host::LABEL;
    let job = format!("/Library/LaunchDaemons/{label}.plist");
    let said = iogrid_platform_mac::update::said_file;
    Path::new(&job).exists().then(said)
}

#[cfg(target_os = "linux")]
fn where_root_says(state_dir: &Path) -> Option<PathBuf> {
    use iogrid_platform_linux::update_host::{listens, said_file};
    // coordinator/tests/builds plays root.
    if cfg!(feature = "stand-in-mac") {
        return std::env::var_os("IOGRID_TEST_UPDATE_SAID").map(PathBuf::from);
    }
    if crate::container::is_here() {
        return iogrid_platform_linux::container::said_file(state_dir);
    }
    listens(state_dir).then(said_file)
}

#[cfg(windows)]
fn where_root_says(_: &Path) -> Option<PathBuf> {
    use iogrid_platform_windows::update_host::{listens, said_file};
    listens().then(said_file)
}

#[cfg(not(any(target_os = "macos", target_os = "linux", windows)))]
fn where_root_says(_: &Path) -> Option<PathBuf> {
    None
}

/// How a new version comes to a computer where root does not listen.
fn by_hand() -> String {
    let command = "To get it, run the command of the installation again, without a code: \
                   https://iogrid.org/onboard";
    #[cfg(target_os = "linux")]
    if crate::container::is_here() {
        return "To get it, load the newer image and make the container again, with the same volume: \
                https://iogrid.org/install"
            .into();
    }
    #[cfg(target_os = "linux")]
    if iogrid_platform_linux::is_from_a_package() {
        return "It comes with the updates of this system, from its package manager.".into();
    }
    #[cfg(any(target_os = "linux", windows))]
    if !iogrid_update::ours::takes_updates() {
        return format!("This build does not update itself. {command}");
    }
    command.into()
}

/// `None`: it is not there. A clock that was set back makes it old: then it is tried again.
fn age(file: &Path) -> Option<Duration> {
    let changed = file.metadata().and_then(|it| it.modified()).ok()?;
    let age = SystemTime::now().duration_since(changed);
    Some(age.unwrap_or(Duration::MAX))
}

/// How it is with a new version here. The service and the website know these words.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum State {
    /// Nothing newer is meant for this machine.
    #[default]
    Current,
    /// The owner can have one.
    Offered,
    /// Root gets it, or tries again soon.
    Fetching,
    /// It is here, and customers are too.
    Waiting,
    /// Root puts it in the place of this one.
    Installing,
    /// It does not come.
    Failed,
}

/// The answer of the service. An older one does not know the question, and a newer one may say
/// more.
#[derive(Debug, Default, Deserialize)]
#[serde(default)]
struct Answer {
    /// Empty: this machine has what it should have.
    version: String,
    /// It comes without the owner, or he has pressed the button on the website.
    go: bool,
    /// Its owner waits for it: he has pressed that button.
    asked: bool,
    /// It waits for nobody.
    now: bool,
    /// From then on this machine gets no work without it.
    by: Option<DateTime<Utc>>,
    /// What is new, for the owner.
    what: String,
}

/// What we want here.
#[derive(Debug, Clone, PartialEq, Eq)]
struct Offer {
    version: Version,
    go: bool,
    asked: bool,
    now: bool,
    by: Option<DateTime<Utc>>,
    what: String,
}

/// What this program tells the service.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
struct Report {
    version: &'static str,
    os: &'static str,
    arch: &'static str,
    /// Whether this machine can do it itself.
    can: bool,
    state: State,
    #[serde(skip_serializing_if = "Option::is_none")]
    wanted: Option<Version>,
    /// So many are in the way.
    customers: usize,
    why: String,
    /// The owner has said at this machine that he wants it.
    #[serde(skip_serializing_if = "Option::is_none")]
    asked: Option<Version>,
}

/// For the menu at the top of the screen.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Update {
    /// The new version.
    pub version: String,
    /// How it is with it.
    pub words: String,
    /// The owner can say yes now.
    pub can: bool,
}

/// What this program says of itself: the job of root asks for the first four, and wants them of
/// every later version ([`iogrid_update::Program`]).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Itself {
    /// Its version.
    pub version: String,
    /// The service has answered it since it began.
    pub reached: bool,
    /// Since so many seconds it runs.
    pub up: u64,
    /// The last word of the service was that it cannot answer now.
    #[serde(default)]
    pub away: bool,
    /// The version that comes or could come.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub update: Option<Update>,
}

#[derive(Debug, Default)]
struct Now {
    offer: Option<Offer>,
    /// The version to which the owner has said yes at this machine.
    asked: Option<Version>,
    state: State,
    why: String,
    held_since: Option<Instant>,
    /// When this machine began to stay awake for a new version. The clock of an [`Instant`] stands while a Mac sleeps.
    awake_since: Option<SystemTime>,
    /// Root could read then that it should make the change.
    begun: Option<Instant>,
    reached: bool,
    away: bool,
    /// The log has it already that the service does not take the report.
    unheard: bool,
    /// Customers on the connection of this machine.
    traffic: usize,
    /// Nobody new comes until then: the installer is here.
    free_until: Option<Instant>,
}

/// See the module.
#[derive(Debug)]
pub struct Program {
    own: Version,
    began: Instant,
    /// `None`: root does not listen here, so the owner runs the command of the installer.
    files: Mutex<Option<Files>>,
    renewal: Arc<Renewal>,
    now: Mutex<Now>,
    pressed: Notify,
}

/// What root should hear, and what the owner reads.
struct Next {
    state: State,
    why: String,
    hold: Hold,
    wish: Option<Wish>,
}

impl Next {
    fn new(state: State, hold: Hold, wish: Option<Wish>) -> Self {
        Self {
            state,
            why: String::new(),
            hold,
            wish,
        }
    }
}

/// `asked`: the owner has said yes to it, here or on the website. `held`: so long this machine has taken nothing new.
/// `free`: nobody works here.
fn next(
    offer: Option<&Offer>,
    go: bool,
    asked: bool,
    said: Option<&(Said, Duration)>,
    held: Duration,
    free: bool,
) -> Next {
    let Some(offer) = offer else {
        return Next::new(State::Current, Hold::No, None);
    };
    let fetch = Wish::Fetch(offer.version);
    let after = |pause: Duration, since: &Duration| (*since >= pause).then_some(fetch);
    let times = said.map_or(0, |(said, _)| said.times);
    let longer = |pause: Duration| DAY.min(pause * 2_u32.pow(times.clamp(1, 9) - 1));
    let hold = if offer.now { Hold::All } else { Hold::New };
    let why = said.map_or("", |(said, _)| &said.why).to_string();
    match said.map(|(said, since)| (said.step, since)) {
        // Also when nobody has asked again: it says why there is no button.
        Some((Step::Failed, _)) => Next {
            why,
            ..Next::new(State::Failed, Hold::No, None)
        },
        _ if !go => Next::new(State::Offered, Hold::No, None),
        // Done, and an older one runs: somebody has gone back by hand.
        None | Some((Step::Done, _)) => Next::new(State::Fetching, Hold::No, Some(fetch)),
        Some((Step::Fetching, since)) => Next::new(State::Fetching, Hold::No, after(STUCK, since)),
        Some((Step::Later, since)) => Next {
            why,
            ..Next::new(State::Fetching, Hold::No, after(longer(AGAIN), since))
        },
        Some((Step::Refused, since)) => Next {
            why,
            ..Next::new(State::Failed, Hold::No, after(longer(REFUSED), since))
        },
        Some((Step::Ready, since)) => {
            // Builds end, and so do most programs.
            let hold = match hold {
                Hold::New if *since >= DAY => Hold::NothingStays,
                Hold::New if asked => Hold::PhonesMove,
                hold => hold,
            };
            if free && held >= SETTLED || offer.now && held >= GRACE {
                let install = Some(Wish::Install(offer.version));
                Next::new(State::Installing, hold, install)
            } else {
                Next::new(State::Waiting, hold, None)
            }
        }
        // It ends this program in a moment.
        Some((Step::Installing, since)) if *since < CHANGE => {
            Next::new(State::Installing, hold, None)
        }
        Some((Step::Installing, _)) => Next::new(State::Fetching, Hold::No, Some(fetch)),
    }
}

/// Whether so much time is over since then, sleep counted. Also when somebody has set the clock back.
fn over(since: SystemTime, time: Duration) -> bool {
    since.elapsed().map_or(true, |it| it >= time)
}

/// Keep a Mac awake so long. On its battery it only does not fall asleep by itself, and closing the lid still ends that;
/// on mains power nothing sends it to sleep. With a group of its own it outlives this program, whose place the new one
/// takes in the middle of it.
fn stay_awake(time: Duration) {
    #[cfg(target_os = "macos")]
    {
        let mut command = tokio::process::Command::new("/usr/bin/caffeinate");
        command.args(["-i", "-s", "-t", &time.as_secs().to_string()]);
        command.stdin(Stdio::null()).stdout(Stdio::null());
        match command.stderr(Stdio::null()).process_group(0).spawn() {
            Ok(_) => tracing::info!(?time, "this Mac stays awake for the new version"),
            Err(e) => tracing::warn!(error = %e, "this Mac may sleep before the new version"),
        }
    }
    #[cfg(not(target_os = "macos"))]
    let _ = time;
}

/// Whether root changes the program now, or may have begun: `begun` is how long ago it could read
/// that wish for the last time. It says `Installing` first of all.
fn is_root_at_it(word: Option<&(Said, Duration)>, begun: Option<Duration>) -> bool {
    word.is_some_and(|(said, since)| match said.step {
        Step::Installing => *since < CHANGE,
        Step::Ready => begun.is_some_and(|begun| begun < ASK),
        _ => false,
    })
}

impl Program {
    /// `renewal` keeps this machine free when a new version is here.
    pub fn new(renewal: Arc<Renewal>) -> Self {
        Self {
            own: Version::own(),
            began: Instant::now(),
            files: Mutex::default(),
            renewal,
            now: Mutex::default(),
            pressed: Notify::new(),
        }
    }

    /// Root listens to this program.
    pub fn use_files(&self, files: Option<Files>) {
        *self.files.lock() = files;
    }

    /// Ask and act until this future is dropped. `traffic` counts the customers on the connection
    /// of this machine, `tell` gets the line for the owner.
    pub async fn keep_current<T>(
        &self,
        http: &reqwest::Client,
        base: &str,
        provider_id: &str,
        traffic: impl Fn() -> T,
        tell: impl Fn(String),
    ) where
        T: std::future::Future<Output = usize>,
    {
        let base = base.trim_end_matches('/');
        let url = format!("{base}/api/v1/providers/{provider_id}/program");
        // By the clock on the wall: after a sleep it asks at once, and not when it was awake for a minute.
        let mut last: Option<(SystemTime, Report)> = None;
        // Root may be at work.
        self.go_on();
        loop {
            let traffic = traffic().await;
            self.now.lock().traffic = traffic;
            let report = self.report();
            let told = |(at, what): &(SystemTime, Report)| !over(*at, ASK) && *what == report;
            if !last.as_ref().is_some_and(told) {
                self.ask(http, &url, &report).await;
                last = Some((SystemTime::now(), report));
            }
            self.go_on();
            tell(self.words());
            tokio::select! {
                () = tokio::time::sleep(LOOK) => {}
                () = self.pressed.notified() => {}
            }
        }
    }

    /// Whether root listens here.
    fn can(&self) -> bool {
        self.files.lock().is_some()
    }

    fn report(&self) -> Report {
        let can = self.can();
        let now = self.now.lock();
        Report {
            version: env!("CARGO_PKG_VERSION"),
            os: std::env::consts::OS,
            arch: std::env::consts::ARCH,
            can,
            state: now.state,
            wanted: now.offer.as_ref().map(|it| it.version),
            customers: self.renewal.customers() + now.traffic,
            why: now.why.clone(),
            asked: now.asked,
        }
    }

    /// Without an answer this machine goes on with the last one.
    async fn ask(&self, http: &reqwest::Client, url: &str, report: &Report) {
        let question = http.post(url).json(report).timeout(ANSWER);
        let answer = question.send().await;
        // No answer at all may be the fault of this version.
        self.now.lock().away = answer.as_ref().is_ok_and(|it| {
            it.status().is_server_error() || it.status() == reqwest::StatusCode::TOO_MANY_REQUESTS
        });
        let answer = match answer {
            Ok(answer) => answer,
            Err(e) => return self.unheard(&format!("{:#}", anyhow::Error::from(e))),
        };
        let status = answer.status();
        let answer = if status.is_success() {
            match answer.json::<Answer>().await {
                Ok(answer) => answer,
                Err(e) => return tracing::warn!(error = %e, "which version should run here?"),
            }
        } else if status == reqwest::StatusCode::NOT_FOUND {
            // An older one does not know the question.
            Answer::default()
        } else {
            // Also when it does not know this machine: then this program has not proved that it
            // can work here.
            return self.unheard(&format!("it answers {status}"));
        };
        let version = answer.version.parse().ok();
        if version.is_none() && !answer.version.is_empty() {
            tracing::warn!(answer.version, "this is not a version");
        }
        let version: Option<Version> = version.filter(|it| *it > self.own);
        // It is shown in a terminal.
        let what = answer.what.chars().take(300);
        let what: String = what.map(|c| if c.is_control() { ' ' } else { c }).collect();
        let mut now = self.now.lock();
        (now.reached, now.unheard) = (true, false);
        if answer.now && !now.offer.as_ref().is_some_and(|it| it.now) {
            // The time for the phones begins with this word, however long it has waited.
            now.held_since = now.held_since.map(|_| Instant::now());
        }
        now.offer = version.map(|version| Offer {
            version,
            go: answer.go,
            asked: answer.asked,
            now: answer.now,
            by: answer.by,
            what: what.trim().to_string(),
        });
    }

    /// Once in the log, until the service has taken the report again.
    fn unheard(&self, why: &str) {
        if !std::mem::replace(&mut self.now.lock().unheard, true) {
            tracing::warn!(
                why,
                "our service does not take what this program says of itself; asking on"
            );
        }
    }

    /// One step further with the version that we want here.
    fn go_on(&self) {
        let files = self.files.lock().clone();
        let mut now = self.now.lock();
        let version = now.offer.as_ref().map(|it| it.version);
        let word = files.as_ref().and_then(Files::word);
        let said = word.as_ref().filter(|(it, _)| Some(it.version) == version);
        let asked = version == now.asked || now.offer.as_ref().is_some_and(|it| it.asked);
        let go = files.is_some() && (asked || now.offer.as_ref().is_some_and(|it| it.go));
        let held = now.held_since.map_or(Duration::ZERO, |it| it.elapsed());
        let free = self.renewal.at_rest() && now.traffic == 0;
        let mut next = next(now.offer.as_ref(), go, asked, said, held, free);
        let begun = now.begun.map(|it| it.elapsed());
        if next.hold == Hold::No && is_root_at_it(word.as_ref(), begun) {
            // Whatever we want by now. And this may be the new program: root can still take it
            // away, so nobody comes before it has proved itself.
            let new = word.as_ref().is_some_and(|(it, _)| it.version > self.own);
            let state = if new { State::Installing } else { next.state };
            next = Next::new(state, Hold::New, None);
        }
        if matches!(next.wish, Some(Wish::Install(_))) {
            now.begun = Some(Instant::now());
        }
        let comes = go
            && (next.wish.is_some()
                || said.is_some_and(|(it, _)| {
                    matches!(it.step, Step::Fetching | Step::Ready | Step::Installing)
                }));
        if comes && now.awake_since.is_none_or(|it| over(it, AWAKE_AGAIN)) {
            now.awake_since = Some(SystemTime::now());
            stay_awake(AWAKE);
        }
        if now.offer.as_ref().is_some_and(|it| it.now) {
            // The service takes all away in a few minutes, however far the new version is.
            next.hold = Hold::All;
        }
        if now.free_until.is_some_and(|it| Instant::now() < it) {
            next.hold = next.hold.max(Hold::PhonesMove);
        }
        self.renewal.hold(next.hold);
        now.held_since =
            (next.hold != Hold::No).then(|| now.held_since.unwrap_or_else(Instant::now));
        if let Some(Err(e)) = files.map(|files| files.put(next.wish)) {
            next.why = format!("it cannot write into its folder: {e}");
        }
        if next.state != now.state {
            tracing::info!(state = ?next.state, why = next.why, ?version, "a new version");
        }
        (now.state, now.why) = (next.state, next.why);
    }

    /// Take nothing new for some minutes, and say whether somebody still works here. Those who only use the connection of this
    /// machine do not count: they come again by themselves.
    pub fn make_free(&self) -> Free {
        self.now.lock().free_until = Some(Instant::now() + FREE);
        self.go_on();
        let held = self.now.lock().held_since;
        // Without its answer the service may just have given us somebody, but not for long.
        let settled = held.is_some_and(|it| it.elapsed() >= SETTLED);
        let here = self.renewal.here();
        Free {
            free: here.is_empty() && (self.renewal.at_rest() || settled),
            here,
        }
    }

    /// The owner says yes at this machine. Returns what he reads.
    pub fn press(&self) -> String {
        let can = self.can();
        let mut now = self.now.lock();
        let Some(offer) = &now.offer else {
            return format!(
                "iogridd {} is the newest version for this machine.",
                self.own
            );
        };
        let version = offer.version;
        if can && now.state != State::Failed {
            now.asked = Some(version);
            drop(now);
            self.pressed.notify_one();
            return format!(
                "Version {version} comes now, and takes over when nobody uses this machine. A \
                 build goes to its end first, and a phone closes for it. 'iogridd status' says \
                 how far it is."
            );
        }
        drop(now);
        self.words()
    }

    /// The line for the owner, or nothing.
    pub fn words(&self) -> String {
        let can = self.can();
        let now = self.now.lock();
        let Some(offer) = &now.offer else {
            return String::new();
        };
        let version = offer.version;
        let customers = self.renewal.customers() + now.traffic;
        // The words of the installer end with a full stop, and those of the job do not.
        let why = now.why.trim_end_matches('.');
        let mut words = match now.state {
            State::Current => return String::new(),
            State::Offered => {
                let mut words = format!("Version {version} is there.");
                if !offer.what.is_empty() {
                    words += &format!(" {}", offer.what);
                }
                words
                    + &if can {
                        " To get it: iogridd update".into()
                    } else {
                        format!(" {}", by_hand())
                    }
            }
            State::Fetching if now.why.is_empty() => format!("Version {version} is on its way."),
            State::Fetching => {
                format!("Version {version} is not here yet: {why}. It tries again.")
            }
            State::Waiting if customers > 0 && !offer.now => format!(
                "Version {version} is here. It takes over when nobody uses this machine; now \
                 {customers} do."
            ),
            State::Waiting | State::Installing => format!("Version {version} takes over now."),
            State::Failed => format!(
                "Version {version} does not run here: {why}. {} goes on.",
                self.own
            ),
        };
        if let Some(by) = offer.by.filter(|_| now.state != State::Installing) {
            if !offer.what.is_empty() && now.state != State::Offered {
                words += &format!(" {}", offer.what);
            }
            let by = by.with_timezone(&Local).format("%-d %B, %H:%M");
            words += &format!(" Without it this machine gets no work from {by} on.");
        }
        words
    }

    /// What it wants of root now.
    pub fn wish(&self) -> Option<Wish> {
        let files = self.files.lock().clone()?;
        std::fs::read_to_string(files.wish).ok()?.parse().ok()
    }

    /// What it says of itself to whoever may ask.
    pub fn itself(&self) -> Itself {
        let words = self.words();
        let can = self.can();
        let now = self.now.lock();
        Itself {
            version: env!("CARGO_PKG_VERSION").into(),
            reached: now.reached,
            up: self.began.elapsed().as_secs(),
            away: now.away,
            update: now.offer.as_ref().map(|offer| Update {
                version: offer.version.to_string(),
                words,
                can: can && now.state == State::Offered,
            }),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::renewal::Work;
    use axum::routing::post;

    fn version(text: &str) -> Version {
        text.parse().unwrap()
    }

    fn offer(go: bool, now: bool) -> Offer {
        Offer {
            version: version("9.0.1"),
            go,
            asked: false,
            now,
            by: None,
            what: String::new(),
        }
    }

    #[test]
    fn each_step_of_root_has_a_next_one() {
        let (no, new, day, all) = (Hold::No, Hold::New, Hold::NothingStays, Hold::All);
        let fetch = Some(Wish::Fetch(version("9.0.1")));
        let install = Some(Wish::Install(version("9.0.1")));
        let sec = Duration::from_secs;
        #[rustfmt::skip]
        let table = [
            // Only offered: root hears nothing.
            (false, false, None, 0, 0, true, State::Offered, no, None),
            (false, false, Some(Step::Ready), 9, 0, true, State::Offered, no, None),
            (true, false, None, 0, 0, true, State::Fetching, no, fetch),
            (true, false, Some(Step::Fetching), 600, 0, true, State::Fetching, no, None),
            (true, false, Some(Step::Fetching), 20_000, 0, true, State::Fetching, no, fetch),
            (true, false, Some(Step::Later), 500, 0, true, State::Fetching, no, None),
            (true, false, Some(Step::Later), 700, 0, true, State::Fetching, no, fetch),
            (true, false, Some(Step::Refused), 700, 0, true, State::Failed, no, None),
            (true, false, Some(Step::Refused), 3700, 0, true, State::Failed, no, fetch),
            (true, true, Some(Step::Failed), 99_999, 0, true, State::Failed, no, None),
            (true, false, Some(Step::Done), 9, 0, true, State::Fetching, no, fetch),
            // It is here. Nobody is cut who ends some time.
            (true, false, Some(Step::Ready), 9, 0, true, State::Waiting, new, None),
            (true, false, Some(Step::Ready), 9, 40, true, State::Installing, new, install),
            (true, false, Some(Step::Ready), 86_399, 999_999, false, State::Waiting, new, None),
            (true, false, Some(Step::Ready), 86_400, 86_400, false, State::Waiting, day, None),
            (true, false, Some(Step::Ready), 86_500, 86_500, true, State::Installing, day, install),
            (true, true, Some(Step::Ready), 86_400, 100, false, State::Waiting, all, None),
            // Its phones have their 80 seconds, and then three minutes to be saved.
            (true, true, Some(Step::Ready), 9, 250, false, State::Waiting, all, None),
            (true, true, Some(Step::Ready), 9, 260, false, State::Installing, all, install),
            (true, false, Some(Step::Installing), 9, 40, true, State::Installing, new, None),
            // Its last word was lost.
            (true, false, Some(Step::Installing), 3700, 40, true, State::Fetching, no, fetch),
        ];
        for (go, at_once, step, since, held, free, state, hold, wish) in table {
            let said = step.map(|step| {
                let said = Said {
                    version: version("9.0.1"),
                    step,
                    why: "because".into(),
                    times: 1,
                };
                (said, sec(since))
            });
            let offer = offer(go, at_once);
            let after = |asked| next(Some(&offer), go, asked, said.as_ref(), sec(held), free);
            let what = format!("{go} {at_once} {step:?} {since} {held} {free}");
            // Its owner waits for it: only what he waits for is another.
            let waits = go && step == Some(Step::Ready) && hold == new;
            let phones = if waits { Hold::PhonesMove } else { hold };
            let to_him = after(true);
            assert_eq!(
                (to_him.state, to_him.hold, to_him.wish),
                (state, phones, wish),
                "{what}"
            );
            let next = after(false);
            assert_eq!(
                (next.state, next.hold, next.wish),
                (state, hold, wish),
                "{what}"
            );
            let says_why = matches!(step, Some(Step::Later | Step::Refused | Step::Failed));
            assert_eq!(!next.why.is_empty(), says_why, "{what}");
        }
        // Each time it waits longer, but never more than a day.
        for (step, times, hours, again) in [
            (Step::Refused, 3, 3, false),
            (Step::Refused, 3, 4, true),
            (Step::Refused, 99, 23, false),
            (Step::Refused, 99, 24, true),
            (Step::Later, 4, 1, false),
            (Step::Later, 4, 2, true),
        ] {
            let said = Said {
                version: version("9.0.1"),
                step,
                why: String::new(),
                times,
            };
            let said = (said, sec(hours * 3600));
            let offer = offer(true, false);
            let next = next(Some(&offer), true, false, Some(&said), sec(0), true);
            assert_eq!(next.wish == fetch, again, "{step:?} {times} {hours}");
        }
        let nothing = next(None, true, false, None, sec(0), true);
        assert_eq!(
            (nothing.state, nothing.hold, nothing.wish),
            (State::Current, no, None)
        );
    }

    /// The service: the last question, and the next answer with its status.
    #[derive(Default)]
    struct Service {
        asked: Mutex<Vec<serde_json::Value>>,
        answer: Mutex<(u16, serde_json::Value)>,
    }

    struct Machine {
        dir: tempfile::TempDir,
        service: Arc<Service>,
        url: String,
        program: Program,
    }

    impl Machine {
        async fn new(can: bool) -> Self {
            let service = Arc::new(Service::default());
            let at = Arc::clone(&service);
            let app = axum::Router::new().route(
                "/program",
                post(move |body: axum::Json<serde_json::Value>| async move {
                    at.asked.lock().push(body.0);
                    let (status, answer) = at.answer.lock().clone();
                    let status = axum::http::StatusCode::from_u16(status).unwrap();
                    (status, axum::Json(answer))
                }),
            );
            let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
            let url = format!("http://{}/program", listener.local_addr().unwrap());
            tokio::spawn(async move { axum::serve(listener, app).await });
            let dir = tempfile::tempdir().unwrap();
            let program = Program::new(Arc::new(Renewal::new(Arc::default())));
            program.use_files(can.then(|| Files {
                wish: dir.path().join(WISH),
                said: dir.path().join("update.json"),
            }));
            Self {
                dir,
                service,
                url,
                program,
            }
        }

        async fn hears(&self, status: u16, answer: serde_json::Value) {
            *self.service.answer.lock() = (status, answer);
            let http = reqwest::Client::new();
            self.program
                .ask(&http, &self.url, &self.program.report())
                .await;
            self.program.go_on();
        }

        fn root_says(&self, step: Step, why: &str) {
            self.root_says_of("9.0.1", step, why);
        }

        fn root_says_of(&self, version: &str, step: Step, why: &str) {
            let said = serde_json::json!({"version": version, "step": step, "why": why});
            std::fs::write(self.dir.path().join("update.json"), said.to_string()).unwrap();
            self.program.go_on();
        }

        fn is_closed(&self) -> bool {
            self.program.renewal.why_none().is_some()
        }

        /// Nobody is here, and root has been asked for the change.
        async fn installs(&self) {
            let answer = serde_json::json!({"version": "9.0.1", "go": true});
            self.hears(200, answer).await;
            self.root_says(Step::Ready, "");
            self.program.renewal.set_work(Work::Builds, 0, true);
            self.program.now.lock().held_since = Instant::now().checked_sub(SETTLED);
            self.program.go_on();
            assert_eq!(self.wish(), "install 9.0.1\n");
            assert_eq!(self.program.wish(), "install 9.0.1\n".parse().ok());
        }

        fn wish(&self) -> String {
            std::fs::read_to_string(self.dir.path().join(WISH)).unwrap_or_default()
        }

        fn told(&self) -> serde_json::Value {
            self.service.asked.lock().last().unwrap().clone()
        }
    }

    #[tokio::test]
    async fn an_offer_waits_for_the_owner() {
        let mac = Machine::new(true).await;
        let offer = serde_json::json!({
            "version": "9.0.1", "way": "offer", "what": "Phones start faster.", "news": 1
        });
        mac.hears(200, offer.clone()).await;
        assert_eq!(mac.told()["state"], "current");
        assert_eq!(mac.told()["version"], env!("CARGO_PKG_VERSION"));
        assert_eq!(mac.wish(), "");
        let words = "Version 9.0.1 is there. Phones start faster. To get it: iogridd update";
        assert_eq!(mac.program.words(), words);
        let update = mac.program.itself().update.unwrap();
        assert!(update.can && update.words == words && update.version == "9.0.1");

        let said = mac.program.press();
        assert!(said.starts_with("Version 9.0.1 comes now"), "{said}");
        mac.program.go_on();
        assert_eq!(mac.wish(), "fetch 9.0.1\n");
        // The system has forgotten it: then root hears it again, but not all the time.
        let wish = mac.dir.path().join(WISH);
        for (old, again) in [(ASK / 2, false), (ASK, true)] {
            let file = std::fs::File::options().write(true).open(&wish).unwrap();
            file.set_modified(SystemTime::now() - old).unwrap();
            mac.program.go_on();
            assert_eq!(age(&wish).unwrap() < ASK / 4, again);
            assert_eq!(mac.wish(), "fetch 9.0.1\n");
        }
        mac.hears(200, offer.clone()).await;
        assert_eq!(mac.told()["asked"], "9.0.1");
        assert_eq!(mac.told()["state"], "fetching");
        assert_eq!(mac.told()["wanted"], "9.0.1");

        // Until root has it, a phone that is here stays: a download may take hours.
        assert!(!mac.is_closed() && !mac.program.renewal.moves());
        // Root has it. A customer is here: a build goes to its end, and a phone on another Mac.
        mac.program.renewal.set_work(Work::Builds, 1, false);
        mac.root_says(Step::Ready, "");
        assert!(mac.is_closed() && mac.program.renewal.moves());
        assert!(!mac.program.renewal.moves_what_stays());
        assert!(
            mac.program.words().ends_with("now 1 do."),
            "{}",
            mac.program.words()
        );
        mac.hears(200, offer.clone()).await;
        assert_eq!(
            (&mac.told()["state"], &mac.told()["customers"]),
            (&"waiting".into(), &1.into())
        );
        // He has ended.
        mac.program.renewal.set_work(Work::Builds, 0, true);
        let long_ago = Instant::now().checked_sub(SETTLED);
        mac.program.now.lock().held_since = long_ago;
        mac.program.go_on();
        assert_eq!(mac.wish(), "install 9.0.1\n");

        // It does not run here. The machine works again with this version.
        mac.root_says(Step::Failed, "it does not start");
        assert!(mac.program.renewal.why_none().is_none());
        assert_eq!(mac.wish(), "");
        let words = mac.program.press();
        assert!(
            words.starts_with("Version 9.0.1 does not run here: it does not start."),
            "{words}"
        );
        mac.hears(200, offer).await;
        assert_eq!(mac.told()["why"], "it does not start");
        mac.root_says(Step::Failed, "The new program does not come up.");
        let words = mac.program.words();
        assert!(words.contains("does not come up. "), "{words}");
    }

    /// Its lid is closed, so it sleeps again after some seconds.
    #[tokio::test]
    async fn a_mac_stays_awake_for_a_version_that_comes() {
        let mac = Machine::new(true).await;
        let since = |mac: &Machine| mac.program.now.lock().awake_since;
        mac.hears(200, serde_json::json!({"version": "9.0.1", "way": "offer"}))
            .await;
        assert_eq!(since(&mac), None, "nobody has said yes to it");
        mac.hears(200, serde_json::json!({"version": "9.0.1", "go": true}))
            .await;
        let first = since(&mac).unwrap();
        mac.root_says(Step::Fetching, "");
        mac.root_says(Step::Ready, "");
        assert_eq!(since(&mac), Some(first), "one try, not one for each step");

        // The download has broken off. It does not stay awake for the pause, only for the next try.
        let before = SystemTime::now() - AWAKE_AGAIN;
        mac.program.now.lock().awake_since = Some(before);
        mac.root_says(Step::Later, "the line was cut");
        assert_eq!(since(&mac), Some(before));
        mac.root_says(Step::Fetching, "");
        assert!(since(&mac).unwrap() > before);

        let hour = Duration::from_secs(3600);
        assert!(over(SystemTime::now() - ASK, ASK) && !over(SystemTime::now(), ASK));
        assert!(
            over(SystemTime::now() + hour, ASK),
            "the clock was set back"
        );
    }

    #[tokio::test]
    async fn we_can_change_our_mind() {
        let mac = Machine::new(true).await;
        let answer = serde_json::json!({"version": "9.0.1", "go": true});
        mac.hears(200, answer.clone()).await;
        assert_eq!(mac.wish(), "fetch 9.0.1\n");
        mac.root_says(Step::Ready, "");
        assert!(mac.program.renewal.why_none().is_some());
        // Without an answer it goes on with the last one.
        mac.hears(503, serde_json::Value::Null).await;
        assert!(mac.program.renewal.why_none().is_some());
        for (status, answer) in [
            (200, serde_json::json!({})),
            (404, serde_json::json!({"error": "?"})),
            // Never back, never the same, and no nonsense.
            (
                200,
                serde_json::json!({"version": "0.0.1", "go": true, "now": true}),
            ),
            (
                200,
                serde_json::json!({"version": env!("CARGO_PKG_VERSION"), "go": true}),
            ),
            (200, serde_json::json!({"version": "../9", "go": true})),
        ] {
            mac.hears(status, answer).await;
            assert!(mac.program.renewal.why_none().is_none());
            assert_eq!((mac.wish(), mac.program.words()), Default::default());
        }
        assert!(mac
            .program
            .press()
            .ends_with("is the newest version for this machine."));
        assert!(mac.program.itself().reached);
    }

    /// The same button on the website. What comes by itself lets a phone stay for a day.
    #[tokio::test]
    async fn a_phone_moves_when_the_owner_waits_and_else_after_a_day() {
        for asked in [true, false] {
            let mac = Machine::new(true).await;
            mac.program.renewal.set_work(Work::Builds, 1, false);
            let answer = serde_json::json!({"version": "9.0.1", "go": true, "asked": asked});
            mac.hears(200, answer).await;
            assert!(!mac.program.renewal.moves());
            mac.root_says(Step::Ready, "");
            assert!(mac.is_closed());
            assert_eq!(mac.program.renewal.moves(), asked);
            let said = mac.dir.path().join("update.json");
            let said = std::fs::File::options().write(true).open(said).unwrap();
            said.set_modified(SystemTime::now() - DAY).unwrap();
            mac.program.go_on();
            assert!(mac.program.renewal.moves());
            assert_eq!(mac.wish(), "", "nobody is cut");
        }
    }

    #[tokio::test]
    async fn what_must_come_says_until_when_and_now_moves_the_phones() {
        let mac = Machine::new(true).await;
        let by = "2030-01-02T03:04:05Z";
        let answer = serde_json::json!({"version": "9.0.1", "go": true, "by": by});
        mac.hears(200, answer).await;
        assert!(mac
            .program
            .words()
            .contains(" Without it this machine gets no work from "));
        mac.program.renewal.set_work(Work::Builds, 2, false);
        mac.root_says(Step::Ready, "");
        let answer = serde_json::json!({
            "version": "9.0.1", "go": true, "by": by, "now": true, "what": "A fault is repaired."
        });
        mac.hears(200, answer).await;
        assert!(mac.program.renewal.moves());
        assert_eq!(mac.wish(), "");
        let words = mac.program.words();
        assert!(
            words.starts_with("Version 9.0.1 takes over now. A fault"),
            "{words}"
        );
        mac.program.now.lock().held_since = Instant::now().checked_sub(GRACE);
        mac.program.go_on();
        assert_eq!(mac.wish(), "install 9.0.1\n");
    }

    /// It has waited for a day for a phone, and now we say that it must come now.
    #[tokio::test]
    async fn the_time_for_the_phones_begins_with_our_now() {
        let mac = Machine::new(true).await;
        let answer = serde_json::json!({"version": "9.0.1", "go": true});
        mac.hears(200, answer).await;
        mac.program.renewal.set_work(Work::Builds, 1, false);
        mac.root_says(Step::Ready, "");
        mac.program.now.lock().held_since = Instant::now().checked_sub(GRACE * 2);
        mac.program.go_on();
        assert_eq!(mac.wish(), "");
        let answer = serde_json::json!({"version": "9.0.1", "go": true, "now": true});
        for _ in 0..2 {
            mac.hears(200, answer.clone()).await;
            assert!(mac.program.renewal.moves());
            assert_eq!(mac.wish(), "");
        }
        let still_saves = GRACE - Duration::from_secs(10);
        mac.program.now.lock().held_since = Instant::now().checked_sub(still_saves);
        mac.hears(200, answer.clone()).await;
        assert_eq!(mac.wish(), "");
        mac.program.now.lock().held_since = Instant::now().checked_sub(GRACE);
        mac.hears(200, answer).await;
        assert_eq!(mac.wish(), "install 9.0.1\n");
    }

    /// The service takes all away ten minutes after our "now", however far the new version is.
    #[tokio::test]
    async fn phones_go_at_our_now_whatever_the_new_version_does() {
        for step in [
            None,
            Some(Step::Fetching),
            Some(Step::Later),
            Some(Step::Refused),
            Some(Step::Failed),
            Some(Step::Ready),
        ] {
            for root_is_there in [true, false] {
                let mac = Machine::new(root_is_there).await;
                mac.program.renewal.set_work(Work::Builds, 1, false);
                if let Some(step) = step {
                    mac.root_says(step, "because");
                }
                let answer = serde_json::json!({"version": "9.0.1", "go": true, "now": true});
                mac.hears(200, answer).await;
                assert!(mac.program.renewal.moves(), "{step:?} {root_is_there}");
                assert!(mac.is_closed(), "{step:?} {root_is_there}");
                mac.hears(200, serde_json::json!({})).await;
                assert!(!mac.program.renewal.moves() && !mac.is_closed());
            }
        }
    }

    /// Our edge says 504 for a service that hangs, and the program has to hear that.
    #[test]
    fn it_waits_longer_for_an_answer_than_our_edge() {
        let edge = concat!(
            env!("CARGO_MANIFEST_DIR"),
            "/../../../infra/k8s/traefik/serverstransport-plain-calls.yaml"
        );
        let edge = std::fs::read_to_string(edge).unwrap();
        let limit = edge.lines().find_map(|l| {
            l.trim()
                .strip_prefix("responseHeaderTimeout: \"")?
                .strip_suffix("s\"")
        });
        let limit = Duration::from_secs(limit.unwrap().parse().unwrap());
        assert!(ANSWER >= limit + Duration::from_secs(5), "{limit:?}");
    }

    /// Whatever we say meanwhile, nobody may come on a Mac that root is changing.
    #[tokio::test]
    async fn nobody_comes_while_root_is_at_work() {
        for (status, answer) in [
            (200, serde_json::json!({})),
            (404, serde_json::json!({"error": "?"})),
            (429, serde_json::json!({"error": "?"})),
        ] {
            // It has just been asked.
            let mac = Machine::new(true).await;
            mac.installs().await;
            mac.hears(status, answer.clone()).await;
            assert!(mac.is_closed(), "{status}");
            // It is at work.
            mac.root_says(Step::Installing, "");
            mac.hears(status, answer.clone()).await;
            assert!(mac.is_closed(), "{status}");
            // It has ended.
            for step in [Step::Later, Step::Refused, Step::Failed, Step::Done] {
                mac.root_says(step, "because");
                mac.program.renewal.set_work(Work::Builds, 1, false);
                assert!(!mac.is_closed(), "{status} {step:?}");
            }
        }
    }

    /// Somebody runs the command of the installer on a machine in use.
    #[tokio::test]
    async fn the_installer_waits_for_customers_and_nobody_new_comes() {
        let mac = Machine::new(true).await;
        // Nothing works for others here.
        assert_eq!(
            mac.program.make_free(),
            Free {
                free: true,
                here: String::new()
            }
        );

        let renewal = &mac.program.renewal;
        renewal.set_here(Work::Builds, vec![("a phone", SystemTime::now())]);
        renewal.set_work(Work::Builds, 1, false);
        let busy = mac.program.make_free();
        assert!(
            !busy.free && busy.here.starts_with("a phone since "),
            "{busy:?}"
        );
        assert!(
            mac.is_closed() && renewal.moves() && !renewal.moves_what_stays(),
            "nobody new, and the phone goes on on another Mac"
        );
        // However often this program looks what else there is to do.
        mac.hears(200, serde_json::json!({})).await;
        assert!(mac.is_closed());

        // He has ended. The service may have sent the next one just before it heard that nobody can come.
        renewal.set_here(Work::Builds, Vec::new());
        renewal.set_work(Work::Builds, 0, false);
        assert_eq!(
            mac.program.make_free(),
            Free {
                free: false,
                here: String::new()
            }
        );
        renewal.set_work(Work::Builds, 0, true);
        assert!(mac.program.make_free().free);
        // Nor does it wait for a service that does not answer.
        renewal.set_work(Work::Builds, 0, false);
        mac.program.now.lock().held_since = Instant::now().checked_sub(SETTLED);
        assert!(mac.program.make_free().free);

        // Somebody has ended the installer.
        mac.program.now.lock().free_until = Instant::now().checked_sub(Duration::from_secs(1));
        mac.program.go_on();
        assert!(!mac.is_closed());
    }

    /// Root lets the time stand still then. What we refuse says nothing of that kind.
    #[tokio::test]
    async fn our_service_may_be_away() {
        let mac = Machine::new(true).await;
        for (status, away) in [
            (500, true),
            (401, false),
            (503, true),
            (200, false),
            (504, true),
            (429, true),
            (404, false),
        ] {
            mac.hears(status, serde_json::json!({})).await;
            let said = serde_json::to_value(mac.program.itself()).unwrap();
            assert_eq!(said["away"], away, "{status}");
        }
        mac.hears(503, serde_json::json!({})).await;
        let http = reqwest::Client::new();
        let report = mac.program.report();
        mac.program.ask(&http, "http://127.0.0.1:1", &report).await;
        let said = serde_json::to_value(mac.program.itself()).unwrap();
        assert_eq!(said["away"], false, "nobody has answered");
    }

    /// Our service takes its time, and root is at work.
    #[tokio::test]
    async fn nobody_comes_before_the_first_answer() {
        let mac = Machine::new(true).await;
        mac.root_says_of(env!("CARGO_PKG_VERSION"), Step::Installing, "");
        mac.program.renewal.hold(Hold::No);
        let silent = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", silent.local_addr().unwrap());
        let http = reqwest::Client::new();
        let runs = mac
            .program
            .keep_current(&http, &base, "me", || async { 0 }, |_| ());
        let second = tokio::time::timeout(Duration::from_secs(1), runs);
        assert!(second.await.is_err());
        assert!(mac.is_closed());
    }

    /// The new program takes nobody before it has proved itself: root may still take it away.
    #[tokio::test]
    async fn the_new_program_waits_for_its_proof() {
        let mac = Machine::new(true).await;
        mac.root_says_of(env!("CARGO_PKG_VERSION"), Step::Installing, "");
        assert!(mac.is_closed());
        assert_eq!(mac.program.words(), "");
        mac.root_says_of(env!("CARGO_PKG_VERSION"), Step::Done, "");
        assert!(!mac.is_closed());
    }

    #[tokio::test]
    async fn only_a_yes_of_our_service_proves_that_it_is_reached() {
        for (status, reached) in [
            (400, false),
            (401, false),
            (403, false),
            (429, false),
            (503, false),
            // An older service does not know the question.
            (404, true),
            (200, true),
        ] {
            let mac = Machine::new(true).await;
            mac.hears(status, serde_json::json!({})).await;
            assert_eq!(mac.program.itself().reached, reached, "{status}");
            assert_eq!(mac.program.now.lock().unheard, !reached, "{status}");
            mac.hears(200, serde_json::json!({})).await;
            assert!(
                !mac.program.now.lock().unheard,
                "the next time it says it again"
            );
        }
        // And what it does not say changes nothing.
        let mac = Machine::new(true).await;
        mac.hears(200, serde_json::json!({"version": "9.0.1"}))
            .await;
        mac.hears(429, serde_json::json!({})).await;
        assert_eq!(mac.told()["wanted"], "9.0.1");
    }

    #[tokio::test]
    async fn the_words_of_our_service_move_nothing_in_a_terminal() {
        let mac = Machine::new(true).await;
        let what = "Phones \u{1b}[2Jstart\nfaster.";
        mac.hears(200, serde_json::json!({"version": "9.0.1", "what": what}))
            .await;
        assert!(
            !mac.program.words().contains(['\u{1b}', '\n']),
            "{:?}",
            mac.program.words()
        );
    }

    #[tokio::test]
    async fn a_machine_without_the_job_of_root_says_the_command() {
        let machine = Machine::new(false).await;
        let answer = serde_json::json!({"version": "9.0.1", "go": true});
        machine.hears(200, answer).await;
        let words = machine.program.press();
        assert!(
            words.contains("run the command of the installation again"),
            "{words}"
        );
        assert!(!machine.program.itself().update.unwrap().can);
        assert!(machine.program.renewal.why_none().is_none());
    }
}
