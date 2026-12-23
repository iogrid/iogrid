#!/usr/bin/env bash
# test-check-no-nodeports.sh — proves check-no-nodeports.sh catches each kind of
# node port and passes clean manifests.
# No cluster, no network.
#
# Run: scripts/test-check-no-nodeports.sh   (exit 0 = all pass)
set -euo pipefail

GUARD="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-no-nodeports.sh"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0

svc() { # <spec lines, two-space indented>
  printf 'apiVersion: v1\nkind: Service\nmetadata:\n  name: s\nspec:\n%s\n' "$1"
}

expect() { # <pass|fail> <name> <text the output must contain> <dir>
  local out rc=pass
  out="$("$GUARD" "$4" 2>&1)" || rc=fail
  if [[ "$rc" == "$1" && "$out" == *"$3"* ]]; then
    echo "PASS  $2"
  else
    echo "FAIL  $2 (expected $1 with '$3', got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

one() { # <pass|fail> <name> <text> <yaml>
  local d
  d="$(mktemp -d "$WORK/XXXX")"
  printf '%s\n' "$4" >"$d/a.yaml"
  expect "$1" "$2" "$3" "$d"
}

ports=$'  ports:\n    - port: 80'
one pass "ClusterIP" "No node ports" "$(svc $'  type: ClusterIP\n'"$ports")"
one fail "LoadBalancer" "Service/s is a LoadBalancer" "$(svc $'  type: LoadBalancer\n'"$ports")"
one fail "LoadBalancer without node port allocation" "Service/s is a LoadBalancer" \
  "$(svc $'  type: LoadBalancer\n  allocateLoadBalancerNodePorts: false\n'"$ports")"
one fail "type NodePort" "NodePort at spec.type" "$(svc $'  type: NodePort\n'"$ports")"
one fail "nodePort field" "node port field at spec.ports.0" "$(svc "$ports"$'\n      nodePort: 30080')"
one fail "healthCheckNodePort field" "node port field at spec" \
  "$(svc $'  healthCheckNodePort: 31000\n'"$ports")"
one fail "second document of a file" "NodePort at spec.type" \
  "$(svc $'  type: ClusterIP\n'"$ports"; echo ---; svc $'  type: NodePort\n'"$ports")"
one fail "serviceType of a solver" "NodePort at spec.serviceType" $'kind: X\nspec:\n  serviceType: NodePort'

# Only visible after rendering: the patch is a string inside the kustomization.
d="$(mktemp -d "$WORK/XXXX")"
svc $'  type: ClusterIP\n'"$ports" >"$d/svc.yaml"
cat >"$d/kustomization.yaml" <<'K'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: [svc.yaml]
patches:
  - target: {kind: Service}
    patch: |-
      - op: replace
        path: /spec/type
        value: NodePort
K
expect fail "patch in an overlay" "(rendered): NodePort at spec.type" "$d"

issuer() { # <http01 solver, flow style>
  printf 'apiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata: {name: i}\n'
  printf 'spec: {acme: {solvers: [{dns01: {}}, {http01: %s}]}}\n' "$1"
}
missing="http01 solver without serviceType: ClusterIP at spec.acme.solvers.1.http01"
one pass "gateway solver with ClusterIP" "No node ports" "$(issuer '{gatewayHTTPRoute: {serviceType: ClusterIP}}')"
one pass "ingress solver with ClusterIP" "No node ports" "$(issuer '{ingress: {serviceType: ClusterIP, class: traefik}}')"
one fail "gateway solver without serviceType" "$missing.gatewayHTTPRoute" "$(issuer '{gatewayHTTPRoute: {parentRefs: []}}')"
one fail "ingress solver without serviceType" "$missing.ingress" "$(issuer '{ingress: {class: traefik}}')"
one fail "empty ingress solver" "$missing.ingress" "$(issuer '{ingress: {}}')"

echo 'resources: [missing.yaml]' >"$d/kustomization.yaml"
expect fail "kustomization that does not render" "missing.yaml" "$d"
expect fail "empty directory" "no manifests found" "$(mktemp -d "$WORK/XXXX")"

exit "$fail"
