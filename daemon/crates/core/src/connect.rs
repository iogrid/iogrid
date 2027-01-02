//! Connecting this computer with its owner's account through his browser, without a terminal
//! (docs/adr/0011-a-mac-joins-without-the-terminal.md, and docs/adr/0036 for Linux).
//!
//! The installer, or the icon at the top of the screen, asks for an [`Connector::address`]
//! over the control socket and opens it: a page of the website, and behind the `#` a secret
//! and what this Mac is. The owner signs in, chooses, and presses Connect. Then his browser
//! comes back to `127.0.0.1` with that secret and a pairing token of his account, see
//! [`iogrid_ui_bridge::door`]. So the token gets to the Mac at which he sits, and a link that
//! somebody else has sent him leads nowhere.
//!
//! The same way changes what a connected Mac does for others. Only what comes through here
//! can switch something on: no server of ours can. "Share my internet" needs one click more, on the page that
//! this program shows itself: the website has no say in what stands there.
//!
//! The application on a Mac has the sign-in of the person itself and needs no browser, see [`Connector::join`].

use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering::SeqCst};
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use chrono::Utc;
use iogrid_line::own_devices;
use iogrid_transport::identity::write_private;
use iogrid_ui_bridge::door::{Answer, Door, Order};
use iogrid_ui_bridge::{constant_time_eq, BridgeState};
use iogrid_workload_ios::{Changes, Looks, Platform, RunnerChoice, SwitchOff};
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

use crate::awake::Awake;
use crate::kept::{self, What};
use crate::pair::run_pair;
use crate::renewal::Renewal;
use crate::sharing::{self, Limits, Wish};
use crate::{status, DaemonConfig};

/// So long the secret of an address counts. A Mac that is not connected gets a new one with
/// every click on the icon, so nobody has to hurry.
const COUNTS_FOR: i64 = 30 * 60;
/// The browser gets its answer before this program ends.
const LAST_WORDS: Duration = Duration::from_secs(2);

/// How a sentence about it begins.
const THIS: &str = if cfg!(target_os = "macos") {
    "This Mac"
} else {
    "This computer"
};

/// What the page of this computer says to a browser that it does not wait for.
const NOT_ASKED: &str = if cfg!(target_os = "macos") {
    "This Mac does not wait for that. If the page was open for more than \
    30 minutes, or was used before: click the ioGrid icon at the top of the screen, or run this \
    in the Terminal: iogridd connect. If you came from a link that somebody has sent you: \
    nothing was connected, and he has got nothing."
} else {
    "This computer does not wait for that. If the page was open for more than 30 minutes, or was \
    used before: open ioGrid, then “Earn with this computer”, and press “Connect”. If you came \
    from a link that somebody has sent you: nothing was connected, and he has got nothing."
};

/// In the state folder: see [`Waiting`].
const WAITING: &str = "connect.json";

/// Waits for the browser of the owner.
#[derive(Debug)]
pub struct Connector {
    /// The page asks a Mac other things than the rest.
    mac: bool,
    state_dir: PathBuf,
    renewal: Arc<Renewal>,
    /// Held while the file [`WAITING`] changes.
    waiting: Mutex<()>,
    /// Changes come one after the other: a pairing takes some seconds.
    one: tokio::sync::Mutex<()>,
    /// See [`DaemonConfig::last_switch_off`].
    last_order: AtomicU64,
    awake: Arc<Awake>,
}

/// The secret of the newest address. It is in a file, so that a new start of the program
/// between the page and the click costs the owner nothing. The secret itself is nowhere.
#[derive(Serialize, Deserialize)]
struct Waiting {
    sha256: String,
    /// Seconds since 1970.
    until: i64,
    /// Who has asked for it, on Linux.
    #[serde(default)]
    account: Option<u32>,
}

impl Waiting {
    /// Another account of this computer may have got to know the secret, and would connect the computer with itself.
    /// What root has asked for is shown in a terminal, for whoever reads it there.
    fn is_for(&self, from: Option<u32>) -> bool {
        const ROOT: u32 = 0;
        match self.account {
            None | Some(ROOT) => true,
            asked => from == asked || from == Some(ROOT),
        }
    }
}

fn sha256(secret: &str) -> String {
    let hash = Sha256::digest(secret.as_bytes());
    hash.iter().map(|byte| format!("{byte:02x}")).collect()
}

impl Connector {
    /// `renewal` starts the program again once there is something new.
    pub fn new(config: &DaemonConfig, renewal: Arc<Renewal>) -> Self {
        Self {
            mac: cfg!(any(test, target_os = "macos")),
            state_dir: config.state_dir.clone(),
            renewal,
            waiting: Mutex::new(()),
            one: tokio::sync::Mutex::new(()),
            last_order: AtomicU64::new(config.last_switch_off),
            awake: Arc::new(Awake::new(config.stays_awake())),
        }
    }

    /// The page on the website for this computer, with a new secret. The one before counts no more.
    /// `account`: only an order from there counts.
    pub async fn address(&self, account: Option<u32>) -> anyhow::Result<String> {
        let config = DaemonConfig::read(&self.state_dir)?;
        let looks = match self.mac {
            true => Some(config.ios_settings().looks().await),
            false => None,
        };
        let secret = BridgeState::generate_bearer();
        let address = address(&config, looks.as_ref(), &secret)?;
        let waiting = serde_json::to_vec(&Waiting {
            sha256: sha256(&secret),
            until: Utc::now().timestamp() + COUNTS_FOR,
            account,
        })?;
        let _one = self.waiting.lock();
        write_private(&self.state_dir.join(WAITING), &waiting)?;
        Ok(address)
    }

    /// Whether this computer waits for that secret, from that account. With `take` it counts no more after that.
    fn waits_for(&self, secret: &str, from: Option<u32>, take: bool) -> bool {
        let file = self.state_dir.join(WAITING);
        let _one = self.waiting.lock();
        let waiting = std::fs::read(&file).ok();
        let waiting = waiting.and_then(|w| serde_json::from_slice::<Waiting>(&w).ok());
        let is_it = waiting.is_some_and(|w| {
            // Not longer either, if somebody has set the clock back.
            (1..=COUNTS_FOR).contains(&(w.until - Utc::now().timestamp()))
                && constant_time_eq(&w.sha256, &sha256(secret))
                && w.is_for(from)
        });
        is_it && (!take || std::fs::remove_file(&file).is_ok())
    }

    /// What the person has to read and agree to on the page of this Mac before the order is done. An address can come
    /// from a website alone, so a yes in it is not theirs.
    fn asks(&self, order: &Order) -> Option<Answer> {
        let wish = wish_of(order);
        if order.agreed || !wish.is_a_yes(&self.state_dir) {
            return None;
        }
        let what = if order.share.is_some() {
            "You chose this on the website. It begins only when you say yes here."
        } else {
            "You chose on the website that other people may use more of it. That counts only when you say yes here."
        };
        Some(Answer {
            ok: false,
            words: format!("{what} If it was not you, press No."),
            asks: sharing::means(wish.limits(&self.state_dir)).into(),
            next: String::new(),
        })
    }

    /// Do it. `again`: the program has to start again for that, also when a part failed.
    async fn go(&self, order: &Order, again: &mut bool) -> Result<(), String> {
        let words = |e: anyhow::Error| format!("{THIS} cannot read its settings: {e:#}");
        let mut config = DaemonConfig::read(&self.state_dir).map_err(words)?;
        // Before the token is used up.
        choose(&mut config.clone(), order.iphone, order.android)?;
        if order.wants_something() {
            let iphone = order.iphone == Some(true);
            if let Some(why) = config.ios_settings().why_never(iphone) {
                return Err(format!("{why}. Switch it off and try again."));
            }
        }
        let connects = !order.token.is_empty();
        if connects {
            run_pair(&self.state_dir, &order.token, None, false, false)
                .await
                .map_err(|e| refusal(&e))?;
            *again = true;
            // It has written the identity into the file.
            config = DaemonConfig::read(&self.state_dir).map_err(words)?;
        } else if !status::is_paired(&config) {
            return Err("Your browser has brought no permission of your account.".into());
        }
        let changes = choose(&mut config, order.iphone, order.android)?;
        if let Some(on) = order.awake {
            config.stay_awake(on);
        }
        if changes || order.awake.is_some() {
            config.save().map_err(|e| {
                let but = if connects {
                    " is in your account now, but it"
                } else {
                    ""
                };
                format!("{THIS}{but} could not store what you have chosen: {e:#}")
            })?;
            *again |= changes;
        }
        // These three count at once and need no new start.
        self.awake.says(config.stays_awake());
        if let Some(yes) = order.own {
            own_devices::choose(&self.state_dir, yes)
                .map_err(|e| format!("{THIS} could not store what you have chosen: {e}"))?;
        }
        self.share(wish_of(order)).await
    }

    /// Into the account of which this is a pairing token, for the application on this Mac (docs/adr/0036). The kernel
    /// has said who asks there, and no link of somebody else gets this far: so a Mac of another account moves too. The
    /// error is for the person, and its word for the application if there is one.
    #[cfg(unix)]
    pub(crate) async fn join(&self, token: &str) -> Result<(), (String, Option<&'static str>)> {
        use iogrid_transport::identity::IdentityError::NoAnswer;
        let _one = self.one.lock().await;
        run_pair(&self.state_dir, token, None, true, false)
            .await
            .map_err(|e| {
                let silent = matches!(e.downcast_ref(), Some(NoAnswer(_)));
                (refusal(&e), silent.then_some(crate::control::OFFLINE))
            })?;
        self.start_again();
        Ok(())
    }

    /// ioGrid's AI models on this Mac, for the page on it ([`crate::services`]), and customers' programs on
    /// Linux ([`crate::modules`]). Off counts at once, on when this program has started again, which it does by
    /// itself.
    #[cfg(unix)]
    pub(crate) async fn switch_programs(&self, on: bool) -> Result<(), String> {
        self.switch(|config| config.switch_programs(on)).await
    }

    /// The same for customers' programs beside them.
    #[cfg(unix)]
    pub(crate) async fn switch_programs_of_others(&self, on: bool) -> Result<(), String> {
        // Not without the first one: the page does not show it then.
        self.switch(|config| config.switch_programs_of_others(on && config.programs))
            .await
    }

    #[cfg(unix)]
    async fn switch(&self, choose: impl Fn(&mut DaemonConfig)) -> Result<(), String> {
        let _one = self.one.lock().await;
        let is = |config: &DaemonConfig| (config.programs, config.programs_of_others);
        let change = || {
            let mut config = DaemonConfig::read(&self.state_dir)?;
            let before = is(&config);
            choose(&mut config);
            let new = is(&config) != before;
            if new {
                config.save()?;
                let (programs, of_others) = is(&config);
                tracing::info!(
                    programs,
                    of_others,
                    "the owner has chosen about programs at this Mac"
                );
            }
            // Without an account nothing of it runs, and the browser that brings one finds its door open.
            anyhow::Ok(new && status::is_paired(&config))
        };
        let again =
            change().map_err(|e| format!("{THIS} could not store what you have chosen: {e:#}"))?;
        if again {
            self.start_again();
        }
        Ok(())
    }

    /// Builds and phones, for the window of the application on this Mac ([`crate::services`]); `None`: as it is.
    #[cfg(unix)]
    pub(crate) async fn switch_builds(
        &self,
        iphone: Option<bool>,
        android: Option<bool>,
    ) -> Result<(), String> {
        let _one = self.one.lock().await;
        let mut config = DaemonConfig::read(&self.state_dir)
            .map_err(|e| format!("{THIS} cannot read its settings: {e:#}"))?;
        if iphone == Some(false) && config.ios_runner == RunnerChoice::Native {
            return Err(
                "This Mac builds iPhone apps straight on macOS. It was set up so with IOGRID_IOS_RUNNER=native, and \
                 the same command with IOGRID_IOS_RUNNER=off ends it."
                    .into(),
            );
        }
        if !choose(&mut config, iphone, android)? {
            return Ok(());
        }
        config
            .save()
            .map_err(|e| format!("{THIS} could not store what you have chosen: {e:#}"))?;
        tracing::info!(
            ?iphone,
            ?android,
            "the owner has chosen about builds at this Mac"
        );
        self.awake.says(config.stays_awake());
        if status::is_paired(&config) {
            self.start_again();
        }
        Ok(())
    }

    /// The owner's wish about people of the VPN. It counts at once. Whoever hands in a yes has shown him what it
    /// means ([`sharing::means`]).
    pub(crate) async fn share(&self, wish: Wish) -> Result<(), String> {
        let state_dir = self.state_dir.clone();
        tokio::task::spawn_blocking(move || wish.does(&state_dir, &sharing::System))
            .await
            .unwrap_or_else(|e| Err(format!("{THIS} could not look at its network: {e}")))
    }

    /// Whether this Mac stays awake on its charger. It counts at once: nothing has to start again for that.
    pub(crate) async fn switch_awake(&self, on: bool) -> Result<(), String> {
        let _one = self.one.lock().await;
        let change = || {
            let mut config = DaemonConfig::read(&self.state_dir)?;
            config.stay_awake(on);
            config.save()?;
            anyhow::Ok(config.stays_awake())
        };
        let now =
            change().map_err(|e| format!("{THIS} could not store what you have chosen: {e:#}"))?;
        tracing::info!(on, "the owner has chosen whether this Mac stays awake");
        self.awake.says(now);
        Ok(())
    }

    /// Whether visitors of a demo may connect straight to this Mac. The next phone reads it in the settings.
    #[cfg(unix)]
    pub(crate) async fn switch_demo_direct(&self, on: bool) -> Result<(), String> {
        let _one = self.one.lock().await;
        let change = || {
            let mut config = DaemonConfig::read(&self.state_dir)?;
            config.demo_direct = on;
            config.save()
        };
        change().map_err(|e| format!("{THIS} could not store what you have chosen: {e:#}"))?;
        tracing::info!(on, "the owner has chosen whether visitors connect straight");
        Ok(())
    }

    pub(crate) fn awake(&self) -> &Arc<Awake> {
        &self.awake
    }

    /// The browser hears first how it went.
    fn start_again(&self) {
        let renewal = self.renewal.clone();
        tokio::spawn(async move {
            tokio::time::sleep(LAST_WORDS).await;
            renewal.ask();
        });
    }

    /// Holds up all that wants to change the settings.
    #[cfg(test)]
    pub(crate) async fn is_busy(&self) -> tokio::sync::MutexGuard<'_, ()> {
        self.one.lock().await
    }

    /// The question of [`crate::services`] has its answer, and does not come again.
    #[cfg(unix)]
    pub(crate) async fn was_asked(&self) -> Result<(), String> {
        let _one = self.one.lock().await;
        let keep = || {
            let mut config = DaemonConfig::read(&self.state_dir)?;
            config.asked_about_models = true;
            config.save()
        };
        keep().map_err(|e| format!("{THIS} could not store what you have chosen: {e:#}"))
    }

    /// Put into the settings what the owner has switched off on the website, and say whether
    /// that is something new.
    fn put_off(&self, off: SwitchOff) -> anyhow::Result<bool> {
        let mut config = DaemonConfig::read(&self.state_dir)?;
        let is_off = |yes: bool| yes.then_some(false);
        let changes = choose(&mut config, is_off(off.iphone), is_off(off.android))
            .map_err(anyhow::Error::msg)?;
        // It needs no new start, see `crate::unshare_when_he_says`.
        config.share_connection &= !off.connection;
        config.last_switch_off = off.order;
        config.save()?;
        self.last_order.store(off.order, SeqCst);
        Ok(changes)
    }

    /// After a start: delete what belongs to nothing that is on. What fails is tried again
    /// with the next start.
    pub async fn give_space_back(&self) {
        let kept = async {
            let is = |c: &DaemonConfig| (c.ios_runner, c.android_builds, c.programs_of_others);
            // A yes that comes now waits, else its tools could go with those of before.
            let _one = self.one.lock().await;
            let config = DaemonConfig::read(&self.state_dir)?;
            let stays = |platform| match platform {
                Platform::Ios => kept::spares(&self.state_dir, What::Iphone),
                Platform::Android => kept::spares(&self.state_dir, What::Android),
            };
            let settings = config.ios_settings();
            iogrid_workload_ios::give_space_back(config.ios_runner, &settings, stays)
                .await
                .map_err(anyhow::Error::msg)?;
            let mut now = DaemonConfig::read(&self.state_dir)?;
            // Else there is more to do, after the next start.
            if is(&now) == is(&config) {
                now.give_space_back = false;
                now.save()?;
            }
            anyhow::Ok(())
        };
        if let Err(e) = kept.await {
            tracing::warn!("the space of what is switched off is not free yet: {e:#}");
        }
    }
}

impl Changes for Connector {
    fn why_none(&self) -> Option<String> {
        self.renewal.why_none()
    }

    fn moves(&self) -> bool {
        self.renewal.moves()
    }

    fn last_order(&self) -> u64 {
        self.last_order.load(SeqCst)
    }

    fn switch_off(&self, off: SwitchOff) {
        // Something else changes now: the service says it again in ten seconds.
        let Ok(_one) = self.one.try_lock() else {
            return;
        };
        if off.order <= self.last_order() {
            return;
        }
        match self.put_off(off) {
            Ok(changes) => {
                tracing::info!(
                    ?off,
                    changes,
                    "the owner has switched this off on the website"
                );
                if changes {
                    self.renewal.ask();
                }
            }
            Err(e) => tracing::error!("not switched off yet, it tries again: {e:#}"),
        }
    }
}

/// Put the switches of the page into the settings, and say whether something is new. What the
/// owner has set himself in another way stays as it is.
fn choose(
    config: &mut DaemonConfig,
    iphone: Option<bool>,
    android: Option<bool>,
) -> Result<bool, String> {
    let before = (config.ios_runner, config.android_builds);
    let own = config.ios_runner == RunnerChoice::Native;
    match iphone {
        Some(_) if own => {}
        Some(true) => config.ios_runner = RunnerChoice::Tart,
        Some(false) => config.ios_runner = RunnerChoice::Off,
        None => {}
    }
    match android {
        Some(true) if own => {
            return Err(
                "This Mac builds iPhone apps straight on macOS (IOGRID_IOS_RUNNER=native), and \
                 Android needs the other way. Switch Android off and try again."
                    .into(),
            );
        }
        Some(yes) => config.android_builds = yes,
        None => {}
    }
    let less = before.0 != RunnerChoice::Off && config.ios_runner == RunnerChoice::Off
        || before.1 && !config.android_builds;
    config.give_space_back |= less;
    Ok(before != (config.ios_runner, config.android_builds))
}

fn wish_of(order: &Order) -> Wish {
    Wish {
        share: order.share,
        mbits: order.mbits,
        month_gb: order.gb,
        guests: None,
    }
}

/// Why the server did not connect this computer, for somebody who sees no terminal.
fn refusal(e: &anyhow::Error) -> String {
    use iogrid_transport::identity::IdentityError::{NoAnswer, Refused};
    match e.downcast_ref() {
        Some(Refused {
            status: 409,
            reason,
            ..
        }) if cfg!(target_os = "linux") => format!(
            "ioGrid refused: {reason}. Nothing was changed. To move it to your account, take \
             everything for earning away in ioGrid, and add it again."
        ),
        Some(Refused {
            status: 409,
            reason,
            ..
        }) => format!(
            "ioGrid refused: {reason}. Nothing was changed. The command on the page “Add a \
             machine”, with IOGRID_CHANGE_ACCOUNT=1 in front, moves it to your account."
        ),
        Some(Refused { reason, .. }) => format!("ioGrid refused: {reason}."),
        Some(NoAnswer(_)) => format!(
            "ioGrid did not answer. {THIS} may have no internet now. Look at that, and try again: \
             nothing gets lost by that."
        ),
        _ => format!("It did not work: {e:#}"),
    }
}

#[async_trait]
impl Door for Connector {
    async fn connect(&self, order: Order) -> Answer {
        let question = self.asks(&order);
        // The answer to a question comes with the same secret.
        if !self.waits_for(&order.secret, order.from, question.is_none()) {
            return Answer {
                ok: false,
                words: NOT_ASKED.into(),
                asks: Vec::new(),
                next: String::new(),
            };
        }
        if let Some(question) = question {
            return question;
        }
        let _one = self.one.lock().await;
        let mut again = false;
        let done = self.go(&order, &mut again).await;
        if again {
            self.start_again();
        }
        match done {
            Ok(()) => {
                tracing::info!(?order, "the owner has chosen in his browser");
                Answer {
                    ok: true,
                    words: "Your browser goes back to ioGrid now.".into(),
                    asks: Vec::new(),
                    next: website(&self.state_dir).unwrap_or_default() + "/connect#connected",
                }
            }
            Err(why) => {
                tracing::warn!(why, "the browser did not connect this computer");
                Answer {
                    ok: false,
                    words: why,
                    asks: Vec::new(),
                    next: self.address(order.from).await.unwrap_or_default(),
                }
            }
        }
    }
}

fn website(state_dir: &std::path::Path) -> anyhow::Result<String> {
    let config = DaemonConfig::read(state_dir)?;
    Ok(config.web_url.trim_end_matches('/').to_string())
}

/// `v` changes when a page of today could not read it any more. There are numbers and fixed
/// words in it, and the name of this computer, so that a link of somebody else can tell nothing.
/// `looks` are those of a Mac.
fn address(config: &DaemonConfig, looks: Option<&Looks>, secret: &str) -> anyhow::Result<String> {
    let mut page =
        reqwest::Url::parse(&format!("{}/connect", config.web_url.trim_end_matches('/')))?;
    let mut facts = vec![("v", "1".to_string()), ("s", secret.into())];
    facts.extend(match looks {
        Some(looks) => of_a_mac(config, looks),
        None => of_this_computer(config),
    });
    let mut part = page.clone();
    part.query_pairs_mut().extend_pairs(facts);
    page.set_fragment(part.query());
    Ok(page.into())
}

fn on_off(on: bool) -> String {
    if on { "on" } else { "off" }.into()
}

/// For a page that only connects: the parts are switched in the application on this computer.
fn of_this_computer(config: &DaemonConfig) -> Vec<(&'static str, String)> {
    let host = crate::host::HostFacts::read();
    let mut facts = vec![
        ("system", host.platform),
        ("name", iogrid_transport::identity::local_display_name()),
        // A computer with 16 GB reports a little less.
        ("memory", host.total_memory_mib.div_ceil(1024).to_string()),
        ("cpus", host.cpu_logical_cores.to_string()),
        ("programs", on_off(config.programs)),
    ];
    if status::is_paired(config) {
        facts.push(("machine", config.provider_id.clone()));
    }
    facts
}

fn of_a_mac(config: &DaemonConfig, looks: &Looks) -> Vec<(&'static str, String)> {
    let yes_no = |yes: bool| if yes { "1" } else { "0" }.to_string();
    let mut facts = vec![
        ("name", iogrid_transport::identity::local_display_name()),
        ("apple", yes_no(looks.apple_chip)),
        ("macos", looks.macos.to_string()),
        ("memory", looks.memory_gb.to_string()),
        ("cpus", looks.cpus.to_string()),
        ("xcode", yes_no(looks.xcode)),
        (
            "iphone",
            match config.ios_runner {
                RunnerChoice::Native => "own".into(),
                choice => on_off(choice == RunnerChoice::Tart),
            },
        ),
        ("android", on_off(config.android_builds)),
    ];
    if let Some(free) = looks.free_gb {
        facts.push(("free", free.to_string()));
    }
    if status::is_paired(config) {
        facts.push(("machine", config.provider_id.clone()));
    }
    // A program that says nothing here takes no Mac below 16 GB, for phones neither.
    if looks.only_phones {
        facts.push(("only", "phones".into()));
    }
    // "Share my internet" and the person's own phone. A page that finds nothing here must not
    // send a word about it: a program of before refuses the whole order then.
    let limits = Limits::read(&config.state_dir);
    facts.push(("share", on_off(sharing::chosen(&config.state_dir))));
    facts.push(("mbits", limits.mbits.to_string()));
    facts.push(("gb", limits.month_gb.to_string()));
    if sharing::asks_again(&config.state_dir) {
        facts.push(("again", "share".into()));
    }
    let own = own_devices::chosen(&config.state_dir);
    facts.push(("own", on_off(own)));
    // The same with this one. Whoever has said nothing has a Mac that stays awake when it takes builds.
    facts.push(("awake", on_off(config.stays_awake() != Some(false))));
    facts
}

#[cfg(test)]
mod tests {
    use super::*;
    use base64::{engine::general_purpose::URL_SAFE_NO_PAD, Engine as _};
    use iogrid_transport::identity::{IdentityBundle, IdentityError};

    impl Connector {
        fn take(&self, secret: &str, from: Option<u32>) -> bool {
            self.waits_for(secret, from, true)
        }
    }

    fn looks() -> Looks {
        Looks {
            apple_chip: true,
            macos: 26,
            memory_gb: 16,
            cpus: 10,
            free_gb: Some(212),
            xcode: false,
            only_phones: false,
        }
    }

    fn order(secret: &str, token: &str) -> Order {
        Order {
            secret: secret.into(),
            token: token.into(),
            iphone: None,
            android: None,
            own: None,
            awake: None,
            share: None,
            mbits: None,
            gb: None,
            agreed: false,
            from: None,
        }
    }

    fn connector(config: &DaemonConfig) -> (Connector, Arc<Renewal>) {
        config.save().unwrap();
        let renewal = Arc::new(Renewal::new(Arc::default()));
        (Connector::new(config, renewal.clone()), renewal)
    }

    fn config(dir: &tempfile::TempDir) -> DaemonConfig {
        DaemonConfig {
            state_dir: dir.path().into(),
            web_url: "https://web.example/".into(),
            // Nobody listens there.
            coordinator_url: "http://127.0.0.1:9".into(),
            ..DaemonConfig::default()
        }
    }

    fn secret_in(address: &str) -> String {
        let part = address.split_once('#').unwrap().1;
        let its = part.split('&').find_map(|p| p.strip_prefix("s="));
        its.unwrap().to_string()
    }

    #[test]
    fn the_address_tells_the_page_what_this_mac_is() {
        let dir = tempfile::tempdir().unwrap();
        let mut config = config(&dir);
        let text = address(&config, Some(&looks()), "abc").unwrap();
        let (page, part) = text.split_once('#').unwrap();
        // Before the # it is the same for everybody, because a server and its log see that.
        assert_eq!(page, "https://web.example/connect");
        assert!(part.starts_with("v=1&s=abc&name="), "{part}");
        assert!(
            part.ends_with(
                "&apple=1&macos=26&memory=16&cpus=10&xcode=0&iphone=off&android=off&free=212&share=off&mbits=20&gb=100&own=off&awake=on"
            ),
            "{part}"
        );
        // Whatever this machine is called, the address stays one word for the shell and for
        // AppleScript.
        assert!(!text.contains(|c: char| c.is_whitespace() || "\"'\\`$".contains(c)));

        let small = Looks {
            memory_gb: 8,
            only_phones: true,
            ..looks()
        };
        let text = address(&config, Some(&small), "abc").unwrap();
        assert!(text.contains("&memory=8&"), "{text}");
        assert!(text.contains("&free=212&only=phones&share=off&"), "{text}");

        config.ios_runner = RunnerChoice::Native;
        config.android_builds = true;
        let text = address(&config, Some(&looks()), "abc").unwrap();
        assert!(text.contains("&iphone=own&android=on&"), "{text}");
        assert!(!text.contains("machine="));
    }

    #[tokio::test]
    async fn a_computer_that_is_no_mac_only_connects() {
        let dir = tempfile::tempdir().unwrap();
        let (mut connector, renewal) = connector(&DaemonConfig {
            programs: true,
            ..config(&dir)
        });
        connector.mac = false;
        let text = connector.address(None).await.unwrap();
        let (page, part) = text.split_once('#').unwrap();
        assert_eq!(page, "https://web.example/connect");
        let system = format!("&system={}&name=", std::env::consts::OS);
        assert!(
            part.starts_with("v=1&s=") && part.contains(&system),
            "{part}"
        );
        assert!(part.ends_with("&programs=on"), "{part}");
        for of_a_mac in ["apple=", "iphone=", "android=", "awake=", "machine="] {
            assert!(!part.contains(of_a_mac), "{part}");
        }
        // The same secret, and the same one time.
        let answer = connector.connect(order(&secret_in(&text), "")).await;
        assert!(!answer.ok && answer.words.contains("no permission"));
        assert!(!connector.take(&secret_in(&text), None) && !renewal.is_due());
    }

    /// The browser of the person is on its way to it already.
    #[cfg(unix)] // as switch_programs is
    #[tokio::test(start_paused = true)]
    async fn a_yes_without_an_account_starts_nothing_again() {
        for (is_connected, dir) in [false, true].map(|is| (is, tempfile::tempdir().unwrap())) {
            let (connector, renewal) = match is_connected {
                true => connected(&dir),
                false => connector(&config(&dir)),
            };
            connector.switch_programs(true).await.unwrap();
            assert!(DaemonConfig::read(dir.path()).unwrap().programs);
            tokio::time::sleep(LAST_WORDS * 2).await;
            assert_eq!(renewal.is_due(), is_connected);
        }
    }

    #[test]
    fn the_page_changes_only_what_it_was_asked_for() {
        use RunnerChoice::{Native, Off, Tart};
        let of = |ios_runner, android_builds| DaemonConfig {
            ios_runner,
            android_builds,
            ..DaemonConfig::default()
        };
        for (before, iphone, android, after, new) in [
            ((Off, false), None, None, (Off, false), false),
            ((Off, false), Some(true), Some(false), (Tart, false), true),
            ((Off, false), Some(false), Some(true), (Off, true), true),
            ((Tart, true), Some(true), Some(true), (Tart, true), false),
            ((Tart, true), Some(false), None, (Off, true), true),
            // His own way stays, whatever the page says.
            (
                (Native, false),
                Some(true),
                Some(false),
                (Native, false),
                false,
            ),
            ((Native, false), Some(false), None, (Native, false), false),
        ] {
            let mut config = of(before.0, before.1);
            let done = choose(&mut config, iphone, android);
            assert_eq!(done, Ok(new), "{before:?} {iphone:?} {android:?}");
            assert_eq!((config.ios_runner, config.android_builds), after);
            // He gets the space of what goes off, and only of that.
            let off = before.0 == Tart && after.0 == Off || before.1 && !after.1;
            assert_eq!(config.give_space_back, off, "{before:?} {after:?}");
        }
        let mut config = of(Native, false);
        let why = choose(&mut config, None, Some(true)).unwrap_err();
        assert!(why.contains("native") && !config.android_builds, "{why}");
    }

    /// So many seconds later. The clock of the machine stays as it is.
    fn wait_for(dir: &tempfile::TempDir, seconds: i64) {
        let file = dir.path().join(WAITING);
        let text = std::fs::read_to_string(&file).unwrap();
        let mut waiting: Waiting = serde_json::from_str(&text).unwrap();
        waiting.until -= seconds;
        std::fs::write(&file, serde_json::to_vec(&waiting).unwrap()).unwrap();
    }

    #[tokio::test]
    async fn a_secret_counts_once_and_for_half_an_hour() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, _) = connector(&config(&dir));
        assert!(!connector.take("", None), "nobody has asked yet");
        let secret = secret_in(&connector.address(None).await.unwrap());
        assert_eq!(secret.len(), 64);
        assert!(!connector.take(&secret[1..], None) && !connector.take("", None));
        // Somebody who guesses takes the place of nobody.
        assert!(connector.take(&secret, None));
        assert!(!connector.take(&secret, None));

        let old = secret_in(&connector.address(None).await.unwrap());
        let new = secret_in(&connector.address(None).await.unwrap());
        assert!(!connector.take(&old, None), "a newer page is open");
        wait_for(&dir, COUNTS_FOR - 60);
        assert!(connector.take(&new, None));
        for too_long in [COUNTS_FOR, -60] {
            let late = secret_in(&connector.address(None).await.unwrap());
            wait_for(&dir, too_long);
            assert!(!connector.take(&late, None), "{too_long}");
        }
        // Next week there is a new one.
        let next = secret_in(&connector.address(None).await.unwrap());
        assert!(connector.take(&next, None));
    }

    /// Every account of a Linux computer can read what another one starts a browser with.
    #[tokio::test]
    async fn a_secret_counts_only_from_the_account_that_has_asked() {
        const ANN: u32 = 1001;
        const BOB: u32 = 1002;
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connector(&config(&dir));
        let secret = secret_in(&connector.address(Some(ANN)).await.unwrap());
        for from in [Some(BOB), None] {
            let order = Order {
                from,
                ..order(&secret, "his token")
            };
            let answer = connector.connect(order).await;
            assert!(!answer.ok && answer.next.is_empty(), "{answer:?}");
            assert!(answer.words.contains("nothing was connected"));
        }
        // That has not used it up, and the address for her next try is hers alone too.
        let order = Order {
            from: Some(ANN),
            ..order(&secret, "")
        };
        let answer = connector.connect(order).await;
        assert!(answer.words.contains("no permission"), "{answer:?}");
        let next = secret_in(&answer.next);
        assert!(!connector.take(&next, Some(BOB)) && connector.take(&next, Some(ANN)));
        // What root has asked for stands in a terminal, for whoever reads it there.
        for (asked, brings) in [(ANN, 0), (0, ANN)] {
            let secret = secret_in(&connector.address(Some(asked)).await.unwrap());
            assert!(connector.take(&secret, Some(brings)), "{asked} {brings}");
        }
        assert!(!dir.path().join("key.pem").exists() && !renewal.is_due());
    }

    // macOS has restarted, or a new version was installed, while the page was open.
    #[tokio::test]
    async fn a_secret_outlives_the_program() {
        let dir = tempfile::tempdir().unwrap();
        let (first, renewal) = connector(&config(&dir));
        let secret = secret_in(&first.address(None).await.unwrap());
        drop(first);
        let on_disk = std::fs::read_to_string(dir.path().join(WAITING)).unwrap();
        assert!(!on_disk.contains(&secret));
        let next = Connector::new(&config(&dir), renewal);
        assert!(next.take(&secret, None) && !next.take(&secret, None));
    }

    #[tokio::test]
    async fn somebody_elses_link_connects_nothing() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connector(&config(&dir));
        connector.address(None).await.unwrap();
        let answer = connector.connect(order(&"0".repeat(64), "token")).await;
        assert!(!answer.ok && answer.next.is_empty());
        assert!(answer.words.contains("nothing was connected"));
        assert!(!dir.path().join("key.pem").exists() && !renewal.is_due());
    }

    #[tokio::test]
    async fn after_a_failure_the_person_tries_again() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connector(&config(&dir));
        let first = secret_in(&connector.address(None).await.unwrap());
        // Without a permission of an account it stays as it is.
        let answer = connector.connect(order(&first, "")).await;
        assert!(!answer.ok && answer.words.contains("no permission"));
        let second = secret_in(&answer.next);
        assert_ne!(first, second);
        // This program asks nobody whether an iPhone runs on the machine of this test.
        let mut impossible = order(&second, "token");
        impossible.iphone = Some(true);
        let answer = connector.connect(impossible).await;
        assert!(
            !answer.ok && answer.words.contains("Switch it off"),
            "{answer:?}"
        );
        assert!(!dir.path().join("key.pem").exists(), "the token is unused");
        let third = secret_in(&answer.next);
        assert!(connector.take(&third, None) && !renewal.is_due());
    }

    /// A Mac that is in an account already.
    fn connected(dir: &tempfile::TempDir) -> (Connector, Arc<Renewal>) {
        let pem = |kind| format!("-----BEGIN {kind}-----\nx\n-----END {kind}-----\n");
        let paired = IdentityBundle {
            cert_pem: pem("CERTIFICATE").into_bytes(),
            key_pem: pem("PRIVATE KEY").into_bytes(),
        };
        paired.save(dir.path()).unwrap();
        connector(&DaemonConfig {
            provider_id: "a-machine".into(),
            ..config(dir)
        })
    }

    #[tokio::test]
    async fn he_says_no_to_staying_awake_where_he_switches_builds_on() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connected(&dir);
        let says = || DaemonConfig::read(dir.path()).unwrap().stays_awake();
        for (word, now, page) in [
            // Not said is no "no", and the page leaves it so.
            (None, None, "&awake=on"),
            (Some(false), Some(false), "&awake=off"),
            (None, Some(false), "&awake=off"),
            (Some(true), Some(true), "&awake=on"),
        ] {
            let secret = secret_in(&connector.address(None).await.unwrap());
            let answer = connector.connect(Order {
                awake: word,
                ..order(&secret, "")
            });
            let answer = answer.await;
            assert!(answer.ok, "{answer:?}");
            assert_eq!(says(), now, "{word:?}");
            assert_eq!(connector.awake().may_sleep(), now == Some(false));
            assert!(connector.address(None).await.unwrap().ends_with(page));
        }
        assert!(!renewal.is_due(), "nothing has to start again");
    }

    #[tokio::test]
    async fn the_own_phone_goes_out_from_the_click_on() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connected(&dir);
        for yes in [true, false] {
            let secret = secret_in(&connector.address(None).await.unwrap());
            let answer = connector.connect(Order {
                own: Some(yes),
                ..order(&secret, "")
            });
            let answer = answer.await;
            assert!(answer.ok, "{answer:?}");
            assert_eq!(own_devices::chosen(dir.path()), yes);
            let page = connector.address(None).await.unwrap();
            assert!(page.contains(if yes { "&own=on&" } else { "&own=off&" }));
            // Whoever says nothing about it changes nothing.
            let answer = connector.connect(order(&secret_in(&page), "")).await;
            assert!(answer.ok && own_devices::chosen(dir.path()) == yes);
        }
        assert!(!renewal.is_due(), "nothing has to start again");
    }

    /// Yes needs a home whose router this computer recognises, and where the test runs there may be none.
    #[tokio::test]
    async fn the_internet_is_shared_from_the_click_on_or_the_page_says_why_not() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connected(&dir);
        let says = async |share, mbits, gb| {
            let secret = secret_in(&connector.address(None).await.unwrap());
            let order = Order {
                share,
                mbits,
                gb,
                agreed: true,
                ..order(&secret, "")
            };
            let answer = connector.connect(order).await;
            (answer, connector.address(None).await.unwrap())
        };
        let (answer, page) = says(Some(true), Some(50), Some(300)).await;
        let on = sharing::chosen(dir.path());
        assert_eq!(answer.ok, on, "{answer:?}");
        let word = if on { "on" } else { "off" };
        assert!(
            page.contains(&format!("&share={word}&mbits=50&gb=300&")),
            "{page}"
        );
        assert!(!page.contains("again="), "{page}");
        // Whoever says nothing about it changes nothing.
        let (answer, same) = says(None, None, None).await;
        assert!(answer.ok && same.contains(&format!("&share={word}&mbits=50&gb=300&")));
        let (answer, _) = says(Some(true), Some(0), None).await;
        assert!(!answer.ok && answer.words.contains("1 to 1000 Mbit/s"));
        let (answer, page) = says(Some(false), None, Some(5)).await;
        assert!(answer.ok && page.contains("&share=off&mbits=50&gb=5&"));
        assert!(!sharing::chosen(dir.path()) && !renewal.is_due());
        // A yes of 0.1.24, until he chooses.
        std::fs::write(dir.path().join("share-internet-asks-again"), "").unwrap();
        let page = connector.address(None).await.unwrap();
        assert!(
            page.contains("&share=off&mbits=50&gb=5&again=share&"),
            "{page}"
        );
    }

    /// Whoever writes the address, or has the owner's sign-in there, gets no further than this question.
    #[tokio::test]
    async fn a_yes_of_the_website_is_asked_here_again_with_what_it_means() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, _) = connected(&dir);
        let yes = |secret: &str| Order {
            share: Some(true),
            mbits: Some(50),
            gb: Some(300),
            own: Some(true),
            ..order(secret, "")
        };
        let secret = secret_in(&connector.address(None).await.unwrap());
        let answer = connector.connect(yes(&"0".repeat(64))).await;
        assert!(answer.words == NOT_ASKED && answer.asks.is_empty());
        let with = |mbits, month_gb| {
            sharing::means(Limits {
                mbits,
                month_gb,
                ..Limits::default()
            })
        };
        // Once more when somebody has closed the page.
        for _ in 0..2 {
            let answer = connector.connect(yes(&secret)).await;
            assert!(!answer.ok && answer.next.is_empty(), "{answer:?}");
            assert_eq!(answer.asks, with(50, 300));
            assert!(!sharing::chosen(dir.path()) && !own_devices::chosen(dir.path()));
            assert_eq!(Limits::read(dir.path()), Limits::default());
        }
        // The page leaves that part out after a no, and the rest is done.
        let no = Order {
            own: Some(true),
            ..order(&secret, "")
        };
        let answer = connector.connect(no).await;
        assert!(answer.ok && answer.asks.is_empty(), "{answer:?}");
        assert!(!sharing::chosen(dir.path()) && own_devices::chosen(dir.path()));

        // They have said yes to 20 Mbit/s and 100 GB. Less needs no question.
        sharing::yes(dir.path(), &sharing::tests::AtHome).unwrap();
        for (mbits, gb, asks) in [
            (Some(21), None, Some(with(21, 100))),
            (Some(5), Some(101), Some(with(5, 101))),
            (Some(20), Some(100), None),
            (Some(5), Some(7), None),
        ] {
            let secret = secret_in(&connector.address(None).await.unwrap());
            let order = Order {
                mbits,
                gb,
                ..order(&secret, "")
            };
            let answer = connector.connect(order).await;
            assert_eq!(answer.ok, asks.is_none(), "{answer:?}");
            assert_eq!(answer.asks, asks.map(Vec::from).unwrap_or_default());
        }
        let now = Limits::read(dir.path());
        assert!(now.mbits == 5 && now.month_gb == 7 && sharing::chosen(dir.path()));
    }

    #[tokio::test]
    async fn the_website_only_switches_off_and_each_order_counts_once() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connector(&DaemonConfig {
            ios_runner: RunnerChoice::Tart,
            android_builds: true,
            last_switch_off: 4,
            ..config(&dir)
        });
        let read = || DaemonConfig::read(dir.path()).unwrap();
        let off = |order, iphone, android| SwitchOff {
            order,
            iphone,
            android,
            connection: false,
        };
        assert_eq!((connector.last_order(), connector.moves()), (4, false));
        // An old one: he has switched it on again since.
        connector.switch_off(off(4, true, true));
        assert!(read().android_builds && !renewal.is_due());
        // While somebody connects this Mac it waits for the next answer.
        let busy = connector.one.lock().await;
        connector.switch_off(off(5, true, false));
        assert_eq!(connector.last_order(), 4);
        drop(busy);
        connector.switch_off(off(5, true, false));
        let now = read();
        assert_eq!(
            (now.ios_runner, now.android_builds),
            (RunnerChoice::Off, true)
        );
        assert!(now.give_space_back && now.last_switch_off == 5);
        assert!(connector.last_order() == 5 && connector.moves() && renewal.is_due());

        // What is off already needs no new start, and it is told that it has heard it.
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = self::connector(&DaemonConfig {
            share_connection: true,
            ..config(&dir)
        });
        let shares = || DaemonConfig::read(dir.path()).unwrap().share_connection;
        connector.switch_off(off(1, true, true));
        assert!(connector.last_order() == 1 && !renewal.is_due() && shares());
        // His connection too: the program sees that in the settings.
        connector.switch_off(SwitchOff {
            connection: true,
            ..off(2, false, false)
        });
        assert!(connector.last_order() == 2 && !renewal.is_due() && !shares());
    }

    #[tokio::test]
    async fn the_space_is_given_back_once() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, _) = connector(&DaemonConfig {
            give_space_back: true,
            ..config(&dir)
        });
        connector.give_space_back().await;
        assert!(!DaemonConfig::read(dir.path()).unwrap().give_space_back);
    }

    #[cfg(unix)] // as join is
    #[tokio::test]
    async fn the_application_moves_a_mac_of_another_account() {
        let dir = tempfile::tempdir().unwrap();
        let (connector, renewal) = connector(&DaemonConfig {
            coordinator_url: crate::pair::tests::service().await,
            provider_id: "of-before".into(),
            account: "be…@example.com".into(),
            ..config(&dir)
        });
        own_devices::choose(dir.path(), true).unwrap();
        // What is refused changes nothing.
        let (words, why) = connector.join("bad").await.unwrap_err();
        assert!(words.contains("not valid") && why.is_none(), "{words}");
        let read = || DaemonConfig::read(dir.path()).unwrap();
        assert_eq!(read().provider_id, "of-before");
        assert!(own_devices::chosen(dir.path()));
        let token = format!("good.{}", URL_SAFE_NO_PAD.encode("ne…@example.com"));
        connector.join(&token).await.unwrap();
        assert_eq!(read().account, "ne…@example.com");
        // The one before has said yes to that, for devices of his own.
        assert!(!own_devices::chosen(dir.path()));
        // A yes of the new one stays when he signs in once more.
        own_devices::choose(dir.path(), true).unwrap();
        connector.join(&token).await.unwrap();
        assert!(own_devices::chosen(dir.path()));
        tokio::time::sleep(LAST_WORDS * 2).await;
        assert!(renewal.is_due(), "it starts again as this machine");
    }

    #[test]
    fn a_refusal_names_no_option_of_the_command() {
        let refused = |status, reason: &str| {
            anyhow::Error::new(IdentityError::Refused {
                status,
                reason: reason.into(),
                after_silence: false,
            })
        };
        let words = refusal(&refused(409, "this machine is in another account"));
        let way = if cfg!(target_os = "linux") {
            "take everything for earning away"
        } else {
            "IOGRID_CHANGE_ACCOUNT=1"
        };
        assert!(
            words.contains(way) && !words.contains("--change"),
            "{words}"
        );
        let words = refusal(&refused(412, "this machine was suspended"));
        assert_eq!(words, "ioGrid refused: this machine was suspended.");
        let words = refusal(&IdentityError::NoAnswer("x".into()).into());
        assert!(words.contains("try again"));
    }
}
