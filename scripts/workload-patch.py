#!/usr/bin/env python3
"""Prints, as a patch, what a running workload needs to show which service it is.

usage: workload-patch.py [--back] <manifest.yaml>

From the manifest of one workload it takes the volume with the tokens and its mounts, and
the service account that these tokens are for. Nothing else: applying the whole manifest
would also bring its image, its size and its settings in place of those of the
installation. With --back the patch takes the volume and its mounts out again, and
nothing else; the account stays.

    m=infra/k8s/base/build-gateway/deployment.yaml
    scripts/workload-patch.py $m > /dev/shm/patch.yaml
    kubectl patch -f $m --patch-file /dev/shm/patch.yaml

Needs PyYAML.
"""
import argparse
import importlib.util
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("check_workload_identity", ROOT / "scripts/check-workload-identity.py")
identity = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(identity)


def patch(obj, back):
    """A strategic merge patch: Kubernetes finds a volume and a container by its name, a mount by its path."""
    pod = (identity.net.pods(obj) or {}).get("spec") or {}
    ours = {volume["name"]: volume for volume, _ in identity.tokens(pod)}
    if not ours:
        return None

    def part(whole, key):
        return {key: whole[key], "$patch": "delete"} if back else whole

    new = {} if back else {key: pod[key] for key in ("serviceAccountName", "automountServiceAccountToken") if key in pod}
    new["containers"] = [
        {"name": c["name"], "volumeMounts": mounts} for c in pod["containers"]
        if (mounts := [part(m, "mountPath") for m in c.get("volumeMounts") or () if m["name"] in ours])]
    new["volumes"] = [part(volume, "name") for volume in ours.values()]
    spec = {"template": {"spec": new}}
    return {"spec": {"jobTemplate": {"spec": spec}} if obj["kind"] == "CronJob" else spec}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--back", action="store_true")
    parser.add_argument("manifest", type=Path)
    options = parser.parse_args()
    objs = [obj for obj in yaml.safe_load_all(options.manifest.read_text()) if obj]
    if len(objs) != 1:  # `kubectl patch -f` would give the patch to each of them
        sys.exit(f"{options.manifest} has {len(objs)} objects, not one")
    it = patch(objs[0], options.back)
    if not it:
        sys.exit(f"{options.manifest}: no volume with a token for a receiver")
    print(yaml.safe_dump(it, sort_keys=False), end="")
