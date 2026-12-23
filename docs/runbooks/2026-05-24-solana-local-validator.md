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
#    below. Go on only when it shows no payout with an unknown outcome.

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
#    Let every later stop finish the payout in flight (the default is 30 s, and
#    the image reroll does not set this). Do it while the worker is at 0.
kubectl -n iogrid patch deploy settlement-worker \
  -p '{"spec":{"template":{"spec":{"terminationGracePeriodSeconds":240}}}}'

# 6. billing-svc first: it records the chain it reads, the worker compares.
kubectl -n iogrid rollout restart deploy/billing-svc
kubectl -n iogrid rollout status deploy/billing-svc --timeout=2m
kubectl -n iogrid scale deploy/settlement-worker --replicas=1
```

### Stopping settlement-worker

A payout that was sent but not recorded in the database is sent **again** after
the restart. A stopped worker therefore finishes the payout in flight before it
exits, which takes up to 195 s. Two cases remain in which it cannot: a worker
from before this change, or one without the 240 s grace period of step 5, is cut
off; and the chain or the database may not answer. So keep its log and look at
the last payout:

```bash
kubectl -n iogrid logs -f deploy/settlement-worker --since=15m > /tmp/settlement-worker.log &
sleep 5
kubectl -n iogrid scale deploy/settlement-worker --replicas=0
kubectl -n iogrid wait --for=delete pod -l app.kubernetes.io/name=settlement-worker --timeout=300s
wait
jq -rR 'fromjson? | select(.msg | test("submitting .GRID|tx submitted|batch confirmed|transfer failed|mark settled failed"))
  | [.time, .msg, (.signature // .sig // .error // "\(.dest_wallet) \(.amount_lamports)")] | @tsv' \
  /tmp/settlement-worker.log | tail -5
wc -l /tmp/settlement-worker.log   # not 0: the worker logs something on every tick
```

It is safe to start the worker again if this prints nothing, or if the last line
is `settlement batch confirmed`, or `transfer failed` with a refusal by the chain
(`reverted on-chain`, a failed simulation). After anything else (`context
canceled`, a timeout, a connection error, `mark settled failed`, or no result at
all) the payout may have been made. Leave the worker at 0 and look for the
transfer, newest first, with the CLI in the validator pod (`-u` is the endpoint
the worker paid on; its log names the treasury in the `solana live` line):

```bash
kubectl -n iogrid exec solana-validator-0 -- \
  solana -u http://localhost:8899 transaction-history <treasury wallet> --limit 5
kubectl -n iogrid exec solana-validator-0 -- \
  solana -u http://localhost:8899 confirm -v <signature>
```

If it is there, record it before the worker starts again. The rows belong to one
of two tables, `grid_settlement` (sessions) or `grid_build_settlement` (builds):

```sql
BEGIN;
UPDATE grid_settlement SET settled_at = now(), tx_signature = '<signature>'
 WHERE settled_at IS NULL AND provider_wallet = '<dest_wallet>'
   AND provider_wallet <> customer_wallet
   AND created_at < '<time of the "submitting" line>'
RETURNING id, provider_share;
-- COMMIT only if provider_share adds up to the amount of the transfer.
-- Otherwise ROLLBACK and look at the other table.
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
