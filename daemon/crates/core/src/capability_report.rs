//! Startup capability report to providers-svc (#746).
//!
//! ## Why this exists
//!
//! The daemon's only providers-svc write is the one-shot **pairing**
//! handshake (`POST /api/v1/providers/pair`), which carries the CSR +
//! display name but *no capabilities* — the providers row is created with
//! `supported_types={}`, `ios_build_enabled=false`, `platform=NULL`. The
//! capabilities were never populated afterwards: the dispatch-stream
//! `DaemonHello` advertises them to **workloads-svc** (so dispatch works),
//! and `StreamHeartbeats` only bumps `last_seen_at`. So a Mac that gains
//! iOS-build capability after first pairing (e.g. Xcode installed later)
//! stays `ios_build_enabled=false` in the admin / provider dashboard
//! forever — exactly the #746 stale-record bug.
//!
//! ## What it does
//!
//! On every supervisor startup (after pairing, when the daemon has a real
//! provider id), POST the *current* capability snapshot to a providers-svc
//! REST shim that upserts it onto the `providers` row. This keeps the
//! dashboard record live and version-bearing without adding a capability
//! field to the heartbeat hot path. Best-effort: a failure logs a warning
//! and is retried on the next daemon restart — the authoritative dispatch
//! path (DaemonHello → workloads-svc) is unaffected either way.

use std::time::Duration;

use serde::Serialize;

use crate::host::HostFacts;

/// How long a single capability POST may take before we give up and let
/// the next startup retry. Generous (the edge may be cold) but bounded so
/// a hung coordinator never stalls daemon boot.
const POST_TIMEOUT: Duration = Duration::from_secs(10);

/// Inputs for [`report_capabilities`]. Cloned from `DaemonConfig` +
/// the live capability probes at call time.
#[derive(Debug, Clone)]
pub struct CapabilityReport {
    /// `coordinator_url` base (e.g. `https://api.iogrid.org:443`).
    /// The providers-svc capability shim is reached through the same edge
    /// that serves `/api/v1/providers/pair`.
    pub coordinator_base_url: String,
    /// Provider id assigned at pairing. Empty → caller must skip the POST.
    pub provider_id: String,
    /// Workload type slugs the daemon can run right now (e.g.
    /// `["BANDWIDTH", "IOS_BUILD"]`). Mirrors `DaemonHello.eligible_types`.
    pub supported_types: Vec<String>,
    /// Host macOS major version (0 if not macOS / undetectable).
    pub host_macos_version: u32,
    /// What this machine is. Pairing does not say it, so without this the website
    /// shows a machine without a system, a processor and a version.
    pub host: HostFacts,
    /// `None`: the owner has not said yes to customers' programs, or his system has no place for them.
    pub programs: Option<Programs>,
}

/// What a computer says that runs customers' programs.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Programs {
    /// The owner's separate yes: they may use his line.
    pub internet: bool,
    /// Its graphics cards.
    pub cards: Vec<Card>,
}

/// A graphics card (`Card` in `proto/iogrid/providers/v1/registration.proto`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct Card {
    /// As its maker calls it.
    pub name: String,
    /// All of its memory, in MiB.
    pub memory_mib: u64,
    /// The version of its driver; empty if there is none.
    pub driver: String,
    /// One sentence for the owner why no program gets it; empty if one can.
    pub cannot: String,
}

/// Wire body for `POST /api/v1/providers/{id}/capabilities`. Flat JSON so
/// the daemon doesn't depend on the providers-svc proto. The providers-svc
/// shim (`CapabilityReportREST`) translates it into the canonical
/// `UpdateCapabilityInventory` Connect RPC in-process.
#[derive(Debug, Serialize)]
struct CapabilityReportBody {
    /// Workload type slugs (lower-cased server-side as needed).
    supported_types: Vec<String>,
    /// Derived from `supported_types` so the daemon stays the single
    /// source of truth; sent explicitly to keep the server shim trivial.
    gpu_enabled: bool,
    ios_build_enabled: bool,
    /// Only where it is so: an older service does not know the word.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    android_build_enabled: bool,
    /// The same for these three.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    program_enabled: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    internet_enabled: bool,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    cards: Vec<Card>,
    /// Host macOS major version (0 = unknown / not macOS).
    host_macos_version: u32,
    #[serde(flatten, skip_serializing_if = "Option::is_none")]
    host: Option<HostFacts>,
}

/// The slug for builds that came later than the others.
const ANDROID: &str = "ANDROID_BUILD";

impl CapabilityReportBody {
    /// Derives the per-capability booleans from the slug list so there's one
    /// source of truth (the daemon's eligible-types gate) — matches how
    /// workloads-svc's snapshotFromHello infers them on the dispatch path.
    fn new(report: &CapabilityReport) -> Self {
        let offers = |slug: &str| {
            let types = &report.supported_types;
            types.iter().any(|t| t.eq_ignore_ascii_case(slug))
        };
        let programs = report.programs.clone();
        Self {
            supported_types: report.supported_types.clone(),
            program_enabled: programs.is_some(),
            internet_enabled: programs.as_ref().is_some_and(|p| p.internet),
            cards: programs.map(|p| p.cards).unwrap_or_default(),
            gpu_enabled: offers("GPU"),
            ios_build_enabled: offers("IOS_BUILD"),
            android_build_enabled: offers(ANDROID),
            host_macos_version: report.host_macos_version,
            host: Some(report.host.clone()),
        }
    }
}

/// Errors surfaced by [`report_capabilities`]. The supervisor logs these
/// and moves on — capability reporting is best-effort.
#[derive(Debug, thiserror::Error)]
pub enum CapabilityReportError {
    /// Skipped because no provider id is available yet (unpaired daemon).
    #[error("no provider id; daemon not paired")]
    Unpaired,
    /// HTTP send-side I/O / TLS / connect error.
    #[error("providers-svc capability POST error: {0}")]
    HttpPost(#[source] reqwest::Error),
    /// providers-svc responded but with a non-2xx status.
    #[error("providers-svc returned status {0}")]
    BadStatus(u16),
    /// We exceeded [`POST_TIMEOUT`] waiting for the response.
    #[error("capability POST timed out")]
    Timeout,
}

/// POST the current capability snapshot to providers-svc. Idempotent: the
/// server upserts onto the existing row keyed by provider id. Returns
/// `Ok(())` only on a 2xx.
pub async fn report_capabilities(
    report: &CapabilityReport,
    http: &reqwest::Client,
) -> Result<(), CapabilityReportError> {
    if report.provider_id.trim().is_empty() {
        return Err(CapabilityReportError::Unpaired);
    }
    let url = format!(
        "{}/api/v1/providers/{}/capabilities",
        report.coordinator_base_url.trim_end_matches('/'),
        report.provider_id
    );
    let mut body = CapabilityReportBody::new(report);
    // providers-svc refuses a whole report for one word that it does not know. The youngest
    // goes first.
    while let Err(e) = send(http, &url, &body).await {
        let refused = matches!(e, CapabilityReportError::BadStatus(400));
        let model = body.host.as_mut().map(|host| &mut host.model);
        let model = model.filter(|model| !model.is_empty());
        if let (true, Some(model)) = (refused, model) {
            tracing::info!("the service does not know models yet");
            model.clear();
        } else if refused && body.program_enabled {
            tracing::info!("the service does not know programs yet");
            (body.program_enabled, body.internet_enabled) = (false, false);
            body.cards.clear();
        } else if refused && body.android_build_enabled {
            tracing::info!("the service does not know Android builds yet");
            body.android_build_enabled = false;
            body.supported_types.retain(|t| t != ANDROID);
        } else if refused && body.host.is_some() {
            tracing::info!("the service does not know the facts about this machine yet");
            body.host = None;
        } else {
            return Err(e);
        }
    }
    tracing::info!(
        provider_id = %report.provider_id,
        ios_build_enabled = body.ios_build_enabled,
        android_build_enabled = body.android_build_enabled,
        host_macos_version = body.host_macos_version,
        "providers-svc capability record refreshed (#746)"
    );
    Ok(())
}

async fn send(
    http: &reqwest::Client,
    url: &str,
    body: &CapabilityReportBody,
) -> Result<(), CapabilityReportError> {
    let post = http.post(url).json(body).send();
    let resp = match tokio::time::timeout(POST_TIMEOUT, post).await {
        Ok(Ok(r)) => r,
        Ok(Err(e)) => return Err(CapabilityReportError::HttpPost(e)),
        Err(_) => return Err(CapabilityReportError::Timeout),
    };
    if !resp.status().is_success() {
        return Err(CapabilityReportError::BadStatus(resp.status().as_u16()));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::io::{BufRead, BufReader, Read, Write};

    use serde_json::Value;

    use super::*;

    #[tokio::test]
    async fn unpaired_is_skipped_without_network() {
        let report = CapabilityReport {
            coordinator_base_url: "https://example.invalid".into(),
            provider_id: "   ".into(),
            supported_types: vec!["BANDWIDTH".into()],
            host_macos_version: 0,
            host: HostFacts::read(),
            programs: None,
        };
        let http = reqwest::Client::new();
        let err = report_capabilities(&report, &http).await.unwrap_err();
        assert!(matches!(err, CapabilityReportError::Unpaired));
    }

    #[test]
    fn body_derives_flags_from_slugs() {
        // IOS_BUILD present → ios_build_enabled; no GPU slug → false.
        let report = CapabilityReport {
            coordinator_base_url: "https://x".into(),
            provider_id: "p".into(),
            supported_types: vec!["BANDWIDTH".into(), "ios_build".into()],
            host_macos_version: 14,
            host: HostFacts::read(),
            programs: None,
        };
        let body = CapabilityReportBody::new(&report);
        assert!(body.ios_build_enabled);
        assert!(!body.gpu_enabled);
        assert_eq!(body.host_macos_version, 14);
        let json = serde_json::to_string(&body).unwrap();
        assert!(json.contains("\"ios_build_enabled\":true"));
        assert!(json.contains("\"host_macos_version\":14"));
    }

    /// A service that takes only the fields in `known`, like providers-svc, and the
    /// reports that it took.
    fn service(known: &'static [&'static str]) -> (String, std::thread::JoinHandle<Vec<Value>>) {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let answers = std::thread::spawn(move || {
            let mut taken = Vec::new();
            while taken.is_empty() {
                let (mut stream, _) = listener.accept().unwrap();
                let body = read_request(&mut stream);
                let strange = body.as_object().unwrap().keys();
                let strange = strange.filter(|k| !known.contains(&k.as_str())).count();
                let status = if strange > 0 {
                    "400 Bad Request"
                } else {
                    "200 OK"
                };
                let head = "Content-Length: 0\r\nConnection: close";
                write!(stream, "HTTP/1.1 {status}\r\n{head}\r\n\r\n").unwrap();
                if strange == 0 {
                    taken.push(body);
                }
            }
            taken
        });
        (url, answers)
    }

    fn read_request(stream: &mut std::net::TcpStream) -> Value {
        let mut reader = BufReader::new(stream);
        let mut length = 0;
        loop {
            let mut line = String::new();
            reader.read_line(&mut line).unwrap();
            if let Some(n) = line.to_ascii_lowercase().strip_prefix("content-length:") {
                length = n.trim().parse().unwrap();
            }
            if line.trim().is_empty() {
                break;
            }
        }
        let mut body = vec![0; length];
        reader.read_exact(&mut body).unwrap();
        serde_json::from_slice(&body).unwrap()
    }

    const OLD: &[&str] = &[
        "supported_types",
        "gpu_enabled",
        "ios_build_enabled",
        "host_macos_version",
    ];
    const NEW: &[&str] = &[
        "supported_types",
        "gpu_enabled",
        "ios_build_enabled",
        "host_macos_version",
        "platform",
        "architecture",
        "os_version",
        "daemon_version",
        "total_memory_mib",
        "cpu_model",
        "cpu_logical_cores",
    ];

    async fn report_to(known: &'static [&'static str], types: &[&str]) -> Value {
        report_with(known, types, None).await
    }

    async fn report_with(
        known: &'static [&'static str],
        types: &[&str],
        programs: Option<Programs>,
    ) -> Value {
        // The machine of the test may or may not know its model.
        let mut host = HostFacts::read();
        host.model = "Mac16,10".into();
        let (url, answers) = service(known);
        let report = CapabilityReport {
            coordinator_base_url: url,
            provider_id: "p".into(),
            supported_types: types.iter().map(|t| (*t).into()).collect(),
            host_macos_version: 26,
            host,
            programs,
        };
        let http = reqwest::Client::builder().no_proxy().build().unwrap();
        report_capabilities(&report, &http).await.unwrap();
        answers.join().unwrap().remove(0)
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn the_service_learns_what_this_machine_is() {
        let host = HostFacts::read();
        let body = report_to(NEW, &["BANDWIDTH"]).await;
        assert_eq!(body["platform"], host.platform);
        assert_eq!(body["architecture"], host.architecture);
        assert_eq!(body["os_version"], host.os_version);
        assert_eq!(body["daemon_version"], env!("CARGO_PKG_VERSION"));
        assert_eq!(body["total_memory_mib"], host.total_memory_mib);
        assert_eq!(body["cpu_logical_cores"], host.cpu_logical_cores);
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn a_service_that_knows_none_of_it_still_gets_the_rest() {
        let body = report_to(OLD, &["BANDWIDTH"]).await;
        assert_eq!(body["host_macos_version"], 26);
        assert_eq!(body.as_object().unwrap().len(), OLD.len());
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn a_service_learns_the_model_when_it_can() {
        let programs = || Some(Programs::default());
        let known: Vec<&str> = [NEW, &["model", "program_enabled"]].concat();
        let known: &'static [&'static str] = known.leak();
        let body = report_with(known, &["BANDWIDTH"], programs()).await;
        assert_eq!(body["model"], "Mac16,10");
        // An older one refuses the word. It still learns the rest, the programs too.
        let older: Vec<&str> = [NEW, &["program_enabled"]].concat();
        let body = report_with(older.leak(), &["BANDWIDTH"], programs()).await;
        assert_eq!(body.as_object().unwrap().len(), NEW.len() + 1);
        assert_eq!(body["program_enabled"], true);
        // A computer that does not know its model says nothing about it.
        let mut host = HostFacts::read();
        host.model.clear();
        let said = serde_json::to_value(&host).unwrap();
        assert!(said.get("model").is_none(), "{said}");
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn a_service_learns_of_programs_and_cards_when_it_can() {
        let programs = |internet| {
            let card = Card {
                name: "NVIDIA GeForce RTX 3060".into(),
                memory_mib: 12288,
                driver: "550.90.12".into(),
                cannot: String::new(),
            };
            let cards = vec![card];
            Some(Programs { internet, cards })
        };
        let known: Vec<&str> = [NEW, &["program_enabled", "internet_enabled", "cards"]].concat();
        let known: &'static [&'static str] = known.leak();
        let body = report_with(known, &["BANDWIDTH"], programs(true)).await;
        assert_eq!(body["program_enabled"], true);
        assert_eq!(body["internet_enabled"], true);
        let card = serde_json::json!({
            "name": "NVIDIA GeForce RTX 3060", "memory_mib": 12288, "driver": "550.90.12", "cannot": "",
        });
        assert_eq!(body["cards"], serde_json::json!([card]));
        // Without a yes there is no word of it, and an older service hears the rest.
        let body = report_with(known, &["BANDWIDTH"], None).await;
        assert_eq!(body.as_object().unwrap().len(), NEW.len());
        let body = report_with(NEW, &["BANDWIDTH"], programs(false)).await;
        assert_eq!(body.as_object().unwrap().len(), NEW.len());
        let body = report_with(OLD, &["BANDWIDTH"], programs(true)).await;
        assert_eq!(body.as_object().unwrap().len(), OLD.len());
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn a_service_learns_of_android_builds_when_it_can() {
        const YOUNGEST: &[&str] = &[
            "supported_types",
            "gpu_enabled",
            "ios_build_enabled",
            "android_build_enabled",
            "host_macos_version",
            "platform",
            "architecture",
            "os_version",
            "daemon_version",
            "total_memory_mib",
            "cpu_model",
            "cpu_logical_cores",
        ];
        let types = ["BANDWIDTH", "IOS_BUILD", ANDROID];
        let body = report_to(YOUNGEST, &types).await;
        assert_eq!(body["android_build_enabled"], true);
        assert_eq!(body["supported_types"], serde_json::json!(types));
        // An older one gets all that it knows, without the word.
        let body = report_to(NEW, &types).await;
        assert_eq!(body["supported_types"], serde_json::json!(types[..2]));
        assert_eq!(body["ios_build_enabled"], true);
        assert!(body["platform"].is_string());
        let body = report_to(OLD, &types).await;
        assert_eq!(body.as_object().unwrap().len(), OLD.len());
    }
}
