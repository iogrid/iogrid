#!/usr/bin/env bash
# test-server-dry-run.sh — proves server-dry-run.sh fails when the API server
# rejects something. Uses a stand-in for kubectl: no cluster, no network.
#
# Run: scripts/test-server-dry-run.sh   (exit 0 = all pass)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
cat >"$WORK/kubectl" <<'K'
#!/usr/bin/env bash
if [[ "$*" == *--dry-run=server* ]]; then printf '%s\n' "$FAKE_OUT" >&2; exit "$FAKE_RC"; fi
K
chmod +x "$WORK/kubectl"
fail=0

check() { # <want exit code> <name> <kubectl exit code> <kubectl output>
  local rc=0
  FAKE_RC="$3" FAKE_OUT="$4" PATH="$WORK:$PATH" "$HERE/server-dry-run.sh" x.yaml >/dev/null 2>&1 || rc=$?
  if [[ "$rc" == "$1" ]]; then echo "PASS  $2"; else echo "FAIL  $2 (exit $rc, want $1)"; fail=1; fi
}

ok='service/a created (server dry run)'
psa='Warning: would violate PodSecurity "restricted:latest":'
check 0 "everything accepted" 0 "$ok"
check 1 "unknown field" 1 "$ok"$'\nError from server (BadRequest): error when creating "x.yaml": Service in version "v1" cannot be handled as a Service: strict decoding error: unknown field "spec.ports[0].targetport"'
check 1 "invalid object" 1 "$ok"$'\nThe Service "a" is invalid: spec.ports[0].port: Invalid value: 0: must be between 1 and 65535, inclusive'
check 1 "missing CRD" 1 "$ok"$'\nerror: resource mapping not found for name: "a" namespace: "iogrid" from "x.yaml": no matches for kind "Cluster" in version "postgresql.cnpg.io/v1"'
absent='Error from server (InternalError): error when creating "x.yaml": Internal error occurred: failed calling webhook "vcluster.cnpg.io": no endpoints available for service "cnpg-webhook-service"'
check 0 "only an absent webhook" 1 "$ok"$'\n'"$absent"
check 1 "absent webhook and a real error" 1 "$absent"$'\nThe Service "a" is invalid: spec.type: Unsupported value: "X"'
check 0 "the two known hostPorts" 0 "$psa hostPort (container \"vpn-svc\" uses hostPort 3478)"$'\n'"$psa hostPort (container \"vpn-gateway\" uses hostPort 51820)"
check 1 "another hostPort" 0 "$psa hostPort (container \"web\" uses hostPort 3478)"
check 1 "known hostPort and another violation" 0 "$psa hostPort (container \"vpn-svc\" uses hostPort 3478), runAsNonRoot != true (pod or container \"vpn-svc\" must set securityContext.runAsNonRoot=true)"

exit "$fail"
