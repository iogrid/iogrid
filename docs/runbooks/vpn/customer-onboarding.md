# Customer VPN onboarding — operator + end-user runbook

> `.github/workflows/vpn-e2e-smoke.yml` does all of these steps against the live VPN.

This is the older VPN, inside the command-line tool `iogrid`. A person takes the program `iogrid-vpn` instead,
which needs neither a key nor a customer ID: <https://iogrid.org/vpn?on=linux>, [`vpn/README.md`](../../../vpn/README.md).
The steps here are for our own check of the live VPN, and for somebody who has a key for it from before:

```bash
curl -fsSL https://iogrid.org/install-cli.sh | sh
iogrid login --api-key=iog_YOUR_KEY --customer-id=YOUR_ID
iogrid vpn connect    # stays open until Ctrl-C
curl ifconfig.me      # in another shell: exit IP changed
```

This works on Linux only so far. On macOS and Windows `iogrid vpn connect` refuses: it sets no routes there yet.

This runbook documents what each step actually does in production, what
fails when each step is broken, and how operators fix it.

---

## Step 1 — install-cli.sh

**URL:** `https://iogrid.org/install-cli.sh` (200 OK, ~2 KB POSIX sh)

**What it does:** detects OS+arch, fetches the matching binary from
`https://github.com/iogrid/iogrid/releases/latest/download/iogrid-<os>-<arch>`,
chmod +x, drops it in `/usr/local/bin/iogrid` (or `~/.local/bin/iogrid`
without sudo), then prints the next-steps banner.

**Common failures**

| Symptom | Likely cause | Fix |
|---|---|---|
| `HTTP/2 404` on iogrid.org/install-cli.sh | Web pod stale, doesn't have `web/public/install-cli.sh` baked in | Roll the web Deployment to latest digest (`kubectl -n iogrid set image deploy/web web=harbor.openova.io/iogrid/web@sha256:<latest>`); see #558 closure |
| GitHub release returns 404 | `latest` tag pointing at a release without that arch asset | Re-tag a new `v0.x.y-cli` release; cli-ci.yml auto-uploads all 5 binaries (linux/darwin × amd64/arm64 + windows) |
| Binary banner says "Phase-1" | Binary was built before the wording cleanup | Cut a new `v0.x.y-cli` release; #557 closure shipped `v0.1.1-cli` |

---

## Step 2 — iogrid login

**Endpoint touched:** none on login itself (writes
`~/.config/iogrid/credentials.json` locally). On the FIRST authenticated
RPC the API key is sent as bearer token to billing-svc.ValidateApiKey
via vpn-svc.

**Where to get the key:** https://iogrid.org/builds — sign in, make a key
and copy it (`iog_…`). The customer ID is the number of the balance that the key belongs to. No page of the website
shows it: the administrator view has it, in the address of that balance (`/people/person?…&b=`).

**Common failures**

| Symptom | Likely cause | Fix |
|---|---|---|
| `ERROR: --api-key and --customer-id are required` | Both flags missing | Re-run with `--api-key` AND `--customer-id` |
| `vpn connect: api key rejected` | Key revoked, never minted, or vpn-svc auth mis-wired | (a) Make a new key at iogrid.org/builds, in the same balance: the customer ID stays. (b) Check `kubectl -n iogrid logs deploy/vpn-svc | grep "api key validation"` — must say "enabled", not "disabled". If disabled, BILLING_SVC_URL env was stripped (see #561). |

---

## Step 3 — iogrid vpn regions

**Endpoint:** unauthenticated `GET https://api.iogrid.org/v1/vpn/regions`.

**Expected output:** one row per region with `healthy_providers` ≥ 1. A customer needs this
step only to choose: without `--region`, `iogrid vpn connect` takes the region with the most
machines online, and of several with as many the first in this list.

| Symptom | Cause | Fix |
|---|---|---|
| A region is not in the list | No paired daemon registered + healthy in region | Pair a daemon on a public IP — see [operator-paired-daemon.md](./operator-paired-daemon.md) |
| HTTP error connecting | api.iogrid.org down or Traefik IngressRoute lost | Check `kubectl -n iogrid get pods -l app.kubernetes.io/name=vpn-svc` + `kubectl -n traefik get ingressroute` |

---

## Step 4 — iogrid vpn connect

This is the long step. With `IOGRID_VERBOSE=1` the CLI prints on success:

```
Connecting to iogrid VPN (region=de-frankfurt, coordinator=https://api.iogrid.org)...
Requesting session from Coordinator...
Session created: <uuid>
Creating WireGuard interface...
Customer WG pubkey posted; waiting for provider binding...
Got N ICE candidates + provider pubkey from provider
Picked candidate: <ip>:<port> (type=host)
Configuring WireGuard peer...
Bringing up WireGuard interface...
Confirming working candidate to Coordinator...
✓ VPN tunnel established successfully!
```

It then holds the tunnel until Ctrl-C: the tunnel ends with the program.

**Required local capabilities:**

```bash
sudo setcap cap_net_admin+eip "$(command -v iogrid)"
```

**Common failures**

| Symptom | Cause | Fix |
|---|---|---|
| `WireGuard interface creation needs CAP_NET_ADMIN` | Capabilities missing on the binary | Run the `setcap` above |
| `timeout waiting for provider binding (provider_wg_public_key="", candidates=N)` | Daemon's peer-binder loop isn't seeing the session or can't post back its WG pubkey | Check `journalctl -u iogridd -n 50` on the daemon host for `"upsert peer failed"` (#536). On the cluster side, check `vpn-svc` postgres SELECT includes `provider_wg_public_key` cols (#536 fix in ead6581) |
| `confirm candidate: unexpected status 500` | SDK posted wrong field names OR daemon registered private-only candidates | (1) Bump SDK to v0.1.1-cli+ (e0cbb2b fixed JSON tag mismatch). (2) Run the installer on the provider again with `IOGRID_PUBLIC_IP=<reachable-ip>` (#557) |
| `✓ established` but no traffic flows | Data plane gap — provider daemon isn't NAT-forwarding inner packets | See step 5 |

---

## Step 5 — curl ifconfig.me (exit-IP assertion)

**Expected:** the IP returned must DIFFER from your machine's baseline
exit IP. Identical IP means the tunnel handshake succeeded but the
provider isn't forwarding bytes: look at that provider's daemon.

**CI verification:** `.github/workflows/vpn-e2e-smoke.yml` runs this
every 3 hours, and by hand, against the live deployment + a long-lived test
customer. It connects to Frankfurt, or when no machine is online there to the first region
that has one. When no region has one, the run is red. When the two secrets for the
test customer are not set nothing can be tested: the
run then says so and ends as cancelled, neither green nor red. While the runs of the
timer are red, or could test nothing for 7 days, one open issue with the title
`vpn-e2e-smoke, run by the timer, is not green` says so; a green run closes it,
a day after its last line at the earliest.

---

## Operator quick reference

| Action | Command |
|---|---|
| Roll vpn-svc to git-pinned image | `kubectl -n iogrid apply -f infra/k8s/base/vpn-svc/deployment.yaml` |
| Force re-pull (image digest unchanged) | `kubectl -n iogrid rollout restart deploy/vpn-svc` |
| Tail vpn-svc API-key + binder logs | `kubectl -n iogrid logs -f deploy/vpn-svc \| grep -E "api key\|bind"` |
| Inspect assigned sessions for a provider | Only that provider's daemon may ask; as an operator, port-forward `vpn-svc` and send the service token ([customer-connect-smoke.md](./customer-connect-smoke.md)): `curl localhost:8080/v1/vpn/providers/<provider-uuid>/assigned-sessions` |
| Inspect provider ICE candidates | Same way: `curl localhost:8080/v1/vpn/providers/<provider-uuid>/candidates` |
| Restart paired-provider daemon | `sudo systemctl restart iogridd` (Linux) / `sudo launchctl kickstart -k system/org.iogrid.daemon` (macOS) |

---

## Reference

- `cmd/iogrid/main.go` — CLI source
- `sdks/go/vpn/bastion_client.go` — SDK Connect flow
- `coordinator/services/vpn-svc/internal/server/handlers.go` — coordinator HTTP surface
- `daemon/crates/core/src/vpn_wiring.rs` — provider daemon supervisor wire-up
- `daemon/crates/routing/src/peer_binder.rs` — daemon's session bind loop
- `infra/k8s/base/vpn-svc/deployment.yaml` — k8s manifest (pinned to harbor.openova.io per #561)
