//! Fetches an image from its registry, for the place that starts it.
//!
//! A customer has written the name of that registry. So a stranger says where a part lies, who gives out the
//! token and what the parts are, and none of that may lead to this computer or into its home. There is one way
//! out, [`Internet`]: https on port 443 to addresses that the guard of this home lets a customer reach, looked
//! at after a name was looked up and again at each redirect. `ctr` follows a redirect wherever it leads, so it
//! gets an archive and no address.

use std::collections::{BTreeMap, HashSet};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use bytes::Buf;
use iogrid_routing::egress::{not_public, EgressGuard};
use reqwest::dns::{Addrs, Name, Resolve, Resolving};
use reqwest::{header, redirect, Client, ClientBuilder, Response, StatusCode, Url};
use serde::Deserialize;
use serde_json::json;
use sha2::{Digest, Sha256};
use tokio::io::{AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::time::{timeout, Instant};

use super::here;
use super::image::{digest, is_digest, Blob, Config, Manifest, Next};
use crate::order::Processor;
use crate::place::Trouble;

/// As registries limit it, and as the service does.
const LONGEST_MANIFEST: usize = 4 << 20;
const LONGEST_TOKEN: usize = 64 << 10;
/// A registry sends us to the one that has its files, and that one perhaps once more.
const REDIRECTS: usize = 5;
/// So often in a row a part may break off before it has brought [`LEAST`].
const TRIES: u32 = 5;
/// Less than that in a minute is no line, and a registry that gives byte for byte would go on for ever.
const LEAST: u64 = 1 << 20;
const MANIFESTS: &str = "application/vnd.oci.image.index.v1+json, \
                         application/vnd.docker.distribution.manifest.list.v2+json, \
                         application/vnd.oci.image.manifest.v1+json, \
                         application/vnd.docker.distribution.manifest.v2+json";
const NOT_FOR_EVERYBODY: &str = "it is not in a registry that everybody can read";

/// The only way from here to a registry. See the top of this file.
#[derive(Clone)]
pub(crate) struct Internet {
    client: Client,
    /// Knows what belongs to this home, also seen from outside, and what only its VPN reaches.
    home: Arc<EgressGuard>,
}

impl Internet {
    pub(crate) fn new(home: Arc<EgressGuard>) -> Result<Self, String> {
        Self::with(Client::builder(), home)
    }

    /// A test gives one that knows a name and a certificate more. What is not allowed stays so.
    pub(crate) fn with(client: ClientBuilder, home: Arc<EgressGuard>) -> Result<Self, String> {
        let client = client
            .user_agent(concat!("iogridd/", env!("CARGO_PKG_VERSION")))
            .https_only(true)
            // It would look the name up itself, and nobody would see the address.
            .no_proxy()
            .dns_resolver(Arc::new(PublicOnly(Arc::clone(&home))))
            .redirect(redirect::Policy::none())
            .connect_timeout(Duration::from_secs(10))
            .read_timeout(Duration::from_secs(60))
            .build()
            .map_err(|e| words(&e))?;
        Ok(Self { client, home })
    }

    /// Goes where it is sent on to, itself: what a registry gives out for its own use (`Authorization`) goes to
    /// no other host, and does not come back at the next step on that one.
    async fn get(&self, mut to: Url, mut more: header::HeaderMap) -> Result<Response, Trouble> {
        let mut how = "is refused";
        for _ in 0..=REDIRECTS {
            if let Some(why) = refused(&to) {
                // Every computer is sent there.
                return Err(Trouble::Image(format!("its registry {how}: {why}")));
            }
            if let Some(url::Host::Ipv4(ip)) = to.host() {
                // Nobody looks an address up, so nobody has looked at it either.
                let allowed = self.home.public_addresses(&format!("{ip}:443")).await;
                allowed.map_err(here)?;
            }
            let answer = self.client.get(to.clone()).headers(more.clone()).send();
            let answer = answer.await.map_err(|e| here(words(&e)))?;
            let Some(next) = leads_to(&answer, &to) else {
                return Ok(answer);
            };
            if next.host() != to.host() {
                more.remove(header::AUTHORIZATION);
            }
            (to, how) = (next, "leads away");
        }
        Err(Trouble::Image(
            "its registry leads away, again and again".into(),
        ))
    }
}

fn leads_to(answer: &Response, from: &Url) -> Option<Url> {
    let sent_on = matches!(answer.status().as_u16(), 301 | 302 | 303 | 307 | 308);
    let to = answer.headers().get(header::LOCATION).filter(|_| sent_on)?;
    from.join(to.to_str().ok()?).ok()
}

/// Connections go to what this returns and to nothing else.
struct PublicOnly(Arc<EgressGuard>);

impl Resolve for PublicOnly {
    fn resolve(&self, name: Name) -> Resolving {
        let home = Arc::clone(&self.0);
        Box::pin(async move {
            let target = format!("{}:443", name.as_str());
            let addresses = home.public_addresses(&target).await?;
            Ok(Box::new(addresses.into_iter()) as Addrs)
        })
    }
}

/// Why nobody asks there, whichever home it is. The guard of this one is asked in addition, about a name when
/// its addresses are known ([`PublicOnly`]).
fn refused(to: &Url) -> Option<&'static str> {
    if to.scheme() != "https" || to.port_or_known_default() != Some(443) {
        return Some("only https on port 443 is allowed");
    }
    match to.host() {
        Some(url::Host::Domain(_)) => None,
        Some(url::Host::Ipv4(ip)) => not_public(ip.into()),
        Some(url::Host::Ipv6(ip)) => not_public(ip.into()),
        None => Some("it names nobody"),
    }
}

/// An error with its reasons, and without the address: that can have a key in it.
fn words(e: &(dyn std::error::Error + 'static)) -> String {
    let mut all = Vec::new();
    let mut next = Some(e);
    while let Some(e) = next {
        if !e.is::<reqwest::Error>() {
            all.push(e.to_string());
        }
        next = e.source();
    }
    if all.is_empty() {
        return "the registry has not answered".into();
    }
    all.join(": ")
}

/// Why an archive is not written to its end.
pub(crate) enum Broken {
    /// Whoever reads the archive has stopped, and says why.
    Reader,
    Trouble(Trouble),
}

impl From<Trouble> for Broken {
    fn from(why: Trouble) -> Self {
        Self::Trouble(why)
    }
}

/// One image in its registry, with the token that this one gives to everybody.
pub(crate) struct Registry {
    internet: Internet,
    base: String,
    token: Option<String>,
    /// In that time [`LEAST`] comes. A test has a shorter one.
    minute: Duration,
}

impl Registry {
    pub(crate) fn of(internet: &Internet, image: &str) -> Result<Self, Trouble> {
        let bad = || Trouble::Image("its name has no registry".into());
        let (name, _) = image.split_once('@').ok_or_else(bad)?;
        let (host, repository) = name.split_once('/').ok_or_else(bad)?;
        let host = match host {
            "docker.io" => "registry-1.docker.io",
            host => host,
        };
        // With a digest a tag says nothing.
        let repository = repository.split_once(':').map_or(repository, |(r, _)| r);
        Ok(Self {
            internet: internet.clone(),
            base: format!("https://{host}/v2/{repository}"),
            token: None,
            minute: Duration::from_secs(60),
        })
    }

    /// What the image for this processor consists of.
    pub(crate) async fn look(
        &mut self,
        image: &str,
        processor: Processor,
    ) -> Result<Image, Trouble> {
        let top = digest(image)?.to_string();
        let text = self.text("manifests", &top).await?;
        let mut manifest = Manifest::read(&text)?;
        let kind = if manifest.is_an_index() {
            "application/vnd.oci.image.index.v1+json"
        } else {
            "application/vnd.oci.image.manifest.v1+json"
        };
        let index = json!({"schemaVersion": 2, "manifests": [{
            "mediaType": kind, "digest": top, "size": text.len(),
            "annotations": {"io.containerd.image.name": image},
        }]});
        let mut texts = vec![(top, text)];
        // As when it is read: see `Gvisor::config`.
        let mut parts = loop {
            let parts = manifest.blobs();
            match manifest.next(processor)? {
                // The tool of containerd and we read it as a whole, so it is no longer than a manifest, whatever that
                // one says of it.
                Next::Config(config) => {
                    let text = self.text("blobs", &config).await?;
                    texts.push((config, text));
                    break parts;
                }
                Next::Manifest(_) if texts.len() == 4 => {
                    return Err(Trouble::Image("its manifest leads nowhere".into()));
                }
                Next::Manifest(next) => {
                    let text = self.text("manifests", &next).await?;
                    manifest = Manifest::read(&text)?;
                    texts.push((next, text));
                }
            }
        };
        // Before the first byte: a digest becomes the name of a file, and a stranger wrote it.
        for part in &parts {
            check(&part.digest)?;
        }
        let layers = parts
            .iter()
            .skip(1)
            .map(|part| part.digest.clone())
            .collect();
        let mut known: HashSet<_> = texts.iter().map(|(digest, _)| digest.clone()).collect();
        parts.retain(|part| known.insert(part.digest.clone()));
        Ok(Image {
            index: index.to_string(),
            texts,
            layers,
            parts,
        })
    }

    /// Asks for one part, from this byte on.
    async fn ask(&mut self, part: &str, from: u64) -> Result<Response, Trouble> {
        let bad = |_| Trouble::Image("its name is none".into());
        let to = Url::parse(&format!("{}/{part}", self.base)).map_err(bad)?;
        // A token holds for minutes, and a large part takes longer: then it needs another one.
        for _ in 0..2 {
            let mut more = header::HeaderMap::new();
            let kinds = if part.starts_with("manifests/") {
                MANIFESTS
            } else {
                "*/*"
            };
            more.insert(header::ACCEPT, header::HeaderValue::from_static(kinds));
            if from > 0 {
                let range = format!("bytes={from}-").parse().map_err(here)?;
                more.insert(header::RANGE, range);
            }
            if let Some(token) = &self.token {
                let token = format!("Bearer {token}").parse().map_err(here)?;
                more.insert(header::AUTHORIZATION, token);
            }
            let answer = self.internet.get(to.clone(), more).await?;
            if answer.status() != StatusCode::UNAUTHORIZED {
                return good(answer);
            }
            self.token = Some(self.login(&answer).await?);
        }
        Err(Trouble::Image(NOT_FOR_EVERYBODY.into()))
    }

    /// The token that a registry gives to whoever asks.
    async fn login(&self, answer: &Response) -> Result<String, Trouble> {
        #[derive(Deserialize)]
        struct Token {
            #[serde(default)]
            token: String,
            #[serde(default)]
            access_token: String,
        }
        let said = answer.headers().get(header::WWW_AUTHENTICATE);
        let said = said.and_then(|s| s.to_str().ok()).and_then(challenge);
        let to = said.as_ref().and_then(|said| {
            let mut to = Url::parse(said.get("realm")?).ok()?;
            for name in ["service", "scope"] {
                if let Some(value) = said.get(name) {
                    to.query_pairs_mut().append_pair(name, value);
                }
            }
            Some(to)
        });
        let to = to.ok_or_else(|| Trouble::Image(NOT_FOR_EVERYBODY.into()))?;
        let answer = good(self.internet.get(to, header::HeaderMap::new()).await?)?;
        let text = self.whole(answer, LONGEST_TOKEN).await?;
        let token: Token = serde_json::from_slice(&text)
            .map_err(|_| here("its registry gives out something that is no token"))?;
        Ok(if token.token.is_empty() {
            token.access_token
        } else {
            token.token
        })
    }

    /// A manifest, or what an image says about its program.
    async fn text(&mut self, kind: &str, digest: &str) -> Result<Vec<u8>, Trouble> {
        check(digest)?;
        let answer = self.ask(&format!("{kind}/{digest}"), 0).await?;
        let text = self.whole(answer, LONGEST_MANIFEST).await?;
        if of(Sha256::new_with_prefix(&text)) != digest {
            return Err(Trouble::Image(WRONG.into()));
        }
        Ok(text)
    }

    async fn whole(&self, answer: Response, most: usize) -> Result<Vec<u8>, Trouble> {
        let whole = timeout(self.minute, whole(answer, most)).await;
        whole.map_err(|_| here(SLOW))?
    }

    /// Writes the bytes of one part and says each time how many have come. A line at home breaks, so it goes on
    /// where it was.
    pub(crate) async fn part(
        &mut self,
        part: &Blob,
        to: &mut (impl AsyncWrite + Unpin),
        comes: impl Fn(usize),
    ) -> Result<(), Trouble> {
        let (mut at, mut sum, mut tries) = (0, Sha256::new(), 0);
        while at < part.size {
            let before = at;
            let why = match self.ask(&format!("blobs/{}", part.digest), at).await {
                Err(why @ Trouble::Here(_)) => why,
                Err(why) => return Err(why),
                Ok(mut answer) => {
                    // Not every registry can begin in the middle.
                    let mut skip = match answer.status() {
                        StatusCode::PARTIAL_CONTENT => 0,
                        _ => at,
                    };
                    let (mut since, mut came) = (Instant::now(), 0);
                    loop {
                        match timeout(self.minute, answer.chunk()).await {
                            Ok(Ok(Some(mut piece))) => {
                                came += piece.len() as u64;
                                let known =
                                    piece.len().min(usize::try_from(skip).unwrap_or(usize::MAX));
                                piece.advance(known);
                                skip -= known as u64;
                                if piece.len() as u64 > part.size - at {
                                    return Err(Trouble::Image(WRONG.into()));
                                }
                                to.write_all(&piece).await.map_err(here)?;
                                sum.update(&piece);
                                at += piece.len() as u64;
                                comes(piece.len());
                                if came >= LEAST {
                                    (since, came) = (Instant::now(), 0);
                                } else if since.elapsed() > self.minute && at < part.size {
                                    break here(SLOW);
                                }
                            }
                            Ok(Ok(None)) => break here("its registry has stopped in the middle"),
                            Ok(Err(e)) => break here(words(&e)),
                            Err(_) => break here(SLOW),
                        }
                    }
                }
            };
            if at - before < LEAST {
                tries += 1;
            } else {
                tries = 0;
            }
            if at < part.size {
                if tries == TRIES {
                    return Err(why);
                }
                tracing::debug!(%why, at, "a part of an image is asked for again");
                tokio::time::sleep(self.minute / 60 * (1 << tries)).await;
            }
        }
        if of(sum) != part.digest {
            return Err(Trouble::Image(WRONG.into()));
        }
        Ok(())
    }
}

/// An image, as its registry has it.
pub(crate) struct Image {
    /// What the archive begins with. The name is in it.
    index: String,
    texts: Vec<(String, Vec<u8>)>,
    /// The digests of its layers, the lowest one first. The same one can be there twice.
    #[cfg_attr(not(test), expect(dead_code))]
    pub(crate) layers: Vec<String>,
    /// Each one once, without the texts.
    pub(crate) parts: Vec<Blob>,
}

impl Image {
    /// Writes it as an archive (OCI image layout). A part that is in none of the files is at containerd already.
    /// The files are used up by that: containerd writes the same bytes once more, and twice there is no room.
    pub(crate) async fn write(
        &self,
        folder: &Path,
        to: &mut (impl AsyncWrite + Unpin),
    ) -> Result<(), Broken> {
        self.write_texts(to).await?;
        for part in &self.parts {
            let from = file_of(folder, part);
            if !from.exists() {
                continue;
            }
            head(to, &place_of(&part.digest), part.size).await?;
            pour(&from, part.size, to).await?;
            fill(to, part.size).await?;
        }
        write(to, &[0; 1024]).await
    }

    /// Fetches it straight into such an archive. So nothing is written twice, and there is nothing to unpack.
    #[cfg_attr(not(test), expect(dead_code))]
    pub(crate) async fn fetch(
        &self,
        registry: &mut Registry,
        to: &mut (impl AsyncWrite + Unpin),
        comes: impl Fn(usize),
    ) -> Result<(), Broken> {
        self.write_texts(to).await?;
        for part in &self.parts {
            head(to, &place_of(&part.digest), part.size).await?;
            registry.part(part, to, &comes).await?;
            fill(to, part.size).await?;
        }
        write(to, &[0; 1024]).await
    }

    async fn write_texts(&self, to: &mut (impl AsyncWrite + Unpin)) -> Result<(), Broken> {
        file(to, "oci-layout", br#"{"imageLayoutVersion":"1.0.0"}"#).await?;
        file(to, "index.json", self.index.as_bytes()).await?;
        for (digest, text) in &self.texts {
            file(to, &place_of(digest), text).await?;
        }
        Ok(())
    }

    /// The text about its program.
    #[cfg_attr(not(test), expect(dead_code))]
    pub(crate) fn config(&self) -> Result<Config, Trouble> {
        Config::read(self.texts.last().map_or(&[], |(_, text)| text))
    }
}

/// Where a part lies until containerd has it.
pub(crate) fn file_of(folder: &Path, part: &Blob) -> PathBuf {
    folder.join(part.digest.replace(':', "-"))
}

/// Writes a file and gives its space back on the way.
async fn pour(from: &Path, size: u64, to: &mut (impl AsyncWrite + Unpin)) -> Result<(), Broken> {
    let mut file = tokio::fs::File::options();
    let file = file.read(true).write(true).open(from).await;
    let mut file = file.map_err(here)?;
    let (mut at, mut gone, mut piece) = (0, 0, vec![0; 1 << 20]);
    while at < size {
        let n = file.read(&mut piece).await.map_err(here)?;
        if n == 0 {
            return Err(here("a part of an image is not whole any more").into());
        }
        write(to, &piece[..n]).await?;
        at += n as u64;
        if at - gone >= 32 << 20 {
            // A disk that cannot do that has the space again when the part is over.
            #[cfg(target_os = "linux")]
            {
                use rustix::fs::{fallocate, FallocateFlags};
                let hole = FallocateFlags::PUNCH_HOLE | FallocateFlags::KEEP_SIZE;
                let _ = fallocate(&file, hole, gone, at - gone);
            }
            gone = at;
        }
    }
    tokio::fs::remove_file(from).await.map_err(here)?;
    Ok(())
}

const WRONG: &str = "its registry sends something else than its digest says";
const SLOW: &str = "its registry sends less than a MiB in a minute";

fn check(digest: &str) -> Result<(), Trouble> {
    if is_digest(digest) {
        return Ok(());
    }
    Err(Trouble::Image("a part of it has no digest".into()))
}

fn of(sum: Sha256) -> String {
    format!("sha256:{:x}", sum.finalize())
}

/// Whether the registry has it. Another computer hears the same only if it says that there is no such thing or
/// that not everybody may have it: a 403 or a 429 can be about the address of this home, and the rest passes.
fn good(answer: Response) -> Result<Response, Trouble> {
    match answer.status() {
        s if s.is_success() => Ok(answer),
        StatusCode::NOT_FOUND | StatusCode::GONE => {
            Err(Trouble::Image("its registry does not have it".into()))
        }
        StatusCode::UNAUTHORIZED => Err(Trouble::Image(NOT_FOR_EVERYBODY.into())),
        s => Err(here(format!("the registry of the image answers {s}"))),
    }
}

async fn whole(mut answer: Response, most: usize) -> Result<Vec<u8>, Trouble> {
    let mut all = Vec::new();
    while let Some(piece) = answer.chunk().await.map_err(|e| here(words(&e)))? {
        if all.len() + piece.len() > most {
            return Err(Trouble::Image("its registry says too much".into()));
        }
        all.extend_from_slice(&piece);
    }
    Ok(all)
}

/// Takes `Bearer realm="...",service="..."` apart. `None`: another way to sign in, which nobody has here.
fn challenge(said: &str) -> Option<BTreeMap<&str, &str>> {
    let (kind, mut rest) = said.split_once(' ')?;
    if !kind.eq_ignore_ascii_case("bearer") {
        return None;
    }
    let mut parts = BTreeMap::new();
    while let Some((name, more)) = rest.split_once("=\"") {
        let (value, more) = more.split_once('"')?;
        parts.insert(name.trim_matches([',', ' ']), value);
        rest = more;
    }
    Some(parts)
}

fn place_of(digest: &str) -> String {
    format!("blobs/{}", digest.replacen(':', "/", 1))
}

async fn write(to: &mut (impl AsyncWrite + Unpin), bytes: &[u8]) -> Result<(), Broken> {
    to.write_all(bytes).await.map_err(|_| Broken::Reader)
}

async fn file(to: &mut (impl AsyncWrite + Unpin), name: &str, text: &[u8]) -> Result<(), Broken> {
    head(to, name, text.len() as u64).await?;
    write(to, text).await?;
    fill(to, text.len() as u64).await
}

/// What stands before a file in a tar archive.
async fn head(to: &mut (impl AsyncWrite + Unpin), name: &str, size: u64) -> Result<(), Broken> {
    let mut head = [0u8; 512];
    let mut put = |at: usize, bytes: &[u8]| head[at..at + bytes.len()].copy_from_slice(bytes);
    put(0, name.as_bytes()); // the longest one of ours has 77 bytes, and there is room for 100
    put(100, b"0000644\0");
    put(108, b"0000000\0");
    put(116, b"0000000\0");
    if size < 1 << 33 {
        put(124, format!("{size:011o}\0").as_bytes());
    } else {
        // What does not fit in eleven octal digits stands there in binary.
        put(124, &[0x80]);
        put(128, &size.to_be_bytes());
    }
    put(136, b"00000000000\0");
    put(148, b"        "); // so it counts in its own sum
    put(156, b"0");
    put(257, b"ustar\x0000");
    let sum: u32 = head.iter().map(|b| u32::from(*b)).sum();
    head[148..156].copy_from_slice(format!("{sum:06o}\0 ").as_bytes());
    write(to, &head).await
}

/// A file ends where a block does.
async fn fill(to: &mut (impl AsyncWrite + Unpin), size: u64) -> Result<(), Broken> {
    let rest = (size.next_multiple_of(512) - size) as usize;
    write(to, &[0; 512][..rest]).await
}

#[cfg(test)]
pub(crate) mod tests;
