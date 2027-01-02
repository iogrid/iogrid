//! UI bridge — localhost HTTP + SSE API the web management plane talks to.
//!
//! Endpoints (per docs/TECH.md §IPC):
//!  * `GET  /state`          — current supervisor state + active count + earnings today.
//!  * `GET  /audit/stream`   — Server-Sent Events stream of every audit-log line.
//!  * `GET  /audit/filters`  — active anti-abuse filter ruleset (for provider audit).
//!  * `POST /config`         — replace the daemon's runtime config (JSON body).
//!  * `POST /update`         — the owner takes the new version that is there.
//!  * `POST /free`           — the installer wants to change the program: nobody new comes for
//!    some minutes, and the answer says what still runs.
//!  * `GET  /earnings`       — today / this-week / this-month earnings summary.
//!  * `POST /pair`           — one-time pairing token submission.
//!  * `GET  /healthz`        — liveness probe (used by installers).
//!  * `GET  /connect`        — the way back from the website, see [`door`]. Only where the
//!    program has a [`Door`].
//!  * `GET  /services`       — what the owner lets this Mac do, see [`services`]. Only where the
//!    program has it.
//!
//! Binds to `127.0.0.1:7777` by default (loopback only). The pairing
//! endpoint enforces a one-shot token; every subsequent call to a
//! protected route (`/state`, `/config`, `/update`, `/free`, `/earnings`,
//! `/audit/*`) requires `Authorization: Bearer <token>` where
//! `<token>` is the pairing-derived bearer the supervisor generates +
//! persists at pair time. Pre-pair the layer is pass-through (the
//! daemon has no identity to bind requests to yet). `/healthz` and
//! `/pair` are mounted OUTSIDE the auth layer so the liveness probe
//! + the bootstrap pair flow always work. Enforcement landed via
//!   iogrid#438 (follow-up to EPIC #309).

#![forbid(unsafe_code)]
#![deny(missing_docs)]

pub mod door;
pub mod services;

use std::convert::Infallible;
use std::sync::Arc;
use std::time::Duration;

use axum::extract::{Request, State};
use axum::http::{HeaderMap, StatusCode};
use axum::middleware::{self, Next};
use axum::response::sse::{Event, KeepAlive, Sse};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post};
use axum::Json;
use axum::Router;
use chrono::Utc;
use futures::stream::Stream;
use iogrid_anti_abuse::{Filter, InMemoryFilter, RulesetSnapshot};
use iogrid_scheduler::SchedulerHandle;
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use tokio::sync::broadcast;

pub use door::Door;
pub use services::Services;

/// One audit-stream event.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AuditEvent {
    /// RFC3339 timestamp.
    pub ts: String,
    /// Event kind, e.g. "bandwidth.batch", "filter.block", "workload.dispatched".
    pub kind: String,
    /// Free-form message.
    pub msg: String,
    /// Optional bytes-in counter for this event.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub bytes_in: Option<u64>,
    /// Optional bytes-out counter.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub bytes_out: Option<u64>,
}

impl AuditEvent {
    /// Build a new event with `now()`.
    pub fn now(kind: impl Into<String>, msg: impl Into<String>) -> Self {
        Self {
            ts: Utc::now().to_rfc3339(),
            kind: kind.into(),
            msg: msg.into(),
            bytes_in: None,
            bytes_out: None,
        }
    }
}

/// Public daemon state surfaced over the UI bridge.
#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct DaemonStateView {
    /// One of `"starting" | "connected" | "active" | "paused" | "faulted"`.
    pub state: String,
    /// Pause reason if state is paused.
    pub pause_reason: Option<String>,
    /// See [`iogrid_scheduler::SchedulerHandle::wanted_back`]: open phones close then.
    #[serde(default)]
    pub wanted_back: bool,
    /// Daemon version (`CARGO_PKG_VERSION`).
    pub version: String,
    /// The identity this process runs with; empty while it is not paired.
    #[serde(default)]
    pub provider_id: String,
    /// Coordinator URL the daemon is paired with.
    pub coordinator_url: String,
    /// Whether this Mac builds iOS apps now, and if not, why. Empty where that
    /// is no question.
    #[serde(default)]
    pub ios_builds: String,
    /// Whether customers' programs run here now, and if not, why. Empty without the owner's yes.
    #[serde(default)]
    pub programs: String,
    /// What runs here for customers now and since when, never whose. Empty: nothing.
    #[serde(default)]
    pub here: String,
    /// Whether people at the VPN may go out through this home now, how many are here, and why not if not. Empty
    /// without the owner's yes.
    #[serde(default)]
    pub sharing: String,
    /// A line about a newer version, if one is meant for this machine.
    #[serde(default)]
    pub update: String,
    /// Number of workloads currently running.
    pub active_workloads: u32,
    /// Earnings today (micro-USD, integer to avoid float drift).
    pub earnings_today_micros: u64,
    /// Current cumulative bandwidth used this billing window (bytes).
    pub bandwidth_used_bytes_month: u64,
    /// Current CPU%.
    pub cpu_pct: u8,
    /// Current memory%.
    pub memory_pct: u8,
    /// Current idle seconds.
    pub idle_secs: u64,
}

/// Earnings summary view.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct EarningsView {
    /// Today (micro-USD).
    pub today_micros: u64,
    /// This week (micro-USD).
    pub week_micros: u64,
    /// This month (micro-USD).
    pub month_micros: u64,
    /// Pending payout (settles next 1st of the month).
    pub pending_micros: u64,
}

/// Inbound config-replace payload.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ConfigUpdate {
    /// New bandwidth cap.
    pub bandwidth_cap_gb: Option<u64>,
    /// New CPU cap.
    pub cpu_cap_pct: Option<u8>,
    /// New memory cap.
    pub memory_cap_pct: Option<u8>,
    /// Idle-only toggle.
    pub idle_only: Option<bool>,
    /// Idle threshold in seconds.
    pub idle_threshold_secs: Option<u64>,
    /// Manual pause toggle.
    pub manual_pause: Option<bool>,
}

/// One-shot pairing payload — provider feeds the token from the onboarding
/// flow into the daemon.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PairRequest {
    /// One-time pairing token displayed in the web UI.
    pub pairing_token: String,
    /// Optional override of the coordinator URL (defaults to
    /// `https://api.iogrid.org:443`).
    pub coordinator_url: Option<String>,
}

/// Pairing response.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct PairResponse {
    /// Provider id the coordinator assigned.
    pub provider_id: String,
    /// "paired" / "already_paired" / "error".
    pub status: String,
    /// Free-form detail.
    pub message: String,
    /// Pairing-derived bearer token (#438). Empty on `status == "error"`
    /// or on legacy daemons that didn't generate one. Web stores this
    /// locally + sends it as `Authorization: Bearer <token>` on every
    /// subsequent loopback call (`/state`, `/config`, `/earnings`,
    /// `/audit/*`). See the BridgeState doc block
    /// for the enforcement contract.
    ///
    /// `serde` skips the field if empty so existing web clients that
    /// don't yet read it don't break on a missing key.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub bearer_token: String,
}

/// Snapshot of the active filter ruleset for the audit endpoint.
pub type FilterRulesetView = RulesetSnapshot;

/// Whether nobody works here, and nobody new comes for some minutes.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Free {
    /// The program can be changed now, and no customer loses his work.
    pub free: bool,
    /// What still runs, as in [`DaemonStateView::here`]. Empty and not free: a moment longer.
    pub here: String,
}

/// Names of services, and whether each of them is on.
pub type DoesFn = Arc<dyn Fn() -> serde_json::Value + Send + Sync>;

/// Shared bridge state.
#[derive(Clone)]
pub struct BridgeState {
    /// Current daemon view (mutable).
    pub view: Arc<Mutex<DaemonStateView>>,
    /// Earnings ledger.
    pub earnings: Arc<Mutex<EarningsView>>,
    /// Audit-event broadcast channel — handlers can subscribe.
    pub audit_tx: broadcast::Sender<AuditEvent>,
    /// Scheduler handle (config-write side of POST /config).
    pub scheduler: Option<SchedulerHandle>,
    /// Anti-abuse filter (audit/filters source).
    pub filter: Option<Arc<InMemoryFilter>>,
    /// Pairing handler — the supervisor wires this in. When `None`, POST
    /// /pair returns 503 (daemon not ready for pairing).
    pub pair_handler: Option<Arc<dyn PairHandler>>,
    /// Lets the browser of this machine connect it. When `None`, there is no such page.
    pub door: Option<Arc<dyn Door>>,
    /// What this Mac does, for its owner. When `None`, there is no such page.
    pub services: Option<Arc<dyn Services>>,
    /// The owner says yes to a new version, and reads the answer. When `None`, POST /update
    /// returns 503.
    pub update: Option<Arc<dyn Fn() -> String + Send + Sync>>,
    /// See [`DaemonStateView::here`]. When `None`, nothing works here for others.
    pub here: Option<Arc<dyn Fn() -> String + Send + Sync>>,
    /// Nobody new comes for some minutes. When `None`, POST /free returns 503.
    pub free: Option<Arc<dyn Fn() -> Free + Send + Sync>>,
    /// What this machine does for others, for everybody who works at it. When `None`, there is no such address.
    pub does: Option<DoesFn>,
    /// Pairing-derived bearer token (#438). When `Some(token)`, every
    /// protected route (`/state`, `/config`, `/earnings`, `/audit/*`)
    /// requires `Authorization: Bearer <token>` and
    /// returns 401 otherwise. When `None`, requests pass through
    /// unauthenticated — the pre-pair state, while the daemon has no
    /// identity to bind requests to.
    ///
    /// The supervisor is responsible for generating + persisting the
    /// token at pair time (alongside the mTLS identity bundle) and
    /// re-injecting it on daemon start via
    /// [`BridgeState::with_bearer_token`]. The web management plane
    /// reads it from the pair response and caches it locally.
    ///
    /// `parking_lot::Mutex` here (over `Arc`) so the supervisor can
    /// flip it from `None` → `Some(token)` post-pair without rebuilding
    /// the whole state.
    pub bearer_token: Arc<Mutex<Option<String>>>,
}

impl Default for BridgeState {
    fn default() -> Self {
        let (audit_tx, _) = broadcast::channel(256);
        Self {
            view: Arc::new(Mutex::new(DaemonStateView::default())),
            earnings: Arc::new(Mutex::new(EarningsView::default())),
            audit_tx,
            scheduler: None,
            filter: None,
            pair_handler: None,
            door: None,
            services: None,
            update: None,
            here: None,
            free: None,
            does: None,
            bearer_token: Arc::new(Mutex::new(None)),
        }
    }
}

impl BridgeState {
    /// New bridge state, owning the supplied view.
    pub fn new(view: DaemonStateView) -> Self {
        let s = Self::default();
        *s.view.lock() = view;
        s
    }
    /// Read-only snapshot of the public view.
    pub fn snapshot(&self) -> DaemonStateView {
        self.view.lock().clone()
    }
    /// Replace the snapshot.
    pub fn set(&self, view: DaemonStateView) {
        *self.view.lock() = view;
    }
    /// Publish an audit event.
    pub fn publish_audit(&self, ev: AuditEvent) {
        let _ = self.audit_tx.send(ev);
    }
    /// Wire in the scheduler handle.
    pub fn with_scheduler(mut self, sched: SchedulerHandle) -> Self {
        self.scheduler = Some(sched);
        self
    }
    /// Wire in the filter.
    pub fn with_filter(mut self, f: Arc<InMemoryFilter>) -> Self {
        self.filter = Some(f);
        self
    }
    /// Wire in the pair handler.
    pub fn with_pair_handler(mut self, h: Arc<dyn PairHandler>) -> Self {
        self.pair_handler = Some(h);
        self
    }
    /// Replace the earnings ledger.
    pub fn set_earnings(&self, e: EarningsView) {
        *self.earnings.lock() = e;
    }
    /// Wire in the pairing-derived bearer token (#438). Pass `Some(token)`
    /// to turn on enforcement (every protected route requires
    /// `Authorization: Bearer <token>`), `None` to clear it (re-enables
    /// pre-pair anonymous access).
    pub fn with_bearer_token(self, token: Option<String>) -> Self {
        *self.bearer_token.lock() = token;
        self
    }
    /// Mutate the bearer token in place — used by the supervisor when
    /// the pair flow completes mid-session and the daemon should start
    /// enforcing without a restart. Pass `Some(token)` to turn on
    /// enforcement, `None` to clear.
    pub fn set_bearer_token(&self, token: Option<String>) {
        *self.bearer_token.lock() = token;
    }
    /// Read-only snapshot of the current bearer token. Returns a clone
    /// of the string so callers can drop the lock immediately.
    pub fn bearer_snapshot(&self) -> Option<String> {
        self.bearer_token.lock().clone()
    }
    /// Generate a fresh random bearer token. Two UUID-v4 values
    /// concatenated give 256 bits of entropy — comfortably above the
    /// 128-bit floor for an opaque bearer. Hex-encoded for ergonomics
    /// (drop-in for `Authorization: Bearer <hex>`).
    pub fn generate_bearer() -> String {
        let a = uuid::Uuid::new_v4().simple().to_string();
        let b = uuid::Uuid::new_v4().simple().to_string();
        format!("{a}{b}")
    }
}

/// Pairing handler trait — the supervisor implements this to bridge the
/// HTTP POST /pair call to the transport's `PairingClient`.
#[async_trait::async_trait]
pub trait PairHandler: Send + Sync {
    /// Perform the pair RPC + persist the returned identity bundle.
    async fn pair(&self, req: PairRequest) -> Result<PairResponse, String>;
}

/// Bearer-auth middleware (#438). Pulls the current token snapshot
/// from `BridgeState` on every request:
///   * `None`  → pre-pair, pass-through (no enforcement yet).
///   * `Some(token)` → require `Authorization: Bearer <token>`; reject
///     with 401 + a stable JSON body otherwise.
///
/// `/healthz` and `/pair` are mounted OUTSIDE this layer (the supervisor
/// liveness probe + the bootstrap pair flow must reach the daemon
/// without a token).
async fn require_bearer(State(state): State<BridgeState>, req: Request, next: Next) -> Response {
    let Some(expected) = state.bearer_snapshot() else {
        // Pre-pair: enforcement disabled.
        return next.run(req).await;
    };
    if bearer_matches(req.headers(), &expected) {
        return next.run(req).await;
    }
    (
        StatusCode::UNAUTHORIZED,
        Json(serde_json::json!({
            "code": "unauthorized",
            "message": "Authorization: Bearer <pairing-derived token> required",
        })),
    )
        .into_response()
}

fn bearer_matches(headers: &HeaderMap, expected: &str) -> bool {
    headers
        .get(axum::http::header::AUTHORIZATION)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.strip_prefix("Bearer "))
        .map(|tok| constant_time_eq(tok, expected))
        .unwrap_or(false)
}

/// Constant-time string compare so a bearer-validation timing-side-
/// channel doesn't leak the token byte-by-byte. The loop walks the
/// longer of the two strings to keep the timing independent of where
/// the mismatch first occurs.
pub fn constant_time_eq(a: &str, b: &str) -> bool {
    let a = a.as_bytes();
    let b = b.as_bytes();
    let max = a.len().max(b.len());
    let mut diff: u8 = (a.len() ^ b.len()) as u8;
    for i in 0..max {
        let ai = *a.get(i).unwrap_or(&0);
        let bi = *b.get(i).unwrap_or(&0);
        diff |= ai ^ bi;
    }
    diff == 0
}

/// Build the axum router.
pub fn router(state: BridgeState) -> Router {
    // Protected routes — bearer-auth middleware applied. The supervisor
    // generates + persists the token on pair; pre-pair the layer is
    // pass-through. Any new route that handles per-user data MUST be
    // added here, NOT to the unprotected branch below.
    let protected = Router::new()
        .route("/state", get(get_state))
        .route("/audit/stream", get(get_audit_stream))
        .route("/audit/filters", get(get_audit_filters))
        .route("/config", post(post_config))
        .route("/update", post(post_update))
        .route("/free", post(post_free))
        .route("/earnings", get(get_earnings))
        .layer(middleware::from_fn_with_state(
            state.clone(),
            require_bearer,
        ));

    // Unprotected routes — `/healthz` for liveness probes, `/pair` for
    // the bootstrap flow that produces the bearer in the first place.
    let unprotected = Router::new()
        .route("/healthz", get(get_healthz))
        .route("/pair", post(post_pair));

    Router::new()
        .merge(protected)
        .merge(unprotected)
        .with_state(state)
}

/// Serve on `listener`. Loops until the task is dropped.
pub async fn serve(listener: tokio::net::TcpListener, state: BridgeState) -> std::io::Result<()> {
    let address = listener.local_addr()?;
    tracing::info!(addr = ?address, "ui bridge listening");
    let mut routes = router(state.clone());
    if let Some(door) = state.door {
        routes = routes.merge(door::router(door, &address.to_string()));
    }
    if let Some(services) = state.services {
        routes = routes.merge(services::router(services, &address.to_string()));
    }
    if let Some(does) = state.does {
        let own = address.to_string();
        let say = move |headers: HeaderMap| std::future::ready(get_does(&headers, &own, &does));
        routes = routes.route("/does", get(say));
    }
    let routes = routes.into_make_service_with_connect_info::<std::net::SocketAddr>();
    axum::serve(listener, routes)
        .await
        .map_err(std::io::Error::other)
}

/// For programs of this machine. A page of the internet that lets its name lead here reads nothing.
fn get_does(headers: &HeaderMap, address: &str, does: &DoesFn) -> Response {
    if !door::is(headers, axum::http::header::HOST, address) {
        return door::nothing();
    }
    door::answer(StatusCode::OK, "application/json", does().to_string())
}

async fn get_healthz() -> Json<serde_json::Value> {
    Json(serde_json::json!({"ok": true, "version": env!("CARGO_PKG_VERSION")}))
}

async fn get_state(State(state): State<BridgeState>) -> Json<DaemonStateView> {
    let mut v = state.snapshot();
    // Decorate with live scheduler signals if wired.
    if let Some(sched) = &state.scheduler {
        let st = sched.refresh();
        let sensors = sched.sensors();
        v.cpu_pct = sensors.cpu_used_pct;
        v.memory_pct = sensors.memory_used_pct;
        v.idle_secs = sensors.idle_secs;
        v.bandwidth_used_bytes_month = sensors.bandwidth_used_bytes;
        v.state = match &st {
            iogrid_scheduler::State::Active => "active".into(),
            iogrid_scheduler::State::Paused(_) => "paused".into(),
        };
        v.pause_reason = match st {
            iogrid_scheduler::State::Paused(r) => Some(r.slug().to_string()),
            _ => None,
        };
        v.wanted_back = sched.wanted_back();
    }
    if let Some(here) = &state.here {
        v.here = here();
    }
    Json(v)
}

async fn get_audit_stream(
    State(state): State<BridgeState>,
) -> Sse<impl Stream<Item = Result<Event, Infallible>>> {
    use futures::StreamExt;
    use tokio_stream::wrappers::BroadcastStream;
    // Emit a synthetic "connected" event so curl --no-buffer immediately
    // sees something.
    let _ = state
        .audit_tx
        .send(AuditEvent::now("connected", "audit stream attached"));
    let rx = state.audit_tx.subscribe();
    let stream = BroadcastStream::new(rx).map(|res| {
        let ev = match res {
            Ok(ev) => ev,
            Err(_) => AuditEvent::now("lag", "audit consumer lagged"),
        };
        let data = serde_json::to_string(&ev).unwrap_or_default();
        Ok::<_, Infallible>(Event::default().event(ev.kind.clone()).data(data))
    });
    Sse::new(stream).keep_alive(KeepAlive::new().interval(Duration::from_secs(15)))
}

async fn get_audit_filters(State(state): State<BridgeState>) -> Json<FilterRulesetView> {
    let snap = state
        .filter
        .as_deref()
        .map(|f| f.ruleset_snapshot())
        .unwrap_or_default();
    Json(snap)
}

async fn post_config(
    State(state): State<BridgeState>,
    Json(body): Json<ConfigUpdate>,
) -> (StatusCode, Json<serde_json::Value>) {
    if let Some(sched) = &state.scheduler {
        let mut cfg = sched.config();
        if let Some(v) = body.bandwidth_cap_gb {
            cfg.bandwidth_cap_gb = v;
        }
        if let Some(v) = body.cpu_cap_pct {
            cfg.cpu_cap_pct = v.min(100);
        }
        if let Some(v) = body.memory_cap_pct {
            cfg.memory_cap_pct = v.min(100);
        }
        if let Some(v) = body.idle_only {
            cfg.idle_only = v;
        }
        if let Some(v) = body.idle_threshold_secs {
            cfg.idle_threshold_secs = v;
        }
        sched.set_config(cfg);
        if let Some(v) = body.manual_pause {
            sched.set_manual_pause(v);
        }
        state.publish_audit(AuditEvent::now("config", "scheduling config updated"));
        (StatusCode::ACCEPTED, Json(serde_json::json!({"ok": true})))
    } else {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(serde_json::json!({"ok": false, "error": "scheduler not wired"})),
        )
    }
}

async fn post_update(State(state): State<BridgeState>) -> Result<String, StatusCode> {
    let take = state.update.ok_or(StatusCode::SERVICE_UNAVAILABLE)?;
    Ok(take())
}

async fn post_free(State(state): State<BridgeState>) -> Result<Json<Free>, StatusCode> {
    let free = state.free.ok_or(StatusCode::SERVICE_UNAVAILABLE)?;
    Ok(Json(free()))
}

async fn get_earnings(State(state): State<BridgeState>) -> Json<EarningsView> {
    Json(state.earnings.lock().clone())
}

async fn post_pair(
    State(state): State<BridgeState>,
    Json(req): Json<PairRequest>,
) -> (StatusCode, Json<PairResponse>) {
    match &state.pair_handler {
        None => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(PairResponse {
                status: "error".into(),
                message: "daemon not ready for pairing".into(),
                ..Default::default()
            }),
        ),
        Some(h) => match h.pair(req).await {
            Ok(r) => (StatusCode::OK, Json(r)),
            Err(e) => (
                StatusCode::BAD_REQUEST,
                Json(PairResponse {
                    status: "error".into(),
                    message: e,
                    ..Default::default()
                }),
            ),
        },
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::HashSet;

    #[test]
    fn router_builds() {
        let s = BridgeState::new(DaemonStateView {
            state: "starting".into(),
            ..Default::default()
        });
        let _ = router(s);
    }

    #[test]
    fn snapshot_round_trip() {
        let s = BridgeState::new(DaemonStateView {
            state: "active".into(),
            version: "0.1.0".into(),
            ..Default::default()
        });
        assert_eq!(s.snapshot().state, "active");
        s.set(DaemonStateView {
            state: "paused".into(),
            pause_reason: Some("idle".into()),
            ..Default::default()
        });
        assert_eq!(s.snapshot().state, "paused");
    }

    #[tokio::test]
    async fn handlers_return_expected_types() {
        let s = BridgeState::default();
        let Json(view) = get_state(State(s.clone())).await;
        assert_eq!(view.state, "");

        let (status, Json(body)) = post_config(
            State(s.clone()),
            Json(ConfigUpdate {
                bandwidth_cap_gb: Some(100),
                cpu_cap_pct: None,
                memory_cap_pct: None,
                idle_only: Some(false),
                idle_threshold_secs: None,
                manual_pause: None,
            }),
        )
        .await;
        // No scheduler wired → 503.
        assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(body["ok"], false);
    }

    #[tokio::test]
    async fn post_config_with_scheduler_updates_cfg() {
        let sched = SchedulerHandle::new(iogrid_scheduler::SchedulerConfig::default());
        let s = BridgeState::default().with_scheduler(sched.clone());
        let (status, _) = post_config(
            State(s.clone()),
            Json(ConfigUpdate {
                bandwidth_cap_gb: Some(200),
                cpu_cap_pct: Some(50),
                memory_cap_pct: Some(40),
                idle_only: Some(false),
                idle_threshold_secs: Some(60),
                manual_pause: Some(true),
            }),
        )
        .await;
        assert_eq!(status, StatusCode::ACCEPTED);
        let cfg = sched.config();
        assert_eq!(cfg.bandwidth_cap_gb, 200);
        assert_eq!(cfg.cpu_cap_pct, 50);
        assert!(matches!(
            sched.current(),
            iogrid_scheduler::State::Paused(iogrid_scheduler::PauseReason::ManuallyPaused)
        ));
    }

    #[tokio::test]
    async fn get_audit_filters_serializes_snapshot() {
        let f = Arc::new(InMemoryFilter::new());
        f.install(
            RulesetSnapshot {
                phish_domains: 3,
                csam_hashes: 5,
                blocked_ports: vec![25, 587],
                blocked_destinations: vec!["*.chase.com".into()],
                per_customer_rpm: 60,
                ruleset_hash: "h".into(),
                ..Default::default()
            },
            HashSet::new(),
            HashSet::new(),
        );
        let s = BridgeState::default().with_filter(f);
        let Json(snap) = get_audit_filters(State(s)).await;
        assert_eq!(snap.phish_domains, 3);
        assert_eq!(snap.csam_hashes, 5);
        assert_eq!(snap.blocked_ports, vec![25, 587]);
    }

    #[tokio::test]
    async fn earnings_round_trip() {
        let s = BridgeState::default();
        s.set_earnings(EarningsView {
            today_micros: 1_234_000,
            week_micros: 5_678_000,
            month_micros: 9_999_000,
            pending_micros: 4_321_000,
        });
        let Json(e) = get_earnings(State(s)).await;
        assert_eq!(e.today_micros, 1_234_000);
        assert_eq!(e.month_micros, 9_999_000);
    }

    #[tokio::test]
    async fn pair_returns_503_when_not_wired() {
        let s = BridgeState::default();
        let (status, _) = post_pair(
            State(s),
            Json(PairRequest {
                pairing_token: "deadbeef".into(),
                coordinator_url: None,
            }),
        )
        .await;
        assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    }

    // -------- bearer-auth middleware (#438) ---------------------------

    #[test]
    fn constant_time_eq_basics() {
        assert!(constant_time_eq("abc", "abc"));
        assert!(!constant_time_eq("abc", "abd"));
        assert!(!constant_time_eq("abc", "abcd"));
        assert!(!constant_time_eq("", "x"));
        assert!(constant_time_eq("", ""));
    }

    #[test]
    fn bearer_matches_header() {
        let mut h = HeaderMap::new();
        h.insert(
            axum::http::header::AUTHORIZATION,
            "Bearer tok-xyz".parse().unwrap(),
        );
        assert!(bearer_matches(&h, "tok-xyz"));
        assert!(!bearer_matches(&h, "tok-wrong"));

        // Wrong scheme — only Bearer is honoured.
        let mut h2 = HeaderMap::new();
        h2.insert(
            axum::http::header::AUTHORIZATION,
            "Basic tok-xyz".parse().unwrap(),
        );
        assert!(!bearer_matches(&h2, "tok-xyz"));

        // No header at all.
        let h3 = HeaderMap::new();
        assert!(!bearer_matches(&h3, "tok-xyz"));
    }

    #[test]
    fn generate_bearer_produces_64_hex_chars() {
        let t = BridgeState::generate_bearer();
        assert_eq!(t.len(), 64);
        assert!(t.chars().all(|c| c.is_ascii_hexdigit()));
        // Two calls produce different tokens (overwhelmingly likely).
        let t2 = BridgeState::generate_bearer();
        assert_ne!(t, t2);
    }

    #[test]
    fn bearer_state_setters_round_trip() {
        let s = BridgeState::default();
        assert_eq!(s.bearer_snapshot(), None);
        let s = s.with_bearer_token(Some("tok-abc".into()));
        assert_eq!(s.bearer_snapshot().as_deref(), Some("tok-abc"));
        s.set_bearer_token(None);
        assert_eq!(s.bearer_snapshot(), None);
    }

    // -------- HTTP-level middleware behaviour --------------------------
    //
    // These tests exercise the assembled router through tower::ServiceExt
    // so the require_bearer middleware actually runs against real HTTP
    // requests — not just its component helpers.

    use axum::body::Body;
    use axum::http::Request;
    use tower::ServiceExt; // for `oneshot`

    fn fresh_request(uri: &str, bearer: Option<&str>) -> Request<Body> {
        let mut b = Request::builder().method("GET").uri(uri);
        if let Some(tok) = bearer {
            b = b.header("Authorization", format!("Bearer {tok}"));
        }
        b.body(Body::empty()).unwrap()
    }

    #[tokio::test]
    async fn healthz_passes_through_without_bearer_even_when_token_is_set() {
        let state = BridgeState::default().with_bearer_token(Some("tok-xyz".into()));
        let resp = router(state)
            .oneshot(fresh_request("/healthz", None))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn state_passes_through_pre_pair_when_token_is_none() {
        let state = BridgeState::default();
        let resp = router(state)
            .oneshot(fresh_request("/state", None))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn state_rejects_missing_bearer_when_token_is_set() {
        let state = BridgeState::default().with_bearer_token(Some("tok-xyz".into()));
        let resp = router(state)
            .oneshot(fresh_request("/state", None))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::UNAUTHORIZED);
    }

    #[tokio::test]
    async fn only_the_owner_takes_a_new_version_or_keeps_customers_away() {
        for path in ["/update", "/free"] {
            let mut state = BridgeState::default().with_bearer_token(Some("tok-xyz".into()));
            let ask = |state: &BridgeState, bearer| {
                let mut ask = fresh_request(path, bearer);
                *ask.method_mut() = axum::http::Method::POST;
                router(state.clone()).oneshot(ask)
            };
            let status = ask(&state, Some("tok-xyz")).await.unwrap().status();
            assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE, "{path}");
            let pressed = Arc::new(Mutex::new(0));
            let button = pressed.clone();
            state.update = Some(Arc::new(move || {
                *button.lock() += 1;
                "it comes".into()
            }));
            let button = pressed.clone();
            state.free = Some(Arc::new(move || {
                *button.lock() += 1;
                Free {
                    free: true,
                    here: String::new(),
                }
            }));
            let status = ask(&state, None).await.unwrap().status();
            assert_eq!(status, StatusCode::UNAUTHORIZED, "{path}");
            assert_eq!(*pressed.lock(), 0);
            let status = ask(&state, Some("tok-xyz")).await.unwrap().status();
            assert_eq!((status, *pressed.lock()), (StatusCode::OK, 1), "{path}");
        }
    }

    #[tokio::test]
    async fn state_rejects_wrong_bearer() {
        let state = BridgeState::default().with_bearer_token(Some("tok-xyz".into()));
        let resp = router(state)
            .oneshot(fresh_request("/state", Some("tok-WRONG")))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::UNAUTHORIZED);
    }

    #[tokio::test]
    async fn state_accepts_matching_bearer() {
        let state = BridgeState::default().with_bearer_token(Some("tok-xyz".into()));
        let resp = router(state)
            .oneshot(fresh_request("/state", Some("tok-xyz")))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::OK);
    }
}
