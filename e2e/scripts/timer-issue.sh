#!/usr/bin/env bash
# timer-issue.sh — nobody looks at the runs that a timer starts. So a job at the end of
# such a workflow keeps one issue for it, open for as long as the workflow is not green:
#
#   red    opens the issue, or adds a line to the open one, with the address of the run
#   green  closes it
#   grey   nothing could be tested (live-vpn.sh): when that has been so for 7 days, it
#          opens the issue or adds a line, and again after every 7 days without a word
#
# Usage: timer-issue.sh, with
#   RESULTS   the results of all jobs that test something: join(needs.*.result, ' ')
#   MISSING   why nothing was tested, for when a job was skipped
#   GH_TOKEN  with `issues: write`, and `actions: read` where a run can be grey
#
# Everybody can read the issue: it names the workflow and the run, no machine, no person.
#
# Tests: test-timer-issue.sh
set -euo pipefail

repo="repos/$GITHUB_REPOSITORY"
run="$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"
title="$GITHUB_WORKFLOW, run by the timer, is not green"
file="${GITHUB_WORKFLOW_REF%%@*}"
file="${file##*/}"
week_ago="$(date -u -d '7 days ago' +%Y-%m-%dT%H:%M:%SZ)"

outcome=green
for result in ${RESULTS:?}; do
  case "$result" in
  success) ;;
  skipped) [ "$outcome" = red ] || outcome=grey ;;
  *) outcome=red ;; # also "cancelled": a job that ran into its time limit
  esac
done

# Anybody can open an issue with this title; only one that a workflow wrote counts.
open="$(gh api -X GET "$repo/issues" --paginate -f state=open -f 'creator=github-actions[bot]' -F per_page=100 |
  jq -r --arg title "$title" '.[] | select(.title == $title and .pull_request == null) | "\(.number) \(.updated_at)"')"
read -r number updated <<<"$open"
echo "$outcome; the open issue: ${number:-none}"

say() { # <text>
  if [ -n "$number" ]; then
    gh api "$repo/issues/$number/comments" --silent -f body="$1"
  else
    gh api "$repo/issues" --silent -f title="$title" -f body="$1

The next runs add a line here when they are red, and the first green one closes this issue (\`e2e/scripts/timer-issue.sh\`)."
  fi
  echo "said: $1"
}

case "$outcome" in
red) say "Red: $run" ;;
green)
  if [ -n "$number" ]; then
    say "Green again: $run"
    gh api -X PATCH "$repo/issues/$number" --silent -f state=closed -f state_reason=completed
  fi
  ;;
grey)
  tested="$(gh api -X GET "$repo/actions/workflows/$file/runs" -f event=schedule -f status=completed -f "created=>=$week_ago" -F per_page=100 |
    jq '[.workflow_runs[] | select(.conclusion == "success" or .conclusion == "failure")] | length')"
  if [ "$tested" -eq 0 ] && [[ -z "$number" || "$updated" < "$week_ago" ]]; then
    say "No run has tested anything for 7 days: ${MISSING:?}. The newest: $run"
  fi
  ;;
esac
