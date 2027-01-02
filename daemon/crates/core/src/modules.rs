//! The parts with which this computer earns, as the application of the VPN shows them: which there are and how
//! each is (docs/adr/0036, docs/contracts/earn-computer-v1.md). It asks over the control socket. This is what Linux
//! answers; on a Mac the one that has its switches does it ([`crate::services`]).

use std::path::PathBuf;
use std::sync::Arc;
use std::time::{Duration, Instant};

use iogrid_ui_bridge::DaemonStateView;
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};

use crate::{run_programs, status, DaemonConfig, SchedulerHandle};

/// Customers' programs, each locked in.
pub const PROGRAMS: &str = "programs";

/// So long the place for programs may take to say that it is there.
const ASK: Duration = Duration::from_secs(3);
/// So long a part may need after a start until it is ready. Later it is a fault.
pub(crate) const STARTS: Duration = Duration::from_secs(60);

/// What this computer does for others.
#[derive(Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Modules {
    /// Of this program.
    pub version: String,
    /// Whether the one who asks may change something.
    pub mine: bool,
    /// Whether this computer is in an account.
    pub connected: bool,
    /// In which one. Only for who may change something.
    pub account: String,
    /// What this iogridd knows, whether it is on or not.
    pub parts: Vec<Part>,
}

/// One of them.
#[derive(Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Part {
    /// Its word in the contract.
    pub id: String,
    /// How it is.
    pub state: State,
    /// One short sentence for people, or empty.
    pub words: String,
    /// The graphics cards, when programs run here.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub cards: Vec<Card>,
    /// What the person has to read before a yes, a sentence each. Then a yes counts only from who has shown them
    /// ([`crate::control::Ask::Switch`]).
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub means: Vec<String>,
    /// Why it cannot be switched on here, or what comes first. Empty: it can.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub cannot: String,
    /// Whether its big download is on this Mac already, also while it is off. Only of a part that has one.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub here: Option<bool>,
}

/// How a part is.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum State {
    /// The owner has not said yes.
    Off,
    /// He has, and it is not ready yet.
    Starting,
    /// It waits for his browser.
    NeedsAccount,
    /// It is on and takes nothing now.
    Waits,
    /// It runs, looked at just now.
    On,
    /// It is on and does not run.
    Broken,
}

/// A graphics card.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Card {
    /// As its driver calls it.
    pub name: String,
    /// Why no program can have it, or empty.
    pub cannot: String,
}

/// What the answer comes from.
#[derive(Debug)]
pub struct Parts {
    state_dir: PathBuf,
    scheduler: SchedulerHandle,
    /// What `iogridd status` reads.
    view: Arc<Mutex<DaemonStateView>>,
    /// Whether this start of the program asks for programs. A yes of now counts from the next start on.
    begun: bool,
    since: Instant,
}

impl Parts {
    /// `config` is the one with which this program has started.
    pub fn new(
        config: &DaemonConfig,
        scheduler: SchedulerHandle,
        view: Arc<Mutex<DaemonStateView>>,
    ) -> Self {
        Self {
            state_dir: config.state_dir.clone(),
            scheduler,
            view,
            begun: run_programs::is_on(config) && status::is_paired(config),
            since: Instant::now(),
        }
    }

    /// Look now. `mine`: whoever asks may change something.
    pub async fn look(&self, mine: bool) -> Result<Modules, String> {
        let config = DaemonConfig::read(&self.state_dir).map_err(|e| format!("{e:#}"))?;
        let connected = status::is_paired(&config);
        let begun = config.programs && connected && self.begun;
        let place = if begun { Some(place().await) } else { None };
        let said = self.view.lock().programs.clone();
        let programs = programs(&Seen {
            yes: config.programs,
            connected,
            place,
            paused: crate::why_paused(&self.scheduler),
            said: said.lines().next().unwrap_or_default(),
            young: self.since.elapsed() < STARTS,
        });
        Ok(Modules {
            version: env!("CARGO_PKG_VERSION").into(),
            mine,
            connected,
            account: if mine { config.account } else { String::new() },
            parts: vec![programs],
        })
    }
}

/// Whether the service of root for customers' programs answers, and with which cards.
async fn place() -> Result<Vec<Card>, String> {
    match tokio::time::timeout(ASK, run_programs::cards_now()).await {
        Ok(Ok(cards)) => Ok(cards
            .into_iter()
            .map(|card| Card {
                name: card.name,
                cannot: card.cannot,
            })
            .collect()),
        Ok(Err(why)) => Err(why),
        Err(_) => Err("the part of ioGrid that runs programs does not answer in time".into()),
    }
}

/// What is known about customers' programs at this moment.
struct Seen<'a> {
    yes: bool,
    connected: bool,
    /// What their place says; `None`: this start of the program does not ask for programs.
    place: Option<Result<Vec<Card>, String>>,
    paused: Option<String>,
    /// The words for `iogridd status`.
    said: &'a str,
    /// This program has just started.
    young: bool,
}

/// On is only what runs: the settings alone are not enough for that word.
fn programs(seen: &Seen) -> Part {
    let part = |state, words: &str, cards: &[Card]| Part {
        id: PROGRAMS.into(),
        state,
        words: words.into(),
        cards: cards.to_vec(),
        means: Vec::new(),
        cannot: String::new(),
        here: None,
    };
    if !seen.yes {
        return part(State::Off, "", &[]);
    }
    if !seen.connected {
        return part(State::NeedsAccount, "", &[]);
    }
    let cards = match &seen.place {
        None => return part(State::Starting, "", &[]),
        Some(Err(_)) if seen.young => return part(State::Starting, "", &[]),
        Some(Err(why)) => return part(State::Broken, why, &[]),
        Some(Ok(cards)) => cards,
    };
    if let Some(why) = &seen.paused {
        return part(State::Waits, why, cards);
    }
    match seen.said.strip_prefix("not now: ") {
        // The line to ioGrid is only being opened.
        Some(_) if seen.young => part(State::Starting, "", cards),
        Some(why) => part(State::Waits, why, cards),
        None if seen.said == run_programs::NOT_ASKED_YET => part(State::Starting, "", cards),
        None if seen.said == "ready" => part(State::On, "waits for a program", cards),
        None => part(State::On, seen.said, cards),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn card() -> Card {
        Card {
            name: "a card".into(),
            cannot: String::new(),
        }
    }

    /// Everything as it has to be.
    fn good() -> Seen<'static> {
        Seen {
            yes: true,
            connected: true,
            place: Some(Ok(vec![card()])),
            paused: None,
            said: "ready",
            young: false,
        }
    }

    #[test]
    fn on_is_only_what_runs() {
        let on = programs(&good());
        assert_eq!((on.state, on.cards.len()), (State::On, 1));
        let state = |seen: Seen| {
            let part = programs(&seen);
            (part.state, part.words)
        };
        let none = String::new;
        for (seen, state_and_words) in [
            (
                Seen {
                    yes: false,
                    ..good()
                },
                (State::Off, none()),
            ),
            (
                Seen {
                    connected: false,
                    ..good()
                },
                (State::NeedsAccount, none()),
            ),
            // He has just said yes, and this program has not started again yet.
            (
                Seen {
                    place: None,
                    ..good()
                },
                (State::Starting, none()),
            ),
            (
                Seen {
                    place: Some(Err("it does not answer".into())),
                    young: true,
                    ..good()
                },
                (State::Starting, none()),
            ),
            (
                Seen {
                    place: Some(Err("it does not answer".into())),
                    ..good()
                },
                (State::Broken, "it does not answer".into()),
            ),
            (
                Seen {
                    paused: Some("you have paused this machine".into()),
                    said: "not now: you have paused this machine",
                    ..good()
                },
                (State::Waits, "you have paused this machine".into()),
            ),
            (
                Seen {
                    said: "not now: too little space",
                    ..good()
                },
                (State::Waits, "too little space".into()),
            ),
            (
                Seen {
                    said: "not now: no line yet",
                    young: true,
                    ..good()
                },
                (State::Starting, none()),
            ),
            (
                Seen {
                    said: run_programs::NOT_ASKED_YET,
                    ..good()
                },
                (State::Starting, none()),
            ),
            (
                Seen {
                    said: "2 programs run",
                    ..good()
                },
                (State::On, "2 programs run".into()),
            ),
        ] {
            assert_eq!(state(seen), state_and_words);
        }
    }

    #[test]
    fn the_words_of_the_contract() {
        let now = Modules {
            version: "1.2.3".into(),
            parts: vec![
                programs(&Seen {
                    connected: false,
                    ..good()
                }),
                programs(&good()),
            ],
            ..Modules::default()
        };
        assert_eq!(
            serde_json::to_string(&now).unwrap(),
            r#"{"version":"1.2.3","mine":false,"connected":false,"account":"","parts":[{"id":"programs","state":"needs_account","words":""},{"id":"programs","state":"on","words":"waits for a program","cards":[{"name":"a card","cannot":""}]}]}"#
        );
    }
}
