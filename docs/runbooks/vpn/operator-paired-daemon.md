# Operator runbook — pair a real provider daemon for VPN

> Companion to `docs/runbooks/vpn/customer-onboarding.md`.

End-state: a residential PC or Mac runs the `iogridd` daemon, registers
with vpn-svc, publishes ICE candidates, and accepts customer WireGuard
peer bindings — so the customer's `curl ifconfig.me` returns the
provider's exit IP.

## Install a VPN exit (Linux)

A VPN exit is a Linux machine that the internet reaches on UDP port 51820. Its
owner signs in at `https://iogrid.org/macs/new/get`, copies the command for Linux and
adds `IOGRID_VPN=1`:

```bash
curl -fsSL https://iogrid.org/install/linux | IOGRID_PAIR_CODE=<token> IOGRID_VPN=1 sh
```

The installer writes the system service `iogridd` (account `iogrid`, state in
`/var/lib/iogrid`, only the rights to manage the network), and the program keeps
the VPN settings in its `config.toml`. `IOGRID_VPN=1` is also the owner's word that
customers use his connection (`share_connection = true`). Without that line the exit
stays closed, and `iogridd status` says so. Then open UDP 51820 in the firewall of the
machine and of the hoster, and forward it if there is a router.

If the installer finds the wrong ones, give the network interface with
`IOGRID_WAN_IFACE` and the public address with `IOGRID_PUBLIC_IP`. Without a
public address of its own, the machine publishes the one that the coordinator
sees.

A machine that is a provider already becomes a VPN exit with the same command
without the code; it stays the same machine for iogrid. What follows below is the
same by hand, for a program built from source.

---

## Getting a pairing token

A host must be paired before the coordinator accepts anything from it. The user who will own the host signs in, opens
`https://iogrid.org/macs/new/get` and copies the token out of the command (the value of `IOGRID_PAIR_CODE`). It works for one
machine, for 30 minutes. `iogridd pair` asks for it.

Pairing a host again keeps its provider id as long as `key.pem` in its state
directory is the same.

---

## Smoke pair on a Linux host with a public address

Use this when you want a paired provider running on the same Linux box
you're testing from. Such a provider isn't "residential" — it's a stand-in so
the data plane has a real target.

```bash
# 1. In the root of this repository: build the daemon.
(cd daemon && cargo build --release --bin iogridd)

# 2. Run it. The daemon asks the coordinator which IPv4 address it is seen
#    under and publishes that with the port of --vpn-listen-addr. Pass
#    --public-ip only when customers must use another address, for example
#    that of a UDP load balancer in front.
#    Pair first: vpn-svc accepts only paired hosts. Do not pass
#    --provider-id afterwards, it would replace the id from the pairing.
sudo setcap cap_net_admin+eip ./daemon/target/release/iogridd

./daemon/target/release/iogridd --state-dir=/tmp/iogridd-vpn-state \
  pair "$PAIR_TOKEN" --coordinator-url https://api.iogrid.org

nohup ./daemon/target/release/iogridd \
  --state-dir=/tmp/iogridd-vpn-state \
  --vpn-svc=https://api.iogrid.org \
  --vpn-listen-addr=0.0.0.0:51820 \
  --region=us-east-1 \
  > /tmp/iogridd-vpn.log 2>&1 &
disown

# 3. Verify registration + candidate publication. The list of providers holds
#    home addresses and needs the service token.
sleep 5
SVC_TOKEN=$(kubectl -n iogrid get secret identity-svc-secrets -o jsonpath='{.data.IOGRID_SERVICE_TOKEN}' | base64 -d)
curl -s "https://api.iogrid.org/v1/vpn/regions" | jq '.regions'
kubectl -n iogrid port-forward svc/vpn-svc 8082:8080 &
curl -s -H "Authorization: Bearer $SVC_TOKEN" \
  "localhost:8082/v1/vpn/regions/us-east-1/providers?limit=50" | jq '.providers[].candidate_set'
```

Expected: exactly one entry, with the public IPv4 and the port of
`--vpn-listen-addr`: `candidate_type=srflx`, or `host` when `--public-ip` is
set. The addresses of the machine inside its own network are not published.

---

## Residential install (home PC or Mac, behind NAT)

The owner opens `https://iogrid.org/macs/new/get`, signs in and runs the command shown there on the machine. It installs the
program, pairs it and starts the service; the page shows the machine as soon as it is online. The command without the
token updates the program later.

**NAT traversal:**
1. The daemon asks the coordinator (`GET /api/v1/providers/address`) which
   IPv4 address its home is seen under. When a gateway in front of the
   coordinator hides that, the answer is an address inside the cluster. The
   daemon then asks two public STUN servers, `stun.cloudflare.com` and
   `stun.l.google.com`. They learn the address of the home and nothing else, and
   every address that they tell counts as the home's. The daemon asks when a stream to the coordinator opens, when the machine's interfaces or
   its way to the coordinator change, when two pings on that stream are missing
   (one comes every 5 seconds), and otherwise every one to two minutes. Until
   it knows the address, and while the coordinator is silent, it asks at least
   every 10 seconds. An answer holds for 5 minutes, for 1 minute when nothing
   at all comes from the coordinator, and until the machine's interfaces change.
   So the homes' VPN customers have no internet while an outage of the
   coordinator lasts longer than a minute.
2. That address with the port of `vpn_listen_addr` is published as a `srflx`
   ICE candidate. The router has to forward this UDP port to the machine.
3. WireGuard handshake initiates from customer → that address.

**A router with rules of its own:** when it sends the questions to the coordinator
or to the STUN servers over another line, or through a VPN, than the rest, the
daemon learns the address of that way only. `iogridd --public-ip <address>
configure` names the other one, and nobody reaches it from then on. A machine that
serves VPN customers tells them this address too, so there it has to be one that the
router forwards to the machine.

While the address is not known, the daemon refuses all customers' traffic and
withdraws the proxy and the VPN from the coordinator. A home that lets no UDP
out can serve the proxy; the VPN needs UDP.

**Many homes under one address:** the coordinator tells no address (503) while
providers of three or more owners are seen under it, and logs
`provider.shared_address` in providers-svc. These homes are not on offer. (An
address inside the cluster is told all the same, and the homes ask the STUN
servers.) Find
out which of the two it is:
- a proxy in front of the edge, for example a CDN: count it in
  `TRUSTED_PROXY_HOPS` (`infra/k8s/traefik/README.md`). Every home is then told
  its own address.
- a carrier's NAT that many homes really share: add the address, or its range in
  CIDR form, to `CARRIER_NAT_ADDRESSES` in
  `infra/k8s/base/providers-svc/configmap.yaml` (a list with commas) and restart
  providers-svc. Its homes can serve the proxy then. Never add the address of a
  proxy of ours there: homes would take it for their own.

**Ports that customers do not reach:** 21, 69, 111, 137, 161, 514, 554, 1701,
1719, 1720, 1723, 2000, 5060, 5061, 6566, 6667, 7070, 8554 and 10080, over TCP
and UDP. Home routers take part in the protocols of these ports. The same list
is `RefusedPorts` in `coordinator/shared/publicnet`. Port 25 (mail from server
to server) is refused too: the home's address would end on block lists.

**The WAN interface (Linux):** customers' VPN traffic leaves by the interface
that `--wan-iface` (or `IOGRID_WAN_IFACE`) names, `eth0` without it, and by no
other. While the machine reaches the internet by another one, for example Wi-Fi
in place of the cable or a VPN of the owner, the VPN is not on offer and the log
names both.

**Firewall of the machine (Linux):** while the VPN exit runs, the daemon keeps
its rules in chains named `IOGRID-VPN` in the tables `mangle`, `filter` and
`nat`, and `IOGRID-VPN-IN` in `nat`; `daemon/crates/routing/src/firewall.rs`
lists them. They are called before all other rules. Every ten seconds the daemon
looks whether they are all there and first, and sets them again if not. While
that fails, the exit is closed and not on offer. Customers' TCP and UDP leaves
from the ports 61001 to 65535, and only answers come in on those from the WAN
interface. So:

- `--vpn-listen-addr` needs a port below 61001; with another one the VPN stays off;
- a service of the machine that has to be reachable over the WAN interface
  needs a port below 61001 as well;
- `REDIRECT` and `DNAT` rules of the machine, for example to a DNS server at
  home, do not apply to customers' connections;
- a program that puts its own rules in front again and again keeps the exit busy
  or closed: give one of the two another machine;
- the rules go when the daemon stops. Three rules that an earlier version left
  behind (two in `FORWARD` that name `iogrid-tun0`, and
  `-t nat POSTROUTING -o <wan> -j MASQUERADE`) go at the first start of this
  one, which logs each. Whoever had that last rule for a purpose of his own
  adds it again.

Without a port-forward, or behind a carrier's NAT, the daemon should fall back
to a DERP relay — that's #521 (parked).

---

## Health + bind diagnostics

The log is in the journal (`journalctl -u iogridd`). Look for:

| Line | What it means |
|---|---|
| `provider registered with vpn-svc` | Health POST succeeded — provider is visible in `/v1/vpn/regions` |
| `publishing manual public-IP host candidate (#557)` | --public-ip override is active |
| `home address known, customers can be served` | The coordinator has told the address of this home; proxy and VPN are on offer from here on |
| `home address no longer known: ...` | No answer for 5 minutes, nothing from the coordinator for 1 minute, or another network: customers' traffic is refused, proxy and VPN are not on offer |
| `--vpn-listen-addr needs a port below 61001; VPN disabled` | The ports from 61001 on belong to customers' connections |
| `removed a firewall rule of an earlier daemon: ...` | See "Firewall of the machine" above |
| `our server does not tell this home's address: customers cannot be served; asking on` | Three questions in a row have failed; `reason` says how. `503`: see "Many homes under one address" above. An address that is not public: the edge puts its own or a private address into the forwarded header, and no home can serve until that is repaired. Anything else: the way to the coordinator |
| `the VPN exit's firewall rules were gone or not first; they are set again` | Another program has changed the firewall. Nothing to do unless it comes again and again |
| `the VPN exit's firewall rules cannot be kept: ...` | `error` says why. The exit is closed and not on offer until the rules stand again; the daemon tries every ten seconds |
| `the VPN is not offered: the internet is reached by another interface ...` | `leaves_by` is the interface in use, `wan_iface` the one of the exit. Start the daemon with `--wan-iface <leaves_by>`; when the change is a passing one, wait: the offer comes back by itself |
| `reading this machine's addresses failed: ...` | `error` says why. If it never worked, no customer is served; else what was read last counts. The daemon tries every second |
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
- `daemon/crates/routing/src/ice.rs` — publishes the public address
- `daemon/crates/routing/src/egress.rs` — what customers may reach
- `daemon/crates/routing/src/firewall.rs` — the rules of the exit; `daemon/scripts/exit-rules-net.py` tries them on a real kernel (daemon-other-systems)
- `daemon/crates/routing/src/peer_binder.rs` — assigned-session poll loop
- `daemon/crates/routing/src/boringtun_impl.rs` — WG userspace stack
