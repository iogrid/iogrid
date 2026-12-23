# 2026-05-24 — Solana local validator for $GRID Phase-0

> Bypass the external-faucet bottleneck (issue #345) by running
> `solana-test-validator` as a StatefulSet inside the cluster. Faucet is
> unlimited, RPC is reachable on `solana-validator.iogrid.svc:8899`, and
> the $GRID SPL token is minted by a one-shot Job that persists the
> wallet + mint address into a Secret consumed by billing-svc.

## TL;DR — one command

```bash
kubectl apply -k infra/k8s/base/solana-validator
```

Waits for the StatefulSet to be Ready, then the Job runs from a
`bitnami/kubectl:latest` container and `kubectl exec`s into the
validator pod (which carries the solana CLI). Steps:
1. Generates a fresh payer keypair inside the validator's /tmp (only on first run).
2. Airdrops 100 SOL to the payer from the local faucet (unlimited).
3. Mints a fresh $GRID SPL token (decimals 9 to mirror mainnet design).
4. Creates an associated token account + mints 1B GRID to the treasury.
5. `kubectl cp` pulls the keypair JSON out of the validator pod.
6. Persists `SOLANA_PAYER_KEYPAIR` + `GRID_TOKEN_MINT_ADDRESS` + `SOLANA_PAYER_PUBKEY` into Secret `iogrid-solana-payout`.

Re-runnable: the Job's first guard is `if Secret already exists → exit 0`, so subsequent applies are no-ops.

### Point billing-svc and settlement-worker at it

In git, both read the endpoint from `SOLANA_RPC_URL` in ConfigMap
`billing-svc-config`, which names this validator, and the mint from the Secret
above. **A merge changes neither on the cluster**: nothing applies ConfigMaps,
and the image reroll keeps hand-set values. The live ConfigMap may still say
public devnet, and the live `settlement-worker` had both `SOLANA_RPC_URL` and
`GRID_TOKEN_MINT_ADDRESS` set by hand (#748, #818). Removing those before the
ConfigMap is applied moves both services to public devnet *together*, which the
worker's chain check cannot notice. So, in this order:

```bash
# 1. Stop payouts while the settings change: see "Stopping settlement-worker"
#    below. Go on only when no payout is open.

# 2. Apply ONLY this ConfigMap, then read back the live value.
kubectl kustomize infra/k8s/base/billing-svc | yq 'select(.kind == "ConfigMap")' | kubectl apply -f -
kubectl -n iogrid get cm billing-svc-config -o jsonpath='{.data.SOLANA_RPC_URL}{"\n"}'
#    STOP unless it prints http://solana-validator.iogrid.svc.cluster.local:8899

# 3. billing-svc-secrets wins over the ConfigMap, so it must not carry the URL.
#    Prints key names only; STOP if SOLANA_RPC_URL is one of them.
kubectl -n iogrid get secret billing-svc-secrets -o json | jq -r '.data // {} | keys[]'

# 4. Compare the mint in the Secret with the one set by hand (a mint is public).
kubectl -n iogrid get secret iogrid-solana-payout \
  -o jsonpath='{.data.GRID_TOKEN_MINT_ADDRESS}' | base64 -d; echo
kubectl -n iogrid get deploy settlement-worker \
  -o jsonpath='{..env[?(@.name=="GRID_TOKEN_MINT_ADDRESS")].value}{"\n"}'
#    An empty second line means it is not set by hand. If both print and differ,
#    STOP: find out which mint holds the providers' balances, and correct the
#    Secret first.

# 5. Remove the hand-set URL and take the mint from the Secret, in both.
#    (Do not remove the mint with `GRID_TOKEN_MINT_ADDRESS-`: that leaves none.)
for d in billing-svc settlement-worker; do
  kubectl -n iogrid set env "deploy/$d" SOLANA_RPC_URL-
  kubectl -n iogrid set env "deploy/$d" --from=secret/iogrid-solana-payout --keys=GRID_TOKEN_MINT_ADDRESS
done
#    Let every later stop wait for the payouts in flight (the default is 30 s,
#    and the image reroll does not set this). Do it while the worker is at 0.
kubectl -n iogrid patch deploy settlement-worker \
  -p '{"spec":{"template":{"spec":{"terminationGracePeriodSeconds":240}}}}'

# 6. billing-svc first: it records the chain it reads, the worker compares.
kubectl -n iogrid rollout restart deploy/billing-svc
kubectl -n iogrid rollout status deploy/billing-svc --timeout=2m
kubectl -n iogrid scale deploy/settlement-worker --replicas=1
```

### Stopping settlement-worker

```bash
kubectl -n iogrid scale deploy/settlement-worker --replicas=0
kubectl -n iogrid wait --for=delete pod -l app.kubernetes.io/name=settlement-worker --timeout=300s
```

The worker writes every payout to `grid_payout_attempt` before it sends it, and
after a start it first asks the chain about the ones that are still open. So it
may be stopped, killed and started again at any time **on the same chain**
without paying anything twice. A normal stop takes up to 210 s, because it waits
for the outcome of the payouts it has begun.

**Before you move to another chain**, or reset this one, no payout may be open:
the new chain knows nothing about it. The list is in the database `billing`
(`kubectl -n iogrid exec -it iogrid-pg-1 -c postgres -- psql -U postgres -d billing`):

```sql
-- open payouts: must be empty before a move
SELECT signature, recipient_wallet, amount_atomic, created_at
  FROM grid_payout_attempt WHERE status = 'open';
```

If it is not empty, start the worker again, wait for the next tick (5 minutes)
and stop it again. What is still open then needs the next section.

### Payouts with an unknown outcome

The worker says so in a `settlement alert` log line. It never pays such rows
again on its own, and it keeps paying everybody else.

| Alert | What to do |
|---|---|
| `outcome still unknown` | Nothing, the next tick asks again. If it stays for more than two ticks, check that the RPC endpoint answers. |
| `cannot prove that the payout did not land` | The endpoint is on another chain, or it no longer has all blocks since the payout was signed. The worker cannot find out any more. Do it by hand, as follows. |

Look the signature up on a node that has the full history of the chain it was
sent to (another RPC provider, a block explorer):

```bash
kubectl -n iogrid exec solana-validator-0 -- solana -u <endpoint> confirm -v <signature>
```

The in-cluster test validator keeps only a short history (`--limit-ledger-size`,
10000 shreds unless set), and no other node has its chain. There, compare the
recipient's balance with everything recorded as paid to it, in $GRID. If it is
higher by the amount of the payout, the payout landed. (This proves nothing for a
wallet that spends $GRID or gets it from elsewhere, such as the faucet.)

```bash
kubectl -n iogrid exec solana-validator-0 -- spl-token -u http://localhost:8899 balance <mint> --owner <recipient_wallet>
```

```sql
-- recorded as paid: to one wallet, in $GRID
SELECT COALESCE(sum(provider_share), 0) / 1e9 AS grid FROM (
  SELECT provider_share FROM grid_settlement
   WHERE provider_wallet = '<recipient_wallet>' AND settled_at IS NOT NULL
  UNION ALL
  SELECT provider_share FROM grid_build_settlement
   WHERE provider_wallet = '<recipient_wallet>' AND settled_at IS NOT NULL) paid;
```

Then close it, one way or the other, and only after the second alert: a payout
with the first one can still land. The second alert can also come too early, when
the endpoint is on another chain. So release a payout only if it was created more
than 10 minutes ago and the chain it was signed for has produced blocks since. A
payout that is on chain with an error is released too. If you cannot tell, leave
it open.

```sql
-- settle by hand: the payout IS on chain and succeeded
BEGIN;
UPDATE grid_payout_attempt SET status = 'settled', note = 'checked by hand', closed_at = now()
 WHERE signature = '<signature>' AND status = 'open';
UPDATE grid_settlement l SET settled_at = now(), tx_signature = a.signature
  FROM grid_payout_attempt a JOIN grid_payout_attempt_row r ON r.attempt_id = a.id
 WHERE a.signature = '<signature>' AND a.status = 'settled'
   AND r.ledger = 'session' AND r.row_id = l.id AND l.settled_at IS NULL;
UPDATE grid_build_settlement l SET settled_at = now(), tx_signature = a.signature
  FROM grid_payout_attempt a JOIN grid_payout_attempt_row r ON r.attempt_id = a.id
 WHERE a.signature = '<signature>' AND a.status = 'settled'
   AND r.ledger = 'build' AND r.row_id = l.id AND l.settled_at IS NULL;
COMMIT;
```

```sql
-- release by hand: the payout is NOT on chain; the next tick pays its rows anew
BEGIN;
UPDATE grid_payout_attempt SET status = 'expired', note = 'checked by hand', closed_at = now()
 WHERE signature = '<signature>' AND status = 'open';
UPDATE grid_payout_attempt_row r SET holds_row = FALSE
  FROM grid_payout_attempt a
 WHERE a.id = r.attempt_id AND a.signature = '<signature>' AND a.status = 'expired';
COMMIT;
```

### First start of a worker that records its payouts

Needed once, when the first image with migration `0009_grid_payout_attempt`
starts. The image reroll does that on its own after the merge.

Older workers recorded nothing, so a row that one of them left unsettled may
have been paid all the same. The new worker does not pay the rows it finds at
its first tick. It repeats the alert `rows are from before payouts were recorded`
until this check is done. Rows that come later are paid normally.

1. Make sure that no old worker runs: there is one `settlement-worker` pod, and
   it has the image of `billing-svc`. An old worker ignores the records. So
   never go back to an image from before this change while a payout is open; it
   would pay those rows again.
2. List the rows that wait. If there are none, go to step 5.

   ```sql
   -- waiting rows: per wallet
   SELECT ledger, provider_wallet, count(*), sum(provider_share) AS amount_atomic, min(created_at), max(created_at)
     FROM (SELECT 'session' AS ledger, provider_wallet, customer_wallet, provider_share, created_at
             FROM grid_settlement WHERE settled_at IS NULL
           UNION ALL
           SELECT 'build', provider_wallet, customer_wallet, provider_share, created_at
             FROM grid_build_settlement WHERE settled_at IS NULL) l,
          grid_payout_legacy_check c
    WHERE provider_wallet <> '' AND provider_wallet <> customer_wallet AND provider_share >= 1000000
      AND l.created_at < c.cutoff AND c.checked_at IS NULL
    GROUP BY ledger, provider_wallet;
   ```

3. Find the treasury's transactions that the database does not know. `solana
   live` in the worker's log names the treasury and the mint. The history must
   reach back to before the oldest waiting row; if it does not, use another node
   or compare balances as in the previous section.

   ```bash
   V="kubectl -n iogrid exec solana-validator-0 -- solana -u http://localhost:8899"
   $V block-time "$($V first-available-block)"
   $V transaction-history <treasury> --limit 1000 | grep -oE '^[1-9A-HJ-NP-Za-km-z]{80,90}' | LC_ALL=C sort -u > /tmp/on-chain
   kubectl -n iogrid exec iogrid-pg-1 -c postgres -- psql -U postgres -d billing -At -c "<the query below>" | LC_ALL=C sort -u > /tmp/recorded
   LC_ALL=C comm -23 /tmp/on-chain /tmp/recorded
   ```

   ```sql
   -- known signatures: everything the treasury signed on record
   SELECT tx_signature FROM grid_settlement WHERE tx_signature IS NOT NULL
   UNION SELECT tx_signature FROM grid_build_settlement WHERE tx_signature IS NOT NULL
   UNION SELECT tx_signature FROM grid_devnet_faucet_log WHERE tx_signature IS NOT NULL
   UNION SELECT signature FROM grid_payout_attempt
   UNION SELECT unnest(ARRAY[tx_signature, swap_signature]) FROM solana_payout
   UNION SELECT unnest(ARRAY[tx_signature, swap_signature]) FROM solana_burn;
   ```

4. Look at each signature this prints with `$V confirm -v <signature>`. If it is
   a transfer to a provider who has waiting rows, settle those rows with it. The
   amount is in atomic units (9 decimals). `UPDATE 0` means that the rows do not
   add up to it: try the other table, `grid_build_settlement`, or an earlier
   time.

   ```sql
   -- settle old rows: changes nothing unless they add up to the transfer
   WITH paid AS (
     SELECT id, provider_share FROM grid_settlement
      WHERE settled_at IS NULL AND provider_wallet = '<recipient_wallet>'
        AND provider_wallet <> customer_wallet AND provider_share >= 1000000
        AND created_at < '<time of the transfer>')
   UPDATE grid_settlement SET settled_at = now(), tx_signature = '<signature>'
    WHERE id IN (SELECT id FROM paid) AND (SELECT sum(provider_share) FROM paid) = <amount_atomic>;
   ```

5. Let the worker pay the rest, from its next tick on:

   ```sql
   -- check done: pay what is still unsettled
   UPDATE grid_payout_legacy_check SET checked_at = now();
   ```

**After restoring the database from a backup** the same check is due, because
the restore forgets the payouts made since. Keep the worker at 0, run this, start
the worker, and continue at step 2:

```sql
-- after a restore: hold every row there is now
UPDATE grid_payout_legacy_check SET cutoff = now(), checked_at = NULL;
```

### After the change

Never set either value on one Deployment by hand. `settlement-worker` exits at
start when it differs from `billing-svc`, and a running worker skips every tick
with a `settlement alert` log line until the two agree (#820).

Verify the log flip:

```bash
kubectl -n iogrid logs deploy/billing-svc --tail=20 | grep -i solana
# Should show: INFO solana: live mode wallet=… mint=…
# (Was: WARN solana: stub mode)
kubectl -n iogrid logs deploy/settlement-worker --tail=20 | grep -iE 'solana live|refusing|alert'
# Should show "solana live" with the same mint, and no refusal or alert.
```

## Cluster capacity note

The validator StatefulSet requests 200Mi memory; the bootstrap Job needs
a brief 128Mi for the keypair/airdrop/mint sequence. On a single-node
phase-0 cluster at >75% memory the pod stays `Pending` with
`Insufficient memory`. Two options:

1. **Wait** — once another workload scales down, the scheduler will
   place it automatically (StatefulSet + Job already applied; no action
   needed).
2. **Free a slot** — evict a non-critical pod, e.g.
   `kubectl -n talentmesh scale deploy/stt-streaming-service --replicas=0`
   (the heaviest non-iogrid consumer per `kubectl top pods -A`).

When the cluster grows to 2+ nodes the constraint disappears; this
runbook documents the manifest, not a node-add requirement.

## Why local validator instead of devnet

| Path | Cost | Founder-physical? | Unblocks? |
|---|---|---|---|
| Public devnet faucet | Free | YES — Turnstile in browser | Only after faucet click; rate-limited |
| Helius devnet (API key) | Free tier | Founder API key | After key in Secret |
| Local validator (this) | 5Gi PVC + 512Mi RAM | **NO** | Immediately, unlimited |

For Phase-0 demo of the $GRID earnings flow, ledger state doesn't have to be devnet/mainnet — it has to be a real SPL token on a real Solana RPC the billing-svc can transfer against. Local validator is that.

Migration to devnet/mainnet later is a config flip: change `SOLANA_RPC_URL`, re-bootstrap the payer + token via the same Job pattern.

## Refs

- [#345](https://github.com/iogrid/iogrid/issues/345) Solana devnet bootstrap — bypassed via local validator
- [#274](https://github.com/iogrid/iogrid/issues/274) billing-svc Solana stub-mode exit — closed by this
- [#309](https://github.com/iogrid/iogrid/issues/309) EPIC: hatice sees real $GRID
