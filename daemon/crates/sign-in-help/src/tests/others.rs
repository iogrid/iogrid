//! iPhones of other people, which come by themselves: `docs/contracts/sign-in-help-find-v1.md`. Its `vectors.json` is
//! made by [`make_vectors`].

use std::thread;

use ring::digest::{digest, SHA256};

use super::*;

const TICKET: [u8; 32] = [6; 32];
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

fn find_vectors() -> Value {
    serde_json::from_str(include_str!(
        "../../../../../docs/contracts/sign-in-help-find-v1/vectors.json"
    ))
    .unwrap()
}

/// Prints the file.
#[test]
#[ignore = "it makes the vectors"]
fn make_vectors() {
    let (here, mac, phone) = (place(PLACE), public(&MAC), public(&PHONE));
    let good = finds(PHONE[0], TIME, NONCE);
    let with_ticket = |mut body: Value| {
        body["ticket"] = encode(&TICKET).into();
        body
    };
    let changed = |name: &str, value: Value| {
        let mut body = good.clone();
        body[name] = value;
        body
    };
    let refused = |name: &str, now: u64, body: Value, no: No| json!({"name": name, "now": now, "body": with_ticket(body).to_string(), "status": no.status(), "code": no.code()});
    let wrong_questions = [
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
    let sum = digest(&SHA256, &TICKET);
    let sum: String = sum.as_ref().iter().map(|b| format!("{b:02x}")).collect();
    let all = json!({
        "about": "Read by the tests of both ends: docs/contracts/sign-in-help-find-v1.md. All bytes are base64url without =, and ticket_sha256 is in hex. The keys and the ticket were made for this file and are used nowhere else.",
        "place": PLACE,
        "mac": {"private_key": encode(&MAC), "public_key": encode(&mac)},
        "phone": {"private_key": encode(&PHONE), "public_key": encode(&phone)},
        "ticket": encode(&TICKET),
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
    });
    println!("{}", serde_json::to_string_pretty(&all).unwrap());
}

#[tokio::test]
async fn finding_is_as_the_vectors_say() {
    let v = find_vectors();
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
    // The other one after 30 days.
    mac.wait(30 * DAY - 1);
    assert_eq!(mac.comes(PHONE[0]), Err(No::Full));
    mac.wait(1);
    mac.comes(PHONE[0]).unwrap();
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
