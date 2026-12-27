//! Customers' programs on this computer (docs/adr/0014): the owner's yes, and who runs them.
//!
//! `programs` in the settings is false until the owner has said yes, and a yes to builds is none to these.
//! The place that locks a program in is a service of root of its own (`iogridd place-host`); this program
//! asks it over a socket and keeps no rights. That is Linux; on a Mac the place is a virtual machine, and
//! ioGrid's own programs for AI run beside it (`crate::run_ai`).
#![cfg_attr(not(target_os = "linux"), allow(dead_code))]

use std::path::Path;
use std::sync::atomic::{AtomicBool, Ordering::Relaxed};
use std::time::Duration;

use iogrid_workload_program::worker::Allowed;

use crate::capability_report::{Card, Programs};
use crate::renewal::Renewal;
use crate::DaemonConfig;

/// How often the settings are looked at. Off counts at once.
const LOOK: Duration = Duration::from_secs(1);

/// What the owner reads where there is no place for programs yet.
const NOT_HERE: &str = "not on this system yet";

/// Whether this computer takes programs: the owner's yes, and a system with a place for them.
pub fn is_on(config: &DaemonConfig) -> bool {
    config.programs
        && cfg!(any(
            target_os = "linux",
            all(target_os = "macos", target_arch = "aarch64")
        ))
}

/// What the owner reads before anything is known; empty without his yes.
pub(crate) fn first_words(config: &DaemonConfig) -> String {
    match (config.programs, is_on(config)) {
        (false, _) => String::new(),
        (true, false) => NOT_HERE.into(),
        (true, true) => "not asked for any yet".into(),
    }
}

/// What the owner allows at this moment. A program can stay for months, so unlike a build it ends when he
/// pauses his computer, and its copy goes on elsewhere.
pub(crate) fn allowed(
    yes: bool,
    paused: Option<String>,
    renewal: &Renewal,
    internet: bool,
) -> Allowed {
    let off = (!yes).then(|| "you have switched programs off".to_string());
    Allowed {
        nothing_at_all: off.is_some() || paused.is_some() || renewal.moves(),
        nothing_new: off.or(paused).or_else(|| renewal.why_none()),
        internet,
    }
}

/// True until the owner switches programs off. Also when his settings cannot be read, if that is no moment in
/// which somebody writes them.
pub(crate) async fn watch_the_yes(state_dir: &Path, yes: &AtomicBool) {
    let mut unreadable = 0;
    while unreadable < 3 {
        tokio::time::sleep(LOOK).await;
        match DaemonConfig::read(state_dir) {
            Ok(config) if config.programs => unreadable = 0,
            Ok(_) => break,
            Err(_) => unreadable += 1,
        }
    }
    yes.store(false, Relaxed);
    tracing::info!("programs are switched off: what runs here ends now");
}

/// The words about programs in `iogridd status`: how it is, and one sentence for each card that no program
/// can have.
fn words(state: &str, cards: &[Card]) -> String {
    let mut words = state.to_string();
    for card in cards.iter().filter(|c| !c.cannot.is_empty()) {
        words += &format!("\ngraphics card: {}", card.cannot);
    }
    words
}

/// What the report says of programs; `None`: there are none here.
pub(crate) async fn report(config: &DaemonConfig) -> Option<Programs> {
    if !is_on(config) {
        return None;
    }
    Some(Programs {
        // The owner's yes is not enough: the place must be able to keep a program out of his home network.
        internet: config.share_connection && PLACE_HAS_INTERNET,
        cards: cards().await?,
    })
}

/// No place has rules for this yet, and it refuses an order that asks for the internet.
const PLACE_HAS_INTERNET: bool = false;

#[cfg(not(target_os = "linux"))]
async fn cards() -> Option<Vec<Card>> {
    None
}

/// The service of root may start a little later than this program. `None`: it is not there.
#[cfg(target_os = "linux")]
async fn cards() -> Option<Vec<Card>> {
    use iogrid_workload_program::{host::SOCKET, socket::Remote};
    let place = Remote::new(SOCKET);
    for _ in 0..12 {
        match place.cards().await {
            Ok(cards) => {
                let own = |c: iogrid_workload_program::gvisor::Card| Card {
                    name: c.name,
                    memory_mib: c.memory_mib.into(),
                    driver: c.driver,
                    cannot: c.cannot,
                };
                return Some(cards.into_iter().map(own).collect());
            }
            Err(e) => tracing::info!(error = %e, "the graphics cards are not known yet"),
        }
        tokio::time::sleep(Duration::from_secs(5)).await;
    }
    None
}

/// Begins to ask for programs. It ends, with everything that runs here, when `true` is sent.
#[cfg(target_os = "linux")]
pub(crate) fn spawn(
    config: &DaemonConfig,
    http: reqwest::Client,
    scheduler: iogrid_scheduler::SchedulerHandle,
    renewal: std::sync::Arc<Renewal>,
    tell: impl Fn(String) + Send + Sync + 'static,
) -> (
    tokio::sync::watch::Sender<bool>,
    tokio::task::JoinHandle<()>,
) {
    use crate::renewal::Work;
    use iogrid_workload_program::{host::SOCKET, poll::Service, socket::Remote, worker::Worker};
    use std::sync::Arc;
    let (end, ends) = tokio::sync::watch::channel(false);
    let (state_dir, internet) = (config.state_dir.clone(), config.share_connection);
    let service = Service::new(http, &config.coordinator_url, &config.provider_id);
    let task = tokio::spawn(async move {
        // Whoever has a program with an address keeps a line open to us, and asks `Worker::door` for each
        // request. The line is a part of its own (iogrid-line, docs/contracts/line-v1.md): `keep_open` gets
        // `worker.door()` and `up`. Until it is here nothing says that the line stands, and so this computer
        // names no program that it could take.
        let (up, line) = tokio::sync::watch::channel(false);
        let yes = Arc::new(AtomicBool::new(true));
        let place = Arc::new(Remote::new(SOCKET));
        let (says, now) = (Arc::clone(&yes), Arc::clone(&renewal));
        let allows = move || {
            allowed(
                says.load(Relaxed),
                crate::why_paused(&scheduler),
                &now,
                internet,
            )
        };
        let worker = Worker::new(place, service, allows, line);
        let cards = cards().await.unwrap_or_default();
        renewal.set_work(Work::Programs, 0, false);
        let work = worker.run(
            move |now| {
                tell(words(&now.state, &cards));
                renewal.set_work(Work::Programs, now.running, now.at_rest);
            },
            ends,
        );
        let watch = async {
            watch_the_yes(&state_dir, &yes).await;
            std::future::pending::<()>().await;
        };
        tokio::select! {
            () = work => {}
            () = watch => {}
        }
        drop(up);
    });
    (end, task)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn renewal() -> Renewal {
        Renewal::new(std::sync::Arc::default())
    }

    #[test]
    fn nobody_has_said_yes_by_default() {
        let config = DaemonConfig::default();
        assert!(!config.programs && !is_on(&config));
        assert_eq!(first_words(&config), "");
        // Not in settings from before either, whatever else they say yes to.
        let mut old = toml::Value::try_from(&config).unwrap();
        let words = old.as_table_mut().unwrap();
        words.remove("programs");
        words.insert("android_builds".into(), true.into());
        words.insert("share_connection".into(), true.into());
        let old: DaemonConfig = toml::from_str(&toml::to_string(&old).unwrap()).unwrap();
        assert!(old.android_builds && !old.programs);
    }

    #[test]
    fn a_pause_ends_programs_and_an_update_waits() {
        let renewal = renewal();
        assert_eq!(allowed(true, None, &renewal, false), Allowed::default());
        for now in [
            allowed(false, None, &renewal, true),
            allowed(true, Some("you have paused it".into()), &renewal, true),
        ] {
            assert!(now.nothing_at_all && now.nothing_new.is_some(), "{now:?}");
        }
        renewal.hold(crate::renewal::Hold::New);
        let now = allowed(true, None, &renewal, true);
        assert!(!now.nothing_at_all && now.nothing_new.is_some() && now.internet);
    }

    #[tokio::test(start_paused = true)]
    async fn off_counts_at_once() {
        let folder = tempfile::tempdir().unwrap();
        let mut config = DaemonConfig {
            state_dir: folder.path().into(),
            programs: true,
            ..DaemonConfig::default()
        };
        config.save().unwrap();
        let yes = AtomicBool::new(true);
        let watch = watch_the_yes(folder.path(), &yes);
        tokio::pin!(watch);
        let soon = tokio::time::timeout(LOOK * 5, &mut watch).await;
        assert!(soon.is_err() && yes.load(Relaxed));
        config.programs = false;
        config.save().unwrap();
        watch.await;
        assert!(!yes.load(Relaxed));
    }

    #[test]
    fn a_card_that_cannot_be_used_has_its_sentence() {
        let card = |cannot: &str| Card {
            name: "a card".into(),
            memory_mib: 1,
            driver: "1.2".into(),
            cannot: cannot.into(),
        };
        let cards = [card(""), card("Please update the driver to 1.3.")];
        assert_eq!(
            words("ready", &cards),
            "ready\ngraphics card: Please update the driver to 1.3."
        );
    }
}
