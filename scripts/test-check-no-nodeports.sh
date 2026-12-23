#!/usr/bin/env bash
# test-check-no-nodeports.sh — proves check-no-nodeports.sh catches each kind of
# node port and each hostPort that cannot roll out, and passes clean manifests.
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

# hostPort: one pod per node, so nothing may ever need a second one.
deploy() { # <replicas> <strategy, flow style>
  printf 'apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d, namespace: n}\n'
  printf 'spec:\n  replicas: %s\n  strategy: %s\n' "$1" "$2"
  printf '  template: {spec: {containers: [{name: c, ports: [{containerPort: 53, hostPort: 53, protocol: UDP}]}]}}\n'
}
one pass "hostPort with Recreate" "No node ports" "$(deploy 1 '{type: Recreate}')"
one pass "hostPort without surge" "No node ports" \
  "$(deploy 1 '{type: RollingUpdate, rollingUpdate: {maxSurge: 0, maxUnavailable: 1}}')"
one fail "hostPort with surge" "starts the new pod before" \
  "$(deploy 1 '{type: RollingUpdate, rollingUpdate: {maxSurge: 1}}')"
one fail "hostPort with the default strategy" "starts the new pod before" "$(deploy 1 '{}')"
one fail "hostPort with two replicas" "more than one replica" "$(deploy 2 '{type: Recreate}')"

with() { # <pass|fail> <name> <text> <second object>
  local d
  d="$(mktemp -d "$WORK/XXXX")"
  { deploy 1 '{type: Recreate}'; echo ---; printf '%s\n' "$4"; } >"$d/a.yaml"
  echo 'resources: [a.yaml]' >"$d/kustomization.yaml"
  expect "$1" "$2" "$3" "$d"
}
hpa() { # <max replicas>
  printf 'apiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata: {name: h, namespace: n}\n'
  printf 'spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: d}, minReplicas: 1, maxReplicas: %s}\n' "$1"
}
ns() { # <enforce level>
  printf 'apiVersion: v1\nkind: Namespace\nmetadata: {name: n, labels: {pod-security.kubernetes.io/enforce: %s}}\n' "$1"
}
with pass "hostPort with an HPA capped at 1" "No node ports" "$(hpa 1)"
with fail "hostPort with an HPA above 1" "HorizontalPodAutoscaler/h may add" "$(hpa 2)"
with pass "hostPort in a privileged namespace" "No node ports" "$(ns privileged)"
with fail "hostPort in a baseline namespace" "level baseline of Namespace/n rejects" "$(ns baseline)"
with fail "hostPort in a restricted namespace" "level restricted of Namespace/n rejects" "$(ns restricted)"

echo 'resources: [missing.yaml]' >"$d/kustomization.yaml"
expect fail "kustomization that does not render" "missing.yaml" "$d"
expect fail "empty directory" "no manifests found" "$(mktemp -d "$WORK/XXXX")"

exit "$fail"
