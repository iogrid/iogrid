#!/usr/bin/env python3
"""Every workflow and every action of this repository can be read by GitHub, and names what it takes from others by its commit.

GitHub reads an action only when a job comes to it. A description with ": " in it, without quotes, is no YAML:
that stood on main for hours, and only a release found it, because most jobs that use the action run on order.

An action of somebody else is named by its commit and not by "v4": whoever gets hold of its repository moves that name to
another program, and it runs in the jobs that make our releases. The name stands behind it, for people.

The same files run on a machine of our own. There a job that hangs keeps everybody else waiting, so each one says how
long it may take; two jobs of a pull request with one name are one line in its list of results; and an image from Docker Hub is one that
it refuses to give after too many times. mirror.gcr.io has the same ones, without a login.
"""

import re
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent


class Strict(yaml.SafeLoader):
    """As GitHub does it: a name that stands twice in one block is a mistake."""


def mapping(loader, node):
    seen = set()
    for key, _ in node.value:
        if key.value in seen:
            raise yaml.constructor.ConstructorError(None, None, f"{key.value!r} stands twice", key.start_mark)
        seen.add(key.value)
    return yaml.SafeLoader.construct_mapping(loader, node, deep=True)


Strict.add_constructor(yaml.resolver.BaseResolver.DEFAULT_MAPPING_TAG, mapping)


def used(part):
    """All that is taken with uses, at any depth."""
    if isinstance(part, dict):
        for key, value in part.items():
            if key == "uses" and isinstance(value, str):
                yield value
            else:
                yield from used(value)
    elif isinstance(part, list):
        for one in part:
            yield from used(one)


def from_docker_hub(image):
    """An image without a registry in front of it is one of Docker Hub."""
    first, rest, _ = image.partition("/")
    return first in ("docker.io", "index.docker.io", "registry-1.docker.io") or not rest or not re.search("[.:]", first)


def wrong_image(text):
    """The first image of a Dockerfile that comes from Docker Hub, or None."""
    stages = {"scratch"}
    for line in text.splitlines():
        if found := re.match(r"# *syntax *= *(\S+)|(?i:FROM) +(?:--platform=\S+ +)?(\S+)(?: +(?i:AS) +(\S+))?", line):
            image = found[1] or found[2]
            if image not in stages and not image.startswith("$") and from_docker_hub(image):
                return f"{image} comes from Docker Hub"
            stages.add(found[3])
    return None


def wrong(name, text):
    """What GitHub would refuse, in one line, or None."""
    try:
        whole = yaml.load(text, Loader=Strict)
    except yaml.YAMLError as error:
        return re.sub(r"\s+", " ", str(error))
    need = "runs" if name.endswith(("/action.yml", "/action.yaml")) else "jobs"
    if not isinstance(whole, dict) or not isinstance(whole.get(need), dict):
        return f"no '{need}'"
    if need == "runs":
        for part in ("inputs", "outputs"):
            for key, value in (whole.get(part) or {}).items():
                if not isinstance(value, dict) or not isinstance(value.get("description"), str):
                    return f"{part}: {key} has no description"
    else:
        for key, job in whole["jobs"].items():
            if not isinstance(job, dict) or not ("runs-on" in job or "uses" in job):
                return f"job {key} says neither runs-on nor uses"
            if "runs-on" in job and "timeout-minutes" not in job:
                return f"job {key} does not say how long it may take (timeout-minutes)"
            for service in (job.get("services") or {}).values():
                if from_docker_hub(service["image"]):
                    return f"job {key}: {service['image']} comes from Docker Hub"
    for one in used(whole):
        if not one.startswith("./") and not re.search(r"@([0-9a-f]{40}|sha256:[0-9a-f]{64})$", one):
            return f"{one} is not named by its commit"
    return None


# The check sees what it is there for, before it says that all is well.
GOOD = "name: a\ninputs:\n  x:\n    description: 'One: two'\nruns:\n  using: composite\n  steps: []\n"
JOB = "jobs:\n  a:\n    runs-on: x\n    timeout-minutes: 5\n"
for name, text, bad in (
    ("a/action.yml", GOOD, False),
    ("a/action.yml", GOOD.replace("'", ""), True),
    ("a/action.yml", GOOD.replace("runs:", "run:"), True),
    ("a/action.yml", GOOD + "name: b\n", True),
    ("w/one.yml", JOB, False),
    ("w/one.yml", "jobs:\n  a:\n    runs-on: x\n", True),
    ("w/one.yml", JOB + "    services:\n      a:\n        image: mirror.gcr.io/library/postgres:16\n", False),
    ("w/one.yml", JOB + "    services:\n      a:\n        image: postgres:16\n", True),
    ("w/one.yml", JOB + "    services:\n      a:\n        image: valkey/valkey:8.1\n", True),
    ("w/one.yml", "jobs:\n  a:\n    steps: []\n", True),
    ("w/one.yml", JOB + "    steps:\n      - uses: ./b\n      - uses: c/d@" + 40 * "a" + " # v4\n", False),
    ("w/one.yml", JOB + "    steps:\n      - uses: c/d@v4\n", True),
    ("a/action.yml", GOOD.replace("[]", "[{uses: c/d@main}]"), True),
):
    if bool(wrong(name, text)) != bad:
        sys.exit(f"this check is broken: {text!r} gives {wrong(name, text)!r}")
for text, bad in (
    ("# syntax=mirror.gcr.io/docker/dockerfile:1.7\nFROM --platform=$B gcr.io/a/b AS one\nFROM one\nFROM $X\nFROM scratch\n", False),
    ("# syntax=docker/dockerfile:1.7\nFROM gcr.io/a/b\n", True),
    ("FROM --platform=$B golang:1.26 AS one\n", True),
    ("FROM docker.io/library/golang:1.26\n", True),
):
    if bool(wrong_image(text)) != bad:
        sys.exit(f"this check is broken: {text!r} gives {wrong_image(text)!r}")

files = sorted(
    p
    for p in [*(ROOT / ".github/workflows").glob("*.y*ml"), *(ROOT / ".github").glob("actions/**/action.y*ml"), *ROOT.glob("action.y*ml")]
    if p.is_file()
)
faults = [(p.relative_to(ROOT), w) for p in files if (w := wrong(p.as_posix(), p.read_text()))]
names = {}
for path in files:
    # What cannot be read is a fault already. YAML reads the word "on" as true.
    whole = {} if any(path == ROOT / p for p, _ in faults) else yaml.safe_load(path.read_text())
    for key, job in whole.get("jobs", {}).items() if "pull_request" in whole.get(True, {}) else ():
        first = names.setdefault(job.get("name", key), path)
        if first != path:
            faults.append((path.relative_to(ROOT), f"{job.get('name', key)!r} is a job of {first.name} too"))
dockerfiles = [p for p in ROOT.rglob("*Dockerfile*") if p.is_file() and not {"node_modules", "target"} & set(p.parts)]
faults += [(p.relative_to(ROOT), w) for p in dockerfiles if (w := wrong_image(p.read_text()))]
for path, why in faults:
    print(f"::error file={path}::{path}: {why}")
if min(len(files), len(dockerfiles)) < 10:
    sys.exit(f"only {len(files)} files and {len(dockerfiles)} Dockerfiles found, this check looks at the wrong place")
if faults:
    sys.exit(1)
print(f"GitHub can read all {len(files)} workflows and actions, and each names what it takes from others by its commit.")
print(f"No image of a service and none of the {len(dockerfiles)} Dockerfiles comes from Docker Hub.")
