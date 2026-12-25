# payout-svc

Sends the owners of Macs what they earned, in test GRID on the Solana test network. Why it is a
service of its own, and every rule it keeps: [ADR 0009](../../../docs/adr/0009-providers-earn.md).
How to switch it on, and what to do about each alarm:
[`docs/RUNBOOKS.md`, section 10](../../../docs/RUNBOOKS.md#10-paying-the-owners-of-macs).

It holds the key of the paying wallet, and nobody can call it: its only paths are `/healthz`,
`/readyz` and `/metrics`. Once a minute it asks the ledger of `billing-svc` which payouts are
approved, checks each one again by itself, and sends one transfer for it. Its login for the database
can approve nothing and change no earning, no wallet and no limit
(`billing-svc/internal/store/grant_payouts.sql`).

| Package | What it does |
|---|---|
| `internal/chain` | the few questions to a node, the one transaction it can write, and its signature |
| `internal/payer` | the worker: `payer.go` one round, `sound.go` what must be true before anything is signed, `approval.go` the approval, checked again, `attempt.go` one payout from the first signature to its end |
| `internal/fakechain` | the chain of the tests: it can lose answers, forget its past, stand still and be another chain |
| `internal/config` | the settings, listed at the top of `cmd/payout-svc/main.go` |

## One transfer, whatever is lost

1. The signed bytes are in the database **before** they are sent. After a crash or a lost answer the
   same bytes go out again, and the chain takes a signature once.
2. A second transaction is signed only when the first can never count any more: its last block is
   final, and a node that has every block since then did not see it, twice, a minute apart.
3. One worker holds a lock in the database, and the database itself allows one open attempt for each
   payout and one that is paid.
4. After a restore the books may know less than the chain. So before anything is signed, every
   transaction of the paying wallet is held against the books, and one that is not in them stops all
   payouts. A worker that starts waits until whatever was signed before it is final or dead: 300
   blocks, counted from a final block that was made after its start.
5. The newest attempt that a worker has seen also stays in its memory. When the books do not have it
   any more, they were taken back while it worked: it stops, with an alarm, until it is started again.

`TestPaidOnceWhereverItEnds` cuts the worker at every step and lets a new one go on.

## The node

`SOLANA_RPC_URL` must be a node that keeps its past: it has to reach back over the longest time in
which this service did not run, and answer `getSignaturesForAddress`, `getFirstAvailableBlock`,
`minimumLedgerSlot` and `getBlockTime`. When it does not reach back far enough, nothing is sent and
an alarm says so. The address may hold a key: no log and no error names it.

## Tests

The tests of `internal/payer` need PostgreSQL (`DATABASE_URL`) and the tag `integration`;
`scripts/go-integration.sh` runs them with those of every other service. The chain is the stand-in
of `internal/fakechain`. `TestARealNode` asks a real node of the test network the questions of a
round, and sends nothing. It runs by hand:

```bash
SOLANA_REAL_NODE=https://api.devnet.solana.com SOLANA_REAL_TOKEN=<the token> go test -run TestARealNode -v ./internal/chain/
```
