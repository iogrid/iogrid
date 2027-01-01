"""windows_steps.py <installer-ci.yml> <version> <folder>: takes what the Windows jobs do out of the workflow, so that the own Windows machine does the same.
Writes <folder>/<group>-<number>.ps1, one for each step (first line: "# <job>: <step>"), and prints one line for each cargo test: <arguments of cargo> TAB <words for the test program>.
A step it does not know, or a value it does not have, ends it: then this file has to learn it."""
import pathlib
import re
import sys

import yaml

workflow, version, folder = sys.argv[1:4]
jobs = yaml.safe_load(open(workflow))["jobs"]
VALUES = {"matrix.file": "iogridd-windows-amd64.exe", "needs.version.outputs.version": version}
# The short ones first: when the machine reaches its hard end, most of it is said.
JOBS = [("2", "e2e", "install.ps1 on Windows"), ("3", "windows-package", ".msi"), ("4", "windows-updates", "a Windows computer updates itself")]
TESTS = "What only Windows can show of the job for new versions"
BUILDS = {"Build providers-svc", "Build providers-svc, and the edge in front of it", "Two versions", TESTS}


def fill(text, where):
    text = re.sub(r"\$\{\{ *([\w.]+) *\}\}", lambda m: VALUES.get(m[1], m[0]), str(text))
    if "${{" in text:
        sys.exit(f"{where}: no value for {text[text.index('${{'):][:80]}")
    return text


for group, job, title in JOBS:
    number = 0
    shell = jobs[job].get("defaults", {}).get("run", {}).get("shell")
    for step in jobs[job]["steps"]:
        if "run" not in step or step["name"] in BUILDS or step.get("if") in ("runner.os == 'Linux'", "runner.os != 'Windows'"):
            continue
        where = f"{title}: {step['name']}"
        if step.get("shell", shell) != "pwsh":
            sys.exit(f"{where}: it does not run in pwsh")
        lines = [f"# {where}", "$ErrorActionPreference = 'Stop'"]
        # Without the certificate the package is not signed, as in a pull request.
        lines += [f"$env:{k} = '{fill(v, where)}'" for k, v in step.get("env", {}).items() if "secrets." not in str(v)]
        # The last line is what GitHub adds too.
        lines += [fill(step["run"], where).rstrip(), "if (Test-Path variable:LASTEXITCODE) { exit $LASTEXITCODE }"]
        number += 1
        pathlib.Path(folder, f"{group}-{number}.ps1").write_text("\r\n".join("\n".join(lines).split("\n")) + "\r\n")
    if not number:
        sys.exit(f"{job}: no step for Windows")

(tests,) = [s for s in jobs["windows-updates"]["steps"] if s.get("name") == TESTS]
for line in tests["run"].strip().split("\n"):
    known = re.fullmatch(r"cargo test --locked((?: -p [\w-]+| --lib| --bin [\w-]+)+)((?: [\w:]+)*)", line.strip())
    if not known:
        sys.exit(f"{TESTS}: not known: {line}")
    print(known[1].strip(), known[2].strip(), sep="\t")
