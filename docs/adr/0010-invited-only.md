# ADR 0010 — While ioGrid is closed, identity-svc lets in the people on a list

Date: 2026-12-26

## Context

ioGrid opens to people one by one. Somebody who signs in gets a workspace and can buy. So
who is invited has to be decided where people sign in, and not by the pages that are shown.

There are several ways in: a link by e-mail, Google, Apple and the organization's issuer at
`web`; a link by e-mail, Apple and a Solana wallet at `identity-svc`.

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

**The page never says who is invited, and never promises a mail.** Everybody gets the same
answer to the question for a link or a code: "If this address is invited, a code is on its
way there", with the way to ask for an invitation below. "We sent a code" was not true for
whoever is not invited, and he waited for it. The decision comes after it, when the mail would leave. Who asks too often is
refused before it, and that counts the caller alone, whichever address he names.

**A link is used up by a button, not by loading it.** Programs that check mails and show
previews load every link in them, and before this the first one of them used it up. `GET`
and `HEAD` now show a page with one button, and only its `POST`, from this website, signs
in. That holds for every link by e-mail of `web`, also when it is open.

**A ready link is the same link, without the mail.** `web/sign-in-link.cjs` writes the row
that NextAuth writes, for a time and a page that the operator names. NextAuth checks it,
and the lock is asked, as for any other link. There is no second kind of token.

## Whose address it is, at Google and Apple

Both send an address and the word "verified". That joins a new account of theirs to the user
who has already proven the address here, so it has to mean "it is his today".

- **Google** can say that of the mailboxes that it runs: gmail.com, googlemail.com, and those
  of a company at Google, which it names in the token (`hd`). Of any other address it knows
  who had it on the day the account was made. So `web` turns such an account away, whether
  ioGrid is closed or not, and asks the person to sign in with a mail.
- **Apple** has the same gap, and no sign for it: an account there may keep an address that
  its owner has lost since, and Apple goes on calling it verified. **We accept that.** Whoever
  still has such an account can join the ioGrid user of the one who has the address now, and
  sees what he sees. He cannot turn the earnings to another wallet, for that wants a mail of
  just now ([ADR 0009](0009-providers-earn.md)). The owner is told of the new way to sign in
  where mails of `identity-svc` leave, sees it on `/account/identifiers`, and can remove it.
- **A removed account stays removed.** Its address is still the user's, so its next sign-in
  would join it again. `identity-svc` remembers the account at that user
  (`removed_sign_ins`), and refuses it, also in the iPhone app. Whoever is in can remove any
  account, so somebody who came through Apple's gap can do it to the owner's. The owner still
  gets in with a mail and removes the other one; his own account an operator gives back.
- **Nobody is written down before he may come in.** NextAuth makes a row for a person before
  `identity-svc` is asked for the user. So `web` asks for the list first, also for an account
  at Google or Apple, and without an answer nobody comes in. Not so at an installation's own
  issuer (`IOGRID_OIDC_*`): there the issuer says who may come, `identity-svc` still refuses
  who is not on the list, and the name of that person stays in the table of the website.

*Rejected:* never to join by Apple's address. Who has signed in with a code before would then
have two users with one address, and find an empty workspace whenever he takes the other way.

## Who stores what Google and Apple give us

The keys are made by a person in the consoles of the two, and that person types them in on a
page of this website, behind his own sign-in. So they go through no chat, no file of ours and
no other hands.

- **`web` keeps them in its own database, sealed** with a key made from `AUTH_SECRET`. It is the
  only process that uses them, and it has that database already. So nothing that the public
  reaches gets a right in the cluster, and nothing has to be handed from one service to another.
- **One person, once.** The operator names his user id in a setting. For everybody else there is
  no such page. He must have signed in with a mail in the last five minutes, and when both are
  stored the page is gone. It can write two rows, `google` and `apple`, and what an operator has
  stored as Secrets comes before them.

*Rejected:* a Kubernetes Secret that the page writes. Even with the right to change one Secret and
to read none, a process that the public reaches would have a token of the cluster. `identity-svc`
or the console (`admin`): they do not use the keys, so they would need a way to hand them on.

## Signing in with a code

Where the platform has a notification service that mails sign-in codes, `/in` asks
for the address and then for the six digits of the mail. The code can be read on another
device; the link of a mail signs in where it is opened. An installation without that service
mails the link over SMTP as before, and one without either shows no field.

**`identity-svc` makes, keeps and checks the codes and has them mailed. `web` shows the two
steps.** `identity-svc` has the list, the limits and the mails that leave after the answer
already. So a code is known to it and to the mail, and nobody else needs the right to send
one. `web` has no setting for it: it asks `identity-svc` whether there are codes.

A code is a one-time password that is bound to the browser that asked for it:

| Rule | Where |
|---|---|
| Six digits from the random source of the system, good for 10 minutes, once | `internal/auth/sign_in_code.go` |
| Good only together with a random secret in a cookie (`__Host-`, `HttpOnly`) of the browser that asked. Stored is a hash with that secret as its key, over the address and the code, and the secret nowhere: who reads the table cannot try the million codes | the same, `web/src/lib/sign-in-code.ts` |
| Five wrong tries, then a new code is needed. After 25 wrong tries for one mailbox within a day each further code has one: a limit of codes for the day would keep out the person herself. The newest code of a browser counts. A question from another browser ends nobody's code | `internal/store/sign_in_codes.go` |
| Five questions an hour for one mailbox, not counting the codes that signed somebody in (twenty with them), so that many devices are no problem; a thousand codes an hour in all, which is less than the mail service takes, and the limit of the links for one caller | the same; the callers as for the links |
| A browser that has signed in with this address before has five and twenty of its own, one count for all such browsers of a mailbox: whoever asks again and again for the address of somebody else keeps nobody out of a browser of his own. Only the website and the console can say so. They see it by a cookie of 180 days that holds a day and our seal over the day and the address. It opens nothing: the code in the mail is needed all the same | `src/lib/known-browser.ts` in `web` and `admin` |
| No answer takes longer than ten seconds | `internal/notice` |

- **The end is the same as with a link:** a provider of NextAuth in `web`, `SignInUser`, and
  so `mayEnter`, the workspace and the session. The list is asked before a code is made and
  again when somebody signs in with it.
- **Everybody reads the same.** Before the answer nothing is looked up that depends on the
  address: the limits count every question, and the mail service is only asked whether it is
  there. Who is not invited has a row without a code, at which wrong tries count as at every
  other one.
- **The limits are counted in PostgreSQL**, under one lock for all replicas, together with
  the row that they are about. That is consistency before availability: without the database
  nobody gets a code. The limiter in Valkey lets everybody pass when it is away, which is
  right for a mail, and wrong for the tries at six digits.
- **One mail for each code.** The call to the mail service is made again when it got no
  answer, with the same idempotency key.

**The app on an iPhone** signs in with the same code and keeps its own session, because it has no
browser: `POST https://api.iogrid.org/v1/auth/code` with the address and a secret that this copy of the
app has made up, then `/v1/auth/code/use` with the code. The answer is the session that a link gives, and
`/v1/auth/refresh` goes on with it. The rules of the table hold for it as they are, and so does the list:
nothing here lets anybody in whom the website keeps out.

## Asking for an invitation

There is one door. While ioGrid is closed, whoever types an address at `/in` or `/ask` asks for a
code and for an invitation in one step, and reads the same: "If you are invited, a code is in your
mail. If not, you are on the list now." So nobody who has no invitation waits for a mail that never
comes, and nobody learns who has one. At a thing that is not open yet everybody can leave an address
to hear of the day. `identity-svc` keeps one row for each address and wish
in `wishes`, next to the list of the invited, and the operators read it in the console.

- **An address there proves nothing.** Anybody can type any address. So nothing is mailed because
  of a row, neither to the person nor to us, and a person decides.
- **Everybody reads the same**, also who is invited, has an account or has asked before. The limits
  count the caller, the mailbox and all together, and are asked before the table.
- **To invite from there is the command, with a button:** the same function, and it mails nothing.
  gateway-bff asks for the role of an operator and says who he is; the log has his id and no address.
- **Whoever wants to be forgotten** is: `Delete` takes every row of his address away.
- **Whoever is signed in sees what they are told of,** on every device, and takes it back there: only for the
  address of the login, which is proven.

*Rejected:* a mail to us for each question, as before with the link that opened the mail program.
Nobody sees then who still waits, and a stranger could fill the mailbox.

## Considered

- **A list in `web`** (the `signIn` callback of NextAuth): smaller, but `identity-svc` has
  ways to sign in of its own, so there would have to be two locks.
- **A login in front of the website, at the edge**: everybody shares one, it does not say
  who came in, and the phones and Macs would need it too.
- **The codes in `web`**, which would also call the mail service: `web` would need a table,
  the limits, and the list before and after each code, all of which `identity-svc` has.
- **Sessions in a table of `web`** instead of a cookie, to delete them: a change of every
  session for one question that a call answers.

## Consequences

- `web` needs `identity-svc` for its signed-in pages: without it for more than 5 minutes
  they lead to the sign-in, while ioGrid is closed.
- An API key, a paired Mac, and a link to a phone are no session. They go on working after
  their owner is taken off the list, until they are removed themselves.
- The VPN of the iPhone app has accounts of its own and does not use this sign-in.
- The console (`admin`) has its own list, `IOGRID_ADMIN_EMAILS`. Since 31 December it takes a code as the website does, and
  a code is mailed to an invited address only: an administrator has to be on both lists (#1164).
- Whoever is invited again after a removal has her old session back, if it is younger than
  30 days.

## When this ends

When ioGrid opens to everybody: the switch goes to `false` in both. The list then has no
effect.

**Status:** Accepted
