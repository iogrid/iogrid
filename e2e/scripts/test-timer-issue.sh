#!/usr/bin/env bash
# Tests timer-issue.sh with a stand-in for gh, and how the workflows use it: no network.
# Needs jq and yq v4.
#
# Run: bash e2e/scripts/test-timer-issue.sh   (exit 0 = all pass)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORKFLOWS="$HERE/../../.github/workflows"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0

# The stand-in answers the two questions from the variables ISSUES and RUNS, and writes
# down what it is asked to change.
mkdir "$WORK/bin"
cat >"$WORK/bin/gh" <<'EOF'
#!/usr/bin/env bash
case "$*" in
"api -X GET repos/o/r/issues --paginate -f state=all -f creator=github-actions[bot] "*) echo "$ISSUES" ;;
"api -X GET repos/o/r/actions/workflows/smoke.yml/runs -f event=schedule -f status=completed "*) echo "$RUNS" ;;
*"${REFUSE:-nothing is refused}"*) exit 1 ;;
"api repos/o/r/issues --silent "* | "api repos/o/r/issues/"*"/comments --silent "* | "api -X PATCH repos/o/r/issues/"*)
  echo "${*//$'\n'/ }" >>"$WORK/changes" ;;
*) echo "not expected: gh $*" >&2; exit 9 ;;
esac
EOF
chmod +x "$WORK/bin/gh"
export WORK PATH="$WORK/bin:$PATH" GITHUB_REPOSITORY=o/r GITHUB_RUN_ID=7 GITHUB_SERVER_URL=https://example.org
export GITHUB_WORKFLOW="the smoke" GITHUB_WORKFLOW_REF=o/r/.github/workflows/smoke.yml@refs/heads/main

ago() { date -u -d "$1 ago" +%Y-%m-%dT%H:%M:%SZ; }
issue() { # <number> <last changed> [title] [pull request] [closed at]
  jq -nc --arg t "${3:-the smoke, run by the timer, is not green}" --arg u "$2" --argjson n "$1" --argjson p "${4:-null}" --arg c "${5:-}" \
    '{number: $n, title: $t, updated_at: $u, pull_request: $p} + if $c == "" then {state: "open"} else {state: "closed", closed_at: $c} end'
}
runs() { # <conclusion>...
  jq -nc '{workflow_runs: ($ARGS.positional | map({conclusion: .}))}' --args "$@"
}

RUN=https://example.org/o/r/actions/runs/7
NEW="api repos/o/r/issues --silent -f title=the smoke, run by the timer, is not green -f body="
LINE="api repos/o/r/issues/5/comments --silent -f body="
CLOSE="api -X PATCH repos/o/r/issues/5 --silent -f state=closed -f state_reason=completed"
REOPEN="api -X PATCH repos/o/r/issues/5 --silent -f state=open"
NOT_TESTED="No run has tested anything for 7 days: no machine. The newest: $RUN"

check() { # <name> <results> <the issues> <the runs of the week> <wanted: 0|1> <each wanted change, by its start>...
  local rc=0 ok=1 i got=() wanted=("${@:6}")
  : >"$WORK/changes"
  RESULTS="$2" MISSING="no machine" ISSUES="[$3]" RUNS="$4" bash "$HERE/timer-issue.sh" >"$WORK/log" 2>&1 || rc=1
  mapfile -t got <"$WORK/changes"
  [ "$rc" -eq "$5" ] && [ "${#got[@]}" -eq "${#wanted[@]}" ] || ok=0
  for ((i = 0; ok && i < ${#got[@]}; i++)); do
    [[ "${got[i]}" == "${wanted[i]}"* ]] || ok=0
  done
  if [ "$ok" -eq 1 ]; then
    echo "PASS  $1"
  else
    printf 'FAIL  %s: exit %s\n' "$1" "$rc"
    sed 's/^/        /' "$WORK/changes" "$WORK/log"
    fail=1
  fi
}

none="$(runs)"
mine="$(issue 5 "$(ago '1 hour')")"
yesterday="$(issue 5 "$(ago '25 hours')")"
old="$(issue 5 "$(ago '8 days')")"
# Somebody wrote under the closed ones a moment ago.
closed="$(issue 5 "$(ago '1 minute')" "" null "$(ago '1 hour')")"
closed_yesterday="$(issue 5 "$(ago '1 minute')" "" null "$(ago '25 hours')")"
closed_long="$(issue 5 "$(ago '1 minute')" "" null "$(ago '8 days')")"
others="$(issue 3 "$(ago '1 hour')" "another smoke, run by the timer, is not green"),$(issue 4 "$(ago '1 hour')" "" '{"url":"x"}')"

check "red: opens the issue" "success failure" "" "$none" 0 "${NEW}Red: $RUN"
check "red with the open issue, on the same day: nothing to say" "success failure" "$others,$mine" "$none" 0
check "red with the open issue, a day later: one more line, no second issue" "success failure" "$others,$yesterday" "$none" 0 "${LINE}Red: $RUN"
check "red, closed on the same day: nothing to say" "success failure" "$closed" "$none" 0
check "red, closed a day ago: the same issue again" "success failure" "$closed_yesterday" "$none" 0 "$REOPEN" "${LINE}Red: $RUN"
check "red with other open issues: they are not touched" "success failure" "$others" "$none" 0 "${NEW}Red: $RUN"
check "red before the smoke, which is skipped then" "failure skipped" "" "$none" 0 "${NEW}Red: $RUN"
check "a job that hung to its time limit is red" "success cancelled" "" "$none" 0 "${NEW}Red: $RUN"
check "green: nothing to say" "success success" "$others" "$none" 0
check "green with the closed issue: nothing to say" "success success" "$closed_yesterday" "$none" 0
check "green with the open issue, on the same day: nothing to say" "success success" "$mine" "$none" 0
check "green with the open issue, a day later: closes it" "success success" "$yesterday" "$none" 0 "${LINE}Green again: $RUN" "$CLOSE"
check "grey, tested in this week: nothing to say" "success skipped" "" "$(runs cancelled success cancelled)" 0
check "grey, red in this week: nothing to say" "success skipped" "$mine" "$(runs cancelled failure)" 0
check "grey for 7 days: opens the issue" "success skipped" "" "$(runs cancelled cancelled)" 0 "$NEW$NOT_TESTED"
check "the control plane is off for 7 days: the same" "skipped skipped" "" "$(runs cancelled)" 0 "$NEW$NOT_TESTED"
check "grey for 7 days, the issue says something new: no line" "success skipped" "$mine" "$(runs cancelled)" 0
check "grey for 7 days, the issue is silent for as long: a line" "success skipped" "$old" "$(runs cancelled)" 0 "$LINE$NOT_TESTED"
check "grey for 7 days, closed in this week: nothing to say" "success skipped" "$closed_yesterday" "$(runs cancelled)" 0
check "grey for 7 days, closed before: the same issue again" "success skipped" "$closed_long" "$(runs cancelled)" 0 "$REOPEN" "$LINE$NOT_TESTED"
check "no results: a failure" "" "" "$none" 1
check "GitHub's answer is no list of issues: a failure" "success failure" '}' "$none" 1
check "GitHub's answer has no runs: a failure" "success skipped" "" '{"message":"no"}' 1
REFUSE="--silent" check "GitHub refuses the change: a failure" "success failure" "" "$none" 1

# The workflows. A job that is not reported, or a second one that may write issues, is a
# mistake that no run shows. So is a step without a time limit: when it hangs, the job
# runs into its own limit, and GitHub calls that "cancelled", as if nothing was tested.
users=0
for file in "$WORKFLOWS"/*.yml; do
  grep -q scripts/timer-issue.sh "$file" || continue
  users=$((users + 1))
  wrong="$(yq -o=json "$file" | jq -r '
    .jobs as $jobs
    | ($jobs | to_entries | map(select(any(.value.steps[]; .run // "" | contains("scripts/timer-issue.sh")))) | first) as $report
    | ([$report.value.needs] | flatten) as $tested
    | (if .permissions != {contents: "read"} then "the workflow has other permissions than reading its files" else empty end),
      ($jobs | to_entries[] | .key as $job
        | (if .value.permissions.issues != null and $job != $report.key then "\($job) may touch issues" else empty end),
          (if $job != $report.key and ($tested | index($job) | not) and ([.value.needs] | flatten | index($report.key) | not)
            then "\($job) is not reported" else empty end)),
      (($tested + [$report.key])[] | . as $job | $jobs[$job]
        | (if any(.steps[]; ."timeout-minutes" == null) then "\($job) has a step without a time limit"
          elif ([.steps[]."timeout-minutes"] | add) >= ."timeout-minutes" then "\($job) has a time limit that its steps can reach"
          else empty end))')"
  if [ -z "$wrong" ]; then
    echo "PASS  ${file##*/}"
  else
    printf 'FAIL  %s\n%s\n' "${file##*/}" "$wrong"
    fail=1
  fi
done
[ "$users" -gt 0 ] || {
  echo "FAIL  no workflow uses timer-issue.sh"
  fail=1
}

exit "$fail"
