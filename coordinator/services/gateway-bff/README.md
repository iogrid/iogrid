# gateway-bff

Backend-for-Frontend for the iogrid Next.js management plane. Aggregates
calls across the coordinator microservices, terminates customer-facing
JWTs, enforces CORS + per-user rate limits, and exposes Server-Sent
Event streams for the real-time transparency feed.

The web app NEVER talks to a microservice directly — every call routes
through this service. That keeps customer-facing contracts stable while
backend services evolve.

## Surface area

All paths are rooted at `/api/v1`. JSON in, JSON out. Bearer tokens go
in `Authorization: Bearer <jwt>`.

### Identity / account

| Method | Path                                          | Auth | Notes                                             |
| ------ | --------------------------------------------- | ---- | ------------------------------------------------- |
| GET    | `/me`                                         | yes  | Returns user + linked identifiers.                |
| POST   | `/account/sign-in/google`                     | no   | Starts the Google OAuth flow.                     |
| POST   | `/account/sign-in/google/complete`            | no   | Finishes Google OAuth.                            |
| POST   | `/account/sign-in/magic`                      | no   | Requests an email magic-link.                     |
| POST   | `/account/sign-in/magic/complete`             | no   | Redeems a magic-link token.                       |
| POST   | `/account/sign-out`                           | yes  | Revokes the supplied refresh token.               |
| GET    | `/account/sessions`                           | yes  | Lists active sessions.                            |

### Provider (`/provide`)

| Method | Path                                          | Notes                                                                     |
| ------ | --------------------------------------------- | ------------------------------------------------------------------------- |
| GET    | `/provide/dashboard?provider_id=`             | Fan-out: earnings + state + recent audit page.                            |
| GET    | `/provide/schedule?provider_id=`              | Current scheduling config.                                                |
| POST   | `/provide/schedule`                           | Replaces the scheduling config (read-modify-write).                       |
| POST   | `/provide/pairing-tokens`                     | Single-use token (30 min) for the install command; 10 per user and hour.  |
| GET    | `/provide/pairing-tokens/{id}`                | What became of it: `waiting`, `expired`, `paired` or `online` + machine.  |
| GET    | `/provide/audit/stream?provider_id=`          | **SSE** — live transparency feed from providers-svc.                      |
| GET    | `/provide/earnings`                           | What he earned with all his Macs, and his payouts (ledger, ADR 0009).     |
| GET    | `/provide/earnings/builds?state=&payout=&before=` | The builds behind it, 50 a page.                                      |

### Customer (`/customer`)

| Method | Path                                                   | Notes                                                            |
| ------ | ------------------------------------------------------ | ---------------------------------------------------------------- |
| POST   | `/customer/api-keys`                                   | Creates a key. Plaintext returned ONCE.                          |
| GET    | `/customer/api-keys?workspace_id=`                     | Lists keys (no plaintexts).                                      |
| DELETE | `/customer/api-keys/{id}?workspace_id=`                | Revokes a key.                                                   |
| GET    | `/customer/usage?workspace_id=&start=&end=`            | Metering aggregates from billing-svc.                            |
| POST   | `/customer/workloads`                                  | Submits a workload to workloads-svc. iOS builds: 400, they go to `POST /v1/builds` of build-gateway. |
| GET    | `/customer/workloads/{id}/events`                      | **SSE** — per-workload status updates.                           |
| POST   | `/customer/builds/{id}/install-links`                  | A link that installs the app of a build on an iPhone, from build-gateway ([ADR 0005](../../../docs/adr/0005-install-links.md)). 202: ask again. |
| GET    | `/customer/builds/{id}/install-links?workspace_id=`    | The links for a build and what became of them, without the links themselves. |
| DELETE | `/customer/builds/{id}/install-links?workspace_id=&file=` | Takes back everything that a build, or one result of it, has on iPhones. |
| DELETE | `/customer/builds/{id}/install-links/{link}?workspace_id=` | Takes one link back, or ends the installation from it.        |
| GET    | `/customer/builds/{id}?workspace_id=`                  | One build, with the names of its film and pictures.              |
| GET    | `/customer/builds/{id}/shown/{name}?workspace_id=`     | The film or a picture itself. Supports `Range`.                  |
| POST   | `/customer/builds/{id}/testflight`                     | Sends its app to TestFlight in the customer's own Apple account ([ADR 0031](../../../docs/adr/0031-to-the-customers-own-testflight.md)). Owner or admin. |
| GET    | `/customer/builds/{id}/testflight?workspace_id=`       | How that stands, and what Apple says.                            |
| PUT    | `/customer/apple-key`                                  | Takes the Apple key for it. Owner or admin. It goes on to build-gateway and stays nowhere here. |
| GET    | `/customer/apple-key?workspace_id=`                    | Which key there is: ID, kind and date, never the key.            |
| DELETE | `/customer/apple-key?workspace_id=`                    | Deletes it. Owner or admin.                                      |

### Admin (`/admin`) — `ADMIN` role required

| Method | Path                                | Notes                                                |
| ------ | ----------------------------------- | ---------------------------------------------------- |
| GET    | `/admin/abuse-queue`                | Active anti-abuse rule set + ruleset hash.           |
| GET    | `/admin/ai/health`                  | How many calls for AI were answered, and how fast, against the goals; from program-gateway. |
| GET    | `/admin/providers/{id}/earnings`    | Earnings of any provider.                            |
| GET    | `/admin/providers/{id}/audit/stream` | **SSE** — transparency feed of any provider.        |
| POST   | `/admin/providers/{id}/removal`     | Takes a machine that is gone out of the list.        |
| PUT    | `/admin/providers/{id}/stop`        | Gives a machine nothing new, or lets it go on.       |
| GET, PUT | `/admin/vpn/customers/{id}/stop`  | Whether the VPN of a customer is stopped, by whom and why, and the stops before; stops it, or lets it go on. |
| PUT    | `/admin/network/stops`              | No new free numbers of the VPN from a network for a time, or again. |
| GET    | `/admin/requests`                   | Who wants to see or to erase their data.             |
| GET, POST | `/admin/people/{id}/requests`    | The same of one person; a new one.                   |
| GET, POST | `/admin/misuse`                  | Who has told us of a misuse, the open ones with `?open=yes`; a new report. |
| GET    | `/admin/misuse/{id}`, `/exit`       | One report; which computer had the exit then, and who used it. |
| POST   | `/admin/misuse/{id}/computers/{machine}/stop`, `/customers/{workspace}/stop`, `/vpn/{customer}/stop`, `/end`, `/forget` | What is done about it; who told us is taken out. |
| POST   | `/admin/people/{id}/requests/{request}/file`, `/erase`, `/end` | What we keep about them; the account is deleted in seven days; how it ended. |

### Consumer VPN (`/vpn`)

| Method | Path                                  | Notes                                              |
| ------ | ------------------------------------- | -------------------------------------------------- |
| GET    | `/vpn/account?workspace_id=`          | Tier + bandwidth usage view.                       |

### Smoke

| Method | Path        | Notes                                              |
| ------ | ----------- | -------------------------------------------------- |
| GET    | `/v1/`      | Stable JSON envelope for liveness/discovery.       |
| GET    | `/healthz`  | Live check (always 200 once the process is up).    |
| GET    | `/readyz`   | Ready check (200 after `MarkReady()`).             |
| GET    | `/metrics`  | Prometheus metrics scrape.                         |

## SSE protocol

Streams follow the HTML5 SSE spec:

```
id: <opaque event id>
event: <kind, e.g. audit_event | workload_event | error>
data: <JSON payload>

```

- `Content-Type: text/event-stream`
- `Cache-Control: no-cache`, `Connection: keep-alive`, `X-Accel-Buffering: no`
- Server emits `:keep-alive` comments every 15 s by default to defeat
  intermediary idle timeouts.
- Clients reconnect via the `Last-Event-ID` header — the server
  forwards it to the producer so resume-aware downstream services pick
  up where they left off.
- Terminal errors are emitted as `event: error` before the connection
  closes (SSE has no status-code path once headers are sent).

## Authentication

- Bearer JWTs, validated against the JWKS set fetched from
  `identity-svc`: RS256 with an RSA key, EdDSA with an Ed25519 key. The key
  decides which one, not the token. The JWKS set is cached and refreshed every
  `JWKS_REFRESH_INTERVAL` (default 15 min); the resolver also re-polls
  on cache-miss to pick up freshly rotated `kid`s without waiting a
  full TTL.
- Expected `iss` = `$JWT_ISSUER`; expected `aud` contains
  `$JWT_AUDIENCE`. Tokens missing either are rejected with 401.
- `/admin/*` additionally requires the `ADMIN` (alias of
  `USER_ROLE_ADMIN`) role to appear in the token's `roles` claim.

## Rate limiting

Per-key token-bucket, applied AFTER auth runs so authenticated callers
key on user-id rather than IP:

- Authenticated: `AUTHED_RATE_PER_SEC` (60/s default), burst `AUTHED_BURST` (120 default), keyed on user UUID.
- Anonymous: `ANONYMOUS_RATE_PER_SEC` (10/s default), burst `ANONYMOUS_BURST` (20 default), keyed on the address of the client: the last entry of `X-Forwarded-For`, which the edge adds (`TRUSTED_PROXY_HOPS`, 1 by default). `X-Real-IP` is not read.
- Anonymous, and the edge does not pass the address of the client on: `ANONYMOUS_UNKNOWN_IP_RATE_PER_SEC` (100/s default), burst `ANONYMOUS_UNKNOWN_IP_BURST` (200 default), one bucket for all of them ([when that is so](../../../infra/k8s/traefik/README.md#what-the-services-believe-of-x-forwarded-for)). The log says once that it began.
- Exceeded → HTTP 429 with `Retry-After` header and a JSON envelope
  `{code:"rate_limited", message, retry_after_s}`.

Buckets idle for 5 min are reaped every minute so memory remains
bounded under churn.

## CORS

- `Access-Control-Allow-Origin`: echoed from the request when the
  request's `Origin` is in `CORS_ALLOWED_ORIGINS` (compiled-in default
  still lists `https://app.iogrid.org,https://iogrid.org`; `app.iogrid.org`
  is being dropped in favour of the `iogrid.org` apex). No wildcards.
- `Access-Control-Allow-Credentials`: `true`.
- Allowed methods: GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS.
- Allowed headers: Authorization, Content-Type, X-Requested-With,
  Last-Event-ID.
- Preflight `OPTIONS` is short-circuited with `204 No Content` and a
  10-minute preflight cache.

## Environment variables

| Variable                  | Default                                                       | Purpose                                                |
| ------------------------- | ------------------------------------------------------------- | ------------------------------------------------------ |
| `LISTEN_ADDR`             | `:8080`                                                       | TCP listen for the HTTP server.                        |
| `IDENTITY_SVC_URL`        | `http://identity-svc:8080`                                    | Connect URL for identity-svc.                          |
| `PROVIDERS_SVC_URL`       | `http://providers-svc:8080`                                   | Connect URL for providers-svc.                         |
| `WORKLOADS_SVC_URL`       | `http://workloads-svc:8080`                                   | Connect URL for workloads-svc.                         |
| `ANTIABUSE_SVC_URL`       | `http://antiabuse-svc:8080`                                   | Connect URL for antiabuse-svc.                         |
| `BILLING_SVC_URL`         | `http://billing-svc:8080`                                     | Connect URL for billing-svc.                           |
| `VPN_GATEWAY_URL`         | `http://vpn-gateway:8080`                                     | Control-plane URL for vpn-gateway (consumer VPN).      |
| `DOWNSTREAM_TIMEOUT`      | `10s`                                                         | Per-call timeout for every Connect client.             |
| `DOWNSTREAM_RETRIES`      | `2`                                                           | Retries on transient (Unavailable / DeadlineExceeded). |
| `JWKS_URL`                | `http://identity-svc:8080/v1/.well-known/jwks.json`           | Identity-svc JWKS endpoint.                            |
| `PROXY_ENDPOINT`          | `proxy.iogrid.org:443`                                        | Proxy address for a new customer. Empty: no proxy here. |
| `BUILDS_OFF`              | `false`                                                       | `true` where no `build-gateway` runs and the public address for builds leads here: its paths then answer 403 `builds_off` |
| `IOGRID_EARN_OPEN`        | (empty)                                                       | The parts with which a computer can earn today, such as `programs`. The application offers no other one |
| `JWT_ISSUER`              | `https://api.iogrid.org/identity`                             | Expected `iss` claim.                                  |
| `JWT_AUDIENCE`            | `gateway-bff`                                                 | Expected entry in `aud`.                               |
| `JWKS_REFRESH_INTERVAL`   | `15m`                                                         | How often to re-poll the JWKS.                         |
| `CORS_ALLOWED_ORIGINS`    | `https://app.iogrid.org,https://iogrid.org`                   | Comma-separated origin allowlist.                      |
| `AUTHED_RATE_PER_SEC`     | `60`                                                          | Per-user rate budget.                                  |
| `AUTHED_BURST`            | `120`                                                         | Per-user burst.                                        |
| `ANONYMOUS_RATE_PER_SEC`  | `10`                                                          | Per-IP rate budget for unauth requests.                |
| `ANONYMOUS_BURST`         | `20`                                                          | Per-IP burst.                                          |
| `ANONYMOUS_UNKNOWN_IP_RATE_PER_SEC` | `100`                                               | Rate budget of all unauth requests without a known IP together. |
| `ANONYMOUS_UNKNOWN_IP_BURST` | `200`                                                      | Their burst.                                           |
| `SSE_KEEPALIVE_INTERVAL`  | `15s`                                                         | Keep-alive comment interval on SSE streams.            |

The shared bootstrap layer additionally consumes the standard
`OTEL_EXPORTER_OTLP_*` variables; see `coordinator/shared/otel`.

## Layout

```
cmd/gateway-bff/main.go     binary entry point
internal/config             env-driven Config
internal/auth               JWT verifier + JWKS resolver + chi middleware
internal/ratelimit          token-bucket per-key limiter + middleware
internal/cors               CORS middleware
internal/clients            typed Connect clients per downstream service
internal/sse                SSE writer + Producer abstraction
internal/handlers           per-domain HTTP handlers (account/provide/customer/admin/vpn)
internal/server             chi router wiring; Mount() composes the tree
```

## Running tests

```
go test ./...                          # unit tests
go test -tags integration ./...        # adds the chi-router end-to-end suite
```

The integration build tag spins the full server with stub downstream
clients and a synthetic JWT signer, exercising every route through the
real middleware stack. It exists alongside the per-package unit tests
that mock at the interface boundary.
