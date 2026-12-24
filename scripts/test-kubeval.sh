#!/usr/bin/env bash
# test-kubeval.sh — proves that kubeval.sh refuses what it should, and that it asks no
# server for a schema.
#
# Run: scripts/test-kubeval.sh   (exit 0 = all pass)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
version="$(sed -n 's/^KUBERNETES=//p' "$HERE/kubeval.sh")"
fail=0

expect() { # <pass|fail> <name> <text the output must contain> <yaml> [variable=value...]
  local out rc=pass
  printf '%s\n' "$4" >"$WORK/m.yaml"
  out="$(env "${@:5}" "$HERE/kubeval.sh" "$WORK/m.yaml" 2>&1)" || rc=fail
  if [[ "$rc" == "$1" && "$out" == *"$3"* ]]; then
    echo "PASS  $2"
  else
    echo "FAIL  $2 (expected $1 with '$3', got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

service() { # <spec lines>
  printf 'apiVersion: v1\nkind: Service\nmetadata:\n  name: s\nspec:\n%s\n' "$1"
}
good="$(service $'  ports:\n    - port: 80')"
issuer=$'apiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata:\n  name: i'

expect pass "a valid Service" "contains a valid Service" "$good"
expect fail "a field that does not exist" "Additional property prot is not allowed" "$(service $'  ports:\n    - port: 80\n      prot: 1')"
expect fail "a value of the wrong type" "Invalid type" "$(service $'  ports:\n    - port: eighty')"
expect fail "a mistake in the second document" "Invalid type" "$good"$'\n---\n'"$(service $'  ports: 80' | sed 's/name: s$/name: t/')"
expect pass "a kind of an operator" "not validated against a schema" "$issuer"
expect fail "a kind that nobody named" "no schema for Lease of coordination.k8s.io/v1: v$version-standalone-strict/lease-coordination-v1.json" \
  $'apiVersion: coordination.k8s.io/v1\nkind: Lease\nmetadata:\n  name: l'
expect fail "an old version of a kind" "no schema for CronJob of batch/v1beta1" $'apiVersion: batch/v1beta1\nkind: CronJob\nmetadata:\n  name: c'
expect fail "an empty manifest" "no object in" ""
expect fail "a folder without schemas" "no schema for Service of v1" "$good" KUBEVAL_SCHEMAS="$WORK"
# curl and kubeval take their proxy from here; nobody listens on port 9. kubeval itself
# is there since the first test.
expect pass "no server can be reached" "contains a valid Service" "$good" \
  http_proxy=http://127.0.0.1:9 https_proxy=http://127.0.0.1:9 HTTPS_PROXY=http://127.0.0.1:9 no_proxy=

exit "$fail"
