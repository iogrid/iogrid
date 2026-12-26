# ADR 0010 — While ioGrid is closed, identity-svc lets in the people on a list

Date: 2026-12-26

## Context

ioGrid opens to people one by one. `IOGRID_PRIVATE_BETA` of `web` hid the pages of the
app, and `/api/auth` still signed in whoever called it. Somebody who signs in gets a
workspace and can buy, so a hidden page is no lock.

There are several ways in: a link by e-mail, Google and the organization's issuer at
`web`; a second link by e-mail at `identity-svc`, which the internet reaches; Apple and a
Solana wallet there, which it does not reach today.

## Decision

**The lock is in `identity-svc`, where a session is made.** Every way in ends there: its
id of a person is the only one that the other services know, and without a workspace of
hers nobody can buy. One function, `mayEnter`, is asked in the three places that make or
renew a session: `SignInUser` (every way of `web`), `issueBundleTx` (every way of its own)
and `Refresh`. This is a reference monitor: one decision for all, that nobody gets around.

- **The switch** is the same `IOGRID_PRIVATE_BETA`, now also of `identity-svc`. `web`
  shows other pages with it, and asks again as described below.
- **The list** is a table there, `invited_addresses`. The operator changes it with
  `identity-svc invited add | remove | list` in the pod. No address stands in a manifest.
- **It is compared with the address that was proven at this sign-in**, letter by letter
  after the same normalisation as everywhere: capitals and full-width letters are no
  difference, `name+x@` is one. No other identifier of the account counts. Else an
  account with one invited address would open it to every other address, wallet or Google
  account that was ever bound to it. So a wallet, which proves no address, cannot
  sign in while ioGrid is closed.
- **It fails closed.** A list that cannot be read is a fault, and nobody comes in.

**Who is taken off the list is out within minutes.** The session of `web` is a signed
cookie for 30 days, that no server can take back. So `web` asks `identity-svc` about the
address whenever it reads a session (`web/src/lib/invited.ts`). A yes is good for 30
seconds. When there is no answer it is good for 5 minutes, so that a restart of
`identity-svc` signs nobody out. A no is never kept. A token of `identity-svc` for the API
ends after 15 minutes at most, and `Refresh` gives no new one.

`web` asks for the list itself, whatever the switch of `identity-svc` is. So the website
stays shut when that one was forgotten.

**The page never says who is invited.** Everybody gets the same answer to the question for
a link. The decision comes after it, when the mail would leave. Who asks too often is
refused before it, and that counts the caller alone, whichever address he names.

**A link is used up by a button, not by loading it.** Programs that check mails and show
previews load every link in them, and before this the first one of them used it up. `GET`
and `HEAD` now show a page with one button, and only its `POST`, from this website, signs
in. That holds for every link by e-mail of `web`, also when it is open.

**A ready link is the same link, without the mail.** `web/sign-in-link.cjs` writes the row
that NextAuth writes, for a time and a page that the operator names. NextAuth checks it,
and the lock is asked, as for any other link. There is no second kind of token.

## Considered

- **A list in `web`** (the `signIn` callback of NextAuth): smaller, and the mail link of
  `identity-svc` goes past it.
- **A login in front of the website, at the edge**: everybody shares one, it does not say
  who came in, and the phones and Macs would need it too.
- **Sessions in a table of `web`** instead of a cookie, to delete them: a change of every
  session for one question that a call answers.

## Consequences

- `web` needs `identity-svc` for its signed-in pages: without it for more than 5 minutes
  they lead to the sign-in, while ioGrid is closed.
- An API key, a paired Mac, and a link to a phone are no session. They go on working after
  their owner is taken off the list, until they are removed themselves. The same is true of
  keys from before the closing.
- The VPN of the iPhone app has accounts of its own and does not use this sign-in.
- The console (`admin`) has its own list, `IOGRID_ADMIN_EMAILS`, and is not touched.
- Whoever is invited again after a removal has her old session back, if it is younger than
  30 days.

## When this ends

When ioGrid opens to everybody: the switch goes to `false` in both. The list then has no
effect.

**Status:** Accepted
