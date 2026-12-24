#!/usr/bin/env python3
"""Checks which service the Traefik IngressRoutes give a public path to.

usage: check-public-routes.py <manifest.yaml>...

Every method that callers outside the cluster need must reach its service, and
nothing else of a service may be reachable. The table is the other half of
docs/operator/public-api.md: whoever publishes a new method adds it in both
places. Every rule that leads to a coordinator service, on whatever host, must have
the middleware `from-outside`; that must be there once, set exactly OUTSIDE, and no
other may touch those headers. An HTTPRoute has a filter for it, and one that leads
to build-gateway must publish all its paths of the table and none of the closed ones;
what others publish is not checked. No other kind of route may lead to a service.
Also checks that every workload takes IOGRID_SERVICE_TOKEN from the one
Secret that has it: a caller with another value is refused. That no workload
names the Secret with the key of the test chain's payer: no service pays out. And
that the NetworkPolicies in the same file let exactly its callers into billing-svc,
which must be there when the file has workloads.
Needs PyYAML. It also takes what a cluster really has:

    kubectl -n iogrid get ingressroute,ingressroutetcp,ingress,middleware,deployment,statefulset,networkpolicy -o yaml > /dev/shm/live.yaml
    scripts/check-public-routes.py /dev/shm/live.yaml
"""
import re
import sys
from pathlib import Path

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
# noop@internal is Traefik itself: releases.iogrid.org only redirects.
SITES = {"web", "admin", "docs-site", "noop@internal"}
# The services behind the public hosts. proxy-gateway is not one: it speaks TLS and SOCKS5 itself.
COORDINATOR = {f"{s}-svc" for s in ("antiabuse", "billing", "identity", "providers", "telemetry", "vpn", "workloads")} | {
    "gateway-bff", "build-gateway"}

# They cannot carry the headers.
OTHER_ROUTES = {"Ingress", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute", "IngressRouteTCP", "IngressRouteUDP"}

PUBLISHED = {
    (API, "providers-svc"): [
        "/api/v1/providers/pair",
        "/api/v1/providers/address",
        f"/api/v1/providers/{U}/capabilities",
        "/iogrid.providers.v1.SchedulingService/StreamHeartbeats",
    ],
    (API, "workloads-svc"): [
        "/iogrid.workloads.v1.WorkloadDispatchService/Dispatch",
        f"/v1/providers/{U}/assigned-workloads",
        f"/v1/providers/{U}/assigned-workloads/{U}/status",
        f"/v1/providers/{U}/assigned-workloads/{U}/logs",
        f"/v1/providers/{U}/assigned-workloads/{U}/source",
        f"/v1/providers/{U}/assigned-workloads/{U}/artifacts/App.ipa",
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
    (API, "gateway-bff"): [
        "/healthz", "/api/v1/me", "/api/v1/provide/pairing-tokens", "/api/v1/provide/pairing-tokens/x",
        "/status/transparency/2026/4"],
    (BUILD, "build-gateway"): [
        "/v1/xcode-versions", "/v1/builds", "/v1/builds/b1", "/v1/builds/b1/logs", "/v1/builds/b1/source",
        "/v1/builds/b1/lease", "/v1/builds/b1/artifacts/App.ipa", "/v1/builds/b1/install-links",
        "/v1/builds/b1/install-links/0123456789abcdef0123456789abcdef",
        "/v1/install-links/lookup", "/v1/installs", "/v1/installs/current/app", "/v1/installs/current/rights",
    ],
}

# On api.iogrid.org these must end at gateway-bff, which answers 404, and never
# at the service that implements them. On build.iogrid.org nothing takes them.
CLOSED = [
    *((API, f"/iogrid.workloads.v1.WorkloadSubmissionService/{m}") for m in (
        "SubmitWorkload", "GetWorkload", "ListWorkloads", "CancelWorkload", "StreamWorkloadEvents")),
    *((API, f"/iogrid.workloads.v1.WorkloadDispatchService/{m}") for m in ("AckAssignment", "GetAssignment")),
    *((API, f"/iogrid.providers.v1.ProviderRegistrationService/{m}") for m in (
        "IssuePairingToken", "GetPairing", "PairDaemon", "GetProvider", "ListProviders", "DeactivateProvider",
        "SetPrimaryProvider", "UpdateHostInfo", "UpdateCapabilityInventory")),
    *((API, f"/iogrid.providers.v1.SchedulingService/{m}") for m in (
        "GetSchedulingConfig", "UpdateSchedulingConfig", "GetCurrentState", "StreamHeartbeats/x")),
    (API, "/iogrid.providers.v1.DashboardService/ListAuditEvents"),
    (API, "/iogrid.identity.v1.IdentityService/GetUser"),
    (API, "/iogrid.identity.v1.AuthService/CompleteSiwsBinding"),
    (API, f"/internal/v1/providers/{U}/public-key"),
    (API, f"/internal/v1/providers/{U}/build-trust"),
    (API, f"/internal/v1/users/{U}/wallet"),
    (API, "/internal/v1/users/sign-in"),
    (API, f"/v1/users/{U}"),
    (API, "/v1/auth/siws/complete"),
    (API, f"/v1/vpn/sessions/{U}/settle"),
    (API, "/v1/vpn/anything-new"),
    (API, "/metrics"),
    (BUILD, "/metrics"),
    (BUILD, "/internal/v1/builds/b1/status"),
    (BUILD, "/internal/v1/builds/b1/logs"),
    (BUILD, "/internal/v1/builds/b1/job"),
    (BUILD, "/internal/v1/builds/b1/source"),
    (BUILD, "/internal/v1/builds/b1/artifacts/App.ipa"),
    (BUILD, "/v1/builds/b1/artifacts"),
    (BUILD, f"/internal/v1/workspaces/{U}/builds/b1/install-links"),
    (BUILD, f"/internal/v1/workspaces/{U}/builds/b1/install-links/0123456789abcdef0123456789abcdef"),
    (BUILD, "/v1/builds/b1/install-links/x"),
    (BUILD, "/v1/builds/b1/install-links/0123456789abcdef0123456789abcdef/x"),
    (BUILD, "/v1/installs/current"),
    (BUILD, "/v1/install-links"),
    (BUILD, "/v1/install-links/x"), # a link stands in no address
    (BUILD, "/v1/installs/x"),
    (BUILD, "/v1/installs/x/app"),
]

# When a new version takes over, the edge still sends calls to the old pod for some seconds.
# Not workloads-svc: a home's stream lives in one pod, so there the old one has to go at once.
OVERLAP = ({s for _, s in PUBLISHED} | {"admin", "proxy-gateway"}) - {"workloads-svc"}

PAYER_SECRET = "iogrid-solana-payout"
PAYER = "settlement-worker"

# Who connects to whom. check-network-policies.py checks all of it.
CONNECTIONS = yaml.safe_load((Path(__file__).resolve().parent.parent / "infra/k8s/connections.yaml").read_text())

BILLING_CALLERS = {c["from"] for c in CONNECTIONS["connections"] if c["to"] == "billing-svc"}


def matches(rule, host, path):
    """Evaluates a Traefik rule made of Host, Path, PathPrefix, PathRegexp and !, &&, ||."""
    expr = re.sub(r"`([^`]*)`", lambda m: repr(m.group(1)), rule)
    expr = expr.replace("&&", " and ").replace("||", " or ").replace("!", " not ")
    return eval(" ".join(expr.split()), {"__builtins__": {}}, {  # our own manifests
        "Host": lambda *hosts: host in (h.lower() for h in hosts),
        "HostRegexp": lambda p: re.search(p, host) is not None,
        "Path": lambda p: p == path,
        "PathPrefix": path.startswith,
        "PathRegexp": lambda p: re.search(p, path) is not None,
        # They look at something else, and could match.
        **dict.fromkeys(("Method", "Headers", "HeadersRegexp", "Header", "HeaderRegexp", "Query", "QueryRegexp",
                         "ClientIP"), lambda *_: True),
    })


def other_hosts(rule):
    """The hosts on which this rule matches something, and nothing is published."""
    if "HostRegexp" in rule:
        return ["the hosts of an expression"]
    named = {h.lower() for args in re.findall(r"Host\(([^)]*)\)", rule) for h in re.findall("`([^`]*)`", args)}
    paths = ["/", "/x", *re.findall("`(/[^`]*)`", rule), *(p for ps in PUBLISHED.values() for p in ps), *(p for _, p in CLOSED)]
    return sorted(h for h in (named | {"any.other.host"}) - {h for h, _ in PUBLISHED}
                  if any(matches(rule, h, p) for p in paths))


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
    for f in rule.get("filters") or ():
        h = f.get("requestHeaderModifier") or {}
        if h.get("add"):
            return False
        # Traefik removes last.
        done = {**{s["name"]: s["value"] for s in h.get("set", ())}, **dict.fromkeys(h.get("remove", ()), "")}
        if done == OUTSIDE:
            return True
    return False


def strings(node):
    """Yields every string in a manifest."""
    if isinstance(node, str):
        yield node
    for child in node.values() if isinstance(node, dict) else node if isinstance(node, list) else ():
        yield from strings(child)


def takes(match, path):
    """Does the path match of an HTTPRoute take this path?"""
    kind, value = match.get("type", "PathPrefix"), match.get("value", "/")
    if kind == "RegularExpression":
        return re.fullmatch(value, path) is not None
    return path == value or kind == "PathPrefix" and path.startswith(value.rstrip("/") + "/")


def is_service(obj, service):
    """Goes by the name."""
    return is_name(obj["metadata"].get("name"), service)


def is_name(name, service):
    """The chart puts its release in front: iogrid-billing-svc."""
    return f"-{name}".endswith(f"-{service}")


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


def cilium_selects(selector, labels):
    """The same for a selector of Cilium. What it says about the namespace is taken as true."""
    def clean(key):
        return key.removeprefix("k8s:").removeprefix("any:")
    return selects({
        "matchLabels": {clean(k): v for k, v in (selector.get("matchLabels") or {}).items() if "io.k" not in k},
        "matchExpressions": [{**e, "key": clean(e["key"])} for e in selector.get("matchExpressions") or ()
                             if "io.k" not in e["key"]],
    }, labels)


def pod_labels(workload):
    return workload["spec"]["template"]["metadata"].get("labels") or {}


def source(peer, workloads, namespace):
    """The service a peer of a NetworkPolicy stands for, or the peer as it is written."""
    selector = peer.get("podSelector") or {}
    name = (selector.get("matchLabels") or {}).get("app.kubernetes.io/name")
    if name and set(peer) == {"podSelector"} and set(selector) == {"matchLabels"}:
        # A caller that is not in the file cannot be checked: the chart has no vpn-svc.
        there = any(is_service(w, name) for w in workloads)
        meant = [w for w in workloads if w["metadata"].get("namespace") == namespace and selects(selector, pod_labels(w))]
        if others := [w["metadata"]["name"] for w in meant if not is_service(w, name)]:
            return f"{', '.join(others)} (labelled {name})"
        return f"{name} (no such pod)" if there and not meant else name
    return str(peer) if peer else "everybody"


def covering(policies, kind, namespace, labels):
    """The policies for pods with these labels that say who comes in (Ingress) or what goes out (Egress)."""
    return [p["spec"] for p in policies
            if p["metadata"].get("namespace") == namespace
            and kind in (p["spec"].get("policyTypes") or ["Ingress", *(["Egress"] if p["spec"].get("egress") else [])])
            and selects(p["spec"].get("podSelector") or {}, labels)]


def callers(workload, policies, workloads):
    """Who gets a connection to the API of a workload. Policies add up; without one it is everybody."""
    specs = covering(policies, "Ingress", workload["metadata"].get("namespace"), pod_labels(workload))
    if not specs:
        return {"everybody"}
    return {source(peer, workloads, workload["metadata"].get("namespace")) for spec in specs for rule in spec.get("ingress") or ()
            if any(map(opens_api, rule.get("ports") or [{}]))
            for peer in rule.get("from") or [{}]}


def main(files):
    rules, bad, outside = [], 0, []
    for f in files:
        with open(f) as fh:
            objs = [obj for doc in yaml.safe_load_all(fh) if doc for obj in doc.get("items") or [doc]]
        policies = [obj for obj in objs if obj["kind"] == "NetworkPolicy"]
        workloads = [obj for obj in objs if obj["kind"] in ("Deployment", "StatefulSet", "DaemonSet")]
        if workloads and not any(is_service(w, "billing-svc") for w in workloads):
            bad += 1
            print(f"{f} has workloads and no billing-svc: who may call it is not checked")
        for obj in objs:
            kind, name, spec = obj["kind"], obj["metadata"].get("name"), obj.get("spec") or {}

            def wrong(what, name=f"{kind} {name}"):
                nonlocal bad
                bad += 1
                print(f"{name} {what}")

            for token in other_tokens(spec):
                wrong(f"takes IOGRID_SERVICE_TOKEN from {token}")
            if kind == "Deployment" and name in OVERLAP:
                pod = spec["template"]["spec"]
                waits = min(((c.get("lifecycle") or {}).get("preStop") or {}).get("sleep", {}).get("seconds", 0)
                            for c in pod.get("containers") or [{}])
                if waits < 10 or pod.get("terminationGracePeriodSeconds", 30) < waits + 25:
                    wrong("cuts calls when a new version takes over: preStop sleep of 10 s, and 25 s more to end")
            if any(PAYER_SECRET in s for s in strings(spec)) or is_service(obj, PAYER):
                wrong("can pay out")
            if obj in workloads and is_service(obj, "billing-svc"):
                if (got := callers(obj, policies, workloads)) != BILLING_CALLERS:
                    wrong(f"lets in {', '.join(sorted(got)) or 'nobody'}, "
                          f"must let in {', '.join(sorted(BILLING_CALLERS))}")
            # They add up with the others, and this check does not read them.
            if kind.startswith("Cilium") and kind.endswith("NetworkPolicy"):
                billing = [pod_labels(w) for w in workloads if is_service(w, "billing-svc")] or [
                    {"app.kubernetes.io/name": "billing-svc", "app.kubernetes.io/part-of": "iogrid"}]
                if any("ingress" in s and cilium_selects(s.get("endpointSelector") or {}, pod)
                       for s in [spec, *(obj.get("specs") or ())] for pod in billing):
                    wrong("may let others into billing-svc")
            if kind == "Service" and any(is_name(name, s) for s in SITES | COORDINATOR):
                app = (spec.get("selector") or {}).get("app.kubernetes.io/name")
                if not is_name(name, app):
                    wrong(f"leads to the pods of {app}")
            if kind == "IngressRoute":
                for r in spec["routes"]:
                    to = [s["name"] if s.get("kind", "Service") == "Service" else f"{s['kind']} {s['name']}"
                          for s in r.get("services") or () if s["name"] != "noop@internal"]
                    if any(s.get("scheme") == "h2c" for s in r.get("services") or ()) and "/iogrid." not in r["match"]:
                        wrong(f"has no limit for a pod that does not answer (h2c is for the streams) at {r['match']}")
                    rules.append((r.get("priority") or len(r["match"]), r["match"], to[0] if to else None))
                    if set(to) - SITES and ("from-outside", "iogrid") not in [
                            (m["name"], m.get("namespace", obj["metadata"].get("namespace")))
                            for m in r.get("middlewares") or ()]:
                        wrong(f"has no middleware from-outside at {r['match']}")
                    # The mark helps only where a service looks at it, so no service is
                    # let out as a whole: the rule must be there for a path of PUBLISHED.
                    for svc in set(to) - SITES:
                        if not any(svc == s and matches(r["match"], host, path)
                                   for (host, s), paths in PUBLISHED.items() for path in paths):
                            wrong(f"publishes {svc} at {r['match']}, where nothing of it is published")
                        if hosts := other_hosts(r["match"]):
                            wrong(f"publishes {svc} on {', '.join(hosts)}")
            if kind == "HTTPRoute":
                for r in spec["rules"]:
                    to = [*(r.get("backendRefs") or ()),
                          *(f["requestMirror"]["backendRef"] for f in r.get("filters") or () if f.get("requestMirror"))]
                    if {b["name"] if b.get("kind", "Service") == "Service" else b["kind"] for b in to} - SITES and (not marks(r) or any(b.get("filters") for b in to)):
                        wrong("has a rule without the headers of from-outside")
                    if any(is_name(b["name"], "build-gateway") for b in to):
                        for path in PUBLISHED[BUILD, "build-gateway"]:
                            if not any(takes(m.get("path") or {}, path) for m in r.get("matches") or [{}]):
                                wrong(f"does not publish {path}")
                        for host, path in CLOSED:
                            if host == BUILD and any(takes(m.get("path") or {}, path) for m in r.get("matches") or [{}]):
                                wrong(f"publishes {path}")
            if kind in OTHER_ROUTES and any(is_name(s, c) for s in strings(spec) for c in COORDINATOR):
                wrong("leads to a service past the headers of from-outside")
            if kind == "Middleware":
                sets = (spec.get("headers") or {}).get("customRequestHeaders") or {}
                if name == "from-outside" and obj["metadata"].get("namespace") == "iogrid":
                    outside.append(sets)
                elif {h.lower() for h in sets} & {h.lower() for h in OUTSIDE}:
                    wrong("touches the headers of from-outside")
                elif {"errors", "forwardAuth"} & set(spec):
                    wrong("can lead to a service, or set its headers")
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
