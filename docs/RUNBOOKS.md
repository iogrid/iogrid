# Runbooks

> **WHAT:** Operator how-tos for routine iogrid operations — status-page incident handling, secrets as files, etc.
> **AUTHORITY:** Canon for operator procedures. Per-incident playbooks (one-off historical incidents) live in [`runbooks/`](./runbooks/).
> **POINTER:** Architecture (the WHY) → [`ARCHITECTURE.md`](./ARCHITECTURE.md). Live verification ledger → [`ledger/TRUST.md`](./ledger/TRUST.md).

This document is the **canonical procedural catalog**. Each section is a self-contained runbook you can hand to a new operator.

---

## 1. $GRID: who pays out

Only `payout-svc` pays out: it sends the owners of Macs what they earned, in test GRID, with a key of its own in the Secret `payout-svc-key` ([section 10](#10-paying-the-owners-of-macs)). No other service holds a key that could, and none pays out money. `billing-svc` has no payout route, no daily loop and no `settlement-worker` any more. `GET /v1/grid/balance` is gone: what the website shows is the balance of the workspace in our own ledger.

What is still there:

| What | What it is for |
|---|---|
| `grid_settlement`, `grid_build_settlement` in the database `billing` | A record of VPN sessions, and of the iOS builds until builds drew from the prepaid balance ([section 8](#8-credit-for-ios-builds-and-alarms)). Nobody pays from it. Rows with `settled_at` were paid in test tokens before the removal |
| `grid_payout_attempt`, `grid_payout_attempt_row`, `solana_payout`, `solana_burn`, `payout_account`, `payout`, `solana_reader`, `grid_devnet_faucet_log` | What was paid before. No code reads them |
| `infra/k8s/base/solana-validator` and the Secret `iogrid-solana-payout` | The test chain and its token ([runbook](./runbooks/2026-05-24-solana-local-validator.md)); the chain's own set-up Job makes the Secret. No service may mount it: `scripts/check-public-routes.py` fails when one does |
| `GRID_TOKEN_MINT_ADDRESS` and `SOLANA_RPC_URL` of `vpn-svc` | The escrow check reads a customer's token balance. Off while the mint is not set |

### 1.1 Bringing the removal to a running system

The image reroll ([`image-roller`](./operator/image-roller.md)) changes images only, so these steps are done once by hand.

**1. The worker, at once.** It waits for nothing: no other service calls it.

```bash
kubectl -n iogrid delete deployment/settlement-worker service/settlement-worker --ignore-not-found
```

**2. `billing-svc` as the manifests have it, and who may call it.** After the reroll has brought its new image. Take the installation's own overlay ([section 6](#6-network-policies-one-at-a-time)): the one of this repository empties what the installation has filled in. Read the difference first: the image must not be in it.

```bash
kubectl kustomize ../installation | yq '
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
# Host names of your own are not in its list, so each counts as wrong. Put those of the list
# in their place first: sed -i 's/api\.example\.org/api.iogrid.org/g' /dev/shm/live.yaml
python3 scripts/check-public-routes.py /dev/shm/live.yaml

# The routes.
kubectl -n iogrid port-forward deploy/billing-svc 18080:8080 &
curl -s -o /dev/null -w '%{http_code}\n' localhost:18080/v1/solana/wallet    # 404
curl -s -o /dev/null -w '%{http_code}\n' localhost:18080/v1/grid/balance     # 404

# Who gets in: section 6, steps 2 and 3, with billing-svc.

# A caller still gets in: gateway-bff passes this on and returns the answer of
# billing-svc: 503 "offramp disabled". 502 = it is shut out.
curl -s -w '\n%{http_code}\n' -X POST https://api.iogrid.org/api/v1/webhooks/offramp/none
```

A new caller of `billing-svc` gets no connection until it is in the table and the policies ([`infra/k8s/README.md`](../infra/k8s/README.md#network-policies)); CI fails when they differ.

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
- `POST /status/subscribe` is public but rate-limited per-IP (60 req / minute; 300 for all callers together whose IP the edge does not pass on).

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
`/admin/providers` — one Mac appeared as both `Sam's Mac`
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
  is called "name (2)". A machine that was set up again keeps its row where the
  mark of its hardware says that it is the same, and else its owner is asked
  ([ARCHITECTURE 11.1](ARCHITECTURE.md#111-add-a-machine)). Do not merge two
  rows by hand.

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
| Shared inter-service bearer token | `IOGRID_SERVICE_TOKEN` | Next.js Route Handlers, gateway-bff auth middleware, identity-svc auth middleware, antiabuse-svc transparency-report; providers-svc, workloads-svc, vpn-svc, billing-svc for its ledger (refuse other services without it), build-gateway, proxy-gateway (send it) | Sealed-Secret material; same value mounted in every pod that calls another iogrid service with the `Authorization: Bearer <tok>` + `X-Iogrid-User-Id` shim. |
| identity-svc base URL (server-side dial) | `IOGRID_IDENTITY_SVC_URL` | `web`: every sign-in, each mail with a sign-in link or a code and the first workspace; `admin`: each mail with a sign-in link or a code | Default in-cluster value: `http://identity-svc.iogrid.svc.cluster.local:8080`. |
| Whether ioGrid is closed | `IOGRID_PRIVATE_BETA` | `identity-svc` (the lock), `web` | `true`: only invited addresses sign in ([Closed website](#closed-website)). The same in both. `identity-svc` does not start with a word that is neither true nor false; `web` takes such a word for closed. |
| The login of the website at the mail server | `EMAIL_SERVER_USER`, `EMAIL_SERVER_PASSWORD` | `web` | Only for sign-in links, so only where there are no [sign-in codes](#sign-in-codes). In the optional Secret `web-secrets`. `EMAIL_SERVER_HOST`, `EMAIL_SERVER_PORT` and `EMAIL_FROM` stand in `web-config`. Without a login a mail server that asks for one takes no sign-in link; [ready links](#closed-website) need no mail. |
| The service that mails sign-in codes and what people need to know | `IOGRID_NOTICE_URL`, `IOGRID_NOTICE_TOKEN_PATH` | `identity-svc` | [Sign-in codes](#sign-in-codes). `http(s)://<host>` of the platform's notification service; empty: there are no codes and no [mails that people need](#mails-that-people-need). The second is the file with the token of the pod for that service, by default `/var/run/secrets/notice/token`. |
| identity-svc base URL, in the coordinator | `IDENTITY_SVC_URL` | `gateway-bff`, `billing-svc`; `providers-svc` and `build-gateway`: where they tell what somebody [gets a mail about](#mails-that-people-need) | In the ConfigMap of each. Empty at the last two, or at `billing-svc`: the log says so and nothing is told. |
| Whether people get mails about what they need to know | `IOGRID_MAILS` | `identity-svc` | [Mails that people need](#mails-that-people-need). `true`: they leave through the service of `IOGRID_NOTICE_URL`. Everything else that is a word for false, or nothing: none is written and none is kept, but for those about a wallet and about alarms, which need no switch. |
| The commit that the website is from | `IOGRID_COMMIT` | `web`: the header `x-iogrid-commit` of `/healthz` | Nobody sets it: `web-ci.yml` puts it into the image. [`website-is-current.yml`](../.github/workflows/website-is-current.yml) asks the live website once a day how old it is, and is red when a change of `web/` has been on main for more than 24 hours and is not live. Then roll the website out. |
| Public address of the website | `AUTH_URL` (old name `NEXTAUTH_URL`) | `web`: sign-in links, and the address in commands, `robots.txt` and the sitemap; the script of the visitor count is loaded only when it is `https://iogrid.org` | Default `https://iogrid.org` for what the pages show. In `admin` it is admin's own address. |
| Public address of the website, for others | `IOGRID_SITE_URL` | `admin`: the link on its sign-in page; `identity-svc`: the button in its mails | Default `https://iogrid.org`. |
| Public address of the API | `IOGRID_API_URL` | `web`: the status page, and the server in the install command of `/onboard` and `/install` when it is not the default | Default `https://api.iogrid.org`. |
| Public address of the builds | `IOGRID_BUILD_URL` | `web`: where the page `/demo` starts a demo and connects to, and where `/install/b` and `/install/i` ask about their link; the only other address that the content policy of these pages allows | Default `https://build.iogrid.org`. The address of the website has to be in `DEMO_GATEWAY_ORIGINS` and `BUILD_GATEWAY_DEMO_PAGE_URL` (7.6). |
| Public address of the proxy | `PROXY_ENDPOINT` | `gateway-bff`: host and port in the answer to a new customer | Default `proxy.iogrid.org:443`. Empty: this installation has no proxy. |
| Parts with which a computer can earn today | `IOGRID_EARN_OPEN` | `gateway-bff`: what `GET /api/v1/earn/open` says to the application on a computer | Default empty: each part is "coming" there and has no switch. `programs` opens the programs of customers, for all computers and within a minute after the pod has started again; a comma between two words, no space. Taken out again, what somebody has on stays on. Open a part when customers can order it, and change the words of `/connect` on the website the same day. |
| Limits of the credit for iOS builds | `IOGRID_CREDIT_MINUTES_PER_DAY`, `IOGRID_CREDIT_OPEN_BUILDS`, `IOGRID_CREDIT_BUILDS_PER_HOUR`, `IOGRID_CREDIT_WORKSPACE_OPEN_BUILDS`, `IOGRID_CREDIT_GRANT_MAX`, `IOGRID_CREDIT_GRANTS_PER_DAY`, `IOGRID_CREDIT_VPN_STARTS_PER_DAY`, `IOGRID_CREDIT_BOOKED_PER_DAY` | `billing-svc` | [Section 8](#8-credit-for-ios-builds-and-alarms). The defaults are the values of `infra/k8s/base/billing-svc/configmap.yaml`. |
| Our token and our wallet on the chain | `GRID_TOKEN_MINT_ADDRESS`, `IOGRID_GRID_WALLET`, `SOLANA_RPC_URL` | `billing-svc` | With the first two, what an operator writes down is checked against the chain ([section 8.1](#81-money-that-came-to-our-wallet)). Neither: it is not. Only one, or a wrong one: it is not either, and the log says so at the start. The third is the node, by default the public one of the test network; `billing-svc` may leave the cluster only on port 443. |
| Address of the operators for alarms | `IOGRID_ALARM_MAIL_TO` | `identity-svc` | One of the [mails that people need](#mails-that-people-need), whatever `IOGRID_MAILS` says. Empty, or no address: no mail, the alarm stands on `Today` of `admin` alone. |
| Address of Ping, the payment service | `IOGRID_PING_URL` | `billing-svc` | Empty: tokens cannot be bought here ([section 8.2](#82-buying-credit-through-ping)). |
| Wallet that receives what is paid through Ping | `IOGRID_PING_WALLET` | `billing-svc` | Its public address. A payment to any other one is cancelled. |
| Whether a test payment through Ping gives tokens | `IOGRID_PING_SIMULATED` | `billing-svc` | `true` on the test network only, anything else is no. `billing-svc` does not start with it and a main network in `SOLANA_RPC_URL`. |
| Folder with the files of Ping: `token`, and `events` where there still is one | `IOGRID_PING_DIR` | `billing-svc` | Default `/var/run/secrets/iogrid-ping`, from the Secret `iogrid-ping`. Only ever files, read at each use: they have no `X_FILE`. |
| Folder with what Google and Apple gave us for the sign-in | `IOGRID_SIGN_IN_DIR` | `web` | Default `/var/run/secrets/iogrid-sign-in`, from the Secrets `iogrid-google-sign-in` and `iogrid-apple-sign-in` ([below](#sign-in-with-google-and-apple)). Only ever files, read at each use: they have no `X_FILE`. |
| Who may type in what Google and Apple gave us | `IOGRID_SIGN_IN_SETUP_BY` | `web` | The user id of one person. Without it there is no such page ([below](#sign-in-with-google-and-apple)). |
| Folder with the tokens that show who this service is, one file per receiver, named like it | `IOGRID_WORKLOAD_DIR` | `web`, `admin`, `gateway-bff`, `build-gateway`, `workloads-svc`, antiabuse-svc transparency-report | Default `/var/run/secrets/iogrid-workload`. No secret to seal: a projected volume of the pod ([section 6.1](#61-which-service-calls)). Read for every call. Without a file the call goes on without, and one line an hour says so. |
| Service accounts that are not called like their service | `IOGRID_WORKLOAD_ACCOUNTS` | the five that check who calls: `billing-svc`, `identity-svc`, `gateway-bff`, `build-gateway`, `workloads-svc` | `web=shop-web admin=shop-admin`, all in the namespace of the receiver. Not needed with `infra/k8s`; the chart fills it in. |
| Folder with the pod's own account | `IOGRID_KUBERNETES_DIR` | the same five | Default `/var/run/secrets/kubernetes.io/serviceaccount`, where Kubernetes puts `ca.crt`, `token` and `namespace`. |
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
| `SETTINGS_FILES` | Many `X_FILE` in one variable, with a space or a new line between them: `AUTH_SECRET=/run/a IOGRID_SERVICE_TOKEN=/run/b`. Also `REDIS_PASSWORD=` and `NATS_CREDENTIALS=`. For a cluster whose policy refuses a variable that is named like a secret and has a plain value, which a path is too. A path cannot hold a blank. Each program knows only the settings that it reads itself, and an entry with another name stops it: `AUTH_SECRET` is only for `web` and `admin`, `REDIS_PASSWORD`, `NATS_CREDENTIALS` and `JWT_SIGNING_SECRET` only for Go services. | the `X_FILE` of the same settings |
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
| The two files of Ping, and those of Google and Apple | Yes: read at each use. |
| Everything else, also a NATS password, the Valkey password and the other files of the database folder | No: read once at the start. Restart the workload. |

### The database and the mail server of web and admin

- **Tables.** Both make the tables of NextAuth when they start, and add a column or the unique index on `"user".email` when it is missing. Complete tables stay as they are, and a role that may not create tables is fine then. What cannot be added is named in the log, for example the index when two rows have the same address. A database that does not answer does not stop the start: the log says `nobody can sign in, the tables are not ready`, and it is tried again every 10 seconds. Until the tables have been there once, `/readyz` answers 503, so a new version does not take over and the old one goes on; when no old one runs, the site waits for its database. The same while its login may not write the tables, or the database takes no changes, as a standby. After that it stays 200 while the process runs, also when the database is away for a moment: the pages that need none go on. `/healthz` never asks the database.
- **Its address.** Without `DATABASE_URL` or `DATABASE_BINDING_DIR` neither ever gets ready, and one line in the log says so. The manifests take `DATABASE_URL` from two Secrets that an installation makes by hand, `web-secrets` for `web` and `admin-db-secrets` for `admin`; the dev overlay brings both, with a database for each.
- **TLS to PostgreSQL.** `sslmode` works as in libpq, from the address, `PGSSLMODE` or the file of `DATABASE_BINDING_DIR`: `disable`; `prefer` (the default, encrypted when the server offers it); `require` (encrypted, any certificate); `verify-ca` and `verify-full` (a certificate of `sslrootcert`, `PGSSLROOTCERT` or `ca.crt`; without one, of a public CA).
- **Mail.** Without `EMAIL_SERVER_USER` no login is sent. With it the server must offer STARTTLS, or no mail is sent: a login never travels unencrypted. Port 465 starts with TLS.

**Somebody waits for a link at an address that is another spelling of a mailbox** (`name+tag@`, or dots in a Gmail name) and has no account yet: all such spellings of one mailbox share 3 links an hour. The address without tag and dots has 3 of its own, Google needs no mail where the page offers it, and an hour later the 3 are there again.

### Sign-in at the organization's own issuer

`web` and `admin` can sign people in at one OpenID Connect issuer of the installation, for example the Keycloak of the platform it runs on. Without these settings the sign-in page has no button for it.

| Setting | What it is |
|---|---|
| `IOGRID_OIDC_ISSUER` | The address of the issuer, exactly as it writes it itself: `https://<sign-in host>/realms/<realm>` for a Keycloak. Only https. |
| `IOGRID_OIDC_CLIENT_ID` | The id of the client that is registered there. One client can serve both apps. |
| `IOGRID_OIDC_CLIENT_SECRET` or `IOGRID_OIDC_CLIENT_SECRET_FILE` | Its secret. Read once at the start: restart the workload after a change. |
| `IOGRID_OIDC_NAME` | The text on the button. Default `Sign in with your organization`. |

- **All or none.** With only some of the first three the server refuses to start and names what is missing.
- **At the issuer** register a confidential client for the authorization code flow, with the scopes `openid profile email` and the return addresses `https://<website host>/api/auth/callback/organization` and `https://<console host>/api/auth/callback/organization`. `email` and `email_verified` must be in the ID token; at a Keycloak they are. Every address that the issuer names for the server must be https too, or nobody can sign in. The address of its sign-in page is not checked: look at it once, `authorization_endpoint` in `<issuer>/.well-known/openid-configuration`.
- **Whom this trusts.** This one issuer decides who owns an address, any address: who has it there, verified, gets the account that the address has here, also one that was made by a link by email or with Google, and also the console when the address is one of an administrator. So set only an issuer that you trust that far. An address without `email_verified: true` gets no account; the page says why. Two people with the same address there, which a Keycloak can be set to allow, are one account here.
- **The address is the person.** The name and the picture are kept with it, but neither the issuer's number of the person nor a token. So who gets a new address there starts here with a new, empty account: workspaces, keys and earnings stay with the old address, and whoever has that one next gets them.
- **Administrators** are still the addresses in `IOGRID_ADMIN_EMAILS`. Roles and groups of the issuer are not read. With Google only an address counts there whose mailbox Google runs: gmail.com or a company's at Google.
- **Sign-out** ends the session of iogrid, not the one at the issuer: the next press of the button can sign the same person in without a question. The other way round, who is locked out at the issuer keeps an open session of iogrid until it ends, 30 days after the sign-in. For the console take the address off the list; a new `AUTH_SECRET` ends every session.
- **Network.** The policies in `infra/k8s/base/web` and `infra/k8s/base/admin` do not let the two reach an issuer. The installation opens the way to it on port 443 for both, in its own overlay. The comparison of section 6 then names this rule as not in the table: that line is right and stays. An issuer with a certificate of a private CA also needs `NODE_EXTRA_CA_CERTS`.
- **Without a mail server** (`EMAIL_SERVER_HOST` is not set) the page has no field for a link by email. At `web` it has one for a [code](#sign-in-codes) where there are codes.
- **Closed website.** With `IOGRID_PRIVATE_BETA=true` only an [invited](#closed-website) address signs in, also on this way.
- **When it does not work** the page says that the sign-in did not work, after about 10 seconds when the issuer does not answer. The reason is in the log of the app, in the line with `[auth][error]`, with the issuer's own word for it, for example `invalid_scope` when the client has no scope `email`: never a token, a name or an address of a person.

### Sign-in with Google and Apple

`web` shows "Continue with Google" and "Continue with Apple", each while everything it needs is stored, and without a restart. None, or one that is not complete, means no button and nothing else. There are two ways to store it.

**1. The person who has it types it in.** Nobody else has it in his hands, and it needs one setting of `web`, his user id:

```bash
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres identity -Atc "SELECT DISTINCT user_id FROM identifiers WHERE verified AND email = '<his address>'"
kubectl -n iogrid set env deploy/web IOGRID_SIGN_IN_SETUP_BY=<his user id>     # restarts web
```

He signs in with a code or a link and opens `https://<website host>/account/sign-in-keys`. The page takes two values for Google, and the file and three names for Apple. It says what is wrong with them, and never shows one again.

- **Who.** For everybody else there is no such page (404), and for him too as soon as both are stored. It takes something only in the first five minutes after a sign-in with a mail.
- **Where.** In the table `sign_in_key` of the website's own database, which takes these two rows and no others. They are sealed with a key that is made from `AUTH_SECRET`: a copy of the database alone opens nothing. With another `AUTH_SECRET` they cannot be read, the log of `web` says so, and he types them in again.
- **A database user that may not create tables.** Then the page always says "try again in a few minutes", and the log of `web` has the reason. An operator makes the table before: `CREATE TABLE sign_in_key (name TEXT PRIMARY KEY CHECK (name IN ('google', 'apple')), sealed TEXT NOT NULL, stored_at TIMESTAMPTZ NOT NULL DEFAULT now())`, and gives that user SELECT, INSERT and UPDATE on it.
- **Something was wrong with it.** Until both are stored he can type one in again. After that: `DELETE FROM sign_in_key WHERE name = 'apple'` (or `'google'`) in that database. Its button is gone within a minute, and the page is there again.
- **Afterwards** take the setting away: `kubectl -n iogrid set env deploy/web IOGRID_SIGN_IN_SETUP_BY-`. What is stored stays.

**2. An operator stores it as Secrets**, one for each. `web` sees them as files, and they come before what was typed in.

| Secret | Its keys | Where they come from |
|---|---|---|
| `iogrid-google-sign-in` | `google-client-id`, `google-client-secret` | [Google Auth Platform](https://console.cloud.google.com/auth/clients), Clients: a client for a web application with the return address `https://<website host>/api/auth/callback/google`. Its JSON file can be downloaded once, when it is made. |
| `iogrid-apple-sign-in` | `apple-services-id`, `apple-team-id`, `apple-key-id`, `apple-key.p8` | [Apple Developer](https://developer.apple.com/account/resources), Identifiers and Keys: a Services ID with the domain `<website host>` and the return address `https://<website host>/api/auth/callback/apple`, grouped with the App ID of the iPhone app, and a key for Sign in with Apple. Its file `AuthKey_<key id>.p8` can be downloaded once. |

Where the two files are and `kubectl` works. Nothing is shown, and no secret stands on a command line:

```bash
umask 077
jq -j .web.client_id     client_secret_*.json > google-client-id
jq -j .web.client_secret client_secret_*.json > google-client-secret
kubectl -n iogrid create secret generic iogrid-google-sign-in --from-file=google-client-id --from-file=google-client-secret

key=$(ls AuthKey_*.p8); id=${key#AuthKey_}                     # one file; its name has the key id
kubectl -n iogrid create secret generic iogrid-apple-sign-in --from-file=apple-key.p8="$key" \
  --from-literal=apple-key-id="${id%.p8}" --from-literal=apple-team-id=<10 characters> --from-literal=apple-services-id=<identifier>

shred -u google-client-id google-client-secret client_secret_*.json "$key"
```

The proof, after a minute or two: `kubectl -n iogrid exec deploy/web -- ls /var/run/secrets/iogrid-sign-in` names six files, the page `/in` has both buttons, and somebody signs in with each. A new client at Google can take from five minutes to a few hours.

**On an installation that already runs**, once, before the keys: the image reroll brings no volume and no policy. On both ways the policy of `web` with its way out on 443, as [section 6](#6-network-policies-one-at-a-time) says. On the second one also the volume, which restarts `web` one time:

```bash
yq '.spec.template.spec as $p | {"spec": {"template": {"spec": {
    "containers": [{"name": "web", "volumeMounts": [$p.containers[0].volumeMounts[] | select(.name == "sign-in")]}],
    "volumes": [$p.volumes[] | select(.name == "sign-in")]}}}}' infra/k8s/base/web/deployment.yaml > /dev/shm/sign-in.yaml
kubectl -n iogrid patch deploy/web --patch-file /dev/shm/sign-in.yaml && kubectl -n iogrid rollout status deploy/web
```

- **Who somebody is.** The number that Google or Apple has for the person (`sub`), not the address, which may change. Somebody new with an address that Google or Apple calls verified gets the user who has already proven that address here. A second account of the same provider with an address of the first is refused: the page says to use another way.
- **Which accounts at Google.** Those whose mailbox Google runs: gmail.com, googlemail.com, or a company's (`hd` in the token). Of any other address Google knows who had it on the day the account was made, so the page asks that person to sign in with a mail ([ADR 0010](adr/0010-invited-only.md#whose-address-it-is-at-google-and-apple)).
- **An account that somebody removes** on `/you` stays removed: the next sign-in with it is refused, on the website and in the iPhone app. He cannot take that back himself. When he asks for it, in the database `identity`: `DELETE FROM removed_sign_ins WHERE user_id = '…'`, and then he signs in with it once.
- **The wallet for the earnings** can be changed in the first five minutes after a sign-in with a code or a link, not after one with Google or Apple. The page says so and offers it.
- **Closed website.** Only an [invited](#closed-website) address signs in, also here.
- **"Hide My Email".** Apple then gives us an address at `privaterelay.appleid.com`. While ioGrid is closed the page asks for the invited address instead. When it is open such a person has an account, but our mails reach nobody there until the address that we send from is registered: Apple Developer, Services, Sign in with Apple for Email Communication.
- **The key of Apple** is not sent anywhere. `web` signs a password with it that is good for five minutes, for each sign-in. Another key: make a second one at Apple, store it in the place of the first, sign in once, then revoke the first.
- **When it does not work** the page says so, after about 10 seconds when nobody answers. The reason is in the log of `web`, in the line with `[auth][error]`: `invalid_client` = the key, the key id, the team id or the Services ID do not belong together, `signature verification failed` = the token was not signed by them, a `TimeoutError` = the way out on 443 is closed. Never a token, a name or an address of a person.
- **The way back:** `kubectl -n iogrid delete secret iogrid-apple-sign-in` (or `iogrid-google-sign-in`), or the row in `sign_in_key` when it was typed in. The button is gone within a minute or two; who is signed in stays so, and gets back in with a code or a link at the same address. Only who hides his address at Apple does not get in again before the button is back.
- **The way back to an older image of `identity-svc`** needs one step before it. That one does not know Apple, so it would make a second user for everybody who has only that. Take what is stored for Apple away, then give each of them a row that it knows, and only then the image. It may run twice, and nothing has to be undone when the newer image comes back:

  ```bash
  kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres identity -c "
  INSERT INTO identifiers (user_id, kind, email, verified)
  SELECT user_id, 'magic_link', email, true FROM identifiers
  WHERE kind = 'apple' AND verified AND email IS NOT NULL
  ON CONFLICT DO NOTHING"
  ```

  The table `removed_sign_ins` stays, but the older one does not read it: an account at Google that somebody had removed joins him again when it is used.

### Sign-in codes

A platform with a notification service that knows the notice `sign-in-code` can mail six digits instead of a link ([ADR 0010](adr/0010-invited-only.md#signing-in-with-a-code)). `identity-svc` calls it and shows the token of its pod; no login for a mail server is needed. The installation adds three things to `identity-svc`, in its own overlay, because their values are its own:

```yaml
# Deployment: the token of the pod, for the audience that the notification service asks for
volumes:
  - name: notice
    projected:
      sources:
        - serviceAccountToken: {audience: <audience>, expirationSeconds: 600, path: token}
volumeMounts:
  - {name: notice, mountPath: /var/run/secrets/notice, readOnly: true}
env:
  - {name: IOGRID_NOTICE_URL, value: "http://<host of the service>:<port>"}
```

and in its network policy the way out to the pods of that service. The comparison of section 6 then names this rule as not in the table: that line is right and stays.

- **Whose words.** At first `identity-svc` asks for the notice `sign-in-code` of the service itself. A newer service refuses that one to a product, because a product has notices of its own there. Then `identity-svc` registers its own, `code`, and uses it from then on, by itself and within the same question. An `identity-svc` that does not know this yet mails no code once the service is new: so it is rolled out before. **From the update of the platform on no older `identity-svc` may come back**, not by hand and not by the image reroll, which puts the image before back by itself when a new one does not start: nobody could sign in with a code. Before the platform is updated, look whether the new one really runs. Its log says at each start `the notification service has the types of our mails` or `no mail that people need can leave yet`; an older one says neither.
- **It is on** when the log of `identity-svc` says `people can sign in at the website with a code by mail`. Within a minute `/in` asks for a code instead of a link. [Ready links](#closed-website) go on as before.
- **Try it without a mail:** ask for a code for an address that is not invited, while the installation is closed. `We sent a code to …` says that the service is there and knows this pod: it was asked before the answer. `This does not work just now` says that it does not, and the log of `identity-svc` has the reason in the line `a call failed`: `401` is the token, `no answer` the network policy or the address.
- **A person says that no code comes.** The page tells everybody the same. For an administrator who is not invited the log of `admin` says it. Look at `invited list`, then in the log for `a sign-in code was not sent`, which has the number of the mail and the word of the service. The spam folder is hers to look at. Five questions an hour for one mailbox are answered, without those whose code signed her in (twenty with them), and as many more in a browser where she has signed in before, a thousand codes an hour leave in all, and 30 questions an hour come from one internet address; whoever is over a limit reads that, and can use a ready link. For the last limit the log has the warning `a sign-in code is refused`. When a new code is no longer good after one wrong try, there were 25 wrong ones for that mailbox within a day: somebody else may be guessing. The next code works, typed right.
- **Way back:** `kubectl -n iogrid set env deploy/identity-svc IOGRID_NOTICE_URL-`. Within a minute the page asks for a link again, where a mail server is set. When that server wants a login, first put `EMAIL_SERVER_USER` and `EMAIL_SERVER_PASSWORD` into the Secret `web-secrets` and restart `web`: the manifest does not take them from `iogrid-smtp` any more, and without them no link leaves. The table `sign_in_codes` may stay; its rows are gone after a day.

### A team, and deleting an account

What it does and why stands in [ADR 0016](adr/0016-a-team-and-leaving.md). It has no switch: it is there with the images.

**The order.** One release has both migrations of `identity-svc`, `0013` (team, leaving) and `0014` (mails), and they run in this order when it starts. They only add, and a program from before runs on a database that has them.

1. The network policies, the ConfigMaps and the token volume of `build-gateway`. `providers-svc` and `build-gateway` get `IDENTITY_SVC_URL`; `billing-svc` has it.
2. `identity-svc`. In its database `SELECT max(version_id) FROM goose_db_version WHERE is_applied;` says 14.
3. `billing-svc`, `providers-svc`, `workloads-svc`, `build-gateway`, `telemetry-svc`, `vpn-svc`: each gets the calls by which it forgets somebody. `program-gateway` has the image of `build-gateway` and follows it, before or after: it refuses the keys of a closed workspace, and makes the table for that itself. `gateway-bff` looks only whether they are ready, not whether they know these calls, and an older one would stop a deletion in the middle until it is replaced. With the first release nothing is due for seven days, so there these may also come after `gateway-bff`.
4. `gateway-bff`. From here on whoever only looks changes nothing any more, `DELETE /api/v1/me` answers 410, and every two minutes it looks for accounts whose seven days are over.
5. `web` and `admin`.

**Before it:** the login of the website may delete in its own tables, or the row of somebody who is gone stays there and the log of `web` says so each hour:

```sql
SELECT has_table_privilege('<login of the website>', '"user"', 'DELETE'), has_table_privilege('<login of the website>', '"verificationToken"', 'DELETE');
```

And the accounts that were deleted with the call of before were only marked. This counts them; what they had is still there until somebody has looked at each:

```sql
SELECT count(*) FROM users u WHERE deleted_at IS NOT NULL
   AND EXISTS (SELECT 1 FROM identifiers i WHERE i.user_id = u.id)
   AND NOT EXISTS (SELECT 1 FROM leavings l WHERE l.user_id = u.id);
```

**What becomes of a deletion:** `SELECT user_id, ends_at, held, begun_at, erased_at, next_at FROM leavings ORDER BY next_at;` in the database of `identity-svc`. `held` is what stands in the way, and the person reads it on the page. A row with `begun_at` and no `erased_at` for longer than some minutes: the log of `gateway-bff` names the service that does not answer. It goes on by itself when that service is back. In the log of `build-gateway`, `runs are not over yet, or not charged` means that `workloads-svc`, `providers-svc` or `billing-svc` does not answer it; and `Programs have to be switched on for that` means that programs were switched off while some still ran: set `BUILD_GATEWAY_PROGRAMS=on` again until the row is gone. A row with `erased_at` goes ten minutes later.

**Somebody writes that they want to see their data, or that we erase it.** There is one month for the answer (GDPR, article 12). In the console look for their address under `People`, open their page, and write it down under "Requests about their data" with the day on which it came and how you know that it is them: only somebody who writes from the address of the account, or who has signed in, is that person. All requests stand under `People`, then `Requests about personal data`; one that waits is also on `Today`.

- **To see it:** "Make the file" asks every service. When one does not answer there is no file, and not half of one: try again. Save it to read, or as JSON, send it to the address of the account, and delete it from your computer. Then "It has ended", "They have their answer". The file is stored nowhere, and that it was made stands in the log.
- **To erase it:** "Delete the account" does what the person can do on the website: seven days, then the round above. It says what stands in the way, and asks when there is a balance. The person gets a mail at every address that they have proven, with the day and the page on which they keep the account. While the [mails](#mails-that-people-need) are off none leaves, and the console says so: write to them yourself. The request ends by itself when everything is erased, or when the person keeps the account.
- **It was the wrong account, or they want to stay:** "Keep the account", at the request, takes the deletion back within the seven days, and stands in the log. The request is open again: end it with a reason. What a person has set on the website only they take back.
- **A deletion on the website** is a request as well and stands in the same list, without a hand of ours.
- **An address without an account** has no page there. Under `People`, `Who asked` its wish can be deleted; news of the status page end with the link in each of these mails.

**Somebody writes that ioGrid was misused.** In the console: `Network`, then `Reports of misuse`, then "Write one down", with the day on which it came, about when it happened, and the address of the exit that they saw or the number of an order. An open report is also on `Today`, with its age.

- **Which computer it was, and who used it:** the page of the report shows the computers that had the address from an hour before to an hour after, and who was connected or had something running there. When more than one customer was there, nobody can say which of them it was: ioGrid does not keep what anybody visits, nor which connection had which port. After a month it does not know the customer of a VPN connection any more, nor which computer had an address that it no longer has. Addresses are written down since the version with migration 0019 of `providers-svc`; of the time before only the last one of each computer is known. When a proxy connection ended is written down since the version with migration 0014 of `workloads-svc`; for a time before that the page says that somebody can be missing.
- **What can be done:** the computer gets nothing new, or the balance of the customer is stopped, or their VPN. The first two end nothing that runs. A VPN that is stopped ends within two minutes, and they get no new connection, with the free share or a paid month alike. All three are let go on where they always are: on the page of the computer, on the page of the customer under `Network`, and on the page of the person under `People`, where the VPN is stopped by each number that they have. Whoever is stopped can read the reason, so never write there who told us.
- **Whom the stop of a VPN hits:** the person, where the person is known. The console stops their account and every workspace that they own, and says so before the click; whoever else works in these workspaces has no VPN there either, and reads only that it is stopped, not why. `vpn-svc` also refuses each key that a stopped person has made, for whatever workspace, so a new workspace or one of somebody else gets nobody round it. What still gets round it: a new account; another phone, or the app without the account, because there a customer is only the number of a phone; a key of which nobody knows who made it. A connection that they have opened with their key for the workspace of somebody else goes on until it connects anew. What goes over a computer of their own at home goes on always. When the console says that the account is not on its page, search for the address under `People` first and stop the VPN there.
- **One network takes one free share after the other:** `Network`, "Many new numbers from one network", "Stop them", for a day, a week or until somebody lifts it with "Let them come". A whole phone company or a school can stand behind one address, so look first how many there were and when. Whoever has a number already, a paid month or an account notices nothing; a new device reads that no new free share is open from its network. The address is kept as long as the stop, and the log says who did it, when, for how long and why, but not which network. A version of `vpn-svc` from before its migration 0020 does not know these stops.
- **Who stopped a VPN, when, why, and who let it go on** stays in `vpn_stops` of `vpn-svc` and stands on the page of the customer and of the person, also after it was let go on; the number of a phone goes from it 31 days after that. What administrators did, and whom a report of misuse had stopped, goes after a year. A version of `vpn-svc` from before this table does not know the stops: after a roll-back to one, everybody who was stopped can connect, and nothing says so.
- **An order of a court or of the police** is a matter for a lawyer before anything is answered.
- **Who told us** is forgotten 90 days after the end of the report, with their words, the exit and our notes. When they ask for it earlier: "Forget who told us" on the page of the report. With an account it also goes with the account.

**After a restore of the databases** the accounts that were deleted since that copy are there again, with name and address, and nothing notices it by itself. So, before people come in again:

1. Who were they? Their numbers stay in `identity-svc` for ever. Ask the database from before the restore, and when it cannot be read any more the newest copy that can: `SELECT id FROM users WHERE deleted_at > '<time of the restored copy>';`. For the hours after that newest copy, the log of `gateway-bff` has the line `an account that its owner deletes` with the `user_id`.
2. In the restored database of `identity-svc`, with these numbers:

```sql
INSERT INTO leavings (user_id, ends_at, next_at, gives_up)
SELECT id, now(), now(), 9223372036854775807 FROM users
 WHERE deleted_at IS NULL AND id = ANY ('{<id>,<id>}'::uuid[])
ON CONFLICT (user_id) DO UPDATE SET ends_at = now(), next_at = now(), gives_up = EXCLUDED.gives_up, held = ''
 WHERE leavings.begun_at IS NULL;
```

`gateway-bff` deletes them in its next round, within minutes, as on their last day. Look at the table as above: `held` says what stands in the way of one of them, and here nobody else will end it.

**Way back,** the last one first: `web` and `admin`, `gateway-bff`, then the others in any order. The images before are enough: leave the tables. While an account is on its way out (`begun_at` is set) keep `gateway-bff` until the row is gone, or nobody goes on with it. An account whose row has `erased_at` cannot be brought back by any image, only by a backup. Never run `0013` backwards: it takes the names of who made which key, and the wishes to go.

### Mails that people need

`identity-svc` can write a mail when somebody has to know something: a computer is ready or silent, the GRID are nearly used up, GRID that somebody bought are here, an address was invited, something has opened, one of us has set an account to be deleted, a wallet has come to an account or was taken away, an alarm stands in `admin` ([ADR 0017](adr/0017-mails-that-people-need.md)). It is off until `IOGRID_MAILS=true` stands at `identity-svc`, but for the mails about a wallet and about alarms: these hang on no switch. They leave through the notification service that mails the [sign-in codes](#sign-in-codes), with the same three things in the overlay. No login for a mail server is needed. Its words are files, `coordinator/services/identity-svc/internal/mails/types/*.json`. `identity-svc` registers them there itself; the service lets each product register its own, so this takes no right and no command.

- **Before it is switched on:** the `web` that has the switches for the mails on the page `/you` runs, because each mail points there, and the sign-in codes arrive. `IOGRID_ALARM_MAIL_TO` at `identity-svc` is the address that hears of a new alarm.
- **It is on** when the log of `identity-svc` says `people get mails about what they need to know`. **They leave** when it says `the notification service has the types of our mails`.
- **The service of the platform is too old for own notices:** the log says once, for each start of a pod, `no mail that people need can leave yet`, and `why`. Nobody sees an error. `identity-svc` asks again every ten minutes, and when the platform has its new version the mails begin by themselves. What was news until then leaves, everything older never does: a mail about a silent computer is dropped after three hours, most others after a day. A mail about a wallet waits for seven days; after that an alarm says that its owner was not told. The alarms stay "not mailed" and come together in one mail. Of each of these the log says `a mail is kept until the notification service has the types of our mails`, and `mails list` shows it as `waiting`. Whoever invites somebody or sets an account to be deleted reads on the page that no mail leaves. The three services that know the events tell them within a minute; without `IDENTITY_SVC_URL` such a service says so in its log and tells nothing.
- **In a release the services come in any order.** An `identity-svc` from before does not know the mails about a wallet and about alarms. Then `billing-svc` says each minute `news were not told, they are told again in a minute` or `nobody could be told of the new alarms`, and tells them until the new `identity-svc` is there: an alarm for as long as it is open, a wallet for 24 hours. If the lines stay, `identity-svc` was not renewed.
- **What became of them:** `kubectl -n iogrid exec deploy/identity-svc -- /usr/local/bin/identity-svc mails list`. It counts them, and names those that did not arrive, or perhaps not. While the service does not answer, a mail is tried again for up to 23 hours and arrives once all the same, because the service knows its number for 24. `unsure` is one of which nobody knows after that whether it has arrived: it is never sent again by itself. `refused` is an answer for good, `late` a mail that was no news any more before it could leave.
- **Something opens:** `identity-svc mails opened vpn` counts who waits for it, and the same with `--send` tells them, each once and for ever. With `--page /vpn` the button opens that page. `--everybody` adds the addresses that nobody has proven: mails to strangers harm the sender of the sign-in codes, so look at the number first. While no mail can leave `--send` tells nobody and says so.
- **Way back:** `kubectl -n iogrid set env deploy/identity-svc IOGRID_MAILS-`. What waits then stays in the table `mails` and is too old after a while. The mails about a wallet and about alarms go on.

### Closed website

With `IOGRID_PRIVATE_BETA=true` at `identity-svc` and `web` only the addresses on a list can sign in, on every way ([ADR 0010](adr/0010-invited-only.md)). Everybody else sees the public pages, and can ask for an invitation at `/ask`.

```bash
invited() { kubectl -n iogrid exec deploy/identity-svc -- /usr/local/bin/identity-svc invited "$@"; }
invited add person@example.org          # several addresses in one call are fine
invited list
invited remove person@example.org       # her open session at the website ends within a minute, one at the API within 15
```

- **Who has asked.** `Today` of the console (`admin`) shows who waits for an invitation, and the page `Who asked` (under `People`) lists who left an address at `/ask` or wants to hear when something opens. `Invite` there does what `invited add` does. While [the mails](#mails-that-people-need) are off neither writes to the person, and the page says so: write to them. While they are on, `Invite` does; `invited add` never does. Anybody can type any address, so a row says nothing about who wrote it. The newest stand on top, and 500 are shown. `Delete` takes away all that was left with an address, for a person who wants that; the invitation stays. The privacy page promises it, so press it when somebody asks for it who has no account. Whoever has one [deletes it himself](#a-team-and-deleting-an-account), and this goes with it. A row that says `Has an account, but may not sign in now` is no newcomer: `Invite` there would undo an `invited remove`.
- **Too many addresses at once,** left by a program: see in which hours, then delete those hours. Whoever really asked meanwhile is gone too, so look at the page first and write down whom you know.
  ```bash
  wishes() { kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres identity -c "$1"; }
  wishes "SELECT date_trunc('hour', asked_at) AS hour, count(*) FROM wishes GROUP BY 1 ORDER BY 1 DESC LIMIT 48"
  wishes "DELETE FROM wishes WHERE asked_at >= '2026-01-31 20:00+00' AND asked_at < '2026-01-31 22:00+00'"
  ```
- **The version before** runs on the same database, there is nothing to take back in it. Never run the `Down` of the migration `0011_wishes.sql`: it deletes everybody who has asked.
- **Which address.** The one with which the person signs in, exactly: `name+x@example.org` is another one than `name@example.org`; capitals make no difference. With Google and Apple it is the address that they give us. Who chooses "Hide My Email" at Apple has another one there, that nobody has invited: the page tells him to sign in with the address of his invitation. A wallet alone cannot sign in while ioGrid is closed.
- **What a removal does not end:** API keys, paired Macs, phones that run, and the links to them (each can start a new phone). So freeze her workspace in the console ([Credit](#8-credit-for-ios-builds-and-alarms)) at once: no new build, no new phone from her links, and those that run end within about 5 minutes. A token of the API is good for 15 minutes more. After them revoke her keys, in the database of `billing-svc`: `UPDATE api_key SET revoked_at = now() WHERE workspace_id = '…' AND revoked_at IS NULL`.
- **Who is added again** is signed in again in every browser that was signed in as that address in the last 30 days.
- **A person says that no link comes.** The page tells everybody the same. Look at `invited list` first, then at the 3 mails an hour for one address, then at the mail server. When she reads that too many links were asked for, it is the 30 questions an hour from one internet address: a [ready link](#closed-website) does not wait for them.

**A ready link**, for a person or a program without a mailbox. It signs in as that address, once, and leads to the page that you name:

```bash
invited add agent@agents.example.org
scripts/sign-in-link.sh agent@agents.example.org 24 /customer ~/link.txt   # good for 24 hours, 168 at most
```

The file has mode 600 and the link is not shown. **Until it is used, the link is a login:** hand it over like a password and remove the file. Loading it uses nothing up, only the button on its page does, so it can go through a messenger that shows previews. It also means that a link that was only loaded is still good: switch on no access log at the edge that writes the query of `/api/auth/callback/nodemailer`. A program opens it in a browser and presses `Sign in`. A link that went to the wrong person: `invited remove` stops it at once, and signs him out if he has used it. The address can be added again after the time that the link is good for, but only if it was not used: otherwise his browser is signed in again. Then invite another address of the right person, or wait 30 days.

**To close an installation that runs:**

1. Set the switch where it is not set yet, before the new images come. The reroll brings images and no settings. So the new `identity-svc` is closed from its first second:
   ```bash
   kubectl -n iogrid set env deploy/identity-svc deploy/web IOGRID_PRIVATE_BETA=true
   ```
2. Bring the new `identity-svc` and `web`. The reroll does it by itself after the merge, in any order: the website asks for the list, and an empty list or an older `identity-svc` lets in nobody. `identity-svc` says that it is closed when it starts:
   ```bash
   kubectl -n iogrid logs deploy/identity-svc | grep 'only the invited'
   ```
3. API keys from before go on working. 15 minutes after the new `identity-svc` runs look at them, in the database of `billing-svc`: `SELECT id, workspace_id, label, created_at, last_used_at FROM api_key WHERE revoked_at IS NULL AND label <> 'consumer:self-registered'`. Revoke those that belong to nobody whom you invite. The query leaves out the accounts of the iPhone app.
4. `invited add` for each address, then `invited list`. From here on these people can come in with a ready link.
5. [Sign-in codes](#sign-in-codes) by mail need nothing at `web`. For links by mail, the login at the mail server and the way to it. The policy of `web` is applied as [section 6](#6-network-policies-one-at-a-time) says, with the mail server of the installation:
   ```bash
   kubectl -n iogrid set env deploy/web --from=secret/web-secrets --keys=EMAIL_SERVER_USER,EMAIL_SERVER_PASSWORD
   ```
   The Secret `web-secrets` has them under these names. The manifest of `web` reads it whole, so the command is for a Deployment that is older.
6. Try it. Ask for a link or a code for an address that is not on the list: the page says what it says to everybody, and no mail comes. Make a ready link for one that is, open it, press the button: `/customer` opens.

**Way back.** `invited remove` for everybody: nobody signs in, and the public pages go on. If the website itself is broken, revert the merge; an older `identity-svc` works with the new table. **To open ioGrid to everybody** set the variable to `false` in both. The list stays and has no effect then.

### Adding a new env var

Adding a new operator-facing env var to any coordinator service or to the Next.js web:

1. Pick a name with the `IOGRID_` prefix (or `NEXT_PUBLIC_` if it must reach the browser bundle).
2. Add a row to the canonical-names table above in the same PR.
3. Read it through a typed config struct in Go (`internal/config/config.go`) or a single helper in TS — never re-read with `os.Getenv` / `process.env` at multiple call sites with different default values.
4. If correctness depends on a non-empty value, fail-fast at startup. **No silent empty-string short-circuits.**
5. Add a sealed-Secret mount in `infra/k8s/base/<svc>/deployment.yaml` (or values block) using the canonical name.
6. If it is a secret, add it to `fileForm` or `names` (see "Secrets as files"). A test fails until it is there.

### A new migration

**It only adds.** A service is replaced while it answers: the new version changes the tables, and the one before still reads and writes them for a while. A step back runs the old version on the new tables.

| Wanted | How |
|---|---|
| A new column | It may be empty, or it has a default |
| A new index on a table that is there | Alone in a file with `-- +goose NO TRANSACTION` as its first line: `DROP INDEX CONCURRENTLY IF EXISTS <name>;`, then `CREATE INDEX CONCURRENTLY <name> ...`. One that was cut off stays there broken, and this makes it anew |
| A new constraint on a table that is there | `NOT VALID`, and `VALIDATE CONSTRAINT` in a later file. It holds for each new row at once, so the version before must already write what it asks for |
| Something goes away, or gets another name or type | Two releases: in the first no version reads or writes it any more, in the second it goes |
| Rows that are there become others | The program does it, and understands both forms until the last one is changed |

`scripts/check-migrations.py` reads what a branch adds and is red for anything else. Where the version before can live with it all the same, the file says why, in a line of its own: `-- not-only-adding: <reason>`. Then `scripts/old-code-on-new-tables.sh` runs the integration tests of `main`, with its programs, on the tables of the branch; no line in a file switches that off. Both run in each pull request with a new migration. Neither sees the tables that build-gateway makes in Go.

---

## 6. Network policies, one at a time

Each workload has one policy for both directions ([`infra/k8s/README.md`](../infra/k8s/README.md#network-policies)); what it opens is in `infra/k8s/connections.yaml`. Apply **one file, prove it, then the next**, and never a whole overlay.

**1. Compare the running system with the table, before the first and after each one.** A policy that is not applied yet is named as "has no NetworkPolicy", a workload that does not run here as "in the table and in no file", and the pod `probe` of step 2 as not in the table. So is a workload that the repository no longer has: delete it. At the end only lines of the second kind may be left.

First the addresses that only this installation knows. They never go into Git: a file whose name ends in `.local.yaml` is ignored. Where no node has a public address, or no mail is sent, write the word `none`. **Without the line `kubernetesApi` each rule for the API server is for every address on port 6443, the internet included**, and an API server on another port, as a managed cluster has it, is not reached at all.

```yaml
# infra/k8s/installation.local.yaml
nodes: []  # FILL IN the public addresses of the nodes: [203.0.113.7/32]. `kubectl get nodes -o wide` shows them.
mail: []   # FILL IN the mail server: [{ipBlock: {cidr: 203.0.113.25/32}}]. In this cluster: its namespace and its pods, not its address.
kubernetesApi: {addresses: [], port: 6443}  # FILL IN: [203.0.113.7/32], and the port. `kubectl -n default get endpoints kubernetes` shows both.
```

```bash
kubectl -n iogrid get deployment,statefulset,daemonset,job,cronjob,pod,cluster.postgresql.cnpg.io,pooler.postgresql.cnpg.io,networkpolicy -o yaml > /dev/shm/net.yaml
python3 scripts/check-network-policies.py --installation infra/k8s/installation.local.yaml /dev/shm/net.yaml

# The peers outside the namespace. Each line must find a pod, and the last one shows what `kubernetesApi` says.
kubectl -n kube-system get pods -l app.kubernetes.io/name=traefik
kubectl -n kube-system get pods -l k8s-app=kube-dns
kubectl -n cnpg-system get pods -l app.kubernetes.io/name=cloudnative-pg
kubectl -n default get endpoints kubernetes
```

Then the settings. This prints the name of each setting with an address, and of its value the host and the port only, never a login, a path or a key; `?` is a value it cannot take apart, and you look at that one yourself. Two switches are there as well.

```bash
# settings
kubectl -n iogrid get deployment,statefulset,daemonset,cronjob,configmap,secret -o json | jq -r '
  def host: rtrimstr("\n")
    | (capture("^[a-z][a-z0-9+.-]*://([^/?#@]*@)?(?<h>[\\w.-]+(:\\d+)?)([/?#][^@]*)?$")
    // capture("^(?<h>[\\w-]*(\\.[\\w-]+)*:\\d+|[\\w-]+(\\.[\\w-]+)+|\\d+)$") // {h: "?"}).h;
  def switch: test("^(google_client_id|iogrid_private_beta)$"; "i");
  def wanted: switch or test("(^|_)(url|uri|dsn|addr|address|host|port|endpoint)(_file)?$|^iogrid_oidc_issuer$"; "i");
  def shown($name): if $name | switch | not then host elif IN("", "true", "false") then tojson else "set" end;
  .items[] | "\(.kind)/\(.metadata.name)" as $o
  | if .kind == "Secret" or .kind == "ConfigMap" then
      (.kind == "Secret") as $secret | .data // {} | to_entries[] | select(.key | wanted)
      | "\($o) \(.key) \(.key as $name | .value | if $secret then @base64d else . end | shown($name))"
    else
      (.spec.jobTemplate // .).spec.template.spec | (.containers + .initContainers)[]
      | (.envFrom[]? | "\($o) everything in \((.secretRef // .configMapRef).name)"),
        (.env[]? | select(.name | wanted) | (.valueFrom | .secretKeyRef // .configMapKeyRef) as $from
          | "\($o) \(.name) \(if $from then "from \($from.name)" else .name as $name | .value // "" | shown($name) end)")
    end' | sort

# others: who names something of this namespace elsewhere. Secrets are not read there.
kubectl get deployment,statefulset,daemonset,cronjob,configmap -A -o json | jq -r '
  .items[] | select(.metadata.namespace != "iogrid") | "\(.metadata.namespace) \(.kind)/\(.metadata.name)" as $o
  | [.. | strings | scan("[\\w-]+\\.iogrid(?:\\.svc[\\w.]*)?(?::\\d+)?(?![\\w.-])")] | unique[] | "\($o) \(.)"'
```

Hold it against the rows of the table. A Redis, a NATS or a database for a service without such a row, a mail port other than 587, a chain address, a caller in another namespace: add the row and the rule first. So too when `admin` has a `GOOGLE_CLIENT_ID` that it is to use (443 to the internet). For an `IOGRID_OIDC_ISSUER` of `web` or `admin` only the rule, in the installation's own overlay (443 to the issuer, section 5). A mail server in this cluster is reached on the port of its pod, not of its Service: if that is not 587, the row and the rules need that port.

**The addresses in the policies.** Add the public addresses of the nodes to `except` before you apply `build-gateway` and `vpn-gateway`, the mail server before you apply `identity-svc`, `web` and `admin`, and the API server before you apply `iogrid-pg`, `image-roller` and the five that read its keys: only in the installation's own overlay, in a folder outside this repository.

```yaml
# kustomization.yaml of the installation
resources: [../iogrid/infra/k8s/overlays/prod]
patches:
  # FILL IN: one line `add` for each node
  - target: {kind: NetworkPolicy, name: build-gateway}
    patch: |-
      - {op: test, path: /spec/egress/4/to/0/ipBlock/cidr, value: 0.0.0.0/0}
      - {op: add, path: /spec/egress/4/to/0/ipBlock/except/-, value: 203.0.113.7/32}
  - target: {kind: NetworkPolicy, name: vpn-gateway}
    patch: |-
      - {op: test, path: /spec/egress/1/to/0/ipBlock/cidr, value: 0.0.0.0/0}
      - {op: add, path: /spec/egress/1/to/0/ipBlock/except/-, value: 203.0.113.7/32}
  # FILL IN: the API server, as in the file above, in all five: one `ipBlock` for each address, and its port. They stand
  # before the mail server, because its patch may take a rule out.
  - target: {kind: NetworkPolicy, name: billing-svc-allow}
    patch: |-
      - {op: test, path: /spec/egress/5/ports/0/port, value: 6443}
      - {op: replace, path: /spec/egress/5, value: {to: [{ipBlock: {cidr: 203.0.113.7/32}}], ports: [{protocol: TCP, port: 6443}]}}
  - target: {kind: NetworkPolicy, name: identity-svc}
    patch: |-
      - {op: test, path: /spec/egress/5/ports/0/port, value: 6443}
      - {op: replace, path: /spec/egress/5, value: {to: [{ipBlock: {cidr: 203.0.113.7/32}}], ports: [{protocol: TCP, port: 6443}]}}
  - target: {kind: NetworkPolicy, name: workloads-svc|iogrid-pg}
    patch: |-
      - {op: test, path: /spec/egress/3/ports/0/port, value: 6443}
      - {op: replace, path: /spec/egress/3, value: {to: [{ipBlock: {cidr: 203.0.113.7/32}}], ports: [{protocol: TCP, port: 6443}]}}
  - target: {kind: NetworkPolicy, name: gateway-bff|image-roller}
    patch: |-
      - {op: test, path: /spec/egress/2/ports/0/port, value: 6443}
      - {op: replace, path: /spec/egress/2, value: {to: [{ipBlock: {cidr: 203.0.113.7/32}}], ports: [{protocol: TCP, port: 6443}]}}
  - target: {kind: NetworkPolicy, name: build-gateway}
    patch: |-
      - {op: test, path: /spec/egress/6/ports/0/port, value: 6443}
      - {op: replace, path: /spec/egress/6, value: {to: [{ipBlock: {cidr: 203.0.113.7/32}}], ports: [{protocol: TCP, port: 6443}]}}
  # FILL IN: the mail server, as in the file above. With `mail: none` the second line is {op: remove, path: /spec/egress/3}
  - target: {kind: NetworkPolicy, name: identity-svc}
    patch: |-
      - {op: test, path: /spec/egress/3/ports/0/port, value: 587}
      - {op: add, path: /spec/egress/3/to, value: [{ipBlock: {cidr: 203.0.113.25/32}}]}
  - target: {kind: NetworkPolicy, name: admin|web}
    patch: |-
      - {op: test, path: /spec/egress/3/ports/0/port, value: 587}
      - {op: add, path: /spec/egress/3/to, value: [{ipBlock: {cidr: 203.0.113.25/32}}]}
```

**An overlay from before 2027 has two patches for `billing-svc` that nothing fits any more**, and then none of it can be applied: `/data/IOGRID_ALARM_MAIL_TO` of `billing-svc-config`, which is at `identity-svc-config` now, and the mail server at `/spec/egress/4` of `billing-svc-allow`. Take both out, and give the API server there the number 5 instead of 6, as above. Do it together with the update of this repository.

For these, the `f` of the steps below is what the overlay makes, for example:

```bash
kubectl kustomize ../installation | yq 'select(.kind == "NetworkPolicy" and .metadata.name == "build-gateway")' > /dev/shm/build-gateway.yaml
f=/dev/shm/build-gateway.yaml
```

**2. A pod to look from.** No policy is for it, so it may go anywhere; it uses the image that the database already has, and ends after an hour: then run this again.

```bash
IMAGE=$(kubectl -n iogrid get pod iogrid-pg-1 -o jsonpath='{.spec.containers[0].image}')
kubectl -n iogrid delete pod probe --ignore-not-found
kubectl apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata: {name: probe, namespace: iogrid}
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  securityContext: {runAsNonRoot: true, runAsUser: 26, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: probe
      image: $IMAGE
      command: [sleep, "3600"]
      securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: [ALL]}}
EOF
kubectl -n iogrid wait pod/probe --for=condition=Ready --timeout=2m

# probe <service> <port>: from the pod that is nobody's caller
probe() { kubectl -n iogrid exec probe -- bash -c "timeout 5 bash -c '</dev/tcp/$1/$2' 2>/dev/null && echo open || echo closed"; }
# caller <workload> <service> <port>: from inside the network of a real caller
# A warning "couldn't attach ... falling back to streaming logs" is harmless, the answer below it holds. Each call
# leaves a finished container in that pod, until the pod is replaced.
caller() {
  kubectl -n iogrid debug "$(kubectl -n iogrid get pod -l "app.kubernetes.io/name=$1" -o name | head -1)" \
    --image="$IMAGE" --profile=restricted --quiet -i -- \
    bash -c "timeout 5 bash -c '</dev/tcp/$2/$3' 2>/dev/null && echo open || echo closed" </dev/null
}
# named: the pods, of every namespace, that have the addresses on standard input
named() {
  sort -u | while read -r ip; do
    echo "$ip" $(kubectl get pods -A --no-headers --field-selector "status.podIP=$ip" -o custom-columns=:.metadata.namespace,:.metadata.name </dev/null)
  done
}
```

**3. For each policy, here `antiabuse-svc`.** The port is the one of the Service.

```bash
f=infra/k8s/base/antiabuse-svc/networkpolicy.yaml
kubectl get -f $f -o yaml > /dev/shm/before.yaml     # "NotFound" = there was none
probe antiabuse-svc 8080                             # open: without this the next "closed" proves nothing
caller gateway-bff antiabuse-svc 8080                # open
kubectl diff -f $f; kubectl apply -f $f; sleep 10
probe antiabuse-svc 8080                             # closed
caller gateway-bff antiabuse-svc 8080                # open, and so for every caller in the table
caller antiabuse-svc data.phishtank.com 443          # open, and so for everything it reaches
caller antiabuse-svc iogrid-pg-rw 5432               # closed: it has no row for this
```

Then use the service as a customer does, and read its log and those of its callers for a few minutes. A connection that was open before stays open, so restart the pods of a service with a database, NATS or Redis once: what is wrong then shows at once and not at night.

**A new pod is refused for some seconds**, until the policies know its address. The services with a database (`identity-svc`, `providers-svc`, `workloads-svc`, `billing-svc`, `vpn-svc`, `telemetry-svc`, `build-gateway`) try the first connection again for half a minute, write `the database does not answer yet` once, and are not ready before they have it. After that they end, and start again in the same pod; only `telemetry-svc` goes on and is ready, with its list of incidents in memory until its next start. So judge a rule by `caller`, not by the first lines of a log; a container that restarts is a wrong rule.

**The way back** is to delete this one policy; nothing else changes. If there was one before, bring that back instead.

```bash
kubectl delete -f $f            # or: kubectl replace --force -f /dev/shm/before.yaml
```

**4. The four stores come first**, in this order, each with its own proof. They hold the data, and their rules need no other policy. `iogrid-minio` is the very first and waits for nothing. Before `redis`, wait for the deploy commits of `identity-svc`, `telemetry-svc` and `antiabuse-svc-transparency-report` that follow this change, pull, and compare: `kubectl -n iogrid get deploy identity-svc -o jsonpath='{..image}'` shows the digest of the manifest, and so for `telemetry-svc`. Who may connect is in the table: `grep 'to: redis,' infra/k8s/connections.yaml`. In the repository nobody else has an address of them; who is connected at this moment, from any namespace, is the first command of each block. For `iogrid-minio` that says little, because the database calls it for about a second each time and `build-gateway` only while a file goes in or out; the settings of step 1 say more. A pod that is not in the table: stop, find out what it does, and add the row and the rule first. The address of a node stands for all pods in its network. `caller` finds no pod where a service has none here: leave that one out.

`iogrid-minio`: the database, for its archive, and `build-gateway`, for the files of iOS builds.

```bash
kubectl -n iogrid exec deploy/iogrid-minio -- cat /proc/net/tcp /proc/net/tcp6 |
  awk '$2 ~ /:232[89]$/ && $4 == "01" {print substr($3, length($3) - 12, 8)}' |   # 2328 and 2329 are 9000 and 9001
  while read -r h; do echo "$((16#${h:6:2})).$((16#${h:4:2})).$((16#${h:2:2})).$((16#${h:0:2}))"; done | named
sql() { kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres -Atc "$1"; }

f=infra/k8s/base/data/networkpolicy-iogrid-minio.yaml
probe minio 9000; probe minio 9001                   # open, open
kubectl apply -f $f; sleep 10
probe minio 9000; probe minio 9001                   # closed, closed
caller build-gateway minio 9000                      # open
# The switch does nothing when nothing was written since the last one, and last_archived_time then stands still:
# so something is written first.
sql "select pg_logical_emit_message(false, 'runbook', 'archive')"; sql "select pg_switch_wal()"; sleep 90
sql "select now(), last_archived_time, last_failed_time from pg_stat_archiver"   # archived after the apply, and no failure since
# The way back: kubectl delete -f $f. Until then the database keeps what it could not archive, and builds with files fail.
```

`redis`: only `identity-svc`.

```bash
kubectl -n iogrid exec redis-0 -- redis-cli client list | sed -n 's/.* addr=\([0-9.]*\):.*/\1/p' | named   # 127.0.0.1 is this command

f=infra/k8s/base/data/networkpolicy-redis.yaml
probe redis-client 6379                              # open
kubectl apply -f $f; sleep 10
probe redis-client 6379                              # closed
caller identity-svc redis-client 6379                # open: this is the proof of the rule
kubectl -n iogrid rollout restart deploy/identity-svc; kubectl -n iogrid rollout status deploy/identity-svc
kubectl -n iogrid logs -l app.kubernetes.io/name=identity-svc --tail=-1 | grep 'redis ping failed'          # nothing
# It tries Redis for 30 seconds when it starts, and then goes on without until its next start. When the line is there
# and `caller` says open, the rule is right: restart it once more.
# The way back, when `caller` says closed: kubectl delete -f $f, and restart identity-svc.
```

`nats`: `providers-svc`, `billing-svc`, `vpn-svc`, `proxy-gateway`, `build-gateway`. Its ports 8222 and 7777 are for nobody: a collector that reads the metrics needs a row first.

```bash
clients() { kubectl -n iogrid exec nats-0 -c nats -- wget -qO- http://localhost:8222/connz; }
clients | jq -r '.connections[].name' | sort | uniq -c; clients | jq -r '.connections[].ip' | named

f=infra/k8s/base/data/networkpolicy-nats.yaml
probe nats 4222; probe nats 8222; probe nats 7777    # open, open, open
kubectl apply -f $f; sleep 10
probe nats 4222; probe nats 8222; probe nats 7777    # closed, closed, closed
for s in providers-svc billing-svc vpn-svc proxy-gateway build-gateway; do caller $s nats 4222; done        # open, five times
kubectl -n iogrid rollout restart deploy/billing-svc; kubectl -n iogrid rollout status deploy/billing-svc
clients | jq -r '.connections[].name' | sort | uniq -c   # the same names as before
# The way back: kubectl delete -f $f. The services connect again by themselves.
```

`iogrid-pg`: the seven services with a database, both websites, the dump, and the operator, which calls port 8000 of the pod. This policy has a way out too: DNS, the archive and the API of Kubernetes, so step 1 must have shown the API server and the pod of the operator. The running dump first gets the wait for its first seconds; only its script changes.

```bash
yq -o=json 'select(.kind == "CronJob") | .spec.jobTemplate.spec.template.spec.containers[0].args' infra/k8s/base/data/pg-dump-backup.yaml |
  jq '[{op: "replace", path: "/spec/jobTemplate/spec/template/spec/containers/0/args", value: .}]' > /dev/shm/dump.json
kubectl -n iogrid patch cronjob iogrid-pg-dump --type=json --patch-file /dev/shm/dump.json

sql "select distinct host(client_addr) from pg_stat_activity where client_addr is not null" | named
pg=$(kubectl -n iogrid get pod iogrid-pg-1 -o jsonpath='{.status.podIP}')

f=infra/k8s/base/data/networkpolicy-iogrid-pg.yaml   # with `kubernetesApi`: what the overlay makes
probe iogrid-pg-rw 5432; probe "$pg" 8000            # open, open
start=$(date -u +%FT%TZ)
kubectl apply -f $f; sleep 10
probe iogrid-pg-rw 5432; probe "$pg" 8000            # closed, closed
for s in web admin identity-svc providers-svc workloads-svc billing-svc vpn-svc build-gateway telemetry-svc; do caller $s iogrid-pg-rw 5432; done   # open, for each that has a pod
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- bash -c "timeout 5 bash -c '</dev/tcp/kubernetes.default.svc/443' && echo open || echo closed"   # open
kubectl -n iogrid delete job dump-once --ignore-not-found
kubectl -n iogrid create job dump-once --from=cronjob/iogrid-pg-dump
kubectl -n iogrid wait job/dump-once --for=condition=complete --timeout=31m && kubectl -n iogrid delete job dump-once || kubectl -n iogrid logs job/dump-once
sql "select pg_logical_emit_message(false, 'runbook', 'archive')"; sql "select pg_switch_wal()"; sleep 90
sql "select now(), last_archived_time, last_failed_time from pg_stat_archiver"   # as above
kubectl -n iogrid get cluster iogrid-pg                                         # "Cluster in healthy state"
kubectl -n cnpg-system logs -l app.kubernetes.io/name=cloudnative-pg --since-time="$start" --tail=-1 | grep -i error    # nothing about iogrid-pg
kubectl -n iogrid rollout restart deploy/billing-svc; kubectl -n iogrid rollout status deploy/billing-svc
# The way back: kubectl delete -f $f. Nothing has to be restarted.
```

**5. The others**, from what only a few use to what everything uses, each as in step 3. Two things before them, because the image reroll does not bring them:

```bash
# The report gets a label of its own, because the policy of antiabuse-svc is not for it.
kubectl -n iogrid patch cronjob antiabuse-svc-transparency-report --type=merge -p \
  '{"spec":{"jobTemplate":{"spec":{"template":{"metadata":{"labels":{"app.kubernetes.io/name":"antiabuse-svc-transparency-report"}}}}}}}'
# /admin of telemetry-svc takes the service token, and answers 503 to everybody until it has one.
kubectl -n iogrid set env deploy/telemetry-svc -c telemetry-svc --from=secret/identity-svc-secrets --keys=IOGRID_SERVICE_TOKEN
```

| # | Policies | What stops when a rule is wrong |
|---|---|---|
| 1 | `iogrid-minio` (step 4) | The archive of the database, and the source and results of iOS builds |
| 2 | `redis` (step 4) | Nothing at once: each pod of `identity-svc` then keeps its limits and the sign-ins under way to itself |
| 3 | `nats` (step 4) | Events: metering and the list of what a provider's machine carried |
| 4 | `iogrid-pg` (step 4) | Everything with a database |
| 5 | `updates` | Nothing: it has no route yet |
| 6 | `antiabuse-svc`, `telemetry-svc` | Proxy connections (each one is checked first); the status page |
| 7 | `antiabuse-svc-transparency-report`, `iogrid-pg-dump` | A Job that runs once a quarter, and one that runs every six hours. Start the dump once by hand, as in step 4, and look at the report after the first day of the quarter |
| 8 | `vpn-gateway`, `vpn-svc`, `build-gateway`, `proxy-gateway` | New VPN sessions, iOS builds and their webhooks, proxy customers |
| 9 | `workloads-svc`, `providers-svc`, `billing-svc` | Work for the provider machines, their heartbeats, metering, payments with Stripe, credit. `billing-svc` may have a policy for its callers already: the new one adds the way out |
| 10 | `identity-svc`, `gateway-bff`, `admin`, `web` | Sign-in and its mails, the API, both websites |
| - | `solana-validator`, `solana-grid-bootstrap`, `identity-svc-jwt-bootstrap` | Only where these run: `kubectl apply -f` the file before the Job. The two Jobs have the rule for the API server too, as `/spec/egress/1`: with `kubernetesApi` narrow it as that of `gateway-bff` above, or delete the policy together with the finished Job |

**Bringing the count of the sign-in mails to a running system.** `web` and `admin` ask `identity-svc` before each mail with a sign-in link, and without an answer they send none: the page says to try again. So the way has to be open first, by hand, because the image reroll changes no policy. Steps 1 to 3 use the files of the version that is rolled out; steps 1 to 4 come before the images:

1. `infra/k8s/base/identity-svc/networkpolicy.yaml`: `admin` may come in.
2. `infra/k8s/base/admin/networkpolicy.yaml`: the way out to `identity-svc`.
3. The volume `workload` of `admin` once more, by step 5 of [section 6.1](#61-which-service-calls): it has a second token, for `identity-svc`. Without it the mails leave all the same, and these calls count as `missing`.
4. Hold `admin`: `kubectl -n iogrid rollout pause deploy/admin`. The image reroll brings `identity-svc` and `admin` in one run. It leaves an `admin` that is held alone; all others roll on, and the reroll ends with `NOT DONE: admin` meanwhile. Without the hold, administrators get no link by mail until the new `identity-svc` is ready.
5. The image of `identity-svc`, by the reroll or by hand, until its new pod is ready (`kubectl -n iogrid rollout status deploy/identity-svc`). The new one answers 401 to a `POST /internal/v1/sign-in-mails` without a token, one that does not know the questions of `web` and `admin` answers 404: with that one nobody gets a link from the new two, administrators neither.
6. `kubectl -n iogrid rollout resume deploy/admin`, and then the image of `web`, which the reroll does not bring. For the minutes until all pods of `web` are new, the page after an ask may come from an old one, which does not have it; the mail comes all the same.

Both policies come out of the installation's overlay (**1.** of this section: the mail server and the API server) and are applied and proven one after the other (**3.**), also where an older version of them stands already. The proof: `caller admin identity-svc 8080` says open, and an administrator gets a link. The way back is the other way round: `web` and `admin` first, then `identity-svc`; hold the last two with the image of before, or the reroll brings that of main again. An account whose domain has letters outside ASCII is then not found by the `xn--` form, which is what Chromium sends.

A webhook of a build to a site that runs in this same cluster does not arrive: its address is a private one there. Such a customer asks for the state of the build instead (`GET /v1/builds/{id}`).

At the end: `kubectl -n iogrid delete pod probe`, and step 1 once more.

### 6.1 Which service calls

A caller shows with a token of the cluster which service it is, and the receiver counts what it finds ([ARCHITECTURE §5.4](./ARCHITECTURE.md#54-which-service-calls)). **Nobody is refused because of the token**, whatever is in it or not. This order has the fewest lines in the logs; two things in it are fixed: the addresses in the policies before anything uses them, and the account of the report before its CronJob, which without it makes no pod.

**First section 6, to its end.** Step 2 applies six of its policies anew, and they close more than they open: the four stores and the two things of its step 5 come before them. An installation without network policies has nothing to open and leaves step 2 out.

**1. Can a service read the keys?** Nothing is changed yet.

```bash
kubectl auth can-i get /openid/v1/jwks --as=system:serviceaccount:iogrid:billing-svc --as-group=system:serviceaccounts   # yes: every account may, by a role that Kubernetes brings
kubectl -n default get endpoints kubernetes      # the addresses and the port for the next step
# The key that signs a token is one that the API server names. The two commands print ids of keys, no token.
# "not found": `web` runs under another account here. Make this one before `web` gets its volume in step 5.
kubectl -n iogrid create token web --audience=iogrid/gateway-bff | jq -rR 'split(".")[0] | gsub("-"; "+") | gsub("_"; "/") | @base64d | fromjson.kid'
kubectl get --raw /openid/v1/jwks | jq -r '.keys[].kid'
```

**2. The way to the API server**, for the five that check: `billing-svc`, `identity-svc`, `gateway-bff`, `build-gateway`, `workloads-svc`. Until now `gateway-bff` and `workloads-svc` reached nothing outside the cluster. As it stands in the repository, the new rule is for **every address on port 6443**. So first write `kubernetesApi` into the file of the installation, and its five patches into the overlay (step 1 above). Then each policy from the overlay, as in step 3 above, `iogrid-pg` last with its proof in step 4:

```bash
caller billing-svc kubernetes.default.svc 443    # open, and so for the other four
caller billing-svc 203.0.113.7 6443              # FILL IN each address and the port: the line above tries only one of several
python3 scripts/check-network-policies.py --installation infra/k8s/installation.local.yaml /dev/shm/net.yaml    # read anew, step 1 above
```

"closed" with the right addresses is a network plugin that takes no node by its address (Cilium, unless `policy-cidr-match-mode` has `nodes`). Then leave `kubernetesApi` and its patches out: the rule is for every address on this port.

**When the API server gets another address**, by one more server node or because a managed cluster changes it: first the new one into the file and the overlay, beside the old one, then these six policies, and only then the change. Else the database loses the API server at once, and the five count `keys` after an hour.

**3. The edge** takes the header out of what comes from outside, as it does with the user's:

```bash
yq 'select(.metadata.name == "from-outside")' infra/k8s/traefik/middlewares.yaml > /dev/shm/outside.yaml
kubectl diff -f /dev/shm/outside.yaml     # X-Iogrid-Workload, and nothing else
kubectl apply -f /dev/shm/outside.yaml
```

With the Gateway API it is the filter in `infra/k8s/gateways/` or `infra/k8s/base/gateway/httproutes.yaml`. The proof is `scripts/check-public-routes.py`, as in section 1.1.

**4. The images.** The usual reroll brings them, also that of the transparency report. It starts no run of it: the CronJob has the new image at its next one. It does not bring `web`, which is applied from another repository. A new image without its volume works, and a volume without the new image does nothing.

**5. The volumes**, one workload after the other, each with a rollout of its pods. Not by `kubectl apply -f` of a manifest: that brings also its image, its size and its settings, in place of those that this installation has of its own. This takes from the manifest the volume `workload`, its mount and the service account, and prints them first:

```bash
preview() {   # <manifest> [--back]: the patch, and what it would change here. Nothing is changed yet
  python3 scripts/workload-patch.py ${2-} "$1" | tee /dev/shm/patch.yaml
  diff -u <(kubectl get -f "$1" -o yaml) <(kubectl patch -f "$1" --patch-file /dev/shm/patch.yaml --dry-run=server -o yaml)
}
m=infra/k8s/base/build-gateway/deployment.yaml
preview $m     # the difference: the volume, its mount and the number `generation`, and nothing else
kubectl patch -f $m --patch-file /dev/shm/patch.yaml && kubectl rollout status -f $m --timeout=3m
# then so for workloads-svc, gateway-bff, billing-svc and admin

# The report. It had the account of antiabuse-svc, so its own one comes first. The difference shows `serviceAccountName` and
# `automountServiceAccountToken` too. There is no rollout: its next run has it. Do it before that one, or it counts as `missing`.
kubectl apply -f infra/k8s/base/antiabuse-svc/serviceaccount.yaml
m=infra/k8s/base/antiabuse-svc/cronjob-transparency.yaml
preview $m
kubectl patch -f $m --patch-file /dev/shm/patch.yaml
# It also needs the service token that gateway-bff knows. This prints the name of the Secret it comes from: identity-svc-secrets
kubectl get -f $m -o jsonpath='{..env[?(@.name=="IOGRID_SERVICE_TOKEN")].valueFrom.secretKeyRef.name}{"\n"}'
# Another name, in a CronJob from before #848:
kubectl -n iogrid set env cronjob/antiabuse-svc-transparency-report --from=secret/identity-svc-secrets --keys=IOGRID_SERVICE_TOKEN

kubectl -n iogrid get deployment,statefulset,daemonset,job,cronjob,pod,serviceaccount -o yaml > /dev/shm/pods.yaml
python3 scripts/check-workload-identity.py /dev/shm/pods.yaml     # 0 wrong
```

When the difference of one of the five shows a service account too, its pods run under another one now. To keep that one, take the two lines about it out of `/dev/shm/patch.yaml` and name it in `IOGRID_WORKLOAD_ACCOUNTS` of the receivers (section 5). Else the one of the manifest must be there first. Who applies a whole overlay instead writes into it first what runs here, until `kubectl diff` shows only what `preview` shows.

`web`, and whatever else is applied from another repository, needs it there: `serviceAccountName`, the volume `workload` and its mount, as in `infra/k8s/base/web/deployment.yaml`. Applied by hand here, that repository takes it back.

**6. A day in which everybody shows it.** That nothing bad was counted proves nothing about a caller that was silent. So this asks for a call `ok` of each caller at each of its receivers, and for no other result, and says it with its exit code:

```bash
python3 scripts/workload-calls.py start ~/calls.json      # now
python3 scripts/workload-calls.py check ~/calls.json      # a day later. Exit 0: everybody has. 1: it says who has not, or what else was counted
```

The count lives in the pod. After a rollout of one of the five receivers it says so, and the day begins anew: remove the file. **Such a day has to be made**, because each merge that builds an image of one of the five rolls it. So before `start` decide on one of two: nothing is merged for a day, or the reroll is suspended for a day ([how](./operator/image-roller.md#hold-it)) and goes on after `check`. These calls happen on a quiet day only when somebody makes them:

| Caller and receiver | One call on purpose |
|---|---|
| `web` to `identity-svc` and `gateway-bff`; `gateway-bff` to `identity-svc` | Sign in at the website and open `/you` |
| `admin` to `identity-svc` | Ask for a sign-in link at `admin`, for any address |
| `admin` to `gateway-bff`; `gateway-bff` to `billing-svc` | Open `Balances` in `admin` (`/people/balances`). Refunds, grants, a freeze and the keys of customers go the same way with the same token |
| `build-gateway` to `workloads-svc` and back; `build-gateway` to `billing-svc` | One iOS build. The last call reserves its credit, so without it there is no order |
| `billing-svc` to `identity-svc` | An earning that becomes payable: it goes into the balance within a minute (section 10.8), and for that `billing-svc` asks for the owner's workspace |
| `gateway-bff` to `build-gateway` | `GET /api/v1/customer/builds/<id>/install-links?workspace_id=<uuid>` with the login of a person who may see this workspace. It makes no link |
| the report to `gateway-bff` | `kubectl -n iogrid create job report-once --from=cronjob/antiabuse-svc-transparency-report`. By itself it runs once a quarter. It publishes the report of the last full quarter, as that run does |

**To look at the count** of a service, for each pod by itself, since its start:

```bash
who() {   # <service>
  for p in $(kubectl -n iogrid get pod -l "app.kubernetes.io/name=$1" -o name); do
    kubectl -n iogrid port-forward "$p" 18081:8080 >/dev/null & sleep 3
    curl -s localhost:18081/metrics | grep '^iogrid_workload_calls_total' | grep -v ' 0$'; kill %%; wait
  done
}
for s in billing-svc identity-svc gateway-bff build-gateway workloads-svc; do who $s; done
kubectl -n iogrid logs -l app.kubernetes.io/name=billing-svc --tail=-1 | grep 'a caller has'    # one line an hour for each kind, with the address of the caller
```

| `result` | What it says, and what to look at |
|---|---|
| `ok` | The caller is a service that the table allows this call |
| `stale` | As `ok`, but by keys that are older than ten minutes, because the API server does not answer. After an hour it is `keys` |
| `missing` | No token: a pod without the volume, an image from before, or a call by hand |
| `malformed` | Something else stands in the header |
| `signature` | Not signed by this cluster, or with a key that it no longer has |
| `issuer` | Of an issuer that this cluster no longer names |
| `audience` | Made out to another receiver: the volume of the caller |
| `time` | Expired, or not valid yet: the volume is mounted with a `subPath`, or the clocks of two nodes are more than a minute apart |
| `caller` | A service that has no such call, or an account that no service has, or two: `IOGRID_WORKLOAD_ACCOUNTS`. The log of the start names an entry that it does not take |
| `keys` | The receiver cannot read the keys: step 2. Its log says why once an hour. A few in the first seconds of a pod: its policy did not know its address yet |

Only the calls in the table of the ADR are counted. What comes from outside with a user's own login, and what `proxy-gateway`, `vpn-svc` and `providers-svc` call, is not in it.

**The way back** takes the volume and its mount out again and nothing else, so an image that the reroll has brought since then stays: `preview $m --back`, then `kubectl patch -f $m --patch-file /dev/shm/patch.yaml` as before. The report keeps its account, which it needs for nothing else. The calls go on either way.

---

## 7. iOS builds — object store, keys, trusted Macs

What it is for and why: [`adr/0003-ios-build-delivery.md`](./adr/0003-ios-build-delivery.md). Without these settings `build-gateway` starts, and refuses the builds that need them.

### 7.1 Settings

| Setting | Service | What it is |
|---|---|---|
| `OBJECT_STORAGE_BINDING_DIR` | build-gateway | A folder with the files `endpoint`, `region`, `bucket`, `path-style`, `access-key-id`, `secret-access-key`, and `ca.crt` when the certificate is not publicly trusted (the platform's object-storage contract v1). |
| `BUILD_GATEWAY_S3_ENDPOINT` (with `http://` or `https://`), `_REGION`, `_BUCKET`, `_PATH_STYLE` (default `true`), `_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY`, `_CA_FILE` | build-gateway | The same, one by one, instead of the folder. The two keys also as `…_FILE`. |
| `BUILD_GATEWAY_SECRETS_KEY` | build-gateway | At least 32 random characters; customers' secrets are encrypted with it. All replicas have the same. After a change, builds with secrets that still wait end as `failed`, uncharged. **Do not change it while a customer's program is on; stop all of them first:** what they need for their next start, and what they have written, is encrypted with it. The Apple keys of customers are, too: after a change they have to give them again, and until then nothing goes to TestFlight ([ADR 0031](./adr/0031-to-the-customers-own-testflight.md)). Without the setting there is no TestFlight. |
| `BUILD_GATEWAY_PHONES_KEY` | build-gateway | At least 32 random characters, and not those of `BUILD_GATEWAY_SECRETS_KEY`. The key of the data of each phone is encrypted with it (7.6). **It never changes, and a copy lies outside the cluster:** without it nobody can ever read again what was saved, we neither. Without the setting phones stay, but their data is not kept. |
| `BUILD_GATEWAY_RETENTION_DAYS` | build-gateway | How long results and logs are kept (3). |
| `BUILD_GATEWAY_MAX_…` | build-gateway | The limits in section 7.5. |
| `BUILD_GATEWAY_INSTALL_BASE_URL` | build-gateway | The host in the links that install an app on an iPhone (ADR 0005), `https://<host>` and nothing more. The page there is also the only one that may read what a link is for: whatever other name the website has, such as `www`, has to redirect there. Default `https://iogrid.org`. |
| `BUILD_GATEWAY_PUBLIC_BASE_URL` | build-gateway | This service as an Android phone reaches it, `https://<host>` and nothing more: the browser of the phone fetches the app from there. It has to be the same as `IOGRID_BUILD_URL` of `web`, or the page takes no address. Default `https://build.iogrid.org`. |
| `IOGRID_INSTALL_APP_URL` | web | Where one gets the app that opens an install link, an `https` address without a login. While it is empty the page behind a link says that this app is not out yet. Default empty. |
| `IOGRID_PROGRAM_HAS_SWITCHES` | web | `true` once `https://releases.iogrid.org/latest/` has version 0.1.7 of the program or a newer one, and not before: the pages and the terms for owners then say that the connection of a machine carries nobody's traffic until its owner switches that on, and "Your machines" asks owners of an older program to update once. Default empty: they say what is so without that switch (`web/src/content/before-switches.ts`). Set it before `IOGRID_MAC_DOWNLOAD_URL`. |
| `VPN_HOMES` | vpn-svc, web | `on`: people at the VPN go out through the homes of owners who share their internet ([ADR 0033](adr/0033-a-home-is-a-place-of-the-vpn.md)). Only together with `VPN_DIRECT=on`, or vpn-svc does not start. Both read it from `vpn-svc-config`. After a change restart `vpn-svc` and then `web`: only while it is on does the website speak of guests in a home, and the terms for owners have the text about them. Default `off`. |
| `VPN_WAY_PASS_KEYS` | vpn-svc | The address of the keys with which `program-gateway` signs passes: `http://program-gateway.iogrid.svc.cluster.local:8080/v1/direct/keys`. With it vpn-svc brings a customer's program straight to its computer ([direct-v1](contracts/direct-v1.md)), also while `VPN_DIRECT` is off. It reads the keys again after ten minutes, and goes on for 24 hours with the last ones when nobody answers. `vpn_way_open_total{kind="door"}` says how many find a direct way. Something else than an `http` or `https` address stops the start. Default empty: such a program is not let in. After a change restart `vpn-svc`. |
| `VPN_HOMES_OF` | vpn-svc | Whose computers may be such a home while it is tried out: ids of accounts with commas, or `all` for everybody's. Default empty: nobody's, and the log says so when `VPN_HOMES` is on. To everybody else the website says "Not open yet", and what they say yes to in the terminal waits until their account is on the list. Something else than an id stops the start. After a change restart `vpn-svc`: whoever is not on the list any more loses their guests with that. |
| `VPN_EXITS_OF` | vpn-svc | Whose computers are the exits of the VPN: ids of accounts with commas, or `all` for everybody's. **Default empty: no computer is one, and nobody has a VPN.** Set it before the service starts. It says at its start for how many accounts it is on. A computer of another account that says it is an exit gets `403 not_an_exit`, nobody is given it, and no list of places has it; `iogrid_vpn_svc_exits_turned_away_total` counts each such computer once, and the log names it. Something else than an id stops the start. After a change restart `vpn-svc`: an exit that was turned away is back with its next report, 15 seconds later. |
| `IOGRID_COUNTS_VISITS` | web | `on` while the service for the statistics (Umami) runs behind `https://iogrid.org/_m/`, and not before: then each page of iogrid.org, apart from `/demo`, asks for its script. Default empty: no page asks for it. Without the service that script is an error in the console of every visitor. |
| `IOGRID_MAC_DOWNLOAD_URL` | web | The installer for a Mac that `/macs/new/get` and `/install` offer, an `https` address without a login: `https://releases.iogrid.org/latest/iogrid.pkg`. Set it only after `mac-release.yml` has published a package with Apple's signature ([ADR 0011](adr/0011-a-mac-joins-without-the-terminal.md)): macOS refuses any other. Default empty: only the command. |
| `IOGRID_MAC_VPN_DOWNLOAD_URL` | web | The package with the VPN alone that `/vpn` offers for a Mac, an `https` address without a login: `https://releases.iogrid.org/latest/iogrid-vpn.pkg`. Set it only after `mac-release.yml` has published `iogrid-vpn.pkg` with Apple's signature and the address answers. Default empty: `/vpn` says that the Mac is coming, and nothing links to a file. |
| `IOGRID_MAC_VPN_UPDATES_ITSELF` | web | `true` once the package at that address is version 0.1.24 or a newer one, which fetches the next version itself (ADR 0035), and not before: then `/vpn` says so under the steps for the Mac, and that whoever has an older one opens the package over it once. Default empty: it says nothing about new versions there. |
| `IOGRID_WINDOWS_VPN_DOWNLOAD_URL` | web | The same for a PC with Windows: `https://releases.iogrid.org/latest/iogrid-vpn-windows-x64.msi`. Set it only after a release has published that file, its sign beside the clock takes the code of a month, and the address answers. Then `/vpn` offers it, `/today`, `/install`, `/help` and `/soon/vpn` name Windows, and `/balance/vpn` says that a month works there. Default empty: all of them say that Windows is coming. |
| `IOGRID_LINUX_VPN_HAS_SIGN` | web | `true` once the package `iogrid-vpn` of our repositories for apt and dnf brings the panel and the sign beside the clock, and not before: then `/vpn` shows the panel and says how it is opened, and `/balance/vpn` where the code of a month goes in it. Default empty: on Linux the VPN is a command. |
| `IOGRID_ANDROID_VPN_DOWNLOAD_URL` | web | The app that `/vpn` offers for Android without a store, an `https` address without a login: `https://releases.iogrid.org/latest/iogrid-vpn.apk`. Set it only after a package with the app's own key lies there and the address answers ([mobile/android/RELEASE.md](../mobile/android/RELEASE.md)). Then `/vpn` offers it, `/today` and `/soon/vpn` name Android, and `/balance/vpn` says that a month works there. Default empty: all of them say that Android is coming. Once the Mac, Windows and Android each have an address, nothing is left to wait for, and `/soon/vpn` leads to `/vpn`. |
| `IOGRID_CONTAINER_FOLDER_URL` | web | The folder with the images for Docker and Podman that `/install` offers under Linux, an `https` address without a login: `https://releases.iogrid.org/latest/`. Set it only after a release has `iogrid-container-amd64.tar.gz` and `iogrid-container-arm64.tar.gz` ([ADR 0034](adr/0034-iogrid-as-a-container.md)) and both addresses answer. Default empty: `/install` does not speak of containers. |
| `IOGRID_VPN_CONTAINER_FOLDER_URL` | web | The same for the images with the VPN alone, which `/vpn` offers for some of the containers of a server: `https://releases.iogrid.org/latest/`. Set it only after a release has `iogrid-vpn-container-amd64.tar.gz` and `iogrid-vpn-container-arm64.tar.gz` ([ADR 0037](adr/0037-the-vpn-as-a-container.md)) and both addresses answer. Default empty: `/vpn` does not speak of containers. |
| `IOGRID_INSTALL_APP_ID` | web | The same app as Apple names it, `<prefix of ten characters>.<bundle identifier>`. With it `/.well-known/apple-app-site-association` says that iOS opens `/install/b` and `/install/i` in that app. It takes a while: Apple keeps a copy of this file for up to a day, and an iPhone asks for that copy when it installs or updates the app and about once a week. Default empty: no such entry. **Set it first, and `IOGRID_INSTALL_APP_URL` a day later:** without it the link opens the page again, and not the app that somebody has just got. |
| `BUILD_GATEWAY_URL` | gateway-bff | Where it asks for such a link for people who are signed in. Default `http://build-gateway:8080`. |
| `WORKLOADS_SVC_BUILDS_PER_MAC` | workloads-svc | Builds on one Mac at a time, for the iPhone and Android together: 1 (default) or 2. With 2 a Mac gets a second one only if its owner allows two (`ios_max_builds = 2`) and its memory carries both: with 16 GB a demo of an Android app beside a build for the iPhone, two for the iPhone only with 24 GB. |
| `BUILD_GATEWAY_INTERNAL_URL`, `BUILD_GATEWAY_DISPATCH_TOKEN` | workloads-svc | Address of `build-gateway` in the cluster, and the token that both services have. Without them no build is taken or handed to a Mac. |

An address without a bucket, or a bucket without an address, counts as no store: the log says `no object store set`, and which of the two there is. Address and bucket without keys stop the start.

The access key needs read, write, list and delete in this one bucket, nothing else. Give the bucket a rule that removes unfinished multipart uploads after a day, and none that deletes files by their age: what lies under `phones/` is the data of people's phones, and is kept for as long as they have them.

The network policy of `build-gateway` (section 6) lets it reach `iogrid-minio:9000` and addresses on the internet on 443. A store at another place inside the cluster needs a row in `infra/k8s/connections.yaml` and a rule first; until then it counts as away (7.5).

**A customer's API key for builds** he makes himself on the website, with the scope `builds` and, if he wants, a limit of GRID for 24 hours. `billing-svc` says whether it is good: while that is away such a key gets `503`, and the tool asks again. One from the operator also opens phones, links and programs. It is made by hand: a long random text (`openssl rand -hex 32`) as one more line `key=workspace:user:plan` in `BUILD_GATEWAY_STATIC_API_KEYS` of build-gateway, then a restart. `workspace` is the UUID of his workspace, which pays: any other text gets no order, and the log says so at the start. `user` is the customer's user id. The workspace needs credit before its first build ([section 8](#8-credit-for-ios-builds-and-alarms)). The key goes to the customer on a private way, never into Git or an issue. A key from the website that is not for builds gets `401 invalid_api_key`. The keys lie there in clear text. One is taken back by deleting its line and a restart. One with fewer than 24 characters is reported in the log at the start, by its workspace: replace it.

### 7.2 The edge

A source of 300 MB and a result of 500 MB pass the ingress as one request. Traefik 3 breaks a request off that takes longer than `entryPoints.websecure.transport.respondingTimeouts.readTimeout`, by default 60 seconds: set it to `3600s`. `0s` means no limit and is fine too. The services themselves end a transfer in which nothing moves for a minute, or that stays below 50 KB a second.

### 7.3 Order of an update

The services can go first and the Macs days later. Until then nothing is built, and nothing else changes for a Mac: the program 0.1.3 does not say that it knows the new way, so it gets no build. One that is ordered stays `queued` and costs nothing; `waiting_reason` says that no Mac is connected, or that the program on the connected ones is too old. After 24 hours it ends as `rejected`.

The image reroll changes images only, and not in the order that this release needs. Where it runs by itself after a merge, the new programs start with the settings from before, but builds do not work with those. So take from `main`, of one service after the other, `configmap.yaml` and `deployment.yaml` in `infra/k8s/base/<service>`: `kubectl diff -f`, then `kubectl apply -f`, never a whole overlay ([why](../infra/k8s/README.md#apply-paths)). A build that a new `build-gateway` hands to an old `workloads-svc` ends as `rejected`, so nobody orders one until step 5 is done.

**The services**

1. The bucket, the keys and the edge (7.1, 7.2). A service reads its settings when it starts.
2. The network policies of `providers-svc`, `workloads-svc`, `gateway-bff` and `build-gateway`, each as in section 6.
3. `providers-svc`, then `workloads-svc`, which asks it whether a Mac is trusted. Without the setting `BUILD_GATEWAY_INTERNAL_URL` in its `deployment.yaml` no build is taken or handed to a Mac.
4. `gateway-bff`. The mark of 7.4 has its route only there.
5. `build-gateway`, then the routes: without them neither a source nor a result gets through, nor what a Mac has signed (`…/statement`): then a build ends two minutes later, and without a signature. The files of a failed build have a route of their own (`…/artifacts-on-failure/{name}`) in both objects below: without it a Mac gives up after three tries, a customer gets `404`, and the build ends as it would without them. A build that the old `build-gateway` took is handed over from here on. Apply only the object that has changed, from `main`, and never the whole of `infra/k8s/traefik/ingressroutes.yaml`: the edge can have a rule that differs from the file on purpose. For what a customer asks (`…/lease`, `…/artifacts-on-failure/{name}`) it is `build-iogrid-org`, for what a Mac sends (`…/statement`, `…/artifacts-on-failure/{name}`) `api-iogrid-org-workloads`:
   ```bash
   yq 'select(.kind == "IngressRoute" and .metadata.name == "api-iogrid-org-workloads")' \
     infra/k8s/traefik/ingressroutes.yaml > route.yaml
   kubectl diff -f route.yaml     # one changed rule, the one with "statement"; with more, stop
   kubectl apply -f route.yaml
   kubectl -n iogrid get ingressroute api-iogrid-org-workloads -o yaml | grep -c on-failure
   ```
   The last line prints a number above 0. A request from outside proves nothing: without the rule another service answers it, with an error as well.

**The Macs**

6. The website, by hand like always: its image has the installer for the Macs. An older one sets up neither Tart nor Softnet, and every build waits then. Proof: `curl -fsSL https://iogrid.org/install/mac | grep -c Softnet` prints a number above 0.
7. The program on the Macs, 0.1.4 or newer: the install command with `IOGRID_IOS_RUNNER=tart`, without a code. The Mac then makes its image, which takes an hour or more: `iogridd ios-image list` shows how far it is, and it gets no build before that. In the end `iogridd status` says `iOS builds: ready`. Without that variable an update leaves builds off, also on a Mac that built before with `ios_runner = "auto"`. From 0.1.6 on the log of the first build that returns a file has the line `signed the results with the key SHA256:…`, and the files of a failed build come back. An older program goes on getting orders, without these two.
8. The trust mark (7.4) for our own Macs. Without it every build with an uploaded source or with secrets waits.
9. A release of the `iogrid` tool, the next one is `v0.1.6-cli`, never before step 5: it may use what only the new `build-gateway` has, and with `--signed-by` it does (`nonce`). Once customers have that release, `build-gateway` does not go back to an older one: it would refuse the orders of the new tool. Copy its `SHA256SUMS` into `.github/actions/ios-build/tool`. Customers get the commit that has them, not an older one.

**The way back**, until step 9, is the images from before, in any order. The tables stay as they are: the old programs work with them. The clean-up of the old `build-gateway` does not know the files of failed builds and deletes them after some minutes; results are safe. A build with an uploaded source waits until the new ones are back. Start the program on every Mac again afterwards: the old services hand builds out on a stream that it may not have opened again, and it does not see that from its side.

**Links for iPhones** (ADR 0005) came later, and their order is the network policies of `build-gateway` and `gateway-bff` (section 6), then the two images, then the volume of `gateway-bff` once more ([6.1](#61-which-service-calls), step 5) where 6.1 is done, and last the edge, `infra/k8s/traefik/ingressroutes.yaml`. Each step works with what was there before. Until `gateway-bff` has the volume, `build-gateway` counts its calls as `missing`, and the day of 6.1, step 6, begins anew after it. Without the last step nothing of it is open to the outside. Only two rules of that file have changed, `build-iogrid-org` and `api-iogrid-org`: an installation whose other rules differ on purpose applies these two alone, and reads `kubectl diff` of each first. The file also closes `/readyz`, `/v1` and all else of `gateway-bff` on `api.iogrid.org` that is not `/healthz`, `/api/v1` or `/status`; proof: `curl -s -o /dev/null -w '%{http_code}\n' https://api.iogrid.org/readyz` prints 404, and the same with `/healthz` 200. While a `build-gateway` from before still runs, it does not count these files. The way back is the images from before; the new tables stay, and links and installations work again with the next `build-gateway` that knows them.

**The calls for a renewal** (`/v1/installs/current` itself and `/v1/installs/events`) came after that: the image of `build-gateway`, then the rule `build-iogrid-org` of the edge once more. No table, setting or network policy changes, and pods with and without these calls run side by side. Proof from outside, without a key: `curl -s -o /dev/null -w '%{http_code}\n' https://build.iogrid.org/v1/installs/current` prints 401. While one of the two steps is missing it prints 404. The way back is the image from before; the rule of the edge may stay, and the two paths answer 404 again.

**Links for Android phones** came after that, in the same order: the image of `build-gateway`, the image of `web`, then the rule `build-iogrid-org` of the edge. Two tables and a column are added, no network policy changes. There is nothing to install while no build for Android is taken. One thing is new at the edge: the path of `/v1/install-files/<secret>/<name>.apk` is the right to fetch that file, for ten minutes, because a browser sends no key with a download. **An edge that writes down requests has to leave these paths out**, or its log holds what opens the files. Proof from outside, without a key: `curl -s -o /dev/null -w '%{http_code}\n' https://build.iogrid.org/v1/install-files/x/y.apk` prints 404 and `curl -s https://build.iogrid.org/v1/install-files/x/y.apk` says `link_unknown`; while a step is missing it says something else. The way back is the images from before: links for Android then say that they are not known, those for iPhones go on.

### 7.4 Check a Mac, and mark it as trusted

A Mac with the mark gets customers' private code, signing keys and phones, and its owner could read them. The pages call the mark "Checked by ioGrid". **We check by hand, within a day, and only Macs of people whom we have invited.** Say yes when all of this is true:

| What | Where you see it |
|---|---|
| ioGrid runs the Mac itself, or its owner is a person whom we have invited and whom one of us knows | The console shows the owner's id. His address: `kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres identity -Atc "SELECT email FROM identifiers WHERE user_id = '<owner id>' AND verified"`, and `invited list` ([Closed website](#closed-website)) |
| It has 16 GB of memory or more, or 8 GB and then it runs Android phones alone, and the disk for the work | The console shows the memory. The program measures the disk itself, and takes no order when there is too little space |
| It runs the newest released program | The console shows its version |
| The owner has accepted the terms for owners: he does not look into the apps and data of customers, and keeps none of them | He does it with his question. The console shows the version of the text, and the table `build_checks` of `providers-svc` has the time and the person |

**An owner asks** with "Ask us to look" on the page of the Mac (`/macs`). No mail goes out: look into the console every day: the open questions stand on `Today`, the longest first. Yes and no both need a reason, and the owner reads it there. After a no the owner can ask again. A question alone changes nothing about what the Mac gets.

**Without a question**, for a Mac of our own (one that is to do nothing but builds: [section 13](#13-a-mac-for-builds-and-nothing-else)), with the login of an administrator:

```bash
curl -sS -X PUT "https://api.iogrid.org/api/v1/admin/providers/$PROVIDER_ID/build-trust" \
  -H "Authorization: Bearer $ADMIN_JWT" -H 'Content-Type: application/json' \
  --data '{"trusted": true, "reason": "our own machine"}'
```

`"trusted": false` takes the mark away: the Mac gets no further build with private code or secrets, and one that it has not begun yet is taken back. A build that already runs there goes on; cancel it if it must stop. Links for iPhones (ADR 0005) to apps that it has built, and that nobody has used yet, stop working at once. That holds for good: when the Mac is marked again, only builds from then on count. The owner of the Mac sees the change with its reason in the audit log. A Mac that is paired again with a new key has to be marked again, also where it keeps its entry: its audit log then says "it was set up again", and its owner asks for the check on its page. Links to apps that it had finished before that go on, and what it had earned by then is paid out. A yes for such a Mac must say what you have looked at, with `"looked_at"`: the `set_up_at` from a `GET` of the same address, read before you look at the Mac. Without it, or when the Mac was set up once more since, the answer is `409 set_up_again` and nothing changes: look again. The console sends the time of the owner's question by itself. So has one that is paired with another account: that takes the mark from every older entry of the same machine, in the same step, and stands in their audit log. The mark goes to the id that the Mac has now. In the console a yes is taken back on the page of the Mac (`People`, then `Macs`).

**An owner removes his machine** on his overview, or `DELETE /api/v1/provide/machines/{id}` does it for him. From that moment nobody lets its key in:

- A build goes back into the queue and begins anew on another Mac. When that happens to it for the second time, it ends and costs nothing.
- A phone in use ends at once. Its customer reads that the Mac stopped and pays the minutes that he had; the owner gets his share of them. If `workloads-svc` does not answer at that moment, it ends with the next poll of the Mac, after some seconds, or, when the Mac is switched off, after about 15 minutes.
- What the machine has earned stays the owner's, and is paid out as before.
- The mark is gone. When he adds the same Mac again, it has its old id and has to be checked anew.
- The console keeps the machine in its list, as removed by its owner.

**A Mac that we give back** goes in this order: look that nothing of it waits or is payable (the second statement of [section 10.8](#108-earnings-go-into-the-balance), with its owner), remove it on its owner's page, then clean it. Never stop it and never take its mark away as a part of that: what it had earned and was not in the balance yet would stay out of it. Its line in `.github/our-macs.pub` goes too, so that no release takes a file that it has signed.

**That is no way around a stop by ioGrid.** A suspended machine that its owner removes stays suspended, and cannot be added again until an administrator has lifted that.

**An administrator stops a computer** with "Stop this computer" on its page in the console (`Network`, then `Computers`), with a reason that its owner reads. From then on it gets no new build, phone or program, no new VPN connection, and within about a minute no iPhone of somebody else comes to it for help with signing in. A build that runs there is finished, a phone that is open in the browser stays until its user closes it, and a customer's program without an end moves to another computer. "Let it work again" lifts it. The stop lies on the key of the computer: taking it out and adding it again, also under another account, changes nothing; in another account its owner reads that it is stopped, and not the reason, which was about somebody else. A computer whose owner has deleted the folder of the program makes a new key. In the same account it stays the same entry, known by the mark of its hardware, and stays stopped. In another account, or when it says no such mark, it is a new computer that is not stopped. When it has the same owner as a stopped one and the same name or internet address, `Network` says so above the list of computers, and the page of the computer names the stopped one: two computers of one home have one address too, so look at it before you stop the new one as well. It is not the suspension above, which voids the key and cuts off everything that runs at once.

The program stays on the Mac until somebody runs `iogridd uninstall` there. That does not tell the server: the machine then stands in the owner's list as not reachable until he removes it.

### 7.5 Limits

One customer must not be able to fill the store or the memory for all others. The defaults fit one node, `build-gateway` with 512 MiB of memory and a bucket of 6 GiB. Each is a whole number above 0:

| Setting | Default | What it limits | Answer |
|---|---|---|---|
| `BUILD_GATEWAY_MAX_SOURCE_MB` | 300 | one source | `413 too_large` |
| `BUILD_GATEWAY_MAX_RESULT_MB` | 500 | one result | `413 too_large` |
| `BUILD_GATEWAY_MAX_BUILD_MB` | 1000 | the results of one build and its files after a failure, together | `413 too_large` |
| `BUILD_GATEWAY_MAX_BUILD_FILES` | 50 | their number; the program on the Mac returns no more than 50 | `413 too_large` |
| `BUILD_GATEWAY_MAX_CUSTOMER_MB` | 2500 | all sources and results that are kept for one customer | `413 too_much_stored` |
| `BUILD_GATEWAY_MAX_STORED_MB` | 5000 | the same for all customers together | `507 store_full` |
| `BUILD_GATEWAY_MAX_CUSTOMER_APPS_MB` | two fifths of `_CUSTOMER_MB`: 1000 | of that, the apps that people of one workspace have sent from their own devices for "My phones". They stay as long as their phones | `413 too_much_stored` |
| `BUILD_GATEWAY_MAX_STORED_APPS_MB` | two fifths of `_STORED_MB`: 2000 | the same for all customers together. The rest stays free for builds, links and the orders of the phones | `507 store_full` |
| `BUILD_GATEWAY_MAX_INSTALL_MB` | 1000 | the files for iPhones of one customer. Of these a fiftieth of `BUILD_GATEWAY_MAX_STORED_MB`, 100 MB, is there for each customer for sure; what all have above that is limited to three tenths, 1500 MB | `413 too_much_stored`; `507 store_full` for whoever wants more than the sure part when the 1500 MB or the store are full |
| `BUILD_GATEWAY_PHONES_MAX_STORED_MB` | 1000 | the saved data of all phones together, each with the version before. **A share of its own:** it is not in `_MAX_STORED_MB` and takes no room from the builds, nor they from it. A phone is not opened when there is no room for its next save | to the Mac `507 store_full`; to the owner `store_full` |
| `BUILD_GATEWAY_PHONES_MAX_CUSTOMER_MB` | 500, and at most half of `_PHONES_MAX_STORED_MB` | of that, the share of one workspace. With more it opens no phone until it has deleted one. One save may have half of a share, for a phone keeps two. With what its open phones save a workspace can get above it: by a share for each phone that it may have open at a time (`BUILD_GATEWAY_DEMO_ORDERS` less one). So `_PHONES_MAX_STORED_MB` should be eight shares | to the owner `too_much_kept`; to the Mac `413 too_large` |
| `BUILD_GATEWAY_MAX_OPEN_BUILDS` | 20 | builds of one customer that have not ended | `429 too_many_builds` |
| `BUILD_GATEWAY_MAX_LOG_READERS` | 20 | connections of one customer that follow a log or wait for a build (`?wait=`), on each replica; all together have 100 there | `429 too_many_log_readers`, for all together `503 busy` |
| `BUILD_GATEWAY_MAX_LIST` | 100 | builds in one answer of `GET /v1/builds` | a shorter list |

`build-gateway` counts in its database (table `build_gateway_files`) what the store holds and what is on its way there, and decides before a transfer begins. A file that is sent again counts once. A replica that is stopped takes its unfinished files out of the count before it ends; what a killed one leaves, another one deletes after five to seven minutes. The quota of the bucket is only the last fence: MinIO measures it now and then, so several files can pass it at once. `BUILD_GATEWAY_MAX_STORED_MB` and `BUILD_GATEWAY_PHONES_MAX_STORED_MB` together have to be below that quota, and the quota below the free space of the disk, above all where the database's backups are on the same disk. The disk itself needs an alarm of its own; nothing here watches it.

**The store fills up.** From 80 % on, `build-gateway` logs `the store for the files of builds is nearly full` with each new file. At the limit builds that return something are refused with `507`, and one whose result finds no room ends as `failed` and is not charged. What helps, in this order:

1. Who has how much: `SELECT workspace_id, count(*), sum(bytes) >> 20 AS mb FROM build_gateway_files GROUP BY 1 ORDER BY 3 DESC;`, and the same with `build_gateway_install_files` for the files that iPhones install. Those stay as long as an installation is in force, up to a year after its last sign of life. Their maker can withdraw them (ADR 0005). Rows with `bytes = 0` take no room. The data of the phones is in `build_gateway_phone_files`, a share of its own.
2. A shorter `BUILD_GATEWAY_RETENTION_DAYS`, then a restart: what is older is deleted at once.
3. A larger bucket on a disk that has the space, then a larger `BUILD_GATEWAY_MAX_STORED_MB`.

**`the object store takes nothing more, although there should be room`**: the quota of the bucket, or its disk, is reached before `BUILD_GATEWAY_MAX_STORED_MB` is. Everybody hears `507` then, also whoever has room for sure. Put the three in order as above.

**`the makers use most of the room that each of them has for sure`** comes from 80 % of 1000 MB on, a fifth of the store: about 8 customers with 100 MB of apps on iPhones each. Beyond that nobody is refused, and the files take the room of the builds. So make the store larger before it comes to that (number 3 above).

**The share of the phones fills up.** From 80 % on the log says `the store for the data of phones is nearly full` with each save. Act then: at the limit a phone that is open cannot be saved any more, and its owner loses what he did since the last save. Raise `BUILD_GATEWAY_PHONES_MAX_STORED_MB`, after the quota and the disk.

Never delete objects in the bucket by hand: the count does not see it, and the build still lists the file. Under `phones/` it is somebody's phone.

**The store does not answer.** `build-gateway` logs `the object store does not work` with the reason. It answers `507 store_unavailable` to a file that comes in and `503 store_unavailable` to one that is asked for. A build that ends because of it is `failed` and is not charged. One whose command has failed is charged as always, also when the files that it wanted to return for that case find no store.

**An order that is sent twice.** `build_gateway_orders` has the `Idempotency-Key` of each order with its build, for 24 hours. A workspace gets `422 idempotency_key_reused` when it sends another order with a key of that time: it has to take a new key.

### 7.6 Demos in the browser

What they are and why: [`adr/0006-demo-in-the-browser.md`](./adr/0006-demo-in-the-browser.md). They are off, and `demo-gateway` has no pod. Switch them on only where a demo has worked on a real Mac, and where 7.1 is done, `BUILD_GATEWAY_SECRETS_KEY` too: without that key or the object store every demo ends with `start_failed`, and only the log says why.

**On**, in this order:

1. The token that the two services share, made where nobody sees it:

   ```bash
   openssl rand -hex 32 > /dev/shm/token
   kubectl -n iogrid create secret generic demo-gateway-secrets --from-file=DEMO_GATEWAY_TOKEN=/dev/shm/token
   shred -u /dev/shm/token
   ```

2. The network policies of `build-gateway` and `demo-gateway`, as in section 6. The new `workloads-svc`, then the new `build-gateway`: an older `workloads-svc` works, but does not let builds go first. The images alone are not enough: take `configmap.yaml` and `deployment.yaml` of `build-gateway` as in 7.3, because the token and the addresses of the page and for the machines are new there. Read `kubectl diff` first: besides the image and `restartedAt` it only adds lines. If it takes one away, a setting that somebody has made by hand (the object store, for example), stop: builds need it. Proof: `kubectl -n iogrid get deployment build-gateway -o yaml | grep -c demo-gateway-secrets` prints a number above 0, and `kubectl -n iogrid get configmap build-gateway-config -o yaml | grep -c 'BUILD_GATEWAY_DEMO_[PD].*_URL: '` prints 2.
3. `kubectl apply -k infra/k8s/base/demo-gateway`, then `kubectl -n iogrid scale deployment/demo-gateway --replicas=1`. Proof: `kubectl -n iogrid get deployment demo-gateway` shows `1/1`. With `0/0` there is no pod, and `rollout status` is content with that too.
4. `infra/k8s/traefik/ingressroutes.yaml`. Proof: `curl -sS -X POST https://build.iogrid.org/v1/demos -d '{"reference":"x"}'` answers `switched_off`, no longer `404`. For the sockets: `curl -sS https://build.iogrid.org/v1/demos/x/view` answers `there is no such demo`. Without the route, or at another service, it is `404 page not found`.
5. The website, by hand like always (7.3, step 6): its image has the page. Proof: `curl -s -o /dev/null -w '%{http_code}\n' https://iogrid.org/demo` prints 200.
6. Only when every pod of `build-gateway` is the new version, because an older one drops what is new in an order: `BUILD_GATEWAY_DEMOS: "on"` in `build-gateway-config`, then a restart of `build-gateway`. A demo that is started in the seconds in which pods with `off` still run may end with `switched_off`. Without the token it does not start and says so; the old pod keeps running. Proof: the first call of step 4 answers `link_unknown`. The log of the new pod names workspace and user of each key, never the key: `kubectl -n iogrid logs deployment/build-gateway | grep 'static api key registered'`. Keys with the same user share 2 places and one turn, so each customer needs a user of his own there (7.1).
7. A build of an app for the simulator, a link to it, and the link opened in a browser ([how](./how-to/show-an-app-in-the-browser.md)).

**Off**, for all at once: `BUILD_GATEWAY_DEMOS: "off"` and a restart of `build-gateway`. What runs ends within 5 seconds of the new pod's start with `switched_off`, and the machines are taken away. One link: its maker, or an operator with `UPDATE build_gateway_demo_links SET ended_at = now() WHERE id = '…';` (then a phone that runs goes on until its owner ends it: `GET /v1/demos` and `DELETE /v1/demos/{id}` with his key). One phone whose owner cannot do that any more: `UPDATE build_gateway_demos SET status = 'ended', reason = 'switched_off', ended_at = now() WHERE id = '…' AND status <> 'ended';`, and its machine is taken away. All phones of a workspace, for example one that was deleted: freeze it ([section 8](#8-credit-for-ios-builds-and-alarms)), and they end within about 5 minutes, charged. An older image of `build-gateway` only after that, when no demo is open any more: it knows none of this, so a demo's build would go on to its end, and it deletes results after 3 days also when a link still needs them.

**While they are on, two values are not those of `main`:** `replicas: 1` of `demo-gateway` and `BUILD_GATEWAY_DEMOS: "on"`. Whoever applies one of the two files again switches the demos off; `kubectl diff` shows it before.

| Setting | Service | Default | What it is |
|---|---|---|---|
| `BUILD_GATEWAY_DEMO_ORDERS` | build-gateway | 1 | demos that have a machine at a time; the others wait in the line. Below the number of builds that all Macs can run at once. A phone has no time limit: one that runs has its place until its owner ends it or has no credit left, and with 1 everybody else hears after `_WAIT_MINUTES` that there was no Mac. With more than 1 raise `_PER_WORKSPACE` too: 2 fits one machine, where a third visitor of the same maker would wait for about half an hour |
| `WORKLOADS_SVC_DEMOS_WAIT` | workloads-svc | `one-mac` | when demos go behind every build that waits: `one-mac` = while only one connected Mac could run the demo and one of these builds (a Mac with 8 GB runs none, so it does not count), `always` or `never`; `first` = a demo gets the next free Mac, until a build has waited for 30 minutes |
| `WORKLOADS_SVC_POLL_WAIT` | workloads-svc | `9s` | how long the question of a Mac waits for something new, so that an order is answered at once: from `0s` (each question is answered at once, and an order waits up to ten seconds for the next one) to `10s` |
| `BUILD_GATEWAY_DEMO_OPEN` | build-gateway | 20 | demos in all, with those that wait: `503 busy` |
| `BUILD_GATEWAY_DEMO_PER_WORKSPACE` | build-gateway | 2 | of one workspace at a time, and of one person in all his workspaces: `429 too_many_for_workspace` |
| `BUILD_GATEWAY_DEMO_LINKS_PER_BUILD` | build-gateway | 5 | links of one build that live. The results of a build are kept as long as one of them does |
| `BUILD_GATEWAY_DEMO_START_MINUTES`, `_WAIT_MINUTES` | build-gateway | 15, 30 | from the begin on the Mac to the picture; in the line, which there is only while a connected Mac could run it. A phone that shows its picture has no time limit. `_MINUTES`, `_IDLE_SECONDS`, `_LINK_DAYS`, `_LINK_STARTS` and `_PER_WORKSPACE_DAY` are not read any more: the maker of a link may set such a limit for himself, nobody else does |
| `BUILD_GATEWAY_DEMO_FREE_START_MINUTES` | build-gateway | 60 | a phone costs from its first picture on. In 24 hours the starts of a workspace, and of a person, may take so many minutes longer than they had phones; then `429 too_many_starts`. The phones that somebody owns and those of his links count each by themselves. A start that failed after our program was there counts for 5 minutes at most, so 12 of them in a day are allowed. After a fault of ours that made more of them fail, raise it for a day |
| `BUILD_GATEWAY_DEMO_PAGE_URL`, `_DEVICE_URL`, `_KIT` | build-gateway | | the page of the website, the base address for the machines (`wss://`), the program for them. That one is built from `demo-device/` into the image, which also sets `_KIT` |
| `BUILD_GATEWAY_DEMO_KIT_ANDROID` | build-gateway | | the program for the machines that show Android apps (7.7). Without it there are no demos of those |
| `BUILD_GATEWAY_DEMO_DIRECT` | build-gateway | on | whether a visitor and his machine may look for a direct way to each other ([ADR 0006](./adr/0006-demo-in-the-browser.md), section 12). `off`, and a restart: also the demos that run go on through `demo-gateway`, within 5 seconds. The owner of a Mac can switch it off for his machine alone: on the page of `iogridd services`, or `iogridd configure --demo-direct no` |
| `BUILD_GATEWAY_DEMO_STUN` | build-gateway | `stun.cloudflare.com:3478,stun.l.google.com:19302` | the servers that tell each side its outer address, up to four. They see both addresses, and nothing of the demo. When none answers all goes through `demo-gateway` |
| `BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES` | build-gateway | the workspace of `BUILD_GATEWAY_STATIC_WORKSPACE` | the workspaces that may have an iPhone on "My phones", as UUIDs with commas (#865). All others may have Android phones. A value that is no UUID stops the start |
| `BUILD_GATEWAY_PHONES_KEY`, `_PHONES_MAX_STORED_MB`, `_PHONES_MAX_CUSTOMER_MB` | build-gateway | , 1000, 500 | the data of the phones, below, 7.1 and 7.5 |
| `BUILD_GATEWAY_PHONES_DATA` | build-gateway | `android,ios` | the platforms whose phones keep their data; `off` for none. A phone that has some is not opened then, rather than empty |
| `BUILD_GATEWAY_PHONES_WHOLE` | build-gateway | `off` | the platforms (`android,ios`, or one of them) on which the phone of its owner begins at its home screen and has as many apps as he puts on it ([ADR 0008](./adr/0008-phones-that-stay.md), section 12). Name a platform only when its phone has passed the trial on a real Mac, with a picture of the home screen that has his apps on it; a new image alone switches nothing on. `off` for none, and a restart: each opens with its oldest app and nothing else, as that of a visitor always does, and no app can be added. Nothing is lost by that. **This is the way back, not the image before.** That one cannot open an iPhone whose data was saved as a whole phone. And, for Android too, it does not know that a phone needs the files of more than its oldest app: within days it can let one go. Then the phone ends with `app_gone` until its owner has added that app again or taken it off; what is saved stays |
| `DEMO_GATEWAY_ORIGINS` | demo-gateway | `https://iogrid.org` | the websites whose page may connect |
| `DEMO_GATEWAY_SOCKETS`, `_STRANGERS` | demo-gateway | 400, 100 | sockets in one pod; visitors who have not shown a key yet, and as many devices whose key is not checked yet |
| `DEMO_GATEWAY_STOP_MINUTES` | demo-gateway | 5 | how long a pod may take to stop. It gives its phones to the next pod at once, and needs the time only when `build-gateway` does not answer. `terminationGracePeriodSeconds` is a minute more than this and the `preStop` hook |

None of the limits counts the address of a visitor: behind our entries all have the same one.

**A new `demo-gateway` with a new field in its calls** comes after the new `build-gateway`: that one refuses a call with a field that it does not know, and then no demo gets its picture.

**The release in which phones lose their time limit** goes the other way round, and has no such field: `workloads-svc`, then `demo-gateway`, then `build-gateway`. An older `workloads-svc` refuses an order that says 63072000 seconds, which stands for "no limit", and an older `demo-gateway` ends a phone whose page is closed. For a few minutes in the roll-out of `build-gateway` its old pod still ends phones after 10 minutes. Links that were made before keep the day and the number of starts that their maker was told, and are over within a week.

**The release in which phones outlive their lines** begins with `billing-svc`: `build-gateway` tells it at the end of a phone how long that had no line (`idle_seconds`), and an older one refuses a field that it does not know. Nothing is lost then, `build-gateway` says it again every minute; but the credit of that phone stays reserved until the new one is there. Then comes `build-gateway`: its image has the new program for the machines, and it adds a column and a table (`build_gateway_demo_gaps`). The website goes with it or before it: a page of before knows neither `reconnecting` nor `away`, and shows a still picture without a word. Wait until all its pods are new (`kubectl -n iogrid rollout status deployment/build-gateway`). Then `demo-gateway`. **Its `terminationGracePeriodSeconds` is 370 now, in `infra/k8s/base/demo-gateway/deployment.yaml` and in the values of the chart. Never give that number to an older image:** it cannot give its phones away, and would be killed with them after 370 s. It had 604870 (seven days), and 720 in the chart. The new one works with either number. In between everything is as before: a new program that the old relay does not answer goes on without its second key, and so ends when its line breaks. **The image reroll goes by its own order.** That breaks nothing, whichever of the two is ready first: a new `demo-gateway` sends an older `build-gateway` no field that it does not know. But a phone that starts before both are new cannot come back, for as long as it runs. So for this release [hold the reroll](./operator/image-roller.md#hold-it) and set the image of `build-gateway` by hand first. Pods of `demo-gateway` from before keep their seven days, because that number is in the pod itself: they stand in `Terminating` until their last phone has ended, once more. The way back is `demo-gateway` first, its old number of seconds (604870) with the old image, then `build-gateway`, then `billing-svc`; the columns and the table stay. A phone that runs at that time ends when its line breaks, as before, and time without a line is charged like any other, also that of before, because an older `build-gateway` does not know gaps.

**The release in which the start of a phone is free** changes `build-gateway` and the words of the website, and neither the database nor another service: the ledger is told other moments in the same call. So `build-gateway` first, and the website after it, which promises it. While the old pod still runs beside the new one it takes slices that count from the begin of the machine: a phone that is open in this time may be charged its whole start, and one that ends on the old pod is charged as before. So keep the time short: an ordinary roll-out has both for less than a minute. Do not leave it half done (`kubectl -n iogrid rollout status deployment/build-gateway`), and go back when the new pod does not become ready. If both close the same phone, the ledger keeps the first number and raises `close_with_other_numbers`: nothing to repair. The way back is the older website first, then the older `build-gateway`: phones that are open then are charged from the begin of their machine again.

**The release in which a phone has a home screen** goes in this order: `demo-gateway`, `build-gateway`, `gateway-bff`, website. `demo-gateway` comes first because it passes on which buttons a phone has: an older one leaves them out, and then there is no "Home" in the menu. While an old pod of `build-gateway` still runs, it opens a phone with its oldest app alone, and the data of the others is carried along. An iPhone that was already saved as a whole one it does not open: its owner reads that nothing is lost, and tries again.

*To switch it off while phones are open:* `BUILD_GATEWAY_PHONES_WHOLE: "off"` and a restart of `build-gateway`; nobody has to be sent away first. A phone that is open stays as it is, home screen and all, and is saved whole when it is paused. From its next opening on, a phone with two apps shows the older one and nothing else. The other app stays in what is saved, with its data, and both are there again when its platform is named again; until then the card shows no list and takes no app. One phone does not open meanwhile: an Android phone whose owner has set a screen lock, for no app begins behind it (read in the program, not tried). It costs him nothing, and nothing of it is lost.

*The file says the same:* `infra/k8s/base/build-gateway/configmap.yaml` names both platforms since both have passed on a real Mac. Who takes one back by hand changes the file too, for whoever applies the base names it again.

**The release in which a phone gets cheaper after 20 minutes** ([ADR 0004](./adr/0004-paying-for-builds.md), section 5) goes in this order: `billing-svc`, `payout-svc`, `build-gateway`, the website. `billing-svc` brings migration 0022 (one table, more columns, two rows of `price`) and gives `payout-svc` the right to read the new columns at its start. Nothing changes for anybody yet: only a new `build-gateway` says which phone a reservation is for. **`payout-svc` has to be new before it does.** An older one does not find the owner's part right for a phone with two prices, pays that owner nothing and raises an alarm; nothing is lost, the new one pays it. A phone that is open during the roll-out keeps 0.5 GRID a minute until it is opened again, so its owner pays more than the page now says: the step below ends that. The image reroll goes by its own order, so with it one more thing can happen: a phone that somebody opens before the new `billing-svc` answers also stays at 0.5 GRID, until it is paused. Within some minutes the new `build-gateway` charges the first day of what is saved in the phones: `SELECT count(*), sum(amount) FROM credit_entry WHERE kind = 'storage';` in the database of `billing-svc` says for how many. A workspace without enough credit for it is not charged and nothing of it is deleted: `SELECT id, unpaid_since FROM build_gateway_phones WHERE unpaid_since IS NOT NULL;` in the database of `build-gateway`.

*Then end what is still open at the old price.* Such a phone costs up to 720 GRID a day instead of about 24, and nothing ends it by itself. Do this in every roll-out of this release, also after the script, as soon as both services are new (`kubectl -n iogrid rollout status deployment/billing-svc`, then the same for `deployment/build-gateway`), in the database of `build-gateway`:

```sql
UPDATE build_gateway_demos d SET status = 'ended', reason = 'moving', ended_at = now()
  FROM build_gateway_demo_links l, build_gateway_builds b
 WHERE l.id = d.link_id AND l.owned AND b.id = d.order_id AND d.status <> 'ended'
   AND b.credit->>'open' = 'true' AND b.credit->>'phone_id' IS NULL;
```

It ends the openings of "My phones" whose reservation names no phone, and nothing else: no link, and no phone that already has the new price. Each of them is saved first. Its page says that its machine gets an update and asks its owner to open it again; it does not open by itself. The new opening begins its day, with 20 minutes at 0.5 GRID. A phone on its owner's own Mac may be among them, although it cost nothing. When this says 0, after ten minutes at the most, none is left:

```sql
SELECT count(*)
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id JOIN build_gateway_builds b ON b.id = d.order_id
 WHERE l.owned AND NOT d.order_done AND b.credit->>'open' = 'true' AND b.credit->>'phone_id' IS NULL;
```

*Together with the release of the home screen* it is one order: `demo-gateway`, `billing-svc`, `payout-svc`, `build-gateway`, `gateway-bff`, the website. `demo-gateway` and `billing-svc` do not wait for each other; `build-gateway` waits for the three before it.

*Back:* the older website, then the older `build-gateway`. From then on every new opening costs 0.5 GRID a minute, and storage nothing. Then wait until no phone with two prices is open: `SELECT count(*) FROM credit_hold WHERE phone_id <> '' AND closed_at IS NULL;` in the database of `billing-svc` says 0. An older `billing-svc` can neither go on with such a reservation nor close it: it is refused by the database, and the credit stays reserved until the new one is back. Then `payout-svc` and `billing-svc`. Do not wait until all owners are paid for their phones with two prices: whoever has set no wallet, or has less than 1 GRID together, is not paid at all, so that may never be. An owner with such a part who is not paid yet waits until the newer `payout-svc` is back, for the older one refuses his payout; what he earns meanwhile waits with it, and nothing of it is lost. The table and the columns stay, and the migration does not go back.

*False alarms after that:* an older `billing-svc` counts each minute of a phone at the full price when it looks at its books, at its start and once a day. So it raises `Build …: its earning does not fit its charge and its refund.` for each phone that had minutes at the low price, once, although nothing is wrong. These lines, in the database of `billing-svc`, count them with their own prices and name what is really wrong:

```sql
SELECT h.build_id
  FROM credit_hold h JOIN earning e ON e.build_id = h.build_id
 GROUP BY h.build_id
HAVING sum(e.minutes) <> greatest(h.charged_minutes, h.earned_minutes)
    OR sum(e.low_minutes) <> CASE WHEN h.closed_at IS NULL THEN h.earned_low ELSE h.charged_low END
    OR sum(e.charged) <> sum(minutes_cost(h.price, h.low_price, e.minutes, e.low_minutes))
    OR bool_or(e.provider_id <> h.provider_id)
    OR coalesce(sum(e.charged) FILTER (WHERE e.reversed_at IS NOT NULL), 0) <>
       coalesce((SELECT sum(r.available) FROM credit_entry r WHERE r.kind = 'refund' AND r.reference = h.build_id), 0);
```

An alarm with this text is true when its build is in the list, and false when it is not: close it. A refund of such a phone is refused in the meantime: give the customer credit by hand.

Whoever went back while a phone with two prices was still open gets a second one: `The balance of workspace … does not fit its entries and its open holds.` It is false when that workspace has a row in `SELECT workspace_id, build_id FROM credit_hold WHERE phone_id <> '' AND closed_at IS NULL;`.

There is one alarm for a build or a workspace and never a second, so a false one, also when it is closed, hides a true one that comes later. While the older `billing-svc` works, run the lines above once a day. When the newer one is back and no pod of the older one is left, take both kinds away and restart `billing-svc`: it looks at its books at its start, and raises again what is really wrong.

```sql
DELETE FROM alarm
 WHERE kind = 'books_do_not_balance'
   AND (text LIKE 'Build %: its earning does not fit its charge and its refund.'
     OR text LIKE 'The balance of workspace % does not fit its entries and its open holds.');
```

**Links that ended by a fault of ours.** Three starts in a row without a picture end a link, also when our Macs or the program for them
were the reason. When that is repaired, this opens those of the last day again, in the database of `build-gateway`:

```sql
UPDATE build_gateway_demo_links SET ended_at = NULL, ended_why = '', failed_starts = 0
 WHERE ended_why = 'app_does_not_start' AND ended_at > now() - interval '1 day' AND expires_at > now();
```

**"My phones"** (`/phones`, [ADR 0008](./adr/0008-phones-that-stay.md)) is on wherever demos are, and off with them. It needs four things more:

1. The edge leads `PUT https://build.iogrid.org/v1/phones/apps/<32 characters>` to `build-gateway`: a customer's browser sends its app there, past the website. The rule is in `infra/k8s/traefik/ingressroutes.yaml` and `infra/k8s/gateways/httproute-build.yaml`. Proof: `curl -sS -X PUT https://build.iogrid.org/v1/phones/apps/00000000000000000000000000000000` answers `bad_permit`, not `404 page not found`. The time limit of 7.2 holds for it: with Traefik's 60 seconds an app from a slow line never arrives, and the page says that the connection broke.
2. `gateway-bff` and the website of the same release, after `build-gateway`.
3. `BUILD_GATEWAY_DEMO_ORDERS` is for all customers together. **With 1 one open phone keeps every other one waiting for as long as its owner pays**, so raise it to the number of phones that the Macs carry beside the builds. From 2 on a workspace, and a person in all his workspaces, has at most one open phone fewer than that, 2 of 3 (`429 too_many_for_workspace`). The demos of his links come on top: they have the number of `_PER_WORKSPACE`.
4. Android is on (7.7). An iPhone is only for the workspaces of `BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES`, so without Android nobody else can make a phone: the page then says that new phones are switched off, and asks for no file.

An app that a customer sends is a finished build without a Mac in the list of his workspace. It is counted and kept like any other result (7.5), for as long as a phone has it. *Back:* first pause every open phone, or it goes on and is charged while no page is left to pause it. Wait until `SELECT count(*) FROM build_gateway_demos WHERE saves AND NOT order_done;` says 0: until then phones are being saved, and an older `build-gateway` takes their machines away. Then the older website and `gateway-bff`. An older `build-gateway` knows the openings as demos; the table `build_gateway_phones` stays and does no harm.

```sql
UPDATE build_gateway_demos SET status = 'ended', reason = 'paused', ended_at = now(), order_done = order_id IS NULL AND claimed_until < now()
 WHERE status <> 'ended' AND link_id IN (SELECT id FROM build_gateway_demo_links WHERE owned);
```

**What people do in their phones is kept** from the day on which `BUILD_GATEWAY_PHONES_KEY` is set, for each phone from its next opening on. Before that the page says that it is not. In this order:

1. An image of `build-gateway` from a commit that has the folder `demo-device/internal/keep`: the program for the machines comes with it, and an older one saves nothing while the page says that it does. Then `gateway-bff` and the website of the same release.
2. The edge leads the calls of the machines to `build-gateway`. Proof: `curl -sS -X POST https://build.iogrid.org/v1/phones/00000000000000000000000000000000/openings/1/begin` answers `phones_unavailable`, not `404 page not found`. The time limit of 7.2 holds for a save too.
3. Room for `BUILD_GATEWAY_PHONES_MAX_STORED_MB` beside the builds, in the quota and on the disk (7.5). **The store is all there is of a phone, and no service makes a copy of it.** As long as it is `iogrid-minio`, it lies on one disk of one node, and with that disk every phone is empty. Before customers rely on it, take a store that does not hang on one disk (7.1), or let a job off that node copy at least once a day: every database with `pg_dump`, and of each phone that is not deleted the two versions that count (`build_gateway_phone_files` against `version` and `version_before` of `build_gateway_phones`). The files are sealed, so their key is never beside them. Keep database copies 30 days at most, and let the files of a deleted phone go within 7 days: the privacy page promises both. A copy counts when it was read back into an empty database and the rows were compared.
4. The key, made where nobody sees it, without the end of a line. **Its copy comes before its first use:** put it into the password store of whoever runs the service, by hand.

   ```bash
   (umask 077; openssl rand -hex 32 | tr -d '\n' > /dev/shm/phones-key)
   kubectl -n iogrid create secret generic build-gateway-phones-key --from-file=BUILD_GATEWAY_PHONES_KEY=/dev/shm/phones-key
   shred -u /dev/shm/phones-key
   ```

5. `kubectl apply` of `deployment.yaml` of `build-gateway`, or its restart where it has the setting already. Proof: its log has `phones in the browser that stay` with `"data":true`, and the call of step 2 answers `bad_key`.
6. Open a phone, write something, pause it, open it again. Pause it.
7. **The proof that the copy opens what the original has sealed, before the first customer.** Take the key out of the password store, by hand, into `/dev/shm/phones-key` (`umask 077` first), and put it in the place of the original:

   ```bash
   kubectl -n iogrid create secret generic build-gateway-phones-key --from-file=BUILD_GATEWAY_PHONES_KEY=/dev/shm/phones-key --dry-run=client -o yaml | kubectl replace -f -
   shred -u /dev/shm/phones-key
   kubectl -n iogrid rollout restart deploy/build-gateway
   ```

   The log has `phones in the browser that stay` with `"data":true` again, and the phone of step 6 opens with what was written in it. From here on the service runs with the copy, so there is no other key that anybody could miss. If the log says `do not fit` instead, the copy is not the key. Nobody has lost anything yet: empty the phone with the statements below, delete the Secret and begin again at step 4.

*Who can read it:* whoever has both the database and this key, so whoever rules `build-gateway` or the cluster. The store alone, or a backup of the database alone, is worth nothing. The owner of the Mac where a phone is open can look into it while it is open.

*Back:* first end what is open, or everybody who has a phone open loses what he does in it from the restart on. The pages say that it was for an update, and each phone is saved. When the second statement says 0, after a quarter of an hour at the most, go on:

```sql
UPDATE build_gateway_demos SET status = 'ended', reason = 'moving', ended_at = now() WHERE status <> 'ended' AND saves;
SELECT count(*) FROM build_gateway_demos WHERE saves AND NOT order_done;
```

Then `BUILD_GATEWAY_PHONES_DATA: "off"` and a restart. Nothing is saved any more and nothing is deleted. A phone that has data is refused with `data_unavailable`, and opens as it was when the setting is gone; the others go on without. An older image of `build-gateway` knows nothing of the data and **opens every phone empty**. It does not touch what was saved: with the new image it is there again.

| In the log of `build-gateway` | What it is |
|---|---|
| `the settings BUILD_GATEWAY_PHONES_* do not fit to the data of the phones …` | another key or another store than before. No phone with data is opened, and nothing is lost: put the old one back. For a move to another store copy everything under `phones/` first, while `_PHONES_DATA` is `off` |
| `a phone could not be opened with its data`, `"why":"unreadable"`; `the data of a phone is damaged in the store` | its owner is asked whether he wants the version before. Two phones in a day: look at the store |
| the same, `"why":"other_system"` | the image of that Mac is older than the data: take a newer one there. Until then the phone stays as it is |
| `the end of an opening is in no save` | somebody has lost up to five minutes, and reads it on his page. `not_sent`: the line of the Mac or the store; `too_large`: a phone with more than half of the share of its workspace (7.5) |
| `the data of a phone cannot be reached` | the store does not answer, see 7.5 |
| `the store of the phones has nothing of what the database names as saved last` | the database was set back, below |
| `the store for the data of phones is full, so a phone is not opened` | nobody who has none open gets one, for he could not save it. 7.5: more room |

*The database is set back* to an earlier day: a phone that was used since then names a version that was deleted. Its owner is asked for the version before, and if that is gone too it opens no more. **What he saved last still lies in the store**, under `phones/<id of the phone>/`, in files that no row of `build_gateway_phone_files` names, and the key in the row of the phone opens them. No program brings them back yet, and nothing deletes them. The statements below delete that key, and with it the last chance: so ask the developers first.

**Only then, and only when he has said so,** or when the key is lost for good, this makes a phone empty that opens again. What it had is deleted within minutes, for good. *When the key is lost* every phone needs it, so leave out both `WHERE`, then restart `build-gateway`: as long as one of the ten phones that were saved last has the old key, its log says `do not fit`, and nothing is kept for anybody, nor for a phone that is empty already.

```sql
UPDATE build_gateway_phones SET version = 0, version_before = 0, data_key = NULL WHERE id = '<id of the phone>';
UPDATE build_gateway_phone_openings SET why = '' WHERE phone_id = '<id of the phone>';
```

**Before a Mac is restarted or switched off**, end what is open on it. Its program stops its machines without a warning, and a phone that keeps its data loses what came after its last save, up to five minutes. An update needs nothing of this: the installer and the update by itself do it.

1. On the Mac: `iogridd pause`. It gets nothing new, and a build goes to its end. The phones on it read that their machine is needed, end after 70 seconds as `moving` and are saved. Go on with step 3.
2. Only with a program up to 0.1.19, where phones go on during a pause: in the database of `build-gateway`, with the id of the Mac. The pages say why, without a warning before, and each phone is saved:

   ```sql
   UPDATE build_gateway_demos d SET status = 'ended', reason = 'moving', ended_at = now()
     FROM build_gateway_builds b
    WHERE b.id = d.order_id AND b.record->>'provider_id' = '<id of the Mac>' AND d.status <> 'ended';
   ```

3. Wait until this says 0. It takes about as long as an upload of the data, ten minutes at the most:

   ```sql
   SELECT count(*) FROM build_gateway_demos d JOIN build_gateway_builds b ON b.id = d.order_id
    WHERE b.record->>'provider_id' = '<id of the Mac>' AND NOT d.order_done;
   ```

4. Restart it, then `iogridd resume`.

An owner who switches off his Mac without this costs his customers those minutes. They read from when on. Nothing of this is needed either when he only changes what his Mac does for others, at the Mac or under "Your machines" ([ADR 0011](adr/0011-a-mac-joins-without-the-terminal.md)).

**The release in which a phone hears that its machine is needed** goes in this order: `build-gateway`, which adds the column `moves_at` by itself; the website; `providers-svc`; then the new version of the program for the computers. `demo-gateway` stays as it is. Each part goes on as before with an older one beside it. With an older `build-gateway` phones end without the 70 seconds. With an older website the countdown says only that the phone ends soon, and it does not open again by itself.

**After an update of `demo-gateway`** the old pod is gone within seconds. Its log says `demo released, the pod stops` for each phone, the one of the new pod `demo taken` and `the device of a demo is back`. The visitor sees a still picture for a moment. The same holds for a drain of its node. A pod that crashes, or `kubectl delete pod --force`: the phones are back as soon as the old lease is over, 30 seconds at most.

**When `build-gateway` or its database is away** the phones that run go on for as long as that takes, and nobody has to do anything. New ones wait. The log of `demo-gateway` says it once for each phone: `cannot renew the lease of a demo, it goes on without that`, and later `the lease of a demo can be renewed again`. For two minutes after that `build-gateway` ends no phone because of a time, and one that no pod of `demo-gateway` has yet is neither charged nor ended.

**What to look at:** `/metrics` of `demo-gateway` has `demo_gateway_demos`, `demo_gateway_sockets`, `demo_gateway_strangers`, `demo_gateway_demos_ended_total` by reason, `demo_gateway_pictures_total` by result, and `demo_gateway_device_lines_total` with `lost` and `back`: the difference is what ended while it was away, or is away right now. Which phones are away now, and since when, in the database of `build-gateway`: `SELECT demo_id, lost_at FROM build_gateway_demo_gaps WHERE back_at IS NULL;`. Such a phone ends by itself only when its Mac was not heard of for 15 minutes, when its maker has set a limit, or when nobody pays: after 20 minutes and a twentieth of its time it is charged again ([ADR 0004](./adr/0004-paying-for-builds.md), section 4). After a longer fault of ours give the credit back ([Credit](#8-credit-for-ios-builds-and-alarms)). A phone that is away for long again and again while its Mac is well may be an app that silences our program. When the Mac is well and the machine does not come back, the maker of its link ends it (`DELETE /v1/demos/{id}` with the key), or the owner of a phone of "My phones" pauses it on the website. The direct way has its own: `demo_gateway_direct_tries_total` with `begun`, `direct` (the visitor sees the picture), `failed` before that and `lost` after it, and `demo_gateway_direct_pictures_total` and `demo_gateway_direct_picture_bytes_total`. `direct` divided by `begun` says for how many visitors it works; nearly none for an hour: ask the STUN servers from another net. No address is in a metric or a log. Many `device_lost` or `start_failed`: read the log of the order, `GET /v1/builds/{id}/logs` with the id from the line `demo ordered` of `build-gateway`; no key gets that of a phone of "My phones" ([ADR 0013](./adr/0013-an-agent-uses-a-phone.md)), so in the database of `build-gateway`: `SELECT text FROM build_gateway_logs WHERE build_id = '…' ORDER BY seq;`. Many dropped pictures: visitors with slow lines, no fault here. What the visitor did or typed is nowhere.

### 7.7 Builds and demos of Android apps

What they are and why: [`adr/0007-android-builds-and-demos.md`](./adr/0007-android-builds-and-demos.md). They are off, by one setting: `BUILD_GATEWAY_ANDROID` in `build-gateway-config`. Off, an order for Android is refused with `503 platform_off`, a link to a demo of such an app with `switched_off`, and everything for the iPhone is as it was.

**On**, in this order. Nothing of it shows as long as the switch is off, so the steps can be days apart:

1. `workloads-svc`, then `providers-svc` and `billing-svc`. Their migrations only add. Proof, in the database of `billing-svc`: `SELECT amount FROM price WHERE item = 'android_build_minute';` has a row.
2. `gateway-bff`, the website and `demo-gateway`.
3. `build-gateway`, with its `configmap.yaml`. Proof: `curl -sS -X POST https://build.iogrid.org/v1/builds -H "Authorization: Bearer $KEY" -d '{"platform":"android","source":"upload","build_command":"true"}'` answers `platform_off`. An old one answers `invalid_body`.
4. Only when every pod of `build-gateway` and `workloads-svc` is the new version: `BUILD_GATEWAY_ANDROID: "on"`, then a restart of `build-gateway`. An older pod would send such an order to a Mac as one for the iPhone. Proof: the call of step 3 answers with a `build_id`; cancel that build with `DELETE /v1/builds/{id}`.
5. A release of `iogridd` (tag `provider-v<version>`, 0.1.5 or newer). `installer-ci.yml` packs the phone for tests with `demo-device/kit-android.sh --phone`, publishes it beside the programs, and builds them with its address and checksum. A program that no tag made has no phone: builds and demos work, and tests in a phone say that there is none.
6. This `iogridd` on the machines of the providers, and the owner's own yes: `iogridd --android-builds true configure` and a restart, on a Mac with Apple's Rosetta. A yes to iOS builds is none to these. The Mac then makes its image; `iogridd status` says how far it is and what is missing. Until a trusted one has it, the builds wait and say so.
7. A release of the `iogrid` tool that knows `--platform`. Copy its `SHA256SUMS` into `.github/actions/ios-build/tool`: both actions, `ios-build` and `build`, take the tool from there. An older tool stays good for the iPhone.

For demos of such apps also 7.6, and the program for their phone in the image of `build-gateway` (`BUILD_GATEWAY_DEMO_KIT_ANDROID`). The log of a new pod says `demos in the browser` with `android=true` when it has both.

**Off:** `BUILD_GATEWAY_ANDROID: "off"` and a restart of `build-gateway`. Nothing new comes in. What was taken goes on and is charged, a visitor who has his phone keeps it, and whoever waits for one is told `switched_off`. An older image of `build-gateway` or `workloads-svc` only when no order for Android is open any more.

---

## 8. Credit for iOS builds, and alarms

A workspace pays its iOS builds from a balance in test GRID ([ADR 0004](./adr/0004-paying-for-builds.md)). `billing-svc` keeps it, and operators work in `admin`: `Today` shows what waits for a decision, and under `People` each person has a page with the balance and what one can do with it. `People` finds a person by the whole address, and a balance by the id of its workspace, which is the number of the balance there; `Balances` lists them. `build-gateway` asks for a hold with every order; a phone in the browser is an order too, and renews its hold every 10 minutes.

| To do | How |
|---|---|
| Give credit | On the page of the balance: amount in GRID, reason. At most 1,000 at once and 10,000 in 24 hours for all workspaces. After a lost connection press the button again: the form books once |
| Give the charge of a build back | `Give the GRID back`, where a build that holds GRID stands. For any other one on `Balances`, by the 32 characters of the build. With a reason. The whole charge, once. On a hold that is still open it ends the hold, and the build costs nothing |
| Stop a workspace | `Stop the balance` on its page, with a reason: no build of it is accepted or handed to a Mac. A build that runs goes on and is charged; a phone in the browser ends within about 5 minutes and is charged for what it ran. One on the customer's own Mac goes on, for it costs nothing. `Let it go on` stands there then. Who did it and why stays, as entries of 0 in `credit_entry` |
| Take credit back | `Take GRID back` on the page of the balance, with amount and reason: after a grant by mistake, for example. At most what the workspace was given, also when it is spent. The balance is below zero then, and no new build is accepted until a grant or money fills it up. After a lost connection press the button again: the form books once |
| Make credit of money that came to our wallet | [Section 8.1](#81-money-that-came-to-our-wallet) |
| See what waits | `Today`; and on `Balances` the open holds, the oldest first |
| Decide about a payment that is no credit | [Section 8.2](#82-buying-credit-through-ping). It stands on `Today` while there is one |

Nothing checks that a workspace exists: a grant to a mistyped id stays there. The page says when nothing has ever happened with a balance of this number. Whoever opens a balance is written down: the log of `gateway-bff` has `an operator opens the history of a balance` with the operator and the workspace.

**An alarm** stands on `Today`, the first page of `admin`, until somebody closes it there, and a mail says to `IOGRID_ALARM_MAIL_TO` that there is one. `billing-svc` tells `identity-svc` within a minute, and that writes the mail, one of the [mails that people need](#mails-that-people-need): one for all that are new, at most one in ten minutes, and only with their number, because a mail lies open on its way. The page says "not mailed" of an alarm until its mail can leave.

| Alarm | What it means, and what to do |
|---|---|
| Build … has run, but no credit was held for it | It is not charged. Find it in the log of `build-gateway`. After a restore this is expected for the builds of the lost time |
| Build … was charged … A later call said something else | The first numbers stay. Compare start and end of the build. When it was charged too much: refund |
| Build … has held credit … for more than three days | Nobody closed the hold. Look at the build, then end the hold with a refund. A phone may run that long: when the database of `build-gateway` has it, leave it: `SELECT status FROM build_gateway_demos WHERE order_id = '…' AND status <> 'ended';` |
| The build ended at …, but its hold could not be closed | From `build-gateway`, an hour after the end. It goes on trying every minute. The log says why; when it cannot work, end the hold with a refund |
| Build …: its earning does not fit its charge and its refund | What its customer paid and what its owner gets are not of the same minutes. Compare the rows of `earning` with the row of `credit_hold`, and refund nothing before that is clear. After the way back from the release in which a phone gets cheaper it may be false: the lines in [section 7.6](#76-demos-in-the-browser) tell |
| The balance of workspace … does not fit its entries and its open holds | Somebody wrote into the tables by hand, or an older `billing-svc` ended a phone that had taken slices. Compare `credit_account` with `credit_entry` and the open rows of `credit_hold`, and give no credit there before that is clear |
| … has booked … from our wallet into workspace …, more than one grant may be | Somebody else than he who booked it looks at the transaction and at the workspace ([section 8.1](#81-money-that-came-to-our-wallet)). When it is wrong: take the credit back |
| … could not use an event of … and has put it aside | A [dead letter](#9-dead-letters) |
| … has not stored an event of … | An [event that waits](#9-dead-letters) for more than an hour |
| In the last 24 hours … iPhones that ioGrid did not know came with a pass for a Mac | From `program-gateway`. Until the first of them is a day old, no new iPhone gets a Mac. Many people, or one who makes many: [passes for a Mac](operator/passes-for-a-mac.md#when-the-alarm-comes-the-new-iphones-of-a-day-are-used-up) |
| The AI misses its goal for … | From `program-gateway`, once a day at most for each kind of call. The text says why the others got no answer, or that the answers came too late: [when the AI misses its goal](operator/ai-models.md#when-the-ai-misses-its-goal) |
| The VPN misses its goal | From `vpn-svc`, once a day at most: [the VPN misses its goal](#83-the-vpn-misses-its-goal) |
| The VPN has no exit | From `vpn-svc`: no computer gives the VPN, and nobody can connect: [the VPN has no exit](#85-the-vpn-has-no-exit) |
| Exits of the VPN carry nothing | From `vpn-svc`: phones send through them, and nothing comes back: [the same section](#85-the-vpn-has-no-exit) |
| The builds for … miss their goal | From `workloads-svc`, once a day at most for iPhones and for Android: [the builds miss their goal](#84-the-builds-miss-their-goal) |

**The limits** are the settings `IOGRID_CREDIT_…` in `billing-svc-config`; `billing-svc` reads them at its start. **The price** is a row that only a migration changes. A hold keeps the price it was made with.

**Switching the charging on.** The release of `build-gateway` is the switch, there is no setting. From its first pod on a workspace without credit gets `402 insufficient_credit` for each order. Where new images are rolled by themselves ([`image-roller`](./operator/image-roller.md)), the merge is the switch: do steps 2 and 3 before it. No setting changes. So, in this order:

1. `billing-svc`, until all its pods are new. An older one does not know the calls of the new `build-gateway`.
2. Who orders? `build-gateway` names the workspace of each key at its start, never the key: `kubectl -n iogrid logs deploy/build-gateway | grep 'static api key registered'`. Links to a phone are paid by the workspace of their maker: `SELECT DISTINCT workspace_id FROM build_gateway_demo_links WHERE ended_at IS NULL AND expires_at > now()`. Each must be a UUID, as in `BUILD_GATEWAY_STATIC_WORKSPACE` of `build-gateway-config` and the lines of `BUILD_GATEWAY_STATIC_API_KEYS`.
3. Credit for each of these workspaces: a grant on the page of its balance, or bought ([8.2](#82-buying-credit-through-ping)). 100 GRID are 200 minutes; one build with the default `timeout_secs` needs 30 to start. A phone of "My phones" that runs day and night uses 24.2 GRID a day, and what is saved in it 0.1 GRID a day for each started GB. One behind a link uses 30 GRID an hour, 720 a day.
4. `demo-gateway`, then `build-gateway` with its `configmap.yaml` and `deployment.yaml`, then `gateway-bff` and the website. Its log must not say `the orders of an api key will all be refused`: the workspace of that key is no UUID (step 2).
5. The proof, with a key of our own: `curl -H "Authorization: Bearer $KEY" https://build.iogrid.org/v1/builds/credit` shows the balance, a build of a minute takes 0.5 or 1 GRID from it, and the page `Balances` shows no open hold afterwards.

Builds and phones that were ordered before are not charged. **The way back:** the image of `build-gateway` before, and only that one goes back: an older `billing-svc` does not know the slices of the phones that run, and closes them with wrong entries. The old `build-gateway` asks for no hold and charges nothing. What is reserved for builds that were on their way stays so, until the new version is back and closes it, or an operator ends it with a refund.

**The ledger on a running system.** The image reroll brings the code and its migration. Until the manifests are applied as well, the ledger refuses every caller, and `Today` and the balances of `admin` say that they could not be loaded; everything else goes on.

Set the mailbox for alarms in the installation's own overlay ([section 6](#6-network-policies-one-at-a-time)), and apply `identity-svc-config` and restart `identity-svc`:

```yaml
  # FILL IN: who gets the alarms
  - target: {kind: ConfigMap, name: identity-svc-config}
    patch: |-
      - {op: replace, path: /data/IOGRID_ALARM_MAIL_TO, value: alarms@example.com}
```

Does `billing-svc` have a policy for its outgoing traffic yet? `kubectl -n iogrid get networkpolicy billing-svc-allow -o jsonpath='{.spec.policyTypes}'` names `Egress` then. If not, take the line with `NetworkPolicy` out of the command below and leave the policy to section 6, which proves each connection.

```bash
kubectl kustomize ../installation | yq '
  select((.kind == "ConfigMap" and .metadata.name == "billing-svc-config")
      or (.kind == "Deployment" and .metadata.name == "billing-svc")
      or (.kind == "NetworkPolicy" and .metadata.name == "billing-svc-allow"))' > /dev/shm/billing.yaml
kubectl diff -f /dev/shm/billing.yaml      # the image must not be in it
kubectl apply -f /dev/shm/billing.yaml
kubectl -n iogrid rollout status deploy/billing-svc --timeout=2m

# The proof: the page Balances of admin shows them, and this alarm stands on Today and, where the mails
# that people need are on, arrives as a mail within a minute or two. Then close it there.
kubectl -n iogrid port-forward deploy/billing-svc 18080:8080 &
kubectl -n iogrid get secret identity-svc-secrets -o jsonpath='{.data.IOGRID_SERVICE_TOKEN}' | base64 -d | sed 's/^/Authorization: Bearer /' |
  curl -s -w '\n%{http_code}\n' -H @- -d "{\"kind\":\"test\",\"reference\":\"$(date +%s)\",\"text\":\"A test of the alarms.\"}" localhost:18080/v1/alarms
```

**The way back**, only until a `build-gateway` that charges has run, is the image before: it does not know the new tables, and they stay as they are. After that `billing-svc` does not go back. Never run the migration backwards on a system with credit, it removes the ledger.

### 8.1 Money that came to our wallet

Somebody has sent test GRID to the wallet of this installation. It becomes credit when an operator says so, in `admin`, once.

1. **Look at the transaction on the chain**, never at a letter alone: everybody can read signatures there. An explorer set to devnet shows it, or `solana confirm -v <signature> --url devnet --output json`: without `--output json` the command names neither token nor amount. It must have succeeded, and among its token balances our wallet must have more than before **of our own token, by its mint address** ([SOLANA-ADDRESSES](./SOLANA-ADDRESSES.md)): everybody can make another one and call it GRID. Note that difference, and the sender.
2. **Write it down**, on the page `Balances` under `Write money down`: signature, amount, sender, what you know. Copy the signature, never type it. When the settings name our token and our wallet, the service asks the chain too. What the chain denies is refused, whatever you say: the transaction has failed, has brought another amount, or nothing of our own token to our wallet. When the chain gives no answer or does not know the transaction, the page asks you to say that you have looked yourself, and the entry shows it: "Confirmed by the chain: no". The chain is then asked once more before the entry is booked. A transaction is taken once, with all that it brought. When somebody was first, the page says what became of it. Write no name and no e-mail address into any field here, nor into a reason: what stands in the ledger can never be removed.
3. **Decide.** It stands on `Today` until somebody does, and the page takes one decision, also when two press at the same moment.

| It is | What to do |
|---|---|
| for a workspace | Book it there. The workspace must have had credit before: that keeps out a mistyped id. The limits of grants do not count for it, it has one of its own (below) |
| for nobody whom we know, or not wanted | Close it with "Yes", **then** send it back by hand, once, to the wallet that it came from and never to an address in a letter. When the sender is an exchange, ask the person for a wallet of his own first. After a "No" of the page send nothing: somebody else has decided already |
| no money for us, for example a trial of our own | Close it with "No" |

**The amount or the signature is wrong and nobody has booked it yet:** close it with "No", then give the right amount as a grant with the right signature in the reason. Once a wrong copy of a signature is written down, the right one is refused too, also when the copy is closed.

**A wrong amount or a wrong workspace was booked:** first look whether somebody has put it right already, for nothing stops a second one: `SELECT created_at, kind, available, who, why FROM credit_entry WHERE workspace_id = '<id>' AND kind IN ('grant', 'topup', 'takeback') ORDER BY id;` Then take the credit back there, and give the right one as a grant, in parts when it is more than one grant may be, both with the signature in the reason. The entry stays as it was, and so does who booked it.

**The limit of what is booked** is 10,000 GRID in 24 hours for all workspaces, `IOGRID_CREDIT_BOOKED_PER_DAY`. That is as much as operators may grant in a day: a stolen login or a slipped digit makes no more credit this way than by grants. When more has really come, raise it, restart `billing-svc`, book, and set it back. A booking above the size of one grant is an alarm as well, and with it a mail.

**Money that came to a wallet that we had before** is unknown to the check, for it asks about the wallet of today. Close it with "No" and give a grant, with the signature in the reason.

**What went back by hand** stands in our own list and nowhere else, with who, when and why. Look there when somebody asks twice: `SELECT transaction, sender, amount, done_at, done_by, done_why FROM credit_money WHERE state = 'sent_back' ORDER BY done_at;` The list says that somebody was about to send it. Only our wallet says that it has left.

**When somebody else may have the key of our wallet**, book nothing that arrives from then on: he can pay in, get credit, and take the money out again. Make a new wallet first.

**With Ping** ([section 8.2](#82-buying-credit-through-ping)) write down only what did not come through Ping. The page refuses a transaction that did. When one that still waits here comes through Ping as well, its entry ends by itself, and the one from Ping goes on.

**After a restore** from a backup the entries since then are gone, and what a person did with them as well. Look at what has left our wallet since the time of the backup before you book or send anything again.

### 8.2 Buying credit through Ping

An owner or admin of a workspace buys tokens on `/balance`: any number from 10 to 1,000 GRID at once, as often as he wants. He pays on the page of Ping, the payment service, and the tokens are in the balance of his workspace ([ADR 0004, section 7](./adr/0004-paying-for-builds.md#7-filling-the-balance)). Nobody has to let him in first, and how he pays is not ours to know.

**The connection** is four things, and one decision.

| What | Where |
|---|---|
| Address of Ping | `IOGRID_PING_URL` in the ConfigMap `billing-svc-config`, only https: `https://payments.example.com` |
| Our wallet, its public address | `IOGRID_PING_WALLET`, the same one that our shop has at Ping |
| Our website, where the buyer comes back | `WEB_BASE_URL`, only https. Without it, or with a wrong one, nothing is sold |
| Key for calls to Ping | key `token` of the Secret `iogrid-ping` |
| Secret that Ping signs its messages with, only where Ping has given us one | key `events` of the same Secret. Without it `billing-svc` checks the messages with Ping's public keys, and it asks for these itself |
| Whether a **test payment**, which nobody was charged for, gives tokens | `IOGRID_PING_SIMULATED` in the ConfigMap. `true` only on the test network: the entry in the ledger is then marked as test credit that nobody paid. Anything else is no, and a test payment waits on `Today` of `admin` instead. `billing-svc` does not start with `true` and a main network in `SOLANA_RPC_URL` |

Without address or wallet nothing is sold, the page of the customer shows nothing about it, and operators give credit as before. With both, and one of the others missing or wrong, nothing is sold either, and the page says that we know about it. `billing-svc` looks once a minute, also at what stands in the files. An address or a wallet of a wrong form stops the start, and the pod before it goes on.

Tell Ping where its messages go, `https://<our API>/api/v1/webhooks/ping`, and the host of `WEB_BASE_URL`.

**Whose message is it?** Ping signs each one in two ways, and one good signature is enough: with the secret in `events`, for as long as we have one, and with a key that only Ping has. `billing-svc` reads the public half of that key at Ping with our `token`: at its start, once an hour, and when a message fits none of the keys it has, at most once a minute. There is nothing to bring and nothing to replace. A shop without `events` sells nothing until Ping has told its keys once: until then nobody could tell a message of Ping from one of somebody else. When that takes an hour there is an alarm. A file `events` that is there and wrong is a fault that has an alarm, also while the keys do its work: put the right secret into it, or take it away.

**Order of a roll-out.** All from one release: `billing-svc` first, then `gateway-bff`, then `web` and `admin`. Then the Secret, the ConfigMap, and the Deployment with the volume. `billing-svc` reads the ConfigMap at its start only: when nothing else changes, restart it with `kubectl -n iogrid rollout restart deploy/billing-svc`. The network policy already lets it reach public addresses on port 443. When the Secret comes later, no restart is needed: the kubelet brings the files within a minute or two. Until then an alarm says that nobody can buy, and the page of the customers says it too.

```yaml
  - target: {kind: ConfigMap, name: billing-svc-config}
    patch: |-
      - {op: replace, path: /data/IOGRID_PING_URL, value: https://payments.example.com}
      - {op: replace, path: /data/IOGRID_PING_WALLET, value: <the public address of the wallet>}
      - {op: replace, path: /data/IOGRID_PING_SIMULATED, value: "true"}   # the test network only
```

**Is the shop connected?** No key is needed to see it, and none is shown:

```bash
kubectl -n iogrid logs deploy/billing-svc | grep "connected to Ping" | tail -n 1
```

- `connected to Ping: tokens can be bought`: `/balance` now has the button "Buy tokens".
- `not connected to Ping: no tokens can be bought, everything else goes on`: `missing` in the same line names the settings and files that are missing or cannot be used, never what stands in them. `the keys that Ping signs its messages with, which it has not told us yet` is nothing to bring: Ping did not answer, a line `the keys of Ping's messages were not read` says why, and it is tried again once a minute. After an hour an alarm says it too.
- `connected to Ping: tokens can be bought, but something of it is wrong`: the file `events` is there and cannot be used. Ping's public keys do its work.
- `connected to Ping, and it does not answer as it should`: everything is there, but Ping cannot be reached or does not take our key. `error` in the same line has its answer, and when it is a refusal there is an alarm too. It is tried again once a minute.

It is one line at the start and one at each change. For the first of them `billing-svc` asks Ping once what has changed, so a wrong key shows here and not with the first buyer. A key that stops working later shows with the next order, or with the list that is read once a day: the buyer reads that nothing was charged, and an alarm has the reason.

**The proof:** open `/balance` as the owner of a workspace, choose 10 GRID, pay, and come back. The page says "10 GRID were added. You have ...", at once or after "Your payment is being confirmed", and changes by itself. When you come back without paying it says "Not paid yet", with "Continue to the payment" and "Cancel this order". On a device where nobody is signed in it leads to `/payment`, which names no order. While `IOGRID_PING_SIMULATED` is `true` the page says before the press "This is a test: no real money moves." The page of the balance in `admin` shows the same.

**The price** of a token is a row: `price` with the unit `grid`, in whole cents: of 8.5 the database makes 9 without a word. A migration changes it. An order keeps the price that it was made with. `most` in the same row is the highest number of GRID in one order, 1,000 today. Agree on a higher one with Ping first: Ping has a highest number of its own, and refuses what is above it. The least, 10, is `MinUnits` in the code.

**Replacing a key.** `token` holds exactly one key: put the new one there while both count, and let Ping drop the old one a few minutes later. `events` may hold two, one per line: write the new one beside the old one first, then let Ping sign with it, then take the old one out. No restart. Ping's own keys change without us.

**Without the secret `events`.** Whoever makes his `token` himself at Ping gets no secret any more, and Ping signs with its own key alone. The log must have said `Ping has told us the keys that it signs its messages with` before that, and Ping must have offered these keys. Then put the new `token` into the Secret and take `events` out of it, also in one step. **After that no older image can come back:** one that does not know Ping's public keys, and never writes that line, needs the file `events` with a secret that Ping still signs with. Without the file it sells nothing, refuses every message and raises an alarm every day. With a secret that Ping has dropped it sells, and refuses every message all the same.

**Another wallet or another address** is another shop, with another `token`, and another `events` where there is one. Orders that are open stay at the old shop, and `billing-svc` asks for them there until they have ended, with files of their own:

1. Add the old key to the Secret `iogrid-ping` once more, under the name `token-<old wallet>`, and the old secret, if there is one, under the name `events-<old wallet>`. Nothing changes by that. The old shop is asked for its own keys with its own token.
2. Write the new ones to `token` and `events`, or take `events` out when the new shop has no secret, and right after it the new settings to the ConfigMap, then restart `billing-svc`. In the minutes between, nothing can be bought and one alarm may rise. Nothing is lost.
3. An alarm every day says how many payments of the old shop are not finished. Leave the old files there for a month: money can arrive late. Then take them out.

Only the address is another one, and wallet, key and secret stay: that is the same shop. Right before the restart write the new address to it as well, `UPDATE ping_shop SET address = '<new address>' WHERE address = '<old address>' AND wallet = '<wallet>';`.

**The key of our wallet is lost, or somebody else may have it.** At once:

1. Take `IOGRID_PING_URL` out and restart `billing-svc`: nobody can buy any more.
2. Take the file `token` away: no payment is read any more, so nothing that still arrives becomes credit. An alarm says every day that open payments cannot be asked about. That is right for now.
3. Tell Ping. Give nothing and send nothing back for money that came after the loss until it is clear whose it was.
4. Go on with another wallet, as above. Bring the old key back, as `token-<old wallet>`, only after that. What should not have become credit, take back with "Take GRID back".

**Ping does not know our newest orders any more,** for example after a restore there. No credit is lost here and none is given twice. Send the orders since that time once more, each with the same key and the same words; put the time into the command. A few too many do no harm.

```bash
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres billing -c "UPDATE topup SET again = true, lost_at = NULL, looked_at = NULL WHERE payment_id <> '' AND asked_at > timestamptz '2026-12-25 02:00+00' - interval '5 minutes'"
```

`billing-svc` sends up to 600 of them a minute, and removes the mark of each one whose payment is there again: `SELECT count(*) FROM topup WHERE again` goes to 0. One that is refused keeps its mark and is sent again every few minutes; an alarm says why. Money that is credit already can then come once more under another number: it stands on `Today` with "Money of the same transaction is credit", and the page lets nobody book it or send it back.

**Our own database has gone back to a backup.** The daily list brings the payments since then again: an order that the backup has becomes credit by itself, and one that it does not have stands on `Today` with "We know no top-up for it". What a person has done since then is gone as well. So before you send money back or give a grant for an entry, look at what has left our wallet since the time of the backup, and ask who worked here.

An old shop is gone for good: compare its open payments with the balances by hand, then end the alarms with `UPDATE topup SET lost_at = now() WHERE lost_at IS NULL AND shop = (SELECT number FROM ping_shop WHERE wallet = '<old wallet>' AND address = '<old address>');`

**A payment that is no credit** has an alarm and stands on `Today` with everything that we know about it. The first entry of each workspace comes before the second one of any; "Show more" brings the rest.

| What the page says | What to do |
|---|---|
| We know no top-up for it | Expected after a restore. The reference names the workspace: look at it, then book it there |
| It pays for another number of GRID than the top-up asks for | Compare the two numbers. Book what was paid |
| It was not paid at the price of the top-up | Ask Ping. Then close it, and give what the buyer should have as a grant with the number of the entry in the reason |
| It does not pay for the payment | Find the money in our own wallet first and compare amount and sender. Then close it with "Yes" and send it back by hand, once, to where it came from. After a "No" of the page send nothing |
| … transfers of one buyer in one day | Nothing goes back from this page. When they make up a price, find each of them in our own wallet, leave out what is credit already or was written down by hand, and give the sum as a grant with the number of the entry in the reason. Then close the line; what comes later that day opens a new one |
| Ping's check of the payer says restricted | No credit, and nothing goes back. Ask Ping |
| It was given back, as a whole or in part | When a part is left for the buyer, give it as a grant with the number in the reason. Then close it with "No" |
| Money of the same transaction is credit, or it was sent back or closed before: through Ping, or by hand ([8.1](#81-money-that-came-to-our-wallet)) | One transaction can pay several times, so this is the same money under another number, or other money. Look at the transaction on the chain. Only when it brought more than what is credit, went back or was given already, give the rest as a grant with the number in the reason. Then close this one with "No" |
| It is a test payment | This installation gives no tokens for those (`IOGRID_PING_SIMULATED`). Close it with "No" |
| Anything else | Ask Ping, with the number of the payment. Close it when it is clear what it was |

**A buyer writes that he has paid, and neither his page nor `admin` shows it.** Ask him for the number of the payment or of the transaction, and look for the money in our own wallet, as [8.1](#81-money-that-came-to-our-wallet) says. Write it down there: when it came through Ping, the page says so, go on with that entry. Give no credit because of a letter: everybody can read a transaction on the chain.

| Alarm | What it means, and what to do |
|---|---|
| … was credit. Ping has given … of it back to the buyer | The ledger has taken that much back by an entry of its own: nobody takes it back by hand as well. With a balance below zero the workspace gets no new build until it buys tokens or gets a grant |
| … now Ping counts less of it as given back | Nothing is added by itself. Ask whether the buyer has his money, and give a grant only when he will not get it |
| … Before that Ping had failed to give it back … | The buyer has his money now. When somebody gave a grant after the alarm before this one, take that grant back with "Take GRID back" |
| … is credit, and Ping says something else about it now; Ping does not name … any more | It stays credit. Ask Ping |
| Ping does not know payment … any more | Credit that it gave stays. Look whether `token` is the key of this shop: a key of another one gives the same answer. Then see "Ping does not know our newest orders" above |
| Payments at Ping that are open … and that cannot be asked about | The alarm says what the connection lacks: bring it back. The payments are then read by themselves, and what was paid becomes credit |
| The settings name another shop at Ping now | See "Another wallet" above. Nothing to do when you have changed it and the old files are there |
| Ping's payment … names a wallet that is not the one in our settings | It is cancelled, and nobody got its address. Compare `IOGRID_PING_WALLET` with our shop at Ping before anything else |
| Payment … was paid, and no message of Ping told us in time | The credit is there, but late. Ping has a wrong address for its messages, or we refuse them: the log counts those. Then our clock is wrong, or Ping signs with a key that it does not tell us |
| Ping has checked the payer of … for more than two days | Ask Ping. The credit comes by itself once the payer is clear |
| Payment … was approved by its buyer, and Ping has not known for two days what became of it | Ask Ping. The buyer reads that his payment is being confirmed. The credit comes by itself, or the payment ends as expired |
| Nobody can buy tokens, for the connection to Ping lacks … | Bring what it names. The alarm comes again every day until then. The keys that Ping signs its messages with are nothing to bring: Ping has not told them for an hour. The log says why, ask Ping |
| Something is wrong, and nobody waits for it: the connection to the shop at … lacks: a good file `events` … | Tokens are sold and messages are checked with Ping's public keys. Put the right secret into the file, or take the file away |
| The list of changed payments at Ping was last read until … | `billing-svc` could not read it for two days, or one payment on it. The log says why. Nothing is lost: the next good list begins where the last one ended |
| Something is wrong between us and Ping … | The key, the address or what Ping sends has changed. The alarm has the code of its answer, and its words. When it is about the keys of its messages: those from before go on counting, and without any, and without `events`, nothing is sold. Ask Ping |
| Ping did not take an order of ours … | Its words say why. When it is the amount, only that buyer is stopped: he read that nothing was charged, and can try another amount. Else nobody can buy: ask Ping. As soon as it is right the next buyer can pay, nothing has to be done here |
| … arrived for payment …, which does not pay for it | One alarm for each buyer and day. See the line on the page |
| Ping names …, which belongs to payment …, in payment … too, or gave back what we have sent back by hand | Ask Ping before anything else is done with it |
| Ping sent us a message about payment … and does not know it when we ask | It has a good signature: a payment of another shop, or somebody else has the secret in `events`. No credit came of it |

**The way back** is to take `IOGRID_PING_URL` out and to leave wallet and files: nothing more is sold, the page shows only the orders that are there, and what is open is still asked for and becomes credit. The image before this one works with the new tables, but it does not know what came through Ping: as long as it runs, write no money down. An image that does not know Ping's public keys can come back only while the file `events` is there and Ping still signs with it (see "Without the secret `events`"). Never run the migration backwards on a system with credit.

---

### 8.3 The VPN misses its goal

The goal stands in `coordinator/services/vpn-svc/internal/store/goal.go`: of 100 phones that ask for a connection 95 get one, nine of ten of them within 5 seconds. It is what we want, and was never measured. `Network`, `How the service does` shows the last 24 hours and 7 days against it.

The alarm looks every five minutes at this hour and the one before, and at the day (UTC) so far. It needs 20 phones, or 5 when none of them was connected, and comes once a day. A phone whose free share is used up, whose VPN we stopped, or that went away within two minutes is not counted. What its text says, and what to do:

- **No computer was there:** `Network` shows which computers serve the VPN now and when the others were last heard of.
- **Their computer did not answer them, or ioGrid failed:** `/admin/reports` shows the last connections with their computer. When it is always the same computer, stop it on its page and look at it afterwards. When it is all of them, look at the log of `vpn-svc` and at `vpn-gateway`, which carries what cannot go directly.
- **It took longer than half a minute, or nine of ten took too long:** a phone that reaches its computer directly is connected in a second or two. Look at whether the others all go over `vpn-gateway`.

### 8.4 The builds miss their goal

The goal stands in `coordinator/services/workloads-svc/internal/store/goal.go`: of 100 builds 95 go well, and nine of ten begin within 10 minutes. A build that failed at the customer's own command, source or time limit is not counted, and neither is a phone in the browser. The alarm looks as in [8.3](#83-the-vpn-misses-its-goal), for iPhones and for Android by itself.

- **A computer or ioGrid failed:** the log of `workloads-svc` names the build and its Mac. When it is always the same Mac, pause it on its page.
- **They wait longer for a computer than the goal, or nine of ten began too late:** `Network` shows whether a Mac for such builds is there, and what waits. One Mac takes one build at a time.

### 8.5 The VPN has no exit

`vpn-svc` looks every five minutes and says each of the two once a day at most. After you have closed an alarm it comes no more on the same day (UTC), so look at `Network` whether it is good again.

- **No computer gives it:** none that is switched on for the VPN was heard of in the last five minutes. The text says when the last one was. When all went at the same moment, the way to us is broken and not the computers: look at `vpn-svc`, then at `providers-svc`, which checks their keys. When `vpn-svc` has just started and `iogrid_vpn_svc_exits_turned_away_total` is not 0, `VPN_EXITS_OF` is empty or wrong. When it is a few, look at the machines themselves. A computer that you have stopped by hand does not count as one that is there.
- **Exits carry nothing:** in this hour or the one before, phones have sent something through these computers, and less than a thousandth of it came back. The computer is there, but it has no internet, or its system passes nothing on. Stop it on its page, then nobody gets it any more, and look at its network. An exit that nobody uses is not noticed this way, and neither is one that answers with errors.

An exit takes 252 connections at once. `iogrid_vpn_svc_addresses_left` says for each exit how many more it can take; those of devices that have vanished are counted as free. At 0 whoever asks gets another exit of the same place, and where there is none `Network` counts "all addresses used": that place needs one more computer.

An exit that counts more than a line of 1 Gbit/s carries raises no alarm. `iogrid_vpn_svc_traffic_above_a_line_bytes_total` grows, and the log of `vpn-svc` names the computer, once for each connection. What is above was charged to nobody. Look at the program on that computer, and stop it on its page when nobody can say why.

When `vpn-svc` itself stands still, nothing of this is said.

## 9. Dead letters

An event that a service can never store: nobody can read it, or the database refuses it for good. The service puts it aside, in the stream `DEADLETTERS` for 30 days, and goes on with the next one. `billing-svc` then raises one alarm a day for each consumer that did so, however many letters there are, and raises it again when one comes after somebody closed it.

| Consumer | Its events | When it gives one up |
|---|---|---|
| `billing-svc-metering` | Usage. What is not stored is not billed | Only when it can never be stored. While the database is away it tries every 10 seconds, for the 14 days that the stream keeps it |
| `providers-svc-abuse-bridge` | Blocked connections, for the activity page of a provider. The stream `AUDIT` keeps the original for 90 days | The same, or after 8,640 tries, which take a day or more |

```bash
letters() { kubectl -n iogrid exec deploy/billing-svc -- /usr/local/bin/billing-svc dead-letters "$@"; }
letters             # one line each: number, time, consumer, subject, size, reason
letters show 7      # the event as it came. It can hold the address of a person: not into a ticket or a chat
letters replay <your account> "<why>" 7 8 9    # sends them again and takes the letters away
letters replays     # who did that, when, which letter and why
```

A replay is recorded in the stream `AUDIT` for 90 days before it is done. The record has the name of an account, for example that at GitHub, and no address of anybody: the command refuses one.

1. Read the reason. It names the field or the rule of the database and never a value.
2. Repair the cause: the service that sent the event, or the one that did not understand it.
3. Play it in again. Not while a pod of a release without dead letters still takes events for that consumer: it drops the event, and the letter is gone. Otherwise too early does no harm, it comes back as a new letter with a new number. Twice does none either: usage counts once, and a block is once on the page.
4. Close the alarm, then look at the list once more. A letter that came before that raises no alarm any more, each one after it does.

- An event that is wrong in itself cannot be repaired here. Leave the letter: it goes after 30 days. For usage, the line on the usage page of the workspace and the provider's share of it stay missing, and no form books them by hand. Do not touch the credit ([section 8](#8-credit-for-ios-builds-and-alarms)) for it: an iOS build is charged there without this event.
- A block that is played in again stands twice in `AUDIT`, which only ever grows, and stays there for another 90 days with the address of the customer. So play one in only when the provider has to see it.
- **An event that waits.** What fails for a reason that passes is no letter: it is tried every 10 seconds, and the log of the service has each error. After an hour (`IOGRID_ALARM_EVENT_WAITS` at `billing-svc`) that is an alarm, one a day for each consumer. Repair what the error names, then the event is stored by itself. When the log has no error, the service does not run, or a release before this one gave the event up: then the alarm ends with the next event. Do it soon: when 1,000 events of one consumer wait, NATS delivers no new one to it.
- **The number** is `iogrid_dead_letters_total{consumer="…"}` at `/metrics` of the two services: since the start of that process.
- **The way back** is the image before: it knows no letters, writes such an event into its log and drops it. The stream stays.

---

## 10. Paying the owners of Macs

An owner of a Mac earns 85 % of every charged build ([ADR 0009](./adr/0009-providers-earn.md)). `billing-svc` keeps the earnings and approves the payouts, for each owner in the rhythm `IOGRID_PAYOUT_EVERY` and never two at a time; `payout-svc` alone holds a key and sends them, in test GRID on Solana's test network. Both are switched on by hand, with the steps below. Until then `IOGRID_PAYOUTS` is `off` and `payout-svc` has no replica; the earnings and the wallets are kept all the same, and nothing is lost by waiting.

In this section:

```bash
sql() { kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres -d billing -Atc "$1"; }
```

### 10.1 Switching it on

Each step can stay as it is for as long as you like. Nothing is sent before the last one.

1. **The login of the database.** A new installation makes the role itself. On a running one: `sql "CREATE ROLE payout_user LOGIN"`, and its password with `kubectl -n iogrid exec -it iogrid-pg-1 -c postgres -- psql -U postgres -c '\password payout_user'`, which shows it nowhere. Then restart `billing-svc`: at each start it gives this role exactly the rights it needs. The proof: `sql "SELECT has_table_privilege('payout_user', 'payout_attempt', 'INSERT'), has_table_privilege('payout_user', 'owner_payout', 'INSERT')"` answers `t|f`.
2. **A key of its own**, made for this and used for nothing else. Never the key of the token ([SOLANA-ADDRESSES](./SOLANA-ADDRESSES.md)): `payout-svc` refuses to work with a key that may mint or freeze.
3. **The Secret** `payout-svc-key`, from two files: `key.json` (the key as `solana-keygen` writes it) and `database-url` (`postgres://payout_user:…@iogrid-pg-rw:5432/billing`, the password percent-encoded). Only the pod of `payout-svc` may mount it: `scripts/check-public-routes.py` fails when another one does.
   ```bash
   kubectl -n iogrid create secret generic payout-svc-key --from-file=key.json=/dev/shm/key.json --from-file=database-url=/dev/shm/database-url
   ```
4. **Fill the wallet:** test GRID for a few days and no more, and 1 SOL of the test network. Each first payout to a wallet takes about 0.002 SOL of it.
5. **The first look.** Before each round that signs, the service holds the history of its wallet against the books, from its last look on. The first time there is none, and it begins at the first earning. When the node does not reach back so far, or the key is not new, enter the present final block yourself. The hour before it is read as well; what the key itself signed in that hour needs a line `sql "SELECT payout_seen('<transaction>', NULL, '<your name>')"`.
   ```bash
   curl -s https://api.devnet.solana.com -H 'Content-Type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"getSlot","params":[{"commitment":"finalized"}]}'
   sql "INSERT INTO payout_look (slot, who) VALUES (<the number>, '<your name>')"
   ```
6. **`payout-svc`:** `replicas: 1` in its manifest. It becomes ready, its log says `the paying wallet` with the address of step 2, and no alarm stands on `Today` of `admin`.
7. **`IOGRID_PAYOUTS: devnet`** in `billing-svc-config`, and restart `billing-svc`. The first payouts are approved within minutes. The proof is one of them with its transaction on the owner's page, and the same transaction in the public explorer.

**A Ping wallet.** `IOGRID_PING_CONNECT` in `billing-svc-config` is the link that opens Ping, up to its question mark (`cash://connect`). With it, the pages Earnings and Wallet offer "Connect my Ping wallet"; empty, they do not, and wallets that are connected stay so. A change needs a restart of `billing-svc`. Ping sends its proofs to `https://<our API>/api/v1/wallet-proofs`. A person writes that Ping says "That didn't work": the host of `WEB_BASE_URL` has to be the one that Ping writes into its text.

**A customer sends GRID to his wallet** ([ADR 0004, section 9](./adr/0004-paying-for-builds.md#9-sending-to-a-wallet)). It is offered wherever `IOGRID_PAYOUTS` is `devnet` and the person has a wallet that has stood its wait, and it goes out through `payout-svc` like the payout of an owner: the same limits, alarms and stops hold. All sends together take at most half of the limit for all and half of the fees of a day, so there is always something left for the owners. Tokens bought in the last `IOGRID_SEND_AGE` wait. To stop it for one workspace, freeze it ([section 8](#8-credit-for-ios-builds-and-alarms)); for one person, stop his payouts (10.3): what is not signed yet comes back to the balance at once. What he sent: `sql "SELECT s.id, s.amount, p.created_at, p.paid_at, p.returned_at, p.return_reason, p.signature FROM wallet_send s JOIN owner_payout p ON p.id = s.payout_id WHERE s.workspace_id = '<workspace>'"`.

**The way back** to releases that know no sends goes in this order, else nobody is paid, the owners neither: the website; `gateway-bff`, and nobody can send any more; then wait until nothing is on its way, `sql "SELECT count(*) FROM wallet_send s JOIN owner_payout p ON p.id = s.payout_id WHERE p.paid_at IS NULL AND p.returned_at IS NULL"` answers `0`; `payout-svc`; `billing-svc` last. At its start `billing-svc` gives `payout-svc` its rights in the database, and one from before gives it none for `wallet_send`: a `payout-svc` that knows sends then fails at every payout with `permission denied`, until `billing-svc` is the newer one again or `payout-svc` the older one. A `payout-svc` from before lets a send that is still open wait, with an alarm. The older `billing-svc` raises an alarm about the books for each send that it finds. Migration 0021 stays.

### 10.2 Alarms

They stand on `Today` of `admin` ([section 8](#8-credit-for-ios-builds-and-alarms)). `payout-svc` raises each one again on the next day while the reason lasts. While it raises one that begins with "Nothing goes out", no payout is lost: they wait.

| Alarm | What it means, and what to do |
|---|---|
| Nothing goes out: the paying wallet signed a transaction that no payout names | The database went back ([10.4](#104-after-a-restore-of-the-database)), or somebody else has the key. Not restored: stop `payout-svc`, move what is left in the wallet to a new one, and find out how |
| Nothing goes out: the books say … and the chain says something else | Look the transaction up. **`lost`, and it arrived:** the node said twice that it has every block and does not know the transaction, and that was wrong. Use another node. Is the payout still open, enter it with `sql "SELECT payout_seen('<transaction>', '<payout id>', '<your name>')"`; was it paid with a second one, it went out twice: the same line with `NULL` instead of the payout. **`paid`, and it failed, or `failed`, and it arrived:** nothing in our code writes that, so somebody changed the books by hand |
| Nothing goes out: the books have lost a payout that was signed … | The database was taken back while `payout-svc` worked. [10.4](#104-after-a-restore-of-the-database), from step 1 |
| No round … transactions that name the paying wallet cannot be read … | Anybody can send such a one, and the service cannot see who signed it. Look each one up in the explorer. **Our wallet is not among its signers:** `sql "SELECT payout_seen('<transaction>', NULL, '<your name>')"`, and the payouts go on by themselves. It is: the first row of this table. The same words for a transaction that the explorer shows as an ordinary one: the node is at fault, use another one |
| Nothing goes out: the node … does not reach back to … | `payout-svc` stood still for longer than the node remembers. Use a node with a longer past in `SOLANA_RPC_URL`. Without one, compare the wallet's history in an explorer with `payout_attempt` yourself, and then enter a look as in step 5 |
| Nothing goes out: … (about the token) | The key of the paying wallet has a right over the token, or the token is another one than expected. Give it a key of its own |
| The node of the payouts serves another chain … | `SOLANA_RPC_URL` and `IOGRID_PAYOUT_GENESIS` do not belong together |
| A payout was sent on another chain … · The node … does not reach back to a payout whose end is not known | One payout waits, because nobody can say whether it was paid. Set the settings right, or use a node with a longer past |
| No round of the payouts has gone well for … | The alarm holds the last error: mostly the node or the database does not answer |
| The paying wallet runs low on SOL, or on GRID · … has too little for a payout | Fill it. The payouts wait and go on by themselves |
| The fees of today are used up · payout-svc has sent as much today as it may | The rest goes tomorrow. Look first whether so many payouts are right |
| What customers send has used up its half of the fees of today | Mostly many wallets that got GRID for the first time. What else customers send goes tomorrow, the owners are still paid. Look whether so many are right |
| A payout is larger than payout-svc may send in a day | `IOGRID_PAYOUT_OWNER_PER_DAY` of `billing-svc` is higher than the one of `payout-svc`. Both are set on purpose: the lower one counts |
| A payout was approved that is not right, and it is not sent | The alarm says what is wrong. "Its owner did not sign for the wallet": is `WEB_BASE_URL` the same in `billing-svc-config` and in the manifest of `payout-svc`, and what it was when he signed? Anything else is a row of `owner_payout` that `billing-svc` does not write. Take it for a break-in until you know better |
| The chain would refuse a payout, and it came back to its owner | His wallet cannot take the token now, for example because he closed or froze its account. His page says so, and the amount is payable again |
| The payouts of … have reached the limit … for all owners | The rest is paid on the next day. If so much is right, raise the limit in both services; if not, stop the owners |
| The share of build … is more than an owner gets in a day | More was charged at once than one Mac can do in four days with two machines: a phone is charged every 10 minutes, so it is never the reason while `build-gateway` renews it. The other builds of the owner are paid. Look at the build. If it is right, raise `IOGRID_PAYOUT_OWNER_PER_DAY` in both services; if not, refund it |
| Build … runs on Mac … by its first slices. Slice … named Mac … · The slices of build … ran on Mac …, but its close named Mac … | `build-gateway` says that a running phone is on another Mac than before. Nothing more was charged and nobody earned it. A phone does not move, so look for the reason in the log of `build-gateway` |
| Mac … is stopped or not trusted. What it has earned does not go into the balance … | Is it the owner's own Mac and in order, trust it on the page of the Macs, and the amount goes in within a minute. If not, refund the builds: that is possible as long as nothing was credited. Once the Mac is removed or paired with another account nobody can trust it again: then its owner signs a wallet on the page of his earnings, and the payout there does not ask for the mark |
| What owner … has earned with his Macs has been payable for more than a day and is not in his balance: … | The alarm says why. A service that does not answer: look at `identity-svc` or `providers-svc`, and at the policies between them and `billing-svc`. He owns no workspace: the amount waits until he does. A frozen workspace makes no alarm |
| Payout … was approved more than a day ago and is not paid | `payout-svc` is off, or waits for one of the reasons above |
| … owner(s) of Macs have earned enough for a payout for more than a day and got none | Nothing was approved for them. Is the limit of the day for all used up every day, raise it in both services. If not, the log of `billing-svc` says why its run fails |

### 10.3 Stopping

- **One owner:** `POST /api/v1/admin/earnings/<user id>/stop` with `{"stopped": true, "reason": "…"}`, as an administrator. `admin` has no page for it yet. A payout that is approved and not signed comes back; a signed one goes on, since nobody can call it back. `false` lets him be paid again.
- **All of them, at once:** `kubectl -n iogrid scale deployment/payout-svc --replicas=0`. What is signed may still count on the chain; the service finds it when it runs again.
- **All of them, for longer:** `IOGRID_PAYOUTS: "off"` and a restart of `billing-svc`: no new payout is approved, and the owners' pages say so. The public texts do not know it: `OWNERS_ARE_PAID` in `web/src/content/products.ts` and the pages that use it, `/token`, `/terms`, the README and `docs-site` say that owners are paid. `web/src/test/what-we-sell.test.tsx` holds the website to it.

### 10.4 After a restore of the database

The books went back and the chain did not. Payouts of the lost time look unpaid, and what the owners did in that time is gone too: wallets that they set or changed, payouts that you stopped, builds that were refunded.

1. **Before the restore**, or at once when it has already happened: `kubectl -n iogrid scale deployment/payout-svc --replicas=0`, `IOGRID_PAYOUTS: "off"`, and restart `billing-svc`. `payout-svc` notices a restore by itself and stops with an alarm; do not count on it, and leave it at 0 until everything below is entered.
2. After the restore: the page of the paying wallet in the explorer shows all its transactions. Take those since the time of the copy, the oldest first, and leave out what the books have: `sql "SELECT signature FROM payout_attempt UNION SELECT signature FROM payout_known"`. For each of the others write down the wallet, the amount and the time. One that failed moved nothing: enter it as in step 6.
3. **Before you enter a payout:** stop again who was stopped, and refund again what was refunded. A build that was refunded in the lost time looks payable now. Left so, it takes the place of a build in step 5 that was really paid, and that one is paid a second time. A refund that is refused, because its build is in a payout that is still open here: make it after step 4.
4. Does its payout still stand in the books, open? `sql "SELECT id, created_at, wallet, amount FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL"`. It is the same one only when the wallet **and** the amount agree and it was approved before the transaction. Then `sql "SELECT payout_seen('<transaction>', '<payout id>', '<your name>')"` enters it as paid.
5. Is the payout gone as well? The owner is in `sql "SELECT DISTINCT owner_user_id FROM payout_wallet WHERE wallet = '<wallet>'"`; when the wallet is gone too, enter the transaction as in step 6 and write to its owner before you go on: his builds look unpaid. Enter the payout with his oldest payable builds, and parts of a phone, up to the amount, as `billing-svc` had chosen them. `<amount>` is in the smallest part, 1 GRID = 1000000000, and `<day>` the day of the transaction. When less was payable in the books than was sent, the builds of the rest are lost too and nothing can be paid twice for them. The lines fail and change nothing when nothing was payable (then as in step 6), and when a payout of this owner is still open: an owner has one at a time, so end that one first, as in step 4 or with `sql "SELECT payout_return('<payout id>', 'the database was restored')"`.
   ```sql
   BEGIN;
   WITH builds AS (
     SELECT build_id, part, amount FROM (
       SELECT build_id, part, amount, sum(amount) OVER (ORDER BY closed_at, build_id, part) AS upto
         FROM earning_now WHERE owner_user_id = '<owner>' AND state = 'payable') e
      WHERE upto <= <amount>
   ), p AS (
     INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network)
     SELECT '<owner>', '<day>', '<wallet>', sum(amount), 'devnet' FROM builds RETURNING id
   )
   INSERT INTO owner_payout_item (payout_id, build_id, part, amount) SELECT p.id, build_id, part, builds.amount FROM p, builds;
   SELECT payout_seen('<transaction>', id, '<your name>') FROM owner_payout
    WHERE owner_user_id = '<owner>' AND paid_at IS NULL AND returned_at IS NULL;
   COMMIT;
   ```
   **What a customer sent from his balance** ([ADR 0004, section 9](./adr/0004-paying-for-builds.md#9-sending-to-a-wallet)) looks the same on the chain, and after the restore he has it in his balance a second time. It is a send when the owner of the wallet has no earnings, or when too little was payable for the amount; when it can be both, ask him. `<workspace>` is the one that he sent from. **First enter what was bought in the lost time** ([8.1](#81-money-that-came-to-our-wallet), [8.2](#82-buying-credit-through-ping)): then the balance mostly has what he sent. Has it less, because he has spent it since, the balance goes below zero by what is missing, as when a payment is given back, and the workspace gets no new build until it is filled again. The lines count that in `taken_back`, for the database allows no other balance below zero.
   ```sql
   BEGIN;
   WITH p AS (
     INSERT INTO owner_payout (owner_user_id, wallet, amount, network)
     VALUES ('<owner>', '<wallet>', <amount>, 'devnet') RETURNING id
   ), a AS (
     UPDATE credit_account SET available = available - <amount>, taken_back = greatest(taken_back, <amount> - available), updated_at = now()
      WHERE workspace_id = '<workspace>' RETURNING workspace_id
   ), s AS (
     INSERT INTO wallet_send (id, workspace_id, payout_id, amount)
     SELECT gen_random_uuid(), workspace_id, p.id, <amount> FROM p, a RETURNING id, workspace_id
   )
   INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why)
   SELECT workspace_id, 'send', id::text, -<amount>, 0, '<your name>', 'lost in a restore' FROM s;
   SELECT payout_seen('<transaction>', id, '<your name>') FROM owner_payout
    WHERE owner_user_id = '<owner>' AND paid_at IS NULL AND returned_at IS NULL;
   COMMIT;
   ```
6. A transaction that no payout can be entered for: `sql "SELECT payout_seen('<transaction>', NULL, '<your name>')"`.
7. Tell the owners that a wallet set since the copy has to be set again: an open or a new payout goes to the wallet that the books know now.
8. Close the alarms and set `payout-svc` to 1 replica. It holds the whole history against the books once more before it signs anything, and an alarm names what was forgotten. None after ten minutes: `IOGRID_PAYOUTS: devnet`, and restart `billing-svc`.

### 10.5 Another key

`payout-svc` finishes what the old key signed only from the bytes it stored, and it holds the history of the wallet it has now against the books. So: `IOGRID_PAYOUTS: "off"`; wait until `sql "SELECT count(*) FROM payout_attempt WHERE outcome = ''"` is 0; change `key.json`, restart, look at the address in the log; fill the new wallet; switch on. When the old key may be in other hands, move its GRID first and wait afterwards.

### 10.6 The way back

`replicas: 0`, `IOGRID_PAYOUTS: "off"`, and the images before. The tables stay. Never run the migrations `0013` to `0015` backwards on a system with earnings: they are the only record of what the owners are owed and of what was paid. `0019` refuses to go back: two parts of a phone cannot become one row again. `0023` refuses too: what was earned is in the balances ([10.8](#108-earnings-go-into-the-balance)).
The image of `billing-svc` from before `0019` cannot close a charged build on the tables after it: `build-gateway` tries again until the newer one is back, and nothing is lost. So go back with `build-gateway` first, and with `billing-svc` only when it must be.

### 10.7 A refund of a phone

A phone earns while it runs, a part for every 10 minutes, and its owner is paid for them long before it ends. A refund ([section 8](#8-credit-for-ios-builds-and-alarms)) gives the customer the charge of the parts that are in no payout yet. What is in a payout stays with the owner and stays charged. The answer says how much came back (`refunded_amount`).
If the customer should have the rest as well, give him credit by hand: that costs us, not the owner. Is the phone still running, the refund ends its hold first; the phone gets no more time and ends within about a quarter of an hour, and these last minutes are free. A second refund of the same phone is refused.

### 10.8 Earnings go into the balance

From migration 0023 on, what a Mac earned goes into the balance of its owner ([ADR 0009, section 11](./adr/0009-providers-earn.md#11-earnings-go-into-the-balance)). It needs no payouts and no `payout-svc`.

**The order:** `identity-svc` and `providers-svc`; the network policies and `billing-svc-config` with its two new addresses; `billing-svc`, which brings the migration, and its volume `workload` (section 6.1, step 5: from now on it shows `identity-svc` who it is); `gateway-bff`; the website and the admin site. With an older `identity-svc` or `providers-svc` nothing goes in and nothing is lost.

**What changes, and for whom.** Whoever has no wallet for his earnings gets everything that is payable in the first minutes, also what was earned in the weeks before. Whoever has one keeps the payouts and can change that himself. While an older pod of `billing-svc` still runs, it sends what is payable to those with a wallet, also to one who chose the balance a minute before: to his own wallet, and never a second time.

**Does it work?**

```bash
sql "SELECT count(*), sum(available) / 1e9 AS grid, max(created_at) FROM credit_entry WHERE kind = 'earned'"
# Payable for more than an hour, and not on its way to a wallet: nobody, or his workspace is frozen, or an alarm of 10.2 says why.
sql "SELECT e.owner_user_id, sum(e.amount) / 1e9 AS grid FROM earning_now e
      WHERE e.state = 'payable' AND e.payable_from < now() - interval '1 hour'
        AND NOT EXISTS (SELECT 1 FROM payout_wallet_now w WHERE w.owner_user_id = e.owner_user_id) GROUP BY 1"
```

The page **Balances** of the admin site says for each workspace how much came in as earned, and the page of a balance lists each day of it.

**Back:** the older website and `gateway-bff`, then the older `billing-svc`. The migration stays: it refuses to go back, because the credits are in the balances. The older `billing-svc` works on it: what is in a balance stays there and can be spent, and it lists each credit as a payout to `balance` that is paid. It puts nothing more in: what is payable then waits, or goes to a wallet where there is one. When the newer one comes back, it goes on where it stopped. The older `gateway-bff` lets an admin send from the workspace again, also what its owner has earned.

Two things to know while the older `billing-svc` runs, also for the minutes of a roll-out in which an older pod is the one that pays:

- It counts what went into balances as payouts of the day. The first round credits weeks at once, so after it payouts and sends of everybody may stand still until midnight UTC, with the alarm `payout_limit`. Nothing is lost, it comes later.
- Whoever connects a wallet in that time is paid to it, and no choice is kept. When the newer one comes back, his earnings go into the balance without a word to him. So write the choice for them before it starts, with the time at which the older one went in; twice does no harm:

```sql
INSERT INTO earning_choice (owner_user_id, goes_to)
SELECT w.owner_user_id, 'wallet' FROM payout_wallet_now w
 WHERE w.set_at >= '<since>'
   AND NOT EXISTS (SELECT FROM earning_choice c WHERE c.owner_user_id = w.owner_user_id AND c.at > w.set_at)
RETURNING owner_user_id;
```

**A workspace that was deleted** takes its balance with it, also what its owner earned. No page deletes one; the API of `identity-svc` does, and it does not ask for a balance yet. The balance is still in the ledger: open it in the admin site by its number, give the owner the same amount in another workspace of his with "Give GRID" and the id of the old one as the reason, and stop the old one, so that it is there only once.

**An earning that was wrong and is in a balance** cannot be taken back, as one that was paid out cannot: the refund of the build is refused, and "Take GRID back" takes at most what the workspace was granted or has bought. Stop the owner and the Mac, so that no more comes in, and stop the balance ([section 8](#8-credit-for-ios-builds-and-alarms)), so that nothing leaves it.

---

## 11. New versions of the provider program

A Mac gets a new version from us when we say so, and we choose how firmly ([ADR 0012](adr/0012-a-mac-gets-new-versions-from-us.md)). So does a computer with Linux or Windows where the install command has put a program that knows our key ([ADR 0029](adr/0029-a-linux-computer-updates-itself.md), [ADR 0030](adr/0030-a-windows-computer-updates-itself.md)); what this section says of Macs holds there too. Publishing a release gives it to nobody who has the program already.

The page "Versions" of the admin console (in its foot, and from `Today`) shows and does what this section says. The same without a browser:

```bash
versions() { kubectl -n iogrid exec deploy/providers-svc -- /usr/local/bin/providers-svc versions "$@"; }
versions                      # each machine: version, what is wanted there, how far it is, and why it failed
versions log                  # who has ordered what, when and why
versions order -h             # every flag
ME=<your user id>             # it stands in the log
```

Each order is a new row in `program_orders` with who, when and why. **The newest order for a version and a way counts**, so the next one for the same version and way takes its place, also when it is for one Mac and the one before was for all. A Mac hears it within a minute, and one that is off when it is back. `providers-svc` takes no version whose `iogrid.pkg` is not in our releases: only the step after Apple's signature puts it there.

| Way | What happens |
|---|---|
| `offer` | Its owner reads "Version X is there", what is new, and has one button. Nothing happens until he presses it, or has chosen "always update by itself" |
| `self` | It comes when nobody uses the Mac |
| `must` with `-due` | Until then as `self`. From then on the Mac gets no new order until it has the version: `workloads-svc` gives it none, whatever its program says |
| `must` with `-due` and `-now` | Only for a real danger. At that time what runs there ends: phones are saved and move, builds go to another Mac. A program that does not obey loses its orders ten minutes later. When `-due` is past already, all this counts from the order: phones always have their three minutes, also on a Mac where the new version is not there yet or has failed |

Of several orders that reach a Mac the highest version that comes by itself counts (`self`, `must`, or an offer to which its owner has said yes), and only when there is none, the highest that is offered. The time of a `must` stands: a repaired version, given out with `self`, reaches the Macs that must have the one before, and they work again when they have it.

**A Mac with the VPN alone is not in here:** it is in no account, and our server does not know its version. It looks every two to six hours, and takes the newest version once the list of that one is signed (`iogridd.json.sig`) and `iogrid-vpn.pkg` is in its release ([ADR 0035](adr/0035-the-vpn-takes-its-next-version-itself.md)). So those two are the order, for all of them, and [11.5](#115-before-the-small-package-goes-out) says what has to be seen before. To stop a version there, take the package out of its release; Linux and Windows go on. Who has that version already can still add the whole ioGrid to it with a click, and that way does not ask the signed list ([ADR 0036](adr/0036-the-application-grows.md)): it is stopped only when `iogrid.pkg` is gone from `/v<version>/` too, with the same `gh release delete-asset`. The website gives out the package in `provider-latest`, so put the one of the version before there too. Who has the version keeps it, so repair it under a higher number: the Macs that are awake have that one about six hours later.

```bash
gh release delete-asset provider-v0.1.24 iogrid-vpn.pkg --repo iogrid/iogrid
before=$(mktemp -d)
gh release download provider-v0.1.23 --repo iogrid/iogrid --pattern 'iogrid-vpn.pkg*' --dir "$before"
gh release upload provider-latest "$before"/iogrid-vpn.pkg* --repo iogrid/iogrid --clobber
```

What happened on such a Mac says `/var/log/iogrid-vpn.log`. A Mac with the whole ioGrid and the VPN is in here: its VPN follows a quarter of an hour after the program.

### 11.1 To one Mac, to some, to all

Say in `-what` what is new, in one or two sentences: the owner reads it as it stands.

```bash
# 1. Our own Mac first, by itself.
versions order -by $ME -version 0.1.8 -way self -machines <machine id> -what "Phones start faster." -reason "first Mac"
# 2. One Mac in ten; the first one stays named.
versions order -by $ME -version 0.1.8 -way self -share 10 -machines <machine id> -what "Phones start faster." -reason "10 %"
# 3. Everybody hears of it. With -way self instead, everybody gets it.
versions order -by $ME -version 0.1.8 -way offer -share 100 -what "Phones start faster." -reason "all"
```

`providers-svc` holds us to these steps. It says what is against an order, and takes it only with `-insist` (on the page: "Do it all the same"), when

- it is for a share, and no Mac has run this version for 15 minutes and still speaks to us;
- it is for more than 10 of 100 Macs, and no Mac of a share of up to 10 has run this version for 15 minutes: it says how many of ours are in such a share. When that is none, insist;
- it is for a share, and the version has failed on a Mac, or a Mac began to install it and has said nothing for 5 minutes: it says on how many, and on how many it runs;
- it is for a share, and the version was stopped: it says when and why, until a share has had it again;
- it takes the place of another order, and machines that still need the version would not get it any more.

More than three Macs by name count as a share. The log keeps who has insisted. To stop is never refused.

After each step wait until `versions` shows the version on these Macs, state `current`, and that they have taken orders. The same share is always the same Macs, and a larger one holds the smaller one. Named Macs come on top. `-every-system` includes Linux and Windows; without it a share is one of Macs. Look first that the release has `iogridd.json.sig`: without it Linux and Windows say "fetching" with a reason, and with `must` they get no orders. Alpine, the .deb, the .rpm, and a Windows where only the .msi was run get nothing by themselves: `versions` says "offered", and the owner reads what to do.

### 11.2 To stop it

```bash
versions stop -by $ME -version 0.1.8 -reason "it loses the network after an hour"
```

Within a minute no Mac begins any more. One that is in the middle of the change ends it, or goes back by itself. **A Mac never goes to an older version from here:** repair it and give out a higher number. What a bad version does to a Mac that has it is stopped in the usual ways (sections 7.4 and 7.6).

### 11.3 Who has not got it

| `versions` says | What it means |
|---|---|
| `needs the command once` | A program from before 0.1.7. It never asks: its owner runs the install command once more |
| `offered` | Its owner has not said yes |
| `waits for 2` | So many customers are there. No new ones come. ioGrid's own models for AI count for a moment and leave by themselves. Phones that are open there are told, saved and closed, at once when its owner has pressed the update and after a day when it comes by itself. After 24 hours the log has the warning `provider.update_waits`. Name this Mac in an order with `-way must -now` if it cannot wait. If others must have the same version, that order would take the place of theirs, and says so: name them too, or wait until they have it |
| `fetching` with a reason | It tries again after ten minutes: no room on the disk (1000 MB are needed, on Linux and Windows 600), or the download broke off. When the reason is what the installer says, something on that Mac is in its way (a port in use, for example): it tries twelve times, with longer pauses |
| `failed` with a reason | The new version did not work there and the old one is back; the log has `provider.update_failed`. It is not tried again on this Mac: give out a higher number. If a lower one would do there, stop this one: it hides the lower one, also one with `must`, and the Mac gets no orders. "Not signed by us" is tried again after an hour, and then after longer pauses. "Not all of the old version is back" with a reason: a service of iogridd does not start there; it tries that again by itself, and a restart of the Mac helps. Until then no other version comes there; if it stays so, its owner runs the install command. **If several Macs say that, somebody may serve another file at `releases.iogrid.org`:** stop the order and look |
| `gets no orders` | `must`, and the time has come |
| `not there` | It has said nothing for five minutes |

The version is what the program says of itself. Nothing proves what runs on somebody else's computer.

On the Mac itself `iogridd status` says the same, and `/private/var/log/iogrid/iogridd.log` what the job of root did. On Linux that is `journalctl -u iogrid-update`, and on Windows `C:\Program Files\iogrid\update\update.log`.

### 11.4 Settings

`PROGRAM_RELEASES` at `providers-svc` is the beginning of the address of our releases, only for a trial: without it `https://github.com/iogrid/iogrid/releases/download/provider-v`. The Macs load from `https://releases.iogrid.org/v<version>/iogrid.pkg`, and Linux and Windows what `iogridd.json` beside it names. That address is built into the program.

### 11.5 Before the small package goes out

`publish` of `iogrid-vpn.pkg` gives a version to every Mac with the VPN alone, within about six hours. Such a Mac takes the next one only if its program has the key with which our lists are signed: **a version with another key is the last one that it ever takes.** 0.1.24 is the first version that takes the next one by itself, so see all of this before its `publish`, and before that of each later version. The steps before are in [installer/README.md](../installer/README.md#release). The signing service must not send `mac-package-signed` for `iogrid-vpn` by itself: that is `publish` without a stop.

1. **The package is made.** The run of `mac-release.yml` with the step `package` and the package `iogrid-vpn` is green: the program has our number at Apple and the key of the variable `UPDATE_KEY`. Without one of them it is red.
2. **The list is signed, and with that key.** `iogridd.json.sig` is in the release of the tag. Take the program, the list and the signature from there, on a computer with OpenSSL 3 (that of macOS cannot do it):

   ```bash
   cd "$(mktemp -d)"
   gh release download provider-v0.1.24 --repo iogrid/iogrid --pattern 'iogridd.json*' --pattern VPN-signed.tar.gz
   tar -xzf VPN-signed.tar.gz
   key=$(gh api repos/iogrid/iogrid/actions/variables/UPDATE_KEY --jq .value)
   LC_ALL=C grep -aqF "$key" io.iogrid.vpn && echo "the program has this key"
   { printf '\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00'; base64 -d <<<"$key"; } >key
   base64 -d iogridd.json.sig >signature
   openssl pkeyutl -verify -pubin -keyform DER -inkey key -rawin -in iogridd.json -sigfile signature
   head -c 30 iogridd.json
   ```

   It has to say `the program has this key`, `Signature Verified Successfully`, and this version.
3. **Apple has accepted the package, and it works.** Start the step `try` for `iogrid-vpn`. Open the package that is its result `mac-package` on a Mac of ours that has the version before, at its own screen, because the VPN can end a line over ssh:

   ```bash
   sudo installer -pkg iogrid-vpn.pkg -target / && iogrid-vpn version
   iogrid-vpn on && curl -s https://1.1.1.1/cdn-cgi/trace | grep ^ip=; iogrid-vpn off
   sleep 90; sudo grep -o '"look":"[^"]*"' "/Library/Application Support/iogrid-vpn/state.json"
   sudo cat /var/log/iogrid-vpn.log
   ```

   It says this version, a website sees another address than the Mac's own, and `look` is a time within the next four hours. Without `look`, or with `this program was built without our keys` in the log, it will never take a version.
4. **`publish`.** If one of the three was not right, do not: repair it under a higher number. A list that is signed stays as it is. `iogrid.pkg` of this version is published first and `iogrid-vpn.pkg` after it, because the app of the small package fetches the other one with a click.
5. **From the version after 0.1.24 on, a Mac of ours goes first.** It has the version before, and you sit at its screen. Right after `publish` let it look at once:

   ```bash
   sudo pkill -STOP -f 'io.iogrid.vpn serve'
   sudo sed -i '' -E 's/"look":"[^"]*"/"look":"2027-01-01T00:00:00Z"/' "/Library/Application Support/iogrid-vpn/state.json"
   sudo pkill -KILL -f 'io.iogrid.vpn serve'; sleep 3; iogrid-vpn on
   sudo tail -f /var/log/iogrid-vpn.log
   ```

   About two minutes later the log says `0.1.24: 0.1.25 takes over`, and three minutes after that `0.1.25 has taken over from 0.1.24`. Anything else: stop the version, as above. The others take it over the next six hours.

---

## 12. Macs that their owners have paused on the website

An owner pauses his Mac under **My computers** from any device, and lets it go on there. The time is `paused_at` in `providers`, the database of `providers-svc`; empty means that it is not paused. A pause that somebody made at the Mac itself (`iogridd pause`) is not in there, and nothing of this section ends it: `says_paused` is what its program said of that with its last heartbeat. With either pause a build goes to its end, and the phones that are open there end as `moving` (7.6).

Either pause also ends new VPN connections: `vpn-svc` asks `providers-svc` before it gives a customer a computer, writes a paused one down as `stopped` in `vpn_providers`, and takes another. Connections that are open go to their end. The computer gets new ones again with its first report after the pause, within half a minute.

While `providers-svc` does not answer, `workloads-svc` goes by its last answer for each machine: one that was paused, or must have a new version, gets nothing new until there is an answer again. If `workloads-svc` starts again in that time, it has had none, and then only what the program itself knows of its pause counts. So start `providers-svc` first. `vpn-svc` does the same: it goes by its last answer, and without one it takes the computer for not paused.

### 12.1 The way back to an older website

A website from before My Macs has no "Go on", so a Mac that was paused there would earn nothing, and its owner could not change it. Look who that is:

```bash
sql() { kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres -d providers -Atc "$1"; }
sql "SELECT id, owner_user_id, paused_at FROM providers WHERE paused_at IS NOT NULL ORDER BY paused_at"
```

Then do one of these two, right after the website:

| | What happens | When the newer version is back |
|---|---|---|
| End the pauses: `sql "UPDATE providers SET paused_at = NULL WHERE paused_at IS NOT NULL"` | These Macs take work again within a minute | They are not paused; their owners pause them again if they want to |
| Put `providers-svc` back too. It starts on the newer database and does not know the column | The same | **The pauses are still stored, and count again** |

Either way a Mac works that its owner wanted to rest. Write to the owners in the list: until the newer website is back, `iogridd pause` at the Mac does it.

## 13. A Mac for builds and nothing else

A code from the website lets a computer do everything that its program says it can do. For a Mac that is to build iPhone apps and nothing else, make the code here. The server then holds the Mac to that, whatever its program reports.

```bash
kubectl -n iogrid exec deploy/providers-svc -- /usr/local/bin/providers-svc \
  pair-code --owner "$OWNER_ID" --only ios_build --minutes 30
```

The code is the last line. It is good for one computer and for the minutes that you name, 60 at most. Whoever has it can add a computer to this account, so do not put it into a ticket or a chat. On the Mac:

```bash
curl -fsSL https://iogrid.org/install/mac | IOGRID_PAIR_CODE=<the code> sh
```

`--only` takes one kind of work or several with commas: `bandwidth`, `docker`, `gpu`, `ios_build`, `android_build`, `program`. `--label` is the name of the account that the Mac shows. For customers' private code the Mac still needs [our mark](#74-check-a-mac-and-mark-it-as-trusted).

**What it does not get.** No traffic of the proxy or the VPN, no containers, no Android builds, no customers' programs, no speech. Also no iPhone that somebody opens in the browser: that runs a stranger's app until he ends it, so it is no build. This holds for every limit, and for Android phones too, also with `android_build`. Nor does it help people with signing in: that comes over the line for programs, which it does not get.

**Nothing takes the limit away**: no later report, no switch of the owner, no mark of an administrator, no other code, and no other account. It belongs to the key of the Mac. A Mac that is set up again has a new key and keeps the limit all the same, as it keeps a stop and its owner's pause: we know it by the mark of its hardware ([ARCHITECTURE 11.1](ARCHITECTURE.md#111-add-a-machine)), or its owner says that it is the one from before. A code without a limit changes nothing. A code with another limit leaves only what both allow, and nothing at all when they have nothing in common.

**Two other things that sound alike** and change nothing here: the stop by an administrator ([§7.4](#74-check-a-mac-and-mark-it-as-trusted)) gives a computer nothing new until he lifts it, whatever its limit, and does not touch the limit; the scope `builds` of a customer's key says what may be ordered with that key, not what a computer does.

**A Mac that is there already** gets the limit when the same command runs on it with such a code. If the code is not taken, because it was used or its time is over, the program is new and the command still ends with an error (exit code 4) and "the code was not used": then the Mac has **no** new limit. Make a new code, and look at `only_kinds` with the lines below before you count on it. The command starts its program again, so its open connections end; also when it does not start again, its line for programs and its place as its owner's own VPN end within two minutes. After two minutes at the latest it gets no new traffic of the proxy and no new build that it may not have, and customers' programs are taken from it. While `providers-svc` does not answer, nothing of that ends. The VPN chooses it no more after six minutes. A build that runs goes to its end. A phone in use has no end of its own, so it ends with the next question of the Mac: who had it pays the minutes until then, and reads why. One that has not begun gets another Mac.

**What its owner sees.** His page says it in one sentence: "This Mac was added for iPhone builds and nothing else, so nobody opens a phone on it. No switch here or on the Mac changes that. To use it for more, write to us at support@iogrid.org." What the limit leaves out stands there as "Not on this one", without a word about a switch. The answer to the pairing names the limit too (`only_kinds`). The program of the Mac hears `403 kind_not_allowed` at the services that it may not use, and never that it should be paired again.

**To lift it**, when its owner has written to us and it is to do more. Nobody can do this but whoever may write to the database. It counts within two minutes, and then its owner switches on at the Mac what he wants:

```bash
sql() { kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres -d providers -Atc "$1"; }
sql "UPDATE providers SET only_kinds = NULL WHERE public_key = (SELECT public_key FROM providers WHERE id = '$PROVIDER_ID') OR computer_mark = (SELECT computer_mark FROM providers WHERE id = '$PROVIDER_ID') RETURNING id"
```

That takes it from every entry of the Mac. One that is left out would give the limit back when the Mac is set up again.

**Where the limit ends.** With a new key a Mac is a new computer to us in two cases: in another account, and where its program sends no mark of the hardware (an older program, a virtual machine) until its owner says that it is the one from before. Pair it with a new code from here, never with one from the website.

Look at the limits, and at the codes that were made here:

```bash
sql() { kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres -d providers -Atc "$1"; }
sql "SELECT id, owner_user_id, only_kinds FROM providers WHERE only_kinds IS NOT NULL"
sql "SELECT occurred_at, metadata FROM audit_events WHERE metadata->>'transition' = 'code_made' ORDER BY occurred_at DESC LIMIT 20"
```

An entry names the kinds, the end and the `pairing_id` of the code, never the code. The account is not in it: it stands in `pairing_tokens`, whose `token` is this id, while the account exists. The id of a code with a limit begins with `only:`.

**Order of an update.** `providers-svc` first and alone, until the new one is ready and no older one is left. If it does not get ready, put the old one back and do not touch the others. Then `workloads-svc`, `vpn-svc` and `program-gateway`, and the first code only when all four run. When the versions are mixed all the same, a limited Mac gets less, never more:

| Older than the limits | What happens |
|---|---|
| `workloads-svc`, `vpn-svc` or `program-gateway` | It does not know a limited Mac, and refuses it. All others work |
| `providers-svc`, while one of the other three is new | It refuses a code with a limit. The new ones take it for one that does not answer. A pod that has just started has no answer from before, so there **no computer at all gets in from its first minute**, limited or not; one that knows a computer goes by the last answer for 15 minutes. It ends when a new `providers-svc` is there |

**The way back** is the other way round: first remove the limited Macs on the page of their owner, or stop them, because four older services let them do everything. Then `workloads-svc`, `vpn-svc` and `program-gateway`, and `providers-svc` last.

## 14. The key of the Android app

A phone takes a newer version only from the key that signed the one it has, or from one that this key has named. What the keys are and where they lie: [mobile/android/RELEASE.md](../mobile/android/RELEASE.md#the-keys). `android-key.sh` is the script that made them, on the computer where they lie.

1. **Done on the first day, because it cannot be done later:** the next key is made, and the first one has signed that it may follow (`proof` in `mobile/android/release/signer.txt`). Without this, a lost key means a new app that everybody has to install again.
2. **GitHub has lost it:** `android-key.sh make` puts it back. It never makes a second one. After a `replace` (point 4) it puts the first key back, which `signer.txt` then refuses: run `replace` once more.
3. **That computer is gone, with both copies:** releases go on with the key at GitHub. But GitHub gives no key back, and the next one is gone: from that day a lost or stolen key means a new app (point 5). So do this first: make a new next key on another computer, and let a run of the workflow have the first key name it (`apksigner rotate`). **Still owed:** a second copy of the next key outside that computer, in the platform's secret store. Not at GitHub: whoever may push a tag reaches every environment there, and one stolen login would take both keys.
4. **A theft at GitHub: `replace` heals it.** Who had a login that may push tags, or the environment, can have the first key and the upload key, and not the next one. **First take away the rights and logins that led there**, or he gets the next key too. Then `android-key.sh replace` puts the next one in its place at GitHub and prints the new `signer.txt`. Put that on main, count `versionCode` up, and press the tag. The next key signs alone, with the proof; the first one is not needed. The same steps help when the first key is gone everywhere.
5. **A theft from that computer: `replace` does not help.** He has the next key and the password as well, and goes on signing what phones take. What helps is **a new app under a new name** (another `applicationId`), with keys from a computer that nobody was in. Everybody has to install it and take the old one off; the phone gets another number, and a paid month comes back with its code. Until they have done so, a last version of the old app can tell them, signed by a new key that the first one names (`apksigner rotate`), and not by `next`: where that one arrives first, his are refused.
6. **There is no way back.** A phone with that version takes nothing from the first key any more, neither from a thief nor from us. So `signer.txt` on main has to say the same as the environment, or nothing is signed.
7. **What a thief can do:** sign a package that phones take for ours. He cannot put it on our page, and the app looks nowhere else, so somebody has to install it by hand from him. Each phone is safe from the moment it has the version of point 4. One that has taken his package before refuses ours until the app is taken off. Say on `/vpn` what has happened, and that the app comes from there alone.
8. **Google:** ask in its store for another key for the app, and for another upload key. What we hand in is signed with the upload key alone. Where Google knows us as the developer of packages from our own page, it has to know the new key before the tag.
9. **Why signature v3 and not v3.1:** v3.1 gives Android 13 and later the new key, and all others the old one, which then has to sign every version as well. All our phones have Android 10 or later and read v3, so one key is enough.
10. **After it** there is no next key. Make one the same week, and let the key of that day name it. The line `before` stays in `signer.txt`.
