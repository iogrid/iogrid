#!/usr/bin/env python3
"""Checks which service the Traefik IngressRoutes give a public path to.

usage: check-public-routes.py <manifest.yaml>...

Every method that callers outside the cluster need must reach its service, and
nothing else of a service may be reachable. The table is the other half of
docs/operator/public-api.md: whoever publishes a new method adds it in both
places. Every rule that leads to a coordinator service, on whatever host, must have
the middleware `from-outside`; that must be there once, set exactly OUTSIDE, and no
other may touch those headers. An HTTPRoute has a filter for it. Which paths an
HTTPRoute publishes is not checked; no other kind of route may lead to a service.
Also checks that every workload takes IOGRID_SERVICE_TOKEN from the one
Secret that has it: a caller with another value is refused. That no workload
names the Secret with the key of the test chain's payer: no service pays out. And
that the NetworkPolicies in the same file let exactly its callers into billing-svc.
Needs PyYAML. It also takes what a cluster really has:

    kubectl -n iogrid get ingressroute,ingressroutetcp,ingress,middleware,deployment,networkpolicy -o yaml > /dev/shm/live.yaml
    scripts/check-public-routes.py /dev/shm/live.yaml
"""
import re
import sys

import yaml

U = "11111111-1111-4111-8111-111111111111"
API, BUILD = "api.iogrid.org", "build.iogrid.org"

# What the edge says about a request from outside, and what it does not let in.
OUTSIDE = {
    **dict.fromkeys(("X-Iogrid-User-Id", "X-Iogrid-User-Roles", "X-Iogrid-User-Email", "X-Iogrid-Session-Id",
                     "Forwarded", "True-Client-Ip", "Cf-Connecting-Ip"), ""),
    "X-Iogrid-From-Outside": "1",
}
# They build their own requests to the services and pass on no header of a client.
SITES = {"web", "admin", "releases", "docs-site"}
# The services behind the public hosts. proxy-gateway is not one: it speaks TLS and SOCKS5 itself.
COORDINATOR = {f"{s}-svc" for s in ("antiabuse", "billing", "identity", "providers", "telemetry", "vpn", "workloads")} | {
    "gateway-bff", "build-gateway"}

PUBLISHED = {
    (API, "providers-svc"): [
        "/api/v1/providers/pair",
        f"/api/v1/providers/{U}/capabilities",
        "/iogrid.providers.v1.SchedulingService/StreamHeartbeats",
    ],
    (API, "workloads-svc"): [
        "/iogrid.workloads.v1.WorkloadDispatchService/Dispatch",
        f"/v1/providers/{U}/assigned-workloads",
        f"/v1/providers/{U}/assigned-workloads/{U}/status",
        f"/v1/providers/{U}/assigned-workloads/{U}/logs",
    ],
    (API, "vpn-svc"): [
        "/v1/vpn/regions",
        "/v1/vpn/regions/us-east-1/providers",
        "/v1/vpn/sessions",
        "/v1/vpn/sessions/mobile",
        f"/v1/vpn/sessions/{U}",
        *(f"/v1/vpn/sessions/{U}/{m}" for m in (
            "confirm", "refresh", "terminate", "failover", "heartbeat", "bind-provider", "bind-customer-wg-key")),
        f"/v1/vpn/customers/{U}/sessions",
        f"/v1/vpn/customers/{U}/sessions/terminate-all",
        *(f"/v1/vpn/providers/{U}/{m}" for m in (
            "register", "candidates", "health", "offline", "assigned-sessions", "bound-sessions")),
    ],
    (API, "identity-svc"): [
        "/v1/auth/magic-link/request", "/v1/auth/magic-link/complete", "/v1/auth/refresh", "/v1/auth/sign-out",
    ],
    (API, "gateway-bff"): ["/healthz", "/api/v1/me", "/status/transparency/2026/4"],
    (BUILD, "build-gateway"): [
        "/v1/xcode-versions", "/v1/builds", "/v1/builds/b1", "/v1/builds/b1/logs", "/v1/builds/b1/artifacts/App.ipa",
    ],
}

# On api.iogrid.org these must end at gateway-bff, which answers 404, and never
# at the service that implements them. On build.iogrid.org nothing takes them.
CLOSED = [
    *((API, f"/iogrid.workloads.v1.WorkloadSubmissionService/{m}") for m in (
        "SubmitWorkload", "GetWorkload", "ListWorkloads", "CancelWorkload", "StreamWorkloadEvents")),
    *((API, f"/iogrid.workloads.v1.WorkloadDispatchService/{m}") for m in ("AckAssignment", "GetAssignment")),
    *((API, f"/iogrid.providers.v1.ProviderRegistrationService/{m}") for m in (
        "IssuePairingToken", "PairDaemon", "GetProvider", "ListProviders", "DeactivateProvider",
        "SetPrimaryProvider", "UpdateHostInfo", "UpdateCapabilityInventory")),
    *((API, f"/iogrid.providers.v1.SchedulingService/{m}") for m in (
        "GetSchedulingConfig", "UpdateSchedulingConfig", "GetCurrentState", "StreamHeartbeats/x")),
    (API, "/iogrid.providers.v1.DashboardService/ListAuditEvents"),
    (API, "/iogrid.identity.v1.IdentityService/GetUser"),
    (API, "/iogrid.identity.v1.AuthService/CompleteSiwsBinding"),
    (API, f"/internal/v1/providers/{U}/public-key"),
    (API, f"/internal/v1/users/{U}/wallet"),
    (API, f"/v1/users/{U}"),
    (API, "/v1/auth/siws/complete"),
    (API, f"/v1/vpn/sessions/{U}/settle"),
    (API, "/v1/vpn/anything-new"),
    (API, "/metrics"),
    (BUILD, "/metrics"),
    (BUILD, "/internal/v1/builds/b1/status"),
    (BUILD, "/internal/v1/builds/b1/logs"),
    (BUILD, "/v1/builds/b1/artifacts"),
]

PAYER_SECRET = "iogrid-solana-payout"
PAYER = "settlement-worker"

# Most routes of billing-svc check no caller. A new caller is added here and in
# infra/k8s/base/billing-svc/networkpolicy.yaml.
BILLING_CALLERS = {"gateway-bff", "build-gateway", "proxy-gateway", "vpn-svc"}


def matches(rule, host, path):
    """Evaluates a Traefik rule made of Host, Path, PathPrefix, PathRegexp and !, &&, ||."""
    expr = re.sub(r"`([^`]*)`", lambda m: repr(m.group(1)), rule)
    expr = expr.replace("&&", " and ").replace("||", " or ").replace("!", " not ")
    return eval(" ".join(expr.split()), {"__builtins__": {}}, {  # our own manifests
        "Host": lambda h: h.lower() == host,
        "HostRegexp": lambda p: re.search(p, host) is not None,
        "Path": lambda p: p == path,
        "PathPrefix": path.startswith,
        "PathRegexp": lambda p: re.search(p, path) is not None,
    })


def other_tokens(node):
    """Yields every source of IOGRID_SERVICE_TOKEN that is not identity-svc-secrets."""
    if isinstance(node, dict) and node.get("name") == "IOGRID_SERVICE_TOKEN":
        ref = (node.get("valueFrom") or {}).get("secretKeyRef") or {}
        if (ref.get("name"), ref.get("key")) != ("identity-svc-secrets", "IOGRID_SERVICE_TOKEN"):
            yield f"Secret {ref['name']}, key {ref.get('key')}" if ref else "something else than a Secret"
        return
    for child in node.values() if isinstance(node, dict) else node if isinstance(node, list) else ():
        yield from other_tokens(child)


def marks(rule):
    """Does this rule of an HTTPRoute do what the middleware from-outside does?"""
    for f in rule.get("filters", ()):
        h = f.get("requestHeaderModifier") or {}
        done = {**dict.fromkeys(h.get("remove", ()), ""), **{s["name"]: s["value"] for s in h.get("set", ())}}
        if done == OUTSIDE:
            return True
    return False


def strings(node):
    """Yields every string in a manifest."""
    if isinstance(node, str):
        yield node
    for child in node.values() if isinstance(node, dict) else node if isinstance(node, list) else ():
        yield from strings(child)


def is_service(obj, service):
    """Goes by the name. The chart puts its release in front: iogrid-billing-svc."""
    return f"-{obj['metadata'].get('name')}".endswith(f"-{service}")


def selects(selector, labels):
    """Evaluates a label selector against the labels of a pod."""
    holds = {
        "In": lambda e: labels.get(e["key"]) in e["values"],
        "NotIn": lambda e: labels.get(e["key"]) not in e["values"],
        "Exists": lambda e: e["key"] in labels,
        "DoesNotExist": lambda e: e["key"] not in labels,
    }
    return (selector.get("matchLabels") or {}).items() <= labels.items() and all(
        holds[e["operator"]](e) for e in selector.get("matchExpressions") or ())


def opens_api(port):
    """Whether a port of a NetworkPolicy covers the API, which listens on 8080, named http."""
    first = port.get("port", 8080)
    return port.get("protocol", "TCP") == "TCP" and (
        first in (8080, "http") or isinstance(first, int) and first <= 8080 <= port.get("endPort", first))


def source(peer):
    """The service a peer of a NetworkPolicy stands for, or the peer as it is written."""
    selector = peer.get("podSelector") or {}
    name = (selector.get("matchLabels") or {}).get("app.kubernetes.io/name")
    if name and set(peer) == {"podSelector"} and set(selector) == {"matchLabels"}:
        return name
    return str(peer) if peer else "everybody"


def callers(deployment, policies):
    """Who gets a connection to the API of a Deployment. Policies add up; without one it is everybody."""
    labels = deployment["spec"]["template"]["metadata"]["labels"]
    specs = [p["spec"] for p in policies
             if p["metadata"].get("namespace") == deployment["metadata"].get("namespace")
             and "Ingress" in (p["spec"].get("policyTypes") or ["Ingress"])
             and selects(p["spec"].get("podSelector") or {}, labels)]
    if not specs:
        return {"everybody"}
    return {source(peer) for spec in specs for rule in spec.get("ingress") or ()
            if any(map(opens_api, rule.get("ports") or [{}]))
            for peer in rule.get("from") or [{}]}


def main(files):
    rules, bad, outside = [], 0, []
    for f in files:
        with open(f) as fh:
            objs = [obj for doc in yaml.safe_load_all(fh) if doc for obj in doc.get("items") or [doc]]
        policies = [obj for obj in objs if obj["kind"] == "NetworkPolicy"]
        for obj in objs:
            kind, name, spec = obj["kind"], obj["metadata"].get("name"), obj.get("spec") or {}

            def wrong(what, name=f"{kind} {name}"):
                nonlocal bad
                bad += 1
                print(f"{name} {what}")

            for token in other_tokens(spec):
                wrong(f"takes IOGRID_SERVICE_TOKEN from {token}")
            if PAYER_SECRET in strings(spec) or is_service(obj, PAYER):
                wrong("can pay out")
            if kind == "Deployment" and is_service(obj, "billing-svc"):
                if (got := callers(obj, policies)) != BILLING_CALLERS:
                    wrong(f"lets in {', '.join(sorted(got)) or 'nobody'}, "
                          f"must let in {', '.join(sorted(BILLING_CALLERS))}")
            if kind == "IngressRoute":
                for r in spec["routes"]:
                    to = [s["name"] if s.get("kind", "Service") == "Service" else f"{s['kind']} {s['name']}"
                          for s in r.get("services") or () if s["name"] != "noop@internal"]
                    rules.append((r.get("priority") or len(r["match"]), r["match"], to[0] if to else None))
                    if set(to) - SITES and ("from-outside", "iogrid") not in [
                            (m["name"], m.get("namespace", "iogrid")) for m in r.get("middlewares") or ()]:
                        wrong(f"has no middleware from-outside at {r['match']}")
            if kind == "HTTPRoute":
                for r in spec["rules"]:
                    to = r.get("backendRefs") or ()
                    if {b["name"] for b in to} - SITES and (not marks(r) or any(b.get("filters") for b in to)):
                        wrong("has a rule without the headers of from-outside")
            if kind in ("Ingress", "GRPCRoute", "IngressRouteTCP") and set(strings(spec)) & COORDINATOR:
                wrong("leads to a service past the headers of from-outside")
            if kind == "Middleware":
                sets = (spec.get("headers") or {}).get("customRequestHeaders") or {}
                if name == "from-outside" and obj["metadata"].get("namespace") == "iogrid":
                    outside.append(sets)
                elif {h.lower() for h in sets} & {h.lower() for h in OUTSIDE}:
                    wrong("touches the headers of from-outside")
    if outside != [OUTSIDE]:
        bad += 1
        print(f"the middleware from-outside sets {outside}, must be there once and set {OUTSIDE}")
    rules.sort(key=lambda r: -r[0])

    def target(host, path):
        return next((svc for _, rule, svc in rules if matches(rule, host, path)), None)

    for (host, svc), paths in PUBLISHED.items():
        for path in paths:
            if (got := target(host, path)) != svc:
                bad += 1
                print(f"{host}{path} goes to {got}, must go to {svc}")
    for host, path in CLOSED:
        got = target(host, path)
        if got is not None and (got != "gateway-bff" or path == "/metrics"):
            bad += 1
            print(f"{host}{path} is public (at {got})")
    print(f"{len(rules)} rules, {sum(map(len, PUBLISHED.values()))} published and {len(CLOSED)} closed paths checked, {bad} wrong")
    return 1 if bad or not rules else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]) if len(sys.argv) > 1 else __doc__)
