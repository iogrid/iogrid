//! Real WireGuard userspace tunnel driver — VPN-529 (#529).
//!
//! Wraps Cloudflare's [`boringtun`] crate's `noise::Tunn` state machine
//! into the crate-level [`crate::Tunnel`] trait, adds a multi-peer
//! registry, runs the UDP packet pump that decapsulates inbound
//! datagrams, encrypts outbound inner packets, and hands decapsulated
//! inner packets to a pluggable [`InnerPacketSink`].
//!
//! ## Scope of this PR (VPN-529 PR-A)
//!
//! - Real per-peer WG handshake (boringtun `Tunn::new` / `decapsulate`
//!   / `encapsulate`).
//! - Roaming-aware peer endpoint tracking (recv_from updates the
//!   peer's `endpoint` so the next outbound packet goes to the
//!   correct UDP destination).
//! - Bandwidth metering via the existing crate [`Meter`] (bytes_in /
//!   bytes_out atomics).
//! - Per-peer concurrency: each peer's `Tunn` lives behind its own
//!   `Mutex` so concurrent decapsulate / encapsulate on the same peer
//!   serialise (boringtun's `Tunn` is `!Sync`), but different peers
//!   process in parallel.
//! - Peer lookup: handshake_init packets walk the peer list (every
//!   registered peer trial-decapsulates); data + cookie packets index
//!   directly on the `our-receiver-index` boringtun issued during the
//!   prior handshake.
//!
//! ## NOT in this PR (deferred to PR-B per #529 split note)
//!
//! - SNAT to the provider's home interface — [`LoggingSink`] is what
//!   currently consumes decapsulated inner packets.
//! - Userspace TCP stack (smoltcp) OR TUN device (CAP_NET_ADMIN) for
//!   actually delivering inner packets to the SOCKS5 acceptor.
//! - Outbound: today there is no producer that pushes inner packets
//!   into [`BoringTun::encapsulate_inner`]; PR-B will wire the SOCKS5
//!   return path here.
//!
//! When PR-B lands, the only change here is replacing [`LoggingSink`]
//! with the real inner-stack sink in the supervisor wiring.

use std::collections::{HashMap, HashSet};
use std::net::{Ipv4Addr, SocketAddr};
use std::sync::{Arc, Weak};

use async_trait::async_trait;
use base64::Engine;
use boringtun::noise::handshake::parse_handshake_anon;
use boringtun::noise::rate_limiter::RateLimiter;
use boringtun::noise::{Packet, Tunn, TunnResult};
use boringtun::x25519::{PublicKey, StaticSecret};
use parking_lot::{Mutex, RwLock};
use rand::rngs::OsRng;
use rand::RngCore;
use std::sync::atomic::{AtomicBool, Ordering};
use tokio::net::UdpSocket;

use crate::disguise::{is_plain, Disguise};
use crate::inner_sink::{
    InnerFamily, InnerPacket, InnerPacketSink, OutboundEncapsulator, OutboundError,
};
use crate::second_key::SecondKey;
use crate::{Meter, PeerCount, RoutingError, Tunnel, WireGuardPeer};

/// Max UDP datagram we'll accept from the WG socket. WG MTU is
/// usually 1420 (host MTU 1500 minus WG header overhead); 2 KiB
/// gives generous headroom for jumbo + cookie messages.
const RECV_BUF: usize = 2 * 1024;

/// More than this, and a phone shows first with a cookie that it is where it
/// says, which takes it five seconds. The number of boringtun's own server.
const HANDSHAKES_A_SECOND: u64 = 100;

/// Configuration handed to [`BoringTun::new`].
#[derive(Clone)]
pub struct BoringTunConfig {
    /// Our static X25519 private key — the daemon's WG identity.
    pub static_private: StaticSecret,
    /// UDP socket address the WG server binds to. Same address the
    /// ICE reporter advertises as the `host` candidate.
    pub listen_addr: SocketAddr,
}

impl std::fmt::Debug for BoringTunConfig {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("BoringTunConfig")
            .field("listen_addr", &self.listen_addr)
            .field("static_private", &"<redacted>")
            .finish()
    }
}

/// Where a phone is, and whether it speaks in disguise: then it is answered in disguise.
#[derive(Clone, Copy, Debug, PartialEq)]
struct Way {
    to: SocketAddr,
    disguised: bool,
}

/// The way out of this machine for all that the pumps send.
struct Wire {
    socket: Arc<UdpSocket>,
    meter: Arc<Meter>,
    disguise: Disguise,
}

impl Wire {
    async fn send(&self, message: &[u8], way: Way) -> std::io::Result<()> {
        self.send_within(message, way, usize::MAX).await
    }

    /// In disguise no longer than `most`; without one a message is as long as it is.
    async fn send_within(&self, message: &[u8], way: Way, most: usize) -> std::io::Result<()> {
        let n = if way.disguised {
            let packet = self.disguise.close_within(message, most);
            self.socket.send_to(&packet, way.to).await?
        } else {
            self.socket.send_to(message, way.to).await?
        };
        self.meter.bytes_out.fetch_add(n as u64, Ordering::Relaxed);
        Ok(())
    }

    /// Errors are logged but never propagated: the WG protocol is
    /// loss-tolerant at this layer.
    async fn send_back(&self, message: &[u8], way: Way) {
        if let Err(e) = self.send(message, way).await {
            tracing::warn!(error = %e, dst = %way.to, bytes = message.len(), "WG send_back failed");
        }
    }
}

/// One registered peer plus its boringtun state.
struct PeerEntry {
    /// boringtun state machine. Held behind a Mutex because Tunn is
    /// not Sync — its internal session state mutates on every
    /// decapsulate / encapsulate / update_timers call.
    tunn: Mutex<Tunn>,
    /// Base64 of the peer's static public key. Stored to copy into
    /// InnerPacket without re-encoding on every packet.
    public_key_b64: String,
    /// Last UDP endpoint we observed this peer at. Updated on every
    /// successful decapsulate; used by encapsulate to know where to
    /// send the outbound WG datagram. None until the first packet
    /// arrives (caller may still pre-populate via WireGuardPeer.endpoint).
    endpoint: RwLock<Option<Way>>,
    second_key: Option<SecondKey>,
    /// The phone has used this connection, so both ends have the same keys.
    /// Its first message does not show that: WireGuard mixes the second key in
    /// later. Until then we say nothing by ourselves, because the phone would
    /// take it for a sign of life.
    proved: AtomicBool,
}

impl PeerEntry {
    fn is_proved(&self) -> bool {
        self.proved.load(Ordering::Relaxed)
    }
}

/// A phone can have this many new connections that it has not used yet.
const MOST_WAITING: usize = 4;

/// What there is for the key of one phone.
///
/// A connection with another second key takes the place of the one that is
/// there when the phone uses it, and not before. The phone may never hear of
/// it, and anybody who knows the key can ask our server for a connection in
/// its name.
#[derive(Default)]
struct Peer {
    /// The one that is used, if there is one, and then those that wait, the
    /// newest last.
    entries: Vec<Arc<PeerEntry>>,
    /// Bytes from and to the phone through connections that are gone.
    before: (u64, u64),
}

impl Peer {
    fn used(&self) -> Option<&Arc<PeerEntry>> {
        self.entries.first().filter(|entry| entry.is_proved())
    }

    fn wait(&mut self, entry: Arc<PeerEntry>) {
        let first = usize::from(self.used().is_some());
        let waiting = &self.entries[first..];
        if waiting.len() >= MOST_WAITING {
            // Not one whose first word has been answered: its phone is about to use it.
            let silent = waiting.iter().position(|e| e.endpoint.read().is_none());
            let out = first + silent.unwrap_or(0);
            self.forget(out..out + 1);
        }
        self.entries.push(entry);
    }

    /// The phone uses this one: those before it are over.
    fn use_from_now_on(&mut self, entry: &Arc<PeerEntry>) {
        if let Some(i) = self.entries.iter().position(|e| Arc::ptr_eq(e, entry)) {
            self.forget(0..i);
        }
    }

    fn forget(&mut self, which: std::ops::Range<usize>) {
        for entry in self.entries.drain(which) {
            let (from, to) = entry.bytes();
            self.before.0 += from;
            self.before.1 += to;
        }
    }

    fn count(&self, key: &str) -> PeerCount {
        let bytes = self.entries.iter().map(|entry| entry.bytes());
        let (bytes_in, bytes_out) = bytes.fold(self.before, |a, b| (a.0 + b.0, a.1 + b.1));
        PeerCount {
            public_key: key.to_owned(),
            bytes_in,
            bytes_out,
            handshake_age: self.used().and_then(|e| e.tunn.lock().stats().0),
        }
    }
}

impl PeerEntry {
    /// From and to the phone.
    fn bytes(&self) -> (u64, u64) {
        let (_, sent, received, _, _) = self.tunn.lock().stats();
        (received as u64, sent as u64)
    }
}

/// All phones.
#[derive(Default)]
struct Phones {
    by_key: HashMap<String, Peer>,
    /// By the number that we have given to a connection, see
    /// [`next_peer_index`]. One that is gone in `by_key` is gone here too.
    by_index: HashMap<u32, Weak<PeerEntry>>,
}

type Peers = Arc<RwLock<Phones>>;

fn all_entries(peers: &Peers) -> Vec<Arc<PeerEntry>> {
    let peers = peers.read();
    let entries = peers.by_key.values().flat_map(|peer| &peer.entries);
    entries.cloned().collect()
}

/// The connections that a packet can belong to. The first word names the phone
/// for whoever has our private key, and does not say which of its connections it
/// means. Everything after it carries our number.
fn asked(
    peers: &Peers,
    packet: &Packet,
    private: &StaticSecret,
    public: &PublicKey,
) -> Vec<Arc<PeerEntry>> {
    let index = match packet {
        Packet::HandshakeInit(first_word) => {
            let Ok(phone) = parse_handshake_anon(private, public, first_word) else {
                return Vec::new();
            };
            let key = base64::engine::general_purpose::STANDARD.encode(phone.peer_static_public);
            let peers = peers.read();
            return peers
                .by_key
                .get(&key)
                .map_or_else(Vec::new, |peer| peer.entries.clone());
        }
        Packet::HandshakeResponse(p) => p.receiver_idx,
        Packet::PacketCookieReply(p) => p.receiver_idx,
        Packet::PacketData(p) => p.receiver_idx,
    };
    let peers = peers.read();
    let entry = peers.by_index.get(&(index >> 8)).and_then(Weak::upgrade);
    entry.into_iter().collect()
}

/// A packet of the phone has come through this connection.
fn has_proved(peers: &Peers, entry: &Arc<PeerEntry>, way: Way) {
    *entry.endpoint.write() = Some(way);
    if entry.proved.swap(true, Ordering::Relaxed) {
        return;
    }
    if let Some(peer) = peers.write().by_key.get_mut(&entry.public_key_b64) {
        peer.use_from_now_on(entry);
    }
    tracing::info!(peer = %entry.public_key_b64, "the phone uses its connection");
}

/// Real WireGuard tunnel driver — boringtun behind the [`Tunnel`] trait.
pub struct BoringTun {
    config: BoringTunConfig,
    /// Public key matching `config.static_private`. Cached so we don't
    /// re-derive it on every log line.
    static_public_b64: String,
    /// Live UDP socket. Populated by [`Tunnel::start`].
    socket: RwLock<Option<Arc<UdpSocket>>>,
    /// Peer registry keyed by base64 static public key.
    peers: Peers,
    /// Shutdown signal — sender held by the BoringTun, receiver in
    /// the pump task. Dropping the sender = task exit.
    shutdown_tx: Mutex<Option<tokio::sync::watch::Sender<bool>>>,
    /// Bandwidth meter shared with the rest of the routing layer.
    meter: Arc<Meter>,
    /// Inner-packet sink — where decapsulated inner packets go.
    sink: Arc<dyn InnerPacketSink>,
    /// Counts the handshakes that arrive, each one once, and asks a phone for a
    /// cookie when there are too many in a second. It must be told when a second
    /// is over ([`Tunnel::start`] does that): otherwise it would ask for cookies
    /// for ever and let nobody in (#781).
    rate_limiter: Arc<RateLimiter>,
    /// For the connections, which count each handshake again: never too many.
    no_limit: Arc<RateLimiter>,
    /// Pre-computed WireGuard MAC1 key for OUR static public key:
    /// `BLAKE2s-256("mac1----" || our_static_public_raw32)` (#762/#701).
    /// Used ONLY on the rare decap-FAIL path to recompute a handshake
    /// init's MAC1 and decide whether the client signed against our
    /// CURRENT server key (`mac1_ok=true` ⇒ unregistered/wrong CLIENT
    /// key, a binding bug) or a STALE/WRONG server key (`mac1_ok=false`
    /// ⇒ the NE baked an old server pubkey — the #760/build-186 class).
    /// Computed once at construction so the packet path never re-reads
    /// `wg.key` or re-hashes the static key.
    mac1_key: [u8; 32],
    disguise: Disguise,
}

impl std::fmt::Debug for BoringTun {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("BoringTun")
            .field("config", &self.config)
            .field("static_public_b64", &self.static_public_b64)
            .field("peers", &self.peers.read().by_key.len())
            .finish()
    }
}

impl BoringTun {
    /// Build a new BoringTun. The UDP socket isn't bound until
    /// [`Tunnel::start`] runs.
    pub fn new(config: BoringTunConfig, meter: Arc<Meter>, sink: Arc<dyn InnerPacketSink>) -> Self {
        let static_public = PublicKey::from(&config.static_private);
        let static_public_b64 =
            base64::engine::general_purpose::STANDARD.encode(static_public.as_bytes());
        let rate_limiter = Arc::new(RateLimiter::new(&static_public, HANDSHAKES_A_SECOND));
        let no_limit = Arc::new(RateLimiter::new(&static_public, u64::MAX));
        // Pre-compute the WG MAC1 key for OUR static public key once, so
        // the decap-FAIL diagnostic (#762/#701) can recompute a handshake
        // init's MAC1 without re-hashing on every dropped packet.
        let mac1_key = wg_mac1_key(static_public.as_bytes());
        let disguise = Disguise::of(static_public.as_bytes());
        Self {
            config,
            static_public_b64,
            socket: RwLock::new(None),
            peers: Peers::default(),
            shutdown_tx: Mutex::new(None),
            meter,
            sink,
            rate_limiter,
            no_limit,
            mac1_key,
            disguise,
        }
    }

    fn wire(&self, socket: Arc<UdpSocket>) -> Arc<Wire> {
        Arc::new(Wire {
            socket,
            meter: self.meter.clone(),
            disguise: self.disguise.clone(),
        })
    }

    /// Our static public key as the WG canonical base64.
    pub fn static_public_b64(&self) -> &str {
        &self.static_public_b64
    }

    /// Convenience: generate a fresh X25519 static private key. Used
    /// by tests + by the supervisor on first-pair when no key is
    /// persisted yet.
    pub fn generate_private_key() -> StaticSecret {
        let mut bytes = [0u8; 32];
        OsRng.fill_bytes(&mut bytes);
        StaticSecret::from(bytes)
    }

    /// Hand out an [`OutboundEncapsulator`] tied to this BoringTun's
    /// live peer table + UDP socket + meter. Used by sinks (notably
    /// [`crate::tun_forward::TunForwardSink`]) that need to ship
    /// packets back through the tunnel from a background task, not
    /// just inside a single `deliver` call.
    ///
    /// Returns `None` until [`Tunnel::start`] has bound the socket —
    /// callers should construct the BoringTun, `start().await?` it,
    /// then ask for the encapsulator + wire it into the sink.
    pub fn outbound_encapsulator(&self) -> Option<Arc<dyn OutboundEncapsulator>> {
        let socket = self.socket.read().as_ref().cloned()?;
        Some(Arc::new(PumpEncap {
            peers: self.peers.clone(),
            wire: self.wire(socket),
        }))
    }
}

#[async_trait]
impl Tunnel for BoringTun {
    async fn start(&self) -> Result<(), RoutingError> {
        let addr = self.config.listen_addr;
        let socket = UdpSocket::bind(addr)
            .await
            .map_err(|source| RoutingError::BindFailed { addr, source })?;
        let socket = Arc::new(socket);
        *self.socket.write() = Some(socket.clone());

        let (tx, rx) = tokio::sync::watch::channel(false);
        *self.shutdown_tx.lock() = Some(tx);

        let peers = self.peers.clone();
        let wire = self.wire(socket);
        let sink = self.sink.clone();
        let mac1_key = self.mac1_key;
        let private = self.config.static_private.clone();

        tracing::info!(
            listen = %addr,
            our_pubkey = %self.static_public_b64,
            "boringtun WG tunnel started; UDP pump entering recv loop"
        );

        // Rate-limiter reset pump (#781). boringtun's RateLimiter
        // documents `reset_count()` must run ~1/s; without it the
        // per-handshake `count` only grows, so after 10 packets the
        // responder latches `is_under_load() == true` permanently and
        // cookie-replies every handshake init forever (no client can
        // complete a handshake). Tie this task's lifetime to the same
        // shutdown watch as the UDP pump so `stop()` ends it cleanly.
        let limiter = self.rate_limiter.clone();
        let pump_limiter = self.rate_limiter.clone();
        let mut reset_shutdown = rx.clone();
        tokio::spawn(async move {
            let mut tick = tokio::time::interval(std::time::Duration::from_secs(1));
            tick.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            loop {
                tokio::select! {
                    biased;
                    res = reset_shutdown.changed() => {
                        if res.is_err() || *reset_shutdown.borrow() {
                            tracing::debug!("WG rate-limiter reset pump shutdown");
                            return;
                        }
                    }
                    _ = tick.tick() => {
                        limiter.reset_count();
                    }
                }
            }
        });

        // WG timer pump (#795 / a6bf1d46). boringtun drives ALL
        // established-session housekeeping — responder-side keepalives,
        // handshake retransmission, and session-rotation-before-expiry —
        // from `Tunn::update_timers`, which the daemon must call ~1/s.
        // The packet path only ever ran `decapsulate`, so an established
        // session was never serviced between the peer's handshakes: the
        // daemon never sent a keepalive back, so the peer's transport
        // (msg_type:4) could lapse until its NE re-handshaked. We tick
        // every peer's `update_timers` once per second and ship any
        // resulting datagram (keepalive / re-handshake init) to the peer's
        // last-observed endpoint. One that has not proved itself hears
        // nothing from us, see `PeerEntry::proved`.
        let timer_peers = self.peers.clone();
        let timer_wire = wire.clone();
        let mut timer_shutdown = rx.clone();
        tokio::spawn(async move {
            let mut tick = tokio::time::interval(std::time::Duration::from_secs(1));
            tick.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            let mut out_buf = vec![0u8; RECV_BUF];
            loop {
                tokio::select! {
                    biased;
                    res = timer_shutdown.changed() => {
                        if res.is_err() || *timer_shutdown.borrow() {
                            tracing::debug!("WG timer pump shutdown");
                            return;
                        }
                    }
                    _ = tick.tick() => {
                        // Snapshot Arcs so we never hold the peer-table
                        // lock across an await (the send below).
                        for entry in all_entries(&timer_peers) {
                            if !entry.is_proved() {
                                continue;
                            }
                            let Some(way) = *entry.endpoint.read() else {
                                continue;
                            };
                            let res = {
                                let mut tunn = entry.tunn.lock();
                                tunn.update_timers(&mut out_buf)
                            };
                            match res {
                                TunnResult::WriteToNetwork(out) => {
                                    let owned = out.to_vec();
                                    timer_wire.send_back(&owned, way).await;
                                }
                                TunnResult::Err(e) => {
                                    // ConnectionExpired etc. — boringtun has
                                    // cleared the session; the next inbound
                                    // handshake re-establishes it. Log at
                                    // debug so an idle peer doesn't spam WARN.
                                    tracing::debug!(
                                        peer = %entry.public_key_b64,
                                        error = ?e,
                                        "WG update_timers reported session expiry; awaiting re-handshake"
                                    );
                                }
                                _ => {}
                            }
                        }
                    }
                }
            }
        });

        tokio::spawn(async move {
            run_pump(wire, peers, sink, private, pump_limiter, mac1_key, rx).await;
        });
        Ok(())
    }

    async fn stop(&self) -> Result<(), RoutingError> {
        // Dropping the sender wakes the pump's cancel branch and the
        // task exits; the socket is then dropped at end of scope.
        if let Some(tx) = self.shutdown_tx.lock().take() {
            let _ = tx.send(true);
        }
        *self.socket.write() = None;
        tracing::info!("boringtun WG tunnel stopped");
        Ok(())
    }

    fn provider_public_key(&self) -> String {
        self.static_public_b64.clone()
    }

    async fn upsert_peer(&self, peer: WireGuardPeer) -> Result<(), RoutingError> {
        // IDEMPOTENT upsert (#795). A peer is keyed by its base64 static
        // public key, so a row that already exists under the SAME key is
        // the same WG identity — its `Tunn` already holds the live,
        // handshake-established session. We MUST NOT replace it: building
        // a fresh `Tunn` throws away the negotiated session keys, so the
        // peer's between-handshake transport (msg_type:4) drops until its
        // NE re-handshakes.
        //
        // This matters because the #788 reconcile pass re-upserts every
        // bound peer every `RECONCILE_INTERVAL` (60 s); before this guard
        // each tick re-keyed every live peer ("replaced existing WG peer
        // (re-keyed)"), periodically dropping the founder's connection.
        //
        // A genuine key ROTATION presents a *different* public key, which
        // is a different map entry — it lands as a fresh insert below and
        // the stale entry ages out — so skipping same-key upserts never
        // blocks a real re-key. A new SECOND key is a new connection: it
        // waits beside the old one until the phone uses it, see [`Peer`].
        // Validate the key shape regardless so a malformed key is still
        // rejected.
        let public_key = decode_public_key(&peer.public_key)?;
        // Before the peer exists, so that its first packet finds it there.
        let address = peer
            .allowed_ips
            .iter()
            .find_map(|cidr| single_address(cidr));
        self.sink.customer_added(&peer.public_key, address);
        let mut peers = self.peers.write();
        let Phones { by_key, by_index } = &mut *peers;
        let there = by_key.entry(peer.public_key.clone()).or_default();
        if there
            .entries
            .iter()
            .any(|e| e.second_key == peer.second_key)
        {
            tracing::debug!(
                peer = %peer.public_key,
                "WG peer already present; preserving live session (idempotent upsert, no re-key)"
            );
            return Ok(());
        }
        let index = next_peer_index();
        let tunn = Tunn::new(
            self.config.static_private.clone(),
            public_key,
            peer.second_key.as_ref().map(|key| key.0),
            if peer.persistent_keepalive == 0 {
                None
            } else {
                Some(peer.persistent_keepalive)
            },
            index,
            Some(self.no_limit.clone()),
        );
        let entry = Arc::new(PeerEntry {
            tunn: Mutex::new(tunn),
            public_key_b64: peer.public_key.clone(),
            endpoint: RwLock::new(peer.endpoint.map(|to| Way {
                to,
                disguised: false,
            })),
            second_key: peer.second_key,
            proved: AtomicBool::new(false),
        });
        by_index.insert(index, Arc::downgrade(&entry));
        there.wait(entry);
        by_index.retain(|_, entry| entry.strong_count() > 0);
        tracing::info!(
            peer = %peer.public_key,
            allowed_ips = ?peer.allowed_ips,
            keepalive_s = peer.persistent_keepalive,
            connections = there.entries.len(),
            "WG peer registered"
        );
        Ok(())
    }

    fn counts(&self) -> Vec<PeerCount> {
        let peers = self.peers.read();
        let peers = peers.by_key.iter();
        peers.map(|(key, peer)| peer.count(key)).collect()
    }

    fn retain_peers(&self, keep: &HashSet<String>) {
        let mut ended = Vec::new();
        self.peers.write().by_key.retain(|key, _| {
            let stays = keep.contains(key);
            if !stays {
                ended.push(key.clone());
            }
            stays
        });
        for key in &ended {
            self.sink.customer_removed(key);
            tracing::info!(peer = %key, "WG peer removed, its session has ended");
        }
    }
}

/// First byte of a packet with something in it, or with nothing.
const WG_DATA: u8 = 4;

#[allow(clippy::too_many_arguments)]
/// UDP packet pump. Loops forever until `shutdown_rx` flips. On each
/// recv:
///
///  1. Increment `meter.bytes_in` by the datagram length.
///  2. Find the connections that it can belong to, see [`asked`], and give it
///     to them. The endpoint of a phone is where a packet came from that only
///     the phone can have made.
///  3. Dispatch on the boringtun result:
///     - `WriteToNetwork(out)`: send `out` back to the peer's
///       endpoint (handshake response or cookie reply).
///     - `WriteToTunnelV4(inner, _)` / `WriteToTunnelV6(inner, _)`:
///       parse the destination IP from the inner header, build an
///       `InnerPacket`, hand it to the sink.
///     - `Done`: queued internally, nothing to do.
///     - `Err`: drop with WARN log.
///  4. Drain queued send packets via the boringtun "feed empty
///     datagram" convention (this is how `Tunn` flushes pending
///     handshake-related packets it built earlier).
async fn run_pump(
    wire: Arc<Wire>,
    peers: Peers,
    sink: Arc<dyn InnerPacketSink>,
    private: StaticSecret,
    limiter: Arc<RateLimiter>,
    // Pre-computed WG MAC1 key for OUR static public key (#762/#701),
    // used only on the decap-FAIL path to classify the failure.
    mac1_key: [u8; 32],
    mut shutdown_rx: tokio::sync::watch::Receiver<bool>,
) {
    // PR-B path (a): one outbound encapsulator the pump hands to the
    // sink so it can synthesise response packets and ship them back
    // through the WG tunnel. Constructed once, lives the pump's
    // lifetime, holds Arcs into the same socket + peer table.
    let encap = PumpEncap {
        peers: peers.clone(),
        wire: wire.clone(),
    };
    let public = PublicKey::from(&private);
    let mut recv_buf = vec![0u8; RECV_BUF];
    let mut out_buf = vec![0u8; RECV_BUF];
    loop {
        tokio::select! {
            biased;
            res = shutdown_rx.changed() => {
                if res.is_err() || *shutdown_rx.borrow() {
                    tracing::debug!("WG pump shutdown");
                    return;
                }
            }
            res = wire.socket.recv_from(&mut recv_buf) => {
                let (mut n, src) = match res {
                    Ok(v) => v,
                    Err(e) => {
                        tracing::warn!(error = %e, "WG socket recv failed; pump continuing");
                        continue;
                    }
                };
                wire.meter.bytes_in.fetch_add(n as u64, Ordering::Relaxed);
                if n == 0 {
                    // Boringtun takes an empty datagram of anybody for a call
                    // to flush the queue, and "claims" it for the first peer.
                    continue;
                }

                let asked_with = n;
                let mut way = Way { to: src, disguised: false };
                if !is_plain(&recv_buf[..n]) {
                    if let Some(length) = wire.disguise.open(&mut recv_buf[..n]) {
                        n = length;
                        way.disguised = true;
                    }
                }

                let from = Some(src.ip());
                let (theirs, is_first_word) =
                    match limiter.verify_packet(from, &recv_buf[..n], &mut out_buf) {
                        Ok(packet) => (
                            asked(&peers, &packet, &private, &public),
                            matches!(packet, Packet::HandshakeInit(_)),
                        ),
                        Err(TunnResult::WriteToNetwork(cookie)) => {
                            let to_send = cookie.to_vec();
                            if let Err(e) = wire.send_within(&to_send, way, asked_with).await {
                                tracing::warn!(error = %e, "a cookie did not go out");
                            }
                            continue;
                        }
                        Err(_) => (Vec::new(), false),
                    };

                let mut claimed = false;
                for entry in &theirs {
                    // Reset out_buf head between attempts.
                    let result = {
                        let mut tunn = entry.tunn.lock();
                        if is_first_word && !entry.is_proved() {
                            // The timer pump leaves it out, so its clock
                            // stands. A connection made at a time long gone
                            // would end at the next tick. There is nothing to
                            // send yet, whatever it says.
                            let _ = tunn.update_timers(&mut out_buf);
                        }
                        tunn.decapsulate(Some(src.ip()), &recv_buf[..n], &mut out_buf)
                    };
                    match result {
                        TunnResult::Err(_) => {
                            // Another second key, an old packet, or not the
                            // phone's at all.
                            continue;
                        }
                        TunnResult::Done => {
                            // Boringtun consumed the packet. An empty word
                            // needs the keys of both ends; a cookie, which
                            // ends here too, needs only what everybody can
                            // know, so it says nothing about who sent it.
                            if recv_buf[0] == WG_DATA {
                                has_proved(&peers, entry, way);
                            }
                            claimed = true;
                            break;
                        }
                        TunnResult::WriteToNetwork(out) => {
                            *entry.endpoint.write() = Some(way);
                            let to_send = out.to_vec();
                            wire.send_back(&to_send, way).await;
                            if entry.is_proved() {
                                // Drain queued packets — boringtun
                                // signals more pending via repeated
                                // empty-input calls.
                                drain_queued(&entry.tunn, &mut out_buf, &wire, way).await;
                            }
                            claimed = true;
                            if !is_first_word {
                                break;
                            }
                            // It does not say which second key the phone has.
                            // Each of its connections answers, and the phone
                            // takes the answer that fits.
                        }
                        TunnResult::WriteToTunnelV4(inner, dst) => {
                            has_proved(&peers, entry, way);
                            let inner_owned = inner.to_vec();
                            sink.deliver(
                                InnerPacket {
                                    family: InnerFamily::V4,
                                    payload: &inner_owned,
                                    dst_ip: dst.into(),
                                    peer_endpoint: src,
                                    peer_public_key_b64: entry.public_key_b64.clone(),
                                },
                                Some(&encap),
                            )
                            .await;
                            claimed = true;
                            break;
                        }
                        TunnResult::WriteToTunnelV6(inner, dst) => {
                            has_proved(&peers, entry, way);
                            let inner_owned = inner.to_vec();
                            sink.deliver(
                                InnerPacket {
                                    family: InnerFamily::V6,
                                    payload: &inner_owned,
                                    dst_ip: dst.into(),
                                    peer_endpoint: src,
                                    peer_public_key_b64: entry.public_key_b64.clone(),
                                },
                                Some(&encap),
                            )
                            .await;
                            claimed = true;
                            break;
                        }
                    }
                }
                if !claimed {
                    // G1 self-diagnostic (#762/#701). A datagram reached
                    // us but matched no peer. Say WHY in one line so the
                    // founder's real-iPhone failure is classifiable from
                    // the daemon log alone — no more guess-and-check
                    // round-trips per on-device fix.
                    //
                    //  - `msg_type` = WG header byte 0 (1=handshake_init,
                    //    2=response, 3=cookie, 4=transport_data).
                    //  - For handshake-inits (type 1, 148 bytes) we
                    //    recompute MAC1 keyed on OUR server static pubkey:
                    //      `mac1_ok=false` ⇒ the client signed against a
                    //        STALE/WRONG SERVER key (the NE baked an old
                    //        server pubkey — #760 / build-186 fixes THIS).
                    //      `mac1_ok=true`  ⇒ MAC1 matched our server key
                    //        but no peer static-decrypt succeeded ⇒ an
                    //        UNREGISTERED/WRONG CLIENT key (a binding bug),
                    //        NOT a server-key issue (build 186 won't help).
                    let diag = classify_decap_fail(&recv_buf[..n], &mac1_key);
                    // Tag the likely client kind from the SOURCE port so a
                    // future G1 is diagnosable from the log alone: a pinned
                    // :51820 is a desktop/kernel wg client (a red herring,
                    // per the days lost on `203.0.113.5:51820`), while an
                    // ephemeral port is the iOS NE / real phone (#797).
                    let likely_client = likely_client_for_port(src.port());
                    match diag.mac1_ok {
                        Some(true) => tracing::warn!(
                            from = %src,
                            bytes = n,
                            msg_type = diag.msg_type,
                            msg_kind = diag.msg_kind,
                            mac1_ok = true,
                            likely_client,
                            "G1 decap-fail: handshake-init MAC1 matches OUR server key \
                             but no peer static-decrypt succeeded ⇒ UNREGISTERED/WRONG \
                             CLIENT key (binding issue, NOT a server-key issue); dropping"
                        ),
                        Some(false) => tracing::warn!(
                            from = %src,
                            bytes = n,
                            msg_type = diag.msg_type,
                            msg_kind = diag.msg_kind,
                            mac1_ok = false,
                            likely_client,
                            "G1 decap-fail: handshake-init MAC1 does NOT match our server \
                             key ⇒ client signed against a STALE/WRONG SERVER key (NE baked \
                             an old server pubkey — the #760/build-186 class); dropping"
                        ),
                        None => tracing::debug!(
                            from = %src,
                            bytes = n,
                            msg_type = diag.msg_type,
                            msg_kind = diag.msg_kind,
                            likely_client,
                            "WG packet did not decapsulate against any known peer; dropping"
                        ),
                    }
                }
            }
        }
    }
}

/// After boringtun emits a WriteToNetwork, more packets may be queued
/// (cookie reply, handshake continuation). Calling decapsulate with
/// an empty datagram drains them per the boringtun API contract.
async fn drain_queued(tunn: &Mutex<Tunn>, out_buf: &mut [u8], wire: &Wire, way: Way) {
    loop {
        let res = {
            let mut t = tunn.lock();
            t.decapsulate(None, &[], out_buf)
        };
        match res {
            TunnResult::WriteToNetwork(out) => {
                let owned = out.to_vec();
                wire.send_back(&owned, way).await;
            }
            _ => break,
        }
    }
}

/// The address in a CIDR range that holds just this one (`10.66.42.3/32`).
fn single_address(cidr: &str) -> Option<Ipv4Addr> {
    cidr.strip_suffix("/32")?.parse().ok()
}

/// Parse a base64-encoded WG static public key into the x25519 type.
fn decode_public_key(b64: &str) -> Result<PublicKey, RoutingError> {
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(b64.trim())
        .map_err(|e| RoutingError::Socks5(format!("invalid base64 pubkey: {e}")))?;
    if bytes.len() != 32 {
        return Err(RoutingError::Socks5(format!(
            "WG public key must be 32 bytes, got {}",
            bytes.len()
        )));
    }
    let mut arr = [0u8; 32];
    arr.copy_from_slice(&bytes);
    Ok(PublicKey::from(arr))
}

// ---------- G1 decap-fail self-diagnostic (#762/#701) ----------

/// WireGuard `LABEL_MAC1` — the domain-separation prefix WG hashes with a
/// peer's static public key to derive the MAC1 key. Byte-identical to
/// boringtun's `LABEL_MAC1` (`noise::handshake`).
const WG_LABEL_MAC1: &[u8; 8] = b"mac1----";

/// On-wire size of a WireGuard handshake-initiation message, and the
/// offset at which its 16-byte MAC1 begins. WG message layout:
/// `[type:1][reserved:3][sender_idx:4][ephemeral:32][enc_static:48]`
/// `[enc_timestamp:28][mac1:16][mac2:16]` = 148 bytes; MAC1 covers the
/// first 116 bytes (everything before the MAC1 field). These mirror
/// boringtun's `HANDSHAKE_INIT_SZ` (148) and its `mac1_off = len - 32`.
const WG_HANDSHAKE_INIT_SZ: usize = 148;
const WG_MAC1_OFFSET: usize = WG_HANDSHAKE_INIT_SZ - 32; // 116
const WG_MAC1_LEN: usize = 16;

/// WG message type tag (header byte 0). The reserved bytes 1..4 are zero.
const WG_MSG_HANDSHAKE_INIT: u8 = 1;

/// Derive the WireGuard MAC1 key for a static public key:
/// `BLAKE2s-256("mac1----" || static_public_raw32)`. Byte-identical to
/// boringtun's `b2s_hash(LABEL_MAC1, peer_static_public)` used to build
/// each peer's `sending_mac1_key`. The daemon precomputes this ONCE for
/// its own server static key (in `BoringTun::new`) so the decap-fail
/// path never re-hashes.
fn wg_mac1_key(static_public_raw32: &[u8]) -> [u8; 32] {
    use blake2::digest::Update;
    use blake2::{Blake2s256, Digest};
    let mut h = Blake2s256::new();
    Update::update(&mut h, WG_LABEL_MAC1);
    Update::update(&mut h, static_public_raw32);
    h.finalize().into()
}

/// Compute a WireGuard MAC1 (`BLAKE2s-128`, keyed) over `msg` using a
/// precomputed MAC1 key. Byte-identical to boringtun's
/// `b2s_keyed_mac_16(key, msg)` — `Blake2sMac<U16>` keyed with the
/// 32-byte mac1 key. Used only on the rare decap-fail path.
fn wg_mac1(mac1_key: &[u8; 32], msg: &[u8]) -> [u8; WG_MAC1_LEN] {
    use blake2::digest::{FixedOutput, KeyInit, Update};
    use blake2::Blake2sMac;
    // `Blake2sMac<U16>` = WireGuard's MAC1 primitive (16-byte digest).
    let mut mac = <Blake2sMac<blake2::digest::consts::U16> as KeyInit>::new_from_slice(mac1_key)
        .expect("BLAKE2s accepts a 32-byte key");
    Update::update(&mut mac, msg);
    mac.finalize_fixed().into()
}

/// Result of classifying a datagram that decapsulated against no peer.
struct DecapFailDiag {
    /// WG header byte 0 (message type tag), or `None` for an empty datagram.
    msg_type: Option<u8>,
    /// Human-readable message kind for the log.
    msg_kind: &'static str,
    /// For handshake-inits only: did MAC1 match OUR server static key?
    /// `Some(true)`  ⇒ binding issue (unregistered/wrong CLIENT key).
    /// `Some(false)` ⇒ stale/wrong SERVER key (NE baked an old pubkey).
    /// `None`        ⇒ not a (well-formed) handshake-init — undecidable.
    mac1_ok: Option<bool>,
}

/// Classify a datagram that decapsulated against no registered peer.
/// Reads the WG message type and, for a well-formed handshake-init,
/// recomputes MAC1 against `our_mac1_key` so the log can say whether the
/// client signed against our CURRENT server key. Pure + allocation-free;
/// runs only on the (rare) decap-fail path.
fn classify_decap_fail(payload: &[u8], our_mac1_key: &[u8; 32]) -> DecapFailDiag {
    let Some(&msg_type) = payload.first() else {
        return DecapFailDiag {
            msg_type: None,
            msg_kind: "empty",
            mac1_ok: None,
        };
    };
    let msg_kind = match msg_type {
        WG_MSG_HANDSHAKE_INIT => "handshake_init",
        2 => "handshake_response",
        3 => "cookie_reply",
        4 => "transport_data",
        _ => "unknown",
    };
    // MAC1 is only carried by — and only meaningful for — a full-size
    // handshake-init. Anything else: report the type, leave mac1
    // undecidable.
    let mac1_ok = if msg_type == WG_MSG_HANDSHAKE_INIT && payload.len() == WG_HANDSHAKE_INIT_SZ {
        let computed = wg_mac1(our_mac1_key, &payload[..WG_MAC1_OFFSET]);
        let on_wire = &payload[WG_MAC1_OFFSET..WG_MAC1_OFFSET + WG_MAC1_LEN];
        Some(computed.as_slice() == on_wire)
    } else {
        None
    };
    DecapFailDiag {
        msg_type: Some(msg_type),
        msg_kind,
        mac1_ok,
    }
}

/// The WireGuard default `ListenPort`. A desktop/kernel `wg` client (or
/// any client that pins its listen port) sources its datagrams FROM this
/// port; the iOS Network Extension never pins `listenPort`, so it sources
/// from an OS-assigned EPHEMERAL port instead.
const WG_DEFAULT_LISTEN_PORT: u16 = 51820;

/// Classify the likely client kind of a decap-fail datagram from its
/// SOURCE port alone — a pure, socket-free heuristic surfaced on the
/// decap-fail log so a future G1 (the founder's iPhone VPN) is
/// diagnosable from the daemon log without guessing which on-wire flow is
/// the real phone.
///
/// G1 burned multiple days because the analyzed flow (`…:51820`) was a
/// DESKTOP `wg` client with a pinned `ListenPort` — a red herring — while
/// the real iPhone used an ephemeral cellular port (`…:51549`). The iOS
/// NE never pins its listen port, so:
///   - `src_port == 51820` ⇒ desktop/kernel wg (pinned) — NOT the iOS app.
///   - anything else (ephemeral) ⇒ mobile/iOS NE or other ephemeral client.
fn likely_client_for_port(src_port: u16) -> &'static str {
    if src_port == WG_DEFAULT_LISTEN_PORT {
        "desktop/kernel wg (pinned :51820) — NOT the iOS app"
    } else {
        "mobile/iOS NE or other ephemeral-port client"
    }
}

/// Monotonically incrementing peer index issued to boringtun on
/// upsert_peer. Boringtun uses this as the local-side WG session
/// receiver index, so it must be unique across all peers on this
/// daemon. It counts the sessions of a connection in the lowest 8 bits of
/// that index and has 24 for ours: enough for 16 million connections.
fn next_peer_index() -> u32 {
    use std::sync::atomic::AtomicU32;
    static NEXT: AtomicU32 = AtomicU32::new(1);
    NEXT.fetch_add(1, Ordering::Relaxed)
}

// ---------- PR-B path (a) outbound encapsulator ----------

/// Outbound encapsulator the pump constructs once per `run_pump`
/// invocation and hands to the sink. Holds Arcs back into the same
/// peer table + socket + meter so packets the sink synthesises are
/// encrypted with the right per-peer Tunn state and metered as outbound.
struct PumpEncap {
    peers: Peers,
    wire: Arc<Wire>,
}

#[async_trait]
impl OutboundEncapsulator for PumpEncap {
    async fn encapsulate_for_peer(
        &self,
        peer_public_key_b64: &str,
        inner_bytes: &[u8],
    ) -> Result<(), OutboundError> {
        let entry = {
            let peers = self.peers.read();
            let peer = peers
                .by_key
                .get(peer_public_key_b64)
                .ok_or_else(|| OutboundError::UnknownPeer(peer_public_key_b64.to_owned()))?;
            let used = peer.used().cloned();
            used.ok_or_else(|| OutboundError::NoEndpoint(peer_public_key_b64.to_owned()))?
        };
        let way = entry
            .endpoint
            .read()
            .ok_or_else(|| OutboundError::NoEndpoint(peer_public_key_b64.to_owned()))?;
        let mut out_buf = vec![0u8; RECV_BUF];
        let result = {
            let mut tunn = entry.tunn.lock();
            tunn.encapsulate(inner_bytes, &mut out_buf)
        };
        match result {
            TunnResult::WriteToNetwork(packet) => {
                let owned = packet.to_vec();
                self.wire
                    .send(&owned, way)
                    .await
                    .map_err(OutboundError::Send)
            }
            TunnResult::Done => Ok(()),
            TunnResult::Err(e) => Err(OutboundError::Encap(format!("{e:?}"))),
            // boringtun shouldn't emit these in response to an
            // encapsulate call (no inbound to decap); treat as
            // protocol violations.
            TunnResult::WriteToTunnelV4(..) | TunnResult::WriteToTunnelV6(..) => Err(
                OutboundError::Encap("unexpected WriteToTunnel from encapsulate".into()),
            ),
        }
    }
}

/// A customer's device for tests: the other end of the tunnel, over loopback.
#[cfg(test)]
pub(crate) mod device {
    use super::*;
    use std::time::Duration;

    /// A started server on loopback.
    pub(crate) async fn server(sink: Arc<dyn InnerPacketSink>) -> BoringTun {
        let config = BoringTunConfig {
            static_private: BoringTun::generate_private_key(),
            listen_addr: "127.0.0.1:0".parse().unwrap(),
        };
        let server = BoringTun::new(config, Arc::default(), sink);
        server.start().await.unwrap();
        server
    }

    pub(crate) fn address_of(server: &BoringTun) -> SocketAddr {
        let socket = server.socket.read();
        socket.as_ref().unwrap().local_addr().unwrap()
    }

    pub(crate) struct Device {
        pub key: String,
        tunn: Tunn,
        pub socket: UdpSocket,
        /// It speaks in this disguise, and takes only answers in it.
        pub disguise: Option<Disguise>,
    }

    impl Device {
        /// A device with a new key and a session at `server`.
        pub(crate) async fn connect(server: &BoringTun, allowed_ips: &[&str]) -> Self {
            Self::connect_as(server, allowed_ips, None).await
        }

        pub(crate) async fn connect_as(
            server: &BoringTun,
            allowed_ips: &[&str],
            disguise: Option<Disguise>,
        ) -> Self {
            let private = BoringTun::generate_private_key();
            let public = PublicKey::from(&private);
            let key = base64::engine::general_purpose::STANDARD.encode(public.as_bytes());
            let peer = WireGuardPeer {
                public_key: key.clone(),
                endpoint: None,
                allowed_ips: allowed_ips.iter().map(|s| s.to_string()).collect(),
                persistent_keepalive: 0,
                second_key: None,
            };
            server.upsert_peer(peer).await.unwrap();
            let server_key = decode_public_key(server.static_public_b64()).unwrap();
            let socket = UdpSocket::bind("127.0.0.1:0").await.unwrap();
            socket.connect(address_of(server)).await.unwrap();
            let mut device = Self {
                key,
                tunn: Tunn::new(private, server_key, None, None, next_peer_index(), None),
                socket,
                disguise,
            };
            let mut buf = [0u8; RECV_BUF];
            let init = device.tunn.format_handshake_initiation(&mut buf, false);
            let TunnResult::WriteToNetwork(init) = init else {
                panic!("no handshake: {init:?}")
            };
            device.speak(init).await;
            assert_eq!(device.receive().await, None, "the handshake's answer");
            device
        }

        async fn speak(&self, message: &[u8]) {
            let packet = match &self.disguise {
                Some(disguise) => disguise.close(message),
                None => message.to_vec(),
            };
            self.socket.send(&packet).await.unwrap();
        }

        pub(crate) async fn send(&mut self, inner: &[u8]) {
            let mut buf = [0u8; RECV_BUF];
            match self.tunn.encapsulate(inner, &mut buf) {
                TunnResult::WriteToNetwork(out) => self.speak(out).await,
                other => panic!("no packet: {other:?}"),
            };
        }

        /// The next packet out of the tunnel; `None` for a datagram without one
        /// or when none comes.
        pub(crate) async fn receive(&mut self) -> Option<Vec<u8>> {
            let (mut datagram, mut buf) = ([0u8; RECV_BUF], [0u8; RECV_BUF]);
            let wait = Duration::from_millis(500);
            let n = tokio::time::timeout(wait, self.socket.recv(&mut datagram)).await;
            let mut n = n.ok()?.unwrap();
            assert_eq!(is_plain(&datagram[..n]), self.disguise.is_none());
            if let Some(disguise) = &self.disguise {
                n = disguise
                    .open(&mut datagram[..n])
                    .expect("the disguise of ours");
            }
            match self.tunn.decapsulate(None, &datagram[..n], &mut buf) {
                TunnResult::WriteToTunnelV4(inner, _) => Some(inner.to_vec()),
                TunnResult::WriteToNetwork(out) => {
                    self.speak(out).await;
                    None
                }
                _ => None,
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::device::Device;
    use super::*;
    use crate::inner_sink::RecordingSink;
    use std::time::Duration;

    fn rand_key() -> StaticSecret {
        BoringTun::generate_private_key()
    }

    fn public_b64(s: &StaticSecret) -> String {
        let p = PublicKey::from(s);
        base64::engine::general_purpose::STANDARD.encode(p.as_bytes())
    }

    #[test]
    fn generate_private_key_yields_32_bytes() {
        let k = BoringTun::generate_private_key();
        // StaticSecret doesn't expose its bytes directly post-2.0, but
        // deriving the public key proves the secret is valid + unique.
        let p = PublicKey::from(&k);
        assert_eq!(p.as_bytes().len(), 32);
    }

    #[test]
    fn decode_public_key_round_trip() {
        let secret = rand_key();
        let b64 = public_b64(&secret);
        let decoded = decode_public_key(&b64).expect("decode ok");
        let original = PublicKey::from(&secret);
        assert_eq!(decoded.as_bytes(), original.as_bytes());
    }

    #[test]
    fn decode_public_key_rejects_wrong_length() {
        let short_b64 = base64::engine::general_purpose::STANDARD.encode([0u8; 16]);
        let err = decode_public_key(&short_b64).expect_err("should reject 16-byte key");
        match err {
            RoutingError::Socks5(msg) => assert!(msg.contains("32 bytes")),
            other => panic!("unexpected error variant: {other:?}"),
        }
    }

    // ---- G1 decap-fail self-diagnostic (#762/#701) ----

    /// Forge a REAL WireGuard handshake-initiation addressed to
    /// `server_public` by driving boringtun's own `Tunn`. boringtun
    /// MAC1s the init with `BLAKE2s("mac1----" || server_public)`, so an
    /// init built toward our server key carries a MAC1 that must verify
    /// against `wg_mac1_key(our_key)`, and one built toward a DIFFERENT
    /// key must not. This exercises the exact primitive the on-device
    /// client uses — no hand-rolled crypto in the test.
    fn forge_handshake_init(server_public: &PublicKey) -> Vec<u8> {
        let client_key = rand_key();
        let mut client = Tunn::new(client_key, *server_public, None, None, 7, None);
        let mut buf = [0u8; RECV_BUF];
        match client.format_handshake_initiation(&mut buf, false) {
            TunnResult::WriteToNetwork(p) => p.to_vec(),
            other => panic!("unexpected handshake-init result: {other:?}"),
        }
    }

    #[test]
    fn mac1_key_matches_boringtun_label_hash() {
        // `wg_mac1_key` must equal boringtun's `b2s_hash(LABEL_MAC1, pk)`.
        // We verify indirectly but rigorously: a real init toward this
        // key MUST verify against the key we derive. (A direct vector is
        // covered by the positive case below; this guards the helper in
        // isolation against an off-by-one in the label / order.)
        let server = rand_key();
        let server_pub = PublicKey::from(&server);
        let key = wg_mac1_key(server_pub.as_bytes());
        // Re-deriving is deterministic.
        assert_eq!(key, wg_mac1_key(server_pub.as_bytes()));
        // A different key yields a different mac1 key.
        let other = PublicKey::from(&rand_key());
        assert_ne!(key, wg_mac1_key(other.as_bytes()));
    }

    #[test]
    fn classify_decap_fail_correct_server_key_is_mac1_ok_true() {
        // A handshake-init MAC1'd against OUR server key ⇒ mac1_ok=true
        // ⇒ "the client signed against our CURRENT server key; the
        // failure is a CLIENT-key/binding issue, not a server-key one."
        let server = rand_key();
        let server_pub = PublicKey::from(&server);
        let our_mac1_key = wg_mac1_key(server_pub.as_bytes());

        let init = forge_handshake_init(&server_pub);
        assert_eq!(init.len(), WG_HANDSHAKE_INIT_SZ, "real init is 148 bytes");
        assert_eq!(init[0], WG_MSG_HANDSHAKE_INIT, "type byte is 1");

        let diag = classify_decap_fail(&init, &our_mac1_key);
        assert_eq!(diag.msg_type, Some(WG_MSG_HANDSHAKE_INIT));
        assert_eq!(diag.msg_kind, "handshake_init");
        assert_eq!(
            diag.mac1_ok,
            Some(true),
            "init MAC1'd to our server key must verify against our mac1 key"
        );
    }

    #[test]
    fn classify_decap_fail_wrong_server_key_is_mac1_ok_false() {
        // The SAME init, evaluated against a DIFFERENT server key (the
        // stale-server-key scenario: the NE baked an old/wrong server
        // pubkey) ⇒ mac1_ok=false ⇒ build-186 (recreate-manager) is the
        // fix; a re-bind would NOT help.
        let registered_server = rand_key();
        let registered_pub = PublicKey::from(&registered_server);
        // The init the "client" actually sent — addressed to the
        // registered server key.
        let init = forge_handshake_init(&registered_pub);

        // But OUR daemon now runs a DIFFERENT static key (rotated).
        let our_rotated = rand_key();
        let our_mac1_key = wg_mac1_key(PublicKey::from(&our_rotated).as_bytes());

        let diag = classify_decap_fail(&init, &our_mac1_key);
        assert_eq!(diag.msg_type, Some(WG_MSG_HANDSHAKE_INIT));
        assert_eq!(
            diag.mac1_ok,
            Some(false),
            "init MAC1'd to a different server key must NOT verify against ours"
        );
    }

    #[test]
    fn classify_decap_fail_non_handshake_msg_types() {
        let key = wg_mac1_key(PublicKey::from(&rand_key()).as_bytes());

        // Empty datagram.
        let d = classify_decap_fail(&[], &key);
        assert_eq!(d.msg_type, None);
        assert_eq!(d.msg_kind, "empty");
        assert_eq!(d.mac1_ok, None);

        // Handshake-response (type 2) — MAC1 carried but we don't verify
        // it (only inits carry a MAC1 keyed on the *responder*'s key).
        let d = classify_decap_fail(&[2u8, 0, 0, 0], &key);
        assert_eq!(d.msg_type, Some(2));
        assert_eq!(d.msg_kind, "handshake_response");
        assert_eq!(d.mac1_ok, None);

        // Cookie-reply (type 3).
        let d = classify_decap_fail(&[3u8, 0, 0, 0], &key);
        assert_eq!(d.msg_kind, "cookie_reply");
        assert_eq!(d.mac1_ok, None);

        // Transport-data (type 4) — the common "no session" case.
        let d = classify_decap_fail(&[4u8, 0, 0, 0, 0, 0, 0, 0], &key);
        assert_eq!(d.msg_kind, "transport_data");
        assert_eq!(d.mac1_ok, None);

        // Unknown type.
        let d = classify_decap_fail(&[0x99u8, 1, 2, 3], &key);
        assert_eq!(d.msg_type, Some(0x99));
        assert_eq!(d.msg_kind, "unknown");
        assert_eq!(d.mac1_ok, None);
    }

    #[test]
    fn classify_decap_fail_handshake_init_wrong_size_is_undecidable() {
        // A type-1 byte but NOT 148 bytes ⇒ malformed/truncated ⇒ we
        // can't read a MAC1 ⇒ mac1_ok=None (report the type, don't guess).
        let key = wg_mac1_key(PublicKey::from(&rand_key()).as_bytes());
        let mut truncated = vec![0u8; 100];
        truncated[0] = WG_MSG_HANDSHAKE_INIT;
        let d = classify_decap_fail(&truncated, &key);
        assert_eq!(d.msg_type, Some(WG_MSG_HANDSHAKE_INIT));
        assert_eq!(d.msg_kind, "handshake_init");
        assert_eq!(d.mac1_ok, None, "short init can't be MAC1-checked");
    }

    #[test]
    fn likely_client_for_port_distinguishes_desktop_from_mobile() {
        // The whole point of #797: the decap-fail log must say WHICH
        // on-wire flow it is so a future G1 isn't mis-diagnosed.
        //
        // Pinned default WG ListenPort ⇒ desktop/kernel `wg` client
        // (the `203.0.113.5:51820` red herring that cost days).
        assert_eq!(
            likely_client_for_port(51820),
            "desktop/kernel wg (pinned :51820) — NOT the iOS app",
        );
        // Ephemeral cellular port ⇒ the real iPhone NE
        // (`198.51.100.20:51549`). The NE never pins listenPort.
        assert_eq!(
            likely_client_for_port(51549),
            "mobile/iOS NE or other ephemeral-port client",
        );
        // Spot-check the ephemeral range boundaries + adjacent-to-pinned
        // ports: only the exact default maps to desktop.
        for p in [1u16, 1024, 32768, 51819, 51821, 60000, 65535] {
            assert_eq!(
                likely_client_for_port(p),
                "mobile/iOS NE or other ephemeral-port client",
                "port {p} must be classified as ephemeral/mobile",
            );
        }
    }

    #[tokio::test]
    async fn start_and_stop_bind_and_release_socket() {
        let config = BoringTunConfig {
            static_private: rand_key(),
            listen_addr: "127.0.0.1:0".parse().unwrap(),
        };
        let bt = BoringTun::new(
            config,
            Arc::new(Meter::default()),
            Arc::new(RecordingSink::default()),
        );
        bt.start().await.expect("start ok");
        // Pump task is spawned; stop signals it.
        bt.stop().await.expect("stop ok");
        // After stop, the socket Arc inside BoringTun is dropped.
        assert!(bt.socket.read().is_none());
    }

    #[tokio::test]
    async fn upsert_peer_is_idempotent_and_preserves_live_session() {
        // #795: re-upserting an EXISTING peer (same key) must NOT build a
        // fresh `Tunn` — doing so throws away the established WG session and
        // drops the peer's transport until it re-handshakes. The reconcile
        // pass re-upserts every bound peer every 60 s, so this is the hot
        // path that was periodically dropping the founder's connection.
        let config = BoringTunConfig {
            static_private: rand_key(),
            listen_addr: "127.0.0.1:0".parse().unwrap(),
        };
        let bt = BoringTun::new(
            config,
            Arc::new(Meter::default()),
            Arc::new(RecordingSink::default()),
        );
        let peer_key_a = rand_key();
        let peer_b64 = public_b64(&peer_key_a);
        let p = WireGuardPeer {
            public_key: peer_b64.clone(),
            endpoint: Some("203.0.113.5:51820".parse().unwrap()),
            allowed_ips: vec!["10.0.0.2/32".into()],
            persistent_keepalive: 25,
            second_key: None,
        };
        bt.upsert_peer(p.clone()).await.expect("upsert ok");
        assert_eq!(bt.peers.read().by_key.len(), 1, "one peer registered");
        // Grab the Arc identity of the registered PeerEntry — it owns the
        // live `Tunn`. A genuine "replace" would swap this for a new Arc.
        let entry_before = bt.peers.read().by_key[&peer_b64].entries[0].clone();

        // Re-upsert the SAME key: must be a no-op on the entry (idempotent),
        // preserving the exact same `Tunn` (and thus the live session).
        bt.upsert_peer(p).await.expect("re-upsert ok");
        assert_eq!(
            bt.peers.read().by_key.len(),
            1,
            "still one peer after re-upsert"
        );
        let entry_after = bt.peers.read().by_key[&peer_b64].entries[0].clone();
        assert!(
            Arc::ptr_eq(&entry_before, &entry_after),
            "re-upsert MUST preserve the existing PeerEntry (live session), not re-key it"
        );

        // A genuinely DIFFERENT key is a different identity → a fresh entry,
        // so real key rotation is never blocked by the same-key guard.
        let peer_key_c = rand_key();
        let peer_c_b64 = public_b64(&peer_key_c);
        bt.upsert_peer(WireGuardPeer {
            public_key: peer_c_b64.clone(),
            endpoint: None,
            allowed_ips: vec!["10.0.0.3/32".into()],
            persistent_keepalive: 25,
            second_key: None,
        })
        .await
        .expect("upsert new key ok");
        assert_eq!(
            bt.peers.read().by_key.len(),
            2,
            "a different key adds a new peer"
        );
    }

    #[tokio::test]
    async fn upsert_peer_rejects_malformed_key_even_when_present() {
        // The key-shape validation must run before the idempotency check so a
        // malformed key is rejected regardless of map state.
        let config = BoringTunConfig {
            static_private: rand_key(),
            listen_addr: "127.0.0.1:0".parse().unwrap(),
        };
        let bt = BoringTun::new(
            config,
            Arc::new(Meter::default()),
            Arc::new(RecordingSink::default()),
        );
        let err = bt
            .upsert_peer(WireGuardPeer {
                public_key: "not-valid-base64-or-32-bytes".into(),
                endpoint: None,
                allowed_ips: vec![],
                persistent_keepalive: 25,
                second_key: None,
            })
            .await
            .expect_err("malformed key must be rejected");
        let _ = err;
        assert_eq!(
            bt.peers.read().by_key.len(),
            0,
            "no peer registered for a bad key"
        );
    }

    /// Stand up two BoringTun instances (server + client) wired
    /// together over UDP loopback, drive a real WG handshake, and
    /// verify the server's RecordingSink receives the client's
    /// inner IPv4 packet decapsulated. This is the integration
    /// proof that the protocol layer works end-to-end — without it
    /// every other test could pass against a stubbed Tunn.
    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn end_to_end_handshake_decapsulates_inner_packet() {
        // -- Server (provider) side --
        let server_key = rand_key();
        let server_public_b64 = public_b64(&server_key);
        let server_sink = Arc::new(RecordingSink::default());
        let server_cfg = BoringTunConfig {
            static_private: server_key.clone(),
            listen_addr: "127.0.0.1:0".parse().unwrap(),
        };
        let server_meter = Arc::new(Meter::default());
        let server = Arc::new(BoringTun::new(
            server_cfg,
            server_meter.clone(),
            server_sink.clone(),
        ));
        server.start().await.unwrap();
        let server_addr = server.socket.read().as_ref().unwrap().local_addr().unwrap();

        // -- Client (customer) side --
        let client_key = rand_key();
        let client_public_b64 = public_b64(&client_key);

        // Register peers in each other's tables. The server learns
        // about the client; the client learns about the server.
        server
            .upsert_peer(WireGuardPeer {
                public_key: client_public_b64.clone(),
                endpoint: None,
                allowed_ips: vec!["10.0.0.2/32".into()],
                persistent_keepalive: 0,
                second_key: None,
            })
            .await
            .unwrap();

        // The client side just needs a Tunn instance and a UDP socket;
        // we don't need a full BoringTun struct for the customer in
        // this test — that's PR-B territory (SDK / desktop client).
        let server_public_x25519 = PublicKey::from(&server_key);
        let mut client_tunn = Tunn::new(
            client_key,
            server_public_x25519,
            None,
            None,
            42, // arbitrary client-side index
            None,
        );
        let client_sock = UdpSocket::bind("127.0.0.1:0").await.unwrap();

        // 1) Client initiates handshake.
        let mut buf = [0u8; RECV_BUF];
        let init = match client_tunn.format_handshake_initiation(&mut buf, false) {
            TunnResult::WriteToNetwork(p) => p.to_vec(),
            other => panic!("client handshake init unexpected: {other:?}"),
        };
        client_sock.send_to(&init, server_addr).await.unwrap();

        // 2) Server's pump receives + responds. Give it a moment.
        let mut recv = [0u8; RECV_BUF];
        let recv_fut = client_sock.recv_from(&mut recv);
        let (n, _from) = tokio::time::timeout(Duration::from_secs(2), recv_fut)
            .await
            .expect("server should respond within 2s")
            .expect("recv ok");
        assert!(n > 0);

        // 3) Feed the server's response into the client tunnel.
        let mut decap_out = [0u8; RECV_BUF];
        match client_tunn.decapsulate(Some(server_addr.ip()), &recv[..n], &mut decap_out) {
            TunnResult::Done => { /* handshake complete on client side */ }
            TunnResult::WriteToNetwork(_) => { /* continuation, also fine */ }
            other => panic!("client decap of server response unexpected: {other:?}"),
        }

        // 4) Client encrypts + sends an inner IPv4 packet (a minimal
        //    20-byte header with src=10.0.0.2 dst=10.0.0.1).
        let inner = build_minimal_ipv4([10, 0, 0, 2], [10, 0, 0, 1], &[0x42, 0x42, 0x42, 0x42]);
        let mut wg_out = [0u8; RECV_BUF];
        let wg_packet = match client_tunn.encapsulate(&inner, &mut wg_out) {
            TunnResult::WriteToNetwork(p) => p.to_vec(),
            other => panic!("client encapsulate unexpected: {other:?}"),
        };
        client_sock.send_to(&wg_packet, server_addr).await.unwrap();

        // 5) Wait for the server's pump to decapsulate + deliver.
        for _ in 0..2 * HANDSHAKES_A_SECOND {
            if server_sink.count() > 0 {
                break;
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }

        let snap = server_sink.snapshot();
        assert!(
            !snap.is_empty(),
            "server sink should have received the inner packet"
        );
        let first = &snap[0];
        assert_eq!(first.family, InnerFamily::V4);
        assert_eq!(first.peer_public_key_b64, client_public_b64);
        // Sanity-check the inner packet has our 4-byte payload at the
        // tail (after the 20-byte IPv4 header).
        assert_eq!(&first.payload[20..24], &[0x42, 0x42, 0x42, 0x42]);
        // Server metered the inbound bytes — handshake + data packet.
        assert!(
            server_meter.bytes_in.load(Ordering::Relaxed) > 0,
            "server bytes_in should be > 0"
        );
        // Handshake response counted as bytes_out.
        assert!(
            server_meter.bytes_out.load(Ordering::Relaxed) > 0,
            "server bytes_out should be > 0"
        );
        // And per customer: only what they sent, without the handshake.
        let [count] = &server.counts()[..] else {
            panic!("one customer is there");
        };
        assert_eq!(count.public_key, client_public_b64);
        assert_eq!(count.bytes_in, 24, "one inner packet of 24 bytes");
        assert!(count
            .handshake_age
            .is_some_and(|age| age < Duration::from_secs(60)));
        // Cross-confirm against `server_public_b64` — silences
        // the unused-variable warning + asserts our key derivation.
        assert_eq!(
            server.static_public_b64(),
            server_public_b64,
            "server public key matches derivation"
        );

        server.stop().await.unwrap();
    }

    /// PR-B path (a) headline test — full round trip through the WG
    /// stack:
    ///
    ///   1. Server-side `BoringTun` started with [`IcmpEchoSink`].
    ///   2. Real boringtun `Tunn` on the client; WG handshake +
    ///      key exchange complete over 127.0.0.1 UDP.
    ///   3. Client encrypts an IPv4 ICMPv4 echo-request with
    ///      identifier `0x4242` + sequence 1 and sends it.
    ///   4. Server pump decapsulates → IcmpEchoSink builds the
    ///      echo-reply → encapsulates via PumpEncap → ships back.
    ///   5. Client receives the outbound UDP, decapsulates, and
    ///      verifies the inner is an ICMPv4 echo-reply (type 0)
    ///      with the same identifier + sequence + payload.
    ///
    /// This is the strongest possible "the data plane works"
    /// signal short of an on-cluster smoke against a real customer
    /// SDK — every layer (decap → process → encap → wire) actually
    /// fires under the real Tunn state machine.
    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn end_to_end_icmp_echo_round_trip_through_pump() {
        // -- Server (provider) --
        let server_key = rand_key();
        let server_sink = Arc::new(crate::IcmpEchoSink);
        let server_cfg = BoringTunConfig {
            static_private: server_key.clone(),
            listen_addr: "127.0.0.1:0".parse().unwrap(),
        };
        let server_meter = Arc::new(Meter::default());
        let server = Arc::new(BoringTun::new(
            server_cfg,
            server_meter.clone(),
            server_sink,
        ));
        server.start().await.unwrap();
        let server_addr = server.socket.read().as_ref().unwrap().local_addr().unwrap();

        // -- Client --
        let client_key = rand_key();
        let client_public_b64 = public_b64(&client_key);
        server
            .upsert_peer(WireGuardPeer {
                public_key: client_public_b64.clone(),
                endpoint: None,
                allowed_ips: vec!["10.0.0.2/32".into()],
                persistent_keepalive: 0,
                second_key: None,
            })
            .await
            .unwrap();

        let server_public_x25519 = PublicKey::from(&server_key);
        let mut client_tunn = Tunn::new(client_key, server_public_x25519, None, None, 42, None);
        let client_sock = UdpSocket::bind("127.0.0.1:0").await.unwrap();

        // -- WG handshake --
        let mut buf = [0u8; RECV_BUF];
        let init = match client_tunn.format_handshake_initiation(&mut buf, false) {
            TunnResult::WriteToNetwork(p) => p.to_vec(),
            other => panic!("client handshake init unexpected: {other:?}"),
        };
        client_sock.send_to(&init, server_addr).await.unwrap();

        let mut recv = [0u8; RECV_BUF];
        let (n, _from) =
            tokio::time::timeout(Duration::from_secs(2), client_sock.recv_from(&mut recv))
                .await
                .expect("server should respond within 2s")
                .expect("recv ok");
        let mut decap_out = [0u8; RECV_BUF];
        match client_tunn.decapsulate(Some(server_addr.ip()), &recv[..n], &mut decap_out) {
            TunnResult::Done | TunnResult::WriteToNetwork(_) => {}
            other => panic!("client decap of server response unexpected: {other:?}"),
        }

        // -- Encapsulate ICMPv4 echo-request: 10.0.0.2 → 10.0.0.1 --
        let echo_request =
            build_icmp_echo_request([10, 0, 0, 2], [10, 0, 0, 1], 0x4242, 1, b"icmp-test");
        let mut wg_out = [0u8; RECV_BUF];
        let wg_packet = match client_tunn.encapsulate(&echo_request, &mut wg_out) {
            TunnResult::WriteToNetwork(p) => p.to_vec(),
            other => panic!("client encapsulate unexpected: {other:?}"),
        };
        client_sock.send_to(&wg_packet, server_addr).await.unwrap();

        // -- Receive the echo-reply --
        let mut reply_buf = [0u8; RECV_BUF];
        let (rn, _) = tokio::time::timeout(
            Duration::from_secs(2),
            client_sock.recv_from(&mut reply_buf),
        )
        .await
        .expect("server should send echo reply within 2s")
        .expect("recv ok");
        let mut inner_out = [0u8; RECV_BUF];
        let inner =
            match client_tunn.decapsulate(Some(server_addr.ip()), &reply_buf[..rn], &mut inner_out)
            {
                TunnResult::WriteToTunnelV4(p, _) => p.to_vec(),
                other => panic!("client decap of echo reply unexpected: {other:?}"),
            };
        // Verify ICMPv4 echo-reply structure.
        assert_eq!(inner[0] >> 4, 4, "IPv4");
        assert_eq!(inner[9], 1, "protocol ICMPv4");
        assert_eq!(&inner[12..16], &[10, 0, 0, 1], "src swapped to daemon IP");
        assert_eq!(&inner[16..20], &[10, 0, 0, 2], "dst back to client");
        assert_eq!(inner[20], 0, "ICMP type echo-reply (0)");
        // Identifier + sequence + payload preserved.
        assert_eq!(&inner[24..28], &[0x42, 0x42, 0x00, 0x01]);
        assert_eq!(&inner[28..28 + b"icmp-test".len()], b"icmp-test");

        server.stop().await.unwrap();
    }

    fn endpoint(server: &BoringTun, device: &Device) -> Option<SocketAddr> {
        let way = *server.peers.read().by_key[&device.key].entries[0]
            .endpoint
            .read();
        way.map(|way| way.to)
    }

    async fn settle() {
        tokio::time::sleep(Duration::from_millis(100)).await;
    }

    /// Answers go where the customer is. Only a packet that he has sent, with
    /// his key, can say that he is somewhere else.
    /// It is answered as it speaks, and can change that at any time.
    #[tokio::test]
    async fn a_phone_in_disguise() {
        let server = device::server(Arc::new(crate::inner_sink::LoggingSink)).await;
        let disguise = server.disguise.clone();
        let mut phone =
            Device::connect_as(&server, &["10.66.0.9/32"], Some(disguise.clone())).await;
        let packet = build_minimal_ipv4([10, 66, 0, 9], [9, 9, 9, 9], &[7; 900]);
        let back = server.outbound_encapsulator().unwrap();
        for disguise in [Some(disguise.clone()), None, Some(disguise)] {
            phone.disguise = disguise;
            phone.send(&packet).await;
            settle().await;
            for length in [1, 900, 1380] {
                let answer = build_minimal_ipv4([9, 9, 9, 9], [10, 66, 0, 9], &vec![5; length]);
                back.encapsulate_for_peer(&phone.key, &answer)
                    .await
                    .unwrap();
                assert_eq!(phone.receive().await, Some(answer));
            }
        }
        server.stop().await.unwrap();
    }

    #[tokio::test]
    async fn only_the_customer_can_move_his_endpoint() {
        let server = device::server(Arc::new(RecordingSink::default())).await;
        let mut customer = Device::connect(&server, &[]).await;
        let packet = build_minimal_ipv4([10, 66, 0, 2], [1, 1, 1, 1], b"x");
        customer.send(&packet).await;
        settle().await;
        let home = customer.socket.local_addr().unwrap();
        assert_eq!(endpoint(&server, &customer), Some(home));

        let to = device::address_of(&server);
        let outsider = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        outsider.send_to(&[], to).await.unwrap();
        outsider.send_to(&[4; 64], to).await.unwrap();
        settle().await;
        assert_eq!(endpoint(&server, &customer), Some(home));

        // So many handshakes of an unknown key that the server answers with
        // cookies.
        let init = forge_handshake_init(&decode_public_key(server.static_public_b64()).unwrap());
        for _ in 0..2 * HANDSHAKES_A_SECOND {
            outsider.send_to(&init, to).await.unwrap();
        }
        let mut answer = [0u8; RECV_BUF];
        let wait = Duration::from_secs(2);
        let n = tokio::time::timeout(wait, outsider.recv(&mut answer)).await;
        assert!(n.unwrap().unwrap() > 0);
        assert_eq!(answer[0], WG_COOKIE_REPLY);
        settle().await;
        assert_eq!(endpoint(&server, &customer), Some(home));

        // The customer changes his network.
        customer.socket = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        customer.socket.connect(to).await.unwrap();
        customer.send(&packet).await;
        settle().await;
        let elsewhere = customer.socket.local_addr().unwrap();
        assert_ne!(elsewhere, home);
        assert_eq!(endpoint(&server, &customer), Some(elsewhere));
    }

    #[test]
    fn only_a_range_of_one_address_is_a_customers() {
        let one = Some(Ipv4Addr::new(10, 66, 42, 3));
        assert_eq!(single_address("10.66.42.3/32"), one);
        for other in [
            "",
            "/32",
            "0.0.0.0/0",
            "10.66.42.0/24",
            "10.66.42.3",
            "::1/32",
        ] {
            assert_eq!(single_address(other), None, "{other}");
        }
    }

    /// IPv4 + ICMPv4 echo-request builder for the E2E test. Computes
    /// both checksums.
    fn build_icmp_echo_request(
        src: [u8; 4],
        dst: [u8; 4],
        identifier: u16,
        sequence: u16,
        data: &[u8],
    ) -> Vec<u8> {
        let icmp_len = 8 + data.len();
        let total_len = 20 + icmp_len;
        let mut p = Vec::with_capacity(total_len);
        p.push(0x45); // ver 4, IHL 5
        p.push(0x00);
        p.extend_from_slice(&(total_len as u16).to_be_bytes());
        p.extend_from_slice(&[0x00, 0x00]); // id
        p.extend_from_slice(&[0x40, 0x00]); // flags+frag
        p.push(64);
        p.push(1); // ICMPv4
        p.extend_from_slice(&[0, 0]); // header checksum
        p.extend_from_slice(&src);
        p.extend_from_slice(&dst);
        // Header checksum
        let hcs = ones_complement_16(&p[..20]);
        p[10] = (hcs >> 8) as u8;
        p[11] = (hcs & 0xff) as u8;
        // ICMPv4 echo-request
        p.push(8);
        p.push(0);
        p.extend_from_slice(&[0, 0]); // checksum
        p.extend_from_slice(&identifier.to_be_bytes());
        p.extend_from_slice(&sequence.to_be_bytes());
        p.extend_from_slice(data);
        let ics = ones_complement_16(&p[20..]);
        p[22] = (ics >> 8) as u8;
        p[23] = (ics & 0xff) as u8;
        p
    }

    fn ones_complement_16(bytes: &[u8]) -> u16 {
        let mut sum: u32 = 0;
        let mut i = 0;
        while i + 1 < bytes.len() {
            sum += u16::from_be_bytes([bytes[i], bytes[i + 1]]) as u32;
            i += 2;
        }
        if i < bytes.len() {
            sum += (bytes[i] as u32) << 8;
        }
        while (sum >> 16) != 0 {
            sum = (sum & 0xffff) + (sum >> 16);
        }
        !(sum as u16)
    }

    /// Construct a minimal IPv4 packet with the given source / dest
    /// and payload. The IHL is 5 (no options); TTL 64; protocol 17
    /// (UDP) for plausibility though the payload bytes are bogus.
    fn build_minimal_ipv4(src: [u8; 4], dst: [u8; 4], payload: &[u8]) -> Vec<u8> {
        let total_len = 20u16 + payload.len() as u16;
        let mut p = Vec::with_capacity(total_len as usize);
        p.push(0x45); // version 4, IHL 5
        p.push(0x00); // DSCP/ECN
        p.extend_from_slice(&total_len.to_be_bytes());
        p.extend_from_slice(&[0u8; 2]); // identification
        p.extend_from_slice(&[0x40, 0x00]); // flags+frag
        p.push(64); // TTL
        p.push(17); // protocol UDP
        p.extend_from_slice(&[0u8; 2]); // header checksum (zero — recipient may or may not verify)
        p.extend_from_slice(&src);
        p.extend_from_slice(&dst);
        p.extend_from_slice(payload);
        p
    }

    /// Spawn a one-shot-per-connection TCP server that answers every
    /// `GET .../bound-sessions` with the SAME single bound session (the
    /// supplied customer key). Returns its `host:port`. Models the prod
    /// vpn-svc closely enough to drive the REAL reconcile pass; held
    /// constant so a re-key on a later tick would be a detectable change.
    async fn spawn_bound_sessions_fake(customer_key_b64: String) -> String {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let body = format!(
            concat!(
                "{{\"provider_id\":\"throwaway\",\"count\":1,\"sessions\":[",
                "{{\"session_id\":\"derisk-0001\",\"customer_id\":\"derisk-cust\",",
                "\"region\":\"us-east-1\",\"current_provider_id\":\"throwaway\",",
                "\"customer_wg_public_key\":\"{}\"}}]}}"
            ),
            customer_key_b64
        );
        tokio::spawn(async move {
            loop {
                let (mut sock, _) = match listener.accept().await {
                    Ok(v) => v,
                    Err(_) => return,
                };
                let body = body.clone();
                tokio::spawn(async move {
                    let mut buf = vec![0u8; 4096];
                    let _ = sock.read(&mut buf).await;
                    let resp = format!(
                        "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{}",
                        body.len(),
                        body
                    );
                    let _ = sock.write_all(resp.as_bytes()).await;
                });
            }
        });
        format!("http://{addr}")
    }

    /// #795 de-risk (real-binary path): drive the ACTUAL
    /// `peer_binder::reconcile_bound_peers` against a REAL `BoringTun`
    /// TWICE — mirroring the daemon's startup pass and a later 60s tick —
    /// and prove the second pass is IDEMPOTENT: the live `PeerEntry` (which
    /// owns the handshake-established `Tunn`) is the exact same Arc, i.e.
    /// the peer is NOT re-keyed. Before the fix, the second reconcile
    /// replaced the `Tunn` and dropped the founder's transport every 60s.
    #[tokio::test]
    async fn reconcile_twice_against_real_boringtun_does_not_rekey_live_peer() {
        // The customer (client) key the fake vpn-svc reports as bound.
        let client_key_b64 = public_b64(&rand_key());
        let base = spawn_bound_sessions_fake(client_key_b64.clone()).await;
        let bound_url = format!("{base}/v1/vpn/providers/throwaway/bound-sessions");

        // A real BoringTun — same type the daemon runs in prod.
        let bt = BoringTun::new(
            BoringTunConfig {
                static_private: rand_key(),
                listen_addr: "127.0.0.1:0".parse().unwrap(),
            },
            Arc::new(Meter::default()),
            Arc::new(RecordingSink::default()),
        );
        let http = reqwest::Client::new();

        // PASS 1 — the daemon-restart / startup recovery pass: the map is
        // empty, so the bound peer must be (re-)derived into it.
        let (n1, _) = crate::peer_binder::reconcile_bound_peers(
            &http,
            &bound_url,
            &bt,
            &mut Default::default(),
            &mut Default::default(),
        )
        .await
        .expect("first reconcile ok");
        assert_eq!(n1, 1, "startup reconcile must re-derive the one bound peer");
        assert_eq!(
            bt.peers.read().by_key.len(),
            1,
            "peer present after startup recovery"
        );
        let entry_after_first = bt.peers.read().by_key[&client_key_b64].entries[0].clone();

        // PASS 2 — the periodic 60s tick: the peer is already present. The
        // reconcile still reports it re-derived the live peer (count == 1),
        // but the underlying PeerEntry/Tunn MUST be preserved (no re-key).
        let (n2, _) = crate::peer_binder::reconcile_bound_peers(
            &http,
            &bound_url,
            &bt,
            &mut Default::default(),
            &mut Default::default(),
        )
        .await
        .expect("second reconcile ok");
        assert_eq!(n2, 1, "periodic reconcile still accounts for the live peer");
        assert_eq!(
            bt.peers.read().by_key.len(),
            1,
            "still exactly one peer (no churn)"
        );
        let entry_after_second = bt.peers.read().by_key[&client_key_b64].entries[0].clone();

        assert!(
            Arc::ptr_eq(&entry_after_first, &entry_after_second),
            "the periodic reconcile MUST preserve the live Tunn — re-keying it \
             every tick is the #795 regression that dropped the founder's transport"
        );
    }

    /// First byte of a WireGuard cookie reply.
    const WG_COOKIE_REPLY: u8 = 3;

    /// A phone at a server.
    struct Phone {
        tunn: Tunn,
        socket: UdpSocket,
    }

    impl Phone {
        /// A phone with this second key begins. `None` when it does not get in.
        async fn begin(
            server: &BoringTun,
            private: &StaticSecret,
            second: Option<u8>,
        ) -> Option<Self> {
            let server_key = decode_public_key(server.static_public_b64()).unwrap();
            let second = second.map(|b| [b; 32]);
            let index = next_peer_index();
            let mut tunn = Tunn::new(private.clone(), server_key, second, None, index, None);
            let socket = UdpSocket::bind("127.0.0.1:0").await.unwrap();
            let to = super::device::address_of(server);
            socket.connect(to).await.unwrap();
            let (mut buf, mut heard) = ([0u8; RECV_BUF], [0u8; RECV_BUF]);
            let TunnResult::WriteToNetwork(init) =
                tunn.format_handshake_initiation(&mut buf, false)
            else {
                panic!("no first word")
            };
            socket.send(init).await.unwrap();
            // The server counts first words and asks for a cookie when there are many in a second.
            let wait = Duration::from_millis(400);
            while let Ok(n) = tokio::time::timeout(wait, socket.recv(&mut heard)).await {
                let heard = &heard[..n.unwrap()];
                assert_ne!(heard[0], WG_COOKIE_REPLY, "too many at once in this test");
                if let TunnResult::WriteToNetwork(alive) = tunn.decapsulate(None, heard, &mut buf) {
                    socket.send(alive).await.unwrap();
                    settle().await;
                    return Some(Self { tunn, socket });
                }
            }
            None
        }

        async fn send(&mut self, inner: &[u8]) {
            let mut buf = [0u8; RECV_BUF];
            let TunnResult::WriteToNetwork(packet) = self.tunn.encapsulate(inner, &mut buf) else {
                panic!("nothing to send")
            };
            self.socket.send(packet).await.unwrap();
            settle().await;
        }

        async fn hears_something(&self, within: Duration) -> bool {
            let mut heard = [0u8; RECV_BUF];
            let heard = tokio::time::timeout(within, self.socket.recv(&mut heard));
            heard.await.is_ok()
        }
    }

    /// Our server has told the exit about a connection with this second key.
    async fn let_in(server: &BoringTun, private: &StaticSecret, second: Option<u8>) {
        let peer = WireGuardPeer {
            public_key: public_b64(private),
            endpoint: None,
            allowed_ips: vec!["10.66.0.2/32".into()],
            persistent_keepalive: 1,
            second_key: second.map(|b| SecondKey([b; 32])),
        };
        server.upsert_peer(peer).await.unwrap();
    }

    fn connections(server: &BoringTun, private: &StaticSecret) -> Vec<Option<SecondKey>> {
        let peers = server.peers.read();
        let entries = &peers.by_key[&public_b64(private)].entries;
        entries.iter().map(|e| e.second_key.clone()).collect()
    }

    /// ADR 0025: only a phone with the same second key gets in, and the same one again leaves a connection as it is.
    #[tokio::test]
    async fn a_second_key_is_the_same_at_both_ends() {
        let server = device::server(Arc::new(RecordingSink::default())).await;
        let phone = rand_key();
        let_in(&server, &phone, Some(1)).await;
        assert!(Phone::begin(&server, &phone, Some(2)).await.is_none());
        assert!(Phone::begin(&server, &phone, None).await.is_none());
        assert!(Phone::begin(&server, &phone, Some(1)).await.is_some());
        let_in(&server, &phone, Some(1)).await;
        assert_eq!(connections(&server, &phone).len(), 1);
        server.stop().await.unwrap();
    }

    /// The answer of our server got lost, or somebody else has asked in the name of this phone.
    #[tokio::test]
    async fn a_connection_goes_on_until_the_phone_uses_another_one() {
        let sink = Arc::new(RecordingSink::default());
        let server = device::server(sink.clone()).await;
        let private = rand_key();
        let_in(&server, &private, Some(1)).await;
        let mut phone = Phone::begin(&server, &private, Some(1)).await.unwrap();
        for second in [None, Some(2), Some(3), Some(4), Some(5), Some(6)] {
            let_in(&server, &private, second).await;
        }
        assert_eq!(connections(&server, &private).len(), 1 + MOST_WAITING);
        let packet = build_minimal_ipv4([10, 66, 0, 2], [1, 1, 1, 1], b"still here");
        phone.send(&packet).await;
        assert_eq!(sink.count(), 1);
        tokio::time::sleep(Duration::from_secs(1)).await;
        assert!(Phone::begin(&server, &private, Some(1)).await.is_some());
        assert_eq!(connections(&server, &private).len(), 1 + MOST_WAITING);
        tokio::time::sleep(Duration::from_secs(1)).await;

        // Now it does.
        let mut phone = Phone::begin(&server, &private, Some(5)).await.unwrap();
        let now = [Some(SecondKey([5; 32])), Some(SecondKey([6; 32]))];
        assert_eq!(connections(&server, &private), now);
        phone.send(&packet).await;
        assert_eq!(sink.count(), 2);
        tokio::time::sleep(Duration::from_secs(1)).await;
        assert!(Phone::begin(&server, &private, Some(1)).await.is_none());

        // Everything that went through is counted, and once.
        let count = &server.counts()[0];
        assert_eq!(
            (count.bytes_in, count.bytes_out),
            (2 * packet.len() as u64, 0)
        );
        assert!(count.handshake_age.is_some());
        server.stop().await.unwrap();
    }

    /// The first word of a phone is right with any second key. What we said by ourselves after it, the phone would take
    /// for a sign of life, and show "on" with nothing behind it.
    #[tokio::test]
    async fn a_phone_with_another_second_key_hears_nothing() {
        let server = device::server(Arc::new(RecordingSink::default())).await;
        let private = rand_key();
        let_in(&server, &private, Some(1)).await;
        let phone = Phone::begin(&server, &private, Some(1)).await.unwrap();
        let some_time = Duration::from_millis(3500);
        assert!(
            phone.hears_something(some_time).await,
            "a keepalive each second"
        );

        let private = rand_key();
        let_in(&server, &private, Some(1)).await;
        assert!(Phone::begin(&server, &private, Some(2)).await.is_none());
        let entry = server.peers.read().by_key[&public_b64(&private)].entries[0].clone();
        assert!(entry.endpoint.read().is_some() && !entry.is_proved());
        let sent = server.meter.bytes_out.load(Ordering::Relaxed);
        let_in(&server, &private, Some(1)).await;
        drop(phone);
        server.retain_peers(&HashSet::from([public_b64(&private)]));
        tokio::time::sleep(some_time).await;
        assert!(
            server.meter.bytes_out.load(Ordering::Relaxed) - sent <= 32,
            "one keepalive of the first phone at most"
        );
        server.stop().await.unwrap();
    }

    /// Somebody who knows the public key of a phone asks our server for a connection in its name, sends an old first word
    /// of it to the exit, and makes a cookie out of the answer. For all of that nobody needs the key of the phone.
    #[tokio::test]
    async fn a_cookie_proves_nothing() {
        let sink = Arc::new(RecordingSink::default());
        let server = device::server(sink.clone()).await;
        let ann = rand_key();
        let_in(&server, &ann, Some(1)).await;
        let exit = decode_public_key(server.static_public_b64()).unwrap();
        let mut old = Tunn::new(ann.clone(), exit, None, None, next_peer_index(), None);
        let mut buf = [0u8; RECV_BUF];
        let TunnResult::WriteToNetwork(first_word) =
            old.format_handshake_initiation(&mut buf, false)
        else {
            panic!("no first word")
        };
        let first_word = first_word.to_vec();
        tokio::time::sleep(Duration::from_millis(50)).await;
        let mut phone = Phone::begin(&server, &ann, Some(1)).await.unwrap();
        let packet = build_minimal_ipv4([10, 66, 0, 2], [1, 1, 1, 1], b"still here");
        phone.send(&packet).await;
        assert_eq!(sink.count(), 1);

        let_in(&server, &ann, None).await;
        let somebody = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        somebody.connect(device::address_of(&server)).await.unwrap();
        somebody.send(&first_word).await.unwrap();
        let mut answer = [0u8; RECV_BUF];
        let heard = somebody.recv(&mut answer);
        let n = tokio::time::timeout(Duration::from_millis(500), heard).await;
        let n = n.expect("the old first word is answered").unwrap();
        // The limiter of boringtun makes a cookie for a packet with the public key of whom it is for.
        let maker = RateLimiter::new(&PublicKey::from(&ann), 0);
        let from = Some("127.0.0.1".parse().unwrap());
        let Err(TunnResult::WriteToNetwork(cookie)) =
            maker.verify_packet(from, &answer[..n], &mut buf)
        else {
            panic!("no cookie")
        };
        somebody.send(cookie).await.unwrap();
        settle().await;

        phone.send(&packet).await;
        assert_eq!(sink.count(), 2, "the phone goes on");
        assert_eq!(connections(&server, &ann), [Some(SecondKey([1; 32])), None]);
        server.stop().await.unwrap();
    }

    /// The exit has answered a phone, and before its first packet others ask for connections in its name.
    #[tokio::test]
    async fn a_phone_that_was_answered_is_not_pushed_out() {
        let server = device::server(Arc::new(RecordingSink::default())).await;
        let ann = rand_key();
        let_in(&server, &ann, Some(1)).await;
        let answered = server.peers.read().by_key[&public_b64(&ann)].entries[0].clone();
        *answered.endpoint.write() = Some(Way {
            to: "127.0.0.1:1".parse().unwrap(),
            disguised: false,
        });
        for second in 11..=16 {
            let_in(&server, &ann, Some(second)).await;
        }
        let there = connections(&server, &ann);
        assert_eq!(there.len(), MOST_WAITING);
        assert_eq!(there[0], Some(SecondKey([1; 32])));
        assert!(Phone::begin(&server, &ann, Some(1)).await.is_some());
        server.stop().await.unwrap();
    }

    /// Each phone gets in at its first word, however many there are.
    #[tokio::test]
    async fn fifty_phones() {
        let sink = Arc::new(RecordingSink::default());
        let server = device::server(sink.clone()).await;
        let phones: Vec<_> = (0..50).map(|_| rand_key()).collect();
        for private in &phones {
            let_in(&server, private, None).await;
            let_in(&server, private, Some(1)).await;
        }
        let packet = build_minimal_ipv4([10, 66, 0, 2], [1, 1, 1, 1], b"x");
        for private in &phones {
            let mut phone = Phone::begin(&server, private, Some(1)).await.unwrap();
            phone.send(&packet).await;
        }
        assert_eq!(sink.count(), 50);
        // The connection that nobody uses is gone from both tables.
        assert_eq!(server.counts().len(), 50);
        let_in(&server, &rand_key(), None).await;
        assert_eq!(server.peers.read().by_index.len(), 51);
        server.stop().await.unwrap();
    }

    /// WireGuard throws away what is older than three minutes. A connection that has waited for longer is not old.
    #[tokio::test]
    #[ignore = "takes more than three minutes: cargo test -- --ignored a_phone_that_comes_late"]
    async fn a_phone_that_comes_late_stays() {
        let sink = Arc::new(RecordingSink::default());
        let server = device::server(sink.clone()).await;
        let private = rand_key();
        let_in(&server, &private, Some(1)).await;
        tokio::time::sleep(Duration::from_secs(190)).await;
        let mut phone = Phone::begin(&server, &private, Some(1)).await.unwrap();
        tokio::time::sleep(Duration::from_secs(3)).await;
        let packet = build_minimal_ipv4([10, 66, 0, 2], [1, 1, 1, 1], b"x");
        phone.send(&packet).await;
        assert_eq!(sink.count(), 1);
        server.stop().await.unwrap();
    }
}
