//! What the program on the Mac says to the service about one build
//! (`docs/adr/0003-ios-build-delivery.md`).

use std::collections::{BTreeMap, HashSet};
use std::io;
use std::pin::Pin;
use std::sync::{Arc, Mutex, PoisonError};
use std::task::{Context, Poll};
use std::time::Duration;

use bytes::Bytes;
use reqwest::header::{CONTENT_LENGTH, RANGE, RETRY_AFTER};
use reqwest::{RequestBuilder, Response, StatusCode};
use serde::{Deserialize, Deserializer};
use sha2::{Digest, Sha256};
use tokio::sync::mpsc;
use uuid::Uuid;

use crate::platform::{of_an_order, Platform, IPHONE_MIB};
use crate::Secrets;

/// What this program understands. Without it in the poll the service gives only
/// builds that need nothing new.
pub(crate) const PROTOCOL: u32 = 2;
/// Limit for a request that carries no file.
pub(crate) const REQUEST_TIMEOUT: Duration = Duration::from_secs(15);
/// Pause before the next try when the service names none.
const PAUSE: Duration = Duration::from_secs(15);
const LONGEST_PAUSE: Duration = Duration::from_secs(120);
const CHECKSUM: &str = "X-Iogrid-Sha256";

/// A build as the poll gives it. A coordinator from before protocol 2 sends only
/// the first five fields and `cpu`. What Android adds: `docs/contracts/builds-v1`, section 4.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(default)]
pub(crate) struct Assignment {
    pub(crate) attempt_id: Uuid,
    /// The number that the customer knows. A service that sends none takes no statement.
    pub(crate) build_id: String,
    pub(crate) repo_url: String,
    pub(crate) git_ref: String,
    pub(crate) build_command: String,
    pub(crate) tart_image: String,
    pub(crate) cpu: u32,
    pub(crate) source: Source,
    pub(crate) source_sha256: String,
    #[serde(deserialize_with = "or_default")]
    pub(crate) env: BTreeMap<String, String>,
    #[serde(deserialize_with = "or_default")]
    pub(crate) secrets: Secrets,
    #[serde(deserialize_with = "or_default")]
    pub(crate) artifact_paths: Vec<String>,
    /// What comes back when the command fails or runs into the time limit.
    #[serde(deserialize_with = "or_default")]
    pub(crate) artifact_paths_on_failure: Vec<String>,
    pub(crate) timeout_secs: u64,
    pub(crate) xcode_version: String,
    /// What the customer wants to see in the statement about this order, and in no other.
    pub(crate) nonce: String,
    /// The service has checked that the owner of this Mac submitted this build, so it
    /// may run here without a VM. An older coordinator does not say it.
    pub(crate) native_allowed: bool,
    #[serde(deserialize_with = "of_an_order")]
    pub(crate) platform: Platform,
    /// The image for Android. That for the iPhone is in `tart_image`, as ever.
    pub(crate) image: String,
    /// What the machine gets, only for Android.
    pub(crate) memory_mib: u64,
}

impl Assignment {
    /// Why this Mac gives the build back: its owner allows only builds for `platforms`, or
    /// the order lacks something without which it would be tried as another one.
    pub(crate) fn refusal(&self, platforms: &[Platform]) -> Option<String> {
        let name = self.platform.name();
        if !platforms.contains(&self.platform) {
            return Some(format!("this provider takes no builds for {name}"));
        }
        let whole = !self.image.is_empty() && self.memory_mib > 0;
        if self.platform == Platform::Android && !whole {
            return Some(format!("the order for {name} names no image or no memory"));
        }
        None
    }

    /// The image that the build needs, in the words of the service.
    pub(crate) fn image(&self) -> &str {
        match self.platform {
            Platform::Ios => &self.tart_image,
            Platform::Android => &self.image,
        }
    }

    /// The memory of its machine, in MiB.
    pub(crate) fn memory(&self) -> u64 {
        match self.platform {
            Platform::Ios => IPHONE_MIB,
            Platform::Android => self.memory_mib,
        }
    }

    /// It shows an app in the browser (ADR 0006) and builds nothing.
    pub(crate) fn is_a_demo(&self) -> bool {
        self.env.contains_key("DEMO_ID")
    }

    /// What it is, for the owner of this Mac. Whose it is he does not hear.
    pub(crate) fn kind(&self) -> &'static str {
        match self.platform {
            _ if self.is_a_demo() => "a phone",
            Platform::Ios => "an iOS build",
            Platform::Android => "an Android build",
        }
    }
}

/// How the code comes to the Mac.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub(crate) enum Source {
    #[default]
    Git,
    Upload,
}

/// Go writes an empty map or list as `null`.
fn or_default<'de, D, T>(d: D) -> Result<T, D::Error>
where
    D: Deserializer<'de>,
    T: Default + Deserialize<'de>,
{
    Ok(Option::deserialize(d)?.unwrap_or_default())
}

/// The answer to the poll.
#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub(crate) struct Assignments {
    /// Each one is read by itself: one that this program does not understand
    /// must not hold up the others.
    #[serde(deserialize_with = "or_default")]
    pub(crate) assignments: Vec<serde_json::Value>,
    /// All attempts this Mac still has. Missing from an older coordinator.
    pub(crate) active: Option<HashSet<Uuid>>,
    /// Only while there is something that the owner has switched off on the website.
    pub(crate) switch_off: Option<Off>,
}

/// See [`crate::SwitchOff`].
#[derive(Debug, Deserialize)]
pub(crate) struct Off {
    pub(crate) order: u64,
    pub(crate) platforms: Vec<String>,
}

/// What the service said, and so what the Mac does.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Answer {
    /// It has it.
    Taken,
    /// The attempt is over, nobody wants the build any more.
    Over,
    /// No, and asking again changes nothing.
    Refused(u16),
    /// Try again after this time.
    Later(Duration),
}

impl Answer {
    fn of(response: &Response) -> Self {
        let status = response.status();
        if status.is_success() {
            return Self::Taken;
        }
        match status {
            StatusCode::CONFLICT => Self::Over,
            // The first two also come while the service or the edge in front of it is
            // being updated.
            StatusCode::UNAUTHORIZED
            | StatusCode::NOT_FOUND
            | StatusCode::REQUEST_TIMEOUT
            | StatusCode::TOO_MANY_REQUESTS => Self::Later(retry_after(response)),
            s if s.is_client_error() => Self::Refused(s.as_u16()),
            _ => Self::Later(retry_after(response)),
        }
    }

    /// The pause before the same status is reported again, `None` when it is done. Only
    /// this program knows how a build goes, so no refusal but "over" is final.
    pub(crate) fn pause(self, tries: u32) -> Option<Duration> {
        match self {
            Self::Taken | Self::Over => None,
            Self::Later(pause) => Some(pause),
            Self::Refused(_) => Some(Duration::from_secs(1 << tries.min(7)).min(LONGEST_PAUSE)),
        }
    }
}

fn retry_after(response: &Response) -> Duration {
    let value = response.headers().get(RETRY_AFTER);
    let seconds = value.and_then(|v| v.to_str().ok()?.trim().parse().ok());
    seconds.map_or(PAUSE, |s| Duration::from_secs(s).min(LONGEST_PAUSE))
}

/// The calls for one attempt.
#[derive(Debug, Clone)]
pub(crate) struct Attempt {
    http: reqwest::Client,
    url: String,
}

impl Attempt {
    /// `assignments` is the address of the poll.
    pub(crate) fn new(http: reqwest::Client, assignments: &str, id: Uuid) -> Self {
        Self {
            http,
            url: format!("{assignments}/{id}"),
        }
    }

    /// Report a status; the note is shown to the customer.
    pub(crate) async fn status(&self, body: &serde_json::Value) -> Answer {
        let url = format!("{}/status", self.url);
        short(self.http.post(url).json(body)).await
    }

    pub(crate) async fn logs(&self, stream: &str, lines: &[&str]) -> Answer {
        let url = format!("{}/logs", self.url);
        let body = serde_json::json!({ "stream": stream, "lines": lines });
        short(self.http.post(url).json(&body)).await
    }

    /// The customer's archive from byte `from` on. The service may ignore the
    /// range: then the status is 200 and not 206.
    pub(crate) async fn source(&self, from: u64) -> Result<Response, Answer> {
        let mut request = self.http.get(format!("{}/source", self.url));
        if from > 0 {
            request = request.header(RANGE, format!("bytes={from}-"));
        }
        match tokio::time::timeout(REQUEST_TIMEOUT, request.send()).await {
            Ok(Ok(response)) => match Answer::of(&response) {
                Answer::Taken => Ok(response),
                other => Err(other),
            },
            _ => Err(Answer::Later(PAUSE)),
        }
    }

    /// Say what the build has returned, signed (see [`crate::statement`]).
    pub(crate) async fn statement(&self, envelope: &serde_json::Value) -> Answer {
        let url = format!("{}/statement", self.url);
        short(self.http.put(url).json(envelope)).await
    }

    /// Send one file as a stream to one of the two lists, `folder`. `Err` is a file that
    /// the service does not take, with its reason. `size` and `sha256` come from the build's
    /// place, where the customer rules: when the service has taken the file, they are what
    /// went through here.
    pub(crate) async fn result(
        &self,
        folder: &str,
        name: &str,
        size: u64,
        sha256: &str,
        content: mpsc::Receiver<io::Result<Bytes>>,
    ) -> Result<Answer, NotTaken> {
        let through = Through::default();
        let request = self
            .http
            .put(format!("{}/{folder}/{name}", self.url))
            .header(CONTENT_LENGTH, size)
            .header(CHECKSUM, sha256)
            .body(reqwest::Body::wrap(Content(content, through.clone())));
        let (answer, response) = answered(request).await;
        if answer == Answer::Taken && through.was() != (size, sha256.to_string()) {
            tracing::warn!(name, "the service took something else than what was sent");
            return Ok(Answer::Refused(400));
        }
        let Some(response) = response else {
            return Ok(answer);
        };
        let pause = retry_after(&response);
        match response.status().as_u16() {
            // Too large, more than this customer may keep, or an archive that nobody
            // should unpack.
            413 | 422 => Err(NotTaken::Wrong(reason(response).await.1)),
            404 => Err(NotTaken::Unknown(pause)),
            500.. => match reason(response).await {
                (code, why) if code == "store_full" => Err(NotTaken::Full(why)),
                (code, why) if code.split('_').any(|word| word == "store") => {
                    Err(NotTaken::Away(why, pause))
                }
                _ => Ok(answer),
            },
            _ => Ok(answer),
        }
    }
}

/// Why the service does not take a result, in its own words.
#[derive(Debug, PartialEq, Eq)]
pub(crate) enum NotTaken {
    /// It is the customer's file.
    Wrong(String),
    /// The store of the service is full. Trying again would only keep this Mac from its
    /// next build.
    Full(String),
    /// Its store does not answer, perhaps only for a moment: `store` is a word of its
    /// code. The next try is due after this time.
    Away(String, Duration),
    /// The service does not know this address: it is being updated, or it is older than
    /// this program. The next try is due after this time.
    Unknown(Duration),
}

/// The code in `{"error": "<code>", "message": "..."}`, and both as words for a person.
async fn reason(mut response: Response) -> (String, String) {
    let mut body = Vec::new();
    let read = async {
        while let Ok(Some(part)) = response.chunk().await {
            body.extend_from_slice(&part);
            if body.len() > 4096 {
                break;
            }
        }
    };
    let _ = tokio::time::timeout(REQUEST_TIMEOUT, read).await;
    let said: serde_json::Value = serde_json::from_slice(&body).unwrap_or_default();
    match (said["message"].as_str(), said["error"].as_str()) {
        (Some(message), Some(code)) => (code.into(), format!("{message} ({code})")),
        _ => (String::new(), "the service does not take it".into()),
    }
}

/// The checksum the service sends with the source.
pub(crate) fn checksum(response: &Response) -> Option<String> {
    let value = response.headers().get(CHECKSUM)?;
    value.to_str().ok().map(String::from)
}

async fn short(request: RequestBuilder) -> Answer {
    send(request.timeout(REQUEST_TIMEOUT)).await
}

async fn send(request: RequestBuilder) -> Answer {
    answered(request).await.0
}

async fn answered(request: RequestBuilder) -> (Answer, Option<Response>) {
    match request.send().await {
        Ok(response) => {
            let answer = Answer::of(&response);
            if answer != Answer::Taken {
                let (url, status) = (response.url(), response.status());
                tracing::warn!(%url, %status, "the service did not take it");
            }
            (answer, Some(response))
        }
        Err(e) => {
            tracing::warn!(error = %e, "the service does not answer");
            (Answer::Later(PAUSE), None)
        }
    }
}

/// The checksum and the size of what has gone through a [`Content`].
#[derive(Clone, Default)]
pub(crate) struct Through(Arc<Mutex<(Sha256, u64)>>);

impl Through {
    fn add(&self, chunk: &[u8]) {
        let mut all = self.0.lock().unwrap_or_else(PoisonError::into_inner);
        all.0.update(chunk);
        all.1 += chunk.len() as u64;
    }

    fn was(&self) -> (u64, String) {
        let all = self.0.lock().unwrap_or_else(PoisonError::into_inner);
        let sum = all.0.clone().finalize();
        (all.1, sum.iter().map(|b| format!("{b:02x}")).collect())
    }
}

/// A file on its way out of the build's place. Nothing of it is kept.
pub(crate) struct Content(
    pub(crate) mpsc::Receiver<io::Result<Bytes>>,
    pub(crate) Through,
);

impl http_body::Body for Content {
    type Data = Bytes;
    type Error = io::Error;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<http_body::Frame<Bytes>, io::Error>>> {
        let chunk = self.0.poll_recv(cx);
        if let Poll::Ready(Some(Ok(chunk))) = &chunk {
            self.1.add(chunk);
        }
        chunk.map(|c| c.map(|c| c.map(http_body::Frame::data)))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_assignment_from_an_older_coordinator_is_read() {
        let old = serde_json::json!({
            "attempt_id": "eebdb9de-044d-483a-af85-a09e09ae8467",
            "workload_id": "wl-1",
            "repo_url": "https://github.com/iogrid/iogrid.git",
            "git_ref": "main",
            "build_command": "xcodebuild build",
            "upload_url": "",
            "cpu": 4
        });
        let a: Assignment = serde_json::from_value(old).unwrap();
        assert_eq!((a.source, a.cpu), (Source::Git, 4));
        assert!(a.secrets.is_empty() && a.artifact_paths.is_empty() && !a.native_allowed);
        let r: Assignments = serde_json::from_str(r#"{"count":0,"assignments":null}"#).unwrap();
        assert!(r.assignments.is_empty() && r.active.is_none());
    }

    #[test]
    fn a_secret_does_not_show_in_a_debug_line() {
        let new = serde_json::json!({
            "attempt_id": "eebdb9de-044d-483a-af85-a09e09ae8467",
            "protocol": 2,
            "source": "upload",
            "env": null,
            "secrets": {"API_TOKEN": "s3cret-value"},
            "artifact_paths": null,
        });
        let a: Assignment = serde_json::from_value(new).unwrap();
        assert_eq!(a.source, Source::Upload);
        assert_eq!(a.secrets["API_TOKEN"], "s3cret-value");
        let shown = format!("{a:?}");
        assert!(shown.contains("API_TOKEN") && !shown.contains("s3cret-value"));
    }
}
