//! Tells vpn-svc where customers reach this provider's VPN, as an ICE
//! candidate (RFC 8445): VPN-6 (#510).
//!
//! It is one public address: the one the home is seen under from outside, or
//! the one the operator has set. The addresses of this machine inside the home
//! are nobody's business. While the provider is not on offer
//! ([`crate::Offer`]), nothing is published.
//!
//! The wire JSON matches the snake_case tags emitted by protoc-gen-go on
//! [`pb.IceCandidate`] so the handler's `json.Decoder` round-trips it
//! into the same proto type the customer SDK will read back.
//!
//! ## Lifecycle
//!
//! - As soon as this provider is on offer, and whenever its address changes:
//!   publish.
//! - Every [`REPORT_INTERVAL`] (30 s): publish again. The coordinator's TTL on
//!   a stored candidate is 5 min, so 30 s gives 10× headroom on a flaky
//!   reporter.
//! - Coordinator unreachable: log WARN, continue the loop. Never crash.

use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::time::Duration;

use serde::{Deserialize, Serialize};

use crate::health::Offer;

/// How often the reporter re-publishes the candidate.
///
/// Coordinator TTL on a candidate row is 5 min, so 30 s gives ample
/// margin for a few missed reports before the customer SDK starts
/// seeing stale entries.
pub const REPORT_INTERVAL: Duration = Duration::from_secs(30);

/// One ICE candidate. Mirrors `iogrid.vpn.v1.IceCandidate` from
/// `proto/iogrid/vpn/v1/ice.proto`. The serde field names below match
/// the snake_case JSON tags protoc-gen-go emits, so a daemon-side
/// `serde_json::to_vec(&candidate)` round-trips through the vpn-svc
/// handler's `json.Decoder` into the matching Go struct.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct IceCandidate {
    /// ICE foundation (RFC 8445 §5.1.1). Identical for candidates that
    /// share base + transport + STUN/TURN server, so the receiver can
    /// pair them.
    pub foundation: String,
    /// Component id. Always 1 (we run a single UDP tunnel).
    pub component: u32,
    /// Transport protocol. Always "udp".
    pub transport: String,
    /// RFC 8445 §5.1.2 priority. Larger = preferred.
    pub priority: u32,
    /// Address the candidate listens on.
    pub connection_address: String,
    /// Port the candidate listens on.
    pub connection_port: u32,
    /// "host" | "srflx" | "prflx" | "relay" (RFC 8445 §5.1.1).
    pub candidate_type: String,
    /// For reflexive candidates, the base address (the host candidate
    /// the reflexive was derived from). We leave it empty: it is an address
    /// inside the home.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub related_address: String,
    /// For reflexive candidates, the base port. Left at zero with the address.
    #[serde(default, skip_serializing_if = "is_zero_u32")]
    pub related_port: u32,
    /// Unix epoch milliseconds when discovered.
    pub discovered_at_unix_ms: i64,
    /// Reserved for future per-candidate latency measurement.
    #[serde(default, skip_serializing_if = "is_zero_u32")]
    pub latency_ms: u32,
    /// Reserved for the customer-side "this one worked" flip.
    #[serde(default, skip_serializing_if = "is_false")]
    pub is_preferred: bool,
}

fn is_zero_u32(v: &u32) -> bool {
    *v == 0
}

fn is_false(v: &bool) -> bool {
    !*v
}

/// `RegisterIceCandidates` body sent on POST to vpn-svc.
#[derive(Debug, Clone, Serialize)]
pub struct RegisterRequest {
    /// Provider UUID — must match the route parameter for vpn-svc to
    /// accept the body (the handler currently authenticates by route,
    /// but the field is preserved for the eventual signed envelope).
    pub provider_id: String,
    /// Full snapshot of currently-discovered candidates.
    pub candidates: Vec<IceCandidate>,
    /// Unix epoch milliseconds at registration time.
    pub registered_at_unix_ms: i64,
}

/// Configuration for the ICE reporter task.
#[derive(Debug, Clone)]
pub struct IceConfig {
    /// Provider UUID — appears in the report payload + the URL.
    pub provider_id: String,
    /// Base URL for vpn-svc (e.g. `https://api.iogrid.org`). The
    /// reporter appends `/v1/vpn/providers/{provider_id}/candidates`.
    pub vpn_svc_base_url: String,
    /// The address the VPN UDP listener is bound to. Its port is published.
    pub vpn_listen_addr: SocketAddr,
    /// The public address the operator has set (#557), for a daemon behind a
    /// UDP load balancer or a port-forward. It is published instead of the
    /// address the home is seen under.
    pub public_ip: Option<IpAddr>,
}

// ---------- ICE priority / foundation helpers (RFC 8445 §5.1.1-2) ----------

/// RFC 8445 §5.1.2.1 recommended type preferences.
const TYPE_PREF_HOST: u32 = 126;
/// RFC 8445 §5.1.2.1 recommended type preference for server-reflexive.
const TYPE_PREF_SRFLX: u32 = 100;

/// `priority = 2^24 * type_pref + 2^8 * local_pref + (256 - component_id)`
/// per RFC 8445 §5.1.2.1.
fn priority(type_pref: u32, local_pref: u32, component_id: u32) -> u32 {
    (type_pref << 24) | (local_pref << 8) | (256u32.saturating_sub(component_id))
}

/// 8-char hex of a stable hash. RFC 8445 only requires uniqueness
/// within a candidate set; collisions across sets are fine.
fn short_hash(s: &str) -> String {
    use std::hash::{Hash, Hasher};
    let mut h = std::collections::hash_map::DefaultHasher::new();
    s.hash(&mut h);
    format!("{:08x}", h.finish() as u32)
}

fn now_unix_ms() -> i64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

/// The way to a provider whose home is seen under `seen`: that address, or the
/// one the operator has set, with the port the VPN listens on. The router
/// passes that port on to this machine.
fn candidate(vpn_port: u16, by_hand: Option<IpAddr>, seen: Ipv4Addr) -> IceCandidate {
    let (kind, type_preference) = match by_hand {
        Some(_) => ("host", TYPE_PREF_HOST),
        None => ("srflx", TYPE_PREF_SRFLX),
    };
    let address = by_hand.unwrap_or(seen.into()).to_string();
    IceCandidate {
        foundation: short_hash(&format!("{kind}:udp:{address}")),
        component: 1,
        transport: "udp".into(),
        priority: priority(type_preference, 65535, 1),
        connection_address: address,
        connection_port: vpn_port.into(),
        candidate_type: kind.into(),
        related_address: String::new(),
        related_port: 0,
        discovered_at_unix_ms: now_unix_ms(),
        latency_ms: 0,
        is_preferred: false,
    }
}

/// Spawn the periodic reporter task. The returned [`JoinHandle`] never
/// resolves under normal operation — the task loops forever.
///
/// [`JoinHandle`]: tokio::task::JoinHandle
pub fn spawn_reporter(
    config: IceConfig,
    http: reqwest::Client,
    offer: Offer,
) -> tokio::task::JoinHandle<()> {
    tokio::spawn(run_reporter_loop(config, http, offer))
}

async fn run_reporter_loop(config: IceConfig, http: reqwest::Client, Offer(mut offer): Offer) {
    let url = format!(
        "{}/v1/vpn/providers/{}/candidates",
        config.vpn_svc_base_url.trim_end_matches('/'),
        config.provider_id
    );
    let mut ticker = tokio::time::interval(REPORT_INTERVAL);
    // Fire immediately on startup; default Tokio behaviour already
    // does this for `interval`, but make it explicit.
    ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);

    loop {
        tokio::select! {
            _ = ticker.tick() => {}
            Ok(()) = offer.changed() => {}
        }
        let Some(seen) = *offer.borrow_and_update() else {
            continue;
        };
        let candidate = candidate(config.vpn_listen_addr.port(), config.public_ip, seen);
        let body = RegisterRequest {
            provider_id: config.provider_id.clone(),
            candidates: vec![candidate],
            registered_at_unix_ms: now_unix_ms(),
        };
        match http.post(&url).json(&body).send().await {
            Ok(resp) if resp.status().is_success() => {
                tracing::debug!(
                    status = %resp.status(),
                    candidate_count = body.candidates.len(),
                    "ice candidates published to vpn-svc"
                );
            }
            Ok(resp) => {
                tracing::warn!(
                    status = %resp.status(),
                    url = %url,
                    "vpn-svc rejected candidate publish"
                );
            }
            Err(e) => {
                // Coordinator down is the headline failure mode here —
                // log + carry on per #510 graceful-handling clause.
                tracing::warn!(error = %e, url = %url, "vpn-svc candidate POST failed; will retry next tick");
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::sync::watch;

    #[test]
    fn priority_matches_rfc_formula() {
        // RFC 8445 §5.1.2.1: priority = 2^24 * type + 2^8 * local + (256 - component)
        // For type=126 (host), local=65535, component=1 → 2113929216 + 16776960 + 255
        // = 2130706431.
        assert_eq!(priority(126, 65535, 1), 2_130_706_431);
        // srflx (100), private-ish local pref 40000, component=1 → 2^24*100 + 2^8*40000 + 255
        // = 1677721600 + 10240000 + 255 = 1687961855.
        assert_eq!(priority(100, 40000, 1), 1_687_961_855);
    }

    #[test]
    fn candidate_serializes_to_snake_case_json() {
        let c = IceCandidate {
            foundation: "abcd".into(),
            component: 1,
            transport: "udp".into(),
            priority: 12345,
            connection_address: "1.2.3.4".into(),
            connection_port: 51820,
            candidate_type: "host".into(),
            related_address: String::new(),
            related_port: 0,
            discovered_at_unix_ms: 1_700_000_000_000,
            latency_ms: 0,
            is_preferred: false,
        };
        let json = serde_json::to_string(&c).unwrap();
        // Snake_case fields per protoc-gen-go's `json:` tags.
        assert!(json.contains("\"connection_address\":\"1.2.3.4\""));
        assert!(json.contains("\"connection_port\":51820"));
        assert!(json.contains("\"candidate_type\":\"host\""));
        assert!(json.contains("\"discovered_at_unix_ms\":1700000000000"));
        // Empty optional fields are dropped per skip_serializing_if.
        assert!(!json.contains("related_address"));
        assert!(!json.contains("related_port"));
        assert!(!json.contains("latency_ms"));
        assert!(!json.contains("is_preferred"));
    }

    #[test]
    fn the_way_to_a_provider_is_its_public_address() {
        let seen = Ipv4Addr::new(93, 184, 215, 14);
        let by_hand = Some(Ipv4Addr::new(203, 0, 113, 9).into());
        for (by_hand, kind, address) in [
            (None, "srflx", "93.184.215.14"),
            (by_hand, "host", "203.0.113.9"),
        ] {
            let way = candidate(51820, by_hand, seen);
            assert_eq!(way.candidate_type, kind);
            assert_eq!(way.connection_address, address);
            assert_eq!(way.connection_port, 51820);
        }
    }

    /// Nothing is published before this provider is on offer, then at once, and
    /// no address of this machine is in it.
    #[tokio::test]
    async fn only_the_public_address_is_published_while_on_offer() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let vpn_svc = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let config = IceConfig {
            provider_id: "p1".into(),
            vpn_svc_base_url: format!("http://{}", vpn_svc.local_addr().unwrap()),
            vpn_listen_addr: "192.168.1.9:51820".parse().unwrap(),
            public_ip: None,
        };
        let (offer, offered) = watch::channel(None);
        let task = spawn_reporter(config, reqwest::Client::new(), Offer(offered));
        let quiet = tokio::time::timeout(Duration::from_millis(200), vpn_svc.accept());
        assert!(quiet.await.is_err(), "published without an address");
        offer.send_replace(Some(Ipv4Addr::new(93, 184, 215, 14)));
        let published = tokio::time::timeout(Duration::from_secs(5), vpn_svc.accept());
        let (mut sock, _) = published.await.expect("published").unwrap();
        let mut request = String::new();
        while !request.contains("registered_at_unix_ms") {
            let mut part = [0u8; 4096];
            let n = sock.read(&mut part).await.unwrap();
            assert!(n > 0, "{request}");
            request.push_str(&String::from_utf8_lossy(&part[..n]));
        }
        assert!(request.starts_with("POST /v1/vpn/providers/p1/candidates "));
        let (_, body) = request.split_once("\r\n\r\n").unwrap();
        let body: serde_json::Value = serde_json::from_str(body).unwrap();
        let candidates = body["candidates"].as_array().unwrap();
        assert_eq!(candidates.len(), 1, "{candidates:?}");
        assert_eq!(candidates[0]["connection_address"], "93.184.215.14");
        assert!(!request.contains("192.168.1.9"));
        let _ = sock
            .write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
            .await;
        task.abort();
    }
}
