#!/usr/bin/env bash
# bp-iogrid chart test: bash products/iogrid/chart/tests/render.sh [<chart dir>]
#
# D  Nothing bound: no object at all. The defaults of configSchema are those of values.yaml, the schema
#    is closed, and paying providers is in no part of it.
# C  A complete installation (ci/render-values.yaml): the objects by kind; the three workloads that wait
#    for something at 0 replicas; every container, also an init container, with an image through the
#    registry, requests, limits, the restricted security context and, in a Deployment, probes; no Secret
#    object and no secret in an environment; every file a variable names is mounted, and every mounted
#    file is named; the birth Job writes exactly the paths that pods read; both stores ask for their
#    password. The settings that are empty are those of the table NONE.
# U  A change reaches the pods that read it, and no other: a new password, a new binding, another size of
#    the event store, another configuration.
# O  Everything on, and an existing cache and event server: the same rules hold, the payout loop stays off
#    under every value, and each workload has exactly the database and the secret files of the table WHAT
#    and the settings of the table SETTINGS.
# R  An incomplete or contradictory installation is refused, all of it in one message.
# Needs helm, yq (mikefarah) and jq.
set -euo pipefail

CHART="$(cd "${1:-$(dirname "$0")/..}" && pwd)"
CI="$CHART/ci/render-values.yaml"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
bad=0
ok() { echo "ok   $1"; }
fail() { echo "FAIL $1" >&2; bad=1; }
# same <what> <expected> <seen>
same() { if [ "$2" = "$3" ]; then ok "$1"; else fail "$1"; diff <(printf '%s\n' "$2") <(printf '%s\n' "$3") | sed 's/^/     /' >&2 || true; fi; }
# none <what> <json file> <jq program that names every offender>
none() {
  local out
  out="$(jq -r "$3" "$2")"
  if [ -z "$out" ]; then ok "$1"; else fail "$1"; printf '%s\n' "$out" | sed 's/^/     /' >&2; fi
}
# render <file> [helm arguments]: the objects as one JSON list. The names of the SecretProviderClasses end in
# a hash of their content; <file> has them without it, <file>.raw as they are.
render() {
  local to="$1"; shift
  helm template grid "${FROM:-$CHART}" -n default "$@" > "$TMP/raw.yaml"
  yq -o=json -I=0 '.' "$TMP/raw.yaml" | jq -s 'map(select(. != null))' > "$to.raw"
  jq 'def bare: sub("-[0-9a-f]{10}$"; ""); (.[] | select(.kind == "SecretProviderClass") | .metadata.name) |= bare
    | (.. | objects | select(has("secretProviderClass")) | .secretProviderClass) |= bare' "$to.raw" > "$to"
}
# restarted <file> <file>: the Deployments whose pods the change from the first to the second replaces
restarted() {
  jq -rn --slurpfile a "$1.raw" --slurpfile b "$2.raw" 'def pods: [.[0][] | select(.kind == "Deployment") | {key: .metadata.name, value: .spec.template}] | from_entries;
    ($a | pods) as $x | ($b | pods) as $y | [$x + $y | keys[] | select($x[.] != $y[.])] | join(" ")'
}
# refused <what> <text of the message> [helm arguments]
refused() {
  local what="$1" text="$2"; shift 2
  if helm template grid "$CHART" -n default "$@" > /dev/null 2> "$TMP/err"; then fail "$what: rendered"; return; fi
  if grep -qF -- "$text" "$TMP/err"; then ok "$what"; else fail "$what: another message"; sed 's/^/     /' "$TMP/err" >&2; fi
}

# All containers of all pod templates, with what the rules below need.
PODS='def pods: .[] | . as $o
  | ({Deployment: .spec.template, CronJob: .spec.jobTemplate.spec.template, Job: .spec.template, Pod: .}[.kind] // empty)
  | {kind: $o.kind, name: $o.metadata.name, spec: .spec, labels: .metadata.labels};
def containers: pods | . as $p | (((.spec.initContainers // []) + .spec.containers)[]) | {pod: $p, c: .};
def ours: select(.pod.name | test("secrets-birth") | not);
'
# Which database and which secret files each workload has, with everything switched on. Written by hand:
# a line that changes here gives a workload more, or less, than it had.
WHAT="admin admin-session app-mail-password database/admin google-secret service-token
antiabuse-svc cache-password database/antiabuse events-password
billing-svc database/billing events-password
build-gateway build-api-key build-database dispatch-token events-password identity-internal service-token
cache cache-password
events events-password
function-test events-password service-token
gateway-bff service-token
identity-svc cache-password database/identity google-secret identity-internal jwt-signing mail-password service-token
providers-svc database/providers events-password service-token
proxy-gateway cache-password events-password proxy-certificate proxy-key service-token
report service-token
settlement-worker database/billing wallet
vpn-gateway
vpn-svc database/vpn events-password service-token
web app-mail-password database/web google-secret service-token web-session
workloads-svc database/workloads dispatch-token service-token"
# What each workload is told with everything switched on, written by hand from what the services read.
# @<name> is a secret file, ><name> the address of a workload of this release. A line that is missing or
# different here is a service that uses a default of its own: another address, no login, no limit.
SETTINGS="$(cat <<'END'
admin
  DATABASE_BINDING_DIR=/bindings/admin LOG_LEVEL=warn MAIL_LOG_BODY=false
  IOGRID_SERVICE_TOKEN_FILE=@service-token AUTH_SECRET_FILE=@admin-session EMAIL_SERVER_PASSWORD_FILE=@app-mail-password GOOGLE_CLIENT_SECRET_FILE=@google-secret
  AUTH_TRUST_HOST=true AUTH_URL=https://admin-grid.acme.example.org GOOGLE_CLIENT_ID=client
  EMAIL_SERVER_HOST=mail.example.org EMAIL_SERVER_PORT=2587 EMAIL_SERVER_USER=grid EMAIL_FROM=no-reply@grid.acme.example.org
  IOGRID_ADMIN_EMAILS=operator@example.org,second@example.org IOGRID_ADMIN_HOST=admin-grid.acme.example.org IOGRID_SITE_URL=https://grid.acme.example.org
  IOGRID_GATEWAY_BFF_URL=>gateway-bff IOGRID_PROVIDERS_RPC_URL=>providers-svc
antiabuse-svc
  DATABASE_BINDING_DIR=/bindings/antiabuse LOG_LEVEL=warn BLOCK_DOMAINS=one.example.org,*.two.example.org
  REDIS_URL=redis://grid-cache:6379/0 REDIS_PASSWORD_FILE=@cache-password NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS_FILE=@events-password
billing-svc
  DATABASE_BINDING_DIR=/bindings/billing LOG_LEVEL=warn WEB_BASE_URL=https://grid.acme.example.org
  NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS_FILE=@events-password
  SOLANA_RPC_URL=https://chain.example.org GRID_TOKEN_MINT_ADDRESS=mint GRID_TOKEN_PROGRAM=token-2022 DAILY_PAYOUT_ENABLED=false
build-gateway
  DATABASE_URL_FILE=@build-database LOG_LEVEL=warn IOGRID_SERVICE_TOKEN_FILE=@service-token IDENTITY_INTERNAL_TOKEN_FILE=@identity-internal
  BUILD_GATEWAY_DISPATCH_TOKEN_FILE=@dispatch-token BUILD_GATEWAY_STATIC_API_KEY_FILE=@build-api-key
  BUILD_GATEWAY_STATIC_WORKSPACE=11111111-1111-4111-8111-111111111111 BUILD_GATEWAY_STATIC_USER=22222222-2222-4222-8222-222222222222
  BUILD_GATEWAY_S3_ENDPOINT=https://objects.example.org NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS_FILE=@events-password
  IDENTITY_SVC_URL=>identity-svc PROVIDERS_SVC_URL=>providers-svc WORKLOADS_SVC_URL=>workloads-svc BILLING_SVC_URL=>billing-svc
gateway-bff
  LOG_LEVEL=warn CALLER_ADDRESS_KNOWN=true IOGRID_SERVICE_TOKEN_FILE=@service-token
  IDENTITY_SVC_URL=>identity-svc PROVIDERS_SVC_URL=>providers-svc WORKLOADS_SVC_URL=>workloads-svc ANTIABUSE_SVC_URL=>antiabuse-svc
  BILLING_SVC_URL=>billing-svc VPN_SVC_URL=>vpn-svc VPN_GATEWAY_URL=>vpn-gateway TELEMETRY_SVC_URL=>telemetry-svc
  JWKS_URL=>identity-svc/v1/.well-known/jwks.json JWT_ISSUER=https://api-grid.acme.example.org/identity
  CORS_ALLOWED_ORIGINS=https://grid.acme.example.org PROXY_ENDPOINT=proxy.example.org:443
identity-svc
  DATABASE_BINDING_DIR=/bindings/identity LOG_LEVEL=warn CALLER_ADDRESS_KNOWN=true MAIL_LOG_BODY=false
  IOGRID_SERVICE_TOKEN_FILE=@service-token IDENTITY_INTERNAL_TOKEN_FILE=@identity-internal JWT_SIGNING_SECRET_FILE=@jwt-signing
  REDIS_URL=redis://grid-cache:6379/0 REDIS_PASSWORD_FILE=@cache-password
  BASE_URL=https://api-grid.acme.example.org JWT_ISSUER=https://api-grid.acme.example.org/identity ALLOWED_RETURN_HOSTS=grid.acme.example.org
  SMTP_HOST=mail.example.org SMTP_PORT=2587 SMTP_USERNAME=grid SMTP_PASSWORD_FILE=@mail-password SMTP_STARTTLS=true
  SMTP_FROM=no-reply@grid.acme.example.org SMTP_FROM_NAME=ioGrid
  GOOGLE_CLIENT_ID=client GOOGLE_CLIENT_SECRET_FILE=@google-secret GOOGLE_REDIRECT_URL=https://grid.acme.example.org/api/auth/callback/google
providers-svc
  DATABASE_BINDING_DIR=/bindings/providers LOG_LEVEL=warn CALLER_ADDRESS_KNOWN=true IOGRID_SERVICE_TOKEN_FILE=@service-token
  NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS_FILE=@events-password
proxy-gateway
  LOG_LEVEL=warn LISTEN_ADDR=:8443 IOGRID_SERVICE_TOKEN_FILE=@service-token TLS_CERT_PATH=@proxy-certificate TLS_KEY_PATH=@proxy-key
  REDIS_URL=redis://grid-cache:6379/0 REDIS_PASSWORD_FILE=@cache-password NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS_FILE=@events-password
  ANTIABUSE_SVC_URL=>antiabuse-svc WORKLOADS_SVC_URL=>workloads-svc BILLING_SVC_URL=>billing-svc
report
  LOG_LEVEL=warn IOGRID_SERVICE_TOKEN_FILE=@service-token IOGRID_GATEWAY_BFF_URL=>gateway-bff
settlement-worker
  DATABASE_BINDING_DIR=/bindings/billing LOG_LEVEL=warn WEB_BASE_URL=https://grid.acme.example.org SOLANA_HOT_WALLET_KEYPAIR_PATH=@wallet
  SOLANA_RPC_URL=https://chain.example.org GRID_TOKEN_MINT_ADDRESS=mint GRID_TOKEN_PROGRAM=token-2022 DAILY_PAYOUT_ENABLED=false
  SETTLEMENT_TICK=5m SETTLEMENT_BATCH_LIMIT=500
vpn-gateway
  LOG_LEVEL=warn SERVER_ENDPOINT=grid.acme.example.org:51820 WG_LISTEN_ENABLE=true SUPPORTED_COUNTRIES=US,DE BLOCKLIST_FILE=/etc/iogrid/blocklist.txt
vpn-svc
  DATABASE_BINDING_DIR=/bindings/vpn LOG_LEVEL=warn IOGRID_SERVICE_TOKEN_FILE=@service-token
  NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS_FILE=@events-password PROVIDERS_SVC_URL=>providers-svc BILLING_SVC_URL=>billing-svc
web
  DATABASE_BINDING_DIR=/bindings/web LOG_LEVEL=warn MAIL_LOG_BODY=false
  IOGRID_SERVICE_TOKEN_FILE=@service-token AUTH_SECRET_FILE=@web-session EMAIL_SERVER_PASSWORD_FILE=@app-mail-password GOOGLE_CLIENT_SECRET_FILE=@google-secret
  AUTH_TRUST_HOST=true AUTH_URL=https://grid.acme.example.org GOOGLE_CLIENT_ID=client
  EMAIL_SERVER_HOST=mail.example.org EMAIL_SERVER_PORT=2587 EMAIL_SERVER_USER=grid EMAIL_FROM=no-reply@grid.acme.example.org
  IOGRID_API_URL=https://api-grid.acme.example.org PROXY_ENDPOINT=proxy.example.org:443
  IOGRID_GATEWAY_BFF_URL=>gateway-bff IOGRID_IDENTITY_SVC_URL=>identity-svc
workloads-svc
  DATABASE_BINDING_DIR=/bindings/workloads LOG_LEVEL=warn IOGRID_SERVICE_TOKEN_FILE=@service-token BUILD_GATEWAY_DISPATCH_TOKEN_FILE=@dispatch-token
  PROVIDERS_SVC_URL=>providers-svc FORWARDER_LISTEN_ADDR=:9091 WORKLOADS_SVC_PROVIDER_ENDPOINT=grid-workloads-svc:9091 BUILD_GATEWAY_INTERNAL_URL=>build-gateway
END
)"
# The settings that are empty in an installation without mail server, Google, blocked domains and the three
# that wait. Each of these services was read: it takes empty for none. One that takes empty for a default
# of its own, such as identity-svc its SMTP_HOST, must never stand here.
NONE="admin EMAIL_SERVER_HOST EMAIL_SERVER_USER GOOGLE_CLIENT_ID
antiabuse-svc BLOCK_DOMAINS
billing-svc GRID_TOKEN_MINT_ADDRESS SOLANA_RPC_URL
build-gateway BUILD_GATEWAY_S3_ENDPOINT BUILD_GATEWAY_STATIC_USER BUILD_GATEWAY_STATIC_WORKSPACE
gateway-bff PROXY_ENDPOINT
identity-svc GOOGLE_CLIENT_ID SMTP_USERNAME
settlement-worker GRID_TOKEN_MINT_ADDRESS SOLANA_RPC_URL
web EMAIL_SERVER_HOST EMAIL_SERVER_USER GOOGLE_CLIENT_ID PROXY_ENDPOINT"
CLASSES='([.[] | select(.kind == "SecretProviderClass") | {key: .metadata.name, value: .spec.parameters.objects}] | from_entries) as $objects'

rules() { # <name of the render> <json file>
  local n="$1" f="$2"
  none "$n: every image comes through the registry, with a tag" "$f" "$PODS"'containers
    | select(.c.image | test("^registry[.]example[.]org/[^:@]+:[^:@]+(@sha256:[0-9a-f]{64})?$") | not) | "\(.pod.name)/\(.c.name): \(.c.image)"'
  none "$n: every container has requests and limits" "$f" "$PODS"'containers
    | select([.c.resources.requests.cpu, .c.resources.requests.memory, .c.resources.limits.cpu, .c.resources.limits.memory] | any(. == null))
    | "\(.pod.name)/\(.c.name)"'
  none "$n: every container is restricted" "$f" "$PODS"'containers
    | select((.c.securityContext.allowPrivilegeEscalation != false) or (.c.securityContext.readOnlyRootFilesystem != true)
        or (.c.securityContext.capabilities.drop != ["ALL"]) or (.pod.spec.securityContext.runAsNonRoot != true)
        or (.pod.spec.securityContext.seccompProfile.type != "RuntimeDefault")) | "\(.pod.name)/\(.c.name)"'
  # Alive is the process; ready is the process with its database.
  none "$n: every service answers three probes, and is ready only with its database" "$f" "$PODS"'containers | select(.pod.kind == "Deployment")
    | (.pod.name | ltrimstr("grid-")) as $w | (if $w == "cache" then ["", "", "main", "main"] elif $w == "events" then ["/healthz?js-server-only=true", "/healthz?js-server-only=true", "health", "health"]
        else ["/healthz", "/readyz", "http", "http", "/healthz"] end) as $want
    | [.c.livenessProbe.httpGet.path // "", .c.readinessProbe.httpGet.path // "", (.c.livenessProbe | (.httpGet // .tcpSocket).port), (.c.readinessProbe | (.httpGet // .tcpSocket).port)]
      + (if .c.startupProbe then [.c.startupProbe.httpGet.path] else [] end) | select(. != $want) | "\($w): \(.)"'
  none "$n: every probe and every Service meets a port of the pod" "$f" "$PODS"'. as $all
    | ([pods | {labels, ports: [.spec.containers[].ports[]?.name]}]) as $pods
    | (containers | . as $x | (.c.livenessProbe, .c.readinessProbe, .c.startupProbe) | select(. != null) | (.httpGet // .tcpSocket).port as $p
        | select([$x.c.ports[]?.name] | index($p) | not) | "\($x.pod.name): probe at \($p)"),
      ($all[] | select(.kind == "Service") | . as $s | [$pods[] | select(.labels as $l | $s.spec.selector | to_entries | all($l[.key] == .value))] as $to
        | if ($to | length) != 1 then "\($s.metadata.name) selects \($to | length) kinds of pods" else $s.spec.ports[].targetPort | select(. as $p | $to[0].ports | index($p) | not) | "\($s.metadata.name): port \(.)" end)'
  none "$n: every volume is mounted, and every mount has a volume" "$f" "$PODS"'pods | . as $p | ([.spec.volumes[]?.name] | sort) as $have
    | ([(.spec.initContainers // [])[], .spec.containers[] | .volumeMounts[]?.name] | unique) as $used | select($have != $used) | "\(.name): volumes \($have), mounts \($used)"'
  # A class whose list changes gets a new name: under the old one a new pod would mount the old list.
  # Helm must be free to remove the old class: helm rollback fails on one that was kept.
  none "$n: no class is kept" "$f" '.[] | select(.kind == "SecretProviderClass" and .metadata.annotations["helm.sh/resource-policy"] != null) | .metadata.name'
  none "$n: every pod names a class of this release, with the hash of its content" "$f.raw" "$PODS"'[.[] | select(.kind == "SecretProviderClass") | .metadata.name] as $have
    | ($have[] | select(test("-[0-9a-f]{10}$") | not) | "\(.) has no hash"),
      (pods | .name as $p | .spec.volumes[]?.csi.volumeAttributes.secretProviderClass // empty | select(. as $c | $have | index($c) | not) | "\($p): no class \(.)")'
  same "$n: the birth Job writes every path that a pod reads, under the key it reads" \
    "$(jq -r '[.[] | select(.kind == "SecretProviderClass") | .spec.parameters.objects | split("\n")[] | capture("secretPath: (?<p>[^,]+), secretKey: (?<k>[^}]+)") | select(.p | test("/shared/(binding|user)-") | not) | "\(.p) \(.k)"] | unique[]' "$f")" \
    "$(jq -r '[.[] | select(.kind == "ConfigMap" and .data.plan != null) | .data.plan | split("\n")[] | select(. != "") | split(" ") | "mounted/data/\(.[0]) \(.[5] // "password")"] | unique[]' "$f")"
  none "$n: no pod has a token of the Kubernetes API or the default account" "$f" "$PODS"'pods | select(.name | test("secrets-birth") | not)
    | select(.spec.automountServiceAccountToken != false or .spec.serviceAccountName != .name) | .name'
  none "$n: no Secret, NodePort, LoadBalancer or role" "$f" '.[]
    | select((.kind | test("^(Secret|ExternalSecret|PushSecret|Role|RoleBinding|ClusterRole|ClusterRoleBinding)$")) or (.kind == "Service" and .spec.type != "ClusterIP"))
    | "\(.kind) \(.metadata.name)"'
  none "$n: no secret in an environment" "$f" "$PODS"'containers | ours | .pod as $p | .c.env // [] | .[]
    | select(.valueFrom.secretKeyRef != null
        or ((.name | test("TOKEN|SECRET|PASSWORD|KEYPAIR|CREDENTIALS|API_KEY")) and (.name | test("^GRID_TOKEN_|^BUILD_GATEWAY_STATIC_(WORKSPACE|USER)$") | not)
            and ((.value // "") | test("^/var/run/secrets/iogrid/[a-z-]+$") | not))
        or ((.value // "") | test("://[^/@]*:[^/@]*@"))) | "\($p.name): \(.name)"'
  none "$n: no variable comes twice" "$f" "$PODS"'containers | .pod.name as $p | [.c.env // [] | .[].name] | group_by(.)[] | select(length > 1) | "\($p): \(.[0])"'
  # The files of a pod: what its SecretProviderClass mounts, against what its variables name.
  none "$n: every file a variable names is mounted, and every mounted file is named" "$f" "$PODS"'
    ([.[] | select(.kind == "SecretProviderClass") | {key: .metadata.name, value: [.spec.parameters.objects | scan("objectName: ([^,}]+)")[0]]}] | from_entries) as $classes
    | pods | select(.kind != "Pod") | select(.name | test("secrets-birth|-(cache|events)$") | not) | . as $p
    | ([.spec.volumes[] | select(.name == "files") | .csi.volumeAttributes.secretProviderClass | $classes[.] // ["no class \(.)"] | .[]] | sort) as $mounted
    | ([.spec.containers[].env[] | .value // "" | select(startswith("/var/run/secrets/iogrid/")) | ltrimstr("/var/run/secrets/iogrid/")] | sort) as $named
    | select($mounted != $named) | "\($p.name): mounted \($mounted), named \($named)"'
  # A path below sa/ can be read by that one service account; any other pod would never start.
  none "$n: no pod mounts a file of another service account" "$f" "$PODS$CLASSES"' | pods | . as $p
    | .spec.volumes[] | .csi.volumeAttributes.secretProviderClass // empty | . as $class | ($objects[$class] // "") | scan("secretPath: [^,]*/sa/([^/,]+)/")[0]
    | select(. != $p.spec.serviceAccountName) | "\($p.name): \($class) reads from \(.)"'
  none "$n: each workload mounts the database that its variable names" "$f" "$PODS"'containers | .pod.name as $p
    | ([.pod.spec.volumes[] | select(.name == "database") | .csi.volumeAttributes.secretProviderClass | ltrimstr("grid-database-")]) as $db
    | ([.c.env // [] | .[] | select(.name == "DATABASE_BINDING_DIR") | .value | ltrimstr("/bindings/")]) as $dir
    | ([.c.volumeMounts // [] | .[] | select(.name == "database") | .mountPath | ltrimstr("/bindings/")]) as $at
    | select($db != $dir or $db != $at) | "\($p): class \($db), variable \($dir), mounted at \($at)"'
  none "$n: the payout loop is off" "$f" "$PODS"'containers | .pod.name as $p | .c.env // [] | .[]
    | select(.name == "DAILY_PAYOUT_ENABLED" and .value != "false") | "\($p): \(.value)"'
  same "$n: the payout loop is named where it could run" "$(jq -r "$PODS"'[pods | select(.kind == "Deployment") | .name | select(test("billing-svc$|settlement-worker$"))] | sort | join(" ")' "$f")" \
    "$(jq -r "$PODS"'[containers | select(.c.env // [] | any(.name == "DAILY_PAYOUT_ENABLED")) | .pod.name] | sort | join(" ")' "$f")"
}

echo "== D: defaults"
render "$TMP/none.json"
same "nothing bound, nothing rendered" 0 "$(jq length "$TMP/none.json")"
CARD="$CHART/../blueprint.yaml"
VERSION="$(yq .appVersion "$CHART/Chart.yaml")"
DEFAULTS='def defaults: if has("default") then .default elif .type == "object" then ((.properties // {}) | map_values(defaults)) else "no default" end;'
yq -o=json '.spec.configSchema' "$CARD" > "$TMP/schema.json"
yq -o=json '.' "$CHART/values.yaml" > "$TMP/values.json"
jq -S "$DEFAULTS defaults" "$TMP/schema.json" > "$TMP/defaults.json"
same "the defaults of the schema are those of values.yaml" "$(cat "$TMP/defaults.json")" \
  "$(jq -S --slurpfile d "$TMP/defaults.json" 'with_entries(select(.key as $k | $d[0] | has($k)))' "$TMP/values.json")"
none "every object of the schema is closed" "$TMP/schema.json" '[paths(type == "object" and .type == "object") as $p | {p: $p, o: getpath($p)}] + [{p: [], o: .}]
  | .[] | select(.o.additionalProperties == null and (.p != ["properties", "bindings"])) | ["configSchema"] + .p | join(".")'
same "paying providers is no setting" "" "$(jq -r '.. | objects | keys[] | select(test("settlement|payout|wallet"; "i"))' "$TMP/schema.json")"
same "an order cannot choose the registry of the images" "false" "$(jq '.properties | has("global") or has("images") or has("helperImages") or has("imagesDirect") or has("imagePullSecrets")' "$TMP/schema.json")"
same "the card knows the same passwords as the birth Job" "$(helm template grid "$CHART" -n default -f "$CI" | yq 'select(.kind == "ConfigMap") | .data.plan // ""' | sed -nE 's|^[^ ]*/grid-([a-z-]+)/e1 .*|\1|p' | sort)" \
  "$(jq -r '.properties.secretsBirth.properties.epochs | select(.additionalProperties == false) | .properties | keys[]' "$TMP/schema.json")"
# The pattern of the card and the check of the template refuse the same ranges (part R).
same "the card takes address ranges only" "10.20.0.0/16 10.0.0.0/8 192.0.2.7/32 255.255.255.0/24" "$(jq -r '.properties.databaseRanges.items.pattern as $p
  | ["10.20.0.0/16", "10.0.0.0/8", "192.0.2.7/32", "255.255.255.0/24", "10.20.0.0/99", "10.20.0.0/33", "0.0.0.0/0", "10.0.0.0/7", "999.1.1.1/16", "10.20.0/16", "010.1.1.1/16", "10.20.0.0/16x"] | map(select(test($p))) | join(" ")' "$TMP/schema.json")"
same "card and chart have one version" "$(yq '.spec.version' "$CARD")" "$(yq '.version' "$CHART/Chart.yaml")"
same "the databases of the card are those of the chart" "$(yq '[.spec.requires[].alias] | sort | join(" ")' "$CARD")" \
  "$(yq '.bindings | keys | sort | join(" ")' "$CI")"

echo "== C: a complete installation"
render "$TMP/ci.json" -f "$CI"
same "the objects by kind" "ConfigMap 5
CronJob 1
Deployment 15
HTTPRoute 3
Job 1
NetworkPolicy 18
PersistentVolumeClaim 1
Pod 1
SecretProviderClass 23
Service 14
ServiceAccount 18" "$(jq -r 'group_by(.kind)[] | "\(.[0].kind) \(length)"' "$TMP/ci.json")"
same "three workloads wait" "grid-build-gateway grid-proxy-gateway grid-settlement-worker" \
  "$(jq -r '[.[] | select(.kind == "Deployment" and .spec.replicas == 0) | .metadata.name] | sort | join(" ")' "$TMP/ci.json")"
same "the report waits too" "true" "$(jq -r '.[] | select(.kind == "CronJob") | .spec.suspend' "$TMP/ci.json")"
none "every pod runs once" "$TMP/ci.json" '.[] | select(.kind == "Deployment" and .spec.replicas > 1) | .metadata.name'
none "every Deployment stops the old pod first" "$TMP/ci.json" '.[] | select(.kind == "Deployment" and .spec.strategy.type != "Recreate") | .metadata.name'
none "the labels of every object" "$TMP/ci.json" '.[] | select(.metadata.labels["app.kubernetes.io/instance"] != "grid" and (.metadata.name | test("secrets-birth") | not)) | "\(.kind) \(.metadata.name)"'
rules "complete" "$TMP/ci.json"
same "the keys of a database, in the order of the contract" "type provider host port database username password sslmode ca.crt" \
  "$(jq -r '.[] | select(.metadata.name == "grid-database-vpn") | [.spec.parameters.objects | scan("secretKey: ([^,}]+)")[0]] | join(" ")' "$TMP/ci.json")"
same "each database is read from its own binding" "admin antiabuse billing identity providers vpn web workloads" \
  "$(jq -r '[.[] | select(.kind == "SecretProviderClass" and (.metadata.name | startswith("grid-database-"))) | (.metadata.name | ltrimstr("grid-database-")) as $a
    | select([.spec.parameters.objects | scan("secretPath: ([^,}]+)")[0]] | unique == ["mounted/data/default/shared/binding-\($a)/e1"]) | $a] | sort | join(" ")' "$TMP/ci.json")"
same "the signing key and the session keys are for one workload each" "admin web identity-svc" \
  "$(jq -r '[("admin-session", "web-session", "jwt-signing") as $f | [.[] | select(.kind == "SecretProviderClass" and (.spec.parameters.objects | test("objectName: \($f),"))) | (.metadata.name | ltrimstr("grid-") | rtrimstr("-files")) as $w
    | select(.spec.parameters.objects | test("secretPath: mounted/data/default/sa/grid-\($w)/grid-\($f)/e1,")) | $w] | join("+")] | join(" ")' "$TMP/ci.json")"
env_of() { jq -r --arg w "grid-$2" --arg e "$3" '.[] | select(.kind == "Deployment" and .metadata.name == $w) | .spec.template.spec.containers[0].env[] | select(.name == $e) | "=\(.value)"' "$1"; }
same "nobody but the website may be returned to" "=grid.acme.example.org" "$(env_of "$TMP/ci.json" identity-svc ALLOWED_RETURN_HOSTS)"
same "one issuer on both sides" "=https://api-grid.acme.example.org/identity" "$(env_of "$TMP/ci.json" identity-svc JWT_ISSUER)"
same "gateway-bff expects it" "=https://api-grid.acme.example.org/identity" "$(env_of "$TMP/ci.json" gateway-bff JWT_ISSUER)"
# identity-svc takes an empty host for one built into it. This name exists nowhere, by RFC 6761.
same "no mail server: identity-svc is given a name that no server can have" "=no-mail-server.invalid." "$(env_of "$TMP/ci.json" identity-svc SMTP_HOST)"
same "exactly these settings are empty" "$NONE" "$(jq -r "$PODS"'[containers | select(.pod.kind == "Deployment") | (.pod.name | ltrimstr("grid-")) as $w | [.c.env // [] | .[] | select((.value // "") == "") | .name] | sort | select(. != []) | [$w] + . | join(" ")] | sort[]' "$TMP/ci.json")"
# The start lines of the two stores, run with a server that shows the configuration it is given.
starts() { # <store> <server> <configuration> <password>
  local dir="$TMP/$1"
  mkdir -p "$dir/run" "$dir/etc" "$dir/files" "$dir/bin"; rm -f "$dir/run/"*
  printf '%s' "$4" > "$dir/files/$1-password"
  jq -r --arg n "grid-$1" --arg f "$3" '.[] | select(.kind == "ConfigMap" and .metadata.name == $n) | .data[$f]' "$TMP/ci.json" > "$dir/etc/$3"
  jq -r --arg n "grid-$1" '.[] | select(.kind == "Deployment" and .metadata.name == $n) | .spec.template.spec.containers[0].args[0]' "$TMP/ci.json" \
    | sed -e "s|/run/iogrid|$dir/run|g; s|/var/run/secrets/iogrid|$dir/files|g; s|/etc/iogrid|$dir/etc|g" > "$dir/start"
  # The included file in the place of its line, as both servers read it.
  printf '#!/bin/sh\nfor last; do :; done\nsed -e "/^ *include .*password.conf$/{r %s\nd\n}" "$last"\n' "$dir/run/password.conf" > "$dir/bin/$2"
  chmod +x "$dir/bin/$2"
  PATH="$dir/bin:$PATH" sh "$dir/start" 2>/dev/null || echo "did not start"
}
same "the cache asks for its password" "requirepass p-1" "$(starts cache valkey-server valkey.conf p-1 | grep -E '^requirepass')"
same "the event server asks for its password" 'authorization {
user: iogrid
password: "p-2"
}' "$(starts events nats-server nats.conf p-2 | sed -n '/^authorization/,/^}/p')"
same "neither starts with an empty password" "did not start did not start" "$(starts cache valkey-server valkey.conf "" | tail -n 1) $(starts events nats-server nats.conf "" | tail -n 1)"
same "the records of the event server outlive the release" "grid-events keep" \
  "$(jq -r '.[] | select(.kind == "PersistentVolumeClaim") | "\(.metadata.name) \(.metadata.annotations["helm.sh/resource-policy"])"' "$TMP/ci.json")"
same "and lie on that volume" "grid-events /data" "$(jq -r "$PODS"'containers | select(.pod.name == "grid-events") | (.pod.spec.volumes[] | select(.name == "data") | .persistentVolumeClaim.claimName) + " " + (.c.volumeMounts[] | select(.name == "data") | .mountPath)' "$TMP/ci.json")"
same "settlement-worker is a program of the image of billing-svc, with time to end" "true /usr/local/bin/settlement-worker 240" \
  "$(jq -r "$PODS"'(containers | select(.pod.name == "grid-billing-svc") | .c.image) as $image | containers | select(.pod.name == "grid-settlement-worker") | "\(.c.image == $image) \(.c.command[0]) \(.pod.spec.terminationGracePeriodSeconds)"' "$TMP/ci.json")"
same "what exists for one processor asks for it" "grid-admin grid-function-test grid-web" "$(jq -r "$PODS"'[pods | select(.spec.nodeSelector == {"kubernetes.io/arch": "amd64"}) | .name] | sort | join(" ")' "$TMP/ci.json")"
same "the report runs once a quarter and never twice at a time" "0 3 1 1,4,7,10 * Etc/UTC Forbid" "$(jq -r '.[] | select(.kind == "CronJob") | .spec | "\(.schedule) \(.timeZone) \(.concurrencyPolicy)"' "$TMP/ci.json")"

echo "== U: what a change reaches"
render "$TMP/epoch.json" -f "$CI" --set secretsBirth.epochs.web-session=2
same "a new session key restarts the website alone" "grid-web" "$(restarted "$TMP/ci.json" "$TMP/epoch.json")"
rules "a new session key" "$TMP/epoch.json"
render "$TMP/moved.json" -f "$CI" --set bindings.vpn.path=mounted/data/default/shared/binding-vpn/e2
same "a new binding restarts its reader alone" "grid-vpn-svc" "$(restarted "$TMP/ci.json" "$TMP/moved.json")"
render "$TMP/role.json" -f "$CI" --set openbao.role=other
same "another way to the store gives every class a new name" "" "$(jq -rn --slurpfile a "$TMP/ci.json.raw" --slurpfile b "$TMP/role.json.raw" 'def names: [.[0][] | select(.kind == "SecretProviderClass") | .metadata.name]; ($a | names) as $x | $b | names[] | select(. as $n | $x | index($n))')"
render "$TMP/size.json" -f "$CI" --set events.storage=10Gi
same "a larger event store restarts the event server alone" "grid-events" "$(restarted "$TMP/ci.json" "$TMP/size.json")"
same "and both have the new size" "10Gi max_file_store: 10G" "$(jq -r '(.[] | select(.kind == "PersistentVolumeClaim") | .spec.resources.requests.storage) + " " + (.[] | select(.kind == "ConfigMap" and .metadata.name == "grid-events") | .data["nats.conf"] | scan("max_file_store: [0-9A-Za-z]+"))' "$TMP/size.json")"
cp -r "$CHART" "$TMP/chart"
sed -i 's/^maxmemory 96mb$/maxmemory 95mb/' "$TMP/chart/templates/stores.yaml"
echo "changed.example.org" >> "$TMP/chart/files/blocklist.txt"
FROM="$TMP/chart" render "$TMP/config.json" -f "$CI"
same "another configuration restarts its readers alone" "grid-cache grid-vpn-gateway" "$(restarted "$TMP/ci.json" "$TMP/config.json")"

echo "== O: everything on"
BUILD=(--set builds.enabled=true --set builds.databaseCredential=build-database --set builds.storageAddress=https://objects.example.org
  --set builds.apiKeyCredential=build-key --set builds.workspace=11111111-1111-4111-8111-111111111111 --set builds.user=22222222-2222-4222-8222-222222222222)
PROXY=(--set proxy.enabled=true --set proxy.address=proxy.example.org:443 --set proxy.certificateCredential=proxy-chain --set proxy.keyCredential=proxy-key)
PAY=(--set settlement.enabled=true --set settlement.rpcAddress=https://chain.example.org --set settlement.mint=mint --set settlement.walletCredential=wallet)
MAIL=(--set mail.logBody=false --set mail.host=mail.example.org --set mail.port=2587 --set mail.username=grid --set mail.credential=mail --set google.clientId=client --set google.credential=google)
MORE=(--set telemetry.enabled=true --set transparencyReport.enabled=true --set callerAddressKnown=true --set logLevel=warn --set 'vpnCountries={US,DE}'
  --set 'admins.emails={operator@example.org,second@example.org}' --set 'blockedDomains={one.example.org,*.two.example.org}')
render "$TMP/all.json" -f "$CI" "${BUILD[@]}" "${PROXY[@]}" "${PAY[@]}" "${MAIL[@]}" "${MORE[@]}"
rules "everything" "$TMP/all.json"
same "each workload has exactly its database and its secret files" "$WHAT" "$(jq -r "$PODS$CLASSES"' | [pods | select(.name | test("secrets-birth") | not)
  | (.name | ltrimstr("grid-")) as $p | [.spec.volumes[] | .csi.volumeAttributes.secretProviderClass // empty
    | if startswith("grid-database-") then "database/" + ltrimstr("grid-database-") else ($objects[.] // "" | scan("objectName: ([^,}]+)")[0]) end]
  | sort | [$p] + . | join(" ")] | sort[]' "$TMP/all.json")"
same "each workload is told exactly this" "$(awk '/^[^ ]/ { w = $1; next } { for (i = 1; i <= NF; i++) print w, $i }' <<<"$SETTINGS" | LC_ALL=C sort)" \
  "$(jq -r "$PODS"'containers | ours | select(.pod.kind != "Pod") | (.pod.name | ltrimstr("grid-")) as $w | .c.env // [] | .[] | select(.name | test("^(OTEL_EXPORTER_OTLP_ENDPOINT|DEPLOY_ENV)$") | not)
    | (.value | sub("^/var/run/secrets/iogrid/"; "@") | sub("^http://grid-(?<n>[a-z-]+):8080"; ">\(.n)")) as $v | "\($w) \(.name)=\($v)"' "$TMP/all.json" | LC_ALL=C sort)"
same "every service sends its traces, the two applications and the jobs none" "$(jq -r "$PODS"'[pods | select(.kind == "Deployment") | .name | select(test("-(web|admin|cache|events)$") | not)] | sort | join(" ")' "$TMP/all.json")" \
  "$(jq -r "$PODS"'[containers | select(.c.env // [] | any(.name == "OTEL_EXPORTER_OTLP_ENDPOINT" and (.value | test("^http://.+:4317$")))) | .pod.name] | sort | join(" ")' "$TMP/all.json")"
same "nothing waits" "" "$(jq -r '.[] | select((.kind == "Deployment" and .spec.replicas != 1) or .spec.suspend == true) | .metadata.name' "$TMP/all.json")"
same "the address of the proxy is offered" "=proxy.example.org:443 =proxy.example.org:443" "$(env_of "$TMP/all.json" gateway-bff PROXY_ENDPOINT) $(env_of "$TMP/all.json" web PROXY_ENDPOINT)"
same "builds read their stored database address" "=/var/run/secrets/iogrid/build-database" "$(env_of "$TMP/all.json" build-gateway DATABASE_URL_FILE)"
same "a stored credential is read from its own path" "mounted/data/default/shared/user-wallet/e1 value" \
  "$(jq -r '.[] | select(.metadata.name == "grid-settlement-worker-files") | .spec.parameters.objects | capture("secretPath: (?<p>[^,]+), secretKey: (?<k>[a-z]+)") | "\(.p) \(.k)"' "$TMP/all.json")"
render "$TMP/relay.json" -f "$CI" --set mail.logBody=false --set mail.host=relay.example.org --set mail.tls=false
same "a mail server without a login may be one without encryption" "=relay.example.org =false" "$(env_of "$TMP/relay.json" identity-svc SMTP_HOST) $(env_of "$TMP/relay.json" identity-svc SMTP_STARTTLS)"
render "$TMP/ninth.json" -f "$CI" "${BUILD[@]}" --set builds.databaseCredential= \
  --set-json 'bindings.build={"capability":"postgres","contract":"v1","path":"mounted/data/default/shared/binding-build/e1","mountPath":"/bindings/build"}'
rules "a ninth binding" "$TMP/ninth.json"
same "a ninth binding is read like the others" "=/bindings/build" "$(env_of "$TMP/ninth.json" build-gateway DATABASE_BINDING_DIR)"
OTHER=(--set cache.install=false --set cache.host=cache.other.svc --set cache.namespace=other --set cache.podLabels.app=cache --set cache.credential=cache
  --set events.install=false --set events.host=events.other.svc --set events.namespace=other --set events.podLabels.app=events --set events.username=grid --set events.credential=events)
render "$TMP/other.json" -f "$CI" "${OTHER[@]}"
rules "an existing cache and event server" "$TMP/other.json"
same "neither is installed a second time" "" "$(jq -r '.[] | select(.metadata.name | test("^grid-(cache|events)$")) | .metadata.name' "$TMP/other.json")"
same "the existing ones are used" "=redis://cache.other.svc:6379/0 =nats://grid@events.other.svc:4222" "$(env_of "$TMP/other.json" antiabuse-svc REDIS_URL) $(env_of "$TMP/other.json" antiabuse-svc NATS_URL)"
# Images of another organization: public ones through the Sovereign's copy, private ones from where they are.
OWN=(--set images.web.repository=ghcr.io/acme/web --set images.web.tag=9 --set images.web.digest=sha256:aa)
image_of() { jq -r --arg n "grid-$2" '.[] | select(.kind == "Deployment" and .metadata.name == $n) | .spec.template.spec.containers[0].image' "$1"; }
render "$TMP/own.json" -f "$CI" "${OWN[@]}"
same "an image of another organization comes through the copy of the Sovereign" \
  "registry.example.org/proxy-ghcr/acme/web:9@sha256:aa registry.example.org/openova-io/openova/iogrid-admin:$VERSION" "$(image_of "$TMP/own.json" web) $(image_of "$TMP/own.json" admin)"
render "$TMP/direct.json" -f "$CI" "${OWN[@]}" --set imagesDirect=true --set 'imagePullSecrets[0].name=own-pull'
same "or straight from its host, with the Secret for it" "ghcr.io/acme/web:9@sha256:aa own-pull" \
  "$(image_of "$TMP/direct.json" web) $(jq -r '.[] | select(.kind == "Deployment" and .metadata.name == "grid-web") | .spec.template.spec.imagePullSecrets[].name' "$TMP/direct.json")"
same "the cache comes through the registry all the same" "$(image_of "$TMP/ci.json" cache)" "$(image_of "$TMP/direct.json" cache)"

# Without an order nobody passes openova.* and the bindings are written by hand, below names of one's own.
HAND=(--set route.hosts.web=iogrid.acme.example.org --set route.hosts.api=iogrid-api.acme.example.org --set route.hosts.admin=iogrid-admin.acme.example.org
  --set global.imageRegistry=registry.example.org --set cache.install=true --set events.install=true --set secretsBirth.install=true)
for a in $(yq '.bindings | keys | .[]' "$CI"); do
  HAND+=(--set "bindings.$a.capability=postgres,bindings.$a.contract=v1,bindings.$a.path=mounted/data/acme/shared/binding-iogrid-$a/e1,bindings.$a.mountPath=/bindings/$a")
done
helm template iogrid "$CHART" -n acme "${HAND[@]}" > "$TMP/raw.yaml"
yq -o=json -I=0 '.' "$TMP/raw.yaml" | jq -s 'map(select(. != null))' > "$TMP/hand.json"
same "installed by hand, the same objects as by an order" "$(jq -r 'map(.kind) | sort | join(" ")' "$TMP/ci.json")" "$(jq -r 'map(.kind) | sort | join(" ")' "$TMP/hand.json")"
same "each at the HTTPS listener of the Organization" "console-https-acme" "$(jq -r '[.[] | select(.kind == "HTTPRoute") | .spec.parentRefs[].sectionName] | unique | join(" ")' "$TMP/hand.json")"
none "every object is in the own namespace and named after the release" "$TMP/hand.json" '.[] | select(.metadata.namespace != "acme" or (.metadata.name | test("^(iogrid|secrets-birth)(-|$)") | not)) | "\(.kind) \(.metadata.namespace)/\(.metadata.name)"'

echo "== R: refused"
refused "a database missing" "bindings.vpn is missing" -f "$CI" --set bindings.vpn=null
refused "a database that nobody requires" "the Blueprint requires no database other" -f "$CI" --set bindings.other.capability=postgres
refused "another contract" "bindings.web is postgres/v2" -f "$CI" --set bindings.web.contract=v2
refused "one database for two services" "bindings.admin.path is also bindings.web.path" -f "$CI" --set bindings.web.path=mounted/data/default/shared/binding-admin/e1
refused "a path that is no binding" "bindings.web.path" -f "$CI" --set bindings.web.path=mounted/data/default/shared/user-web/e1
refused "the path of another namespace" "bindings.web.path" -f "$CI" --set bindings.web.path=mounted/data/other/shared/binding-web/e1
refused "no host name" "route.hosts.web" -f "$CI" --set-json openova.endpoints=[]
refused "no cache" "cache.install is off and cache.host is empty" -f "$CI" --set cache.install=false
refused "two event servers" "events.install and events.host are both set" -f "$CI" --set events.host=x --set events.podLabels.a=b
refused "an existing cache without labels" "cache.podLabels is empty" -f "$CI" --set cache.install=false --set cache.host=x
refused "an event server of its own in two regions" "events.install keeps its records on a volume of one region" -f "$CI" --set openova.topology.mode=active-passive
refused "no passwords" "secretsBirth.install is off" -f "$CI" --set secretsBirth.install=false
refused "no registry" "global.imageRegistry is empty" -f "$CI" --set global.imageRegistry=
refused "a mail user without a password" "mail.username and mail.credential belong together" -f "$CI" --set mail.logBody=false --set mail.host=m --set mail.username=x
refused "a login at a mail server without encryption" "mail.tls is off" -f "$CI" --set mail.logBody=false --set mail.host=m --set mail.username=x --set mail.credential=x --set mail.tls=false
SERVER=(--set events.install=false --set events.host=x --set events.podLabels.a=b)
refused "a password of the event server without its user" "events.username and events.credential belong together" -f "$CI" "${SERVER[@]}" --set events.credential=x
refused "a user of the event server without a password" "events.username and events.credential belong together" -f "$CI" "${SERVER[@]}" --set events.username=x
refused "a password by another name" "secretsBirth.epochs.service_token: this installation makes no value of that name" -f "$CI" --set secretsBirth.epochs.service_token=2
refused "a password that is stored, not made" "secretsBirth.epochs.events-password: this installation makes no value" -f "$CI" "${SERVER[@]}" --set secretsBirth.epochs.events-password=2
refused "an epoch that is no number" "secretsBirth.epochs.service-token is two" -f "$CI" --set secretsBirth.epochs.service-token=two
refused "an epoch below 1" "secretsBirth.epochs.service-token is 0" -f "$CI" --set secretsBirth.epochs.service-token=0
for range in 10.20.0.0/99 10.20.0.0/33 0.0.0.0/0 10.0.0.0/7 999.1.1.1/16 10.20.0/16 010.1.1.1/16; do
  refused "the range $range" "databaseRanges: \"$range\" is not an address range" -f "$CI" --set-json "databaseRanges=[\"$range\"]"
done
refused "sign-in links in the log beside a mail server" "mail.logBody is only for an installation without a mail server" -f "$CI" --set mail.host=m
refused "a Google client without its secret" "google.clientId and google.credential belong together" -f "$CI" --set google.clientId=x
refused "builds without their database" "builds.enabled needs a database" -f "$CI" --set builds.enabled=true
refused "a proxy without a certificate" "proxy.enabled needs proxy.certificateCredential" -f "$CI" --set proxy.enabled=true
refused "payments without a wallet" "settlement.enabled needs settlement.walletCredential" -f "$CI" --set settlement.enabled=true
refused "a password in the place of a name" "is not the name of a stored credential" -f "$CI" --set mail.logBody=false --set mail.host=m --set mail.username=x --set 'mail.credential=Pass word!'
helm template grid "$CHART" -n default -f "$CI" --set cache.install=false --set secretsBirth.install=false > /dev/null 2> "$TMP/err" || true
same "everything that is missing is said at once" 2 "$(grep -cE '^  - (cache|secretsBirth)[.]install' "$TMP/err")"

[ "$bad" = 0 ] || { echo "render: FAILED" >&2; exit 1; }
echo "render: all cases passed"
