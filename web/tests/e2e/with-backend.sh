#!/usr/bin/env bash
# Runs a command next to a real gateway-bff and providers-svc, for the browser
# tests that need them. Needs Go; no database, no containers:
# providers-svc keeps its data in memory without DATABASE_URL, and identity.mjs
# answers for identity-svc: gateway-bff changes nothing for somebody signed in
# before that service has said that the account is still there.
#
#   bash tests/e2e/with-backend.sh pnpm exec playwright test tests/e2e
set -euo pipefail

[ $# -gt 0 ] || { echo "usage: $0 <command...>" >&2; exit 2; }

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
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

# The website, the services and the test read this and the addresses below.
export IOGRID_SERVICE_TOKEN=e2e-service-token-not-a-real-secret
# NextAuth reads no session on the server without a database adapter. Sessions
# are signed cookies, so nothing ever connects to this address.
export DATABASE_URL=postgres://nobody@127.0.0.1:9/none

build() { # <service>
  (cd "$repo/coordinator/services/$1" && GOWORK=off go build -o "$work/$1" "./cmd/$1")
}
start() { # <service> <the variable for its address> <what runs it...>
  local port _ log=$work/$1.log address=$2
  shift 2
  # Again with another port when somebody has taken this one.
  for _ in 1 2 3; do
    port=$(node --input-type=module -e 'console.log(await (await import(process.argv[1])).freePort())' "$repo/scripts/free-port.mjs")
    env -u DATABASE_URL LISTEN_ADDR="127.0.0.1:$port" "$@" >"$log" 2>&1 &
    pids+=($!)
    # What answers must be this service, not somebody else's: that one may also say nothing.
    for _ in $(seq 60); do
      sleep 0.5
      kill -0 $! 2>/dev/null || break
      if curl -fsS -o /dev/null --max-time 5 "http://127.0.0.1:$port/readyz" 2>/dev/null && kill -0 $! 2>/dev/null; then
        export "$address=http://127.0.0.1:$port"
        return
      fi
    done
    grep -q "address already in use" "$log" || break
  done
  return 1
}
build providers-svc
build gateway-bff
start providers-svc PROVIDERS_SVC_URL "$work/providers-svc"
start identity-svc IDENTITY_SVC_URL node "$repo/web/tests/e2e/identity.mjs"
export IOGRID_IDENTITY_SVC_URL=$IDENTITY_SVC_URL # as the website calls it
start gateway-bff IOGRID_GATEWAY_BFF_URL "$work/gateway-bff"

"$@"
