# ADR 0004 — Builds are paid in advance, from a balance per workspace

**Superseded by:** [ADR 0009](./0009-providers-earn.md), only for "Before payouts are switched on: a record of its own".

Date: 2026-12-24. Issue #868. Builds on [ADR 0001](./0001-ios-build-isolation.md) and
[ADR 0003](./0003-ios-build-delivery.md) (what a build is). **One thing only:** a workspace pays for its iOS builds from a
prepaid balance, first with test credit from an operator, then with test credit bought through Ping. Payouts to the
owners of Macs are off and stay off; what matters only once money leaves us is a list of questions near the end.

**Marks.** READ = seen in code: `B:` = `coordinator/services/billing-svc/` on `main` at 222d2b22; `G:`, `W:` =
`build-gateway/`, `workloads-svc/` beside it, `D:` = `daemon/crates/workload-ios/src/`, on the branch of ADR 0003 at 8ccc33b0,
before it was merged as #887: the lines have moved since. MEASURED = on the live system, 23 December. INFERRED,
ASSUMED = not checked. The rest is decided, not built, except what the next lines name.

**Done.** Piece 1 of the table at the end is merged (#879), and since #883 every workload has a network policy of its own. An
installation that ran before applies both by hand ([RUNBOOKS](../RUNBOOKS.md#11-bringing-the-removal-to-a-running-system)).
The server half of ADR 0003 is merged (#887); the finished program for the Macs follows in a pull request of its own.
Piece 4 came with the pull request that brought this record. Piece 2 is built; an installation that ran before gives its pods the
volumes by hand ([RUNBOOKS](../RUNBOOKS.md#61-which-service-calls)), and the count begins there.

## Context

- A build is accepted without asking for money (READ `G:internal/builds/service.go:224-293`), and nothing draws any.
- Until #879 a second way in, `POST /api/v1/customer/workloads`, brought an iOS build to a Mac without `build-gateway`
  knowing.
- Until #879 the calls of `billing-svc` that pay out checked no caller, and its pod mounted the treasury key. Both are gone.
- Only keys in the settings open builds, none made on the website (READ `G:cmd/build-gateway/main.go:363-453`).

## Decision

### 1. Unit and price

The balance is in `GRID`, the devnet token, in whole numbers of 0.000000001 GRID; the database allows no other currency.
A started minute costs 0.5 GRID, as today (READ `G:internal/gridsettle/gridsettle.go:32`). The price is a row that only a
migration changes, so a reviewed pull request. It is copied into the hold at submission. No price row: no build.

### 2. The ledger, in the PostgreSQL database of `billing-svc`

| Table | Content | Guard in the database |
|---|---|---|
| `credit_account` | workspace, currency, `available`, `reserved`, frozen or not | one row per workspace; both amounts >= 0 |
| `credit_entry` | kind, reference, change of both amounts, who, why | **unique (kind, reference)**; never changed or removed (trigger); the database sets the time |
| `credit_hold` | build, workspace, API key, price, reserved minutes, state, charged minutes, id of the Mac | the build id is the key |
| `price`, `topup` | section 1; what was asked of Ping | the top-up's id is the reference for Ping |

- `grant` (once per id, which the operator's form makes when it opens) and `topup` (once per receipt of Ping) add to
  `available`. Once per build each: `reserve` moves credit to `reserved`, `close` moves it back less the charge, `refund`
  gives the whole charge back (of a phone only what its owner was not paid yet, [ADR 0009](./0009-providers-earn.md)); on an open hold, `refund` is a `close` with nothing. An id with other content: `409`. `freeze`
  and `unfreeze` move nothing and keep who and why.
- **Two builds, one last credit.** Each posting locks the row of the workspace, checks, and writes entry and balance in one
  transaction; the second build waits a moment and gets "not enough credit".
- *Rejected:* double entry (its other side would always be ioGrid); the balance on the chain; a sum over the usage events.

### 3. One door

**An iOS build enters only through `build-gateway`** (`POST /v1/builds`). `gateway-bff` refuses the type with a text that
names this path; `workloads-svc` refuses it from everybody but `build-gateway`, which it tells by the token of the
hand-over (READ `W:internal/server/guard.go`). Built with #879. *Rejected:* a hold at both doors.

### 4. The life of a hold

1. `build-gateway` stores the build with the new status **`awaiting_credit`**. Customers see it; the regular round never
   submits it, unlike a `queued` one.
2. It asks `billing-svc` to reserve `timeout_secs` in started minutes, times the price. Yes: `queued` or
   `awaiting_source`, and the customer gets `202`. No: a closed hold of 0 with the reason stays, the build is removed.
   A phone in the browser has no `timeout_secs` to reserve: see "A phone pays in slices" below.
3. **Before each hand-over** `workloads-svc` asks `build-gateway` for the job, since #887 for every build (READ
   `d.job`, `W:internal/dispatcher/builds.go`). `build-gateway` then asks `billing-svc` if
   the hold is good: open, key not revoked, workspace not frozen. If not: `rejected`, free. A build that runs goes on, charged;
   a phone ends at its next slice.
4. The build ends. `settle_due`, the outbox, is set in the same transaction,
   now for every build with a hold. `build-gateway` calls `close`, with nothing or with the stored start, end and Mac.

**Pattern:** a saga led by `build-gateway`; calls arrive at least once and work once, by the build id. In CAP terms
consistency: without the ledger no build is accepted or handed out. *Rejected:* one commit across both databases.

**A phone pays in slices** (decided 25 December 2026, with [ADR 0006](./0006-demo-in-the-browser.md): a demo has no time limit).
Pattern: prepaid credit control, a quota that is renewed (RFC 8506). Its hold covers 10 minutes at first. 5 minutes before they
are used `build-gateway` asks for 10 more, on the same hold, and so on: the balance goes down while the phone runs, and
the slice is never visible as a limit.

- **Once:** each slice has a number, and `billing-svc` answers a repeated one with the hold as it stands. `minutes` in the call is
  what the hold covers in all, so a lost answer adds nothing twice. A number that is left out is refused.
- **Few rows:** the hold grows. The ledger has two entries for a phone, `reserve` and `close`, however long it ran.
- **What a slice charges:** the full minutes until then, for the owner of the Mac earns them while the phone runs
  ([ADR 0009, section 10](./0009-providers-earn.md#10-a-phone-that-runs-for-days-an-earning-for-every-slice)). The end charges the
  rest, so that all together are the started minutes of section 5.
- **The balance ends:** the ledger gives the minutes that it still pays for. The page is told about 5 minutes ahead, the phone ends
  with `no_credit`, and what it used is charged. Credit that comes in between goes on with the phone. A start without any credit is refused.
- **No answer:** the phone goes on for 24 hours beyond what is reserved: nothing ends a phone but its owner or an empty balance, and a
  fault of our own service is neither. Then it ends with `interrupted`. Its minutes are booked with the next slice or at the end, so at
  risk is only what there is no credit for by then, at most 720 GRID a phone. A **new** phone without an answer is refused, as any order.
- **On the customer's own Mac** a phone costs nothing ([ADR 0009](./0009-providers-earn.md)), so it holds nothing either: its first slice,
  about 5 minutes after its begin, closes the hold with nothing. From then on it takes no slices and cannot run out of credit.
- **Frozen, or the key revoked:** the next slice is refused, so the phone ends within about 5 minutes.
- *Rejected:* an entry a minute (1,440 rows a day for each phone); a reservation of a day ahead (nobody has that much).

| What goes wrong | What happens |
|---|---|
| no clear answer in 3 seconds, or `build-gateway` stops within 1 or 2 | `503`; the build stays `awaiting_credit`. An order without an `Idempotency-Key`, and that of a phone, cannot be repeated: it ends as `rejected` at once. The same `Idempotency-Key` goes on with the same build and hold. After 10 minutes without a repeated request it ends as `rejected`, the hold is closed with nothing, the key is free |
| a slow `reserve` arrives after a `close` with nothing, or after a repeated one got a "no" | it is refused: both leave a closed hold of 0. Such a hold is deleted after a day |
| `billing-svc` is away | nothing is accepted or handed out, builds that run go on, `close` is repeated every minute |
| `close` comes twice | the same result. With other numbers `409`, a charge for a hold nobody knows `404`: both final, with one alarm |
| nobody closes | alarm of `build-gateway` one hour after the end of the build; alarm of `billing-svc` for a hold older than 3 days, which an operator ends with `refund` |

### 5. What is charged

The started minutes from `running` to the final status, at least one, never more than reserved. **`timeout_secs` limits
exactly this time**, source and results included (#887).

| How the build ends | The customer pays |
|---|---|
| never `running`: refused, cancelled before, no Mac in 24 hours, the VM did not start, or not within 8 hours | nothing |
| the Mac was silent for 15 minutes, or its program says with `retry` that it was stopped | nothing for this attempt (READ `G:internal/builds/service.go:876-898`). Another Mac starts anew, once, on the same hold; if it ends in the same way there, the build is free. A phone starts nowhere else: see the next two rows |
| the same silence, for a phone | what its slices have charged stays charged: the full minutes until the last slice, of the silent time too. What came after that slice is free. An operator can give back the slices too (`refund`, for the parts that are in no payout yet) |
| the program says that it was stopped, for a phone | every started minute until then: that is the end of the phone |
| cancelled after `running` | until the last sign of life of the Mac |
| **everything else:** the command ended, time over, `exit_code` -1 | every started minute |
| the Mac belongs to the one who has ordered ([ADR 0009](./0009-providers-earn.md)) | nothing, and he earns nothing. The credit is reserved all the same, for the Mac is not known at the order. A phone gives it back at its first slice (section 4) |

- The customer's command rules the VM and can bring about each end in the last row (READ `D:tests.rs:567-585`). **Our own
  faults there are charged too; an operator gives the charge back (`refund`).** One is free by itself since #887: a build that
  failed because our object store was full or away. `build-gateway` records that from its own store, not from the Mac's
  report (READ `paysProvider`, `G:internal/builds/service.go`); piece 5 closes such a hold with nothing.
  *Rejected:* "-1 is free": a sender slow on purpose looks like a failed store (READ `G:internal/builds/files.go:107-133`).
- **The Mac ends the time; `workloads-svc` steps in later**, with `timed_out`. Before `running`: 8 hours after the hand-over,
  as today, for an image may take 3 hours to load (READ `D:tart.rs:24`); free. From `running` on: 20 minutes after
  `timeout_secs`; charged. A report that comes in between counts. A silent Mac is found earlier, by the second and third row.
- Without a VM the command could stop the program that reports, so such a Mac gets only builds of its owner.

### 6. Answers, limits, keys

| Answer of `POST /v1/builds` | When | `iogrid build` |
|---|---|---|
| `402 insufficient_credit` with `needed` and `available`; `403` with `daily_limit_reached`, `account_frozen` or `key_not_for_builds` | too little credit or too many minutes, also once the open builds have ended; frozen by an operator; a key without the mark below | exit code 126 |
| `429 try_again_later`, with `reason`, `Retry-After` | it would fit once the open builds have ended (credit, minutes, number); too many submissions | waits, up to `--max-wait` |
| `503 billing_unavailable`, with `Retry-After` | no answer about credit | 15 minutes as today, then 125 |

- **Limits** (settings, ASSUMED), checked by `reserve` in its transaction: per key 1,200 minutes in 24 hours (phones not counted), 10 open
  builds, 100 submissions an hour; per workspace 20 open builds. A refused build counts for none. Cancelling has no limit and
  is free before `running`; who does it all day stands in the daily report, and an operator can freeze the workspace.
- **`Idempotency-Key`**, a header, unique per workspace: for 24 hours the same key gives the same build,
  with another content `422 idempotency_key_reused`. A keyed hash of the request is stored, for it can hold secrets. A refused request frees its key.
- **API keys.** A key does not say today what it is for. So **a key orders builds only with the mark
  `may_order_builds`**: false for every key that exists, set only by an owner or admin, only when the key is made.
  `build-gateway` takes no other key, for any call. Proxy and VPN keys stay as they are, for every member.
- `401` only when `billing-svc` says so; today every error is one (READ `G:internal/auth/auth.go:188-191`). While it is away,
  its last good answer counts for 15 minutes for log, results and cancelling, then `503`. It keeps one replica: production is
  one node (READ `infra/k8s/overlays/prod/kustomization.yaml:10-34`), a roll-out starts the new pod first, and the tool waits.

### 7. Filling the balance

**From an operator:** a grant with workspace, amount and reason, at most 1,000 GRID each and 10,000 a day in all (settings).
No wallet and no chain, so a CI job works the same day. The open faucet is gone (#879). *Rejected:* credit for every new account.

**Through Ping**, by its contract (READ, draft 7; not frozen, and no service answers yet):

1. An owner or admin chooses 1 to 100 units of 100 GRID. The workspace must have had a grant: that is the invitation Ping
   asks for on a test website (`buyerHasPing`, `buyerLabel`). We store the top-up, then create the payment: the top-up's id
   is the `Idempotency-Key`, workspace and top-up together the `merchantReference` (64 characters, so without dashes). If
   `payTo` is not the wallet in our settings, we cancel the payment and raise an alarm.
2. The signed event arrives at a public path of `gateway-bff`, which passes it on unchanged. `billing-svc` checks
   signature and time, **then reads the payment at Ping with its own token.** Only that answer makes credit.
3. **A receipt, also a late or double one, is credit once, and only if `payerCheck` is `clear` and it is not `simulated`.**
   `unchecked`: shown as "being checked", looked at again with each event and list. `restricted`: an alarm, nothing goes back.
4. Then we answer `204`. Ping or the database away: `503`, and Ping repeats for three days. Once a day we read Ping's list of
   changed payments, from the end of the last list to two minutes ago (under one it refuses), and apply rule 3.
5. Wrong amount or token (`unmatched`): no credit but an alarm. An operator sends it back by hand, once, only if `clear`.
   A receipt for a top-up we do not know: an alarm. An operator picks the workspace, which the `merchantReference` names;
   the entry is a `topup` with the receipt's id and Ping's amount, so it too happens once and is outside the limits of grants.

ASSUMED, as answers to Ping: 100 to 10,000 GRID per payment (200 to 20,000 minutes), shown as "ioGrid", test credit is not
paid back. The wallet that receives cannot mint, and its key lies in no service. If Ping never comes, grants go on.

### 8. Who may call, what people see, restore

Each service shows its own projected service-account token, so that a receiver knows which one calls: 10 minutes, one
audience per receiver, a header of its own, checked against the cluster's published keys. Our account may read them: RUN
against a real API server (`TestRealAPIServer`), Kubernetes gives that to every account. They come from the API server of the
cluster itself, also where the issuer is an outside address (a managed cluster): so no service needs a way out for it. That
the API server of a cloud's own Kubernetes names the same keys as its issuer is INFERRED; the runbook has the command that shows it.
**A list of keys counts for 10 minutes.** After that the receiver asks the API server first and then judges, so a key that the
cluster has taken out is good for no call more. When the API server gives no answer, the list from before counts until it is an
hour old, and the result says so (`stale`): an outage of the API server does not stop our services at once, and a key that was
taken out in it counts for an hour at most.
*Rejected:* TokenReview, which needs a right over the whole cluster; a copy of the keys in a file, which a cluster that
changes them every week makes wrong; a service that hands them out, which all others would then have to trust.

| Call | Only from |
|---|---|
| reserve, close, "is the hold good" at `billing-svc`, until piece 5 the end of a build there; an iOS build at `workloads-svc` | `build-gateway` |
| grant, refund, freeze, top-up, balance, making and revoking keys at `billing-svc` | `gateway-bff` |
| a user id in a header, at `gateway-bff` and at `identity-svc`, which knows who is owner or admin | the website, never with the role `ADMIN`; the admin site; at `identity-svc` also `gateway-bff` |
| whether a mail with a sign-in link may leave, at `identity-svc` | the website and the admin site |
| status, job and files of a build at `build-gateway` (today a static token) | `workloads-svc` |
| making, listing and taking back the links that install an app ([ADR 0005](./0005-install-links.md)), at `build-gateway` | `gateway-bff` |
| the older calls of `billing-svc`, which move no credit | network policy: `gateway-bff`, `build-gateway`, `proxy-gateway`, `vpn-svc`; the metrics port from the cluster |

- The pod of `billing-svc` holds no key that can pay. The workspace always comes from the checked key or login. Before real
  money the website shows the user's own signed login instead of a user id.
- **What people see.** API: the price of a build, reserved, charged, minutes; `GET /v1/builds/credit`: the balance, less each
  started minute of what runs. Website: balance and history, with the id,
  minutes and charge of each build; the tool shows the rest. Operator: balances, old holds, grant, refund, freeze.
- **Every day** `billing-svc` compares entries with balances, and `reserved` with the open holds; a difference is an alarm.
- **An alarm** is a row at the top of the operator's page until somebody closes it, and a mail to the operators' address
  (setting). The daily report is the same mail. A line in the log is no alarm: nobody reads it.
- **After a restore** all services go back together: one PostgreSQL cluster, one backup (for `build-gateway` INFERRED; READ
  `infra/k8s/base/data/postgres.yaml:2-6, 100-122`). Builds, charges, grants, top-ups and keys since then are lost. An operator
  keeps `build-gateway` stopped and revokes the keys with `may_order_builds` (a revoked one would live again; builds that
  waited then end free), **never another key**: the accounts of VPN phones are rows of the same table, and a revoked one can
  never register again (READ `B:internal/server/api_keys.go:330-376`, `B:internal/store/store.go:746-756`). He freezes and
  grants again by hand, starts it, and tells the teams. Payments of the lost time raise the alarm of section 7.

## Before payouts are switched on: a record of its own

Payouts stay off until every line, a lesson from the readings of this record, has an answer. The old code is in the history.

1. **Books:** double entry, earned per person and currency. GRID and cents are never added up, as the page does today.
2. **Refund:** the exact reverse of `close`, taken from the owner too, and refused once the build is in a payout.
3. **Payout items:** a payout names whole builds; one that can never arrive gives the earnings back, once.
4. **Whose build:** the owner at the end is stored with the attempt. Own Mac: nothing is charged and nothing earned (ADR 0009).
5. **Fake Macs:** a proof build first, ordered by us, that costs and earns nothing; an operator can stop a person and refund.
6. **Approval:** kept by the payout worker (`billing-svc` could forge it), for exact builds that `build-gateway` knows too.
7. **The worker:** its own database login (migrations have another), limits per person and day, a wallet that cannot mint.
8. **Sending:** recorded before it is sent, one worker at a time, never twice through several chain nodes (#856).
9. **Restore:** the ledger goes back, the chain does not. Replayed charges run into limits, revoked keys and lost builds.
10. **The wallet:** bound for 7 days, a change is mailed with a way to undo it; one table with the time, not two.
11. **First:** the user's own signed login; an age for earnings; 39 old trial rows (MEASURED) and VPN rows are never paid.

## What ADR 0003 took over from here

All of it is in the text and the services since #887: `timeout_secs` limits the time from `running` to the final status;
`exit_code` -1 says nothing about who pays; a build that a second Mac loses is marked as given up; without a `running`
report there is no start, and start and end come from one answer of `workloads-svc`; a cancelled build ends at the last
sign of life of its Mac; 8 hours before `running`, 20 minutes after `timeout_secs` from there on; a build without a VM
only for the owner of the Mac, and no build for an old program; one door. Piece 5 adds the
status `awaiting_credit`.

## Work, one pull request each, released in this order

Pieces 1 and 4 are done, 2 and 5 are built, and what the others need of ADR 0003 is on `main`. After 7 a team pays with test credit; 8
waits for Ping. `billing-svc` is released before `build-gateway`. No switch makes builds free. **F** = fault test.

| | What, and files | Test |
|---|---|---|
| 1 | **Merged, #879. Close what can pay out, and the second door.** Gone from `B:`: `/v1/payouts/*`, `/v1/solana/*`, `/v1/devnet/faucet`, the daily loop, `internal/solana`, `cmd/settlement-worker` with its cron, store, Deployment and lines in the Dockerfile, the mounted key and every use of its Secret; `/v1/grid/balance` answers `503` until 7, as today without a mint. Stays: `/v1/grid/build-end` until 5 (nobody pays from its rows), `session-end` (a record), subscriptions, Stripe webhook, off-ramp and tax (they pay nothing out), the Connect services. **Also stays, untouched:** the test chain (`infra/k8s/base/solana-validator`) with its Job, `gitops/`, and the Secret itself, perhaps the only copy of a key that mints test GRID. Network policy. Also `infra/k8s/{base,overlays}`, the chart, `scripts/*reroll*`, `docs/RUNBOOKS.md`. Second door: `gateway-bff` handler, `internal/server/guard.go` of `workloads-svc`, the website's workloads form and its iOS page, `docs/operator/public-api.md` | an iOS build at `/customer/workloads`, or at `workloads-svc` without the proof of `build-gateway`, is refused and reaches no Mac; a removed route: `404`; no manifest of a service names the Secret or the worker. **Done only when applied to the running system and seen there**: a merge does not do that (READ `infra/k8s/base/billing-svc/configmap.yaml:41-43`) |
| 2 | **Built. Services show who they are.** New `coordinator/shared/workload`; the website, the admin site, `gateway-bff`, `build-gateway`, `workloads-svc` and the transparency job send the token; receivers check and count, and refuse nobody | a call without it works and is counted. **F** keys unreadable: counted, calls go on; the API server away: the old keys count for an hour, as `stale` |
| 3 | **Only known callers** (table in 8), once `scripts/workload-calls.py` has ended with 0: in one day each caller has shown itself to each of its receivers, and nothing else was counted. That no bad call was counted is not enough, for a caller may have been silent. `stale` is let in. A receiver is ready only when it has read the keys, and never when its `IOGRID_WORKLOAD_ACCOUNTS` gives two callers one account: it takes that account for neither, so both would be refused. A rollout then stops at its first new pod, and the old ones go on. A call between these services that is not in the table yet gets its row first. The static token between `build-gateway` and `workloads-svc` goes | wrong audience, account or issuer, expired: refused; a caller or a role that the table does not list: refused; a new pod refuses no good call; two callers with one account: the new pod never gets ready, the old one answers. **F** keys unreadable: refused, not open |
| 4 | **Done. Ledger and holds.** Migration, new `B:internal/ledger`: reserve, close, "is the hold good", limits, grant, refund, freeze with a form in `admin/`; the alarms, on its first page and by mail | 50 at once for credit of 10: exactly 10; close twice, before reserve, with other numbers; a late reserve after a "no"; refund twice, and on an open hold; one grant sent twice, and with another amount; USD refused by the database; random steps keep every sum. An alarm stays until it is closed, also when no mail can be sent. **F** killed before and after the commit, then repeated: one entry |
| 5 | **Built. The saga**, still with the keys from the settings. `G:internal/builds`, `G:internal/store`, new `G:internal/credit`; `gridsettle`, the wallet lookups and `/v1/grid/build-end` go. The usage event keeps the minutes only, without the Mac's id and without a cost: today the owner's page adds it up as "Pending payout" (READ `B:internal/store/earnings.go:138-187`) and the usage page shows it as "Cost". The usage page shows minutes, the charge stands on the billing page | each row of the tables in 4 and 5, among them slow results, a lost connection, a Mac silent just before its time is over, a Mac that never begins; frozen while it waits: never handed out; after a charged build the page of the Mac's owner is unchanged. **F** `billing-svc` stopped at submission, hand-over and end; `build-gateway` killed after each step |
| 6 | **Customers' keys work for builds**, with the mark and the limits per key. Migration, `proto/iogrid/billing/v1/api_keys.proto`, `B:internal/server/api_keys.go` (mark, id and maker of the key are missing), `gateway-bff` (owner or admin for the mark), `web/src/app/customer/api-keys`, `G:internal/auth`, `docs/operator/public-api.md`, the statement for a restore in `docs/RUNBOOKS.md`; keys in settings go | a marked key orders a build; revoked: its waiting builds never start; a key from before the release, a `vpn:` key and the number of a VPN account: `403`; a member without the role: no marked key, but a VPN key as before; the statement revokes marked keys only. **F** `billing-svc` stopped: log and cancelling work, an unknown key gets `503` |
| 7 | **The customer's side.** `cmd/iogrid`, `.github/actions/ios-build`, the how-to, `web/src/app/customer/billing` (credit in place of the wallet's balance, whose route goes), daily check and report | exit code 126 with a clear text; four jobs with credit for three: the fourth waits and runs; a changed balance raises the alarm |
| 8 | **Fill up through Ping.** New `B:internal/ping`, its token and secret as mounted files; webhook path in `gateway-bff`, `scripts/check-public-routes.py`, the page, daily comparison | against a stand-in for Ping, for Ping's own test steps make only `simulated` receipts. Wrong signature, old time, other amount, not confirmed by Ping, `simulated`, `restricted`: no credit; `unchecked`, then `clear`: credit once; `unchecked`, then `restricted`: none; twice, late, double: once per receipt, also when two operators book one whose top-up is lost; other `payTo`: cancelled. **F** event never sent: the comparison credits; killed before the commit: Ping's next try credits |

## Consequences

- Builds are refused while `billing-svc` is away. Objective (ASSUMED): 99.9 percent of submissions get an answer about
  credit within 3 seconds. A default build reserves 30 GRID, even if it takes ten minutes; the rest comes back at its end.
- Who loses a build through our fault after `running` pays first and gets it back from an operator. A build that
  loses its Mac after `running` is free, whatever the reason: the daily report lists workspaces to which that happens more
  than three times a day, and an operator looks at them.
- Macs with an old program get no builds. What an owner of a Mac earns is [ADR 0009](./0009-providers-earn.md).
- Not built: invoices, automatic top-up, credit lines; payment for proxy, VPN, Docker or GPU from this balance. Real money is a
  decision of its own: `USD`, never beside test credit; the user's own signed login; disputes; a restore without loss; terms.

**Status:** Accepted
