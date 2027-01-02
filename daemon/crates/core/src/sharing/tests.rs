use std::net::Ipv4Addr;

use iogrid_home_vpn::GuestStatus;

use super::*;

const HOME: &str = "a4:2b:b0:01:02:03";
const CAFE: &str = "a4:2b:b0:0a:0b:0c";

/// A computer that is carried around.
struct Place {
    is: Mutex<(Ipv4Addr, Here)>,
    looks_take: Duration,
}

impl Senses for Place {
    fn address(&self) -> Option<IpAddr> {
        Some(self.is.lock().0.into())
    }

    fn look(&self) -> Here {
        std::thread::sleep(self.looks_take);
        self.is.lock().1.clone()
    }
}

/// A computer at home and on its charger.
pub(crate) struct AtHome;

impl Senses for AtHome {
    fn address(&self) -> Option<IpAddr> {
        Some(Ipv4Addr::LOCALHOST.into())
    }

    fn look(&self) -> Here {
        here(router(HOME), false)
    }
}

fn here(network: Network, battery: bool) -> Here {
    Here { network, battery }
}

fn router(mac: &str) -> Network {
    Network::Router(mac.into())
}

struct World {
    dir: tempfile::TempDir,
    place: Arc<Place>,
    paused: Arc<Mutex<bool>>,
    sharing: Arc<Sharing>,
}

/// The lists that our server keeps, from so long ago.
pub(crate) fn lists(age: Duration) -> InMemoryFilter {
    let lists = InMemoryFilter::new();
    let snapshot = iogrid_anti_abuse::RulesetSnapshot {
        last_refreshed_at: Some(Utc::now() - age),
        ..Default::default()
    };
    lists.install(snapshot, ["evil.example".into()].into(), [].into());
    lists
}

fn starts(dir: &Path, place: &Arc<Place>, paused: &Arc<Mutex<bool>>) -> Arc<Sharing> {
    let guard = Arc::new(EgressGuard::new("https://api.example.com", None));
    let paused = paused.clone();
    let lists = Arc::new(lists(Duration::ZERO));
    let sharing = Sharing::new(dir, guard, place.clone(), lists, move || *paused.lock());
    Arc::new(sharing)
}

/// At home, on the charger.
fn world() -> World {
    let dir = tempfile::tempdir().unwrap();
    let place = Arc::new(Place {
        is: Mutex::new((Ipv4Addr::new(192, 168, 1, 9), here(router(HOME), false))),
        looks_take: Duration::from_millis(300),
    });
    let paused = Arc::default();
    let sharing = starts(dir.path(), &place, &paused);
    World {
        dir,
        place,
        paused,
        sharing,
    }
}

impl World {
    fn is_at(&self, is: Here) {
        self.place.is.lock().1 = is;
    }

    fn says_yes(&self) {
        yes(self.dir.path(), &*self.place).unwrap();
    }

    /// Looks around and decides, as it is done every second. Whether guests may come.
    fn lets(&self) -> bool {
        self.sharing.known.lock().here = Some(self.place.is.lock().1.clone());
        self.sharing.look();
        self.is_open()
    }

    fn is_open(&self) -> bool {
        let guard = self.sharing.guard.lets_guests();
        assert_eq!(
            guard,
            self.sharing.opens.borrow().guests.is_some(),
            "both know it"
        );
        guard
    }
}

#[test]
fn a_yes_is_for_the_home_alone() {
    let w = world();
    assert!(!w.lets(), "nobody has said yes");
    assert_eq!(w.sharing.words(), "");
    for network in [Network::Phone, Network::Unknown] {
        w.is_at(here(network, false));
        assert!(yes(w.dir.path(), &*w.place).is_err());
        assert!(!chosen(w.dir.path()));
    }
    w.is_at(here(router(HOME), false));
    w.says_yes();
    assert!(chosen(w.dir.path()) && w.lets());
    assert_eq!(
        w.sharing.opens.borrow().guests,
        Some(Guests {
            most: 5,
            rate: 2_500_000
        })
    );
    for (is, why, word) in [
        (here(router(CAFE), false), "not in the network", "elsewhere"),
        (
            here(Network::Phone, false),
            "not in the network",
            "elsewhere",
        ),
        (
            here(Network::Unknown, false),
            "not in the network",
            "elsewhere",
        ),
        (here(router(HOME), true), "battery", "battery"),
    ] {
        w.is_at(is.clone());
        assert!(!w.lets(), "{is:?}");
        let words = w.sharing.words();
        assert!(
            words.starts_with("waits, ") && words.contains(why),
            "{words}"
        );
        assert_eq!(w.sharing.opens.borrow().waits, Some(word));
        w.is_at(here(router(HOME), false));
        assert!(w.lets(), "at home again");
    }
    *w.paused.lock() = true;
    assert!(!w.lets());
    *w.paused.lock() = false;
    assert!(w.lets());
    w.sharing.known.lock().here = None;
    w.sharing.look();
    assert!(!w.is_open(), "nobody knows where it is");
}

/// Without them a stranger could open from this home what nobody may open from anywhere.
#[test]
fn nobody_comes_without_the_lists_of_bad_hosts() {
    let w = world();
    w.says_yes();
    assert!(w.lets());
    let hours = |n: u64| Duration::from_secs(n * 3600);
    for (age, may) in [
        (Some(hours(47)), true),
        (Some(hours(48)), false),
        (Some(Duration::ZERO), true),
        (None, false),
    ] {
        match age {
            Some(age) => w.sharing.lists.confirm(age),
            None => (w.sharing.lists).install(Default::default(), [].into(), [].into()),
        }
        assert_eq!(w.lets(), may, "{age:?}");
        let waits = w.sharing.opens.borrow().waits;
        assert_eq!(waits, (!may).then_some("lists"));
        assert_eq!(w.sharing.words().contains("lists of dangerous sites"), !may);
    }
}

#[test]
fn whatever_else_stands_in_the_file_is_no_yes() {
    let w = world();
    for text in ["", "\n", "yes\n", "on", "A4:2B:B0:01:02:03\n"] {
        std::fs::write(w.dir.path().join(YES), text).unwrap();
        assert!(!w.lets(), "{text:?}");
    }
}

/// A link could write it there, with the limits that it liked.
#[test]
fn what_0_1_24_has_written_is_no_yes() {
    let mut w = world();
    std::fs::write(w.dir.path().join("share-my-internet"), format!("{HOME}\n")).unwrap();
    std::fs::write(
        w.dir.path().join("share-my-internet-limits.json"),
        r#"{"mbits":1000,"month_gb":100000,"guests":50}"#,
    )
    .unwrap();
    assert!(!chosen(w.dir.path()) && !w.lets());
    w.sharing = starts(w.dir.path(), &w.place, &w.paused);
    assert!(!w.lets());
    let left: Vec<_> = std::fs::read_dir(w.dir.path())
        .unwrap()
        .map(|file| file.unwrap().file_name())
        .collect();
    assert_eq!(left, [ASKS_AGAIN]);

    // He reads that, also after the next start, until he chooses.
    let asks =
        |w: &World| w.sharing.words().contains("asks you once more") && asks_again(w.dir.path());
    assert!(asks(&w), "{}", w.sharing.words());
    w.sharing = starts(w.dir.path(), &w.place, &w.paused);
    assert!(!w.lets() && asks(&w));
    let says = |share, mbits| Wish {
        share,
        mbits,
        ..Wish::default()
    };
    for answer in [
        says(Some(true), None),
        says(Some(false), None),
        says(None, Some(5)),
    ] {
        std::fs::write(w.dir.path().join("share-my-internet"), format!("{HOME}\n")).unwrap();
        w.sharing = starts(w.dir.path(), &w.place, &w.paused);
        assert!(!w.lets() && asks(&w));
        answer.does(w.dir.path(), &*w.place).unwrap();
        assert_eq!(w.lets(), answer.share == Some(true));
        assert!(!w.sharing.words().contains("once more") && !asks_again(w.dir.path()));
        no(w.dir.path()).unwrap();
    }

    let some = Limits {
        guests: 2,
        ..Limits::default()
    };
    some.write(w.dir.path()).unwrap();
    w.says_yes();
    w.sharing = starts(w.dir.path(), &w.place, &w.paused);
    assert!(w.lets(), "a yes of today stays");
    assert_eq!(Limits::read(w.dir.path()), some);
}

/// A no that comes while this program looks is not undone by what it has just seen.
#[test]
fn a_no_counts_when_it_is_said() {
    let w = world();
    for _ in 0..200 {
        w.says_yes_at_once();
        assert!(w.lets());
        std::thread::scope(|s| {
            let looks = s.spawn(|| (0..20).for_each(|_| w.sharing.look()));
            assert!(w.sharing.stop());
            assert!(!w.is_open());
            looks.join().unwrap();
            assert!(!w.is_open());
        });
    }
}

impl World {
    fn says_yes_at_once(&self) {
        write_private(&self.dir.path().join(YES), HOME.as_bytes()).unwrap();
    }
}

/// The disk takes nothing any more.
#[cfg(unix)]
#[test]
fn a_no_counts_when_it_cannot_be_written_down() {
    use std::os::unix::fs::PermissionsExt;
    let w = world();
    let may_write = |mode| {
        let mode = std::fs::Permissions::from_mode(mode);
        std::fs::set_permissions(w.dir.path(), mode).unwrap();
    };
    w.says_yes();
    assert!(w.lets());
    may_write(0o500);
    let stopped = w.sharing.stop();
    assert!(!w.lets());
    may_write(0o700);
    assert!(!stopped, "our server asks again");
    assert!(!w.lets());
    assert!(w.sharing.stop() && !w.lets());
    w.says_yes();
    assert!(w.lets(), "a new yes");
}

#[test]
fn a_month_has_an_end() {
    let w = world();
    let one = Limits {
        month_gb: 1,
        ..Limits::default()
    };
    one.write(w.dir.path()).unwrap();
    w.says_yes();
    let moves = |bytes| {
        w.sharing.hears(&Status {
            guest_bytes: bytes,
            brings: Brings::Yes,
            guests: vec![GuestStatus {
                id: "one".into(),
                direct: Some(true),
                rtt_us: None,
                came: 0,
                went: 0,
                connections: 0,
            }],
            ..Status::default()
        });
    };
    // It comes into the home and goes out again, so this is nearly 1 GB for the line.
    moves(499_000_000);
    assert!(w.lets());
    assert_eq!(
        w.sharing.words(),
        "on, 1 of at most 5 people are here (1 of 1 GB used this month)"
    );
    moves(500_000_000);
    assert!(!w.lets());
    assert!(w.sharing.words().contains("used up"));

    // The next program knows it, and the next month begins at nothing.
    w.sharing.end();
    assert!(!w.lets(), "this one is over");
    let next = World {
        sharing: starts(w.dir.path(), &w.place, &w.paused),
        ..w
    };
    assert!(!next.lets());
    next.sharing.known.lock().month.month = "2026-12".into();
    assert!(next.lets());
    // More is allowed at once.
    next.sharing.known.lock().month.bytes = 2 * GB;
    assert!(!next.lets());
    Limits::default().write(next.dir.path()).unwrap();
    assert!(next.lets());
}

/// What was used is not known, so nothing is left until the next month.
#[test]
fn a_month_that_cannot_be_read_is_used_up() {
    let w = world();
    w.says_yes();
    std::fs::write(w.dir.path().join(MONTH), "{").unwrap();
    let next = World {
        sharing: starts(w.dir.path(), &w.place, &w.paused),
        ..w
    };
    assert!(!next.lets());
    assert!(
        next.sharing.words().contains("used up"),
        "{}",
        next.sharing.words()
    );
    next.sharing.known.lock().month.month = "2026-12".into();
    assert!(next.lets());
}

#[test]
fn what_the_owner_allows() {
    let dir = tempfile::tempdir().unwrap();
    assert_eq!(Limits::read(dir.path()), Limits::default());
    let some = Limits {
        mbits: 50,
        month_gb: 500,
        guests: 2,
    };
    some.write(dir.path()).unwrap();
    assert_eq!(Limits::read(dir.path()), some);
    for wrong in [
        Limits { mbits: 0, ..some },
        Limits {
            month_gb: 0,
            ..some
        },
        Limits { guests: 51, ..some },
        Limits {
            mbits: 1001,
            ..some
        },
    ] {
        assert!(wrong.write(dir.path()).is_err());
    }
    assert_eq!(Limits::read(dir.path()), some);
    for text in ["", "{", r#"{"mbits":0}"#, r#"{"mbits":20,"more":1}"#] {
        std::fs::write(dir.path().join(LIMITS), text).unwrap();
        assert_eq!(Limits::read(dir.path()), Limits::LEAST, "{text}");
    }
    assert!(!chosen(dir.path()), "limits are no yes");
}

/// Somebody closes the laptop at home and opens it elsewhere, in a network with the same addresses or with others.
#[tokio::test]
async fn nobody_goes_out_in_a_network_that_was_not_looked_at() {
    let w = world();
    w.says_yes();
    let keeps = tokio::spawn(w.sharing.clone().keep(|_| {}));
    let mut opens = w.sharing.opens();
    let mut comes_to = async |guests: bool| {
        let wait = opens.wait_for(|o| o.guests.is_some() == guests);
        let wait = tokio::time::timeout(Duration::from_secs(5), wait);
        wait.await.unwrap().unwrap();
    };
    comes_to(true).await;
    *w.place.is.lock() = (Ipv4Addr::new(10, 0, 0, 7), here(router(HOME), false));
    comes_to(false).await;
    assert!(w.sharing.known.lock().here.is_none(), "while it looks");
    comes_to(true).await;
    *w.place.is.lock() = (Ipv4Addr::new(10, 0, 0, 8), here(router(CAFE), false));
    comes_to(false).await;
    tokio::time::sleep(Duration::from_secs(2)).await;
    assert!(!w.is_open());
    keeps.abort();
}

/// The first look is quick, every later one hangs until the test is over: a program of the system does not answer.
struct Hangs {
    looks: std::sync::atomic::AtomicUsize,
    over: Mutex<std::sync::mpsc::Receiver<()>>,
}

impl Hangs {
    fn looks(&self) -> usize {
        self.looks.load(std::sync::atomic::Ordering::SeqCst)
    }
}

impl Senses for Hangs {
    fn address(&self) -> Option<IpAddr> {
        Some(Ipv4Addr::new(192, 168, 1, 9).into())
    }

    fn look(&self) -> Here {
        if self.looks.fetch_add(1, std::sync::atomic::Ordering::SeqCst) > 0 {
            let _ = self.over.lock().recv();
        }
        here(router(HOME), false)
    }
}

/// How long guests stay when a look hangs, with and without the owner's no in the command line.
#[tokio::test(flavor = "multi_thread")]
async fn a_look_that_hangs_keeps_nobody() {
    for says_no in [true, false] {
        let dir = tempfile::tempdir().unwrap();
        let (_over, over) = std::sync::mpsc::channel();
        let senses = Arc::new(Hangs {
            looks: Default::default(),
            over: Mutex::new(over),
        });
        let guard = Arc::new(EgressGuard::new("https://api.example.com", None));
        let sharing = Arc::new(Sharing::new(
            dir.path(),
            guard.clone(),
            senses.clone(),
            Arc::new(lists(Duration::ZERO)),
            || false,
        ));
        write_private(&dir.path().join(YES), HOME.as_bytes()).unwrap();
        let keeps = tokio::spawn(sharing.clone().keep(|_| {}));
        let until = async |is: &dyn Fn() -> bool| {
            let began = Instant::now();
            while !is() {
                assert!(began.elapsed() < Duration::from_secs(20));
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
            began.elapsed()
        };
        until(&|| guard.lets_guests()).await;
        until(&|| senses.looks() == 2).await;
        if says_no {
            no(dir.path()).unwrap();
        }
        let took = until(&|| !guard.lets_guests()).await;
        let most = if says_no { 1500 } else { 3500 };
        assert!(
            took < Duration::from_millis(most),
            "{took:?}, no: {says_no}"
        );
        if !says_no {
            assert!(sharing.words().contains("looks"), "{}", sharing.words());
        }
        tokio::time::sleep(Duration::from_secs(2)).await;
        assert!(!guard.lets_guests());
        assert_eq!(senses.looks(), 2, "one at a time");
        keeps.abort();
    }
}
