#!/usr/bin/env bash
# live-vpn.sh — for the workflows that test the live VPN: a smoke that cannot test
# anything ends as "not run", never as a pass, and not as a failure either.
#
# Usage: live-vpn.sh look
#          Writes to $GITHUB_OUTPUT: count=<machines that are online> and
#          missing=<what the smoke lacks, in plain words; empty: it can run>.
#          An API that gives no answer is a failure.
#        live-vpn.sh not-run <what is missing>
#          Says so and ends this run of the workflow as cancelled, the only end that
#          GitHub shows neither green nor red. Needs GH_TOKEN with `actions: write`.
#
# Tests: test-live-vpn.sh
set -euo pipefail

REGION=us-east-1 # the one that the smokes connect to

case "${1:-}" in
look)
  answer="$(curl -fsS --max-time 10 --retry 2 "$COORDINATOR/v1/vpn/regions/$REGION/providers")"
  count="$(jq -er '.count | numbers' <<<"$answer")" || {
    echo "::error::no number of machines in the answer: $answer"
    exit 1
  }
  missing=
  if [ "$count" -eq 0 ]; then
    missing="no VPN machine is online in $REGION"
  elif [ "$CREDENTIALS" != true ]; then
    missing="the secrets VPN_SMOKE_API_KEY and VPN_SMOKE_CUSTOMER_ID are not set"
  fi
  echo "machines online in $REGION: $count${missing:+; $missing}"
  printf 'count=%s\nmissing=%s\n' "$count" "$missing" >>"$GITHUB_OUTPUT"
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
