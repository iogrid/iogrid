//! With real sockets behind the guard; only the world around this computer is made up.

use std::net::IpAddr;
use std::sync::atomic::AtomicUsize;

use http_body_util::{Full, StreamBody};
use serde_json::Value;
use tokio::net::TcpListener;

use super::*;
use iogrid_routing::egress::fake::{guard as sharing_guard, ip, FakeNetwork, OUTSIDE, SERVER};
use iogrid_routing::egress::NOT_SHARED;

const PUBLIC: &str = "93.184.216.34";

fn vectors() -> Value {
    serde_json::from_str(include_str!(
        "../../../../../docs/contracts/vpn-v1/vectors.json"
    ))
    .unwrap()
}

fn words(v: &Value) -> Vec<String> {
    let all = v.as_array().unwrap().iter();
    all.map(|w| w.as_str().unwrap().into()).collect()
}

/// A home whose owner has said yes to their own devices and to nobody else, and a website.
async fn home() -> (Arc<FakeNetwork>, Arc<EgressGuard>, TcpListener) {
    let website = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut network = FakeNetwork::default();
    network
        .hosts
        .insert(ip(PUBLIC), website.local_addr().unwrap());
    let network = Arc::new(network);
    let guard = Arc::new(sharing_guard(&network));
    guard.share(false);
    guard.let_own_devices(true);
    (network, guard, website)
}

fn names(network: &FakeNetwork, name: &str, answers: &[&[&str]]) {
    let answers = answers.iter().map(|a| a.iter().map(|s| ip(s)).collect());
    let mut names = network.names.lock().unwrap();
    names.insert(name.into(), answers.collect());
}

fn own() -> RunId {
    RUN.to_string().try_into().unwrap()
}

fn asks(to: &str, body: Body) -> Request<Body> {
    let ask = Request::post(PATH).header(TO, to);
    ask.body(body).unwrap()
}

fn nothing() -> Body {
    Empty::new().map_err(|e| match e {}).boxed()
}

/// A body that is sent piece by piece.
fn pieces() -> (mpsc::Sender<Bytes>, Body) {
    let (send, mut bytes) = mpsc::channel::<Bytes>(1);
    let pieces = futures_from(move |cx| bytes.poll_recv(cx));
    (send, BodyExt::boxed(StreamBody::new(pieces)))
}

struct Pieces<F>(F);
impl<F: FnMut(&mut Context<'_>) -> Poll<Option<Bytes>> + Unpin> futures::Stream for Pieces<F> {
    type Item = Result<Frame<Bytes>, BodyError>;
    fn poll_next(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Option<Self::Item>> {
        (self.0)(cx).map(|b| b.map(|b| Ok(Frame::data(b))))
    }
}
fn futures_from<F: FnMut(&mut Context<'_>) -> Poll<Option<Bytes>> + Unpin>(f: F) -> Pieces<F> {
    Pieces(f)
}

/// What it says when there is no connection.
async fn why(door: &OwnDevices, to: &str) -> (u16, String) {
    let answer = door.request(&own(), asks(to, nothing())).await.unwrap();
    let why = answer.headers().get(WHY).map(|w| w.to_str().unwrap());
    (answer.status().as_u16(), why.unwrap_or("").to_string())
}

fn refused() -> (u16, String) {
    (403, "refused".into())
}

#[test]
fn the_words_are_those_of_the_contract() {
    let v = vectors();
    for (word, ours) in [("run", RUN), ("path", PATH), ("to", TO), ("why", WHY)] {
        assert_eq!(v[word], ours, "{word}");
    }
    let answers = [
        Why::Refused,
        Why::NotFound,
        Why::NoAnswer,
        Why::Busy,
        Why::NotYet,
    ];
    let said = answers.map(|w| {
        let answer = w.answer();
        let why = answer.headers()[WHY].to_str().unwrap().to_string();
        serde_json::json!({"why": why, "status": answer.status().as_u16()})
    });
    assert_eq!(v["answers"], Value::from(said.to_vec()));
    for t in v["targets"].as_array().unwrap() {
        let (host, port) = (t["host"].as_str().unwrap(), &t["port"]);
        let want = match host.contains(':') {
            true => format!("[{}]:{port}", host.parse::<Ipv6Addr>().unwrap()),
            false => format!("{host}:{port}"),
        };
        assert_eq!(target_in(t["to"].as_str().unwrap()), Some(want));
    }
    for wrong in words(&v["wrong_targets"]) {
        assert_eq!(target_in(&wrong), None, "{wrong:?}");
    }
}

#[tokio::test]
async fn a_device_reaches_a_website_and_both_hear_the_last_word() {
    let (network, guard, website) = home().await;
    names(&network, "shop.example", &[&[PUBLIC]]);
    let door = OwnDevices::new(guard);
    let serves = tokio::spawn(async move {
        let (mut socket, _) = website.accept().await.unwrap();
        let mut asked = Vec::new();
        // Until the device has said its last word.
        socket.read_to_end(&mut asked).await.unwrap();
        socket.write_all(b"the page").await.unwrap();
        asked
    });
    let body = Full::new(Bytes::from_static(b"the question")).map_err(|e| match e {});
    let answer = door
        .request(&own(), asks("Shop.Example.:443", body.boxed()))
        .await
        .unwrap();
    assert_eq!(answer.status(), 200);
    let page = answer.into_body().collect().await.unwrap().to_bytes();
    assert_eq!(&page[..], b"the page");
    assert_eq!(serves.await.unwrap(), b"the question");
    let dialled = network.dialled.lock().unwrap().clone();
    assert_eq!(dialled, [format!("{PUBLIC}:443").parse().unwrap()]);
}

#[tokio::test]
async fn each_yes_stands_for_itself() {
    let (network, guard, _website) = home().await;
    names(&network, "shop.example", &[&[PUBLIC]]);
    let door = OwnDevices::new(guard.clone());
    // The yes to their own devices is none to customers.
    assert_eq!(guard.refusal(ip(PUBLIC)), Some(NOT_SHARED));
    assert!(matches!(
        guard.connect("shop.example:443").await,
        Err(EgressError::Blocked(NOT_SHARED))
    ));
    // And the other way round.
    guard.share(true);
    guard.let_own_devices(false);
    let gone = door
        .request(&own(), asks("shop.example:443", nothing()))
        .await;
    assert!(matches!(gone, Err(Trouble::Gone)));
    assert_eq!(*network.lookups.lock().unwrap(), 0);
    // Nor is it one to a run that a customer has ordered.
    guard.let_own_devices(true);
    let other = "0".repeat(32).try_into().unwrap();
    let gone = door.request(&other, asks("shop.example:443", nothing()));
    assert!(matches!(gone.await, Err(Trouble::Gone)));
    assert!(network.dialled.lock().unwrap().is_empty());
}

#[tokio::test]
async fn nothing_goes_into_the_home_to_the_router_to_us_or_to_a_mail_server() {
    let (network, guard, _website) = home().await;
    let door = OwnDevices::new(guard);
    let v = vectors();
    let mut never = words(&v["private"]);
    // The computer and its neighbour, two of a documentation range, the home from outside and our server.
    never.extend(["192.168.1.9", "192.168.1.1", "203.0.113.1", "203.0.113.255"].map(String::from));
    never.extend([OUTSIDE.to_string(), SERVER.to_string()]);
    // IPv6 that is on the internet: a router answers on such an address from the inside.
    never.push("2606:4700:4700::1111".into());
    for (i, address) in never.iter().enumerate() {
        let literal = match address.parse::<IpAddr>().unwrap() {
            IpAddr::V4(v4) => format!("{v4}:443"),
            IpAddr::V6(v6) => format!("[{v6}]:443"),
        };
        assert_eq!(why(&door, &literal).await, refused(), "{literal}");
        let name = format!("leads-inside-{i}.example");
        names(&network, &name, &[&[address]]);
        assert_eq!(
            why(&door, &format!("{name}:443")).await,
            refused(),
            "{address}"
        );
    }
    for port in v["refused_ports"].as_array().unwrap() {
        assert_eq!(
            why(&door, &format!("{PUBLIC}:{port}")).await,
            refused(),
            "{port}"
        );
    }
    let looked_up = *network.lookups.lock().unwrap();
    for name in ["printer", "printer.local", "localhost", "router.LOCAL."] {
        assert_eq!(why(&door, &format!("{name}:80")).await, refused(), "{name}");
    }
    for wrong in words(&v["wrong_targets"]) {
        assert_eq!(why(&door, &wrong).await, refused(), "{wrong:?}");
    }
    assert_eq!(*network.lookups.lock().unwrap(), looked_up);
    assert!(network.dialled.lock().unwrap().is_empty());
}

#[tokio::test]
async fn a_name_that_changes_its_address_leads_nowhere_else() {
    let (network, guard, website) = home().await;
    // The first answer is good, every later one leads to the router.
    names(&network, "rebind.example", &[&[PUBLIC], &["192.168.1.1"]]);
    // Both at once: the good one counts, whatever stands first.
    names(&network, "both.example", &[&["192.168.1.1", PUBLIC, "::1"]]);
    let door = OwnDevices::new(guard);
    for (n, name) in ["rebind.example", "both.example"].iter().enumerate() {
        let answer = door
            .request(&own(), asks(&format!("{name}:80"), nothing()))
            .await
            .unwrap();
        assert_eq!(answer.status(), 200, "{name}");
        website.accept().await.unwrap();
        assert_eq!(*network.lookups.lock().unwrap(), n + 1, "{name}");
    }
    assert_eq!(why(&door, "rebind.example:80").await, refused());
    let good = format!("{PUBLIC}:80").parse().unwrap();
    assert_eq!(*network.dialled.lock().unwrap(), [good, good]);
}

#[tokio::test]
async fn it_says_why_there_is_no_connection() {
    let (_network, guard, website) = home().await;
    let door = OwnDevices::new(guard.clone());
    let said = |word: &str, status: u16| (status, word.to_string());
    assert_eq!(
        why(&door, "nowhere.example:443").await,
        said("not_found", 502)
    );
    assert_eq!(why(&door, "9.9.9.9:443").await, said("no_answer", 504));

    let mut all = Vec::new();
    for _ in 0..MOST_OPEN {
        let (send, body) = pieces();
        let to = format!("{PUBLIC}:443");
        let answer = door.request(&own(), asks(&to, body)).await.unwrap();
        assert_eq!(answer.status(), 200);
        all.push((send, answer, website.accept().await.unwrap()));
    }
    assert_eq!(
        why(&door, &format!("{PUBLIC}:443")).await,
        said("busy", 503)
    );
    all.pop();
    // Its place is free as soon as the task has seen it.
    for _ in 0..100 {
        if door.places.available_permits() > 0 {
            break;
        }
        tokio::time::sleep(Duration::from_millis(10)).await;
    }
    assert_eq!(door.places.available_permits(), 1);

    let network = Arc::new(FakeNetwork::default()); // our server is silent
    let unknown = Arc::new(EgressGuard::with_network(network, None));
    unknown.let_own_devices(true);
    let door = OwnDevices::new(unknown);
    assert_eq!(
        why(&door, &format!("{PUBLIC}:443")).await,
        said("not_yet", 503)
    );
}

/// An open connection: what the device sends, what it gets, and the socket of the website.
async fn opened(
    door: &OwnDevices,
    website: &TcpListener,
) -> (mpsc::Sender<Bytes>, Body, TcpStream) {
    let (send, body) = pieces();
    let to = format!("{PUBLIC}:443");
    let answer = door.request(&own(), asks(&to, body)).await.unwrap();
    assert_eq!(answer.status(), 200);
    let (mut socket, _) = website.accept().await.unwrap();
    send.send(Bytes::from_static(b"hello")).await.unwrap();
    let mut hello = [0; 5];
    socket.read_exact(&mut hello).await.unwrap();
    (send, answer.into_body(), socket)
}

/// What the website still reads until its connection is closed.
async fn rest(socket: &mut TcpStream) -> usize {
    let mut rest = Vec::new();
    let read = tokio::time::timeout(Duration::from_secs(5), socket.read_to_end(&mut rest));
    let _ = read.await.expect("the connection to the website is closed");
    rest.len()
}

#[tokio::test]
async fn a_no_of_the_owner_ends_what_is_open() {
    let (_network, guard, website) = home().await;
    let door = OwnDevices::new(guard.clone());
    let (_send, mut body, mut socket) = opened(&door, &website).await;
    socket.write_all(b"half a page").await.unwrap();
    let half = body.frame().await.unwrap().unwrap().into_data().unwrap();
    assert_eq!(&half[..], b"half a page");
    guard.let_own_devices(false);
    // It broke off, and does not look like the end of the page.
    assert!(body.frame().await.unwrap().is_err());
    assert!(body.frame().await.is_none());
    assert_eq!(rest(&mut socket).await, 0);
}

#[tokio::test]
async fn a_device_that_hangs_up_leaves_nothing_open() {
    let (_network, guard, website) = home().await;
    let door = OwnDevices::new(guard);
    let (_send, body, mut socket) = opened(&door, &website).await;
    drop(body);
    assert_eq!(rest(&mut socket).await, 0);
}

#[tokio::test]
async fn a_slow_website_slows_the_device_down() {
    let (_network, guard, website) = home().await;
    let door = OwnDevices::new(guard);
    let (send, _body, mut socket) = opened(&door, &website).await;
    let piece = Bytes::from(vec![7; 1 << 20]);
    let mut sent = 0;
    // The website reads nothing, so at some point nothing more is taken.
    while let Ok(taken) =
        tokio::time::timeout(Duration::from_millis(500), send.send(piece.clone())).await
    {
        taken.unwrap();
        sent += piece.len();
        assert!(sent < 64 << 20, "it takes everything");
    }
    drop(send);
    // And nothing of it is lost.
    assert_eq!(rest(&mut socket).await, sent);
}

/// A program of a customer, on the same line.
struct Program;

#[async_trait]
impl Door for Program {
    async fn request(&self, run: &RunId, _: Request<Body>) -> Result<Response<Body>, Trouble> {
        assert_ne!(run.as_str(), RUN);
        let mut answer = Response::new(nothing());
        *answer.status_mut() = StatusCode::IM_A_TEAPOT;
        Ok(answer)
    }
}

#[tokio::test]
async fn the_line_stands_as_long_as_somebody_wants_it() {
    let (_network, guard, _website) = home().await;
    guard.let_own_devices(false);
    let home = tempfile::tempdir().unwrap();
    let folder = home.path().to_path_buf();
    assert!(!chosen(&folder));
    std::fs::write(folder.join(FILE), "yes, but").unwrap();
    assert!(!chosen(&folder));
    choose(&folder, false).unwrap();
    choose(&folder, false).unwrap();

    let paused = Arc::new(AtomicBool::new(false));
    let (programs, want) = watch::channel(false);
    let (help, place) = watch::channel(None);
    let others = Others {
        door: Arc::new(Program),
        want,
        help: Some(place),
    };
    let pause = paused.clone();
    let (now, lines) = watch::channel::<Option<Arc<dyn Door>>>(None);
    let opened = Arc::new(AtomicUsize::new(0));
    let all = opened.clone();
    let keeps = tokio::spawn(keep(
        folder.clone(),
        guard.clone(),
        move || pause.load(Ordering::SeqCst),
        Some(others),
        move |door, mut end| {
            let now = now.clone();
            all.fetch_add(1, Ordering::SeqCst);
            async move {
                now.send_replace(Some(door));
                let _ = end.wait_for(|end| *end).await;
                now.send_replace(None);
            }
        },
    ));
    let becomes = |stands: bool| {
        let mut lines = lines.clone();
        async move {
            let is = lines.wait_for(|line| line.is_some() == stands);
            let is = tokio::time::timeout(Duration::from_secs(5), is).await;
            is.expect("the line follows").unwrap().clone()
        }
    };
    // Whether the way of the own devices is there.
    let own_way = |door: Arc<dyn Door>| async move {
        let run = own();
        let asks = door.request(&run, Request::post(PATH).body(nothing()).unwrap());
        asks.await.is_ok()
    };
    tokio::time::sleep(LOOKS_EVERY + Duration::from_millis(100)).await;
    becomes(false).await;
    choose(&folder, true).unwrap();
    assert!(chosen(&folder));
    let door = becomes(true).await.unwrap();
    assert!(own_way(door.clone()).await);
    paused.store(true, Ordering::SeqCst);
    becomes(false).await;
    assert!(!own_way(door).await);
    paused.store(false, Ordering::SeqCst);
    becomes(true).await;
    choose(&folder, false).unwrap();
    becomes(false).await;
    guard.no_own_devices().await;
    assert_eq!(opened.load(Ordering::SeqCst), 2);

    // A customer's program has a line, and no yes of the owner to anything else.
    programs.send_replace(true);
    let door = becomes(true).await.unwrap();
    let other = "0".repeat(32).try_into().unwrap();
    let answer = door.request(&other, asks("shop.example:443", nothing()));
    assert_eq!(answer.await.unwrap().status(), StatusCode::IM_A_TEAPOT);
    assert!(!own_way(door.clone()).await);
    // A yes and a no use the line that stands.
    choose(&folder, true).unwrap();
    while !own_way(door.clone()).await {
        tokio::time::sleep(Duration::from_millis(10)).await;
    }
    choose(&folder, false).unwrap();
    guard.no_own_devices().await;
    tokio::time::sleep(LOOKS_EVERY).await;
    assert!(becomes(true).await.is_some());
    programs.send_replace(false);
    becomes(false).await;
    assert_eq!(opened.load(Ordering::SeqCst), 3);

    // Help with signing in has a line as long as it has a place, and that is no yes to anything else.
    let place = "7".repeat(32).try_into().unwrap();
    let others = false;
    help.send_replace(Some(Helping { place, others }));
    let door = becomes(true).await.unwrap();
    assert!(!own_way(door).await);
    // The same line stays for a program that comes meanwhile, and after the help.
    programs.send_replace(true);
    help.send_replace(None);
    tokio::time::sleep(Duration::from_millis(100)).await;
    assert!(becomes(true).await.is_some());
    programs.send_replace(false);
    becomes(false).await;
    assert_eq!(opened.load(Ordering::SeqCst), 4);
    keeps.abort();
}
