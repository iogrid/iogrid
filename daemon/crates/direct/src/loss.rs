//! Says to the other end that this one loses packets on their way. It chooses the way, and sees only what it loses
//! itself (docs/contracts/direct-v1.md, section 6).

use std::time::Duration;

use bytes::Bytes;
use quinn::Connection;

/// The datagram that says so.
const LOSSY: &[u8] = &[1];
/// One packet of so many. Our own control holds its speed until about there, see `pace`.
const OF: u64 = 20;
/// In how many packets that is counted, two times one after the other.
const IN: u64 = 200;

#[derive(Default)]
struct Losses {
    sent: u64,
    lost: u64,
    bad: u32,
}

impl Losses {
    /// Takes how many packets were sent and lost so far, and says whether too many are.
    fn look(&mut self, sent: u64, lost: u64) -> bool {
        let now = sent.saturating_sub(self.sent);
        if now < IN {
            return false;
        }
        let gone = lost.saturating_sub(self.lost);
        self.bad = if gone * OF < now { 0 } else { self.bad + 1 };
        (self.sent, self.lost) = (sent, lost);
        self.bad >= 2
    }
}

/// Looks as long as the connection lives.
pub(crate) async fn tell(conn: Connection) {
    let mut losses = Losses::default();
    let mut every = tokio::time::interval(Duration::from_secs(1));
    while conn.close_reason().is_none() {
        every.tick().await;
        let path = conn.stats().path;
        if losses.look(path.sent_packets, path.lost_packets) {
            // It may get lost as well. The next one comes in a second.
            let _ = conn.send_datagram(Bytes::from_static(LOSSY));
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn it_says_so_when_it_is_no_chance() {
        let mut l = Losses::default();
        assert!(!l.look(100, 90)); // too few to say
        assert!(!l.look(400, 100)); // once
        assert!(l.look(700, 115));
        assert!(l.look(1000, 130));
        assert!(!l.look(1300, 140)); // 1 in 30
        assert!(!l.look(1600, 200));
        assert!(l.look(1900, 215));
    }
}
