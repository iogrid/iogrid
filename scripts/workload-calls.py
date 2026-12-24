#!/usr/bin/env python3
"""Says with its exit code whether each service has shown for a day which one it is.

usage: workload-calls.py start <file>
       workload-calls.py check <file> [--hours 24]

`start` writes down what the receivers have counted until now, in a new file. `check`
compares that with what they have counted a day later. It ends with 0 only when since
`start`

- each caller has shown itself to each of its receivers at least once: the rows of
  infra/k8s/connections.yaml with `token: shown`;
- nothing but `ok` was counted, for no caller;
- no count was lost: it lives in the pod, so each pod of `start` must still run, and
  must not have started again. After a rollout the day begins anew.

A caller that seldom speaks is silent for a day: docs/RUNBOOKS.md, section 6.1, says how
to make it call. A pod that came after `start` and went before `check` is not seen.

It reads /metrics of each pod with `kubectl port-forward`, and changes nothing. The
namespace is `iogrid`, or $NS. Needs PyYAML.
"""
import argparse
import importlib.util
import json
import os
import re
import subprocess
import sys
import urllib.request
from collections import Counter
from datetime import datetime, timedelta, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("check_network_policies", ROOT / "scripts/check-network-policies.py")
net = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(net)

PAIRS = sorted((r["from"], r["to"]) for r in net.ROWS if r.get("token") == "shown")
RECEIVERS = sorted({to for _, to in PAIRS})
METRIC = "iogrid_workload_calls_total"
KUBECTL = ["kubectl", "-n", os.environ.get("NS", "iogrid")]


def metrics(pod):
    """The page /metrics of a pod."""
    with subprocess.Popen([*KUBECTL, "port-forward", f"pod/{pod}", ":8080"], stdout=subprocess.PIPE, text=True) as forward:
        try:
            port = re.search(r"127\.0\.0\.1:(\d+)", forward.stdout.readline())
            if not port:
                sys.exit(f"no way to the pod {pod}")
            direct = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            with direct.open(f"http://127.0.0.1:{port[1]}/metrics", timeout=30) as answer:
                return answer.read().decode()
        finally:
            forward.terminate()


def counted(pod, receiver):
    """Every kind of call that this pod has counted, as "<caller> <result>"."""
    kinds = Counter()
    lines = re.findall(rf"^{METRIC}{{(.*)}} (\S+)$", metrics(pod), re.M)
    if not lines:
        sys.exit(f"the pod {pod} does not count who calls: an image from before")
    for labels, value in lines:
        label = dict(re.findall(r'(\w+)="([^"]*)"', labels))
        if label["receiver"] == receiver and float(value):
            kinds[f"{label['caller']} {label['result']}"] += int(float(value))
    return kinds


def reading():
    """What each receiver has counted, by "<pod> <start of its program>"."""
    got = subprocess.run([*KUBECTL, "get", "pod", "-l", f"app.kubernetes.io/name in ({','.join(RECEIVERS)})", "-o", "json"],
                         stdout=subprocess.PIPE, text=True)
    if got.returncode:
        sys.exit("the pods cannot be read")
    pods = {receiver: {} for receiver in RECEIVERS}
    for pod in json.loads(got.stdout)["items"]:
        name, receiver = pod["metadata"]["name"], pod["metadata"]["labels"]["app.kubernetes.io/name"]
        program = pod["spec"]["containers"][0]["name"]
        for status in pod["status"].get("containerStatuses") or ():
            if status["name"] == program and (runs := status["state"].get("running")):
                pods[receiver][f"{name} {runs['startedAt']}"] = counted(name, receiver)
    for receiver, its_pods in pods.items():
        if not its_pods:
            sys.exit(f"{receiver} has no pod that runs")
    return {"at": datetime.now(timezone.utc).isoformat(), "pods": pods}


def start(path):
    now = reading()
    try:
        with open(path, "x") as f:
            json.dump(now, f, indent=1)
    except FileExistsError:
        sys.exit(f"{path} is there already: remove it to begin anew")
    print(f"{sum(map(len, now['pods'].values()))} pods read. Now each caller has to call once, and nothing may roll")
    return 0


def check(path, hours):
    before, now = json.loads(Path(path).read_text()), reading()
    wrong = []
    since = datetime.fromisoformat(now["at"]) - datetime.fromisoformat(before["at"])
    if since < timedelta(hours=hours):
        wrong.append(f"`start` was {since.total_seconds() / 3600:.1f} hours ago, not {hours}")
    calls = Counter()  # (receiver, caller, result)
    for receiver, its_pods in now["pods"].items():
        earlier = before["pods"][receiver]
        for lost in sorted(set(earlier) - set(its_pods)):
            wrong.append(f"{receiver}: the pod {lost.split()[0]} of `start` is gone or has started again, and its count with it")
        for pod, kinds in its_pods.items():
            for kind, n in kinds.items():
                calls[receiver, *kind.split()] += n - earlier.get(pod, {}).get(kind, 0)
    for caller, receiver in PAIRS:
        n = calls.pop((receiver, caller, "ok"), 0)
        print(f"{caller} -> {receiver}: {n} ok")
        if not n:
            wrong.append(f"{caller} has not shown itself to {receiver}")
    wrong += [f"{receiver}: {n} calls of {caller} are `{result}`" + (", and the table has no such pair" if result == "ok" else "")
              for (receiver, caller, result), n in sorted(calls.items()) if n]
    for line in wrong:
        print(f"WRONG {line}")
    print(f"{len(PAIRS)} callers and receivers, {len(wrong)} wrong")
    return 1 if wrong else 0


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("what", choices=("start", "check"))
    parser.add_argument("file")
    parser.add_argument("--hours", type=float, default=24)
    args = parser.parse_args()
    sys.exit(start(args.file) if args.what == "start" else check(args.file, args.hours))
