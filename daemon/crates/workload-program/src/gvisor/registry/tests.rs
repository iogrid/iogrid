//! With a registry that is made up, over https and with a certificate that only the test knows.

use std::convert::Infallible;
use std::net::SocketAddr;
use std::pin::Pin;
use std::sync::atomic::{AtomicUsize, Ordering::Relaxed};
use std::task::{Context, Poll};

use bytes::Bytes;
use http_body_util::Full;
use hyper::body::{Body, Frame, Incoming};
use hyper::header::HeaderMap;
use hyper::{Request, Response as Said};
use hyper_util::rt::TokioIo;
use parking_lot::Mutex;
use tokio_rustls::TlsAcceptor;

use super::*;

/// A status, headers, and a body.
pub(in crate::gvisor) type Answer = (u16, Vec<(&'static str, String)>, Vec<u8>);

/// A body that does not say how long it is, so that a header can say more than there is.
struct Unmeasured(Full<Bytes>);

impl Body for Unmeasured {
    type Data = Bytes;
    type Error = Infallible;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, Infallible>>> {
        Pin::new(&mut self.0).poll_frame(cx)
    }
}

/// `registry.example` and `files.example`, which are this computer. That is what the test allows, and all else
/// is as at an owner.
pub(in crate::gvisor) struct Shop {
    pub(in crate::gvisor) internet: Internet,
    /// What it was asked for: `<host> <path> <range>`.
    pub(in crate::gvisor) asked: Arc<Mutex<Vec<String>>>,
}

impl Shop {
    /// `answer` is given the host, the path with its query, and the headers.
    pub(in crate::gvisor) fn new(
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
                        let mut said = Said::builder().status(status);
                        for (name, value) in headers {
                            said = said.header(name, value);
                        }
                        let said = said.body(Unmeasured(Full::new(body.into()))).unwrap();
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
            internet: Internet::with(client).unwrap(),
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

pub(in crate::gvisor) fn digest_of(bytes: &[u8]) -> String {
    of(Sha256::new_with_prefix(bytes))
}

/// An image with one layer, for this computer and for another one.
#[derive(Clone)]
pub(in crate::gvisor) struct Image {
    pub(in crate::gvisor) index: Vec<u8>,
    manifest: Vec<u8>,
    config: Vec<u8>,
    layer: Vec<u8>,
}

impl Image {
    /// `more` stands in the entry of the layer.
    pub(in crate::gvisor) fn new(more: serde_json::Value) -> Self {
        let own = Processor::of_this_computer().unwrap().word();
        let config = json!({"architecture": own, "config": {"Cmd": ["/serve"], "Env": ["LANG=C"]}});
        let config = config.to_string().into_bytes();
        let layer: Vec<u8> = (0..300_001u32).flat_map(u32::to_le_bytes).collect();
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

    pub(in crate::gvisor) fn name(&self, repository: &str) -> String {
        format!("registry.example/{repository}@{}", digest_of(&self.index))
    }

    fn all(&self) -> [&Vec<u8>; 4] {
        [&self.index, &self.manifest, &self.config, &self.layer]
    }

    /// The part that a path asks for.
    pub(in crate::gvisor) fn part(&self, path: &str) -> Option<&Vec<u8>> {
        let mut all = self.all().into_iter();
        all.find(|part| path.contains(&digest_of(part)))
    }
}

async fn copy(shop: &Shop, image: &Image) -> Result<Vec<u8>, Trouble> {
    let name = image.name("web");
    let registry = Registry::of(&shop.internet, &name)?;
    let own = Processor::of_this_computer().unwrap();
    let (nothing, mut archive) = (HashSet::new(), Vec::new());
    let done = registry.copy(&name, own, &nothing, &mut archive).await;
    match done {
        Ok(()) => Ok(archive),
        Err(Broken::Trouble(why)) => Err(why),
        Err(Broken::Reader) => unreachable!("it writes into the memory"),
    }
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
            .manifest(&digest_of(b""))
            .await;
        assert!(said.is_err(), "{name}");
    }
    // Without all that it comes, and what the entry names is not asked.
    let its = image.clone();
    let shop = Shop::new(move |_, path, _| (200, vec![], its.part(path).unwrap().clone()));
    copy(&shop, &image).await.unwrap();
    assert_eq!(heard.load(Relaxed), 0);
}

/// A name is looked at when its addresses are known. These are not looked up at all.
#[tokio::test]
async fn a_name_of_the_home_is_not_looked_up() {
    let internet = Internet::new().unwrap();
    for host in ["localhost", "router", "printer.local"] {
        let image = format!("{host}/web@{}", digest_of(b""));
        let said = Registry::of(&internet, &image)
            .unwrap()
            .manifest(&digest_of(b""))
            .await;
        let said = said.unwrap_err();
        // Another home may know it as something else.
        assert!(
            matches!(&said, Trouble::Here(w) if w.contains("local_name")),
            "{said}"
        );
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
        let registry = Registry::of(&shop.internet, &name).unwrap();
        let own = Processor::of_this_computer().unwrap();
        let (nothing, mut archive) = (HashSet::new(), Vec::new());
        let done = registry.copy(&name, own, &nothing, &mut archive).await;
        let is_the_image = matches!(done, Err(Broken::Trouble(Trouble::Image(_))));
        assert!(
            is_the_image && archive.is_empty(),
            "{} letters",
            digest.len()
        );
    }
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
