# Runbooks

> **WHAT:** Operator how-tos for routine iogrid operations — status-page incident handling, secrets as files, etc.
> **AUTHORITY:** Canon for operator procedures. Per-incident playbooks (one-off historical incidents) live in [`runbooks/`](./runbooks/).
> **POINTER:** Architecture (the WHY) → [`ARCHITECTURE.md`](./ARCHITECTURE.md). Live verification ledger → [`ledger/TRUST.md`](./ledger/TRUST.md).

This document is the **canonical procedural catalog**. Each section is a self-contained runbook you can hand to a new operator.

---

## 1. $GRID: nothing pays out

No service pays out tokens or money, and none holds a key that could. `billing-svc` has no payout route, no daily loop and no `settlement-worker` any more. `GET /v1/grid/balance` always answers `503`, and the website shows "Balance temporarily unavailable".

What is still there:

| What | What it is for |
|---|---|
| `grid_settlement`, `grid_build_settlement` in the database `billing` | A record of VPN sessions and iOS builds. Nobody pays from it. Rows with `settled_at` were paid in test tokens before the removal |
| `grid_payout_attempt`, `grid_payout_attempt_row`, `solana_payout`, `solana_burn`, `payout_account`, `payout`, `solana_reader`, `grid_devnet_faucet_log` | What was paid before. No code reads them |
| `infra/k8s/base/solana-validator` and the Secret `iogrid-solana-payout` | The test chain and its token ([runbook](./runbooks/2026-05-24-solana-local-validator.md)); the chain's own set-up Job makes the Secret. No service may mount it: `scripts/check-public-routes.py` fails when one does |
| `GRID_TOKEN_MINT_ADDRESS` and `SOLANA_RPC_URL` of `vpn-svc` | The escrow check reads a customer's token balance. Off while the mint is not set |

### 1.1 Bringing the removal to a running system

A merge does not do it. The image reroll changes images only, so the worker keeps its old image with the payout program in it, and both Deployments keep the key.

**1. The worker, at once.** It waits for nothing: no other service calls it.

```bash
kubectl -n iogrid delete deployment/settlement-worker service/settlement-worker --ignore-not-found
```

**2. `billing-svc` without the key, and who may call it.** After the reroll has brought its new image. Read the difference first: the image must not be in it.

```bash
kubectl kustomize infra/k8s/overlays/prod | yq '
  select((.kind == "ConfigMap" and .metadata.name == "billing-svc-config")
      or (.kind == "Deployment" and .metadata.name == "billing-svc")
      or (.kind == "NetworkPolicy" and .metadata.name == "billing-svc-allow"))' > /dev/shm/billing.yaml
kubectl diff -f /dev/shm/billing.yaml
kubectl apply -f /dev/shm/billing.yaml
kubectl -n iogrid rollout status deploy/billing-svc --timeout=2m
```

**3. What must be seen afterwards.**

```bash
# "0 wrong": no workload can pay out, only its callers get into billing-svc, every
# way in from outside has the middleware from-outside (infra/k8s/traefik), no public
# path is missing or too many. A value set by hand survives an apply; then this
# names the Deployment.
kubectl -n iogrid get ingressroute,ingressroutetcp,ingress,middleware,deployment,statefulset,networkpolicy -o yaml > /dev/shm/live.yaml
python3 scripts/check-public-routes.py /dev/shm/live.yaml

# The routes.
kubectl -n iogrid port-forward deploy/billing-svc 18080:8080 &
curl -s -o /dev/null -w '%{http_code}\n' localhost:18080/v1/solana/wallet    # 404
curl -s -o /dev/null -w '%{http_code}\n' localhost:18080/v1/grid/balance     # 503

# From a pod that may not call it: "closed". Take one that may go anywhere itself
# (web and admin may not, they say "closed" also when billing-svc is open), and
# show that with a service that is open.
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- timeout 5 bash -c '</dev/tcp/gateway-bff/8080' && echo open || echo closed    # open
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- timeout 5 bash -c '</dev/tcp/billing-svc/8080' && echo open || echo closed    # closed

# A caller still gets in: gateway-bff passes this on and returns the answer of
# billing-svc: 503 "offramp disabled". 502 = it is shut out.
curl -s -w '\n%{http_code}\n' -X POST https://api.iogrid.org/api/v1/webhooks/offramp/none
```

A new caller of `billing-svc` must be added to `infra/k8s/base/billing-svc/networkpolicy.yaml`, or it gets no connection. The chart (`allowFrom`) and `scripts/check-public-routes.py` have the same list; CI fails when they differ.

---

## 2. Status page operator runbook

> Source: previously `docs/RUNBOOK_STATUS.md` (merged here on 2026-05-21).

The public status page lives at **status.iogrid.org** (served by the web app's `/status/` route). Its data plane is the **telemetry-svc** microservice running in the iogrid coordinator namespace. This runbook explains how to operate it during an outage.

> If you're reading this on the bastion and you need to act fast — the four commands you most likely want are in the [TL;DR cheat sheet](#27-tldr) at the bottom.

### 2.1 Architecture (one page)

```
  ┌─────────────────────┐                       ┌──────────────────────┐
  │ status.iogrid.org   │   GET /status/posture │ telemetry-svc        │
  │ (web app /status)   │ ────────────────────▶ │  /status             │
  │                     │                       │  /status/posture     │
  │  ↻ every 60s        │   GET /status/uptime  │  /status/uptime      │
  └─────────────────────┘ ◀──────────────────── │  /status/subscribe   │
                          POST /status/subscribe│  /status/incidents   │
                                                 └──────────┬───────────┘
                                                            │ pgx
                                                            ▼
                                                   ┌──────────────────┐
                                                   │  CNPG Postgres   │
                                                   │  incidents/      │
                                                   │  subscriptions/  │
                                                   │  uptime_samples  │
                                                   └──────────────────┘
```

- Public reads (`/status`, `/status/posture`, `/status/uptime`) are unauthenticated, world-readable, cached at 30s.
- Mutations (`POST /status/incidents`, `POST /status/incidents/{id}/updates`) require `Authorization: Bearer $ADMIN_TOKEN` — the shared admin token lives in `Secret/telemetry-svc-admin` in the `iogrid` namespace.
- `POST /status/subscribe` is public but rate-limited per-IP (60 req / minute).

### 2.2 During an outage: manually create an incident

```bash
# 1. Resolve the admin endpoint. From the bastion, telemetry-svc is
#    reachable through the in-cluster service:
ADMIN=$(kubectl -n iogrid get secret telemetry-svc-admin \
  -o jsonpath='{.data.token}' | base64 -d)

# 2. Open a port-forward — avoids exposing the admin path on the public ingress.
kubectl -n iogrid port-forward svc/telemetry-svc 8088:80 &
PF_PID=$!
trap "kill $PF_PID" EXIT

# 3. POST the incident.
curl -sS -X POST http://localhost:8088/status/incidents \
  -H "Authorization: Bearer $ADMIN" \
  -H "Content-Type: application/json" \
  -d '{
    "title": "Regional proxy-gateway outage (eu-central-1)",
    "body":  "We are investigating elevated 5xx on the bandwidth proxy in eu-central-1. Other regions unaffected.",
    "status": "investigating",
    "impact": "critical",
    "affected_services": ["proxy-gateway"]
  }' | jq .
```

Within ~30 seconds the public status page will show the new headline banner ("Major outage") and the incident card.

### 2.3 Posting an update

```bash
INCIDENT_ID=<paste id from previous response>

curl -sS -X POST http://localhost:8088/status/incidents/${INCIDENT_ID}/updates \
  -H "Authorization: Bearer $ADMIN" \
  -H "Content-Type: application/json" \
  -d '{
    "status": "identified",
    "body": "Root cause: upstream Hetzner Network outage in eu-central-1. Rerouting traffic via eu-west-1 / us-east-1."
  }' | jq .
```

Status transition rules:

| From → To        | What changes |
|------------------|--------------|
| `investigating → identified` | Headline stays the same; update appears |
| `identified → monitoring`    | Headline stays the same; status pill updates |
| `monitoring → resolved`      | `resolved_at` stamped; banner colour recovers if no other active incident |

The same endpoint handles "manual rollback" — POST a `resolved` update with a brief postmortem line.

### 2.4 Triggering an uptime backfill

The 90-day heatmap is fed by a synthetic worker that records ONE `(service, day)` row per day at UTC midnight. If the worker missed a day (Pod crashloop, mothership query disruption), backfill manually:

```bash
kubectl -n iogrid exec -it cnpg-iogrid-1 -- psql -U telemetry telemetry

-- Insert / overwrite one day:
INSERT INTO uptime_samples (service, day, state, sli_pct)
VALUES ('proxy-gateway', '2026-05-15', 'down', 87.40)
ON CONFLICT (service, day) DO UPDATE
  SET state = EXCLUDED.state, sli_pct = EXCLUDED.sli_pct;
```

Or query Mimir directly and replay:

```bash
for d in $(seq 0 6); do
  DAY=$(date -d "${d} days ago" +%Y-%m-%d)
  for SVC in proxy-gateway build-gateway identity-svc workloads-svc billing-svc vpn-gateway; do
    SLI=$(curl -fsS "${MIMIR_URL}/api/v1/query?query=slo:availability:30d{service=\"${SVC}\"}" \
      -H "X-Scope-OrgID: iogrid" -u "${MIMIR_BASIC_AUTH}" | jq -r '.data.result[0].value[1]')
    STATE=op
    awk -v s="$SLI" 'BEGIN { exit !(s+0 < 0.99) }' && STATE=deg
    awk -v s="$SLI" 'BEGIN { exit !(s+0 < 0.95) }' && STATE=down
    psql ... -c "INSERT INTO uptime_samples VALUES ('${SVC}','${DAY}','${STATE}',${SLI}*100)
                 ON CONFLICT (service, day) DO UPDATE
                 SET state=EXCLUDED.state, sli_pct=EXCLUDED.sli_pct;"
  done
done
```

For a planned-maintenance window, record the day as `maint` instead (renders blue on the heatmap, doesn't penalise the rolling uptime percentage):

```sql
INSERT INTO uptime_samples (service, day, state, sli_pct)
VALUES ('build-gateway', '2026-05-20', 'maint', 100)
ON CONFLICT (service, day) DO UPDATE
  SET state = EXCLUDED.state;
```

### 2.5 Subscription routing

The `/status/subscribe` endpoint inserts a row into `status_subscriptions`. It does NOT itself send an email — a separate notification worker reads the table and fans out via the Stalwart SMTP running on `mail.openova.io`.

To view current subscribers:

```sql
SELECT email, verified, created_at, services_filter
FROM status_subscriptions
WHERE unsubscribed_at IS NULL
ORDER BY created_at DESC
LIMIT 50;
```

To unsubscribe someone manually (GDPR / opt-out request):

```sql
UPDATE status_subscriptions
SET unsubscribed_at = now()
WHERE LOWER(email) = LOWER('user@example.com');
```

To re-trigger the verification email for an unverified subscriber:

```sql
UPDATE status_subscriptions
SET verify_token = gen_random_uuid()::text, created_at = now()
WHERE LOWER(email) = LOWER('user@example.com') AND verified = false;
```

### 2.6 When the status page itself is broken

The web app's `/status/` route ships a baseline "all systems operational" frame compiled from a bundled `incidents-static.json`. If `/status/posture` is unreachable, the page falls back to that frame and shows a "stale data" pill.

If the page itself is broken (white screen) — verify:

```bash
# 1. The static-export artifact exists.
curl -fsS https://status.iogrid.org/ | head -30

# 2. CORS allow-origin is set on telemetry-svc.
curl -i https://api.iogrid.org/status/posture | grep -i 'access-control'

# 3. The marketing-ci workflow's last run is green.
gh run list --workflow=marketing-ci -L 5
```

If `/status/posture` is reachable but returns stale data, look at the incident store backend:

```bash
kubectl -n iogrid logs deploy/telemetry-svc | grep -i incident
# Should see: "incident store wired (postgres)" — if you see
# "incident store wired (in-memory)" the DATABASE_URL Secret was not
# mounted, fix the SealedSecret first.
```

### 2.7 TL;DR

```bash
# Create incident (during outage):
curl -X POST http://localhost:8088/status/incidents \
  -H "Authorization: Bearer $ADMIN" \
  -H "Content-Type: application/json" \
  -d '{"title":"X","impact":"major","affected_services":["proxy-gateway"]}'

# Post update:
curl -X POST http://localhost:8088/status/incidents/$ID/updates \
  -H "Authorization: Bearer $ADMIN" \
  -d '{"status":"monitoring","body":"Mitigation deployed."}'

# Resolve:
curl -X POST http://localhost:8088/status/incidents/$ID/updates \
  -H "Authorization: Bearer $ADMIN" \
  -d '{"status":"resolved","body":"Service fully restored."}'

# Subscribe routing check:
psql -c "SELECT count(*) FROM status_subscriptions WHERE verified AND unsubscribed_at IS NULL;"
```

---

## 3. providers-svc — dedupe legacy duplicate provider rows

> **Scope:** one-off SQL cleanup against the providers-svc Postgres
> database after the daemon hostname / re-pair-dedupe fix lands (Refs #327).
> All operations are **owner-scoped**; no row is deleted unless the same
> owner still has another row that the daemon will heartbeat into.

### 3.1 Background

Before the daemon shipped OS-hostname as `display_name` + the
coordinator deduped on (`owner_user_id`, `display_name`), every daemon
reinstall on the same machine inserted a NEW row in `providers` (fresh
UUID, fresh public key, fresh display_name like
`provider-a7a93576-…`). Operators saw two or more rows per host in
`/admin/providers` — Hatice's Mac appeared as both `Hatice's Mac`
(legacy, never re-heartbeated) and `provider-a7a93576-…` (the live row).

Today the key of the machine decides (#502, #859): the same key is the same
row, whatever the host name. A machine that lost its key, for example by
`iogridd uninstall`, becomes a new row and the old one stays silent. Rows that
stay silent need this cleanup.

### 3.2 Pre-flight (READ-ONLY)

Inventory the candidate duplicates first. Never run the DELETE without
seeing the rows you're about to remove.

```sql
-- Owners that have BOTH an auto-generated `provider-…` row AND a
-- human-named row. These are the dedupe candidates.
WITH dup_owners AS (
  SELECT owner_user_id
    FROM providers
   GROUP BY owner_user_id
  HAVING bool_or(display_name LIKE 'provider-%')
     AND bool_or(display_name NOT LIKE 'provider-%')
)
SELECT id, owner_user_id, display_name, registered_at, last_seen_at, is_primary
  FROM providers
 WHERE owner_user_id IN (SELECT owner_user_id FROM dup_owners)
 ORDER BY owner_user_id, registered_at;
```

For each owner, decide manually:
- The row with the human-friendly name + most recent `last_seen_at` is
  the keeper.
- The `provider-…` row with the stale `last_seen_at` is safe to drop.
- If BOTH look stale (no daemon connected for >24h), do nothing.

### 3.3 Cleanup (DESTRUCTIVE — paste into a transaction first)

```sql
BEGIN;

-- Safety-net: only delete silent `provider-<short-id>` rows whose owner
-- ALSO has at least one human-named row. A machine without a host name has
-- such a name too, so never delete one that still reports in.
DELETE FROM providers p
 WHERE p.display_name LIKE 'provider-%'
   AND p.is_primary = FALSE
   AND p.last_seen_at < now() - interval '24 hours'
   AND EXISTS (
     SELECT 1 FROM providers q
      WHERE q.owner_user_id = p.owner_user_id
        AND q.id <> p.id
        AND q.display_name NOT LIKE 'provider-%'
   );

-- Inspect the row-count. Commit only if it matches your pre-flight
-- inventory. ROLLBACK otherwise.
-- COMMIT;
-- ROLLBACK;
```

### 3.4 Audit-trail (POST-CLEANUP)

```sql
-- After commit, re-run §3.2 — the result set MUST be empty (or contain
-- only owners with two human-named rows that legitimately represent
-- two machines).

-- Confirm no row was wrongly dropped: per-owner row counts.
SELECT owner_user_id, COUNT(*) AS rows_remaining
  FROM providers
 GROUP BY owner_user_id
 ORDER BY rows_remaining DESC
 LIMIT 20;
```

### 3.5 Notes

- The cleanup is **not** automated as a migration. Per founder rule
  (auto-DELETE on schema-migration could lose evidence of fraud /
  anti-abuse cases), one-off cleanups stay manual.
- Two machines of one owner with the same host name are two rows; the second
  is called "name (2)".

---

## 4. iogrid.org DNS — Dynadot apply runbook

> **Trigger:** any time you edit `infra/dynadot/iogrid-org-records.json` (add a subdomain, change an IP, etc.). Merging the PR is **not** sufficient — Dynadot is not GitOps-reconciled and the script must be run manually after merge.

### 4.1 Why this exists

iogrid's authoritative DNS lives at Dynadot. Dynadot's `set_dns2` API requires the **full** desired record set in one call (anything not in the call is removed from the zone). The source of truth is `infra/dynadot/iogrid-org-records.json`; `scripts/dynadot-apply.sh` is the **only** supported writer. Never hand-edit the Dynadot web UI — drift will be silently overwritten on the next apply.

### 4.2 The trap that caused #410

PR #408 added `admin.iogrid.org` to:
- `infra/k8s/certificates/iogrid-org-cert.yaml` (cert SAN list)
- `infra/k8s/traefik/ingressroute-admin.yaml` (Traefik route)
- `infra/dynadot/iogrid-org-records.json` (DNS source of truth)

It did **not** run `scripts/dynadot-apply.sh --apply`. Flux reconciled the K8s manifests, cert-manager opened an ACME Order with `admin.iogrid.org` in the SAN list, Let's Encrypt's HTTP-01 self-check failed with `no valid A records found for admin.iogrid.org`, and the entire Order was marked `invalid`. The `iogrid-org-tls` Secret was never created, so Traefik's TLS handshake for `iogrid.org` fell back to its built-in self-signed default cert — for the apex, not just `admin`. One missing API call broke TLS on the apex.

**Lesson:** any PR that touches `infra/dynadot/*.json` MUST be followed by a manual apply from a mothership shell **before** the related cert/IngressRoute change can complete. Treat the JSON file as a desired-state record but execution is still manual until Dynadot is wrapped in a Crossplane provider.

### 4.3 Step-by-step apply

```bash
# 1. Dry-run from anywhere — prints the set_dns2 URL it would call,
#    redacts the API key. Sanity-check the subdomain list.
./scripts/dynadot-apply.sh

# 2. Apply via a mothership pod (the mothership Contabo IP is allowlisted
#    on Dynadot's API; the bastion is not — so the script kubectl-runs a
#    one-shot alpine pod which inherits the mothership node's outbound
#    IP). Reads creds from secret/dynadot-api-credentials in openova-system.
./scripts/dynadot-apply.sh --apply

# 3. Verify globally (dig against 1.1.1.1, fails fast on any missing /
#    drifted record — the verify block is now derived from the JSON so
#    new subdomains are exercised automatically).
./scripts/dynadot-apply.sh --verify
```

Authoritative-NS lag is typically <2 min, public-resolver TTL is 300s.

### 4.4 What to do if cert-manager has already failed an Order

cert-manager will **not** retry a failed Order automatically — Let's Encrypt rate-limits aggressively. After fixing the DNS, force a retry by deleting the failed CertificateRequest:

```bash
kubectl -n iogrid get certificaterequest                  # find the failed CR (READY=False)
kubectl -n iogrid delete certificaterequest <cr-name>     # cascades the failed Order + Challenges
# cert-manager re-creates the CR + Order + Challenges within ~10s
kubectl -n iogrid get certificate iogrid-org-tls -w       # watch READY flip to True
```

Verify the live TLS cert is now from Let's Encrypt R12 (not Traefik default):

```bash
echo Q | openssl s_client -connect iogrid.org:443 -servername iogrid.org 2>/dev/null | \
  openssl x509 -noout -issuer -subject -ext subjectAltName
# Expect: issuer=O=Let's Encrypt, CN=R12
```

If Traefik continues serving the self-signed cert after the Secret materialises, restart it:

```bash
kubectl -n kube-system rollout restart deploy/traefik
```

(Traefik watches Secrets via the K8s informer, so a restart is rarely needed — but it's the standard last resort if the new Secret arrived during a controller hiccup.)

---

## 5. Coordinator env-var contract — canonical names for cross-service config

> **Source:** issue #416 (env-var name drift fix). Authority: this section is the canonical reference for every coordinator service + the Next.js web that talks to it. Any new spelling must be added here in the same PR that introduces it.

### Why this exists

A coordinator service that reads `os.Getenv("FOO_URL")` and gets back the empty string will boot, log nothing, and silently POST to `""`. The CronJob alerting sees `exit 0` because the binary did "complete". Meanwhile every transparency report is dropped on the floor. This is exactly the dormant-bug guard smell called out in [`~/.claude/CLAUDE.md` §3 anti-pattern catalog (service-name-mismatch in env-var defaults)](https://github.com/openova-io/openova/blob/main/CLAUDE.md).

The cure is a **canonical name per logical config item**, documented here, and a **fail-fast at startup** in any service whose runtime correctness depends on a non-empty value.

### Canonical names

| Logical config | Canonical env var | Scope | Notes |
|---|---|---|---|
| gateway-bff base URL (server-side dial) | `IOGRID_GATEWAY_BFF_URL` | Next.js Route Handlers, coordinator services that publish through gateway-bff | Default in-cluster value: `http://gateway-bff.iogrid.svc.cluster.local:8080`. |
| gateway-bff base URL (browser bundle) | `NEXT_PUBLIC_GATEWAY_URL` | Browser-side `ApiClient` + the `/provide/audit` SSE feed only | Next.js requires the `NEXT_PUBLIC_` prefix to expose any env var to the browser bundle. This is the **only** legal browser-visible spelling — it is the browser-bundle mirror of `IOGRID_GATEWAY_BFF_URL`. Leave it unset in production so all `/api/v1/*` traffic stays same-origin (the BFF proxy bridges to gateway-bff). |
| Shared inter-service bearer token | `IOGRID_SERVICE_TOKEN` | Next.js Route Handlers, gateway-bff auth middleware, identity-svc auth middleware, antiabuse-svc transparency-report; providers-svc, workloads-svc, vpn-svc (refuse other services without it), build-gateway, proxy-gateway (send it) | Sealed-Secret material; same value mounted in every pod that calls another iogrid service with the `Authorization: Bearer <tok>` + `X-Iogrid-User-Id` shim. |
| identity-svc base URL (server-side dial) | `IOGRID_IDENTITY_SVC_URL` | `web`: every sign-in and the first workspace | Default in-cluster value: `http://identity-svc.iogrid.svc.cluster.local:8080`. |
| Public address of the website | `AUTH_URL` (old name `NEXTAUTH_URL`) | `web`: sign-in links, and the address in commands, `robots.txt` and the sitemap | Default `https://iogrid.org` for what the pages show. In `admin` it is admin's own address. |
| Public address of the website, for others | `IOGRID_SITE_URL` | `admin`: the link on its sign-in page | Default `https://iogrid.org`. |
| Public address of the API | `IOGRID_API_URL` | `web`: the status page, and the server in the install command of `/onboard` and `/install` when it is not the default | Default `https://api.iogrid.org`. |
| Public address of the proxy | `PROXY_ENDPOINT` | `web`: host and port in the commands of `/proxy`; `gateway-bff`: the same in the answer to a new customer | Default `proxy.iogrid.org:443`. Empty: this installation has no proxy, and the page says so. |
| providers-svc base URL (server-side dial) | `IOGRID_PROVIDERS_RPC_URL` | `admin`: `/api/v1/providers/list` only | Default in-cluster value: `http://providers-svc.iogrid.svc.cluster.local:8080`. |
| Documentation site base URL | `IOGRID_DOCS_BASE_URL` | `telemetry-svc` (alert `runbook_url` annotations), `gateway-bff` (customer onboarding JSON response), every future operator-facing docs link | Default: `https://docs.iogrid.org`. Private Sovereigns set this to their mirrored docs site (e.g. `https://docs.mygrid.example`) so alert payloads + onboarding responses do not leak the public URL. Read via `coordinator/shared/config.RunbookURL(slug)` / `config.DocsURL(...)` — **never** with hand-rolled `fmt.Sprintf("https://docs.iogrid.org/…", …)`. Refs #418. **Caveat:** alert `runbook_url` values are baked into the committed `infra/k8s/base/telemetry-svc/prometheusrules.yaml` at chart-build time, NOT read by the live pod, so a private Sovereign must re-run the generator with the env var set: `cd coordinator/services/telemetry-svc && IOGRID_DOCS_BASE_URL=https://docs.mygrid.example go run -tags=genrules ./scripts/gen-prometheus-rules.go > ../../../infra/k8s/base/telemetry-svc/prometheusrules.yaml`. |

### Retired spellings (removed in #416)

| Pre-#416 spelling | Replace with | Where it was |
|---|---|---|
| `GATEWAY_BFF_URL` | `IOGRID_GATEWAY_BFF_URL` | antiabuse-svc transparency-report Go binary |
| `GATEWAY_BFF_TOKEN` | `IOGRID_SERVICE_TOKEN` | antiabuse-svc transparency-report Go binary + the CronJob env block |
| `IOGRID_BFF_SERVICE_TOKEN` | `IOGRID_SERVICE_TOKEN` | the web's former `/api/onboard/*` routes (removed) |

The transparency-report binary now **fails-fast at startup with exit 2** if `IOGRID_GATEWAY_BFF_URL` or `IOGRID_SERVICE_TOKEN` is empty (unless `-dry-run` is set). Exit 2 is distinct from exit 1 ("report generation failed at runtime") so the CronJob alert classifier can route "operator mis-wired the manifest" to the on-call ops channel rather than the generic transient-failure channel.

### Secrets as files

Every secret can come from a mounted file instead of an environment variable. The Go services do it in `coordinator/shared/settings`, `web` and `admin` in their `settings-from-files.cjs`.

| Setting | What it names | Instead of |
|---|---|---|
| `X_FILE`, for every secret `X` | A file with the value. The names are the list `fileForm` in `coordinator/shared/settings/settings.go`, and `names` in `settings-from-files.cjs`. | `X` |
| `DATABASE_BINDING_DIR` | A folder with the files `host`, `port`, `database`, `username`, `password`, `sslmode`, and `ca.crt` when `sslmode` is `verify-ca` or `verify-full` (the platform's postgres contract v1). Migrations use it too. | `DATABASE_URL`; in antiabuse-svc `AUDIT_POSTGRES_DSN` |
| `REDIS_PASSWORD_FILE` | A file with the password that goes with `REDIS_URL` | a password inside `REDIS_URL` |
| `NATS_CREDENTIALS_FILE` | The login that goes with `NATS_URL`, in one of two forms. A password: then `NATS_URL` names its user, `nats://product@<host>:4222` (a product's own `bp-nats-jetstream` on the platform). Or a NATS credentials file (`.creds`: user JWT and NKey seed). The service sees by itself which one it is. | a password or a login inside `NATS_URL` |

`JWT_PRIVATE_KEY_PATH`, `TLS_CERT_PATH` and `TLS_KEY_PATH` have always been files. Where a secret can only be one random text, set `JWT_SIGNING_SECRET_FILE` instead of the two JWT key files ([`runbooks/jwt-keypair-rotation.md`](./runbooks/jwt-keypair-rotation.md)).

- A plain variable works as before. When it is set together with its file, the service refuses to start and names both.
- A named file that is missing, unreadable or empty stops the service. The message names the setting, never the value or the path.
- One newline at the end of the file is removed, nothing else.
- The container's user must be able to read the files (`fsGroup`).
- A password inside an address (`DATABASE_URL`, `REDIS_URL`, `NATS_URL`, `SOLANA_RPC_URL`) must be percent-encoded: `/` is `%2F`, `,` is `%2C`. In a list of NATS servers, one with a login needs its scheme: `nats://user:…@host`. The database, NATS and Solana connections refuse an address with an `@` after the host, because that is what an unescaped password looks like. A database called `a@b` is written `a%40b`. With `DATABASE_BINDING_DIR`, `REDIS_PASSWORD_FILE` and `NATS_CREDENTIALS_FILE` the service does the encoding.
- The Go services blank these secrets out of their log as `[hidden]`, also inside an address in a library's error. A value shorter than 8 characters is not blanked out. A password that is that short, or an ordinary word such as `postgres`, is blanked out only inside its address.

**Changing a secret.** Replace the file. What happens next:

| Secret | Without a restart? |
|---|---|
| `password` in `DATABASE_BINDING_DIR` | Yes: every new connection reads it. Open connections stay open. |
| `NATS_CREDENTIALS_FILE` with a credentials file | Yes: every new connection reads it, and a refused one is tried again until the file has arrived. |
| Everything else, also a NATS password, the Valkey password and the other files of the database folder | No: read once at the start. Restart the workload. |

### The database and the mail server of web and admin

- **Tables.** Both make the tables of NextAuth when they start, and add a column or the unique index on `"user".email` when it is missing. Complete tables stay as they are, and a role that may not create tables is fine then. What cannot be added is named in the log, for example the index when two rows have the same address. A database that does not answer does not stop the start: the log says `nobody can sign in, the tables are not ready`, and it is tried again every 10 seconds.
- **TLS to PostgreSQL.** `sslmode` works as in libpq, from the address, `PGSSLMODE` or the file of `DATABASE_BINDING_DIR`: `disable`; `prefer` (the default, encrypted when the server offers it); `require` (encrypted, any certificate); `verify-ca` and `verify-full` (a certificate of `sslrootcert`, `PGSSLROOTCERT` or `ca.crt`; without one, of a public CA).
- **Mail.** Without `EMAIL_SERVER_USER` no login is sent. With it the server must offer STARTTLS, or no mail is sent: a login never travels unencrypted. Port 465 starts with TLS.

### Adding a new env var

Adding a new operator-facing env var to any coordinator service or to the Next.js web:

1. Pick a name with the `IOGRID_` prefix (or `NEXT_PUBLIC_` if it must reach the browser bundle).
2. Add a row to the canonical-names table above in the same PR.
3. Read it through a typed config struct in Go (`internal/config/config.go`) or a single helper in TS — never re-read with `os.Getenv` / `process.env` at multiple call sites with different default values.
4. If correctness depends on a non-empty value, fail-fast at startup. **No silent empty-string short-circuits.**
5. Add a sealed-Secret mount in `infra/k8s/base/<svc>/deployment.yaml` (or values block) using the canonical name.
6. If it is a secret, add it to `fileForm` or `names` (see "Secrets as files"). A test fails until it is there.

---

## 6. iOS builds — object store, keys, trusted Macs

What it is for and why: [`adr/0003-ios-build-delivery.md`](./adr/0003-ios-build-delivery.md). Without these settings `build-gateway` starts, and refuses the builds that need them.

### 6.1 Settings

| Setting | Service | What it is |
|---|---|---|
| `OBJECT_STORAGE_BINDING_DIR` | build-gateway | A folder with the files `endpoint`, `region`, `bucket`, `path-style`, `access-key-id`, `secret-access-key`, and `ca.crt` when the certificate is not publicly trusted (the platform's object-storage contract v1). |
| `BUILD_GATEWAY_S3_ENDPOINT` (with `http://` or `https://`), `_REGION`, `_BUCKET`, `_PATH_STYLE` (default `true`), `_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY`, `_CA_FILE` | build-gateway | The same, one by one, instead of the folder. The two keys also as `…_FILE`. |
| `BUILD_GATEWAY_SECRETS_KEY` | build-gateway | At least 32 random characters; customers' secrets are encrypted with it. All replicas have the same. After a change, builds with secrets that still wait end as `failed`, uncharged. |
| `BUILD_GATEWAY_RETENTION_DAYS` | build-gateway | How long results and logs are kept (3). |
| `BUILD_GATEWAY_MAX_…` | build-gateway | The limits in section 6.5. |
| `WORKLOADS_SVC_BUILDS_PER_MAC` | workloads-svc | Builds on one Mac at a time: 1 (default) or 2. |
| `BUILD_GATEWAY_INTERNAL_URL`, `BUILD_GATEWAY_DISPATCH_TOKEN` | workloads-svc | Address of `build-gateway` in the cluster, and the token that both services have. Without them no build is taken or handed to a Mac. |

An address without a bucket, or a bucket without an address, counts as no store: the log says `no object store set`, and which of the two there is. Address and bucket without keys stop the start.

The access key needs read, write, list and delete in this one bucket, nothing else. Give the bucket a rule that removes unfinished multipart uploads after a day.

**A customer's API key for builds** is made by hand until billing-svc does it: a long random text (`openssl rand -hex 32`) as one more line `key=workspace:user:plan` in `BUILD_GATEWAY_STATIC_API_KEYS` of build-gateway, then a restart. `user` is the customer's user id; without it nobody can be charged. The key goes to the customer on a private way, never into Git or an issue. A key of the VPN page is unknown there and gets `401 invalid_api_key`. The keys lie there in clear text. One is taken back by deleting its line and a restart. One with fewer than 24 characters is reported in the log at the start, by its workspace: replace it.

### 6.2 The edge

A source of 300 MB and a result of 500 MB pass the ingress as one request. Traefik 3 breaks a request off that takes longer than `entryPoints.websecure.transport.respondingTimeouts.readTimeout`, by default 60 seconds: set it to `3600s`. `0s` means no limit and is fine too. The services themselves end a transfer in which nothing moves for a minute, or that stays below 50 KB a second.

### 6.3 Order of an update

In this order builds wait in the queue from step 1 to step 4, and none is lost. Only in this order: a build that a new `build-gateway` hands to an old `workloads-svc` ends as `rejected`, and the customer has to submit it again. The job that rolls out new images does not keep the order, so nobody orders a build until all services are up.

1. `providers-svc`, then `workloads-svc`, which asks it whether a Mac is trusted.
2. `build-gateway`. A build that the old one took is handed over from here on.
3. The website, by hand like always: its image has the installer for the Macs. An older one sets up neither Tart nor Softnet, and every build waits then. Proof: `curl -fsSL https://iogrid.org/install/mac | grep -c Softnet` prints a number above 0.
4. The program on the Macs, 0.1.4 or newer: the install command with `IOGRID_IOS_RUNNER=tart`, without a code. One with an older program gets no builds, and `waiting_reason` says so to the customer. The Mac then makes its image, which takes an hour or more: `iogridd ios-image list` shows how far it is, and it gets no build before that. Without that variable an update leaves builds off, also on a Mac that built before with `ios_runner = "auto"`.
5. A release of the `iogrid` tool; copy its `SHA256SUMS` into `.github/actions/ios-build/tool`. Customers get the commit that has them, not an older one.

**The way back** is the images from before, in any order. The tables stay as they are: the old programs work with them. A build with an uploaded source waits until the new ones are back. Start the program on every Mac again afterwards: the old services hand builds out on a stream that it may not have opened again, and it does not see that from its side.

### 6.4 Mark a Mac as trusted

Only for a Mac that ioGrid runs itself, or whose owner has signed for it: its owner could read customers' code and signing keys. With the login of an administrator:

```bash
curl -sS -X PUT "https://api.iogrid.org/api/v1/admin/providers/$PROVIDER_ID/build-trust" \
  -H "Authorization: Bearer $ADMIN_JWT" -H 'Content-Type: application/json' \
  --data '{"trusted": true, "reason": "our own machine"}'
```

`"trusted": false` takes the mark away: the Mac gets no further build with private code or secrets, and one that it has not begun yet is taken back. A build that already runs there goes on; cancel it if it must stop. The owner of the Mac sees the change with its reason in the audit log. A Mac that is paired again with a new key has to be marked again. So has one that is paired with another account: that takes the mark from every older entry of the same machine, in the same step, and stands in their audit log. The mark goes to the id that the Mac has now.

### 6.5 Limits

One customer must not be able to fill the store or the memory for all others. The defaults fit one node, `build-gateway` with 512 MiB of memory and a bucket of 6 GiB. Each is a whole number above 0:

| Setting | Default | What it limits | Answer |
|---|---|---|---|
| `BUILD_GATEWAY_MAX_SOURCE_MB` | 300 | one source | `413 too_large` |
| `BUILD_GATEWAY_MAX_RESULT_MB` | 500 | one result | `413 too_large` |
| `BUILD_GATEWAY_MAX_BUILD_MB` | 1000 | the results of one build together | `413 too_large` |
| `BUILD_GATEWAY_MAX_BUILD_FILES` | 50 | their number; the program on the Mac returns no more than 50 | `413 too_large` |
| `BUILD_GATEWAY_MAX_CUSTOMER_MB` | 2500 | all sources and results that are kept for one customer | `413 too_much_stored` |
| `BUILD_GATEWAY_MAX_STORED_MB` | 5000 | the same for all customers together | `507 store_full` |
| `BUILD_GATEWAY_MAX_OPEN_BUILDS` | 20 | builds of one customer that have not ended | `429 too_many_builds` |
| `BUILD_GATEWAY_MAX_LOG_READERS` | 20 | connections of one customer that follow a log, on each replica | `429 too_many_log_readers` |
| `BUILD_GATEWAY_MAX_LIST` | 100 | builds in one answer of `GET /v1/builds` | a shorter list |

`build-gateway` counts in its database (table `build_gateway_files`) what the store holds and what is on its way there, and decides before a transfer begins. The quota of the bucket is only the last fence: MinIO measures it now and then, so several files can pass it at once. `BUILD_GATEWAY_MAX_STORED_MB` has to be below that quota, and the quota below the free space of the disk, above all where the database's backups are on the same disk. The disk itself needs an alarm of its own; nothing here watches it.

**The store fills up.** From 80 % on, `build-gateway` logs `the store for the files of builds is nearly full` with each new file. At the limit builds that return something are refused with `507`, and one whose result finds no room ends as `failed` and is not charged. What helps, in this order:

1. Who has how much: `SELECT workspace_id, count(*), sum(bytes) >> 20 AS mb FROM build_gateway_files GROUP BY 1 ORDER BY 3 DESC;`
2. A shorter `BUILD_GATEWAY_RETENTION_DAYS`, then a restart: what is older is deleted at once.
3. A larger bucket on a disk that has the space, then a larger `BUILD_GATEWAY_MAX_STORED_MB`.

Never delete objects in the bucket by hand: the count does not see it, and the build still lists the file.
