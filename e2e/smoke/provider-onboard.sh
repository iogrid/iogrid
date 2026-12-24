#!/usr/bin/env bash
# provider-onboard.sh — a machine is added to an account, up to the pairing.
#
# Real prod flow:
#   1. A signed-in user opens iogrid.org/onboard. The website asks gateway-bff
#      for a pairing token (POST /api/v1/provide/pairing-tokens), which calls
#      IssuePairingToken for that user, and shows it in the install command.
#   2. The installer runs `iogridd pair`; the daemon sends the
#      token + a CSR for its own key to POST /api/v1/providers/pair.
#   3. providers-svc consumes the token, persists the Provider row and
#      returns a signed client certificate + the CA bundle.
#   4. The website asks what became of the token
#      (GET /api/v1/provide/pairing-tokens/{id}) and shows the machine.
#
# We make the same calls with a throwaway key, and check that the token works
# for one machine only and is in no log. A daemon needs only its pairing token; the RPCs,
# PairDaemon included, are for in-cluster callers and refuse a call without the
# service token.

FLOW_NAME=provider-onboard
. "$(dirname "$0")/_lib.sh"

flow_log "port-forwarding providers-svc 18080:8080"
PF=$(port_forward providers-svc 18080:8080)
add_pf_pid "$PF"
flow_log "port-forwarding gateway-bff 18090:8080"
PF=$(port_forward gateway-bff 18090:8080)
add_pf_pid "$PF"

# rpc <method> <json> <output-file> — prints the HTTP status.
rpc() {
  curl -s -o "$3" -w '%{http_code}' -H "$SERVICE_AUTH" \
    -X POST "http://127.0.0.1:18080/iogrid.providers.v1.ProviderRegistrationService/$1" \
    -H 'Content-Type: application/json' --data "$2"
}

# pair <json> <output-file> — what `iogridd pair` sends; prints the HTTP status.
pair() {
  curl -s -o "$2" -w '%{http_code}' -X POST http://127.0.0.1:18080/api/v1/providers/pair \
    -H 'Content-Type: application/json' --data "$1"
}

OWNER_ID="00000000-0000-0000-0000-0000bbbbbbbb"

for method in IssuePairingToken GetPairing PairDaemon ListProviders; do
  http_code=$(curl -s -o /dev/null -w '%{http_code}' \
    -X POST "http://127.0.0.1:18080/iogrid.providers.v1.ProviderRegistrationService/$method" \
    -H 'Content-Type: application/json' --data '{}')
  assert_eq "$http_code" 401 "$method without the service token"
done

PAIRING_TOKENS=http://127.0.0.1:18090/api/v1/provide/pairing-tokens
http_code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$PAIRING_TOKENS")
assert_eq "$http_code" 401 "a pairing token without a login"

# The website's server sends the service token and the signed-in user. The body
# names somebody else: it must not count.
http_code=$(curl -s -o /tmp/pair-token.json -w '%{http_code}' -X POST "$PAIRING_TOKENS" \
  -H "$SERVICE_AUTH" -H "X-Iogrid-User-Id: $OWNER_ID" -H 'Content-Type: application/json' \
  --data '{"owner_user_id":{"value":"99999999-9999-4999-8999-999999999999"}}')
assert_eq "$http_code" 201 "a pairing token for a signed-in user"
TOKEN=$(jq -r '.token // empty' /tmp/pair-token.json)
[ -n "$TOKEN" ] || fail "no pairing token in response"
PAIRING_ID=$(jq -r '.id // empty' /tmp/pair-token.json)
[ -n "$PAIRING_ID" ] || fail "no pairing id in response"
flow_log "pairing token issued"

# pairing_state <user id> — asks as that user; prints the HTTP status.
pairing_state() {
  curl -s -o /tmp/pair-state.json -w '%{http_code}' "$PAIRING_TOKENS/$PAIRING_ID" \
    -H "$SERVICE_AUTH" -H "X-Iogrid-User-Id: $1"
}
assert_eq "$(pairing_state "$OWNER_ID")" 200 "state of the unused token"
assert_eq "$(jq -c . /tmp/pair-state.json)" '{"state":"waiting"}' "state of the unused token"
assert_eq "$(pairing_state 99999999-9999-4999-8999-999999999999)" 404 "somebody else's token"

# pair_request <file for the key> — a machine of its own.
pair_request() {
  jq -n --arg token "$TOKEN" --arg csr "$(openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -keyout "$1" -subj /CN=e2e-test-provider 2>/dev/null)" \
    '{pairing_token: $token, csr_pem: $csr, display_name: "e2e-test-provider"}'
}
PAIR_REQ=$(pair_request /dev/null)
http_code=$(pair "$PAIR_REQ" /tmp/pair-resp.json)
flow_log "pair code=$http_code body=$(head -c 240 /tmp/pair-resp.json)"
assert_eq "$http_code" 200 "pairing status"
PROVIDER_ID=$(jq -r '.provider_id // empty' /tmp/pair-resp.json)
[ -n "$PROVIDER_ID" ] || fail "no provider id in response"
jq -e '(.cert_pem | length > 0) and (.server_ca_pem | length > 0)' /tmp/pair-resp.json >/dev/null \
  || fail "pairing returned no client certificate or CA bundle"

# The answer may have been lost: the same machine may ask again.
http_code=$(pair "$PAIR_REQ" /tmp/pair-again.json)
assert_eq "$http_code" 200 "the same machine once more"
assert_eq "$(jq -r .provider_id /tmp/pair-again.json)" "$PROVIDER_ID" "id of the same machine once more"
http_code=$(pair "$(pair_request /dev/null)" /tmp/pair-other.json)
assert_eq "$http_code" 403 "the same pairing token on another machine"

assert_eq "$(pairing_state "$OWNER_ID")" 200 "state of the used token"
assert_eq "$(jq -r '"\(.state) \(.machine.id)"' /tmp/pair-state.json)" "paired $PROVIDER_ID" \
  "the machine that used the token"

http_code=$(rpc ListProviders "{\"owner_user_id\":{\"value\":\"$OWNER_ID\"}}" /tmp/list-resp.json)
assert_eq "$http_code" 200 "ListProviders status"
jq -e --arg id "$PROVIDER_ID" 'any(.providers[]?; .id.value == $id)' /tmp/list-resp.json >/dev/null \
  || fail "provider $PROVIDER_ID is not in ListProviders: $(head -c 320 /tmp/list-resp.json)"

for svc in gateway-bff providers-svc; do
  $KUBECTL logs -l "app.kubernetes.io/name=$svc" --tail=-1 >"/tmp/$svc.log"
  grep -qF 'pairing token issued' "/tmp/$svc.log" || fail "$svc logged no pairing token event"
  assert_eq "$(grep -cF "$TOKEN" "/tmp/$svc.log")" 0 "log lines of $svc with the token in them"
done

flow_log "PASS: provider $PROVIDER_ID paired and listed"
