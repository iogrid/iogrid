#!/usr/bin/env python3
"""Checks that the NetworkPolicies open what infra/k8s/connections.yaml says, and nothing else.

usage: check-network-policies.py [--installation <file>] [--chart <manifest.yaml>] [<manifest.yaml>...]

Each file is looked at on its own: a workload in it must have policies for both
directions, and their rules together must be exactly its rows of the table. A
workload that the table does not know is wrong too, and so is a row that no file has
a workload for. A peer that lives in another file is known by its name label. The file
of the chart has the ingress controller of its default values as the edge.
Needs PyYAML. It also takes what a cluster really has, where a policy that is not
applied yet shows up as missing:

    kubectl -n iogrid get deployment,statefulset,daemonset,job,cronjob,pod,cluster.postgresql.cnpg.io,pooler.postgresql.cnpg.io,networkpolicy -o yaml > /dev/shm/net.yaml
    scripts/check-network-policies.py --installation infra/k8s/installation.local.yaml /dev/shm/net.yaml

The file of an installation has what only that one knows, and never goes into Git:

    nodes: [203.0.113.7/32]                   # the public addresses of its nodes
    mail: [{ipBlock: {cidr: 203.0.113.25/32}}]  # its mail server, as a NetworkPolicy writes it
    kubernetesApi: {addresses: [203.0.113.7/32], port: 6443}  # its API server

With it, a policy leaves out the nodes where its row says so, and mail goes to that
server only. `nodes: none` = no node has a public address, `mail: none` = no mail is
sent, and no policy may have a rule for it. With `kubernetesApi` each rule for the API
server has exactly these addresses and this port; without it, that rule is for every
address on port 6443. Without the file, an address of a machine in a policy is wrong.

What it does not see: a Service whose targetPort is another port than the one in the
table, and pods made by a kind that `pods` does not know.
"""
import argparse
import importlib.util
import ipaddress
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("check_public_routes", ROOT / "scripts/check-public-routes.py")
routes = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(routes)

TABLE = routes.CONNECTIONS
ROWS = TABLE["connections"]
KNOWN = {r[side] for r in ROWS for side in ("from", "to")} | set(TABLE["alone"])
OUTSIDE = {*TABLE["peers"], "internet", "anywhere"}  # no workload of ours
PRIVATE = {"10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16"}
DNS = {("dns", "53/UDP"), ("dns", "53")}
NODES = set()
API_PORT = 6443  # of the API server, in the rows of the table: k3s and kubeadm


def api_server(path, own):
    """Puts the addresses and the port of the installation in place of every address."""
    try:
        port, addresses = own["port"], [str(ipaddress.ip_network(a)) for a in own["addresses"]]
        good = set(own) == {"port", "addresses"} and isinstance(port, int) and addresses and all(
            ipaddress.ip_network(a).prefixlen >= 16 for a in addresses)
    except (KeyError, TypeError, ValueError):
        good = False
    if not good:
        sys.exit(f"{path}: `kubernetesApi` needs `addresses`, a list like [203.0.113.7/32] of machines or their own "
                 "network, and `port`")
    TABLE["peers"] |= {f"the API server {a}": [{"ipBlock": {"cidr": a}}] for a in addresses}
    ROWS[:] = [new for r in ROWS for new in (
        [{**r, "to": f"the API server {a}", "port": port} for a in addresses]
        if r["to"] == "anywhere" and r["port"] == API_PORT else [r])]


def installation(path):
    own = yaml.safe_load(Path(path).read_text()) or {}
    nodes, mail = own.get("nodes"), own.get("mail")
    if not all(x == "none" or x and isinstance(x, list) for x in (nodes, mail)):
        sys.exit(f"{path}: `nodes` and `mail` must be filled in: a list, or `none`")
    NODES.update(() if nodes == "none" else nodes)
    if "kubernetesApi" in own:
        api_server(path, own["kubernetesApi"])
    mails = [r for r in ROWS if r["to"] == "anywhere" and r["port"] == 587]
    if mail == "none":
        ROWS[:] = [r for r in ROWS if r not in mails]
        return
    TABLE["peers"]["mail"] = mail
    for r in mails:
        r["to"] = "mail"


def called(labels):
    return labels.get("cnpg.io/cluster") or labels.get("app.kubernetes.io/name")


def pods(obj):
    """The template of the pods an object makes, or None."""
    kind, spec = obj["kind"], obj.get("spec") or {}
    if kind == "Cluster" and "instances" in spec:  # CloudNativePG labels them itself
        return {"metadata": {"labels": {"cnpg.io/cluster": obj["metadata"]["name"]}}}
    if kind == "Pooler":  # in front of a Cluster
        return {"metadata": {"labels": {"app.kubernetes.io/name": obj["metadata"]["name"]}}}
    if kind in ("Job", "Pod") and obj["metadata"].get("ownerReferences"):  # what made it is there
        return None
    if kind == "Pod":
        return obj
    if kind == "CronJob":
        spec = spec["jobTemplate"]["spec"]
    return spec.get("template") if kind in ("Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob") else None


def who(peer, workloads):
    """The names in the table that a peer of a policy stands for, or the peer as it is written."""
    for name, forms in TABLE["peers"].items():
        if peer in forms:
            return {name}
    block = peer.get("ipBlock") or {}
    if not peer:
        return {"anywhere"}
    if block.get("cidr") == "0.0.0.0/0" and PRIVATE <= set(block.get("except") or ()) <= PRIVATE | NODES:
        return {"internet"}
    if set(peer) == {"podSelector"}:
        if here := {name for name, labels in workloads.items() if routes.selects(peer["podSelector"], labels)}:
            return here
        name = called(peer["podSelector"].get("matchLabels") or {})
        if name in KNOWN - set(workloads):
            return {name}
    return {str(peer)}


def number(port):
    end, proto = port.get("endPort"), port.get("protocol", "TCP")
    return f"{port.get('port', 'any')}" + (f"-{end}" if end else "") + ("" if proto == "TCP" else f"/{proto}")


def opened(specs, side, peers, workloads):
    """Every (peer, port) that policies open. Policies add up."""
    return {(name, port) for spec in specs for rule in spec.get(side) or ()
            for peer in rule.get(peers) or [{}] for name in who(peer, workloads)
            for port in (map(number, rule["ports"]) if rule.get("ports") else ["every port"])}


def nodes_open(specs):
    """The nodes that the rules for the internet do not leave out."""
    blocks = [p["ipBlock"] for s in specs for rule in s.get("egress") or () for p in rule.get("to") or ()
              if "ipBlock" in p and who(p, {}) == {"internet"}]
    return {node for b in blocks for node in NODES - set(b.get("except") or ())}


def check(objs, wrong, edge="edge"):
    """Checks one file and returns the names of its workloads."""
    policies = [o for o in objs if o["kind"] == "NetworkPolicy"]
    workloads, found = {}, []
    for obj in objs:
        title = f"{obj['kind']} {obj['metadata'].get('name')}"
        # They add up with the others, and this check does not read them.
        if obj["kind"].endswith("NetworkPolicy") and obj["kind"] != "NetworkPolicy":
            wrong(f"{title} may open more than the table says")
        if not (template := pods(obj)):
            continue
        labels = template["metadata"].get("labels") or {}
        name = called(labels)
        if name not in KNOWN - OUTSIDE:
            wrong(f"{title} is not in infra/k8s/connections.yaml")
        elif name in workloads:
            wrong(f"{title} has the label of another workload, {name}, and all that it may")
        elif (template.get("spec") or {}).get("hostNetwork"):
            wrong(f"{title} is in the network of the node, where no policy holds")
        else:
            workloads[name] = labels
            found.append((title, name, obj["metadata"].get("namespace")))
    for title, name, namespace in found:
        for kind, side, peers, me, does in (("Ingress", "ingress", "from", "to", "lets in"), ("Egress", "egress", "to", "from", "reaches")):
            want = {(edge if r[peers] == "edge" else r[peers], str(r["port"])) for r in ROWS if r[me] == name}
            if side == "egress" and want:
                want |= DNS
            specs = routes.covering(policies, kind, namespace, workloads[name])
            if not specs:
                wrong(f"{title} has no NetworkPolicy for {side}")
                continue
            got = opened(specs, side, peers, workloads)
            if side == "egress" and any(r["from"] == name and r.get("nodes") for r in ROWS):
                for node in sorted(nodes_open(specs)):
                    wrong(f"{title} reaches the node {node}")
            for peer, port in sorted(got - want):
                wrong(f"{title} {does} {peer} on {port}, which is not in the table")
            for peer, port in sorted(want - got):
                wrong(f"{title}: {side} is closed for {peer} on {port}, which is in the table")
    return set(workloads)


def main(files, chart):
    bad, seen = 0, set()

    def wrong(what):
        nonlocal bad
        bad += 1
        print(what)

    for r in ROWS:
        if not (ROOT / r["at"]).is_file():
            wrong(f"{r['from']} to {r['to']}: `at` is a file, without a line, and there is no {r['at']}")
    for f in files + chart:
        with open(f) as fh:
            objs = [obj for doc in yaml.safe_load_all(fh) if doc for obj in doc.get("items") or [doc]]
        here = check(objs, lambda what: wrong(f"{f}: {what}"), "edge of the chart" if f in chart else "edge")
        if not here:
            wrong(f"{f} has no workload")
        seen |= here
    for name in sorted(KNOWN - OUTSIDE - seen):
        wrong(f"{name} is in the table and in no file")
    print(f"{len(seen)} workloads, {len(ROWS)} connections, {bad} wrong")
    return 1 if bad else 0


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--installation")
    parser.add_argument("--chart", action="append", default=[])
    parser.add_argument("manifests", nargs="*")
    args = parser.parse_args()
    if not args.manifests + args.chart:
        parser.error("no manifest to check")
    if args.installation:
        installation(args.installation)
    sys.exit(main(args.manifests, args.chart))
