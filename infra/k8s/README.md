# infra/k8s — Kubernetes manifests

> ## 🔴 iogrid is NOT Flux-wired, and `overlays/prod` is NOT a safe live apply
>
> The reference Flux Kustomizations (`infra/k8s/flux/`) are **`suspend: true`**.
> Reconciling / `kubectl apply -k overlays/prod` onto the live cluster
> **crashloops the stack** — it caused a multi-service prod incident on
> 2026-06-03 (identity / providers / vpn / proxy-gateway CrashLoopBackOff +
> `iogrid.org` 502) because the manifests have drifted from the working prod
> runtime and depend on secrets/routing not yet consolidated (see #636/#637
> and `infra/k8s/flux/README.md`). `kubectl diff` / `--dry-run=server` are
> **NOT** sufficient validation — they pass while the apply still breaks.
>
> **The ONLY safe deploy today is that of images alone**: the CronJob
> [`image-roller`](../../docs/operator/image-roller.md) brings the digests that
> `base/` on `main` names, and nothing else. The Kustomize overlays below remain the
> source of truth for workload *shape* and are exercised off-prod by CI
> (`k8s-validate.yml`), but are not applied to prod wholesale until the
> unsuspend gates in `flux/README.md` clear.

Kustomize layout that targets three environments from one shared base.

```
infra/k8s/
├── base/                 # Operator-coupled prod manifests (CNPG, Cilium,
│                         # cert-manager, sealed-secrets, prometheus-operator).
│                         # NOT directly applyable on a vanilla cluster — use
│                         # an overlay below.
├── overlays/
│   ├── dev/              # kind / local-dev — ZERO operator prereqs
│   ├── staging/          # *.staging.iogrid.org — LE staging, lower replicas
│   └── prod/             # *.iogrid.org — one replica each, LE prod
├── flux/                 # Flux GitRepository + Kustomization wiring
├── cert-manager/         # Out-of-band ClusterIssuer Helm-managed install
├── certificates/         # Out-of-band Certificate templates
├── gateways/             # Gateway + Route templates referenced by base
└── namespaces/           # Namespace templates referenced by base
```

## Apply paths

| Target | Command | Prereqs |
|---|---|---|
| **kind / local dev** | `kubectl apply -k infra/k8s/overlays/dev` | kind (kindnet, no operators) |
| **staging** | `kubectl apply -k infra/k8s/overlays/staging` | full operator stack (see below) |
| **prod (live)** | by itself, by [`image-roller`](../../docs/operator/image-roller.md) (image-only) | running prod cluster |
| **prod (full kustomize apply)** | 🔴 **not safe — see banner above (crashloops prod)** | gated on #637 unsuspend criteria |

### Why `kubectl apply -k infra/k8s/base` is intentionally not supported

The `base/` kustomization is the source of truth for prod workload
shapes — Deployments, NetworkPolicies, Services, HPAs — but it also
declares resources that require operators not present on a vanilla
cluster:

| Resource | Operator |
|---|---|
| `Cluster` (`postgresql.cnpg.io/v1`) | [CloudNativePG](https://cloudnative-pg.io) |
| `Certificate`, `ClusterIssuer` | [cert-manager](https://cert-manager.io) |
| `Gateway`, `HTTPRoute`, `TLSRoute`, `ReferenceGrant` | [Gateway-API](https://gateway-api.sigs.k8s.io) + a controller (Cilium or Envoy Gateway) |
| `ServiceMonitor`, `PrometheusRule` | [prometheus-operator](https://prometheus-operator.dev) |
| Namespace label `io.cilium.k8s.policy.cluster` | [Cilium](https://cilium.io) ClusterMesh |
| `SealedSecret` references | [sealed-secrets](https://sealed-secrets.netlify.app) |

`kubectl apply -k infra/k8s/base` on a kind cluster fails with:

```
error: resource mapping not found for name: "iogrid-pg" namespace: "iogrid":
  no matches for kind "Cluster" in version "postgresql.cnpg.io/v1"
```

Use `overlays/dev/` to side-step every operator dependency.

## Dev overlay — what it does

`infra/k8s/overlays/dev/kustomization.yaml`:

1. Inherits the full base via `resources: [../../base]`
2. Removes the operator-coupled base resources via strategic-merge
   `$patch: delete` (CNPG Cluster, cert-manager Certificate/ClusterIssuer,
   Gateway-API Gateway/HTTPRoute/TLSRoute/ReferenceGrant, prometheus-operator
   ServiceMonitor/PrometheusRule)
3. Strips the Cilium namespace label from `iogrid` and switches PSS to
   `baseline` so workloads boot on kindnet without the Cilium agent
4. Adds plain-Postgres + per-service DB ConfigMap stand-in for the
   removed CNPG Cluster (`overlays/dev/data/postgres.yaml`)
5. Adds static self-signed `*.iogrid.local` wildcard TLS Secrets in the
   `iogrid` namespace for each Certificate the base referenced
   (`overlays/dev/certs/wildcard-tls.yaml`) — covers app/api/build/proxy
6. Adds dummy `identity-svc-secrets`, `admin-mail-secrets` and `iogrid-smtp` Secrets
   (`overlays/dev/data/admin-stand-ins.yaml`), without which the admin pod does not start
7. Collapses every Deployment to `replicas: 1` and forces every HPA to
   `min=max=1` (kind clusters have no spare capacity)

The static keypair + Postgres passwords in the dev overlay are checked
in to git and **must never be used outside a kind / local-dev cluster**.
For prod / staging, sealed-secrets + cert-manager generate fresh
credentials on every cluster bootstrap.

### Bring-up

```bash
kind create cluster --name iogrid-dev
kubectl apply -k infra/k8s/overlays/dev
kubectl -n iogrid get pods -w
```

First boot takes 60-90s on a 4-core dev box (Postgres init, image pulls).

## Staging / prod prereqs

If you want to apply `overlays/staging` or `overlays/prod` to a fresh
cluster, install the operators first (the iogrid-ops Flux repo wires
these in via HelmRelease; the manual path is also documented in
`docs/RUNBOOKS.md`):

```bash
# Gateway-API CRDs (experimental channel for TLSRoute)
kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/experimental-install.yaml

# CloudNativePG
kubectl apply --server-side \
  -f https://raw.githubusercontent.com/cloudnative-pg/cloudnative-pg/release-1.24/releases/cnpg-1.24.1.yaml

# Cilium (with Gateway-API mode + ClusterMesh enabled)
helm install cilium cilium/cilium --version 1.16 \
  --namespace kube-system \
  --set gatewayAPI.enabled=true \
  --set clustermesh.useAPIServer=true

# cert-manager (with CRDs)
helm install cert-manager jetstack/cert-manager --namespace cert-manager \
  --create-namespace --version v1.16.1 --set crds.enabled=true

# Sealed-secrets controller
kubectl apply -f https://github.com/bitnami-labs/sealed-secrets/releases/download/v0.27.0/controller.yaml

# Prometheus-operator (or the kube-prometheus-stack chart)
helm install kube-prometheus-stack prometheus-community/kube-prometheus-stack \
  --namespace monitoring --create-namespace
```

Once the operators are healthy, `kubectl apply -k infra/k8s/overlays/staging`
(or `prod`) applies the full base + the environment-specific patches.

## Data / backups (iogrid-pg)

The prod Postgres is a CloudNativePG `Cluster` (`base/data/postgres.yaml`).
It does **continuous WAL archiving + PITR** to an **in-cluster MinIO**
(`base/data/minio-backup.yaml`), via the `barmanObjectStore` stanza pointed
at `s3://iogrid-backups/cnpg/iogrid-pg` on `minio.iogrid.svc.cluster.local:9000`
(creds in the `iogrid-pg-backup-s3` SealedSecret). A full backup is made every
Sunday (`base/data/postgres-backup-schedule.yaml`); the change logs older than
the newest full backup of more than 30 days ago are then pruned. A logical `pg_dump` CronJob
(`base/data/pg-dump-backup.yaml`) runs as a belt-and-braces stop-gap (#642).

## No public UDP, no node ports

Node ports are forbidden, including the ones Kubernetes allocates by itself. It
does that for every LoadBalancer Service by default, so there is none here, and
`scripts/check-no-nodeports.sh` keeps it that way in CI.

STUN (`vpn-svc-stun`, UDP 3478) and WireGuard (`vpn-gateway-wireguard`, UDP
51820) are ClusterIP Services and **not reachable from outside the cluster**.
Nothing needs them to be: `stun.iogrid.org` and `vpn.iogrid.org` have no DNS
record, daemons learn their home's address from `GET /api/v1/providers/address` (and from
public STUN servers where the edge does not see the caller),
`iogrid vpn doctor` falls back to public STUN servers, and phones connect
directly to provider hosts.
The one thing that does not work without them is a config from
`/api/v1/vpn/config-for-platform`: it answers 503 while `vpn-gateway` has no
`SERVER_ENDPOINT`.

To add them later without a node port:

- Publish the port as a `hostPort` of the pod, so that the client's source
  address arrives unchanged (it is what STUN answers with). Only one pod per node
  can hold the port, so use `strategy: Recreate`, one replica and an HPA maximum
  of 1. Every roll then interrupts the service.
- Pod Security `restricted` and `baseline` reject every hostPort. Move the
  workload to a namespace of its own; do not lower the level of `iogrid`.
- Create the DNS record last, once the port answers from outside.

### Moving the live cluster over

A merge or the image reroll does not change the live Services. Changing the type
releases their node ports and `healthCheckNodePort`:

```bash
kubectl -n iogrid patch svc vpn-svc-stun -p '{"spec":{"type":"ClusterIP"}}'
# A ClusterIP Service may not carry this LoadBalancer annotation.
kubectl -n iogrid patch svc vpn-gateway-wireguard -p '{"spec":{"type":"ClusterIP"},
  "metadata":{"annotations":{"service.beta.kubernetes.io/load-balancer-source-ranges":null}}}'
```

cert-manager creates the Service for an HTTP-01 challenge as a NodePort unless
the issuer's solver says `serviceType: ClusterIP`. All solvers here do, but the
live issuers must be updated too. `letsencrypt-prod` is normally managed by the
OpenOva repo (see the header of `cert-manager/cluster-issuer-letsencrypt.yaml`),
so change it there; the second command shows what it says now:

```bash
kubectl apply -f infra/k8s/base/certs/cluster-issuers.yaml
kubectl get clusterissuer -o json | jq -r '.items[] | .metadata.name as $n
  | .spec.acme.solvers[]?.http01 // empty | to_entries[] | "\($n) \(.key) \(.value.serviceType)"'

# A pending challenge keeps the Service it already has. Delete the challenge;
# cert-manager creates it again from the updated issuer.
kubectl get challenges -A
kubectl -n <namespace> delete challenge <name>
```

Then check that no node port is left. In `iogrid` this must print nothing:

```bash
kubectl get svc -A -o json | jq -r '.items[]
  | select(.spec.healthCheckNodePort or any(.spec.ports[]?; .nodePort))
  | "\(.metadata.namespace)/\(.metadata.name)"'
```

The k3s Traefik Service in `kube-system` is a LoadBalancer with
`externalTrafficPolicy: Local` (`traefik/README.md`), so it has node ports too. It
is shared with other products and is not managed from this repo.

## Prod sizing

Prod is one node with 6 CPUs and 12 GB, shared with other products, so
`overlays/prod` runs one replica of every service and caps every HPA at 1. The
image reroll does not apply this either:

```bash
# web first: with one replica it must start the new pod before stopping the old.
kubectl -n iogrid patch deploy web -p \
  '{"spec":{"strategy":{"rollingUpdate":{"maxSurge":1,"maxUnavailable":0}}}}'
kubectl kustomize infra/k8s/overlays/prod \
  | yq 'select(.kind == "HorizontalPodAutoscaler" or .kind == "PodDisruptionBudget")' \
  | kubectl apply -f -
```

## Network policies

Every workload has a NetworkPolicy of its own for both directions, beside its other
manifests (`networkpolicy*.yaml`). What it opens is in **`connections.yaml`**: who
connects to whom, on which port, and the file that does it. CI renders the
overlays and the chart and fails when a policy opens more or less than that table
says, or when a workload has no policy or is not in the table
(`scripts/check-network-policies.py`).

There is no default-deny for the whole namespace: pods that others make, such as the
solvers of cert-manager, are not touched.

**A new connection** needs three changes: a row in `connections.yaml`, the rule for
the way out in the policy of the caller, the rule for the way in in the policy of the
called one. For a service of the chart also `allowTo` and `allowFrom` in its
`values.yaml`.

**Who shows which service it is** has `token: shown` in its row, and in its pod a volume
with a token of the cluster for each such receiver (`showsItselfTo` of the chart). CI
fails when one is missing, is made out to another receiver, or lies in a pod that is not
to have it (`scripts/check-workload-identity.py`).

What an installation has to look at:

- **The internet** is every public address and no private one. The public addresses of
  the nodes and the address of the mail server are known to the installation only and
  never go into this repository: they are in its own overlay (`build-gateway`,
  `vpn-gateway`, `identity-svc`, `billing-svc`, `admin`; `networkPolicy.peers` of the chart), and
  `scripts/check-network-policies.py --installation` checks that they are there.
- **The API of Kubernetes** has no label that a policy could name. Without more, six
  policies are open **to every address on port 6443**, the internet included. An
  installation that says where its API server is (`kubernetesApi` in that file, and in its
  overlay) has it on these addresses and this port only; the same check then takes nothing
  else.
- **Names**: the edge is Traefik in `kube-system`, the DNS `k8s-app: kube-dns`, the
  operator of the database `cloudnative-pg` in `cnpg-system`. The chart has the ingress
  controller and the stores as values.
- **Optional settings** that no manifest here sets, such as a Redis for
  `proxy-gateway` or a chain address for `vpn-svc`, need a row and a rule first.
- **Metrics** are on the same port as the API of a service: a collector needs a row for
  each service it reads.

How to apply them to a running system, one at a time:
[`docs/RUNBOOKS.md` section 6](../../docs/RUNBOOKS.md#6-network-policies-one-at-a-time).

## CI validation

`.github/workflows/k8s-validate.yml` runs on every PR that touches
`infra/**`:

- `scripts/check-no-nodeports.sh`: no node ports or LoadBalancer Services in any
  manifest, and `serviceType: ClusterIP` on every HTTP-01 solver
- `kustomize build` for `base`, `overlays/staging`, `overlays/prod`,
  and `overlays/dev`
- `scripts/check-workload-identity.py`: the volumes with the tokens against the rows with
  `token: shown`, and the self-tests of the two scripts of `docs/RUNBOOKS.md` section 6.1
- `scripts/check-network-policies.py`: the NetworkPolicies of the overlays, the chart
  and the two set-up Jobs against `connections.yaml`
- `scripts/kubeval.sh`: each rendered manifest strictly against the schemas in
  [`schemas/`](schemas/README.md), without any server. A kind without a schema fails;
  the kinds of operators are listed in `SKIP` of the script
- `kubectl apply --dry-run=client`, then for staging and prod
  `scripts/server-dry-run.sh`, against a kind cluster pre-loaded with every
  relevant CRD set
