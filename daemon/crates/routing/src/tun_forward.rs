//! TUN-forwarding inner-packet sink — provider-side data plane that
//! turns decapsulated WG packets into real outbound traffic and routes
//! the replies back through the tunnel. Closes the loop for issue
//! #529 path c — the `curl ifconfig.me` end-state demo.
//!
//! ## What it does
//!
//! 1. Opens `/dev/net/tun` and creates a Linux TUN device (default name
//!    `iogrid-tun0`) with IFF_NO_PI so the bytes on the fd are raw IP
//!    packets, no protocol-info prefix.
//! 2. Assigns the provider's inner-tunnel IP (`10.66.0.1/16`) via
//!    `ip addr add`, brings the link up via `ip link set up`. Static
//!    `/16` because the customer SDK uses `10.66.0.2/16`; multi-customer
//!    IP allocation is a coordinator follow-up.
//! 3. Enables `net.ipv4.ip_forward=1` so the kernel actually routes
//!    between the TUN and the WAN interface.
//! 4. Installs the firewall rules of `firewall.rs`: the kernel rewrites the
//!    customer's inner src IP (`10.66.0.2`) to the daemon's WAN IP on the
//!    way out, and his port to one of [`CUSTOMER_PORTS`]. Without this,
//!    return packets from `ifconfig.me` would route to `10.66.0.2` which
//!    is unreachable from the public internet.
//! 5. On `InnerPacketSink::deliver` — writes the decapsulated packet
//!    bytes straight to the TUN fd. The kernel sees a packet arriving
//!    on `iogrid-tun0`, looks up its routing table, NATs, forwards out
//!    the WAN interface. Records the customer's WG pubkey + inner src
//!    IP so the read loop knows where to send replies.
//! 6. A background tokio task does the reverse direction: reads from
//!    the TUN fd whenever the kernel has a packet for `10.66.0.2`,
//!    looks up which WG peer owns that inner IP, calls the
//!    `OutboundEncapsulator` to ship the bytes back through the tunnel.
//!
//! ## Lifecycle
//!
//! Two-phase setup to break the chicken-and-egg between BoringTun and
//! the sink (BoringTun owns the encapsulator; the sink needs the
//! encapsulator to ship replies):
//!
//!   1. `TunForwardSink::new(...)` — opens TUN, configures IP + NAT,
//!      returns an `Arc<Self>` ready to receive `deliver` calls.
//!   2. `Arc::clone(&sink).attach_encapsulator(enc)` — spawns the
//!      TUN read loop bound to `enc`. Call this AFTER constructing the
//!      BoringTun (the encapsulator).
//!   3. [`TunForwardSink::offer`] — keeps the firewall rules in place from
//!      then on, and says while the exit can serve customers.
//!
//! Packets of customers go out only while the rules stand. When another program
//! has removed them or put its own in front, they are set again; when that
//! fails, the exit stays closed until they stand.
//!
//! [`InnerPacketSink::close`] ends it: no packet of a customer goes out any
//! more, the interface is down, and the firewall rules are gone.
//!
//! ## Cross-platform
//!
//! Linux-only — `/dev/net/tun` is Linux. macOS uses `utun` (different
//! ioctls, different IFF flags) and Windows uses Wintun (entirely
//! different ABI). The module gates the entire implementation behind
//! `#[cfg(target_os = "linux")]` with a stub `cfg(not)` shim that
//! returns "not supported" so the daemon still compiles on macOS dev
//! boxes — the supervisor falls back to `LoggingSink`.

#![allow(missing_docs)]
// /dev/net/tun handling needs raw libc syscalls — open + ioctl + read +
// write on the bare fd. Allowed only inside this module; the rest of
// the routing crate stays unsafe-free per the crate-level `deny`.
#![allow(unsafe_code)]

use std::io;
use std::ops::RangeInclusive;
use std::sync::Arc;

use async_trait::async_trait;

use crate::egress::EgressGuard;
use crate::inner_sink::{InnerPacket, InnerPacketSink, OutboundEncapsulator};

/// Default TUN interface name. Operators can override via
/// `VPN_TUN_IFNAME` env var if they have a conflict.
pub const DEFAULT_TUN_IFNAME: &str = "iogrid-tun0";

/// Default provider inner-tunnel CIDR. Matches `CustomerInnerCIDR` in
/// the Go SDK (`sdks/go/vpn/tunnel_route_linux.go`).
pub const PROVIDER_INNER_CIDR: &str = "10.66.0.1/16";

/// The ports of this machine that customers' connections leave from, and
/// nothing else of it. `firewall.rs` says why these.
pub const CUSTOMER_PORTS: RangeInclusive<u16> = 61001..=65535;

/// Errors emitted during TUN setup. All variants surface the operator-
/// observable cause; setup failure is fatal because falling back to
/// `LoggingSink` would silently break the demo.
#[derive(Debug, thiserror::Error)]
pub enum TunSetupError {
    #[error("opening /dev/net/tun: {0}")]
    OpenDev(#[source] io::Error),
    #[error("TUNSETIFF ioctl on {0}: {1}")]
    SetIff(String, #[source] io::Error),
    #[error("configuring interface via `ip`: {0}")]
    IpConfigure(String),
    #[error("enabling ip_forward: {0}")]
    IpForward(#[source] io::Error),
    #[error("setting the firewall rules: {0}")]
    Firewall(String),
    #[error("TUN forward sink is Linux-only; got target_os={0}")]
    UnsupportedPlatform(&'static str),
}

#[cfg(target_os = "linux")]
mod imp {
    use super::*;

    use std::collections::HashMap;
    use std::net::Ipv4Addr;
    use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};
    use std::process::Command;
    use std::time::Duration;

    use parking_lot::{Mutex, RwLock};
    use tokio::io::unix::AsyncFd;
    use tokio::io::Interest;
    use tokio::sync::watch;

    use crate::firewall::Firewall;
    use crate::health::Offer;
    use crate::inner_sink::InnerFamily;

    /// How often the exit looks whether its rules stand.
    const RULES_INTERVAL: Duration = Duration::from_secs(10);

    // Linux TUN ioctl + flag values from <linux/if.h> + <linux/if_tun.h>.
    // Hard-coded rather than pulled via a bindgen build dep — these
    // values have been stable for 20+ years and the daemon ships a
    // static musl binary where bindgen would be a build wart.
    const IFNAMSIZ: usize = 16;
    const IFF_TUN: libc::c_short = 0x0001;
    const IFF_NO_PI: libc::c_short = 0x1000;
    // _IOW('T', 202, int) — TUNSETIFF, from <linux/if_tun.h>.
    const TUNSETIFF: libc::c_ulong = 0x4004_54ca;

    #[repr(C)]
    struct IfReq {
        ifr_name: [u8; IFNAMSIZ],
        ifr_flags: libc::c_short,
        // Padded to match the full union size of struct ifreq so the
        // ioctl call sees enough space — pre-zeroed, kernel reads only
        // the prefix it cares about for TUNSETIFF.
        _pad: [u8; 22],
    }

    /// Linux TUN device handle. Holds the raw fd both as a writable
    /// `RawFd` (for `deliver`) and wrapped in an `AsyncFd` (for the
    /// read loop). Two ways to express the same fd because the
    /// async-read API needs ownership but `deliver` needs a fast
    /// non-async write path — we never close the fd from either side
    /// while the sink is alive.
    pub struct TunDevice {
        async_fd: AsyncFd<OwnedFd>,
    }

    impl TunDevice {
        fn raw_fd(&self) -> RawFd {
            self.async_fd.get_ref().as_raw_fd()
        }
    }

    /// Linux impl of [`super::TunForwardSink`]. See module docs.
    pub struct TunForwardSinkImpl {
        tun: Arc<TunDevice>,
        /// Inner-IP → WG-pubkey routing table (#695). Populated on the
        /// `deliver` path from each customer's inner *source* IP; the read
        /// loop looks up each return packet's inner *destination* IP to
        /// ship it to the right customer. Replaces the old single-customer
        /// `bound_peer`, so N customers on one provider no longer
        /// cross-route. Self-populating: the first packet from a customer
        /// registers its inner IP.
        peer_map: RwLock<HashMap<Ipv4Addr, String>>,
        ifname: String,
        /// The interface that our rules let customers' traffic leave by.
        wan: String,
        /// Our own address in the tunnel network, and its prefix length.
        tunnel: (Ipv4Addr, u8),
        /// Asked for every packet in both directions: the firewall's rules
        /// know nothing about the home.
        guard: Arc<EgressGuard>,
        /// Whether customers' packets go out: only while our rules stand. Read
        /// for every packet, changed only with `firewall` locked.
        open: RwLock<bool>,
        /// Our rules; `None` = closed for good.
        firewall: Mutex<Option<Firewall>>,
    }

    impl TunForwardSinkImpl {
        pub fn new(
            ifname: &str,
            inner_cidr: &str,
            wan_iface: &str,
            guard: Arc<EgressGuard>,
        ) -> Result<Arc<Self>, TunSetupError> {
            let tunnel = parse_cidr(inner_cidr).ok_or_else(|| {
                TunSetupError::IpConfigure(format!("{inner_cidr} is not an address with a prefix"))
            })?;
            let fd = open_tun_fd(ifname)?;
            let owned = unsafe { OwnedFd::from_raw_fd(fd) };
            // Before anything can pass.
            let firewall = Firewall::install(ifname, wan_iface, inner_cidr)
                .map_err(TunSetupError::Firewall)?;
            configure_interface(ifname, inner_cidr)?;
            enable_ip_forward()?;

            // Set non-blocking so the AsyncFd readable() / try_io flow
            // doesn't accidentally block the worker thread on slow reads.
            unsafe {
                let flags = libc::fcntl(fd, libc::F_GETFL, 0);
                if flags >= 0 {
                    let _ = libc::fcntl(fd, libc::F_SETFL, flags | libc::O_NONBLOCK);
                }
            }
            let async_fd = AsyncFd::with_interest(owned, Interest::READABLE)
                .map_err(|e| TunSetupError::SetIff(ifname.to_string(), e))?;
            let tun = Arc::new(TunDevice { async_fd });

            tracing::info!(
                ifname,
                inner_cidr,
                wan_iface,
                "TUN forward sink ready (decap → kernel → MASQUERADE → WAN)"
            );

            Ok(Arc::new(Self {
                tun,
                peer_map: RwLock::new(HashMap::new()),
                ifname: ifname.to_string(),
                wan: wan_iface.to_string(),
                tunnel,
                guard,
                open: RwLock::new(true),
                firewall: Mutex::new(Some(firewall)),
            }))
        }

        /// What this exit offers from now on: this home, while its address is
        /// known, our rules stand and its traffic leaves where they say. Keeps
        /// them in place.
        pub fn offer(self: &Arc<Self>) -> Offer {
            let (offer, offered) = watch::channel(None);
            tokio::spawn(self.clone().keep_offer(offer));
            Offer(offered)
        }

        async fn keep_offer(self: Arc<Self>, offer: watch::Sender<Option<Ipv4Addr>>) {
            let mut known = self.guard.known();
            let mut look = tokio::time::interval(RULES_INTERVAL);
            look.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            let mut told = None;
            loop {
                let address = *known.borrow_and_update();
                let now = address.filter(|_| *self.open.read() && self.leaves_by_wan(&mut told));
                offer.send_if_modified(|last| std::mem::replace(last, now) != now);
                tokio::select! {
                    _ = known.changed() => {}
                    _ = look.tick() => {
                        let exit = self.clone();
                        let _ = tokio::task::spawn_blocking(move || exit.look_after_rules()).await;
                    }
                }
            }
        }

        /// Whether customers' traffic leaves by the interface of our rules. By
        /// another one, which is told once, they let nothing out.
        fn leaves_by_wan(&self, told: &mut Option<String>) -> bool {
            let other = self.guard.leaves_by().filter(|by| *by != self.wan);
            if let Some(by) = other.as_ref().filter(|by| told.as_ref() != Some(*by)) {
                tracing::warn!(
                    wan_iface = %self.wan,
                    leaves_by = %by,
                    "the VPN is not offered: the internet is reached by another interface than \
                     the one of the VPN exit; name that one with --wan-iface"
                );
            }
            *told = other;
            told.is_none()
        }

        /// Set our rules again when they do not stand. No packet of a customer
        /// goes out meanwhile, or later if that fails.
        fn look_after_rules(&self) {
            let mut firewall = self.firewall.lock();
            let Some(rules) = firewall.as_mut() else {
                return;
            };
            let stand = rules.stand();
            if stand == Ok(true) {
                return;
            }
            let was_open = std::mem::replace(&mut *self.open.write(), false);
            match stand.and_then(|_| rules.set()) {
                Ok(()) => {
                    *self.open.write() = true;
                    tracing::info!(
                        "the VPN exit's firewall rules were gone or not first; they are set again"
                    );
                }
                Err(error) if was_open => tracing::warn!(
                    %error,
                    "the VPN exit's firewall rules cannot be kept: the exit is closed and not \
                     offered; trying on"
                ),
                Err(error) => tracing::debug!(%error, "the VPN exit stays closed"),
            }
        }

        pub fn attach_encapsulator(self: &Arc<Self>, enc: Arc<dyn OutboundEncapsulator>) {
            let me = Arc::clone(self);
            tokio::spawn(async move {
                me.read_loop(enc).await;
            });
        }

        async fn read_loop(self: Arc<Self>, enc: Arc<dyn OutboundEncapsulator>) {
            tracing::info!(ifname = %self.ifname, "TUN read loop entering recv loop");
            loop {
                let mut guard = match self.tun.async_fd.readable().await {
                    Ok(g) => g,
                    Err(e) => {
                        tracing::error!(error = %e, "TUN AsyncFd readable() failed; exiting read loop");
                        return;
                    }
                };
                let mut buf = [0u8; 2048];
                let fd = self.tun.raw_fd();
                let res = guard.try_io(|_| {
                    let n =
                        unsafe { libc::read(fd, buf.as_mut_ptr() as *mut libc::c_void, buf.len()) };
                    if n < 0 {
                        Err(io::Error::last_os_error())
                    } else {
                        Ok(n as usize)
                    }
                });
                let nbytes = match res {
                    Ok(Ok(n)) if n > 0 => n,
                    Ok(Ok(_)) => continue, // EOF-ish; loop and re-await
                    Ok(Err(e)) => {
                        if e.kind() == io::ErrorKind::WouldBlock {
                            continue;
                        }
                        tracing::warn!(error = %e, "TUN read failed");
                        continue;
                    }
                    Err(_would_block) => continue,
                };

                // Route by the return packet's inner destination IP (#695):
                // look up which customer owns that inner IP. Drop packets
                // for an unknown inner IP (no customer has sent from it yet,
                // or it's non-IPv4).
                let peer = ipv4_dst(&buf[..nbytes])
                    .and_then(|dst| self.peer_map.read().get(&dst).cloned());
                let Some(pubkey) = peer else {
                    continue;
                };
                if let Err(reason) = self.guard.check_incoming(&buf[..nbytes]) {
                    tracing::debug!(reason, "packet for a customer refused");
                    continue;
                }
                if let Err(e) = enc.encapsulate_for_peer(&pubkey, &buf[..nbytes]).await {
                    tracing::warn!(error = %e, peer = %pubkey, "TUN→WG encapsulate failed");
                }
            }
        }
    }

    #[async_trait]
    impl InnerPacketSink for TunForwardSinkImpl {
        async fn deliver(
            &self,
            packet: InnerPacket<'_>,
            _enc: Option<&(dyn OutboundEncapsulator + 'static)>,
        ) {
            // IPv6 inner traffic is not in scope for the v1 demo; the
            // kernel would forward it correctly but MASQUERADE only
            // covers IPv4 NAT and most residential providers don't
            // have public-IPv6 routing into the home anyway. Drop.
            if packet.family != InnerFamily::V4 {
                return;
            }
            if let Err(reason) = self.guard.check_outgoing(packet.payload, self.tunnel) {
                tracing::debug!(reason, "packet of a customer refused");
                return;
            }
            // Record inner-source-IP → pubkey so the read loop can route
            // return packets to the right customer (#695). Self-populating:
            // the first packet from each customer registers its inner IP.
            if let Some(src) = ipv4_src(packet.payload) {
                let mut map = self.peer_map.write();
                if map.get(&src).map(String::as_str) != Some(packet.peer_public_key_b64.as_str()) {
                    map.insert(src, packet.peer_public_key_b64.clone());
                    tracing::info!(
                        peer = %packet.peer_public_key_b64,
                        inner_src = %src,
                        "TUN sink routing-table entry added (#695)"
                    );
                }
            }
            let open = self.open.read(); // held until the packet is written
            if !*open {
                return;
            }
            let fd = self.tun.raw_fd();
            // Blocking write on a non-blocking fd — fine for inner
            // packets because the TUN device has a kernel-side tx
            // queue and write() returns immediately unless that queue
            // is full (rare for VPN traffic shapes).
            let n = unsafe {
                libc::write(
                    fd,
                    packet.payload.as_ptr() as *const libc::c_void,
                    packet.payload.len(),
                )
            };
            if n < 0 {
                let e = io::Error::last_os_error();
                if e.kind() != io::ErrorKind::WouldBlock {
                    tracing::warn!(error = %e, "TUN write failed (decap → kernel path)");
                }
            }
        }

        /// Without our rules the kernel treats a customer's packet as any
        /// other, so they go last.
        fn close(&self) {
            let mut firewall = self.firewall.lock();
            if firewall.is_none() {
                return;
            }
            *self.open.write() = false;
            if let Err(error) = set_link(&self.ifname, "down") {
                tracing::warn!(%error, "taking the tunnel's interface down failed");
            }
            *firewall = None;
        }
    }

    /// `10.66.0.1/16` → the address and the prefix length.
    fn parse_cidr(cidr: &str) -> Option<(Ipv4Addr, u8)> {
        let (address, length) = cidr.split_once('/')?;
        Some((address.parse().ok()?, length.parse().ok()?))
    }

    fn open_tun_fd(ifname: &str) -> Result<RawFd, TunSetupError> {
        if ifname.len() >= IFNAMSIZ {
            return Err(TunSetupError::SetIff(
                ifname.to_string(),
                io::Error::new(io::ErrorKind::InvalidInput, "ifname too long"),
            ));
        }
        let fd = unsafe { libc::open(c"/dev/net/tun".as_ptr(), libc::O_RDWR) };
        if fd < 0 {
            return Err(TunSetupError::OpenDev(io::Error::last_os_error()));
        }
        let mut req: IfReq = unsafe { std::mem::zeroed() };
        let name_bytes = ifname.as_bytes();
        req.ifr_name[..name_bytes.len()].copy_from_slice(name_bytes);
        req.ifr_flags = IFF_TUN | IFF_NO_PI;
        let r = unsafe { libc::ioctl(fd, TUNSETIFF, &mut req) };
        if r < 0 {
            let e = io::Error::last_os_error();
            unsafe {
                libc::close(fd);
            }
            return Err(TunSetupError::SetIff(ifname.to_string(), e));
        }
        Ok(fd)
    }

    fn configure_interface(ifname: &str, inner_cidr: &str) -> Result<(), TunSetupError> {
        // `ip addr add` is idempotent-ish: returns exit 2 + EEXIST on
        // re-add. We treat any "exists" outcome as success so the
        // daemon restart path doesn't have to track prior state.
        let addr_status = Command::new("ip")
            .args(["addr", "add", inner_cidr, "dev", ifname])
            .status();
        match addr_status {
            Ok(s) if s.success() => {}
            Ok(s) => {
                // Exit code 2 from `ip` is "file exists" — fine on restart.
                if s.code() != Some(2) {
                    return Err(TunSetupError::IpConfigure(format!(
                        "ip addr add {} dev {} → exit {:?}",
                        inner_cidr,
                        ifname,
                        s.code()
                    )));
                }
            }
            Err(e) => {
                return Err(TunSetupError::IpConfigure(format!(
                    "spawning `ip addr add`: {e}"
                )));
            }
        }
        set_link(ifname, "up").map_err(TunSetupError::IpConfigure)
    }

    fn set_link(ifname: &str, state: &str) -> Result<(), String> {
        let command = format!("ip link set {ifname} {state}");
        let ended = Command::new("ip")
            .args(["link", "set", ifname, state])
            .status();
        match ended {
            Ok(status) if status.success() => Ok(()),
            Ok(status) => Err(format!("{command} → exit {:?}", status.code())),
            Err(error) => Err(format!("spawning `{command}`: {error}")),
        }
    }

    fn enable_ip_forward() -> Result<(), TunSetupError> {
        std::fs::write("/proc/sys/net/ipv4/ip_forward", "1\n").map_err(TunSetupError::IpForward)
    }

    /// Parse the IPv4 **source** address from a raw inner packet (the
    /// customer's inner-tunnel IP). `None` for non-IPv4 or short buffers.
    fn ipv4_src(buf: &[u8]) -> Option<Ipv4Addr> {
        if buf.len() >= 20 && buf[0] >> 4 == 4 {
            Some(Ipv4Addr::new(buf[12], buf[13], buf[14], buf[15]))
        } else {
            None
        }
    }

    /// Parse the IPv4 **destination** address from a raw return packet (the
    /// inner IP the reply is bound for). `None` for non-IPv4 or short.
    fn ipv4_dst(buf: &[u8]) -> Option<Ipv4Addr> {
        if buf.len() >= 20 && buf[0] >> 4 == 4 {
            Some(Ipv4Addr::new(buf[16], buf[17], buf[18], buf[19]))
        } else {
            None
        }
    }

    /// The exit with a socket pair in place of the kernel's TUN device.
    #[cfg(test)]
    mod exit_tests {
        use super::*;
        use crate::egress::fake::{guard, ip, FakeNetwork, OUTSIDE};
        use crate::firewall::tests::Machine;
        use crate::inner_sink::OutboundError;
        use std::fmt::Debug;
        use std::os::unix::net::UnixDatagram;

        fn exit() -> (Arc<TunForwardSinkImpl>, UnixDatagram) {
            let firewall = Machine::with(&[]).install("tun", "wan").unwrap();
            exit_with("no-such-interface", firewall)
        }

        fn exit_with(ifname: &str, rules: Firewall) -> (Arc<TunForwardSinkImpl>, UnixDatagram) {
            let (ours, kernel) = UnixDatagram::pair().unwrap();
            ours.set_nonblocking(true).unwrap();
            kernel.set_nonblocking(true).unwrap();
            let async_fd = AsyncFd::new(OwnedFd::from(ours)).unwrap();
            let sink = TunForwardSinkImpl {
                tun: Arc::new(TunDevice { async_fd }),
                peer_map: RwLock::new(HashMap::new()),
                ifname: ifname.into(),
                wan: "wan".into(),
                tunnel: parse_cidr(crate::PROVIDER_INNER_CIDR).unwrap(),
                guard: Arc::new(guard(&Arc::new(FakeNetwork::default()))),
                open: RwLock::new(true),
                firewall: Mutex::new(Some(rules)),
            };
            (Arc::new(sink), kernel)
        }

        fn packet(src: [u8; 4], dst: [u8; 4]) -> Vec<u8> {
            let mut p = vec![0u8; 28];
            p[0] = 0x45;
            p[9] = 17; // UDP
            p[12..16].copy_from_slice(&src);
            p[16..20].copy_from_slice(&dst);
            p
        }

        async fn deliver(sink: &TunForwardSinkImpl, family: InnerFamily, payload: &[u8]) {
            let packet = InnerPacket {
                family,
                payload,
                dst_ip: ip("1.1.1.1"),
                peer_endpoint: "1.2.3.4:51820".parse().unwrap(),
                peer_public_key_b64: "customer".into(),
            };
            sink.deliver(packet, None).await;
        }

        #[tokio::test]
        async fn only_packets_to_the_public_internet_reach_the_kernel() {
            let (sink, kernel) = exit();
            let customer = [10, 66, 42, 3];
            for (src, dst) in [
                (customer, [192, 168, 1, 1]),      // the home router
                (customer, [10, 66, 0, 1]),        // this machine
                (customer, [169, 254, 169, 254]),  // cloud metadata
                ([192, 168, 1, 50], [1, 1, 1, 1]), // the answer would go to a home device
            ] {
                deliver(&sink, InnerFamily::V4, &packet(src, dst)).await;
                assert!(kernel.recv(&mut [0; 64]).is_err(), "{src:?} to {dst:?}");
            }
            // An IPv6 neighbour of the home.
            let mut v6 = vec![0u8; 48];
            v6[0] = 0x60;
            v6[24..28].copy_from_slice(&[0x2a, 0x02, 0x80, 0x70]);
            deliver(&sink, InnerFamily::V6, &v6).await;
            assert!(kernel.recv(&mut [0; 64]).is_err());
            assert!(sink.peer_map.read().is_empty());

            let public = packet(customer, [1, 1, 1, 1]);
            deliver(&sink, InnerFamily::V4, &public).await;
            let mut got = [0; 64];
            let n = kernel.recv(&mut got).unwrap();
            assert_eq!(got[..n], public);

            sink.close();
            deliver(&sink, InnerFamily::V4, &public).await;
            assert!(kernel.recv(&mut got).is_err(), "closed");
        }

        /// Another program removes the rules of the firewall, and later it does
        /// not let ours in for a while.
        #[tokio::test]
        async fn packets_leave_only_while_the_rules_stand() {
            let machine = Machine::with(&[]);
            let (sink, kernel) = exit_with("none", machine.install("tun", "wan").unwrap());
            let public = packet([10, 66, 42, 3], [1, 1, 1, 1]);
            let leaves = || async {
                deliver(&sink, InnerFamily::V4, &public).await;
                kernel.recv(&mut [0; 64]).is_ok()
            };
            let ours = machine.rules();
            let (_logging, log) = crate::test_log::warnings();
            sink.look_after_rules();
            assert!(leaves().await);

            machine.flush();
            sink.look_after_rules();
            assert_eq!(machine.rules(), ours);
            assert!(leaves().await);
            assert_eq!(log(), [""; 0], "nobody has to do anything");

            // They cannot be set, or not even be looked at.
            for broken in ["--to-ports", "-t nat -S"] {
                let before = log().len();
                machine.flush();
                machine.break_at(Some(broken));
                for _ in 0..3 {
                    sink.look_after_rules();
                    assert!(!leaves().await, "{broken}");
                }
                assert_eq!(log().len(), before + 1, "told once: {:?}", log());
                machine.break_at(None);
                sink.look_after_rules();
                assert_eq!(machine.rules(), ours);
                assert!(leaves().await, "{broken}");
            }

            // Closed is closed.
            sink.close();
            sink.look_after_rules();
            assert!(!leaves().await);
            assert!(machine.rules().is_empty());
        }

        #[tokio::test(start_paused = true)]
        async fn a_home_is_on_offer_only_while_it_can_serve() {
            let machine = Machine::with(&[]);
            let (sink, _kernel) = exit_with("none", machine.install("tun", "wan").unwrap());
            let mut offer = sink.offer().0;
            assert_eq!(*offer.borrow_and_update(), None);
            // The address is told with the next answer of our server.
            assert!(next(&mut offer).await.is_err());
            assert!(sink.guard.refresh().await);
            assert_eq!(next(&mut offer).await, Ok(Some(OUTSIDE)));

            machine.flush();
            assert!(next(&mut offer).await.is_err(), "set again");
            machine.flush();
            machine.break_at(Some("-N"));
            assert_eq!(next(&mut offer).await, Ok(None));
            machine.break_at(None);
            assert_eq!(next(&mut offer).await, Ok(Some(OUTSIDE)));
        }

        /// The rules let traffic out by the interface `wan` only.
        #[tokio::test(start_paused = true)]
        async fn a_home_whose_traffic_leaves_elsewhere_is_not_on_offer() {
            let (_logging, log) = crate::test_log::warnings();
            let network = Arc::new(FakeNetwork::default());
            let by = |name: &str| *network.interface.lock().unwrap() = Some(name.into());
            by("wlan0");
            let (mut sink, _kernel) = exit();
            Arc::get_mut(&mut sink).unwrap().guard = Arc::new(guard(&network));
            let mut offer = sink.offer().0;
            assert!(sink.guard.refresh().await);
            assert!(next(&mut offer).await.is_err());
            by("wan");
            assert_eq!(next(&mut offer).await, Ok(Some(OUTSIDE)));
            let told = log();
            assert_eq!(told.len(), 1, "{told:?}");
            assert!(told[0].contains("wlan0"), "{told:?}");
            // The owner's VPN takes all traffic.
            by("tun7");
            assert_eq!(next(&mut offer).await, Ok(None));
            assert!(next(&mut offer).await.is_err());
            assert_eq!(log().len(), 2, "told once: {:?}", log());
        }

        /// What is on offer after the next change, if that comes in 11 seconds.
        async fn next<T: Copy>(
            offer: &mut watch::Receiver<T>,
        ) -> Result<T, impl PartialEq + Debug> {
            let changed = tokio::time::timeout(Duration::from_secs(11), offer.changed());
            changed.await.map(|_| *offer.borrow_and_update())
        }

        struct Customers(tokio::sync::mpsc::UnboundedSender<Vec<u8>>);

        #[async_trait]
        impl OutboundEncapsulator for Customers {
            async fn encapsulate_for_peer(&self, _: &str, p: &[u8]) -> Result<(), OutboundError> {
                self.0.send(p.to_vec()).unwrap();
                Ok(())
            }
        }

        #[tokio::test]
        async fn only_packets_from_the_public_internet_reach_the_customer() {
            let (sink, kernel) = exit();
            let customer = [10, 66, 42, 3];
            deliver(&sink, InnerFamily::V4, &packet(customer, [1, 1, 1, 1])).await;
            let (tx, mut rx) = tokio::sync::mpsc::unbounded_channel();
            sink.attach_encapsulator(Arc::new(Customers(tx)));
            kernel.send(&packet([192, 168, 1, 1], customer)).unwrap();
            let public = packet([1, 1, 1, 1], customer);
            kernel.send(&public).unwrap();
            assert_eq!(rx.recv().await.unwrap(), public);
        }

        // The two below are run by daemon/scripts/exit-rules-net.py, which builds
        // the network around them and reads the lines that begin with `exit: `.

        #[tokio::test]
        #[ignore = "needs root and the network of daemon/scripts/exit-rules-net.py"]
        async fn the_rules_on_a_real_kernel() {
            tracing_subscriber::fmt().with_ansi(false).init();
            let rules = Firewall::install("tun", "lan", crate::PROVIDER_INNER_CIDR).unwrap();
            let (sink, _kernel) = exit_with("tun", rules);
            let state = || if *sink.open.read() { "open" } else { "closed" };
            println!("exit: {}", state());
            for command in io::stdin().lines() {
                match command.unwrap().as_str() {
                    "look" => sink.look_after_rules(),
                    "end" => break,
                    other => panic!("{other}?"),
                }
                println!("exit: {}", state());
            }
            sink.close();
            println!("exit: ended");
        }

        #[tokio::test]
        #[ignore = "needs root and the network of daemon/scripts/exit-rules-net.py"]
        async fn a_tunnel_device_on_a_real_kernel() {
            tracing_subscriber::fmt().with_ansi(false).init();
            let (customer, web) = ([10, 66, 42, 3], [93, 184, 216, 34]);
            let sink = TunForwardSinkImpl::new(
                "iogrid-tun0",
                crate::PROVIDER_INNER_CIDR,
                "lan",
                Arc::new(guard(&Arc::new(FakeNetwork::default()))),
            )
            .unwrap();
            let (tx, mut rx) = tokio::sync::mpsc::unbounded_channel();
            sink.attach_encapsulator(Arc::new(Customers(tx)));

            let mut question = packet(customer, web);
            question[3] = 28; // length
            question[8] = 64; // hops
            question[20..26].copy_from_slice(&[0, 22, 27, 90, 0, 8]); // port 22 to 7002
            let words = question[..20].chunks(2);
            let sum: u32 = words.map(|w| u32::from(w[0]) << 8 | u32::from(w[1])).sum();
            let checksum = !((sum >> 16) as u16 + sum as u16);
            question[10..12].copy_from_slice(&checksum.to_be_bytes());
            deliver(&sink, InnerFamily::V4, &question).await;
            let answer = tokio::time::timeout(Duration::from_secs(5), async {
                loop {
                    let packet: Vec<u8> = rx.recv().await.unwrap();
                    if packet[12..16] == web {
                        return packet;
                    }
                }
            });
            let answer = answer.await.expect("no answer came back");
            assert_eq!(answer[16..20], customer);
            assert_eq!(answer[20..24], [27, 90, 0, 22]);
            assert_eq!(&answer[28..], b"the web");
            println!("exit: answered");

            sink.close();
            deliver(&sink, InnerFamily::V4, &question).await;
            tokio::time::sleep(Duration::from_secs(1)).await;
            println!("exit: ended");
        }
    }

    #[cfg(test)]
    mod parse_tests {
        use super::{ipv4_dst, ipv4_src};
        use std::net::Ipv4Addr;

        // Minimal 20-byte IPv4 header: version/IHL=0x45, src@12, dst@16.
        fn pkt(src: [u8; 4], dst: [u8; 4]) -> Vec<u8> {
            let mut b = vec![0u8; 20];
            b[0] = 0x45;
            b[12..16].copy_from_slice(&src);
            b[16..20].copy_from_slice(&dst);
            b
        }

        #[test]
        fn parses_src_and_dst() {
            let b = pkt([10, 66, 81, 2], [1, 1, 1, 1]);
            assert_eq!(ipv4_src(&b), Some(Ipv4Addr::new(10, 66, 81, 2)));
            assert_eq!(ipv4_dst(&b), Some(Ipv4Addr::new(1, 1, 1, 1)));
        }

        #[test]
        fn rejects_non_ipv4_and_short() {
            let mut b = pkt([10, 66, 0, 2], [8, 8, 8, 8]);
            b[0] = 0x60; // IPv6 version nibble
            assert_eq!(ipv4_src(&b), None);
            assert_eq!(ipv4_dst(&b), None);
            assert_eq!(ipv4_src(&[0x45, 0, 0]), None); // too short
        }

        #[test]
        fn multi_customer_distinct_dst() {
            // The #695 win: two return packets resolve to two different
            // inner IPs → two different customers (no cross-routing).
            let a = pkt([1, 1, 1, 1], [10, 66, 0, 5]);
            let c = pkt([1, 1, 1, 1], [10, 66, 0, 9]);
            assert_eq!(ipv4_dst(&a), Some(Ipv4Addr::new(10, 66, 0, 5)));
            assert_eq!(ipv4_dst(&c), Some(Ipv4Addr::new(10, 66, 0, 9)));
            assert_ne!(ipv4_dst(&a), ipv4_dst(&c));
        }
    }
}

#[cfg(target_os = "linux")]
pub use imp::TunForwardSinkImpl as TunForwardSink;

#[cfg(not(target_os = "linux"))]
mod imp {
    use super::*;

    /// Non-Linux stub. Construction always fails so the supervisor can
    /// log + fall back to LoggingSink without polluting the call site
    /// with platform conditionals.
    pub struct TunForwardSinkImpl;

    impl TunForwardSinkImpl {
        pub fn new(
            _ifname: &str,
            _inner_cidr: &str,
            _wan_iface: &str,
            _guard: Arc<EgressGuard>,
        ) -> Result<Arc<Self>, TunSetupError> {
            Err(TunSetupError::UnsupportedPlatform(std::env::consts::OS))
        }

        pub fn attach_encapsulator(self: &Arc<Self>, _enc: Arc<dyn OutboundEncapsulator>) {}

        pub fn offer(self: &Arc<Self>) -> crate::health::Offer {
            crate::health::Offer(tokio::sync::watch::channel(None).1)
        }
    }

    #[async_trait]
    impl InnerPacketSink for TunForwardSinkImpl {
        async fn deliver(
            &self,
            _packet: InnerPacket<'_>,
            _enc: Option<&(dyn OutboundEncapsulator + 'static)>,
        ) {
        }
    }
}

#[cfg(not(target_os = "linux"))]
pub use imp::TunForwardSinkImpl as TunForwardSink;
