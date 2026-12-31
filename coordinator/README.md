# iogrid coordinator

Server-side Go microservices that run the iogrid mesh control plane. Each
service is a separate Go module sharing a single `go.work` workspace and a
common library of bootstrap helpers under `coordinator/shared/`.

## Layout

```
coordinator/
├── go.work                              # ties every module together
├── shared/                              # shared bootstrap library
│   ├── health/        — /healthz + /readyz registry
│   ├── log/           — slog/JSON setup
│   ├── otel/          — OpenTelemetry SDK init (OTLP/gRPC)
│   ├── db/            — pgx pool + goose migration runner
│   ├── settings/      — secrets from mounted files; first call of every main
│   ├── natsconn/      — NATS connection, with a credentials file when there is one
│   └── server/        — chi router + otelhttp + Prometheus + graceful shutdown
├── services/                            # one Go module per bounded context
│   ├── identity-svc/        Magic-link + Google OAuth (hidden until configured), JWT issuance
│   ├── providers-svc/       Provider registry, scheduling state, transparency feed
│   ├── workloads-svc/       Customer workload submission + dispatch + retry
│   ├── antiabuse-svc/       Pre-flight filtering + abuse detection (+ transparency-report CronJob)
│   ├── billing-svc/         API keys, metering, $GRID record of sessions + builds; Stripe top-up
│   ├── telemetry-svc/       Metric / log / trace ingestion + alerting
│   ├── gateway-bff/         BFF for the Next.js management plane
│   ├── proxy-gateway/       SOCKS5 / HTTP-CONNECT customer entrypoint
│   ├── build-gateway/       iOS-CI scheduling entrypoint (Mac providers + S3); links to demos
│   ├── demo-gateway/        WebSockets of a demo in the browser, between the visitor and the Mac
│   ├── payout-svc/          Sends the owners of Macs what they earned (test network); holds the paying key, nobody calls it
│   ├── image-roller/        CronJob: brings the images that main names into the cluster, and nothing else
│   ├── vpn-svc/             VPN session + peer config control plane (mobile consume-only)
│   └── vpn-gateway/         VPN data-plane entrypoint
└── charts/iogrid/                       # Helm chart for the coordinator services
    ├── Chart.yaml
    ├── values.yaml                      # one services.<name> block per microservice
    └── templates/
        ├── _helpers.tpl
        ├── serviceaccount.yaml
        ├── deployment.yaml
        ├── service.yaml
        ├── hpa.yaml                     # opt-in per service via autoscaling.enabled
        └── networkpolicy.yaml           # per service, from allowFrom and allowTo
```

## Per-service shape

Every microservice follows the same skeleton:

```
services/<svc>/
├── go.mod                          # uses replace -> ../../shared
├── Dockerfile                      # multi-stage, distroless final, CGO_ENABLED=0
├── cmd/<svc>/main.go               # entrypoint: log/otel/server wiring
└── internal/server/routes.go       # service-specific HTTP routes
```

`main.go` boots:

1. `log.Setup(serviceName)` — slog JSON logger to stdout.
   `settings.LoadOrExit(logger)` — secrets from mounted files, before anything
   reads a setting.
2. `otel.Setup(ctx, ...)` — OpenTelemetry SDK with OTLP/gRPC exporter (no-op
   when `OTEL_EXPORTER_OTLP_ENDPOINT` is unset).
3. `health.New().MarkReady()` — readiness latch.
4. `sharedserver.Run(...)` — chi router with `/healthz`, `/readyz`,
   `/metrics`, plus the service's own routes; `otelhttp` wrapping; graceful
   shutdown on `SIGINT` / `SIGTERM`. A body of more than 64 KB is answered with
   413 before the handler runs. A route that takes more, or a file or a stream
   that counts for itself, is named in `LargerBodies` of the service's
   `internal/server`.

## Environment variables

| Variable | Default | Purpose |
|----------|---------|---------|
| `LISTEN_ADDR` | `:8080` | HTTP bind address |
| `LOG_LEVEL` | `info` | slog level: `debug` / `info` / `warn` / `error` |
| `DEPLOY_ENV` | `dev` | populated into the OTel resource as `deployment.environment` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset | when set, traces are exported via OTLP/gRPC |
| `DATABASE_URL` | unset | libpq-style connection string consumed by `shared/db` |

Every secret can also come from a file (`X_FILE`, `DATABASE_BINDING_DIR`,
`REDIS_PASSWORD_FILE`, `NATS_CREDENTIALS_FILE`): [`docs/RUNBOOKS.md` §5](../docs/RUNBOOKS.md#secrets-as-files).

## Building locally

Each module is self-contained — pick one and run from inside it:

```
cd coordinator/services/identity-svc
go build ./...
go vet ./...
go test ./...
```

Container build (matches CI, for amd64 only):

```
docker buildx build \
  -f coordinator/services/identity-svc/Dockerfile \
  --platform linux/amd64 \
  --tag ghcr.io/iogrid/identity-svc:dev \
  .
```

CI publishes each image to **both** `ghcr.io/iogrid/<svc>` and the
in-cluster mirror `harbor.openova.io/iogrid/<svc>` so the cluster doesn't
depend on per-package ghcr ACLs (see
`docs/runbooks/2026-05-24-harbor-mirror-bypass.md`).

## Deploying with Helm

```
helm install iogrid coordinator/charts/iogrid \
  --namespace iogrid --create-namespace \
  --set imageRegistry=ghcr.io/iogrid \
  --set services.identity-svc.image.tag=<sha>
```

The chart's `values.yaml` carries `services.<name>` blocks for the nine
original microservices. HPA is opt-in per service via
`services.<name>.autoscaling.enabled=true`. NetworkPolicies are rendered
per service from its `allowFrom` and `allowTo`; `networkPolicy.peers` says
where the stores are and `networkPolicy.ingressNamespace` where the ingress
controller is.

> Deployment in prod does **not** go through this chart today. iogrid is
> **not Flux-wired** (its reference Kustomizations are suspended; reconciling
> them crashloops services and mutates the DB — see #636/#637). Live deploys
> are image-only: the CronJob `image-roller` brings the digests that `main`
> names ([how](../docs/operator/image-roller.md)). The plain K8s manifests live under `infra/k8s/base/<svc>/`.

## CI

`.github/workflows/coordinator-ci.yml` runs on any push touching
`coordinator/**`:

1. **go-quality** — golangci-lint + per-module `go vet`, `go test`,
   `go build`.
2. **docker** — matrix build of the images in `.github/images.yml` for amd64. On
   `main` only those are built that something changed for since the commit whose
   image the manifest names (`scripts/images-to-build.py`: the Dockerfile, the
   packages of the program, the workflow; in doubt, built). So the round after
   one that was cancelled or failed makes up for it. They are pushed to both
   `ghcr.io/iogrid/<svc>` and `harbor.openova.io/iogrid/<svc>` with the tags
   `sha-<full commit>`, `main` and `latest`, then the matching
   `infra/k8s/base/<svc>` manifest is rewritten with the fresh digest
   (`scripts/deploy-images.py`). A pull request builds all of them and pushes none.

The images can also be built on a machine of our own. With the repository variable
`IMAGES_BUILT_AT` set to `own`, `coordinator-ci`, `web-ci` and `admin-ci` build no image on
`main` and only name those that are to be built; with any other word, or without the
variable, they build them as above. The checks run in both cases. The digests of images from
our own machine come to `main` by one pull request for all of them, from a branch of the
newest `main`:

```bash
scripts/deploy-images.py < LIST.txt   # a line for each image: <service> <commit> <digest>
```

It makes a commit for each image, whose first line says which commit the image is from. The
next round reads that line, so keep these lines when you merge. The build of `web` needs two
arguments: `NEXT_PUBLIC_APPLE_TEAM_ID` and `IOGRID_COMMIT`, the full commit. Without them it
ends well and the image is wrong: links do not open the iPhone app.

`.github/workflows/coordinator-integration.yml` runs every test behind the
`integration` build tag against a real Postgres (`scripts/go-integration.sh`).
New ones are found automatically, and a skipped one fails the job. Only
`coordinator/tests/builds`, the whole way of an iOS build, has its own workflow
(`ios-builds-ci.yml`), because it also builds the daemon. It runs in parts, all at once: a new
case goes into the part that takes the least time.

A separate `.github/workflows/k8s-validate.yml` provides the off-prod
runtime-validation gate (it must be green in CI).
