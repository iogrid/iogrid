#!/usr/bin/env bash
# billing-subscription.sh — billing-svc round-trip smoke.
#
# Real prod flow:
#   1. Customer hits POST /v1/subscriptions/{workspace}/checkout — billing
#      creates a Stripe Checkout Session, returns the URL.
#   2. Customer completes payment, Stripe webhook fires
#      /v1/stripe/webhook → subscription row inserted.
#   3. Subsequent /v1/subscriptions/{workspace} returns the active sub.
#
# Smoke flow: STRIPE_SECRET_KEY is empty in this cluster, so checkout cannot
# succeed. billing-svc must say so (503 "Stripe integration not configured"),
# and the Postgres-backed subscription read must answer 404 for a workspace
# without one.

FLOW_NAME=billing-subscription
. "$(dirname "$0")/_lib.sh"

flow_log "port-forwarding billing-svc 18084:8080"
PF=$(port_forward billing-svc 18084:8080)
add_pf_pid "$PF"

for ep in /healthz /readyz /v1/; do
  http_code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:18084$ep")
  flow_log "$ep -> $http_code"
  assert_eq "$http_code" 200 "$ep"
done

WS_ID="00000000-0000-0000-0000-0000aaaaaaaa"
flow_log "GET /v1/subscriptions/$WS_ID"
http_code=$(curl -s -o /tmp/sub-get.json -w '%{http_code}' \
  "http://127.0.0.1:18084/v1/subscriptions/$WS_ID")
flow_log "code=$http_code body=$(head -c 240 /tmp/sub-get.json)"
assert_eq "$http_code" 404 "subscription of a workspace that has none"

flow_log "POST /v1/subscriptions/$WS_ID/checkout"
http_code=$(curl -s -o /tmp/sub-checkout.json -w '%{http_code}' \
  -X POST "http://127.0.0.1:18084/v1/subscriptions/$WS_ID/checkout" \
  -H 'Content-Type: application/json' \
  --data '{"tier":"starter","success_url":"http://localhost/ok","cancel_url":"http://localhost/cancel"}')
flow_log "code=$http_code body=$(head -c 240 /tmp/sub-checkout.json)"
assert_eq "$http_code" 503 "checkout without a Stripe key"
grep -q 'Stripe integration not configured' /tmp/sub-checkout.json \
  || fail "the 503 does not say that Stripe is not configured"

flow_log "PASS: health, subscription read and checkout refusal"
