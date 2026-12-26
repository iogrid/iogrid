//! TunnelManager — daemon-side data plane for the TCP-over-DispatchFrame
//! byte-forwarding path documented in `proto/iogrid/workloads/v1/dispatch.proto`.
//!
//! ```text
//!  customer ──TCP──▶ proxy-gateway ──TCP──▶ workloads-svc.forwarder
//!                                            │
//!                                            │ TunnelOpen / TunnelData / TunnelClose
//!                                            ▼
//!                                          daemon ──TCP──▶ www.linkedin.com:443
//!                                            │  (response bytes wrapped in
//!                                            ▼   TunnelData frames going back)
//! ```
//!
//! Before this module landed, the daemon dropped all three tunnel frame
//! variants on the floor (`convert.rs:298`'s "PR #228 / future PR" stub),
//! so no bytes ever flowed end-to-end. iogrid/iogrid#482 root-caused the
//! gap; this module is the fix.
//!
//! Per-attempt lifecycle:
//!   1. `TunnelOpen { attempt_id, target_host_port }` arrives from the
//!      dispatch stream → spawn a tunnel task that opens a TCP socket to
//!      `target_host_port`, so that no lookup and no dial holds up the
//!      other tunnels. The task owns two halves: a sender that
//!      receives upstream bytes from the TCP read half and forwards
//!      `TunnelData` frames back through the outbound mpsc, and a
//!      mailbox channel for inbound `TunnelData` payloads coming from
//!      the coordinator.
//!   2. Each subsequent `TunnelData { attempt_id, payload }` is routed
//!      to that task's mailbox; the task writes the payload to the TCP
//!      write half.
//!   3. `TunnelClose { attempt_id, error }` (or EOF on either half)
//!      shuts down the task; we emit a `TunnelClose` back to the
//!      coordinator so the forwarder unblocks the proxy-gateway side.
//!
//! All sockets close on supervisor drop because each task holds an
//! `Arc<Mutex<HashMap<...>>>` weak ref pattern — when the manager is
//! dropped, the mailbox senders close, and the tasks naturally exit
//! their `select!`.

use std::collections::{HashMap, VecDeque};
use std::sync::Arc;
use std::time::Duration;

use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::{mpsc, oneshot, Mutex};

use iogrid_anti_abuse::{Filter, FilterRequest, InMemoryFilter};
use iogrid_routing::egress::NOT_SHARED;
use iogrid_routing::EgressGuard;
use iogrid_transport::DispatchFrame;

/// Max bytes per TunnelData chunk read from upstream. 16 KiB matches
/// the BoringSSL TLS record ceiling — keeps frame sizes predictable on
/// the bidi stream.
const CHUNK_SIZE: usize = 16 * 1024;

/// Mailbox buffer per tunnel. Bytes-from-coordinator arrive faster than
/// the upstream socket can drain when the upstream is slow; 64 chunks
/// (1 MiB at 16 KiB each) caps in-flight memory per tunnel.
const MAILBOX_BUF: usize = 64;

/// How long a tunnel may take to open, lookup and dial together. A
/// SYN-blackholed destination would otherwise hang it indefinitely.
/// Refs iogrid/iogrid#488.
const OPEN_TIMEOUT: Duration = Duration::from_secs(15);

/// How many tunnels may be opening at a time. A lookup that nobody answers
/// keeps a thread of the runtime for longer than [`OPEN_TIMEOUT`].
const MAX_OPENING: usize = 32;

/// Inbound payload for a tunnel: either a chunk of bytes to write to
/// the upstream socket, or a close signal.
#[derive(Debug)]
enum Inbound {
    Data(Vec<u8>),
    Close(String),
}

/// Per-attempt mailbox sender. The manager keeps one per open tunnel
/// and routes inbound `TunnelData`/`TunnelClose` frames to it.
type TunnelTx = mpsc::Sender<Inbound>;

struct Tunnel {
    mailbox: TunnelTx,
    /// Dropped with this entry, which stops a lookup or dial under way.
    _entry: oneshot::Sender<()>,
}

impl Tunnel {
    /// End this tunnel once what is in its mailbox has been written. It never
    /// waits: when the mailbox is full, dropping it says the same without the
    /// reason.
    fn close(self, reason: String) {
        let _ = self.mailbox.try_send(Inbound::Close(reason));
    }
}

/// In-memory tunnel registry.
#[derive(Default)]
struct TunnelState {
    map: HashMap<String, Tunnel>,
    /// The tunnels that count towards the per-provider cap, the oldest first:
    /// all whose target was not refused. Refs iogrid/iogrid#488.
    counted: VecDeque<String>,
}

impl TunnelState {
    fn opening(&self) -> usize {
        self.map.len() - self.counted.len()
    }

    /// An earlier tunnel of the same id ends; the coordinator wouldn't
    /// normally reuse one.
    fn insert(&mut self, id: String, tunnel: Tunnel) {
        self.remove(&id);
        self.map.insert(id, tunnel);
    }

    fn remove(&mut self, id: &str) -> Option<Tunnel> {
        self.counted.retain(|x| x != id);
        self.map.remove(id)
    }

    /// Count `id`, unless it has been closed meanwhile. At the cap the oldest
    /// tunnel has to go.
    fn count(&mut self, id: &str, cap: usize) -> Option<(String, Tunnel)> {
        if !self.map.contains_key(id) {
            return None;
        }
        self.counted.retain(|x| x != id);
        let mut evicted = None;
        if self.counted.len() >= cap {
            if let Some(oldest) = self.counted.pop_front() {
                evicted = self.map.remove(&oldest).map(|tunnel| (oldest, tunnel));
            }
        }
        self.counted.push_back(id.to_owned());
        evicted
    }
}

/// TunnelManager owns the in-memory map of attempt_id → mailbox sender.
/// Created once on supervisor startup; shared via `Arc` between the
/// dispatch frame router and the tunnel tasks.
#[derive(Clone)]
pub struct TunnelManager {
    tunnels: Arc<Mutex<TunnelState>>,
    outbound: mpsc::Sender<DispatchFrame>,
    /// Per-provider concurrent tunnel cap. Matches the `max_concurrent`
    /// field advertised in `DaemonHello`. When the cap is reached, the
    /// oldest-idle tunnel is evicted before the new one is inserted so
    /// RAM usage is bounded. Refs iogrid/iogrid#488.
    max_concurrent: u32,
    /// Anti-abuse filter — checked on every `open()` call against the
    /// coordinator-managed phish/port/destination-suffix blocklist in
    /// addition to the always-on egress guard. Refs iogrid/iogrid#487.
    filter: Arc<InMemoryFilter>,
    /// Keeps the customer on the public internet.
    guard: Arc<EgressGuard>,
}

impl TunnelManager {
    /// Build a manager bound to the supervisor's outbound dispatch
    /// channel. Every `TunnelData` chunk read from an upstream TCP
    /// socket is wrapped in `DispatchFrame::TunnelData` and pushed to
    /// `outbound` — the daemon's bridge pump pulls from there and
    /// sends on the wire to workloads-svc.
    pub fn new(
        outbound: mpsc::Sender<DispatchFrame>,
        max_concurrent: u32,
        filter: Arc<InMemoryFilter>,
        guard: Arc<EgressGuard>,
    ) -> Self {
        Self {
            tunnels: Arc::default(),
            outbound,
            max_concurrent,
            filter,
            guard,
        }
    }

    /// So many are open.
    pub async fn open_now(&self) -> usize {
        self.tunnels.lock().await.map.len()
    }

    /// Open a new tunnel, in a task of its own: the dispatch loop calls this
    /// and must not wait for a lookup or a dial. What the coordinator sends
    /// meanwhile stays in the tunnel's mailbox.
    ///
    /// `workload_id` is the coordinator workload that owns this tunnel;
    /// it is included in the `Update` frame emitted on close so billing-svc
    /// can attribute bytes_in/bytes_out. Refs iogrid/iogrid#490.
    ///
    /// On any rejection, emits `TunnelClose` back up the dispatch stream.
    pub async fn open(&self, workload_id: String, attempt_id: String, target_host_port: String) {
        if attempt_id.is_empty() || target_host_port.is_empty() {
            tracing::warn!(
                target: "tunnel",
                attempt_id = %attempt_id,
                target = %target_host_port,
                "TunnelOpen rejected — empty attempt_id or target_host_port"
            );
            return;
        }

        let (mailbox, inbound) = mpsc::channel::<Inbound>(MAILBOX_BUF);
        let (_entry, mut entry_gone) = oneshot::channel();
        {
            let mut g = self.tunnels.lock().await;
            if g.opening() >= MAX_OPENING {
                tracing::warn!(target: "tunnel", attempt_id = %attempt_id, "too many tunnels opening");
                let _ = self.outbound.try_send(DispatchFrame::TunnelClose {
                    attempt_id,
                    error: "too_many_opening".into(),
                });
                return;
            }
            g.insert(attempt_id.clone(), Tunnel { mailbox, _entry });
        }

        let this = self.clone();
        tokio::spawn(async move {
            let opened = tokio::select! {
                biased;
                // Closed, evicted or replaced meanwhile.
                _ = &mut entry_gone => return,
                opened = tokio::time::timeout(
                    OPEN_TIMEOUT,
                    this.check_and_dial(&attempt_id, &target_host_port),
                ) => opened.unwrap_or_else(|_| Err("dial_timeout".into())),
            };
            let error = match opened {
                Ok(stream) => {
                    let outbound = this.outbound.clone();
                    let off = this.guard.unshared();
                    pump(
                        workload_id,
                        attempt_id.clone(),
                        stream,
                        inbound,
                        outbound,
                        off,
                    )
                    .await;
                    None
                }
                Err(error) => Some(error),
            };
            // Remove the map entry on exit so we don't leak, but not that of a
            // later tunnel with the same id.
            {
                let mut g = this.tunnels.lock().await;
                if entry_gone.try_recv() == Err(oneshot::error::TryRecvError::Empty) {
                    g.remove(&attempt_id);
                }
            }
            if let Some(error) = error {
                tracing::warn!(
                    target: "tunnel",
                    attempt_id = %attempt_id,
                    target = %target_host_port,
                    error = %error,
                    "tunnel not opened"
                );
                let closed = DispatchFrame::TunnelClose { attempt_id, error };
                let _ = this.outbound.send(closed).await;
            }
        });
    }

    /// Before the dial:
    ///   1. Resolves `target_host_port`, once, and keeps only the public
    ///      addresses ([`EgressGuard`] — iogrid/iogrid#487).
    ///   2. Checks the coordinator-managed `InMemoryFilter` for phish /
    ///      port / destination-suffix blocks.
    ///   3. Evicts the oldest-idle tunnel if the per-provider cap is
    ///      already reached (iogrid/iogrid#488).
    ///
    /// Then dials one of the addresses of step 1. The error is what the
    /// coordinator is told.
    async fn check_and_dial(
        &self,
        attempt_id: &str,
        target_host_port: &str,
    ) -> Result<TcpStream, String> {
        let addrs = self.guard.resolve(target_host_port).await;
        let addrs = addrs.map_err(|e| e.to_string())?;

        let filter_req = FilterRequest {
            destination_url: target_host_port.to_owned(),
            // Tunnel layer doesn't carry per-customer context; RPM cap
            // defaults to 0 (unlimited) so this is safe with an empty id.
            customer_id: String::new(),
            port: parse_port(target_host_port),
            content_hash: None,
        };
        match self.filter.check(&filter_req).await {
            Ok(iogrid_anti_abuse::Verdict::Block { category, detail }) => {
                tracing::warn!(
                    target: "tunnel",
                    attempt_id = %attempt_id,
                    category = %category,
                    detail = %detail,
                    "tunnel blocked by anti-abuse filter"
                );
                return Err(format!("filter_blocked:{category}"));
            }
            Ok(_) => {} // Allow or Review — let through.
            Err(e) => {
                // Filter errors are non-fatal; log and continue.
                tracing::debug!(
                    target: "tunnel",
                    attempt_id = %attempt_id,
                    error = %e,
                    "anti-abuse filter check error (continuing)"
                );
            }
        }

        let cap = self.max_concurrent as usize;
        let evicted = self.tunnels.lock().await.count(attempt_id, cap);
        if let Some((oldest_id, tunnel)) = evicted {
            tracing::info!(
                target: "tunnel",
                evicted = %oldest_id,
                "tunnel cap reached — evicting oldest-idle"
            );
            let reason = "evicted_for_newer";
            tunnel.close(reason.into());
            // Notify coordinator so the forwarder unblocks.
            let closed = DispatchFrame::TunnelClose {
                attempt_id: oldest_id,
                error: reason.into(),
            };
            let _ = self.outbound.send(closed).await;
        }

        let stream = self.guard.dial(&addrs).await.map_err(|e| e.to_string())?;
        tracing::info!(
            target: "tunnel",
            attempt_id = %attempt_id,
            target = %target_host_port,
            "tunnel upstream dial OK"
        );
        Ok(stream)
    }

    /// Forward a `TunnelData` payload to the tunnel's mailbox.
    ///
    /// Uses `try_send` (non-blocking) so a single slow upstream cannot
    /// HOL-block ALL tunnels on the dispatch loop (iogrid/iogrid#489). A full
    /// mailbox means the upstream is slower than the coordinator is sending;
    /// the tunnel then ends after what it has, since a stream with a hole in
    /// it is of no use to the customer.
    pub async fn data(&self, attempt_id: &str, payload: Vec<u8>) {
        let mut g = self.tunnels.lock().await;
        let Some(tunnel) = g.map.get(attempt_id) else {
            tracing::debug!(
                target: "tunnel",
                attempt_id = %attempt_id,
                "tunnel data for unknown attempt — dropping"
            );
            return;
        };
        let sent = tunnel.mailbox.try_send(Inbound::Data(payload));
        if let Err(mpsc::error::TrySendError::Full(_)) = sent {
            tracing::warn!(target: "tunnel", attempt_id = %attempt_id, "upstream too slow, ending the tunnel");
            g.remove(attempt_id);
            // One that is still opening says nothing itself when it ends.
            let _ = self.outbound.try_send(DispatchFrame::TunnelClose {
                attempt_id: attempt_id.to_owned(),
                error: "upstream_too_slow".into(),
            });
        }
    }

    /// Close a tunnel from the coordinator side.
    pub async fn close(&self, attempt_id: &str, error: String) {
        let removed = self.tunnels.lock().await.remove(attempt_id);
        if let Some(tunnel) = removed {
            tunnel.close(error);
        }
    }
}

/// Extract the port from a `host:port` or `[ipv6]:port` string, or from a
/// URL. Returns `None` if no port is present or the port is not a valid u16.
fn parse_port(target: &str) -> Option<u16> {
    // Try as a SocketAddr first (handles both `host:port` and `[::1]:port`).
    if let Ok(addr) = target.parse::<std::net::SocketAddr>() {
        return Some(addr.port());
    }
    // Fall back to splitting on the last ':'.
    target.rsplit(':').next()?.parse::<u16>().ok()
}

/// Bidirectional pump for one tunnel. Reads upstream → emits
/// `TunnelData` frames outbound; receives mailbox → writes to upstream.
/// Emits `DispatchFrame::Update` with byte counters on close so billing-svc
/// can account for per-byte transparency. Refs iogrid/iogrid#490.
///
/// Whatever it does, it ends when `off` does: then the owner no longer shares
/// this connection.
async fn pump(
    workload_id: String,
    attempt_id: String,
    stream: TcpStream,
    mut mailbox_rx: mpsc::Receiver<Inbound>,
    outbound: mpsc::Sender<DispatchFrame>,
    off: impl std::future::Future<Output = ()>,
) {
    use std::sync::atomic::{AtomicU64, Ordering};
    let (mut read_half, mut write_half) = stream.into_split();
    let aid_for_reader = attempt_id.clone();
    let aid_for_writer = attempt_id.clone();
    let outbound_for_reader = outbound.clone();

    // Shared byte counters. AtomicU64 avoids a Mutex on the hot path.
    let bytes_in_counter = Arc::new(AtomicU64::new(0));
    let bytes_in_for_reader = bytes_in_counter.clone();

    // Reader→writer EOF signal. When the upstream half closes (the common
    // case: the origin server sends its response then FINs), the reader
    // breaks out of its loop and fires this oneshot. Without it the writer
    // loop would block on `mailbox_rx.recv()` forever — the coordinator does
    // NOT always send a `TunnelClose` for an upstream-initiated EOF — so the
    // final `Update { bytes_in, bytes_out }` was never emitted and the
    // provider's relayed bytes never reached billing-svc. That is the
    // root cause of iogrid/iogrid#633 (work done, zero $GRID credited).
    let (reader_done_tx, reader_done_rx) = tokio::sync::oneshot::channel::<()>();

    // Reader task: pump upstream bytes → outbound TunnelData frames.
    // bytes_in = bytes received FROM the upstream (into the tunnel).
    let reader = tokio::spawn(async move {
        let mut buf = vec![0u8; CHUNK_SIZE];
        loop {
            match read_half.read(&mut buf).await {
                Ok(0) => {
                    tracing::debug!(
                        target: "tunnel",
                        attempt_id = %aid_for_reader,
                        "upstream EOF"
                    );
                    break;
                }
                Ok(n) => {
                    bytes_in_for_reader.fetch_add(n as u64, Ordering::Relaxed);
                    if outbound_for_reader
                        .send(DispatchFrame::TunnelData {
                            attempt_id: aid_for_reader.clone(),
                            payload: buf[..n].to_vec(),
                        })
                        .await
                        .is_err()
                    {
                        tracing::debug!(
                            target: "tunnel",
                            attempt_id = %aid_for_reader,
                            "outbound dispatch channel closed — bridge gone"
                        );
                        break;
                    }
                }
                Err(e) => {
                    tracing::debug!(
                        target: "tunnel",
                        attempt_id = %aid_for_reader,
                        error = %e,
                        "upstream read error"
                    );
                    break;
                }
            }
        }
        // Notify the writer loop that the upstream half is gone so it can
        // stop waiting and emit the byte-accounting Update. A send error
        // here just means the writer already exited (e.g. coordinator
        // Close raced ahead) — harmless.
        let _ = reader_done_tx.send(());
    });

    // Writer loop: mailbox → upstream socket.
    // bytes_out = bytes sent TO the upstream (out of the tunnel).
    //
    // We `select!` on the mailbox AND the reader-EOF signal so that an
    // upstream-initiated close terminates the tunnel promptly (and emits
    // the Update below) instead of hanging until the coordinator decides
    // to send a TunnelClose. Refs iogrid/iogrid#633.
    let mut bytes_out: u64 = 0;
    let mut reader_done_rx = reader_done_rx;
    let until_closed = async {
        loop {
            tokio::select! {
                // Bias the mailbox so any already-queued inbound bytes drain
                // before we honour the upstream-EOF signal.
                biased;
                maybe_inbound = mailbox_rx.recv() => {
                    match maybe_inbound {
                        Some(Inbound::Data(payload)) => {
                            bytes_out += payload.len() as u64;
                            if let Err(e) = write_half.write_all(&payload).await {
                                tracing::debug!(
                                    target: "tunnel",
                                    attempt_id = %aid_for_writer,
                                    error = %e,
                                    "upstream write error"
                                );
                                break format!("write_failed: {e}");
                            }
                        }
                        Some(Inbound::Close(err)) => {
                            break err;
                        }
                        None => {
                            // All mailbox senders dropped (manager gone).
                            break String::new();
                        }
                    }
                }
                _ = &mut reader_done_rx => {
                    // Upstream EOF / read error: the response is complete.
                    // Clean EOF leaves close_reason empty → status "succeeded".
                    tracing::debug!(
                        target: "tunnel",
                        attempt_id = %aid_for_writer,
                        "upstream half closed — finalising tunnel"
                    );
                    break String::new();
                }
            }
        }
    };
    let close_reason = tokio::select! {
        biased;
        () = off => NOT_SHARED.to_owned(),
        reason = until_closed => reason,
    };
    // Best-effort flush + shutdown the write half.
    let _ = write_half.shutdown().await;
    reader.abort();

    let bytes_in = bytes_in_counter.load(Ordering::Relaxed);
    let status = if close_reason.is_empty() || close_reason == "evicted_for_newer" {
        "succeeded"
    } else {
        "failed"
    };

    tracing::info!(
        target: "tunnel",
        attempt_id = %attempt_id,
        workload_id = %workload_id,
        bytes_in,
        bytes_out,
        status,
        "tunnel closed"
    );

    // Emit Update so billing-svc can account for bytes.
    let _ = outbound
        .send(DispatchFrame::Update {
            workload_id: workload_id.clone(),
            attempt_id: attempt_id.clone(),
            status: status.to_string(),
            observed_at_rfc3339: chrono::Utc::now().to_rfc3339(),
            note: if close_reason.is_empty() {
                None
            } else {
                Some(close_reason.clone())
            },
            bytes_in,
            bytes_out,
            exit_code: 0,
            logs_s3_key: None,
            rejection_reason: None,
        })
        .await;

    // Tell the coordinator we're done.
    let _ = outbound
        .send(DispatchFrame::TunnelClose {
            attempt_id: attempt_id.clone(),
            error: close_reason,
        })
        .await;
}

#[cfg(test)]
mod tests {
    use std::io;
    use std::net::{IpAddr, Ipv4Addr, SocketAddr};
    use std::sync::Arc;

    use super::*;
    use iogrid_anti_abuse::InMemoryFilter;
    use iogrid_routing::egress::{Network, Seen};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    const PUBLIC: &str = "93.184.216.34";
    /// Takes no notice of a dial.
    const SILENT: &str = "8.8.8.8";

    /// A network in memory: the answers of the lookups (the last one first),
    /// and the listener that plays [`PUBLIC`]. Nothing leaves this machine,
    /// also when the guard lets too much through.
    #[derive(Default)]
    struct FakeNetwork {
        answers: Mutex<Vec<IpAddr>>,
        public: Option<SocketAddr>,
    }

    #[async_trait::async_trait]
    impl Network for FakeNetwork {
        async fn resolve(&self, target: &str) -> io::Result<Vec<SocketAddr>> {
            let (host, port) = target.rsplit_once(':').unwrap();
            if host == "slow.example" {
                std::future::pending::<()>().await;
            }
            let ip = match host.trim_matches(['[', ']']).parse() {
                Ok(ip) => ip,
                Err(_) => self.answers.lock().await.pop().unwrap(),
            };
            Ok(vec![(ip, port.parse().unwrap()).into()])
        }

        async fn dial(&self, addr: SocketAddr) -> io::Result<TcpStream> {
            if addr.ip().to_string() == SILENT {
                std::future::pending::<()>().await;
            }
            match self.public {
                Some(public) if addr.ip().to_string() == PUBLIC => TcpStream::connect(public).await,
                _ if addr.ip().is_loopback() => TcpStream::connect(addr).await,
                _ => Err(io::ErrorKind::ConnectionRefused.into()),
            }
        }

        fn interfaces(&self) -> io::Result<Vec<(Ipv4Addr, u8)>> {
            Ok(Vec::new())
        }

        fn source(&self, _to: Ipv4Addr) -> io::Result<Ipv4Addr> {
            Ok(Ipv4Addr::new(192, 168, 1, 9))
        }

        fn interface_of(&self, _: Ipv4Addr) -> Option<String> {
            None
        }

        async fn ask_outside(&self) -> io::Result<Seen> {
            Ok(Seen {
                addresses: vec![Ipv4Addr::new(93, 184, 215, 14)],
                server: Ipv4Addr::new(93, 184, 220, 1),
                way: Ipv4Addr::new(192, 168, 1, 9),
            })
        }
    }

    fn make_mgr_on(
        max_concurrent: u32,
        network: Arc<FakeNetwork>,
    ) -> (TunnelManager, mpsc::Receiver<DispatchFrame>) {
        let (tx, rx) = mpsc::channel::<DispatchFrame>(64);
        let filter = Arc::new(InMemoryFilter::new());
        let guard = Arc::new(EgressGuard::with_network(network, None));
        guard.share(true);
        (TunnelManager::new(tx, max_concurrent, filter, guard), rx)
    }

    fn make_mgr(max_concurrent: u32) -> (TunnelManager, mpsc::Receiver<DispatchFrame>) {
        make_mgr_on(max_concurrent, Arc::default())
    }

    /// A manager whose [`PUBLIC`] is the listener that comes with it.
    async fn make_mgr_with_site(
        max_concurrent: u32,
    ) -> (TunnelManager, mpsc::Receiver<DispatchFrame>, TcpListener) {
        let site = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let network = FakeNetwork {
            public: Some(site.local_addr().unwrap()),
            ..Default::default()
        };
        let (mgr, rx) = make_mgr_on(max_concurrent, Arc::new(network));
        (mgr, rx, site)
    }

    async fn open(mgr: &TunnelManager, attempt: &str, target: &str) {
        mgr.open("wl".into(), attempt.into(), target.into()).await;
    }

    /// The next `TunnelClose`: which tunnel, and why.
    async fn next_close(rx: &mut mpsc::Receiver<DispatchFrame>) -> (String, String) {
        loop {
            match rx.recv().await.expect("channel open") {
                DispatchFrame::TunnelClose { attempt_id, error } => return (attempt_id, error),
                DispatchFrame::Update { .. } | DispatchFrame::TunnelData { .. } => {}
                other => panic!("unexpected frame: {other:?}"),
            }
        }
    }

    async fn open_tunnels(mgr: &TunnelManager) -> usize {
        mgr.tunnels.lock().await.map.len()
    }

    // ── The owner's switch ────────────────────────────────────────────────────

    #[tokio::test]
    async fn a_connection_that_is_not_shared_carries_no_tunnel() {
        let (mgr, mut rx, site) = make_mgr_with_site(4).await;
        let target = format!("{PUBLIC}:443");
        let refused = || "target_blocked:not_shared".to_owned();
        mgr.guard.share(false);
        open(&mgr, "before", &target).await;
        assert_eq!(next_close(&mut rx).await, ("before".into(), refused()));

        // One moves bytes, and the other one's site takes none any more.
        mgr.guard.share(true);
        open(&mgr, "open", &target).await;
        let (mut sock, _) = site.accept().await.unwrap();
        mgr.data("open", b"abc".to_vec()).await;
        sock.read_exact(&mut [0u8; 3]).await.unwrap();
        open(&mgr, "stuck", &target).await;
        let (_stuck, _) = site.accept().await.unwrap();
        for _ in 0..MAILBOX_BUF {
            mgr.data("stuck", vec![0; 1024 * 1024]).await;
            tokio::task::yield_now().await;
        }
        mgr.guard.share(false);
        let mut ended = [next_close(&mut rx).await, next_close(&mut rx).await];
        ended.sort();
        let off = |id: &str| (id.to_owned(), NOT_SHARED.to_owned());
        assert_eq!(ended, [off("open"), off("stuck")]);
        assert_eq!(sock.read(&mut [0u8; 1]).await.unwrap(), 0);
        open(&mgr, "after", &target).await;
        assert_eq!(next_close(&mut rx).await, ("after".into(), refused()));
        assert_eq!(open_tunnels(&mgr).await, 0);
    }

    // ── Opening ───────────────────────────────────────────────────────────────

    #[tokio::test]
    async fn a_refused_dial_ends_the_tunnel() {
        let (mgr, mut rx) = make_mgr(4);
        open(&mgr, "aid-1", &format!("{PUBLIC}:443")).await;
        let (attempt, error) = next_close(&mut rx).await;
        assert_eq!(attempt, "aid-1");
        assert!(error.starts_with("dial_failed"), "{error}");
        assert_eq!(open_tunnels(&mgr).await, 0);
    }

    #[tokio::test(start_paused = true)]
    async fn a_lookup_or_dial_that_nobody_answers_ends_after_15_seconds() {
        let (mgr, mut rx) = make_mgr(4);
        for target in [format!("{SILENT}:443"), "slow.example:443".into()] {
            let started = tokio::time::Instant::now();
            open(&mgr, "aid", &target).await;
            let (_, error) = next_close(&mut rx).await;
            assert_eq!(error, "dial_timeout", "{target}");
            let took = started.elapsed().as_millis();
            assert!((15_000..15_100).contains(&took), "{target}: {took} ms");
            assert_eq!(open_tunnels(&mgr).await, 0);
        }
    }

    /// The name answers with a public address first and with this machine the
    /// next time: the bytes flow, and to the first address.
    #[tokio::test]
    async fn end_to_end_echo_through_tunnel() {
        let echo = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let network = Arc::new(FakeNetwork {
            answers: Mutex::new(vec!["127.0.0.1".parse().unwrap(), PUBLIC.parse().unwrap()]),
            public: Some(echo.local_addr().unwrap()),
        });
        tokio::spawn(async move {
            let (mut sock, _) = echo.accept().await.unwrap();
            let mut buf = [0u8; 1024];
            let n = sock.read(&mut buf).await.unwrap();
            sock.write_all(&buf[..n]).await.unwrap();
        });
        let home = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let port = home.local_addr().unwrap().port();

        let (mgr, mut rx) = make_mgr_on(4, network);
        // Lookups that nobody answers hold up no other tunnel.
        open(&mgr, "slow", "slow.example:443").await;
        open(&mgr, "echo", &format!("rebind.example:{port}")).await;
        mgr.data("echo", b"ping".to_vec()).await;
        let frame = tokio::time::timeout(Duration::from_secs(2), rx.recv()).await;
        match frame.expect("an answer within 2s").expect("channel open") {
            DispatchFrame::TunnelData { payload, .. } => assert_eq!(payload, b"ping"),
            other => panic!("expected TunnelData, got {other:?}"),
        }
        let reached = tokio::time::timeout(Duration::from_millis(50), home.accept()).await;
        assert!(reached.is_err(), "the second answer was connected to");
    }

    #[tokio::test]
    async fn what_comes_before_the_connection_is_kept_in_order() {
        let (mgr, _rx, site) = make_mgr_with_site(4).await;
        open(&mgr, "early", &format!("{PUBLIC}:80")).await;
        for part in ["one ", "two ", "three"] {
            mgr.data("early", part.into()).await;
        }
        mgr.close("early", String::new()).await;
        // Closed before it was open: it may not come at all, or whole.
        let arrived = async {
            let (mut sock, _) = site.accept().await.unwrap();
            let mut all = String::new();
            sock.read_to_string(&mut all).await.unwrap();
            all
        };
        if let Ok(all) = tokio::time::timeout(Duration::from_millis(200), arrived).await {
            assert!(all.is_empty() || all == "one two three", "{all}");
        }

        open(&mgr, "whole", &format!("{PUBLIC}:80")).await;
        for part in ["one ", "two ", "three"] {
            mgr.data("whole", part.into()).await;
        }
        let (mut sock, _) = site.accept().await.unwrap();
        let mut all = [0u8; 13];
        sock.read_exact(&mut all).await.unwrap();
        assert_eq!(&all, b"one two three");
    }

    #[tokio::test]
    async fn slow_lookups_are_limited() {
        let (mgr, mut rx) = make_mgr(4);
        for i in 0..MAX_OPENING {
            open(&mgr, &format!("slow-{i}"), "slow.example:443").await;
        }
        open(&mgr, "one-more", "slow.example:443").await;
        let refused = ("one-more".to_owned(), "too_many_opening".to_owned());
        assert_eq!(next_close(&mut rx).await, refused);
        assert_eq!(open_tunnels(&mgr).await, MAX_OPENING);
        // A closed one makes room.
        mgr.close("slow-0", String::new()).await;
        open(&mgr, "one-more", "slow.example:443").await;
        assert_eq!(open_tunnels(&mgr).await, MAX_OPENING);
        assert!(rx.try_recv().is_err());
    }

    /// What a customer may not reach is refused before the dial, in every
    /// spelling.
    #[tokio::test]
    async fn open_refuses_the_home_network() {
        let (mgr, mut rx) = make_mgr(4);
        for target in [
            "192.168.1.1:80",
            "169.254.169.254:80",
            "[::1]:80",
            "[::ffff:192.168.1.1]:80",
            "::ffff:192.168.1.1:80",
            "93.184.215.14:80",
            "router.local:80",
        ] {
            open(&mgr, "home", target).await;
            let (_, error) = next_close(&mut rx).await;
            assert!(error.starts_with("target_blocked"), "{target}: {error}");
        }
    }

    #[test]
    fn only_a_tunnel_in_the_table_is_counted_and_only_once() {
        let mut state = TunnelState::default();
        let tunnel = || Tunnel {
            mailbox: mpsc::channel(1).0,
            _entry: oneshot::channel().0,
        };
        assert!(state.count("closed-meanwhile", 1).is_none());
        assert_eq!(state.opening(), 0);
        for id in ["a", "b"] {
            state.insert(id.into(), tunnel());
        }
        for _ in 0..2 {
            assert!(state.count("a", 1).is_none());
        }
        assert_eq!(state.opening(), 1);
        let evicted = state.count("b", 1).map(|(id, _)| id);
        assert_eq!(evicted.as_deref(), Some("a"));
        assert_eq!((state.map.len(), state.opening()), (1, 0));
    }

    // ── Closing ───────────────────────────────────────────────────────────────

    #[tokio::test(start_paused = true)]
    async fn closing_stops_a_dial_under_way() {
        let (mgr, mut rx) = make_mgr(4);
        open(&mgr, "c", &format!("{SILENT}:443")).await;
        tokio::time::sleep(Duration::from_secs(1)).await;
        mgr.close("c", "customer_gone".into()).await;
        // The same id again: the end of the first is not the end of this one.
        open(&mgr, "c", "slow.example:443").await;
        // 15.5 s after the first, 14.5 s after the second.
        tokio::time::sleep(Duration::from_millis(14_500)).await;
        assert!(rx.try_recv().is_err(), "the first has timed out");
        assert_eq!(open_tunnels(&mgr).await, 1);
        assert_eq!(next_close(&mut rx).await.1, "dial_timeout");
    }

    /// The first tunnel ends after the second one with its id has begun.
    #[tokio::test]
    async fn an_ended_tunnel_leaves_a_newer_one_alone() {
        let (mgr, mut rx, site) = make_mgr_with_site(4).await;
        open(&mgr, "again", &format!("{PUBLIC}:80")).await;
        let (mut sock, _) = site.accept().await.unwrap();
        mgr.data("again", b"x".to_vec()).await;
        sock.read_exact(&mut [0u8; 1]).await.unwrap();
        mgr.close("again", String::new()).await;
        open(&mgr, "again", "slow.example:443").await;
        assert_eq!(next_close(&mut rx).await, ("again".into(), String::new()));
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert_eq!(open_tunnels(&mgr).await, 1);
    }

    /// Bytes in both directions are counted, and the coordinator's close ends
    /// the connection.
    #[tokio::test]
    async fn bytes_in_out_emitted_on_close() {
        let (mgr, mut rx, site) = make_mgr_with_site(4).await;
        mgr.open("wl-bytes".into(), "b".into(), format!("{PUBLIC}:80"))
            .await;
        mgr.data("b", b"abc".to_vec()).await;
        let (mut sock, _) = site.accept().await.unwrap();
        let mut request = [0u8; 3];
        sock.read_exact(&mut request).await.unwrap();
        sock.write_all(b"hello").await.unwrap();
        let answer = rx.recv().await.unwrap();
        assert!(matches!(answer, DispatchFrame::TunnelData { payload, .. } if payload == b"hello"));
        mgr.close("b", String::new()).await;
        match rx.recv().await.unwrap() {
            DispatchFrame::Update {
                workload_id,
                attempt_id,
                status,
                bytes_in,
                bytes_out,
                ..
            } => {
                assert_eq!((&*workload_id, &*attempt_id), ("wl-bytes", "b"));
                assert_eq!((bytes_in, bytes_out), (5, 3));
                assert_eq!(status, "succeeded");
            }
            other => panic!("expected Update, got {other:?}"),
        }
        assert_eq!(next_close(&mut rx).await, ("b".into(), String::new()));
        assert_eq!(sock.read(&mut request).await.unwrap(), 0, "still open");
    }

    /// A stream with a hole in it is of no use.
    #[tokio::test]
    async fn a_tunnel_that_cannot_keep_up_ends() {
        let (mgr, mut rx) = make_mgr(4);
        open(&mgr, "full", &format!("{SILENT}:443")).await;
        for _ in 0..MAILBOX_BUF {
            mgr.data("full", vec![0]).await;
        }
        assert_eq!(open_tunnels(&mgr).await, 1);
        mgr.data("full", vec![0]).await;
        assert_eq!(open_tunnels(&mgr).await, 0);
        let told = ("full".to_owned(), "upstream_too_slow".to_owned());
        assert_eq!(next_close(&mut rx).await, told);
    }

    /// iogrid/iogrid#488: at the cap the oldest tunnel goes, and only for one
    /// that may be opened.
    #[tokio::test]
    async fn tunnel_cap_evicts_oldest() {
        let (mgr, mut rx, site) = make_mgr_with_site(2).await;
        let mut socks = Vec::new();
        for attempt in ["first", "second"] {
            open(&mgr, attempt, &format!("{PUBLIC}:80")).await;
            socks.push(site.accept().await.unwrap().0);
        }
        open(&mgr, "refused", "192.168.1.1:80").await;
        assert_eq!(next_close(&mut rx).await.0, "refused");
        assert_eq!(open_tunnels(&mgr).await, 2);

        open(&mgr, "third", &format!("{PUBLIC}:80")).await;
        socks.push(site.accept().await.unwrap().0);
        let evicted = ("first".to_owned(), "evicted_for_newer".to_owned());
        assert_eq!(next_close(&mut rx).await, evicted);
        assert_eq!(socks[0].read(&mut [0u8; 1]).await.unwrap(), 0, "still open");
        for (attempt, sock) in [("second", 1), ("third", 2)] {
            mgr.data(attempt, b"x".to_vec()).await;
            socks[sock].read_exact(&mut [0u8; 1]).await.unwrap();
        }
        assert_eq!(open_tunnels(&mgr).await, 2);
    }

    // ── Tests for #633 (bytes reported on upstream-initiated close) ──────────
    //
    // These drive `pump()` directly so they bypass the SSRF guard in `open()`
    // (which blocks the loopback echo server) and exercise the real
    // byte-accounting + Update-emission path that customers' proxy traffic
    // takes in production.

    /// Helper: a oneshot-driven echo/close server. Returns the bound addr
    /// and a `TcpStream` already connected to it, ready to hand to `pump`.
    async fn connected_pair() -> (TcpStream, tokio::net::TcpListener) {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let client = TcpStream::connect(addr).await.unwrap();
        (client, listener)
    }

    #[tokio::test]
    async fn upstream_eof_first_still_emits_byte_update() {
        // Regression for #633: when the UPSTREAM closes first (server sends
        // its bytes then FINs) and the coordinator never sends a TunnelClose,
        // the pump must still emit the final Update carrying bytes_in/bytes_out
        // so billing-svc can credit the provider.
        let (client, listener) = connected_pair().await;

        // Upstream: send 5 bytes back to the daemon, then close (EOF).
        let server = tokio::spawn(async move {
            let (mut sock, _) = listener.accept().await.unwrap();
            // Read whatever the daemon writes out (bytes_out path).
            let mut buf = [0u8; 64];
            let _ = sock.read(&mut buf).await;
            sock.write_all(b"hello").await.unwrap();
            // Drop the socket → upstream EOF.
        });

        let (out_tx, mut out_rx) = mpsc::channel::<DispatchFrame>(32);
        let (mb_tx, mb_rx) = mpsc::channel::<Inbound>(8);

        // Coordinator pushes 3 bytes toward upstream (bytes_out = 3), then
        // goes SILENT — it never sends Inbound::Close. Before the fix the
        // writer loop would block here forever and no Update would be sent.
        mb_tx.send(Inbound::Data(b"abc".to_vec())).await.unwrap();

        let pump_handle = tokio::spawn(pump(
            "wl-633".to_string(),
            "aid-633".to_string(),
            client,
            mb_rx,
            out_tx,
            std::future::pending(),
        ));

        // We expect: zero or more TunnelData frames (the "hello" bytes_in),
        // then exactly one Update carrying the byte counters, then a
        // TunnelClose. Collect frames until we see the Update.
        let mut saw_update = false;
        let mut update_bytes_in = 0u64;
        let mut update_bytes_out = 0u64;
        let mut update_status = String::new();
        let deadline = tokio::time::Instant::now() + std::time::Duration::from_secs(3);
        while tokio::time::Instant::now() < deadline {
            match tokio::time::timeout(std::time::Duration::from_millis(500), out_rx.recv()).await {
                Ok(Some(DispatchFrame::Update {
                    workload_id,
                    attempt_id,
                    status,
                    bytes_in,
                    bytes_out,
                    ..
                })) => {
                    assert_eq!(workload_id, "wl-633");
                    assert_eq!(attempt_id, "aid-633");
                    update_bytes_in = bytes_in;
                    update_bytes_out = bytes_out;
                    update_status = status;
                    saw_update = true;
                    break;
                }
                Ok(Some(_)) => continue, // TunnelData / TunnelClose — keep draining.
                Ok(None) => break,
                Err(_) => break,
            }
        }

        assert!(
            saw_update,
            "pump must emit a byte-accounting Update on upstream EOF (#633)"
        );
        assert_eq!(
            update_bytes_in, 5,
            "bytes_in should reflect the 'hello' read"
        );
        assert_eq!(
            update_bytes_out, 3,
            "bytes_out should reflect the 'abc' write"
        );
        assert_eq!(
            update_status, "succeeded",
            "clean upstream EOF is a succeeded session"
        );

        // Keep the mailbox sender alive until after we've drained so the
        // writer loop exits on the reader-EOF signal, not on a dropped tx.
        drop(mb_tx);
        let _ = pump_handle.await;
        let _ = server.await;
    }

    #[tokio::test]
    async fn coordinator_close_emits_byte_update() {
        // The other close path: coordinator-initiated TunnelClose. Must also
        // carry byte counters (preserves the pre-existing #490 behaviour).
        let (client, listener) = connected_pair().await;

        let server = tokio::spawn(async move {
            let (mut sock, _) = listener.accept().await.unwrap();
            // Read the daemon's bytes_out, then sit idle (don't EOF) so the
            // ONLY way the tunnel closes is the coordinator Close below.
            let mut buf = [0u8; 64];
            let _ = sock.read(&mut buf).await;
            tokio::time::sleep(std::time::Duration::from_secs(10)).await;
            drop(sock);
        });

        let (out_tx, mut out_rx) = mpsc::channel::<DispatchFrame>(32);
        let (mb_tx, mb_rx) = mpsc::channel::<Inbound>(8);

        let pump_handle = tokio::spawn(pump(
            "wl-490".to_string(),
            "aid-490".to_string(),
            client,
            mb_rx,
            out_tx,
            std::future::pending(),
        ));

        mb_tx.send(Inbound::Data(b"hi!!".to_vec())).await.unwrap();
        // Coordinator closes the tunnel.
        mb_tx.send(Inbound::Close(String::new())).await.unwrap();

        let mut saw_update = false;
        let deadline = tokio::time::Instant::now() + std::time::Duration::from_secs(3);
        while tokio::time::Instant::now() < deadline {
            match tokio::time::timeout(std::time::Duration::from_millis(500), out_rx.recv()).await {
                Ok(Some(DispatchFrame::Update {
                    status, bytes_out, ..
                })) => {
                    assert_eq!(bytes_out, 4, "bytes_out should reflect 'hi!!'");
                    assert_eq!(status, "succeeded", "empty close_reason → succeeded");
                    saw_update = true;
                    break;
                }
                Ok(Some(_)) => continue,
                Ok(None) => break,
                Err(_) => break,
            }
        }

        assert!(
            saw_update,
            "coordinator-Close must still emit a byte Update"
        );
        drop(mb_tx);
        let _ = pump_handle.await;
        let _ = server.await;
    }

    // ── parse_port helper ────────────────────────────────────────────────────

    #[test]
    fn parse_port_extracts_correctly() {
        assert_eq!(parse_port("example.com:443"), Some(443));
        assert_eq!(parse_port("192.168.1.1:22"), Some(22));
        assert_eq!(parse_port("[::1]:80"), Some(80));
        assert_eq!(parse_port("example.com"), None);
    }
}
