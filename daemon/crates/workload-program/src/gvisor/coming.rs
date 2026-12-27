//! An image on its way, and how long its order holds what it was promised.
//!
//! Nobody pays for a program before it is ready. So what an order holds until then it holds for nothing, and how
//! long that takes is up to its registry, which can be anybody's. Therefore it holds it only for as long as the
//! image takes over an ordinary line at home: some minutes, and more with each byte that has come. After that
//! the image is late. It comes on, but what its order holds is on offer again, and as soon as another program
//! needs that, the late one gives way.
//!
//! To unpack it has a time of its own. How long that takes is up to whoever made the image, and all others wait
//! for it.

use std::sync::atomic::{AtomicBool, Ordering::Relaxed};
use std::time::Duration;

use parking_lot::Mutex;
use tokio::time::Instant;

/// So much a second an ordinary line at home brings, 34 Mbit/s.
const ORDINARY: u64 = 4 << 20;
/// So many MiB of a packed image a slow computer unpacks in a second.
const UNPACKED: u32 = 32;

pub(super) struct Coming {
    patience: Duration,
    until: Mutex<Instant>,
    late: AtomicBool,
    /// Of several runs that need the same image one fetches it.
    pub(super) one: tokio::sync::Mutex<()>,
}

impl Coming {
    pub(super) fn new(patience: Duration) -> Self {
        Self {
            patience,
            until: Mutex::new(Instant::now() + patience),
            late: AtomicBool::new(false),
            one: tokio::sync::Mutex::default(),
        }
    }

    /// It may take so much longer, for a reason that is not its own.
    pub(super) fn more(&self, time: Duration) {
        *self.until.lock() += time;
    }

    /// So many bytes of it have come.
    pub(super) fn bytes(&self, many: usize) {
        let nanos = many as u64 * 1_000_000_000 / ORDINARY;
        self.more(Duration::from_nanos(nanos));
    }

    /// All of it is here, and it is unpacked now. What is left of the time to fetch it does not count for that.
    pub(super) fn unpacks(&self, mib: u32) {
        let time = Duration::from_secs(u64::from(mib / UNPACKED));
        *self.until.lock() = Instant::now() + self.patience + time;
    }

    /// Once late it stays so: its place may be on offer already.
    pub(super) fn late(&self) -> bool {
        if Instant::now() > self.until() {
            self.late.store(true, Relaxed);
        }
        self.late.load(Relaxed)
    }

    pub(super) fn until(&self) -> Instant {
        *self.until.lock()
    }

    /// Its time is up.
    #[cfg(test)]
    pub(super) fn is_up(&self) {
        *self.until.lock() = Instant::now();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test(start_paused = true)]
    async fn an_image_has_as_long_as_over_an_ordinary_line() {
        let coming = Coming::new(Duration::from_secs(300));
        tokio::time::advance(Duration::from_secs(299)).await;
        assert!(!coming.late());
        // 1 GB, a MiB at a time: four minutes and sixteen seconds.
        for _ in 0..1024 {
            coming.bytes(1 << 20);
        }
        tokio::time::advance(Duration::from_secs(256)).await;
        assert!(!coming.late());
        coming.more(Duration::from_secs(10));
        tokio::time::advance(Duration::from_secs(10)).await;
        assert!(!coming.late());
        tokio::time::advance(Duration::from_secs(2)).await;
        assert!(coming.late());
        coming.bytes(1 << 30);
        assert!(coming.late());
        coming.unpacks(1000);
        assert!(coming.late());
    }
}
