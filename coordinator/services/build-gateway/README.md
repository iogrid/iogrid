# build-gateway

Customer-facing iOS-build CI gateway. Receives build jobs and their source, dispatches to Mac providers via `workloads-svc`, keeps source, results and logs, and gives logs and results back to the customer. The contract with the customer and with the Macs is [ADR 0003](../../../docs/adr/0003-ios-build-delivery.md); the customer's guide is [submit-ios-build.md](../../../docs/how-to/submit-ios-build.md).

This service is one of the two customer-facing entry points in the iogrid coordinator (the other is `proxy-gateway`). It runs as a standalone Go binary in front of `build.iogrid.org`.

## Bounded context

- **Customer API** for iOS build submission, status, logs, cancel, and artifact retrieval.
- **Files**: takes the customer's source, hands it to the Mac that has the build, takes the results, all as streams through `workloads-svc` into one S3 bucket.
- **Secrets** of a build: encrypted at rest, handed over once, masked in the log, deleted at the end.
- **Apps for phones** (`internal/install`, [ADR 0005](../../../docs/adr/0005-install-links.md)): makes the one file that an iPhone installs, a link to it that works once, and hands the file to whoever has used the link. For Android it takes back the app that its maker has signed, and the page behind the link gets an address from which the browser of the phone fetches it. `internal/apk` reads an APK and checks its signature.
- **TestFlight** (`internal/testflight`, [ADR 0031](../../../docs/adr/0031-to-the-customers-own-testflight.md)): sends a finished, signed app straight to Apple, into the customer's own account, with the customer's own key. The key is sealed, and no Mac ever gets it.
- **Webhook fan-out** for premium-tier customers — HMAC-SHA256-signed events on every status transition.
- **Build-time metering** — emits one event per terminal build to `iogrid.metering.build.v1` for `billing-svc` to aggregate.

It does NOT:
- run xcodebuild itself (that happens inside a Tart VM on a Mac provider, driven by the daemon's `workload-ios` crate);
- choose the provider (that's `workloads-svc`);
- keep credentials of customers beyond the end of a build, with one exception: the Apple key that a customer gives for TestFlight stays until they delete it ([ADR 0031](../../../docs/adr/0031-to-the-customers-own-testflight.md)).

## API

All customer-facing endpoints sit under `/v1/builds`. Authentication is a Bearer API key (or `X-Iogrid-Api-Key` header) that a customer has made on the website for builds (scope `builds`; `billing-svc` says whether it is good), or one from this service's own settings (`BUILD_GATEWAY_STATIC_API_KEY*`, below). Any other key gets `401`. Every successful request is tagged with the `workspace_id` resolved from the key.

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/v1/builds` | Submit a new iOS build job. Returns `build_id`, `status_url`, `logs_url`. |
| `GET` | `/v1/builds` | List recent builds for the calling workspace. Supports `?status=` and `?limit=`. |
| `GET` | `/v1/builds/{id}` | Fetch the current state + artifact metadata, and the `errors` of a build that failed. With `?wait=60` (1 to 60 seconds) the answer comes when the status changes, at the latest after that time. |
| `DELETE` | `/v1/builds/{id}` | Request cancellation. Returns 202. The Mac stops at its next poll; the status becomes `cancelled` within half a minute (`BUILD_GATEWAY_REAP_INTERVAL`). |
| `DELETE` | `/v1/builds/{id}/lease` | The build goes on although its customer does not ask for it any more (`lease_secs`, see the ADR, section 6). |
| `PUT` | `/v1/builds/{id}/source` | Takes the source of a build with `"source": "upload"`, one `tar.gz`, with `X-Iogrid-Sha256`. |
| `GET` | `/v1/builds/{id}/logs` | Server-Sent Events stream of `stdout`/`stderr`, also after the end. Supports `Last-Event-ID` for resume; ends with `event: end`. `?format=text&tail=300` answers at once with the last lines (1 to 2000) as `text/plain`. |
| `GET` | `/v1/builds/{id}/artifacts/{name}` | The result itself. Supports `Range`. |
| `PUT` | `/v1/builds/{id}/signed/{result}` | Takes back an app for Android that its maker has signed, with `X-Iogrid-Sha256`. `{result}` is the name of the result without a signature. Anything else than that result with a signature is `422`. |
| `GET` | `/v1/builds/{id}/artifacts-on-failure/{name}` | A file of a failed build, in the same way as a result. |
| `POST` | `/v1/builds/{id}/install-links` | A link that installs the app of the build on a phone. `409 not_signed` for an app for Android that nobody has signed. |
| `GET` | `/v1/builds/{id}/install-links` | What became of the links, without the links themselves. |
| `DELETE` | `/v1/builds/{id}/install-links/{link}` | Takes a link back, or ends the installation from it. |
| `DELETE` | `/v1/builds/{id}/install-links` | Takes back all that the build has on phones, with the file. `?file=<name of a result>` for that one; a name that the build does not have, or anything else in the query, is `400`, and nothing is taken back. |
| `POST` | `/v1/builds/{id}/testflight` | Sends the app to TestFlight in the customer's own Apple account. The body is empty, or `{"file": "App.ipa"}` when there are several. `202`; `200` when it is there already. Once more after `failed` goes on where Apple stands. `409 no_apple_key` without a key. |
| `GET` | `/v1/builds/{id}/testflight` | `{"uploads": [...]}`: `state` is `uploading`, `checking`, `question`, `ready` or `failed`, `message` a sentence for a person, `apple_says` Apple's own words. |
| `GET`, `PUT`, `DELETE` | `/v1/apple-key` | The key for it. `PUT` takes `key_id`, `private_key` (the text of the `.p8`) and, for a team key, `issuer_id`, and asks Apple whether the key is good. `GET` has its ID, kind and date only. |
| `GET` | `/v1/xcode-versions` | Discovery: approved Xcode versions + default. |
| `POST`, `GET` | `/v1/builds/{id}/demo-links` | Makes or lists links with which others try the app in a browser ([ADR 0006](../../../docs/adr/0006-demo-in-the-browser.md)); `PUT …/{link}` gives one other limits, `DELETE …/{link}` ends it. |
| `GET` | `/v1/demos` | The phones in the browser that run at the workspace's cost, whoever started them. |
| `DELETE` | `/v1/demos/{id}` | Ends one of them. |
| `GET`, `POST` | `/v1/phones` | The phones that were made with a key of this workspace, and a new one ([ADR 0013](../../../docs/adr/0013-an-agent-uses-a-phone.md)). Never one that a person has made. With `?cost=1` the list says for each what a minute costs now, and what it has cost since its present day began. While the open phone has an older build of an app than the one that was sent last, that app has `"waits": true` and `runs`, the older build, both with their time in `at`. An app that the phone did not take at its last opening has `"not_installed": true`, and in `why` the reason of the phone. |
| `GET`, `DELETE` | `/v1/phones/{id}` | One of them. |
| `POST` | `/v1/phones/apps`, `/v1/phones/{id}/apps` | A permit to send an app from this computer; puts a sent one, or a result of a build, on a phone. |
| `POST` | `/v1/phones/{id}/open`, `…/pause` | Starts it, with `{"idle_seconds": 600}` until it pauses by itself, and gives the key for `/v1/demos/{demo}/view` of `demo-gateway`; saves it and ends its machine. |
| `POST` | `/v1/demos`, `/v1/demos/{id}/state` | The visitor's page: starts a demo with the reference of a link, asks where it stands. No API key. |

Without an API key, for the phone; every answer has `Cache-Control: no-store`:

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/v1/install-links/lookup` | What a link is for. The link is in the body, never in the address. This call and the next one the website's page makes from the browser. |
| `POST` | `/v1/install-links/download` | Android: gives an address of the file, good for ten minutes. A link gives five. |
| `GET`, `HEAD` | `/v1/install-files/{address}/{name}.apk` | Android: the file. Supports `Range`. The address is a secret and in no log and no trace here (`SecretPaths` in `shared/server`); the edge must not write it down either. |
| `POST` | `/v1/installs` | Uses a link up and gives the key of the installation. |
| `GET` | `/v1/installs/current` | With that key as Bearer: what the iPhone has, and until when we know of it. Before each renewal. |
| `POST` | `/v1/installs/events` | The helper reports that the app was installed or renewed. May be repeated. |
| `DELETE` | `/v1/installs/current` | The app is not on the iPhone any more. May be repeated. |
| `GET` | `/v1/installs/current/app` | The file, with that key as Bearer. Supports `Range`. |
| `GET` | `/v1/installs/current/rights` | What the app was built for, as its build says it. |

The same four requests below `/internal/v1/workspaces/{workspace}/builds/{id}/install-links` are for people who are signed in on the website; `gateway-bff` calls them with the service token.
So are `/internal/v1/workspaces/{workspace}/apple-key` and `…/builds/{id}/testflight`, the same as above for people; `…/builds/{id}` and `…/builds/{id}/shown/{name}`, one build with its film and pictures;
`GET /internal/v1/workspaces/{workspace}/builds`, the newest builds without anything of their orders that could hold a secret, and
`/internal/v1/workspaces/{workspace}/links`, the links that show an app to others (`internal/phones/links.go`).
`/v1/direct/start`, `…/keys`, `…/passes` and `…/receipts` of `program-gateway` are the passes with which a customer's program goes straight
to a computer, and the receipts of it ([the contract](../../../docs/contracts/direct-v1.md), `internal/direct`; settings in `cmd/program-gateway/direct.go`).
`GET /internal/v1/ai/health` of `program-gateway`, with the same token, says how many AI calls got their answer and how fast, for each hour and day (`internal/ai/tally.go`).
`DELETE /internal/v1/workspaces/{workspace}` closes a workspace for good, with all that lies in it, and `DELETE /internal/v1/people/{person}` ends
what somebody whose account goes has begun in the workspaces of others ([ADR 0016](../../../docs/adr/0016-a-team-and-leaving.md), `internal/server/close_workspace.go`).

Internal-only (called by `workloads-svc` with `X-Iogrid-Dispatch-Token`, never by customers or Macs):

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/internal/v1/builds/{id}/job` | What the Mac gets beyond the workload: settings, secrets, patterns of the results. |
| `GET` | `/internal/v1/builds/{id}/source` | The source. |
| `PUT` | `/internal/v1/builds/{id}/artifacts/{name}` | Takes a result. |
| `PUT` | `/internal/v1/builds/{id}/artifacts-on-failure/{name}` | Takes a file of a build whose command has failed. |
| `PUT` | `/internal/v1/builds/{id}/statement` | Takes what the Mac has signed about the files of a build ([ADR 0003](../../../docs/adr/0003-ios-build-delivery.md)). It is not the signature in an app. |
| `POST` | `/internal/v1/builds/{id}/status`, `/logs` | What the Mac reports. |

`POST /internal/v1/demos/{id}/hold` is for `demo-gateway` alone, with `DEMO_GATEWAY_TOKEN`: who may connect, the lease of a demo, and how it ended. All of the demos is in `internal/demos`, their settings are at the top of `cmd/build-gateway/demos.go`.

### Submit body

```json
{
  "git_url":        "https://github.com/example/ios-app.git",
  "git_ref":        "main",
  "xcode_version":  "26.5",
  "build_command":  "xcodebuild -scheme App -destination 'generic/platform=iOS' archive",
  "signing_team_id": "ABCDEF1234",
  "env_vars": {
    "FASTLANE_USER":  "ci@example.com"
  },
  "secrets": {
    "NPM_TOKEN":      "..."
  },
  "artifact_paths": ["build/**/*.ipa"],
  "artifact_paths_on_failure": ["build/*.xcresult"],
  "timeout_secs":   3600,
  "lease_secs":     300,
  "nonce":          "9Kf2_a-random-value",
  "webhook_url":    "https://customer.example.com/iogrid-webhook",
  "webhook_secret": "rotate-this-32-byte-secret"
}
```

Notes:
- `git_url` is for public repositories: `https://` without a login. Private code comes with `"source": "upload"` instead of `git_url` and `git_ref`.
- `xcode_version` is restricted to the approved list returned by `GET /v1/xcode-versions` (`internal/xcode`). `latest` or nothing is the default named there.
- `signing_team_id` is optional and reaches the build as `IOGRID_SIGNING_TEAM_ID`.
- `artifact_paths_on_failure` is optional: what comes back, in `artifacts_on_failure`, when the command fails or takes too long. A build for Android without it brings Gradle's reports and test results; `"artifact_paths": []` wants no files at all.
- `nonce` is optional: a random value that the Mac signs together with the order and the results.
- `lease_secs` is optional: the customer promises to ask for the build at least that often, and it is cancelled when they do not. Without it nobody has to ask.
- Names in `env_vars` and `secrets` may NOT start with `IOGRID_` — that prefix is reserved for gateway-injected values. Names in `env_vars` may NOT start with `DEMO_` either: by those a machine knows the order of a demo.
- `webhook_url` requires the `pro` or `enterprise` plan; the secret must be at least 16 characters.
- The header `Idempotency-Key` makes it safe to send the order again: for 24 hours the same key of the same workspace gives the same build, and another order with it is refused with `422 idempotency_key_reused`.
- A refusal has `error` (a code that does not change), `message`, and `field` if one field or header is wrong.

### Submit response (202 Accepted)

```json
{
  "build_id":  "f7a3c1b9e2d44801a0e6b8d9c2a5f413",
  "status":    "queued",
  "status_url": "/v1/builds/f7a3c1b9.../",
  "logs_url":  "/v1/builds/f7a3c1b9.../logs",
  "build":     { ... full Build record ... }
}
```

### Webhook payload

POSTed to `webhook_url` with `Content-Type: application/json`. Headers:

```
X-Iogrid-Signature-256: sha256=<hex>
X-Iogrid-Event-Id:       <uuid>
User-Agent:              iogrid-build-gateway/1.0
```

Body:

```json
{
  "event_id":     "...",
  "build_id":     "...",
  "workspace_id": "...",
  "status":       "running",
  "note":         "vm booted",
  "occurred_at":  "2026-05-19T12:34:56Z",
  "attempt_id":   "..."
}
```

Verification:

```python
import hmac, hashlib
expected = "sha256=" + hmac.new(secret, body, hashlib.sha256).hexdigest()
ok = hmac.compare_digest(expected, request.headers["X-Iogrid-Signature-256"])
```

## Status machine

```
awaiting_credit ──► awaiting_source, or queued when the source is a repository; or rejected

awaiting_source ──► queued ──► dispatched ──► running ──► succeeded | failed | timed_out
        │             │  ▲          │            │ │
        └── rejected ─┘  └──────────┴────────────┘ └─► cancelled
```

The way back to `queued` is for a build whose Mac disappeared or could not do its part, once. Every status before the end can also go to `cancelled` and `failed`.

Terminal states (`succeeded`, `failed`, `timed_out`, `cancelled`, `rejected`) are sticky — subsequent updates are rejected with `409 invalid_transition`. The state machine is intentionally permissive so the gateway never has to model provider-side race conditions; the only invariant is monotonic.

## Build-time metering

Each finished build emits exactly one event to `iogrid.metering.build.v1`:

```json
{
  "build_id":         "...",
  "workspace_id":     "...",
  "attempt_id":       "...",
  "terminal_status":  "succeeded",
  "started_at":       "...",
  "finished_at":      "...",
  "billable_minutes": 7
}
```

`billable_minutes` is wall-clock from `started_at` to `finished_at`, rounded up to the nearest whole minute. Builds that never started (i.e. `rejected` before a provider picked them up) bill zero.

## Storage layout

One bucket, which has to exist:

```
builds/<build_id>/source/<random>.tar.gz      ← from the customer, deleted at the end of the build
builds/<build_id>/results/<random>/App.ipa    ← from the Mac, kept 3 days
installs/<file_id>/app.ipa                    ← made here for iPhones, kept while a link or an installation needs it
installs/<file_id>/app.apk                    ← for Android, as its maker or the build has signed it; a signed one that was sent back stays at least 3 days
```

The random part keeps a repeated upload from changing a file that is being read. Which file counts is written in the build's row. The log is in PostgreSQL and is kept as long as the results. Without a store the service runs and refuses the builds that need one.

## Configuration

| Variable | Default | Purpose |
|----------|---------|---------|
| `LISTEN_ADDR` | `:8080` | HTTP bind address. |
| `BUILD_GATEWAY_DISPATCH_TOKEN` | (empty) | Shared secret for the internal endpoints (artifact upload, status, logs); the same value as on `workloads-svc`. Without it those endpoints refuse every call. Also sent to `workloads-svc`, which takes builds only with it. |
| `IOGRID_SERVICE_TOKEN` | (empty) | Token this service sends to `workloads-svc` and `providers-svc`, and that `gateway-bff` sends here. Without it these calls are refused. |
| `BUILD_GATEWAY_STATIC_API_KEY` | (empty) | One API key. Without it and `BUILD_GATEWAY_STATIC_API_KEYS` every request gets `401`. |
| `BUILD_GATEWAY_STATIC_API_KEYS` | (empty) | More keys, one per line or separated by `;`: `key=workspace:user:plan`. |
| `BUILD_GATEWAY_STATIC_WORKSPACE` | `default-workspace` | Workspace id bound to `BUILD_GATEWAY_STATIC_API_KEY`. |
| `BUILD_GATEWAY_STATIC_PLAN` | `free` | Plan tier (`free` / `pro` / `enterprise`) bound to the static key. |
| `BUILD_GATEWAY_S3_ENDPOINT`, `_REGION`, `_BUCKET`, `_PATH_STYLE`, `_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY`, `_CA_FILE` | (empty), path style `true` | The object store. |
| `OBJECT_STORAGE_BINDING_DIR` | (empty) | The same as a folder of the platform's object-storage contract v1. |
| `BUILD_GATEWAY_SECRETS_KEY` | (empty) | At least 32 random characters. Without it builds with secrets are refused. |
| `BUILD_GATEWAY_MAX_SOURCE_MB`, `BUILD_GATEWAY_MAX_RESULT_MB` | `300`, `500` | Largest source and largest result. |
| `BUILD_GATEWAY_MAX_BUILD_MB`, `BUILD_GATEWAY_MAX_BUILD_FILES` | `1000`, `50` | The results of one build together. |
| `BUILD_GATEWAY_MAX_CUSTOMER_MB`, `BUILD_GATEWAY_MAX_STORED_MB` | `2500`, `5000` | What is kept for one customer, and for all together. The second is below the quota of the bucket. |
| `BUILD_GATEWAY_MAX_OPEN_BUILDS`, `BUILD_GATEWAY_MAX_LOG_READERS`, `BUILD_GATEWAY_MAX_LIST` | `20`, `20`, `100` | Builds of a customer that have not ended, their connections that follow a log or wait for a build, builds in one list. |
| `BUILD_GATEWAY_MAX_CUSTOMER_APPS_MB`, `BUILD_GATEWAY_MAX_STORED_APPS_MB` | two fifths: `1000`, `2000` | The part of these two that apps from people's own devices may take. |
| `BUILD_GATEWAY_MAX_INSTALL_MB` | `1000` | The files for the phones of one customer together. A fiftieth of `BUILD_GATEWAY_MAX_STORED_MB` each customer has for sure. |
| `BUILD_GATEWAY_INSTALL_BASE_URL` | `https://iogrid.org` | The host in the links for phones, `https://<host>` and nothing more. Its page is the only one that may read the answers to `/v1/install-links/lookup` and `/download`. |
| `BUILD_GATEWAY_PUBLIC_BASE_URL` | `https://build.iogrid.org` | This service as a phone reaches it, `https://<host>` and nothing more. It stands in front of the addresses from which an Android phone fetches its app; the page takes only one at its own `IOGRID_BUILD_URL`. |
| `BUILD_GATEWAY_RETENTION_DAYS` | `3` | How long results and logs are kept, and a signed app that no link needs. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | — | Standard OTel envvar for trace export. |

## Internal architecture

```
+-------------------+      +----------------+      +------------------+
|  HTTP handlers    | ---> | builds.Service | ---> | workloadclient   |
|  internal/server  |      |                |      | (workloads-svc)  |
+-------------------+      +----------------+      +------------------+
        |                          |                       |
        |                          v                       v
        |                  +---------------+      +-------------------+
        |                  |  store.Store  |      |  webhook.Dispatcher|
        |                  |   (Postgres)  |      |  (HMAC-signed)    |
        |                  +---------------+      +-------------------+
        |                          |                       |
        v                          v                       v
+-------------------+      +----------------+      +-------------------+
|  auth.Validator   |      |  s3artifact    |      |  metering.Emitter |
| (keys in settings)|      |     (S3)       |      |   (NATS subject)  |
+-------------------+      +----------------+      +-------------------+
```

Every collaborator is an interface so handlers can be unit-tested against in-memory fakes (`store.InMemory`, `workloadclient.InMemory`, `s3artifact.InMemory`, `webhook.Recorder`, `metering.InMemory`). The cmd entrypoint wires production implementations once the corresponding peer services are reachable.

### Why webhooks are best-effort

The async webhook dispatcher uses a bounded in-memory queue + bounded retry (5 attempts, exponential backoff). When the queue is full or all retries fail we drop the event and increment a Prometheus counter. The customer-facing contract is "poll `GET /v1/builds/{id}` for ground truth; webhooks are a notification optimisation". This matches Stripe's and GitHub's stance.

## Local development

```bash
cd coordinator/services/build-gateway
go test ./...                         # unit + handler tests
go run ./cmd/build-gateway            # boots on :8080
```

Smoke test with a static key:

```bash
export BUILD_GATEWAY_STATIC_API_KEY=dev-key
export BUILD_GATEWAY_STATIC_PLAN=pro
go run ./cmd/build-gateway &
curl -sS http://localhost:8080/v1/xcode-versions | jq
curl -sS -X POST http://localhost:8080/v1/builds \
  -H 'Authorization: Bearer dev-key' \
  -H 'Content-Type: application/json' \
  --data '{"git_url":"https://github.com/example/ios-app.git","git_ref":"main","build_command":"xcodebuild"}'
```

## Tests

Three test layers:

- **Unit (`internal/builds`)** — exercises the Service against in-memory fakes; covers submit validation, lifecycle transitions, terminal-stickiness, artifact upload, webhook emission, metering, and tenancy.
- **Handler (`internal/server`)** — boots a real `httptest.Server` with the full chi mux and walks every endpoint with realistic HTTP bodies. Covers auth, dispatch-token gating, SSE log replay, cross-tenant 404, and webhook secret redaction.

- **Integration** (`-tags=integration`) — the store on a real PostgreSQL and `internal/s3artifact` on a real S3 server (`scripts/with-s3.sh` starts SeaweedFS). `cmd/build-gateway` starts this program twice on both and brings an app from the end of its build to an iPhone. `coordinator/tests/builds` runs the whole way with the real programs: tool, services, and `iogridd` with a stand-in for Tart and macOS.

Run everything:

```bash
go test ./... -race -count=1                                        # in this folder
scripts/with-s3.sh scripts/go-integration.sh                        # in the repository's folder
```
