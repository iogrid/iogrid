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

its_callers="$(for s in gateway-bff build-gateway proxy-gateway vpn-svc; do deployment "$s" "$s"; done)"
billing="$(deployment billing-svc billing-svc)"$'\n'"$its_callers"
pods='{matchLabels: {app.kubernetes.io/name: billing-svc}}'
four="$(peers gateway-bff build-gateway proxy-gateway vpn-svc)"
api='ports: [{protocol: TCP, port: 8080}]'
metrics='{from: [{namespaceSelector: {}}], ports: [{port: 9090}]}'
good="$(policy "$pods" "{from: [$four], $api}, $metrics")"
must='must let in build-gateway, gateway-bff, proxy-gateway, vpn-svc'

expect pass "the four callers, metrics open" ", 0 wrong" "$billing"$'\n'"$good"
expect pass "the same in the chart, for all ports" ", 0 wrong" \
  "$(deployment iogrid-billing-svc billing-svc)"$'\n'"$(policy "$pods" "{from: [$four]}")"
expect pass "a policy that says nothing about who comes in" ", 0 wrong" \
  "$billing"$'\n'"$good"$'\n'"$(policy '{}' '' Egress)"
expect pass "a policy for other pods" ", 0 wrong" "$billing"$'\n'"$good"$'\n'"$(policy \
  '{matchExpressions: [{key: app.kubernetes.io/name, operator: NotIn, values: [billing-svc]}]}' '{}')"
expect fail "no billing-svc" "has workloads and no billing-svc" "$(deployment web web)"

expect fail "no policy" "billing-svc lets in everybody, $must" "$billing"
expect fail "no policy in the chart" "iogrid-billing-svc lets in everybody" \
  "$(deployment iogrid-billing-svc billing-svc)"
expect fail "a policy in another file" "lets in everybody" "$billing" "$good"
expect fail "a policy in another namespace" "lets in everybody" \
  "$billing"$'\n'"$(policy "$pods" "{from: [$four]}" Ingress other)"
expect fail "a policy for what goes out only" "lets in everybody" \
  "$billing"$'\n'"$(policy "$pods" "{from: [$four]}" Egress)"
expect fail "a caller too few" "lets in build-gateway, gateway-bff, proxy-gateway, $must" \
  "$billing"$'\n'"$(policy "$pods" "{from: [$(peers gateway-bff build-gateway proxy-gateway)], $api}")"
expect fail "web in place of vpn-svc" "lets in build-gateway, gateway-bff, proxy-gateway, web, $must" \
  "$billing"$'\n'"$(deployment web web)"$'\n'"$(policy "$pods" "{from: [$(peers gateway-bff build-gateway proxy-gateway web)], $api}")"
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

route() { # <match> <services> [<middlewares>]
  printf -- '---\nkind: IngressRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {routes: [{match: "%s", priority: 1, services: [%s], middlewares: [%s]}]}\n' "$1" "$2" "${3:-}"
}

http_route() { # <filters of the rule> [<filters of the backend>]
  printf -- '---\nkind: HTTPRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {rules: [{filters: [%s], backendRefs: [{name: gateway-bff, filters: [%s]}]}]}\n' "$1" "${2:-}"
}

build_route() { # <what may stand behind the id> <filters of the rule> [<the last call of an iPhone>]
  printf -- '---\nkind: HTTPRoute\nmetadata: {name: extra, namespace: iogrid}\nspec: {rules: [{matches: [{path: {type: RegularExpression, value: "/v1/builds(/[^/]+(%s)?)?"}}, {path: {type: Exact, value: /v1/xcode-versions}}, {path: {type: Exact, value: /v1/install-links/lookup}}, {path: {type: Exact, value: /v1/installs}}, {path: {type: Exact, value: /v1/installs/current/app}}, {path: {type: Exact, value: %s}}], filters: [%s], backendRefs: [{name: build-gateway}]}]}\n' \
    "$1" "${3:-/v1/installs/current/rights}" "$2"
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
expect fail "a new host beside a published path" "publishes gateway-bff on x.iogrid.org" \
  "$(route "Host(\`x.iogrid.org\`) || ($api_path)" "$bff" '{name: from-outside}')"
expect fail "a closed path on a new host beside a published path" "publishes gateway-bff on x.iogrid.org" \
  "$(route "(Host(\`x.iogrid.org\`) && Path(\`/v1/grid/build-end\`)) || ($api_path)" "$bff" '{name: from-outside}')"
expect fail "an expression for hosts" "publishes gateway-bff on the hosts of an expression" \
  "$(route "HostRegexp(\`x.*\`) || ($api_path)" "$bff" '{name: from-outside}')"
expect fail "a rule for every host" "publishes gateway-bff on any.other.host" "$(route 'Path(`/healthz`)' "$bff" '{name: from-outside}')"
expect pass "a rule for one method" ", 0 wrong" "$(route "$api_path && Method(\`GET\`)" "$bff" '{name: from-outside}')"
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
fail must_be_there_once does_not_set_the_mark s/From-Outside: "1"/From-Outside: ""/
CASES
unset MIDDLEWARES
expect fail "the middleware twice" "must be there once" "$(sed -n '/name: from-outside$/,/^---/p' "$TRAEFIK/middlewares.yaml" | sed '/^---/d;1i kind: Middleware\nmetadata:')"
expect fail "another one that undoes it" "Middleware late touches the headers" \
  '{kind: Middleware, metadata: {name: late, namespace: iogrid}, spec: {headers: {customRequestHeaders: {x-iogrid-from-outside: ""}}}}'

mark='{requestHeaderModifier: {set: [{name: X-Iogrid-From-Outside, value: "1"}], remove: [X-Iogrid-User-Id, X-Iogrid-User-Roles, X-Iogrid-User-Email, X-Iogrid-Session-Id, Forwarded, True-Client-Ip, Cf-Connecting-Ip]}}'
expect pass "an HTTPRoute with the filter" ", 0 wrong" "$(http_route "$mark")"
expect fail "an HTTPRoute without it" "without the headers of from-outside" "$(http_route '')"
paths='/logs|/source|/artifacts/[^/]+|/install-links(/[0-9a-f]{32})?'
expect pass "an HTTPRoute to build-gateway" ", 0 wrong" "$(build_route "/lease|$paths" "$mark")"
expect fail "an HTTPRoute that forgets a path of build-gateway" "does not publish /v1/builds/b1/lease" "$(build_route "$paths" "$mark")"
expect fail "an HTTPRoute that forgets a call of an iPhone" "does not publish /v1/installs/current/rights" "$(build_route "/lease|$paths" "$mark" /v1/xcode-versions)"
expect fail "an HTTPRoute that lets the internal calls in" "publishes /internal/v1/builds/b1/status" "$(build_route "/lease|$paths" "$mark" '/v1/installs/current/rights}}, {path: {type: PathPrefix, value: /internal')"
expect fail "an HTTPRoute that takes a link in the address" "publishes /v1/install-links/x" "$(build_route "/lease|$paths" "$mark" '/v1/installs/current/rights}}, {path: {type: PathPrefix, value: /v1/install-links')"
expect fail "an HTTPRoute whose backend undoes it" "without the headers of from-outside" \
  "$(http_route "$mark" '{requestHeaderModifier: {remove: [X-Iogrid-From-Outside]}}')"
expect fail "an HTTPRoute that sets the mark and removes it" "without the headers of from-outside" \
  "$(http_route "${mark/Cf-Connecting-Ip/Cf-Connecting-Ip, X-Iogrid-From-Outside}")"
expect fail "an HTTPRoute that adds a header beside the mark" "without the headers of from-outside" \
  "$(http_route "${mark/remove:/add: [{name: X-Iogrid-User-Id, value: x\}], remove:}")"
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
expect pass "the one of proxy-gateway" ", 0 wrong" \
  '{kind: IngressRouteTCP, metadata: {name: extra}, spec: {routes: [{services: [{name: proxy-gateway}]}]}}'

exit "$fail"
