//! The owner of the Mac comes first. A model stays loaded for months, so unlike a build it must not hold memory
//! that somebody needs who works at the Mac, nor empty a battery. While that is so nothing of ours runs here.

use std::time::Duration;

use tokio::time::Instant;

use crate::look;

/// How often macOS is asked.
pub const LOOK: Duration = Duration::from_secs(15);
/// After macOS was short of memory it stays away for so long, and longer when that comes again soon: else it
/// would load gigabytes, be in the way, and leave, again and again.
const RESTS: Duration = Duration::from_secs(10 * 60);
const RESTS_AT_MOST: Duration = Duration::from_secs(2 * 3600);
/// Who had enough memory for so long after a rest begins anew.
const ENOUGH: Duration = Duration::from_secs(3600);

const BATTERY: &str = "this Mac runs on its battery. It goes on when it has power again";
const MEMORY: &str = "this Mac needs its memory for itself. It goes on by itself when that is over";

/// What macOS has said, look after look.
#[derive(Debug, Default)]
pub struct Needs {
    /// So many looks in a row it was short of memory. One alone is often over in a moment.
    short: u32,
    rest: Duration,
    until: Option<Instant>,
}

impl Needs {
    /// Asks macOS. `Some`: nothing of ours runs now, and why.
    pub async fn look(&mut self) -> Option<&'static str> {
        let (battery, short) = tokio::join!(look::on_battery(), look::short_of_memory());
        self.now(battery, short)
    }

    fn now(&mut self, battery: bool, short: bool) -> Option<&'static str> {
        let now = Instant::now();
        let before = self.short;
        self.short = if short { before + 1 } else { 0 };
        if self.short == 2 {
            let again = self.until.is_some_and(|u| now < u + ENOUGH);
            self.rest = if again {
                (self.rest * 2).min(RESTS_AT_MOST)
            } else {
                RESTS
            };
        }
        if self.short >= 2 {
            // From its end on, and not from its beginning.
            self.until = Some(now + self.rest);
        }
        if battery {
            return Some(BATTERY);
        }
        self.until.filter(|u| now < *u).map(|_| MEMORY)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test(start_paused = true)]
    async fn nothing_runs_on_a_battery() {
        let mut needs = Needs::default();
        assert_eq!(needs.now(false, false), None);
        assert_eq!(needs.now(true, false), Some(BATTERY));
        assert_eq!(needs.now(false, false), None);
    }

    #[tokio::test(start_paused = true)]
    async fn who_needs_the_memory_has_it_for_a_while() {
        let mut needs = Needs::default();
        // A moment is no reason to leave.
        for short in [true, false, true, false] {
            assert_eq!(needs.now(false, short), None);
            tokio::time::advance(LOOK).await;
        }
        let mut rests = Vec::new();
        for _ in 0..6 {
            assert_eq!(needs.now(false, true), None);
            tokio::time::advance(LOOK).await;
            for _ in 0..3 {
                assert_eq!(needs.now(false, true), Some(MEMORY));
                tokio::time::advance(LOOK).await;
            }
            let mut looks = 1;
            while needs.now(false, false).is_some() {
                tokio::time::advance(LOOK).await;
                looks += 1;
            }
            rests.push((LOOK * looks).as_secs() / 60);
        }
        assert_eq!(rests, [10, 20, 40, 80, 120, 120], "in minutes");
        tokio::time::advance(ENOUGH).await;
        assert_eq!(needs.now(false, true), None);
        assert_eq!(needs.now(false, true), Some(MEMORY));
        tokio::time::advance(RESTS).await;
        assert_eq!(needs.now(false, false), None, "it begins anew");
    }
}
