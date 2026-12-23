#!/usr/bin/env bash
# Runs a command next to a real gateway-bff and providers-svc, for the browser
# tests that need them (onboard.spec.ts). Needs Go; no database, no containers:
# providers-svc keeps its data in memory without DATABASE_URL.
#
#   bash tests/e2e/with-backend.sh pnpm exec playwright test tests/e2e
set -euo pipefail

[ $# -gt 0 ] || { echo "usage: $0 <command...>" >&2; exit 2; }

services=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../coordinator/services" && pwd)
work=$(mktemp -d)
pids=()
cleanup() {
  status=$?
  [ ${#pids[@]} -eq 0 ] || kill "${pids[@]}" 2>/dev/null || true
  if [ "$status" -ne 0 ]; then
    tail -n 40 "$work"/*.log 2>/dev/null || true
  fi
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT

# The website, both services and the test read these.
export IOGRID_SERVICE_TOKEN=e2e-service-token-not-a-real-secret
export PROVIDERS_SVC_URL=http://127.0.0.1:18091
export IOGRID_GATEWAY_BFF_URL=http://127.0.0.1:18090
# NextAuth reads no session on the server without a database adapter. Sessions
# are signed cookies, so nothing ever connects to this address.
export DATABASE_URL=postgres://nobody@127.0.0.1:9/none

start() { # <service> <port>
  (cd "$services/$1" && GOWORK=off go build -o "$work/$1" "./cmd/$1")
  env -u DATABASE_URL LISTEN_ADDR="127.0.0.1:$2" "$work/$1" >"$work/$1.log" 2>&1 &
  pids+=($!)
  curl -fsS -o /dev/null --retry 30 --retry-delay 1 --retry-all-errors "http://127.0.0.1:$2/readyz"
}
start providers-svc 18091
start gateway-bff 18090

"$@"
