# Architecture

> **WHAT:** Canonical "how iogrid works" — system overview, component design, scheduling, transparency layer, security, DNS + TLS, install UX, observability.
> **AUTHORITY:** Canon. Supersedes (now-removed) `TECH.md`, `DNS_TLS.md`.
> **POINTER:** Business-strategy context (market, pricing, $GRID, legal) lives in [`BUSINESS-STRATEGY.md`](./BUSINESS-STRATEGY.md). Module-ship sequence in [`ROADMAP.md`](./ROADMAP.md). Per-component design notes co-locate with code (e.g. `coordinator/services/<name>/README.md`).

End-state architecture. We build modules in sequence toward this target — we do not iterate the architecture itself.

---

## 1. System overview

### 1.1 One platform, four workload types

iogrid is a single coordinated platform with pluggable workload modules. The same provider daemon, coordinator, auth, billing, and transparency layer serves all four workload types — what changes is the workload-specific execution module.

```
                       ┌──────────────────────────────────────────────────┐
                       │              Customer-facing API                  │
                       │  REST + gRPC, OpenAPI spec, per-key billing       │
                       └──────────────────┬────────────────────────────────┘
                                          │
                       ┌──────────────────▼────────────────────────────────┐
                       │              Workload Scheduler                   │
                       │  Match requests → eligible providers by:          │
                       │   - capability (proxy / docker / gpu / ios-build) │
                       │   - geo (country / region)                        │
                       │   - quality score (uptime, latency, reputation)   │
                       │   - provider opt-ins (category, destination)      │
                       │   - load (current bandwidth / cpu utilization)    │
                       └──────────────────┬────────────────────────────────┘
                                          │
            ┌────────────────────────────┬┴──────────────────────┬─────────────────────────┐
            │                            │                       │                         │
   ┌────────▼─────────┐    ┌────────────▼────────┐  ┌────────────▼─────────┐   ┌──────────▼──────────┐
   │ Bandwidth router │    │ Docker workload    │  │ GPU workload         │   │ iOS-build workload  │
   │ (SOCKS5 + WG)    │    │ scheduler (k8s-    │  │ (CUDA / MLX,         │   │ (Tart macOS VMs +   │
   │                  │    │  lite, no etcd)    │  │  per-provider)       │   │  Xcode env images)  │
   └────────┬─────────┘    └────────────┬────────┘  └────────────┬─────────┘   └──────────┬──────────┘
            │                            │                       │                         │
            └────────────────────────────┴───────────────────────┴─────────────────────────┘
                                          │
                              ┌───────────▼──────────┐
                              │  Provider transport  │
                              │  gRPC over TLS,      │
                              │  long-lived bidi     │
                              │  streams. WireGuard  │
                              │  tunnel for bandwidth│
                              │  workload only.      │
                              └───────────┬──────────┘
                                          │
              ┌───────────────────────────┴────────────────────────────┐
              │                                                        │
       ┌──────▼──────────────┐                              ┌──────────▼───────────┐
       │  Provider Daemon    │                              │  Provider Daemon     │
       │  (macOS / Apple Si) │                              │  (Linux x86_64)      │
       │                     │                              │                      │
       │  - WireGuard client │                              │  - WireGuard client  │
       │  - Tart (macOS VMs) │                              │  - Docker / Podman   │
       │  - Docker (Colima)  │                              │  - NVIDIA Container  │
       │  - MLX (GPU infer)  │                              │    Toolkit (if GPU)  │
       │  - Local control UI │                              │  - Local control UI  │
       └─────────────────────┘                              └──────────────────────┘
```

### 1.2 Stack summary

> Source: previously `docs/TECH.md` §"Stack summary" (merged here on 2026-05-20).

| Component | Language | Runtime | Why |
|-----------|----------|---------|-----|
| **Provider daemon** | Rust (stable) | tokio async, single static binary | Smallest binary, lowest RAM/CPU footprint, no GC pauses, memory-safe. ~5 MB statically linked, ~30 MB peak RSS for the supervisor process. |
| **Coordinator microservices** | Go 1.25+ | grpc-go + connect-go, k8s-native | Matches OpenOva stack patterns, fastest iteration loop, excellent observability ecosystem. |
| **Management plane** | TypeScript 5.x + Next.js 15 | React Server Components + Edge runtime | Server-first rendering, SEO, instant hot reload. shadcn/ui on Radix primitives, Tailwind 4. |
| **Data plane** | Postgres (CloudNativePG, the `iogrid-pg` cluster) + Valkey (today still Redis) + NATS JetStream | k8s | Postgres-per-service (logical) for isolation; continuous WAL archiving + PITR to an **in-cluster MinIO** today (offsite Hetzner is a follow-up). Valkey for hot session/routing state. NATS for cross-service events. |
| **Object storage** | S3-compatible (in-cluster MinIO; Hetzner Object Storage as a later offsite target) | | Postgres backups. The source and the results of iOS builds, once `build-gateway` has a bucket ([RUNBOOKS, section 7](./RUNBOOKS.md)). |
| **Observability** | OpenTelemetry + Grafana + Loki + Tempo | k8s | Existing OpenOva mothership stack — federated in. |
| **Between services** | NetworkPolicy, projected service-account tokens | k8s | One policy per workload: only the connections in `infra/k8s/connections.yaml` are open. The callers show which service they are (§5.4). |
| **CI/CD** | GitHub Actions → ghcr.io + harbor.openova.io (dual-push) → the CronJob `image-roller` ([image-only roll](./operator/image-roller.md)) | k8s | SHA-pinned image deploys. ghcr.io is the public source of truth; `harbor.openova.io/iogrid` is the in-cluster mirror the cluster actually pulls from (bypasses per-package ACLs). The 6h `harbor-mirror-verify` cron catches silent dual-push regressions. **iogrid is NOT Flux-wired yet** — the reference Flux Kustomizations are suspended because the committed manifests drifted from working prod; the only safe live deploy is that of images alone. An off-prod runtime-validation gate runs green in CI. See [`runbooks/2026-05-24-harbor-mirror-bypass.md`](./runbooks/2026-05-24-harbor-mirror-bypass.md). |

### 1.3 Where the present installation departs from the platform standard

ioGrid becomes a product that is installed on the OpenOva platform with one Helm chart. What differs today:

| Today | On the platform |
|---|---|
| Kustomize manifests (`infra/k8s/`) and an image-only roll-out script | One chart, `coordinator/charts/iogrid` |
| Sealed Secrets, handed to the services as environment variables | OpenBao, handed over as mounted files ([RUNBOOKS §5](./RUNBOOKS.md#secrets-as-files)) |
| Redis; MinIO for the database backups | Valkey; the platform's database backup |
| Traefik in front (§10.6) | Gateway API |
| Our own OpenTelemetry collector (`telemetry-svc`) | The platform's collector |
| One shared token between all services, and beside it a projected service-account token that is counted (§5.4) | The same, the shared one as a mounted file; later the projected tokens decide |
| Our own identity service (§5) | Stays for the first install, then Keycloak as issuer: [ADR 0002](./adr/0002-own-identity-service-first.md) |

---

## 2. Provider daemon (Rust)

> Source: previously `docs/TECH.md` §"Provider daemon" + `docs/ARCHITECTURE.md` §"Daemon" (merged here on 2026-05-20).

Installed on provider devices. One binary, OS-conditional behaviour.

### 2.1 Why Rust, not Go, on the edge

Go is excellent for the coordinator (microservices, observability ergonomics, fast iteration). On the provider's PC, Go's runtime overhead matters:

| Metric | Go static binary | Rust static binary |
|--------|------------------|--------------------|
| Cold-start RSS | ~12 MB | ~3 MB |
| Idle CPU (8h) | ~0.3 % | ~0.05 % |
| Binary size | ~18 MB stripped | ~5 MB stripped |
| GC pause | ~100µs spikes | none |
| Battery impact on laptop | noticeable on M1 Air | negligible |

For a daemon that should be invisible to a non-technical user, the Rust delta matters. Apple's Activity Monitor shows ~3 MB of memory — won't trigger any "this app is using too much memory" warning.

### 2.2 Targets enabled by default

| Target triple | Workload types enabled by default |
|---------------|-----------------------------------|
| `darwin/arm64` (Apple Silicon Mac) | bandwidth, docker (via Colima), gpu (MLX), ios-build (Tart) |
| `darwin/amd64` (Intel Mac) | bandwidth, docker |
| `linux/amd64` | bandwidth, docker, gpu (CUDA if NVIDIA present) |
| `linux/arm64` | bandwidth, docker (limited container image availability) |
| `windows/amd64` | bandwidth, docker (Docker Desktop / WSL2 backend) |

### 2.3 Crate workspace structure

```
daemon/
├── Cargo.toml          [workspace]
├── crates/
│   ├── core/           supervisor process, IPC, state machine
│   ├── transport/      gRPC client + bidirectional streaming
│   ├── routing/        WireGuard tunnel + SOCKS5/HTTP CONNECT relay
│   ├── line/           the line outwards, over which requests reach the programs on a computer (ADR 0015)
│   ├── workload-program/ a customer's own program: the order, and the place that locks it in (ADR 0014)
│   ├── workload-ios/   macOS Tart VM driver (objc2 + Virtualization.framework)
│   ├── anti-abuse/     what a refusal is, for the parts that carry traffic (the check itself: §9.1)
│   ├── scheduler/      cap + calendar + idle-detect logic (combined)
│   ├── ui-bridge/      localhost HTTP server for the management plane to talk to the daemon
│   └── platform-{mac,linux,windows}/ OS-specific bits (idle detection, install location, service registration)
└── installer/          per-platform installer scripts + signing manifests
```

### 2.4 Async runtime: tokio

- Single-threaded scheduler by default (it's a daemon, not a server).
- Switches to multi-threaded only when iOS-build or GPU workload is active.
- All I/O is non-blocking, no thread-per-task overhead.

### 2.5 Inter-process communication

Daemon exposes a localhost-only HTTP+SSE API on `127.0.0.1:7777` (dynamic port if taken). The web management plane (running locally or remote) connects here to:

- Read current state (workload activity, earnings, schedule status).
- Mutate configuration (caps, calendar, opt-ins).
- Stream real-time events (every byte categorised, every container started).

The daemon gets its identity by pairing ([section 11](#11-installation-ux--grandma-proof)): it sends a certificate request for a key of its own together with a single-use token, and keeps the key.

### 2.6 Provider controls

Via the local CLI or simple web UI on `localhost:7777`:

- Enable/disable individual workload types.
- Set bandwidth cap (e.g. max 50 GB/month).
- Set compute caps (max CPU%, max RAM, max GPU memory).
- Block specific destinations (regex), block specific categories.
- Choose payout currency (cash / VPN credits / $GRID / charity).
- View real-time and historical activity.

Daemon establishes a single long-lived gRPC stream to the coordinator. WireGuard tunnel for bandwidth workload is layered on top (no separate connection). Heartbeats every 15 s. Auto-reconnect with exponential backoff.

### 2.7 Workload execution security

| Workload | Isolation primitive |
|----------|---------------------|
| Bandwidth | WireGuard tunnel; daemon never decrypts customer's HTTPS payload |
| Docker | Linux: gVisor or Kata Containers for kernel-level isolation. Windows: Hyper-V isolated containers. Mac: Docker Desktop's lightweight VM |
| GPU | Same as Docker but `--gpus`/MLX scoped; vRAM limited per workload |
| iOS build | Tart-spawned ephemeral macOS VM, hypervisor isolation, destroyed at end of build |

Where a request may go is checked by the coordinator, before a provider gets it ([§9.1](#91-threat-malicious-customer)). The daemon itself lets traffic out to the public internet only: never to the provider's computer, never to the network that it is in (`daemon/crates/routing/src/egress.rs`).

---

## 3. Coordinator (Go microservices)

> Source: previously `docs/TECH.md` §"Coordinator" + `docs/ARCHITECTURE.md` §"Coordinator" (merged here on 2026-05-20).

The control plane. Microservices deployed as separate k8s Deployments on Kubernetes (Phase 0 on the OpenOva mothership; Phase 2 federation possible).

### 3.1 Bounded contexts → microservices

Each microservice is a separate Go module. Communication via gRPC (internal) + NATS JetStream events (cross-context).

| Service | Bounded context | Responsibilities |
|---------|----------------|------------------|
| **identity-svc** | Identity | Google OAuth, magic-link issuance via Stalwart SMTP, identity merging on verified-email match, JWT issuance |
| **providers-svc** | Providers | Registration, capability inventory, scheduling state, opt-ins, transparency dashboard backend, audit log |
| **workloads-svc** | Workloads | Customer workload submission, scheduling, dispatch, retry/failover, result delivery |
| **antiabuse-svc** | Anti-abuse | Says for each request of the proxy, by its destination, whether it may go out: lists of harmful addresses, kinds of websites, ports, rate limits. Abuse reports, customer flagging |
| **billing-svc** | Billing | API keys, metering aggregation, the ledger of prepaid credit with a hold for each build and each phone in the browser ([ADR 0004](./adr/0004-paying-for-builds.md)), the alarms for operators, the record of sessions and builds in $GRID, invoice generation. It keeps what each owner of a Mac has earned and approves his payouts ([ADR 0009](./adr/0009-providers-earn.md)); it holds no key and sends none. The Stripe and MoonPay adapters are switched off: no key is set |
| **telemetry-svc** | Observability | Metric collection, log/trace ingestion, alerting rules |
| **gateway-bff** | Web BFF | Backend-for-Frontend for the management plane: aggregates calls across services, handles real-time SSE/WebSocket streams to web clients |
| **proxy-gateway** | Customer-facing proxy | SOCKS5/HTTP CONNECT entry on `proxy.iogrid.org:443`, TLS termination, dispatches to providers via providers-svc |
| **build-gateway** | Customer-facing iOS-CI | Receives build jobs and their source, reserves their price at `billing-svc` and settles it at the end ([ADR 0004](./adr/0004-paying-for-builds.md)), passes them to Mac providers through workloads-svc, keeps source, results and logs ([ADR 0003](./adr/0003-ios-build-delivery.md)). Owns the links to demos in the browser, their limits and their orders ([ADR 0006](./adr/0006-demo-in-the-browser.md)) |
| **demo-gateway** | The sockets of a demo | Passes the picture of an app from the machine that runs it to a visitor's browser, and his touches back. Lets the two find a direct way to each other (WebRTC), and is the way back when there is none. Keeps nothing ([ADR 0006](./adr/0006-demo-in-the-browser.md)) |
| **program-gateway** | Requests to customers' programs | Holds the line that a computer opens to us and sends the requests of customers down to their programs ([ADR 0014](./adr/0014-programs-on-somebodys-computer.md), [ADR 0015](./adr/0015-the-line.md)). Also the way of an iPhone to the Mac of its own person ([the contract](./contracts/sign-in-help-v1.md)), of which it can read nothing, and to a Mac of somebody else ([the contract](./contracts/sign-in-help-find-v1.md)). It is also the door of the VPN through one's own home ([ADR 0020](./adr/0020-the-vpn-through-ones-own-home.md)). The second program in the image of build-gateway, with a Deployment of its own. Off: no computer runs programs yet |
| **payout-svc** | Paying the owners of Macs | Sends the payouts that `billing-svc` has approved, each one once, in test GRID on Solana's test network. It alone holds the key of the paying wallet, and nobody can call it ([ADR 0009](./adr/0009-providers-earn.md)). Off until an operator switches it on ([RUNBOOKS §10](./RUNBOOKS.md#10-paying-the-owners-of-macs)) |
| **image-roller** | New images | A CronJob: reads which images `main` names and brings them into the cluster, one service after the other; one that does not get ready is taken back. Its service account can change the digest of our own images and nothing else ([how](./operator/image-roller.md)) |
| **vpn-svc** | VPN sessions | Consumer-VPN session bring-up (incl. `POST /v1/vpn/sessions/mobile`), per-session inner-IP allocation, quota/entitlement |
| **vpn-gateway** | Customer-facing VPN | VPN data-plane ingress; consumes from the same opted-in residential provider pool |

### 3.2 Why separate services rather than monolith

- **Independent scaling:** proxy-gateway sustains 10K+ RPS; billing-svc sustains 10/min — different replica counts and resource shapes.
- **Independent deploys:** anti-abuse rule updates roll out without touching billing.
- **Fault isolation:** telemetry-svc outage doesn't kill the proxy data plane.
- **Team scaling:** services can be owned by independent teams as the org grows.

### 3.3 Transport

- **Service-to-service:** Connect-Go inside the cluster, over the connections that the NetworkPolicies open, with a token of the calling service (§5.4).
- **Service-to-daemon:** Connect-Go (gRPC-compatible, HTTP/2 with JSON fallback for easier debugging).
- **Daemon-to-coordinator:** persistent bi-directional gRPC stream over TLS (re-establish on disconnect with exponential backoff, max 60 s).
- **Inter-service async:** NATS JetStream for events. Two are consumed today: usage, by `billing-svc`, and what `proxy-gateway` blocks, by `providers-svc`.
  - *Transactional outbox:* `vpn-svc` and `build-gateway` keep usage in their database, and `proxy-gateway` in Valkey, until NATS has stored it. A payout is a row that `billing-svc` writes and `payout-svc` alone reads, without a broker.
  - *Saga:* `build-gateway` leads the payment of an order: reserve, extend while a phone runs, close at the end. The last step is due in the same transaction as the final status, and is repeated until `billing-svc` has it.
  - *At-least-once delivery, idempotent receiver:* an event may come twice and counts once. Usage has one row for each `workload_id`; a block has a random id that `proxy-gateway` gives it. It is not made from the event, because the provider sees it and is not told the address of the customer.
  - *Dead letter channel:* an event that can never be stored goes to `iogrid.deadletter.<consumer>` with the reason, and only then is it acknowledged. `coordinator/shared/natsconn/consumers.go` has every consumer, how often it tries, and why. Whoever plays one in again stands in `AUDIT` with his reason. An event that is tried again for more than an hour raises an alarm as well. What to do with a letter: [`RUNBOOKS.md` section 9](./RUNBOOKS.md#9-dead-letters).

### 3.4 Database strategy

- **Postgres per service** — logical separation; physically shares the same CNPG cluster in Phase 0/1 (graduates to per-service Postgres clusters in Phase 2). No cross-service joins; cross-service reads via gRPC API. Outbox pattern for transactional event emission.
- **Valkey** (today still one Redis; plain commands only) for hot routing state (active sessions, provider capability snapshots, rate-limit counters), and for the usage of the proxy until NATS has stored it.
- **Object storage** (S3-compatible) for build artefacts, audit log archives, large transient blobs.

### 3.5 Proto management (Buf)

```
proto/
├── buf.yaml
├── buf.gen.yaml
├── iogrid/
│   ├── identity/v1/{identity.proto, auth.proto}
│   ├── providers/v1/{registration.proto, scheduling.proto, dashboard.proto}
│   ├── workloads/v1/{submit.proto, dispatch.proto}
│   ├── antiabuse/v1/filters.proto
│   ├── billing/v1/{subscription.proto, payout.proto}
│   └── common/v1/{types.proto, errors.proto}
```

Buf lints + breaking-change detection runs in CI. Generated Go bindings to `coordinator/internal/pb/`, TypeScript bindings to `web/src/lib/pb/`, Rust bindings to `daemon/crates/transport/src/pb/`.

### 3.6 Federated deployment plan

- **Initial (Phase 0–1):** single coordinator deployment on existing mothership k8s. All microservices in `iogrid` namespace. Cilium ClusterMesh not needed (single region). K8s manifests live in this repo under `infra/k8s/`; they are **not Flux-reconciled yet** (reference Kustomizations suspended), so only images are rolled, by the CronJob [`image-roller`](./operator/image-roller.md), until the manifests are reconciled back to working prod.
- **Mid (Phase 2):** migration to dedicated OpenOva instance (larger Contabo box or AWS/Hetzner cluster), at which point the manifests are wired into Flux GitOps. Zero-downtime migration via dual-coordinator phase (old + new accept traffic, providers reconnect to new, old decommissioned).
- **Long-term (Phase 3):** multi-region coordinator (US-East, EU-West, APAC) for latency. Cilium ClusterMesh across regions. Eventually-consistent provider registry replicated cross-region (CRDT or similar). Customer chooses region for proxy traffic (some workloads — geo-targeting — explicitly route by destination region anyway).

---

## 4. Management plane (Next.js)

> Source: previously `docs/TECH.md` §"Management plane" (merged here on 2026-05-20).

### 4.1 Audience split

The website is a single Next.js app on the **apex `iogrid.org`**. There are no sides and no roles to choose: a person has one home and one balance, whether his Macs earn, his phones run, or both.

| Address | What stands there |
|---------|-------------------|
| `/home` | What comes in, what one has, what goes out |
| `/macs`, `/macs/<id>`, `/macs/reports` | One's Macs, one of them, what they report |
| `/macs/new`, `/macs/new/mac`, `/macs/new/gets`, `/macs/new/small` | Which computer it is, which Mac, and what it would bring, open to everybody |
| `/macs/new/get`, `/mac` | The line or the file that connects the Mac |
| `/phones` | One's phones in the browser |
| `/balance`, `/balance/earned` | The balance with its history, buying and sending; what one's Macs earned, and one's wallet |
| `/show`, `/show/<build>` | Make a link that shows an app to others. Its address stands there once |
| `/builds`, `/builds/addresses` | What the tools of a workspace have ordered, its keys, requests through a home |
| `/you` | How one signs in, where one is signed in |

The numbers on all of them come from one answer, `GET /api/home`, which the website's server puts together from the calls to `gateway-bff` (*a view composed at the edge*). Each part may fail alone: its name is then in `missing`, and no sum is shown. The addresses of before (`/provide/*`, `/provider/*`, `/customer/*`, `/onboard`, `/account/*`) lead there.

iogrid **staff/admin tooling** (abuse review, customer KYC, financial ops) lives in a **separate, independent admin app** served from `admin.iogrid.org` — its own codebase, Deployment, CI, and auth session. The admin app never renders provider/customer surfaces, and the user app never renders admin surfaces; the same human needs two distinct sessions.

Sign-in is email **magic-link** (working), or a six-digit **code by mail** where the platform sends them ([ADR 0010](./adr/0010-invited-only.md#signing-in-with-a-code)), plus **Google** and **Apple** (each button is there while its keys are stored, [`RUNBOOKS.md` §5](./RUNBOOKS.md#sign-in-with-google-and-apple)), plus the installation's own **OpenID Connect issuer** where one is set ([`RUNBOOKS.md` §5](./RUNBOOKS.md#sign-in-at-the-organizations-own-issuer)). While ioGrid is closed only an invited address can sign in, on every way ([ADR 0010](./adr/0010-invited-only.md)). Whoever is signed in lands on `/home`, or on the page that he wanted to see.

> **Note on `app.iogrid.org`:** the `app.` subdomain was **dropped** (EPIC #422). It now 301-redirects to the apex; the product app serves `iogrid.org` directly. Do not treat `app.iogrid.org` as a live surface.

### 4.2 Stack

- **Next.js 15** with App Router, React Server Components by default.
- **TypeScript 5.x** strict mode.
- **shadcn/ui** (Radix primitives + Tailwind utilities), customised to iogrid design tokens.
- **Tailwind 4** with CSS variables for theming.
- **TanStack Query** for client-side data fetching where needed (real-time updates).
- **Zustand** for client state (sparingly).
- **React Hook Form + Zod** for form validation.
- **Server-Sent Events (SSE)** for real-time transparency dashboard updates.
- **WebSocket** for the in-product chat support widget.
- **Playwright** for E2E tests.
- **Vitest** for unit tests.

### 4.3 Data fetching pattern

- **Server Components** for initial page render (SEO + fast first paint).
- **Server Actions** for mutations (no separate API route boilerplate).
- **TanStack Query** only for real-time-updating widgets (transparency feed, earnings counter).
- All data flows through `gateway-bff` — the Next.js app never talks directly to a microservice.

### 4.4 Accessibility

- WCAG 2.2 AA target from day 1 (not bolted on).
- Keyboard-only navigation tested.
- Screen-reader semantics via Radix primitives.
- High-contrast + reduced-motion preference support.
- All forms have explicit labels, error messages tied to fields.

### 4.5 Internationalisation

- Next.js native i18n routing.
- Languages day-1: English, Spanish, Portuguese, German, French, Italian, Turkish.
- Right-to-left support (Arabic, Hebrew) infrastructure even if translations land later.

---

## 5. Authentication & identity model

> Source: previously `docs/TECH.md` §"Authentication & identity model" (merged here on 2026-05-20).

### 5.1 Identity primitives

```
User (canonical, immutable)
  └── Identifier (binding, can have many per user)
       ├── kind: google | magic-link | apple | github | solana_wallet
       ├── verified_email: string (when applicable)
       └── created_at, last_used_at
```

Auth NEVER stores passwords. The web paths:

1. **Magic link** (working today) — user types email; we send a single-use, 10-minute, signed token via Stalwart SMTP. They click → authenticated. Same as Notion, Vercel, Linear. The website and the admin console mail their links themselves and ask identity-svc first (a central rate limiter: identity-svc decides, who sends obeys; without its answer no mail leaves). It counts the mails for an address at each place apart, and for the caller too; over the caller's count only an address with an account still gets one. That is decided after the answer, so that nobody can see who has an account. The admin console mails only to the administrators on its list.
2. **Google OAuth** — standard authorization-code flow. We pull `email`, `email_verified`, `name`, `picture`, `sub`. Additionally, Google's `id_token` may include `hd` (hosted domain — for Google Workspace users) which feeds enterprise routing. **The Google sign-in button is hidden in the UI until a real OAuth client is configured** — magic-link is the live path until then.
3. **Sign in with Apple** — the same flow, but Apple answers with a form on its own page (`response_mode=form_post`), and our password there is a JWT that `web` signs for each call with the key from a mounted file. We keep `sub` and the address, which may be a relay address that Apple made up; the name comes once.

At Google and Apple the `sub` is the person. An address joins a new `sub` to a user who has proven the same address, only when the provider calls it verified and, at Google, runs the mailbox ([ADR 0010](./adr/0010-invited-only.md#whose-address-it-is-at-google-and-apple)); a second account of the same provider with that address is refused, and so is one that the user has removed.

On **mobile (iOS)**, the path is **Sign in with Apple** (native ASAuthorization), which mints/links a `kind=apple` identifier through the same identity-svc. Apple gives one person the same `sub` in the app and on the website when the Services ID of the website is grouped with the App ID, so both are one user.

### 5.2 Account merging — auto when safe

When a user authenticates via path B (e.g. magic-link to `john@company.com`), identity-svc checks:

```
on authenticated event:
  found_identifier = look up by current identity (e.g., google:sub-12345)
  if found_identifier:
    proceed as existing user
  else:
    check_for_merge_candidate:
      for each existing user:
        if user has identifier of kind=google AND that Google account
           lists current_email as a VERIFIED email in its verified_emails list:
          AUTO-MERGE — add the new identifier to existing user, no prompt
        if user has identifier of kind=magic-link with email = current_email:
          require explicit confirmation via second magic-link to other email
    if no merge:
      create new user
```

The Google verified-emails trick: Google APIs expose all emails verified on a Google account (primary + secondary). If `john@gmail.com` (Google) has `john@company.com` as a verified secondary, a magic-link from `john@company.com` auto-merges into the Google account. **Same human, no friction.**

### 5.3 JWT issuance

- Short-lived access token: 15 minutes, signed (EdDSA or RS256), includes user ID + active roles.
- Refresh token: 30 days, opaque, stored server-side (rotation on use).
- Session revocation: users can revoke any session from `/you#sessions`.

### 5.4 Which service calls

One NetworkPolicy per workload opens the connections of `infra/k8s/connections.yaml` and no others; CI holds the policies against that table. A service that calls another sends the shared secret `IOGRID_SERVICE_TOKEN`, and the called one compares it ([`coordinator/shared/svcauth`](../coordinator/shared/svcauth/svcauth.go)).

Beside it a caller shows which service it is, with a token that Kubernetes projects into its pod for one receiver and ten minutes (header `X-Iogrid-Workload`; [`coordinator/shared/workload`](../coordinator/shared/workload/workload.go), for the websites `src/lib/workload.ts`). The receiver checks signature, issuer, audience, time and service account against the keys that the API server of its own cluster publishes. It asks nobody else, also where the issuer is an outside address, and needs no right for it. A list of keys counts for ten minutes, and while the API server does not answer for an hour (`stale`). The edge takes the header out of what comes from outside. Today the receivers only **count** what they find, and only for the calls in the table of [ADR 0004, section 8](./adr/0004-paying-for-builds.md#8-who-may-call-what-people-see-restore); a later step refuses the others. Who shows it to whom is in `infra/k8s/connections.yaml` (`token: shown`), how to read the count in [RUNBOOKS §6.1](./RUNBOOKS.md#61-which-service-calls).

### 5.5 Privileged operations require step-up auth

Payout changes, identity merging, account deletion → require fresh auth within last 5 minutes. Initiates an additional magic-link or OAuth re-auth.

### 5.6 B2B customer authentication

Same identity primitives. Workspace concept layered on top:

```
User ← member-of → Workspace ← owns → APIKey, ResourceSpend, Settings
```

A workspace can have multiple users with role-based permissions (owner / admin / billing-only / read-only).

---

## 6. Workload deep-dives

> Source: previously `docs/ARCHITECTURE.md` §"Workload deep-dives" (rebased here).

### 6.1 Bandwidth proxy

- Coordinator accepts customer HTTP CONNECT or SOCKS5 from `proxy.iogrid.org:443` (TLS-encapsulated).
- Customer specifies geo (country) and session ID.
- Scheduler picks an eligible provider matching geo + opt-in + load.
- Coordinator establishes a 3-hop route: customer → coordinator → WireGuard tunnel → provider → destination.
- Before anything is sent: `proxy-gateway` asks `antiabuse-svc` about the destination (§9.1). Nobody looks into the content.
- Bandwidth metered at coordinator (out + in), attributed to customer (for billing) and provider (for payout).
- Session sticky to same provider for up to 30 minutes (configurable).

### 6.2 Docker compute

- Customer submits container image reference (must come from approved registry: ghcr.io, docker.io official-images, custom registry with provider-pre-pull).
- Container spec includes resource caps (CPU, RAM, time limit) and category tag (ML-inference, batch, build, etc.).
- Scheduler picks provider with capacity + opt-in for category.
- Coordinator pushes container ref + run spec to provider daemon.
- Provider's local Docker runs the container with cgroup limits + read-only filesystem + no host network access (only via routed iogrid tunnel).
- Logs streamed back to coordinator, then to customer via signed URL.
- Resource usage metered, billed CPU-hour and RAM-hour.

### 6.3 GPU / AI inference

- Same as Docker compute but coordinator schedules to provider with available GPU.
- NVIDIA (Linux): `--gpus all` + NVIDIA Container Toolkit.
- Apple Silicon (Mac): MLX-based runtime, custom GPU-shaped container (Apple's Virtualization framework + MLX bindings).
- Customer specifies VRAM requirement; scheduler matches to providers with that much GPU memory.

### 6.4 iOS builds (Mac providers only)

- A customer sends a build: a public repository or an uploaded archive, a version of Xcode and a command. How it gets to a
  Mac and how the results come back: [ADR 0003](adr/0003-ios-build-delivery.md).
- Macs ask for builds. One gets only builds whose version of Xcode it has an image for, or can still get one for.
- Each build runs in a fresh macOS VM (Tart, on Apple Silicon) that reaches the internet, but neither the Mac nor the home
  network, and is deleted afterwards. The image is made on the Mac from a small base and the Mac's own Xcode:
  [ADR 0001](adr/0001-ios-build-isolation.md), addenda 12 to 15.
- The customer pays for the time from the start of the command, per minute.

---

## 7. Scheduling — combined cap + calendar + idle

> Source: previously `docs/TECH.md` §"Scheduling state machine" + §"Scheduling — combined cap + calendar + idle" (merged here on 2026-05-20).

### 7.1 Scheduling state machine

Three independent signals combine via AND logic:

```rust
pub enum SchedulerState {
    Active,        // workload requests are accepted
    Paused(reason),
}

fn current_state(cfg: &Config, now: DateTime, idle_secs: u64) -> SchedulerState {
    // Caps check
    if cfg.bandwidth_used_gb > cfg.bandwidth_cap_gb {
        return Paused(BandwidthCapReached);
    }
    if current_cpu_pct() > cfg.cpu_cap_pct {
        return Paused(CpuCapReached);
    }
    // Calendar window check
    if !cfg.calendar.is_active_at(now) {
        return Paused(OutsideCalendarWindow);
    }
    // Idle detection check
    if cfg.idle_only && idle_secs < cfg.idle_threshold_secs {
        return Paused(UserActive);
    }
    Active
}
```

### 7.2 Defaults out-of-the-box (first install)

| Setting | Default | Why |
|---------|---------|-----|
| Bandwidth cap | 50 GB/month | Conservative for non-power-user; ~80% of US home plans have >1 TB total bandwidth, this uses 5% |
| CPU cap | 30% | Allows user's other apps to feel responsive even under load |
| Memory cap | 25% of system RAM | Same logic |
| GPU cap | 100% (when system idle) / 0% (when user active) | GPU workloads benefit most from full power |
| Calendar | Always-on (no restriction) | Sensible default; users with thermal concerns can restrict to nights |
| Idle-only mode | ON, 5-minute threshold | Activates only when user is away. Zero perceived performance impact. |
| Categories allowed | E-commerce, SEO, Ad-verification, AI-training-data, iogrid-internal | Excludes lead-gen scraping (LinkedIn-ish), social-media intelligence — provider can opt in if they want |
| Destination blocklist | (Empty by default) | Provider can add their employer's domain, banking domains, etc. |

This default makes grandma's PC contribute only when she's not using it.

### 7.3 Power-user customisation

**Not built.** A page with these limits existed until December 2026; what was saved there reached no machine. The plan:

```
┌─────────────────────────────────────────────────────────────┐
│ Resource caps                                               │
│   Bandwidth:   [50] GB/month   [████████░░░░] 32/50 used    │
│   CPU:         [30] % cap       Currently using: 8%         │
│   Memory:      [25] % cap                                   │
│   GPU:         [100] % when idle                            │
│                                                             │
│ Active hours                                                │
│   ◉ Always active (with caps above)                         │
│   ○ Only during these windows:                              │
│       [+ Add window]                                        │
│                                                             │
│ Idle detection                                              │
│   ✓ Only activate when I'm away from my computer            │
│     [5] minutes of inactivity                               │
│                                                             │
│ Categories I allow                                          │
│   ✓ E-commerce price monitoring     [view 247 customers]    │
│   ✓ SEO rank tracking                [view 89 customers]    │
│   ✓ Ad verification                  [view 41 customers]    │
│   ✓ AI training data collection      [view 12 customers]    │
│   ○ Lead generation                  [LinkedIn, Indeed, ...] │
│   ○ Social media intelligence        [Twitter, IG, TikTok]  │
│   ○ Adult content scraping           [requires confirm]     │
│                                                             │
│ Destination blocklist                                       │
│   [+ Add domain pattern]                                    │
│                                                             │
│ Per-destination rate limit                                  │
│   No single customer uses my IP for more than               │
│   [10] minutes consecutively (auto-rotate after)            │
└─────────────────────────────────────────────────────────────┘
```

---

## 8. Transparency layer

> Source: previously `docs/TECH.md` §"Real-time transparency feed" (merged here on 2026-05-20).

The killer differentiator: providers see what's happening through their IP in real-time.

```
[ Right now ]                                              Updated 0.3s ago
┌──────────────────────────────────────────────────────────────┐
│ 📊 e-commerce price monitoring  →  amazon.com               │
│ ⏱ 12s ago · 4.2 MB · MyShopMonitor (customer)               │
│                                                              │
│ 🔍 SEO rank check  →  google.com                            │
│ ⏱ 23s ago · 0.8 MB · SerpTracker (customer)                 │
│                                                              │
│ 🛡 ad verification  →  facebook.com                         │
│ ⏱ 47s ago · 1.1 MB · AdAuditPro (customer)                  │
└──────────────────────────────────────────────────────────────┘
[ Block this category ]  [ Block this customer ]  [ Block this destination ]
```

Backed by `providers-svc.AuditStream` gRPC → NATS JetStream consumer → SSE to browser.

---

## 9. Security model

> Source: previously `docs/ARCHITECTURE.md` §"Security model" + §"Failure modes" (rebased here).

### 9.1 Threat: malicious customer

A customer submits malicious code to be executed (Docker workload) or pushes traffic to harmful destinations (bandwidth).

**Mitigations:**

- The destination of every bandwidth request is checked before it goes to a provider, by its address and not by its content.
- Container submission requires approved image source OR sandboxed signed-by-iogrid container builder.
- Outbound port restrictions: no SMTP (25; for the proxy also 465 and 587), no IRC (6667), no ports of protocols that home routers take part in, such as FTP and SIP (`RefusedPorts` in `coordinator/shared/publicnet`), no SSH brute-force patterns.
- Per-customer rate limits, abuse-flag escalation.
- Provider isolation: containers run in user-namespaced cgroups, no host filesystem access, no host network namespace.
- iOS builds run in Tart VMs (Apple's Virtualization framework, hypervisor isolation).
- Customer KYC for high-volume accounts (>$500/month).

### 9.2 Threat: malicious provider

A provider intercepts customer traffic, alters responses, or attempts to inject malicious content.

**Mitigations:**

- All customer-to-coordinator traffic is TLS (customer terminates at coordinator).
- Bandwidth workload: coordinator does not decrypt customer's HTTPS; provider only sees encrypted bytes. Customer's certificate validation happens client-side.
- Docker workload: customer specifies container image hash, daemon verifies before run; outputs uploaded to coordinator's S3 with checksum verification by customer.
- iOS builds: artefact integrity verified by customer post-upload (hash + signed build manifest).
- Provider reputation scoring: customers can report failed/altered jobs; bad providers downweighted then ejected.

### 9.3 Threat: provider IP gets blamed for bad traffic

This is the biggest legal risk. Anti-abuse must be aggressive enough that the case for the provider being a passive intermediary is defensible.

**Mitigations:**

- Aggressive pre-flight filtering (above).
- Per-provider audit log retained 90 days, identifying the specific customer behind every request through their IP.
- Provider notification on every law-enforcement contact (we cover legal fees from defence fund — see [`BUSINESS-STRATEGY.md`](./BUSINESS-STRATEGY.md) §6.5).
- Provider ToS includes consent language matching common-carrier doctrine.
- Customer ToS makes them liable for their requests with explicit indemnity clause.

### 9.4 Threat: provider's LinkedIn / banking gets flagged

If a customer scrapes LinkedIn through a provider's IP, LinkedIn might temporarily flag that IP (including the provider's own normal LinkedIn session).

**Mitigations:**

- Per-provider per-destination rate limits (no single provider IP serves more than N requests/hour to LinkedIn or other top targets).
- Provider can blocklist specific destinations they care about (e.g. banking domains).
- IP rotation: provider serves a destination for at most 10 minutes before being swapped to a different provider for that customer session.
- Real-time alerts to provider: "your IP just served linkedin.com for 8 minutes" with one-click categorical blocklist.

### 9.5 Failure modes

#### Provider goes offline mid-workload

- Bandwidth: scheduler re-routes to another provider, customer experiences brief reset (~1s).
- Docker: scheduler retries on another provider, job restarts (idempotency is the customer's responsibility).
- GPU: same as Docker.
- iOS build: retried on another Mac provider, partial work lost (build is restarted from clean VM).

#### Coordinator goes offline

- Phase 0/1: single coordinator, downtime is an outage. Acceptable for closed beta.
- Phase 2+: regional coordinator failover, eventually-consistent provider registry. Customer connections retry to backup coordinator.

#### Network partition between customer and coordinator

- Customer SDK retries with exponential backoff up to 60 s.
- Beyond that, customer's job fails-fast and returns error.

#### Customer overruns rate limit

- Coordinator returns 429 with `Retry-After` header.
- Persistent overrun → account flagged for KYC verification + throttle.

---

## 10. DNS + TLS architecture

> Source: previously `docs/DNS_TLS.md` (merged here on 2026-05-20).

End-state decisions are locked. This section explains *why* each piece is the way it is and how to operate it day-to-day.

### 10.1 TL;DR

| Concern               | Choice                                               | Why                                                                                 |
|-----------------------|------------------------------------------------------|-------------------------------------------------------------------------------------|
| Registrar             | Dynadot                                              | Founder's account; same account as `openova.io` and `dynolabs.io`                  |
| Authoritative DNS     | **Dynadot Hosted DNS** (`ns1.dyna-ns.net`, `ns2.dyna-ns.net`) | Keeps iogrid independent from OpenOva's PowerDNS stack — see §10.3 below |
| Record mutation       | Dynadot API `set_dns2` from a kubectl-execed pod on the OpenOva mothership | Mothership public IP is allowlisted by Dynadot; bastion is not                    |
| Source of truth       | `infra/dynadot/iogrid-org-records.json` in this repo | Code-reviewed, branch-protected, auditable                                          |
| TLS certificates      | Let's Encrypt via cert-manager, HTTP-01 over Cilium Gateway API | Re-uses the existing cluster-wide `letsencrypt-prod` ClusterIssuer                  |
| Ingress / L7 routing  | Gateway API (Cilium gateway class), TLSRoute + HTTPRoute | Matches end-state architecture (commit `f49fe50`)                                  |
| Public ingress IP     | `45.151.123.50` (OpenOva mothership Hetzner LB)       | Single-VM today, will move to a dedicated iogrid LB before public launch           |

### 10.2 DNS record set

All records point at the mothership LB IP `45.151.123.50`. TTL 300 s so we can flip to a dedicated LB IP without operational pain. The exact record set is whatever `infra/dynadot/iogrid-org-records.json` declares (the source of truth) — the table below is illustrative.

| Hostname               | Type | Value           | Backend                                          |
|------------------------|------|-----------------|--------------------------------------------------|
| `iogrid.org`           | A    | 45.151.123.50   | web (Next.js) :3000 — the apex serves the app    |
| `www.iogrid.org`       | A    | 45.151.123.50   | **301 → apex**: the website has one address        |
| `api.iogrid.org`       | A    | 45.151.123.50   | gateway-bff :8080                                |
| `admin.iogrid.org`     | A    | 45.151.123.50   | admin app (separate Next.js Deployment) :3000    |
| `app.iogrid.org`       | A    | 45.151.123.50   | **301 → apex** (subdomain dropped, EPIC #422; kept during the cert grace window) |
| `proxy.iogrid.org`     | A    | 45.151.123.50   | proxy-gateway :443 (TLS passthrough)             |
| `build.iogrid.org`     | A    | 45.151.123.50   | build-gateway :8080; the sockets of demos: demo-gateway :8080; requests to programs and AI: program-gateway :8080 |
| `releases.iogrid.org`  | A    | 45.151.123.50   | redirects to the provider's GitHub releases      |
| `status.iogrid.org`    | A    | 45.151.123.50   | gateway-bff :8080 (URLRewrite to `/status`)      |

Source of truth: [`infra/dynadot/iogrid-org-records.json`](../infra/dynadot/iogrid-org-records.json).

#### Why no wildcard

A wildcard `*.iogrid.org A 45.151.123.50` would cover any new subdomain automatically, but:

1. Wildcards encourage uncontrolled subdomain sprawl ("just spin up `experimental.iogrid.org`") which makes security-scope arguments harder.
2. The matching wildcard TLS cert needs DNS-01 ACME, which couples cert renewal to a Dynadot API key with write access. HTTP-01 over a discrete subdomain list keeps the renewal path read-only on DNS.
3. The subdomain set is small and well-defined — explicit > implicit.

If a new subdomain is needed, edit `infra/dynadot/iogrid-org-records.json` + the certificate SAN list + add an HTTPRoute, one PR.

### 10.3 Independence from OpenOva DNS

OpenOva runs a central PowerDNS for its own domains. We deliberately do NOT use it for iogrid:

- Per the end-state lock (commit `f49fe50` in this repo), iogrid is an independent brand. Its DNS resolution path must not transit OpenOva control.
- Outages on the OpenOva PowerDNS pods should not blacken iogrid.
- iogrid will eventually move to its own k8s cluster + LB; collapsing the move is easier when DNS is already first-party.

The price we pay: every iogrid DNS change is a Dynadot API call rather than a `kubectl apply -f zone.yaml`. We mitigate via the script in `scripts/dynadot-apply.sh` which makes the change auditable and gated by code review.

### 10.4 Operational procedure — adding/changing a record

1. Edit `infra/dynadot/iogrid-org-records.json`.
2. Run `./scripts/dynadot-apply.sh` (dry-run; prints the URL it *would* call).
3. Open a PR.
4. After merge, on the bastion: `./scripts/dynadot-apply.sh --apply`. Requires kubectl access to the OpenOva mothership cluster (mothership IP is Dynadot-allowlisted; bastion is not, so the script kubectl-execs a one-shot Alpine pod on the mothership).
5. `./scripts/dynadot-apply.sh --verify` polls public resolvers; expect convergence within 5 minutes.

**WARNING:** Dynadot `set_dns2` is a *replace-whole-zone* call. Records not in the JSON file are deleted on apply. Always merge from JSON, never hand-edit via the Dynadot web UI.

### 10.5 TLS certificate lifecycle

#### Issuer

The ClusterIssuer `letsencrypt-prod` is shared with the OpenOva tenant on the mothership. Manifest: [`infra/k8s/cert-manager/cluster-issuer-letsencrypt.yaml`](../infra/k8s/cert-manager/cluster-issuer-letsencrypt.yaml). It carries two HTTP-01 solvers:

- Primary: `gatewayHTTPRoute` targeting the iogrid Gateway. cert-manager auto-creates a transient HTTPRoute on port 80 hitting `/.well-known/acme-challenge` during validation.
- Fallback: `ingress.ingressClassName=traefik`. Used while the mothership is still on Traefik (transitional). Safe to delete once Cilium Gateway is the only ingress.

#### Certificate CRs

[`infra/k8s/certificates/iogrid-org-cert.yaml`](../infra/k8s/certificates/iogrid-org-cert.yaml) declares two `Certificate` objects:

- `iogrid-org-tls` — SAN list of all TLS-terminated hostnames (apex + www + the api/admin/build/status subdomains, plus app during its redirect grace window), ECDSA P-256, 90 d duration, 30 d renewBefore. Stored as `Secret/iogrid-org-tls` in the `iogrid` namespace.
- `iogrid-proxy-tls` — separate single-SAN cert for `proxy.iogrid.org`. Even though that listener does TLS passthrough, we still hold a public cert so the Gateway can do hostname-based SNI routing and so future direct-terminate experiments are one annotation flip away.

#### Renewal

cert-manager auto-renews 30 days before expiry. The renewal HTTPRoute is short-lived (typically < 60 s) and does not interfere with normal traffic — Gateway API listeners on port 80 accept the challenge alongside the http→https redirect routes.

#### Troubleshooting

```bash
# Status of all certs
kubectl -n iogrid get cert,certificaterequest,order,challenge

# Verbose on a failing cert
kubectl -n iogrid describe cert iogrid-org-tls
kubectl -n iogrid describe challenge | tail -50

# cert-manager controller logs
kubectl -n cert-manager logs -l app.kubernetes.io/name=cert-manager --tail=200 | grep -i iogrid
```

Common failures:

- **Pending challenge, `propagation check failed`:** the temporary HTTPRoute hasn't been routed by Cilium yet. Check `kubectl -n iogrid get httproute,gateway` and look for `Programmed=True`.
- **Rate-limit error:** LE allows 50 certs per registered domain per week. If you blew the budget by re-creating, switch the issuer to `letsencrypt-staging` to develop, then flip back.
- **DNS NXDOMAIN at the challenge step:** a record didn't propagate yet. `dig +short <host> A @1.1.1.1`. Wait 5 min after a `dynadot-apply.sh --apply`.

### 10.6 Gateway API routing

[`infra/k8s/gateways/gateway.yaml`](../infra/k8s/gateways/gateway.yaml) declares one Gateway (`iogrid-gateway`) with HTTP listeners on port 80 (ACME + http→https redirect), per-hostname HTTPS listeners on port 443 presenting the matching cert from `iogrid-org-tls`, and one TLS-Passthrough listener for `proxy.iogrid.org`.

Each HTTPRoute targets a listener via `parentRefs[].sectionName`:

| Route file                        | Backend service        | Notes                                          |
|-----------------------------------|------------------------|------------------------------------------------|
| `httproute-apex-www.yaml`         | web :3000              | Apex `iogrid.org` + www serve the Next.js app  |
| `httproute-app.yaml`              | (redirect)             | `app.iogrid.org` → 301 apex (subdomain dropped)|
| `httproute-api.yaml`              | gateway-bff :8080      | REST + gRPC-web BFF                             |
| `httproute-build.yaml`            | build-gateway :8080, demo-gateway :8080, program-gateway :8080 | iOS-build orchestrator; the WebSockets of demos; requests to programs and AI |
| `httproute-status.yaml`           | gateway-bff :8080      | URLRewrite to /status                          |
| `tlsroute-proxy.yaml`             | proxy-gateway :443     | TLS passthrough                                |

`admin.iogrid.org` routes to the independent admin Deployment via its own HTTPRoute.

#### Transitional Traefik bridge

The mothership currently runs Traefik (the OpenOva ingress controller) bound to `45.151.123.50:80/443`. Cilium Gateway is not yet the default IngressController on this cluster. Until it is, the iogrid `Gateway` object is the canonical routing intent — Flux on the iogrid-ops repo materialises it; a separate PR adds a Traefik IngressRoute shim derived from the same JSON record source.

When the mothership migrates to Cilium Gateway (or iogrid moves to its own LB), the Gateway object becomes the live router with zero rewrites.

### 10.7 Provisioning order on a fresh cluster

```bash
# 1. Apply infra/k8s in order (cert-manager assumed already running)
kubectl apply -f infra/k8s/namespaces/iogrid.yaml
kubectl apply -f infra/k8s/cert-manager/cluster-issuer-letsencrypt.yaml
kubectl apply -f infra/k8s/gateways/gateway.yaml
kubectl apply -f infra/k8s/gateways/      # HTTPRoutes + TLSRoute
kubectl apply -f infra/k8s/certificates/  # triggers cert-manager order

# 2. DNS (must come AFTER LB IP allocated; cert solving needs DNS to resolve to the LB)
./scripts/dynadot-apply.sh --apply

# 3. Wait for certs
kubectl -n iogrid wait --for=condition=Ready cert/iogrid-org-tls --timeout=10m
kubectl -n iogrid wait --for=condition=Ready cert/iogrid-proxy-tls --timeout=10m

# 4. Sanity
curl -sI https://iogrid.org/ | head -5
curl -s -o /dev/null -w '%{http_code}\n' https://api.iogrid.org/healthz   # 200; HEAD is a 405 there
```

### 10.8 What is intentionally NOT here

- **DNSSEC:** not enabled today. Dynadot supports it; we add it once the registrar→authoritative key-handover is automated. Tracked as a follow-up.
- **CAA records:** not yet set. Add `iogrid.org CAA 0 issue "letsencrypt.org"` once cert issuance is steady-state to prevent rogue CA misissuance.
- **HSTS preload:** cert pinning is enabled per host via the future Cilium L7 policy. HSTS headers are set by the web app, not at the Gateway.
- **Per-region anycast:** single-region today (Hetzner Nuremberg via Contabo VPS). Multi-region rolls in once the second mothership exists.

---

## 11. Installation UX — grandma-proof

> Source: previously `docs/TECH.md` §"Installation UX" (merged here on 2026-05-20).

### 11.1 Add a machine

There are two ways, and one token. On a Mac without the Terminal: the owner opens the package, and at its end his browser
opens `/connect`. There he presses Connect, and the browser brings the token to the program on `127.0.0.1:7777`
([ADR 0011](adr/0011-a-mac-joins-without-the-terminal.md)). From step 3 on both are the same.

With a command: a signed-in person opens `https://iogrid.org/macs/new/get`, and the page shows one command with a pairing token
in it:

```bash
# macOS
curl -fsSL https://iogrid.org/install/mac | IOGRID_PAIR_CODE=<token> sh
# Linux
curl -fsSL https://iogrid.org/install/linux | IOGRID_PAIR_CODE=<token> sh
```

```powershell
# Windows
$env:IOGRID_PAIR_CODE='<token>'; iwr -useb https://iogrid.org/install/win | iex
```

1. The website asks gateway-bff (`POST /api/v1/provide/pairing-tokens`), which asks providers-svc
   (`IssuePairingToken`) for a token bound to the signed-in user. It works for one machine; the command must be started within 30 minutes, ten per
   user and hour. The database holds only its SHA-256 hash.
2. The installer downloads the program, verifies it, asks the server whether the token is good, and starts the
   service. On a Mac that service belongs to the system and has an account of its own, `_iogrid`. When the program
   runs, `iogridd pair` uses the token. The token is on no command line. On a Mac whose
   owner says yes to iOS builds (to the question of the installer, or with `IOGRID_IOS_RUNNER=tart`) it first gets
   Tart and Softnet from the releases of their maker, checks them and puts them into a folder of root. Softnet gets the
   rights to keep builds away from the home network
   ([ADR 0001](adr/0001-ios-build-isolation.md), addenda 12 and 14).
3. `iogridd pair` creates a key on the machine and redeems the token at `POST /api/v1/providers/pair` with a
   certificate request for that key. The key never leaves the machine. It identifies the machine: the same key
   again is the same machine. With another key it is the same one if the mark of its hardware says so, see below;
   else it is another machine, also with the same host name (it is then called
   "name (2)"). A machine that was suspended or deactivated is refused. The pairing can be repeated: the same token
   with the same key gives the same machine, also after the 30 minutes, so a lost answer leaves no second one.
   A machine that is in another account is refused (409) unless its owner says `IOGRID_CHANGE_ACCOUNT=1`.
4. In the same transaction providers-svc notes on the token which machine used it. The page asks for that every 5
   seconds (`GET /api/v1/provide/pairing-tokens/{id}`) and shows the machine as soon as it reports in after the
   pairing. The id is the hash of the token; it pairs nothing.

**One computer stands once on its owner's page.** Whoever takes the program off and puts it on again has a new key. So the
program sends a mark with the token, `computer_mark`: an HMAC-SHA256 over a word of ours with the number that the
system has (`daemon/crates/transport/src/same_computer.rs`). A virtual machine and a container send none, and neither does
a computer without such a number.

- providers-svc compares it only among the machines of the token's owner, and stores a hash of the mark together with the
  owner's id. The same computer at two owners has two values there, and no query looks across owners.
- The same mark with a new key takes the old entry over: its id, so its history and what it has earned, its name, the
  settings of the owner and his pause. A removed one comes back. **A copy of a disk has the same mark**, so this happens
  only where nothing speaks against it: the owner has exactly one entry with this mark, also among the removed ones; it
  has the name that the computer says; it was silent for 90 seconds, longer than a program that has lost us waits; and
  nobody has said or shown that there are two.
- In every other case it is a new entry, and once the old one is silent for five minutes the owner is asked: "Is this the
  same computer?" The same question comes for an old entry without a mark that has the same name. His yes removes the old
  one, which keeps its earnings, and the new one goes on with its name if both have the same, and with his pause. His no
  holds for ever: the
  entries with this mark are never put together without him again. Nothing happens by the name alone.
- **A computer that an administrator has stopped stays stopped.** `held_computers` goes by the key, so the new key gets the
  hold of an entry of the same owner with the same mark, also where it is a new entry, and at his yes. The word that lets
  it go on is for the keys from before too. Without a mark, and at another owner, a new key is a computer that nobody knows.
- **A computer with a limit keeps it** (`only_kinds`) in the same cases, also when the code of the new pairing has none: the
  two are put together, so it can only become narrower. A key that the entry had once brings the limit along at any owner.
- A pause that was made at the computer itself is a word of the program: the computer rests until the new one speaks, and
  that one knows of the pause if its folder was kept.
- When the old key speaks again more than two minutes after a takeover, there are two computers. The owner reads that on
  his page for a day, and what to do: set the second one up with a new command. From then on he is asked each time.
- **The old key ends** for each new call at once in providers-svc, and in the other services when the new program has
  spoken there, at the latest after the 60 seconds for which they keep a key. An open stream (traffic, line, VPN) asks once
  a minute whether its key still counts, past that memory, and ends. What the old program could do is not given to the new
  one: that one has only what it has said itself.
- Not taken over is what belonged to the program that was there: the mark for private builds, and every yes that was given
  at the computer. ioGrid has to look at the Mac again, and the yes names what was looked at (`looked_at`), so that it never
  falls on another program. What it had to do ends with its next poll (`set_up_at` in the answer of `build-trust`).
- **What was done before stays as good as it was.** `build-trust` also says in which times the machine was trusted
  (`trusted_before`): links to apps that were built and finished in one of them go on, and new ones can be made. And it says
  until when what it earned was in order (`earned_until`): billing-svc pays that out as before. A no of ioGrid, and a stop,
  end both.

The mark stands in no log, on no page and in no answer. A server from before it refuses a field that it does not know, and
does not use the token; the program then asks once more without the mark.

### 11.2 Update a machine

The same command without the token. On a machine with an identity it updates the program and restarts the service; the
identity and the settings stay. On any other machine it installs nothing and says where to get the command.

### 11.3 Packages

`https://releases.iogrid.org/latest/` serves `.msi`, `.deb` and `.rpm`. They are not signed, so Windows warns about its
package, and they do not pair the machine. The `.pkg` for a Mac, one for both processors, is published only with Apple's
signature. At its end the owner's browser opens `/connect`, and there he connects the Mac
([ADR 0011](adr/0011-a-mac-joins-without-the-terminal.md)). `IOGRID_MAC_DOWNLOAD_URL` of `web` offers it; empty, no page does.
`IOGRID_MAC_VPN_DOWNLOAD_URL` does the same on `/vpn` for the small package with the VPN alone, and
`IOGRID_WINDOWS_VPN_DOWNLOAD_URL` for the one for Windows. `IOGRID_LINUX_VPN_HAS_SIGN` says that the one for Linux has the
panel and the sign beside the clock.
`IOGRID_ANDROID_VPN_DOWNLOAD_URL` offers the Android app without a store. That app finds its newer versions itself: it reads
`iogrid-vpn-android.json` there once a day, loads `iogrid-vpn.apk` and offers it only when it is signed by who signed the app, or
by the key that this one has named as the next. A tag `android-v*` signs and publishes it
([mobile/android/RELEASE.md](../mobile/android/RELEASE.md)).

For Docker and Podman the same address serves `iogrid-container-amd64.tar.gz` and `-arm64`: an image around the program of the
release, for the shared internet alone ([ADR 0034](adr/0034-iogrid-as-a-container.md)). `IOGRID_CONTAINER_FOLDER_URL` of `web`
offers it on `/install`; empty, no page does. `iogrid-vpn-container-amd64.tar.gz` and `-arm64` have the VPN alone, for other containers
that use its network ([ADR 0037](adr/0037-the-vpn-as-a-container.md)); `IOGRID_VPN_CONTAINER_FOLDER_URL` offers it on `/vpn`.

The VPN alone on a Mac fetches its next version itself from 0.1.24 on (ADR 0035). `IOGRID_MAC_VPN_UPDATES_ITSELF` lets `/vpn` say so.

### 11.4 Settings of a machine

Apart from the builds and phones that its owner allows (`ios_runner`, `android_builds`), the connection of a machine
carries nobody's traffic unless he switches that on, and that is not open yet: from version 0.1.7 of the program on,
which asks its owner to update once on "Your machines". The setting is `share_connection` in
`config.toml`, for proxy and VPN alike, and a missing line means no. Only `iogridd configure --share-connection yes` on
the machine itself switches it on; `no` counts at once. While it is off, the daemon

- refuses each flow of a customer before it looks a name up (`target_blocked:not_shared`), and each packet of the VPN,
- opens no VPN exit, and does not offer `BANDWIDTH` to the scheduler,
- ends what was open when it went off (`not_shared`).

The limits in `config.toml` (idle time, GB per month, processor, memory) do not apply to customers' traffic yet. What
`providers-svc` stores as a schedule is not fetched by the daemons yet, and no page asks for it.

**What the internet connection of a machine counts as** is measured by `providers-svc`. A machine that says so of itself
is not believed.

| `uplink` | Words | Measured by |
|---|---|---|
| `kind` | `home`, `datacenter`, `unknown` | The network of the address that the machine calls us from. Its number (ASN) comes from "IP to ASN Lite" of [db-ip.com](https://db-ip.com) (CC BY 4.0, no account), which a pod fetches when it starts, as it does for the countries. What the network is for stands in `providers-svc/internal/network`: a list made out of [ipverse/as-metadata](https://github.com/ipverse/as-metadata) (CC0-1.0) and our few corrections. `go run gen.go` there makes it anew |
| `address` | `fixed`, `changing`, `unknown` | The addresses that the machine had in the last 31 days, which are kept for reports of misuse. Another one in that time: `changing`. The same one for 14 days: `fixed`. Of an IPv6 address the network of the home counts |

It is in the answer with the key of a machine, so the other services know it after a minute, and in the list of the
owner's machines. `vpn-svc` keeps it with each computer that carries the VPN: the public list of places counts by it, and a
session that asks for one kind gets that kind or nobody. The address we see is the one of the machine's calls to us: that
customers' traffic leaves by another one is not noticed.

### 11.5 What gets installed where

| Component | Mac | Linux | Windows |
|-----------|-----|-------|---------|
| Program | `/usr/local/iogrid/iogridd` | `/usr/local/bin/iogridd` | `C:\Program Files\iogrid\iogridd.exe` |
| Service | LaunchDaemons `org.iogrid.daemon` and `org.iogrid.vm-host` in `/Library/LaunchDaemons`, account `_iogrid`; `org.iogrid.tools` and `org.iogrid.update`, root, only while they get the tools or a new version | systemd user unit `~/.config/systemd/user/iogridd.service`; a VPN exit: system unit `iogridd.service`, account `iogrid`; on Alpine always the second, as `/etc/init.d/iogridd` | Windows service `iogridd`, account LocalService |
| Identity and settings | `/private/var/iogrid`, only for that account | `~/.iogrid`; a VPN exit: `/var/lib/iogrid` | `%ProgramData%\iogrid` |
| Log | `/private/var/log/iogrid/iogridd.log` | the journal; on Alpine `/var/log/messages` | `%ProgramData%\iogrid\iogridd.log` |
| Only after a yes to builds or phones: tools | `/usr/local/libexec/iogrid`, owned by root | — | — |
| Only after a yes to builds or phones: VMs and images | `/private/var/iogrid/tart`, 50 GB or more for the iPhone, 5 GB for Android | — | — |

The installer does not install Docker (container work is switched off in the program). Options, exit codes and tests:
[`installer/README.md`](../installer/README.md).

A Mac gets a new version from us, without the installer: we name it, for some Macs or all, and the Mac asks for it once a
minute. It takes no new orders, waits for its last customer, and goes back when the new one does not work
([ADR 0012](./adr/0012-a-mac-gets-new-versions-from-us.md)).

### 11.6 Uninstall

`iogridd uninstall` (Linux system service: `sudo iogridd uninstall`; Windows: as administrator) stops the program and removes its service, identity and settings, and on a Mac the build VMs, the images, the tools for them and the account; for that macOS asks for the password. The program file stays; delete it, or remove the package.

---

## 12. Observability

> Source: previously `docs/TECH.md` §"Observability" (merged here on 2026-05-20).

### 12.1 Metrics

- All services emit OpenTelemetry metrics with consistent labels: `service`, `customer_id`, `provider_id`, `workload_type`, `region`.
- Pushed to existing OpenOva mothership Mimir / VictoriaMetrics.
- Dashboards in Grafana: per-service health, per-customer usage, per-provider earnings, anti-abuse hit rates.

### 12.2 Logging

- Structured JSON via slog (Go) / tracing (Rust).
- Shipped to Loki.
- Sensitive fields (customer URLs, provider IPs) hashed at log boundary; raw values accessible only to authorised humans via audit-grant flow.

### 12.3 Tracing

- W3C Trace Context propagation across services and from daemon.
- Tempo backing store, sampled at 1% in production, 100% for flagged-abuse requests.

### 12.4 SLOs (Phase 2 commitments)

- Proxy-gateway availability: 99.9% / month.
- Workload dispatch latency p95: 100 ms.
- Web management plane TTI: <2 seconds on cold cache, <500 ms warm.
- Magic-link delivery: 95% < 30 seconds.

### 12.5 Alerting

- SLO burn rate > 2× → page on-call.
- Anti-abuse hit rate spike → notify abuse team.
- Anomalous provider behaviour (sudden bandwidth spike, IP reputation drop) → automatic temp-suspend + human review.

Routing is defined in `infra/k8s/base/telemetry-svc/alertmanager-config.yaml`. Three receiver tiers:

- `iogrid-page` — PagerDuty + `#iogrid-incidents` Slack (severity=page, e.g. 14× burn rate, synthetic-probe DOWN).
- `iogrid-warn` — `#iogrid-warnings` Slack only (severity=warn, e.g. 2× burn rate, capacity warnings).
- `iogrid-abuse` — `#iogrid-abuse-team` Slack (category=abuse, separate moderation team).

Inhibition rules suppress lower-severity alerts when a page-tier alert is already firing for the same service.

### 12.6 Public status page

`status.iogrid.org` is the customer-facing rollup. Served from the web app's `web/src/app/status/` route (Next.js, Tailwind) and consumes three public, world-readable JSON endpoints on `telemetry-svc`:

| Endpoint | Purpose |
|----------|---------|
| `GET /status/posture` | One JSON envelope — `overall: up\|degraded\|down`, per-service grid, active incidents, last-7-days history |
| `GET /status/uptime?service=<name>&days=90` | Per-service 90-day uptime ledger that feeds the calendar heatmap |
| `POST /status/subscribe` | Email subscription registry (rate-limited per-IP) |

Operator-curated incidents are managed via admin-token-gated mutations: `POST /status/incidents`, `POST /status/incidents/{id}/updates`. Incidents follow the StatusPage.io lifecycle (`investigating → identified → monitoring → resolved`) with four impact tiers (`none | minor | major | critical`). The status-page operations runbook lives in [`RUNBOOKS.md`](./RUNBOOKS.md).

Storage is Postgres-backed (`incidents`, `incident_updates`, `status_subscriptions`, `uptime_samples` tables in the telemetry-svc CNPG database) with an in-memory fallback so the public `/status/*` endpoints stay responsive even when the DB is unavailable — a status page that itself looks broken is the worst possible UX during a real outage.

The page polls `/status/posture` every 60 seconds and degrades gracefully:

- If `/status/posture` is unreachable, the page shows a "stale data" pill and keeps rendering the last good payload.
- If telemetry-svc has been unreachable since first load, the page falls back to a baseline frame from a static `incidents-static.json` bundled with the web app — operators edit that file as a backstop during a status-svc outage.

### 12.7 Grafana dashboard provisioning

iogrid does NOT run its own Grafana. Dashboards live as JSON under `coordinator/services/telemetry-svc/dashboards/`, are copied into `infra/k8s/base/telemetry-svc/assets/dashboards/` (single source of truth, kustomize load-restrictor workaround), and ship as a single ConfigMap with `grafana_dashboard: "1"` label. The mothership Grafana's `kiwigrid/k8s-sidecar` auto-discovers it and provisions dashboards into the "iogrid" folder. Six dashboards in total:

- `iogrid-overview` — global RPS / error rate / P99.
- `iogrid-services` — per-service SLI rollups.
- `iogrid-customers` — per-customer usage panels.
- `iogrid-providers` — per-provider earnings + workload mix.
- `iogrid-abuse` — anti-abuse spike detector.
- `iogrid-revenue` — GMV, payout queue, $GRID emission.

The `infra/k8s/base/grafana/` directory ships the auxiliary "iogrid" Grafana Folder + the tenant-scoped Mimir datasource (`X-Scope-OrgID: iogrid` header) the dashboards reference. Dashboard edits must go through git — UI-side edits are reverted by the next sidecar reconcile.

---

## 13. Bleeding-edge tech choices

> Source: previously `docs/TECH.md` §"Bleeding-edge tech choices" (merged here on 2026-05-20).

These are explicit "we use the modern thing" decisions, not "we'll pick later":

- **Connect-Go** over raw gRPC for the customer-facing API — HTTP/2 compatible, JSON-fallback for debugging, single-binary code-gen.
- **Buf** for protobuf management instead of `protoc` — lint + breaking-change detection + reproducible builds.
- **NATS JetStream** for cross-service events instead of Kafka — operates on a 50 MB pod (vs Kafka's 4 GB JVM minimum).
- **Cilium** instead of kube-proxy — Linux eBPF kernel-bypass, lower latency.
- **Projected service-account tokens** of Kubernetes for the identity of a service (§5.4).
- **Bun** alongside Node.js for build tooling on Next.js side — faster cold builds.
- **Drizzle ORM** instead of Prisma — closer to SQL, no migration black box.
- **Rust tonic + h2** for gRPC on daemon — single async runtime stack, no Python/Node interop.
- **Tart** for macOS VMs on Apple Silicon. Its licence and our version: [ADR 0001](adr/0001-ios-build-isolation.md), addendum 14.
- **gVisor** or **Kata Containers** for stronger Docker isolation on Linux providers.
- **Ping** for payments, once it has published its contract; no card or crypto vendor directly. The Stripe and MoonPay code stays off until it is replaced.
- **PostHog** (self-hostable, OpenOva-deployable) for product analytics instead of GA4.
- **Sentry** (self-hostable) for error tracking.
- **Playwright** for E2E + **MSW** for API mocking instead of legacy Cypress.

---

## 14. What's NOT in scope (decided)

> Source: previously `docs/ARCHITECTURE.md` §"What's NOT in scope" (rebased here).

- **Real-time audio/video** (meeting recording bots) — legal nightmare around recording consent, latency-sensitive to home connection jitter, providers' Zoom/Teams accounts would get banned.
- **General consumer VPN feature ON THE iOS APP** that uses the same iOS device as a provider — Apple App Store Guideline 5.4.6 forbids this; iOS users are client-only.
- **Built-in cryptocurrency wallet** for customers — card payments and wire transfers suffice (provider wallets are the only crypto-touching surface, scoped to $GRID payout — see [`BUSINESS-STRATEGY.md`](./BUSINESS-STRATEGY.md) §4).
- **Mobile SDK for customers** — coordinator is API-only, customers integrate from their own infra.

---

## 15. Phase 0 implementation subset

> Source: previously `docs/TECH.md` §"What this enables for Phase 0" (merged here on 2026-05-20).

The architecture above IS the end state. Phase 0 implementation ships a subset:

- Daemon: `core` + `transport` + `routing` (bandwidth only) crates.
- Coordinator: `identity-svc` + `providers-svc` + `workloads-svc` + `antiabuse-svc` + `proxy-gateway` + `gateway-bff`.
- Web plane: `/account/*` + `/provide/*` (basic dashboard) only; `/customer/*` deferred until first paying customer.
- One internal customer consuming the proxy-gateway.

Subsequent modules (Docker workload, GPU workload, iOS-build, VPN gateway, customer-facing dashboard, billing) plug into the same architecture without redesign.
