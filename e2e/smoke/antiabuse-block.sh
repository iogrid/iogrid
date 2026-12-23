#!/usr/bin/env bash
# antiabuse-block.sh — known-bad URL is BLOCKED + audit event emitted.
#
# Calls antiabuse-svc.CheckUrl directly:
#   - malware.test is on the deny-list (BLOCK_DOMAINS in the manifest), so it
#     must come back as FILTER_DECISION_BLOCK / destination_blocked.
#   - example.com must be let through. PHOTODNA_API_KEY is unset in this
#     cluster, and antiabuse-svc then answers REVIEW ("permitted but flagged")
#     instead of ALLOW, by design.
#   - the block must be in the audit log.
#
# The path through proxy-gateway is covered by bandwidth-proxy.sh.

FLOW_NAME=antiabuse-block
. "$(dirname "$0")/_lib.sh"

flow_log "port-forwarding antiabuse-svc 18083:8080"
PF=$(port_forward antiabuse-svc 18083:8080)
add_pf_pid "$PF"

# check_url <url> — sets VERDICT to "<decision> <reason>".
check_url() {
  local code
  flow_log "POSTing CheckUrl($1)"
  code=$(curl -s -o /tmp/abuse.json -w '%{http_code}' \
    -X POST http://127.0.0.1:18083/iogrid.antiabuse.v1.AbuseFilterService/CheckUrl \
    -H 'Content-Type: application/json' \
    --data "{\"url\":\"$1\",\"context\":{\"provider_id\":{\"value\":\"00000000-0000-0000-0000-000000000002\"}}}")
  flow_log "code=$code body=$(head -c 320 /tmp/abuse.json)"
  assert_eq "$code" 200 "CheckUrl($1) status"
  VERDICT=$(jq -r '"\(.verdict.decision) \(.verdict.reason)"' /tmp/abuse.json)
}

check_url http://malware.test/payload
assert_eq "$VERDICT" "FILTER_DECISION_BLOCK destination_blocked" "verdict for malware.test"
flow_log "PASS: malware.test blocked"

check_url http://example.com/
case "$VERDICT" in
  "FILTER_DECISION_ALLOW "*|"FILTER_DECISION_REVIEW csam_backend_unconfigured") ;;
  *) fail "example.com must be let through, got: $VERDICT" ;;
esac
flow_log "PASS: example.com let through"

AUDIT=$(wait_for_log antiabuse-svc \
  '.msg == "antiabuse_audit" and (.target | contains("malware.test")) and (.decision | ascii_downcase | contains("block"))') \
  || fail "no audit event for the malware.test block"
flow_log "PASS: audit event $AUDIT"
