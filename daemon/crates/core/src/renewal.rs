//! Why this program takes nothing new for a moment: it ends, and the system starts it again, or
//! a new version of it.
//!
//! No customer loses his work by that. The program first takes nothing new and waits until the
//! last one has ended. Only what never ends by itself goes on elsewhere in time: a phone when the
//! owner is waiting ([`Hold::PhonesMove`]), and a program after a day ([`Hold::NothingStays`]).
//!
//! It starts again for what the owner has chosen, because its identity and his switches are read
//! at the start only ([`Renewal::ask`]). For a new version it only stays free, and root does the
//! rest ([`Renewal::hold`], `crate::program`).

use std::sync::atomic::{AtomicBool, Ordering::SeqCst};
use std::sync::Arc;
use std::time::SystemTime;

use chrono::{DateTime, Local};
use parking_lot::Mutex;
use tokio::sync::{watch, Notify};

/// The exit code for launchd, which starts the service again after any but 0.
pub const EXIT_CODE: i32 = 75;

/// Whether this machine stays free for a new version.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, PartialOrd, Ord)]
pub enum Hold {
    /// No.
    #[default]
    No,
    /// Nothing new begins. Whoever is here stays as long as he likes.
    New,
    /// The same, and the phones that are here go on on another Mac: the owner has asked for the new version, and a
    /// phone may stay open for weeks. Whoever is at one reads it a minute before, and it is saved.
    PhonesMove,
    /// The same, and customers' programs that never end go on on other computers: the new version has waited for a
    /// day, and for them it would wait for ever.
    NothingStays,
    /// Nobody can stay: this version is not to run any longer.
    All,
}

/// Who takes work on this computer. Each of them says only how it is with its own.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Work {
    /// Builds and phones.
    Builds = 0,
    /// Customers' programs, and ioGrid's own for AI.
    Programs = 1,
}

/// How it is with one of them.
#[derive(Debug, Clone, Copy)]
struct Now {
    customers: usize,
    /// Nobody works here, and nobody new can come.
    at_rest: bool,
}

/// What works here for a customer, and since when.
pub type Here = (&'static str, SystemTime);

/// See the module.
#[derive(Debug)]
pub struct Renewal {
    wanted: AtomicBool,
    hold: watch::Sender<Hold>,
    /// How it is with each of the two that take work.
    work: Mutex<[Now; 2]>,
    here: Mutex<[Vec<Here>; 2]>,
    due: AtomicBool,
    shutdown: Arc<Notify>,
}

impl Renewal {
    /// `shutdown` ends the program.
    pub fn new(shutdown: Arc<Notify>) -> Self {
        Self {
            wanted: AtomicBool::new(false),
            hold: watch::Sender::default(),
            // As long as nobody asks for work there is none.
            work: Mutex::new(
                [Now {
                    customers: 0,
                    at_rest: true,
                }; 2],
            ),
            here: Mutex::default(),
            due: AtomicBool::new(false),
            shutdown,
        }
    }

    /// Start again as soon as nobody works here.
    pub fn ask(&self) {
        self.wanted.store(true, SeqCst);
        self.look();
    }

    /// Stay free for a new version, or no longer.
    pub fn hold(&self, hold: Hold) {
        self.hold.send_if_modified(|now| {
            let changes = *now != hold;
            *now = hold;
            changes
        });
    }

    /// Hears when that changes.
    pub fn held(&self) -> watch::Receiver<Hold> {
        self.hold.subscribe()
    }

    /// So many customers has this one. At rest: none, and none can begin.
    pub fn set_work(&self, who: Work, customers: usize, at_rest: bool) {
        self.work.lock()[who as usize] = Now { customers, at_rest };
        self.look();
    }

    fn look(&self) {
        if self.wanted.load(SeqCst) && self.at_rest() && !self.due.swap(true, SeqCst) {
            tracing::info!("starting again, to go on with what the owner has chosen");
            self.shutdown.notify_one();
        }
    }

    /// Whether the last customer has gone and none can come.
    pub fn at_rest(&self) -> bool {
        self.work.lock().iter().all(|w| w.at_rest)
    }

    /// So many builds, phones and programs run here.
    pub fn customers(&self) -> usize {
        self.work.lock().iter().map(|w| w.customers).sum()
    }

    /// What this one has for customers.
    pub fn set_here(&self, who: Work, here: Vec<Here>) {
        self.here.lock()[who as usize] = here;
    }

    /// The builds, phones and programs that customers have here, for the owner: what they are and
    /// since when, never whose. Empty: none.
    pub fn here(&self) -> String {
        let here = self.here.lock().concat();
        let each = here.iter().map(|(what, since)| {
            let since = DateTime::<Local>::from(*since);
            let today = since.date_naive() == Local::now().date_naive();
            let form = if today { "%H:%M" } else { "%H:%M on %-d %B" };
            format!("{what} since {}", since.format(form))
        });
        each.collect::<Vec<_>>().join(", ")
    }

    /// Whether the phones that are here go on on other Macs.
    pub fn moves(&self) -> bool {
        self.is(Hold::PhonesMove)
    }

    /// Whether customers' programs that never end go on on other computers.
    pub fn moves_what_stays(&self) -> bool {
        self.is(Hold::NothingStays)
    }

    /// Whether all customers' programs do.
    pub fn moves_all(&self) -> bool {
        self.is(Hold::All)
    }

    fn is(&self, least: Hold) -> bool {
        self.wanted.load(SeqCst) || *self.hold.borrow() >= least
    }

    /// Why no build begins now.
    pub fn why_none(&self) -> Option<String> {
        let why = if self.wanted.load(SeqCst) {
            "it takes over your new choice when the last customer has ended"
        } else if *self.hold.borrow() != Hold::No {
            "it updates itself when the last customer has ended"
        } else {
            return None;
        };
        Some(why.into())
    }

    /// Whether the program ends for this, and not because somebody has stopped it.
    pub fn is_due(&self) -> bool {
        self.due.load(SeqCst)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use futures::FutureExt;

    #[test]
    fn it_waits_for_the_last_customer() {
        let shutdown = Arc::new(Notify::new());
        let ends = || shutdown.notified().now_or_never().is_some();
        let renewal = Renewal::new(shutdown.clone());
        assert_eq!(renewal.why_none(), None);
        // There are builds: at rest only when the poller says so.
        renewal.set_work(Work::Builds, 1, false);
        renewal.ask();
        assert!(renewal.why_none().is_some() && !renewal.is_due() && !ends());
        renewal.set_work(Work::Builds, 0, true);
        assert!(renewal.is_due() && ends());
        renewal.set_work(Work::Builds, 0, true);
        assert!(!ends(), "once is enough");

        // Without any it does not wait, and a pause alone ends nothing.
        let renewal = Renewal::new(shutdown.clone());
        renewal.set_work(Work::Builds, 0, true);
        assert!(!renewal.is_due() && !ends());
        renewal.ask();
        assert!(renewal.is_due() && ends());
    }

    /// A program that stays holds a renewal up, whatever the builds beside it say.
    #[test]
    fn both_that_take_work_have_to_be_at_rest() {
        let renewal = Renewal::new(Arc::default());
        renewal.set_work(Work::Programs, 2, false);
        renewal.set_work(Work::Builds, 1, false);
        renewal.ask();
        renewal.set_work(Work::Builds, 0, true);
        assert!(renewal.customers() == 2 && !renewal.at_rest() && !renewal.is_due());
        renewal.set_work(Work::Programs, 0, true);
        assert!(renewal.customers() == 0 && renewal.is_due());
    }

    #[test]
    fn the_owner_reads_what_runs_here_and_since_when() {
        let renewal = Renewal::new(Arc::default());
        assert_eq!(renewal.here(), "");
        let now = SystemTime::now();
        renewal.set_here(Work::Programs, vec![("a program", now)]);
        let long_ago = now - std::time::Duration::from_secs(3 * 24 * 3600);
        renewal.set_here(
            Work::Builds,
            vec![("a phone", long_ago), ("an iOS build", now)],
        );
        let words = renewal.here();
        let clock = DateTime::<Local>::from(now).format("%H:%M").to_string();
        let day = DateTime::<Local>::from(long_ago).format("%H:%M on %-d %B");
        let all =
            format!("a phone since {day}, an iOS build since {clock}, a program since {clock}");
        assert_eq!(words, all);
        renewal.set_here(Work::Builds, Vec::new());
        assert_eq!(renewal.here(), format!("a program since {clock}"));
    }

    #[test]
    fn a_new_version_ends_nothing_by_itself() {
        let shutdown = Arc::new(Notify::new());
        let renewal = Renewal::new(shutdown.clone());
        for (hold, phones, what_stays, all) in [
            (Hold::New, false, false, false),
            (Hold::PhonesMove, true, false, false),
            (Hold::NothingStays, true, true, false),
            (Hold::All, true, true, true),
        ] {
            renewal.hold(hold);
            assert!(renewal.why_none().unwrap().contains("updates itself"));
            assert_eq!(
                (
                    renewal.moves(),
                    renewal.moves_what_stays(),
                    renewal.moves_all()
                ),
                (phones, what_stays, all)
            );
            renewal.set_work(Work::Builds, 0, true);
            assert!(!renewal.is_due() && shutdown.notified().now_or_never().is_none());
        }
        renewal.hold(Hold::No);
        assert!(renewal.why_none().is_none() && !renewal.moves());
    }
}
