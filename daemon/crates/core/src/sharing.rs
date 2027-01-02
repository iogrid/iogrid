//! "Share my internet": the owner's yes to guests, people at the VPN who go out through this home
//! (docs/adr/0033-a-home-is-a-place-of-the-vpn.md).
//!
//! The yes is a file in the state folder, and only somebody at this computer writes it ([`Wish`]). In it stands the
//! network in which it was said, and it counts there alone. Our server can say no and never yes. The owner's limits are
//! in another file, so that no change of them can bring a yes back that somebody has taken away at the same moment.
//!
//! [`Sharing`] looks at all of that, and at the charger, the network, the month and the lists of bad hosts
//! (`bad_hosts.rs`), once a second. What it finds out it gives to the guard and to the direct way, which end everything
//! of guests at once.

mod at_home;
mod counts;

use std::net::IpAddr;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime};

use chrono::Utc;
use iogrid_anti_abuse::InMemoryFilter;
use iogrid_home_vpn::{Brings, Guests, Open, Status};
use iogrid_routing::EgressGuard;
use iogrid_transport::identity::write_private;
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use tokio::sync::watch;

use crate::bad_hosts;

pub use at_home::{Here, Network, Senses, System};
pub(crate) use counts::Counts;

/// The yes: the router of the network in which it was said.
const YES: &str = "share-internet-yes";
const LIMITS: &str = "share-internet-limits.json";
/// The same two until 0.1.24. There a link could write them, with nobody reading what they mean or pressing anything, so
/// they say nothing about what the owner wants.
const BEFORE: [&str; 2] = ["share-my-internet", "share-my-internet-limits.json"];
/// There was such a yes, and its owner has not chosen anew. He reads that until he does.
const ASKS_AGAIN: &str = "share-internet-asks-again";
const MONTH: &str = "share-my-internet-month.json";

const EVERY: Duration = Duration::from_secs(1);
/// So often the charger and the router are looked at. A new address of this computer is a reason to do it at once.
const LOOKS: Duration = Duration::from_secs(if cfg!(test) { 2 } else { 15 });
/// A look takes longer: nobody knows where this computer is. With [`EVERY`] guests are out after three seconds.
const PATIENCE: Duration = Duration::from_secs(2);
/// The clock on the wall has gone on so much more: this computer has slept, and may be anywhere now.
const SLEPT: Duration = Duration::from_secs(5);
const WRITES: Duration = Duration::from_secs(60);
const GB: u64 = 1_000_000_000;

/// What guests may take at most.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct Limits {
    /// Megabits a second for all of them together.
    pub mbits: u32,
    /// Gigabytes in a month, as the line of this home counts them.
    pub month_gb: u32,
    /// So many at the same time.
    pub guests: u32,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            mbits: 20,
            month_gb: 100,
            guests: 5,
        }
    }
}

impl Limits {
    const LEAST: Self = Self {
        mbits: 1,
        month_gb: 1,
        guests: 1,
    };
    const MOST: Self = Self {
        mbits: 1000,
        month_gb: 100_000,
        guests: 50,
    };

    /// What the owner has chosen. A file that cannot be read has said something, so it is the least there is.
    pub fn read(state_dir: &Path) -> Self {
        let text = match std::fs::read(state_dir.join(LIMITS)) {
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Self::default(),
            text => text.unwrap_or_default(),
        };
        serde_json::from_slice(&text)
            .ok()
            .filter(Self::fits)
            .unwrap_or(Self::LEAST)
    }

    fn fits(&self) -> bool {
        (Self::LEAST.mbits..=Self::MOST.mbits).contains(&self.mbits)
            && (Self::LEAST.month_gb..=Self::MOST.month_gb).contains(&self.month_gb)
            && (Self::LEAST.guests..=Self::MOST.guests).contains(&self.guests)
    }

    /// Keep them. Another process, or this one: they count within a second.
    fn write(&self, state_dir: &Path) -> Result<(), String> {
        if !self.fits() {
            let Self {
                mbits,
                month_gb,
                guests,
            } = Self::MOST;
            return Err(format!(
                "1 to {mbits} Mbit/s, 1 to {month_gb} GB in a month and 1 to {guests} people are possible"
            ));
        }
        let text = serde_json::to_vec(self).map_err(not_stored)?;
        write_private(&state_dir.join(LIMITS), &text).map_err(not_stored)
    }
}

/// What the owner changes, in the page on this computer or in its command line. Whoever hands it in has shown them
/// [`means`] before a [`Wish::is_a_yes`].
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Wish {
    /// Yes or no.
    pub share: Option<bool>,
    /// See [`Limits::mbits`].
    pub mbits: Option<u32>,
    /// See [`Limits::month_gb`].
    pub month_gb: Option<u32>,
    /// See [`Limits::guests`].
    pub guests: Option<u32>,
}

impl Wish {
    /// What counts once it is done.
    pub fn limits(&self, state_dir: &Path) -> Limits {
        let was = Limits::read(state_dir);
        Limits {
            mbits: self.mbits.unwrap_or(was.mbits),
            month_gb: self.month_gb.unwrap_or(was.month_gb),
            guests: self.guests.unwrap_or(was.guests),
        }
    }

    /// Whether more happens than what the owner has read and said yes to.
    pub fn is_a_yes(&self, state_dir: &Path) -> bool {
        let (was, new) = (Limits::read(state_dir), self.limits(state_dir));
        let more = new.mbits > was.mbits || new.month_gb > was.month_gb || new.guests > was.guests;
        self.share.unwrap_or_else(|| more && chosen(state_dir))
    }

    /// Does it: a no before all else, and the limits before a yes, because it is a yes to those. Can take a second.
    pub fn does(&self, state_dir: &Path, senses: &dyn Senses) -> Result<(), String> {
        if self.share == Some(false) {
            no(state_dir).map_err(not_stored)?;
        }
        let limits = self.limits(state_dir);
        if limits != Limits::read(state_dir) {
            limits.write(state_dir)?;
        }
        if self.share == Some(true) {
            yes(state_dir, senses)?;
        }
        answered(state_dir);
        Ok(())
    }
}

fn not_stored(e: impl std::fmt::Display) -> String {
    format!("This computer could not store what you have chosen: {e}")
}

/// What the owner says yes to. The website asks in the same words (`shareYes` in web/src/content/owner-yes.ts).
pub fn means(limits: Limits) -> [String; 7] {
    let Limits {
        mbits, month_gb, ..
    } = limits;
    [
        "People whom you do not know go into the internet through this computer. Websites see the address of your home, \
         as if somebody in your home were there. So does a website that knows you by your line alone and asks for no \
         password, as some internet companies do for their customers."
            .into(),
        "They reach neither this computer nor the other devices in your home, and they can send no mail. Only what a \
         browser and ordinary apps need goes out. The program on this computer holds that, whatever anybody sends."
            .into(),
        format!(
            "Together they get at most {mbits} Mbit/s and {month_gb} GB in a month, and they go slower while somebody in \
             your home needs the line. If somebody on the internet sends them more than that, your line is fuller for \
             some seconds."
        ),
        "The address is yours, so a question about it can come to you. Write to support@iogrid.org then: for 31 days we \
         can say which numbers of our VPN were here at that time, and we stop whoever did wrong. Nobody writes down what \
         they visit."
            .into(),
        "Whether you may share your line depends on your country and your contract. You decide.".into(),
        "It runs only in the network in which you say yes, and on a laptop only on the charger. In another network it \
         ends within 15 seconds. You can stop at any time, here or on the website, and it ends at once."
            .into(),
        "You earn nothing with it. Once your home was there for a day within a week, a month of the VPN costs you \
         nothing, once in 30 days."
            .into(),
    ]
}

/// Whether the owner shares the connection, wherever this computer is now.
pub fn chosen(state_dir: &Path) -> bool {
    home(state_dir).is_some()
}

/// Whether it was on until 0.1.24, and its owner has chosen nothing since then.
pub(crate) fn asks_again(state_dir: &Path) -> bool {
    !chosen(state_dir) && state_dir.join(ASKS_AGAIN).exists()
}

fn answered(state_dir: &Path) {
    let _ = std::fs::remove_file(state_dir.join(ASKS_AGAIN));
}

/// The router of the network in which the owner has said yes. What cannot be read is no yes.
fn home(state_dir: &Path) -> Option<String> {
    let said = std::fs::read_to_string(state_dir.join(YES)).ok()?;
    let router = said.trim();
    (!router.is_empty()).then(|| router.to_owned())
}

/// The owner says yes, here at this computer, for the network in which it is now. Looks at the network first, which can
/// take a second.
pub(crate) fn yes(state_dir: &Path, senses: &dyn Senses) -> Result<(), String> {
    match senses.look().network {
        Network::Router(router) => {
            write_private(&state_dir.join(YES), format!("{router}\n").as_bytes())
                .map_err(not_stored)
        }
        Network::Phone => Err(
            "This computer goes into the internet through a phone. Your internet is shared from your home only: say yes \
             when it is there"
                .into(),
        ),
        Network::Unknown if at_home::in_a_container() => Err(
            "In a container ioGrid cannot tell your home from another place, so it does not share your internet from \
             there. For that, install it on the computer itself"
                .into(),
        ),
        Network::Unknown => Err(
            "ioGrid does not recognise the router of this network, so it could not tell your home from another place. If a \
             VPN of somebody else is on, switch it off and say yes again"
                .into(),
        ),
    }
}

/// The owner says no, here or anywhere, or this computer gets another owner.
pub(crate) fn no(state_dir: &Path) -> std::io::Result<()> {
    answered(state_dir);
    match std::fs::remove_file(state_dir.join(YES)) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}

/// Why nobody comes although the owner has said yes.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Waits {
    Looks,
    Paused,
    Battery,
    Elsewhere,
    MonthIsUsed,
    Lists,
}

impl Waits {
    /// What our server hears, for the owner's page.
    fn word(self) -> &'static str {
        match self {
            Self::Looks => "looks",
            Self::Paused => "paused",
            Self::Battery => "battery",
            Self::Elsewhere => "elsewhere",
            Self::MonthIsUsed => "month",
            Self::Lists => "lists",
        }
    }

    fn words(self) -> &'static str {
        match self {
            Self::Looks => "ioGrid looks which network this is",
            Self::Paused => "this computer is paused",
            Self::Battery => "this computer runs on its battery",
            Self::Elsewhere => {
                "this computer is not in the network in which you have switched it on"
            }
            Self::MonthIsUsed => "what you allow for a month is used up",
            // No more than that: a name on them is refused when the home is asked for it, and who asks encrypted, like
            // our iPhone app, does not ask the home.
            Self::Lists => "ioGrid's lists of dangerous sites are not there yet or too old",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum State {
    Off,
    Waits(Waits),
    On(Guests),
}

/// What guests have moved this month.
#[derive(Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
struct Month {
    /// `2027-01`, in UTC.
    month: String,
    bytes: u64,
}

impl Month {
    fn now() -> String {
        Utc::now().format("%Y-%m").to_string()
    }

    /// What is written down. A file that cannot be read may have said anything, so the month is used up.
    fn read(state_dir: &Path) -> Self {
        let text = match std::fs::read(state_dir.join(MONTH)) {
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Self::default(),
            text => text.unwrap_or_default(),
        };
        serde_json::from_slice(&text).unwrap_or_else(|_| Self {
            month: Self::now(),
            bytes: u64::from(Limits::read(state_dir).month_gb) * GB,
        })
    }
}

/// A look around ([`Senses::look`]), which goes on beside everything else.
struct Look {
    since: Instant,
    /// Nothing has changed since it began, and it is not too slow.
    counts: bool,
    done: tokio::task::JoinHandle<Here>,
}

struct Known {
    state: State,
    here: Option<Here>,
    /// What guests have moved since this program started, both ways in the tunnel, and how much of it is in `month`.
    moved: u64,
    counted: u64,
    month: Month,
    written: Instant,
    /// So many people are here now.
    people: usize,
    brings: Brings,
    /// This program ends.
    over: bool,
    /// The owner has said no, and it could not be written down. It counts here as long as the yes is still there.
    unwritten_no: bool,
}

/// See the module.
pub(crate) struct Sharing {
    state_dir: PathBuf,
    guard: Arc<EgressGuard>,
    senses: Arc<dyn Senses>,
    lists: Arc<InMemoryFilter>,
    paused: Box<dyn Fn() -> bool + Send + Sync>,
    opens: watch::Sender<Open>,
    known: Mutex<Known>,
}

impl Sharing {
    pub fn new(
        state_dir: &Path,
        guard: Arc<EgressGuard>,
        senses: Arc<dyn Senses>,
        lists: Arc<InMemoryFilter>,
        paused: impl Fn() -> bool + Send + Sync + 'static,
    ) -> Self {
        if state_dir.join(BEFORE[0]).exists() {
            // Before the old one goes, so that it is not lost when this program ends in between.
            if let Err(error) = write_private(&state_dir.join(ASKS_AGAIN), b"") {
                tracing::warn!(%error, "the owner does not read that sharing asks once more");
            }
        }
        for file in BEFORE {
            if std::fs::remove_file(state_dir.join(file)).is_ok() {
                tracing::info!(file, "what was chosen here before 0.1.25 counts no more");
            }
        }
        Self {
            state_dir: state_dir.into(),
            guard,
            senses,
            lists,
            paused: Box::new(paused),
            opens: watch::Sender::default(),
            known: Mutex::new(Known {
                state: State::Off,
                here: None,
                moved: 0,
                counted: 0,
                month: Month::read(state_dir),
                written: Instant::now(),
                people: 0,
                brings: Brings::Unknown,
                over: false,
                unwritten_no: false,
            }),
        }
    }

    /// How many guests the home takes now, or why none.
    pub fn opens(&self) -> watch::Receiver<Open> {
        self.opens.subscribe()
    }

    /// What the direct way says of its guests.
    pub fn hears(&self, status: &Status) {
        let known = &mut *self.known.lock();
        known.moved = status.guest_bytes;
        known.people = status.guests.iter().filter(|g| g.direct.is_some()).count();
        known.brings = status.brings;
    }

    /// Looks at everything once a second, and gives `tells` what the owner reads. Never returns. The look around goes
    /// on beside it: when that hangs a no counts all the same, and nobody goes out of a place that is not known.
    pub async fn keep(self: Arc<Self>, tells: impl Fn(String)) {
        let (mut address, mut looked) = (None::<IpAddr>, None::<Instant>);
        let mut look = None::<Look>;
        let mut wall = SystemTime::now();
        loop {
            let slept = wall.elapsed().map_or(true, |since| since > EVERY + SLEPT);
            wall = SystemTime::now();
            if chosen(&self.state_dir) {
                let now = self.senses.address();
                let late = look.as_ref().is_some_and(|l| l.since.elapsed() >= PATIENCE);
                if now != address || slept || late {
                    // Perhaps another network. Nobody goes out until that is known.
                    self.known.lock().here = None;
                    (address, looked) = (now, None);
                    if let Some(look) = &mut look {
                        look.counts = false;
                    }
                }
                // Never a second one while the first hangs.
                if look.is_none() && looked.is_none_or(|at| at.elapsed() >= LOOKS) {
                    let senses = self.senses.clone();
                    look = Some(Look {
                        since: Instant::now(),
                        counts: true,
                        done: tokio::task::spawn_blocking(move || senses.look()),
                    });
                }
            } else {
                self.known.lock().here = None;
                looked = None;
            }
            self.look();
            tells(self.words());
            let Some(runs) = &mut look else {
                tokio::time::sleep(EVERY).await;
                continue;
            };
            let Ok(here) = tokio::time::timeout(EVERY, &mut runs.done).await else {
                continue;
            };
            if runs.counts {
                self.known.lock().here = here.ok();
                looked = Some(Instant::now());
            }
            look = None;
        }
    }

    /// Finds out whether guests may come, and tells it to those who let them in.
    fn look(&self) {
        // Held until all have heard it, so that no older yes comes after a no.
        let known = &mut *self.known.lock();
        let limits = Limits::read(&self.state_dir);
        self.count(known);
        let home = home(&self.state_dir);
        known.unwritten_no &= home.is_some();
        let state = match home {
            Some(home) if !known.over && !known.unwritten_no => match &known.here {
                _ if (self.paused)() => State::Waits(Waits::Paused),
                None => State::Waits(Waits::Looks),
                Some(here) if here.network != Network::Router(home) => {
                    State::Waits(Waits::Elsewhere)
                }
                Some(here) if here.battery => State::Waits(Waits::Battery),
                _ if known.month.bytes >= u64::from(limits.month_gb) * GB => {
                    State::Waits(Waits::MonthIsUsed)
                }
                _ if !bad_hosts::are_current(&self.lists) => State::Waits(Waits::Lists),
                _ => State::On(Guests {
                    most: limits.guests as usize,
                    rate: u64::from(limits.mbits) * 1_000_000 / 8,
                }),
            },
            _ => State::Off,
        };
        if state != known.state {
            tracing::info!(?state, "sharing this computer's internet");
            known.state = state;
        }
        let mut opens = Open::default();
        match state {
            State::Off => {}
            State::Waits(why) => opens.waits = Some(why.word()),
            State::On(guests) => opens.guests = Some(guests),
        }
        // The guard is first, also with a no: nothing goes out after it.
        if self.guard.lets_guests() != opens.guests.is_some() {
            self.guard.let_guests(opens.guests.is_some());
        }
        self.opens.send_if_modified(|is| {
            let changed = *is != opens;
            *is = opens;
            changed
        });
    }

    fn count(&self, known: &mut Known) {
        let month = Month::now();
        let new = known.moved.saturating_sub(known.counted);
        known.counted = known.moved;
        if known.month.month != month {
            known.month = Month { month, bytes: 0 };
        }
        // Whatever a guest gets or sends comes into this home and goes out of it again.
        known.month.bytes = known.month.bytes.saturating_add(new.saturating_mul(2));
        if new > 0 && known.written.elapsed() >= WRITES {
            self.write(known);
        }
    }

    fn write(&self, known: &mut Known) {
        known.written = Instant::now();
        let text = serde_json::to_vec(&known.month).unwrap_or_default();
        if let Err(error) = write_private(&self.state_dir.join(MONTH), &text) {
            tracing::warn!(%error, "what guests have used this month is not written down");
        }
    }

    /// The owner has said no on our website. All guests are out when this returns; `true`: it is written down.
    pub fn stop(&self) -> bool {
        let done = no(&self.state_dir);
        if let Err(error) = &done {
            tracing::error!(%error, "the owner's no to guests cannot be written down");
            self.known.lock().unwritten_no = true;
        }
        self.look();
        done.is_ok()
    }

    /// This program ends.
    pub fn end(&self) {
        {
            let known = &mut *self.known.lock();
            known.over = true;
            self.count(known);
            if known.month.bytes > 0 {
                self.write(known);
            }
        }
        self.look();
    }

    /// What the owner reads. Empty without the yes, but for the one that counts no more.
    fn words(&self) -> String {
        let known = self.known.lock();
        let limits = Limits::read(&self.state_dir);
        // What is used up is never shown as less than that.
        let used = (known.month.bytes as f64 / GB as f64 * 10.0).ceil() / 10.0;
        let month = format!("{used} of {} GB used this month", limits.month_gb);
        match known.state {
            State::Off if asks_again(&self.state_dir) => {
                "off. It was on before the last update. Now you read first what it means, so it asks you once more: \
                 iogridd configure --share-my-internet yes, or no"
                    .into()
            }
            State::Off => String::new(),
            State::Waits(why) => format!("waits, {} ({month})", why.words()),
            State::On(_) => match known.brings {
                Brings::NotHere => "on, but nobody comes: the VPN is not offered where this computer is, or ioGrid does \
                                    not know the country"
                    .into(),
                Brings::NotYet => "on, but ioGrid does not bring anybody to a home yet".into(),
                Brings::Unknown => "on, and waits for ioGrid".into(),
                Brings::Yes => format!(
                    "on, {} of at most {} people are here ({month})",
                    known.people, limits.guests
                ),
            },
        }
    }
}

#[cfg(test)]
pub(crate) mod tests;
