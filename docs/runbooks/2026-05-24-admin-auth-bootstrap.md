# 2026-05-24 — admin NextAuth bootstrap

> Per-incident playbook: when a fresh prov / fresh admin Deployment
> first comes up, NextAuth needs three Secrets in place before
> `/api/auth/session` returns HTTP 200. This walkthrough captures the
> exact commands so it never takes 4 distinct issues again
> (#475 + #476 in this session).

## TL;DR — one command

```bash
./scripts/admin-auth-bootstrap.sh
```

Idempotent. Mints AUTH_SECRET if absent, rotates admin_user
password each run, refreshes DATABASE_URL Secret, applies the
NextAuth Drizzle schema (`user`, `account`, `session`,
`verificationToken` — all `IF NOT EXISTS`), rolls the Deployment,
and verifies `/api/auth/session` returns 200 on a retry-budgeted
probe.

## TL;DR — manual (only if the script is unavailable)

```bash
# 1. AUTH_SECRET — random 32-byte NextAuth signing key.
SECRET=$(openssl rand -base64 32)
kubectl -n iogrid create secret generic admin-auth-secrets \
  --from-literal=AUTH_SECRET="$SECRET" \
  --dry-run=client -o yaml | kubectl apply -f -

# 2. admin DB schema + role in shared iogrid-pg CNPG cluster.
PASS=admin_$(openssl rand -hex 16)
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- \
  psql -U postgres -c "CREATE DATABASE admin;"
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- \
  psql -U postgres -c "CREATE USER admin_user WITH ENCRYPTED PASSWORD '$PASS';"
kubectl -n iogrid exec iogrid-pg-1 -c postgres -- \
  psql -U postgres -c "GRANT ALL PRIVILEGES ON DATABASE admin TO admin_user;"

# 3. DATABASE_URL → DrizzleAdapter sees a non-null `db`, NextAuth
#    EmailProvider's MissingAdapter error goes away.
URL="postgres://admin_user:$PASS@iogrid-pg-rw.iogrid.svc.cluster.local:5432/admin?sslmode=require"
kubectl -n iogrid create secret generic admin-db-secrets \
  --from-literal=DATABASE_URL="$URL" \
  --dry-run=client -o yaml | kubectl apply -f -

# 4. Roll the Deployment so envFrom picks up the new Secrets.
kubectl -n iogrid rollout restart deploy/admin
```

`infra/k8s/base/admin/deployment.yaml` declares both Secrets in
`envFrom` with `optional: true` so the Deployment doesn't fail to
start when the Secrets don't exist — the binary surfaces the
MissingAdapter / MissingSecret error instead, which is easier to
debug.

`AUTH_TRUST_HOST=true` is hardcoded in the Deployment env (not in a
Secret) — it's a constant for any cluster behind a reverse proxy
that terminates TLS (Traefik does).

## What admin/ reads, and where it comes from (#794)

`infra/k8s/base/admin` declares all of it. Values never go in the repo.

| Source | Key | Env var in the pod | If missing |
|---|---|---|---|
| ConfigMap `admin-config` | same as the env var | `AUTH_URL`, `AUTH_TRUST_HOST`, `IOGRID_ADMIN_HOST`, `IOGRID_ADMIN_EMAILS`, `IOGRID_PROVIDERS_RPC_URL` | in git |
| Secret `identity-svc-secrets` (`infra/k8s/sealed-secrets`) | `IOGRID_SERVICE_TOKEN` | `IOGRID_SERVICE_TOKEN` | pod does not start |
| Secret `iogrid-smtp` (`gitops/flux/iogrid-secrets-skeleton.yaml` §2) | `host`, `port`, `username`, `password`, `from_address` | `EMAIL_SERVER_HOST`, `EMAIL_SERVER_PORT`, `EMAIL_SERVER_USER`, `EMAIL_SERVER_PASSWORD`, `EMAIL_FROM` | pod does not start |
| Secret `admin-auth-secrets` (this script) | `AUTH_SECRET` | `AUTH_SECRET` | `MissingSecret` |
| Secret `admin-db-secrets` (this script) | `DATABASE_URL` | `DATABASE_URL` | `MissingAdapter` |
| Secret `admin-secrets` (optional) | `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | same | Google sign-in does not work |

### Moving a live Deployment off hand-set values

If the live Deployment has literal values for these names (`kubectl set env`),
`kubectl apply` is rejected: one entry cannot have both `value` and `valueFrom`.
First check that both Secrets exist and hold every key (this prints names only):

```bash
for s in identity-svc-secrets iogrid-smtp; do
  kubectl -n iogrid get secret "$s" -o json | jq -r '.metadata.name, (.data | keys[])'
done
```

Then replace this one Deployment, keeping the image that runs now (the manifest
may carry a placeholder tag). Removing the literals first would roll a pod
without them.

```bash
kubectl kustomize infra/k8s/base/admin | yq 'select(.kind == "ConfigMap")' | kubectl apply -f -
export IMG=$(kubectl -n iogrid get deploy admin -o jsonpath='{.spec.template.spec.containers[0].image}')
kubectl kustomize infra/k8s/base/admin \
  | yq 'select(.kind == "Deployment") | .spec.template.spec.containers[0].image = strenv(IMG)' \
  | kubectl replace -f -
```

### Seeding an operator

Signing in creates the operator's row by itself, with a random id. Seed it only
when the id must be known in advance, for example to match the person's
identity-svc user id, which admin/ sends to gateway-bff as `X-Iogrid-User-Id`:

```bash
ADMIN_SEED_USER_ID=<uuid> ADMIN_SEED_USER_EMAIL=<email> ./scripts/admin-seed-user.sh
```

Running it again changes nothing. It stops with an error if that email already
has another id, or that id another email. The email must also be listed in
`IOGRID_ADMIN_EMAILS`. `admin-auth-bootstrap.sh` runs the same seed when either
variable is set: it checks both values before it changes anything, and seeds at
the very end, so a conflict there exits 1 but leaves a working sign-in.

## Verification

```bash
for i in 1 2 3 4 5; do
  curl -sS -o /dev/null -w "[$i] HTTP %{http_code}\n" \
    https://admin.iogrid.org/api/auth/session
done
# All 5 should print HTTP 200.

kubectl -n iogrid logs deploy/admin --tail=20 | grep -iE 'error|warn'
# Should NOT show MissingSecret, MissingAdapter, or UntrustedHost.
```

## Failure modes

| Symptom | Cause | Fix |
|---|---|---|
| `MissingSecret` | AUTH_SECRET env not set | Step 1 above |
| `UntrustedHost` | AUTH_TRUST_HOST not set | Deployment env (hardcoded) |
| `MissingAdapter` | DATABASE_URL not set OR points at wrong db | Step 2-3 |
| `connect ECONNREFUSED` | `iogrid-pg-rw` Service not resolvable | Check `kubectl -n iogrid get svc iogrid-pg-rw` |
| the new pod runs and never gets ready, `/readyz` answers 503 | its database does not answer, or lacks the sign-in tables | the log has the reason, in the line below |
| `nobody can sign in, the tables are not ready` | admin/ makes its tables at start and tries again every 10 s; the rest of the line says why it cannot | Check the address, `sslmode`, and that the role may create tables |

## Refs

- [#475](https://github.com/iogrid/iogrid/issues/475) AUTH_TRUST_HOST + AUTH_SECRET
- [#476](https://github.com/iogrid/iogrid/issues/476) DrizzleAdapter DATABASE_URL
- [#422](https://github.com/iogrid/iogrid/issues/422) parent EPIC — admin app separation
