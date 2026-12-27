# `admin/` — iogrid admin console

Independent Next.js 15 App Router for `admin.iogrid.org` (EPIC #422 Phase 1).

## What this is

Admin-only staff console. Surfaces:

- `/` — Today: the open alarms, money that is in no balance, new Macs that wait for a yes, who asks to come in, a few numbers, the version that is given out. It looks again every 30 seconds.
- `/people` — a search for a person (by the whole address only), a Mac, a balance, a build or a payment that waits. Below it: `/people/person` (a balance and what happened, giving and taking back GRID, stopping), `/people/macs` with a page for each Mac, `/people/balances`, `/people/asked` ([`docs/RUNBOOKS.md` §8](../docs/RUNBOOKS.md#8-credit-for-ios-builds-and-alarms)).
- `/versions` — which version each machine has, and giving one out ([§11](../docs/RUNBOOKS.md#11-new-versions-of-the-provider-program)).
- `/abuse` — the filter rules of antiabuse-svc.

`/alarms`, `/asked`, `/providers` and `/credit` lead on to these (`next.config.ts`).

An address, a name and a text of a person are strange input. An address is looked for in the body of a request, and what one has typed is kept in the memory of the page (`src/components/people/find.ts`): never in an address of ours, never in the browser's storage, never in a log line.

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

## How it looks

The parts in `src/design/` and the values in `src/styles/design-tokens.css` are copies of those in `web/src`, because the two apps are separate packages. Whoever changes a part or a value there changes it here too. Light or dark is what the device says.

## Refs

- EPIC #422 — drop `iogrid.org` + independent admin + UX revamp.
- #361 — original admin-split EPIC.
- #408 — the host-aware shim in web/ that this PR replaces.
