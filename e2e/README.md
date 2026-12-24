# iogrid e2e harness

End-to-end smoke + integration test harness. Boots a single-node `kind`
cluster, installs the lightweight infra needed by the coordinator
microservices, builds and deploys them from this checkout, and exercises real customer
+ provider user paths against the live cluster.

CI runs it on every pull request that touches `coordinator/**` or `e2e/**`
(`.github/workflows/e2e-ci.yml`). The job **fails** when a service does not
roll out or a flow fails. Flows that cannot pass in this cluster yet are listed
with their reason in [`smoke/not-gated.txt`](smoke/not-gated.txt); they are
reported as skipped, never as a pass.

## TL;DR — run locally

```
cd e2e
make full        # up + seed + smoke (with teardown left to `make down`)
```

Required tools on your PATH:

| Tool      | Min version | One-liner install                                                     |
|-----------|-------------|-----------------------------------------------------------------------|
| kind      | v0.20+      | `go install sigs.k8s.io/kind@v0.24.0`                                 |
| kubectl   | v1.30+      | `curl -L https://dl.k8s.io/release/v1.31.0/bin/linux/amd64/kubectl …` |
| helm      | v3.16+      | `curl -fsSL https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 \| bash` |
| jq        | 1.6+        | `sudo apt-get install -y jq`                                          |
| envsubst  | any         | `sudo apt-get install -y gettext-base`                                |
| openssl   | 3.x         | `sudo apt-get install -y openssl`                                     |
| docker    | 20+         | (system pkg)                                                          |

## Architecture overview

```
                ┌──────────────────────────────────────────────┐
                │   kind cluster (single node, kindnet CNI)     │
                │                                              │
   smoke ──────►│  ┌──────────────┐  ┌──────────────────────┐  │
   curl/nc      │  │ infra        │  │ iogrid microservices │  │
   from host    │  │ ─ Postgres   │◄─┤ ─ identity-svc       │  │
                │  │ ─ NATS       │  │ ─ providers-svc      │  │
                │  │ ─ MailHog    │◄─┤ ─ workloads-svc      │  │
                │  └──────────────┘  │ ─ antiabuse-svc      │  │
                │                    │ ─ billing-svc        │  │
                │                    │ ─ proxy-gateway      │  │
                │                    │ ─ gateway-bff        │  │
                │                    └──────────────────────┘  │
                └──────────────────────────────────────────────┘
```

We deliberately **DO NOT** use the prod manifests under `infra/k8s/base/`
because they assume:

  - CNPG (postgresql.cnpg.io/v1 Cluster)
  - Cilium CNI + ClusterMesh
  - cert-manager Issuers / Certificates
  - Sealed-secrets via Bitnami controller

Each of those takes 60-180s to install and adds CRDs we don't exercise
in the smoke flows. The e2e overlay swaps them for:

  - Plain Postgres 16 StatefulSet (`manifests/postgres/postgres.yaml`)
  - Plain NATS 2.10 single-replica (`manifests/nats/nats.yaml`)
  - MailHog 1.0.1 (`manifests/mailhog/mailhog.yaml`)
  - A self-signed test CA generated inline in `bootstrap.sh`
  - Static dev secrets (`manifests/secrets/test-secrets.yaml`)

When you need to validate prod manifests, use `make -C ../infra/k8s
kustomize-build` instead — that's covered by `.github/workflows/k8s-validate.yml`.

## Smoke flows

| # | Flow                              | What it exercises                                                |
|---|-----------------------------------|------------------------------------------------------------------|
| 1 | `provider-onboard.sh`             | gateway-bff pairing token → providers-svc pairing + ListProviders |
| 2 | `customer-workload-submit.sh`     | workloads-svc SubmitWorkload + GetWorkload                       |
| 3 | `bandwidth-proxy.sh`              | proxy-gateway SOCKS5 auth → antiabuse-svc verdict → dispatcher   |
| 4 | `identity-flow.sh`                | identity-svc magic-link round-trip via MailHog + Google start    |
| 5 | `antiabuse-block.sh`              | antiabuse-svc CheckUrl block/allow + audit                       |
| 6 | `billing-subscription.sh`         | billing-svc subscription read + checkout structured-error path   |
| 7 | `workspace-flow.sh`               | identity-svc workspaces, invites and roles                       |

Every flow is a self-contained bash script under `smoke/`. They share a
small library (`smoke/_lib.sh`) that wraps port-forwarding + cleanup +
assertion helpers.

## Adding a new flow

1. Create `smoke/<name>.sh`, start with `FLOW_NAME=<name>; . "$(dirname "$0")/_lib.sh"`.
2. Use `port_forward <svc> <local>:<remote>` and remember to
   `add_pf_pid "$PF"` so the trap cleanup catches it.
3. Use `flow_log` for tracing and `fail "<msg>"` for assertion errors.
4. Exit 0 on PASS, non-zero on FAIL. The runner captures stdout/stderr
   into `out/smoke/<name>.log`.
5. It gates pull requests from then on. If it cannot pass yet, add it to
   `smoke/not-gated.txt` with the reason.

Flows reach services only through `port_forward`; the cluster publishes no
ports on the host. `scripts/test-run-smoke.sh` checks, without a cluster, that
a failing flow fails the run; `scripts/test-harness.sh` checks that a second
`make seed smoke` on the same cluster tests the current code.

## Debugging a failing flow

```
# 1. Boot + seed only, don't run smoke
make up seed
# 2. Run the single flow with verbose output
KUBECONFIG=$(pwd)/out/kubeconfig bash smoke/identity-flow.sh
# 3. Inspect pod state
KUBECONFIG=$(pwd)/out/kubeconfig kubectl -n iogrid get pods,svc,ep
KUBECONFIG=$(pwd)/out/kubeconfig kubectl -n iogrid logs deploy/identity-svc --tail=200
# 4. Tear down
make down
```

For a stack-wide log dump:

```
make logs
```

## Environment variables

| Var            | Default       | Effect                                                       |
|----------------|---------------|--------------------------------------------------------------|
| `CLUSTER_NAME` | `iogrid-e2e`  | kind cluster name (set if you run multiple harnesses)        |
| `NAMESPACE`    | `iogrid`      | Target namespace for all manifests                           |
| `BUILD_LOCAL`  | `1`           | Build the images from this checkout                          |
| `IMAGE_TAG`    | (none)        | With `BUILD_LOCAL=0`: published `ghcr.io/iogrid/<svc>:<tag>` |

## What's NOT covered (yet)

The current scaffold only smokes the JSON / Connect-RPC surfaces. Future
work (registered as separate tickets):

  - Daemon binary end-to-end (would require cross-compiling the Rust
    binary and running it in a sidecar pod)
  - Stripe webhook with `stripe-cli` listener
  - Multi-provider scheduling (only 1 provider stub registered today)
  - Cross-region failover (single-node kind has no region semantics)
  - Telemetry / OTLP collector smoke
  - VPN gateway WireGuard handshake
  - iOS build gateway / Mac runner
