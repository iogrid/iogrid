//! How much goes to addresses from which nobody has answered yet: docs/contracts/vpn-way-v1.md, section 5. A stranger says
//! where he is, and it can be somebody else's address. Each port that is asked there is also one more entry in the table of
//! the router here. A budget belongs to the one who comes and not to an introduction, so a new one does not begin it anew.
//! The Go end has the same (`vpn/way/budget.go`).

use std::cell::RefCell;
use std::rc::Rc;

use crate::guests::Bucket;
use crate::tcp::Time;

/// Seconds between two turns of many packets, and between two of the same stranger once he has had two.
const TURN: f64 = 20.0;
const TURN_OF_ONE: f64 = 60.0;
/// Questions to the addresses that a stranger has named. He names six, and each is asked seven times in a round.
const QUESTIONS: f64 = 300.0;
const QUESTIONS_A_SECOND: f64 = 10.0;
/// So many strangers may ask for all that at the same time.
const AT_ONCE: f64 = 4.0;

type Shared = Rc<RefCell<Bucket>>;

/// For one of them: his own buckets, and then those of all strangers together.
#[derive(Debug, Clone)]
pub struct Budget {
    questions: Vec<Shared>,
    /// Ports are guessed, or many sockets ask.
    turns: Vec<Shared>,
}

/// For all strangers together.
#[derive(Debug, Clone)]
pub struct Strangers {
    questions: Shared,
    turns: Shared,
}

fn shared(most: f64, a_second: f64) -> Shared {
    Rc::new(RefCell::new(Bucket::new(most, a_second)))
}

/// One out of each of them, or none.
fn take(all: &[Shared], now: Time) -> bool {
    // Each of them is looked at, so that each knows the time.
    let free = all.iter().filter(|b| b.borrow_mut().has(now)).count();
    let may = free == all.len();
    if may {
        for one in all {
            one.borrow_mut().take(1.0);
        }
    }
    may
}

impl Default for Strangers {
    fn default() -> Self {
        Self {
            questions: shared(QUESTIONS * AT_ONCE, QUESTIONS_A_SECOND * AT_ONCE),
            turns: shared(1.0, 1.0 / TURN),
        }
    }
}

impl Strangers {
    pub fn one_more(&self) -> Budget {
        let questions = shared(QUESTIONS, QUESTIONS_A_SECOND);
        Budget {
            questions: vec![questions, self.questions.clone()],
            turns: vec![shared(2.0, 1.0 / TURN_OF_ONE), self.turns.clone()],
        }
    }
}

impl Budget {
    /// For an introduction of the owner's own device, which says the truth.
    pub fn own() -> Self {
        Self {
            questions: vec![shared(QUESTIONS, QUESTIONS_A_SECOND)],
            turns: vec![shared(1.0, 1.0 / TURN)],
        }
    }

    /// Whether one more question may go to an address that he has named.
    pub fn question(&self, now: Time) -> bool {
        take(&self.questions, now)
    }

    /// Whether many packets may go now.
    pub fn turn(&self, now: Time) -> bool {
        take(&self.turns, now)
    }

    /// When the next turn is, after a no.
    pub fn next_turn(&self) -> Time {
        let all = self.turns.iter().map(|t| t.borrow().when());
        all.max().unwrap_or(0)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const S: Time = 1_000_000;

    #[test]
    fn one_turn_at_a_time_for_all_strangers_and_two_for_one_of_them() {
        let all = Strangers::default();
        let (one, two) = (all.one_more(), all.one_more());
        assert!(one.turn(S));
        assert!(!one.turn(S) && !two.turn(S) && !all.one_more().turn(20 * S));
        assert!((21 * S..21 * S + 10).contains(&two.next_turn()));
        // The same one again, and then another one is before him.
        assert!(one.turn(22 * S));
        assert!(!one.turn(43 * S) && two.turn(43 * S));
        let turns = (44..644).filter(|s| one.turn(s * S)).count();
        assert!((9..=11).contains(&turns), "{turns} in ten minutes");
        // The owner's own devices wait for none of them.
        assert!(Budget::own().turn(44 * S));
    }

    #[test]
    fn so_many_questions_and_then_ten_a_second() {
        let all = Strangers::default();
        let one = all.one_more();
        let asked = (0..100_000).filter(|i| one.question(S + i * 100)).count();
        assert!((395..=405).contains(&asked), "{asked} in ten seconds");
        // Whoever comes as somebody else each time has no more than four of them.
        let asked = (0..100_000).filter(|i| all.one_more().question(11 * S + i * 100));
        let asked = asked.count();
        assert!((1595..=1605).contains(&asked), "{asked} in ten seconds");
    }
}
