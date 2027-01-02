#!/usr/bin/env python3
"""Checks which service the Traefik IngressRoutes give a public path to.

usage: check-public-routes.py <manifest.yaml>...

Every method that callers outside the cluster need must reach its service, and
nothing else of a service may be reachable. PUBLISHED is the list of what may be
public, and the other half of docs/operator/public-api.md: whoever publishes a new
method adds it in both places. All else that a rule lets through is an error, and the
message has an example of it. That is worked out, not tried: no path has to be thought
of here. A rule that it cannot read to its end is an error as well, and so is a
middleware on the way to a service that changes the path. A host of the staging
overlay is judged as the one that it stands for. It holds for HTTPRoutes too,
and one that leads to build-gateway must publish all of its list. Every rule that leads to a coordinator service, on whatever host, must
have the middleware `from-outside`; that must be there once, set exactly OUTSIDE, and no
other may touch those headers. An HTTPRoute has a filter for it. No other kind of route
may lead to a service. A rule that leads to a customer's own program has no access log and
no trace: the path is the customer's (docs/adr/0015-the-line.md).
Also checks that every workload takes IOGRID_SERVICE_TOKEN from the one
Secret that has it: a caller with another value is refused. That no workload
names the Secret with the key of the test chain's payer, which can also mint, and that
only payout-svc names the one of the wallet that pays the owners of Macs. That web
and identity-svc are both closed or both open (docs/adr/0010-invited-only.md). And
that the NetworkPolicies in the same file let exactly its callers into billing-svc,
which must be there when the file has workloads.
Needs Python 3.11 or newer and PyYAML. It also takes what a cluster really has:

    kubectl -n iogrid get ingressroute,ingressroutetcp,ingress,middleware,deployment,statefulset,networkpolicy -o yaml > /dev/shm/live.yaml
    scripts/check-public-routes.py /dev/shm/live.yaml
"""
import functools
import itertools
import re
import re._constants as op
import re._parser as regexp
import sys
from pathlib import Path

import yaml

API, BUILD, STATUS = "api.iogrid.org", "build.iogrid.org", "status.iogrid.org"

# What the edge says about a request from outside, and what it does not let in.
OUTSIDE = {
    **dict.fromkeys(("X-Iogrid-User-Id", "X-Iogrid-User-Roles", "X-Iogrid-User-Email", "X-Iogrid-Session-Id",
                     "X-Iogrid-Workload", "Forwarded", "True-Client-Ip", "Cf-Connecting-Ip", "X-Real-Ip"), ""),
    "X-Iogrid-From-Outside": "1",
}
# They build their own requests to the services and pass on no header of a client.
# noop@internal is Traefik itself: releases.iogrid.org only redirects.
SITES = {"web", "admin", "docs-site", "noop@internal"}
# The services behind the public hosts. proxy-gateway is not one: it speaks TLS and SOCKS5 itself.
COORDINATOR = {f"{s}-svc" for s in ("antiabuse", "billing", "identity", "providers", "telemetry", "vpn", "workloads")} | {
    "gateway-bff", "build-gateway", "demo-gateway", "program-gateway", "payout-svc"}

# They cannot carry the headers.
OTHER_ROUTES = {"Ingress", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute", "IngressRouteTCP", "IngressRouteUDP"}

# Save this one, name and port (docs/adr/0020). TLS ends in the pod, and behind the port is only the door for
# a person's own devices, which takes nothing from such a header.
PASSED_ON = {("home.iogrid.org", "program-gateway", 8443)}


def passed_on(spec):
    """Whether an IngressRouteTCP leads to nothing but what is in PASSED_ON."""
    ways = [(re.fullmatch(r"HostSNI\(`([^`]+)`\)", str(r.get("match"))), s) for r in spec.get("routes") or [{}] for s in r.get("services") or [{}]]
    return (spec.get("tls") or {}).get("passthrough") is True and all(
        name and set(s) == {"name", "port"} and (name[1], s["name"], s["port"]) in PASSED_ON for name, s in ways)


# What stands for a part of a path in PUBLISHED: the regular expression, and an example.
PARTS = {
    "{id}": ("[^/]+", "11111111-1111-4111-8111-111111111111"),
    "{name}": ("[^/]+", "App.ipa"),
    "{link}": ("[0-9a-f]{32}", "0123456789abcdef0123456789abcdef"),
    "{secret}": ("[^/]+", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY"),
    "{number}": ("[0-9]{1,18}", "7"),
    "{...}": (r"[\x00-\xff]*", "x"), # all that is below
}

# The kinds of a Middleware that leave the path as this check has seen it.
SAME_PATH = {"headers", "redirectRegex", "redirectScheme", "rateLimit", "inFlightReq", "ipAllowList", "buffering", "compress"}

PUBLISHED = {
    (API, "providers-svc"): [
        "/api/v1/providers/pair",
        "/api/v1/providers/address",
        "/api/v1/providers/{id}/capabilities",
        "/api/v1/providers/{id}/program",
        "/api/v1/providers/{id}/ai",
        "/iogrid.providers.v1.SchedulingService/StreamHeartbeats",
    ],
    (API, "workloads-svc"): [
        "/iogrid.workloads.v1.WorkloadDispatchService/Dispatch",
        "/v1/providers/{id}/assigned-workloads",
        "/v1/providers/{id}/assigned-workloads/{id}/status",
        "/v1/providers/{id}/assigned-workloads/{id}/logs",
        "/v1/providers/{id}/assigned-workloads/{id}/source",
        "/v1/providers/{id}/assigned-workloads/{id}/artifacts/{name}",
        "/v1/providers/{id}/assigned-workloads/{id}/artifacts-on-failure/{name}",
        "/v1/providers/{id}/assigned-workloads/{id}/statement",
    ],
    (API, "vpn-svc"): [
        "/v1/vpn/regions",
        "/v1/vpn/regions/{name}/providers",
        "/v1/vpn/sessions",
        "/v1/vpn/sessions/mobile",
        "/v1/vpn/sessions/home", # out through somebody else's home (ADR 0033)
        "/v1/vpn/sessions/{id}",
        *(f"/v1/vpn/sessions/{{id}}/{m}" for m in (
            "confirm", "refresh", "terminate", "failover", "heartbeat", "bind-provider", "bind-customer-wg-key")),
        "/v1/vpn/customers/{id}/sessions",
        "/v1/vpn/customers/{id}/sessions/terminate-all",
        "/v1/vpn/customers/{id}/plan", "/v1/vpn/months", "/v1/vpn/months/take-off", # a month that is paid (ADR 0004, section 10)
        "/v1/vpn/forget", # the number of a device, deleted without an account (the same section)
        *(f"/v1/vpn/providers/{{id}}/{m}" for m in (
            "register", "candidates", "health", "offline", "assigned-sessions", "bound-sessions", "traffic", "bad-hosts")),
        "/v1/vpn/way", "/v1/vpn/devices", # the direct way to one's own computer (ADR 0024)
    ],
    (API, "identity-svc"): [
        "/v1/auth/magic-link/request", "/v1/auth/magic-link/complete", "/v1/auth/refresh", "/v1/auth/sign-out",
        "/v1/auth/code", "/v1/auth/code/use", # the app on an iPhone (ADR 0010)
    ],
    (API, "gateway-bff"): [
        "/healthz", "/api/v1", "/api/v1/{...}", "/api/v1/me", "/api/v1/provide/pairing-tokens/{id}", "/api/v1/webhooks/ping", "/api/v1/wallet-proofs",
        "/status", "/status/{...}", "/status/transparency/2026/4"],
    (BUILD, "build-gateway"): [
        "/v1/device/code", "/v1/device/token", # a program that wants a key (ADR 0023)
        "/v1/xcode-versions", "/v1/builds", "/v1/builds/{id}", "/v1/builds/{id}/logs", "/v1/builds/{id}/source",
        "/v1/builds/credit", # what the key's workspace has left (ADR 0004)
        "/v1/installs/current", "/v1/installs/events",
        "/v1/builds/{id}/lease", "/v1/builds/{id}/artifacts/{name}", "/v1/builds/{id}/install-links",
        "/v1/builds/{id}/artifacts-on-failure/{name}", # what a build that failed has made
        "/v1/builds/{id}/signed/{name}", "/v1/install-links/download",
        "/v1/builds/{id}/testflight", "/v1/apple-key", # to the customer's own TestFlight (ADR 0031)
        "/v1/install-files/{secret}/{name}", # for Android: whoever has the address has the file, for ten minutes
        "/v1/builds/{id}/install-links/{link}", # its id: the link itself stands in no address
        "/v1/install-links/lookup", "/v1/installs", "/v1/installs/current/app", "/v1/installs/current/rights",
        "/v1/builds/{id}/demo-links", "/v1/builds/{id}/demo-links/{id}", "/v1/demos", "/v1/demos/{id}", "/v1/demos/{id}/state",
        # the phones that a program has made with a key of its workspace (ADR 0013)
        "/v1/phones", "/v1/phones/apps", *(f"/v1/phones/{{link}}{m}" for m in ("", "/apps", "/open", "/pause")),
        "/v1/phones/apps/{link}", # an app from somebody's own device, with a permit for this one file (ADR 0008)
        # the data of a phone, for the machine of one opening and with its key
        *(f"/v1/phones/{{link}}/openings/{{number}}/{m}" for m in ("begin", "data", "apps", "done")),
        "/v1/programs", "/v1/programs/{id}", "/v1/programs/{id}/logs", # a customer's own program (ADR 0014)
    ],
    (BUILD, "demo-gateway"): ["/v1/demos/{id}/view", "/v1/demos/{id}/device"],
    (API, "program-gateway"): ["/v1/line"], # of a computer, with its credential (ADR 0015)
    (BUILD, "program-gateway"): [
        "/v1/sign-in-help/{link}/join", "/v1/sign-in-help/{link}/ask", # of an iPhone, to the Mac that helps it
        "/v1/sign-in-help/find", # of one that has none: for a Mac it needs a ticket
        # with a customer's key (ADR 0014)
        "/v1/programs/{id}/http", "/v1/programs/{id}/http/{...}",
        "/v1/ai/models", "/v1/ai/chat/completions", "/v1/ai/audio/transcriptions", "/v1/ai/audio/speech",
        # a pass straight to a computer for a customer's key, and its receipts from the computer (ADR 0038)
        "/v1/direct/start", "/v1/direct/keys", "/v1/direct/passes", "/v1/direct/receipts"],
}

# Only HTTPRoutes have this host. Its paths are those that the service sees.
MAY_BE_PUBLIC = {**PUBLISHED, (STATUS, "gateway-bff"): ["/status", "/status/{...}"]}

# When a new version takes over, the edge still sends calls to the old pod for some seconds.
# Not workloads-svc and program-gateway: a home's stream lives in one pod, so there the old one has to go at once.
OVERLAP = ({s for _, s in PUBLISHED} | {"admin", "proxy-gateway"}) - {"workloads-svc", "program-gateway"}

PAYER_SECRET = "iogrid-solana-payout"
PAYER = "settlement-worker"
# docs/adr/0009-providers-earn.md: one small service holds the key that pays, and nothing else.
WALLET_SECRET = "payout-svc-key"
WALLET = "payout-svc"

# Who connects to whom. check-network-policies.py checks all of it.
CONNECTIONS = yaml.safe_load((Path(__file__).resolve().parent.parent / "infra/k8s/connections.yaml").read_text())

BILLING_CALLERS = {c["from"] for c in CONNECTIONS["connections"] if c["to"] == "billing-svc"}


def example(path):
    """One path for an entry of PUBLISHED."""
    return functools.reduce(lambda p, part: p.replace(part, PARTS[part][1]), PARTS, path)


def list_of(host, service):
    """The regular expressions of what may be public of this service on this host."""
    for (h, s), paths in MAY_BE_PUBLIC.items():
        if h == host.replace(".staging.", ".") and is_name(service, s):
            return ["^" + functools.reduce(lambda p, part: p.replace(re.escape(part), PARTS[part][0]), PARTS, re.escape(path)) + "$"
                    for path in paths]
    return []


def same(pattern):
    """The expression itself, if Python reads it as Go does, which the edge is written in. [[:alpha:]], (?i),
    \\d or {,5} are something else there, or nothing."""
    if found := re.search(r"\(\?(?!:)|\\[^\W_]|\[:|\{,|[^\x00-\x7f]", pattern):
        raise ValueError(f"{found[0]!r} in a regular expression")
    return pattern


# The regular expression for what a function of a Traefik rule says about the path.
PATHS = {"Path": lambda p: f"^{re.escape(p)}$", "PathPrefix": lambda p: f"^{re.escape(p)}", "PathRegexp": same}
# They look at something else, and can be true or false.
UNKNOWN = ("Method", "Headers", "HeadersRegexp", "Header", "HeaderRegexp", "Query", "QueryRegexp", "ClientIP")

# What a rule is made of. A string of Go stands in backticks or in double quotes.
STRING = r'(?:`[^`]*`|"[^"\\\n]*")'
WORD = re.compile(rf"(&&|\|\||!|\(|\))|({'|'.join(('Host', 'HostRegexp', *PATHS, *UNKNOWN))})\s*\(\s*({STRING}(?:\s*,\s*{STRING})*)\s*\)")
SIGNS_OF_PYTHON = {"&&": "and", "||": "or", "!": "not"}


@functools.lru_cache(None)
def read(rule):
    """A Traefik rule: its functions, each with what it is given, and the rule as Python, where holds[n] stands
    for the n-th of them. This is the only place that reads a rule. What it does not know is an error: the
    edge may know it, and let more through than this check sees."""
    functions, words, rest = [], [], rule.strip()
    while rest:
        if not (word := WORD.match(rest)):
            raise ValueError(f"{rest!r} in a rule")
        sign, name, given = word.groups()
        words.append(SIGNS_OF_PYTHON.get(sign, sign) or f"holds[{len(functions)}]")
        if name:
            texts = [text[1:-1] for text in re.findall(STRING, given)]
            # Traefik 3 leaves a rule out that gives a function more, and goes on with the others.
            if len(texts) > (2 if name.startswith(("Header", "Query")) else 1):
                raise ValueError(f"{name} with {len(texts)} values in a rule, and Traefik takes one")
            functions.append((name, texts))
        rest = rest[word.end():].lstrip()
    try:
        return functions, compile(" ".join(words), "rule", "eval")
    except SyntaxError:
        raise ValueError(f"the rule {rule!r}") from None


def matches(rule, host, takes):
    """Can this Traefik rule be true on this host? takes(regular expression) answers for the path."""
    functions, python = read(rule)
    known = {"Host": lambda h: h.lower() == host, "HostRegexp": lambda p: re.search(same(p), host) is not None,
             **{name: lambda p, to=to: takes(to(p)) for name, to in PATHS.items()}}
    holds = [any(map(known[name], given)) if name in known else None for name, given in functions]
    for guess in itertools.product((True, False), repeat=holds.count(None)):
        answers = iter(guess)
        if eval(python, {"__builtins__": {}, "holds": [next(answers) if h is None else h for h in holds]}):
            return True
    return False


def paths_in(rule):
    """The regular expressions that matches asks for."""
    return [PATHS[name](p) for name, given in read(rule)[0] if name in PATHS for p in given]


# What a path is made of here, and the marks for its two ends.
SIGNS, BEGIN, END = frozenset(map(chr, range(3, 128))) | {"\0", "\u00e9"}, "\1", "\2"


class Automaton:
    """A regular expression as the steps from one state to the next. State 0 is the first one, 1 the last."""

    def __init__(self, pattern):
        self.states, self.free = 2, {}  # from a state to those that need no sign
        self.steps = {0: [(SIGNS | {BEGIN}, 0)], 1: [(SIGNS | {END}, 1)]}  # and with one: it may stand anywhere in the path
        self.add(regexp.parse(pattern), 0, 1)

    def new(self):
        self.states += 1
        return self.states - 1

    def add(self, tree, start, end):
        for kind, arg in tree:
            after = self.new()
            if kind is op.BRANCH:
                for way in arg[1]:
                    self.add(way, start, after)
            elif kind is op.SUBPATTERN and not arg[1] and not arg[2]:
                self.add(arg[3], start, after)
            elif kind in (op.MAX_REPEAT, op.MIN_REPEAT):
                least, most, what = arg
                for n in range(least if most is op.MAXREPEAT else most):
                    if n >= least:
                        self.free.setdefault(start, []).append(after)
                    before, start = start, self.new()
                    self.add(what, before, start)
                if most is op.MAXREPEAT:  # the loop has a state of its own: others may begin at start as well
                    before, start = start, self.new()
                    self.free.setdefault(before, []).append(start)
                    self.add(what, start, start)
                self.free.setdefault(start, []).append(after)
            else:
                self.steps.setdefault(start, []).append((frozenset(self.signs(kind, arg)), after))
            start = after
        self.free.setdefault(start, []).append(end)

    def signs(self, kind, arg):
        if kind is op.AT and arg in (op.AT_BEGINNING, op.AT_END):
            return {BEGIN if arg is op.AT_BEGINNING else END}
        if kind is op.LITERAL and chr(arg) in SIGNS:
            return {chr(arg)}
        if kind is op.NOT_LITERAL:
            return SIGNS - {chr(arg)}
        if kind is op.ANY:
            return SIGNS - {"\n"}
        if kind is op.RANGE:
            return {s for s in SIGNS if arg[0] <= ord(s) <= arg[1]}
        if kind is op.IN and arg[0][0] is op.NEGATE:
            return SIGNS - self.signs(kind, arg[1:])
        if kind is op.IN:
            return frozenset().union(*(self.signs(*a) for a in arg))
        raise ValueError(f"{kind} {arg} in a regular expression")

    def go(self, states, sign):
        """The states after a sign, or with None those that are reached without one."""
        todo = list(states) if sign is None else [to for s in states for signs, to in self.steps.get(s, ()) if sign in signs]
        seen = set()
        while todo:
            if (s := todo.pop()) not in seen:
                seen.add(s)
                todo += self.free.get(s, ())
        return frozenset(seen)


automaton = functools.lru_cache(None)(Automaton)


def beyond(rule_takes, patterns, allowed):
    """The shortest path that a rule takes and that is not allowed, or None if there is none.

    rule_takes gets a function that says for each of the patterns whether it takes the path. All of
    them, and the allowed ones, are followed at once, sign by sign, through every state that there is."""
    allowed = "|".join(f"(?:{a})" for a in allowed) or None
    names = [*dict.fromkeys(patterns), *([allowed] if allowed else [])]
    ways = [automaton(p) for p in names]
    # Signs that no expression tells apart are one, and a small letter stands for them if there is one.
    alike, sets = {}, {signs for w in ways for steps in w.steps.values() for signs, _ in steps}
    for s in sorted(SIGNS, key=lambda s: (not s.islower(), not s.isalnum(), s)):
        alike.setdefault(tuple(s in signs for signs in sets), s)
    first = tuple(w.go(w.go(w.go({0}, None), BEGIN), "/") for w in ways)
    todo, seen = [(first, "/")], {first}
    for at, path in todo:  # it grows
        takes = {n: 1 in w.go(states, END) for n, w, states in zip(names, ways, at)}
        if not (allowed and takes[allowed]) and rule_takes(takes.__getitem__):
            return path
        for s in alike.values():
            after = tuple(w.go(states, s) for w, states in zip(ways, at))
            if after not in seen:
                seen.add(after)
                todo.append((after, path + s))
    return None


def too_open(rule, service):
    """What a Traefik rule lets through to this service, and must not: an example for each host."""
    functions = read(rule)[0]
    if "HostRegexp" in dict(functions):
        return ["on the hosts of an expression"]
    named = {h.lower() for name, given in functions if name == "Host" for h in given}
    found = ((h, beyond(lambda takes: matches(rule, h, takes), paths_in(rule), list_of(h, service))) for h in sorted(named | {"any.other.host"}))
    return [f"at {h}{path}" for h, path in found if path]


def of_a_customer(rule):
    """What a Traefik rule lets through of what is a customer's own: to his program, to his Mac, about his month of the VPN, the end of his number and his way home. An example of each for each host."""
    named = {h.lower() for name, given in read(rule)[0] if name == "Host" for h in given}
    for theirs in ("^/v1/programs/[^/]+/http", "^/v1/sign-in-help/", "^/v1/vpn/months", "^/v1/vpn/customers/[^/]+/plan", "^/v1/vpn/forget", "^/v1/vpn/way", "^/v1/vpn/devices"):
        for h in sorted(named | {"any.other.host"}):
            if path := beyond(lambda takes: takes(theirs) and matches(rule, h, takes), [*paths_in(rule), theirs], []):
                yield h + path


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


def expression(match, seen_as=None):
    """The regular expression for the path match of an HTTPRoute. Each gateway decides for itself
    whether one of the kind RegularExpression has to fit the whole path. So it has to say it, with ^ and $."""
    kind, value = match.get("type", "PathPrefix"), match.get("value", "/")
    if seen_as is not None:
        kind, value = "PathPrefix", seen_as
    if kind == "RegularExpression":
        return same(value)
    return f"^{re.escape(value)}$" if kind == "Exact" else f"^{re.escape(value.rstrip('/'))}(/|$)"


def http_route(spec, rule, service):
    """What is wrong with the paths of a rule of an HTTPRoute that leads to this service."""
    paths = [m.get("path") or {} for m in rule.get("matches") or [{}]]
    seen_as = None
    for f in rule.get("filters") or ():
        if "extensionRef" in f:
            return ["has an extension, which may change the address"]
        if new := f.get("urlRewrite"):
            to = new.get("path") or {}
            if set(new) != {"path"} or to.get("type") != "ReplacePrefixMatch" or any(p.get("type", "PathPrefix") != "PathPrefix" for p in paths):
                return ["rewrites the address in a way that this check does not follow"]
            seen_as = to["replacePrefixMatch"]
    patterns = [expression(p, seen_as) for p in paths]
    found = [f"publishes {service} at {h}{path}" for h in spec.get("hostnames") or ["any.other.host"]
             if (path := beyond(lambda takes: any(map(takes, patterns)), patterns, list_of(h, service)))]
    if is_name(service, "build-gateway"):
        found += [f"does not publish {path}" for path in map(example, PUBLISHED[BUILD, "build-gateway"])
                  if not any(re.search(p, path) for p in patterns)]
    return found


def led_to(ref):
    """The name of the Service behind a route. Anything else, such as a TraefikService, may lead anywhere, so its
    name says nothing and nothing may be public there."""
    kind = ref.get("kind", "Service")
    return ref["name"] if kind == "Service" else f"{kind} {ref['name']}"


def is_service(obj, service):
    """Goes by the name."""
    return is_name(obj["metadata"].get("name"), service)


def is_name(name, service):
    """The chart puts its release in front: iogrid-billing-svc."""
    return " " not in f"{name}" and f"-{name}".endswith(f"-{service}")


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
    ways, harmless = [], {}  # (route, middleware) on the way to a service, and whether a middleware leaves the path alone
    for f in files:
        with open(f) as fh:
            objs = [obj for doc in yaml.safe_load_all(fh) if doc for obj in doc.get("items") or [doc]]
        policies = [obj for obj in objs if obj["kind"] == "NetworkPolicy"]
        workloads = [obj for obj in objs if obj["kind"] in ("Deployment", "StatefulSet", "DaemonSet")]
        if workloads and not any(is_service(w, "billing-svc") for w in workloads):
            bad += 1
            print(f"{f} has workloads and no billing-svc: who may call it is not checked")
        closed = {(w["metadata"]["name"], e.get("value")) for w in workloads if is_service(w, "web") or is_service(w, "identity-svc")
                  for c in w["spec"]["template"]["spec"].get("containers") or () for e in [
                      next((e for e in c.get("env") or () if e["name"] == "IOGRID_PRIVATE_BETA"), {})]}
        if len({value for _, value in closed}) > 1:
            bad += 1
            print(f"{f}: IOGRID_PRIVATE_BETA is not the same everywhere: {sorted(closed, key=str)}")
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
            if any(WALLET_SECRET in s for s in strings(spec)) and not is_service(obj, WALLET):
                wrong("reads the key of the paying wallet")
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
                    try:
                        if r.get("syntax", "v3") != "v3":  # there a path is a template
                            raise ValueError(f"the syntax {r['syntax']}")
                        for p in [*paths_in(r["match"]), *(same(p) for f, given in read(r["match"])[0] if f == "HostRegexp" for p in given)]:
                            automaton(p)
                    except (ValueError, re.error) as e:
                        wrong(f"has a rule that may let anything through: this check cannot read {e}")
                        continue
                    to = [led_to(s) for s in r.get("services") or () if s["name"] != "noop@internal"]
                    if any(s.get("scheme") == "h2c" for s in r.get("services") or ()) and "/iogrid." not in r["match"]:
                        wrong(f"has no limit for a pod that does not answer (h2c is for the streams) at {r['match']}")
                    rules.append((r.get("priority") or len(r["match"]), r["match"], to[0] if to else None))
                    through = [(m["name"], m.get("namespace", obj["metadata"].get("namespace"))) for m in r.get("middlewares") or ()]
                    if set(to) - SITES:
                        ways += [(f"{kind} {name}", m) for m in through]
                        if ("from-outside", "iogrid") not in through:
                            wrong(f"has no middleware from-outside at {r['match']}")
                    kept = r.get("observability") or {}
                    if {"program-gateway", "vpn-svc"} & set(to) and any(kept.get(k) is not False for k in ("accessLogs", "tracing")):
                        for path in of_a_customer(r["match"]):
                            wrong(f"lets the edge write down {path}, which is a customer's own (observability)")
                    # The mark helps only where a service looks at it, so no service is
                    # let out as a whole.
                    for svc in sorted(set(to) - SITES):
                        for where in too_open(r["match"], svc):
                            wrong(f"publishes {svc} {where}")
            if kind == "HTTPRoute":
                for r in spec["rules"]:
                    to = [*(r.get("backendRefs") or ()),
                          *(f["requestMirror"]["backendRef"] for f in r.get("filters") or () if f.get("requestMirror"))]
                    services = {led_to(b) for b in to} - SITES
                    if services and (not marks(r) or any(b.get("filters") for b in to)):
                        wrong("has a rule without the headers of from-outside")
                    for svc in sorted(services):
                        try:
                            found = http_route(spec, r, svc)
                        except (ValueError, re.error) as e:
                            found = [f"has a rule that may let anything through: this check cannot read {e}"]
                        for what in found:
                            wrong(what)
            if kind in OTHER_ROUTES and any(is_name(s, c) for s in strings(spec) for c in COORDINATOR) and not (
                    kind == "IngressRouteTCP" and passed_on(spec)):
                wrong("leads to a service past the headers of from-outside")
            if kind == "Middleware":
                sets = (spec.get("headers") or {}).get("customRequestHeaders") or {}
                if name == "from-outside" and obj["metadata"].get("namespace") == "iogrid":
                    outside.append(sets)
                elif {h.lower() for h in sets} & {h.lower() for h in OUTSIDE}:
                    wrong("touches the headers of from-outside")
                elif {"errors", "forwardAuth"} & set(spec):
                    wrong("can lead to a service, or set its headers")
                key = name, obj["metadata"].get("namespace")
                harmless[key] = harmless.get(key, True) and set(spec) <= SAME_PATH  # of two with one name both have to
    for title, middleware in ways:
        if not harmless.get(middleware):
            bad += 1
            print(f"{title} leads to a service through {middleware[0]}, which may change the path behind this check, or is in no file")
    if outside != [OUTSIDE]:
        bad += 1
        print(f"the middleware from-outside sets {outside}, must be there once and set {OUTSIDE}")
    rules.sort(key=lambda r: -r[0])

    def target(host, path):
        return next((svc for _, rule, svc in rules if matches(rule, host, lambda p: re.search(p, path) is not None)), None)

    for (host, svc), paths in PUBLISHED.items():
        for path in map(example, paths):
            if (got := target(host, path)) != svc:
                bad += 1
                print(f"{host}{path} goes to {got}, must go to {svc}")
    print(f"{len(rules)} rules, {sum(map(len, PUBLISHED.values()))} published paths checked, {bad} wrong")
    return 1 if bad or not rules else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]) if len(sys.argv) > 1 else __doc__)
