#!/usr/bin/env bash
# server-dry-run.sh — server-side dry-run of a rendered overlay against the
# throwaway kind cluster of k8s-validate. Fails on every error except a webhook
# whose controller is not installed there.
#
# Also fails when a workload does not meet Pod Security `restricted`, which the
# iogrid namespace enforces: the API server accepts such a Deployment with only a
# warning, and then its pods are never created.
#
# Usage: scripts/server-dry-run.sh <rendered.yaml>
# Run the tests: scripts/test-server-dry-run.sh
set -euo pipefail

# Namespaces must exist for a dry-run of what is in them.
for ns in iogrid gateway-system; do
  kubectl create namespace "$ns" --dry-run=client -o yaml | kubectl apply -f -
done
kubectl label namespace iogrid pod-security.kubernetes.io/warn=restricted --overwrite

rc=0
out="$(kubectl apply --dry-run=server -f "$1" 2>&1)" || rc=$?
printf '%s\n' "$out"

if grep -q 'would violate PodSecurity' <<<"$out"; then
  echo "::error::$1: workloads do not meet Pod Security restricted (see the warnings above)"
  exit 1
fi

[[ "$rc" -eq 0 ]] && exit 0
# kubectl failed. Anything that is not a success, a warning or an absent webhook
# counts, so an unknown error message fails too.
real="$(grep -vE '\(server dry run\)$|^Warning: |no endpoints available|connection refused|webhook .* not found' <<<"$out" || true)"
if [[ -n "$real" ]]; then
  echo "::error::$1: the API server rejected it (see above)"
  exit 1
fi
echo "Only webhooks without a controller failed; everything else is valid."
