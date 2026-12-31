#!/usr/bin/env bash
# Tests live-vpn.sh with stand-ins for curl and gh: no network.
#
# Run: bash e2e/scripts/test-live-vpn.sh   (exit 0 = all pass)
set -euo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/live-vpn.sh"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0

mkdir "$WORK/bin"
# shellcheck disable=SC2016 # the stand-ins read these, not this script
{
  printf '#!/bin/sh\n[ -n "$ANSWER" ] || exit 22\nprintf "%%s" "$ANSWER"\n' >"$WORK/bin/curl"
  printf '#!/bin/sh\necho "$*" >>"$WORK/gh"\nexit "${GH_EXIT:-0}"\n' >"$WORK/bin/gh"
}
chmod +x "$WORK/bin/curl" "$WORK/bin/gh"
export WORK PATH="$WORK/bin:$PATH" COORDINATOR=https://api.example.org CANCEL_WAIT=0
export GITHUB_OUTPUT="$WORK/output" GITHUB_STEP_SUMMARY="$WORK/summary" GITHUB_RUN_ID=7 GITHUB_REPOSITORY=o/r

check() { # <name> <wanted> <got>
  if [ "$2" = "$3" ]; then
    echo "PASS  $1"
  else
    printf 'FAIL  %s\n  wanted: %s\n  got:    %s\n' "$1" "$2" "$3"
    fail=1
  fi
}

look() { # <name> <answer of the API> <credentials> <wanted exit> <wanted output>
  local rc=0
  : >"$GITHUB_OUTPUT"
  ANSWER="$2" CREDENTIALS="$3" bash "$SCRIPT" look >/dev/null 2>&1 || rc=$?
  check "$1" "$4 $5" "$([ "$rc" -eq 0 ] && echo runs || echo fails) $(paste -sd' ' "$GITHUB_OUTPUT")"
}

regions() { # <region>=<machines online>...
  jq -n '{regions: [$ARGS.positional[] | split("=") | {region: .[0], healthy_providers: (.[1] | tonumber)}]}' --args "$@"
}

look "Frankfurt is online: always that one" "$(regions ca-toronto=5 de-frankfurt=1)" true runs "region=de-frankfurt missing="
look "Frankfurt is not: the first that is" "$(regions de-frankfurt=0 ca-toronto=0 fr-paris=1 ie-dublin=2)" true runs "region=fr-paris missing="
look "Frankfurt is not in the list" "$(regions ie-dublin=2)" true runs "region=ie-dublin missing="
look "no machine is online" "$(regions de-frankfurt=0 ca-toronto=0)" true fails ""
look "no region at all" "$(regions)" true fails ""
look "no region at all, no credentials" "$(regions)" false fails ""
look "no credentials" "$(regions de-frankfurt=1)" false runs \
  "region=de-frankfurt missing=the secrets VPN_SMOKE_API_KEY and VPN_SMOKE_CUSTOMER_ID are not set"
look "the API does not answer" '' true fails ""
look "an answer without a list" '{"error":"internal"}' true fails ""
look "an answer that is no JSON" '<html>' true fails ""

for gh_exit in 0 1; do # GitHub takes the request but the run goes on; it refuses
  rm -f "$WORK/gh" "$WORK/summary"
  rc=0
  GH_EXIT=$gh_exit bash "$SCRIPT" not-run "no key" >/dev/null 2>&1 || rc=$?
  check "not run, gh ends with $gh_exit: never green" 1 "$rc"
  check "not run, gh ends with $gh_exit: cancels this run" "run cancel 7 --repo o/r" "$(cat "$WORK/gh")"
  check "not run, gh ends with $gh_exit: says why" "NOT RUN: no key. Nobody has tested the live VPN with this run." "$(cat "$WORK/summary")"
done

exit "$fail"
