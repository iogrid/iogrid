# iogrid — Web (Track 3)

Next.js 15 App Router management plane. TypeScript 5 strict, Tailwind 4,
NextAuth.js v5 (Google + magic-link email), TanStack Query, React Hook Form
+ Zod, Vitest + Playwright.

All routes live under the **iogrid.org apex**. The old `app.iogrid.org`
subdomain is retired (301 → apex); the operator console is a **separate
app** at `admin.iogrid.org` and is no longer part of this codebase.

| Path                 | Purpose                                              | Auth |
| -------------------- | ---------------------------------------------------- | ---- |
| `/`                  | The public page                                      | no   |
| `/prices`, `/today`  | What it costs, what works and what is not open yet   | no   |
| `/soon/[what]`       | One thing that is not open yet, and "Tell me when"   | no   |
| `/help`              | Questions, and how things are protected              | no   |
| `/in`, `/ask`        | Sign in, or ask for an invitation: one door          | no   |
| `/home`              | What somebody has here, on one page                  | yes  |
| `/macs`, `/phones`   | His Macs, and `/macs/new` to connect one; his phones | yes  |
| `/balance`           | What came in and went out, his wallets               | yes  |
| `/builds`            | Keys for his tools                                   | yes  |
| `/you`               | Who he is, where he is signed in, what we write      | yes  |
| `/install`           | What the command does, updates, packages             | no   |

What needs a sign-in is gated by `src/middleware.ts` (`PROTECTED_PREFIXES`);
unauthenticated hits redirect to `/in?to=…`. Old addresses lead on
(`next.config.ts`). The
merged-identity contract — single user = both provider and customer —
lives in the coordinator; the JWT only carries the user id.

Who a person is, is decided by identity-svc: every sign-in asks it for the user
by the proven address (`src/lib/identity.ts`), and its id is the one in the
session. When identity-svc does not answer, nobody can sign in; the link in the
mail keeps working for the next attempt. The website's own tables only serve
NextAuth and are made at start (`src/db/sign-in-tables.ts`).

The website mails its sign-in links itself, and identity-svc counts them
([limits](../coordinator/services/identity-svc/README.md)). It is asked before
the link is made (`src/lib/sign-in-mail.ts`). When this address has had its links
the page says so, and a program gets the status 429. When another limit is
reached, identity-svc is asked again after the answer (`src/lib/link-mail.ts`):
that depends on whether the address has an account, so the page says the same for
every address and promises no mail. When identity-svc does not answer, no link
goes out. What it has counted leaves or is given back, also when the person does
not wait for the answer or the pod has to end.

An installation can also let people sign in at its own OpenID Connect issuer,
for example the platform's Keycloak: `IOGRID_OIDC_ISSUER`,
`IOGRID_OIDC_CLIENT_ID` and `IOGRID_OIDC_CLIENT_SECRET`, together or none, and
`IOGRID_OIDC_NAME` for the text on the button. The base NetworkPolicy keeps the
way to an issuer closed; the installation opens it. Whom this trusts, what to
register there and what a sign-out does:
[`docs/RUNBOOKS.md` §5](../docs/RUNBOOKS.md#sign-in-at-the-organizations-own-issuer).

The customer pages show one workspace: the one that the address names
(`?workspace=<id>`), else the first one of the person. Who has more than one
chooses above the page. `src/lib/use-workspace.ts` only takes an id that the
server has listed for this person, and the services check it again.

## Solana wallet adapter

The app mounts `@solana/wallet-adapter-react` once at the root layout
(`src/lib/solana/provider.tsx`), so every client component can call
`useWallet()` / `useConnection()`. Supported adapters: Phantom,
Solflare, Trust, and any wallet that auto-registers via the Solana
Wallet Standard (Backpack, Glow, etc.).

The list of wallets shows only those that open. For who has none,
`src/components/wallet/get-wallet.tsx` says what a wallet is and how to get one, on a
computer and on a phone.

Configuration: `NEXT_PUBLIC_SOLANA_RPC_URL`, the RPC endpoint that the adapter is given
(default mainnet-beta). The pages show no balance from the chain: what an owner earned and
was paid comes from the ledger.

See `docs/BUSINESS-STRATEGY.md` §4 (Currency model — $GRID + fiat hybrid) for the planned token model.

## i18n

Seven locales: `en`, `es`, `pt`, `de`, `fr`, `it`, `tr`. See
`src/i18n/config.ts`.

## Local development

```bash
cd web
pnpm install
pnpm dev
```

### Optional: bun for faster local installs

`bun` is supported as a faster alternative to `pnpm` for local dev installs.
The Homebrew-core `bun` formula was removed upstream; install via the
official `oven-sh/bun` tap (or the curl installer):

```bash
# macOS / Linux (Homebrew) — tap-first, the bare formula no longer resolves
brew tap oven-sh/bun
brew install bun

# Alternative: official installer
curl -fsSL https://bun.sh/install | bash
```

Then `bun install && bun run dev` works in place of the pnpm commands. CI
and the committed `pnpm-lock.yaml` remain the source of truth — bun is a
local-dev convenience only, not a release path.

## Quality gates

```bash
pnpm typecheck   # tsc --noEmit
pnpm lint        # next lint
pnpm test        # vitest run
pnpm test:e2e    # playwright test
pnpm test:journey # a new customer and an administrator, with the real services (tests/journey)
pnpm test:demo   # a visitor tries an app in the browser, with the real services (tests/demo)
pnpm test:install # somebody opens a link that installs an app, with the real build-gateway (tests/install)
pnpm build       # next build (standalone output)
```

## Docker

```bash
docker build -t iogrid/web:dev .
docker run --rm -p 3000:3000 iogrid/web:dev
```

## The size of a request

A request to web or admin has a body of at most 64 KB that arrives within 20 seconds. The
answer above the size is `413 too_large`, after the time `408 late_body`: JSON for the pages'
own calls, plain words for a browser that sends a form and for a server action.

`request-size.cjs` does it. Node loads it before Next.js, in the image and in `pnpm start`, so it
holds for every route, page and server action and for the middleware; a new route has nothing to
do for it. They get a request when its body is complete. `pnpm dev` runs without it.

A route that needs more gets a row in `larger-bodies.cjs`. At most 16 bodies above 64 KB are held
at a time, the next one gets `503 busy`. `scripts/test-request-size.mjs` starts the built server
and sends a large request to every route file and page that it finds.

## CI

`.github/workflows/web-ci.yml` runs typecheck, lint, build, unit tests, and a
docker build on every push touching `web/`.
