#!/usr/bin/env python3
"""Checks which service the Traefik IngressRoutes give a public path to.

usage: check-public-routes.py <manifest.yaml>...

Every method that callers outside the cluster need must reach its service, and
nothing else of a service may be reachable. The table is the other half of
docs/operator/public-api.md: whoever publishes a new method adds it in both
places. Every rule that leads to a coordinator service, on whatever host, must have
the middleware `from-outside`, and that must be there and set exactly OUTSIDE; an
HTTPRoute has a filter for it. Which paths an HTTPRoute publishes is not checked.
Also checks that every workload takes IOGRID_SERVICE_TOKEN from the one
Secret that has it: a caller with another value is refused. And that no workload
names the Secret with the key of the test chain's payer: no service pays out.
Needs PyYAML. It also takes what a cluster really has:

    kubectl -n iogrid get ingressroute,middleware,deployment -o yaml > /dev/shm/live.yaml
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


def main(files):
    rules, bad, outside = [], 0, None
    for f in files:
        with open(f) as fh:
            for doc in yaml.safe_load_all(fh):
                for obj in (doc or {}).get("items") or [doc or {}]:
                    for source in other_tokens(obj.get("spec")):
                        bad += 1
                        print(f"{obj['kind']} {obj['metadata']['name']} takes IOGRID_SERVICE_TOKEN from {source}")
                    if obj and (PAYER_SECRET in strings(obj.get("spec")) or obj["metadata"].get("name") == PAYER):
                        bad += 1
                        print(f"{obj['kind']} {obj['metadata']['name']} can pay out")
                    if obj.get("kind") == "IngressRoute":
                        for r in obj["spec"]["routes"]:
                            rules.append((r.get("priority") or len(r["match"]), r["match"], r["services"][0]["name"]))
                            services = {s["name"] for s in r["services"]}
                            if services - SITES and "from-outside" not in [m["name"] for m in r.get("middlewares", ())]:
                                bad += 1
                                print(f"{obj['metadata']['name']}: {r['match']} has no middleware from-outside")
                    if obj.get("kind") == "HTTPRoute":
                        for r in obj["spec"]["rules"]:
                            if {b["name"] for b in r.get("backendRefs", ())} - SITES and not marks(r):
                                bad += 1
                                print(f"HTTPRoute {obj['metadata']['name']}: a rule without the headers of from-outside")
                    if obj.get("kind") == "Middleware" and obj["metadata"]["name"] == "from-outside":
                        outside = obj["spec"].get("headers", {}).get("customRequestHeaders")
    if outside != OUTSIDE:
        bad += 1
        print(f"the middleware from-outside sets {outside}, must set {OUTSIDE}")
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
