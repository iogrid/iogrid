#!/usr/bin/env bash
# test-check-public-routes.sh — proves check-public-routes.py catches a workload
# that can pay out, a billing-svc that others may call and a route that lets a
# caller from outside pass for one inside, and passes clean ones.
# No cluster, no network. Needs PyYAML.
#
# Run: scripts/test-check-public-routes.sh   (exit 0 = all pass)
set -euo pipefail

SCRIPTS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TRAEFIK="$SCRIPTS/../infra/k8s/traefik"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0

deployment() { # <name> <service> [<volumes of the pod>]
  printf -- '---\nkind: Deployment\nmetadata: {name: %s, namespace: iogrid}\nspec: {template: {metadata: {labels: {app.kubernetes.io/name: %s, tier: backend}}, spec: {terminationGracePeriodSeconds: 45, containers: [{lifecycle: {preStop: {sleep: {seconds: 10}}}}], volumes: [%s]}}}\n' \
    "$1" "$2" "${3:-}"
}

policy() { # <pod selector> <ingress rules> [<policy types>] [<namespace>]
  printf -- '---\nkind: NetworkPolicy\nmetadata: {name: p, namespace: %s}\nspec: {podSelector: %s, policyTypes: [%s], ingress: [%s]}\n' \
    "${4:-iogrid}" "$1" "${3:-Ingress}" "$2"
}

peers() { # <service>...
  printf '{podSelector: {matchLabels: {app.kubernetes.io/name: %s}}}, ' "$@"
}

expect() { # <pass|fail> <name> <text the output must contain> <manifest>...
  local out rc=pass want="$1" name="$2" text="$3" files=("$TRAEFIK/ingressroutes.yaml" "${MIDDLEWARES:-"$TRAEFIK/middlewares.yaml"}")
  shift 3
  for manifest in "$@"; do
    files+=("$(mktemp "$WORK/XXXX")")
    printf '%s\n' "$manifest" >"${files[-1]}"
  done
  out="$(python3 "$SCRIPTS/check-public-routes.py" "${files[@]}" 2>&1)" || rc=fail
  if [[ "$rc" == "$want" && "$out" == *"$text"* ]]; then
    echo "PASS  $name"
  else
    echo "FAIL  $name (expected $want with '$text', got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

its_callers="$(for s in gateway-bff build-gateway program-gateway proxy-gateway vpn-svc workloads-svc; do deployment "$s" "$s"; done)"
without_identity="$(deployment billing-svc billing-svc)"$'\n'"$its_callers"
its_callers+=$'\n'"$(deployment identity-svc identity-svc)"
billing="$(deployment billing-svc billing-svc)"$'\n'"$its_callers"
pods='{matchLabels: {app.kubernetes.io/name: billing-svc}}'
callers="$(peers gateway-bff build-gateway identity-svc program-gateway proxy-gateway vpn-svc workloads-svc)"
api='ports: [{protocol: TCP, port: 8080}]'
metrics='{from: [{namespaceSelector: {}}], ports: [{port: 9090}]}'
good="$(policy "$pods" "{from: [$callers], $api}, $metrics")"
must='must let in build-gateway, gateway-bff, identity-svc, program-gateway, proxy-gateway, vpn-svc, workloads-svc'

expect pass "its callers, metrics open" ", 0 wrong" "$billing"$'\n'"$good"
expect pass "the same in the chart, for all ports" ", 0 wrong" \
  "$(deployment iogrid-billing-svc billing-svc)"$'\n'"$(policy "$pods" "{from: [$callers]}")"
expect pass "a policy that says nothing about who comes in" ", 0 wrong" \
  "$billing"$'\n'"$good"$'\n'"$(policy '{}' '' Egress)"
expect pass "a policy for other pods" ", 0 wrong" "$billing"$'\n'"$good"$'\n'"$(policy \
  '{matchExpressions: [{key: app.kubernetes.io/name, operator: NotIn, values: [billing-svc]}]}' '{}')"
closed() { # <service> <value of the switch>
  deployment "$1" "$1" | sed "s/containers: \[{/&env: [{name: IOGRID_PRIVATE_BETA, value: '$2'}], /"
}
expect pass "web and identity-svc both closed" ", 0 wrong" "$without_identity"$'\n'"$good"$'\n'"$(closed web true; closed identity-svc true)"
expect fail "web closed, identity-svc open" "IOGRID_PRIVATE_BETA is not the same" "$without_identity"$'\n'"$good"$'\n'"$(closed web true; closed identity-svc false)"
expect fail "web closed, identity-svc without a word" "IOGRID_PRIVATE_BETA is not the same" "$without_identity"$'\n'"$good"$'\n'"$(closed web true; deployment identity-svc identity-svc)"

expect fail "no billing-svc" "has workloads and no billing-svc" "$(deployment web web)"

expect fail "no policy" "billing-svc lets in everybody, $must" "$billing"
expect fail "no policy in the chart" "iogrid-billing-svc lets in everybody" \
  "$(deployment iogrid-billing-svc billing-svc)"
expect fail "a policy in another file" "lets in everybody" "$billing" "$good"
expect fail "a policy in another namespace" "lets in everybody" \
  "$billing"$'\n'"$(policy "$pods" "{from: [$callers]}" Ingress other)"
expect fail "a policy for what goes out only" "lets in everybody" \
  "$billing"$'\n'"$(policy "$pods" "{from: [$callers]}" Egress)"
expect fail "a caller too few" "lets in build-gateway, gateway-bff, program-gateway, proxy-gateway, $must" \
  "$billing"$'\n'"$(policy "$pods" "{from: [$(peers gateway-bff build-gateway program-gateway proxy-gateway)], $api}")"
expect fail "web in place of vpn-svc" "lets in build-gateway, gateway-bff, program-gateway, proxy-gateway, web, $must" \
  "$billing"$'\n'"$(deployment web web)"$'\n'"$(policy "$pods" "{from: [$(peers gateway-bff build-gateway program-gateway proxy-gateway web)], $api}")"
expect fail "nobody" "lets in nobody" "$billing"$'\n'"$(policy "$pods" "$metrics")"
expect fail "every pod of the namespace" "lets in {'podSelector': {}}" \
  "$billing"$'\n'"$(policy "$pods" '{from: [{podSelector: {}}]}')"
expect fail "a second policy opens it" "everybody" \
  "$billing"$'\n'"$good"$'\n'"$(policy '{matchLabels: {tier: backend}}' "{$api}")"
expect fail "a port by its name" "everybody" \
  "$billing"$'\n'"$good"$'\n'"$(policy "$pods" '{ports: [{port: http}]}')"
expect fail "a range of ports" "everybody" \
  "$billing"$'\n'"$good"$'\n'"$(policy "$pods" '{ports: [{port: 8000, endPort: 9000}]}')"
expect fail "the callers in another namespace" "namespaceSelector" "$billing"$'\n'"$good"$'\n'"$(policy "$pods" \
  '{from: [{namespaceSelector: {}, podSelector: {matchLabels: {app.kubernetes.io/name: vpn-svc}}}]}')"

expect fail "billing-svc as a StatefulSet without a policy" "StatefulSet billing-svc lets in everybody" \
  "${billing/kind: Deployment/kind: StatefulSet}"
expect fail "a caller that asks for a label no pod has" "vpn-svc (no such pod)" \
  "$billing"$'\n'"${good/name: vpn-svc/name: vpn-svc, release: x}"
expect fail "a caller whose pods have another name" "vpn-svc (no such pod)" \
  "${billing/name: vpn-svc, tier/name: vpn, tier}"$'\n'"$good"
expect fail "a CiliumNetworkPolicy for billing-svc" "CiliumNetworkPolicy c may let others into billing-svc" "$billing"$'\n'"$good"$'\n---\n'\
"{kind: CiliumNetworkPolicy, metadata: {name: c}, spec: {endpointSelector: $pods, ingress: [{fromEntities: [all]}]}}"
expect fail "another service with the label of a caller" "web (labelled vpn-svc)" \
  "$billing"$'\n'"$(deployment web vpn-svc)"$'\n'"$good"
expect fail "a caller that is only in another namespace" "vpn-svc (no such pod)" \
  "${billing/name: vpn-svc, namespace: iogrid/name: vpn-svc, namespace: other}"$'\n'"$good"
cilium() { # <endpointSelector> <who comes in>
  printf -- '\n---\n{kind: CiliumNetworkPolicy, metadata: {name: c}, spec: {endpointSelector: %s, ingress: [%s]}}' "$1" "$2"
}
expect fail "a CiliumNetworkPolicy for all of iogrid" "CiliumNetworkPolicy c may let others into billing-svc" \
  "$billing"$'\n'"$good$(cilium '{matchExpressions: [{key: "k8s:app.kubernetes.io/name", operator: Exists}], matchLabels: {"k8s:io.kubernetes.pod.namespace": iogrid}}' '{fromEntities: [all]}')"
expect pass "a CiliumNetworkPolicy for another service, from billing-svc" ", 0 wrong" \
  "$billing"$'\n'"$good$(cilium '{matchLabels: {app.kubernetes.io/name: antiabuse-svc}}' '{fromEndpoints: [{matchLabels: {app.kubernetes.io/name: billing-svc}}]}')"
expect fail "a CiliumNetworkPolicy for all pods" "CiliumNetworkPolicy c may let others into billing-svc" "$billing"$'\n'"$good"$'\n---\n'\
'{kind: CiliumNetworkPolicy, metadata: {name: c}, spec: {endpointSelector: {}, ingress: [{fromEntities: [all]}]}}'

expect fail "a Service that leads elsewhere" "Service web leads to the pods of billing-svc" \
  '{kind: Service, metadata: {name: web, namespace: iogrid}, spec: {selector: {app.kubernetes.io/name: billing-svc}}}'
expect pass "a Service of the chart" ", 0 wrong" \
  '{kind: Service, metadata: {name: iogrid-billing-svc}, spec: {selector: {app.kubernetes.io/name: billing-svc}}}'

expect fail "a script that reads the payout Secret" "CronJob x can pay out" \
  '{kind: CronJob, metadata: {name: x}, spec: {jobTemplate: {spec: {template: {spec: {containers: [{args: [kubectl get secret iogrid-solana-payout]}]}}}}}}'
expect fail "the worker" "Deployment settlement-worker can pay out" \
  "$(deployment settlement-worker settlement-worker)"
expect fail "the worker in the chart" "Deployment iogrid-settlement-worker can pay out" \
  "$(deployment iogrid-settlement-worker settlement-worker)"
expect fail "the payout Secret in any workload" "Deployment web can pay out" \
  "$(deployment web web '{secret: {secretName: iogrid-solana-payout}}')"
expect fail "the old payout Secret in payout-svc" "Deployment payout-svc can pay out" \
  "$(deployment payout-svc payout-svc '{secret: {secretName: iogrid-solana-payout}}')"
expect fail "the key of the paying wallet in another workload" "Deployment billing-svc reads the key of the paying wallet" \
  "$(deployment billing-svc billing-svc '{secret: {secretName: payout-svc-key}}')"
expect pass "the key of the paying wallet in payout-svc" ", 0 wrong" \
  "$billing"$'\n'"$good"$'\n'"$(deployment payout-svc payout-svc '{secret: {secretName: payout-svc-key}}')"

route() { # <match> <services> [<middlewares>]
  printf -- '---\nkind: IngressRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {routes: [{match: "%s", priority: 1, services: [%s], middlewares: [%s]}]}\n' "$1" "$2" "${3:-}"
}

http_route() { # <filters of the rule> [<filters of the backend>]
  printf -- '---\nkind: HTTPRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {hostnames: [api.iogrid.org], rules: [{matches: [{path: {value: /api/v1}}], filters: [%s], backendRefs: [{name: gateway-bff, filters: [%s]}]}]}\n' "$1" "${2:-}"
}

build_route() { # <what may stand behind the id> <filters of the rule> [<the last call of an iPhone>] [<one more match>]
  printf -- '---\nkind: HTTPRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {hostnames: [build.iogrid.org], rules: [{matches: [{path: {type: RegularExpression, value: "^/v1/builds(/[^/]+(%s)?)?$"}}, {path: {type: Exact, value: /v1/xcode-versions}}, {path: {type: Exact, value: /v1/apple-key}}, {path: {type: RegularExpression, value: "^/v1/device/(code|token)$"}}, {path: {type: RegularExpression, value: "^/v1/demos(/[^/]+(/state)?)?$"}}, {path: {type: RegularExpression, value: "^/v1/programs(/[^/]+(/logs)?)?$"}}, {path: {type: RegularExpression, value: "^/v1/phones(/apps(/[0-9a-f]{32})?|/[0-9a-f]{32}(/(apps|open|pause)|/openings/[0-9]{1,18}/(begin|data|apps|done))?)?$"}}, {path: {type: RegularExpression, value: "^/v1/install-links/(lookup|download)$"}}, {path: {type: RegularExpression, value: "^/v1/install-files/[^/]+/[^/]+$"}}, {path: {type: Exact, value: /v1/installs}}, {path: {type: Exact, value: /v1/installs/events}}, {path: {type: Exact, value: /v1/installs/current}}, {path: {type: Exact, value: /v1/installs/current/app}}, {path: {type: Exact, value: %s}}%s], filters: [%s], backendRefs: [{name: build-gateway}]}]}\n' \
    "$1" "${3:-/v1/installs/current/rights}" "${4:+, {path: $4\}}" "$2"
}

bff='{name: gateway-bff, port: 8080}'
none='has no middleware from-outside'
expect pass "a redirect that leads nowhere" ", 0 wrong" "$(route 'Host(`releases.iogrid.org`)' '{name: noop@internal, kind: TraefikService}')"
expect pass "a rule without a service" ", 0 wrong" "$(route 'Host(`old.iogrid.org`)' '')"
expect pass "a site" ", 0 wrong" "$(route 'Host(`www.iogrid.org`)' '{name: web, port: 3000}')"
expect pass "a rule with the middleware" ", 0 wrong" "$(route 'Host(`api.iogrid.org`) && Path(`/healthz`)' "$bff" '{name: from-outside}')"
expect fail "a plain call over h2c" "has no limit for a pod that does not answer" \
  "$(route 'Host(`api.iogrid.org`) && Path(`/v1/vpn/regions`)' '{name: vpn-svc, scheme: h2c}' '{name: from-outside}')"
expect fail "a service as a whole on a new host" "publishes antiabuse-svc" "$(route 'Host(`x.iogrid.org`)' '{name: antiabuse-svc}' '{name: from-outside}')"
expect fail "a path of a service that is not published" "publishes telemetry-svc" \
  "$(route 'Host(`api.iogrid.org`) && PathPrefix(`/admin/`)' '{name: telemetry-svc}' '{name: from-outside}')"
expect fail "a second service behind a published path" "publishes workloads-svc" \
  "$(route 'Host(`api.iogrid.org`) && Path(`/healthz`)' "$bff, {name: workloads-svc}" '{name: from-outside}')"
expect fail "a rule without a host" "$none" "$(route 'PathPrefix(`/api/v1/admin`)' "$bff")"
expect fail "a service behind the host of the site" "$none" "$(route 'Host(`iogrid.org`) && PathPrefix(`/api/v1`)' "$bff")"
expect fail "a service beside a site" "$none" "$(route 'Host(`iogrid.org`) && Path(`/x`)' "{name: web}, $bff")"
expect fail "a TraefikService with the name of a site" "$none" "$(route 'Host(`x.iogrid.org`)' '{name: web, kind: TraefikService}')"
expect fail "the middleware of another namespace" "$none" "$(route 'Host(`x.iogrid.org`)' "$bff" '{name: from-outside, namespace: other}')"
api_path='Host(`api.iogrid.org`) && Path(`/healthz`)'
expect fail "a new host beside a published path" "publishes gateway-bff at x.iogrid.org/" \
  "$(route "Host(\`x.iogrid.org\`) || ($api_path)" "$bff" '{name: from-outside}')"
expect fail "a closed path on a new host beside a published path" "publishes gateway-bff at x.iogrid.org/v1/grid/build-end" \
  "$(route "(Host(\`x.iogrid.org\`) && Path(\`/v1/grid/build-end\`)) || ($api_path)" "$bff" '{name: from-outside}')"
expect fail "an expression for hosts" "publishes gateway-bff on the hosts of an expression" \
  "$(route "HostRegexp(\`x.*\`) || ($api_path)" "$bff" '{name: from-outside}')"
expect fail "a rule for every host" "publishes gateway-bff at any.other.host/healthz" "$(route 'Path(`/healthz`)' "$bff" '{name: from-outside}')"
expect pass "a rule for one method" ", 0 wrong" "$(route "$api_path && Method(\`GET\`)" "$bff" '{name: from-outside}')"

expect fail "a rule for two methods in one word" "Method with 2 values" \
  "$(route "$api_path && Method(\`GET\`, \`OPTIONS\`)" "$bff" '{name: from-outside}')"

# What may be public is a list, and all else is an error. No path of these stands in the check.
open_at() { # <name> <service> <rule for the path> <what the check finds>
  expect fail "$1" "publishes $2 at $4" "$(route "Host(\`${4%%/*}\`) && $3" "{name: $2}" '{name: from-outside}')"
}
for service in antiabuse billing identity providers telemetry vpn workloads; do
  open_at "the internal calls of $service-svc" "$service-svc" 'PathPrefix(`/internal`)' api.iogrid.org/internal
  open_at "all of $service-svc" "$service-svc" 'PathPrefix(`/`)' api.iogrid.org/
done
for service in gateway-bff build-gateway; do
  host=api.iogrid.org; [[ $service == gateway-bff ]] || host=build.iogrid.org
  for path in /internal /readyz /metrics /debug /; do
    open_at "$path of $service" "$service" "PathPrefix(\`$path\`)" "$host$path"
  done
done
open_at "/healthz of build-gateway" build-gateway 'Path(`/healthz`)' build.iogrid.org/healthz
open_at "all but one path" gateway-bff '!PathPrefix(`/metrics`)' api.iogrid.org/
open_at "all but one path below a published one" build-gateway 'PathPrefix(`/v1/builds/`) && !PathRegexp(`^/v1/builds/[a-z]`)' build.iogrid.org/v1/builds/
open_at "all but one method" gateway-bff 'PathPrefix(`/internal`) && !Method(`GET`)' api.iogrid.org/internal
open_at "a call of the Macs, by an id of 32 digits" build-gateway 'PathRegexp(`^/internal/v1/builds/[0-9a-f]{32}/(heartbeat|status)$`)' \
  build.iogrid.org/internal/v1/builds/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/status
open_at "a link in the address" build-gateway 'PathRegexp(`^/v1/install-links/[A-Za-z0-9_-]{43}$`)' build.iogrid.org/v1/install-links/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
open_at "a call of a published session that is not published" vpn-svc 'PathRegexp(`^/v1/vpn/sessions/[^/]+/(confirm|settle)$`)' api.iogrid.org/v1/vpn/sessions/a/settle
open_at "an expression that forgets where the path begins" build-gateway 'PathRegexp(`/v1/builds$`)' build.iogrid.org//v1/builds
open_at "an expression that forgets where it ends" build-gateway 'PathRegexp(`^/v1/xcode-versions`)' build.iogrid.org/v1/xcode-versionsa
open_at "one of two services" build-gateway 'Path(`/v1/vpn/regions`)' api.iogrid.org/v1/vpn/regions
expect pass "a part of what may be public" ", 0 wrong" "$(route 'Host(`build.iogrid.org`) && PathRegexp(`^/v1/builds/[0-9a-f]{32}/(logs|source)$`)' '{name: build-gateway}' '{name: from-outside}')"
expect fail "an expression that the check cannot read" "cannot read" "$(route 'Host(`build.iogrid.org`) && PathRegexp(`^/v1/builds(?=/)`)' '{name: build-gateway}' '{name: from-outside}')"

# Other ways to write a rule. The edge takes them, so the check has to see through them or to say that it cannot.
written() { # <pass|fail> <name> <text> <rule for build-gateway> [<more in the route>] [<one more middleware>] [<manifest>]
  expect "$1" "$2" "$3" "$(printf -- "---\nkind: IngressRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {routes: [{%s match: '%s', priority: 1, services: [{name: build-gateway}], middlewares: [{name: from-outside}%s]}]}\n" \
    "${5:-}" "$4" "${6:+, {name: $6\}}")" "${@:7}"
}
built='Host(`build.iogrid.org`)' open='publishes build-gateway at build.iogrid.org' lost='may let anything through: this check cannot read'
written pass "a right rule in double quotes" ", 0 wrong" 'Host("build.iogrid.org") && Path("/v1/builds")'
written fail "the host in double quotes" "$open/internal" 'Host("build.iogrid.org") && PathPrefix(`/internal`)'
written fail "the path in double quotes" "$open/internal" "$built"' && PathPrefix("/internal")'
written fail "both in double quotes" "$open/internal" 'Host("build.iogrid.org") && PathPrefix("/internal")'
written fail "all of a service, in double quotes" "$open/" 'Host("build.iogrid.org")'
written fail "a second host in double quotes" "$open/internal" '(Host(`x.org`) || Host("build.iogrid.org")) && PathPrefix(`/internal`)'
written fail "a space before the bracket" "$open/internal" 'Host (`build.iogrid.org`) && PathPrefix ( `/internal` )'
written fail "large letters in the host" "$open/internal" 'Host("Build.ioGrid.org") && PathPrefix(`/internal`)'
written fail "the name of a function inside a path" "$open/Method(" "$built"' && (Path(`/v1/builds`) || Path(`/Method(`))'
written fail "an escape in double quotes" "$lost" "$built"' && PathPrefix("/\x69nternal")'
written fail "functions in small letters" "$lost" 'host(`build.iogrid.org`) && pathprefix(`/internal`)'
written fail "a function that the check does not know" "$lost" "$built"' && Path(`/v1/builds`) || Anything(`/internal`)'
written fail "a rule that does not end" "$lost" "$built"' && (Path(`/v1/builds`)'
written fail "a comment, which Go does not see" "$lost" "$built"' && Path(`/v1/builds`) /* */ || PathPrefix(`/internal`)'
written fail "an empty rule" "$lost" ''
written fail "the syntax of Traefik 2" "$lost the syntax v2" "$built"' && Path(`/v1/builds/{x:.*}`)' 'syntax: v2,'
for expression in '(?m)^/v1/builds$' '(?i)^/v1/builds$' '^/v1/builds/[[:print:]]+$' '^/v1/builds/[^[:space:]]+$' '^/v1/builds/[^/]+\x{2f}internal$' '^/v1/builds/\S+$' '^/v1/builds/[^/]{,5}$' '^/v1/builds/é$'; do
  written fail "the expression $expression" "$lost" "$built && PathRegexp(\`$expression\`)"
done
# The automaton cannot follow \S either, but it is not there to know what Go makes of it.
written fail "an escape is refused as it is read" "$lost '\\\\S' in a regular expression" "$built"' && PathRegexp(`^/v1/builds/\S+$`)'
late() { # <what it does>
  printf '{kind: Middleware, metadata: {name: late, namespace: iogrid}, spec: {%s}}' "$1"
}
for change in 'stripPrefix: {prefixes: [/v1]}' 'stripPrefixRegex: {regex: [/v1]}' 'replacePath: {path: /metrics}' 'replacePathRegex: {regex: ., replacement: /}' 'addPrefix: {prefix: /internal}' 'chain: {middlewares: [{name: x}]}' 'plugin: {x: {}}' 'somethingNew: {}' 'headers: {}, stripPrefix: {prefixes: [/v1]}'; do
  written fail "a middleware with ${change%%:*}" "leads to a service through late, which may change the path" "$built"' && Path(`/v1/builds`)' '' late "$(late "$change")"
done
# What the edge writes down of a request to a customer's own program.
kept() { # <pass|fail> <name> <text> <rule for program-gateway> [<more in the route>]
  expect "$1" "$2" "$3" "$(printf -- "---\nkind: IngressRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {routes: [{%s match: '%s', priority: 1, services: [{name: program-gateway}], middlewares: [{name: from-outside}]}]}\n" "${5:-}" "$4")"
}
theirs='PathRegexp(`^/v1/programs/[^/]+/http(/.*)?$`)' ai='PathRegexp(`^/v1/ai/(chat/completions|audio/speech)$`)' down='lets the edge write down build.iogrid.org/v1/programs/a/http,'
kept pass "a program of a customer that the edge does not write down" ", 0 wrong" "$built && $theirs" 'observability: {accessLogs: false, tracing: false},'
kept fail "one that it writes down" "$down" "$built && $theirs"
kept fail "one that it writes down in a trace" "$down" "$built && $theirs" 'observability: {accessLogs: false},'
kept fail "one that it writes down in its log" "$down" "$built && $theirs" 'observability: {accessLogs: true, tracing: false},'
kept fail "one beside the door for AI" "$down" "$built && ($ai || $theirs)"
kept pass "the door for AI alone" ", 0 wrong" "$built && $ai"
place='PathRegexp(`^/v1/sign-in-help/(find|[0-9a-f]{32}/(join|ask))$`)' down='lets the edge write down build.iogrid.org/v1/sign-in-help/'
kept pass "the way to somebody's own Mac that the edge does not write down" ", 0 wrong" "$built && $place" 'observability: {accessLogs: false, tracing: false},'
kept fail "one that it writes down in its log" "$down" "$built && $place" 'observability: {tracing: false},'
kept fail "one to somebody's own Mac beside the door for AI" "$down" "$built && ($ai || $place)"
of_vpn() { # <pass|fail> <name> <text> <rule for vpn-svc> [<more in the route>]
  expect "$1" "$2" "$3" "$(printf -- "---\nkind: IngressRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {routes: [{%s match: '%s', priority: 1, services: [{name: vpn-svc}], middlewares: [{name: from-outside}]}]}\n" "${5:-}" "$4")"
}
api='Host(`api.iogrid.org`)' silent='observability: {accessLogs: false, tracing: false},'
of_vpn pass "a paid month that the edge does not write down" ", 0 wrong" "$api"' && (Path(`/v1/vpn/months`) || PathRegexp(`^/v1/vpn/customers/[^/]+/plan$`))' "$silent"
of_vpn fail "a paid month that it writes down" 'lets the edge write down api.iogrid.org/v1/vpn/months' "$api"' && Path(`/v1/vpn/months`)'
of_vpn fail "who is taken off a month, written down" 'lets the edge write down api.iogrid.org/v1/vpn/months/take-off' "$api"' && Path(`/v1/vpn/months/take-off`)'
of_vpn fail "what a customer has, beside his connections" 'lets the edge write down api.iogrid.org/v1/vpn/customers/a/plan' "$api"' && PathRegexp(`^/v1/vpn/customers/[^/]+/(plan|sessions)$`)'
of_vpn pass "his connections alone" ", 0 wrong" "$api"' && PathRegexp(`^/v1/vpn/customers/[^/]+/sessions$`)'
of_vpn fail "whose number is deleted, written down" 'lets the edge write down api.iogrid.org/v1/vpn/forget' "$api"' && Path(`/v1/vpn/forget`)'
of_vpn pass "the way home that the edge does not write down" ", 0 wrong" "$api"' && (Path(`/v1/vpn/way`) || Path(`/v1/vpn/devices`))' "$silent"
of_vpn fail "the way home, written down" 'lets the edge write down api.iogrid.org/v1/vpn/way' "$api"' && (Path(`/v1/vpn/way`) || Path(`/v1/vpn/devices`))'
of_vpn fail "a device that joins, written down" 'lets the edge write down api.iogrid.org/v1/vpn/devices' "$api"' && Path(`/v1/vpn/devices`)' 'observability: {accessLogs: false},'
written fail "a middleware that is in no file" "through late, which may change the path behind this check, or is in no file" "$built"' && Path(`/v1/builds`)' '' late
for both in 'rateLimit: {average: 10}=stripPrefix: {prefixes: [/v1]}' 'stripPrefix: {prefixes: [/v1]}=rateLimit: {average: 10}'; do
  written fail "two middlewares of one name, first ${both%%:*}" "leads to a service through late, which may change the path" \
    "$built"' && Path(`/v1/builds`)' '' late "$(late "${both%=*}")" "$(late "${both#*=}")"
done
written pass "a middleware that leaves the path alone" ", 0 wrong" "$built"' && Path(`/v1/builds`)' '' late "$(late 'rateLimit: {average: 10}')"
expect pass "such a middleware in front of a site" ", 0 wrong" "$(route 'Host(`www.iogrid.org`)' '{name: web}' '{name: late}')" "$(late 'stripPrefix: {prefixes: [/x]}')"
expect fail "a TraefikService that ends like a service" "publishes TraefikService x-build-gateway at build.iogrid.org/v1/builds" \
  "$(route "$built"' && Path(`/v1/builds`)' '{name: x-build-gateway, kind: TraefikService}' '{name: from-outside}')"

# The check follows expressions with a program of its own. Here it is held against re, with
# expressions and paths by chance.
if python3 -B - "$SCRIPTS/check-public-routes.py" <<'PY'
import importlib.util, itertools, random, re, sys
spec = importlib.util.spec_from_file_location("check", sys.argv[1])
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)
chance = random.Random(7)
paths = ["/" + "".join(p) for n in range(5) for p in itertools.product("/ab", repeat=n)]


def some(depth):
    if depth == 0:
        return chance.choice(["a", "b", "/", "[^/]", "[ab]", ".", "[^a]", "(a|)"])
    a, b = some(depth - 1), some(depth - 1)
    return chance.choice([a + b, f"({a}|{b})", f"({a})*", f"({a})+", f"({a})?", f"({a}){{2}}", f"({a}){{1,2}}", f"({a}){{1,}}{b}", f"(({a})*|{b})"])


def takes(expression, path):
    return re.search(expression.replace("$", r"\Z"), path) # in Go $ is the very end


found = 0
for _ in range(1500):
    one, other = (chance.choice(["", "^", "^/"]) + some(chance.randrange(4)) + chance.choice(["", "$", "(/|$)"]) for _ in range(2))
    got = check.beyond(lambda takes_it: takes_it(one), [one], [other])
    left = [p for p in paths if takes(one, p) and not takes(other, p)]
    if got is None and left or got is not None and (not takes(one, got) or takes(other, got) or left and len(got) > len(left[0])):
        sys.exit(f"{one!r} beyond {other!r}: {got!r}, and {left[:3]}")
    found += got is not None
sys.exit(not 300 < found < 1200 and f"{found} of 1500 say nothing")
PY
then echo "PASS  the automaton agrees with re"; else echo "FAIL  the automaton agrees with re"; fail=1; fi
elsewhere="$(route 'Host(`api.iogrid.org`) && Path(`/healthz`)' '{name: gateway-bff, namespace: iogrid}' '{name: from-outside}')"
expect fail "a route in another namespace, with a middleware of there" "$none" "${elsewhere/extra, namespace: iogrid/extra, namespace: other}"

while read -r rc text name line; do
  MIDDLEWARES="$WORK/middlewares.yaml"
  sed -E "$line" "$TRAEFIK/middlewares.yaml" >"$MIDDLEWARES"
  expect "$rc" "the middleware ${name//_/ }" "${text//_/ }"
done <<'CASES'
fail must_be_there_once under_another_name s/name: from-outside$/name: other/
fail must_be_there_once in_another_namespace /name: from-outside$/,/namespace:/s/namespace: iogrid/namespace: other/
fail must_be_there_once lets_a_header_in /X-Iogrid-User-Roles/d
fail must_be_there_once lets_a_token_of_a_service_in /X-Iogrid-Workload/d
fail must_be_there_once does_not_set_the_mark s/From-Outside: "1"/From-Outside: ""/
CASES
unset MIDDLEWARES
expect fail "the middleware twice" "must be there once" "$(sed -n '/name: from-outside$/,/^---/p' "$TRAEFIK/middlewares.yaml" | sed '/^---/d;1i kind: Middleware\nmetadata:')"
expect fail "another one that undoes it" "Middleware late touches the headers" \
  '{kind: Middleware, metadata: {name: late, namespace: iogrid}, spec: {headers: {customRequestHeaders: {x-iogrid-from-outside: ""}}}}'

# The overlay for staging has the same services on hosts of its own.
expect pass "a published path on a host of staging" ", 0 wrong" "$(route 'Host(`build.staging.iogrid.org`) && Path(`/v1/builds`)' '{name: build-gateway}' '{name: from-outside}')"
open_at "an internal path on a host of staging" build-gateway 'PathPrefix(`/internal`)' build.staging.iogrid.org/internal
open_at "another service on a host of staging" telemetry-svc 'Path(`/v1/builds`)' build.staging.iogrid.org/v1/builds
open_at "a staging that is not ours" build-gateway 'Path(`/v1/builds`)' build.staging.example.org/v1/builds

mark='{requestHeaderModifier: {set: [{name: X-Iogrid-From-Outside, value: "1"}], remove: [X-Iogrid-User-Id, X-Iogrid-User-Roles, X-Iogrid-User-Email, X-Iogrid-Session-Id, X-Iogrid-Workload, Forwarded, True-Client-Ip, Cf-Connecting-Ip, X-Real-Ip]}}'
expect pass "an HTTPRoute with the filter" ", 0 wrong" "$(http_route "$mark")"
expect fail "an HTTPRoute without it" "without the headers of from-outside" "$(http_route '')"
paths='/logs|/source|/artifacts(-on-failure)?/[^/]+|/signed/[^/]+|/testflight|/install-links(/[0-9a-f]{32})?|/demo-links(/[^/]+)?'
expect pass "an HTTPRoute to build-gateway" ", 0 wrong" "$(build_route "/lease|$paths" "$mark")"
expect fail "an HTTPRoute that forgets a path of build-gateway" "does not publish /v1/builds/11111111-1111-4111-8111-111111111111/lease" "$(build_route "$paths" "$mark")"
expect fail "an HTTPRoute that forgets a call of an iPhone" "does not publish /v1/installs/current/rights" "$(build_route "/lease|$paths" "$mark" /v1/xcode-versions)"
expect fail "an HTTPRoute that forgets the links of demos" "does not publish /v1/builds/11111111-1111-4111-8111-111111111111/demo-links" "$(build_route "/lease|${paths%|/demo*}" "$mark")"
for more in 'PathPrefix, value: /internal}=/internal' 'PathPrefix, value: /}=/' 'PathPrefix, value: /v1/install-links}=/v1/install-links' \
  'PathPrefix, value: /v1/installs/current}=/v1/installs/current/' \
  'PathPrefix, value: /v1/phones}=/v1/phones' \
  'RegularExpression, value: "^/v1/phones/[0-9a-f]{32}/openings/[0-9]+/[a-z]+$"}=/v1/phones/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/openings/0/a' \
  'Exact, value: /healthz}=/healthz' 'Exact, value: /readyz}=/readyz' 'Exact, value: /metrics}=/metrics' 'PathPrefix, value: /debug}=/debug' \
  'RegularExpression, value: "^/internal/v1/builds/[0-9a-f]{32}/heartbeat$"}=/internal/v1/builds/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/heartbeat' \
  'RegularExpression, value: "^/v1/demos/[^/]+/hold$"}=/v1/demos/a/hold' \
  'RegularExpression, value: "/v1/builds"}=/v1/buildsa'; do
  path="${more##*\}=}"
  expect fail "an HTTPRoute with ${more%=*}" "HTTPRoute extra publishes build-gateway at build.iogrid.org$path" \
    "$(build_route "/lease|$paths" "$mark" '' "{type: ${more%=*}")"
done
for service in antiabuse billing identity providers telemetry vpn workloads; do
  for path in /internal /; do
    expect fail "an HTTPRoute with $path of $service-svc" "HTTPRoute extra publishes $service-svc at api.iogrid.org$path" \
      "{kind: HTTPRoute, metadata: {name: extra}, spec: {hostnames: [api.iogrid.org], rules: [{matches: [{path: {value: $path}}], filters: [$mark], backendRefs: [{name: $service-svc}]}]}}"
  done
done
status() { # <the filter that changes the address> <hosts>
  printf '{kind: HTTPRoute, metadata: {name: extra}, spec: {%s rules: [{filters: [%s, {urlRewrite: %s}], backendRefs: [{name: gateway-bff}]}]}}' "$2" "$mark" "$1"
}
below='{path: {type: ReplacePrefixMatch, replacePrefixMatch: /status}}'
expect pass "an HTTPRoute that puts /status in front" ", 0 wrong" "$(status "$below" 'hostnames: [status.iogrid.org],')"
expect fail "one that puts something else in front" "publishes gateway-bff at status.iogrid.org/internal" "$(status "${below/status/internal}" 'hostnames: [status.iogrid.org],')"
expect fail "one that changes the whole path" "does not follow" "$(status '{path: {type: ReplaceFullPath, replaceFullPath: /internal}}' 'hostnames: [status.iogrid.org],')"
expect fail "one that changes the host as well" "does not follow" "$(status "${below/path:/hostname: x, path:}" 'hostnames: [status.iogrid.org],')"
expect fail "one that names no host" "publishes gateway-bff at any.other.host/status" "$(status "$below" '')"
expect fail "one with an extension, which may be any middleware" "has an extension" "$(http_route "$mark, {type: ExtensionRef, extensionRef: {group: traefik.io, kind: Middleware, name: late}}")"
expect fail "one with an expression that Go reads in another way" "$lost" "$(build_route "/lease|/[[:print:]]+|$paths" "$mark")"
expect fail "an HTTPRoute whose backend undoes it" "without the headers of from-outside" \
  "$(http_route "$mark" '{requestHeaderModifier: {remove: [X-Iogrid-From-Outside]}}')"
expect fail "an HTTPRoute that sets the mark and removes it" "without the headers of from-outside" \
  "$(http_route "${mark/Cf-Connecting-Ip/Cf-Connecting-Ip, X-Iogrid-From-Outside}")"
expect fail "an HTTPRoute that adds a header beside the mark" "without the headers of from-outside" \
  "$(http_route "${mark/remove:/add: [{name: X-Iogrid-User-Id, value: x\}], remove:}")"
expect fail "an HTTPRoute that lets a token of a service in" "without the headers of from-outside" \
  "$(http_route "${mark/X-Iogrid-Workload, /}")"
expect fail "an HTTPRoute of a site that mirrors to a service" "without the headers of from-outside" \
  '{kind: HTTPRoute, metadata: {name: extra}, spec: {rules: [{filters: [{requestMirror: {backendRef: {name: billing-svc}}}], backendRefs: [{name: web}]}]}}'
expect fail "an HTTPRoute to a TraefikService with the name of a site" "without the headers of from-outside" \
  '{kind: HTTPRoute, metadata: {name: extra}, spec: {rules: [{backendRefs: [{kind: TraefikService, name: web}]}]}}'
expect fail "a middleware that asks a service" "Middleware ask can lead to a service" \
  '{kind: Middleware, metadata: {name: ask, namespace: iogrid}, spec: {errors: {status: ["500"], service: {name: billing-svc, port: 8080}}}}'
expect fail "an HTTPRoute with filters: null" "without the headers of from-outside" \
  '{kind: HTTPRoute, metadata: {name: extra}, spec: {rules: [{filters: null, backendRefs: [{name: gateway-bff}]}]}}'
expect fail "a TLSRoute to the name in the chart" "TLSRoute extra leads to a service" \
  '{kind: TLSRoute, metadata: {name: extra}, spec: {rules: [{backendRefs: [{name: iogrid-gateway-bff}]}]}}'
expect fail "an Ingress" "Ingress extra leads to a service" \
  '{kind: Ingress, metadata: {name: extra}, spec: {rules: [{http: {paths: [{backend: {service: {name: gateway-bff}}}]}}]}}'
expect fail "an IngressRouteTCP" "IngressRouteTCP extra leads to a service" \
  '{kind: IngressRouteTCP, metadata: {name: extra}, spec: {routes: [{services: [{name: vpn-svc}]}]}}'
expect pass "the door for a person's own devices" ", 0 wrong" "$(cat "$TRAEFIK/ingressroutetcp-own-home-vpn.yaml")"
own_devices() { # <name> <service> <port> <passthrough>
  printf '{kind: IngressRouteTCP, metadata: {name: extra}, spec: {tls: {passthrough: %s}, routes: [{match: "HostSNI(`%s`)", services: [{name: %s, port: %s}]}]}}' "$4" "$1" "$2" "$3"
}
for other in "home.iogrid.org program-gateway 8080 true" "home.iogrid.org vpn-svc 8443 true" \
  "api.iogrid.org program-gateway 8443 true" "home.iogrid.org program-gateway 8443 false"; do
  # shellcheck disable=SC2086 # four words
  expect fail "not the door for own devices: $other" "IngressRouteTCP extra leads to a service" "$(own_devices $other)"
done
expect pass "the one of proxy-gateway" ", 0 wrong" \
  '{kind: IngressRouteTCP, metadata: {name: extra}, spec: {routes: [{services: [{name: proxy-gateway}]}]}}'

# TestNoAnswerSaysWhatIsInside asks what stands in its list. gateway-bff compares its own part.
if out="$(python3 - "$SCRIPTS" <<'PY'
import importlib.util
import sys
from pathlib import Path

scripts = Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("check", scripts / "check-public-routes.py")
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)
listed = {}
for line in (scripts.parent / "coordinator/tests/startup/testdata/published.txt").read_text().splitlines():
    if line and not line.startswith("#"):
        service, _, path = line.split(" ")[:3]
        listed.setdefault(service, set()).add(path.split("?")[0])
published = {}  # a service may be on two hosts
for (_, service), paths in check.PUBLISHED.items():
    published.setdefault(service, set()).update(paths)
wrong = [f"{service}: {path} is published and not in published.txt, or the other way round"
         for service in sorted((published.keys() | listed.keys()) - {"gateway-bff"})
         for path in sorted(published.get(service, set()) ^ listed.get(service, set()))]
sys.exit("\n".join(wrong) or 0)
PY
)" 2>&1; then
  echo "PASS  every published path has a call in tests/startup/testdata/published.txt"
else
  echo "FAIL  the published paths and tests/startup/testdata/published.txt differ"
  printf '%s\n' "$out"
  fail=1
fi

exit "$fail"
