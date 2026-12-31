#!/usr/bin/env bash
# test-go-integration.sh — proves that go-integration.sh turns a run red when an
# integration test fails, is skipped, or is not found. Needs go and jq; psql is
# a stand-in and there is no database.
#
# Run: bash scripts/test-go-integration.sh

set -euo pipefail
RUNNER="$(cd "$(dirname "$0")" && pwd)/go-integration.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAILED=0

mkdir "$TMP/bin"
printf '#!/bin/sh\nexit 0\n' >"$TMP/bin/psql"
chmod +x "$TMP/bin/psql"
export PATH="$TMP/bin:$PATH"

# suite <case> <package> <build tag> <test body> — one module with one test.
suite() {
  local dir="$TMP/$1/$2"
  mkdir -p "$dir"
  printf 'module example.test/m\n\ngo 1.23\n' >"$dir/go.mod"
  printf '//go:build %s\n\npackage m\n\nimport (\n\t"os"\n\t"testing"\n)\n\nvar db = os.Getenv("DATABASE_URL")\n\nfunc TestIt(t *testing.T) {\n%s\n}\n' \
    "$3" "$4" >"$dir/it_test.go"
}

# check <case> <expected exit> <text expected in the output> [<limit>]
check() {
  local rc=0 out
  touch "$TMP/$1/not-gated.txt"
  out="$(COORDINATOR_DIR="$TMP/$1" NOT_GATED="$TMP/$1/not-gated.txt" LIMIT="${4:-1m}" bash "$RUNNER" 2>&1)" || rc=$?
  if [ "$rc" -eq "$2" ] && grep -qF -- "$3" <<<"$out"; then
    echo "ok    $1"
  else
    echo "FAIL  $1: exit $rc (want $2), output must contain '$3'"
    sed 's/^/        /' <<<"$out"
    FAILED=1
  fi
}

suite pass services/a/internal/store integration 'if db == "" { t.Skip("no database") }'
suite pass services/unit '!never' 't.Fatal("not an integration test, must not be run")'
check pass 0 'ok      services/a/internal/store: 1 tests passed'

# A new package is found, and gets another database than the first one.
suite two-databases services/a integration 'os.WriteFile("../../db-a", []byte(db), 0o600)'
suite two-databases services/b integration \
  'a, err := os.ReadFile("../../db-a"); if err != nil || string(a) == db { t.Fatal(string(a), db) }'
check two-databases 0 'ok      services/b: 1 tests passed'

suite skipped services/a integration 't.Skip("postgres ping failed")'
suite skipped services/b integration ''
check skipped 1 'services/a: TestIt was SKIPPED'

suite skipped-subtest services/a integration 't.Run("pg", func(t *testing.T) { t.Skip("no database") })'
check skipped-subtest 1 'services/a: TestIt/pg was SKIPPED'

suite fails services/a integration 't.Fatal("want 1 row, got 0")'
check fails 1 'want 1 row, got 0'

# Not the one that was over before.
suite hangs services/a integration 't.Run("quick", func(t *testing.T) {}); t.Run("stuck", func(t *testing.T) { select {} })'
check hangs 1 'services/a: cut off after 2s, still running: TestIt (2s), TestIt/stuck (2s)' 2s

suite does-not-compile services/a integration 'undefined()'
check does-not-compile 1 'undefined: undefined'

suite not-gated services/a integration 't.Fatal("must not be run")'
echo 'services/a TestIt | needs Redis' >"$TMP/not-gated/not-gated.txt"
check not-gated 0 'NOT RUN services/a TestIt | needs Redis'

suite stale-entry services/a integration ''
echo 'services/a TestGone | needs Redis' >"$TMP/stale-entry/not-gated.txt"
check stale-entry 1 "needs '<package> <existing test> | <reason>'"

suite no-reason services/a integration ''
echo 'services/a TestIt' >"$TMP/no-reason/not-gated.txt"
check no-reason 1 "needs '<package> <existing test> | <reason>'"

# Each package is in one part, also one that no part names.
suite part services/billing-svc/internal/a integration ''
suite part services/new integration 't.Fatal("part 5")'
PART=1 check part 0 'ok      services/billing-svc/internal/a: 1 tests passed'
PART=5 check part 1 'part 5'
PART=2 check part 1 'no integration-tagged test found'

ONLY='^services/(?!new$)' check part 0 'ok      services/billing-svc/internal/a: 1 tests passed'
ONLY='^services/old$' check part 1 'no integration-tagged test found'

suite none-found services/unit unit ''
check none-found 1 'no integration-tagged test found'

exit "$FAILED"
