//! A model that breaks here again and again.
//!
//! The service orders one of our own models anew for as long as it is offered, and that is right when it had to
//! give way to a build. One that breaks would load gigabytes into somebody's memory every minute, without an end.
//! So it rests after each fault, longer each time. After [`GIVES_UP`] faults, one soon after the other, it
//! "does not work here": the owner reads why, and it gets no customers until this Mac has measured it again.

use std::collections::HashMap;
use std::time::Duration;

use parking_lot::Mutex;
use tokio::sync::Notify;
use tokio::time::Instant;

/// How long it rests after the first fault, the second one and so on.
const RESTS: [Duration; 5] = [
    Duration::from_secs(60),
    Duration::from_secs(5 * 60),
    Duration::from_secs(3600),
    Duration::from_secs(6 * 3600),
    Duration::from_secs(24 * 3600),
];
/// From this fault on it is measured again before it gets customers.
const GIVES_UP: usize = 3;
/// After a run of this length the count begins anew.
const WENT_WELL: Duration = Duration::from_secs(3600);
/// Two programs with one model that break within so long have one cause.
const AT_ONCE: Duration = Duration::from_secs(10);

/// The faults of all models of this Mac, for as long as iogridd runs.
#[derive(Default)]
pub(crate) struct Brake {
    faults: Mutex<HashMap<&'static str, Faults>>,
    one: Notify,
}

struct Faults {
    count: usize,
    at: Instant,
    last: String,
    rests_until: Instant,
    measured: bool,
}

/// Why a model does not work here.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct GaveUp {
    /// The last fault, and how many there were.
    pub why: String,
    /// So long it still rests before it may be measured again.
    pub rests: Duration,
}

impl Brake {
    /// A program of ours has ended by a fault, after so long.
    pub(crate) fn broke(&self, model: &'static str, ran: Duration, why: &str) {
        let mut faults = self.faults.lock();
        // The other one of two, which ran at the last fault already.
        let same = |f: &Faults| f.at.elapsed() < AT_ONCE.min(ran);
        if faults.get(model).is_some_and(same) {
            tracing::warn!(model, %why, "another program for AI has broken with it");
            return;
        }
        let before = faults.get(model).map_or(0, |f| f.count);
        let count = if ran < WENT_WELL { before + 1 } else { 1 };
        let rests = RESTS[count.min(RESTS.len()) - 1];
        tracing::warn!(model, count, ?rests, %why, "a program for AI has broken and rests");
        let now = Faults {
            count,
            at: Instant::now(),
            last: why.into(),
            rests_until: Instant::now() + rests,
            measured: false,
        };
        faults.insert(model, now);
        drop(faults);
        self.one.notify_one();
    }

    /// Whether it gets no customers now.
    pub(crate) fn holds(&self, model: &str) -> bool {
        self.faults
            .lock()
            .get(model)
            .is_some_and(|f| f.rests_until > Instant::now() || (f.count >= GIVES_UP && !f.measured))
    }

    /// Whether it has to be measured again, and what the owner reads until then.
    pub(crate) fn gave_up(&self, model: &str) -> Option<GaveUp> {
        let faults = self.faults.lock();
        let f = faults
            .get(model)
            .filter(|f| f.count >= GIVES_UP && !f.measured)?;
        Some(GaveUp {
            why: format!("{}, {} times one soon after the other", f.last, f.count),
            rests: f.rests_until.saturating_duration_since(Instant::now()),
        })
    }

    /// This Mac has measured it, and it worked. The faults still count: with the next one it rests longer.
    pub(crate) fn measured(&self, model: &str) {
        if let Some(f) = self.faults.lock().get_mut(model) {
            f.measured = true;
            f.rests_until = Instant::now();
        }
    }

    /// Returns after a fault, also after one since the last call of this.
    pub(crate) async fn one_broke(&self) {
        self.one.notified().await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const MINUTE: Duration = Duration::from_secs(60);

    #[tokio::test(start_paused = true)]
    async fn the_rest_grows_and_then_it_is_measured_first() {
        let brake = Brake::default();
        assert!(!brake.holds("w"));
        for (minutes, gives_up) in [
            (1, false),
            (5, false),
            (60, true),
            (360, true),
            (1440, true),
        ] {
            brake.broke("w", MINUTE, "w has ended by itself with 9");
            assert_eq!(brake.gave_up("w").is_some(), gives_up);
            tokio::time::advance(MINUTE * minutes - Duration::from_secs(1)).await;
            assert!(brake.holds("w"), "after {minutes} minutes less a second");
            tokio::time::advance(Duration::from_secs(1)).await;
            // From the third fault on time alone does not bring it back.
            assert_eq!(brake.holds("w"), gives_up);
            brake.measured("w");
            assert!(!brake.holds("w") && brake.gave_up("w").is_none());
        }
        brake.broke("w", MINUTE, "w needed too much memory");
        let gave_up = brake.gave_up("w").unwrap();
        assert_eq!(gave_up.rests, MINUTE * 1440);
        let why = "w needed too much memory, 6 times one soon after the other";
        assert_eq!(gave_up.why, why);
        assert!(!brake.holds("another"));
    }

    /// The driver of the graphics chip begins anew, for instance, and both copies of a model end with it.
    #[tokio::test(start_paused = true)]
    async fn two_that_break_at_the_same_moment_are_one_fault() {
        let brake = Brake::default();
        for minutes in [1, 5] {
            brake.broke("w", MINUTE, "w has ended by itself with 9");
            tokio::time::advance(Duration::from_secs(1)).await;
            brake.broke("w", MINUTE, "w has ended by itself with 9");
            assert!(brake.gave_up("w").is_none());
            tokio::time::advance(MINUTE * minutes - Duration::from_secs(2)).await;
            assert!(brake.holds("w"));
            tokio::time::advance(Duration::from_secs(1)).await;
            assert!(!brake.holds("w"), "after {minutes} minutes");
        }
        // One that has begun after the fault breaks anew, however soon.
        brake.broke("w", Duration::ZERO, "no such device");
        brake.broke("w", Duration::ZERO, "no such device");
        let why = "no such device, 4 times one soon after the other";
        assert_eq!(brake.gave_up("w").unwrap().why, why);
    }

    #[tokio::test(start_paused = true)]
    async fn one_fault_in_a_day_is_no_fault_again_and_again() {
        let brake = Brake::default();
        for _ in 0..10 {
            brake.broke("w", WENT_WELL, "it has ended");
            assert!(brake.gave_up("w").is_none());
            tokio::time::advance(MINUTE).await;
            assert!(!brake.holds("w"));
        }
    }
}
