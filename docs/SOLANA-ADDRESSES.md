# $GRID Solana Addresses

Canonical registry of on-chain addresses for the `$GRID` SPL token. Refs
[iogrid/iogrid#595](https://github.com/iogrid/iogrid/issues/595) (Track 5 /
EPIC [#581](https://github.com/iogrid/iogrid/issues/581)).

> **Source of truth.** When any of these change, edit THIS file in the same
> commit as the code/env that consumes them. No service holds a key for these
> addresses. `payout-svc` pays the owners of Macs from a wallet of its own, which has
> no right over the token, and it is off ([RUNBOOKS §10](./RUNBOOKS.md#10-paying-the-owners-of-macs)).
> It reads `GRID_TOKEN_MINT_ADDRESS`; `vpn-svc` reads it too, when it is set, to check
> a customer's balance, and `billing-svc` reads it with `IOGRID_GRID_WALLET` to check
> money that came to our wallet ([RUNBOOKS §8.1](./RUNBOOKS.md#81-money-that-came-to-our-wallet)).

## Devnet (active for staging)

| Field | Value | Status |
|---|---|---|
| Cluster | `devnet` | active |
| RPC | `https://api.devnet.solana.com` (or Helius free tier via `SOLANA_RPC_URL`) | |
| Mint address (`GRID_TOKEN_MINT_ADDRESS`) | `BaQvWwb1wUGvWJXPEUbLEwPeeYMd4sKvp2S7obzTWorR` | **DEPLOYED 2026-06-03** (#629) |
| Token program | `TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb` (**Token-2022**, matches canonical TOKENOMICS spec) | |
| Decimals | `9` | verified `spl-token display` |
| Initial supply | `1_000_000` $GRID test supply (`1e15` atomic) — devnet test float, NOT the 1B cap | |
| Mint authority | devnet treasury `8EaS5sf4dT7SzEFNYKC1PD5C3PcKhPnEnHCYjSZ1hcpb` | retained for re-mint on devnet |
| Freeze authority | `null` | non-negotiable — verified `(not set)` |
| Treasury pubkey | `8EaS5sf4dT7SzEFNYKC1PD5C3PcKhPnEnHCYjSZ1hcpb` | |
| Treasury ATA | `4u9JDrLVBkBL2vLx691egahEDrzNMaQxNZ6B3M334dM3` | 1,000,000 $GRID balance |
| Metadata PDA | _from Metaplex `findMetadataPda(mint)`_ | pending first deploy |
| Metadata URI | `https://iogrid.org/grid-token.json` | static |

To populate the rows above, run:

```bash
cd solana/grid && ./seed-treasury.sh devnet
```

then commit the printed `mint_address`, `treasury`, `treasury_ata`,
`metadata_pda` values into this file (replacing the _pending_ markers).

## Mainnet-beta (deferred)

Per [#581 Locked Model](https://github.com/iogrid/iogrid/issues/581#locked-model),
mainnet deploy is a **separate followup with founder sign-off**.

| Field | Value |
|---|---|
| Cluster | `mainnet-beta` |
| RPC | `https://mainnet.helius-rpc.com/?api-key=…` |
| Mint address | **TBD** — do not deploy without explicit founder approval |
| Treasury | Squads multisig (`SquadsMpl…`), threshold 2-of-2 |

## Audit log of address changes

| Date | Cluster | Actor | Change | PR |
|---|---|---|---|---|
| 2026-06-03 | devnet | operator | initial Token-2022 mint `BaQvWwb1wUGvWJXPEUbLEwPeeYMd4sKvp2S7obzTWorR` via `spl-token create-token --program-2022 --decimals 9`; minted 1,000,000 $GRID test supply to treasury ATA so Ping integration is testable end-to-end | #629 |
| 2026-06-03 | devnet | operator | first REAL $GRID approve-verification exercise: SPL Token-2022 transfer of 250 $GRID treasury → test acct `5iaigRahctvgthUhUG5gaJTjfQXn9NQW7juAzWDQbE3Y` (ATA `GGXjP94WPW6wnWvejqLHqJyXVKYgM6xZrjj9ixB3W1DY`). **Tx sig `4kCKLJME5gz1QDo7uR5YB447GZPmBQQY59GP8BS6Uv1J6UyFNZGnYMJwf1SwMoEJoxGi3bcaiHpfr6QS6hLCdX1T`** (slot 466826638, `meta.err=null`). The mobile `verifyApprovalBestEffort()` getTransaction RPC path returns **`confirmed`** against it. See `solana/grid/verify-devnet.sh` + guarded jest `ping-pay-devnet.test.ts`. | #629 |

> **Note on tooling:** this devnet mint was created with `spl-token
> create-token --program-2022` (Token-2022), matching the canonical
> `docs/TOKENOMICS.md` spec, rather than the `seed-treasury.sh` /
> `deploy.ts` legacy-SPL (Tokenkeg) path referenced below. Re-align
> `deploy.ts` to Token-2022 + Metaplex Token-2022 metadata before any
> mainnet deploy (follow-up).

## Cross-references

- Deploy script: [`solana/grid/deploy.ts`](../solana/grid/deploy.ts)
- Treasury seed wrapper: [`solana/grid/seed-treasury.sh`](../solana/grid/seed-treasury.sh)
- Devnet approve-verification harness: [`solana/grid/verify-devnet.sh`](../solana/grid/verify-devnet.sh) + guarded jest [`mobile/ios/src/lib/wallets/__tests__/ping-pay-devnet.test.ts`](../mobile/ios/src/lib/wallets/__tests__/ping-pay-devnet.test.ts) (exercises `verifyApprovalBestEffort()` against a real devnet $GRID tx)
- Token metadata JSON (served by web/): _follow-up issue — host `https://iogrid.org/grid-token.json` from web/ public assets_
