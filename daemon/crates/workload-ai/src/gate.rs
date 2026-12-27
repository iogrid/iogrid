//! Who may have a program next.
//!
//! A program keeps in its memory what is left of the calls that it has answered: a sound, a text, and what the
//! graphics chip made of them. So a running program belongs to one customer. As long as calls of that customer
//! come it stays as it is, and nobody waits for it to load. It ends, and a fresh one begins, before another
//! customer's first call, and when nothing has come for [`QUIET`]: then it loads while nobody waits.
//!
//! When two customers come at the same time the program does not change hands with every call, for it could do
//! nothing but load then. One keeps it, and the other one waits in line, for a time that has an end ([`SHARE`]).

use std::collections::VecDeque;
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use parking_lot::Mutex;
use tokio::sync::{oneshot, Notify};
use tokio::time::Instant;

/// After so long without a call nothing of a customer stays. Most programs load in 10 seconds, and a call that
/// comes just then waits for the rest of them: much less than this would meet the pauses of a conversation.
const QUIET: Duration = Duration::from_secs(60);
/// So long may a customer keep a program while another one waits for it, from the moment on in which it got it.
const SHARE: Duration = Duration::from_secs(30);
/// Somebody who has asked nothing for so long gives it up at once to another one who waits.
const PAUSE: Duration = Duration::from_secs(10);

/// Whose a call is: a mark that the door makes out of the workspace and the run. It tells the owner of this Mac
/// nothing, and only two that are the same mean something. A call without one is of somebody whom nobody knows,
/// and so it is never the same as any other.
#[derive(Debug, Clone)]
pub(crate) struct Whose(Option<Bytes>);

impl Whose {
    pub(crate) fn new(mark: Option<&[u8]>) -> Self {
        Self(mark.filter(|m| !m.is_empty()).map(Bytes::copy_from_slice))
    }

    fn is(&self, other: &Self) -> bool {
        self.0.is_some() && self.0 == other.0
    }
}

struct Waits {
    whose: Whose,
    since: Instant,
    go: oneshot::Sender<Seat>,
}

struct Line {
    /// In the order in which they came.
    waits: VecDeque<Waits>,
    /// Whose words the program may still have, and since when it is theirs. `None`: it is a fresh one.
    has: Option<(Whose, Instant)>,
    /// A fresh one was begun for this customer, who has waited longest.
    begun_for: Option<Whose>,
    /// It is loaded, and no call is at work.
    is_free: bool,
    /// The end of the last call.
    last: Instant,
}

enum Next {
    /// This one of those who wait.
    Goes(usize),
    /// First a fresh program, for this one if somebody waits.
    Fresh(Option<Whose>),
    /// Nothing before this moment, unless somebody comes.
    Nothing(Option<Instant>),
}

/// What [`Gate::serve`] has to do now.
enum Step {
    Give(oneshot::Sender<Seat>),
    Fresh,
    Wait(Option<Instant>),
}

impl Line {
    fn next(&self, now: Instant) -> Next {
        if !self.is_free {
            return Next::Nothing(None);
        }
        let Some((has, since)) = &self.has else {
            if self.waits.is_empty() {
                return Next::Nothing(None);
            }
            let first = self.begun_for.as_ref();
            let first = first.and_then(|f| self.waits.iter().position(|w| w.whose.is(f)));
            return Next::Goes(first.unwrap_or(0));
        };
        // Nobody can come back whom nobody knows.
        let after = |pause: Duration| match has.0 {
            Some(_) => self.last + pause,
            None => self.last,
        };
        let own = self.waits.iter().position(|w| w.whose.is(has));
        let other = self.waits.iter().find(|w| !w.whose.is(has));
        let until = match (own, other) {
            (Some(own), None) => return Next::Goes(own),
            (Some(own), Some(o)) if now < o.since.max(*since) + SHARE => return Next::Goes(own),
            (Some(_), Some(_)) => now,
            (None, Some(o)) => after(PAUSE).min(o.since.max(*since) + SHARE),
            (None, None) => after(QUIET),
        };
        if now < until {
            return Next::Nothing(Some(until));
        }
        Next::Fresh(other.map(|o| o.whose.clone()))
    }
}

/// The line before one program.
pub(crate) struct Gate {
    line: Mutex<Line>,
    /// Somebody came, or a call is over.
    changed: Notify,
}

impl Default for Gate {
    fn default() -> Self {
        Self {
            line: Mutex::new(Line {
                waits: VecDeque::new(),
                has: None,
                begun_for: None,
                is_free: false,
                last: Instant::now(),
            }),
            changed: Notify::new(),
        }
    }
}

/// The program, for one call. The next one gets it when this is dropped.
pub(crate) struct Seat(Arc<Gate>);

impl Drop for Seat {
    fn drop(&mut self) {
        let mut line = self.0.line.lock();
        line.is_free = true;
        line.last = Instant::now();
        drop(line);
        self.0.changed.notify_one();
    }
}

impl Gate {
    /// Waits until this customer has the program. `None` does not happen as long as somebody calls
    /// [`Gate::serve`].
    pub(crate) async fn seat(&self, whose: Whose) -> Option<Seat> {
        let (go, seat) = oneshot::channel();
        let since = Instant::now();
        self.line.lock().waits.push_back(Waits { whose, since, go });
        self.changed.notify_one();
        seat.await.ok()
    }

    /// To be called once for each program, when it is loaded: gives it to one call after the other, and returns
    /// when a fresh one has to come first.
    pub(crate) async fn serve(self: &Arc<Self>) {
        self.line.lock().is_free = true;
        loop {
            match self.step() {
                // Whoever has gone in this moment gives it back at once.
                Step::Give(go) => drop(go.send(Seat(Arc::clone(self)))),
                Step::Fresh => return,
                Step::Wait(None) => self.changed.notified().await,
                Step::Wait(Some(until)) => {
                    let _ = tokio::time::timeout_at(until, self.changed.notified()).await;
                }
            }
        }
    }

    fn step(&self) -> Step {
        let mut line = self.line.lock();
        line.waits.retain(|w| !w.go.is_closed());
        let now = Instant::now();
        let which = match line.next(now) {
            Next::Nothing(until) => return Step::Wait(until),
            Next::Fresh(whose) => {
                line.is_free = false;
                line.has = None;
                line.begun_for = whose;
                return Step::Fresh;
            }
            Next::Goes(which) => which,
        };
        let Some(goes) = line.waits.remove(which) else {
            return Step::Wait(None); // does not happen: next has just seen it
        };
        let had = line.has.take().filter(|(had, _)| had.is(&goes.whose));
        line.has = Some(had.unwrap_or((goes.whose, now)));
        line.begun_for = None;
        line.is_free = false;
        Step::Give(goes.go)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn whose(name: &str) -> Whose {
        Whose::new(Some(name.as_bytes()))
    }

    /// A program that takes `loads` to begin, and says in the order of time who got it and when a fresh one began.
    struct Mac {
        gate: Arc<Gate>,
        began: Instant,
        log: Arc<Mutex<Vec<(u64, String)>>>,
    }

    fn mac(loads: u64) -> Mac {
        let mac = Mac {
            gate: Arc::default(),
            began: Instant::now(),
            log: Arc::default(),
        };
        let (gate, log, began) = (Arc::clone(&mac.gate), Arc::clone(&mac.log), mac.began);
        tokio::spawn(async move {
            loop {
                gate.serve().await;
                log.lock().push((began.elapsed().as_secs(), "fresh".into()));
                tokio::time::sleep(Duration::from_secs(loads)).await;
            }
        });
        mac
    }

    impl Mac {
        /// A customer who asks, gets an answer after `works` seconds, waits `pause`, and asks again. Returns the
        /// longest time that a call has waited.
        fn asks(
            &self,
            name: &str,
            times: u64,
            works: u64,
            pause: u64,
        ) -> tokio::task::JoinHandle<u64> {
            let (gate, log, began) = (Arc::clone(&self.gate), Arc::clone(&self.log), self.began);
            let name = name.to_string();
            tokio::spawn(async move {
                let mut longest = 0;
                for _ in 0..times {
                    let came = Instant::now();
                    let seat = gate.seat(whose(&name)).await.unwrap();
                    longest = longest.max(came.elapsed().as_secs());
                    log.lock().push((began.elapsed().as_secs(), name.clone()));
                    tokio::time::sleep(Duration::from_secs(works)).await;
                    drop(seat);
                    tokio::time::sleep(Duration::from_secs(pause)).await;
                }
                longest
            })
        }

        fn log(&self) -> Vec<(u64, String)> {
            std::mem::take(&mut *self.log.lock())
        }
    }

    fn at(log: &[(u64, String)]) -> Vec<(u64, &str)> {
        log.iter().map(|(at, what)| (*at, what.as_str())).collect()
    }

    /// An interview: a call every few seconds, and nobody ever waits for a program that loads.
    #[tokio::test(start_paused = true)]
    async fn it_stays_warm_for_the_calls_of_one_customer() {
        let mac = mac(10);
        assert_eq!(mac.asks("a", 20, 2, 20).await.unwrap(), 0);
        assert!(mac.log().iter().all(|(_, what)| what == "a"));
    }

    /// Nothing stays for long, and the fresh one is loaded before anybody asks. It is not begun again and again.
    #[tokio::test(start_paused = true)]
    async fn after_a_quiet_minute_nothing_is_left() {
        let mac = mac(10);
        mac.asks("a", 1, 2, 0).await.unwrap();
        tokio::time::sleep(Duration::from_secs(600)).await;
        assert_eq!(at(&mac.log()), [(0, "a"), (62, "fresh")]);
        for name in ["a", "b"] {
            assert_eq!(mac.asks(name, 1, 1, 0).await.unwrap(), 0, "{name} waits");
            tokio::time::sleep(Duration::from_secs(90)).await;
        }
    }

    #[tokio::test(start_paused = true)]
    async fn another_customer_never_gets_a_program_that_was_used() {
        let mac = mac(10);
        for (name, pause) in [
            ("a", 1),
            ("b", 30),
            ("a", 59),
            ("b", 3),
            ("c", 100),
            ("a", 1),
        ] {
            mac.asks(name, 2, 1, 1).await.unwrap();
            tokio::time::sleep(Duration::from_secs(pause)).await;
        }
        let log = mac.log();
        for two in log.windows(2) {
            let same = two[0].1 == two[1].1;
            let fresh = two.iter().any(|(_, what)| what == "fresh");
            assert!(same || fresh, "{two:?} in {log:?}");
        }
        assert_eq!(log.iter().filter(|(_, what)| what != "fresh").count(), 12);
    }

    /// Two who never stop: each keeps it for its share, and the other one's wait has an end.
    #[tokio::test(start_paused = true)]
    async fn nobody_is_starved_and_it_does_not_change_hands_with_every_call() {
        let mac = mac(10);
        let all = [
            mac.asks("a", 200, 2, 1),
            mac.asks("b", 200, 2, 1),
            mac.asks("c", 200, 2, 1),
        ];
        tokio::time::sleep(Duration::from_secs(1200)).await;
        let log = mac.log();
        let of = |name: &str| log.iter().filter(|(_, what)| what == name).count();
        let changes = of("fresh");
        // A share of 30 seconds and 10 to load, over 20 minutes.
        assert!((25..=31).contains(&changes), "{changes} changes");
        for name in ["a", "b", "c"] {
            assert!(of(name) > 60, "{name} had {} calls", of(name));
        }
        for one in all {
            // Two others have their shares, and each of them ends with a call; and it loads three times.
            let waited = one.await.unwrap();
            assert!((60..=2 * (30 + 2) + 3 * 10).contains(&waited), "{waited} s");
        }
    }

    /// The next call of a customer stands in line before the one before it is over: it never looks silent.
    #[tokio::test(start_paused = true)]
    async fn who_always_has_a_call_in_line_makes_way_too() {
        let mac = mac(10);
        let calls = [(); 3].map(|()| mac.asks("a", 100, 2, 0));
        tokio::time::sleep(Duration::from_secs(5)).await;
        // The share, the call that is at work when it ends, and the time to load.
        let waited = mac.asks("b", 1, 1, 0).await.unwrap();
        assert!((40..=42).contains(&waited), "{waited} s");
        for calls in calls {
            calls.await.unwrap();
        }
        assert_eq!(
            mac.log().iter().filter(|(_, what)| what == "a").count(),
            300
        );
    }

    /// Whoever is silent for a while makes way at once, and does not keep it for the rest of the share.
    #[tokio::test(start_paused = true)]
    async fn who_is_silent_makes_way() {
        let mac = mac(10);
        mac.asks("a", 1, 2, 3).await.unwrap();
        // 3 seconds after the last word of a: 7 more, and 10 to load.
        assert_eq!(mac.asks("b", 1, 1, 40).await.unwrap(), 17);
        // 40 seconds are more than the pause.
        assert_eq!(mac.asks("a", 1, 1, 0).await.unwrap(), 10);
    }

    /// An older door says nothing about whose a call is.
    #[tokio::test(start_paused = true)]
    async fn whom_nobody_knows_is_nobody_twice() {
        for none in [None, Some(&b""[..])] {
            assert!(!Whose::new(none).is(&Whose::new(none)));
            let mac = mac(10);
            for waits in [0, 10] {
                let came = Instant::now();
                drop(mac.gate.seat(Whose::new(none)).await.unwrap());
                assert_eq!(came.elapsed().as_secs(), waits);
            }
            assert_eq!(at(&mac.log()), [(0, "fresh")]);
        }
    }

    /// Whoever has gone gets nothing, and no program begins anew for them.
    #[tokio::test(start_paused = true)]
    async fn who_has_gone_changes_nothing() {
        let mac = mac(10);
        let first = mac.gate.seat(whose("a")).await.unwrap();
        let other = mac.asks("b", 1, 1, 0);
        let own = mac.asks("a", 1, 1, 0);
        // Longer than the share: the other one would be next.
        tokio::time::sleep(Duration::from_secs(40)).await;
        other.abort();
        let _ = other.await;
        drop(first);
        assert_eq!(own.await.unwrap(), 40);
        assert_eq!(mac.asks("a", 1, 1, 0).await.unwrap(), 0);
        assert!(mac.log().iter().all(|(_, what)| what == "a"));
        // It is free also when somebody goes in the moment in which the seat comes.
        let gate = Arc::clone(&mac.gate);
        let goes = tokio::spawn(async move { gate.seat(whose("a")).await });
        tokio::task::yield_now().await;
        goes.abort();
        let _ = goes.await;
        assert_eq!(mac.asks("a", 1, 1, 0).await.unwrap(), 0);
    }
}
