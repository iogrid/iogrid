#!/usr/bin/env bash
# run-smoke.sh — run every flow in smoke/, capture stdout/stderr, emit a
# JUnit XML, and FAIL (exit 1) when any flow fails.
#
# Usage: run-smoke.sh <output-dir>
#
# Every smoke/*.sh gates, except the ones listed with a reason in
# smoke/not-gated.txt ("<flow> | <reason>"). Those are not run: they are
# reported as SKIPPED in the matrix and the JUnit file, never as a pass.
# A new flow therefore gates by default. Files starting with "_" are
# libraries, not flows.
#
# SMOKE_DIR overrides the flow directory (used by test-run-smoke.sh).

set -euo pipefail
OUT_DIR=${1:-./out/smoke}
SMOKE_DIR=${SMOKE_DIR:-"$(cd "$(dirname "$0")"/../smoke && pwd)"}
NOT_GATED="$SMOKE_DIR/not-gated.txt"
mkdir -p "$OUT_DIR"

# reason_not_gated <flow> — prints the reason, empty when the flow gates.
reason_not_gated() {
  [ -f "$NOT_GATED" ] || return 0
  awk -F' [|] ' -v flow="$1" '!/^#/ && $1 == flow { print $2 }' "$NOT_GATED"
}

# A stale entry would silently exempt a flow that is re-added later.
if [ -f "$NOT_GATED" ]; then
  while IFS= read -r line; do
    case "$line" in ''|'#'*) continue ;; esac
    name="${line%% | *}"
    if [ "$name" = "$line" ] || [ ! -f "$SMOKE_DIR/$name.sh" ]; then
      echo "ERROR: $NOT_GATED: '$line' needs '<existing flow> | <reason>'" >&2
      exit 1
    fi
  done <"$NOT_GATED"
fi

# All flows ALWAYS run — a failure doesn't short-circuit, so the JUnit
# report captures the full matrix.
TOTAL=0
PASS=0
FAIL=0
SKIP=0
declare -a CASES=()

start_ts=$(date +%s)

for f in "$SMOKE_DIR"/*.sh; do
  name="$(basename "$f" .sh)"
  case "$name" in _*) continue ;; esac
  TOTAL=$((TOTAL + 1))
  printf '\n==> smoke: %s\n' "$name"
  reason="$(reason_not_gated "$name")"
  if [ -n "$reason" ]; then
    echo "    SKIPPED (not gated) — $reason"
    SKIP=$((SKIP + 1))
    CASES+=("$name|0|SKIPPED|$reason")
    continue
  fi
  log="$OUT_DIR/$name.log"
  t0=$(date +%s)
  rc=0
  bash "$f" >"$log" 2>&1 || rc=$?
  t1=$(date +%s)
  dur=$((t1 - t0))
  if [ $rc -eq 0 ]; then
    echo "    PASS ($dur s)"
    PASS=$((PASS + 1))
    CASES+=("$name|$dur|PASS|")
  else
    echo "    FAIL (exit $rc, $dur s) — see $log"
    FAIL=$((FAIL + 1))
    last_err="$(tail -1 "$log" | head -c 240)"
    CASES+=("$name|$dur|FAIL|$last_err")
  fi
done

end_ts=$(date +%s)
total_dur=$((end_ts - start_ts))

xml_escape() {
  sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&quot;/g' <<<"$1"
}

# --- emit JUnit XML --------------------------------------------------------
junit="$OUT_DIR/junit.xml"
{
  echo '<?xml version="1.0" encoding="UTF-8"?>'
  printf '<testsuites name="iogrid-e2e" tests="%d" failures="%d" skipped="%d" time="%d">\n' \
    "$TOTAL" "$FAIL" "$SKIP" "$total_dur"
  printf '  <testsuite name="smoke" tests="%d" failures="%d" skipped="%d" time="%d">\n' \
    "$TOTAL" "$FAIL" "$SKIP" "$total_dur"
  for c in ${CASES[@]+"${CASES[@]}"}; do
    IFS='|' read -r n d r e <<<"$c"
    printf '    <testcase name="%s" classname="smoke" time="%s">\n' "$n" "$d"
    case "$r" in
      FAIL)    printf '      <failure message="%s"/>\n' "$(xml_escape "$e")" ;;
      SKIPPED) printf '      <skipped message="%s"/>\n' "$(xml_escape "$e")" ;;
    esac
    echo '    </testcase>'
  done
  echo '  </testsuite>'
  echo '</testsuites>'
} >"$junit"

# --- summary matrix --------------------------------------------------------
echo
echo "===== iogrid e2e smoke matrix ====="
printf '%-30s %-7s %-6s\n' "TEST" "RESULT" "SECS"
printf '%-30s %-7s %-6s\n' "----" "------" "----"
for c in ${CASES[@]+"${CASES[@]}"}; do
  IFS='|' read -r n d r e <<<"$c"
  printf '%-30s %-7s %-6s\n' "$n" "$r" "$d"
done
echo
echo "Total: $TOTAL  Passed: $PASS  Failed: $FAIL  Not gated: $SKIP  Duration: ${total_dur}s"
echo "JUnit: $junit"
echo "Logs:  $OUT_DIR/<name>.log"
echo "==================================="

if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  {
    echo '## e2e smoke results'
    echo
    echo '| Flow | Result | Seconds | Detail |'
    echo '|---|---|---|---|'
    for c in ${CASES[@]+"${CASES[@]}"}; do
      IFS='|' read -r n d r e <<<"$c"
      printf '| %s | %s | %s | %s |\n' "$n" "$r" "$d" "${e//|/\\|}"
    done
  } >>"$GITHUB_STEP_SUMMARY"
fi

if [ "$FAIL" -gt 0 ]; then
  echo "ERROR: $FAIL flow(s) failed" >&2
  exit 1
fi
if [ "$PASS" -eq 0 ]; then
  echo "ERROR: no flow ran — an empty run is not a pass" >&2
  exit 1
fi
