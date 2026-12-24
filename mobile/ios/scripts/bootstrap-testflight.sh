#!/usr/bin/env bash
# bootstrap-testflight.sh — sets the key for App Store Connect in GitHub Actions
# and starts the first upload to TestFlight: a part of step 2 and step 4 of
# docs/runbooks/mobile-ios-testflight-bootstrap.md. Testers are step 5, by hand.
#
# Refs #566 #574 #575.
#
# What it does:
#   1. base64-encodes the .p8 + pushes 4 Apple secrets to GitHub Actions
#      (APP_STORE_CONNECT_PRIVATE_KEY, APP_STORE_CONNECT_KEY_ID,
#       APP_STORE_CONNECT_ISSUER_ID, APPLE_TEAM_ID)
#   2. Starts the mobile-ios-ci workflow
#   3. Tails the run until TestFlight upload completes
#
# What the operator must do FIRST (one-time Apple Developer Portal work):
#   - Have Apple Developer Program enrollment active
#   - Register App ID io.iogrid.app with NetworkExtension + App Groups +
#     Personal VPN capabilities (Apple's web UI only)
#   - Register App Group group.io.iogrid.app + link to the App ID
#   - Create the App Store Connect app record for io.iogrid.app (Apple's
#     web UI only)
#   - Set the certificate and make the two profiles (step 2 of the runbook)
#
# Usage:
#   ./scripts/bootstrap-testflight.sh \
#       <path-to-AuthKey_XXX.p8> \
#       <KEY_ID> \
#       <ISSUER_ID> \
#       <APPLE_TEAM_ID>
#
# Example:
#   ./scripts/bootstrap-testflight.sh \
#       ~/Downloads/AuthKey_XXXXXXXXXX.p8 \
#       XXXXXXXXXX \
#       00000000-0000-0000-0000-000000000000 \
#       XXXXXXXXXX

set -euo pipefail

P8_PATH="${1:?path to AuthKey_*.p8 file required}"
KEY_ID="${2:?Key ID required (10 alphanumeric chars from App Store Connect)}"
ISSUER_ID="${3:?Issuer ID required (UUID from App Store Connect Keys page)}"
TEAM_ID="${4:?Apple Team ID required (10 alphanumeric chars from developer.apple.com)}"

REPO="${REPO:-iogrid/iogrid}"

if [[ ! -f "$P8_PATH" ]]; then
  echo "✗ .p8 file not found at: $P8_PATH" >&2
  exit 1
fi

echo "==> Step 1/3: pushing 4 Apple secrets to $REPO"
gh secret set APP_STORE_CONNECT_PRIVATE_KEY --repo "$REPO" < <(base64 -w0 < "$P8_PATH")
gh secret set APP_STORE_CONNECT_KEY_ID      --repo "$REPO" --body "$KEY_ID"
gh secret set APP_STORE_CONNECT_ISSUER_ID   --repo "$REPO" --body "$ISSUER_ID"
gh secret set APPLE_TEAM_ID                 --repo "$REPO" --body "$TEAM_ID"

echo "  ✓ secrets present:"
gh secret list --repo "$REPO" | grep -E "APPLE|APP_STORE" | sed 's/^/    /'

echo
echo "==> Step 2/3: triggering CI"
gh workflow run mobile-ios-ci.yml --repo "$REPO" --ref main

RUN_ID=$(sleep 5; gh run list --workflow=mobile-ios-ci.yml --repo "$REPO" --limit 1 --json databaseId -q '.[0].databaseId')
echo "  ✓ run $RUN_ID started — https://github.com/$REPO/actions/runs/$RUN_ID"

echo
echo "==> Step 3/3: watching CI to TestFlight upload completion"
if ! gh run watch "$RUN_ID" --repo "$REPO" --exit-status; then
  echo "✗ CI failed — see https://github.com/$REPO/actions/runs/$RUN_ID" >&2
  echo "  Common causes:"
  echo "    - App Store Connect record for io.iogrid.app doesn't exist yet (Step 3 of runbook)"
  echo "    - App ID isn't registered with NE + App Groups + Personal VPN capabilities (Step 2)"
  echo "    - The .p8 key was revoked or has insufficient role (must be Admin)"
  exit 1
fi
echo "  ✓ CI uploaded build to TestFlight"
echo "  Give it to testers and invite them: step 5 of docs/runbooks/mobile-ios-testflight-bootstrap.md"
