#!/usr/bin/env bash
# bp-iogrid chart test: bash products/iogrid/chart/tests/render.sh [<chart dir>]
#
# D  Nothing bound: no object at all. The defaults of configSchema are those of values.yaml, the schema
#    is closed, and no part of it is about paying somebody.
# C  A complete installation (ci/render-values.yaml): the objects by kind; the two workloads that wait
#    for something at 0 replicas; two pods, spread and with a disruption budget, for the three services that
#    may have them and for nobody else; measurements announced where there are some; every container, also an init container, with an image through the
#    registry, requests, limits, the restricted security context and, in a Deployment, probes; no Secret
#    object and no secret in an environment; every file a variable names is mounted, and every mounted
#    file is named; the birth Job writes exactly the paths that pods read; both stores ask for their
#    password. The settings that are empty are those of the table NONE.
# U  A change reaches the pods that read it, and no other: a new password, a new binding, another size of
#    the event store, another configuration.
# O  Everything on, and an existing cache and event server: the same rules hold, and each workload has exactly
#    the database and the secret files of the table WHAT and the settings of the table SETTINGS.
# S  Sign-in at the platform: an issuer registers the release and changes no pod; `enabled` gives web and
#    admin, and nobody else, the client and its secret as a file.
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
build-gateway build-api-key build-database build-secrets-key build-storage-id build-storage-secret dispatch-token events-password identity-internal service-token
cache cache-password
events events-password
function-test events-password service-token
gateway-bff service-token
identity-svc cache-password database/identity google-secret identity-internal jwt-signing mail-password service-token
providers-svc database/providers events-password service-token
proxy-gateway cache-password events-password proxy-certificate proxy-key service-token
report service-token
vpn-gateway
vpn-svc database/vpn events-password service-token
web app-mail-password database/web google-secret service-token web-session
workloads-svc database/workloads dispatch-token service-token"
# What each workload is told with everything switched on, written by hand from what the services read.
# X=@<name> is an entry of SETTINGS_FILES, a secret file; ><name> is the address of a workload of this release. A line that is missing or
# different here is a service that uses a default of its own: another address, no login, no limit.
SETTINGS="$(cat <<'END'
admin
  DATABASE_BINDING_DIR=/bindings/admin LOG_LEVEL=warn
  IOGRID_SERVICE_TOKEN=@service-token AUTH_SECRET=@admin-session EMAIL_SERVER_PASSWORD=@app-mail-password GOOGLE_CLIENT_SECRET=@google-secret
  AUTH_TRUST_HOST=true AUTH_URL=https://admin-grid.acme.example.org GOOGLE_CLIENT_ID=client
  EMAIL_SERVER_HOST=mail.example.org EMAIL_SERVER_PORT=2587 EMAIL_SERVER_USER=grid EMAIL_FROM=no-reply@grid.acme.example.org
  IOGRID_ADMIN_EMAILS=operator@example.org,second@example.org IOGRID_ADMIN_HOST=admin-grid.acme.example.org IOGRID_SITE_URL=https://grid.acme.example.org
  IOGRID_GATEWAY_BFF_URL=>gateway-bff IOGRID_PROVIDERS_RPC_URL=>providers-svc
antiabuse-svc
  DATABASE_BINDING_DIR=/bindings/antiabuse LOG_LEVEL=warn BLOCK_DOMAINS=one.example.org,*.two.example.org
  REDIS_URL=redis://grid-cache:6379/0 REDIS_PASSWORD=@cache-password NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS=@events-password
billing-svc
  DATABASE_BINDING_DIR=/bindings/billing LOG_LEVEL=warn WEB_BASE_URL=https://grid.acme.example.org
  NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS=@events-password
build-gateway
  DATABASE_URL=@build-database LOG_LEVEL=warn IOGRID_SERVICE_TOKEN=@service-token IDENTITY_INTERNAL_TOKEN=@identity-internal
  BUILD_GATEWAY_DISPATCH_TOKEN=@dispatch-token BUILD_GATEWAY_STATIC_API_KEY=@build-api-key
  BUILD_GATEWAY_STATIC_WORKSPACE=11111111-1111-4111-8111-111111111111 BUILD_GATEWAY_STATIC_USER=22222222-2222-4222-8222-222222222222
  BUILD_GATEWAY_S3_ENDPOINT=https://objects.example.org BUILD_GATEWAY_S3_BUCKET=grid-builds BUILD_GATEWAY_S3_REGION=region-1 BUILD_GATEWAY_S3_PATH_STYLE=false
  BUILD_GATEWAY_S3_ACCESS_KEY_ID=@build-storage-id BUILD_GATEWAY_S3_SECRET_ACCESS_KEY=@build-storage-secret BUILD_GATEWAY_SECRETS_KEY=@build-secrets-key
  BUILD_GATEWAY_MAX_STORED_MB=6000 GOMEMLIMIT=400MiB NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS=@events-password
  IDENTITY_SVC_URL=>identity-svc PROVIDERS_SVC_URL=>providers-svc WORKLOADS_SVC_URL=>workloads-svc BILLING_SVC_URL=>billing-svc
gateway-bff
  LOG_LEVEL=warn IOGRID_SERVICE_TOKEN=@service-token
  IDENTITY_SVC_URL=>identity-svc PROVIDERS_SVC_URL=>providers-svc WORKLOADS_SVC_URL=>workloads-svc ANTIABUSE_SVC_URL=>antiabuse-svc
  BILLING_SVC_URL=>billing-svc VPN_SVC_URL=>vpn-svc VPN_GATEWAY_URL=>vpn-gateway TELEMETRY_SVC_URL=>telemetry-svc
  JWKS_URL=>identity-svc/v1/.well-known/jwks.json JWT_ISSUER=https://api-grid.acme.example.org/identity
  CORS_ALLOWED_ORIGINS=https://grid.acme.example.org PROXY_ENDPOINT=proxy.example.org:443
identity-svc
  DATABASE_BINDING_DIR=/bindings/identity LOG_LEVEL=warn
  IOGRID_SERVICE_TOKEN=@service-token IDENTITY_INTERNAL_TOKEN=@identity-internal JWT_SIGNING_SECRET=@jwt-signing
  REDIS_URL=redis://grid-cache:6379/0 REDIS_PASSWORD=@cache-password
  BASE_URL=https://api-grid.acme.example.org JWT_ISSUER=https://api-grid.acme.example.org/identity ALLOWED_RETURN_HOSTS=grid.acme.example.org
  SMTP_HOST=mail.example.org SMTP_PORT=2587 SMTP_USERNAME=grid SMTP_PASSWORD=@mail-password SMTP_STARTTLS=true
  SMTP_FROM=no-reply@grid.acme.example.org SMTP_FROM_NAME=ioGrid
  GOOGLE_CLIENT_ID=client GOOGLE_CLIENT_SECRET=@google-secret GOOGLE_REDIRECT_URL=https://grid.acme.example.org/api/auth/callback/google
providers-svc
  DATABASE_BINDING_DIR=/bindings/providers LOG_LEVEL=warn IOGRID_SERVICE_TOKEN=@service-token CARRIER_NAT_ADDRESSES=203.0.113.7,198.51.100.0/24
  NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS=@events-password
proxy-gateway
  LOG_LEVEL=warn LISTEN_ADDR=:8443 IOGRID_SERVICE_TOKEN=@service-token
  TLS_CERT_PATH=/var/run/secrets/iogrid/proxy-certificate TLS_KEY_PATH=/var/run/secrets/iogrid/proxy-key
  REDIS_URL=redis://grid-cache:6379/0 REDIS_PASSWORD=@cache-password NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS=@events-password
  ANTIABUSE_SVC_URL=>antiabuse-svc WORKLOADS_SVC_URL=>workloads-svc BILLING_SVC_URL=>billing-svc
report
  LOG_LEVEL=warn IOGRID_SERVICE_TOKEN=@service-token IOGRID_GATEWAY_BFF_URL=>gateway-bff
vpn-gateway
  LOG_LEVEL=warn SERVER_ENDPOINT=grid.acme.example.org:51820 WG_LISTEN_ENABLE=true SUPPORTED_COUNTRIES=US,DE BLOCKLIST_FILE=/etc/iogrid/blocklist.txt
vpn-svc
  DATABASE_BINDING_DIR=/bindings/vpn LOG_LEVEL=warn IOGRID_SERVICE_TOKEN=@service-token
  NATS_URL=nats://iogrid@grid-events:4222 NATS_CREDENTIALS=@events-password PROVIDERS_SVC_URL=>providers-svc BILLING_SVC_URL=>billing-svc
web
  DATABASE_BINDING_DIR=/bindings/web LOG_LEVEL=warn
  IOGRID_SERVICE_TOKEN=@service-token AUTH_SECRET=@web-session EMAIL_SERVER_PASSWORD=@app-mail-password GOOGLE_CLIENT_SECRET=@google-secret
  AUTH_TRUST_HOST=true AUTH_URL=https://grid.acme.example.org GOOGLE_CLIENT_ID=client
  EMAIL_SERVER_HOST=mail.example.org EMAIL_SERVER_PORT=2587 EMAIL_SERVER_USER=grid EMAIL_FROM=no-reply@grid.acme.example.org
  IOGRID_API_URL=https://api-grid.acme.example.org PROXY_ENDPOINT=proxy.example.org:443
  IOGRID_GATEWAY_BFF_URL=>gateway-bff IOGRID_IDENTITY_SVC_URL=>identity-svc IOGRID_PRIVATE_BETA=true
workloads-svc
  DATABASE_BINDING_DIR=/bindings/workloads LOG_LEVEL=warn IOGRID_SERVICE_TOKEN=@service-token BUILD_GATEWAY_DISPATCH_TOKEN=@dispatch-token
  GOMEMLIMIT=400MiB PROVIDERS_SVC_URL=>providers-svc FORWARDER_LISTEN_ADDR=:9091 WORKLOADS_SVC_PROVIDER_ENDPOINT=grid-workloads-svc:9091 BUILD_GATEWAY_INTERNAL_URL=>build-gateway
END
)"
# The settings that are empty in an installation without mail server, Google, blocked domains and the two
# that wait. Each of these services was read: it takes empty for none. One that takes empty for a default
# of its own, such as identity-svc its SMTP_HOST, must never stand here.
NONE="admin EMAIL_SERVER_HOST EMAIL_SERVER_USER GOOGLE_CLIENT_ID
antiabuse-svc BLOCK_DOMAINS
build-gateway BUILD_GATEWAY_S3_BUCKET BUILD_GATEWAY_S3_ENDPOINT BUILD_GATEWAY_STATIC_USER BUILD_GATEWAY_STATIC_WORKSPACE
gateway-bff PROXY_ENDPOINT
identity-svc GOOGLE_CLIENT_ID SMTP_USERNAME
web EMAIL_SERVER_HOST EMAIL_SERVER_USER GOOGLE_CLIENT_ID PROXY_ENDPOINT"
CLASSES='([.[] | select(.kind == "SecretProviderClass") | {key: .metadata.name, value: .spec.parameters.objects}] | from_entries) as $objects'

rules() { # <name of the render> <json file>
  local n="$1" f="$2"
  none "$n: every image comes through the registry, with a tag" "$f" "$PODS"'containers
    | select(.c.image | test("^registry[.]example[.]org/[^:@]+:[^:@]+(@sha256:[0-9a-f]{64})?$") | not) | "\(.pod.name)/\(.c.name): \(.c.image)"'
  none "$n: every container has requests and limits" "$f" "$PODS"'containers
    | select([.c.resources.requests.cpu, .c.resources.requests.memory, .c.resources.limits.cpu, .c.resources.limits.memory] | any(. == null))
    | "\(.pod.name)/\(.c.name)"'
  none "$n: what a service may use for its data is below its memory limit" "$f" "$PODS"'containers | .pod.name as $p | (.c.env // [] | .[] | select(.name == "GOMEMLIMIT") | .value | rtrimstr("MiB") | tonumber) as $go
    | (.c.resources.limits.memory | if endswith("Gi") then (rtrimstr("Gi") | tonumber * 1024) else (rtrimstr("Mi") | tonumber) end) as $max | select($go * 1.2 > $max) | "\($p): \($go) of \($max)"'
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
  # Helm must not remove the old class: old pods need it until the new ones are ready.
  none "$n: Helm keeps every class" "$f" '.[] | select(.kind == "SecretProviderClass" and .metadata.annotations["helm.sh/resource-policy"] != "keep") | .metadata.name'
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
  # The expression of the platform's policy secret-not-in-env, for the pods of others and init containers too:
  # no variable with such a name has a value. The one exception is a setting of proxy-gateway, which is a path
  # and nothing else, and which that service takes in no other way.
  none "$n: no variable that is named like a secret has a value" "$f" "$PODS"'containers | .pod.name as $p | .c.env // [] | .[]
    | select((.value // "") != "" and (.name | test("PASSWORD|TOKEN|KEY|SECRET"; "i")))
    | select("\($p) \(.name)=\(.value)" != "grid-proxy-gateway TLS_KEY_PATH=/var/run/secrets/iogrid/proxy-key") | "\($p): \(.name)"'
  none "$n: no secret in an environment" "$f" "$PODS"'containers | .pod.name as $p | .c.env // [] | .[]
    | select(.valueFrom.secretKeyRef != null or ((.value // "") | test("://[^/@]*:[^/@]*@"))) | "\($p): \(.name)"'
  none "$n: SETTINGS_FILES is a list of settings with paths" "$f" "$PODS"'containers | .pod.name as $p | .c.env // [] | .[] | select(.name == "SETTINGS_FILES")
    | select(.value | test("^[A-Z0-9_]+=/var/run/secrets/iogrid(-sign-in)?/[a-z-]+( [A-Z0-9_]+=/var/run/secrets/iogrid(-sign-in)?/[a-z-]+)*$") | not) | "\($p): \(.value)"'
  none "$n: no variable comes twice, also not in SETTINGS_FILES" "$f" "$PODS"'containers | .pod.name as $p
    | [.c.env // [] | .[] | .name, (select(.name == "SETTINGS_FILES") | .value | split(" ")[] | split("=")[0])] | group_by(.)[] | select(length > 1) | "\($p): \(.[0])"'
  # The files of a pod: what its SecretProviderClass mounts, against what its variables name.
  none "$n: every file a variable names is mounted, and every mounted file is named" "$f" "$PODS"'
    ([.[] | select(.kind == "SecretProviderClass") | {key: .metadata.name, value: [.spec.parameters.objects | scan("objectName: ([^,}]+)")[0]]}] | from_entries) as $classes
    | pods | select(.kind != "Pod") | select(.name | test("secrets-birth|-(cache|events)$") | not) | . as $p
    | ([.spec.volumes[] as $v | .spec.containers[].volumeMounts[] | select(.name == $v.name and (.mountPath | startswith("/var/run/secrets/"))) | .mountPath as $at
        | if $v.secret then $v.secret.items[].path else ($v.csi.volumeAttributes.secretProviderClass | $classes[.] // ["no class \(.)"] | .[]) end | "\($at)/\(.)"] | sort) as $mounted
    | ([.spec.containers[].env[] | if .name == "SETTINGS_FILES" then .value | split(" ")[] | sub("^[^=]*="; "") else .value // "" end | select(startswith("/var/run/secrets/"))] | sort) as $named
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
  # No program of the services pays anybody, and nothing here may bring one back: not a setting, not a wallet.
  none "$n: nothing pays anybody" "$f" '.. | strings | select(test("settlement|payout|wallet|solana|grid_token"; "i")) | .[0:200]'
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
same "paying somebody is no setting, neither of the card nor of the chart" "" "$(jq -r '.. | objects | keys[] | select(test("settlement|payout|wallet"; "i"))' "$TMP/schema.json" "$TMP/values.json")"
same "an order cannot choose the registry of the images" "false" "$(jq '.properties | has("global") or has("images") or has("helperImages") or has("imagesDirect") or has("imagePullSecrets")' "$TMP/schema.json")"
same "the card knows the same passwords as the birth Job" "$(helm template grid "$CHART" -n default -f "$CHART/ci/nodeport-render-values.yaml" | yq 'select(.kind == "ConfigMap") | .data.plan // ""' | sed -nE 's|^[^ ]*/grid-([a-z-]+)/e1 .*|\1|p' | sort)" \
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
Deployment 14
HTTPRoute 3
Job 1
NetworkPolicy 16
PersistentVolumeClaim 1
Pod 1
PodDisruptionBudget 3
SecretProviderClass 22
Service 14
ServiceAccount 16" "$(jq -r 'group_by(.kind)[] | "\(.[0].kind) \(length)"' "$TMP/ci.json")"
same "two workloads wait" "grid-build-gateway grid-proxy-gateway" \
  "$(jq -r '[.[] | select(.kind == "Deployment" and .spec.replicas == 0) | .metadata.name] | sort | join(" ")' "$TMP/ci.json")"
none "nothing of the report exists while it is off" "$TMP/ci.json" '.[] | select(.metadata.name | test("report")) | "\(.kind) \(.metadata.name)"'
# TWICE is written by hand from the services' code, as the table "Copies" of the README; every other one keeps
# something in memory that a second copy would miss, or changes its tables without a lock.
TWICE="grid-admin grid-billing-svc grid-web"
same "these run twice and no other" "$TWICE" "$(jq -r '[.[] | select(.kind == "Deployment" and .spec.replicas > 1) | select(.spec.replicas == 2) | .metadata.name] | sort | join(" ")' "$TMP/ci.json")"
same "each on two nodes where it can" "$TWICE" "$(jq -r '[.[] | select(.kind == "Deployment" and .spec.template.spec.topologySpreadConstraints == [{maxSkew: 1, topologyKey: "kubernetes.io/hostname", whenUnsatisfiable: "ScheduleAnyway", labelSelector: .spec.selector}]) | .metadata.name] | sort | join(" ")' "$TMP/ci.json")"
same "each with a budget for its own pods that lets a node be emptied, and no other" "$TWICE" "$(jq -r '. as $all | [.[] | select(.kind == "PodDisruptionBudget") | . as $b
  | if ([$all[] | select(.kind == "Deployment" and .spec.selector == $b.spec.selector and .spec.replicas > $b.spec.minAvailable) | .metadata.name] == [$b.metadata.name]) and $b.spec.minAvailable == 1 then $b.metadata.name else "\($b.metadata.name) does not fit" end] | sort | join(" ")' "$TMP/ci.json")"
same "the website and the console go on during an update" "grid-admin 1 0,grid-web 1 0" "$(jq -r '[.[] | select(.kind == "Deployment" and .spec.strategy.type == "RollingUpdate") | "\(.metadata.name) \(.spec.strategy.rollingUpdate | "\(.maxSurge) \(.maxUnavailable)")"] | sort | join(",")' "$TMP/ci.json")"
none "every other Deployment stops the old pod first" "$TMP/ci.json" '.[] | select(.kind == "Deployment" and .spec.strategy != {type: "Recreate"}) | .metadata.name | select(. != "grid-web" and . != "grid-admin")'
same "one pod on purpose is said in the platform's word, for the two stores alone" "grid-cache grid-events" "$(jq -r '[.[] | select(.kind == "Deployment" and .metadata.labels["openova.io/singleton-db"] == "true") | .metadata.name] | sort | join(" ")' "$TMP/ci.json")"
# The ten services answer at /metrics (coordinator/shared/server); the applications and the stores do not.
same "measurements are announced where there are some" "antiabuse-svc billing-svc build-gateway gateway-bff identity-svc providers-svc proxy-gateway vpn-gateway vpn-svc workloads-svc" \
  "$(jq -r '[.[] | select(.kind == "Deployment") | . as $d | .spec.template.metadata.annotations | select(."prometheus.io/scrape" == "true" and ."prometheus.io/path" == "/metrics")
    | ."prometheus.io/port" as $p | select($d.spec.template.spec.containers[0].ports | any(.name == "http" and (.containerPort | tostring) == $p)) | $d.metadata.name | ltrimstr("grid-")] | sort | join(" ")' "$TMP/ci.json")"
same "and nowhere else" "10" "$(jq -r '[.[] | select(.kind == "Deployment" and (.spec.template.metadata.annotations // {} | keys | any(startswith("prometheus.io/"))))] | length' "$TMP/ci.json")"
traced() { jq -r "$PODS"'[containers | select(.c.env // [] | any(.name == "OTEL_EXPORTER_OTLP_ENDPOINT" and (.value | test("^http://.+:4317$")))) | .pod.name | ltrimstr("grid-")] | sort | join(" ")' "$1"; }
same "and the same ten send traces, without a setting" "antiabuse-svc billing-svc build-gateway gateway-bff identity-svc providers-svc proxy-gateway vpn-gateway vpn-svc workloads-svc" "$(traced "$TMP/ci.json")"
render "$TMP/quiet.json" -f "$CI" --set telemetry.enabled=false
same "telemetry.enabled ends that" "" "$(traced "$TMP/quiet.json")"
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
# env_of <render> <workload> <variable>; file_of <render> <workload> <setting>: its path in SETTINGS_FILES
env_of() { jq -r --arg w "grid-$2" --arg e "$3" '.[] | select(.kind == "Deployment" and .metadata.name == $w) | .spec.template.spec.containers[0].env[] | select(.name == $e) | "=\(.value)"' "$1"; }
file_of() { env_of "$1" "$2" SETTINGS_FILES | sed 's/^=//' | tr ' ' '\n' | sed -n "s/^$3=//p"; }
same "nobody but the website may be returned to" "=grid.acme.example.org" "$(env_of "$TMP/ci.json" identity-svc ALLOWED_RETURN_HOSTS)"
same "the website is open" "=false" "$(env_of "$TMP/ci.json" web IOGRID_PRIVATE_BETA)"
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
same "what exists for one processor asks for it" "grid-admin grid-function-test grid-web" "$(jq -r "$PODS"'[pods | select(.spec.nodeSelector == {"kubernetes.io/arch": "amd64"}) | .name] | sort | join(" ")' "$TMP/ci.json")"

echo "== U: what a change reaches"
render "$TMP/epoch.json" -f "$CI" --set secretsBirth.epochs.web-session=2
same "a new session key restarts the website alone" "grid-web" "$(restarted "$TMP/ci.json" "$TMP/epoch.json")"
rules "a new session key" "$TMP/epoch.json"
render "$TMP/moved.json" -f "$CI" --set bindings.vpn.path=mounted/data/default/shared/binding-vpn/e2
same "a new binding restarts its reader alone" "grid-vpn-svc" "$(restarted "$TMP/ci.json" "$TMP/moved.json")"
render "$TMP/role.json" -f "$CI" --set openbao.role=other
same "another way to the store gives every class a new name" "" "$(jq -rn --slurpfile a "$TMP/ci.json.raw" --slurpfile b "$TMP/role.json.raw" 'def names: [.[0][] | select(.kind == "SecretProviderClass") | .metadata.name]; ($a | names) as $x | $b | names[] | select(. as $n | $x | index($n))')"
classes() { jq -r '[.[] | select(.kind == "SecretProviderClass") | .metadata.name] | sort[]' "$1.raw"; }
render "$TMP/file.json" -f "$CI" --set google.clientId=id --set google.credential=g
same "one more file gives a new name to the lists that hold it, and to no other" "grid-admin-files grid-identity-svc-files grid-web-files" \
  "$(LC_ALL=C comm -13 <(classes "$TMP/ci.json") <(classes "$TMP/file.json") | sed -E 's/-[0-9a-f]{10}$//' | paste -sd' ')"
rules "one more file" "$TMP/file.json"
render "$TMP/again.json" -f "$CI"
same "the same input gives the same names" "$(classes "$TMP/ci.json")" "$(classes "$TMP/again.json")"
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
  --set builds.apiKeyCredential=build-key --set builds.workspace=11111111-1111-4111-8111-111111111111 --set builds.user=22222222-2222-4222-8222-222222222222
  --set builds.storageBucket=grid-builds --set builds.storageRegion=region-1 --set builds.storagePathStyle=false --set builds.storageMegabytes=6000
  --set builds.storageKeyIdCredential=build-storage-id --set builds.storageKeyCredential=build-storage-key)
PROXY=(--set proxy.enabled=true --set proxy.address=proxy.example.org:443 --set proxy.certificateCredential=proxy-chain --set proxy.keyCredential=proxy-key)
MAIL=(--set mail.host=mail.example.org --set mail.port=2587 --set mail.username=grid --set mail.credential=mail --set google.clientId=client --set google.credential=google)
MORE=(--set transparencyReport.enabled=true --set privateBeta=true --set logLevel=warn --set 'vpnCountries={US,DE}'
  --set 'admins.emails={operator@example.org,second@example.org}' --set 'carrierNatAddresses={203.0.113.7,198.51.100.0/24}' --set 'blockedDomains={one.example.org,*.two.example.org}')
render "$TMP/all.json" -f "$CI" "${BUILD[@]}" "${PROXY[@]}" "${MAIL[@]}" "${MORE[@]}"
rules "everything" "$TMP/all.json"
same "each workload has exactly its database and its secret files" "$WHAT" "$(jq -r "$PODS$CLASSES"' | [pods | select(.name | test("secrets-birth") | not)
  | (.name | ltrimstr("grid-")) as $p | [.spec.volumes[] | .csi.volumeAttributes.secretProviderClass // empty
    | if startswith("grid-database-") then "database/" + ltrimstr("grid-database-") else ($objects[.] // "" | scan("objectName: ([^,}]+)")[0]) end]
  | sort | [$p] + . | join(" ")] | sort[]' "$TMP/all.json")"
same "each workload is told exactly this" "$(awk '/^[^ ]/ { w = $1; next } { for (i = 1; i <= NF; i++) print w, $i }' <<<"$SETTINGS" | LC_ALL=C sort)" \
  "$(jq -r "$PODS"'containers | ours | select(.pod.kind != "Pod") | (.pod.name | ltrimstr("grid-")) as $w | .c.env // [] | .[] | select(.name | test("^(OTEL_EXPORTER_OTLP_ENDPOINT|DEPLOY_ENV)$") | not)
    | if .name == "SETTINGS_FILES" then .value | split(" ")[] | sub("=/var/run/secrets/iogrid/"; "=@") else "\(.name)=\(.value | sub("^http://grid-(?<n>[a-z-]+):8080"; ">\(.n)"))" end
    | "\($w) \(.)"' "$TMP/all.json" | LC_ALL=C sort)"
same "nothing waits" "" "$(jq -r '.[] | select((.kind == "Deployment" and .spec.replicas < 1) or .spec.suspend == true) | .metadata.name' "$TMP/all.json")"
same "and nothing else runs twice" "$TWICE" "$(jq -r '[.[] | select(.kind == "Deployment" and .spec.replicas > 1) | .metadata.name] | sort | join(" ")' "$TMP/all.json")"
same "the report runs once a quarter and never twice at a time" "0 3 1 1,4,7,10 * Etc/UTC Forbid" "$(jq -r '.[] | select(.kind == "CronJob") | .spec | "\(.schedule) \(.timeZone) \(.concurrencyPolicy)"' "$TMP/all.json")"
same "the address of the proxy is offered" "=proxy.example.org:443 =proxy.example.org:443" "$(env_of "$TMP/all.json" gateway-bff PROXY_ENDPOINT) $(env_of "$TMP/all.json" web PROXY_ENDPOINT)"
same "builds read their stored database address" "/var/run/secrets/iogrid/build-database" "$(file_of "$TMP/all.json" build-gateway DATABASE_URL)"
same "the key for customers' secrets is made for the one service that reads it" "mounted/data/default/sa/grid-build-gateway/grid-build-secrets-key/e1" \
  "$(jq -r '.[] | select(.kind == "SecretProviderClass") | .spec.parameters.objects | capture("objectName: build-secrets-key, secretPath: (?<p>[^,]+)") | .p' "$TMP/all.json")"
none "without builds there is no key for them" "$TMP/ci.json" '.. | strings | select(contains("build-secrets-key")) | .[0:200]'
same "a stored credential is read from its own path" "mounted/data/default/shared/user-proxy-key/e1 value" \
  "$(jq -r '.[] | select(.metadata.name == "grid-proxy-gateway-files") | .spec.parameters.objects | split("\n")[] | select(contains("objectName: proxy-key,")) | capture("secretPath: (?<p>[^,]+), secretKey: (?<k>[a-z]+)") | "\(.p) \(.k)"' "$TMP/all.json")"
render "$TMP/relay.json" -f "$CI" --set mail.host=relay.example.org --set mail.tls=false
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

echo "== S: sign-in at the platform"
ISSUER=(--set signIn.issuer=https://auth.example.org/realms/acme --set signIn.name=Acme)
render "$TMP/registered.json" -f "$CI" "${ISSUER[@]}"
same "an issuer alone restarts nobody" "" "$(restarted "$TMP/ci.json" "$TMP/registered.json")"
same "and adds the registration alone" "ConfigMap grid-sso-registration" "$(jq -rn --slurpfile a "$TMP/ci.json" --slurpfile b "$TMP/registered.json" 'def names: [.[0][] | "\(.kind) \(.metadata.name)"]; ($b | names) - ($a | names) | .[]')"
same "the platform finds it by its label, in its realm" "grid acme" "$(jq -r '.[] | select(.metadata.name == "grid-sso-registration") | "\(.metadata.labels["sso.openova.io/app-registration"]) \(.data.realm)"' "$TMP/registered.json")"
same "one client with a secret, the code flow alone, the narrow scope, and two return addresses" \
  '{"clientId":"grid","defaultClientScopes":["basic","email","profile"],"directAccessGrantsEnabled":false,"enabled":true,"fullScopeAllowed":false,"name":"ioGrid","publicClient":false,"redirectUris":["https://grid.acme.example.org/api/auth/callback/organization","https://admin-grid.acme.example.org/api/auth/callback/organization"],"standardFlowEnabled":true,"webOrigins":["https://grid.acme.example.org","https://admin-grid.acme.example.org"]}' \
  "$(jq -cS '.[] | select(.metadata.name == "grid-sso-registration") | .data["client.json"] | fromjson' "$TMP/registered.json")"
same "its secret is asked for in the own namespace" '{"data":[{"property":"client_secret","secretKey":"client-secret"}],"name":"grid-oidc","namespace":"default"}' \
  "$(jq -cS '.[] | select(.metadata.name == "grid-sso-registration") | .data["externalSecret.json"] | fromjson' "$TMP/registered.json")"
SECRETS='pods | .name as $p | .spec.volumes // [] | .[] | select(.secret or ([.projected.sources[]? | select(.secret)] != [])) | "\($p) \(.name) \(.secret.secretName) \(.secret.items // [] | map(.key) | join(",")) \(.secret.optional // false)"'
none "no pod mounts a Secret before the sign-in is switched on" "$TMP/registered.json" "$PODS$SECRETS"
render "$TMP/sign-in.json" -f "$CI" "${ISSUER[@]}" --set signIn.enabled=true
rules "sign-in at the platform" "$TMP/sign-in.json"
same "switched on, it restarts the website and the console alone" "grid-admin grid-web" "$(restarted "$TMP/registered.json" "$TMP/sign-in.json")"
same "they alone mount the one Secret of the product, and wait for it" "grid-admin sign-in grid-oidc client-secret false
grid-web sign-in grid-oidc client-secret false" "$(jq -r "$PODS$SECRETS" "$TMP/sign-in.json" | sort)"
for app in web admin; do
  same "$app is told who signs people in, and where its secret is" "=https://auth.example.org/realms/acme =grid =Acme /var/run/secrets/iogrid-sign-in/client-secret" \
    "$(env_of "$TMP/sign-in.json" $app IOGRID_OIDC_ISSUER) $(env_of "$TMP/sign-in.json" $app IOGRID_OIDC_CLIENT_ID) $(env_of "$TMP/sign-in.json" $app IOGRID_OIDC_NAME) $(file_of "$TMP/sign-in.json" $app IOGRID_OIDC_CLIENT_SECRET)"
done
same "no order can name the issuer" "false" "$(jq '.properties | has("signIn")' "$TMP/schema.json")"

render "$TMP/org.json" -f "$CI" -n org
same "the sample in another namespace: databases as they were bound, everything else from its own" "binding default own org" "$(jq -r '[.[] | select(.kind == "SecretProviderClass")
  | .spec.parameters.objects | scan("secretPath: mounted/data/([^/]+)/([^,]+)") | (if .[1] | startswith("shared/binding-") then "binding " else "own " end) + .[0]] | unique | join(" ")' "$TMP/org.json")"

echo "== R: refused"
refused "a sign-in without an issuer" "signIn.enabled needs signIn.issuer and signIn.name" -f "$CI" --set signIn.enabled=true --set signIn.name=Acme
refused "a sign-in without a name for its button" "signIn.enabled needs signIn.issuer and signIn.name" -f "$CI" "${ISSUER[@]}" --set signIn.name= --set signIn.enabled=true
for issuer in http://auth.example.org/realms/acme https://auth.example.org https://auth.example.org/realms/acme/ https://auth.example.org:8443/realms/acme https://u@auth.example.org/realms/acme; do
  refused "the issuer $issuer" "signIn.issuer is not of the form" -f "$CI" --set signIn.issuer="$issuer"
done
refused "a database missing" "bindings.vpn is missing" -f "$CI" --set bindings.vpn=null
refused "a database that nobody requires" "the Blueprint requires no database other" -f "$CI" --set bindings.other.capability=postgres
refused "another contract" "bindings.web is postgres/v2" -f "$CI" --set bindings.web.contract=v2
refused "one database for two services" "bindings.admin.path is also bindings.web.path" -f "$CI" --set bindings.web.path=mounted/data/default/shared/binding-admin/e1
refused "a path that is no binding" "bindings.web.path" -f "$CI" --set bindings.web.path=mounted/data/default/shared/user-web/e1
refused "no host name" "route.hosts.web" -f "$CI" --set-json openova.endpoints=[]
refused "no cache" "cache.install is off and cache.host is empty" -f "$CI" --set cache.install=false
refused "two event servers" "events.install and events.host are both set" -f "$CI" --set events.host=x --set events.podLabels.a=b
refused "an existing cache without labels" "cache.podLabels is empty" -f "$CI" --set cache.install=false --set cache.host=x
refused "an event server of its own in two regions" "events.install keeps its records on a volume of one region" -f "$CI" --set openova.topology.mode=active-passive
refused "no passwords" "secretsBirth.install is off" -f "$CI" --set secretsBirth.install=false
refused "no registry" "global.imageRegistry is empty" -f "$CI" --set global.imageRegistry=
refused "a mail user without a password" "mail.username and mail.credential belong together" -f "$CI" --set mail.host=m --set mail.username=x
refused "a login at a mail server without encryption" "mail.tls is off" -f "$CI" --set mail.host=m --set mail.username=x --set mail.credential=x --set mail.tls=false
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
refused "a Google client without its secret" "google.clientId and google.credential belong together" -f "$CI" --set google.clientId=x
refused "builds without their database" "builds.enabled needs a database" -f "$CI" --set builds.enabled=true
for k in storageAddress storageBucket storageKeyIdCredential storageKeyCredential apiKeyCredential workspace user; do
  refused "builds without $k" "builds.enabled needs builds.$k" -f "$CI" "${BUILD[@]}" --set "builds.$k="
done
for a in http://objects.example.org https://objects.example.org:9000 https://objects.example.org/grid; do
  refused "the store $a" "builds.storageAddress is not of the form" -f "$CI" "${BUILD[@]}" --set "builds.storageAddress=$a"
done
refused "a store with no room for one result" "builds.storageMegabytes is below 500" -f "$CI" "${BUILD[@]}" --set builds.storageMegabytes=499
for a in 203.0.113.0/99 203.0.113 2001:db8::1 carrier.example.org; do
  refused "the carrier $a" "carrierNatAddresses: \"$a\" is neither" -f "$CI" --set-json "carrierNatAddresses=[\"$a\"]"
done
for a in 10.1.2.3 172.31.0.0/16 192.168.1.1 100.64.0.0/10; do
  refused "a load balancer in the place of a carrier, $a" "carrierNatAddresses: \"$a\" is private" -f "$CI" --set-json "carrierNatAddresses=[\"$a\"]"
done
refused "a proxy without a certificate" "proxy.enabled needs proxy.certificateCredential" -f "$CI" --set proxy.enabled=true
refused "a password in the place of a name" "is not the name of a stored credential" -f "$CI" --set mail.host=m --set mail.username=x --set 'mail.credential=Pass word!'
helm template grid "$CHART" -n default -f "$CI" --set cache.install=false --set secretsBirth.install=false > /dev/null 2> "$TMP/err" || true
same "everything that is missing is said at once" 2 "$(grep -cE '^  - (cache|secretsBirth)[.]install' "$TMP/err")"

[ "$bad" = 0 ] || { echo "render: FAILED" >&2; exit 1; }
echo "render: all cases passed"
