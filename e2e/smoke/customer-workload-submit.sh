#!/usr/bin/env bash
# customer-workload-submit.sh — workload submission + dispatch smoke.
#
# Real prod flow:
#   1. Customer's SDK signs a SubmitWorkload Connect request with their
#      API key (resolved by gateway-bff → billing-svc.ValidateApiKey).
#   2. workloads-svc.SubmissionService.SubmitWorkload persists the row
#      as queued, then calls dispatcher.TryAssign synchronously.
#   3. The dispatcher picks a connected provider, or rejects the workload.
#   4. Customer polls GetWorkload until it is terminal.
#
# What we exercise here (no gateway-bff in front, no provider connected):
#   - SubmitWorkload refuses a container, which no provider can run (#864)
#   - SubmitWorkload accepts a bandwidth workload and returns its id
#   - GetWorkload reads the same workload back from Postgres
#   - its status is what "no provider connected" must give
#   - without the service token, nobody can list or cancel a workload

FLOW_NAME=customer-workload-submit
. "$(dirname "$0")/_lib.sh"

flow_log "port-forwarding workloads-svc 18081:8080"
PF=$(port_forward workloads-svc 18081:8080)
add_pf_pid "$PF"

# rpc <method> <json> <output-file>
rpc() {
  local code
  code=$(curl -s -o "$3" -w '%{http_code}' \
    -X POST "http://127.0.0.1:18081/iogrid.workloads.v1.WorkloadSubmissionService/$1" \
    -H "$SERVICE_AUTH" -H 'Content-Type: application/json' --data "$2")
  flow_log "$1 code=$code body=$(head -c 320 "$3")"
  assert_eq "$code" 200 "$1 status"
}

for method in ListWorkloads CancelWorkload; do
  code=$(curl -s -o /dev/null -w '%{http_code}' \
    -X POST "http://127.0.0.1:18081/iogrid.workloads.v1.WorkloadSubmissionService/$method" \
    -H 'Content-Type: application/json' --data '{}')
  assert_eq "$code" 401 "$method without the service token"
done

code=$(curl -s -o /tmp/wl-docker.json -w '%{http_code}' \
  -X POST "http://127.0.0.1:18081/iogrid.workloads.v1.WorkloadSubmissionService/SubmitWorkload" \
  -H "$SERVICE_AUTH" -H 'Content-Type: application/json' \
  --data '{"workload":{"type":"WORKLOAD_TYPE_DOCKER","docker":{"image":"docker.io/library/alpine:3.20"}}}')
assert_eq "$code" 400 "a container is refused"

rpc SubmitWorkload '{
  "workload": {
    "workspace_id": {"value": "00000000-0000-0000-0000-000000000001"},
    "type": "WORKLOAD_TYPE_BANDWIDTH",
    "bandwidth": {
      "target_url": "https://example.com/feed",
      "category": "e_commerce"
    }
  }
}' /tmp/wl-submit.json
WL_ID=$(jq -r '.workload.id.value // empty' /tmp/wl-submit.json)
[ -n "$WL_ID" ] || fail "no workload id in response"

rpc GetWorkload "{\"id\":{\"value\":\"$WL_ID\"}}" /tmp/wl-get.json
assert_eq "$(jq -r '.workload.id.value' /tmp/wl-get.json)" "$WL_ID" "id read back"
assert_eq "$(jq -r '.workload.bandwidth.targetUrl' /tmp/wl-get.json)" "https://example.com/feed" "target read back"

STATUS=$(jq -r '.workload.status // empty' /tmp/wl-get.json)
case "$STATUS" in
  queued|rejected) flow_log "PASS: workload $WL_ID is $STATUS (no provider connected)" ;;
  *) fail "unexpected status '$STATUS' with no provider connected" ;;
esac
