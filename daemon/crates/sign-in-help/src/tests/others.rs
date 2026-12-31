//! iPhones of other people, which come by themselves: `docs/contracts/sign-in-help-find-v1.md`. Its test values are
//! `find` in those of sign-in-help-v1.

use std::thread;

use ring::digest::{digest, SHA256};

use super::*;

const TICKET: &[u8; 32] = b"This ticket is made up: no good.";
const DAY: u64 = 24 * 60 * 60;

/// What an iPhone with the key `seed` sends, without its ticket.
fn finds(seed: u8, time: u64, nonce: [u8; 16]) -> Value {
    let phone = public(&[seed; 32]);
    let sig = pair(&[seed; 32]).sign(&words::find(time, &nonce, &phone));
    json!({"v": 1, "phone": encode(&phone), "time": time, "nonce": encode(&nonce), "sig": encode(sig.as_ref())})
}

fn key(seed: u8) -> String {
    encode(&public(&[seed; 32]))
}

impl Mac {
    /// Both switches are on.
    fn for_others(phones: &[[u8; 32]]) -> Self {
        let mac = Self::on(phones);
        mac.help.switch_others(true).unwrap();
        mac
    }

    /// An iPhone comes by itself, with a nonce of its own.
    fn comes(&self, seed: u8) -> Result<String, No> {
        let body = finds(seed, self.now(), rand::random());
        self.help.let_in(PLACE, body.to_string().as_bytes())
    }

    /// One that is let in asks.
    async fn is_answered(&self, seed: u8) -> Result<(), No> {
        let question = Question {
            phone: public(&[seed; 32]),
            signs: [seed; 32],
            time: self.now(),
            nonce: rand::random(),
            ..Question::good()
        };
        let answer = self.help.ask(PLACE, question.body().as_bytes()).await;
        answer.map(drop)
    }

    /// The keys that the page shows, and whether each came by itself.
    fn list(&self) -> Vec<(String, bool)> {
        let phones = self.help.see().phones.into_iter();
        phones.map(|p| (p.key, p.by_itself)).collect()
    }

    fn file(&self) -> Value {
        let text = std::fs::read_to_string(self.dir.path().join(FILE)).unwrap();
        serde_json::from_str(&text).unwrap()
    }
}

// ---- the vectors ----

/// The place and the keys are those of the whole file.
pub(super) fn find_values() -> Value {
    let (here, mac, phone) = (place(PLACE), public(&MAC), public(&PHONE));
    let good = finds(PHONE[0], TIME, NONCE);
    let with_ticket = |mut body: Value| {
        body["ticket"] = encode(TICKET).into();
        body
    };
    let changed = |name: &str, value: Value| {
        let mut body = good.clone();
        body[name] = value;
        body
    };
    let refused = |name: &str, now: u64, body: Value, no: No| json!({"name": name, "now": now, "body": with_ticket(body).to_string(), "status": no.status(), "code": no.code()});
    let others_sig = pair(&[9; 32]).sign(&words::find(TIME, &NONCE, &phone));
    let wrong_questions = [
        refused(
            "signed with another key",
            TIME,
            changed("sig", encode(others_sig.as_ref()).into()),
            No::Question,
        ),
        refused(
            "another iPhone was put in on the way",
            TIME,
            changed("phone", key(9).into()),
            No::Question,
        ),
        refused(
            "another time was put in on the way",
            TIME,
            changed("time", (TIME + 1).into()),
            No::Question,
        ),
        refused(
            "another nonce was put in on the way",
            TIME,
            changed("nonce", encode(&[9; 16]).into()),
            No::Question,
        ),
        refused(
            "a nonce of 15 bytes",
            TIME,
            changed("nonce", encode(&[5; 15]).into()),
            No::Question,
        ),
        refused(
            "another version",
            TIME,
            changed("v", 2.into()),
            No::Question,
        ),
        refused(
            "without a signature",
            TIME,
            changed("sig", Value::Null),
            No::Question,
        ),
        refused(
            "the iPhone is 31 s behind",
            TIME + 31,
            good.clone(),
            No::Clock,
        ),
        refused(
            "the iPhone is 31 s ahead",
            TIME - 31,
            good.clone(),
            No::Clock,
        ),
    ];
    let joined = words::joined(&here, &phone);
    let sig = encode(pair(&MAC).sign(&joined).as_ref());
    let none_free =
        json!({"error": {"code": "none_free", "message": "No Mac is free now. Try again later."}});
    let too_often =
        json!({"error": {"code": "enough", "message": "That was too often. Try again in 30 s."}});
    let sum = digest(&SHA256, TICKET);
    let sum: String = sum.as_ref().iter().map(|b| format!("{b:02x}")).collect();
    json!({
        "ticket": encode(TICKET),
        "ticket_sha256": sum,
        "question": {
            "time": TIME,
            "nonce": encode(&NONCE),
            "signed": encode(&words::find(TIME, &NONCE, &phone)),
            "sig": good["sig"],
            "body": with_ticket(good.clone()).to_string(),
            "to_the_mac": good.to_string(),
        },
        "answer": {
            "signed": encode(&joined),
            "sig": sig,
            "body": json!({"v": 1, "place": PLACE, "mac": encode(&mac), "sig": sig}).to_string(),
        },
        "wrong_questions": wrong_questions,
        "none_free": {"status": 503, "code": "none_free", "body": none_free.to_string()},
        "too_often": {"status": 429, "code": "enough", "retry_after": "30", "body": too_often.to_string()},
    })
}

#[tokio::test]
async fn finding_is_as_the_vectors_say() {
    let v = &vectors()["find"];
    assert_eq!(*v, find_values());
    assert_eq!(raw(v, "ticket"), TICKET);
    let q = &v["question"];
    let signed = words::find(TIME, &NONCE, &public(&PHONE));
    assert_eq!(signed, raw(q, "signed"));
    for c in v["wrong_questions"].as_array().unwrap() {
        let mac = Mac::for_others(&[]);
        let now = c["now"].as_u64().unwrap();
        let clock = move || Now {
            time: now,
            runs: Duration::ZERO,
        };
        let framework = mac.framework.clone();
        let never = Box::new(|| false);
        let help = Help::with(mac.dir.path(), framework, never, Box::new(clock));
        let no = help.let_in(PLACE, text(c, "body").as_bytes()).unwrap_err();
        let want = (c["status"].as_u64().unwrap(), text(c, "code"));
        assert_eq!((no.status().into(), no.code()), want, "{}", c["name"]);
        assert!(help.see().phones.is_empty(), "{}", c["name"]);
    }
    let mac = Mac::for_others(&[]);
    let body = text(q, "to_the_mac").as_bytes();
    let answer = mac.help.let_in(PLACE, body).unwrap();
    let want: Value = serde_json::from_str(text(&v["answer"], "body")).unwrap();
    assert_eq!(serde_json::from_str::<Value>(&answer).unwrap(), want);
    let joined = words::joined(&place(PLACE), &public(&PHONE));
    assert_eq!(joined, raw(&v["answer"], "signed"));
    assert_eq!(mac.list(), [(key(PHONE[0]), true)]);
    // Twice is once.
    assert_eq!(mac.help.let_in(PLACE, body), Err(No::Failed));
    // What the Mac says for "none free" has the same word as ioGrid.
    let none = &v["none_free"];
    assert_eq!(text(none, "code"), No::Full.code());
    assert_eq!(none["status"], No::Full.status());
}

// ---- the second switch ----

#[tokio::test]
async fn nobody_comes_without_a_second_yes() {
    let mac = Mac::new();
    // Neither switch, and no way over the line to either of them.
    mac.help.switch_others(true).unwrap();
    assert_eq!(mac.comes(20), Err(No::Off));
    assert!(!mac.help.see().others && !mac.dir.path().join(FILE).exists());

    // The file of a program from before this: only the first one is on.
    let mac = Mac::on(&[public(&PHONE)]);
    let place = mac.help.place();
    assert_eq!(mac.comes(20), Err(No::Off));
    assert_eq!(mac.comes(PHONE[0]), Err(No::Off), "also who is let in");
    assert!(!place.borrow().as_ref().unwrap().others);
    mac.asks(1).await.unwrap();
    assert!(mac.file().get("others").is_none());

    mac.help.switch_others(true).unwrap();
    assert!(place.borrow().as_ref().unwrap().others);
    mac.comes(20).unwrap();
    mac.is_answered(20).await.unwrap();
    mac.paused.store(true, SeqCst);
    assert_eq!(mac.comes(20), Err(No::Off));
    mac.paused.store(false, SeqCst);
    // The next start does not change what the owner has said.
    let after = mac.after_a_new_start();
    assert!(after.see().others && after.place().borrow().as_ref().unwrap().others);
    assert_eq!(after.see().phones.len(), 2);
    assert!(after
        .see()
        .words()
        .unwrap()
        .starts_with("on for other people too, 2 iPhones"));

    // Off: who came by itself is out at once, and the iPhone of its person stays.
    mac.help.switch_others(false).unwrap();
    assert!(!place.borrow().as_ref().unwrap().others);
    assert_eq!(mac.comes(20), Err(No::Off));
    assert_eq!(mac.is_answered(20).await, Err(No::NotLetIn));
    mac.asks(2).await.unwrap();
    assert_eq!(mac.list(), [(key(PHONE[0]), false)]);
    assert!(mac.file().get("others").is_none(), "off leaves nothing");
    assert_eq!(mac.after_a_new_start().see().phones.len(), 1);

    // With the first one it goes too, and does not come back with it.
    mac.help.switch_others(true).unwrap();
    mac.help.switch(false).unwrap();
    assert!(!mac.help.see().others && place.borrow().is_none());
    mac.help.switch(true).unwrap();
    assert!(!mac.help.see().others && !place.borrow().as_ref().unwrap().others);
}

/// An older program that is put back does not let anybody in who came by himself: it knows only `phones`.
#[tokio::test]
async fn an_older_program_does_not_know_them() {
    let mac = Mac::for_others(&[public(&PHONE)]);
    mac.comes(20).unwrap();
    let file = mac.file();
    assert_eq!(file["phones"].as_array().unwrap().len(), 1);
    assert_eq!(file["phones"][0]["key"], key(PHONE[0]));
    assert_eq!(file["others"]["phones"][0]["key"], key(20));
}

/// With each change that is announced the line opens anew.
#[tokio::test]
async fn only_a_real_change_of_it_is_announced() {
    let mac = Mac::on(&[]);
    let mut place = mac.help.place();
    for (on, changes) in [(false, false), (true, true), (true, false), (false, true)] {
        mac.help.switch_others(on).unwrap();
        assert_eq!(place.has_changed().unwrap(), changes, "{on}");
        assert_eq!(place.borrow_and_update().as_ref().unwrap().others, on);
    }
}

#[tokio::test(start_paused = true)]
async fn off_counts_for_a_question_that_is_under_way() {
    let mac = Mac::for_others(&[]);
    mac.comes(20).unwrap();
    *mac.framework.takes.lock() = Duration::from_secs(5);
    let change = async {
        tokio::time::sleep(Duration::from_secs(1)).await;
        mac.help.switch_others(false).unwrap();
    };
    let (answer, ()) = tokio::join!(mac.is_answered(20), change);
    assert_eq!(answer, Err(No::NotLetIn));
}

// ---- the places ----

/// So many at the same moment, each with a thread of its own.
fn at_once(mac: &Mac, seeds: &[u8]) -> Vec<Result<String, No>> {
    let start = std::sync::Barrier::new(seeds.len());
    thread::scope(|s| {
        let one = |seed: u8| {
            let start = &start;
            s.spawn(move || {
                start.wait();
                mac.comes(seed)
            })
        };
        let all: Vec<_> = seeds.iter().map(|seed| one(*seed)).collect();
        all.into_iter().map(|one| one.join().unwrap()).collect()
    })
}

#[tokio::test]
async fn six_at_once_for_five_places() {
    for _ in 0..20 {
        // Two have a code of this Mac, so there are three places, and three new ones a day.
        let mac = Mac::for_others(&[public(&[10; 32]), public(&[11; 32])]);
        let got = at_once(&mac, &[20, 21, 22, 23, 24, 25]);
        assert_eq!(got.iter().filter(|a| a.is_ok()).count(), 3);
        assert!(got.iter().all(|a| a.is_ok() || *a == Err(No::Full)));
        assert_eq!(mac.list().len(), MOST_PHONES);
        // Not because of the day.
        mac.wait(DAY);
        for seed in 30..33 {
            assert_eq!(mac.comes(seed), Err(No::Full));
        }
        assert!(mac.help.invite().is_none());
        assert_eq!(mac.after_a_new_start().see().phones.len(), MOST_PHONES);
    }
}

#[tokio::test]
async fn three_new_ones_on_a_day() {
    let mac = Mac::for_others(&[]);
    // It begins with the next day, by the clock of the world.
    mac.wait(DAY - TIME % DAY);
    for seed in 20..23 {
        mac.comes(seed).unwrap();
    }
    assert_eq!(mac.comes(23), Err(No::Full));
    // Also after a new start, and when the owner has taken one out.
    mac.help.take_out(&key(22)).unwrap();
    assert_eq!(mac.comes(23), Err(No::Full));
    let body = finds(23, mac.now(), rand::random()).to_string();
    let after = mac.after_a_new_start();
    assert_eq!(after.let_in(PLACE, body.as_bytes()), Err(No::Full));
    // Who is there already is no new one.
    mac.comes(20).unwrap();
    mac.wait(DAY - 1);
    assert_eq!(mac.comes(23), Err(No::Full));
    mac.wait(1);
    mac.comes(23).unwrap();
    // The iPhones of its person do not count.
    let code = mac.help.invite().unwrap();
    mac.help
        .join(PLACE, joins(&code, &[10; 32]).as_bytes())
        .unwrap();
    assert_eq!(mac.list().len(), 4);
}

/// A code was read in its last instant and is looked at when its place has gone to somebody else.
#[tokio::test]
async fn a_code_makes_no_sixth_place() {
    let mac = Mac::for_others(&[public(&[10; 32]), public(&[11; 32])]);
    mac.comes(20).unwrap();
    mac.comes(21).unwrap();
    let code = mac.help.invite().unwrap();
    let late = joins(&code, &[12; 32]);
    let again = joins(&code, &[10; 32]);
    assert_eq!(
        mac.comes(22),
        Err(No::Full),
        "the code holds the last place"
    );
    mac.wait(300);
    mac.comes(22).unwrap();
    let there = mac.list();
    assert_eq!(there.len(), MOST_PHONES);
    // By the clock of its question the code is still good.
    mac.back(1);
    assert_eq!(mac.help.join(PLACE, late.as_bytes()), Err(No::NotLetIn));
    assert_eq!(mac.list(), there);
    // One that has a place needs no other.
    mac.help.join(PLACE, again.as_bytes()).unwrap();
    assert_eq!(mac.list().len(), MOST_PHONES);
}

#[tokio::test]
async fn an_iphone_has_one_place() {
    let mac = Mac::for_others(&[public(&PHONE)]);
    let answer = mac.comes(20).unwrap();
    let file = mac.file();
    // Its answer was lost, as often as it likes, also at the same moment and after a new start.
    for again in at_once(&mac, &[20; 8]) {
        assert_eq!(again.as_ref(), Ok(&answer));
    }
    assert_eq!(mac.file(), file);
    let body = finds(20, mac.now(), rand::random()).to_string();
    let after = mac.after_a_new_start();
    assert_eq!(after.let_in(PLACE, body.as_bytes()).as_ref(), Ok(&answer));
    assert_eq!(mac.list(), [(key(PHONE[0]), false), (key(20), true)]);
    // Two at the same moment, before it has one.
    let first = at_once(&mac, &[21; 8]);
    assert!(first.iter().all(|a| a.is_ok() && *a == first[0]));
    assert_eq!(mac.list().len(), 3);
    // The one with a code gets an answer, and stays one with a code.
    mac.comes(PHONE[0]).unwrap();
    assert_eq!(mac.list()[0], (key(PHONE[0]), false));
    // With the code it is one of the person here, and does not lose its place.
    let code = mac.help.invite().unwrap();
    mac.help
        .join(PLACE, joins(&code, &[20; 32]).as_bytes())
        .unwrap();
    assert!(mac.list().contains(&(key(20), false)) && mac.list().len() == 3);
}

#[tokio::test]
async fn a_place_comes_back_after_thirty_days() {
    let mac = Mac::for_others(&[public(&[10; 32]), public(&[11; 32])]);
    for seed in 20..23 {
        mac.comes(seed).unwrap();
    }
    mac.wait(29 * DAY);
    // Whoever only looks again for the Mac has not asked.
    mac.comes(20).unwrap();
    mac.is_answered(21).await.unwrap();
    mac.wait(DAY - 1);
    assert_eq!(mac.comes(23), Err(No::Full));
    mac.wait(1);
    let after = mac.after_a_new_start().see().phones;
    let keys: Vec<_> = after.into_iter().map(|p| p.key).collect();
    assert_eq!(keys, [key(10), key(11), key(21)], "those with a code stay");
    assert_eq!(mac.is_answered(20).await, Err(No::NotLetIn));
    mac.comes(23).unwrap();
    // It comes again by itself, as a new one.
    mac.comes(20).unwrap();
    assert_eq!(mac.comes(22), Err(No::Full));
    // From its last answer on, not from the day on which it came.
    mac.wait(29 * DAY - 1);
    mac.is_answered(21).await.unwrap();
    mac.wait(DAY);
    assert_eq!(mac.list().len(), MOST_PHONES);
    mac.wait(1);
    assert_eq!(mac.list().len(), 3);
}

/// The person stands there with the code in front of his own iPhone.
#[tokio::test]
async fn a_code_that_waits_holds_a_place() {
    let mac = Mac::for_others(&[public(&[10; 32]), public(&[11; 32]), public(&[12; 32])]);
    let code = mac.help.invite().unwrap();
    mac.comes(20).unwrap();
    assert_eq!(mac.comes(21), Err(No::Full));
    mac.wait(299);
    assert_eq!(mac.comes(21), Err(No::Full));
    let body = joins(&code, &[13; 32]);
    mac.help.join(PLACE, body.as_bytes()).unwrap();
    assert_eq!(mac.list().len(), MOST_PHONES);
    // Nobody has used it.
    mac.help.take_out(&key(13)).unwrap();
    mac.help.invite().unwrap();
    mac.wait(300);
    mac.comes(21).unwrap();
    assert_eq!(mac.list().len(), MOST_PHONES);
}

#[tokio::test]
async fn who_is_taken_out_does_not_come_back_by_itself() {
    let mac = Mac::for_others(&[public(&PHONE)]);
    mac.comes(20).unwrap();
    for seed in [20, PHONE[0]] {
        mac.help.take_out(&key(seed)).unwrap();
        assert_eq!(mac.is_answered(seed).await, Err(No::NotLetIn));
        assert_eq!(mac.comes(seed), Err(No::Full));
        let body = finds(seed, mac.now(), rand::random()).to_string();
        let after = mac.after_a_new_start();
        assert_eq!(after.let_in(PLACE, body.as_bytes()), Err(No::Full));
    }
    assert!(mac.list().is_empty());
    // With a code it does.
    let code = mac.help.invite().unwrap();
    mac.help
        .join(PLACE, joins(&code, &[20; 32]).as_bytes())
        .unwrap();
    mac.is_answered(20).await.unwrap();
    // The other one stays out, whatever the clock says, and whoever looks meanwhile.
    for days in [31, 10_000] {
        mac.wait(days * DAY);
        assert_eq!(mac.list(), [(key(20), false)]);
        assert_eq!(mac.comes(PHONE[0]), Err(No::Full));
    }
    mac.later.store(0, SeqCst);
    assert_eq!(mac.comes(PHONE[0]), Err(No::Full));
    let body = finds(PHONE[0], mac.now(), rand::random()).to_string();
    let after = mac.after_a_new_start();
    assert_eq!(after.let_in(PLACE, body.as_bytes()), Err(No::Full));
    // On again is a new beginning.
    mac.help.switch_others(false).unwrap();
    assert!(!mac.file().to_string().contains(&key(PHONE[0])));
    mac.help.switch_others(true).unwrap();
    mac.comes(PHONE[0]).unwrap();
}

/// The owner has said no to this one, whatever he says about other people later.
#[tokio::test]
async fn who_was_taken_out_before_the_second_yes_stays_out() {
    let mac = Mac::on(&[public(&PHONE), public(&[10; 32])]);
    mac.help.take_out(&key(PHONE[0])).unwrap();
    assert_eq!(mac.list(), [(key(10), false)]);
    // Also over a new start in between.
    for help in [&mac.after_a_new_start(), &*mac.help] {
        help.switch_others(true).unwrap();
        let body = finds(PHONE[0], mac.now(), rand::random()).to_string();
        assert_eq!(help.let_in(PLACE, body.as_bytes()), Err(No::Full));
    }
    mac.comes(20).unwrap();
    // A code lets it in again, and then it is no longer one that was taken out.
    mac.help.switch_others(false).unwrap();
    mac.help.take_out(&key(10)).unwrap();
    let code = mac.help.invite().unwrap();
    mac.help
        .join(PLACE, joins(&code, &[10; 32]).as_bytes())
        .unwrap();
    assert!(mac.file().get("out").is_none());
    mac.help.switch_others(true).unwrap();
    mac.comes(10).unwrap();
    // With the first switch all of it is gone.
    mac.help.take_out(&key(10)).unwrap();
    mac.help.switch(false).unwrap();
    assert!(!mac.dir.path().join(FILE).exists());
}

// ---- a Mac that cannot give the values ----

/// Whether it says that it helps other people.
fn offers(help: &Help) -> bool {
    help.place().borrow().as_ref().unwrap().others
}

#[tokio::test]
async fn who_cannot_say_it_lets_nobody_new_in() {
    for no in [No::Macos, No::Failed] {
        let mac = Mac::for_others(&[public(&PHONE)]);
        let joined = mac.comes(20).unwrap();
        let mut place = mac.help.place();
        assert!(place.borrow_and_update().as_ref().unwrap().others);

        // Whoever asks: one of its person, or of somebody else.
        *mac.framework.says.lock() = Some(no);
        assert_eq!(mac.asks(1).await, Err(no));
        assert!(place.has_changed().unwrap() && !offers(&mac.help));
        assert_eq!(
            place.borrow_and_update().as_ref().unwrap().place,
            self::place(PLACE)
        );
        assert_eq!(mac.comes(21), Err(No::Full));
        // Who is in already keeps its place.
        assert_eq!(mac.comes(20).as_ref(), Ok(&joined));
        assert_eq!(mac.list().len(), 2);
        // The switch is as the owner has left it.
        assert!(mac.help.see().others && mac.file()["others"].is_object());
        // Once more is no change, and each change opens a new line.
        assert_eq!(mac.is_answered(20).await, Err(no));
        assert!(!place.has_changed().unwrap());
        // A click does not give it the values.
        mac.help.switch_others(false).unwrap();
        mac.help.switch_others(true).unwrap();
        assert!(!offers(&mac.help));
        assert_eq!(mac.comes(21), Err(No::Full));

        *mac.framework.says.lock() = None;
        mac.asks(2).await.unwrap();
        assert!(offers(&mac.help));
        mac.comes(21).unwrap();
    }
}

/// Else one iPhone could shut out all the others.
#[tokio::test(start_paused = true)]
async fn what_an_iphone_does_wrong_says_nothing_about_the_mac() {
    let mac = Mac::for_others(&[public(&PHONE)]);
    let question = Question {
        fresh: [0; 32],
        ..Question::good()
    };
    // Nobody can close anything for this key, and the same question comes twice.
    for _ in 0..2 {
        let got = mac.help.ask(PLACE, question.body().as_bytes()).await;
        assert_eq!(got, Err(No::Failed));
        assert!(offers(&mac.help));
    }
    // It answers, but three at the same moment are too many for it.
    *mac.framework.takes.lock() = Duration::from_secs(4);
    let (one, two, three) = tokio::join!(mac.asks(11), mac.asks(12), mac.asks(13));
    assert!(one.is_ok() && two.is_ok());
    assert_eq!(three, Err(No::Failed));
    assert!(offers(&mac.help));
    // With the whole time for itself it does not.
    *mac.framework.takes.lock() = Duration::from_secs(11);
    assert_eq!(mac.asks(14).await, Err(No::Failed));
    assert!(!offers(&mac.help));
}

/// Nobody new comes, so nobody would find out that it can again.
#[tokio::test(start_paused = true)]
async fn it_tries_by_itself_and_waits_longer_each_time() {
    let mac = Mac::for_others(&[public(&PHONE)]);
    let help = mac.help.clone();
    let tries = tokio::spawn(async move { help.try_again().await });
    let hours = |n: u64| tokio::time::sleep(Duration::from_secs(n * 60 * 60));
    let asked = || mac.framework.asked.load(SeqCst);
    // While all is well nobody asks this Mac.
    hours(24).await;
    assert_eq!(asked(), 0);

    *mac.framework.says.lock() = Some(No::Failed);
    mac.asks(1).await.unwrap_err();
    hours(3).await;
    let at = mac.framework.at.lock().clone();
    let waits: Vec<_> = at.windows(2).map(|t| (t[1] - t[0]).as_secs()).collect();
    assert_eq!(waits[..8], [30, 60, 120, 240, 480, 960, 1800, 1800]);
    assert!(!offers(&mac.help));

    // Not while the owner wants none of it.
    let before = asked();
    mac.paused.store(true, SeqCst);
    hours(5).await;
    mac.paused.store(false, SeqCst);
    mac.help.switch_others(false).unwrap();
    hours(5).await;
    assert_eq!(asked(), before);
    // Whoever switches it on again need not wait for half an hour.
    mac.help.switch_others(true).unwrap();
    *mac.framework.says.lock() = None;
    tokio::time::sleep(Duration::from_secs(29)).await;
    assert!(!offers(&mac.help) && asked() == before);
    tokio::time::sleep(Duration::from_secs(2)).await;
    assert!(offers(&mac.help) && asked() == before + 1);
    assert!(mac.help.see().helped.is_none(), "it has helped nobody");
    mac.comes(20).unwrap();
    hours(24).await;
    assert_eq!(asked(), before + 1);

    // The next time it begins anew, also when an iPhone was the first to hear that it can again.
    for number in [2, 3] {
        *mac.framework.says.lock() = Some(No::Macos);
        mac.asks(number).await.unwrap_err();
        let n = asked();
        tokio::time::sleep(Duration::from_secs(31)).await;
        assert_eq!(asked(), n + 1);
        *mac.framework.says.lock() = None;
        mac.asks(10 + number).await.unwrap();
        assert!(offers(&mac.help));
    }
    // With the first switch it is over.
    *mac.framework.says.lock() = Some(No::Macos);
    mac.asks(4).await.unwrap_err();
    let n = asked();
    mac.help.switch(false).unwrap();
    hours(5).await;
    assert_eq!(asked(), n);
    tries.abort();
}

#[cfg(unix)]
#[tokio::test]
async fn whoever_cannot_be_written_down_is_not_let_in() {
    let mac = Mac::for_others(&[]);
    let file = mac.dir.path().join(FILE);
    std::fs::remove_file(&file).unwrap();
    std::fs::create_dir_all(file.join("in the way")).unwrap();
    for _ in 0..4 {
        assert_eq!(mac.comes(20), Err(No::Failed));
    }
    assert!(mac.list().is_empty());
    // Off is off, and the owner hears that it would come back.
    mac.help.switch_others(false).unwrap_err();
    assert_eq!(mac.comes(20), Err(No::Off));
    assert!(!mac.help.see().others && !mac.help.place().borrow().as_ref().unwrap().others);
    // On is not on when nobody would know it after the next start.
    mac.help.switch_others(true).unwrap_err();
    assert!(!mac.help.see().others);
    std::fs::remove_dir_all(&file).unwrap();
    mac.help.switch_others(true).unwrap();
    // Those that were not written down were no new ones of this day.
    for seed in 20..23 {
        mac.comes(seed).unwrap();
    }
}

#[tokio::test]
async fn a_search_that_is_none() {
    let mac = Mac::for_others(&[]);
    let mut long = finds(20, TIME, NONCE);
    long["ticket"] = "a field of ioGrid, or of later".into();
    mac.help.let_in(PLACE, long.to_string().as_bytes()).unwrap();
    long["later"] = "x".repeat(1024).into();
    for body in [long.to_string().as_bytes(), b"", b"[]", b"\xff"] {
        assert_eq!(mac.help.let_in(PLACE, body), Err(No::Question));
    }
    let elsewhere = "f".repeat(32);
    let good = finds(21, TIME, [9; 16]).to_string();
    let got = mac.help.let_in(&elsewhere, good.as_bytes());
    assert_eq!(got, Err(No::Off));
    // A nonce counts for a question and a search together.
    let mut question = Question::good();
    (question.phone, question.signs) = (public(&[20; 32]), [20; 32]);
    let got = mac.help.ask(PLACE, question.body().as_bytes()).await;
    assert_eq!(got, Err(No::Failed));
}
