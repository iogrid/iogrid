# `admin/` — iogrid admin console

Independent Next.js 15 App Router for `admin.iogrid.org` (EPIC #422 Phase 1).

## What this is

Admin-only staff console. Surfaces:

- `/` — the open alarms of billing-svc, until somebody closes them.
- `/providers` — paired daemon roster + per-provider transparency audit.
- `/credit` — what the workspaces have to pay iOS builds from: grant, refund, freeze, the open holds ([`docs/RUNBOOKS.md` §8](../docs/RUNBOOKS.md#8-credit-for-ios-builds-and-alarms)).
- `/abuse` — the filter rules of antiabuse-svc.

This codebase is **deliberately separate** from `web/`. Strict-separation invariant: never renders `/provide` / `/customer` / `/vpn` — those live in the user-facing `web/` app on `iogrid.org` (Phase 3 will move user-facing from `iogrid.org` → `iogrid.org` apex).

Founder directive (verbatim, 2026-05-21):

> admin must be an idependent one admin.iogriod.org
> And admis app and user apps cannot be mixed to each other or instnace what is the point of showing the provide option to admin, he needs to access from teh eother indepent apps

## Isolation properties

| Property | admin/ | web/ |
|---|---|---|
| Host | `admin.iogrid.org` | `iogrid.org` → `iogrid.org` (Phase 3) |
| Image | `ghcr.io/iogrid/admin` | `ghcr.io/iogrid/web` |
| CI workflow | `.github/workflows/admin-ci.yml` | `.github/workflows/web-ci.yml` |
| K8s base | `infra/k8s/base/admin/` | `infra/k8s/base/web/` |
| NextAuth cookie domain | `admin.iogrid.org` (host-scoped) | `iogrid.org` (host-scoped) |
| Cookie name | `__Secure-iogrid-admin.session-token` | `next-auth.session-token` |

The host-scoped cookie domain means a session minted on `admin.iogrid.org` is **never** sent to `iogrid.org` / `iogrid.org` and vice-versa. Admins who also act as providers use TWO different cookies, TWO different sessions across the two hosts.

## Development

```bash
cd admin
pnpm install
pnpm dev            # http://localhost:3001 (avoids web's 3000)
pnpm typecheck
pnpm build
```

The admin app uses port `3001` in dev (web/ uses `3000`) so both can run side-by-side.

## Environment

| Var | Purpose |
|---|---|
| `IOGRID_ADMIN_EMAILS` | Comma-separated allowlist of admin email addresses. Required: without it nobody gets in. An address whose domain has letters outside ASCII stands there in both forms, `kate@bücher.example` and `kate@xn--bcher-kva.example`, because browsers send one or the other. Checked by the middleware and again by every route that sends a request on. |
| `IOGRID_ADMIN_HOST` | The host this app is served from. Used for cookie-domain pinning. Default `admin.iogrid.org`. |
| `IOGRID_GATEWAY_BFF_URL` | Internal URL for gateway-bff. Default `http://gateway-bff.iogrid.svc.cluster.local:8080`. |
| `IOGRID_SERVICE_TOKEN` | Shared bearer token for the BFF identity-shim. |
| `IOGRID_IDENTITY_SVC_URL` | identity-svc, which counts each mail with a sign-in link before it goes out ([limits](../coordinator/services/identity-svc/README.md)). When it does not answer, no mail goes out and the sign-in page says to try again. The sign-in with Google and with the organization's own issuer does not need it. Default `http://identity-svc.iogrid.svc.cluster.local:8080`. |
| `IOGRID_PROVIDERS_RPC_URL` | providers-svc RPC URL for the provider list. Default `http://providers-svc.iogrid.svc.cluster.local:8080`. |
| `IOGRID_SITE_URL` | Address of the public website, linked from the sign-in page. Default `https://iogrid.org`. |
| `AUTH_SECRET` | NextAuth JWT signing secret. |
| `AUTH_URL` | Public origin of this app; magic links and sign-in redirects use it. |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | Google OAuth credentials. |
| `IOGRID_OIDC_ISSUER` / `IOGRID_OIDC_CLIENT_ID` / `IOGRID_OIDC_CLIENT_SECRET` / `IOGRID_OIDC_NAME` | Sign-in at the installation's own OpenID Connect issuer, for example the platform's Keycloak. The first three together or none. The installation also has to open the network way to it: [`docs/RUNBOOKS.md` §5](../docs/RUNBOOKS.md#sign-in-at-the-organizations-own-issuer). |
| `EMAIL_SERVER_HOST` / `EMAIL_SERVER_PORT` / `EMAIL_SERVER_USER` / `EMAIL_SERVER_PASSWORD` / `EMAIL_FROM` | The mail server for sign-in links. Without a user no login is sent; with one the server must offer STARTTLS (or listen with TLS on port 465). |
| `DATABASE_URL` | Postgres DSN for the tables of NextAuth (users, linked accounts, sign-in links). Missing tables are created at start. May be the database of web/. |
| `PGSSLMODE` / `PGSSLROOTCERT` | As in libpq, when the address has no `sslmode` / `sslrootcert`: `disable`, `prefer` (default), `require`, `verify-ca`, `verify-full`. |

A request has a size and a time to arrive: [`web/README.md`](../web/README.md#the-size-of-a-request).

Every secret can also come from a file (`X_FILE`, `DATABASE_BINDING_DIR`): [`docs/RUNBOOKS.md` §5](../docs/RUNBOOKS.md#secrets-as-files).

In the cluster these come from `infra/k8s/base/admin`. Which Secret holds which key: [`docs/runbooks/2026-05-24-admin-auth-bootstrap.md`](../docs/runbooks/2026-05-24-admin-auth-bootstrap.md).

## What lands in Phase 2.3

Visual identity (Linear / Notion / Vercel premium-minimal aesthetic) lands in EPIC #422 Phase 2.3. Until then, the chrome here mirrors `web/`'s zinc-on-white shadcn defaults so the move feels lossless. Components in `src/components/ui/` and `src/components/layout/admin-shell.tsx` are the redesign surface.

## Refs

- EPIC #422 — drop `iogrid.org` + independent admin + UX revamp.
- #361 — original admin-split EPIC.
- #408 — the host-aware shim in web/ that this PR replaces.
