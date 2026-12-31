//! Where the time goes, for the measurements of `e2e/vpn-direct` only: without the feature `clock` nothing of this is
//! in the program.

#[derive(Clone, Copy)]
pub enum Step {
    /// Datagrams out of the system.
    Receive,
    /// WireGuard, for what comes and what goes.
    Open,
    Seal,
    /// Our TCP, for what comes and what goes.
    Came,
    Next,
    /// Datagrams into the system.
    Send,
    /// Sockets to the internet, read and written.
    Read,
    Write,
}

#[cfg(feature = "clock")]
pub use real::{table, took};

#[cfg(feature = "clock")]
mod real {
    use super::Step;
    use std::sync::atomic::{AtomicU64, Ordering::Relaxed};
    use std::time::Instant;

    const NAMES: [&str; 8] = [
        "receive", "open", "seal", "came", "next", "send", "read", "write",
    ];
    static TIMES: [(AtomicU64, AtomicU64); 8] =
        [const { (AtomicU64::new(0), AtomicU64::new(0)) }; 8];

    pub fn took<T>(step: Step, work: impl FnOnce() -> T) -> T {
        let began = Instant::now();
        let result = work();
        let (time, count) = &TIMES[step as usize];
        time.fetch_add(began.elapsed().as_nanos() as u64, Relaxed);
        count.fetch_add(1, Relaxed);
        result
    }

    /// Milliseconds and calls of each step since the last question, as JSON.
    pub fn table() -> String {
        let all: serde_json::Map<_, _> = NAMES
            .iter()
            .zip(&TIMES)
            .map(|(name, (time, count))| {
                let ms = time.swap(0, Relaxed) as f64 / 1e6;
                let row = serde_json::json!({"ms": ms, "calls": count.swap(0, Relaxed)});
                ((*name).into(), row)
            })
            .collect();
        serde_json::json!({ "clock": all }).to_string()
    }
}

#[cfg(not(feature = "clock"))]
#[inline(always)]
pub fn took<T>(_step: Step, work: impl FnOnce() -> T) -> T {
    work()
}
