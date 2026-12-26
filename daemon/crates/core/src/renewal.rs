//! Ends this program so that the system starts it again: the identity and the switches of the
//! owner are read at the start only.
//!
//! No customer loses his work by that. While builds may run here, the program first takes
//! nothing new and waits until the last one has ended.

use std::sync::atomic::{AtomicBool, Ordering::SeqCst};
use std::sync::Arc;

use tokio::sync::Notify;

/// The exit code for launchd, which starts the service again after any but 0.
pub const EXIT_CODE: i32 = 75;

/// See the module.
#[derive(Debug)]
pub struct Renewal {
    wanted: AtomicBool,
    /// Nobody works here, and nobody new can come.
    at_rest: AtomicBool,
    due: AtomicBool,
    shutdown: Arc<Notify>,
}

impl Renewal {
    /// `shutdown` ends the program.
    pub fn new(shutdown: Arc<Notify>) -> Self {
        Self {
            wanted: AtomicBool::new(false),
            // As long as nobody asks for builds there are none.
            at_rest: AtomicBool::new(true),
            due: AtomicBool::new(false),
            shutdown,
        }
    }

    /// Start again as soon as nobody works here.
    pub fn ask(&self) {
        self.wanted.store(true, SeqCst);
        self.look();
    }

    /// Whether the last build has ended and none can begin.
    pub fn set_at_rest(&self, yes: bool) {
        self.at_rest.store(yes, SeqCst);
        self.look();
    }

    fn look(&self) {
        if self.wanted.load(SeqCst) && self.at_rest.load(SeqCst) && !self.due.swap(true, SeqCst) {
            tracing::info!("starting again, to go on with what the owner has chosen");
            self.shutdown.notify_one();
        }
    }

    /// Whether it waits for that.
    pub fn is_wanted(&self) -> bool {
        self.wanted.load(SeqCst)
    }

    /// Why no build begins now.
    pub fn why_none(&self) -> Option<String> {
        self.is_wanted()
            .then(|| "it takes over your new choice when the last customer has ended".into())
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
        renewal.set_at_rest(false);
        renewal.ask();
        assert!(renewal.why_none().is_some() && !renewal.is_due() && !ends());
        renewal.set_at_rest(true);
        assert!(renewal.is_due() && ends());
        renewal.set_at_rest(true);
        assert!(!ends(), "once is enough");

        // Without any it does not wait, and a pause alone ends nothing.
        let renewal = Renewal::new(shutdown.clone());
        renewal.set_at_rest(true);
        assert!(!renewal.is_due() && !ends());
        renewal.ask();
        assert!(renewal.is_due() && ends());
    }
}
