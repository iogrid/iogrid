# Operator runbook — pair a real provider daemon for VPN

> Source: live verification 2026-06-01 by iogrid-lead.
> Companion to `docs/runbooks/vpn/customer-onboarding.md`.

End-state: a residential PC or Mac runs the `iogridd` daemon, registers
with vpn-svc, publishes ICE candidates, and accepts customer WireGuard
peer bindings — so the customer's `curl ifconfig.me` returns the
provider's exit IP.

## Install a VPN exit (Linux)

A VPN exit is a Linux machine that the internet reaches on UDP port 51820. Its
owner signs in at `https://iogrid.org/onboard`, copies the command for Linux and
adds `IOGRID_VPN=1`:

```bash
curl -fsSL https://iogrid.org/install/linux | sudo IOGRID_PAIR_CODE=<token> IOGRID_VPN=1 sh
```

The installer writes the system service `iogridd` (account `iogrid`, state in
`/var/lib/iogrid`, only the rights to manage the network), and the program keeps
the VPN settings in its `config.toml`. Then open UDP 51820 in the firewall of the
machine and of the hoster, and forward it if there is a router.

If the installer finds the wrong ones, give the network interface with
`IOGRID_WAN_IFACE` and the public address with `IOGRID_PUBLIC_IP`. Without a
public address of its own, the machine publishes the one that a STUN server sees.

A machine that is a provider already becomes a VPN exit with the same command
without the code; it stays the same machine for iogrid. What follows below is the
same by hand, for a program built from source.

---

## Getting a pairing token

A host must be paired before the coordinator accepts anything from it. The web
UI does not hand out pairing tokens yet, so an operator with cluster access
issues one for the user who will own the host. It works once, for up to an hour:

```bash
kubectl -n iogrid port-forward svc/providers-svc 8081:8080 &
SVC_TOKEN=$(kubectl -n iogrid get secret identity-svc-secrets -o jsonpath='{.data.IOGRID_SERVICE_TOKEN}' | base64 -d)
curl -sS localhost:8081/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken \
  -H "Authorization: Bearer $SVC_TOKEN" -H 'Content-Type: application/json' \
  -d '{"owner_user_id":{"value":"<user id of the owner>"},"ttl_seconds":3600}' | jq -r .pairingToken
```

Pairing a host again keeps its provider id as long as `key.pem` in its state
directory is the same.

---

## Bastion smoke pair (Linux host on a public IP)

Use this when you want a paired provider running on the same Linux box
you're testing from. The bastion provider isn't "residential" — it's
a stand-in so the data plane has a real target.

```bash
# 1. Build the daemon (one-shot; release binary cached).
cd /home/openova/repos/iogrid
cargo build --release --bin iogridd

# 2. Run with --public-ip pinned to the bastion's externally-reachable
#    IPv4. Otherwise the daemon only publishes LAN host candidates
#    (10.x, 172.17.x) which customers outside the LAN can't route to.
#    Pair first: vpn-svc accepts only paired hosts. Do not pass
#    --provider-id afterwards, it would replace the id from the pairing.
PUBLIC_IP=$(curl -s4 ifconfig.me)
sudo setcap cap_net_admin+eip ./daemon/target/release/iogridd

./daemon/target/release/iogridd --state-dir=/tmp/iogridd-vpn-state \
  pair "$PAIR_TOKEN" --coordinator-url https://api.iogrid.org

nohup ./daemon/target/release/iogridd \
  --state-dir=/tmp/iogridd-vpn-state \
  --vpn-svc=https://api.iogrid.org \
  --vpn-listen-addr=0.0.0.0:51820 \
  --region=us-east-1 \
  --public-ip="$PUBLIC_IP" \
  > /tmp/iogridd-vpn.log 2>&1 &
disown

# 3. Verify registration + candidate publication. The list of providers holds
#    home addresses and needs the service token ($SVC_TOKEN from above).
sleep 5
curl -s "https://api.iogrid.org/v1/vpn/regions" | jq '.regions'
kubectl -n iogrid port-forward svc/vpn-svc 8082:8080 &
curl -s -H "Authorization: Bearer $SVC_TOKEN" \
  "localhost:8082/v1/vpn/regions/us-east-1/providers?limit=50" | jq '.providers[].candidate_set'
```

Expected: at least one `candidate_type=host` entry with the public IPv4
+ a higher priority than the LAN candidates (the #557 boost).

If srflx discovery succeeds (post-#551 daemon), you'll also see a
`candidate_type=srflx` entry that maps the bastion's local port to the
external STUN-mapped address. With both, residential providers behind
NAT don't need the `--public-ip` override.

---

## Residential install (home PC or Mac, behind NAT)

End-state install path the customer-facing README points at. Different
binary (`installer/install.sh`, NOT the customer `install-cli.sh`):

```bash
curl -fsSL https://iogrid.org/installer/install.sh | sh
```

This installs the platform-specific package:
- Linux: .deb / .rpm / .apk → systemd unit `iogridd.service`
- macOS: signed .pkg → `LaunchAgent io.iogrid.daemon`
- Windows: signed .msi → Windows service `IogridDaemon`

After install, the daemon launches with defaults from `config.toml`. To
join the VPN data plane the operator pastes a pairing token from
`https://iogrid.org/provider` — that token mints a `provider_id` + mTLS
identity bundle bound to this device.

**NAT traversal (when --public-ip isn't available):**
1. Daemon STUNs on the same UDP socket `vpn_listen_addr` binds to. The
   default `stun.iogrid.org` is not exposed and has no DNS record, so it falls
   back to a public STUN server. Do not pass `--stun-server` with the address
   of the cluster: an address that resolves but does not answer has no fallback.
2. The mapped address from the STUN BINDING SUCCESS is published as a
   `srflx` ICE candidate (priority 4 per the SDK candidateScore).
3. Customer SDK picks the highest-scoring candidate; for residential
   behind 1:1 NAT this is the srflx address.
4. WireGuard handshake initiates from customer → mapped address; NAT
   keeps the binding alive because the daemon also sent a STUN BINDING
   REQUEST through it within the last 30s.

When STUN fails (asymmetric NAT, no public IPv4, ISP CGNAT without
hairpin), the daemon should fall back to a DERP relay — that's
#521 (parked).

---

## Health + bind diagnostics

The log is in the journal (`journalctl -u iogridd`). Look for:

| Line | What it means |
|---|---|
| `provider registered with vpn-svc` | Health POST succeeded — provider is visible in `/v1/vpn/regions` |
| `publishing manual public-IP host candidate (#557)` | --public-ip override is active |
| `srflx discovery failed; publishing host-only` | STUN BINDING failed (#551 was THE common cause; defensive parser landed in #555) |
| `session bound — customer peer upserted + provider key posted` | A customer's WG key was just registered; data plane is now ready for that session |
| `bind session failed; will retry next tick` | Customer's posted key is malformed or the upsert is failing inside boringtun |

---

## Stopping / restarting

```bash
sudo systemctl stop iogridd
sudo systemctl restart iogridd
sudo iogridd --state-dir /var/lib/iogrid status    # exit code 0: up and paired
```

The provider auto-marks itself offline in vpn-svc 90s after the last
health POST stops arriving — customers connecting in that window get
the next healthy provider in the region (or 503 if none).

---

## Reference

- `daemon/crates/core/src/main.rs` — CLI flags + supervisor entrypoint
- `daemon/crates/core/src/vpn_wiring.rs` — vpn-svc + health + ice + binder wire-up
- `daemon/crates/routing/src/ice.rs` — host + srflx candidate discovery, STUN client
- `daemon/crates/routing/src/peer_binder.rs` — assigned-session poll loop
- `daemon/crates/routing/src/boringtun_impl.rs` — WG userspace stack
