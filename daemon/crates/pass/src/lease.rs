//! Keeps a room alive: it asks for a pass, asks again when half of its time is over, and closes the room when none
//! comes. Pattern: lease. Contract, section 5.

use std::time::Duration;

use async_trait::async_trait;
use rand::Rng;
use tokio::time::sleep;

use crate::office::AskProof;
use crate::{encode, sha256, Ask, Keys, No, Office, Room};

/// After a failure.
const AGAIN: Duration = Duration::from_secs(10);
/// So often it looks whether the pass is over: a sleep of the computer is not in the time of the program.
const LOOK: Duration = Duration::from_secs(5);

/// What the hardware or the system of this computer says about it. There is none yet.
pub struct Proof {
    pub kind: String,
    pub evidence: Vec<u8>,
}

/// Something that can prove what this computer is. `bound` has to be in what it signs.
/// Shows what the computer is. The system may take long for it, so this must give the thread back while it waits
/// (`spawn_blocking` for a call that does not): the end of the lease is looked at on the same one.
#[async_trait]
pub trait Proves: Send + Sync {
    async fn prove(&self, bound: &[u8; 32]) -> Result<Proof, String>;
}

/// Why a room was closed.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Over {
    /// Its pass was over, and there was no new one.
    NotRenewed,
    /// A code of the contract.
    Refused(String),
    /// It was closed here.
    Closed,
}

/// Returns when the room is closed. Whoever ends the work closes the room; dropping this does not.
///
/// The end of the lease waits for no answer: not for ours, and not for the system's, when that has to prove something.
pub async fn keep(room: &Room, office: &dyn Office, proves: Option<&dyn Proves>) -> Over {
    tokio::select! {
        biased;
        over = ended(room) => over,
        code = renew(room, office, proves) => {
            room.close();
            Over::Refused(code)
        }
    }
}

/// Returns when the room is closed or its pass is over; then its key is wiped.
async fn ended(room: &Room) -> Over {
    loop {
        if room.is_closed() {
            return Over::Closed;
        }
        let left = room.left();
        if left == Duration::ZERO {
            return Over::NotRenewed;
        }
        sleep(left.min(LOOK)).await;
    }
}

/// Asks for one pass after the other, and returns the code of a final refusal.
async fn renew(room: &Room, office: &dyn Office, proves: Option<&dyn Proves>) -> String {
    let mut keys = Keys::default();
    loop {
        let asked = room.now();
        let next = match ask(room, office, proves, &mut keys, asked).await {
            Ok(good) => asked + good / 2,
            Err(No::Never(code)) => return code,
            Err(No::Later(why)) => {
                tracing::warn!(run = %room.run(), %why, "no pass for the room yet");
                room.now() + AGAIN + AGAIN.mul_f64(rand::thread_rng().gen_range(0.0..0.5))
            }
        };
        loop {
            let wait = next.saturating_sub(room.now());
            if wait == Duration::ZERO {
                break;
            }
            sleep(wait.min(LOOK)).await;
        }
    }
}

async fn ask(
    room: &Room,
    office: &dyn Office,
    proves: Option<&dyn Proves>,
    keys: &mut Keys,
    asked: Duration,
) -> Result<Duration, No> {
    let mut question = Ask {
        room: encode(&room.public()),
        version: room.version().into(),
        proof: None,
    };
    if let Some(proves) = proves {
        let challenge = office.challenge(room.run()).await?;
        let bound = binding(&challenge, room.run(), &room.public());
        let proof = proves.prove(&bound).await.map_err(No::Later)?;
        question.proof = Some(AskProof {
            kind: proof.kind,
            challenge: encode(&challenge),
            evidence: encode(&proof.evidence),
        });
    }
    let text = office.pass(room.run(), &question).await?;
    if let Ok(good) = room.take(&text, keys, asked) {
        return Ok(good);
    }
    // The key that signs may be a new one.
    *keys = office.keys().await?;
    room.take(&text, keys, asked).map_err(No::Later)
}

/// What a proof has to cover, so that it is good for this room and this question only.
fn binding(challenge: &[u8; 32], run: &str, room: &[u8; 32]) -> [u8; 32] {
    sha256(&[b"iogrid proof 1\0", challenge, run.as_bytes(), room])
}

#[cfg(test)]
mod tests {
    use std::collections::VecDeque;
    use std::sync::Arc;

    use parking_lot::Mutex;
    use tokio::time::Instant;

    use super::*;
    use crate::vectors::{self, vectors, BEGINS, OURS, RUN};

    #[test]
    fn a_proof_covers_what_the_contract_says() {
        let v = vectors();
        for b in v["bindings"].as_array().unwrap() {
            let bytes = |name: &str| crate::decode_key(b[name].as_str().unwrap()).unwrap();
            let sum = binding(
                &bytes("challenge"),
                b["run"].as_str().unwrap(),
                &bytes("room"),
            );
            let hex: String = sum.iter().map(|b| format!("{b:02x}")).collect();
            assert_eq!(hex, b["sha256"].as_str().unwrap());
        }
    }

    /// Gives these answers, one after the other, and then none.
    struct Answers {
        rest: Mutex<VecDeque<Result<String, No>>>,
        asks: Mutex<Vec<(Duration, Ask)>>,
        began: Instant,
    }

    #[async_trait]
    impl Office for Answers {
        async fn keys(&self) -> Result<Keys, No> {
            Ok(vectors::keys())
        }
        async fn challenge(&self, _: &str) -> Result<[u8; 32], No> {
            Ok([7; 32])
        }
        async fn pass(&self, _: &str, ask: &Ask) -> Result<String, No> {
            self.asks.lock().push((self.began.elapsed(), ask.clone()));
            let next = self.rest.lock().pop_front();
            next.unwrap_or(Err(No::Later("nobody is there".into())))
        }
    }

    fn answers(all: Vec<Result<String, No>>) -> (Arc<Room>, Answers) {
        let began = Instant::now();
        let clock = Arc::new(move || began.elapsed());
        let office = Answers {
            rest: Mutex::new(all.into()),
            asks: Mutex::default(),
            began,
        };
        (Arc::new(vectors::room(clock)), office)
    }

    fn pass(later: i64, level: &str) -> Result<String, No> {
        Ok(vectors::sign(&OURS, BEGINS + later, level, RUN))
    }

    #[tokio::test(start_paused = true)]
    async fn it_renews_at_half_time_and_closes_when_nothing_comes() {
        let (room, office) = answers(vec![pass(0, "sealed"), pass(300, "sealed")]);
        assert!(!room.is_open());
        assert_eq!(keep(&room, &office, None).await, Over::NotRenewed);
        assert!(room.is_closed());
        // The second pass was asked for after 300 s, so it was over after 900.
        let end = office.began.elapsed().as_secs();
        assert!((900..=905).contains(&end), "it closed after {end} s");
        let asks = office.asks.lock();
        let at: Vec<u64> = asks.iter().map(|(at, _)| at.as_secs()).collect();
        assert_eq!(at[..2], [0, 300]);
        assert_eq!(at[2], 600);
        // Then every 10 to 15 s.
        assert!(
            at[2..]
                .windows(2)
                .all(|two| (9..=20).contains(&(two[1] - two[0]))),
            "{at:?}"
        );
        assert!(asks
            .iter()
            .all(|(_, ask)| ask.room == encode(&room.public())));
    }

    #[tokio::test(start_paused = true)]
    async fn it_waits_for_the_first_pass() {
        let not_yet = || Err(No::Later("not yet".into()));
        let (room, office) = answers(vec![not_yet(), not_yet(), pass(0, "standard")]);
        let keeping = tokio::spawn({
            let room = room.clone();
            async move { keep(&room, &office, None).await }
        });
        sleep(Duration::from_secs(60)).await;
        assert!(room.is_open());
        room.close();
        assert_eq!(keeping.await.unwrap(), Over::Closed);
    }

    #[tokio::test(start_paused = true)]
    async fn a_final_refusal_closes_at_once() {
        let (room, office) = answers(vec![pass(0, "standard"), Err(No::Never("no_run".into()))]);
        let over = keep(&room, &office, None).await;
        assert_eq!(over, Over::Refused("no_run".into()));
        assert!(room.is_closed());
        assert_eq!(office.began.elapsed().as_secs(), 300);
    }

    /// None of these keeps a room alive: a pass that it had, one of another level, for another run, or signed by
    /// somebody else.
    #[tokio::test(start_paused = true)]
    async fn a_wrong_pass_renews_nothing() {
        let same = pass(0, "sealed");
        let foreign = vectors::sign(&OURS, BEGINS + 300, "sealed", vectors::ORDER);
        let forged = vectors::sign(&[3; 32], BEGINS + 300, "sealed", RUN);
        for wrong in [same.clone(), pass(300, "standard"), Ok(foreign), Ok(forged)] {
            let (room, office) = answers(vec![same.clone(), wrong.clone()]);
            assert_eq!(keep(&room, &office, None).await, Over::NotRenewed);
            let end = office.began.elapsed().as_secs();
            assert!(
                (600..=605).contains(&end),
                "{wrong:?}: it closed after {end} s"
            );
        }
    }

    /// Gives one pass at once. What is asked from `from` on is answered only `slow` later.
    struct Slow {
        began: Instant,
        from: Duration,
        slow: Duration,
    }

    #[async_trait]
    impl Office for Slow {
        async fn keys(&self) -> Result<Keys, No> {
            Ok(vectors::keys())
        }
        async fn challenge(&self, _: &str) -> Result<[u8; 32], No> {
            Ok([7; 32])
        }
        async fn pass(&self, _: &str, _: &Ask) -> Result<String, No> {
            let at = self.began.elapsed();
            if at < Duration::from_secs(1) {
                return pass(0, "sealed");
            }
            if at < self.from {
                return Err(No::Later("not now".into()));
            }
            sleep(self.slow).await;
            pass(i64::try_from(at.as_secs()).unwrap(), "sealed")
        }
    }

    /// Neither an answer that does not come nor one that comes too late makes a room live longer.
    #[tokio::test(start_paused = true)]
    async fn the_lease_ends_while_a_question_is_open() {
        for (from, slow) in [(0, 86_400), (588, 14)] {
            let began = Instant::now();
            let room = vectors::room(Arc::new(move || began.elapsed()));
            let office = Slow {
                began,
                from: Duration::from_secs(from),
                slow: Duration::from_secs(slow),
            };
            assert_eq!(keep(&room, &office, None).await, Over::NotRenewed);
            let end = began.elapsed().as_secs();
            assert!((600..=605).contains(&end), "it closed after {end} s");
            assert!(room.is_closed());
        }
    }

    struct Hangs;

    #[async_trait]
    impl Proves for Hangs {
        async fn prove(&self, _: &[u8; 32]) -> Result<Proof, String> {
            std::future::pending().await
        }
    }

    #[tokio::test(start_paused = true)]
    async fn the_lease_ends_when_the_proof_does_not_come() {
        let (room, office) = answers(vec![]);
        assert_eq!(keep(&room, &office, Some(&Hangs)).await, Over::NotRenewed);
        let end = office.began.elapsed().as_secs();
        assert!((600..=605).contains(&end), "it closed after {end} s");
        assert!(room.is_closed());
    }

    struct Made;

    #[async_trait]
    impl Proves for Made {
        async fn prove(&self, bound: &[u8; 32]) -> Result<Proof, String> {
            Ok(Proof {
                kind: "made-up".into(),
                evidence: bound.to_vec(),
            })
        }
    }

    #[tokio::test(start_paused = true)]
    async fn a_proof_is_new_for_each_question() {
        let (room, office) = answers(vec![pass(0, "sealed")]);
        keep(&room, &office, Some(&Made)).await;
        let asks = office.asks.lock();
        let bound = encode(&binding(&[7; 32], RUN, &room.public()));
        assert!(asks.len() > 2);
        for (_, ask) in asks.iter() {
            let proof = ask.proof.as_ref().unwrap();
            assert_eq!((proof.kind.as_str(), &proof.evidence), ("made-up", &bound));
            assert_eq!(proof.challenge, encode(&[7; 32]));
        }
    }
}
