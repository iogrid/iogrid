#!/usr/bin/env bash
# provider-onboard.sh — daemon-style pairing against providers-svc.
#
# Real prod flow:
#   1. User clicks "Pair device" in web UI → gateway-bff calls
#      IssuePairingToken for the signed-in user.
#   2. User runs `iogridd pair <token>` on the home PC; the daemon sends the
#      token + its public key to PairDaemon.
#   3. providers-svc consumes the token, persists the Provider row and
#      returns a signed client certificate + the CA bundle.
#   4. The daemon shows up in ListProviders.
#
# We make the same three calls with a throwaway key, and check that the token
# works only once. IssuePairingToken and ListProviders need the service token;
# PairDaemon is what a daemon calls from outside, with its pairing token only.

FLOW_NAME=provider-onboard
. "$(dirname "$0")/_lib.sh"

flow_log "port-forwarding providers-svc 18080:8080"
PF=$(port_forward providers-svc 18080:8080)
add_pf_pid "$PF"

# rpc <method> <json> <output-file> — prints the HTTP status.
rpc() {
  local auth=(-H "$SERVICE_AUTH")
  [ "$1" != PairDaemon ] || auth=()
  curl -s -o "$3" -w '%{http_code}' ${auth[@]+"${auth[@]}"} \
    -X POST "http://127.0.0.1:18080/iogrid.providers.v1.ProviderRegistrationService/$1" \
    -H 'Content-Type: application/json' --data "$2"
}

OWNER_ID="00000000-0000-0000-0000-0000bbbbbbbb"

for method in IssuePairingToken ListProviders; do
  http_code=$(curl -s -o /dev/null -w '%{http_code}' \
    -X POST "http://127.0.0.1:18080/iogrid.providers.v1.ProviderRegistrationService/$method" \
    -H 'Content-Type: application/json' --data '{}')
  assert_eq "$http_code" 401 "$method without the service token"
done

http_code=$(rpc IssuePairingToken "{\"owner_user_id\":{\"value\":\"$OWNER_ID\"}}" /tmp/pair-token.json)
assert_eq "$http_code" 200 "IssuePairingToken status"
TOKEN=$(jq -r '.pairingToken // empty' /tmp/pair-token.json)
[ -n "$TOKEN" ] || fail "no pairing token in response"
flow_log "pairing token issued"

DAEMON_PUB_B64=$(openssl ecparam -name prime256v1 -genkey -noout \
  | openssl ec -pubout -outform DER 2>/dev/null | base64 | tr -d '\n')
PAIR_REQ=$(jq -n --arg token "$TOKEN" --arg pub "$DAEMON_PUB_B64" '{
  pairing_token: $token,
  daemon_public_key: $pub,
  display_name: "e2e-test-provider",
  host_info: {platform: "PLATFORM_LINUX", architecture: "ARCHITECTURE_AMD64", os_version: "kind-e2e"}
}')
http_code=$(rpc PairDaemon "$PAIR_REQ" /tmp/pair-resp.json)
flow_log "PairDaemon code=$http_code body=$(head -c 240 /tmp/pair-resp.json)"
assert_eq "$http_code" 200 "PairDaemon status"
PROVIDER_ID=$(jq -r '.provider.id.value // empty' /tmp/pair-resp.json)
[ -n "$PROVIDER_ID" ] || fail "no provider id in response"
jq -e '(.daemonCertificate | length > 0) and (.serverCaBundle | length > 0)' /tmp/pair-resp.json >/dev/null \
  || fail "PairDaemon returned no client certificate or CA bundle"

http_code=$(rpc PairDaemon "$PAIR_REQ" /tmp/pair-again.json)
assert_eq "$http_code" 403 "second use of the same pairing token"

http_code=$(rpc ListProviders "{\"owner_user_id\":{\"value\":\"$OWNER_ID\"}}" /tmp/list-resp.json)
assert_eq "$http_code" 200 "ListProviders status"
jq -e --arg id "$PROVIDER_ID" 'any(.providers[]?; .id.value == $id)' /tmp/list-resp.json >/dev/null \
  || fail "provider $PROVIDER_ID is not in ListProviders: $(head -c 320 /tmp/list-resp.json)"

flow_log "PASS: provider $PROVIDER_ID paired and listed"
