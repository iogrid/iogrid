//! Fetches an image from its registry and hands it to containerd.
//!
//! A customer has written the name of that registry. So a stranger says where a part lies, who gives out the
//! token and what the parts are, and none of that may lead to this computer or into its home. There is one way
//! out, [`Internet`]: https on port 443 to public addresses, looked at after a name was looked up and again at
//! each redirect. `ctr` follows a redirect wherever it leads, so it gets an archive and no address.

use std::collections::{BTreeMap, HashSet};
use std::sync::Arc;
use std::time::Duration;

use bytes::Buf;
use iogrid_routing::egress::{not_public, public_addresses};
use reqwest::dns::{Addrs, Name, Resolve, Resolving};
use reqwest::{header, redirect, Client, ClientBuilder, Response, StatusCode, Url};
use serde::Deserialize;
use serde_json::json;
use sha2::{Digest, Sha256};
use tokio::io::{AsyncWrite, AsyncWriteExt};

use super::here;
use super::image::{digest, is_digest, Blob, Manifest, Next};
use crate::order::Processor;
use crate::place::Trouble;

/// As registries limit it, and as the service does.
const LONGEST_MANIFEST: usize = 4 << 20;
const LONGEST_TOKEN: usize = 64 << 10;
/// A registry sends us to the one that has its files, and that one perhaps once more.
const REDIRECTS: usize = 5;
/// So often in a row a part may break off without a byte.
const TRIES: u32 = 5;
const MANIFESTS: &str = "application/vnd.oci.image.index.v1+json, \
                         application/vnd.docker.distribution.manifest.list.v2+json, \
                         application/vnd.oci.image.manifest.v1+json, \
                         application/vnd.docker.distribution.manifest.v2+json";
const NOT_FOR_EVERYBODY: &str = "it is not in a registry that everybody can read";

/// The only way from here to a registry. See the top of this file.
#[derive(Debug, Clone)]
pub(super) struct Internet(Client);

impl Internet {
    pub(super) fn new() -> Result<Self, String> {
        Self::with(Client::builder())
    }

    /// A test gives one that knows a name and a certificate more. What is not allowed stays so.
    pub(super) fn with(client: ClientBuilder) -> Result<Self, String> {
        let redirects = redirect::Policy::custom(|next| {
            if next.previous().len() > REDIRECTS {
                return next.error("too many redirects");
            }
            match refused(next.url()) {
                Some(why) => next.error(why),
                None => next.follow(),
            }
        });
        client
            .user_agent(concat!("iogridd/", env!("CARGO_PKG_VERSION")))
            .https_only(true)
            // It would look the name up itself, and nobody would see the address.
            .no_proxy()
            .dns_resolver(Arc::new(PublicOnly))
            .redirect(redirects)
            .connect_timeout(Duration::from_secs(10))
            .read_timeout(Duration::from_secs(60))
            .build()
            .map(Self)
            .map_err(|e| words(&e))
    }

    async fn get(&self, to: Url, more: header::HeaderMap) -> Result<Response, Trouble> {
        if let Some(why) = refused(&to) {
            return Err(Trouble::Image(format!("its registry is refused: {why}")));
        }
        let answer = self.0.get(to).headers(more).send().await;
        answer.map_err(|e| {
            if e.is_redirect() {
                // Every computer is sent there.
                Trouble::Image(format!("its registry leads away: {}", words(&e)))
            } else {
                here(words(&e))
            }
        })
    }
}

/// Connections go to what this returns and to nothing else.
struct PublicOnly;

impl Resolve for PublicOnly {
    fn resolve(&self, name: Name) -> Resolving {
        Box::pin(async move {
            let addresses = public_addresses(&format!("{}:443", name.as_str())).await?;
            Ok(Box::new(addresses.into_iter()) as Addrs)
        })
    }
}

/// Why nobody asks there. A name is looked at once more when its addresses are known ([`PublicOnly`]); an
/// address in the place of a name is never looked up, so it is looked at here.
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

/// Why an image is not written to its end.
pub(super) enum Broken {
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
pub(super) struct Registry {
    internet: Internet,
    base: String,
    token: Option<String>,
}

impl Registry {
    pub(super) fn of(internet: &Internet, image: &str) -> Result<Self, Trouble> {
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
        })
    }

    /// Writes the image for this processor as an archive (OCI image layout) that has the name in it. Parts
    /// that are `there` already are left out.
    pub(super) async fn copy(
        mut self,
        image: &str,
        processor: Processor,
        there: &HashSet<String>,
        to: &mut (impl AsyncWrite + Unpin),
    ) -> Result<(), Broken> {
        let top = digest(image)?.to_string();
        let text = self.manifest(&top).await?;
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
        let blobs = loop {
            let blobs = manifest.blobs();
            match manifest.next(processor)? {
                Next::Config(_) => break blobs,
                Next::Manifest(_) if texts.len() == 4 => {
                    return Err(Trouble::Image("its manifest leads nowhere".into()).into());
                }
                Next::Manifest(next) => {
                    let text = self.manifest(&next).await?;
                    manifest = Manifest::read(&text)?;
                    texts.push((next, text));
                }
            }
        };
        // Before the first byte: a digest is the name of a file in the archive, and a stranger wrote it.
        for blob in &blobs {
            check(&blob.digest)?;
        }

        file(to, "oci-layout", br#"{"imageLayoutVersion":"1.0.0"}"#).await?;
        file(to, "index.json", index.to_string().as_bytes()).await?;
        for (digest, text) in &texts {
            file(to, &place_of(digest), text).await?;
        }
        let mut written = HashSet::new();
        for blob in blobs {
            if there.contains(&blob.digest) || !written.insert(blob.digest.clone()) {
                continue;
            }
            head(to, &place_of(&blob.digest), blob.size).await?;
            self.blob(&blob, to).await?;
            fill(to, blob.size).await?;
        }
        write(to, &[0; 1024]).await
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
        let text = whole(answer, LONGEST_TOKEN).await?;
        let token: Token = serde_json::from_slice(&text)
            .map_err(|_| here("its registry gives out something that is no token"))?;
        Ok(if token.token.is_empty() {
            token.access_token
        } else {
            token.token
        })
    }

    async fn manifest(&mut self, digest: &str) -> Result<Vec<u8>, Trouble> {
        check(digest)?;
        let answer = self.ask(&format!("manifests/{digest}"), 0).await?;
        let text = whole(answer, LONGEST_MANIFEST).await?;
        if of(Sha256::new_with_prefix(&text)) != digest {
            return Err(Trouble::Image(WRONG.into()));
        }
        Ok(text)
    }

    /// The bytes of one part. A line at home breaks, so it goes on where it was.
    async fn blob(
        &mut self,
        blob: &Blob,
        to: &mut (impl AsyncWrite + Unpin),
    ) -> Result<(), Broken> {
        check(&blob.digest)?;
        let (mut at, mut sum, mut tries) = (0, Sha256::new(), 0);
        while at < blob.size {
            let before = at;
            let why = match self.ask(&format!("blobs/{}", blob.digest), at).await {
                Err(why @ Trouble::Here(_)) => why,
                Err(why) => return Err(why.into()),
                Ok(mut answer) => {
                    // Not every registry can begin in the middle.
                    let mut skip = match answer.status() {
                        StatusCode::PARTIAL_CONTENT => 0,
                        _ => at,
                    };
                    loop {
                        match answer.chunk().await {
                            Ok(Some(mut piece)) => {
                                let known =
                                    piece.len().min(usize::try_from(skip).unwrap_or(usize::MAX));
                                piece.advance(known);
                                skip -= known as u64;
                                if piece.len() as u64 > blob.size - at {
                                    return Err(Trouble::Image(WRONG.into()).into());
                                }
                                write(to, &piece).await?;
                                sum.update(&piece);
                                at += piece.len() as u64;
                            }
                            Ok(None) => break here("its registry has stopped in the middle"),
                            Err(e) => break here(words(&e)),
                        }
                    }
                }
            };
            if at == before {
                tries += 1;
                if tries == TRIES {
                    return Err(why.into());
                }
            } else {
                tries = 0;
            }
            if at < blob.size {
                tracing::debug!(%why, at, "a part of an image is asked for again");
                tokio::time::sleep(Duration::from_secs(1 << tries)).await;
            }
        }
        if of(sum) != blob.digest {
            return Err(Trouble::Image(WRONG.into()).into());
        }
        Ok(())
    }
}

const WRONG: &str = "its registry sends something else than its digest says";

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
pub(super) mod tests;
