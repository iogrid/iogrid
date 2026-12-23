#!/usr/bin/env bash
# check-no-nodeports.sh — fails if any manifest uses or would be given a node
# port, or publishes a hostPort in a way that cannot roll out.
#
# Checks every YAML file as written and every kustomization as rendered, so
# neither an unreferenced file nor an overlay patch slips through. Violations:
#   - the value NodePort anywhere (Service type, cert-manager serviceType, ...)
#   - a nodePort or healthCheckNodePort field
#   - ANY LoadBalancer Service. Kubernetes gives it node ports by itself, and
#     with externalTrafficPolicy: Local a healthCheckNodePort that no field
#     turns off. Publish the port with a hostPort on the pod instead.
#   - a Deployment with a hostPort that needs two pods on one node: more than
#     one replica, a surge during a roll, or an HPA that may add a pod. The
#     second pod stays Pending.
#   - a hostPort in a namespace whose Pod Security `enforce` label rejects it.
#     Deployments are still accepted there, only their pods never appear.
#
# Not covered: e2e/ (its kind fixtures still use NodePort Services), a
# cert-manager http01 solver without serviceType, which defaults to NodePort,
# and Services that a controller creates (Gateway API, the k3s Traefik chart).
#
# Usage: scripts/check-no-nodeports.sh [dir...]     (default: infra gitops)
# Needs kubectl and yq v4. Run the tests: scripts/test-check-no-nodeports.sh
set -euo pipefail

if [[ $# -eq 0 ]]; then
  cd "$(dirname "${BASH_SOURCE[0]}")/.."
  set -- infra gitops
fi

HOSTPORT_DEPLOYMENT='select(tag == "!!map" and .kind == "Deployment"
  and ([.spec.template.spec.containers[].ports[] | select(has("hostPort"))] | length) > 0)'

RULES='
  (.. | select(tag == "!!str" and . == "NodePort") | "NodePort at " + (path | join("."))),
  (.. | select(tag == "!!map" and (has("nodePort") or has("healthCheckNodePort"))) | "node port field at " + (path | join("."))),
  (.. | select(tag == "!!map" and .kind == "Service" and .spec.type == "LoadBalancer")
    | "Service/" + .metadata.name + " is a LoadBalancer"),
  (.. | '"$HOSTPORT_DEPLOYMENT"' | select(.spec.replicas > 1)
    | "Deployment/" + .metadata.name + " has a hostPort and more than one replica"),
  (.. | '"$HOSTPORT_DEPLOYMENT"' | select(.spec.strategy.type != "Recreate" and .spec.strategy.rollingUpdate.maxSurge != 0)
    | "Deployment/" + .metadata.name + " has a hostPort but starts the new pod before the old one stops")
'

bad=0
report() { # <where> <violations>
  [[ -z "$2" ]] && return 0
  bad=1
  while IFS= read -r line; do echo "::error::$1: $line"; done <<<"$2"
}

# Violations that need more than one object: a hostPort Deployment against the
# HPAs and Namespaces rendered with it.
related() { # <rendered yaml>
  local names name ns
  names="$(yq -N "$HOSTPORT_DEPLOYMENT"' | .metadata.name + " " + (.metadata.namespace // "default")' <<<"$1")"
  while read -r name ns; do
    [[ -n "$name" ]] || continue
    NAME="$name" yq -N 'select(.kind == "HorizontalPodAutoscaler" and .spec.scaleTargetRef.name == strenv(NAME) and .spec.maxReplicas > 1)
      | "HorizontalPodAutoscaler/" + .metadata.name + " may add a second pod with the same hostPort"' <<<"$1"
    NAME="$name" NS="$ns" yq -N 'select(.kind == "Namespace" and .metadata.name == strenv(NS))
      | .metadata.labels["pod-security.kubernetes.io/enforce"] | select(. == "baseline" or . == "restricted")
      | "Pod Security level " + . + " of Namespace/" + strenv(NS) + " rejects the hostPort of Deployment/" + strenv(NAME)' <<<"$1"
  done <<<"$names"
}

files=0
while IFS= read -r -d '' f; do
  found="$(yq -N "$RULES" "$f")"
  report "$f" "$found"
  files=$((files + 1))
done < <(find "$@" -type f \( -name '*.yaml' -o -name '*.yml' \) -print0 | sort -z)

rendered=0
while IFS= read -r -d '' k; do
  dir="$(dirname "$k")"
  out="$(kubectl kustomize "$dir")"
  found="$(yq -N "$RULES" <<<"$out")"
  report "$dir (rendered)" "$found"
  found="$(related "$out")"
  report "$dir (rendered)" "$found"
  rendered=$((rendered + 1))
done < <(find "$@" -type f -name kustomization.yaml -print0 | sort -z)

if [[ "$files" -eq 0 ]]; then
  echo "::error::no manifests found in: $*"
  exit 1
fi
[[ "$bad" -eq 0 ]] || exit 1
echo "No node ports in $files files and $rendered rendered kustomizations."
