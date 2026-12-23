#!/usr/bin/env bash
# check-no-nodeports.sh — fails if any manifest uses or would be given a node
# port.
#
# Checks every YAML file as written and every kustomization as rendered, so
# neither an unreferenced file nor an overlay patch slips through. Violations:
#   - the value NodePort anywhere (Service type, cert-manager serviceType, ...)
#   - a nodePort or healthCheckNodePort field
#   - ANY LoadBalancer Service. Kubernetes gives it node ports by itself, and
#     with externalTrafficPolicy: Local a healthCheckNodePort that no field
#     turns off.
#   - a cert-manager http01 solver without serviceType: ClusterIP. cert-manager
#     then creates a NodePort Service for every challenge.
#
# Not covered: e2e/ (its kind fixtures still use NodePort Services) and Services
# that a controller creates (Gateway API, the k3s Traefik chart).
#
# Usage: scripts/check-no-nodeports.sh [dir...]     (default: infra gitops)
# Needs kubectl and yq v4. Run the tests: scripts/test-check-no-nodeports.sh
set -euo pipefail

if [[ $# -eq 0 ]]; then
  cd "$(dirname "${BASH_SOURCE[0]}")/.."
  set -- infra gitops
fi

RULES='
  (.. | select(tag == "!!str" and . == "NodePort") | "NodePort at " + (path | join("."))),
  (.. | select(tag == "!!map" and (has("nodePort") or has("healthCheckNodePort"))) | "node port field at " + (path | join("."))),
  (.. | select(tag == "!!map" and .kind == "Service" and .spec.type == "LoadBalancer")
    | "Service/" + .metadata.name + " is a LoadBalancer"),
  (.. | select(tag == "!!map" and has("http01")) | .http01 | (.gatewayHTTPRoute, .ingress)
    | select(tag == "!!map" and .serviceType != "ClusterIP")
    | "http01 solver without serviceType: ClusterIP at " + (path | join(".")))
'

bad=0
report() { # <where> <violations>
  [[ -z "$2" ]] && return 0
  bad=1
  while IFS= read -r line; do echo "::error::$1: $line"; done <<<"$2"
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
  rendered=$((rendered + 1))
done < <(find "$@" -type f -name kustomization.yaml -print0 | sort -z)

if [[ "$files" -eq 0 ]]; then
  echo "::error::no manifests found in: $*"
  exit 1
fi
[[ "$bad" -eq 0 ]] || exit 1
echo "No node ports in $files files and $rendered rendered kustomizations."
