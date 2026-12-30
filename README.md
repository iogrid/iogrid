# iogrid

**Distributed compute + bandwidth mesh for the post-cloud era.**

iogrid is a peer-to-peer network where home PC and Mac owners share what their machines can do. By invitation, customers use their app on a phone in the browser and have iOS builds made on real Macs, and the owner of the Mac gets 85 % of what the customer pays, in $GRID on a test network, without value. Not open yet: programs (containers) of customers on Windows, Linux and Mac computers, AI models on graphics cards, and a residential-IP proxy. ioGrid is closed: who is invited signs in. [What works today](./docs/ledger/TRACKER.md) is one page.

Mobile users (iOS / Android) are VPN consumers only — they never share resources, only consume them.

---

## What we offer

### To providers — home PC and Mac owners

One command adds your always-on home device to the network. When it is a Mac and a customer's build runs on it, you get 85 % of what he pays, in $GRID to your wallet, on a test network and without value. Shared bandwidth is recorded and not paid yet. Cash, a free VPN or a donation to a charity instead of $GRID are planned.

You see every byte flowing through your IP in real-time, categorized. The machine passes on customer traffic as long as the program on it runs; you can stop or uninstall it any time. Blocking a single category, destination, or customer is planned.

Mobile devices cannot be providers (iOS / Android platform policy prohibits background bandwidth-sharing).

### To customers — people who make apps

| Workload | Use cases | State |
|----------|-----------|-------|
| **Phones in the browser** | Use and show an Android app, or an iPhone app made for the simulator | by invitation, 0.5 GRID a minute for the first 20 minutes of a day, then 0.01 GRID a minute; when others open it by a link, always 0.5 GRID a minute |
| **iOS builds** | Xcode CI on real Mac hardware | by invitation, 0.5 GRID per started minute |
| **Residential proxy** | E-commerce monitoring, SEO tracking, ad verification | built, not open yet |
| **Computers** | An own program, packed as a container, on somebody's computer: Windows, Linux or Mac | not open yet |
| **AI models** | Answers and speech to text, on people's graphics cards | not open yet |

### To consumers — a VPN

Free unlimited VPN. No subscription required, no ads, no data sale. We make money from the B2B side, not from you.

- **Free tier** — 2 GB/month, 1 server location
- **Plus** — $2.99/month — unlimited bandwidth, 30 countries
- **Pro** — $4.99/month — Plus + ad/tracker blocking, kill switch

#### Quick start (Linux)

```bash
curl -fsSL https://iogrid.org/install-cli.sh | sh         # 1. install
# Make a key at https://iogrid.org/builds, then:
iogrid login --api-key=iog_YOUR_KEY --customer-id=YOUR_ID  # 2. login
iogrid vpn regions                                         # 3. pick a region
iogrid vpn run --region us-east-1                          # 4. tunnel up (Ctrl-C to exit)
# in another shell:
curl ifconfig.me                                           # 5. verify exit IP changed
```

This CLI works on Linux only so far: on macOS and Windows it cannot send the traffic through the tunnel yet.
The iOS app is in a closed beta test; the phone apps are not in the App Store or the Play Store yet.

To share a machine as a provider instead, sign in, open [iogrid.org/macs/new](https://iogrid.org/macs/new) and run the
one command it shows on that machine ([iogrid.org/install](https://iogrid.org/install) explains it).

`iogrid vpn doctor` runs a connectivity self-check; paste the output to a GitHub issue
if anything fails. The control plane is at `https://api.iogrid.org/v1/vpn/*`; the WG
data plane is direct peer-to-peer between your machine and an opted-in residential
provider — iogrid never sees your decrypted traffic.

If a step fails, [docs/runbooks/vpn/customer-onboarding.md](./docs/runbooks/vpn/customer-onboarding.md)
documents what each command does, the expected output, and the operator-side fix for
every failure mode. Operators standing up provider daemons should see
[docs/runbooks/vpn/operator-paired-daemon.md](./docs/runbooks/vpn/operator-paired-daemon.md).

---

## Mobile app (iOS)

The iogrid iOS app ([`mobile/ios/`](./mobile/ios/)) is the consumer surface for
the VPN. v2 ships:

- **Sign in with Apple** — native ASAuthorization flow; no email, no password, no
  account-recovery flow to forget. Anonymous Mullvad-style account number is still
  generated and recoverable on Settings.
- **$GRID payments via Phantom and Ping wallets** — Plus / Pro tiers can be paid
  in $GRID over Solana. Phantom binds via deep-link signature challenge; the
  top-up will go through Ping's payment service, one signed amount at a time
  ([#884](https://github.com/iogrid/iogrid/issues/884)). Stripe remains the fiat fallback. (Note: the $GRID **mainnet
  mint is not deployed yet** — devnet only — so token payments are devnet/testnet
  until TGE.)
- **Real WireGuard data plane** — vendored WireGuardKit drives a
  `NEPacketTunnelProvider` extension. The main app never sees decrypted traffic;
  the tunnel runs in its own process and answers the app's questions about it.
- **Mullvad-grade UX** — one toggle, region picker with latency, quota banner,
  account-number recovery, NWPathMonitor-driven seamless WiFi↔cellular roaming.
  Maestro flows (`.maestro/00-all.yaml`) run before every TestFlight upload; a crash
  of the app stops it.

Tunnel bring-up calls the coordinator at `POST /v1/vpn/sessions/mobile`, which
returns the WireGuard peer config (provider pubkey, endpoint, AllowedIPs, DNS)
the PacketTunnelProvider consumes. Android client tracks behind iOS.

---

## Why iogrid exists

Existing residential-proxy networks have a known opacity problem. Providers don't see what their IP serves. Bandwidth gets resold for purposes the provider would refuse if asked. The 2015 Hola scandal — free-VPN users turned into a botnet without their knowledge — remains the cautionary tale.

Existing distributed-compute networks focus narrowly on GPUs for gamers or crypto-native users. iOS-build CI in particular is wildly undersupplied — every iOS developer pays GitHub Actions ~$0.08/min for Mac runners because Apple's licensing locks builds to Mac hardware.

iogrid bundles both into one platform with three explicit differentiators:

1. **Radical transparency** — providers see every byte flowing through their IP, categorized, in real-time, in a dashboard.
2. **Several ways to be paid** — $GRID on a test network, without value; cash, a free VPN or a donation to a charity are planned.
3. **First-class iOS-build workload** (by invitation) — solving a real CI/CD pain point for the world's iOS developers.

---

## Repository layout

```
iogrid/
├── daemon/         Rust workspace — provider-side binary, cross-compiled for
│                   darwin/{arm64,amd64}, linux/{amd64,arm64}, windows/amd64.
│                   Single static binary, ~5 MB, ~3 MB RSS at idle.
├── coordinator/    Go microservices — k8s-native control plane.
│                   identity-svc, providers-svc, workloads-svc, antiabuse-svc,
│                   billing-svc, telemetry-svc, gateway-bff, proxy-gateway,
│                   build-gateway, vpn-svc, vpn-gateway.
├── web/            Next.js 15 management plane — providers + customers + VPN.
│                   The apex iogrid.org serves this single app (route-segmented
│                   /home, /macs, /phones, /balance, /builds, /you). TypeScript,
│                   Tailwind 4, real-time SSE.
├── mobile/ios/     Expo React Native consumer VPN app — Sign in with Apple,
│                   $GRID via Phantom/Ping, native PacketTunnelProvider with
│                   vendored WireGuardKit, Maestro smoke gate. On TestFlight.
├── proto/          Buf-managed protobuf schemas for all services.
├── infra/k8s/      k8s manifests (NOT Flux-wired yet — reference Kustomizations
│                   suspended). New images are rolled by the CronJob image-roller
│                   (docs/operator/image-roller.md).
└── docs/           Architecture, roadmap, tech specs, incentive model, legal.
```

---

## Documentation

### 📐 Canon (read in this order)

- [ARCHITECTURE](./docs/ARCHITECTURE.md) — how iogrid works: system overview, components, scheduling, transparency layer, DNS + TLS, install UX, observability
- [BUSINESS-STRATEGY](./docs/BUSINESS-STRATEGY.md) — market, competitive landscape, unit economics, currency model ($GRID), multi-tenant fiat-rail relationship with Sociable Cash, off-ramp partners, legal risk
- [SECURITY](./docs/SECURITY.md) — what protects builds, homes, accounts and services, with the file that does it
- [ROADMAP](./docs/ROADMAP.md) — module shipping sequence toward the end state
- [Whitepaper](./docs/whitepaper.md) — $GRID token whitepaper (regulatory artifact, PDF-exported by CI for counsel review)

### 🔧 Build + operate

- [RUNBOOKS](./docs/RUNBOOKS.md) — operator how-tos (status-page incident handling, secrets as files)
- [Public API](./docs/operator/public-api.md) — every method reachable from the internet, who may call it, and how to upgrade a provider daemon
- [New images](./docs/operator/image-roller.md) — how they get to the cluster, how to hold or roll them by hand

### 🟢 Live state ([ledger/](./docs/ledger/))

- [Ledger overview](./docs/ledger/README.md)
- [TRACKER](./docs/ledger/TRACKER.md) — what works today, what is being built, what is planned
- [TRUST](./docs/ledger/TRUST.md) — which surfaces a person has walked on a running installation

### 🏛️ Decision records ([adr/](./docs/adr/))

- [ADR index](./docs/adr/README.md)

### 💡 In-flight design ([proposals/](./docs/proposals/))

- [Proposal index](./docs/proposals/README.md) (none yet)

### 📚 Operator notes

- [Lessons learned](./docs/lessons-learned/README.md) — field notes (none yet)
- [Runbooks and per-incident playbooks](./docs/runbooks/README.md)

### 🌐 Domain subdirs

- [Transparency reports](./docs/transparency/README.md) — quarterly public-facing transparency artifacts
  - [Template](./docs/transparency/TEMPLATE.md) — quarterly report skeleton
  - [2026-Q2](./docs/transparency/2026-Q2.md) — current quarter

---

## Engineering principles

- **End-state architecture, not iterative MVPs.** We design for the target and ship modules toward it. We do not redesign architecture between releases.
- **Bleeding-edge stack.** Rust on the edge (smallest binary, zero GC), Go microservices on k8s, Next.js 15 with React Server Components on the web plane. Connect-Go + Buf for service contracts. NATS JetStream for events.
- **Microservices with strict bounded contexts.** Each service owns one bounded context (identity, providers, workloads, anti-abuse, billing, telemetry). No cross-service joins.
- **Quality is non-negotiable.** WCAG 2.2 AA from day 1. SLOs defined before launch.
- **Strict ticketing discipline.** All work tracked as GitHub Issues on this org. Kanban: `status/in-progress` → `status/uat` → `status/completed`. No untracked work.

---

## Status

End-state architecture documented. Building toward it. See [`docs/ROADMAP.md`](./docs/ROADMAP.md) for the module ship sequence and current focus.

---

## License

The source is public. No licence is chosen yet (likely AGPL-3.0 for the daemon, proprietary for the coordinator).
