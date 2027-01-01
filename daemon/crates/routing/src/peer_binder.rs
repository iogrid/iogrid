//! Daemon-side peer binding loop — VPN-536 (#536).
//!
//! Polls the vpn-svc Coordinator for sessions assigned to this
//! provider, and for each new one:
//!
//!  1. Registers the customer's `customer_wg_public_key` as a peer
//!     on our local [`crate::BoringTun`] WG tunnel via
//!     `Tunnel::upsert_peer`.
//!  2. POSTs our daemon's WG public key back to the Coordinator via
//!     `/v1/vpn/sessions/{session_id}/bind-provider` so the customer
//!     SDK (and the Coordinator's session row) learns which key to
//!     handshake against.
//!
//! After the bind POST, the server-side `ListAssignedSessions` filter
//! excludes the now-bound session from subsequent polls — that's the
//! authoritative way we know a session is done. The binder keeps no
//! memory of its own of what it has bound: a session that shows up
//! again (failover back to us, or a new customer key) needs binding
//! again (#816), and re-binding an unchanged one is harmless because
//! `upsert_peer` never replaces a peer it already has.
//!
//! Designed to live alongside [`crate::health`] in the daemon's
//! supervisor — same `reqwest::Client` + `tokio::sync::watch` shutdown
//! pattern, so a single supervisor task can `spawn_health_reporter` +
//! `spawn_peer_binder` and shut them down together.

use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};

use crate::second_key::{Answer, SecondKey, SecondKeys};
use crate::traffic::{Ledger, Report};
use crate::{Tunnel, WireGuardPeer};

/// How often the binder polls vpn-svc for newly-assigned sessions.
///
/// Five seconds is the cadence the tech-lead's #536 contract calls
/// out — short enough that customers don't perceive bind latency
/// (5 s + ~150 ms HTTP RTT + ~250 ms upsert + bind round-trip = under
/// the 10 s SDK connect deadline), long enough that idle providers
/// don't hammer the Coordinator.
pub const POLL_INTERVAL: Duration = Duration::from_secs(5);

/// How often the binder RE-DERIVES the full live peer set from
/// `/bound-sessions` (#788 daemon-restart recovery).
///
/// This is the durable fix for the "restart strands all bound sessions"
/// bug: a daemon restart wipes boringtun's in-memory per-customer peer
/// map, and the normal 5 s bind poll (`/assigned-sessions`) deliberately
/// HIDES already-bound + >15-min-old sessions (#730), so previously-bound
/// still-live customers are never re-upserted and every handshake they
/// send drops forever ("did not decapsulate against any known peer").
///
/// The reconcile pass runs ONCE immediately on binder startup (so a
/// freshly-restarted daemon repopulates its map within the first HTTP
/// RTT, not after a full interval), then every [`RECONCILE_INTERVAL`].
/// It is idempotent — re-upserting an existing peer is a no-op in
/// boringtun — so a slow cadence is fine; 60 s keeps the recovery
/// bounded without adding meaningful Coordinator load. Crucially it does
/// NOT POST `/bind-provider`: those sessions are already bound; we only
/// rebuild local volatile state, so no session is disturbed.
///
/// A failed pass is retried after [`POLL_INTERVAL`] instead.
pub const RECONCILE_INTERVAL: Duration = Duration::from_secs(60);

/// Per-tick HTTP request timeout. Larger than the health loop's
/// `TICK_TIMEOUT` because this call has to enumerate sessions on the
/// server side and we don't want to skip a tick on a slow query.
pub const TICK_TIMEOUT: Duration = Duration::from_secs(8);

/// Persistent keepalive (seconds) we ask boringtun to insert into the
/// per-peer Tunn. 25 s is the WG standard for NAT-traversal stickiness.
pub const KEEPALIVE_SECS: u16 = 25;

/// Configuration for the binder task.
#[derive(Debug, Clone)]
pub struct PeerBinderConfig {
    /// Provider UUID — appears in the GET URL.
    pub provider_id: String,
    /// vpn-svc base URL — same form as `health::HealthConfig::vpn_svc_base_url`.
    pub vpn_svc_base_url: String,
}

/// Errors emitted by [`bind_session`]. The poll loop catches each one
/// and logs WARN — a single bind failing doesn't stop the loop.
#[derive(Debug, thiserror::Error)]
pub enum BinderError {
    /// HTTP send-side I/O / TLS / connect error.
    #[error("vpn-svc post error: {0}")]
    HttpPost(#[source] reqwest::Error),
    /// vpn-svc responded but with a non-2xx status.
    #[error("vpn-svc returned status {0}")]
    BadStatus(u16),
    /// The tick exceeded [`TICK_TIMEOUT`].
    #[error("vpn-svc call exceeded tick budget")]
    Timeout,
    /// Local peer-registration failed inside boringtun.
    #[error("upsert peer failed: {0}")]
    UpsertPeer(String),
    /// JSON deserialisation of the assigned-sessions response failed.
    #[error("assigned-sessions parse error: {0}")]
    Parse(#[source] reqwest::Error),
    /// The answer holds another number of sessions than it says.
    #[error("vpn-svc announced {0} sessions and sent {1}")]
    Incomplete(usize, usize),
}

/// One row of the `assigned-sessions` GET response. The vpn-svc
/// handler emits `customer_wg_public_key` as `""` if the customer SDK
/// hasn't called `BindCustomerWgKey` yet — we skip those rows because
/// there's nothing to upsert until both sides have advertised keys.
#[derive(Debug, Clone, Deserialize)]
pub struct AssignedSession {
    /// Session UUID.
    pub session_id: String,
    /// Customer UUID.
    pub customer_id: String,
    /// Region slug.
    pub region: String,
    /// Currently-assigned provider UUID — should match `config.provider_id`
    /// on every row but we accept the field for verifiability.
    pub current_provider_id: String,
    /// Base64 WG public key the customer SDK published. Empty string
    /// means the customer hasn't bound yet; we skip the row.
    #[serde(default)]
    pub customer_wg_public_key: String,
    /// The address vpn-svc gave the customer in the tunnel, as a /32. Empty
    /// for the CLI, whose released versions all use the same one.
    #[serde(default)]
    pub customer_inner_cidr: String,
    /// The question of the phone for a second key, base64, as long as it waits for the answer.
    #[serde(default)]
    pub mlkem768_key: String,
    /// Both ends use a second key. `None` from a server that does not know what that is.
    #[serde(default)]
    pub mlkem768: Option<bool>,
}

/// Full body of `GET /v1/vpn/providers/{provider_id}/assigned-sessions`.
#[derive(Debug, Clone, Deserialize)]
pub struct AssignedSessionsResponse {
    /// Echoed provider UUID.
    pub provider_id: String,
    /// Sessions assigned to this provider that have not yet been
    /// bound. The server-side filter excludes rows with non-empty
    /// `provider_wg_public_key`, so we only see fresh ones.
    pub sessions: Vec<AssignedSession>,
    /// Length of `sessions` — sent by the server for sanity-check.
    pub count: usize,
}

/// Body of `POST /v1/vpn/sessions/{session_id}/bind-provider`. Matches
/// the Go struct `bindProviderReq` in the vpn-svc handler.
#[derive(Debug, Clone, Serialize)]
pub struct BindProviderRequest {
    /// Our daemon's base64 WG public key — the customer SDK uses this
    /// to address the WG handshake.
    pub provider_wg_public_key: String,
    /// Our provider UUID. With `customer_wg_public_key` it says which
    /// assignment this bind is for: vpn-svc refuses it when the session has
    /// moved to another provider or customer key since our poll (#816).
    pub provider_id: String,
    /// The customer key we registered as a peer.
    pub customer_wg_public_key: String,
    /// The answer to the question for a second key, base64. vpn-svc refuses it when the phone has gone on without one.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub mlkem768_answer: Option<String>,
}

/// Spawn the binder task. The task:
///
///  * Polls every [`POLL_INTERVAL`] until `shutdown_rx` flips.
///  * Each tick: GET assigned-sessions → for each row with a
///    non-empty `customer_wg_public_key`, register the peer on the
///    boringtun tunnel and POST the bind back to vpn-svc.
///  * HTTP / boringtun errors are logged WARN and the loop continues.
///
/// `tunnel` is held as an `Arc<dyn Tunnel>` so the binder works
/// against the real `BoringTun` (under `routing-real`) AND against
/// `NoopTunnel` (so integration tests in the scaffold profile still
/// run without pulling the WG stack).
pub fn spawn_binder(
    config: PeerBinderConfig,
    http: reqwest::Client,
    tunnel: Arc<dyn Tunnel>,
    shutdown_rx: tokio::sync::watch::Receiver<bool>,
) -> tokio::task::JoinHandle<()> {
    tokio::spawn(async move {
        run_binder_loop(config, http, tunnel, shutdown_rx).await;
    })
}

async fn run_binder_loop(
    config: PeerBinderConfig,
    http: reqwest::Client,
    tunnel: Arc<dyn Tunnel>,
    mut shutdown_rx: tokio::sync::watch::Receiver<bool>,
) {
    let list_url = format!(
        "{}/v1/vpn/providers/{}/assigned-sessions",
        config.vpn_svc_base_url.trim_end_matches('/'),
        config.provider_id
    );
    let bound_url = format!(
        "{}/v1/vpn/providers/{}/bound-sessions",
        config.vpn_svc_base_url.trim_end_matches('/'),
        config.provider_id
    );
    let traffic_url = format!(
        "{}/v1/vpn/providers/{}/traffic",
        config.vpn_svc_base_url.trim_end_matches('/'),
        config.provider_id
    );
    let mut ledger = Ledger::default();
    let mut second_keys = SecondKeys::default();
    let mut last_seen = HashSet::new();
    let mut ticker = tokio::time::interval(POLL_INTERVAL);
    ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
    // Reconcile ticker (#788). `interval` fires immediately on its first
    // `.tick()`, so the very first loop iteration runs a full peer
    // re-derive — a freshly-restarted daemon repopulates its boringtun
    // map within one HTTP RTT instead of stranding bound customers until
    // they happen to reconnect.
    let mut reconcile_ticker = tokio::time::interval(RECONCILE_INTERVAL);
    reconcile_ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);

    loop {
        tokio::select! {
            biased;
            res = shutdown_rx.changed() => {
                if res.is_err() || *shutdown_rx.borrow() {
                    tracing::debug!("peer binder shutdown");
                    return;
                }
            }
            _ = reconcile_ticker.tick() => {
                // Restart-recovery / drift-correction pass: re-derive the
                // FULL live peer set (already-bound included) and re-upsert
                // each into boringtun, and remove the peers of ended
                // sessions. Does NOT POST bind-provider — these
                // sessions are already bound; we only rebuild volatile
                // local state. Idempotent, so overlap with the bind poll is
                // harmless.
                let result =
                    reconcile_bound_peers(&http, &bound_url, tunnel.as_ref(), &mut ledger, &mut second_keys).await;
                reconcile_ticker.reset_after(next_reconcile_in(result.is_ok()));
                match result {
                    Ok((n, report)) => {
                        if n > 0 {
                            tracing::info!(reconciled = n, "re-derived live WG peers from bound-sessions (restart recovery)");
                        } else {
                            tracing::debug!("reconcile: no bound peers to re-derive");
                        }
                        match tell(&http, &traffic_url, &report).await {
                            Ok(()) => ledger.arrived(),
                            // The next report has it all again.
                            Err(e) => tracing::debug!(error = %e, "the counts did not arrive"),
                        }
                    }
                    Err(e) => {
                        tracing::warn!(error = %e, url = %bound_url, "reconcile bound-sessions failed; will retry shortly");
                    }
                }
            }
            _ = ticker.tick() => {
                let resp = match poll_assigned(&http, &list_url).await {
                    Ok(r) => r,
                    Err(e) => {
                        tracing::warn!(error = %e, url = %list_url, "poll assigned-sessions failed; will retry next tick");
                        continue;
                    }
                };
                // Somebody new was there. The server lets a phone wait for its answer only as long as we ask, and
                // this one may have gone on without a second key and wait for us to do the same: ask again at once.
                let seen: HashSet<String> =
                    resp.sessions.iter().map(|s| s.session_id.clone()).collect();
                if !seen.is_subset(&last_seen) {
                    ticker.reset_immediately();
                }
                last_seen = seen;
                for session in sessions_to_bind(resp.sessions) {
                    let session_id = session.session_id.clone();
                    let key = peer_key(&session).to_owned();
                    // From here on the bytes of this key belong to this connection.
                    let counts = tunnel.counts();
                    ledger.begins(&key, &session_id, counts.iter().find(|c| c.public_key == key));
                    let answer = second_keys.answer(&session, &provider_public_key_for_bind(tunnel.as_ref()));
                    if let Err(e) = bind_session(&config, &http, tunnel.as_ref(), answer, session).await {
                        tracing::warn!(
                            session_id = %session_id,
                            error = %e,
                            "bind session failed; will retry next tick"
                        );
                    }
                }
            }
        }
    }
}

/// Delay before the next reconcile pass. A failed pass is retried at the
/// poll cadence: right after a daemon restart the peer map is empty, so
/// until one pass succeeds every bound customer's packets are dropped, and
/// waiting a full [`RECONCILE_INTERVAL`] would add a minute to that (#816).
fn next_reconcile_in(last_pass_ok: bool) -> Duration {
    if last_pass_ok {
        RECONCILE_INTERVAL
    } else {
        POLL_INTERVAL
    }
}

/// The rows of one `/assigned-sessions` response that need binding: those
/// with a customer key, each session once. Depends on that response only.
/// Remembering bound session IDs across polls made the daemon ignore a
/// session the Coordinator had put back in the list (#816).
fn sessions_to_bind(listed: Vec<AssignedSession>) -> Vec<AssignedSession> {
    let mut seen = HashSet::new();
    listed
        .into_iter()
        .filter(|s| {
            if s.customer_wg_public_key.trim().is_empty() {
                tracing::debug!(
                    session_id = %s.session_id,
                    "session has no customer_wg_public_key yet; waiting"
                );
                return false;
            }
            seen.insert(s.session_id.clone())
        })
        .collect()
}

/// One GET + parse cycle. Capped at [`TICK_TIMEOUT`].
async fn poll_assigned(
    http: &reqwest::Client,
    url: &str,
) -> Result<AssignedSessionsResponse, BinderError> {
    let get = http.get(url).send();
    let resp = match tokio::time::timeout(TICK_TIMEOUT, get).await {
        Ok(Ok(r)) => r,
        Ok(Err(e)) => return Err(BinderError::HttpPost(e)),
        Err(_) => return Err(BinderError::Timeout),
    };
    if !resp.status().is_success() {
        return Err(BinderError::BadStatus(resp.status().as_u16()));
    }
    resp.json::<AssignedSessionsResponse>()
        .await
        .map_err(BinderError::Parse)
}

/// The customer key as the tunnel knows it: one spelling for one key.
fn peer_key(session: &AssignedSession) -> &str {
    session.customer_wg_public_key.trim()
}

/// Upsert ONE customer's key as a boringtun peer (no bind-provider POST).
/// Shared by [`bind_session`] (the bring-up path) and
/// [`reconcile_bound_peers`] (the restart-recovery path) so the peer
/// shape — allowed_ips, keepalive — can't drift between them.
async fn upsert_customer_peer(
    tunnel: &dyn Tunnel,
    session: &AssignedSession,
    second_key: Option<SecondKey>,
) -> Result<(), BinderError> {
    let peer = WireGuardPeer {
        public_key: peer_key(session).to_owned(),
        endpoint: None,
        allowed_ips: Some(session.customer_inner_cidr.clone())
            .filter(|cidr| !cidr.is_empty())
            .into_iter()
            .collect(),
        persistent_keepalive: KEEPALIVE_SECS,
        second_key,
    };
    tunnel
        .upsert_peer(peer)
        .await
        .map_err(|e| BinderError::UpsertPeer(e.to_string()))
}

/// Restart-recovery pass (#788): GET `/bound-sessions`, then re-upsert
/// every returned customer key into the local boringtun map. Returns the
/// number of peers re-derived, and what has gone through for each connection.
///
/// Peers that are not in the answer are removed: their session has ended, or
/// has moved to another provider or key (#855). Only a complete answer removes
/// anybody: as long as vpn-svc cannot be reached every peer stays, also that
/// of a session that has ended, so that an outage cuts no customer off.
///
/// This repairs the "daemon restart strands all bound sessions" bug: a
/// restart wipes boringtun's per-customer peer Tunns, and the normal bind
/// poll hides already-bound + >15-min-old sessions, so without this pass
/// long-lived customers' handshakes drop forever. Unlike [`bind_session`]
/// it does NOT POST `/bind-provider` — these sessions already carry the
/// correct provider key on the server; re-POSTing would be pointless work
/// and (via the #762 key-change guard) could even churn sessions. We only
/// rebuild volatile local state.
///
/// `upsert_peer` is idempotent in boringtun, so a peer that survived (or
/// was just bound by the 5 s poll) is harmlessly refreshed. Rows with an
/// empty customer key are skipped — there is nothing to upsert. A single
/// peer's upsert failure is logged and does not abort the pass; the next
/// reconcile tick retries it.
pub async fn reconcile_bound_peers(
    http: &reqwest::Client,
    bound_url: &str,
    tunnel: &dyn Tunnel,
    ledger: &mut Ledger,
    second_keys: &mut SecondKeys,
) -> Result<(usize, Report), BinderError> {
    let get = http.get(bound_url).send();
    let resp = match tokio::time::timeout(TICK_TIMEOUT, get).await {
        Ok(Ok(r)) => r,
        Ok(Err(e)) => return Err(BinderError::HttpPost(e)),
        Err(_) => return Err(BinderError::Timeout),
    };
    if !resp.status().is_success() {
        return Err(BinderError::BadStatus(resp.status().as_u16()));
    }
    let body = resp
        .json::<AssignedSessionsResponse>()
        .await
        .map_err(BinderError::Parse)?;

    if body.count != body.sessions.len() {
        return Err(BinderError::Incomplete(body.count, body.sessions.len()));
    }

    let counts = tunnel.counts();
    let mut reconciled = 0usize;
    let there: HashSet<&str> = body
        .sessions
        .iter()
        .map(|s| s.session_id.as_str())
        .collect();
    second_keys.retain(|session| there.contains(session));
    // Which connection each key belongs to: of several the newest, and that comes last.
    let mut newest = HashMap::new();
    for session in &body.sessions {
        // /bound-sessions already filters empties server-side, but be
        // defensive: nothing to upsert without a key.
        if !peer_key(session).is_empty() {
            newest.insert(peer_key(session).to_owned(), session);
        }
    }
    // All of them, the oldest first: which one is the phone's own shows only when it uses it. The newest may be one that
    // somebody else has asked for in its name.
    for session in body.sessions.iter().filter(|s| !peer_key(s).is_empty()) {
        let Ok(second_key) = second_keys.of(session) else {
            // From before a start of this program, or not answered yet. The phone asks for a new connection by itself.
            tracing::debug!(session_id = %session.session_id, "its second key is not known here");
            continue;
        };
        match upsert_customer_peer(tunnel, session, second_key).await {
            Ok(()) => reconciled += 1,
            Err(e) => {
                tracing::warn!(
                    session_id = %session.session_id,
                    customer_id = %session.customer_id,
                    error = %e,
                    "reconcile: upsert peer failed; next reconcile tick will retry"
                );
            }
        }
    }
    for (key, session) in &newest {
        ledger.begins(
            key,
            &session.session_id,
            counts.iter().find(|c| c.public_key == *key),
        );
    }
    ledger.knows_only(|session| there.contains(session));
    // Before the tunnel forgets those that have ended.
    let report = ledger.report(&tunnel.counts(), |key| newest.contains_key(key));
    tunnel.retain_peers(&newest.into_keys().collect());
    Ok((reconciled, report))
}

/// Tells the Coordinator how much has gone through, see [`crate::traffic`]. An empty report says that this program
/// counts, and that nobody is connected.
pub async fn tell(http: &reqwest::Client, url: &str, report: &Report) -> Result<(), BinderError> {
    let post = http.post(url).json(report).send();
    match tokio::time::timeout(TICK_TIMEOUT, post).await {
        Ok(Ok(resp)) if resp.status().is_success() => Ok(()),
        Ok(Ok(resp)) => Err(BinderError::BadStatus(resp.status().as_u16())),
        Ok(Err(e)) => Err(BinderError::HttpPost(e)),
        Err(_) => Err(BinderError::Timeout),
    }
}

/// Run the upsert + bind for a single session. The provider-public-key
/// we POST back is whichever public key the local [`Tunnel`] reports
/// via [`provider_public_key_for_bind`].
pub async fn bind_session(
    config: &PeerBinderConfig,
    http: &reqwest::Client,
    tunnel: &dyn Tunnel,
    answer: Option<&Answer>,
    session: AssignedSession,
) -> Result<(), BinderError> {
    // 1. Register the customer's WG public key as a peer on our tunnel.
    upsert_customer_peer(tunnel, &session, answer.map(|a| a.key.clone())).await?;

    // 2. POST our daemon's WG public key back to the Coordinator.
    let our_pubkey = provider_public_key_for_bind(tunnel);
    let url = format!(
        "{}/v1/vpn/sessions/{}/bind-provider",
        config.vpn_svc_base_url.trim_end_matches('/'),
        session.session_id
    );
    let body = BindProviderRequest {
        provider_wg_public_key: our_pubkey,
        provider_id: config.provider_id.clone(),
        customer_wg_public_key: session.customer_wg_public_key.clone(),
        mlkem768_answer: answer.map(|a| a.sealed.clone()),
    };
    let post = http.post(&url).json(&body).send();
    let resp = match tokio::time::timeout(TICK_TIMEOUT, post).await {
        Ok(Ok(r)) => r,
        Ok(Err(e)) => return Err(BinderError::HttpPost(e)),
        Err(_) => return Err(BinderError::Timeout),
    };
    if !resp.status().is_success() {
        return Err(BinderError::BadStatus(resp.status().as_u16()));
    }

    tracing::info!(
        session_id = %session.session_id,
        customer_id = %session.customer_id,
        region = %session.region,
        "session bound — customer peer upserted + provider key posted"
    );
    Ok(())
}

/// The WG public key we send back to Coordinator on the bind POST.
/// Delegated to the Tunnel impl via the `Tunnel::provider_public_key`
/// trait method — `BoringTun` returns its cached `static_public_b64`,
/// `NoopTunnel` returns a sentinel so wire-shape tests still pass.
fn provider_public_key_for_bind(tunnel: &dyn Tunnel) -> String {
    tunnel.provider_public_key()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::NoopTunnel;
    use std::collections::BTreeMap;
    use std::net::SocketAddr;
    use std::sync::atomic::{AtomicUsize, Ordering as AtomicOrdering};
    use std::sync::Mutex;
    use tokio::sync::watch;

    /// In-process HTTP server that:
    ///   * Returns a canned `AssignedSessionsResponse` on every GET
    ///     to `/v1/vpn/providers/{id}/assigned-sessions`.
    ///   * Returns a (separately-canned) body on every GET to
    ///     `/v1/vpn/providers/{id}/bound-sessions` (#788) and counts the
    ///     hits, so restart-recovery tests can assert the reconcile pass
    ///     fired.
    ///   * Records every `/bind-provider` POST body so the test can
    ///     verify the provider_wg_public_key shape.
    struct FakeVpnSvc {
        addr: SocketAddr,
        get_hits: Arc<AtomicUsize>,
        bound_hits: Arc<AtomicUsize>,
        bind_hits: Arc<AtomicUsize>,
        last_bind_body: Arc<Mutex<Option<String>>>,
    }

    impl FakeVpnSvc {
        async fn spawn(sessions: Vec<AssignedSession>) -> Self {
            Self::spawn_with_bound(sessions, vec![]).await
        }

        /// Like `spawn`, but `bound` is the canned `/bound-sessions` body
        /// (the restart-recovery feed) independent of the `/assigned-sessions`
        /// feed. Most bring-up tests pass `bound = vec![]`.
        async fn spawn_with_bound(
            sessions: Vec<AssignedSession>,
            bound: Vec<AssignedSession>,
        ) -> Self {
            use tokio::io::{AsyncReadExt, AsyncWriteExt};
            use tokio::net::TcpListener;

            let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let addr = listener.local_addr().unwrap();
            let get_hits = Arc::new(AtomicUsize::new(0));
            let bound_hits = Arc::new(AtomicUsize::new(0));
            let bind_hits = Arc::new(AtomicUsize::new(0));
            let last_bind_body = Arc::new(Mutex::new(None));

            // Pre-render both GET bodies once.
            let assigned_body = AssignedSessionsResponse {
                provider_id: "provider-uuid".into(),
                count: sessions.len(),
                sessions,
            };
            let assigned_json =
                serde_json::to_string(&AssignedSessionsResponseRef(&assigned_body)).unwrap();
            let bound_body = AssignedSessionsResponse {
                provider_id: "provider-uuid".into(),
                count: bound.len(),
                sessions: bound,
            };
            let bound_json =
                serde_json::to_string(&AssignedSessionsResponseRef(&bound_body)).unwrap();

            let nobody = r#"{"provider_id":"provider-uuid","count":0,"sessions":[]}"#.to_owned();
            let g = get_hits.clone();
            let bo = bound_hits.clone();
            let b = bind_hits.clone();
            let bb = last_bind_body.clone();
            tokio::spawn(async move {
                loop {
                    let (mut sock, _) = match listener.accept().await {
                        Ok(v) => v,
                        Err(_) => return,
                    };
                    let g = g.clone();
                    let bo = bo.clone();
                    let b = b.clone();
                    let bb = bb.clone();
                    let assigned_json = assigned_json.clone();
                    let nobody = nobody.clone();
                    let bound_json = bound_json.clone();
                    tokio::spawn(async move {
                        let mut buf = vec![0u8; 8192];
                        let n = sock.read(&mut buf).await.unwrap_or(0);
                        let req = String::from_utf8_lossy(&buf[..n]).to_string();
                        // Check /bound-sessions FIRST: it must not be shadowed
                        // by a looser /assigned-sessions match (the two URLs
                        // share the /providers/{id}/ prefix).
                        if req.starts_with("GET ") && req.contains("/bound-sessions") {
                            bo.fetch_add(1, AtomicOrdering::Relaxed);
                            let resp = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{}",
                                bound_json.len(), bound_json
                            );
                            let _ = sock.write_all(resp.as_bytes()).await;
                        } else if req.starts_with("GET ") && req.contains("/assigned-sessions") {
                            g.fetch_add(1, AtomicOrdering::Relaxed);
                            // Who is bound is not on the list any more.
                            let is_bound = b.load(AtomicOrdering::Relaxed) > 0;
                            let assigned_json = if is_bound { nobody } else { assigned_json };
                            let resp = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{}",
                                assigned_json.len(), assigned_json
                            );
                            let _ = sock.write_all(resp.as_bytes()).await;
                        } else if req.starts_with("POST ") && req.contains("/bind-provider") {
                            b.fetch_add(1, AtomicOrdering::Relaxed);
                            // Find body after the \r\n\r\n header
                            // separator and stash for the test to read.
                            if let Some(idx) = req.find("\r\n\r\n") {
                                *bb.lock().unwrap() = Some(req[idx + 4..].to_string());
                            }
                            let _ = sock
                                .write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 18\r\n\r\n{\"status\":\"bound\"}")
                                .await;
                        } else {
                            let _ = sock
                                .write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
                                .await;
                        }
                    });
                }
            });
            Self {
                addr,
                get_hits,
                bound_hits,
                bind_hits,
                last_bind_body,
            }
        }
    }

    /// A `Tunnel` that records every upserted peer public key, so the
    /// restart-recovery tests can assert which peers the reconcile pass
    /// re-derived. `provider_public_key` returns a stable sentinel.
    #[derive(Default)]
    struct RecordingTunnel {
        upserts: Arc<Mutex<Vec<String>>>,
        /// The peers that are there now, each with its `allowed_ips`.
        peers: Mutex<BTreeMap<String, Vec<String>>>,
        second_keys: Mutex<BTreeMap<String, Option<SecondKey>>>,
        looks: AtomicUsize,
    }

    const OUR_KEY: &str = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=";
    const THEIR_KEY: &str = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=";

    impl RecordingTunnel {
        fn keys(&self) -> Vec<String> {
            self.peers.lock().unwrap().keys().cloned().collect()
        }
    }

    #[async_trait::async_trait]
    impl Tunnel for RecordingTunnel {
        async fn start(&self) -> Result<(), crate::RoutingError> {
            Ok(())
        }
        async fn stop(&self) -> Result<(), crate::RoutingError> {
            Ok(())
        }
        async fn upsert_peer(&self, peer: WireGuardPeer) -> Result<(), crate::RoutingError> {
            self.upserts.lock().unwrap().push(peer.public_key.clone());
            let mut second_keys = self.second_keys.lock().unwrap();
            second_keys.insert(peer.public_key.clone(), peer.second_key);
            let mut peers = self.peers.lock().unwrap();
            peers.insert(peer.public_key, peer.allowed_ips);
            Ok(())
        }
        fn counts(&self) -> Vec<crate::PeerCount> {
            // Each time something looks, ten bytes more have gone through for everybody.
            let bytes_in = 10 * self.looks.fetch_add(1, AtomicOrdering::Relaxed) as u64;
            let count = |key| crate::PeerCount {
                public_key: key,
                bytes_in,
                bytes_out: 0,
                handshake_age: None,
            };
            self.keys().into_iter().map(count).collect()
        }
        fn retain_peers(&self, keep: &HashSet<String>) {
            self.peers
                .lock()
                .unwrap()
                .retain(|key, _| keep.contains(key));
        }
        fn provider_public_key(&self) -> String {
            OUR_KEY.to_owned()
        }
    }

    /// Helper that serializes the response in the same field shape
    /// the real Go handler emits. `AssignedSessionsResponse` only
    /// derives Deserialize on the production type (we don't ship a
    /// Serializer there to keep the wire surface read-only); the
    /// test FakeVpnSvc needs to encode bodies, so we serialize via
    /// this newtype-wrapped reference.
    impl<'a> serde::Serialize for AssignedSessionsResponseRef<'a> {
        fn serialize<S: serde::Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
            use serde::ser::SerializeStruct;
            let mut st = s.serialize_struct("R", 3)?;
            st.serialize_field("provider_id", &self.0.provider_id)?;
            let sessions: Vec<_> = self
                .0
                .sessions
                .iter()
                .map(|s| WireSession {
                    session_id: &s.session_id,
                    customer_id: &s.customer_id,
                    region: &s.region,
                    current_provider_id: &s.current_provider_id,
                    customer_wg_public_key: &s.customer_wg_public_key,
                    mlkem768_key: &s.mlkem768_key,
                    mlkem768: s.mlkem768,
                })
                .collect();
            st.serialize_field("sessions", &sessions)?;
            st.serialize_field("count", &self.0.count)?;
            st.end()
        }
    }
    struct AssignedSessionsResponseRef<'a>(&'a AssignedSessionsResponse);
    #[derive(Serialize)]
    struct WireSession<'a> {
        session_id: &'a str,
        customer_id: &'a str,
        region: &'a str,
        current_provider_id: &'a str,
        customer_wg_public_key: &'a str,
        mlkem768_key: &'a str,
        mlkem768: Option<bool>,
    }

    fn test_config(base: String) -> PeerBinderConfig {
        PeerBinderConfig {
            provider_id: "11111111-2222-3333-4444-555555555555".into(),
            vpn_svc_base_url: base,
        }
    }

    fn sample_session(session_id: &str, customer_key_b64: &str) -> AssignedSession {
        AssignedSession {
            session_id: session_id.into(),
            customer_id: "cust-aaaa".into(),
            region: "us-east-1".into(),
            current_provider_id: "11111111-2222-3333-4444-555555555555".into(),
            customer_wg_public_key: customer_key_b64.into(),
            customer_inner_cidr: String::new(),
            mlkem768_key: String::new(),
            mlkem768: Some(false),
        }
    }

    #[test]
    fn bind_provider_request_uses_snake_case() {
        let r = BindProviderRequest {
            provider_wg_public_key: "a=".into(),
            provider_id: "p".into(),
            customer_wg_public_key: "c=".into(),
            mlkem768_answer: None,
        };
        let json = serde_json::to_string(&r).unwrap();
        assert_eq!(
            json,
            r#"{"provider_wg_public_key":"a=","provider_id":"p","customer_wg_public_key":"c="}"#
        );
    }

    #[test]
    fn assigned_session_deserializes_from_handler_shape() {
        let wire = r#"{
            "session_id": "s1",
            "customer_id": "c1",
            "region": "us-east-1",
            "current_provider_id": "p1",
            "customer_wg_public_key": "cust=",
            "created_at": "2026-01-01T00:00:00Z"
        }"#;
        let s: AssignedSession = serde_json::from_str(wire).unwrap();
        assert_eq!(s.session_id, "s1");
        assert_eq!(s.customer_wg_public_key, "cust=");
    }

    #[test]
    fn assigned_session_tolerates_missing_customer_key() {
        // vpn-svc returns "" when the customer SDK hasn't bound yet —
        // our `#[serde(default)]` should accept either an empty
        // string in the JSON or an outright omission.
        let wire = r#"{
            "session_id": "s1",
            "customer_id": "c1",
            "region": "us-east-1",
            "current_provider_id": "p1"
        }"#;
        let s: AssignedSession = serde_json::from_str(wire).unwrap();
        assert!(s.customer_wg_public_key.is_empty());
    }

    #[tokio::test]
    async fn bind_session_upserts_peer_and_posts_bind() {
        let session = sample_session("s1", "Y3VzdG9tZXJfd2dfa2V5X2Jhc2U2NA==");
        let srv = FakeVpnSvc::spawn(vec![]).await;
        let cfg = test_config(format!("http://{}", srv.addr));
        let http = reqwest::Client::new();
        let tunnel = NoopTunnel;

        bind_session(&cfg, &http, &tunnel, None, session)
            .await
            .unwrap();

        assert_eq!(srv.bind_hits.load(AtomicOrdering::Relaxed), 1);
        let body = srv.last_bind_body.lock().unwrap().clone().unwrap();
        assert!(body.contains("\"provider_wg_public_key\""));
        // What was bound, so that vpn-svc can refuse it if it is outdated.
        assert!(body.contains(r#""provider_id":"11111111-2222-3333-4444-555555555555""#));
        assert!(body.contains(r#""customer_wg_public_key":"Y3VzdG9tZXJfd2dfa2V5X2Jhc2U2NA==""#));
    }

    #[tokio::test]
    async fn binder_skips_sessions_without_customer_key() {
        let pending = sample_session("s-pending", "");
        let ready = sample_session("s-ready", "Y3VzdG9tZXJfa2V5");
        let srv = FakeVpnSvc::spawn(vec![pending, ready]).await;
        let cfg = test_config(format!("http://{}", srv.addr));
        let http = reqwest::Client::new();
        let (tx, rx) = watch::channel(false);
        let tunnel: Arc<dyn Tunnel> = Arc::new(NoopTunnel);
        let handle = spawn_binder(cfg, http, tunnel, rx);

        // Allow one tick to fire.
        tokio::time::sleep(Duration::from_millis(400)).await;
        // Only the ready one should have produced a bind POST.
        assert_eq!(
            srv.bind_hits.load(AtomicOrdering::Relaxed),
            1,
            "pending session must be skipped"
        );

        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    #[tokio::test]
    async fn binder_dedupes_already_bound_sessions_in_same_tick() {
        // The server-side filter normally excludes bound sessions on
        // the next GET, but a transient coordinator could double-emit
        // within a single tick. `sessions_to_bind` prevents the
        // double-bind.
        let s = sample_session("s1", "Y3VzdF9rZXk=");
        let srv = FakeVpnSvc::spawn(vec![s.clone(), s.clone()]).await;
        let cfg = test_config(format!("http://{}", srv.addr));
        let http = reqwest::Client::new();
        let (tx, rx) = watch::channel(false);
        let tunnel: Arc<dyn Tunnel> = Arc::new(NoopTunnel);
        let handle = spawn_binder(cfg, http, tunnel, rx);

        tokio::time::sleep(Duration::from_millis(400)).await;
        // One tick has fired (POLL_INTERVAL is 5 s): one POST for the two
        // rows.
        assert_eq!(srv.bind_hits.load(AtomicOrdering::Relaxed), 1);

        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    #[test]
    fn a_session_listed_again_is_bound_again() {
        // #816: failover back to us, or a new customer key on the same
        // session. Both come back as the same session id in a later poll.
        let first = sessions_to_bind(vec![sample_session("s1", "a2V5XzE=")]);
        let later = sessions_to_bind(vec![sample_session("s1", "a2V5XzI=")]);
        assert_eq!(first[0].customer_wg_public_key, "a2V5XzE=");
        assert_eq!(later[0].customer_wg_public_key, "a2V5XzI=");
    }

    #[test]
    fn sessions_to_bind_drops_keyless_and_duplicate_rows() {
        let rows = sessions_to_bind(vec![
            sample_session("s1", ""),
            sample_session("s2", "a2V5XzI="),
            sample_session("s2", "a2V5XzI="),
            sample_session("s3", "a2V5XzM="),
        ]);
        let ids: Vec<_> = rows.iter().map(|s| s.session_id.as_str()).collect();
        assert_eq!(ids, ["s2", "s3"]);
    }

    #[test]
    fn failed_reconcile_is_retried_at_the_poll_cadence() {
        assert_eq!(next_reconcile_in(true), RECONCILE_INTERVAL);
        assert_eq!(next_reconcile_in(false), POLL_INTERVAL);
    }

    #[tokio::test]
    async fn binder_survives_vpn_svc_down() {
        // Point at a closed port — the loop must keep ticking.
        let cfg = test_config("http://127.0.0.1:1".into());
        let http = reqwest::Client::new();
        let (tx, rx) = watch::channel(false);
        let tunnel: Arc<dyn Tunnel> = Arc::new(NoopTunnel);
        let handle = spawn_binder(cfg, http, tunnel, rx);

        tokio::time::sleep(Duration::from_millis(800)).await;
        assert!(
            !handle.is_finished(),
            "task must keep running through HTTP failures"
        );

        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    // ── #788 restart-recovery (reconcile) tests ─────────────────────────

    #[tokio::test]
    async fn reconcile_upserts_every_bound_peer_without_posting_bind() {
        // The restart-recovery pass must re-derive ALL bound peers into the
        // tunnel, and must NOT POST /bind-provider (those sessions are
        // already bound; re-POSTing would be wasted work / could churn).
        let bound = vec![
            sample_session("s1", "Y3VzdF9rZXlfMQ=="),
            sample_session("s2", "Y3VzdF9rZXlfMg=="),
        ];
        let srv = FakeVpnSvc::spawn_with_bound(vec![], bound).await;
        let http = reqwest::Client::new();
        let tunnel = RecordingTunnel::default();
        let upserts = tunnel.upserts.clone();

        let bound_url = format!(
            "http://{}/v1/vpn/providers/{}/bound-sessions",
            srv.addr, "11111111-2222-3333-4444-555555555555"
        );
        let (n, _) = reconcile_bound_peers(
            &http,
            &bound_url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .expect("reconcile must succeed");

        assert_eq!(n, 2, "both bound peers must be re-derived");
        let keys = upserts.lock().unwrap().clone();
        assert!(keys.contains(&"Y3VzdF9rZXlfMQ==".to_string()));
        assert!(keys.contains(&"Y3VzdF9rZXlfMg==".to_string()));
        // CRITICAL: recovery does not bind-provider.
        assert_eq!(
            srv.bind_hits.load(AtomicOrdering::Relaxed),
            0,
            "reconcile must NOT POST /bind-provider"
        );
    }

    #[tokio::test]
    async fn reconcile_skips_rows_with_empty_customer_key() {
        // Defensive: even if the server returned an empty-key row, the
        // reconcile pass must skip it (nothing to upsert) and count only the
        // real peers.
        let bound = vec![
            sample_session("s-empty", ""),
            sample_session("s-real", "cmVhbF9rZXk="),
        ];
        let srv = FakeVpnSvc::spawn_with_bound(vec![], bound).await;
        let http = reqwest::Client::new();
        let tunnel = RecordingTunnel::default();
        let upserts = tunnel.upserts.clone();

        let bound_url = format!(
            "http://{}/v1/vpn/providers/{}/bound-sessions",
            srv.addr, "11111111-2222-3333-4444-555555555555"
        );
        let (n, _) = reconcile_bound_peers(
            &http,
            &bound_url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();

        assert_eq!(n, 1, "only the keyed row is upserted");
        let keys = upserts.lock().unwrap().clone();
        assert_eq!(keys, vec!["cmVhbF9rZXk=".to_string()]);
    }

    /// The report of one pass, as (connection, bytes).
    async fn told(
        ledger: &mut Ledger,
        tunnel: &RecordingTunnel,
        rows: &[(&str, &str)],
    ) -> Vec<(String, u64)> {
        let rows = rows
            .iter()
            .map(|(id, key)| sample_session(id, key))
            .collect();
        let srv = FakeVpnSvc::spawn_with_bound(vec![], rows).await;
        let url = format!("http://{}/v1/vpn/providers/p/bound-sessions", srv.addr);
        let pass = reconcile_bound_peers(
            &reqwest::Client::new(),
            &url,
            tunnel,
            ledger,
            &mut SecondKeys::default(),
        )
        .await;
        let mut told: Vec<_> = (pass.unwrap().1.sessions.into_iter())
            .map(|t| (t.session_id, t.bytes_in))
            .collect();
        told.sort();
        told
    }

    #[tokio::test]
    async fn each_pass_tells_how_much_went_through_for_whom() {
        let (mut ledger, tunnel) = (Ledger::default(), RecordingTunnel::default());
        let line = |id: &str, n| (id.to_owned(), n);
        // The tunnel says 0, 10, 20, 30 at each look, and each pass looks before and after.
        let ann = ("first", "ann");
        assert_eq!(
            told(&mut ledger, &tunnel, &[ann]).await,
            [line("first", 10)]
        );
        // Of two connections with one key the newer one has it.
        let rows = [ann, ("second", "ann"), ("other", "ben")];
        let want = [line("first", 20), line("other", 30), line("second", 10)];
        assert_eq!(told(&mut ledger, &tunnel, &rows).await, want);
        ledger.arrived();
        // Everybody has ended: once more their last numbers, and the tunnel forgets them.
        let want = [line("other", 50), line("second", 30)];
        assert_eq!(told(&mut ledger, &tunnel, &[]).await, want);
        assert!(tunnel.keys().is_empty());
        ledger.arrived();
        assert!(told(&mut ledger, &tunnel, &[]).await.is_empty());
    }

    /// Answers every request with this status and body.
    async fn answering(status: &'static str, body: String) -> String {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}/bound-sessions", listener.local_addr().unwrap());
        tokio::spawn(async move {
            while let Ok((mut sock, _)) = listener.accept().await {
                let _ = sock.read(&mut [0u8; 4096]).await;
                let len = body.len();
                let head = format!("HTTP/1.1 {status}\r\nContent-Length: {len}\r\n\r\n");
                let _ = sock.write_all((head + &body).as_bytes()).await;
            }
        });
        url
    }

    /// `(key, address)` of each session.
    fn sessions(count: usize, rows: &[(&str, &str)]) -> String {
        let row = |(key, address): &(&str, &str)| {
            serde_json::json!({
                "session_id": key, "customer_id": "c", "region": "r", "current_provider_id": "p",
                "customer_wg_public_key": key, "customer_inner_cidr": address,
            })
        };
        let rows: Vec<_> = rows.iter().map(row).collect();
        serde_json::json!({"provider_id": "p", "sessions": rows, "count": count}).to_string()
    }

    #[tokio::test]
    async fn reconcile_removes_the_peers_of_ended_sessions() {
        let http = reqwest::Client::new();
        let tunnel = RecordingTunnel::default();
        // "a" has a session of the app, "b" one of the CLI, which has no
        // address, and "c" two, one of them with another spelling.
        let rows = [("a", "10.66.42.3/32"), ("b", ""), ("c", ""), (" c", "")];
        let url = answering("200 OK", sessions(4, &rows)).await;
        reconcile_bound_peers(
            &http,
            &url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();
        assert_eq!(tunnel.keys(), ["a", "b", "c"]);
        assert_eq!(tunnel.peers.lock().unwrap()["a"], ["10.66.42.3/32"]);
        assert!(tunnel.peers.lock().unwrap()["b"].is_empty());

        // "a" has ended, "b" has a new key, "c" has one session left.
        let url = answering("200 OK", sessions(2, &[("b2", ""), ("c", "")])).await;
        reconcile_bound_peers(
            &http,
            &url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();
        assert_eq!(tunnel.keys(), ["b2", "c"]);

        let url = answering("200 OK", sessions(0, &[])).await;
        reconcile_bound_peers(
            &http,
            &url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();
        assert!(tunnel.keys().is_empty());
    }

    #[tokio::test]
    async fn an_answer_that_is_not_complete_removes_nobody() {
        let http = reqwest::Client::new();
        let tunnel = RecordingTunnel::default();
        let url = answering("200 OK", sessions(2, &[("a", ""), ("b", "")])).await;
        reconcile_bound_peers(
            &http,
            &url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();
        for (status, body) in [
            ("500 Internal Server Error", sessions(0, &[])),
            ("404 Not Found", String::new()),
            ("200 OK", String::new()),
            ("200 OK", "{}".into()),
            (
                "200 OK",
                r#"{"provider_id":"p","sessions":null,"count":0}"#.into(),
            ),
            ("200 OK", sessions(2, &[])),
            ("200 OK", sessions(2, &[("a", "")])),
            ("200 OK", sessions(0, &[("a", "")])),
        ] {
            let url = answering(status, body.clone()).await;
            let result = reconcile_bound_peers(
                &http,
                &url,
                &tunnel,
                &mut Ledger::default(),
                &mut SecondKeys::default(),
            )
            .await;
            assert!(result.is_err(), "{status} {body}");
            assert_eq!(tunnel.keys(), ["a", "b"], "{status} {body}");
        }
    }

    #[tokio::test]
    async fn reconcile_propagates_http_failure() {
        // A closed port must surface as an error (the loop logs + retries),
        // not a silent success.
        let http = reqwest::Client::new();
        let tunnel = RecordingTunnel::default();
        let bound_url = "http://127.0.0.1:1/v1/vpn/providers/p/bound-sessions";
        let err = reconcile_bound_peers(
            &http,
            bound_url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .expect_err("closed port must error");
        // Any send-side error variant is acceptable; just assert it failed.
        let _ = err;
        assert!(tunnel.upserts.lock().unwrap().is_empty());
    }

    #[tokio::test]
    async fn binder_runs_reconcile_immediately_on_startup() {
        // The whole point of #788: a freshly-(re)started binder must hit
        // /bound-sessions on its FIRST iteration (interval fires immediately)
        // and re-upsert the previously-bound peers — without waiting a full
        // RECONCILE_INTERVAL and without any /assigned-sessions row.
        let bound = vec![sample_session("s-live", "bGl2ZV9wZWVyX2tleQ==")];
        let srv = FakeVpnSvc::spawn_with_bound(vec![], bound).await;
        let cfg = test_config(format!("http://{}", srv.addr));
        let http = reqwest::Client::new();
        let (tx, rx) = watch::channel(false);
        let tunnel_concrete = Arc::new(RecordingTunnel::default());
        let upserts = tunnel_concrete.upserts.clone();
        let tunnel: Arc<dyn Tunnel> = tunnel_concrete;
        let handle = spawn_binder(cfg, http, tunnel, rx);

        // Give the first (immediate) reconcile tick time to complete a round
        // trip. RECONCILE_INTERVAL is 60s, so anything we observe inside a
        // few hundred ms came from the startup pass, not a later tick.
        tokio::time::sleep(Duration::from_millis(500)).await;

        assert!(
            srv.bound_hits.load(AtomicOrdering::Relaxed) >= 1,
            "binder must GET /bound-sessions immediately on startup"
        );
        assert!(
            upserts
                .lock()
                .unwrap()
                .contains(&"bGl2ZV9wZWVyX2tleQ==".to_string()),
            "the previously-bound peer must be re-upserted on startup recovery"
        );
        // And it must NOT have churned the session with a bind POST.
        assert_eq!(
            srv.bind_hits.load(AtomicOrdering::Relaxed),
            0,
            "startup recovery must not POST /bind-provider"
        );

        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    // ── The second key (ADR 0025) ───────────────────────────────────────

    /// A vpn-svc that lists one new phone. When `refuses` is set the phone has gone on without a second key before the
    /// answer came: it is refused, and the question is gone from the list. Sends each body of a bind.
    async fn one_phone(
        ask: String,
        refuses: bool,
    ) -> (String, tokio::sync::mpsc::UnboundedReceiver<String>) {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let (told, binds) = tokio::sync::mpsc::unbounded_channel();
        tokio::spawn(async move {
            let (mut ask, mut is_bound) = (ask, false);
            while let Ok((mut socket, _)) = listener.accept().await {
                let (mut all, mut buf) = (String::new(), [0u8; 8192]);
                loop {
                    let n = socket.read(&mut buf).await.unwrap_or(0);
                    all += &String::from_utf8_lossy(&buf[..n]);
                    let is_whole =
                        |(_, body): (&str, &str)| all.starts_with("GET") || body.ends_with('}');
                    if n == 0 || all.split_once("\r\n\r\n").is_some_and(is_whole) {
                        break;
                    }
                }
                let mut status = "200 OK";
                let mut row = serde_json::json!({"session_id": "s1", "customer_id": "c", "region": "r",
                    "current_provider_id": "p", "customer_wg_public_key": THEIR_KEY, "mlkem768_key": ask});
                if all.contains("/bind-provider") {
                    let body = all.split_once("\r\n\r\n").unwrap().1.to_owned();
                    is_bound = !(refuses && body.contains("mlkem768_answer"));
                    if !is_bound {
                        (status, ask) = ("404 Not Found", String::new());
                    }
                    let _ = told.send(body);
                } else if is_bound || all.contains("/bound-sessions") {
                    row = serde_json::Value::Null;
                }
                let rows: Vec<_> = [row].into_iter().filter(|r| !r.is_null()).collect();
                let body =
                    serde_json::json!({"provider_id": "p", "count": rows.len(), "sessions": rows})
                        .to_string();
                let head = format!(
                    "HTTP/1.1 {status}\r\nConnection: close\r\nContent-Length: {}\r\n\r\n",
                    body.len()
                );
                let _ = socket.write_all((head + &body).as_bytes()).await;
            }
        });
        (base, binds)
    }

    #[tokio::test]
    async fn a_phone_that_asks_for_a_second_key_gets_one() {
        let phone = crate::second_key::tests::Phone::new(3);
        let (base, mut binds) = one_phone(phone.ask(), false).await;
        let tunnel = Arc::new(RecordingTunnel::default());
        let (tx, rx) = watch::channel(false);
        let handle = spawn_binder(
            test_config(base),
            reqwest::Client::new(),
            tunnel.clone(),
            rx,
        );
        let body = tokio::time::timeout(Duration::from_secs(3), binds.recv())
            .await
            .unwrap()
            .unwrap();
        let body: serde_json::Value = serde_json::from_str(&body).unwrap();
        let key = phone.open(
            body["mlkem768_answer"].as_str().unwrap(),
            OUR_KEY,
            THEIR_KEY,
        );
        assert_eq!(tunnel.second_keys.lock().unwrap()[THEIR_KEY], Some(key));
        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    /// Our server lets a phone wait for its answer only while somebody asks for it.
    #[tokio::test]
    async fn after_a_phone_the_next_one_need_not_wait() {
        let srv = FakeVpnSvc::spawn(vec![sample_session("s1", THEIR_KEY)]).await;
        let (tx, rx) = watch::channel(false);
        let config = test_config(format!("http://{}", srv.addr));
        let tunnel = Arc::new(RecordingTunnel::default());
        let handle = spawn_binder(config, reqwest::Client::new(), tunnel, rx);
        tokio::time::sleep(Duration::from_secs(2)).await;
        let asked = srv.get_hits.load(AtomicOrdering::Relaxed);
        assert_eq!(
            asked, 2,
            "at once after the first, and then at the usual pace: s1 is not new any more"
        );
        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    #[tokio::test]
    async fn an_answer_that_comes_too_late_gives_way_at_once() {
        let phone = crate::second_key::tests::Phone::new(3);
        let (base, mut binds) = one_phone(phone.ask(), true).await;
        let tunnel = Arc::new(RecordingTunnel::default());
        let (tx, rx) = watch::channel(false);
        let handle = spawn_binder(
            test_config(base),
            reqwest::Client::new(),
            tunnel.clone(),
            rx,
        );
        let mut next = async || {
            tokio::time::timeout(Duration::from_secs(3), binds.recv())
                .await
                .unwrap()
                .unwrap()
        };
        assert!(next().await.contains("mlkem768_answer"));
        assert!(
            !next().await.contains("mlkem768_answer"),
            "long before the next poll"
        );
        assert_eq!(tunnel.second_keys.lock().unwrap()[THEIR_KEY], None);
        tx.send(true).unwrap();
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    #[tokio::test]
    async fn after_a_start_nobody_is_let_in_without_the_second_key_of_before() {
        let mut row = sample_session("s1", THEIR_KEY);
        row.mlkem768 = Some(true);
        let srv =
            FakeVpnSvc::spawn_with_bound(vec![], vec![row, sample_session("s2", OUR_KEY)]).await;
        let url = format!("http://{}/v1/vpn/providers/p/bound-sessions", srv.addr);
        let tunnel = RecordingTunnel::default();
        let (n, _) = reconcile_bound_peers(
            &reqwest::Client::new(),
            &url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();
        assert_eq!((n, tunnel.keys()), (1, vec![OUR_KEY.to_owned()]));
    }

    /// Somebody else has asked for a connection in the name of a phone. After a start the second key of that one is not
    /// known here, and the phone gets in by its own all the same.
    #[tokio::test]
    async fn after_a_start_the_row_of_a_stranger_keeps_nobody_out() {
        let mut row = sample_session("a stranger s, and newer", OUR_KEY);
        row.mlkem768 = Some(true);
        let srv =
            FakeVpnSvc::spawn_with_bound(vec![], vec![sample_session("s1", OUR_KEY), row]).await;
        let url = format!("http://{}/v1/vpn/providers/p/bound-sessions", srv.addr);
        let tunnel = RecordingTunnel::default();
        let (n, _) = reconcile_bound_peers(
            &reqwest::Client::new(),
            &url,
            &tunnel,
            &mut Ledger::default(),
            &mut SecondKeys::default(),
        )
        .await
        .unwrap();
        assert_eq!((n, tunnel.keys()), (1, vec![OUR_KEY.to_owned()]));
        assert_eq!(tunnel.second_keys.lock().unwrap()[OUR_KEY], None);
    }
}
