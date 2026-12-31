# ADR 0009 — Providers earn: a share of every charged build, paid by a service that can do nothing else

Date: 2026-12-26. Builds on [ADR 0004](./0004-paying-for-builds.md) and takes the place of its part on payouts ("Before payouts are switched on: a record of its own").
Everything else of ADR 0004 stays: credit, holds, prices, refunds, alarms.

**One thing only:** what the owner of a Mac earns from a build that a customer paid for, and how it gets into his wallet **on Solana's test network**. No real money: "Before real money"
lists what is missing for that.

**Marks.** READ = in our code on `main` at 26791822, on 26 December 2026. INFERRED = concluded. ASSUMED = a number that we chose and that nobody has measured.

## Context

| Fact | |
|---|---|
| Nothing pays today. The old payouts were taken out because any caller in the cluster could start one and the pod of `billing-svc` held the key | READ #879 |
| The provider's page adds US cents to GRID and counts a build twice: once from `usage_event`, once from `grid_build_settlement` | READ `store/earnings.go` |
| A closed hold keeps the build, its price, the minutes charged and the Mac, not the owner of the Mac | READ `internal/ledger`, `credit_hold` |
| The share is 85 % in the code, in the token's own description and in the service's README. An older paper says 98 % after a burn of 2 % | READ `session_meter.go`, `solana/grid/README.md`, `docs/whitepaper.md` |
| The customer signs in with a wallet by a signed text that says "sign in"; a person may have several such wallets, and a second table holds the wallet that he buys with | READ `identity-svc`: `siws.go`, migration 0006 |
| A second sign-in within five minutes ("step-up") exists as a token of `identity-svc` | READ `identity-svc`, `DELETE /api/v1/me` (which [ADR 0016](./0016-a-team-and-leaving.md) has replaced) |
| All credit that exists was given away by an operator: the ledger knows no purchase | READ migration 0011, kinds of `credit_entry` |

## Decision

### 1. The fact: a charged build is closed

An earning is written **in the same transaction as the close of a hold** with at least one charged minute, one row for one build (`earning`, its key is the build). A phone that stays open is charged slice by slice, and
each slice is a part of the build with a row of its own: [section 10](#10-a-phone-that-runs-for-days-an-earning-for-every-slice). Whoever cannot charge
cannot earn: no route and no function writes an earning alone. A Mac's own report never makes one; the minutes are those that `build-gateway` measured and the customer paid for.

`close` gets two facts more from `build-gateway`: **who owns the Mac at the end of the build**, and **who ordered the build**. The row keeps both, the Mac, the minutes, the charge, the share
and the day from which it can be paid. A repeated close with the same numbers may add a missing owner or orderer once; it never changes one that is known (alarm, as for other numbers). An earning without
both is recorded, raises an alarm for the Mac and is never payable until they are known.

*Patterns:* one bounded context for money (the ledger), one local transaction instead of an event between two services (CP, no saga), idempotency by natural key.
*Rejected:* an earning from the metering events (that is how a build was counted twice). A nightly job that derives earnings from closed holds (a second truth that can differ, and a refund could
fall in between). Asking `providers-svc` for the owner when a payout is made (a Mac that changed hands would pay the wrong person).

### 2. The share: 85 %

**85 % of the charge, rounded down to 0.000000001 GRID; the rest is ours.** The share stands in every row, and the database refuses a row whose amount is not exactly that share of its charge: so every charge
is split in two without a remainder, which is the double entry that ADR 0004 asks for.
A new share is a new decision and counts for builds closed after it. The 98 % and the vesting of the older paper are not in force.

Amounts are GRID of one network (`network`, today only `devnet`). They are never added to dollars or to GRID of another network, and nothing earned on a test network ever becomes real money.

*Rejected:* a stored balance per owner (a second truth to keep in step; a payout names whole builds, or whole parts of them, so the sum over these is the balance).

### 3. Which builds earn

| Build | Earns |
|---|---|
| Charged, on somebody else's Mac | 85 % |
| Paid with test credit that an operator gave away | **85 %, on the test network.** All credit there is given away; without this rule nobody could see the flow work |
| Ordered by the owner of the Mac himself | 0. The row is kept with 0, so his page can say why. ADR 0004 would have paid him 85 of his own 100: that pays for nothing, and it makes a circle in which one person turns given credit into tokens |
| Not charged: our fault, cancelled in the queue, a proof build | no row |
| The 39 trial rows and the sessions of the VPN from before the ledger | never paid, and no longer added to any figure |

**With real money** given credit must not earn from the same pot: it would be a machine that turns presents into cash. Then the ledger keeps bought and given credit apart, spends the given first, and only the bought
part makes an earning that can be paid.

### 4. When it can be paid

An earning is **earned** at the close and **payable** 7 days later (`IOGRID_EARNING_AGE`). On the test network it is 10 minutes: a token without value needs no week, and who tries the whole way wants to see its end. The time is written into the row at the close: a
changed setting never moves an earning that exists. It is there for a refund and for finding a false Mac. The pages say the moment that stands in the row, never a number of hours.

| What happens | Before the payout | In a payout, paid, or in the balance ([section 11](#11-earnings-go-into-the-balance)) |
|---|---|---|
| **Refund** of the build | the exact reverse: the customer gets his credit, the earning is taken back whole, both in one transaction. The database takes it back as part of the entry of the refund, so a version of `billing-svc` that knows no earnings, during a roll-out or after a return to it, does the same | **refused** (`already_paid_out`), by the database for every version. An operator who still wants to help the customer gives him credit; that costs us, not the owner. A phone of which only some parts are in a payout: the other parts are taken back ([section 10](#10-a-phone-that-runs-for-days-an-earning-for-every-slice)) |
| **Freeze** of the customer's workspace | its earnings stay earned but are not payable until the freeze ends | nothing is taken back |
| **Stop** of the owner by an operator (with a reason, kept for ever) | he goes on earning, nothing is payable, no payout is made | a payout that was not signed yet is withdrawn and its builds are earned again; a signed one runs to its end |

*Rejected:* taking money back out of later earnings after a refund (a debt of a person who may never come back; and a customer could take money from a provider at any time). Payable at once (a refund on the next day would always be our loss).

### 5. The wallet

1. **One table with the time**, `payout_wallet` in the ledger's database: a row for every wallet ever set, never changed. The two tables of `identity-svc` go on serving sign-in and buying, and are **never** a
   destination of a payout.
2. **Proof:** the wallet signs a text that says what it is for: *pay the earnings of this account to this wallet*, with our site, the address, the account, the network and a number that is good once and for five minutes. A signature for signing in does
   not fit, and one for this does not sign anybody in; one that another site got from him is worth nothing here, and ours nothing there. So nobody can enter a wallet that he does not hold, or a typing mistake. The few addresses for which anybody can make a
   signature (the points of small order) are no wallets.
   The site is the host of `WEB_BASE_URL`. When it changes, the owners sign once more: until then the payer takes their old signature for none.
3. **Consent:** a sign-in with a code or a link by mail that is not older than five minutes, looked at when the number is asked for. One with Google, Apple or an organization does not count: it asks nothing of whoever sits at a browser that is signed in there. Deleting an account asks for the "step-up" token of `identity-svc`; the website has none in its session, so
   the website tells `gateway-bff` when the person signed in (as it tells who he is, believed only with the service token), and either of the two is enough. An undo asks for no second sign-in: it can only lead back to a wallet
   that stood its wait.
4. **Waiting:** a new wallet can be used 7 days after it was set (`IOGRID_WALLET_WAIT`; on the test network 10 minutes), **also the first one**: an account with earnings and no wallet is what a thief of a login looks for. During the wait
   **nothing** is paid, not to the old wallet either, because the old one may be the stolen one. The change is mailed; "Undo" on the page brings the wallet before it back at once. A new wallet set while another one waits
   takes its place and waits from the start; the undo then still leads to the last wallet that stood its wait, never to one that did not.
5. One wallet may not serve two accounts: the first account that proves it keeps it for good, also after it has another one.
6. The payer reads the signature of the wallet again before it pays, with the same code (`coordinator/shared/payoutwallet`): a row that somebody wrote into the table is no wallet.

*Rejected:* the wallet of the sign-in as destination (a person never said that he wants his money there, and that text never said it). A link in the mail that undoes the change (a secret in a mail; the page behind the login does the same). An address typed in without proof.

#### 5.1 A wallet that is connected with Ping

Whoever has Ping connects its wallet without an extension of a browser, an owner on the page of what he earned and a customer on the page of his balance. It is **the same wallet in the same table**: the same wait, mail and undo, one wallet for
one account, and the payer reads its signature again. Nobody needs one: tokens are kept here without it.

1. **The ask.** The page gets 32 random characters, tied to the login, good for 10 minutes and for one wallet. They stand in a link that opens Ping: a button on a phone, a code to scan on a computer. The page also gets an **id** that
   never stands in the link. A new ask ends the one before it. Asking needs a sign-in not older than five minutes, as in point 3 above.
2. **The proof** comes from Ping to `POST /api/v1/wallet-proofs`, without a login: `ask`, `network`, `address`, `message`, `signature`. The ledger looks in this order: is the ask ours, young enough by our clock and without another wallet; is the
   message, letter for letter, the text that we make from address, ask, our own site and the two times in it ("Sign In With Solana"; the clock of a phone can be wrong, so the times are not judged); is the signature good for this address. One row lock
   holds the look and the writing together. The answers: 200, also for the same wallet again · 404 unknown · 410 too old · 409 another wallet was first · 400 no proof. It is always our own answer, never a redirect.
3. **The yes.** Now the wallet is *proven, not connected*. Whoever sees a code on a screen can answer it with a wallet of his own, and the money would go to him. So the browser that made the ask, still signed in, shows the first four and the last four
   characters, which the person finds in Ping too, and asks (a wallet with the same last four alone is soon made). "No, this is not my wallet" throws the ask away. Only the login with the id can say yes, within 10 minutes. Without the yes nothing goes into the table of the wallets, and what was proven is deleted after an hour.
4. **Never a sign-in.** The proof opens no account and no session: else somebody could send a person a code from his own browser, and that person would be in it.
5. **Disconnect** ends a wallet, any wallet, at once and also while it waits. None comes back in its place. A payout that is not signed yet comes back to the owner; one that is signed runs to its end.
6. The signed message is kept beside the wallet (`payout_wallet_message`), because its two times cannot be made again. The payer checks a wallet with a message by that text and every other one by the text of point 2 above.

To the same wallet a customer can send GRID from his balance: a payout without builds ([ADR 0004, section 9](./0004-paying-for-builds.md#9-sending-to-a-wallet)).
The limits per person and day count both together, one payout of a person is on its way at a time, and a send does not move the rhythm of the earnings.

The part of the link before its `?` is the setting `IOGRID_PING_CONNECT`. Without it the pages do not speak of Ping; what is connected stays, and can be disconnected.

*Patterns:* challenge and response; confirmation in the browser that began it, against a wallet that somebody else puts in its place; the first writer wins under a row lock; a public route that is limited by caller and by ask.
*Rejected:* to connect on the proof alone (point 3). The ask as the only secret of the page: it is on the screen and in the camera of whoever stands behind. A list of connected wallets at Ping (two truths). A second table for wallets of customers (two waits, two undos, and the
payer would have to know both).

*Known limit:* a wallet serves one account for good (point 5 of section 5), here too. Whoever answers a code that is not from his own page sends nothing and loses nothing, but once the one who made it says yes, that wallet cannot be connected to his own account any more.

### 6. The payout

| | |
|---|---|
| Rhythm | by itself, `IOGRID_PAYOUT_EVERY` after the last one of the same owner: 24 hours, on the test network 10 minutes. Never two open ones of an owner at a time: a rule of the database. No button and no route: what does not exist cannot be called |
| What keeps a build from being paid twice | not the rhythm: a build is in one payout at a time (a unique index), and a payout has one signed transfer at a time (section 8) |
| What is in it | whole builds, or whole parts of a phone, of one owner, the oldest first |
| Smallest payout | 10 GRID, about 24 paid minutes; on the test network 1 GRID, 3 paid minutes. Less waits. One exception: when the next build would not fit into the limit of a whole day together with the little that is there, the little goes out alone, else both would wait for ever |
| After one that came back | the wait doubles with each one to the same wallet, up to a day: a wallet that cannot take the token must not eat the fees |
| Limit | **5,000 GRID for an owner and a day, 50,000 GRID for all together and a day** (ASSUMED). It must never hold back what one Mac honestly earns: with two machines that work all day it earns 2 × 1,440 minutes × 0.5 GRID × 85 % = 1,224 GRID, so the limit is about four such Macs of one owner. The rest waits for the next day; the limit for all raises an alarm. A build or a part whose share alone is above the limit of an owner is left out, holds up no other, and raises an alarm: somebody refunds it or raises the limit |
| Which day | the one on which the transfer is **signed**, for both services: a payout that was approved before midnight and goes out after it counts on the new day, and one that is approved and not signed counts on each day until it is |
| An owner who gets nothing | once a day an alarm, when an owner had enough to be paid and a wallet that could be paid to for longer than the rhythm and a day, and got no payout |
| Kept by | the ledger when it makes a payout, **and again by the paying service from its own settings** before it signs. The lower one counts |

A payout is a row `owner_payout` with its builds in `owner_payout_item`, written in one transaction. That row is the approval and the queue in one (transactional outbox, read by its only consumer). A build is in at most one payout that has not come back: a unique index.

*Rejected:* a count of `payout-svc` by the day of the approval (that day is written by the ledger: whoever took it over could spread forged payouts over days, and this limit is there against him). A payout for every build (a fee and an account to open for 4 GRID). A button "Pay me now" (a route that moves money, for nothing that a short rhythm does not give). A fixed hour or day for payouts, and one payout for an owner and a day as the rule against paying twice (it held up who tries it, and the build and the signed transfer hold without it).

### 7. The paying service: `payout-svc`

One small Go service that turns approved payouts into transfers. It alone holds the key.

- **Reachable by nobody:** no route but the two for health; a network policy that lets nobody in but the kubelet, and out only to the database, the nodes of the chain and DNS.
- **Its own database login** (`payout_user`): it reads payouts, items, earnings and wallets, and writes its own table `payout_attempt` and alarms. It can neither make a payout nor raise an amount nor change a wallet. `billing-svc` runs the migrations and gives these rights.
- **Its own key**, in a Secret that only this pod mounts, as a file. The wallet holds what a few days need, filled by hand. **It cannot mint:** at the start and every hour the service reads the token and stops when its own key stands
  anywhere in it: as the authority to mint, to freeze, or in one of its extensions.
- **It checks the approval itself:** the amount is the sum of the builds; every build is this owner's, charged, 85 %, not taken back and old enough; the wallet is the owner's, signed by it (it verifies the signature again) and past its wait. The database checks the same things once more
  when an attempt is written. So a false row in `owner_payout` alone moves nothing.
- **One network:** the hash of the first block is in its settings and checked before every signature; the one of Solana's main network is refused in the code.

*Patterns:* least privilege per workload, separation of duties (who approves cannot send, who sends cannot approve), pull instead of push. *Rejected:* a route in `billing-svc` or in this service that starts a transfer (that was #879's reason). A call from this service to `billing-svc` for the
approvals (one more thing that can be reached, and "write before you send" would need a second store). A multi-signature wallet now (right for real money, theatre for test tokens).

**What a transfer costs, and who pays.** A wallet that never held GRID has no token account for it. Our wallet opens that account and pays its rent (about 0.002 SOL), in the same transaction as the transfer, so there is still one signature and
nothing half done. The rent belongs to the owner of the account: he gets it when he closes it. So that nobody earns by opening and closing:

- for one wallet we pay the rent **once, ever** (a unique index of the database), and for one owner at most once in 30 days (ASSUMED), however many wallets he sets. If his wallet has no account and we do not pay again, the payout comes back with that reason, and his page says that he has to open the account himself;
- fees and rent of all payouts together may take 0.1 SOL in a day (ASSUMED). Above that the payouts wait for the next day, with an alarm;
- the service looks at its SOL and its GRID every hour and before each signature, and raises an alarm while there is still enough for 50 new accounts and three days of payouts. Too little for this one transfer: the payout **waits**, nothing is signed, nothing comes back.

*Rejected:* asking the provider to open the account first (he would need SOL and a tool, and his first payout would fail). A second transaction that opens the account before the transfer (one more thing that can be lost half way).

### 8. Exactly one transfer

The chain knows no "once". So: **at least once, with a message that the chain itself takes only once.**

1. **Write before you send.** The service signs the transfer, and stores the signed bytes, the signature and the last block in which they can count, *before* it sends them. Lost anywhere after that, the same bytes are sent again: the same signature can never pay twice.
2. **Look before you sign again.** A second attempt is allowed only when the first can never count: the chain's *final* height is past its last block, **and** a node that still has all blocks since the first attempt does not know the signature, **and** two looks at least a minute apart say so. A node that is more than ten minutes behind, or behind what another node has shown us, is refused. A node that does not know
   its past, or that is another chain, is no witness: the payout waits, and an alarm is raised after an hour.
3. **The database keeps the rule**, not the programmer: one open attempt for a payout (unique index), none after a paid one, none for a withdrawn one.
4. **One worker at a time** by a lock of the database. That saves work; the rule does not hang on it: two workers that both wake up end at the unique index. A new worker waits for 300 blocks, twice the life of a transaction, before its first signature: whatever the one before it sent last is final or dead by then. It counts them from the first final block that was *made* after its start, because the node may be behind.
5. **Paid** is a payout whose transfer is final on the chain. One that the chain refuses (the wallet cannot take the token), three times, comes back: its builds are payable again, once, and the owner is told on his page.

*Rejected:* our own number inside the transfer and a search for it (nodes do not have to answer such a search). Sending through several nodes with a new signature each (#856: paid twice). A nonce account (one more thing to hold and to lose; the last block does it).

### 9. After a restore of the database

The ledger goes back, the chain does not. A payout that was sent after the copy is gone from the ledger, and its builds look payable. So the service keeps the wallet's own history against its attempts: **every transfer out of the wallet that no attempt names stops all payouts** and raises an alarm, before anything is signed.
It looks before every round that signs and at least every hour, from its last look on, with the hour before read twice, and it signs nothing when the node does not reach back so far. The time of a look is the time of the last final block that it saw, never the clock of our own: a clock that was ahead for a while would hide what the wallet did in that time. An operator enters what the chain shows as paid; then it goes on ([RUNBOOKS, section 10](../RUNBOOKS.md#10-paying-the-owners-of-macs)).

A restore while the service works is the worse case: between two of its rounds a payout that it has just signed is open again. So it keeps its newest attempt in its memory, outside of the database, and looks for it at the start of each round and in the very statement that writes the next attempt. Not there: nothing goes out until a person starts it again. Started again it knows nothing, waits for the 300 blocks of section 8, and finds what is missing in the wallet's history.

**A transaction that nobody can read.** Anyone can send something to the wallet, also in a form that our node does not give out. The service cannot tell whether our key signed it, so it signs nothing, and the alarm names the transaction. A person looks it up in the explorer and enters it with one line; the payouts go on. *Rejected:* to pass over it (a payout that the books lost could hide there), and to trust the list of names that some nodes give in its place (they are not signed for).

*Rejected:* a counter of our own in a file or in the cluster. It is one more store to keep and to restore, and after a start the history of the wallet says the same and nobody can take it back.

### 10. A phone that runs for days: an earning for every slice

A simulator or emulator that a customer keeps open is charged while it runs: every slice of 10 minutes is taken from his credit when the next one is reserved ([ADR 0004](./0004-paying-for-builds.md)). A phone may stay for weeks, or for good.
An owner who is paid at its end would wait for weeks, or for ever. So:

**Each charged slice is a part of the build, and each part is an earning of its own**, written in the same transaction as the renewal of the hold. Part 1, 2, 3 … are the slices, part 0 is what the close charges: the whole of a build, or the rest of a phone after its last slice. Everything
that this record says of a build holds for a part: its own minutes and charge, 85 %, the moment from which it can be paid, one payout at a time (the unique index is now on build **and** part). A phone of 40 days is paid out like many small builds, on the test network every few minutes.

- **What is charged** is what `build-gateway` measured from the start until the last sign of life of the Mac, in full minutes, less what was charged before. So the owner earns nothing for the time in which his Mac was silent. The number only grows: a renewal that is repeated, comes late or says less charges nothing and earns nothing. Never more than what was reserved, so the customer's credit covers every part, and a payout is always covered by a charge.
- **A phone counts from its first picture until somebody ends it,** for the bill of the customer and for the earning alike: the 85 % are always taken from the minutes that the customer
  pays. While the machine starts, a minute for Android and two for an iPhone, and while it stops, nobody pays and nobody earns ([ADR 0004](./0004-paying-for-builds.md), section 4).
- **Time without a line** to the phone is not charged, and so not earned, as far as it is free ([ADR 0004](./0004-paying-for-builds.md), section 4). `build-gateway` leaves it out of the minutes that it sends with a slice, and says it at the close as `idle_seconds`. A gap of which it hears only after a slice has charged it stays charged.
- **Two prices** ([ADR 0004](./0004-paying-for-builds.md), section 5): of a phone of "My phones" the first 20 minutes of its day cost the customer 0.5 GRID each and all others 0.01 GRID. A part knows how many of its minutes were low, and
  its owner has 85 % of what exactly these minutes cost: 0.425 GRID for one, 0.0085 GRID for the other. A phone that is open all day earns 20.57 GRID a day. Our share is the rest of each part, so both together are the charge to the last digit.
  A part of 5 low minutes earns 0.0425 GRID. The smallest payout is for all that is due to an owner together and not for a part, so small parts wait until they are enough, and none is lost. What is saved in a phone lies with us, so its price is ours.
- **Whose Mac:** the first charged slice fixes the Mac. A slice or a close that names another one charges nothing more and raises an alarm. Its owner is asked for once for each phone, at the first slice, and kept: when the Mac changes hands while the phone runs, the whole phone belongs to him who owned it then, and the next phone to the new one.
- **The close** charges the rest, with the last started minute. One that says less than the slices did takes nothing back, and one that says nothing keeps what they charged.
- **A refund treats every part like a small build of its own.** Parts that are in no payout come back: the customer gets their charge as credit, the owner loses them. A part that is in a payout or paid stays with the owner and stays charged; if an operator wants to give the customer that as well, he gives him credit, **and we bear it**.
  On the test network that is everything older than about 20 minutes, with the settings of real money everything older than a week. When every part is in a payout, the refund is refused, as for a build. A phone that still runs is closed first, with what its slices charged. One refund for a build, as before.
- **His page shows one line for a phone**, "Still running", that grows, and says how much of it is paid. In the last minutes of a phone's day it may show up to 5 GRID too much for a moment: minutes of the next day are
  held by then, and the line takes the held ones at the full price first. What is booked is right. The payouts name the phone once with the minutes that are in each.

*Patterns:* a prepaid quota that is renewed (RFC 8506); settlement by the piece; idempotency by a natural key (build, part) and by a count that only grows; still one local transaction and one bounded context.
*Rejected:* **one row that grows** (an earning that is in a payout must never change, and a row can be in one payout only). **A hold for every slice** (one phone would be a thousand builds for the customer, for the limits and for the refund). **Paying from the clock of the Mac or from its reports** (section 1).
**All or nothing for a refund** (after 20 minutes nobody could give back the last hour of a phone that hung). **Taking paid parts back from later ones** (section 4: a provider must not owe because a customer complains).

A Mac with two phones that never stop writes about 105,000 rows in a year. They are added up for the page; nothing is thrown away.

### 11. Earnings go into the balance

Whoever lends a Mac and also uses phones has one sum, not two: what his Mac earned pays for his phones and builds. So an earning that is payable goes by itself into the balance of the first workspace that he owns, usually within a minute. From there he spends it, or sends it to a wallet of his own ([ADR 0004, section 7](./0004-paying-for-builds.md#7-filling-the-balance)). There is no smallest amount and no transaction on the chain.

| Question | Answer |
|---|---|
| Whose earnings | those of everybody who has no wallet for them. Whoever had one when migration 0023 ran keeps the payout of section 6 until he chooses the balance (`PUT /api/v1/provide/earnings/choice`: `balance` or `wallet`). `earning_choice` keeps every choice; the newest one counts. Whoever signs on the page Earnings that he wants to be paid to a wallet has chosen `wallet` with it. A wallet that is connected through Ping changes no choice: it may be there only to send to |
| Who takes them out | only the owner of the workspace sends from its balance ([ADR 0004](./0004-paying-for-builds.md)). An admin spends them on phones and builds, as he spends what was bought |
| A workspace that is deleted | its balance goes with it, also what was earned. `identity-svc` does not ask the ledger yet. No page deletes a workspace, only the API does; before one can, the deletion is refused as long as there is a balance |
| Which part | the one that a payout would take: `payable`. What is held back, waits, or belongs to a frozen customer or a stopped owner stays where it is |
| Which Mac | one that ioGrid trusts with builds. The earnings of a stopped Mac, or of one whose trust was taken away or is not given again yet, stay payable, with an alarm for the operators. **The payout to a wallet does not ask this:** it is as it was, with its two alarms and the wait after a change of the wallet |
| Into which workspace | the oldest one that he owns and that is not deleted. `identity-svc` says which. When it is frozen, nothing goes in |
| How much | everything that is payable, without a limit for a day: nothing leaves our books. The limits of ADR 0004 hold when he sends it away |
| A refund after that | as after a payout: refused (`already_paid_out`), and a phone gives back only the parts that are not credited |

**How it is written.** *Pattern:* one local transaction with a key against doubles; no saga and no outbox, because every row lies in the database `billing`. A credit is a payout to the wallet `balance` that is paid from its first moment:

- a row in `owner_payout` with `paid_at` and without a signature, with its parts in `owner_payout_item`;
- a row in `earning_credit`: this payout, this workspace, this amount;
- one entry `earned` in the ledger, with the payout as its reference.

All of them or none. At the end of the transaction the database compares the three (`earning_credit_fits`) and refuses one without the others, or with another sum.

**Never twice.** One part can be held by one payout only: the unique index of section 6 over the parts that are held. It is the same for a credit and for a transfer, so the two can never both have a part, whichever version of `billing-svc` runs. Beside it, both take the lock of the owner's wallet first, then the row of the account, and the earnings last; what was read before the lock is read again behind it. Two pods, a crash in the middle and a repeated round therefore end in one credit. `payout-svc` takes only what is not paid yet, so it never sees a credit, also not in its older version.

**Who is asked, and when.** `billing-svc` asks `identity-svc` for the workspace and `providers-svc` for each Mac, before any lock, three seconds a call and twenty a round. Without an answer nothing is credited and the next round asks again; no answer about one Mac does not hold up the others. After a day an alarm says who did not answer.

*Rejected:* **a transfer to our own wallet and back** (a fee, and two ways to fail, for a sum that never leaves the house). **Credit at the end of a build, without the wait** (a refund on the same day would always be our loss). **Two sums on the page and a button** (that is what he asked us to end). **The same rule for everybody, also with a wallet** (his transfers would end without a word from him).

## STRIDE for what is new

| | Threat | Answer |
|---|---|---|
| **S** | A Mac or a customer claims to be somebody's Mac | the owner comes from `build-gateway`, which reads it from the pairing; `close` takes no other caller |
| | A thief of a login enters his wallet | second sign-in, wait, mail, undo |
| | Another site lets an owner sign our text | the text names the site on which it may be signed, and tells him so |
| | Somebody else answers the code on an owner's screen | proven is not connected: the page that made the code shows the first four and the last four characters and asks (5.1) |
| | Proofs are sent in masses, or asks are guessed | 62 to the power of 32 asks, 10 minutes; 60 proofs for a caller in 10 minutes and 10 for an ask in a minute; 4 KB at most |
| **T** | A row in `owner_payout` is forged by whoever takes over `billing-svc` | what it can take is limited: the paying service checks builds, wallet signature and its own limits. Whole false builds it can still invent, up to the limit of a day: "Before real money" |
| | An earning is raised or moved to another owner | immutable by trigger, the share is a check of the database |
| | A slice is sent twice, late, or with more minutes than were reserved | the minutes only grow and end at what was reserved; build and part are the key |
| | A clock that is wrong writes a look or a payout into the future | the look has the time of the chain; a payout of the future holds up no other and no alarm |
| **R** | "I never got it" | every payout shows its builds and the signature that anyone can look up |
| | "I did not stop him" | a stop, a refund and a freeze keep who and why for ever |
| **I** | A provider learns who his customers are | his page shows the build's number, minutes and amount; no workspace, no name, no app |
| | An ask gets into a log, and somebody answers it from there | no log has it, nor what came with it; and the yes shows whose wallet it is |
| | The key leaks | one pod, one file, no shell, no way in; a wallet with a few days in it; never in a log |
| **D** | Many small payouts eat the fees; a node lies or is silent | the smallest payout; no answer means wait, never pay again |
| | An owner closes his token account after every payout and keeps the rent, or sets a new wallet each time | rent once for a wallet, once in 30 days for an owner, a limit of the day for all |
| | A stranger sends the wallet a transaction that cannot be read | the payouts wait, the alarm names it, one line of an operator passes it |
| | The wallet that sends has no SOL left | an alarm while there is still enough for 50 accounts; then the payouts wait |
| **E** | The paying service is taken over | it can send what its wallet holds, and nothing else: no mint, no ledger, no other secret |

## What the provider sees

His page says earned, payable (with the moment), on its way and paid, and the builds of each. Every payout stands there with its day, amount, wallet, builds and, once it is sent for good, **its transaction with a link to the public explorer of the test network**. A phone that still runs is one line that grows, not one for every slice. For the page is the only place where he can be sure to see it:
a wallet app may receive the test token and neither list it nor send it on, and the page says so in one sentence.

### One wallet with what he has bought

An owner is often a customer too, and asks where all of his tokens are. So **one number** stands in the bar of every signed-in page, on Home and on the page of the balance (`/balance`): the balance of the workspace, with what he has earned in it. What is earned and not in it yet, `waiting` and `payable`, stands apart as "on its way". Under the number stand the two parts, bought and earned. An older `billing-svc` puts nothing earned into the balance: then it is counted on top.

- What is held back, on its way to his wallet or paid is in no sum, and is said beside it.
- What he earned is his alone. It is added in the first workspace that he owns (`own` in the website's list of workspaces) and in no other one.
- When one of the two answers does not come there is no sum: the page says which part is missing.
- `GET /v1/earnings/{owner}` has the field **`in_balance`**: the part of that workspace's balance that he has earned. What is in it is in none of the other sums, so nothing is counted twice. The page says that earned tokens pay for phones and builds when that field is there and `goes_to` is not `wallet`. So it is right with an older `billing-svc` too, and for an owner whose earnings go to his own wallet.
- Whoever has a wallet of his own finds the choice there, as one button: "Use what I earn for phones and builds", or "Pay out what I earn next to my own wallet".

The reading, the sum and the failures are in one file, `web/src/lib/wallet.tsx`. Every page takes the sum and its two parts from `sumOf` there: while a phone or a build runs, its tokens are off the balance and still in `in_balance`, so the earned part is never more than the balance.

## Books, checked every day

`billing-svc` compares and raises an alarm: the earnings of every charged and not refunded hold, one for a build and one for every slice of a phone, make its charge and its minutes, and the other way round; amount and our part make the charge; every payout is the sum of its builds; no build of a taken-back earning is in a payout; what went into a balance is the sum of its parts and came in once, in the ledger as in the payouts.

## Before real money

None of this is built, and the service refuses the main network until a new record answers it: bought and given credit apart · a proof build before a Mac's first paid one, and the question whether the owner belongs to the customer's workspace · `payout-svc` asks `build-gateway` for the builds, so that the ledger alone cannot invent one ·
a person's approval above an amount · a wallet with more than one signature · who may be paid at all (identity, countries, tax) · a price of GRID in money · the whole address of a Ping wallet, on both sides, where a person says that it is his, and a web address as the link to Ping · a way for an operator to free a wallet from the account that it belongs to ·
how long a part of a phone waits before it is paid out: on the test network it is 10 minutes (`IOGRID_EARNING_AGE`), and what an operator gives back to the customer after that is our own loss.

## Work

Each piece goes in alone. **F** = a test that breaks something and must see the rule hold.

| # | Piece | Tests |
|---|---|---|
| a | Table `earning`; written by `close`, taken back by `refund`; `owner_payout` and `owner_payout_item` as tables; reading calls; the page with earned, payable, paid and the builds of each; old figures out | one build once; repeated and different close; **F** refund against payout at the same time; own Mac; unknown owner |
| b | `payout_wallet`: number, signature, wait, undo, mail; the page | signature of the sign-in text, of another account, used twice, too late; **F** two changes at the same time |
| c | The run in the ledger that makes the payouts, `payout-svc` with its table, against a stand-in for the chain; its deployment, off | **F** lost answer, crash after every step, two workers, a node without past, another chain, a refused transfer, a restored database, an account closed after a payout, too little SOL |
| d | An earning for every slice of a phone: migration 0019, the parts in `payout-svc`, the line that grows on the page | a slice repeated, late, too large; **F** a slice against a refund, a payout against a refund of parts; the move of the table while builds are closed |
| f | The same wallet through Ping: migration 0020, `POST /api/v1/wallet-proofs`, the choice on the pages Earnings and Wallet, Disconnect | every wrong proof; **F** twenty wallets for one ask at once, the yes in two tabs, the yes of another login or browser, the answer lost, a payout to a wallet that was disconnected |
| e | From others: `build-gateway` sends owner and orderer with `close`, and with each renewal these two, the Mac and the minutes used so far | |
| g | Earnings into the balance: migration 0023, the round in the ledger, the two questions to others, the choice | a credit repeated, cut after every step, against a payout, a refund and a freeze; **F** two rounds at once, the round beside the payouts of the version before; no answer, a Mac that is not good, an owner without a workspace |

## Consequences

- For the first time a provider sees what he earned, from builds that somebody paid for, and why a build earned nothing.
- One service and one database login more. The old figures of trials disappear from the page; the rows stay as a record.
- With the strict settings of real money a provider with little work waits long for his first 10 GRID. On the test network the GRID arrives within about half an hour.
- A refund after the payout costs us. For a phone that is the greater part of it, because its owner is paid while it runs.
- `billing-svc` with migration 0019 goes in first, then `payout-svc`, then `build-gateway` with the new fields. Until the last one a phone earns at its end, as before.
- With section 11 `identity-svc` and `providers-svc` go in first, then `billing-svc` with migration 0023, then `gateway-bff` and the website. Until the first two are there the earnings wait. The version of `billing-svc` before knows no choice: while it runs, it sends what is payable to everybody who has a wallet.
- `billing-svc` with migration 0020 goes in first, then `payout-svc`, then `gateway-bff` and the website. A `payout-svc` from before does not know the text of Ping: it raises "its owner did not sign for the wallet" and lets that payout wait.

**Status:** Accepted
