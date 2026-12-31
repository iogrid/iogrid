#!/usr/bin/env bash
# go-integration.sh — run the coordinator's integration-tagged Go tests against
# a real Postgres and Valkey, and FAIL when one of them is skipped.
#
# The tests call t.Skip when they cannot reach their database, so a plain
# `go test -tags=integration` is green even when nothing was tested.
#
# Usage: scripts/go-integration.sh
#   needs go, jq, psql, Docker (some suites start their own Postgres container)
#   and a THROWAWAY Postgres server; PGHOST, PGPORT, PGUSER and PGPASSWORD
#   default to localhost, 5432, postgres and postgres. And a throwaway Valkey
#   (or Redis) without a password; REDIS_URL defaults to localhost:6379. One
#   package needs an S3 server as well: start this behind scripts/with-s3.sh.
#
# Every package under coordinator/ with a "//go:build integration" test file is
# found and run, so a new one gates by default. Each gets its own empty
# database, because the suites drop each other's tables.
#
# PART=1 to 5 runs only that part of the packages (part_of below), for the five jobs in CI.
# ONLY=<pattern of grep -P> runs only the packages it fits (old-code-on-new-tables.sh).
#
# The tests in go-integration-not-gated.txt are not run; they are printed with
# their reason.
#
# A package may take LIMIT. That is far more than the slowest one needs (tests/startup,
# under 5 minutes), and far less than the 25 minutes of the job, so that Go still says
# which tests hang.
#
# COORDINATOR_DIR, NOT_GATED and LIMIT are overridden by test-go-integration.sh.

set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
COORDINATOR="${COORDINATOR_DIR:-"$HERE/../coordinator"}"
NOT_GATED="${NOT_GATED:-"$HERE/go-integration-not-gated.txt"}"
LIMIT="${LIMIT:-10m}"
export PGHOST="${PGHOST:-localhost}" PGPORT="${PGPORT:-5432}"
export PGUSER="${PGUSER:-postgres}" PGPASSWORD="${PGPASSWORD:-postgres}"
export REDIS_URL="${REDIS_URL:-redis://localhost:6379/0}"
# Each module with its own go.mod, as in the services' Dockerfiles.
export GOWORK=off

# part_of <package> - each part takes about as long as the others. What is named nowhere is in the last one.
part_of() {
  case "$1" in
    services/billing-svc/*) echo 1 ;;
    tests/* | services/payout-svc/*) echo 2 ;;
    services/build-gateway/cmd/* | services/build-gateway/internal/server) echo 3 ;;
    services/build-gateway/*) echo 4 ;;
    *) echo 5 ;;
  esac
}

OUT="$(mktemp)"
trap 'rm -f "$OUT"' EXIT
FAILED=0

# complain <message> — reports a problem; the other packages still run.
complain() {
  echo "::error::$1"
  FAILED=1
}

# tests <action> — the tests in $OUT with that `go test -json` action.
tests() {
  jq -rR --arg action "$1" \
    'fromjson? | select(.Action == $action) | .Test // "(the whole package)"' "$OUT"
}

# hung — the tests that Go cut off at the limit, "TestA (9m58s), TestB (3s)".
hung() {
  jq -rRj 'fromjson? | .Output // empty' "$OUT" \
    | sed -n '/^panic: test timed out/,/^$/s/^\t\t\(Test.*\)/\1/p' | paste -sd '|' | sed 's/|/, /g'
}

# An entry for a test that is gone would exempt a later one with that name.
while read -r pkg test bar reason; do
  case "$pkg" in ''|'#'*) continue ;; esac
  if [ "$bar" != '|' ] || [ -z "$reason" ] \
    || ! grep -qs "^func $test(" "$COORDINATOR/$pkg"/*_test.go; then
    complain "$NOT_GATED: '$pkg $test' needs '<package> <existing test> | <reason>'"
  fi
done <"$NOT_GATED"

mapfile -t PACKAGES < <(cd "$COORDINATOR" \
  && grep -rlE '^//go:build .*\bintegration\b' --include='*_test.go' . \
  | sed -e 's|^\./||' -e 's|/[^/]*$||' | sort -u | grep -P -- "${ONLY:-}")
if [ -n "${PART:-}" ]; then
  for i in "${!PACKAGES[@]}"; do
    [ "$(part_of "${PACKAGES[i]}")" = "$PART" ] || unset "PACKAGES[i]"
  done
fi
if [ "${#PACKAGES[@]}" -eq 0 ]; then
  complain "no integration-tagged test found under $COORDINATOR${PART:+ for part $PART}"
fi

n=0
for pkg in ${PACKAGES[@]+"${PACKAGES[@]}"}; do
  n=$((n + 1))
  db="integration_$n"
  PGOPTIONS='-c client_min_messages=warning' psql -qX -v ON_ERROR_STOP=1 -d postgres \
    -c "DROP DATABASE IF EXISTS $db" -c "CREATE DATABASE $db"
  dsn="postgres://$PGUSER:$PGPASSWORD@$PGHOST:$PGPORT/$db?sslmode=disable"

  not_run="$(awk -v pkg="$pkg" '$1 == pkg { print $2 }' "$NOT_GATED" | paste -sd '|')"
  awk -v pkg="$pkg" '$1 == pkg { print "NOT RUN " $0 }' "$NOT_GATED"

  result=ok
  # Some suites read their own variable instead of DATABASE_URL.
  if ! (cd "$COORDINATOR/$pkg" \
    && DATABASE_URL="$dsn" WORKLOADS_SVC_SRV_DATABASE_URL="$dsn" AUDIT_POSTGRES_DSN="$dsn" \
       WORKLOADS_SVC_DISP_DATABASE_URL="$dsn" BUILD_GATEWAY_TEST_DATABASE_URL="$dsn" \
       go test -tags=integration -count=1 -timeout "$LIMIT" -json ${not_run:+-skip "^($not_run)\$"} .) >"$OUT" 2>&1; then
    cut_off="$(hung)"
    complain "$pkg: ${cut_off:+cut off after $LIMIT, still running: }${cut_off:-tests failed}"
    result=FAIL
  fi
  while IFS= read -r test; do
    complain "$pkg: $test was SKIPPED, so it tested nothing"
    result=FAIL
  done < <(tests skip)

  # Everything the tests printed, but only when somebody has to read it.
  if [ "$result" = FAIL ]; then
    jq -rRj '. as $line | (fromjson? // {Output: "\($line)\n"}) | .Output // empty' "$OUT"
  fi
  printf '%-7s %s: %s tests passed\n' "$result" "$pkg" "$(tests pass | grep -vc '^(' || true)"
done

exit "$FAILED"
