#!/usr/bin/env bash
# bandwidth-proxy.sh — a SOCKS5 customer goes through proxy-gateway, which
# authenticates it, asks antiabuse-svc about the destination, and dispatches.
#
# Real prod flow:
#   1. Customer dials tcp://proxy.iogrid.org:443 with TLS.
#   2. SOCKS5 RFC 1929 user/pass: (workspace_handle, api_key).
#   3. proxy-gateway resolves api_key → Customer via billing-svc.
#   4. proxy-gateway pre-flights the destination via antiabuse-svc.CheckUrl.
#   5. Dispatcher picks a provider, opens an mTLS tunnel to its daemon,
#      relays the byte stream.
#
# What we exercise here (plain TCP, API key seeded through DEV_API_KEYS, no
# provider paired — so step 5 must stop at "no eligible provider"):
#   - a wrong API key is refused at the SOCKS5 auth step
#   - a valid key to a deny-listed host is refused by antiabuse-svc
#   - a valid key to a clean host passes auth + antiabuse and is refused only
#     because there is no provider to carry it
# Each refusal is told apart by its audit event, so a proxy that merely
# refuses everything does not pass.

FLOW_NAME=bandwidth-proxy
. "$(dirname "$0")/_lib.sh"

API_KEY=e2e-test-api-key      # DEV_API_KEYS in manifests/secrets/test-secrets.yaml
WORKSPACE=e2e-workspace

wait_for_pod_ready proxy-gateway 90

# try_proxy <local-port> <api-key> <host> — expects curl to be refused; sets
# CURL_ERR. One port-forward per attempt: kubectl may drop the forward when
# the proxy hangs up on a refused client.
try_proxy() {
  local pf rc=0
  pf=$(port_forward proxy-gateway "$1:1080")
  add_pf_pid "$pf"
  CURL_ERR=$(curl -sS --max-time 15 -o /dev/null \
    --proxy "socks5h://$WORKSPACE:$2@127.0.0.1:$1" "http://$3/" 2>&1) || rc=$?
  flow_log "curl via SOCKS5 to $3: exit=$rc $CURL_ERR"
  [ "$rc" -eq 97 ] || fail "expected a SOCKS5 refusal (curl exit 97) for $3, got exit $rc"
}

# expect_audit <what> <jq filter>
expect_audit() {
  local line
  line=$(wait_for_log proxy-gateway ".msg == \"proxy_audit\" and $2") \
    || fail "no audit event: $1"
  flow_log "PASS: $1 — $line"
}

try_proxy 18085 not-a-valid-key wrong-key.test
grep -q 'rejected by the SOCKS5 server' <<<"$CURL_ERR" || fail "a wrong API key must fail SOCKS5 auth"
expect_audit "wrong API key refused" \
  '.event_kind == "rejected" and .destination == "" and .customer_id == ""'

try_proxy 18086 "$API_KEY" malware.test
expect_audit "deny-listed host blocked by antiabuse-svc" \
  ".event_kind == \"abuse_flagged\" and .destination == \"malware.test:80\" and .reason == \"destination_blocked\" and .customer_id == \"$WORKSPACE\""

try_proxy 18087 "$API_KEY" example.com
expect_audit "clean host reached the dispatcher" \
  ".event_kind == \"rejected\" and .destination == \"example.com:80\" and (.reason | startswith(\"dispatch_failed:\")) and .customer_id == \"$WORKSPACE\""
