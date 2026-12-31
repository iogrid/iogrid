#!/usr/bin/env bash
# test-check-network-policies.sh — proves check-network-policies.py passes the policies
# of infra/k8s and catches each way in which they can differ from the table.
# No cluster, no network. Needs PyYAML.
#
# Run: scripts/test-check-network-policies.sh   (exit 0 = all pass)
set -euo pipefail

SCRIPTS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BASE="$SCRIPTS/../infra/k8s/base"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0
options=()

workload() { # <name> [<label>] [<more of the pod's spec>]
  printf -- '---\nkind: Deployment\nmetadata: {name: %s, namespace: iogrid}\nspec: {template: {metadata: {labels: {app.kubernetes.io/name: %s, tier: backend}}, spec: {%s}}}\n' \
    "$1" "${2:-$1}" "${3:-}"
}

policy() { # <pod selector> <rest of the spec> [<namespace>]
  printf -- '---\nkind: NetworkPolicy\nmetadata: {name: p, namespace: %s}\nspec: {podSelector: %s, %s}\n' "${3:-iogrid}" "$1" "$2"
}

expect() { # <pass|fail> <name> <text the output must contain> <manifests>...
  local out rc=pass want="$1" name="$2" text="$3" files=()
  shift 3
  for manifests in "$@"; do
    files+=("$(mktemp "$WORK/XXXX")")
    printf '%s\n' "$manifests" >"${files[-1]}"
  done
  out="$(python3 "$SCRIPTS/check-network-policies.py" "${options[@]}" "${files[@]}" 2>&1)" || rc=fail
  if [[ "$rc" == "$want" && "$out" == *"$text"* ]]; then
    echo "PASS  $name"
  else
    echo "FAIL  $name (expected $want with '$text', got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

services="web admin identity-svc providers-svc workloads-svc antiabuse-svc billing-svc
  telemetry-svc vpn-svc gateway-bff vpn-gateway proxy-gateway build-gateway demo-gateway program-gateway payout-svc iogrid-minio redis nats
  solana-validator solana-grid-bootstrap identity-svc-jwt-bootstrap antiabuse-svc-transparency-report image-roller"
good="$(
  for s in $services; do workload "$s"; done
  printf -- '---\n%s\n' '{kind: Cluster, metadata: {name: iogrid-pg, namespace: iogrid}, spec: {instances: 1}}' \
    '{kind: CronJob, metadata: {name: iogrid-pg-dump, namespace: iogrid}, spec: {jobTemplate: {spec: {template: {metadata: {labels: {app.kubernetes.io/name: iogrid-pg-dump}}}}}}}'
  for f in "$BASE"/*/networkpolicy*.yaml; do echo ---; cat "$f"; done
  echo ---
)"

change() { # <policy> <sed command>: prints $good with this policy changed
  local out
  out="$(sed -E "/^  name: $1\$/,/^---/{$2}" <<<"$good")"
  [[ "$out" != "$good" ]] || { echo "the change '$2' of $1 changes nothing" >&2; exit 1; }
  printf '%s\n' "$out"
}

without() { # <policy>: prints $good without it
  python3 -c 'import sys, yaml
docs = [d for d in yaml.safe_load_all(sys.stdin) if d]
print(yaml.safe_dump_all(d for d in docs if (d["kind"], d["metadata"]["name"]) != ("NetworkPolicy", sys.argv[1])))' "$1" <<<"$good"
}

abuse='{matchLabels: {app.kubernetes.io/name: antiabuse-svc}}'

expect pass "the policies of infra/k8s" ", 0 wrong" "$good"
expect fail "a caller too many" "antiabuse-svc lets in web on 8080, which is not in the table" \
  "$(change antiabuse-svc 's|(.*name: )proxy-gateway(.*)|&\n\1web\2|')"
expect fail "a caller too few" "antiabuse-svc: ingress is closed for proxy-gateway on 8080" \
  "$(change antiabuse-svc "/name: proxy-gateway/d")"
expect fail "a service without a policy" "Deployment antiabuse-svc has no NetworkPolicy for ingress" "$(without antiabuse-svc)"
expect fail "the database without a policy" "Cluster iogrid-pg has no NetworkPolicy for egress" "$(without iogrid-pg)"
expect fail "a policy whose label no pod has" "Deployment antiabuse-svc has no NetworkPolicy for ingress" \
  "$(change antiabuse-svc 's|^      app.kubernetes.io/name: antiabuse-svc|&-v2|')"
expect fail "a caller by a label its pods do not have" "ingress is closed for proxy-gateway on 8080" \
  "$(change antiabuse-svc 's|name: proxy-gateway|&, release: x|')"
expect fail "a new workload" "Deployment payments is not in infra/k8s/connections.yaml" "$good"$'\n'"$(workload payments)"
expect fail "a new workload with a name from outside" "Deployment edge is not in" "$good"$'\n'"$(workload edge)"
expect fail "a new workload with the label of another" "has the label of another workload, web" "$good"$'\n'"$(workload web-v2 web)"
expect fail "a workload that is gone" "demo-gateway is in the table and in no file" "${good/$(workload demo-gateway)/}"

expect fail "another port" "antiabuse-svc lets in gateway-bff on 9090" "$(change antiabuse-svc 's|port: 8080|port: 9090|')"
expect fail "a range of ports" "lets in gateway-bff on 8000-9000" "$(change antiabuse-svc 's|port: 8080|port: 8000, endPort: 9000|')"
expect fail "every port" "lets in gateway-bff on every port" "$(change antiabuse-svc '/port: 8080/d')"
expect fail "a second policy opens it" "antiabuse-svc lets in anywhere on 8080" \
  "$good"$'\n'"$(policy '{matchLabels: {tier: backend}}' 'ingress: [{ports: [{port: 8080}]}]')"
expect fail "every pod of the namespace" "antiabuse-svc lets in web on every port" \
  "$good"$'\n'"$(policy "$abuse" 'ingress: [{from: [{podSelector: {}}]}]')"
expect fail "the same name in another namespace" "antiabuse-svc lets in {'namespaceSelector': {}" \
  "$good"$'\n'"$(policy "$abuse" 'ingress: [{from: [{namespaceSelector: {}, podSelector: {matchLabels: {app.kubernetes.io/name: web}}}]}]')"
expect fail "only for what comes in" "antiabuse-svc has no NetworkPolicy for egress" "$(change antiabuse-svc 's|, Egress||')"
expect fail "in another namespace" "antiabuse-svc has no NetworkPolicy for ingress" "$(change antiabuse-svc 's|namespace: iogrid|namespace: other|')"

expect fail "a way out too many" "antiabuse-svc reaches iogrid-pg on 5432" \
  "$good"$'\n'"$(policy "$abuse" 'policyTypes: [Egress], egress: [{to: [{podSelector: {matchLabels: {cnpg.io/cluster: iogrid-pg}}}], ports: [{port: 5432}]}]')"
expect fail "a way out too few" "workloads-svc: egress is closed for build-gateway on 8080" "$(change workloads-svc "/name: build-gateway/d")"
expect fail "no DNS" "identity-svc: egress is closed for dns on 53/UDP" "$(change identity-svc 's|\{protocol: UDP, port: 53\}, ||')"
expect fail "the internet with a private range" "build-gateway reaches {'ipBlock'" "$(change build-gateway 's|172.16.0.0/12, ||')"
expect fail "the address of a machine in Git" "build-gateway reaches {'ipBlock'" "$(change build-gateway 's|172.16.0.0/12|&, 203.0.113.7/32|')"
expect fail "every address" "build-gateway reaches anywhere on 443" \
  "$good"$'\n'"$(policy '{matchLabels: {app.kubernetes.io/name: build-gateway}}' 'policyTypes: [Egress], egress: [{ports: [{port: 443}]}]')"

expect fail "a policy that this check does not read" "CiliumNetworkPolicy c may open more" \
  "$good"$'\n---\n{kind: CiliumNetworkPolicy, metadata: {name: c}, spec: {}}'
expect fail "a pod in the network of the node" "where no policy holds" "${good/$(workload nats)/$(workload nats nats 'hostNetwork: true')}"
expect fail "a file without workloads" "has no workload" "$good" '{kind: Service, metadata: {name: web}}'
pod='{kind: Pod, metadata: {name: x, namespace: iogrid, labels: {app.kubernetes.io/name: identity-svc}'
expect fail "a pod by itself" "Pod x has the label of another workload, identity-svc" "$good"$'\n---\n'"$pod}, spec: {}}"
expect pass "a pod that something else made" ", 0 wrong" "$good"$'\n---\n'"$pod, ownerReferences: [{kind: ReplicaSet}]}, spec: {}}"
expect fail "a Pooler in front of the database" "Pooler rw is not in infra/k8s/connections.yaml" \
  "$good"$'\n---\n{kind: Pooler, metadata: {name: rw, namespace: iogrid}, spec: {cluster: {name: iogrid-pg}}}'

# As the chart: a file with a part of the workloads.
part="$(workload antiabuse-svc)"$'\n---\n'"$(cat "$BASE/antiabuse-svc/networkpolicy.yaml")"
expect pass "the callers are in another file" ", 0 wrong" "$good" "$part"
expect fail "a caller that no file has" "antiabuse-svc lets in {'podSelector'" "$good" "${part/name: proxy-gateway/name: proxy}"

# The edge of the chart is another one, and good in its file only.
nginx='/kube-system/{N;s|kube-system(.*)\n.*traefik.*|ingress-nginx\1|}'
expect fail "the edge of the chart, not ours" "admin: ingress is closed for edge on 3000" "$(change admin "$nginx")"
expect fail "the edge of the chart beside ours" "admin lets in edge of the chart on 3000, which is not in the table" "$good"$'\n'"$(policy \
  '{matchLabels: {app.kubernetes.io/name: admin}}' 'ingress: [{from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: ingress-nginx}}}], ports: [{port: 3000}]}]')"
options=(--chart "$WORK/chart.yaml")
part="$(workload admin)"$'\n---\n'"$(cat "$BASE/admin/networkpolicy.yaml")"
sed -E "$nginx" <<<"$part" >"$WORK/chart.yaml"
expect pass "the edge of the chart in its file" ", 0 wrong" "$good"
printf '%s\n' "$part" >"$WORK/chart.yaml"
expect fail "our edge in the file of the chart" "admin: ingress is closed for edge of the chart on 3000" "$good"
sed -E "$nginx" <<<"$good" >"$WORK/chart.yaml"
expect pass "the file of the chart alone" ", 0 wrong"
options=()
expect fail "no file at all" "no manifest to check"

# With what only an installation knows.
options=(--installation "$WORK/own.yaml")
nodes='nodes: [203.0.113.7/32, 203.0.113.8/32]' mail='mail: [{ipBlock: {cidr: 203.0.113.25/32}}]'
for own in "" "nodes: []"$'\n'"$mail" "$nodes"$'\nmail: []' "$mail" "$nodes"$'\nmail: later'; do
  printf '%s\n' "$own" >"$WORK/own.yaml"
  expect fail "a file that is not filled in: ${own//$'\n'/, }" "must be filled in" "$good"
done
printf 'nodes: none\nmail: none\n' >"$WORK/own.yaml"
expect fail "no mail, and a way out for it" "Deployment admin reaches anywhere on 587, which is not in the table" "$good"
with_mail="$good"
for p in admin web identity-svc billing-svc-allow; do good="$(change "$p" '/port: 587/d')"; done
expect pass "no mail, and no node with a public address" ", 0 wrong" "$good"
good="$with_mail"
printf '%s\n' "$nodes" "$mail" >"$WORK/own.yaml"
for p in build-gateway vpn-gateway; do good="$(change "$p" 's|172.16.0.0/12|&, 203.0.113.7/32, 203.0.113.8/32|')"; done
for p in admin web identity-svc billing-svc-allow; do good="$(change "$p" 's|- ports: (.*port: 587.*)|- to: [{ipBlock: {cidr: 203.0.113.25/32}}]\n      ports: \1|')"; done
expect pass "the nodes closed, one mail server" ", 0 wrong" "$good"
expect fail "a node left open" "Deployment vpn-gateway reaches the node 203.0.113.8/32" "$(change vpn-gateway 's|, 203.0.113.8/32||')"
expect fail "a machine that is no node of ours" "vpn-gateway reaches {'ipBlock'" "$(change vpn-gateway 's|203.0.113.8/32|&, 203.0.113.9/32|')"
expect fail "every mail server" "Deployment admin reaches anywhere on 587" "$(change admin '/203.0.113.25/{N;s|to:.*ports|ports|}')"
expect fail "another mail server" "identity-svc: egress is closed for mail on 587" "$(change identity-svc 's|203.0.113.25|203.0.113.26|')"

# The API server at its own address and port instead of every address on port 6443. Here it
# is one of the nodes, which stay closed for the internet rules.
api() { # <port> <address>...: writes the file, and prints $good with this rule for the API server
  local port="$1" to
  shift
  to="$(printf '{ipBlock: {cidr: %s}}, ' "$@")"
  printf '%s\n' "$nodes" "$mail" "kubernetesApi: {addresses: [$(printf '%s, ' "$@")], port: $port}" >"$WORK/own.yaml"
  sed -E "s|^    - ports: \[\{protocol: TCP, port: 6443\}\]|    - to: [$to]\n      ports: [{protocol: TCP, port: $port}]|" <<<"$good"
}
everywhere="$good"
good="$(api 6443 203.0.113.7/32 203.0.113.8/32)"
expect pass "an API server on two machines" ", 0 wrong" "$good"
expect fail "one of its machines left out" "Deployment gateway-bff: egress is closed for the API server 203.0.113.8/32 on 6443" \
  "$(change gateway-bff 's|, \{ipBlock: \{cidr: 203.0.113.8/32\}\}||')"
good="$everywhere"
narrow="$(api 443 203.0.113.7/32)"
expect fail "every address on port 6443, although its own is known" "Deployment billing-svc reaches anywhere on 6443" "$good"
expect fail "and the way to it is closed" "Cluster iogrid-pg: egress is closed for the API server 203.0.113.7/32 on 443" "$good"
good="$narrow"
expect pass "a managed one on port 443" ", 0 wrong" "$good"
expect fail "every address on port 443" "Deployment gateway-bff reaches anywhere on 443, which is not in the table" \
  "$(change gateway-bff '/203.0.113.7/{N;s|to:.*ports|ports|}')"
expect fail "another machine" "Deployment workloads-svc reaches {'ipBlock': {'cidr': '203.0.113.9/32'}} on 443" \
  "$(change workloads-svc 's|203.0.113.7/32|203.0.113.9/32|')"
expect fail "another port of it" "Deployment identity-svc reaches the API server 203.0.113.7/32 on 6443" \
  "$(change identity-svc '/cidr: 203.0.113.7/{N;s|port: 443|port: 6443|}')"
printf '%s\n' "$nodes" "$mail" >"$WORK/own.yaml"
expect fail "an address that the file does not name" "Deployment gateway-bff reaches {'ipBlock': {'cidr': '203.0.113.7/32'}} on 443" "$good"
for own in none '{port: 443}' '{addresses: [], port: 443}' '{addresses: [0.0.0.0/0], port: 443}' '{addresses: [here], port: 443}' \
  '{addresses: [203.0.113.7/32]}' '{addresses: [203.0.113.7/32], port: https}' '{addresses: [203.0.113.7/32], port: 443, mail: x}'; do
  printf '%s\n' "$nodes" "$mail" "kubernetesApi: $own" >"$WORK/own.yaml"
  expect fail "no API server: $own" "\`kubernetesApi\` needs" "$good"
done

# The table: a copy of it beside everything that it names, with one row changed.
good="$with_mail"
options=()
mkdir -p "$WORK/tree/scripts" "$WORK/tree/infra/k8s"
cp "$SCRIPTS"/check-{network-policies,public-routes}.py "$WORK/tree/scripts/"
ln -s "$(cd "$SCRIPTS/.." && pwd)"/{admin,coordinator,daemon,web} "$WORK/tree/"
ln -s "$(cd "$BASE/.." && pwd)"/{base,traefik} "$WORK/tree/infra/k8s/"
row() { # <sed command>: of the row from admin to its database
  sed -E "/from: admin, to: iogrid-pg,/{$1}" "$BASE/../connections.yaml" >"$WORK/tree/infra/k8s/connections.yaml"
}
SCRIPTS="$WORK/tree/scripts"
row ''
expect pass "a copy of the table" ", 0 wrong" "$good"
row 's|\.ts"|.ts:25"|'
expect fail "a line that nobody would keep right" "admin to iogrid-pg: \`at\` is a file, without a line, and there is no admin/src/db/client.ts:25" "$good"
row 's|client\.ts|gone.ts|'
expect fail "a file that is gone" "there is no admin/src/db/gone.ts" "$good"

exit "$fail"
