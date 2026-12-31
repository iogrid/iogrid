//! How much has gone through each connection, told to the Coordinator once a minute.
//!
//! The tunnel counts by the key of a customer, the Coordinator by the connection, and one phone can keep its key for
//! its next connection. So the [`Ledger`] knows which connection a key belongs to since when, and what the tunnel had
//! counted for the key at that moment. What it tells are totals since the start of this program, under a number of this
//! start (`run`): a report that comes twice, late or never changes nothing.
//!
//! Only how much, never what or where to.

use std::collections::HashMap;
use std::time::Duration;

use serde::Serialize;
use uuid::Uuid;

/// The reports about ended connections that wait while the Coordinator cannot be reached.
const MOST_WAITING: usize = 500;

/// What the tunnel has counted for one customer since it knows their key.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PeerCount {
    /// The key of the customer, as in `WireGuardPeer`.
    pub public_key: String,
    /// Bytes from the customer.
    pub bytes_in: u64,
    /// Bytes to the customer.
    pub bytes_out: u64,
    /// How long ago both sides agreed on keys; `None` while they never have.
    pub handshake_age: Option<Duration>,
}

/// One line of a report.
#[derive(Debug, Clone, Serialize, PartialEq, Eq)]
pub struct Told {
    /// The connection.
    pub session_id: String,
    /// Bytes from the customer.
    pub bytes_in: u64,
    /// Bytes to the customer.
    pub bytes_out: u64,
    /// An age and no time of day: the clock of a computer can be wrong.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub handshake_age_s: Option<u64>,
}

/// The body of `POST /v1/vpn/providers/{id}/traffic`.
#[derive(Debug, Clone, Serialize, PartialEq, Eq)]
pub struct Report {
    /// This start of the program.
    pub run: Uuid,
    /// The connections since then.
    pub sessions: Vec<Told>,
}

/// Which connection a key belongs to, and what was counted for the key before it.
#[derive(Debug)]
struct Stretch {
    session: String,
    before: (u64, u64),
    /// Of this connection, when the key belonged to another one in between.
    earlier: (u64, u64),
}

impl Stretch {
    fn told(&self, count: &PeerCount) -> Told {
        Told {
            session_id: self.session.clone(),
            bytes_in: self.earlier.0 + count.bytes_in.saturating_sub(self.before.0),
            bytes_out: self.earlier.1 + count.bytes_out.saturating_sub(self.before.1),
            handshake_age_s: count.handshake_age.map(|age| age.as_secs()),
        }
    }
}

/// See the head of this file.
#[derive(Debug)]
pub struct Ledger {
    run: Uuid,
    open: HashMap<String, Stretch>,
    /// The last word about connections that have ended, until it has arrived.
    ended: Vec<Told>,
    /// What went through connections that are still there and have no key at the moment.
    aside: HashMap<String, (u64, u64)>,
}

impl Default for Ledger {
    fn default() -> Self {
        Self {
            run: Uuid::new_v4(),
            open: HashMap::new(),
            ended: Vec::new(),
            aside: HashMap::new(),
        }
    }
}

impl Ledger {
    /// From now on `key` belongs to `session`. `count` is what the tunnel has for the key at this moment.
    pub fn begins(&mut self, key: &str, session: &str, count: Option<&PeerCount>) {
        if self.open.get(key).is_some_and(|s| s.session == session) {
            return;
        }
        if let (Some(old), Some(count)) = (self.open.get(key), count) {
            let told = old.told(count);
            let sums = (told.bytes_in, told.bytes_out);
            self.aside.insert(told.session_id.clone(), sums);
            self.ended.push(told);
        }
        let stretch = Stretch {
            session: session.to_owned(),
            before: count.map_or((0, 0), |c| (c.bytes_in, c.bytes_out)),
            earlier: self.aside.remove(session).unwrap_or_default(),
        };
        self.open.insert(key.to_owned(), stretch);
    }

    /// Forgets the connections that are over: none of them comes back.
    pub fn knows_only(&mut self, is_there: impl Fn(&str) -> bool) {
        self.aside.retain(|session, _| is_there(session));
    }

    /// Everything there is to tell. `stays` says whether the connection of a key goes on; one that does not is told
    /// about for the last time. Ask before the tunnel forgets the key.
    pub fn report(&mut self, counts: &[PeerCount], stays: impl Fn(&str) -> bool) -> Report {
        let counts: HashMap<&str, &PeerCount> =
            counts.iter().map(|c| (c.public_key.as_str(), c)).collect();
        let mut sessions = Vec::new();
        let ended = &mut self.ended;
        self.open.retain(|key, stretch| {
            let told = counts.get(key.as_str()).map(|c| stretch.told(c));
            if stays(key) {
                sessions.extend(told);
                return true;
            }
            ended.extend(told);
            false
        });
        // The oldest go first. Without a Coordinator for so long there is nobody new either.
        let surplus = ended.len().saturating_sub(MOST_WAITING);
        ended.drain(..surplus);
        sessions.extend(ended.iter().cloned());
        Report {
            run: self.run,
            sessions,
        }
    }

    /// The Coordinator has the last report.
    pub fn arrived(&mut self) {
        self.ended.clear();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn count(key: &str, bytes_in: u64, bytes_out: u64) -> PeerCount {
        PeerCount {
            public_key: key.into(),
            bytes_in,
            bytes_out,
            handshake_age: Some(Duration::from_millis(61_900)),
        }
    }

    fn told(session: &str, bytes_in: u64, bytes_out: u64) -> Told {
        Told {
            session_id: session.into(),
            bytes_in,
            bytes_out,
            handshake_age_s: Some(61),
        }
    }

    #[test]
    fn a_connection_is_told_with_its_total_each_time() {
        let mut ledger = Ledger::default();
        ledger.begins("ann", "first", None);
        let one = ledger.report(&[count("ann", 5, 50), count("nobody", 9, 9)], |_| true);
        assert_eq!(one.sessions, [told("first", 5, 50)]);
        ledger.arrived();
        ledger.begins("ann", "first", Some(&count("ann", 6, 60))); // each poll names it again
        let two = ledger.report(&[count("ann", 7, 70)], |_| true);
        assert_eq!(two.sessions, [told("first", 7, 70)]);
        assert_eq!(one.run, two.run);
        assert_ne!(one.run, Ledger::default().run);
    }

    #[test]
    fn the_same_phone_connects_again() {
        let mut ledger = Ledger::default();
        ledger.begins("ann", "first", None);
        ledger.begins("ann", "second", Some(&count("ann", 5, 50)));
        let report = ledger.report(&[count("ann", 8, 90)], |_| true);
        assert_eq!(
            report.sessions,
            [told("second", 3, 40), told("first", 5, 50)]
        );
    }

    #[test]
    fn a_connection_that_comes_back_goes_on_counting() {
        let mut ledger = Ledger::default();
        ledger.begins("ann", "hers", None);
        ledger.begins("ann", "another", Some(&count("ann", 5, 50)));
        ledger.knows_only(|_| true);
        ledger.begins("ann", "hers", Some(&count("ann", 6, 60)));
        let report = ledger.report(&[count("ann", 9, 90)], |_| true);
        assert_eq!(report.sessions[0], told("hers", 8, 80));
        ledger.begins("ann", "another", Some(&count("ann", 9, 90)));
        ledger.knows_only(|session| session == "another");
        assert!(ledger.aside.is_empty(), "hers is over");
    }

    #[test]
    fn the_last_word_is_repeated_until_it_has_arrived() {
        let mut ledger = Ledger::default();
        ledger.begins("ann", "first", None);
        let last = [told("first", 5, 50)];
        assert_eq!(
            ledger.report(&[count("ann", 5, 50)], |_| false).sessions,
            last
        );
        // The tunnel has forgotten the key, and the Coordinator did not answer.
        assert_eq!(ledger.report(&[], |_| true).sessions, last);
        ledger.arrived();
        assert!(ledger.report(&[], |_| true).sessions.is_empty());
    }

    #[test]
    fn no_endless_list_without_a_coordinator() {
        let mut ledger = Ledger::default();
        for n in 0..MOST_WAITING + 3 {
            ledger.begins("ann", &format!("{n}"), Some(&count("ann", n as u64, 0)));
        }
        let report = ledger.report(&[], |_| true);
        assert_eq!(report.sessions.len(), MOST_WAITING);
        assert_eq!(
            report.sessions[MOST_WAITING - 1].session_id,
            format!("{}", MOST_WAITING + 1)
        );
    }
}
