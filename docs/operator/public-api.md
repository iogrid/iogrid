# Public API — who may call what

Every method that answers on a public host, who calls it from outside the
cluster, and what it asks of the caller. Routes:
[`infra/k8s/traefik/ingressroutes.yaml`](../../infra/k8s/traefik/ingressroutes.yaml).
`scripts/check-public-routes.py` checks them against this list in CI.

**Adding a method:** publish exactly its path with the middleware
`from-outside` (without it the service takes the service token from anybody who
has a copy, and believes who the user is), add its caller to the service's
`guard.go`, and add it here and in the script. A route without a rule in
`guard.go` takes the service token only. A new gateway-bff handler that takes an
id or a map from the client goes into [its own table](#gateway-bff-what-a-login-may-reach).

## Credentials

| Credential | Held by | Checked by |
|---|---|---|
| Login: `Authorization: Bearer <JWT>` | signed-in user | gateway-bff `internal/auth/auth.go`, identity-svc `internal/server/middleware/middleware.go` |
| API key: `Authorization: Bearer <key>`, `X-API-Key` (vpn-svc), `X-Iogrid-Api-Key` (build-gateway) | customer: CLI, SDKs, iOS app | billing-svc `ValidateApiKey`. build-gateway: only the keys in its own settings, which the operator gives out. It refuses (401) a key made on the website until #868 connects the two |
| Provider credential: `Authorization: Bearer iogridp1.<provider id>.<signature>` | paired daemon: the signature is made with `key.pem` from its state directory | `coordinator/shared/providerauth`, against the public key stored at pairing |
| Service token: `Authorization: Bearer $IOGRID_SERVICE_TOKEN` | coordinator services, web, admin; inside the cluster only | `coordinator/shared/svcauth`, constant time; refused with `X-Iogrid-From-Outside`, which the edge sets |
| Dispatch token: `X-Iogrid-Dispatch-Token` | workloads-svc and build-gateway, each towards the other | build-gateway `internal/server/routes.go`; workloads-svc `internal/server/guard.go`, for an iOS build and for a workload with a `build_id` label |

A service without its token, or without the address it checks a credential at,
refuses the call (503). There is no switch that turns a check off.

The provider credential does not expire. It ends when the provider is
deactivated or suspended (other services notice within a minute; an open stream
runs on until it reconnects), or when the host is paired with a new `key.pem`.
While providers-svc cannot be reached, the other services go on with the last
key they got, for up to 15 minutes.
The client certificate from pairing is not used: TLS ends at the edge, and
providers-svc makes a new CA at every start.

## api.iogrid.org

"Before" is what commit `f68f81c5` asked for, and what anybody could do.

| Method | Outside caller | Now | Before |
|---|---|---|---|
| **workloads-svc** | | `internal/server/guard.go` | `internal/server/routes.go` |
| `WorkloadDispatchService/Dispatch` (stream) | daemon `transport/src/lib.rs` | provider credential; hello, status and tunnel frames only for its own attempts | nothing (`:78`): pose as any provider, end any workload |
| `GET /v1/providers/{id}/assigned-workloads` | daemon `workload-ios/src/build_poller.rs` | that provider | nothing (`:54`): read a provider's jobs, upload URLs included |
| `POST …/{attempt}/status`, `…/logs` | same | that provider, own attempts | nothing (`:60`, `:68`): report a build as succeeded, which is recorded as the provider's share |
| `GET …/{attempt}/source` | same | that provider, own attempt that is not over; the provider is marked as trusted | new |
| `PUT …/{attempt}/artifacts/{name}` | same | that provider, own attempt that is not over | new |
| **providers-svc** | | `internal/server/guard.go` | `internal/server/routes.go` |
| `POST /api/v1/providers/pair` | daemon `transport/src/identity.rs` | pairing token (single use, at most 1 h) | the same |
| `POST /api/v1/providers/{id}/capabilities` | daemon `core/src/capability_report.rs` | that provider | nothing (`:65`): overwrite a provider's capabilities |
| `SchedulingService/StreamHeartbeats` (stream) | daemon `transport/src/lib.rs` | provider credential, own heartbeats | nothing (`:72`): fake heartbeats |
| **vpn-svc** (`/v1/vpn`) | | `internal/server/guard.go` | `internal/server/server.go` |
| `GET /regions` | iOS app, CLI | open: region names and counts | the same |
| `GET /regions/{r}/providers` | iOS tunnel, CLI, CI | open, but only the count. Note 2 | nothing (`:64`): home IP addresses and keys of all providers |
| `POST /sessions`, `/sessions/mobile` | iOS app, CLI, SDKs | API key in the body | the same, but open without `BILLING_SVC_URL` |
| `GET /sessions/{id}`; `confirm`, `refresh`, `terminate`, `failover`, `bind-customer-wg-key` | iOS app, CLI, Go SDK | API key of the session's customer | nothing (`:25`–`:28`, `:59`, `:94`): read, end or take over a session by its id |
| `POST /sessions/{id}/heartbeat` | iOS tunnel, at the end of a session | API key of the session's customer | nothing (`:31`). Note 1 |
| `POST /sessions/{id}/bind-provider` | daemon `routing/src/peer_binder.rs` | the provider the session is assigned to | nothing (`:93`): put an own key into a customer's tunnel |
| `/providers/{id}/register`, `candidates`, `health`, `offline`, `assigned-sessions`, `bound-sessions` | daemon `routing/src/{health,ice,peer_binder}.rs` | that provider | nothing (`:46`–`:56`, `:86`, `:92`): register as an exit node, receive customers' traffic, list sessions |
| `GET /customers/{id}/sessions`, `POST …/terminate-all` | CLI | that customer | nothing (`:73`, `:79`): list or end anybody's sessions |
| **identity-svc** | | `internal/server/handlers/handlers.go` | |
| `/v1/auth/magic-link/request`, `/complete` | user, from the e-mailed link | open; rate limited; single-use token | the same |
| `/v1/auth/refresh`, `/sign-out` | holder of a refresh token | refresh token in the body | the same |
| **gateway-bff** (every other path) | web, API users | `/api/v1/*` needs a login; ids and maps in a request: [next section](#gateway-bff-what-a-login-may-reach). `internal/server/anonymous_test.go` lists the exceptions: sign-in, sign-out, `offramp/providers`, `webhooks/offramp` (partner signature). `/healthz`, `/status/*` are open | open: `POST /api/v1/transparency/publish` (publish a report under our name). Login, but no owner check: submit for and watch any workspace's workloads, get any customer's VPN config, and what the next section marks as new |

Note 1: the released iOS app sends no key with this call and now gets 401. It
sends it once, ignores the answer, and got an error before as well: the call
needs a $GRID escrow, and `/sessions/mobile` never opens one.

Note 2: the list has the id, key and home IP addresses of every provider. An API
key does not open it, because anybody can get one; it takes the service token.
No released client sends a key here. A customer learns the address of a provider
from his own session, and only while that session lasts. The provider's id in
those answers is not a secret: nothing accepts it as proof.

### gateway-bff: what a login may reach

Every handler that takes an id or a free-form map from the client, and what it
is held against. "New" was open to any login until this change. All other
handlers take the user from the login and nothing else. Handlers are in
`coordinator/services/gateway-bff/internal/handlers/`.

| Route under `/api/v1` | From the client | Check |
|---|---|---|
| `POST /customer/workloads` | workspace id | member of the workspace |
| | workload id, submitting user | **new:** ignored, set by us. With a known id workloads-svc answered with that workload, whoever it belongs to |
| | `labels` | **new:** `build_id`, `dispatched_*` and `result_*` are refused (400), and removed from the answer. workloads-svc itself takes `build_id` only with the dispatch token |
| | type iOS build, or its payload | refused (400), with a text that names `POST /v1/builds` of `build.iogrid.org`, the only way in for iOS builds. workloads-svc itself takes one only with the dispatch token |
| | `docker.env`, `gpu.env` | none needed: they go into the customer's own container, no service reads them |
| `GET /customer/workloads`, `/customer/usage` | workspace id | member of the workspace |
| `GET /customer/workloads/{id}/events` | workload id | member of the workload's workspace |
| `GET`, `POST /customer/api-keys` | workspace id | member of the workspace |
| `DELETE /customer/api-keys/{id}` | workspace id, key id | member of the workspace; **new:** the key is one of its newest 200 |
| `GET /vpn/account`, `POST /vpn/upgrade` | workspace id | member of the workspace |
| `GET /vpn/config-for-platform` | customer id | the user himself, or member of that workspace |
| `GET /provide/dashboard`, `/schedule`, `/audit/stream`, `/earnings`, `/earnings/summary` | provider id | one of the user's own providers |
| `POST /provide/schedule` | provider id in `config` | **new:** one of the user's own providers |
| `POST /provide/pairing-tokens` | nothing | the owner is the user from the login; ten per user and hour; the token works once, for 30 minutes |
| `GET /provide/pairing-tokens/{id}` | id of a token, not the token | providers-svc answers only its owner (`GetPairing`), anybody else gets 404 |
| `PUT /provide/primary-provider` | provider id | providers-svc changes it only for its owner (`SetPrimaryProvider`) |
| `/workspaces/{id}`, `/workspaces/{id}/members`, `…/{userID}` | workspace id, user id | identity-svc `workspace.go`: member to read, ADMIN to change, OWNER to delete |
| `POST /me/identifiers` | e-mail or account that is stored as verified | **new:** service token only. The web's server calls it after the sign-in; a user could claim somebody else's e-mail, and with it his later sign-ins |
| `DELETE /me/identifiers/{id}` | identifier id | identity-svc: one of the user's own |
| `DELETE /account/sessions/{id}` | session id | identity-svc: one of the user's own |
| `POST /account/wallets`, `/wallets/challenge`, `DELETE /wallets/{address}` | wallet address | the wallet's signature; to remove one, bound to the user |
| `POST /account/notifications` | map `prefs` | none needed: stored for the user, given back to him, no service reads its keys |
| `POST /onboard/customer` | workspace handle | not taken by another user |
| `POST /offramp/start` | wallet address, return URL | passed on to the partner; the request is stored for the user from the login |
| `GET /offramp/status/{id}` | request id | **new:** started by the user |
| `GET /admin/providers/{id}/earnings`, `/audit/stream` | any id | ADMIN role |
| `GET`, `PUT /admin/providers/{id}/build-trust` | any id; `trusted`, `reason` | ADMIN role. The change is in the provider's audit log, with the administrator's id |

A member of a workspace may use its workloads, keys and upgrade whatever his role
is: gateway-bff does not look at the role, so READ_ONLY members can write there.

### No longer published

| Was open to anybody | Now |
|---|---|
| `WorkloadSubmissionService/*` (submit, read, list and cancel all workloads), `WorkloadDispatchService/AckAssignment`, `GetAssignment` | service token |
| `ProviderRegistrationService/*` (list all providers with their owners, issue a pairing token for any owner, deactivate any provider), `SchedulingService/*` except the stream (change any provider's limits), `DashboardService/*` | service token |
| `/iogrid.identity.v1.*` | a login, as before. Exception, closed: `CompleteSiwsBinding` |
| `/v1/auth/siws/*`: put your own wallet into any user's account by naming his id (`handlers.go:707`, `sessions.go:413`) | `user_id` must be the signed-in user |
| `/v1/auth/google/*`, `/v1/auth/step-up/*` | not published, no outside caller |
| `/v1/vpn/sessions/{id}/settle` | API key of the session's customer |
| `/metrics` | reachable inside the cluster only |

## Other hosts

| Host | Methods | Asks for |
|---|---|---|
| `build.iogrid.org` | `/v1/builds`, `/v1/builds/{id}`, `…/logs`, `PUT …/source`, `…/artifacts/{name}` | API key for iOS builds, given out by the operator; builds of the key's workspace only. iOS builds enter nowhere else |
| | `GET /v1/xcode-versions` | open: a static list |
| | no longer published: `/internal/v1/builds/*` | dispatch token. Without one configured they were open (`routes.go:489`): a false "succeeded" is recorded as the provider's share |
| `proxy.iogrid.org:443` | SOCKS5 or HTTP CONNECT inside TLS | API key (`proxy-gateway/internal/proxy/proxy.go`) |
| `iogrid.org`, `www`, `app` | web pages; `/api/*` | `/api/*`: the user's session cookie (`web/src/lib/bff-proxy.ts`) |
| `admin.iogrid.org` | everything but the sign-in page | session of an address in `IOGRID_ADMIN_EMAILS` (`admin/src/middleware.ts`) |
| `releases.iogrid.org` | installer downloads | open: redirects to the GitHub releases, no server behind it |
| UDP 3478 (`vpn-svc-stun`), 51820 (`vpn-gateway-wireguard`) | STUN, WireGuard | STUN is open by design; WireGuard needs a registered key |

## Upgrading daemons

A daemon built before this change sends no credential. The coordinator refuses
all its calls until the host is upgraded; there is no transition period.

- **Paired host** (has `cert.pem`, `key.pem` and a `provider_id` in
  `config.toml`): install the new `iogridd` and restart it. No new pairing, the
  provider id stays.
- **Unpaired VPN host** (started with `--vpn-svc` and `--provider-id`, or with a
  `provider_id` file in its state directory): it has no key the coordinator
  knows. Upgrade, pair it
  ([how to get a token](../runbooks/vpn/operator-paired-daemon.md#getting-a-pairing-token)),
  and remove `--provider-id` / `IOGRID_PROVIDER_ID` from its service unit. It
  gets a new provider id.
- `iogridd` logs `no provider credential, the coordinator will refuse this host`
  when it has no usable key. A `key.pem` that is not an ECDSA P-256 key must be
  deleted before pairing again.
