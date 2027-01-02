# identity-svc

The iogrid coordinator microservice that owns user accounts, sign-in
flows, and JWT issuance for the entire control plane.

Passwordless only — passwords are never stored. The web management plane's
primary path is **magic link**; **Google OAuth** is supported but hidden in
the UI until `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` are configured.
(Mobile apps sign in with Apple — handled in the mobile client, not here.)

1. **Magic link** via Stalwart SMTP at `mail.openova.io`. One-shot,
   10-minute, SHA-256-hashed at rest. A limit holds for an hour that begins
   with the first mail and ends an hour later.
   - *One address* gets 3 mails an hour, counted apart for the API, the step-up,
     the website and the admin console: who asks at one of them uses up nothing
     at the others. Over it the answer is 429. Capital letters and both forms of
     a domain make no difference; every other spelling is an address of its own.
   - *The other spellings of a mailbox* share one count of 3 besides, so that
     nobody floods it: `name+tag@` for `name@`, and dots in a Gmail name.
     `name@` itself is not in it.
   - *One caller* gets 30 mails an hour, and all callers whose IP the edge does
     not pass on get 300 together
     ([when that is so](../../../infra/k8s/traefik/README.md#what-the-services-believe-of-x-forwarded-for)).
   - Over one of these two the answer stays the same, and only an address with an
     account still gets a mail: 3 an hour, whatever others have asked for. Who
     asks cannot see who has an account, because that is looked up only after the
     answer; a mail that stays here is one line in the log.
   - The admin console mails only to its administrators, and nobody may see who
     they are: it always gets the same answer, and the 3 mails of an
     administrator are counted after it.
   - What is counted has sent a mail, or is given back: when the mail server does
     not take it, when the link cannot be written down, when the website no longer
     waits for the answer. A person who does not wait still gets the mail, and a
     pod that has to end sends the mails on their way first.

   The website and the admin console mail their links themselves and ask here, so
   all replicas have the same counts. Without an answer from here they send none.
   One bare address, `name@domain`, is taken (`mail.Address` in
   `coordinator/shared/mail`) for a link, for a step-up, as a new
   `primary_email` and for an invitation to a workspace; a domain with letters
   outside ASCII is written with them, also when it comes as `xn--`, which is what
   Chromium sends for them, and every look-up finds both. Apart from that, an
   address that a sign-in has proven is kept as the website, Google or Apple
   gives it, and `EnsureIdentifier` keeps the `verified_email` of our own web
   server, in small letters; a mail to one of them still goes only to a bare
   address.
2. **Google OAuth** (authorization-code + PKCE). We pull `sub`, `email`,
   `email_verified`, `hd`, plus the full verified-emails list via the
   People API. Verified secondaries enable auto-merge.

When Google's verified secondaries match an existing magic-link
identifier we **auto-merge silently** and audit the merge. See
`docs/ARCHITECTURE.md` §"Authentication & identity model" for the model.

Tokens:
- **Access token** — signed (EdDSA or RS256), 15min, includes `sub` + `identifiers`
  + `primary_email` + `roles` + `step_up` claim
- **Refresh token** — opaque 32-byte random; SHA-256 hashed in DB;
  rotated on every refresh. The one before stays good until a newer one is
  used, for a week at most: the answer to a refresh can be lost

## Endpoints (HTTP/JSON, Connect-Go bridge upcoming)

| Method | Path                                  | Auth        | Purpose                                  |
|--------|---------------------------------------|-------------|------------------------------------------|
| GET    | `/v1/.well-known/jwks.json`           | none        | The public keys of the access tokens; not published outside the cluster |
| POST   | `/v1/auth/google/start`               | none        | Returns Google authorize URL + state; 501 without a Google client |
| POST   | `/v1/auth/google/complete`            | none        | Exchanges code → AuthBundle              |
| GET    | `/v1/auth/google/callback`            | none        | Browser-redirect form of Complete        |
| POST   | `/v1/auth/magic-link/request`         | none        | Sends an emailed link                    |
| POST   | `/v1/auth/magic-link/complete`        | none        | Redeems a link token → AuthBundle        |
| GET    | `/v1/auth/magic-link/complete`        | none        | Browser-click form (token in query)      |
| POST   | `/v1/auth/code`                       | none        | Mails a six-digit code to an app that keeps its own session |
| POST   | `/v1/auth/code/use`                   | none        | Uses up the code → AuthBundle            |
| POST   | `/v1/auth/refresh`                    | none        | Rotates the refresh token                |
| POST   | `/v1/auth/sign-out`                   | none        | Revokes the session                      |
| POST   | `/v1/auth/step-up/request`            | bearer      | Sends step-up magic-link to primary email |
| POST   | `/v1/auth/step-up/complete`           | none        | Redeems a step-up link                   |
| POST   | `/internal/v1/sign-in-mails`          | service token | Before a link is made: 204 and its mail is counted, 202 and it is asked about again after the answer, or 429; not published |
| POST   | `/internal/v1/sign-in-mails/leaves`   | service token | After the answer, when it was 202: may the mail go out? 204 and it is counted, or 429; not published |
| POST   | `/internal/v1/sign-in-mails/failed`   | service token | A counted mail did not go out and is given back; not published |
| POST   | `/internal/v1/mails`                  | service token | Another service tells what somebody has to know; the answer says what becomes of it (`shared/news`); not published |
| GET    | `/v1/sessions/`                       | bearer      | Lists live sessions for caller           |
| DELETE | `/v1/sessions/{id}`                   | bearer      | Revokes one session                      |
| GET    | `/v1/users/{id}`                      | bearer      | Returns user + identifiers               |
| PATCH  | `/v1/users/{id}`                      | bearer      | Updates the caller's own profile         |
| GET    | `/v1/workspaces/`                     | bearer      | Lists workspaces the caller belongs to   |
| POST   | `/v1/workspaces/`                     | bearer      | Creates a workspace owned by caller, 409 `too_many_workspaces` for one who owns 20 |
| GET    | `/v1/workspaces/{id}`                 | bearer      | Returns one workspace + caller role      |
| PATCH  | `/v1/workspaces/{id}`                 | bearer      | Renames or re-plans (OWNER/ADMIN)        |
| DELETE | `/v1/workspaces/{id}`                 | bearer+step-up | Soft-deletes (OWNER only)             |
| GET    | `/v1/workspaces/{id}/members`         | bearer      | Lists members of the workspace           |
| POST   | `/v1/workspaces/{id}/members`         | bearer      | Adds a member (or pending invite)        |
| PATCH  | `/v1/workspaces/{id}/members/{userID}`| bearer      | Changes a member's role (OWNER/ADMIN)    |
| DELETE | `/v1/workspaces/{id}/members/{userID}`| bearer      | Removes a member                         |
| POST   | `/v1/auth/siws/start`                 | bearer? *   | Issues a Sign-In-With-Solana challenge   |
| POST   | `/v1/auth/siws/complete`              | bearer? *   | Verifies signature, binds wallet         |
| GET    | `/v1/wallets/`                        | bearer      | Lists wallets bound to caller            |
| DELETE | `/v1/wallets/{address}`               | bearer      | Removes one wallet binding               |
| POST   | `/internal/v1/users/sign-in`          | service token | Finds or creates the user of a website sign-in |
| DELETE | `/v1/users/{id}`                      | bearer      | 410 `moved`: an account goes by `POST /api/v1/me/leaving` of gateway-bff ([ADR 0016](../../../docs/adr/0016-a-team-and-leaving.md)) |

The routes of a team stand in `internal/server/handlers/team.go`, those of a deletion in `internal_leaving.go` those of the requests about personal data in `internal_requests.go` and those of the reports of misuse in `internal_misuse.go` beside it.

\* SIWS endpoints accept an optional bearer token. A `user_id` in the
body must be the bearer's own; without a bearer no `user_id` is
accepted. When the bearer is absent and `create_if_missing=true`, Complete mints a fresh User whose only
identifier is the signed wallet and returns a regular AuthBundle.

A 4xx answer to a sign-in, a refresh or a wallet call is about what the caller has
sent, for example a link that was used. When the database, Valkey, Google or Apple
does not answer, that is a 503: the caller is told to try again, and the reason is
one line in the log. Nothing of such a call is kept, so its link or refresh token is
as good as before; only a connection that breaks during the commit itself can use it
up. A SIWS challenge, and the state and code of a sign-in with Google, are good for one
Complete only, whatever comes of it: begin again. The Connect calls, which gateway-bff
makes, answer such a fault with `unavailable`. What went wrong here is a 500, or
`internal`. Both have a number that stands in the log beside the reason
([public API](../../../docs/operator/public-api.md#what-an-answer-says-about-a-fault)).

Plus the Connect-RPC handler at `/iogrid.identity.v1.WorkspaceService/*`
for service-to-service calls (gateway-bff, billing-svc).

## Workspace bounded-context

Every paid resource in iogrid (subscription, API keys, workloads, audit
log) is owned by a **Workspace**, not by a User directly. The Workspace
join lets one human belong to many tenants (think Slack workspaces) and
matches Stripe's "customer" granularity.

On first authentication identity-svc auto-mints a **personal workspace**
for the user with the user as `OWNER`. The user can rename it, invite
collaborators, upgrade the plan, or create additional workspaces over
the API. One person can own 20 of them; deleted ones, and those of
others in which he is a member, do not count. Who had more before there
was a limit keeps them all, and the personal workspace is never refused.

### Schema

* `workspaces` — `owner_user_id` (FK), `name`, `plan`, `billing_customer_id_stripe`
* `workspace_members` — `(workspace_id, user_id)` PK, `role`
* `workspace_invites` — pending invites for not-yet-signed-up emails

The `plan` and `role` columns are TEXT (not pg enums) so adding a new
tier in proto doesn't require a schema migration.

### Roles

Ordered most → least privileged: `OWNER > ADMIN > BILLING_ONLY ≈ READ_ONLY`.

* `OWNER`        — every operation incl. plan change + workspace delete
* `ADMIN`        — add/remove members, rename, change plan
* `BILLING_ONLY` — view + change payment methods; no workload visibility
* `READ_ONLY`    — view-only

A workspace MUST always have exactly one OWNER. The store layer blocks
the last-owner removal/demotion; promotion to OWNER goes through a
separate transfer-ownership flow (out of scope for issue #146).

### Pending invites

`AddMember` with an unknown email creates a row in `workspace_invites`
instead of `workspace_members`. The invite is consumed automatically on
the invitee's first sign-in via `ConsumeInvitesForEmail`, which the
auth flow calls inside the same transaction that mints the new User.
This is how a workspace OWNER can pre-provision a team before the team
has accounts.

## Environment

```bash
LISTEN_ADDR=:8080                          # default
BASE_URL=https://api.iogrid.org/identity   # public base for magic links
DATABASE_URL=postgres://...                # required
REDIS_URL=redis://localhost:6379/0         # optional (in-memory fallback after 30 s)

GOOGLE_CLIENT_ID=...                       # with neither, there is no sign-in with
GOOGLE_CLIENT_SECRET=...                   # Google and the service never calls it
GOOGLE_REDIRECT_URL=https://.../v1/auth/google/callback

# The signing key, in one of two forms (docs/runbooks/jwt-keypair-rotation.md):
JWT_SIGNING_SECRET=...                     # at least 32 random characters
# or
JWT_PRIVATE_KEY_PATH=/etc/identity/jwt/private.pem   # RSA
JWT_PUBLIC_KEY_PATH=/etc/identity/jwt/public.pem
JWT_KEY_ID=primary                         # of the key in the files
# Keys that only verify, for 15 minutes after a change:
JWT_PREVIOUS_SIGNING_SECRET=
JWT_VERIFIER_PUBLIC_KEY_PATHS=             # <key id>=<path>, comma-separated
JWT_ISSUER=https://api.iogrid.org/identity
JWT_AUDIENCE=gateway-bff,proxy-gateway     # comma-separated

# Dev / e2e only — autogen ephemeral keypair at boot (NEVER in prod).
JWT_KEYPAIR_AUTOGEN=false                  # set to true to enable
JWT_AUTOGEN_DIR=/tmp/jwt-keys              # writeable mount (emptyDir in k8s)

ACCESS_TOKEN_TTL=15m
REFRESH_TOKEN_TTL=720h                     # 30 days
STEP_UP_TTL=5m
MAGIC_LINK_TTL=10m
MAGIC_LINK_PER_EMAIL_PER_HOUR=3            # an address, and the other spellings of its mailbox; at each door
MAGIC_LINK_PER_IP_PER_HOUR=30              # at each door; over it only addresses with an account
MAGIC_LINK_UNKNOWN_IP_PER_HOUR=300         # the same, all callers without a known IP together

# Only the magic links, the step-up links and the word that two accounts became one:
SMTP_HOST=mail.openova.io
SMTP_PORT=587
SMTP_FROM=no-reply@iogrid.org
SMTP_FROM_NAME=iogrid
SMTP_STARTTLS=true
SMTP_USERNAME=                             # blank for internal Stalwart route
SMTP_PASSWORD=

# The notification service of the platform mails the sign-in codes and what people need to know (ADR 0017).
IOGRID_NOTICE_URL=                         # http(s)://<host>; blank: neither of them
IOGRID_NOTICE_TOKEN_PATH=/var/run/secrets/notice/token  # the token of the pod for that service
IOGRID_MAILS=false                         # true: people get mails about what they need to know; about a wallet and alarms always
IOGRID_SITE_URL=https://iogrid.org         # where the button in these mails goes
IOGRID_ALARM_MAIL_TO=                      # who gets one about new alarms; blank: nobody

ALLOWED_RETURN_HOSTS=iogrid.org                  # open-redirect allowlist
```

> `app.iogrid.org` has been dropped in favour of the `iogrid.org` apex
> (301-redirected). The code's compiled-in default for
> `ALLOWED_RETURN_HOSTS` still lists `app.iogrid.org` — see PR notes
> for the follow-up to drop it.

## Local development

The shortest way to a signing key is `JWT_SIGNING_SECRET=$(openssl rand -hex 32)`.
There are three ways to an RSA keypair instead.

### Option 1 — committed dev fixture (preferred for unit / integration tests)

A static RSA-2048 keypair lives at
`internal/auth/fixtures/{jwt_test.key,jwt_test.pub}`. **Public, committed
to git, NEVER for prod.** See [`internal/auth/fixtures/README.md`](internal/auth/fixtures/README.md).

```bash
export JWT_PRIVATE_KEY_PATH=$(pwd)/internal/auth/fixtures/jwt_test.key
export JWT_PUBLIC_KEY_PATH=$(pwd)/internal/auth/fixtures/jwt_test.pub
go run ./cmd/identity-svc
```

### Option 2 — autogen ephemeral keypair (k8s e2e + transient dev)

Set `JWT_KEYPAIR_AUTOGEN=1` and the binary mints a fresh RSA-2048
keypair at boot, writes both PEM files under `$JWT_AUTOGEN_DIR` (default
`/tmp/jwt-keys`), logs a loud warning, and uses them for the lifetime of
the process. Tokens are **invalidated on pod restart**; downstream
verifiers that cached the previous public key will reject them.

```bash
export JWT_KEYPAIR_AUTOGEN=1
# (optional) export JWT_AUTOGEN_DIR=/tmp/jwt-keys
go run ./cmd/identity-svc
```

**`readOnlyRootFilesystem: true` trap.** The prod manifest at
`infra/k8s/base/identity-svc/deployment.yaml` ships
`readOnlyRootFilesystem: true`, so the autogen path cannot write to `/`,
`/etc`, or any other rootfs directory. The deployment defines an
`emptyDir { medium: Memory }` mount at `/tmp/jwt-keys` precisely so
autogen works under that security context. **If you swap mount paths,
keep the writeable emptyDir aligned with `JWT_AUTOGEN_DIR`.**

### Option 3 — production SealedSecret mount

In prod (`infra/k8s/base/identity-svc/deployment.yaml`) a SealedSecret
named `identity-svc-jwt` is mounted read-only at `/etc/identity/jwt`:

```yaml
volumes:
  - name: jwt
    secret:
      secretName: identity-svc-jwt
      optional: true        # `optional: true` lets dev pods boot without it,
                            # combined with JWT_KEYPAIR_AUTOGEN=1
```

The Secret carries two keys: `private.pem` + `public.pem` (PEM-encoded
RS256). Changing the key: `docs/runbooks/jwt-keypair-rotation.md`. For local docker-compose dev, manually generate the
keypair:

```bash
mkdir -p /tmp/iogrid-jwt
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 \
  -out /tmp/iogrid-jwt/private.pem
openssl rsa -pubout -in /tmp/iogrid-jwt/private.pem \
  -out /tmp/iogrid-jwt/public.pem
export JWT_PRIVATE_KEY_PATH=/tmp/iogrid-jwt/private.pem
export JWT_PUBLIC_KEY_PATH=/tmp/iogrid-jwt/public.pem
```

### Bringing up Postgres + Redis

```bash
docker compose -f ../../deploys/dev.yml up -d postgres redis
export DATABASE_URL=postgres://postgres:secret@localhost:5432/identity?sslmode=disable
export GOOGLE_CLIENT_ID=...
export GOOGLE_CLIENT_SECRET=...
go run ./cmd/identity-svc
```

Magic-link emails land in your Stalwart inbox. For pure-local dev,
substitute `mailpit` (`docker run -p 1025:1025 -p 8025:8025 axllent/mailpit`)
and set `SMTP_HOST=localhost SMTP_PORT=1025 SMTP_STARTTLS=false`.

## Testing

```bash
# Unit tests (no external deps)
go test ./...

# Integration tests (spins up Postgres via dockertest)
go test -tags=integration ./...
```

The default CI workflow `.github/workflows/coordinator-ci.yml` runs only
the unit suite. Integration tests run in the separate
`identity-svc-integration.yml` workflow with a Postgres service container.

## One person, one user

Every way to sign in ends in `userForSignIn` (`internal/auth/sign_in.go`): the
e-mail link and Google on the API, and the website, which signs people in
itself and asks `POST /internal/v1/users/sign-in` for the id (service token,
never public). The first rule that fits decides:

1. The provider's own id of the person (Google `sub`) is known: that user.
2. The proven address has a verified identifier:
   - an e-mail link finds the user of the same address, else the user whose
     Google account has it;
   - Google finds the user of an e-mail link with its address or one of its
     verified secondary addresses. An address of *another* Google account is
     refused: Google gives an address of a closed account to a new one.
   When the kind is new for the user, it is attached, a `merge_audit` row is
   written and both addresses get a mail.
3. The website knows the person under an id (`web_id`): a user with this id and
   without any identifier gets the address. A user who has only a wallet does
   not: they may have given the address up, and it may be somebody else's now.
   If the id is free, it becomes the id of the new user, so that machines and
   payouts registered under it stay.
4. A new user with a personal workspace; pending invites become memberships.

Addresses are compared without regard to capital letters. The website must
send the address as it was proven, in small letters and without spaces around
it; another one is refused and never changed into one that fits. Only verified
identifiers count, never `users.primary_email`, which a person can write
freely. The identifiers of a deleted account no longer count and are removed.
Two first sign-ins at the same moment give one user (`store.ErrRetryTx`).

Two users of one person from the time before this rule are joined by hand:
`docs/runbooks/join-user-ids.md`.

Audit row format: `merge_audit (primary_user_id, merged_user_id, reason,
matched_email, matched_via, merged_at)`.

## Sign-In-With-Solana (SIWS) wallet binding

Providers must bind one or more Solana wallets to their User before they
can receive native `$GRID` payouts (see `docs/BUSINESS-STRATEGY.md` §4
"Provider payout flow"). identity-svc implements the standard SIWS pattern:

```
1) POST /v1/auth/siws/start { user_id?, wallet_address }
     server:
       - validates wallet_address (base58, 32 bytes)
       - mints a 32-byte random nonce
       - composes the canonical SIWS message:
           "iogrid.org wants you to sign in with your Solana account: <addr>
           
           Nonce: <hex>"
       - persists { wallet_address: { nonce, message, user_id, expires_at } }
         in Redis with a 5-minute TTL
       - returns { challenge: <message>, expires_at }

2) browser:
       - sends `challenge` to Phantom / Solflare / Backpack via
         signMessage(bytes)
       - wallet ed25519-signs the UTF-8 bytes
       - base58-encodes the signature

3) POST /v1/auth/siws/complete { user_id?, wallet_address, signature, create_if_missing? }
     server (inside a single Postgres tx):
       - GETDEL the challenge from Redis (single-use, replay-proof)
       - ed25519.Verify(decode(wallet_address), challenge_bytes, decode(signature))
       - if wallet_address is already bound to another user → reject
       - if user_id present → attach (kind=solana, subject=address) to that user
       - if user_id empty AND create_if_missing → mint a fresh User with
         role=PROVIDER, attach the wallet, return a full AuthBundle
       - subsequent JWTs minted for this user carry
         `solana_addresses: [<addr>, ...]` so downstream services
         (billing-svc payout queue, providers-svc routing) can resolve
         the payout target without round-tripping
```

### Verification approach

We use stdlib `crypto/ed25519` over the raw UTF-8 message bytes — the
same payload Phantom / Solflare's `signMessage` RPC operates on. There
is no transaction envelope, no domain-separator prepend; the wallet sees
the exact human-readable string in its confirmation modal and the
server runs `ed25519.Verify` on the same bytes. Base58 decoding for
addresses + signatures comes from `github.com/mr-tron/base58` (already
in use by billing-svc).

### Replay defence

- Challenges live in Redis keyed by wallet address with a 5-minute TTL.
- Complete uses Redis `GETDEL` so a successful verification atomically
  consumes the challenge — a stolen signature cannot be re-presented.
- A new Start for the same wallet overwrites the previous nonce, so a
  user retry never leaves a stale challenge dangling.

### Wallet binding model

- A wallet (kind=`solana`, subject=base58 pubkey) is stored as a regular
  Identifier row — the partial UNIQUE INDEX `identifiers_kind_subject_uniq`
  enforces "one Solana wallet belongs to one User at a time".
- One User may bind multiple wallets (a provider running fleets across
  several hardware sites might want one address per location for tax
  / accounting separation).
- Unbind hard-deletes the Identifier row. JWTs minted before the unbind
  retain the address in their `solana_addresses` claim until the access
  token expires (15 min) — downstream services that gate payouts on the
  current binding state must re-fetch the user's wallets on the
  privileged path (`GET /v1/wallets/`), NOT trust the cached claim.

### Auto-binding on first Solana auth

A provider who connects a Solana wallet before completing any other
sign-in can call:

```
POST /v1/auth/siws/start    { wallet_address }                        // no user_id
POST /v1/auth/siws/complete { wallet_address, signature,
                              create_if_missing: true }
→ { binding: {...}, new_user: true, bundle: { access_token, ... } }
```

This mints a fresh User (role=PROVIDER) with the wallet as its only
identifier and returns a full sign-in AuthBundle in the same response —
the same shape returned by the Google / magic-link flows. The User can
later attach a Google or magic-link identifier from `/v1/users/{id}` to
recover access if the wallet is lost.

## Schema

```
users(id, primary_email, display_name, picture_url, roles[], …, deleted_at)
identifiers(id, user_id, kind, subject, email, verified, hosted_domain, …)
sessions(id, user_id, refresh_token_hash, ip, user_agent, expires_at, revoked_at, step_up_until)
magic_link_tokens(token_hash PK, email, intent, user_id?, return_to, expires_at, used_at)
merge_audit(id, primary_user_id, merged_user_id?, reason, matched_email, matched_via, merged_at)
```

See `internal/db/migrations/0001_init.sql` for the canonical DDL.

## Connect-Go bridge (planned)

A future PR will wire `coordinator/internal/pb/iogrid/identity/v1/identityv1connect/`
(generated from `proto/iogrid/identity/v1/{auth,identity}.proto` once the proto
contracts merge to main) onto the same `auth.Service` methods used by these
HTTP handlers. The HTTP/JSON surface stays for browser-friendly fallback.
