//! How often something may happen that the other end can ask for.

use std::time::{Duration, Instant};

/// So many at once, and then one in each `every`.
#[derive(Debug)]
pub(crate) struct Limit {
    most: u32,
    every: Duration,
    left: u32,
    /// Until when what is `left` has been counted.
    counted: Instant,
}

impl Limit {
    pub(crate) fn new(most: u32, every: Duration) -> Self {
        Self {
            most,
            every,
            left: most,
            counted: Instant::now(),
        }
    }

    /// Takes one, if there is one.
    pub(crate) fn take(&mut self) -> bool {
        self.take_at(Instant::now())
    }

    fn take_at(&mut self, now: Instant) -> bool {
        while self.left < self.most && now.duration_since(self.counted) >= self.every {
            self.counted += self.every;
            self.left += 1;
        }
        if self.left == self.most {
            self.counted = now;
        }
        if self.left == 0 {
            return false;
        }
        self.left -= 1;
        true
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn so_many_at_once_and_then_one_by_one() {
        let every = Duration::from_secs(5);
        let mut limit = Limit::new(3, every);
        let begin = Instant::now();
        let mut taken = |after: Duration, tries: u32| {
            (0..tries).filter(|_| limit.take_at(begin + after)).count()
        };
        assert_eq!(taken(Duration::ZERO, 100), 3);
        assert_eq!(taken(every - Duration::from_millis(1), 100), 0);
        assert_eq!(taken(every, 100), 1);
        assert_eq!(taken(every * 3, 100), 2);
        assert_eq!(taken(every * 100, 100), 3);
    }
}
