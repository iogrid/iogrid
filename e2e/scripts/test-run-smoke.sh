#!/usr/bin/env bash
# test-run-smoke.sh — proves that run-smoke.sh can turn a run red (#824).
# Needs no cluster. Run: bash e2e/scripts/test-run-smoke.sh

set -euo pipefail
RUNNER="$(cd "$(dirname "$0")" && pwd)/run-smoke.sh"
unset GITHUB_STEP_SUMMARY
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAILED=0

# check <case> <expected-exit> <text expected in the output>
check() {
  local rc=0 out
  out="$(SMOKE_DIR="$TMP/$1" bash "$RUNNER" "$TMP/$1/out" 2>&1)" || rc=$?
  if [ "$rc" -eq "$2" ] && grep -qF -- "$3" <<<"$out"; then
    echo "ok    $1"
  else
    echo "FAIL  $1: exit $rc (want $2), output must contain '$3'"
    sed 's/^/        /' <<<"$out"
    FAILED=1
  fi
}
flow() { mkdir -p "$TMP/$1"; printf '%s\n' "$3" >"$TMP/$1/$2.sh"; }

flow all-pass a 'exit 0'
flow all-pass _lib 'exit 1'
check all-pass 0 'Total: 1  Passed: 1  Failed: 0'

flow one-fails a 'exit 0'
flow one-fails b 'echo "expected <200> got \"500\""; exit 7'
flow one-fails c 'exit 0'
check one-fails 1 'Total: 3  Passed: 2  Failed: 1'
grep -qF 'message="expected &lt;200&gt; got &quot;500&quot;"' "$TMP/one-fails/out/junit.xml" \
  || { echo "FAIL  one-fails: junit.xml lacks the failure message"; FAILED=1; }

flow not-gated a 'exit 0'
flow not-gated b 'touch "$(dirname "$0")/ran"; exit 1'
echo 'b | needs a provider' >"$TMP/not-gated/not-gated.txt"
check not-gated 0 'SKIPPED (not gated) — needs a provider'
[ ! -e "$TMP/not-gated/ran" ] || { echo "FAIL  not-gated: the flow was run"; FAILED=1; }

flow only-skipped b 'exit 0'
echo 'b | needs a provider' >"$TMP/only-skipped/not-gated.txt"
check only-skipped 1 'an empty run is not a pass'

flow stale-entry a 'exit 0'
echo 'gone | was removed' >"$TMP/stale-entry/not-gated.txt"
check stale-entry 1 "needs '<existing flow> | <reason>'"

flow no-reason a 'exit 0'
echo 'a' >"$TMP/no-reason/not-gated.txt"
check no-reason 1 "needs '<existing flow> | <reason>'"

exit "$FAILED"
