# billing-svc

Bounded context: API keys, metering aggregation, the ledger of prepaid credit, the alarms for operators, the **$GRID** record of VPN sessions, Stripe top-up / subscription checkout, fiat off-ramp redirects, quarterly 1099 generation.

**It pays nothing out** and holds no key that could ([RUNBOOKS §1](../../../docs/RUNBOOKS.md#1-grid-who-pays-out)). Its callers are `gateway-bff`, `build-gateway`, `proxy-gateway` and `vpn-svc`; its network policy lets in nobody else (`infra/k8s/base/billing-svc/networkpolicy.yaml`).

$GRID amounts have **9 decimals** (never 6). See `docs/BUSINESS-STRATEGY.md` §4 (Currency model) and `docs/ARCHITECTURE.md` §"Coordinator" for placement.

## What's wired

| Subsystem | Status | File |
|-----------|--------|------|
| Credit per workspace, holds for iOS builds, limits, grants, refunds, freezing (`/v1/credit/…`, [ADR 0004](../../../docs/adr/0004-paying-for-builds.md)) | Wired; `build-gateway` reserves, asks and closes | `internal/ledger/ledger.go`, `internal/server/credit.go` |
| Alarms for operators (`/v1/alarms`), with a mail about each | Wired | `internal/ledger/alarm.go` |
| $GRID record of VPN sessions, split 85/15 (`/v1/grid/session-end`) | Wired; nobody pays from it. The rows of builds in `grid_build_settlement` are of older releases | `internal/grid/session_meter.go` |
| Stripe Checkout (customer subscriptions / top-up) | Production-ready | `internal/stripeapi/stripe.go` |
| Stripe Customer Portal | Production-ready | `internal/stripeapi/stripe.go` |
| Stripe webhook router (`checkout.session.completed`, `customer.subscription.*`, `invoice.payment_*`) | Production-ready | `internal/stripeapi/stripe.go` |
| NATS JetStream metering consumer | Production-ready | `internal/metering/metering.go` |
| Daily metering rollup (per workspace + per provider) | Production-ready | `internal/store/store.go` (`RollupDay`) |
| Quarterly 1099-NEC PDF | Production-ready | `internal/tax/tax.go` |
| Quarterly $GRID 1099-equivalent PDF | Production-ready | `internal/tax/tax.go` |

## What's stubbed (and why)

- **IRS-filed 1099 transmission**: The PDFs we generate are personal records. Actual IRS filing routes through TaxBandits / Track1099 from a CSV export.
- **Webhook idempotency on Stripe duplicates**: Stripe occasionally re-delivers; the `stripe_subscription_id` UNIQUE constraint dedupes subscription rows.

## Environment variables

| Variable | Required | Default | Notes |
|----------|----------|---------|-------|
| `LISTEN_ADDR` | no | `:8080` | chi listener |
| `DATABASE_URL` | **yes** | — | libpq DSN for billing-svc's logical database |
| `NATS_URL` | no | — | When empty, metering consumer is disabled. The service starts without NATS and consumes when it is there |
| `IOGRID_VPN_MONTH_SOLD` | no | `false` | A month of the VPN without a limit is sold (ADR 0004, section 10). Only where the free share is counted by what the computers measure |
| `IOGRID_SERVICE_TOKEN` | for the ledger | — | The token of the services. When empty, `/v1/credit` and `/v1/alarms` refuse everybody |
| `IOGRID_CREDIT_*` | no | as in `infra/k8s/base/billing-svc/configmap.yaml` | The limits of [RUNBOOKS §8](../../../docs/RUNBOOKS.md#8-credit-for-ios-builds-and-alarms). One that is no whole number above 0 stops the start |
| `IOGRID_ALARM_MAIL_TO`, `SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_STARTTLS` | no | —, —, `587`, —, —, —, `true` | Where a mail about each new alarm goes, and the server that sends it. Without them, or with a port that is none, an alarm stands on the first page of `admin` alone; the log says so |
| `IOGRID_ALARM_EVENT_WAITS` | no | `1h` | For how long an event may wait in NATS, tried again and again, before an alarm says so ([RUNBOOKS §9](../../../docs/RUNBOOKS.md#9-dead-letters)) |
| `STRIPE_SECRET_KEY` | no* | — | When empty, Stripe routes return 503 |
| `STRIPE_WEBHOOK_SECRET` | no* | — | Required for webhook signature validation |
| `STRIPE_PRICE_PAYG` | no* | — | Stripe Price id for the PAYG plan |
| `STRIPE_PRICE_STARTER` | no* | — | Stripe Price id for the Starter plan |
| `STRIPE_PRICE_GROWTH` | no* | — | Stripe Price id for the Growth plan |
| `STRIPE_PRICE_ENTERPRISE` | no* | — | Stripe Price id for Enterprise |
| `WEB_BASE_URL` | no | `https://app.iogrid.org` † | Used to construct return URLs |

\* Required only when running Stripe-touching code paths. The service degrades cleanly with 503 when a key is missing rather than crashing on boot.

† The `app.iogrid.org` subdomain has been **dropped** in favour of the `iogrid.org` apex (301-redirected). Set `WEB_BASE_URL=https://iogrid.org` in new environments; the compiled-in default still points at the old subdomain (code follow-up flagged in the PR).

## Stripe setup runbook

1. **Get keys.** In Stripe Dashboard → Developers → API keys, copy the *Secret key* into `STRIPE_SECRET_KEY` (use the `sk_test_…` key for non-prod environments).
2. **Create Prices.** Stripe Dashboard → Products → for each tier (PAYG / Starter / Growth / Enterprise) create a Product and a recurring Price, then set the corresponding `STRIPE_PRICE_*` env var.
3. **Webhook endpoint.** Stripe Dashboard → Developers → Webhooks → add endpoint `https://api.iogrid.org/billing/v1/stripe/webhook` and subscribe to:
   - `checkout.session.completed`
   - `customer.subscription.created`
   - `customer.subscription.updated`
   - `customer.subscription.deleted`
   - `invoice.payment_succeeded`
   - `invoice.payment_failed`
   Copy the signing secret into `STRIPE_WEBHOOK_SECRET`.
4. **Smoke test.** `curl -X POST https://api.iogrid.org/billing/v1/subscriptions/<ws-uuid>/checkout -d '{"tier":"STARTER","success_url":"https://iogrid.org/billing/ok","cancel_url":"https://iogrid.org/billing/no"}'` — expect a `checkout_url` Stripe Checkout link.

## Tests

```sh
# Unit tests (fast, no network)
go test ./...

# Integration tests (httptest-faked Stripe; tagged). The ones in internal/grid,
# internal/ledger, internal/store and internal/server wipe the Postgres 16 that
# DATABASE_URL points at and are skipped without one; -p 1 because they share it.
DATABASE_URL=postgres://… go test -tags integration -p 1 ./...
```

The Stripe handler unit tests use a `fakeBackend` implementing the `Backend` interface (no Stripe API calls). The PDF generator tests assert the resulting bytes carry the `%PDF-` magic header.

## Wire-up notes for ops

- Health probes: `/healthz` (liveness, always 200), `/readyz` (DB ping; 503 when Postgres is down).
- Metrics: Prometheus on `/metrics`, default-registry from `prometheus/client_golang`.
- OTLP traces: emitted via the shared `coordinator/shared/otel` package — set `OTEL_EXPORTER_OTLP_ENDPOINT` to e.g. `https://otel-collector.iogrid:4317`.
- Migrations: `internal/store/migrations/*.sql` is embedded into the binary. Run-up via `goose` (the shared `db.MigrateUp` helper) on first boot.
