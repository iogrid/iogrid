#!/usr/bin/env python3
"""Checks that every service can show which one it is, and that nobody else can.

usage: check-workload-identity.py <manifest.yaml>...

The rows of infra/k8s/connections.yaml with `token: shown` say who shows it to whom. In
each file the pods of such a caller must have, for each of its receivers and for nobody
else, a token of the cluster in the folder that the programs read: for this receiver,
for ten minutes, and in a way that the kubelet can replace it. The caller runs under a
service account of its own, which the receiver knows by its name or by
IOGRID_WORKLOAD_ACCOUNTS. The pods of a receiver have their own account mounted: with it
they read the keys of the cluster. No other workload may have such a token.

Needs PyYAML. It also takes what a cluster really has, where a caller that is not
applied yet shows up as missing (the settings that come from a ConfigMap are not read):

    kubectl -n iogrid get deployment,statefulset,daemonset,job,cronjob,pod,serviceaccount -o yaml > /dev/shm/pods.yaml
    scripts/check-workload-identity.py /dev/shm/pods.yaml
"""
import importlib.util
import re
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("check_network_policies", ROOT / "scripts/check-network-policies.py")
net = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(net)

PAIRS = {(r["from"], r["to"]) for r in net.ROWS if r.get("token") == "shown"}
CALLERS, RECEIVERS = ({pair[side] for pair in PAIRS} for side in (0, 1))
PREFIX = "iogrid/"
LONGEST = 600  # seconds; Kubernetes allows no shorter one

GO = "coordinator/shared/workload/workload.go"
NODE = [f"{app}/src/lib/workload.ts" for app in ("web", "admin")]


def folder(wrong):
    """The folder that the programs read, the same in all three copies."""
    go = re.search(r'defaultDir = "([^"]+)"', (ROOT / GO).read_text()).group(1)
    for path in NODE:
        if f'process.env.IOGRID_WORKLOAD_DIR || "{go}"' not in (ROOT / path).read_text():
            wrong(f"{path} does not read {go}, as {GO} does")
    names = dict(re.findall(r'^\t(\w+) += "([\w-]+)"$', (ROOT / GO).read_text(), re.M))
    sends = re.search(r"var callers = \[\]string\{([^}]+)\}", (ROOT / GO).read_text()).group(1)
    if {names[n] for n in sends.split(", ")} != CALLERS:
        wrong(f"the callers in {GO} are not those with `token: shown` in infra/k8s/connections.yaml")
    return go


def tokens(pod):
    """Every token for one of our receivers: (volume, source, how many sources the volume has)."""
    for volume in pod.get("volumes") or ():
        sources = (volume.get("projected") or {}).get("sources") or ()
        for source in sources:
            token = source.get("serviceAccountToken") or {}
            if str(token.get("audience", "")).startswith(PREFIX):
                yield volume, token


def env(container, name):
    return next((e.get("value") for e in container.get("env") or () if e["name"] == name), None)


def check(objs, home, wrong):
    """Checks one file and returns the names of its workloads."""
    accounts = {o["metadata"]["name"]: o for o in objs if o["kind"] == "ServiceAccount"}
    found = {}
    for obj in objs:
        template = net.pods(obj)
        if template:
            title = f"{obj['kind']} {obj['metadata'].get('name')}"
            found.setdefault(net.called(template["metadata"].get("labels") or {}), []).append((title, template.get("spec") or {}))

    under = {}  # service account -> the names of the workloads that have it
    for name, all_of_it in found.items():
        for _, pod in all_of_it:
            under.setdefault(pod.get("serviceAccountName", "default"), set()).add(name)

    for name, all_of_it in found.items():
        want = {to for caller, to in PAIRS if caller == name}
        for title, pod in all_of_it:
            got = {}
            for volume, token in tokens(pod):
                receiver = token["audience"][len(PREFIX):]
                got[receiver] = token
                if receiver not in want:
                    wrong(f"{title} has a token for {receiver}, which it is not to have")
                if token.get("path") != receiver:
                    wrong(f"{title}: the token for {receiver} is in the file {token.get('path')}")
                if token.get("expirationSeconds", 3600) > LONGEST:
                    wrong(f"{title}: the token for {receiver} is good for more than {LONGEST} seconds")
                mounts = [m for c in pod.get("containers") or () for m in c.get("volumeMounts") or () if m["name"] == volume["name"]]
                if not mounts:
                    wrong(f"{title}: no container has the volume with the token for {receiver}")
                for m in mounts:
                    if m["mountPath"].rstrip("/") != home:
                        wrong(f"{title}: the token for {receiver} is in {m['mountPath']}, not in {home}")
                    if m.get("subPath") or m.get("subPathExpr"):
                        wrong(f"{title}: the token for {receiver} is a subPath, which is never replaced")
            for receiver in sorted(want - set(got)):
                wrong(f"{title} has no token for {receiver}")
            account = pod.get("serviceAccountName", "default")
            if want:
                if account == "default" or under[account] != {name}:
                    wrong(f"{title} runs under the service account {account}, which is not its own")
                if accounts and account not in accounts:
                    wrong(f"{title}: there is no service account {account}")
                for receiver in sorted(want & set(found)):
                    for other, its_pod in found[receiver]:
                        known = [env(c, "IOGRID_WORKLOAD_ACCOUNTS") for c in its_pod.get("containers") or ()]
                        named = dict(f.split("=", 1) for v in known if v for f in v.split() if "=" in f)
                        if named.get(name, name) != account:
                            wrong(f"{other} knows {name} by the service account {named.get(name, name)}, but it has {account}")
            if name in RECEIVERS:
                own = pod.get("automountServiceAccountToken")
                if own is None:
                    own = (accounts.get(account) or {}).get("automountServiceAccountToken")
                if own is False:
                    wrong(f"{title} has no token of its own, so it cannot read the keys of the cluster")
    return set(found)


def main(files):
    bad, seen = 0, set()

    def wrong(what):
        nonlocal bad
        bad += 1
        print(what)

    home = folder(wrong)
    for f in files:
        with open(f) as fh:
            objs = [obj for doc in yaml.safe_load_all(fh) if doc for obj in doc.get("items") or [doc]]
        seen |= check(objs, home, lambda what: wrong(f"{f}: {what}"))
    for name in sorted((CALLERS | RECEIVERS) - seen):
        wrong(f"{name} is in no file")
    print(f"{len(PAIRS)} callers and receivers, {bad} wrong")
    return 1 if bad else 0


if __name__ == "__main__":
    if len(sys.argv) < 2 or sys.argv[1].startswith("-"):
        sys.exit(__doc__)
    sys.exit(main(sys.argv[1:]))
