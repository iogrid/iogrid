#!/usr/bin/env bash
# live-vpn.sh — for the workflows that test the live VPN: a smoke that lacks what only
# we can give it ends as "not run", never as a pass, and not as a failure either.
#
# Usage: live-vpn.sh look
#          Writes to $GITHUB_OUTPUT: region=<where the smoke connects to> and
#          missing=<what the smoke lacks, in plain words; empty: it can run>.
#          It is a failure, with credentials or without, when the API gives no answer and
#          when no region has a machine online: then nobody can connect.
#        live-vpn.sh not-run <what is missing>
#          Says so and ends this run of the workflow as cancelled, the only end that
#          GitHub shows neither green nor red. Needs GH_TOKEN with `actions: write`.
#
# Tests: test-live-vpn.sh
set -euo pipefail

PREFERRED=de-frankfurt # the same region every time, as long as it has a machine online

case "${1:-}" in
look)
  answer="$(curl -fsS --max-time 10 --retry 2 "$COORDINATOR/v1/vpn/regions")"
  region="$(jq -er --arg preferred "$PREFERRED" '[.regions[] | select(.healthy_providers > 0).region]
    | if any(. == $preferred) then $preferred else .[0] // "" end' <<<"$answer")" || {
    echo "::error::no list of regions in the answer: $answer"
    exit 1
  }
  if [ -z "$region" ]; then
    echo "::error::no region has a VPN machine online: nobody can connect"
    exit 1
  fi
  missing=
  if [ "$CREDENTIALS" != true ]; then
    missing="the secrets VPN_SMOKE_API_KEY and VPN_SMOKE_CUSTOMER_ID are not set"
  fi
  echo "a VPN machine is online in $region${missing:+; $missing}"
  printf 'region=%s\nmissing=%s\n' "$region" "$missing" >>"$GITHUB_OUTPUT"
  ;;
not-run)
  text="NOT RUN: ${2:?}. Nobody has tested the live VPN with this run."
  echo "::notice title=Not run::$text"
  echo "$text" >>"$GITHUB_STEP_SUMMARY"
  gh run cancel "$GITHUB_RUN_ID" --repo "$GITHUB_REPOSITORY"
  sleep "${CANCEL_WAIT:-120}" # the cancellation ends this step
  echo "::error::this run could not be cancelled, and it must not end green"
  exit 1
  ;;
*)
  echo "usage: $0 look | not-run <what is missing>" >&2
  exit 2
  ;;
esac
