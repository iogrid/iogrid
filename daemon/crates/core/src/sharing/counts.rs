//! How much each guest has moved, as our server hears it once a minute: totals of this run of the program, as
//! [`iogrid_routing::traffic`] has them. The free share of somebody at the VPN is counted by them.

use std::collections::HashMap;
use std::time::{Duration, Instant};

use iogrid_home_vpn::GuestStatus;
use iogrid_routing::traffic::{Report, Told};
use uuid::Uuid;

/// A connection of a guest lasts a day at most.
const KEEPS: Duration = Duration::from_secs(25 * 60 * 60);

pub(crate) struct Counts {
    run: Uuid,
    all: HashMap<String, Count>,
}

struct Count {
    /// Before the guest went away and came again: the direct way counts from 0 then.
    before: (u64, u64),
    now: (u64, u64),
    here: bool,
    told: (u64, u64),
    seen: Instant,
}

impl Count {
    fn sum(&self) -> (u64, u64) {
        (self.before.0 + self.now.0, self.before.1 + self.now.1)
    }
}

impl Default for Counts {
    fn default() -> Self {
        let run = Uuid::new_v4();
        let all = HashMap::new();
        Self { run, all }
    }
}

impl Counts {
    /// What the direct way says of its guests now.
    pub fn see(&mut self, guests: &[GuestStatus]) {
        for count in self.all.values_mut() {
            count.here = false;
        }
        for guest in guests {
            let now = (guest.came, guest.went);
            let count = self.all.entry(guest.id.clone()).or_insert(Count {
                before: (0, 0),
                now: (0, 0),
                here: false,
                told: (0, 0),
                seen: Instant::now(),
            });
            if now.0 < count.now.0 || now.1 < count.now.1 {
                count.before = count.sum();
            }
            (count.now, count.here, count.seen) = (now, guest.direct.is_some(), Instant::now());
        }
        self.all.retain(|_, count| count.seen.elapsed() < KEEPS);
    }

    /// What our server has not heard yet.
    pub fn report(&self) -> Option<Report> {
        let news = self
            .all
            .iter()
            .filter(|(_, count)| count.sum() != count.told);
        let sessions: Vec<Told> = news
            .map(|(id, count)| {
                let (bytes_in, bytes_out) = count.sum();
                Told {
                    session_id: id.clone(),
                    bytes_in,
                    bytes_out,
                    handshake_age_s: count.here.then_some(0),
                }
            })
            .collect();
        let run = self.run;
        (!sessions.is_empty()).then_some(Report { run, sessions })
    }

    /// Our server has this one.
    pub fn arrived(&mut self, report: &Report) {
        for told in &report.sessions {
            if let Some(count) = self.all.get_mut(&told.session_id) {
                count.told = (told.bytes_in, told.bytes_out);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_guest_who_comes_again_goes_on_counting() {
        let guest = |came, went, direct| GuestStatus {
            id: "one".into(),
            direct,
            rtt_us: None,
            came,
            went,
            connections: 0,
        };
        let mut counts = Counts::default();
        counts.see(&[guest(0, 0, Some(true))]);
        assert_eq!(counts.report(), None, "nothing to tell");
        let told = |counts: &Counts| {
            let sessions = counts.report()?.sessions;
            assert_eq!(sessions.len(), 1);
            let one = &sessions[0];
            Some((one.bytes_in, one.bytes_out, one.handshake_age_s))
        };
        counts.see(&[guest(5, 50, Some(true))]);
        assert_eq!(told(&counts), Some((5, 50, Some(0))));
        let report = counts.report().unwrap();
        counts.see(&[guest(6, 60, Some(true))]);
        counts.arrived(&report);
        assert_eq!(told(&counts), Some((6, 60, Some(0))), "moved on meanwhile");

        // The home was there for nobody for a while.
        counts.see(&[]);
        assert_eq!(told(&counts), Some((6, 60, None)), "the last word is kept");
        counts.see(&[guest(1, 10, None)]);
        assert_eq!(told(&counts), Some((7, 70, None)));
        counts.arrived(&counts.report().unwrap());
        assert_eq!(counts.report(), None);
    }
}
