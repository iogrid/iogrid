//! Whether a Mac stays awake on its charger, and how long it slept: asleep it hears of no order.
//!
//! One that takes builds stays awake by itself ([`iogrid_workload_ios::Runner::sleeps_when`]), until its owner says
//! no. With his yes it stays awake also when it takes none. He says it on the page of [`crate::services`], and it
//! counts at once.

use std::collections::VecDeque;
use std::time::{Duration, Instant, SystemTime};

use parking_lot::Mutex;
use serde::Serialize;
use tokio::sync::watch;

/// What the owner sees of it.
const DAY: Duration = Duration::from_secs(24 * 60 * 60);
/// Between two looks at the clocks.
const LOOK: Duration = Duration::from_secs(30);
/// Less is no sleep: the clock on the wall is set right now and then.
const LEAST: Duration = Duration::from_secs(10);

/// See the module.
#[derive(Debug)]
pub struct Awake {
    /// See [`crate::DaemonConfig::stays_awake`].
    owner: watch::Sender<Option<bool>>,
    slept: Mutex<Slept>,
}

/// The sleeps of the last day, each with its end.
#[derive(Debug)]
struct Slept {
    since: SystemTime,
    sleeps: VecDeque<(SystemTime, Duration)>,
}

/// How much of the last day a Mac slept, for the page.
#[derive(Debug, PartialEq, Eq, Serialize)]
pub(crate) struct LastDay {
    /// So many of the last hours are known: this program counts from its start.
    hours: u64,
    /// Asleep in that time.
    minutes: u64,
}

impl Slept {
    fn note(&mut self, now: SystemTime, slept: Duration) {
        if slept >= LEAST {
            self.sleeps.push_back((now, slept));
        }
        let old =
            |(end, _): &(SystemTime, Duration)| now.duration_since(*end).is_ok_and(|ago| ago > DAY);
        while self.sleeps.front().is_some_and(old) {
            self.sleeps.pop_front();
        }
    }

    /// `None`: there is not an hour to speak of.
    fn last_day(&self, now: SystemTime) -> Option<LastDay> {
        let known = now.duration_since(self.since).ok()?.min(DAY);
        let begin = now - known;
        // One that began before that counts with its end only.
        let part = |(end, slept): &(SystemTime, Duration)| {
            end.duration_since(begin).unwrap_or_default().min(*slept)
        };
        let all: Duration = self.sleeps.iter().map(part).sum();
        let hours = known.as_secs() / 3600;
        (hours > 0).then(|| LastDay {
            hours,
            minutes: all.min(known).as_secs() / 60,
        })
    }
}

impl Awake {
    pub(crate) fn new(owner: Option<bool>) -> Self {
        Self {
            owner: watch::Sender::new(owner),
            slept: Mutex::new(Slept {
                since: SystemTime::now(),
                sleeps: VecDeque::new(),
            }),
        }
    }

    /// The owner has said something about it.
    pub(crate) fn says(&self, owner: Option<bool>) {
        self.owner.send_replace(owner);
    }

    /// Whether he lets a Mac sleep that takes builds.
    pub(crate) fn may_sleep(&self) -> bool {
        *self.owner.borrow() == Some(false)
    }

    pub(crate) fn last_day(&self) -> Option<LastDay> {
        self.slept.lock().last_day(SystemTime::now())
    }

    /// Hold this Mac awake while its owner wants that, and count how long it sleeps. It does not end.
    pub(crate) async fn run(&self) {
        tokio::join!(self.hold(caffeinate), self.count());
    }

    /// `hold` gives something that holds it until it is dropped.
    async fn hold<T>(&self, hold: impl Fn() -> Option<T>) {
        let mut owner = self.owner.subscribe();
        let mut held = None;
        loop {
            let wants = *owner.borrow_and_update() == Some(true);
            if wants != held.is_some() {
                held = if wants { hold() } else { None };
            }
            // The sender is in `self`.
            let _ = owner.changed().await;
        }
    }

    /// The clock of an [`Instant`] stands while a Mac sleeps, the one on the wall goes on.
    async fn count(&self) {
        loop {
            let (up, wall) = (Instant::now(), SystemTime::now());
            tokio::time::sleep(LOOK).await;
            let slept = wall.elapsed().unwrap_or_default();
            let slept = slept.saturating_sub(up.elapsed());
            self.slept.lock().note(SystemTime::now(), slept);
        }
    }
}

/// `caffeinate -s` only holds on mains power, so a laptop on its battery still sleeps. It ends when it is dropped, and
/// with this program, however that ends.
#[cfg(target_os = "macos")]
fn caffeinate() -> Option<tokio::process::Child> {
    let me = std::process::id().to_string();
    let mut command = tokio::process::Command::new("/usr/bin/caffeinate");
    let child = command.args(["-s", "-w", &me]).kill_on_drop(true).spawn();
    match &child {
        Ok(_) => tracing::info!("this Mac stays awake while iogridd runs on mains power"),
        Err(e) => tracing::warn!(error = %e, "keep_awake is set but caffeinate does not start"),
    }
    child.ok()
}

#[cfg(not(target_os = "macos"))]
fn caffeinate() -> Option<()> {
    tracing::warn!("keep_awake only works on macOS; set the sleep mode in this system's settings");
    Some(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::Arc;

    const HOUR: Duration = Duration::from_secs(3600);
    const MINUTE: Duration = Duration::from_secs(60);

    #[tokio::test]
    async fn the_word_of_the_owner_counts_at_once() {
        // Each hold has a copy, so there are as many holds as copies.
        let held = Arc::new(());
        let holds = || Arc::strong_count(&held) - 1;
        let awake = Awake::new(None);
        let its = held.clone();
        let hold = awake.hold(move || Some(its.clone()));
        let says = async {
            let soon = |want: usize| async move {
                for _ in 0..200 {
                    tokio::time::sleep(Duration::from_millis(5)).await;
                    if holds() == want + 1 {
                        return;
                    }
                }
                panic!("{} holds, not {want}", holds() - 1);
            };
            soon(0).await;
            assert!(!awake.may_sleep());
            for (word, want) in [
                (Some(true), 1),
                (Some(true), 1),
                (Some(false), 0),
                (None, 0),
            ] {
                awake.says(word);
                soon(want).await;
                assert_eq!(awake.may_sleep(), word == Some(false));
            }
        };
        tokio::select! {
            () = hold => unreachable!("it does not end"),
            () = says => {}
        }
    }

    #[test]
    fn the_owner_sees_how_long_it_slept() {
        let since = SystemTime::now();
        let mut slept = Slept {
            since,
            sleeps: VecDeque::new(),
        };
        let is = |slept: &Slept, now, want: Option<(u64, u64)>| {
            let want = want.map(|(hours, minutes)| LastDay { hours, minutes });
            assert_eq!(slept.last_day(now), want);
        };
        is(&slept, since + 59 * MINUTE, None);
        is(&slept, since + HOUR, Some((1, 0)));
        // The clock was set right.
        slept.note(since + HOUR, Duration::from_secs(3));
        assert!(slept.sleeps.is_empty());
        slept.note(since + 3 * HOUR, 90 * MINUTE);
        slept.note(since + 5 * HOUR, 20 * MINUTE);
        is(&slept, since + 5 * HOUR, Some((5, 110)));
        // Of the first one, half an hour is still in the last day, and then nothing.
        is(&slept, since + 26 * HOUR + 30 * MINUTE, Some((24, 50)));
        slept.note(since + 28 * HOUR, Duration::ZERO);
        assert_eq!(slept.sleeps.len(), 1);
        is(&slept, since + 28 * HOUR, Some((24, 20)));
        // A clock that was set back.
        is(&slept, since - HOUR, None);
    }
}
