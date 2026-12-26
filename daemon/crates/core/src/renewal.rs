//! Why this program takes nothing new for a moment: it ends, and the system starts it again, or
//! a new version of it.
//!
//! No customer loses his work by that. The program first takes nothing new and waits until the
//! last one has ended.
//!
//! It starts again for what the owner has chosen, because its identity and his switches are read
//! at the start only ([`Renewal::ask`]). For a new version it only stays free, and root does the
//! rest ([`Renewal::hold`], `crate::program`).

use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering::SeqCst};
use std::sync::Arc;

use tokio::sync::{watch, Notify};

/// The exit code for launchd, which starts the service again after any but 0.
pub const EXIT_CODE: i32 = 75;

/// Whether this machine stays free for a new version.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum Hold {
    /// No.
    #[default]
    No,
    /// Nothing new begins. Whoever is here stays as long as he likes.
    New,
    /// The same, and the phones that are here go on on another Mac: this version is not to run
    /// any longer.
    All,
}

/// See the module.
#[derive(Debug)]
pub struct Renewal {
    wanted: AtomicBool,
    hold: watch::Sender<Hold>,
    /// Nobody works here, and nobody new can come.
    at_rest: AtomicBool,
    /// So many builds and phones run here.
    customers: AtomicUsize,
    due: AtomicBool,
    shutdown: Arc<Notify>,
}

impl Renewal {
    /// `shutdown` ends the program.
    pub fn new(shutdown: Arc<Notify>) -> Self {
        Self {
            wanted: AtomicBool::new(false),
            hold: watch::Sender::default(),
            // As long as nobody asks for builds there are none.
            at_rest: AtomicBool::new(true),
            customers: AtomicUsize::new(0),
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

    /// So many builds and phones run here. At rest: none, and none can begin.
    pub fn set_work(&self, customers: usize, at_rest: bool) {
        self.customers.store(customers, SeqCst);
        self.at_rest.store(at_rest, SeqCst);
        self.look();
    }

    fn look(&self) {
        if self.wanted.load(SeqCst) && self.at_rest() && !self.due.swap(true, SeqCst) {
            tracing::info!("starting again, to go on with what the owner has chosen");
            self.shutdown.notify_one();
        }
    }

    /// Whether the last build has ended and none can begin.
    pub fn at_rest(&self) -> bool {
        self.at_rest.load(SeqCst)
    }

    /// So many builds and phones run here.
    pub fn customers(&self) -> usize {
        self.customers.load(SeqCst)
    }

    /// Whether the phones that are here go on on other Macs.
    pub fn moves(&self) -> bool {
        self.wanted.load(SeqCst) || *self.hold.borrow() == Hold::All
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
        renewal.set_work(1, false);
        renewal.ask();
        assert!(renewal.why_none().is_some() && !renewal.is_due() && !ends());
        renewal.set_work(0, true);
        assert!(renewal.is_due() && ends());
        renewal.set_work(0, true);
        assert!(!ends(), "once is enough");

        // Without any it does not wait, and a pause alone ends nothing.
        let renewal = Renewal::new(shutdown.clone());
        renewal.set_work(0, true);
        assert!(!renewal.is_due() && !ends());
        renewal.ask();
        assert!(renewal.is_due() && ends());
    }

    #[test]
    fn a_new_version_ends_nothing_by_itself() {
        let shutdown = Arc::new(Notify::new());
        let renewal = Renewal::new(shutdown.clone());
        for (hold, moves) in [(Hold::New, false), (Hold::All, true)] {
            renewal.hold(hold);
            assert!(renewal.why_none().unwrap().contains("updates itself"));
            assert_eq!(renewal.moves(), moves);
            renewal.set_work(0, true);
            assert!(!renewal.is_due() && shutdown.notified().now_or_never().is_none());
        }
        renewal.hold(Hold::No);
        assert!(renewal.why_none().is_none() && !renewal.moves());
    }
}
