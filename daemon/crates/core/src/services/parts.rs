//! What this Mac does for others, for the window of the application of the VPN: the parts of
//! docs/contracts/earn-computer-v1.md, each with how it is, what it means and whether this Mac can have it.
//!
//! The same switches as on the page of [`super`] and on the page `connect`, stored in the same place by the same
//! functions, so that none of them says something else. What a person has to read before a yes goes with the answer
//! ([`Part::means`]), and a yes counts only from a program that has shown it ([`crate::control::Ask::Switch`]).

use std::time::{Duration, Instant};

use iogrid_ui_bridge::services::What;
use iogrid_ui_bridge::DaemonStateView;
use iogrid_workload_ios::{why_no_programs, Looks, RunnerChoice};

use super::{why_no_models, Services};
use crate::modules::{Modules, Part, State, PROGRAMS, STARTS};
use crate::sharing::{self, Wish};
use crate::{kept, run_ai, run_programs, status, DaemonConfig};

/// So long a look at this Mac counts: it starts a program for it, and the window asks every few seconds.
const LOOK_COUNTS: Duration = Duration::from_secs(60);

/// What people who do not know each other do on this Mac: the yes to builds and phones. The website and the question
/// of the installer have the same sentences (`OWNER_YES` and the rest in web/src/content/owner-yes.ts), and
/// web/src/test/mac-needs.test.ts holds them against each other.
const OTHERS_RUN_HERE: &str =
    "Programs of people whom you do not know run on this Mac. Each one runs in a closed virtual machine that is deleted \
     afterwards. It uses your internet line, but it reaches neither this Mac nor the other devices in your home.";
const TAKES_WHILE_IT_RUNS: &str =
    "While a build or a phone runs, it takes 8 GB of memory and most of the processors.";
const A_PHONE_TAKES: &str =
    "While a phone runs, it takes 4 GB of memory and up to 4 processors. One runs at a time, and no new one begins while \
     macOS is short of memory.";
const PREPARES: &str =
    "First the Mac prepares itself, for an hour or more. It gets orders only while it is awake.";
const STAYS_AWAKE: &str =
    "While it is plugged in it stays awake by itself, and its screen goes dark as before.";
const CHECKED_FIRST: &str = "Private apps and phones come only after ioGrid has checked this Mac.";
const PHONES_CHECKED_FIRST: &str = "Phones come only after ioGrid has checked this Mac.";
const UPDATES: &str =
    "ioGrid keeps itself up to date on this Mac. An update never switches anything on.";
const TOOLS: &str =
    "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the builds away from your home network, gets \
     administrator rights.";
const TOOLS_FOR_PHONES: &str =
    "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the phones away from your home network, gets \
     administrator rights.";
const IPHONE_WITH_XCODE: &str =
    "It takes 50 GB of the disk for good, 90 GB have to be free now, and about 36 GB are downloaded once.";
const IPHONE_WITHOUT_XCODE: &str =
    "It takes up to 85 GB of the disk for good, 125 GB have to be free now, and up to 69 GB are downloaded once.";
const ANDROID_TAKES: &str =
    "It takes 5 GB of the disk for good, and 45 GB have to be free now. Apple's Rosetta is installed with it, under \
     Apple's licence.";
const GIVES: &str = "You get 85 % of what a customer pays for it, in GRID.";
const NO_VALUE_TODAY: &str = "GRID is on a test network and has no value today.";

/// A part of the contract.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Kind {
    Internet,
    Programs,
    Models,
    Iphone,
    Android,
}

impl Kind {
    const ALL: [Self; 5] = [
        Self::Internet,
        Self::Programs,
        Self::Models,
        Self::Iphone,
        Self::Android,
    ];

    pub(crate) fn id(self) -> &'static str {
        match self {
            Self::Internet => "internet",
            Self::Programs => PROGRAMS,
            Self::Models => "models",
            Self::Iphone => "iphone",
            Self::Android => "android",
        }
    }

    pub(crate) fn of(id: &str) -> Option<Self> {
        Self::ALL.into_iter().find(|kind| kind.id() == id)
    }

    /// Whether the owner has said yes to it.
    const fn download(self) -> Option<kept::What> {
        match self {
            Self::Internet | Self::Programs => None,
            Self::Models => Some(kept::What::Models),
            Self::Iphone => Some(kept::What::Iphone),
            Self::Android => Some(kept::What::Android),
        }
    }

    fn is_on(self, config: &DaemonConfig) -> bool {
        match self {
            Self::Internet => sharing::chosen(&config.state_dir),
            Self::Programs => config.programs && config.programs_of_others,
            Self::Models => config.programs,
            Self::Iphone => config.ios_runner != RunnerChoice::Off,
            Self::Android => config.android_builds,
        }
    }
}

/// With what this start of the program has begun. A yes of later counts from the next start on.
#[derive(Debug)]
pub(super) struct Begun {
    parts: Vec<Kind>,
    since: Instant,
}

impl Begun {
    pub(super) fn with(config: &DaemonConfig) -> Self {
        let mut parts = Vec::from(Kind::ALL);
        // Sharing looks at the yes all the time, and begins within a second.
        parts.retain(|kind| *kind == Kind::Internet || kind.is_on(config));
        if !status::is_paired(config) {
            parts.clear();
        }
        Self {
            parts,
            since: Instant::now(),
        }
    }
}

impl Services {
    /// How it is now. `mine`: whoever asks may change something.
    pub(crate) async fn modules(&self, mine: bool) -> Result<Modules, String> {
        let config = DaemonConfig::read(&self.state_dir).map_err(|e| format!("{e:#}"))?;
        let connected = status::is_paired(&config);
        let looks = self.looks_lately(&config).await;
        let view = self.view.lock().clone();
        let paused = crate::why_paused(&self.scheduler);
        let later = self.renewal.why_none();
        let young = self.begun.since.elapsed() < STARTS;
        let part = |kind: Kind| {
            let cannot = self.why_not(kind, &config, &looks);
            let seen = Seen {
                yes: kind.is_on(&config),
                connected,
                begun: self.begun.parts.contains(&kind),
                paused: paused.as_deref(),
                later: later.as_deref(),
                young,
            };
            let (state, words) = seen.state(how(kind, &view));
            Part {
                id: kind.id().into(),
                state,
                words,
                cards: Vec::new(),
                means: means(kind, &config, &looks),
                cannot: cannot.unwrap_or_default(),
                here: kind.download().map(|what| what.is_whole(&self.state_dir)),
            }
        };
        let parts = Kind::ALL.map(part).into();
        Ok(Modules {
            version: env!("CARGO_PKG_VERSION").into(),
            mine,
            connected,
            account: if mine { config.account } else { String::new() },
            parts,
        })
    }

    /// Whoever switches it on has read what it means. Off is always possible, and counts at once.
    pub(crate) async fn switch(&self, kind: Kind, on: bool) -> Result<(), String> {
        let config = DaemonConfig::read(&self.state_dir).map_err(|e| format!("{e:#}"))?;
        let looks = self.looks(&config).await;
        if let Some(why) = self.why_not(kind, &config, &looks).filter(|_| on) {
            return Err(why);
        }
        // `installed` is for help with signing in alone, which is no part.
        let with_models = |what| self.does(what, &looks, false);
        match kind {
            Kind::Models => with_models(What::Models { on }).await.map(drop),
            Kind::Programs => with_models(What::Programs { on }).await.map(drop),
            Kind::Iphone => self.connector.switch_builds(Some(on), None).await,
            Kind::Android => self.connector.switch_builds(None, Some(on)).await,
            Kind::Internet => {
                let wish = Wish {
                    share: Some(on),
                    ..Wish::default()
                };
                self.connector.share(wish).await
            }
        }
    }

    /// Why this Mac cannot have it, or what has to be done first.
    fn why_not(&self, kind: Kind, config: &DaemonConfig, looks: &Looks) -> Option<String> {
        match kind {
            // With another account it is the computer of somebody else, and his yes does not stay (`crate::pair`).
            Kind::Internet if !status::is_paired(config) => {
                Some("Connect this Mac with your account first.".into())
            }
            Kind::Internet => None,
            Kind::Models => why_no_models(looks),
            Kind::Programs => {
                let needs =
                    "Programs of other people need an Apple chip, 8 GB of memory and macOS 26.";
                let first = "Switch on ioGrid's AI models first.";
                why_no_models(looks)
                    .map(|_| needs.into())
                    .or_else(|| why_no_programs(looks.macos))
                    .or_else(|| (!config.programs).then(|| first.into()))
            }
            Kind::Iphone => self.why_never(config, looks, true),
            Kind::Android if config.ios_runner == RunnerChoice::Native => Some(
                "This Mac builds iPhone apps straight on macOS, and Android needs the other way."
                    .into(),
            ),
            Kind::Android => self.why_never(config, looks, false),
        }
    }

    #[cfg_attr(not(test), allow(unused_variables))]
    fn why_never(&self, config: &DaemonConfig, looks: &Looks, iphone: bool) -> Option<String> {
        #[cfg(test)]
        if self.made_up.lock().is_some() {
            let small = looks.memory_gb < 8 || iphone && looks.only_phones;
            return small.then(|| format!("This Mac has {} GB of memory.", looks.memory_gb));
        }
        config.ios_settings().why_never(iphone).map(sentence)
    }

    async fn looks_lately(&self, config: &DaemonConfig) -> Looks {
        #[cfg(test)]
        if let Some(looks) = self.made_up.lock().clone() {
            return looks;
        }
        let last = self.looked.lock().clone();
        if let Some((_, looks)) = last.filter(|(at, _)| at.elapsed() < LOOK_COUNTS) {
            return looks;
        }
        let looks = self.looks(config).await;
        *self.looked.lock() = Some((Instant::now(), looks.clone()));
        looks
    }
}

/// `this Mac has ...` as a sentence of its own.
fn sentence(why: String) -> String {
    let mut letters = why.chars();
    let first = letters.next().map(char::to_uppercase);
    let all: String = first.into_iter().flatten().chain(letters).collect();
    format!("{}.", all.trim_end_matches('.'))
}

/// What the person reads before the switch goes on. Those of the models and of programs are the words of the page of
/// [`super`], and a test here holds them against each other.
fn means(kind: Kind, config: &DaemonConfig, looks: &Looks) -> Vec<String> {
    let all = |words: &[&str]| words.iter().map(|w| String::from(*w)).collect();
    match kind {
        Kind::Internet => sharing::means(sharing::Limits::read(&config.state_dir)).into(),
        Kind::Models => vec![
            "ioGrid's AI models write down speech and speak, on the graphics chip of this Mac, for customers of ioGrid."
                .into(),
            format!(
                "They take about {} GB of this Mac's disk. They are fetched only if {} GB stay free after that, and \
                 once they are here they stay also when the disk gets fuller.",
                run_ai::disk_gb(looks.memory_gb),
                run_ai::stays_free_gb(config),
            ),
            "You can switch it off at any time; then they are deleted.".into(),
        ],
        Kind::Programs => vec![
            "Customers of ioGrid run programs of their own on this Mac. Each has a small virtual machine of its own: it \
             sees nothing of yours, and it has neither the internet nor your home network."
                .into(),
            "While one runs, it takes processors, memory and disk of this Mac, and builds and AI models wait when they \
             do not fit beside it. When this Mac also builds or shows phones, it takes only programs that end within an \
             hour."
                .into(),
            format!("{} GB of the disk stay free.", config.ios_min_free_gb),
            "You can switch it off at any time; then the program ends within a minute, and all that belongs to it is \
             deleted."
                .into(),
            "ioGrid sends one only after you have said yes to its terms for owners of 28 December 2026 on the website."
                .into(),
        ],
        Kind::Iphone => all(&[
            OTHERS_RUN_HERE,
            if looks.xcode {
                IPHONE_WITH_XCODE
            } else {
                IPHONE_WITHOUT_XCODE
            },
            TAKES_WHILE_IT_RUNS,
            PREPARES,
            STAYS_AWAKE,
            CHECKED_FIRST,
            UPDATES,
            TOOLS,
            GIVES,
            NO_VALUE_TODAY,
        ]),
        Kind::Android => all(&[
            OTHERS_RUN_HERE,
            ANDROID_TAKES,
            if looks.only_phones {
                A_PHONE_TAKES
            } else {
                TAKES_WHILE_IT_RUNS
            },
            PREPARES,
            STAYS_AWAKE,
            if looks.only_phones {
                PHONES_CHECKED_FIRST
            } else {
                CHECKED_FIRST
            },
            UPDATES,
            if looks.only_phones {
                TOOLS_FOR_PHONES
            } else {
                TOOLS
            },
            GIVES,
            NO_VALUE_TODAY,
        ]),
    }
}

/// What is known about a part that the owner has switched on.
struct Seen<'a> {
    yes: bool,
    connected: bool,
    /// Whether this start of the program has begun with it.
    begun: bool,
    paused: Option<&'a str>,
    /// Why the next start of the program comes later.
    later: Option<&'a str>,
    /// This program has just started.
    young: bool,
}

/// How it is with a part, by the words for `iogridd status`.
#[derive(Debug, Clone, PartialEq, Eq)]
enum How {
    /// It has not said anything yet, or it prepares itself.
    Begins(String),
    Waits(String),
    /// It takes nothing because of something that goes by itself after a start.
    NotNow(String),
    Runs(String),
    Broken(String),
}

impl Seen<'_> {
    /// On is only what runs: the settings alone are not enough for that word.
    fn state(&self, how: How) -> (State, String) {
        if !self.yes {
            // What the owner has to know although it is off.
            let words = match how {
                How::Waits(words) if words.starts_with(WAS_ON) => words,
                _ => String::new(),
            };
            return (State::Off, words);
        }
        if !self.connected {
            return (State::NeedsAccount, String::new());
        }
        if !self.begun {
            return (State::Starting, self.later.unwrap_or_default().into());
        }
        if let Some(why) = self.paused {
            return (State::Waits, why.into());
        }
        match how {
            How::Begins(words) => (State::Starting, words),
            How::NotNow(_) if self.young => (State::Starting, String::new()),
            How::NotNow(why) | How::Waits(why) => (State::Waits, why),
            How::Runs(words) => (State::On, words),
            How::Broken(why) => (State::Broken, why),
        }
    }
}

/// How the words of [`sharing`] begin when an update has switched it off.
const WAS_ON: &str = "It was on before the last update";

fn how(kind: Kind, view: &DaemonStateView) -> How {
    match kind {
        Kind::Internet => of_internet(&view.sharing),
        Kind::Programs => of_programs(&view.programs),
        Kind::Models => of_models(&view.programs),
        Kind::Iphone => of_builds(&view.ios_builds, NO_IPHONE, &[NO_ANDROID, ALSO_ANDROID]),
        Kind::Android => of_builds(&view.ios_builds, NO_ANDROID, &[NO_IPHONE]),
    }
}

/// See `words` in [`sharing`].
fn of_internet(said: &str) -> How {
    if let Some(words) = said.strip_prefix("off. ") {
        return How::Waits(words.split(". ").next().unwrap_or_default().to_owned() + ".");
    }
    if let Some(why) = said.strip_prefix("waits, ") {
        return if why.starts_with("ioGrid looks") {
            How::Begins(why.into())
        } else {
            How::Waits(why.into())
        };
    }
    match said.strip_prefix("on, ") {
        Some("and waits for ioGrid") => How::NotNow("it waits for ioGrid".into()),
        Some(words) => match words.strip_prefix("but ") {
            Some(nobody) => How::Waits(nobody.into()),
            None => How::Runs(words.into()),
        },
        None => How::Begins(String::new()),
    }
}

/// The first line of [`run_ai`]: whether this Mac takes work of either kind.
fn of_both(said: &str) -> Option<How> {
    let state = said.lines().next().unwrap_or_default();
    if let Some(why) = state.strip_prefix("not now: ") {
        return Some(How::NotNow(why.into()));
    }
    (state.is_empty() || state == run_programs::NOT_ASKED_YET).then(|| How::Begins(String::new()))
}

fn of_programs(said: &str) -> How {
    if let Some(how) = of_both(said) {
        return how;
    }
    let Some(words) = said
        .lines()
        .find_map(|line| line.strip_prefix(run_ai::OF_OTHERS))
    else {
        return How::Begins(String::new());
    };
    if let Some(why) = words.strip_prefix("none now: ") {
        return How::Waits(why.into());
    }
    // `get_tools` says it in these words while it gets them.
    if let Some(why) = words.strip_prefix("none: ") {
        return match why.strip_prefix("none yet: ") {
            Some(now) => How::Begins(now.into()),
            None => How::Broken(why.trim_start_matches("none: ").into()),
        };
    }
    How::Runs(words.into())
}

fn of_models(said: &str) -> How {
    let of_ours: Vec<&str> = said
        .lines()
        .filter_map(|line| line.strip_prefix(run_ai::NOT_READY))
        .collect();
    let missing = of_ours.join("; ");
    if missing.starts_with("they do not start") {
        return How::Broken(missing);
    }
    if let Some(how) = of_both(said) {
        return how;
    }
    let Some(words) = said
        .lines()
        .find_map(|line| line.strip_prefix(run_ai::ON_THE_CHIP))
    else {
        return How::Begins(String::new());
    };
    match words.strip_prefix(run_ai::NONE_YET) {
        Some(now) if missing.is_empty() => How::Begins(now.trim_start_matches("; ").into()),
        Some(_) => How::Waits(missing),
        None if words == run_ai::UNWANTED => How::Waits(words.into()),
        None => How::Runs(words.into()),
    }
}

/// What the poller says beside the word `ready` when it has only the other kind.
const NO_ANDROID: &str = "; no Android builds: ";
const NO_IPHONE: &str = "; no iPhone builds yet";
const ALSO_ANDROID: &str = "; also for Android";

/// `missing`: what stands there when this kind is not ready. `others` says something about the other kind alone.
fn of_builds(said: &str, missing: &str, others: &[&str]) -> How {
    if let Some(now) = said.strip_prefix("none yet: ") {
        return How::Begins(now.into());
    }
    if let Some(why) = said.strip_prefix("none: ") {
        return How::Broken(why.into());
    }
    let not_now = ["cannot build: ", "not now: "];
    if let Some(why) = not_now.iter().find_map(|w| said.strip_prefix(w)) {
        return How::Waits(why.into());
    }
    if said.is_empty() || said == run_programs::NOT_ASKED_YET {
        return How::Begins(String::new());
    }
    if let Some((before, why)) = said.split_once(missing) {
        if why.is_empty() {
            // The image is on its way, and the words before it say so.
            let job = before.split_once("; ").map_or("", |(_, job)| job);
            return How::Begins(job.into());
        }
        return How::Waits(why.into());
    }
    let mut words = said.to_owned();
    for other in others {
        // Up to the next thing that is said.
        if let Some(at) = words.find(other) {
            let rest = &words[at + other.len()..];
            let end = rest
                .find("; ")
                .map_or(words.len(), |n| at + other.len() + n);
            words.replace_range(at..end, "");
        }
    }
    How::Runs(words)
}

#[cfg(test)]
mod tests {
    use super::super::tests::{looks, pair, until, Person};
    use super::*;
    use crate::control::tests::Service;
    use crate::control::{Answer, Ask};
    use serde_json::{json, Value};

    fn a_mac(looks: Looks) -> Service {
        let service = Service::new(true);
        *service.services.made_up.lock() = Some(looks);
        service
    }

    async fn answer(service: &Service, question: Value) -> Value {
        let all = service.raw(&format!("{question}\n")).await;
        serde_json::from_str(all.lines().last().unwrap()).unwrap()
    }

    async fn look(service: &Service) -> Value {
        answer(service, json!({"cmd": "modules"})).await["modules"].take()
    }

    async fn switch(service: &Service, module: &str, on: bool) -> Value {
        let question = json!({"cmd": "switch", "module": module, "on": on, "agreed": on});
        answer(service, question).await
    }

    fn part<'a>(modules: &'a Value, id: &str) -> &'a Value {
        let parts = modules["parts"].as_array().unwrap();
        parts.iter().find(|p| p["id"] == id).unwrap()
    }

    fn config(service: &Service) -> DaemonConfig {
        DaemonConfig::read(service.dir.path()).unwrap()
    }

    #[tokio::test]
    async fn the_window_has_every_part_with_what_it_means() {
        let service = a_mac(looks());
        let now = look(&service).await;
        assert_eq!(
            (&now["mine"], &now["connected"]),
            (&json!(true), &json!(false))
        );
        let parts = now["parts"].as_array().unwrap();
        let ids: Vec<_> = parts.iter().map(|p| p["id"].as_str().unwrap()).collect();
        assert_eq!(ids, ["internet", "programs", "models", "iphone", "android"]);
        for part in parts {
            assert!(!part["means"].as_array().unwrap().is_empty(), "{part}");
            assert!(part.get("cards").is_none(), "{part}");
        }
        // As the test has left it: a yes from before, and no account.
        assert_eq!(part(&now, "android")["state"], "needs_account");
        for id in ["internet", "programs", "models", "iphone"] {
            assert_eq!(part(&now, id)["state"], "off");
        }
        assert!(part(&now, "iphone").get("cannot").is_none());
        let why = |id| {
            part(&now, id)["cannot"]
                .as_str()
                .unwrap_or_default()
                .to_owned()
        };
        assert!(why("internet").contains("account first"));
        assert!(why("programs").contains("AI models first"));
    }

    /// An application from before, or a program that shows nothing, switches nothing on.
    /// What the application offers to keep before it takes iogridd away (docs/contracts/earn-computer-v1.md).
    #[tokio::test]
    async fn it_says_what_could_stay_and_what_is_downloaded_already() {
        let service = a_mac(looks());
        let sizes = || answer(&service, json!({"cmd": "sizes"}));
        assert_eq!(sizes().await["kept"], json!([]));
        assert_eq!(part(&look(&service).await, "models")["here"], false);
        let models = service.dir.path().join("ai/models");
        std::fs::create_dir_all(&models).unwrap();
        std::fs::write(models.join("one"), "a model").unwrap();
        let kept = sizes().await["kept"].clone();
        assert_eq!(
            (&kept[0]["id"], &kept[0]["name"], &kept[0]["whole"]),
            (&json!("models"), &json!("AI models"), &json!(true))
        );
        assert!(kept[0]["bytes"].as_u64().unwrap() > 0 && kept[1].is_null());
        let now = look(&service).await;
        assert_eq!(part(&now, "models")["here"], true);
        assert_eq!(part(&now, "iphone")["here"], false);
        assert!(part(&now, "internet").get("here").is_none());
    }

    #[tokio::test]
    async fn a_yes_counts_only_from_who_has_read_what_it_means() {
        let service = a_mac(looks());
        pair(&service);
        for module in ["internet", "programs", "models", "iphone"] {
            let question = json!({"cmd": "switch", "module": module, "on": true});
            let no = answer(&service, question).await;
            assert_eq!(
                (&no["ok"], &no["why"]),
                (&json!(false), &json!("read_first"))
            );
        }
        let now = config(&service);
        assert!(!now.programs && !now.programs_of_others && now.ios_runner == RunnerChoice::Off);
        assert!(!sharing::chosen(service.dir.path()));
        // Off needs no words.
        let off = json!({"cmd": "switch", "module": "android", "on": false});
        assert_eq!(answer(&service, off).await["ok"], true);
        assert!(!config(&service).android_builds);
        let unknown = switch(&service, "other", true).await;
        assert!(unknown["error"]
            .as_str()
            .unwrap()
            .contains("does not know that"));
    }

    #[tokio::test]
    async fn each_switch_is_the_one_of_the_page_and_of_the_website() {
        let service = a_mac(looks());
        pair(&service);
        let person = Person::opens(&service).await;
        let now = switch(&service, "models", true).await;
        assert_eq!(part(&now["modules"], "models")["state"], "starting");
        let page = person.clicks(&service, What::Look).await.unwrap();
        assert_eq!(page["models"]["on"], true);
        until(|| service.services.renewal.is_due()).await;

        let now = switch(&service, "programs", true).await;
        assert_eq!(part(&now["modules"], "programs")["state"], "starting");
        assert!(config(&service).programs_of_others);
        // And what somebody does on the page is here with the next look.
        person
            .clicks(&service, What::Models { on: false })
            .await
            .unwrap();
        let now = look(&service).await;
        assert_eq!(part(&now, "models")["state"], "off");
        assert_eq!(part(&now, "programs")["state"], "off");

        switch(&service, "iphone", true).await;
        assert_eq!(config(&service).ios_runner, RunnerChoice::Tart);
        assert!(config(&service).android_builds, "the other one stays");
        let now = switch(&service, "iphone", false).await;
        assert_eq!(part(&now["modules"], "iphone")["state"], "off");
        assert!(config(&service).give_space_back);
    }

    #[tokio::test]
    async fn what_this_mac_cannot_says_why_and_stays_off() {
        let service = a_mac(Looks {
            memory_gb: 8,
            only_phones: true,
            macos: 15,
            ..looks()
        });
        pair(&service);
        switch(&service, "models", true).await;
        for module in ["iphone", "programs"] {
            let why = part(&look(&service).await, module)["cannot"].clone();
            let no = switch(&service, module, true).await;
            assert_eq!((&no["ok"], &no["error"]), (&json!(false), &why));
        }
        let now = config(&service);
        assert!(!now.programs_of_others && now.ios_runner == RunnerChoice::Off);
        // A phone is possible here, and the words are those for such a Mac.
        let now = look(&service).await;
        let android = part(&now, "android");
        assert!(android.get("cannot").is_none(), "{android}");
        assert!(android["means"].to_string().contains("4 GB of memory"));
    }

    /// Somebody has chosen it by hand, and a switch that does nothing would be a lie.
    #[tokio::test]
    async fn builds_straight_on_macos_are_not_switched_here() {
        let service = a_mac(looks());
        pair(&service);
        let mut before = config(&service);
        before.ios_runner = RunnerChoice::Native;
        before.android_builds = false;
        before.save().unwrap();
        let no = switch(&service, "iphone", false).await;
        assert!(no["error"].as_str().unwrap().contains("IOGRID_IOS_RUNNER"));
        assert_eq!(switch(&service, "android", true).await["ok"], false);
        assert_eq!(config(&service).ios_runner, RunnerChoice::Native);
    }

    #[tokio::test]
    async fn the_internet_is_shared_from_here_and_ends_at_once() {
        let service = a_mac(looks());
        pair(&service);
        // The machine of this test has a router or none, and the answer says which.
        let now = switch(&service, "internet", true).await;
        let yes = sharing::chosen(service.dir.path());
        assert_eq!(now["ok"] == true, yes, "{now}");
        std::fs::write(service.dir.path().join("share-internet-yes"), "router").unwrap();
        let now = switch(&service, "internet", false).await;
        assert_eq!(part(&now["modules"], "internet")["state"], "off");
        assert!(!sharing::chosen(service.dir.path()));
    }

    /// Who may not change anything sees how it is, and not whose it is.
    #[tokio::test]
    async fn somebody_else_only_looks() {
        let service = Service::new(false);
        *service.services.made_up.lock() = Some(looks());
        let now = look(&service).await;
        assert_eq!((&now["mine"], &now["account"]), (&json!(false), &json!("")));
        let switch = Ask::Switch {
            module: "models".into(),
            on: true,
            agreed: true,
        };
        let (answer, _) = service.ask(switch).await;
        assert!(matches!(answer, Answer::No(why) if why.contains("only an administrator")));
        assert!(!config(&service).programs);
    }

    /// The page of this Mac and the window ask for one yes.
    #[test]
    fn the_words_are_those_of_the_page() {
        let page = include_str!("../../../ui-bridge/src/services/services.html");
        let page = page
            .replace("<span id=\"models-gb\"></span>", "5")
            .split('<')
            .map(|piece| piece.split_once('>').map_or(piece, |(_, text)| text))
            .collect::<String>();
        let page = page.split_whitespace().collect::<Vec<_>>().join(" ");
        let config = DaemonConfig::default();
        for kind in [Kind::Models, Kind::Programs] {
            let words = means(kind, &config, &looks()).join(" ");
            assert!(page.contains(&words), "{words}");
        }
    }

    fn good() -> Seen<'static> {
        Seen {
            yes: true,
            connected: true,
            begun: true,
            paused: None,
            later: None,
            young: false,
        }
    }

    #[test]
    fn on_is_only_what_runs() {
        let runs = || How::Runs("it runs".into());
        let is = |seen: Seen, how: How| seen.state(how);
        let none = String::new;
        let no = Seen {
            yes: false,
            ..good()
        };
        assert_eq!(is(no, runs()), (State::Off, none()));
        let apart = Seen {
            connected: false,
            ..good()
        };
        assert_eq!(is(apart, runs()), (State::NeedsAccount, none()));
        let later = Seen {
            begun: false,
            ..good()
        };
        assert_eq!(is(later, runs()), (State::Starting, none()));
        let held = Seen {
            begun: false,
            later: Some("a customer is here"),
            ..good()
        };
        assert_eq!(
            is(held, runs()),
            (State::Starting, "a customer is here".into())
        );
        let paused = Seen {
            paused: Some("a pause"),
            ..good()
        };
        assert_eq!(is(paused, runs()), (State::Waits, "a pause".into()));
        let young = Seen {
            young: true,
            ..good()
        };
        let no_line = || How::NotNow("no line".into());
        assert_eq!(is(young, no_line()), (State::Starting, none()));
        assert_eq!(is(good(), no_line()), (State::Waits, "no line".into()));
        assert_eq!(is(good(), runs()), (State::On, "it runs".into()));
    }

    #[test]
    fn the_words_of_the_status_say_how_each_part_is() {
        use How::{Begins, Broken, NotNow, Runs, Waits};
        let all = |words: &[(&str, How)], of: fn(&str) -> How| {
            for (said, how) in words {
                assert_eq!(of(said), *how, "{said}");
            }
        };
        let models = "ready\nAI models on the graphics chip: ";
        all(
            &[
                ("", Begins("".into())),
                ("not asked for any yet", Begins("".into())),
                ("not now: too little space", NotNow("too little space".into())),
                (
                    &format!("{models}none is ready yet; fetching a model: 3 %"),
                    Begins("fetching a model: 3 %".into()),
                ),
                (
                    &format!("{models}none is ready yet\nAI models: there is not enough space on the disk"),
                    Waits("there is not enough space on the disk".into()),
                ),
                (&format!("{models}2 are ready"), Runs("2 are ready".into())),
                (
                    &format!("{models}you have switched them off"),
                    Waits("you have switched them off".into()),
                ),
                (
                    "AI models: they do not start, because it went down",
                    Broken("they do not start, because it went down".into()),
                ),
            ],
            of_models,
        );
        let others = "ready\nprograms of other people: ";
        all(
            &[
                (
                    "ready\nAI models on the graphics chip: 1 is ready",
                    Begins("".into()),
                ),
                (
                    &format!("{others}this Mac is ready for them"),
                    Runs("this Mac is ready for them".into()),
                ),
                (
                    &format!("{others}none now: it is busy"),
                    Waits("it is busy".into()),
                ),
                (&format!("{others}none: no room"), Broken("no room".into())),
                (
                    &format!("{others}none: none yet: this Mac gets the tools"),
                    Begins("this Mac gets the tools".into()),
                ),
            ],
            of_programs,
        );
        all(
            &[
                ("", Begins("".into())),
                (
                    "off. It was on before the last update. Now you read first what it means",
                    Waits("It was on before the last update.".into()),
                ),
                (
                    "waits, ioGrid looks which network this is (0 of 100 GB used this month)",
                    Begins(
                        "ioGrid looks which network this is (0 of 100 GB used this month)".into(),
                    ),
                ),
                (
                    "waits, this computer runs on its battery (1 of 100 GB used this month)",
                    Waits("this computer runs on its battery (1 of 100 GB used this month)".into()),
                ),
                (
                    "on, but ioGrid does not bring anybody to a home yet",
                    Waits("ioGrid does not bring anybody to a home yet".into()),
                ),
                (
                    "on, and waits for ioGrid",
                    NotNow("it waits for ioGrid".into()),
                ),
                (
                    "on, 1 of at most 5 people are here (2 of 100 GB used this month)",
                    Runs("1 of at most 5 people are here (2 of 100 GB used this month)".into()),
                ),
            ],
            of_internet,
        );
    }

    #[test]
    fn a_mac_can_be_ready_for_one_kind_of_builds_alone() {
        use How::{Begins, Broken, Runs, Waits};
        let now = |said: &str| {
            let view = DaemonStateView {
                ios_builds: said.into(),
                ..DaemonStateView::default()
            };
            (how(Kind::Iphone, &view), how(Kind::Android, &view))
        };
        let both = |how: How| (how.clone(), how);
        for (said, is) in [
            ("none yet: this Mac gets the tools", both(Begins("this Mac gets the tools".into()))),
            ("none: no room", both(Broken("no room".into()))),
            ("cannot build: the VPN is on", both(Waits("the VPN is on".into()))),
            ("building (1 at the moment)", both(Runs("building (1 at the moment)".into()))),
            (
                "ready, each alone; no Android builds: no licence",
                (Runs("ready, each alone".into()), Waits("no licence".into())),
            ),
            (
                "ready, each alone; fetching the image for Xcode 26; also for Android; no iPhone builds yet",
                (
                    Begins("fetching the image for Xcode 26; also for Android".into()),
                    Runs("ready, each alone; fetching the image for Xcode 26; also for Android".into()),
                ),
            ),
            (
                "ready, each alone; also for Android; slow",
                (
                    Runs("ready, each alone; slow".into()),
                    Runs("ready, each alone; also for Android; slow".into()),
                ),
            ),
        ] {
            assert_eq!(now(said), is, "{said}");
        }
    }
}
