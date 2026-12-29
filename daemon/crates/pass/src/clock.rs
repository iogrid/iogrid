//! The clock of a lease. Nobody can set it, and it goes on while the computer sleeps: a computer that wakes up after
//! a night must not go on with a pass of the evening.

use std::time::Duration;

/// How long it runs. Only the difference of two of them means something.
#[cfg(unix)]
pub fn now() -> Duration {
    use rustix::time::{clock_gettime, ClockId};
    // On Linux the monotonic clock stands still during sleep. On a Mac it does not.
    #[cfg(any(target_os = "linux", target_os = "android"))]
    const CLOCK: ClockId = ClockId::Boottime;
    #[cfg(not(any(target_os = "linux", target_os = "android")))]
    const CLOCK: ClockId = ClockId::Monotonic;
    let t = clock_gettime(CLOCK);
    Duration::new(
        u64::try_from(t.tv_sec).unwrap_or_default(),
        u32::try_from(t.tv_nsec).unwrap_or_default(),
    )
}

/// Windows counts the time of sleep in its performance counter, which is what `Instant` reads.
#[cfg(not(unix))]
pub fn now() -> Duration {
    use std::sync::OnceLock;
    use std::time::Instant;
    static BEGAN: OnceLock<Instant> = OnceLock::new();
    BEGAN.get_or_init(Instant::now).elapsed()
}
