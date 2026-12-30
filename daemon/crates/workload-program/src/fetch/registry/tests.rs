//! With a registry that is made up, over https and with a certificate that only the test knows.

use std::convert::Infallible;
use std::net::{Ipv4Addr, SocketAddr};
use std::pin::Pin;
use std::sync::atomic::{AtomicUsize, Ordering::Relaxed};
use std::task::{Context, Poll};

use bytes::Bytes;
use http_body_util::Full;
use hyper::body::{Body, Frame, Incoming};
use hyper::header::HeaderMap;
use hyper::{Request, Response as Said};
use hyper_util::rt::TokioIo;
use iogrid_routing::egress::{Network, Seen};
use iogrid_routing::EgressGuard;
use parking_lot::Mutex;
use tokio_rustls::TlsAcceptor;

use super::*;

/// A status, headers, and a body.
pub(crate) type Answer = (u16, Vec<(&'static str, String)>, Vec<u8>);

/// A header of an answer that has no end: after its body nothing comes, and the connection stays.
pub(crate) const STANDS: &str = "x-stands";

/// A body that does not say how long it is, so that a header can say more than there is.
struct Unmeasured {
    body: Full<Bytes>,
    stands: bool,
}

impl Body for Unmeasured {
    type Data = Bytes;
    type Error = Infallible;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, Infallible>>> {
        match Pin::new(&mut self.body).poll_frame(cx) {
            Poll::Ready(None) if self.stands => Poll::Pending,
            next => next,
        }
    }
}

/// A home that is seen from outside under `HOME`, with a VPN that alone reaches `OF_THE_VPN`.
pub(crate) struct Home {
    /// Whether our server tells the address.
    pub(crate) known: bool,
}

const HOME: Ipv4Addr = Ipv4Addr::new(93, 184, 215, 14);
const OF_THE_VPN: Ipv4Addr = Ipv4Addr::new(93, 184, 217, 9);
const LOCAL: Ipv4Addr = Ipv4Addr::new(192, 168, 1, 9);

#[async_trait::async_trait]
impl Network for Home {
    async fn resolve(&self, target: &str) -> std::io::Result<Vec<SocketAddr>> {
        let ip = match target.strip_suffix(":443").unwrap() {
            "router.example" => HOME,
            "intranet.example" => OF_THE_VPN,
            literal => literal.parse().unwrap(),
        };
        Ok(vec![(ip, 443).into()])
    }

    async fn dial(&self, _: SocketAddr) -> std::io::Result<tokio::net::TcpStream> {
        unreachable!("the client connects by itself")
    }

    fn interfaces(&self) -> std::io::Result<Vec<(Ipv4Addr, u8)>> {
        Ok(vec![(LOCAL, 24)])
    }

    fn source(&self, to: Ipv4Addr) -> std::io::Result<Ipv4Addr> {
        Ok(if to == OF_THE_VPN {
            Ipv4Addr::new(10, 8, 0, 2)
        } else {
            LOCAL
        })
    }

    fn interface_of(&self, _: Ipv4Addr) -> Option<String> {
        None
    }

    async fn ask_outside(&self) -> std::io::Result<Seen> {
        if !self.known {
            return Err(std::io::ErrorKind::TimedOut.into());
        }
        Ok(Seen {
            addresses: vec![HOME],
            server: Ipv4Addr::new(93, 184, 220, 1),
            way: LOCAL,
        })
    }
}

impl Home {
    pub(crate) fn guard(self) -> Arc<EgressGuard> {
        let guard = EgressGuard::with_network(Arc::new(self), None);
        guard.share(true);
        Arc::new(guard)
    }
}

/// `registry.example` and `files.example`, which are this computer. That is what the test allows, and all else
/// is as at an owner.
pub(crate) struct Shop {
    pub(crate) internet: Internet,
    /// What it was asked for: `<host> <path> <range>`.
    pub(crate) asked: Arc<Mutex<Vec<String>>>,
}

impl Shop {
    /// `answer` is given the host, the path with its query, and the headers.
    pub(crate) fn new(
        answer: impl Fn(&str, &str, &HeaderMap) -> Answer + Send + Sync + 'static,
    ) -> Self {
        Self::at(Home { known: true }, answer)
    }

    fn at(
        home: Home,
        answer: impl Fn(&str, &str, &HeaderMap) -> Answer + Send + Sync + 'static,
    ) -> Self {
        let names = ["registry.example", "files.example"];
        let made = rcgen::generate_simple_self_signed(names.map(String::from)).unwrap();
        let key = rustls::pki_types::PrivatePkcs8KeyDer::from(made.key_pair.serialize_der());
        let ring = Arc::new(rustls::crypto::ring::default_provider());
        let tls = rustls::ServerConfig::builder_with_provider(ring)
            .with_safe_default_protocol_versions()
            .unwrap()
            .with_no_client_auth()
            .with_single_cert(vec![made.cert.der().clone()], key.into())
            .unwrap();
        let (listener, at) = here_listens();
        let asked = Arc::<Mutex<Vec<String>>>::default();
        let (answer, note) = (Arc::new(answer), Arc::clone(&asked));
        tokio::spawn(async move {
            let accept = TlsAcceptor::from(Arc::new(tls));
            while let Ok((way, _)) = listener.accept().await {
                let (accept, answer, note) = (accept.clone(), answer.clone(), note.clone());
                tokio::spawn(async move {
                    let Ok(way) = accept.accept(way).await else {
                        return;
                    };
                    let say = hyper::service::service_fn(|r: Request<Incoming>| {
                        let header =
                            |name: &str| r.headers().get(name).map(|v| v.to_str().unwrap());
                        let host = header("host").unwrap_or_default();
                        let path = r.uri().path_and_query().unwrap().as_str();
                        let range = header("range").unwrap_or_default();
                        let line = format!("{host} {path} {range}");
                        note.lock().push(line.trim_end().into());
                        let (status, headers, body) = answer(host, path, r.headers());
                        let body = Unmeasured {
                            body: Full::new(body.into()),
                            stands: headers.iter().any(|(name, _)| *name == STANDS),
                        };
                        let mut said = Said::builder().status(status);
                        for (name, value) in headers {
                            said = said.header(name, value);
                        }
                        let said = said.body(body).unwrap();
                        async move { Ok::<_, Infallible>(said) }
                    });
                    let http = hyper::server::conn::http1::Builder::new();
                    let _ = http.serve_connection(TokioIo::new(way), say).await;
                });
            }
        });
        let root = reqwest::Certificate::from_der(made.cert.der()).unwrap();
        let client = Client::builder().add_root_certificate(root);
        let client = names.iter().fold(client, |c, name| c.resolve(name, at));
        Self {
            internet: Internet::with(client, home.guard()).unwrap(),
            asked,
        }
    }
}

fn here_listens() -> (tokio::net::TcpListener, SocketAddr) {
    let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    listener.set_nonblocking(true).unwrap();
    let at = listener.local_addr().unwrap();
    (tokio::net::TcpListener::from_std(listener).unwrap(), at)
}

pub(crate) fn digest_of(bytes: &[u8]) -> String {
    of(Sha256::new_with_prefix(bytes))
}

/// An image with one layer, for this computer and for another one.
#[derive(Clone)]
pub(crate) struct Image {
    pub(crate) index: Vec<u8>,
    manifest: Vec<u8>,
    config: Vec<u8>,
    layer: Vec<u8>,
}

impl Image {
    /// `more` stands in the entry of the layer.
    pub(crate) fn new(more: serde_json::Value) -> Self {
        let layer = (0..300_001u32).flat_map(u32::to_le_bytes).collect();
        let program = json!({"Cmd": ["/serve"], "Env": ["LANG=C"], "Volumes": {"/its/data": {}}});
        Self::of(program, layer, more)
    }

    /// One whose program is this, with this layer twice.
    pub(crate) fn of(program: serde_json::Value, layer: Vec<u8>, more: serde_json::Value) -> Self {
        let own = Processor::of_this_computer().unwrap().word();
        let config = json!({"architecture": own, "config": program});
        let config = config.to_string().into_bytes();
        let mut entry = json!({"digest": digest_of(&layer), "size": layer.len(),
            "mediaType": "application/vnd.oci.image.layer.v1.tar"});
        for (name, value) in more.as_object().unwrap() {
            entry[name] = value.clone();
        }
        let manifest = json!({"schemaVersion": 2, "layers": [entry.clone(), entry],
            "config": {"digest": digest_of(&config), "size": config.len()}});
        let manifest = manifest.to_string().into_bytes();
        let index = json!({"schemaVersion": 2, "manifests": [
            {"digest": format!("sha256:{}", "0".repeat(64)), "platform": {"os": "linux", "architecture": "other"}},
            {"digest": digest_of(&manifest), "platform": {"os": "linux", "architecture": own}},
        ]});
        Self {
            index: index.to_string().into_bytes(),
            manifest,
            config,
            layer,
        }
    }

    pub(crate) fn name(&self, repository: &str) -> String {
        format!("registry.example/{repository}@{}", digest_of(&self.index))
    }

    fn all(&self) -> [&Vec<u8>; 4] {
        [&self.index, &self.manifest, &self.config, &self.layer]
    }

    /// The part that a path asks for.
    pub(crate) fn part(&self, path: &str) -> Option<&Vec<u8>> {
        let mut all = self.all().into_iter();
        all.find(|part| path.contains(&digest_of(part)))
    }
}

/// Without the long pauses between two tries.
fn registry(shop: &Shop, name: &str) -> Registry {
    let mut registry = Registry::of(&shop.internet, name).unwrap();
    registry.minute = Duration::from_millis(300);
    registry
}

/// The archive that containerd would get.
async fn copy(shop: &Shop, image: &Image) -> Result<Vec<u8>, Trouble> {
    let name = image.name("web");
    let mut registry = registry(shop, &name);
    let own = Processor::of_this_computer().unwrap();
    let image = registry.look(&name, own).await?;
    let (folder, mut archive) = (tempfile::tempdir().unwrap(), Vec::new());
    for part in &image.parts {
        let mut bytes = Vec::new();
        registry.part(part, &mut bytes, |_| {}).await?;
        std::fs::write(file_of(folder.path(), part), bytes).unwrap();
    }
    match image.write(folder.path(), &mut archive).await {
        Ok(()) => {}
        Err(Broken::Trouble(why)) => return Err(why),
        Err(Broken::Reader) => unreachable!("it writes into the memory"),
    }
    assert_eq!(std::fs::read_dir(folder.path()).unwrap().count(), 0);
    Ok(archive)
}

/// The files of an archive.
fn files(mut archive: &[u8]) -> Vec<(String, Vec<u8>)> {
    let mut all = Vec::new();
    while archive[0] != 0 {
        let text = |at: std::ops::Range<usize>| {
            let text = archive[at].split(|b| *b == 0).next().unwrap();
            String::from_utf8(text.to_vec()).unwrap()
        };
        let size = usize::from_str_radix(&text(124..136), 8).unwrap();
        all.push((text(0..100), archive[512..512 + size].to_vec()));
        archive = &archive[512 + size.next_multiple_of(512)..];
    }
    assert_eq!(archive.len(), 1024);
    all
}

#[tokio::test]
async fn an_image_comes_with_a_token_from_another_place_and_after_a_break() {
    let image = Image::new(json!({}));
    let (its, breaks) = (image.clone(), AtomicUsize::new(0));
    let shop = Shop::new(move |host, path, headers| {
        if path.starts_with("/token") {
            return (200, vec![], br#"{"access_token": "for-everybody"}"#.into());
        }
        let part = its.part(path).unwrap().clone();
        if host == "files.example" {
            // What the registry gives out is not for anybody else.
            assert!(!headers.contains_key("authorization"));
            let from = headers.get("range").map_or(0, |r| {
                let r = r.to_str().unwrap().strip_prefix("bytes=").unwrap();
                r.strip_suffix('-').unwrap().parse().unwrap()
            });
            let whole = part.len() - from;
            let end = match breaks.fetch_add(1, Relaxed) {
                0 => from + 500_000,
                1 => from,
                _ => part.len(),
            };
            let length = ("content-length", whole.to_string());
            // The second answer after the break begins at the beginning again.
            return match breaks.load(Relaxed) {
                3 => (200, vec![("content-length", part.len().to_string())], part),
                _ => (
                    if from > 0 { 206 } else { 200 },
                    vec![length],
                    part[from..end].to_vec(),
                ),
            };
        }
        if headers
            .get("authorization")
            .is_none_or(|a| a != "Bearer for-everybody")
        {
            let to = r#"Bearer realm="https://files.example/token?a=b",service="x y",scope="repository:web:pull""#;
            return (401, vec![("www-authenticate", to.into())], vec![]);
        }
        if part.len() > 100_000 {
            let to = format!("https://files.example/a/{path}?key=secret");
            return (307, vec![("location", to)], vec![]);
        }
        (200, vec![], part)
    });
    let archive = copy(&shop, &image).await.unwrap();
    let files = files(&archive);
    let index: serde_json::Value = serde_json::from_slice(&files[1].1).unwrap();
    assert_eq!(files[0].0, "oci-layout");
    assert_eq!(files[1].0, "index.json");
    let top = &index["manifests"][0];
    assert_eq!(
        top["annotations"]["io.containerd.image.name"],
        image.name("web")
    );
    assert_eq!(top["digest"], digest_of(&image.index));
    // Each part once, with its digest as the name, although the layer is in it twice.
    let want: Vec<_> = image
        .all()
        .map(|p| (place_of(&digest_of(p)), p.clone()))
        .into();
    assert!(files[2..] == want[..], "{:?}", shop.asked.lock());
    let asked = shop.asked.lock();
    assert!(
        asked
            .iter()
            .any(|a| a == "files.example /token?a=b&service=x+y&scope=repository%3Aweb%3Apull"),
        "{asked:?}"
    );
    assert_eq!(
        asked
            .iter()
            .filter(|a| a.ends_with(" bytes=500000-"))
            .count(),
        4,
        "{asked:?}"
    );
}

/// A Mac has no containerd that knows a part already: it gets all of them, or no archive.
#[tokio::test]
async fn an_archive_is_written_while_it_comes() {
    let image = Image::new(json!({}));
    let its = image.clone();
    let shop = Shop::new(move |_, path, _| (200, vec![], its.part(path).unwrap().clone()));
    let name = image.name("web");
    let own = Processor::of_this_computer().unwrap();
    let mut registry = registry(&shop, &name);
    let look = registry.look(&name, own).await.unwrap();
    // In their order, and the one that is there twice is in it twice: the machine lays them over each other.
    let layers: serde_json::Value =
        serde_json::from_slice(&look.texts[look.texts.len() - 2].1).unwrap();
    let layers = layers["layers"].as_array().unwrap().iter();
    let layers: Vec<_> = layers
        .map(|l| l["digest"].as_str().unwrap().to_string())
        .collect();
    assert_eq!(look.layers, layers);
    assert!(look.layers.len() > look.parts.len() && look.text().is_ok());
    let (mut archive, came) = (Vec::new(), AtomicUsize::new(0));
    let fetched = look.fetch(&mut registry, &mut archive, |n| {
        came.fetch_add(n, Relaxed);
    });
    assert!(fetched.await.is_ok());
    assert!(archive == copy(&shop, &image).await.unwrap());
    let size: u64 = look.parts.iter().map(|p| p.size).sum();
    assert_eq!(came.load(Relaxed) as u64, size);

    let its = image.clone();
    let wrong = Shop::new(move |_, path, _| {
        let mut part = its.part(path).unwrap().clone();
        if part.len() > 100_000 {
            part[70_000] ^= 1;
        }
        (200, vec![], part)
    });
    let mut registry = self::registry(&wrong, &name);
    let look = registry.look(&name, own).await.unwrap();
    let fetched = look.fetch(&mut registry, &mut Vec::new(), |_| {}).await;
    assert!(matches!(fetched, Err(Broken::Trouble(Trouble::Image(why))) if why == WRONG));
}

/// Whatever a registry says, nobody is asked but public addresses, over https and on port 443.
#[tokio::test]
async fn no_registry_leads_to_this_computer_or_its_home() {
    let (device, at) = here_listens();
    let heard = Arc::new(AtomicUsize::new(0));
    let count = Arc::clone(&heard);
    tokio::spawn(async move {
        while device.accept().await.is_ok() {
            count.fetch_add(1, Relaxed);
        }
    });
    let port = at.port();
    let ways = [
        (format!("http://127.0.0.1:{port}/restart?now=1"), "https"),
        (format!("https://127.0.0.1:{port}/"), "https"),
        (format!("http://localhost:{port}/"), "https"),
        ("http://files.example/".into(), "https"),
        ("https://files.example:8443/".into(), "https"),
        ("https://127.0.0.1/".into(), "loopback"),
        ("https://0x7f.1/".into(), "loopback"),
        ("https://2130706433/".into(), "loopback"),
        ("https://0.0.0.0/".into(), "this_host"),
        ("https://10.0.0.1/".into(), "private"),
        ("https://172.16.0.1/".into(), "private"),
        ("https://192.168.1.1/".into(), "private"),
        ("https://100.64.0.1/".into(), "carrier_nat"),
        (
            "https://169.254.169.254/latest/meta-data/".into(),
            "link_local",
        ),
        ("https://[::1]/".into(), "ipv6"),
        ("https://[fe80::1]/".into(), "ipv6"),
        ("https://[fd00::1]/".into(), "ipv6"),
        ("https://[::ffff:127.0.0.1]/".into(), "ipv6"),
        ("https://[::ffff:192.168.1.1]/".into(), "ipv6"),
        ("https://[64:ff9b::7f00:1]/".into(), "ipv6"),
    ];
    // The entry of the layer can name a place as well (OCI image manifest, `urls`).
    let named = json!({"urls": [ways[0].0, "https://192.168.1.1/"]});
    let image = Image::new(named);
    for (way, why) in &ways {
        for place in ["/manifests/", "/blobs/", "/token", "realm"] {
            let (its, to) = (image.clone(), way.clone());
            let shop = Shop::new(move |_, path, _| {
                let (realm, status) = match place {
                    "realm" => (to.clone(), 401),
                    "/token" => ("https://files.example/token".into(), 401),
                    _ => (String::new(), 200),
                };
                if path.contains(place) {
                    return (307, vec![("location", to.clone())], vec![]);
                }
                let realm = format!("Bearer realm=\"{realm}\"");
                (
                    status,
                    vec![("www-authenticate", realm)],
                    its.part(path).unwrap().clone(),
                )
            });
            let said = copy(&shop, &image).await.unwrap_err();
            let is_the_image = matches!(&said, Trouble::Image(w) if w.contains(why));
            assert!(is_the_image, "{way} from {place}: {said}");
        }
        let its = way.split_once("://").unwrap().1.split_once('/').unwrap().0;
        let name = format!("{its}/web@{}", digest_of(b""));
        let shop = Shop::new(|_, _, _| unreachable!());
        let said = Registry::of(&shop.internet, &name)
            .unwrap()
            .text("manifests", &digest_of(b""))
            .await;
        assert!(said.is_err(), "{name}");
    }
    // Without all that it comes, and what the entry names is not asked.
    let its = image.clone();
    let shop = Shop::new(move |_, path, _| (200, vec![], its.part(path).unwrap().clone()));
    copy(&shop, &image).await.unwrap();
    assert_eq!(heard.load(Relaxed), 0);
}

/// A name is looked at when its addresses are known. Those without a dot are not looked up at all. What only this
/// home may not reach, another one may.
#[tokio::test]
async fn nobody_is_asked_at_the_address_of_the_home_or_behind_its_vpn() {
    let ways = [
        ("localhost", "local_name"),
        ("router", "local_name"),
        ("printer.local", "local_name"),
        ("router.example", "own_address"),
        ("93.184.215.14", "own_address"),
        ("93.184.215.201", "own_address"),
        ("intranet.example", "not_by_the_internet"),
        ("93.184.217.9", "not_by_the_internet"),
    ];
    for known in [true, false] {
        for (host, why) in ways {
            let why = match why {
                "local_name" => why,
                _ if known => why,
                _ => "own_address_unknown",
            };
            // As the registry, and as the place that one sends us on to.
            let to = format!("https://{host}/");
            let shop = Shop::at(Home { known }, move |_, _, _| {
                (307, vec![("location", to.clone())], vec![])
            });
            for registry in [host, "registry.example"] {
                let name = format!("{registry}/web@{}", digest_of(b""));
                let mut registry = Registry::of(&shop.internet, &name).unwrap();
                let said = registry
                    .text("manifests", &digest_of(b""))
                    .await
                    .unwrap_err();
                let is_here = matches!(&said, Trouble::Here(w) if w.contains(why));
                assert!(is_here, "{host}, {why}: {said}");
            }
            assert_eq!(shop.asked.lock().len(), 1, "{host}");
        }
    }
}

/// The token is the registry's. A store that sees it beside the signature in its address may refuse both.
#[tokio::test]
async fn what_the_registry_gives_out_goes_to_nobody_else() {
    let image = Image::new(json!({}));
    let (its, seen) = (image.clone(), Arc::<Mutex<Vec<String>>>::default());
    let note = Arc::clone(&seen);
    let shop = Shop::new(move |host, path, headers| {
        let to = |to: &str| (307, vec![("location", to.to_string())], vec![]);
        if path.starts_with("/token") {
            return (200, vec![], br#"{"token": "for-everybody"}"#.into());
        }
        let has_it = headers.contains_key("authorization");
        note.lock().push(format!("{host} {has_it}"));
        assert!(!headers.contains_key("referer"), "{headers:?}");
        let part = its.part(path).unwrap();
        match (host, path) {
            ("registry.example", _) if !has_it => {
                let realm = r#"Bearer realm="https://files.example/token""#;
                (401, vec![("www-authenticate", realm.into())], vec![])
            }
            ("registry.example", path) if path.starts_with("/v2/") => to(&format!("/here{path}")),
            ("registry.example", path) => to(&format!("https://files.example/first{path}?key=x")),
            (_, path) if path.starts_with("/first") => to(&path.replace("/first", "/second")),
            _ => (200, vec![], part.clone()),
        }
    });
    copy(&shop, &image).await.unwrap();
    let seen = seen.lock().clone();
    assert_eq!(
        seen[..5],
        [
            "registry.example false",
            "registry.example true",
            "registry.example true",
            "files.example false",
            "files.example false"
        ]
    );
    assert!(
        !seen.contains(&"files.example true".to_string()),
        "{seen:?}"
    );

    // Not for ever.
    let shop = Shop::new(|_, path, _| (307, vec![("location", format!("{path}x"))], vec![]));
    let why = copy(&shop, &image).await.unwrap_err();
    assert!(
        matches!(&why, Trouble::Image(w) if w.contains("again and again")),
        "{why}"
    );
    assert_eq!(shop.asked.lock().len(), 1 + REDIRECTS);
}

/// A registry that gives a byte for each connection, or one that says no more: after some tries it is over.
#[tokio::test]
async fn a_registry_that_drips_is_not_waited_for() {
    let image = Image::new(json!({}));
    for stands in [false, true] {
        let its = image.clone();
        let shop = Shop::new(move |_, path, headers| {
            let part = its.part(path).unwrap();
            if part.len() < 100_000 {
                return (200, vec![], part.clone());
            }
            let from = headers.get("range").map_or(0, |r| {
                let r = r.to_str().unwrap().strip_prefix("bytes=").unwrap();
                r.strip_suffix('-').unwrap().parse().unwrap()
            });
            let mut more = vec![("content-length", (part.len() - from).to_string())];
            if stands {
                more.push((STANDS, "1".into()));
            }
            let status = if from > 0 { 206 } else { 200 };
            (status, more, part[from..=from].to_vec())
        });
        let why = timeout(Duration::from_secs(60), copy(&shop, &image)).await;
        let why = why.expect("it goes on and on").unwrap_err();
        assert!(matches!(why, Trouble::Here(_)), "{why}");
        let layer = digest_of(&image.layer);
        let asked = shop.asked.lock();
        let asked = asked.iter().filter(|a| a.contains(&layer)).count();
        assert_eq!(asked, TRIES as usize);
    }
}

#[tokio::test]
async fn what_the_registry_says_is_of_the_image_or_of_this_computer() {
    let image = Image::new(json!({}));
    for (status, is_the_image) in [
        (401, true),
        (404, true),
        (403, false),
        (429, false),
        (500, false),
        (503, false),
    ] {
        let shop = Shop::new(move |_, path, _| match path {
            "/token" => (200, vec![], br#"{"token": "x"}"#.into()),
            _ => {
                let to = r#"Bearer realm="https://files.example/token""#;
                (status, vec![("www-authenticate", to.into())], vec![])
            }
        });
        let why = copy(&shop, &image).await.unwrap_err();
        assert_eq!(
            matches!(why, Trouble::Image(_)),
            is_the_image,
            "{status}: {why}"
        );
        assert_eq!(
            matches!(why, Trouble::Here(_)),
            !is_the_image,
            "{status}: {why}"
        );
    }
    // Other bytes than those of the digest.
    for part in ["/manifests/", "/blobs/"] {
        let its = image.clone();
        let shop = Shop::new(move |_, path, _| {
            let mut bytes = its.part(path).unwrap().clone();
            if path.contains(part) {
                bytes[0] ^= 1;
            }
            (200, vec![], bytes)
        });
        let why = copy(&shop, &image).await.unwrap_err();
        assert!(matches!(&why, Trouble::Image(w) if w == WRONG), "{why}");
    }
}

/// Ours ends as a whole when a part of it panics, with the programs of all customers.
#[tokio::test]
async fn a_part_whose_digest_is_none_is_of_the_image() {
    let config = br#"{"config": {"Cmd": ["/serve"]}}"#.to_vec();
    for digest in [
        "",
        "sha256:",
        "../../x",
        &"a".repeat(600),
        &"a".repeat(1 << 20),
    ] {
        let manifest = json!({"layers": [{"digest": digest, "size": 5}],
            "config": {"digest": digest_of(&config), "size": config.len()}});
        let manifest = manifest.to_string().into_bytes();
        let name = format!("registry.example/web@{}", digest_of(&manifest));
        let config = config.clone();
        let shop = Shop::new(move |_, path, _| match path {
            path if path.contains("/manifests/") => (200, vec![], manifest.clone()),
            _ => (200, vec![], config.clone()),
        });
        let own = Processor::of_this_computer().unwrap();
        let done = registry(&shop, &name).look(&name, own).await;
        assert!(
            matches!(done, Err(Trouble::Image(_))),
            "{} letters",
            digest.len()
        );
    }
}

/// The tool of containerd and we read the settings of an image as a whole, into the memory that is there for all
/// programs. Whoever makes an image says how long they are.
#[tokio::test]
async fn settings_without_an_end_are_of_the_image() {
    let mut config = br#"{"config": {"Cmd": ["/serve"]}}"#.to_vec();
    config.resize(LONGEST_MANIFEST + 1, b' ');
    // Also when its manifest calls them short: they may be here already, as the layer of another image.
    for said in [config.len(), 1] {
        let manifest =
            json!({"layers": [], "config": {"digest": digest_of(&config), "size": said}});
        let manifest = manifest.to_string().into_bytes();
        let name = format!("registry.example/web@{}", digest_of(&manifest));
        let config = config.clone();
        let shop = Shop::new(move |_, path, _| match path {
            path if path.contains("/manifests/") => (200, vec![], manifest.clone()),
            _ => (200, vec![], config.clone()),
        });
        let mut registry = registry(&shop, &name);
        registry.minute = Duration::from_secs(20);
        let own = Processor::of_this_computer().unwrap();
        let done = registry.look(&name, own).await;
        assert!(
            matches!(done, Err(Trouble::Image(_))),
            "{said} bytes, as it says"
        );
    }
}

/// While containerd writes the same bytes once more.
#[tokio::test]
async fn a_part_gives_its_space_back_on_the_way() {
    let folder = tempfile::tempdir().unwrap();
    let (size, layer) = (100 << 20, digest_of(b""));
    let part: Blob = serde_json::from_value(json!({"digest": layer, "size": size})).unwrap();
    let from = file_of(folder.path(), &part);
    std::fs::write(&from, vec![7u8; size]).unwrap();
    let (mut its, mut ours) = tokio::io::duplex(1 << 20);
    let at = from.clone();
    let writes = tokio::spawn(async move { pour(&at, size as u64, &mut its).await.is_ok() });
    let mut piece = vec![0; 80 << 20];
    ours.read_exact(&mut piece).await.unwrap();
    let left = std::os::unix::fs::MetadataExt::blocks(&std::fs::metadata(&from).unwrap()) * 512;
    assert!(left <= 40 << 20, "{left} bytes are still there");
    let mut rest = Vec::new();
    ours.read_to_end(&mut rest).await.unwrap();
    assert!(writes.await.unwrap() && !from.exists());
    assert!(piece.len() + rest.len() == size && piece.iter().chain(&rest).all(|b| *b == 7));
}

#[test]
fn a_challenge_is_taken_apart() {
    let said = r#"Bearer realm="https://a.example/t?x=1", service="a,b",scope="repository:x:pull""#;
    let parts = challenge(said).unwrap();
    assert_eq!(parts["realm"], "https://a.example/t?x=1");
    assert_eq!(
        (parts["service"], parts["scope"]),
        ("a,b", "repository:x:pull")
    );
    assert_eq!(challenge(r#"Basic realm="x""#), None);
    assert_eq!(challenge(r#"Bearer realm="x"#), None);
}

#[tokio::test]
async fn a_layer_may_be_larger_than_eight_gigabytes() {
    let mut small = Vec::new();
    assert!(head(&mut small, "a", (1 << 33) - 1).await.is_ok());
    assert_eq!(&small[124..136], b"77777777777\0");
    let mut large = Vec::new();
    assert!(head(&mut large, "a", 1 << 33).await.is_ok());
    assert_eq!(large[124..136], [0x80, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0]);
}
