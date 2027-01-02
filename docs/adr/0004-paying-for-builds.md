# ADR 0004 — Builds are paid in advance, from a balance per workspace

**Superseded by:** [ADR 0009](./0009-providers-earn.md), only for "Before payouts are switched on: a record of its own".

Date: 2026-12-24. Issue #868. Builds on [ADR 0001](./0001-ios-build-isolation.md) and
[ADR 0003](./0003-ios-build-delivery.md) (what a build is). **One thing only:** a workspace pays for its iOS builds from a
prepaid balance of tokens on the test network, which an operator gave or somebody bought through Ping. Payouts to the
owners of Macs are off and stay off; what matters only once money leaves us is a list of questions near the end.

**Marks.** READ = seen in code: `B:` = `coordinator/services/billing-svc/` on `main` at 222d2b22; `G:`, `W:` =
`build-gateway/`, `workloads-svc/` beside it, `D:` = `daemon/crates/workload-ios/src/`, on the branch of ADR 0003 at 8ccc33b0,
before it was merged as #887: the lines have moved since. MEASURED = on the live system, 23 December. INFERRED,
ASSUMED = not checked. The rest is decided, not built, except what the next lines name.

**Done.** Piece 1 of the table at the end is merged (#879), and since #883 every workload has a network policy of its own. An
installation that ran before applies both by hand ([RUNBOOKS](../RUNBOOKS.md#11-bringing-the-removal-to-a-running-system)).
The server half of ADR 0003 is merged (#887); the finished program for the Macs follows in a pull request of its own.
Piece 4 came with the pull request that brought this record. Piece 2 is built; an installation that ran before gives its pods the
volumes by hand ([RUNBOOKS](../RUNBOOKS.md#61-which-service-calls)), and the count begins there. Of piece 5 an order of a build
and a phone in the browser take their price from the balance. Piece 8 is built. It works once an installation has Ping's address,
key and wallet ([RUNBOOKS](../RUNBOOKS.md#82-buying-credit-through-ping)).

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
A phone of "My phones" has a second, low price after the first minutes of its day, and what is saved in it a price for a day
(section 5, "The day of a phone").

### 2. The ledger, in the PostgreSQL database of `billing-svc`

| Table | Content | Guard in the database |
|---|---|---|
| `credit_account` | workspace, currency, `available`, `reserved`, `taken_back`, frozen or not | one row per workspace; `reserved` >= 0; `available` >= 0, and below that only by what was taken back |
| `credit_entry` | kind, reference, change of both amounts, who, why | **unique (kind, reference)**; never changed or removed (trigger); the database sets the time |
| `credit_hold` | build, workspace, API key, price, reserved minutes, state, charged minutes, id of the Mac; for a phone of "My phones" its id, the low price, and how many of the minutes have it | the build id is the key |
| `phone_day` | workspace, phone, the moment in which a day of it began, how many of its minutes had the full price | one row per phone and begin; 1 to 20 minutes |
| `credit_money` | money that came to our wallet, and what became of it (section 7) | one row per transaction on the chain; booked only with a workspace |
| `price`, `topup` | sections 1 and 7; what somebody ordered, at which price | a whole number of cents; the order's id makes the call to Ping repeatable |
| `ping_shop` | each shop that we had at Ping: its address, our wallet, the end of the last list | one row per address and wallet; each order names its own |
| `ping_money`, `ping_small` | what Ping named and what became of it: a row for each receipt, **one line per buyer and day for all transfers below the price**; what of a payment is in such a line already | the id is the key, so a receipt is credit once; wrong money of one transaction goes back once; one line per buyer, token and day |

- `grant` (once per id, which the operator's form makes when it opens) and `topup` (once per receipt of Ping, or once for the money
  of a transaction that a person wrote down) add to `available`; `takeback` (once per id, or for what Ping gave back to the buyer)
  takes from it, also below zero. Once per build each: `reserve` moves credit to `reserved`, `close` moves it back less the charge,
  `refund` gives the whole charge back (of a phone only what its owner was not paid yet, [ADR 0009](./0009-providers-earn.md));
  on an open hold, `refund` is a `close` with nothing. An id with other content: `409`.
  `freeze` and `unfreeze` move nothing and keep who and why. `storage` (once per phone and date) takes from `available` what a kept phone costs for a day; it needs no hold. `earned` (once per payout id) adds what the Macs of the owner earned ([ADR 0009, section 11](./0009-providers-earn.md#11-earnings-go-into-the-balance)). `vpn` (once per fingerprint) takes the price of a month of the VPN (section 10).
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
- **It counts from the moment in which the phone is there** (26 December 2026), and not from the begin of its machine: a customer paid two minutes for 38 seconds,
  because an Android phone takes a minute to start and an iPhone two. *There* is its first picture (`picture_at`), the first thing that a visitor sees. The hello of
  our program in the machine comes before the phone starts, so it says nothing about that. It counts until somebody ends the phone, not until its machine has
  stopped. The slices, the end of the credit, `max_minutes`, the balance, the charge, the usage page and what the owner of the Mac earns take this one time from
  one function (`counts`), so no two of them differ. At the end it is stored once and said again as it is. A phone that never shows a picture costs nothing. One
  whose Mac is lost before that is started by the next Mac, free as well; after it the phone is over, and the next opening is a new start. Up to 10 minutes are held
  from the order on, so a start without credit is still refused, and the first slice is asked for 5 minutes after the picture. A build works from its first second,
  so for builds nothing changes.
  *A free start is no way to a free Mac:* the place, the held credit and the 15 minutes for a start limit one phone, and nothing limited how often. So in
  24 hours the starts of a workspace, and of a person, may take an hour longer than they had phones (`429 too_many_starts`). A start that failed before our program
  was there is our own fault and does not count. One that failed after it counts for five minutes at most, so twelve a day: behind it is mostly a slow Mac, and who only
  waited must not be locked out for a day. Its price is an app that keeps its picture away: that has a Mac for up to three hours a day instead of one. Visitors of links
  have such an hour of their own: a stranger with a link must not shut its maker out of his phones. He can shut the links of that maker for a day, by opening one
  about 32 times and ending it before it is there. That costs the maker no tokens, and is accepted: before, the same stranger could spend his tokens.
  *Rejected:* the hello of our program (it costs him the start); a price for a start (nobody asks for one, and the owner of the Mac would earn with slow starts);
  a number of starts a day (it hits who uses many phones for real); a free minute or two (a guess, and wrong for each platform).
- **What a slice charges:** the full minutes until the last sign of life of the Mac, for the owner of the Mac earns them while the phone runs
  ([ADR 0009, section 10](./0009-providers-earn.md#10-a-phone-that-runs-for-days-an-earning-for-every-slice)). The end charges the
  rest, so that all together are the started minutes of section 5. Both take the same clock: a silent Mac gets nothing for its silent time, whichever of the
  two comes first (#970). While `workloads-svc` does not answer, a slice counts until then, as before: a phone must not run unpaid because of a fault of ours.
- **The balance ends:** the ledger gives the minutes that it still pays for. The page is told about 5 minutes ahead, the phone ends
  with `no_credit`, and what it used is charged. Credit that comes in between goes on with the phone. A start without any credit is refused.
- **No answer:** the phone goes on for 24 hours beyond what is reserved: nothing ends a phone but its owner or an empty balance, and a
  fault of our own service is neither. Then it ends with `interrupted`. Its minutes are booked with the next slice or at the end, so at
  risk is only what there is no credit for by then: about 24 GRID for one of "My phones", at most 720 GRID for one of a link. A **new** phone without an answer is refused, as any order.
- **On the customer's own Mac** a phone costs nothing ([ADR 0009](./0009-providers-earn.md)), so it holds nothing either: its first slice,
  about 5 minutes after its first picture, closes the hold with nothing. From then on it takes no slices and cannot run out of credit.
- **Frozen, or the key revoked:** the next slice is refused, so the phone ends within about 5 minutes.
- **Without a line:** a phone runs on when its machine has no connection ([ADR 0006](./0006-demo-in-the-browser.md), section 13), and
  nobody can use it then. That time costs nothing, **up to 20 minutes and a twentieth of the time that the phone runs, all its gaps
  together.** What is longer is charged like any other time, and the phone goes on: it ends only when nobody pays, or by the limit of its
  maker. Why a limit: the app runs in the same machine as our program and may silence it. Its Mac is well then, so nothing else ends that
  phone, and without a limit it had a Mac for nothing, for good. **All phones of a workspace together have an hour of those 20 minutes in
  24 hours,** or whoever opens a phone again and again had 20 free minutes each time: 220 minutes in ten openings, 10 of them paid. A phone
  counts what the others had that ended in the 24 hours before its own order. So nothing that happens later takes free time from a phone
  that runs, and its end never comes nearer without a warning. Phones that run beside each other do not see each other, and somebody with
  several workspaces has the hour in each: both can have no more Macs than the limits on open phones allow. A Mac that has really lost its line gives the order back after 15 to 20
  minutes, so the limit takes nothing from an honest phone. After a longer fault of ours, or more than an hour of them in a day, an
  operator gives the credit back.
  **After an outage nothing is counted that nobody knows yet:** a new `build-gateway` takes no slice for a phone without a pod of
  `demo-gateway`, and ends none, until it has been awake for two minutes. Until then the relay says since when the phone was away; what a
  slice has charged by then would stay charged.
  `build-gateway` takes the free time off in one place: no slice is asked for it, `no_credit` and
  `max_minutes` come so much later, and the balance does not show it as used. At the end its seconds are counted once and stored, and
  `close` says them as `idle_seconds`. `billing-svc` takes them off before it counts the started minutes, at least one. So a repeated
  `close` says the same, also when more is known about the lines by then.
- *Rejected:* a limit for each single gap (five minutes away, ten seconds there, and so on: 1,000 minutes cost 41); to end a phone that is
  away for long (only its owner or an empty balance does); an entry a minute (1,440 rows a day for each phone); a reservation of a day ahead (nobody has that much).

| What goes wrong | What happens |
|---|---|
| no clear answer in 3 seconds, or `build-gateway` stops within 1 or 2 | `503`; the build stays `awaiting_credit`. An order without an `Idempotency-Key`, and that of a phone, cannot be repeated: it ends as `rejected` at once. The same `Idempotency-Key` goes on with the same build and hold. After 10 minutes without a repeated request it ends as `rejected`, the hold is closed with nothing, the key is free |
| a slow `reserve` arrives after a `close` with nothing, or after a repeated one got a "no" | it is refused: both leave a closed hold of 0. Such a hold is deleted after a day |
| `billing-svc` is away | nothing is accepted or handed out, builds that run go on, `close` is repeated every minute |
| `close` comes twice | the same result. With other numbers `409`, a charge for a hold nobody knows `404`: both final, with one alarm |
| nobody closes | alarm of `build-gateway` one hour after the end of the build; alarm of `billing-svc` for a hold older than 3 days, which an operator ends with `refund` |

### 5. What is charged

The started minutes from `running` to the final status, for a phone without its free time without a line, at least one, never
more than reserved. **`timeout_secs` limits
exactly this time**, source and results included (#887).

| How the build ends | The customer pays |
|---|---|
| never `running`: refused, cancelled before, no Mac in 24 hours, the VM did not start, or not within 8 hours | nothing |
| the Mac was silent for 15 minutes, or its program says with `retry` that it was stopped | nothing for this attempt (READ `G:internal/builds/service.go:876-898`). Another Mac starts anew, once, on the same hold; if it ends in the same way there, the build is free. A phone starts nowhere else: see the next two rows |
| the same silence, for a phone | every started minute until the last sign of life of the Mac, and none of the silent time. An operator can give back the slices too (`refund`, for the parts that are in no payout yet) |
| the program says that it was stopped, for a phone | every started minute until then: that is the end of the phone |
| cancelled after `running` | until the last sign of life of the Mac, a phone too |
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

**The day of a phone** (decided 26 December 2026). At 0.5 GRID for every minute a phone that is never closed cost 720 GRID a day, so nobody could keep one, as one keeps a small
machine in a cloud. Since then a phone of "My phones" costs:

| | |
|---|---|
| each of the first 20 minutes of its day | 0.5 GRID |
| each further minute of that day | 0.01 GRID |
| what is saved in it, open or paused | 0.1 GRID a day for each started GB |

An hour a day is 10.4 GRID a day, and a phone that is never closed 24.2 GRID. Builds, and phones that a link opens for somebody else, cost 0.5 GRID a minute as before: there a Mac works at
full load, or a new machine starts for each guest. Without the first 20 minutes, opening a phone for a minute would cost next to nothing, and it costs a Mac most.

- **A day is 24 hours from its first paid minute,** not a date: at midnight nothing gets dearer, and nobody has to know a time zone. It belongs to the phone, over all its openings and on whatever Mac.
  The first minute after its end begins the next one, also in the middle of an opening.
- **The minutes count, not the slices.** Minute *n* of a hold begins at `started_at`, plus the free time without a line, plus *n* − 1 minutes, and the day in which it begins decides
  its price. The rule is one function without a clock or a database (`coordinator/shared/phoneday`): the ledger charges by it, and `build-gateway` says by the same one how long the credit is enough.
- **A hold keeps how many of its minutes are low,** beside how many it has: reserved, earned and charged. The amount follows from both, and none is stored a second time. Without a phone
  there are none, so every older hold, every build and every link is right as it stands.
- **It holds ahead at the right price:** 10 minutes are 5 GRID at first and 0.1 GRID later. Minutes that nobody used come back with their own price. A close charges a
  minute at the full price only if the hold has one, so never more than what was held.
- **Two openings of one phone** cannot both have the 20 minutes, and cannot both miss them. **Lock order:** the row of the workspace, the hold, the days of the phone, then earnings and payouts.
  Whoever comes second waits, and reads the days that the first one wrote. Minutes that are counted late, after those of a later opening, belong to the day that has already begun around them: no two days of a phone overlap.
- **A repeated or late call** gets the hold as it stands, before anybody looks at a day. So it counts no minute again.
- **On its owner's Mac** a phone costs nothing for its minutes, and begins no day. What is saved in it costs the same as for everybody.
- **A refund** gives back what was charged. The day stays, so the next opening on that day begins at the low price: that is for the customer.
- **The owner of the Mac** gets 85 % of each part, whatever its minutes cost ([ADR 0009, section 10](./0009-providers-earn.md#10-a-phone-that-runs-for-days-an-earning-for-every-slice)).
- **What is saved:** `build-gateway` says once a day (by UTC) for each kept phone with data how many bytes its present version has. The ledger takes a phone and a date once,
  by the key of the entry. A second call, by another pod or after a restart, gets the same answer and changes nothing. A date that is not today, give or take one, is refused, so nothing is charged
  afterwards. This is ours alone: the data lies with us, on no Mac. **Without credit for it nothing is deleted and nothing is owed** ([ADR 0008](./0008-phones-that-stay.md), section 3).

**Pattern:** the change of a tariff within a renewed quota (*Tariff-Time-Change*, RFC 8506). Hold, day, entry, balance and earning lie in one database: one local transaction, no saga.
The saga between the services stays as it was, with the build id as its idempotency key; for storage at-least-once delivery to an idempotent receiver, whose key is phone and date.
In a roll-out the older `billing-svc` leaves such a hold alone and refuses its slices, and `build-gateway` asks again until a new one answers. An older `build-gateway` names no phone, and then every minute costs 0.5 GRID as before.
*Rejected:* a flat price a month, with minutes that are included (two kinds of price for one thing, before anybody has seen how phones are used); the calendar day; the sum of all phones of a
workspace (then the third one is free to open and close); amounts for each part of a hold in columns of their own (two truths); counting the day in `build-gateway` (the one who charges must know the price).

### 6. Answers, limits, keys

| Answer of `POST /v1/builds` | When | `iogrid build` |
|---|---|---|
| `402 insufficient_credit` with `needed` and `available`; `429 daily_limit_reached` with `Retry-After`; `403 account_frozen` | too little credit or too many minutes, also once the open builds have ended; frozen by an operator | exit code 126 |
| `429 try_again_later`, with `reason`, `Retry-After` | it would fit once the open builds have ended (credit, minutes, number); too many submissions | waits, up to `--max-wait` |
| `503 billing_unavailable`, with `Retry-After` | no answer about credit | 15 minutes as today, then 125 |

- **Limits** (settings, ASSUMED), checked by `reserve` in its transaction: per key 1,200 minutes in 24 hours (phones not counted), 10 open
  builds, 100 submissions an hour; per workspace 20 open builds. A refused build counts for none. Cancelling has no limit and
  is free before `running`; who does it all day stands in the daily report, and an operator can freeze the workspace.
- **`Idempotency-Key`**, a header, unique per workspace: for 24 hours the same key gives the same build,
  with another content `422 idempotency_key_reused`. A keyed hash of the request is stored, for it can hold secrets. A refused request frees its key.
- **API keys.** A key says what it is for. **A key orders builds only with the scope `builds`**: no key from before
  has it, only an owner or admin sets it, only when the key is made, and such a key opens besides them only the balance and the
  links to install what was built. With it can come `daily_limit`, above 0, the GRID that its builds may cost in 24 hours: `reserve`
  counts what they were charged, without what was given back, and what the open ones hold, in the same transaction as the limits above.
  It is a limit of the key, not of the workspace: who may make one key may make two. For its builds `build-gateway` takes no other key from the website (`401`).
- `401` only when `billing-svc` says so. While it is away a key from the website gets `503`, for every call. It keeps one replica: production is
  one node (READ `infra/k8s/overlays/prod/kustomization.yaml:10-34`), a roll-out starts the new pod first, and the tool waits.

### 7. Filling the balance

**From his own Macs:** what they earned comes in by itself as soon as it is payable, into the first workspace that he owns ([ADR 0009, section 11](./0009-providers-earn.md#11-earnings-go-into-the-balance)). It is balance like any other. The lock on the owner's wallet comes before the one on the account, as for money that is sent to a wallet.

**From an operator:** a grant with workspace, amount and reason, at most 1,000 GRID each and 10,000 a day in all (settings).
No wallet and no chain, so a CI job works the same day. The open faucet is gone (#879). *Rejected:* credit for every new account.

**Taken back by an operator** (built): `takeback`, once per id, at most what the workspace was given, and also when it is spent.
The balance is below zero then, and new builds wait until it is filled up; a build that runs goes on. The entry before it is never
changed. *Rejected:* a grant below zero, for it would make room in the limits of the day.

**From money that came to our wallet** (built). Who has test GRID can send it there. An operator looks at the transaction on the
chain and writes it down: signature, amount, sender, what he knows. The signature is the key, so a transaction is one entry with
all that it brought, also when two operators see it at the same moment. The entry stands on his page until a person ends it, once:

- **book** it into a workspace: a `topup` with the signature and that amount, outside the limits of grants. It has a limit of its
  own, 10,000 GRID a day in all (a setting; as much as may be granted), and above the size of one grant it is an alarm;
- **send it back**: the entry says so first, and only then somebody sends it by hand, so it goes back once and is never booked too;
- **close** it, when it is neither.

**The service asks the chain itself** when it is told our token and our wallet (settings): did the transaction succeed, and did it
bring this amount of our own token to our wallet? What the chain denies is never written down. When it gives no answer, or does not
know the transaction, the operator has to say that he has looked himself, the entry shows it, and the chain is asked again before it
is booked. A signature that was copied with a letter lost or wrong still begins or ends like the right one, and such a second entry
is refused, by the database too.
Who wrote it down, who booked it and why stays with the entry and cannot be changed in the database either; a mistake is put right
with a `takeback`. *Rejected:* a grant for such money, for nothing would stop a second one; credit by itself for what the chain
confirms, for the chain does not say which workspace it is for.

**Through Ping**, the payment service. Built, against a stand-in of our own (`B:internal/ping/pingtest`). Its interface is a
draft and may change, so `B:internal/ping` is the only place that knows its words, and in it `wire` the words of its messages.

1. **One order, one price.** An owner or admin of a workspace types any whole number of GRID from 10 to 1,000, or takes one of
   three suggestions, and may order as often as he wants. Nobody has to give the workspace anything before. ioGrid names what one
   GRID costs, in US dollars; **how it is paid is Ping's alone**, so our code, pages and tests know no way to pay. The price is a
   row of `price`, as in section 1: 0.08 dollars on the test network, so a minute of a build costs 0.04. It is a whole number of
   cents: the database refuses another one, so that nothing is rounded without a word. An order keeps the price that it was made at.
   The most of one order, 1,000 GRID, stands in the same row. The page says both numbers before the press, and `billing-svc`
   refuses the rest in our own words, before anything is stored or Ping is asked.
   *Rejected:* packs of 100 GRID, which make the smallest purchase 200 minutes; an invitation, which lets nobody in by himself.
2. **The order is stored first, with the exact body of the call** (a reservation), then the payment is made. The order's id makes
   the call repeatable, so one without an answer is repeated and stays one payment; workspace and order together are the reference
   that Ping gives back to us. Ping gets the workspace's id and shows its first 8 characters as a sign, "ioGrid balance 2EC2-26E6",
   and never its name, which is often an address and which its owner writes himself. Our page shows the same sign beside the balance
   and at the press, so a buyer can compare. It never says "your": a way to a payment can be passed on. When Ping refuses, the buyer reads that he cannot buy right now and that nothing was charged, an alarm has the reason,
   and no order stays that would hang: the next press is a new one. When an answer names a wallet that is not ours, nobody gets
   its address, we call it off, and an alarm says so. Ten orders of a workspace can wait for their money at once, each for 16
   minutes: this protects what all share at Ping, and is no limit on buying.
3. The signed event arrives at `POST /api/v1/webhooks/ping` of `gateway-bff`, which passes on its bytes and the three headers
   of the signature and nothing else. `billing-svc` checks signature and time on these bytes, **then reads the payment at Ping
   with its own key.** Only that answer makes credit, so nothing is kept about handled events: to read once more is always right.
   **One good signature is enough, of either kind** that the Standard Webhooks specification has. `v1` is made with a secret that
   Ping and we share, the file `events`: whoever reads it, here or there, can write such an event. `v2a` is made with a key that
   only Ping has, so nobody here can write one: Ed25519 over the 32 bytes of the SHA-256 of our name at Ping, id, time and body.
   The public keys and that name are read at `GET /v1/event-keys` with our own token: at the start, once an hour, and when a
   `v2a` fits no key that we have, at most once a minute for each shop, whatever arrives. All shops at Ping may have the same
   key, and only the name tells an event for us from one for another shop, so it is never taken from the event. A key that the
   last good answer does not name counts no more. An answer that failed takes nothing away; one of another form has an alarm, and
   so has a key for which everybody could sign (a point of small order). The keys are in the memory of each replica and in no table:
   they are public, and each replica asks for itself.
   **Without a way to check an event nothing is sold**: a shop without `events` waits for the first answer with keys,
   and after an hour an alarm says so.
   *Rejected:* to trust the event because the payment is read anyway: then everybody decides how often we ask Ping. To take the secret
   away in the same release: Ping signs with it until the new token is there.
4. **The buyer comes back, and that says nothing about his payment.** The address names the workspace and the order, and whatever
   else is in it is not looked at. The page shows that order of ours, if it is one of this workspace, else nothing at all. While it
   is open, the server reads its payment, at most every four seconds for all who look, so the page changes by itself also when the
   event is late. Each end has a sentence and a next step: added, being checked, not paid in time, given up, late, paid twice,
   another amount, taken back. A payment that did not work is still open and can be paid: one order, one payment, one credit.
   "Being confirmed" stands there only when Ping says that the money is on its way; before that it is "not paid yet", with the way
   to the payment. An owner or admin cancels an order that nobody has paid: Ping ends the payment first, and only then the page
   stops showing it. Money that comes after all is credit like any late one. **On a device without a session** the way back leads to
   `/payment`: it thanks, offers the sign-in, and says whether the tokens are in the balance or the payment is still being checked.
   The two ids of the address are what it asks with. Nobody can guess them, only both together find an order, and the answer is its
   state and its number of tokens; for any other address the page has the same general words.
5. **A receipt, also a late or double one, is credit once**, and only if its payer is clear or it was not paid from a wallet, the payment is one
   of the test environment and names no wallet but ours, and its number of units is the one of the order. **How much it adds comes
   from the order and never from the message.** Once means: per id of the receipt. Its mark at the outside, for example a
   transaction on the chain, stands beside the id, and is compared over all payments, under a lock on it. It is unique for a
   transaction and not for the money in it, for one transaction can pay several times. So several receipts of one transaction are
   credit each, as long as Ping names them. A new one whose transaction is credit already, under an id that Ping names no more, in
   whichever payment, may be the same money: it waits for a person. **Wrong money**, which pays for nothing, and a receipt of the
   same transaction may be the same money too: the receipt counts, and the wrong money goes back only if nothing else of that
   transaction is credit, was sent back or closed, or waits. It is no credit by itself, even when it is exactly the price, and a
   person sends it back once its payer is clear. Every value that we do not know is a "no" with an alarm. A payer who is still
   checked is shown as "being checked" and read again, with an alarm after two days. One who is `restricted`: an alarm, no
   credit, and nothing goes back.
   **A test payment, for which nobody was charged, is credit only where an installation says that it is one for tests**
   (`IOGRID_PING_SIMULATED`, off unless set; the start is refused when the chain is the main one). The entry of the ledger, the page
   of the customer and the one of the operator say that it was one. Elsewhere it waits for a person, with an alarm.
6. Then we answer `204`. Ping or the database away: `503`, and Ping sends it again. A payment that is still open when its time is
   over is read by its id right then and once more a quarter of an hour later. After that we ask no more: money that still comes
   stands on Ping's list, and a late receipt is credit like any other. **A payment that its buyer has approved, and Ping does not
   know yet what became of it, is "being checked" and never "expired"**, for who orders again would pay twice. We go on asking,
   less and less often, and after two days an alarm tells a person. Once a day we read the list of changed payments, page by
   page, from the end of the last list to two minutes ago, and apply rule 5. The list ends only where Ping says so, not at a page
   that is short or empty, and the end moves on only past what could be read. A list that is two days old is an alarm. All
   replicas together make at most ten calls a second to one shop, one after another through its row in the database, and when Ping
   says that there were too many, all of them wait as long as it says; orders wait by themselves, for the others end them.
7. Everything that arrived and is no credit stands on the operator's page with an alarm, until a person ends it, once, also when
   two press at the same moment: **book** it into a workspace, which the reference names (a receipt whose order we do not know,
   or of another number of units; the entry is a `topup` with the receipt's id, outside the limits of grants), or **close** it, and
   say whether the money goes back. One of another price is never booked. The page refuses to send back what is not clear, and what
   shares its transaction with an entry that was handled or a receipt that waits. The sending itself is done by hand. **Transfers
   below the price** cost a sender next to nothing, so they are counted: one line per buyer and day with their number and sum. The
   page comes in parts, the first entry of every buyer before the second one of any, so nobody can hide the money of another. A
   transfer that nobody reports to us lies in our wallet: such a buyer writes to us with its signature, and the runbook says how it
   is found and sent back.
   **What a person wrote down and what Ping names** is one transaction once: the page refuses to write down what came through
   Ping; an entry that still waits when Ping names its transaction ends by itself; and when a person had booked it, sent it back
   or closed it before, what Ping names waits for a person.
8. **What is credit stays credit.** A receipt that was clear is money that arrived. When Ping later says something else about it,
   does not name it any more, or does not know the payment, an alarm tells a person and nothing is taken back; an id that was
   handled is never handled again. One exception: what Ping has given back **to the buyer** is taken back, by an entry of its own
   (`takeback`), for nobody keeps the money and the credit. The first entry is never changed. When it is spent already, the
   balance goes below zero and new builds wait until it is filled up, also with an alarm. When giving back turns out to have
   failed, nothing is added by itself, and each change is an alarm, for somebody may have given a grant in between.
   **When Ping does not know orders of ours any more**, each of them can be repeated with the same key and the same body, which we
   keep, and brings a payment back; the runbook has one command for all of them. Money that is credit may then have another number:
   the credit stays, nothing goes back, and a person ends the entry. *Rejected:* to take credit back a day after its payment is
   gone. The usual reasons for that, a lost record or a wrong key, are no fault of the buyer.
9. **Each payment keeps the shop at Ping where it was opened**, an address and a wallet, and is asked for there until it has
   ended. Settings that name another shop while payments are open: an alarm, and the old ones stay readable with files of their own.
   An older shop reads its own keys with its own token, at its own address. Whose event it is, its signature says.

**Patterns.** Across the two systems no common commit: an order that is repeated until it is known (reservation, at least once with a
key), an event that is only a sign, and a reconciliation once a day for what no event told us. Credit is effectively once, by the
unique key of the entry. In CAP terms consistency: without the ledger nothing is credited, and Ping sends its event again.
`B:internal/ping` is the anti-corruption layer: the ledger knows receipts and orders of ours, and no message of Ping. The keys of
Ping are a copy with a time to live, one for each replica: at most an hour old, and older only while Ping does not answer.

**The balance** on the customer's page: tokens now, what is held for what runs, and the 50 newest lines of what came in and went
out, in plain words, each purchase once and orders that are open first. It warns when a phone or build that runs has little time left,
or when nothing more can be started. Every member may look, an owner or admin buys.

**A Ping wallet of his own**, to keep the tokens there and pay from there, comes later and in a record of its own. Its place is here, in
the ledger: money that comes from such a wallet is a line like the others, once per transaction, and reserve, close and refund stay
as they are, for a build must be sure of its credit before it starts. Until then the balance at ioGrid is the only place, and the
page offers nothing else.

The connection is four things: `IOGRID_PING_URL`, `IOGRID_PING_WALLET`, `WEB_BASE_URL` to come back to, and a mounted file,
`token`. A second one, `events`, is there for as long as Ping and we share a secret (rule 3). The files and what stands in them
are read at each use and once a minute, so a key is replaced without a restart, and two event secrets count while one is
replaced. Without address and wallet this installation is not connected: nothing is sold, the page of the customer shows nothing
about it, and grants go on. That is a missing connection and no switch. **With both of them, and no good `token`, or no way to
check an event, the connection is broken:** nothing is sold either, the page says so, and there is an alarm every day until it is
whole again, and one more as long as a payment is open that we cannot ask about. That Ping has not told its keys yet, because it
is away, is no alarm: nobody here can bring them, and it is asked again every minute. A file `events` that is there and wrong is
one, also while the keys do its work. A setting of a wrong form stops the start.

ASSUMED: test credit is not paid back in dollars. The wallet that receives cannot mint, and its key lies in no service.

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
| reserve, renew, close, "is the hold good" and a day of kept data at `billing-svc`, until piece 5 the end of a build there; an iOS build at `workloads-svc` | `build-gateway` |
| what a workspace has, at `billing-svc` | `build-gateway`, and `program-gateway` before it reads a call for the AI |
| grant, takeback, money from our wallet, refund, freeze, top-up, balance, making and revoking keys at `billing-svc` | `gateway-bff` |
| a user id in a header, at `gateway-bff` and at `identity-svc`, which knows who is owner or admin | the website, never with the role `ADMIN`; the admin site; at `identity-svc` also `gateway-bff` |
| the first workspace that a person owns, at `identity-svc` | `billing-svc` |
| whether a mail with a sign-in link may leave, sign-in codes, and whether an address is invited, at `identity-svc` | the website and the admin site |
| status, job and files of a build at `build-gateway` (today a static token) | `workloads-svc` |
| making, listing and taking back the links that install an app ([ADR 0005](./0005-install-links.md)), at `build-gateway` | `gateway-bff` |
| paying a month of the VPN at `billing-svc` | `gateway-bff` |
| using a paid month there (it moves no credit, and needs the secret) | `vpn-svc`, which shows only the token of the services today |
| the older calls of `billing-svc`, which move no credit | network policy: `gateway-bff`, `build-gateway`, `proxy-gateway`, `vpn-svc`; the metrics port from the cluster |

- The pod of `billing-svc` holds no key that can pay. The workspace always comes from the checked key or login. Before real
  money the website shows the user's own signed login instead of a user id.
- **What people see.** API: the price of a build, reserved, charged, minutes; `GET /v1/builds/credit`: the balance, less each
  started minute of what runs, and for how many minutes that is enough: for the phones that are open, all together, and for one more. Website: the same number, which goes down while a build or a phone runs, and history, with the
  id, minutes and charge of each build; the tool shows the rest. The ledger has an entry for a phone or a build only at its end, so the
  history begins with a line for each that runs (`runs` of `GET /v1/builds/credit`): with them the entries come to the balance at every moment. The
  page has the 50 newest entries, so on a long account the older ones are missing from that sum.
  Operator: balances, old holds, grant, takeback, money from our wallet, refund, freeze.
- **Every day** `billing-svc` compares entries with balances, and `reserved` with the open holds; a difference is an alarm.
- **An alarm** is a row at the top of the operator's page until somebody closes it, and a mail to the operators' address
  (setting). The daily report is the same mail. A line in the log is no alarm: nobody reads it.
- **After a restore** all services go back together: one PostgreSQL cluster, one backup (for `build-gateway` INFERRED; READ
  `infra/k8s/base/data/postgres.yaml:2-6, 100-122`). Builds, charges, grants, top-ups and keys since then are lost. An operator
  keeps `build-gateway` stopped and revokes the keys with the scope `builds` (a revoked one would live again; builds that
  waited then end free), **never another key**: the accounts of VPN phones are rows of the same table, and a revoked one can
  never register again (READ `B:internal/server/api_keys.go:330-376`, `B:internal/store/store.go:746-756`). He freezes and
  grants again by hand, starts it, and tells the teams. Money of the lost time is written down again, after a look at what has
  left our wallet since then.

### 9. Sending to a wallet

A customer can hold his GRID here, and he can send it to his own wallet, whole or in part ([ADR 0009](./0009-providers-earn.md),
section 5, has how a wallet becomes his). Only on the test network, as all payouts.

**One way out.** What he sends is a payout like that of an owner: a row in `owner_payout`, without builds, with a row in
`wallet_send` that names the workspace. `payout-svc` signs it, looks for it on the chain, and it ends paid or returned. There is no
second signer and no second transfer path, so what ADR 0009 says of attempts, looks, limits and a restore holds here word for word.

1. **It leaves the balance first.** One transaction in `billing-svc` takes the amount off `available` (entry `send`), writes the
   payout and the row of the send. Before that commit nothing can be signed, after it nobody can spend the amount again. The table
   that `payout-svc` reads is the outbox. The page makes the id, so a second press, a second tab with the same press or a repeated
   call is the same transfer, and hears what became of it.
2. **Who, and where to.** The owner of the workspace, and only to **his own** wallet that has stood its wait: the call
   names no address. It names the number of the wallet that the page showed; is it another one by now, nothing is sent. An admin
   buys and uses, but does not send: what the owner has earned is in the same balance
   ([ADR 0009, section 11](./0009-providers-earn.md#11-earnings-go-into-the-balance)), and he would send it to a wallet of his own.
3. **How much.** At least 1 GRID, at most what is available: never what runs now holds. Not the tokens that were bought in the last
   7 days (`IOGRID_SEND_AGE`; on the test network 10 minutes, as `IOGRID_EARNING_AGE`): a payment can still turn out wrong, and a
   transfer cannot be taken back. What was spent since then counts as older credit.
4. **Limits.** Those of the payouts, counted together: what a person gets in 24 hours, as an owner and as a customer, stays below
   the limit of a person, and all of it below the limit for all. One transfer of a person at a time, and ten in 24 hours. All sends
   together take at most **half** of the limit for all, and half of the fees that `payout-svc` may spend in a day: whoever sends has
   only to press a button, and an owner who has earned something does not wait because others send so much.
5. **It comes back once, and only when it is known.** A transfer that the chain refuses, or that no longer can arrive, is returned as
   for an owner, and a trigger books the amount back (entry `send_back`) in the same transaction, whoever returns it. While nobody
   can say how it ended, it is on its way and not in the balance.
6. **What stops it.** A frozen workspace or a stop of the person: what is not signed yet comes back at once. A changed or disconnected
   wallet: it comes back when `payout-svc` looks the next time, within a minute while that one runs. What is signed runs to its end.
   `payout-svc` looks at the workspace, the entry and the wallet again before it signs, and the database refuses an attempt that does
   not fit.
7. **Who sees it.** The list of the balance names a send to every member of the workspace. To which wallet, with which transfer, and
   why it came back sees only an owner or admin: the wallet is one person's own, and all that it does can be looked up with these.

| What goes wrong | What happens |
|---|---|
| He presses twice, or in two tabs | the same id: one transfer. Two ids: the second one hears that something is on its way |
| `billing-svc` ends before the commit | nothing has happened; the same id sends it |
| It ends after the commit, or the answer is lost | the same id tells what became of it. The page keeps the id until the ledger has answered for it, also when he closes the form or something on the way refuses the call, and looks by itself whether it has arrived |
| `payout-svc` ends before or after signing, or after sending | the attempt is stored before it is sent, and only its bytes are sent again (ADR 0009) |
| The chain cannot be reached | it stays on its way. It never comes back on a guess |
| The wallet changes in between | not signed: it comes back. Signed: it goes to the wallet that he had |
| The payment behind the tokens is found wrong later | the balance goes below zero, as after a build that was paid with them |

*Rejected:* a transfer that `billing-svc` signs (it holds no key that can pay); an address in the call (one stolen session could
send it anywhere); holding the amount until the chain is sure (`reserved` belongs to the builds, and its daily comparison with the open holds).

**Before real money** each of these needs an answer of its own, beside those of [ADR 0009](./0009-providers-earn.md#before-real-money). On the
test network they cost nobody anything.

- Who may send: only the owner of the workspace, or a mail to him about each send and the name of the sender in the list.
- A sign-in of the last minutes before a send, and a mail to whoever sent.
- Credit that ioGrid gave, and tokens of a test payment, kept apart from bought ones: today it is one balance. And a wait as long as a
  payment can still be disputed.
- Limits of a day of their own for sends, and a least amount that is worth the fee of a first transfer to a wallet.
- The approval of a send by something that `billing-svc` does not write, as for an earning.

### 10. A month of the VPN

The balance also pays for the VPN: a month without a limit, 60 GRID (row `vpn_month` of `price`). The app makes a customer
of the VPN by itself and asks for no name, and that stays so for whoever pays. So the payment and the VPN are kept apart:

1. The app makes a secret of 32 bytes and keeps it on the phone. Until app 2.4 it was thrown away when the month was there;
   now it is what several devices share (below).
2. It makes a fingerprint of the secret, `open`, and pays with a fingerprint of that, `paid`, through `gateway-bff`, signed in. The ledger writes `vpn` with that
   reference, and a row of `vpn_month`. The same fingerprint again is the same month, and the buyer never pays more than the
   price that he has seen (`most`).
3. It shows the secret to `vpn-svc`, with the key of the VPN and without the login. `vpn-svc` makes `open` of it and another
   fingerprint of the secret, `claim`, and asks `billing-svc` to use the month that `open` opens. So
   whoever has read `paid`, in the ledger or on its way, can take no month with it. The first claim wins, the same one again gets
   the same yes, and any other one is refused. Until January 2027 the customer was in `claim` as well, and app 2.4 throws its
   month away when it is refused. So its requests, which name no kind of device, still claim in that form first: the version
   of `vpn-svc` before this one can finish what this one has begun. Each form is asked second where the other one is first.
4. `vpn-svc` writes the month down under one more fingerprint, `used`, so it counts once. A month begins at the end of the last one.

Each step can be repeated, so an answer that is lost costs nobody anything: a saga that only goes forward. What was paid and
never used can still be used, also when none is sold any more.

**What the databases say.** `billing-svc` knows who paid, and not which customer of the VPN it was; `vpn-svc` knows the
customer, and not who paid. `claim` and `used` cannot be made from what the
other one keeps without the secret, which neither keeps. A time would say it too, so `vpn_months` has the last day and no time,
`vpn_month` has none, and the key of a customer of the VPN has the day on which he came and not when he was last there.
PostgreSQL also keeps the number of the transaction with each row, one count for all databases of a cluster, and the order in
which the rows came. So `vpn-svc` writes its months anew every day, and `billing-svc` the keys of those customers, each table at
once and in the order of the fingerprints.

**For nothing, for whoever shares the internet of the home** ([ADR 0033](./0033-a-home-is-a-place-of-the-vpn.md)). When a home of the buyer was there
for 24 hours in the last seven days, the same purchase takes 0: `gateway-bff` asks `vpn-svc` for that and tells `billing-svc`, which
gives one in 30 days to a person, whatever the workspace. When `vpn-svc` does not answer, the month has its price, and the app shows it before. The
month is like any other one, so nobody can tell later that it cost nothing but the ledger, and it does not end when the home goes.

**One month, five devices.** Somebody takes his month to his other devices himself, as a code of 20 letters that he scans or
types ([the contract](../contracts/vpn-month-v1.md)). The secret is made from the code, and whoever shows the secret is on the month:

- A month has ten *places*, and five of them are in use at the same time. Each device that takes one is a row of its own in
  `vpn_months`. The fingerprint of the first place is `used`; the others are made from the secret and the number of the place.
  So no row says which other ones belong to the same month, and nobody finds them without the secret.
- A place is never given to another device, also not when somebody is taken off: with five places that go round, a hundred
  devices could take turns. And a device on a month has three connections at most, the newest ones: the number of a device
  can be copied to a hundred others, and they would share one place.
- Whoever has the secret takes off any device, his own as well. Its connections end, and it has its free share from then on. It
  stays off, also in later months, until somebody enters the code on it again. Nobody is the owner of a month:
  the one who knows would be a link between two devices. To put somebody out for good, pay the next month with a new code.
- The secret of the next month is a fingerprint of the one before. So a device keeps one secret for ever, a month that one of
  them pays is there for all, and two that pay at the same moment from one balance pay once. Every device gets the days of a month
  on which it has a place, and none of the time before.
- Whoever guesses codes has 2^100 of them before him, and each try is a call to us. With a million months that run and a
  thousand million tries a second, the first hit takes 40 million years on average. So there is no limit of tries.
  Whoever has stolen the database of `vpn-svc` can try at home: 2^99 tries for a given month, which would take the whole
  Bitcoin network about 30 years, and for any one of a thousand months a thousandth of that.

**On the website.** `/balance/vpn` sells the same month by the same call. The browser makes the code, as the app does, and
pays with `paid`. Nothing in a browser is as safe as where an app keeps passwords: Safari forgets what a page has written after a
week without a visit, and a private window at once. So there the code is written down *before* the money goes, twice: in the browser, and by the
buyer, who copies, saves or writes it before the button that pays is there. A press that is repeated, a closed window and a lost answer
end in one month, because the page pays the first month of the code that is not paid yet, and asks that first
(`/v1/credit/vpn-months/paid`: yes or no to one fingerprint). Only whoever may buy can ask, and he learns nothing about anybody
else, for he needs the fingerprint to ask. The website never talks to `vpn-svc` and never sends the secret, so what the two
databases say is the same as with the app, where the first use follows the payment within seconds; here somebody carries the code over first.

- **A lost answer.** Before the money goes, the browser writes down that a payment is on its way. Until it knows what became of it, the page
  says so, asks again by itself, and has no other payment, no other code and no way to take this one out. A yes counts at once. A no counts only 30 seconds after the
  payment has left: the browser gives up after 20, and our services after ten more. This pattern is a write-ahead intent.
- **Who sees the code.** It is kept by person and balance: who looks after the same balance at the same browser does not see it on the page, and
  whoever signs in again finds his own. It is not locked away from somebody who opens the browser's storage, so the page offers to take it out.
- **The page has a policy of its own** (`web/src/middleware.ts`): only our own scripts run, no statistics and no wallet code, and it asks nobody but
  this website. The way in and every way out load a page anew, for a browser takes a policy only with a page that it loads.

*Rejected:* to show the code only after the payment, where a closed window loses it; to keep it for the buyer on our server, also encrypted,
for then the account and the month stand side by side; to ask `vpn-svc` from the page how long the month runs, for each who asks takes
one of the ten places, and the same browser would be signed in here and known there.

*Rejected:* a short code that our server keeps for ten minutes: it would have to keep the secret beside it, or one device
would have to wait for the other, and it needs a limit of tries; a table of groups, which is the list of who belongs
together that we do not want to have; one free share for all devices of a month, which needs the same list.

**A number that is deleted.** The app asks for no name, so whoever wants to be forgotten has only the number that it shows,
and whoever has read that number once has as much. So the deletion and what was paid are kept apart (`POST /v1/vpn/forget`):

- At once goes what says whose it is: the number in `billing-svc`, and the customer, the keys, the address in the tunnel and the
  reason of every connection. What let somebody into a home ([ADR 0033](0033-a-home-is-a-place-of-the-vpn.md)) goes as well, and with
  it the connection there is over. What a computer has carried stays, so its owner still gets what it has earned, under a
  number by chance, the same for the connections of one day. Its time goes after 31 days as for every other one.
- A paid month that runs stays until 31 days after its end, whoever asks. Only its secret takes a device off it. So
  somebody who knows a number can end a connection with it and nothing that was paid, and the next time that the phone connects
  it has its month again. A stop by an administrator stays as long as it holds, or a deletion would lift it, and 31 days longer.
- No message to `billing-svc` names a number: it waits there for 14 days, or for 30 as a dead letter, and one that came after the
  deletion would bring the number back. The connection's own number stands in its place (`earnings/batcher.go`), and
  `billing-svc` does the same with a message from before. Rejected: a mark for 31 days that a number was deleted, which would
  itself say so of everybody who was.
- What administrators did is kept for a year, in `identity-svc`, with the customer whom they looked at or stopped. The database
  deletes nothing of it earlier.
- Two steps, first `billing-svc`, then `vpn-svc`, each in one transaction and each good to repeat: a saga that only goes forward. Until both
  are done the answer is an error and the page says that it has to be tried again.
- It gives a new free share, as a new number does. So that no program makes them without end, each network has a store of 200 new
  numbers that fills again with ten an hour (a token bucket, `VPN_NEW_FROM_ONE_NETWORK` and `VPN_NEW_IN_AN_HOUR`), and all whose
  network nobody can tell have one of 5,000 that fills with 250 an hour. The store is large, for many phones share one address of
  a phone company. It fills slowly, for each number has a free share: one address gets at most 440 shares on its first day and
  240 on each day after, about half a terabyte. With two a minute it was 6 TB a day, more than all our exits carry in a month.
  The price: on a day when a whole phone company finds us, whoever comes after the store is empty waits for some minutes, or
  longer while others wait as well. Rejected: a limit that grows with what is normal for a network. A program would raise it by itself.
- `vpn-svc` counts in memory, writes nothing down and forgets a network a day after its last new number. Until then the console
  names it, once it has brought as many as a store holds: also one that stays below ten an hour for days and is never turned
  away. An administrator reads the address there, and the log of what administrators did says who has looked. Nothing stops by
  itself: only a person can tell a phone company from a program.
- That person can stop the new free numbers of a network, for a day, for a week or until somebody lifts it. Only a number that
  nobody knows yet hears 403 `network_stopped`. A number from before goes on, and so does a new one that comes with the code of
  a paid month, or the key of an account. The stop is a row in the database of `vpn-svc`, for the store in memory begins
  anew with each start; every new number reads it, and while the database does not answer nobody new is let in, as before. Its
  address is deleted when the stop is lifted, or within an hour after its time. So the log of the administrators says who,
  when, for how long and why, but not which network. Rejected: 429, which an app from before shows as a free share that is
  used up, and 503, which asks a program to try again soon.
- Who shows the code of a paid month does not count for the network: that code has a store of its own, of 20, twice its places,
  that fills in the same 20 hours. The answer is 503 `too_many_new`, for the apps read 429 as a free share that is used up.
- Until their time goes, the console shows the connections of a number that was deleted under the number by chance, like a customer. A stop
  of that one reaches nobody: who it was has a number that nobody knows any more.

*Rejected:* a proof that the phone is there, for instance a signature: whoever has taken the app off has none any more, and
is the one who asks. A wait of some days with a sign in the app, to take the month away as well: it would keep for days what
somebody wants gone, and the month would still go to whoever looks at the app less often.

What is left, for somebody who can read both databases:
- the rows of the current day, until they are written anew;
- the backups: they keep every change for 30 days, in its order;
- a day on which one person paid and one customer began;
- and for somebody who reads what our gateway is asked at this moment: who enters a code on the website that somebody else has paid asks for the
  fingerprints of that person's months, signed in. The app never does that. Nothing writes it down, neither the gateway nor the ledger;
- the time at which a connection began (`vpn_sessions`), where somebody connects at once after he has paid;
- months that end on the same day: on a day on which only one month began, its devices stand out as one group. Who they are
  the rows do not say.

The two calls come from the same phone within seconds. The edge writes nothing down of the ones of the VPN, they have no trace,
and PostgreSQL writes no values beside a slow statement (`scripts/check-public-routes.py` keeps the first).

*Rejected:* the id of the customer in the entry, which is simple and makes a list of who uses the VPN; blind signatures, with
which not even our services at work could put the two together: that needs cryptography that no library of ours has, and can
come later without a change in the app's buttons.

A month is sold only where `IOGRID_VPN_MONTH_SOLD` is `true`: while nobody measures the free share, it would buy nothing.
Until then nobody is stopped at the free share either (the same variable in `vpn-svc`): it is counted and shown, and whoever
cannot buy more does not stand before a closed door. Both services get the value at the same time.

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

Pieces 1 and 4 are done, 2, 5 and 8 are built, and what the others need of ADR 0003 is on `main`. After 7 a team pays with test
credit; the customer's part of 8 works once an installation has a key of Ping. `billing-svc` is released before
`build-gateway`. No switch makes builds free. **F** = fault test.

| | What, and files | Test |
|---|---|---|
| 1 | **Merged, #879. Close what can pay out, and the second door.** Gone from `B:`: `/v1/payouts/*`, `/v1/solana/*`, `/v1/devnet/faucet`, the daily loop, `internal/solana`, `cmd/settlement-worker` with its cron, store, Deployment and lines in the Dockerfile, the mounted key and every use of its Secret; `/v1/grid/balance` stays until 8, whose balance takes its place. Stays: `/v1/grid/build-end` until 5 (nobody pays from its rows), `session-end` (a record), subscriptions, Stripe webhook, off-ramp and tax (they pay nothing out), the Connect services. **Also stays, untouched:** the test chain (`infra/k8s/base/solana-validator`) with its Job, `gitops/`, and the Secret itself, perhaps the only copy of a key that mints test GRID. Network policy. Also `infra/k8s/{base,overlays}`, the chart, `scripts/*reroll*`, `docs/RUNBOOKS.md`. Second door: `gateway-bff` handler, `internal/server/guard.go` of `workloads-svc`, the website's workloads form and its iOS page, `docs/operator/public-api.md` | an iOS build at `/customer/workloads`, or at `workloads-svc` without the proof of `build-gateway`, is refused and reaches no Mac; a removed route: `404`; no manifest of a service names the Secret or the worker. **Done only when applied to the running system and seen there**: a merge does not do that (READ `infra/k8s/base/billing-svc/configmap.yaml:41-43`) |
| 2 | **Built. Services show who they are.** New `coordinator/shared/workload`; the website, the admin site, `gateway-bff`, `build-gateway`, `workloads-svc` and the transparency job send the token; receivers check and count, and refuse nobody | a call without it works and is counted. **F** keys unreadable: counted, calls go on; the API server away: the old keys count for an hour, as `stale` |
| 3 | **Only known callers** (table in 8), once `scripts/workload-calls.py` has ended with 0: in one day each caller has shown itself to each of its receivers, and nothing else was counted. That no bad call was counted is not enough, for a caller may have been silent. `stale` is let in. A receiver is ready only when it has read the keys, and never when its `IOGRID_WORKLOAD_ACCOUNTS` gives two callers one account: it takes that account for neither, so both would be refused. A rollout then stops at its first new pod, and the old ones go on. A call between these services that is not in the table yet gets its row first. The static token between `build-gateway` and `workloads-svc` goes | wrong audience, account or issuer, expired: refused; a caller or a role that the table does not list: refused; a new pod refuses no good call; two callers with one account: the new pod never gets ready, the old one answers. **F** keys unreadable: refused, not open |
| 4 | **Done. Ledger and holds.** Migration, new `B:internal/ledger`: reserve, close, "is the hold good", limits, grant, refund, freeze with a form in `admin/`; the alarms, on its first page and by mail | 50 at once for credit of 10: exactly 10; close twice, before reserve, with other numbers; a late reserve after a "no"; refund twice, and on an open hold; one grant sent twice, and with another amount; USD refused by the database; random steps keep every sum. An alarm stays until it is closed, also when no mail can be sent. **F** killed before and after the commit, then repeated: one entry |
| 5 | **Built. The saga**, still with the keys from the settings. `G:internal/builds`, `G:internal/store`, new `G:internal/credit`; `gridsettle`, the wallet lookups and `/v1/grid/build-end` go. The usage event keeps the minutes only, without the Mac's id and without a cost: today the owner's page adds it up as "Pending payout" (READ `B:internal/store/earnings.go:138-187`) and the usage page shows it as "Cost". The usage page shows minutes, the charge stands on the billing page | each row of the tables in 4 and 5, among them slow results, a lost connection, a Mac silent just before its time is over, a Mac that never begins; frozen while it waits: never handed out; after a charged build the page of the Mac's owner is unchanged. **F** `billing-svc` stopped at submission, hand-over and end; `build-gateway` killed after each step |
| 6 | **Built: customers' keys work for builds**, with the scope `builds` and a limit of GRID per key; the keys in the settings stay beside them. As it was planned: Migration, `proto/iogrid/billing/v1/api_keys.proto`, `B:internal/server/api_keys.go` (mark, id and maker of the key are missing), `gateway-bff` (owner or admin for the mark), `web/src/app/customer/api-keys`, `G:internal/auth`, `docs/operator/public-api.md`, the statement for a restore in `docs/RUNBOOKS.md`; keys in settings go | a marked key orders a build; revoked: its waiting builds never start; a key from before the release, a `vpn:` key and the number of a VPN account: `403`; a member without the role: no marked key, but a VPN key as before; the statement revokes marked keys only. **F** `billing-svc` stopped: log and cancelling work, an unknown key gets `503` |
| 7 | **The customer's side.** `cmd/iogrid`, `.github/actions/ios-build`, the how-to, daily check and report | exit code 126 with a clear text; four jobs with credit for three: the fourth waits and runs; a changed balance raises the alarm |
| 8 | **Money for credit.** Built. *The operator's part:* migration, `B:internal/ledger/operator.go`, `gateway-bff`, the page in `admin/`: money from our wallet, and credit that is taken back. *Through Ping:* New `B:internal/ping`, its token and secret as mounted files; `B:internal/ledger/topup.go` with the migration; webhook path in `gateway-bff`, `scripts/check-public-routes.py`, the page, the operator's page, daily comparison | *Operator:* one transaction written down by many at once: one entry; booked by twenty at once into two workspaces: once; booked and sent back at the same moment: one of both; no more taken back than was given; below zero no build is accepted; random steps with cut connections: the balance is the sum of the entries. **F** killed before and after the commit, then repeated: once. *Ping,* against a stand-in of our own. Wrong signature, of another key or to another shop with the same key, old time, other amount, not confirmed by Ping, a test payment where that is not allowed, a restricted payer: no credit; did not work and paid afterwards: one payment, credit once; back with the id of somebody else's order: nothing is shown and nobody is asked; a payer who is checked, then clear: credit once; checked, then restricted: none; twice, late, double: once per receipt, also when two operators book one whose order is lost; one transaction in two payments at the same moment: once; another wallet: cancelled; an order without an answer, repeated: one payment; a key replaced in between, ours or Ping's; wrong events without end: one question for the keys a minute; given back after it was credit and spent: taken back once, below zero, with an alarm; failed and given back again: an alarm for each; approved and long over: never "expired"; corrected, gone or not found after it was credit: it stays, with an alarm; orders that Ping does not know any more: each repeated once, and no credit twice; two replicas and a thousand messages: one pace; thousands of small transfers: one line, and the next buyer's receipt on the first page; another shop while payments are open: both are asked; a file with something else in it: nothing sold, an alarm; random steps with cut connections: the balance is the sum of the entries. **F** event never sent: the comparison credits; killed before the commit: Ping's next try credits |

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
