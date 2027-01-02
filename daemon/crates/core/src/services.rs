//! The page "What this Mac does", on this Mac and nowhere else: ioGrid's AI models, and help with signing in to
//! Apple (docs/contracts/sign-in-help-v1.md). Both are off until the owner switches them on there, and neither
//! needs the other.
//!
//! `iogridd services` makes a secret, says it to this service over the control socket, and opens the page with it
//! behind the `#`. The kernel says who asks, so the page is for an administrator of this Mac or the person who
//! installed iogridd, and a website in his browser gets nothing without that secret ([`iogrid_ui_bridge::services`]).
//! It counts as long as that command stays connected, and ten minutes from the last click at most. The command also
//! puts the reader into the session of its person when one is needed (`crate::reader`).

use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering::SeqCst};
use std::sync::Arc;
use std::time::{Duration, Instant};

use async_trait::async_trait;
use iogrid_sign_in_help::{this_mac, Help, Seen};
use iogrid_ui_bridge::services::{Click, What};
use iogrid_ui_bridge::{constant_time_eq, BridgeState, DaemonStateView};
use iogrid_workload_ios::{why_no_programs, Looks};
use parking_lot::Mutex;
use qrcodegen::{QrCode, QrCodeEcc};
use serde::{Deserialize, Serialize};

use crate::awake::LastDay;
use crate::connect::Connector;
use crate::reader::Reader;
use crate::renewal::Renewal;
use crate::{run_ai, status, DaemonConfig, SchedulerHandle};

mod parts;
mod question;
pub(crate) use parts::Kind;
pub(crate) use question::Window;

/// So long after the last click the page counts.
const COUNTS_FOR: Duration = Duration::from_secs(10 * 60);
/// Before the command is asked once more for a reader.
const ONCE_MORE: Duration = Duration::from_secs(15);

/// What the owner reads while nobody can ask macOS.
pub const SIGN_IN_ONCE: &str = "Sign in at this Mac once, then it helps again.";
/// What this service says to `iogridd services` when it shall put the reader into the session of its person.
pub const PUT_READER: &str = "reader";

/// What opens the page. It stands in no log.
#[derive(Clone, Serialize, Deserialize)]
#[serde(transparent)]
pub struct Secret(String);

impl std::fmt::Debug for Secret {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("Secret(hidden)")
    }
}

impl Default for Secret {
    fn default() -> Self {
        Self(BridgeState::generate_bearer())
    }
}

impl Secret {
    /// Behind the address of the page.
    pub fn as_str(&self) -> &str {
        &self.0
    }
}

/// See the module.
pub struct Services {
    state_dir: PathBuf,
    connector: Arc<Connector>,
    renewal: Arc<Renewal>,
    /// Knows the pause.
    scheduler: SchedulerHandle,
    begun: parts::Begun,
    /// The last look at this Mac for its parts.
    looked: Mutex<Option<(Instant, Looks)>>,
    /// How it is with the models, as `iogridd status` says it.
    view: Arc<Mutex<DaemonStateView>>,
    pub(crate) help: Arc<Help>,
    pub(crate) reader: Arc<Reader>,
    page: Mutex<Option<Page>>,
    pages: AtomicU64,
    /// One answer to the question after the other.
    one_answer: tokio::sync::Mutex<()>,
    /// The id that this Mac had when somebody answered with a no.
    said_no: Mutex<Option<String>>,
    /// The machine of a test is no Mac.
    #[cfg(test)]
    made_up: Mutex<Option<Looks>>,
}

impl std::fmt::Debug for Services {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("Services")
    }
}

/// The one that counts.
struct Page {
    number: u64,
    secret: Secret,
    until: Instant,
    looks: Looks,
    /// Whether the person who installed iogridd has it open.
    installed: bool,
    code: Option<Code>,
}

/// A QR code, as a drawing: where it is black in a square of `size` times `size`.
#[derive(Clone, Serialize)]
struct Code {
    size: i32,
    path: String,
}

impl Code {
    fn new(text: &str) -> Option<Self> {
        use std::fmt::Write;
        let code = QrCode::encode_text(text, QrCodeEcc::Medium).ok()?;
        let size = code.size();
        let mut path = String::new();
        for y in 0..size {
            let mut x = 0;
            while x < size {
                let black = (x..size).take_while(|x| code.get_module(*x, y)).count() as i32;
                if black > 0 {
                    let _ = write!(path, "M{x} {y}h{black}v1h-{black}z");
                }
                x += black + 1;
            }
        }
        Some(Self { size, path })
    }
}

/// How it is, for the page.
#[derive(Serialize)]
struct Now<'a> {
    awake: AwakeNow,
    /// See [`DaemonConfig::demo_direct`].
    demo_direct: bool,
    models: Models,
    programs: Others,
    #[serde(flatten)]
    help: HelpNow<'a>,
    /// What did not work with this click.
    wrong: Option<String>,
}

/// Whether it stays awake on its charger.
#[derive(Serialize)]
struct AwakeNow {
    on: bool,
    /// Whether it takes builds: then it hears of no order when it sleeps.
    builds: bool,
    /// How much of the last day it slept.
    slept: Option<LastDay>,
}

#[derive(Serialize)]
struct Models {
    on: bool,
    /// Why this Mac cannot.
    cannot: Option<String>,
    /// What they take of the disk, in GB.
    gb: u8,
    /// So much of it stays free when they are fetched, in GB.
    free_gb: u64,
    /// How it is with them.
    how: String,
    /// Why the choice does not count yet.
    waits: Option<String>,
}

/// Programs of other people, which the page shows beside the models only.
#[derive(Serialize)]
struct Others {
    on: bool,
    /// Why this Mac cannot.
    cannot: Option<String>,
    /// What they leave of the disk to its owner, in GB.
    free_gb: u64,
    how: String,
}

#[derive(Serialize)]
struct HelpNow<'a> {
    help: &'a Seen,
    help_cannot: Option<String>,
    /// What the person has to do, so that it helps.
    help_needs: Option<&'static str>,
    code: Option<Code>,
}

/// Why this Mac has no use for ioGrid's AI models: the words and the limits of `why_nothing` in
/// `installer/install.sh`.
fn why_no_models(looks: &Looks) -> Option<String> {
    let needs = if !looks.apple_chip {
        "an Apple chip, and this Mac has none".into()
    } else if looks.memory_gb < 8 {
        format!("8 GB of memory, and this Mac has {}", looks.memory_gb)
    } else if looks.macos < 15 {
        format!("macOS 15 or newer, and this Mac has {}", looks.macos)
    } else {
        return None;
    };
    Some(format!("ioGrid's AI models need {needs}."))
}

/// `installed`: the person who installed iogridd asks.
fn why_no_help(looks: &Looks, installed: bool) -> Option<String> {
    if !this_mac::is_known(looks.macos) {
        return Some(format!(
            "This needs macOS 15 to 26, and this Mac has {}.",
            looks.macos
        ));
    }
    (!installed).then(|| {
        "Only the person who installed ioGrid on this Mac can switch this on: it asks macOS in his name.".into()
    })
}

impl Services {
    /// `config` is the one with which this program has started, and `view` is what `iogridd status` reads.
    pub fn new(
        config: &DaemonConfig,
        connector: Arc<Connector>,
        renewal: Arc<Renewal>,
        scheduler: SchedulerHandle,
        view: Arc<Mutex<DaemonStateView>>,
        help: Arc<Help>,
        reader: Arc<Reader>,
    ) -> Self {
        Self {
            state_dir: config.state_dir.clone(),
            connector,
            renewal,
            scheduler,
            begun: parts::Begun::with(config),
            looked: Mutex::default(),
            view,
            help,
            reader,
            page: Mutex::default(),
            pages: AtomicU64::default(),
            one_answer: tokio::sync::Mutex::default(),
            said_no: Mutex::default(),
            #[cfg(test)]
            made_up: Mutex::default(),
        }
    }

    /// A page with this secret counts now, and the one before no more. The answer is its address, without the
    /// secret. `installed`: it is for the person who installed iogridd.
    pub(crate) async fn open(
        &self,
        secret: Secret,
        installed: bool,
    ) -> Result<(String, Open<'_>), String> {
        if secret.0.len() != Secret::default().0.len() {
            return Err("this iogridd does not know that".into());
        }
        let config = DaemonConfig::read(&self.state_dir).map_err(|e| format!("{e:#}"))?;
        if !status::is_paired(&config) {
            return Err("This Mac is not connected with an account yet. Do that first: click the ioGrid icon at \
                 the top of the screen, or run this in the Terminal: iogridd connect"
                .into());
        }
        let looks = config.ios_settings().looks().await;
        let number = self.pages.fetch_add(1, SeqCst);
        *self.page.lock() = Some(Page {
            number,
            secret,
            until: Instant::now() + COUNTS_FOR,
            looks,
            installed,
            code: None,
        });
        let address = format!("http://{}/services", config.ui_listen);
        Ok((address, Open(self, number)))
    }

    /// For `iogridd status`; `None` while help is off.
    pub(crate) fn words(&self) -> Option<String> {
        let mut words = format!("help with signing in: {}", self.help.see().words()?);
        if self.reader.is_missing() {
            words += &format!(". {SIGN_IN_ONCE}");
        }
        Some(words)
    }

    async fn does(
        &self,
        what: What,
        looks: &Looks,
        installed: bool,
    ) -> Result<Option<Code>, String> {
        let not_stored = |e| format!("This Mac could not store what you have chosen: {e}");
        match what {
            What::Look => {}
            What::Awake { on } => self.connector.switch_awake(on).await?,
            What::DemoDirect { on } => self.connector.switch_demo_direct(on).await?,
            What::Models { on } => {
                if let Some(why) = why_no_models(looks).filter(|_| on) {
                    return Err(why);
                }
                self.connector.switch_programs(on).await?;
            }
            What::Programs { on } => {
                if let Some(why) = why_no_programs(looks.macos).filter(|_| on) {
                    return Err(why);
                }
                self.connector.switch_programs_of_others(on).await?;
            }
            What::Help { on } => {
                if let Some(why) = why_no_help(looks, installed).filter(|_| on) {
                    return Err(why);
                }
                self.reader.begins();
                self.help.switch(on).map_err(not_stored)?;
            }
            What::HelpOthers { on } => {
                if let Some(why) = why_no_help(looks, installed).filter(|_| on) {
                    return Err(why);
                }
                if on && !self.help.see().on {
                    return Err("Switch on help with signing in first.".into());
                }
                self.help.switch_others(on).map_err(not_stored)?;
            }
            What::LetIn => {
                if let Some(why) = why_no_help(looks, installed) {
                    return Err(why);
                }
                let code = self.help.invite().and_then(|code| Code::new(&code));
                return code
                    .map(Some)
                    .ok_or_else(|| "No other iPhone fits in. Take one out first.".into());
            }
            What::TakeOut { key } => self.help.take_out(&key).map_err(not_stored)?,
        }
        Ok(None)
    }
}

#[async_trait]
impl iogrid_ui_bridge::services::Services for Services {
    async fn click(&self, click: Click) -> Option<String> {
        let (number, looks, installed) = {
            let mut page = self.page.lock();
            let page = page.as_mut()?;
            let now = Instant::now();
            if now >= page.until || !constant_time_eq(&page.secret.0, &click.secret) {
                return None;
            }
            // The page looks by itself all the time.
            if !matches!(click.what, What::Look) {
                page.until = now + COUNTS_FOR;
            }
            (page.number, page.looks.clone(), page.installed)
        };
        let done = self.does(click.what, &looks, installed).await;
        let config = DaemonConfig::read(&self.state_dir).ok()?;
        let help = self.help.see();
        let mut page = self.page.lock();
        let page = page.as_mut().filter(|p| p.number == number)?;
        let wrong = match done {
            Ok(code) => {
                page.code = code.or(page.code.take()).filter(|_| help.waits);
                None
            }
            Err(why) => Some(why),
        };
        let missing = help.on && self.reader.is_missing();
        let how = self.view.lock().programs.clone();
        let (others, models): (Vec<_>, Vec<_>) =
            how.lines().partition(|l| l.starts_with(run_ai::OF_OTHERS));
        let now = Now {
            awake: AwakeNow {
                on: config.stays_awake().unwrap_or(config.builds()),
                builds: config.builds(),
                slept: self.connector.awake().last_day(),
            },
            demo_direct: config.demo_direct,
            models: Models {
                on: config.programs,
                cannot: why_no_models(&looks),
                gb: run_ai::disk_gb(looks.memory_gb),
                free_gb: run_ai::stays_free_gb(&config),
                how: models.join("\n"),
                waits: self.renewal.why_none(),
            },
            programs: Others {
                on: config.programs_of_others,
                cannot: why_no_programs(looks.macos),
                free_gb: config.ios_min_free_gb,
                how: others.concat(),
            },
            help: HelpNow {
                help: &help,
                help_cannot: why_no_help(&looks, installed),
                help_needs: missing.then_some(SIGN_IN_ONCE),
                code: page.code.clone(),
            },
            wrong,
        };
        serde_json::to_string(&now).ok()
    }
}

/// As long as this is there, the page counts, if no newer one is open.
pub(crate) struct Open<'a>(&'a Services, u64);

impl Drop for Open<'_> {
    fn drop(&mut self) {
        let mut page = self.0.page.lock();
        if page.as_ref().is_some_and(|p| p.number == self.1) {
            *page = None;
        }
    }
}

impl Open<'_> {
    /// Whether the person who installed iogridd has it open; `None`: it counts no more.
    fn counts(&self) -> Option<bool> {
        let page = self.0.page.lock();
        let page = page.as_ref().filter(|p| p.number == self.1)?;
        (Instant::now() < page.until).then_some(page.installed)
    }

    /// Returns `true` when the person needs a reader in his session, and `false` when the page counts no more.
    pub(crate) async fn needs_reader(&self, asked: &mut Option<Instant>) -> bool {
        let mut look = tokio::time::interval(Duration::from_millis(500));
        loop {
            look.tick().await;
            let Some(installed) = self.counts() else {
                return false;
            };
            let on = installed && self.0.help.place().borrow().is_some();
            let again = asked.is_none_or(|at| at.elapsed() > ONCE_MORE);
            if on && !self.0.reader.is_there() && again {
                *asked = Some(Instant::now());
                return true;
            }
            if !on {
                *asked = None;
            }
        }
    }
}

/// Whether this is the page of this Mac: `iogridd services` opens nothing else, whatever the service says.
pub fn is_this_page(address: &str) -> bool {
    let port = address
        .strip_prefix("http://127.0.0.1:")
        .and_then(|rest| rest.strip_suffix("/services"));
    port.is_some_and(|p| (1..=5).contains(&p.len()) && p.bytes().all(|b| b.is_ascii_digit()))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::control::tests::Service;
    use crate::control::{ask, Answer, Ask};
    use iogrid_transport::identity::IdentityBundle;
    use iogrid_ui_bridge::services::Services as _;
    use iogrid_workload_ios::RunnerChoice;
    use serde_json::Value;
    use tokio::time::{sleep, timeout};

    const SOON: Duration = Duration::from_secs(10);

    pub(super) fn looks() -> Looks {
        Looks {
            apple_chip: true,
            macos: 26,
            memory_gb: 16,
            cpus: 10,
            free_gb: None,
            xcode: false,
            only_phones: false,
        }
    }

    /// It is in an account.
    pub(super) fn pair(service: &Service) {
        let dir = service.dir.path();
        let mut config = DaemonConfig::read(dir).unwrap();
        config.provider_id = "p1".into();
        config.save().unwrap();
        let identity = IdentityBundle {
            cert_pem: b"-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n".to_vec(),
            key_pem: b"-----BEGIN PRIVATE KEY-----\nx\n-----END PRIVATE KEY-----\n".to_vec(),
        };
        identity.save(dir).unwrap();
    }

    /// `iogridd services`, and what it has heard.
    pub(super) struct Person {
        command: tokio::task::JoinHandle<Answer>,
        heard: Arc<Mutex<Vec<String>>>,
        secret: String,
    }

    impl Person {
        pub(super) async fn opens(service: &Service) -> Self {
            let secret = Secret::default();
            let heard = Arc::new(Mutex::new(Vec::new()));
            let (socket, hears) = (service.socket(), heard.clone());
            let its = secret.0.clone();
            let command = tokio::spawn(async move {
                let hear = |line: &str| hears.lock().push(line.to_owned());
                ask(&socket, &Ask::Services { secret }, hear).await
            });
            let person = Self {
                command,
                heard,
                secret: its,
            };
            until(|| !person.heard.lock().is_empty()).await;
            // The machine of this test is no Mac.
            service.services.page.lock().as_mut().unwrap().looks = looks();
            person
        }

        pub(super) async fn clicks(&self, service: &Service, what: What) -> Option<Value> {
            let click = Click {
                secret: self.secret.clone(),
                what,
            };
            let now = service.services.click(click).await?;
            Some(serde_json::from_str(&now).unwrap())
        }
    }

    pub(super) async fn until(it: impl Fn() -> bool) {
        let is = async {
            while !it() {
                sleep(Duration::from_millis(5)).await;
            }
        };
        timeout(SOON, is).await.expect("it does not come");
    }

    #[tokio::test]
    async fn both_are_off_and_neither_needs_the_other() {
        let service = Service::new(true);
        pair(&service);
        let programs = || DaemonConfig::read(service.dir.path()).unwrap().programs;
        let person = Person::opens(&service).await;
        assert!(is_this_page(&person.heard.lock()[0]));
        let look = || person.clicks(&service, What::Look);
        let is = |now: &Value| (now["models"]["on"] == true, now["help"]["on"] == true);
        let now = look().await.unwrap();
        assert_eq!(is(&now), (false, false));
        assert!(now["models"]["cannot"].is_null() && now["help_cannot"].is_null());
        assert_eq!(now["models"]["gb"], 5);
        // What the owner has said for all that runs here, and 15 for the models at least.
        assert_eq!(now["models"]["free_gb"], 40);
        for (says, free) in [(36, 36), (3, 15)] {
            let mut config = DaemonConfig::read(service.dir.path()).unwrap();
            config.ios_min_free_gb = says;
            config.save().unwrap();
            assert_eq!(look().await.unwrap()["models"]["free_gb"], free);
        }

        let help = |on| person.clicks(&service, What::Help { on });
        let models = |on| person.clicks(&service, What::Models { on });
        assert_eq!(is(&help(true).await.unwrap()), (false, true));
        assert!(!programs() && !service.services.renewal.is_due());
        // As a change on the page `connect`: the program starts again by itself, after its answer.
        assert_eq!(is(&models(true).await.unwrap()), (true, true));
        assert!(programs() && !service.services.renewal.is_due());
        until(|| service.services.renewal.is_due()).await;
        assert_eq!(is(&help(false).await.unwrap()), (true, false));
        assert_eq!(is(&models(false).await.unwrap()), (false, false));
        assert!(!programs());
    }

    /// A yes to our own models is none to programs of others, today or later.
    #[tokio::test]
    async fn programs_of_others_have_a_switch_of_their_own() {
        let service = Service::new(true);
        pair(&service);
        let config = || DaemonConfig::read(service.dir.path()).unwrap();
        let stored = || (config().programs, config().programs_of_others);
        let person = Person::opens(&service).await;
        let models = |on| person.clicks(&service, What::Models { on });
        let others = |on| person.clicks(&service, What::Programs { on });
        let is = |now: &Value| (now["models"]["on"] == true, now["programs"]["on"] == true);
        assert_eq!(is(&others(true).await.unwrap()), (false, false));
        assert_eq!(stored(), (false, false));
        assert_eq!(is(&models(true).await.unwrap()), (true, false));
        service.services.view.lock().programs =
            "ready\nprograms of other people: none: it is busy\nAI models: x".into();
        let now = others(true).await.unwrap();
        assert_eq!((is(&now), stored()), ((true, true), (true, true)));
        assert_eq!(
            now["programs"]["how"],
            "programs of other people: none: it is busy"
        );
        // The owner reads how much stays free on his own Mac.
        assert_eq!(now["programs"]["free_gb"], config().ios_min_free_gb);
        assert!(now["programs"]["cannot"].is_null());
        assert_eq!(now["models"]["how"], "ready\nAI models: x");
        assert!(!config().give_space_back);
        until(|| service.services.renewal.is_due()).await;
        // Everything that was here for them goes, also when he switches off both.
        assert_eq!(is(&others(false).await.unwrap()), (true, false));
        assert!(config().give_space_back && stored() == (true, false));
        others(true).await.unwrap();
        assert_eq!(is(&models(false).await.unwrap()), (false, false));
        assert_eq!(is(&models(true).await.unwrap()), (true, false));
        assert_eq!(stored(), (true, false));
    }

    /// The page says why, and a click that comes all the same changes nothing. What is on can go off.
    #[tokio::test]
    async fn an_older_macos_takes_no_programs_of_others() {
        let service = Service::new(true);
        pair(&service);
        let person = Person::opens(&service).await;
        person
            .clicks(&service, What::Models { on: true })
            .await
            .unwrap();
        service.services.page.lock().as_mut().unwrap().looks.macos = 15;
        let others = |on| person.clicks(&service, What::Programs { on });
        let now = others(true).await.unwrap();
        let why = "Programs of other people need macOS 26 or newer, and this Mac has 15.";
        assert_eq!(
            (&now["programs"]["cannot"], &now["wrong"]),
            (&why.into(), &why.into())
        );
        assert_eq!(now["programs"]["on"], false);
        let stored = || DaemonConfig::read(service.dir.path()).unwrap();
        assert!(!stored().programs_of_others);
        let mut config = stored();
        config.programs_of_others = true;
        config.save().unwrap();
        let now = others(false).await.unwrap();
        assert!(now["wrong"].is_null() && !stored().programs_of_others);
    }

    #[tokio::test]
    async fn a_mac_that_builds_stays_awake_until_its_owner_says_no() {
        let service = Service::new(true);
        pair(&service);
        let stored = || DaemonConfig::read(service.dir.path()).unwrap();
        let person = Person::opens(&service).await;
        let look = || person.clicks(&service, What::Look);
        let is = |now: &Value| (now["awake"]["on"] == true, now["awake"]["builds"] == true);
        let builds = |on| {
            let mut config = stored();
            config.ios_runner = RunnerChoice::Off;
            config.android_builds = on;
            config.save().unwrap();
        };
        builds(false);
        assert_eq!(is(&look().await.unwrap()), (false, false));
        builds(true);
        assert_eq!(is(&look().await.unwrap()), (true, true));
        assert_eq!(stored().stays_awake(), None);

        let awake = service.services.connector.awake().clone();
        for on in [false, true, false] {
            let now = person.clicks(&service, What::Awake { on }).await.unwrap();
            assert_eq!(is(&now), (on, true));
            assert_eq!(awake.may_sleep(), !on);
            assert_eq!(stored().stays_awake(), Some(on));
        }
        // Nothing has to start again for that, and one who builds no more has said what he has said.
        sleep(Duration::from_millis(50)).await;
        assert!(!service.services.renewal.is_due());
        builds(false);
        assert_eq!(is(&look().await.unwrap()), (false, false));
        assert_eq!(stored().stays_awake(), Some(false));
        assert!(look().await.unwrap()["awake"]["slept"].is_null());
    }

    #[tokio::test]
    async fn the_owner_hides_the_address_of_his_home_from_visitors() {
        let service = Service::new(true);
        pair(&service);
        let person = Person::opens(&service).await;
        let now = person.clicks(&service, What::Look).await.unwrap();
        assert_eq!(now["demo_direct"], true);
        for on in [false, true, false] {
            let what = What::DemoDirect { on };
            let now = person.clicks(&service, what).await.unwrap();
            assert_eq!(now["demo_direct"], on);
            assert!(now["wrong"].is_null());
            // What the next phone reads.
            assert_eq!(DaemonConfig::demo_direct_now(service.dir.path()), on);
        }
        sleep(Duration::from_millis(50)).await;
        assert!(!service.services.renewal.is_due());
    }

    #[tokio::test]
    async fn the_owner_lets_an_iphone_in_and_takes_it_out() {
        let service = Service::new(true);
        pair(&service);
        let person = Person::opens(&service).await;
        let click = |what| person.clicks(&service, what);
        let now = click(What::LetIn).await.unwrap();
        assert!(
            now["code"].is_null() && !now["wrong"].is_null(),
            "it is off"
        );
        click(What::Help { on: true }).await.unwrap();
        let code = click(What::LetIn).await.unwrap()["code"].clone();
        assert_eq!(code["path"].as_str().unwrap().chars().next(), Some('M'));
        // It stays the same one while the page looks, and the next click brings a new one.
        assert_eq!(click(What::Look).await.unwrap()["code"], code);
        let next = click(What::LetIn).await.unwrap()["code"].clone();
        assert_ne!(next, code);
        click(What::Help { on: false }).await.unwrap();
        click(What::Help { on: true }).await.unwrap();
        assert!(click(What::Look).await.unwrap()["code"].is_null());

        // One that is let in, as its file says.
        let file = service.dir.path().join(iogrid_sign_in_help::FILE);
        let text = std::fs::read_to_string(&file).unwrap();
        let mut kept: Value = serde_json::from_str(&text).unwrap();
        let key = "A".repeat(43);
        kept["phones"] = serde_json::json!([{"key": key, "day": "2026-12-29"}]);
        std::fs::write(&file, kept.to_string()).unwrap();
        drop(person);
        let mut later = Service::new(true);
        pair(&later);
        std::fs::copy(&file, later.dir.path().join(iogrid_sign_in_help::FILE)).unwrap();
        later = later.starts_again();
        let person = Person::opens(&later).await;
        let now = person.clicks(&later, What::Look).await.unwrap();
        assert_eq!(now["help"]["phones"][0]["day"], "2026-12-29");
        let key = now["help"]["phones"][0]["key"].as_str().unwrap().to_owned();
        let now = person.clicks(&later, What::TakeOut { key }).await.unwrap();
        assert_eq!(now["help"]["phones"], serde_json::json!([]));
        assert!(
            !std::fs::read_to_string(later.dir.path().join(iogrid_sign_in_help::FILE))
                .unwrap()
                .contains("2026-12-29")
        );
    }

    /// So the owner sees it when somebody else was faster, with a photo of the code.
    #[tokio::test]
    async fn an_iphone_that_joins_is_on_the_page_with_the_next_look() {
        use iogrid_pass::{decode, encode};
        use ring::{hmac, signature::KeyPair};
        let service = Service::new(true);
        pair(&service);
        let person = Person::opens(&service).await;
        let click = |what| person.clicks(&service, what);
        click(What::Help { on: true }).await.unwrap();
        click(What::LetIn).await.unwrap();
        // The page has the drawing alone, so this takes the text of the next one.
        let code = service.services.help.invite().unwrap();
        assert!(!click(What::Look).await.unwrap()["code"].is_null());

        let parts: Vec<&str> = code.split(':').collect();
        let (mac, secret) = (decode(parts[3]).unwrap(), decode(parts[4]).unwrap());
        let phone = ring::signature::Ed25519KeyPair::from_seed_unchecked(&[7; 32]).unwrap();
        let phone = phone.public_key().as_ref();
        let over = [
            b"iogrid sign-in help 1 join\0",
            parts[2].as_bytes(),
            &mac,
            phone,
        ]
        .concat();
        let proof = hmac::sign(&hmac::Key::new(hmac::HMAC_SHA256, &secret), &over);
        let body =
            serde_json::json!({"v": 1, "phone": encode(phone), "proof": encode(proof.as_ref())});
        let joined = service
            .services
            .help
            .join(parts[2], body.to_string().as_bytes());
        joined.unwrap();
        let now = click(What::Look).await.unwrap();
        assert!(now["code"].is_null(), "the code is gone");
        assert_eq!(now["help"]["phones"][0]["key"], encode(phone));
        assert_eq!(now["help"]["phones"].as_array().unwrap().len(), 1);
    }

    /// Without the secret, after the command, after ten minutes, and when a newer one is open.
    #[tokio::test]
    async fn a_page_counts_as_long_as_its_command() {
        let service = Service::new(true);
        let (answer, _) = service
            .ask(Ask::Services {
                secret: Secret::default(),
            })
            .await;
        let Answer::No(why) = answer else {
            panic!("it is in no account: {answer:?}");
        };
        assert!(why.contains("iogridd connect"), "{why}");
        pair(&service);
        let nobody = |secret: &str, what| {
            let secret = secret.to_owned();
            service.services.click(Click { secret, what })
        };
        let on = || What::Help { on: true };
        for secret in ["", &"0".repeat(64)] {
            assert_eq!(nobody(secret, on()).await, None, "no page is open");
        }
        let short = Ask::Services {
            secret: Secret("0".into()),
        };
        assert!(matches!(service.ask(short).await.0, Answer::No(_)));

        let old = Person::opens(&service).await;
        for secret in ["", &old.secret[1..], &"0".repeat(64)] {
            assert_eq!(nobody(secret, on()).await, None);
        }
        let person = Person::opens(&service).await;
        assert_eq!(
            timeout(SOON, old.command).await.unwrap().unwrap(),
            Answer::Done(0)
        );
        assert_eq!(nobody(&old.secret, on()).await, None, "a newer one is open");
        assert!(!service.services.help.see().on);

        // Looking does not make it longer, a click does.
        let until_when = || service.services.page.lock().as_ref().map(|p| p.until);
        let before = until_when();
        person.clicks(&service, What::Look).await.unwrap();
        assert_eq!(until_when(), before);
        person.clicks(&service, on()).await.unwrap();
        assert!(until_when() > before);
        service.services.page.lock().as_mut().unwrap().until = Instant::now();
        assert_eq!(person.clicks(&service, What::Look).await, None);
        assert_eq!(
            timeout(SOON, person.command).await.unwrap().unwrap(),
            Answer::Done(0)
        );

        let person = Person::opens(&service).await;
        person.command.abort();
        until(|| until_when().is_none()).await;
        assert_eq!(nobody(&person.secret, What::Look).await, None);
    }

    /// Whoever listens in the place of the service while it starts again hears the secret of the page that is open.
    #[tokio::test]
    async fn a_secret_from_before_a_new_start_opens_nothing() {
        let service = Service::new(true);
        pair(&service);
        let before = Person::opens(&service).await;
        before.clicks(&service, What::Look).await.unwrap();
        before.command.abort();
        let service = service.starts_again();
        let now = Person::opens(&service).await;
        for what in [What::Look, What::Help { on: true }, What::LetIn] {
            assert_eq!(before.clicks(&service, what).await, None);
        }
        assert!(!service.services.help.see().on);
        now.clicks(&service, What::Look).await.unwrap();
    }

    #[tokio::test]
    async fn the_command_hears_when_a_reader_is_needed() {
        let service = Service::new(true);
        pair(&service);
        let person = Person::opens(&service).await;
        sleep(Duration::from_millis(700)).await;
        assert_eq!(person.heard.lock().len(), 1, "it is off");
        person.clicks(&service, What::Help { on: true }).await;
        until(|| person.heard.lock().len() == 2).await;
        assert_eq!(person.heard.lock()[1], PUT_READER);

        // It says so only when it had its time, and `status` says the same.
        let words = service.services.words().unwrap();
        assert_eq!(words, "help with signing in: on, no iPhone is let in");
        service
            .services
            .reader
            .is_gone_since(Duration::from_secs(60));
        let now = person.clicks(&service, What::Look).await.unwrap();
        assert_eq!(now["help_needs"], SIGN_IN_ONCE);
        assert!(service.services.words().unwrap().ends_with(SIGN_IN_ONCE));
        let (_, said) = service.ask(Ask::Status).await;
        assert!(said.last().unwrap().ends_with(SIGN_IN_ONCE), "{said:?}");
        person.clicks(&service, What::Help { on: false }).await;
        assert_eq!(service.services.words(), None);
    }

    #[tokio::test]
    async fn other_people_need_a_yes_of_their_own() {
        let service = Service::new(true);
        pair(&service);
        let person = Person::opens(&service).await;
        let click = |what| person.clicks(&service, what);
        let others = |on| click(What::HelpOthers { on });
        let is = |now: &Value| (now["help"]["on"] == true, now["help"]["others"] == true);
        let now = others(true).await.unwrap();
        assert_eq!(is(&now), (false, false));
        assert!(now["wrong"].as_str().unwrap().contains("first"));
        // The first switch is no yes to the second, in no order.
        let now = click(What::Help { on: true }).await.unwrap();
        assert_eq!(is(&now), (true, false));
        let now = others(true).await.unwrap();
        assert_eq!((is(&now), now["wrong"].is_null()), ((true, true), true));
        let (_, said) = service.ask(Ask::Status).await;
        let words = "help with signing in: on for other people too, no iPhone";
        assert!(said.last().unwrap().starts_with(words), "{said:?}");
        // The menu bar app says when that is not what the person has seen there the last time.
        let answer = service.raw("{\"cmd\":\"status\"}\n").await;
        assert!(
            answer.contains(r#""help":true,"help_others":true"#),
            "{answer}"
        );
        assert_eq!(is(&others(false).await.unwrap()), (true, false));
        others(true).await.unwrap();
        click(What::Help { on: false }).await.unwrap();
        let now = click(What::Help { on: true }).await.unwrap();
        assert_eq!(is(&now), (true, false));
    }

    /// macOS is asked in the name of him who installed it, so another administrator cannot say yes for him.
    #[tokio::test]
    async fn another_administrator_can_do_all_but_that() {
        let out = std::process::Command::new("/usr/bin/id").arg("-g").output();
        let group = String::from_utf8(out.unwrap().stdout).unwrap();
        let service = Service::with(false, group.trim().parse().unwrap());
        pair(&service);
        let person = Person::opens(&service).await;
        let now = person.clicks(&service, What::Help { on: true }).await;
        let now = now.unwrap();
        assert!(now["wrong"].as_str().unwrap().contains("installed ioGrid"));
        assert_eq!(
            (&now["help"]["on"], &now["wrong"]),
            (&false.into(), &now["help_cannot"])
        );
        let now = person.clicks(&service, What::Models { on: true }).await;
        assert_eq!(now.unwrap()["models"]["on"], true);
        service.services.help.switch(true).unwrap();
        // The iPhone would get what macOS says in the name of the other one.
        let now = person.clicks(&service, What::LetIn).await.unwrap();
        assert!(now["wrong"].as_str().unwrap().contains("installed ioGrid"));
        assert!(now["code"].is_null() && !service.services.help.see().waits);
        let others = |on| person.clicks(&service, What::HelpOthers { on });
        let now = others(true).await.unwrap();
        assert!(now["wrong"].as_str().unwrap().contains("installed ioGrid"));
        assert_eq!(now["help"]["others"], false);
        // A no is no danger to anybody.
        service.services.help.switch_others(true).unwrap();
        assert_eq!(others(false).await.unwrap()["help"]["others"], false);
        let now = person.clicks(&service, What::Help { on: false }).await;
        assert_eq!(now.unwrap()["help"]["on"], false);
    }

    #[test]
    fn why_a_mac_cannot() {
        let of = |change: fn(&mut Looks)| {
            let mut looks = looks();
            change(&mut looks);
            (why_no_models(&looks), why_no_help(&looks, true))
        };
        assert_eq!(of(|_| {}), (None, None));
        let (models, help) = of(|l| l.apple_chip = false);
        let script = include_str!("../../../../installer/install.sh");
        assert!(script.contains("an Apple chip, and this Mac has none"));
        assert!(models
            .unwrap()
            .ends_with("an Apple chip, and this Mac has none."));
        assert_eq!(help, None, "a Mac with Intel can help");
        let (models, _) = of(|l| l.memory_gb = 7);
        assert!(models
            .unwrap()
            .ends_with("8 GB of memory, and this Mac has 7."));
        let (models, help) = of(|l| l.macos = 14);
        assert!(models.unwrap().contains("macOS 15 or newer") && help.is_some());
        let (models, help) = of(|l| l.macos = 27);
        assert!(models.is_none() && help.unwrap().contains("this Mac has 27"));
        // The installer says the same number.
        for (memory, gb) in [(8, 2), (15, 2), (16, 5), (64, 5)] {
            assert_eq!(run_ai::disk_gb(memory), gb, "{memory}");
        }
        assert!(script.contains("if [ \"$memory\" -lt 16 ]; then echo 2; else echo 5; fi"));
    }

    #[test]
    fn only_the_page_of_this_mac_is_opened() {
        assert!(is_this_page("http://127.0.0.1:7777/services"));
        for other in [
            "",
            "file:///Users/Shared/x.app",
            "https://127.0.0.1:7777/services",
            "http://127.0.0.1:7777@evil.example/services",
            "http://127.0.0.1:/services",
            "http://127.0.0.1:777777/services",
            "http://127.0.0.1:7777/services#",
            "http://127.0.0.1:77\"7/services",
            "http://localhost:7777/services",
        ] {
            assert!(!is_this_page(other), "{other}");
        }
    }

    #[test]
    fn the_secret_is_not_shown_and_the_drawing_is_the_code() {
        let ask = Ask::Services {
            secret: Secret("0123".into()),
        };
        assert_eq!(format!("{ask:?}"), "Services { secret: Secret(hidden) }");
        assert_ne!(Secret::default().0, Secret::default().0);

        let text = "iogrid-help:1:0123456789abcdef0123456789abcdef:key:secret";
        let drawn = Code::new(text).unwrap();
        let code = QrCode::encode_text(text, QrCodeEcc::Medium).unwrap();
        assert_eq!(drawn.size, code.size());
        let mut black = std::collections::HashSet::new();
        for piece in drawn.path.split('z').filter(|p| !p.is_empty()) {
            let (at, long) = piece.strip_prefix('M').unwrap().split_once('h').unwrap();
            let (x, y) = at.split_once(' ').unwrap();
            let (x, y): (i32, i32) = (x.parse().unwrap(), y.parse().unwrap());
            let (long, back) = long.split_once("v1h-").unwrap();
            assert_eq!(long, back);
            black.extend((x..x + long.parse::<i32>().unwrap()).map(|x| (x, y)));
        }
        for y in 0..drawn.size {
            for x in 0..drawn.size {
                assert_eq!(black.contains(&(x, y)), code.get_module(x, y), "{x} {y}");
            }
        }
    }
}
