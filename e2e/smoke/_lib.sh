# Shared smoke-flow helpers. Source this from each flow with:
#   . "$(dirname "$0")/_lib.sh"
#
# Convention: every flow MUST exit 0 on assertion success, non-zero on
# failure. The runner captures stdout/stderr into <name>.log; print
# tracing freely.

set -euo pipefail

NS=${NAMESPACE:-iogrid}
KUBECTL="kubectl -n $NS"

# IOGRID_SERVICE_TOKEN in manifests/services: what in-cluster callers send.
SERVICE_AUTH='Authorization: Bearer e2e-service-token-not-a-real-secret'

# When this flow began. --since-time counts whole seconds, so let the second
# of the previous flow's last log line pass first.
sleep 1
FLOW_START=$(date -u +%Y-%m-%dT%H:%M:%SZ)

# Pretty logger.
flow_log() {
  printf '%s [%s] %s\n' "$(date -u +%H:%M:%SZ)" "${FLOW_NAME:-flow}" "$*"
}

# fail "<msg>" — prints to stderr and exits 1.
fail() {
  printf '%s [%s] FAIL: %s\n' "$(date -u +%H:%M:%SZ)" "${FLOW_NAME:-flow}" "$*" >&2
  exit 1
}

# assert_eq <actual> <expected> <context>
assert_eq() {
  if [ "$1" != "$2" ]; then
    fail "expected [$2] got [$1] — $3"
  fi
}

# wait_for_pod_ready <app-label> [timeout-sec=120]
wait_for_pod_ready() {
  local label=$1
  local timeout=${2:-120}
  $KUBECTL wait --for=condition=Ready pod \
    -l "app.kubernetes.io/name=$label" --timeout="${timeout}s"
}

# wait_for_url <url> [timeout-sec=60] — keeps probing until 2xx.
wait_for_url() {
  local url=$1
  local timeout=${2:-60}
  local deadline=$(( $(date +%s) + timeout ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if curl -fsS -o /dev/null -w '%{http_code}' "$url" 2>/dev/null | grep -qE '^(2|3)..'; then
      return 0
    fi
    sleep 1
  done
  fail "timeout waiting for $url"
}

# port_forward <service> <local-port>:<remote-port> — backgrounds kubectl
# port-forward, waits until it listens, and prints its pid. Caller is
# responsible for kill.
port_forward() {
  local svc=$1
  local ports=$2
  local log="/tmp/pf-$svc-${ports%%:*}.log"
  : >"$log"
  $KUBECTL port-forward "svc/$svc" "$ports" >"$log" 2>&1 &
  local pid=$!
  for _ in $(seq 1 75); do
    if grep -q '^Forwarding from' "$log"; then
      echo "$pid"
      return 0
    fi
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.2
  done
  cat "$log" >&2
  kill "$pid" 2>/dev/null || true
  fail "port-forward $svc $ports failed to start"
}

# wait_for_log <app-label> <jq filter> — waits up to 15s for a structured
# log line of this flow that matches the filter, and prints it. Lines from
# before the flow do not count: an earlier smoke run on the same cluster
# leaves the same audit events behind.
wait_for_log() {
  local line
  for _ in $(seq 1 15); do
    line=$($KUBECTL logs -l "app.kubernetes.io/name=$1" --tail=1000 \
      --since-time="$FLOW_START" | jq -cR "fromjson? | select($2)" | tail -1)
    if [ -n "$line" ]; then
      echo "$line"
      return 0
    fi
    sleep 1
  done
  return 1
}

# Cleanup all port-forwards on exit. Each flow registers its pids via
# add_pf_pid <pid>.
PF_PIDS=()
add_pf_pid() { PF_PIDS+=("$1"); }
cleanup_pf() {
  for p in "${PF_PIDS[@]}"; do kill "$p" 2>/dev/null || true; done
}
trap cleanup_pf EXIT
