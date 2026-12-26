#!/usr/bin/env python3
"""Every workflow and every action of this repository can be read by GitHub.

GitHub reads an action only when a job comes to it. A description with ": " in it, without quotes, is no YAML:
that stood on main for hours, and only a release found it, because most jobs that use the action run on order.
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
    return None


# The check sees what it is there for, before it says that all is well.
GOOD = "name: a\ninputs:\n  x:\n    description: 'One: two'\nruns:\n  using: composite\n  steps: []\n"
for name, text, bad in (
    ("a/action.yml", GOOD, False),
    ("a/action.yml", GOOD.replace("'", ""), True),
    ("a/action.yml", GOOD.replace("runs:", "run:"), True),
    ("a/action.yml", GOOD + "name: b\n", True),
    ("w/one.yml", "jobs:\n  a:\n    runs-on: ubuntu-latest\n", False),
    ("w/one.yml", "jobs:\n  a:\n    steps: []\n", True),
):
    if bool(wrong(name, text)) != bad:
        sys.exit(f"this check is broken: {text!r} gives {wrong(name, text)!r}")

files = sorted(
    p
    for p in [*(ROOT / ".github/workflows").glob("*.y*ml"), *(ROOT / ".github").glob("actions/**/action.y*ml"), *ROOT.glob("action.y*ml")]
    if p.is_file()
)
faults = [(p.relative_to(ROOT), w) for p in files if (w := wrong(p.as_posix(), p.read_text()))]
for path, why in faults:
    print(f"::error file={path}::{path}: {why}")
if len(files) < 10:
    sys.exit(f"only {len(files)} files found, this check looks at the wrong place")
if faults:
    sys.exit(1)
print(f"GitHub can read all {len(files)} workflows and actions.")
