#!/usr/bin/env python3
"""The way of a signed package to everybody: installer/macos/signed.sh check, notarize and publish,
and .github/workflows/mac-release.yml around them. No Mac, no network, no key of anybody: Apple's
tools, gh and git are stand-ins, and the certificates are made here. openssl and jq are real.
Usage: signed.py. Needs PyYAML."""

import base64
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent.parent
TEAM, COMMIT = "A1B2C3D4E5", "c" * 40
TICKET = b"ticket of Apple"
KEY = "-----BEGIN PRIVATE KEY-----\nonly for this test\n-----END PRIVATE KEY-----\n"
SECRET = base64.b64encode(KEY.encode()).decode()

STAND_IN = r'''
import json, os, sys, zlib, base64, shutil
import xml.etree.ElementTree as xml
from pathlib import Path
name, words = Path(sys.argv[0]).name, sys.argv[1:]
stage = Path(os.environ["STAGE"])
tale = json.loads((stage / "tale.json").read_text())
if name == "xcrun":
    name, words = words[0], words[1:]
with open(stage / "calls", "a") as calls:
    print(name, *words, file=calls)
if "APP_STORE_CONNECT_PRIVATE_KEY" in os.environ or tale["secret"] in " ".join(os.environ.values()):
    (stage / "leak").write_text(name)
ticket = tale["ticket"].encode()

if name == "git":
    print(tale["commit"])
elif name == "gh":
    shutil.copy(stage / "release" / words[words.index("--pattern") + 1], words[words.index("--dir") + 1])
elif name == "xar":
    package = Path(words[1]).read_bytes()
    size = int.from_bytes(package[8:16], "big")
    for file in xml.fromstring(zlib.decompress(package[28:28 + size])).iter("file"):
        path = Path(words[3], file.get("name"))
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(base64.b64decode(file.text))
elif name == "pkgutil":
    print(f"   Status: {tale['whose']}\n   Certificate Chain:\n    1. Developer ID Installer: Somebody ({tale['team']})")
    print(f"    2. Developer ID Certification Authority ({tale['team_above']})")
    sys.exit(tale["unsigned"])
elif name == "spctl":
    print(tale["opens"], file=sys.stderr)
    sys.exit(0 if "accepted" in tale["opens"] else 3)
elif name == "stapler":
    file = Path(words[1])
    if words[0] == "validate":
        sys.exit(0 if file.read_bytes().endswith(ticket) else 66)
    there = stage / "there"
    left = int(there.read_text()) if there.exists() else 99
    if left > 0:
        if left < 99:
            there.write_text(str(left - 1))
        print("The staple and validate action failed! Error 65.")
        sys.exit(65)
    whole = file.read_bytes()
    file.write_bytes((b"another" + whole[7:] if tale["changes"] else whole) + (b"" if tale["empty"] else ticket))
elif name == "notarytool":
    key = Path(words[words.index("--key") + 1])
    if key.stat().st_mode & 0o777 != 0o600 or key.read_text() != tale["key"]:
        sys.exit("the key is not there, or not for us alone")
    id = "11111111-2222-3333-4444-555555555555"
    if words[0] == "submit":
        shutil.copy(words[1], stage / "sent")
        if not tale["takes"]:
            sys.exit("401 Unauthorized")
        print(json.dumps({"id": id, "message": "Successfully uploaded file"}))
    elif words[1] != id:
        sys.exit("another number")
    elif words[0] == "wait":
        if tale["status"] == "Accepted":
            (stage / "there").write_text(str(tale["late"]))
        sys.exit(tale["line"])
    elif words[0] == "info":
        print(json.dumps({"id": id, "status": tale["status"], "name": "iogrid-signed.pkg"}))
    elif words[0] == "log":
        Path(words[2]).write_text(json.dumps({"status": tale["status"], "issues": ["no time stamp"]}))
'''
TALE = {
    "secret": SECRET, "key": KEY, "ticket": TICKET.decode(), "commit": COMMIT, "team": TEAM, "team_above": "Apple",
    "whose": "signed by a developer certificate issued by Apple for distribution", "unsigned": 0,
    "opens": "iogrid.pkg: accepted\nsource=Notarized Developer ID",
    "status": "Accepted", "takes": True, "line": 0, "late": 0, "changes": False, "empty": False,
}


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def openssl(*words):
    subprocess.run(["openssl", *words], check=True, capture_output=True)


def package(files, certificate=None):
    """A package as far as sealed.py and the stand-in for xar read one: a head and a table."""
    signed = ""
    if certificate:
        texts = "".join(f"<X509Certificate>{base64.b64encode(der).decode()}</X509Certificate>" for der in (certificate, b"Apple"))
        about = f'<KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data>{texts}</X509Data></KeyInfo>'
        signed = f'<signature style="RSA">{about}</signature>'
    inside = "".join(f'<file name="{name}">{base64.b64encode(text.encode()).decode()}</file>' for name, text in files.items())
    table = f"<xar><toc>{signed}{inside}</toc></xar>".encode()
    packed = zlib.compress(table)
    head = b"xar!" + (28).to_bytes(2, "big") + (1).to_bytes(2, "big") + len(packed).to_bytes(8, "big")
    return head + len(table).to_bytes(8, "big") + bytes(4) + packed + b"and the files"


class Release:
    """What lies in a release after the signing service, and a Mac with stand-ins."""

    def __init__(self, folder, keys):
        self.folder, self.keys = folder, keys
        self.source, self.stage = folder / "source", folder / "stage"
        self.release, self.out, self.temp = self.stage / "release", folder / "out", folder / "temp"
        shutil.copytree(ROOT / "installer", self.source, ignore=shutil.ignore_patterns("__pycache__", ".build", "build", "dist"))
        for one in (self.release, self.temp, folder / "bin"):
            one.mkdir(parents=True)
        for name in ("git", "gh", "xar", "pkgutil", "spctl", "xcrun", "sudo", "sleep"):
            self.program(folder / "bin" / name, f"#!{sys.executable} -I\n{STAND_IN}")
        # Two things of "publish" have a place of their own: the installed program, and all that comes after.
        self.program(folder / "bin/iogridd", '#!/bin/sh\nexit "$RUNS"\n')
        self.program(self.source / "publish.sh", '#!/bin/sh\nmkdir "$STAGE/published" && cp "$2"/* "$STAGE/published/"\n')
        script = self.source / "macos/signed.sh"
        text = script.read_text()
        assert text.count("/usr/local/iogrid/iogridd status") == 1
        script.write_text(text.replace("/usr/local/iogrid/iogridd status", "iogridd status"))

        texts = {
            "Distribution": "<installer-gui-script/>",
            "iogrid-component.pkg/PackageInfo": "<pkg-info/>",
            "iogrid-component.pkg/Payload": "the programs",
        }
        self.texts = texts
        self.put("iogrid-unsigned.pkg", package(texts))
        self.put("programs.json", b'{"commit": "the programs"}')
        self.put("iogrid-signed.pkg", package(texts, keys["ours"][2]))
        self.sum = sha256(self.get("iogrid-signed.pkg"))
        self.told = {
            "identifier": "org.iogrid.daemon",
            "commit": COMMIT,
            "package_sha256": sha256(self.get("iogrid-unsigned.pkg")),
            "programs_sha256": sha256(self.get("programs.json")),
            "files": self.sums(),
            "table_sha256": self.table(),
            "signatures": 3,
        }
        self.seal()
        self.tale()

    @staticmethod
    def program(path, text):
        path.write_text(text)
        path.chmod(0o755)

    def put(self, name, data):
        (self.release / name).write_bytes(data)

    def get(self, name):
        return (self.release / name).read_bytes()

    def table(self):
        signed = self.get("iogrid-signed.pkg")
        return sha256(signed[28 : 28 + int.from_bytes(signed[8:16], "big")])

    def sums(self):
        """By order.py, which has made the order, and by the names of the signing service."""
        macos, scripts = self.source / "macos", self.folder / "scripts"
        scripts.mkdir()
        for file in ("scripts/postinstall", "../install.sh", "launchagents/io.iogrid.statusbar.plist"):
            shutil.copy(macos / file, scripts)
        words = [self.release / "iogrid-unsigned.pkg", scripts, macos / "Resources", macos / "distribution.xml"]
        env = {**os.environ, "GIT_DIR": str(ROOT / ".git")}
        order = subprocess.run([sys.executable, macos / "order.py", *words], cwd=ROOT, env=env, capture_output=True, text=True)
        assert order.returncode == 0, order.stderr
        lines = [line.split() for line in order.stdout.splitlines()]
        assert lines[0][0] == "commit" and lines[1][1] == "iogrid.pkg"
        return {name.split("/")[-1]: its for its, name in lines[2:]}

    def seal(self, whose="ours", **other):
        """The signing service writes down what it has signed, and signs that."""
        told, (key, certificate, _) = self.release / "iogrid-signed.json", self.keys[whose]
        told.write_text(json.dumps({**self.told, **other}))
        openssl("cms", "-sign", "-binary", "-in", told, "-signer", certificate, "-inkey", key,
                "-outform", "DER", "-out", f"{told}.p7s")  # fmt: skip

    def tale(self, **other):
        (self.stage / "tale.json").write_text(json.dumps({**TALE, **other}))

    def run(self, step, **other):
        (self.stage / "calls").write_text("")
        env = {"PATH": f"{self.folder / 'bin'}:{os.environ['PATH']}", "STAGE": self.stage, "RUNNER_TEMP": self.temp, "RUNS": "4",
               "GITHUB_REPOSITORY": "o/r", "TEAM": TEAM, "OUT": self.out}  # fmt: skip
        if step == "check":
            env["SHA256"] = self.sum
        if step == "notarize":
            env.update(APP_STORE_CONNECT_KEY_ID="KEYID", APP_STORE_CONNECT_ISSUER_ID="issuer", APP_STORE_CONNECT_PRIVATE_KEY=SECRET)
        words = [self.source / "macos/signed.sh", step, "0.1.7"]
        done = subprocess.run(words, env={**env, **other}, capture_output=True, text=True)
        said = done.stdout + done.stderr
        calls = (self.stage / "calls").read_text()
        for secret in (SECRET, KEY, KEY.splitlines()[1]):
            assert secret not in said and secret not in calls, f"{step} tells the key"
        assert not (self.stage / "leak").exists(), f"{(self.stage / 'leak').read_text()} gets the key with its settings"
        assert not list(self.temp.iterdir()), f"{step} leaves {list(self.temp.rglob('*'))}"
        assert "Traceback" not in said, said
        return done.returncode, said, calls


def refused(release, step, why, **env):
    code, said, calls = release.run(step, **env)
    assert code != 0 and why in said, f"expected {why!r}, got {code}: {said}"
    kept = {"check": "iogrid-signed.pkg", "notarize": "iogrid.pkg", "publish": ""}[step]
    assert not kept or not (release.out / kept).exists(), f"{why}: and yet {kept} goes on"
    assert not (release.stage / "published").exists()
    return calls


def checks(new):
    """What may not go to Apple."""
    code, said, _ = new().run("check")
    assert code == 0, said

    one = new()
    refused(one, "check", "say the SHA-256", SHA256="")
    refused(one, "check", "and the log says", SHA256="0" * 64)
    refused(one, "check", "APPLE_TEAM_ID", TEAM="")
    one.tale(commit="d" * 40)
    refused(one, "check", "says of commit")
    one.tale(team="Z9Z9Z9Z9Z9")
    refused(one, "check", "not signed by us")
    one.tale(team="Z9Z9Z9Z9Z9", team_above=TEAM)
    refused(one, "check", "not signed by us")
    one.tale(unsigned=1)
    refused(one, "check", "the package is not signed")
    one.tale()

    told = one.release / "iogrid-signed.json"
    told.write_text(told.read_text() + " ")
    refused(one, "check", "the seal does not belong")
    one.seal("another")
    refused(one, "check", "the seal does not belong")
    for name in ("commit", "package_sha256", "programs_sha256", "table_sha256"):
        one.seal(**{name: "0" * 64})
        refused(one, "check", f"says of {name}")
    for name in one.told["files"]:
        one.seal(files={**one.told["files"], name: "0" * 64})
        refused(one, "check", "says of files")
    one.seal(files={**one.told["files"], "more.sh": "0" * 64})
    refused(one, "check", "says of files")

    for name in ("iogrid-unsigned.pkg", "programs.json"):
        one = new()
        one.put(name, one.get(name) + b" ")
        refused(one, "check", "sha256")
    one = new()
    (one.source / "install.sh").write_text("another one")
    refused(one, "check", "says of files")

    # All of it is sealed, and still it holds something else than what was sent.
    one = new()
    one.put("iogrid-signed.pkg", package({**one.texts, "iogrid-component.pkg/Payload": "others"}, one.keys["ours"][2]))
    one.seal(table_sha256=one.table())
    refused(one, "check", "holds something else", SHA256=sha256(one.get("iogrid-signed.pkg")))
    print("passed: only the package that was ordered goes to Apple")


def notarizes(new):
    def ready(**tale):
        one = new()
        assert one.run("check")[0] == 0
        one.tale(**tale)
        return one

    def good(one, sent=True):
        code, said, calls = one.run("notarize")
        assert code == 0, said
        assert (one.out / "iogrid.pkg").read_bytes() == one.get("iogrid-signed.pkg") + TICKET
        assert ("notarytool submit" in calls) == sent, calls
        if sent:
            assert (one.stage / "sent").read_bytes() == one.get("iogrid-signed.pkg")
        return calls

    good(ready())
    good(ready(line=1))  # it has lost the line while it waited, and Apple has gone on
    calls = good(ready(late=3))
    assert [line for line in calls.splitlines() if line.startswith("sleep")] == ["sleep 10", "sleep 30", "sleep 60"], calls
    refused(ready(late=50), "notarize", "gives no ticket")

    # After a trial the same package is not sent again. Nor after a run that did not wait long enough.
    one = ready()
    good(one)
    good(one, sent=False)
    one = ready(status="In Progress")
    refused(one, "notarize", "still looking")
    (one.stage / "there").write_text("0")
    good(one, sent=False)

    for status in ("Invalid", "Rejected", "Anything", ""):
        one = ready(status=status)
        refused(one, "notarize", "Apple has not accepted it")
        assert "no time stamp" in (one.out / "notary-log.json").read_text()
        # The ticket of an older one, or none: nothing of it goes on.
        assert "stapler staple" not in refused(one, "notarize", "Apple has not accepted it").split("notarytool", 1)[1]
    refused(ready(takes=False), "notarize", "has not taken the package")

    refused(ready(changes=True), "notarize", "is another one")
    refused(ready(empty=True), "notarize", "nothing behind the package")
    refused(ready(opens="iogrid.pkg: rejected"), "notarize", "macOS would refuse it")
    refused(ready(opens="iogrid.pkg: accepted\nsource=Developer ID"), "notarize", "Apple has not accepted it")
    refused(ready(team="Z9Z9Z9Z9Z9"), "notarize", "not signed by us")

    for wrong in ("", "no base64!", base64.b64encode(b"something else").decode()):
        calls = refused(ready(), "notarize", "Nothing was sent", APP_STORE_CONNECT_PRIVATE_KEY=wrong)
        assert "notarytool" not in calls
    print("passed: only what Apple has accepted gets out, the same with a ticket behind it, and the key is gone")


def publishes(new):
    def ready(**tale):
        one = new()
        assert one.run("check")[0] == one.run("notarize")[0] == 0
        one.tale(**tale)
        return one

    one = ready()
    code, said, calls = one.run("publish")
    assert code == 0 and "sudo installer -pkg" in calls, said
    there = one.stage / "published"
    whole = one.get("iogrid-signed.pkg") + TICKET
    assert {file.name for file in there.iterdir()} == {"iogrid.pkg", "iogrid.pkg.sha256"}
    assert (there / "iogrid.pkg").read_bytes() == whole
    assert (there / "iogrid.pkg.sha256").read_text().split() == [sha256(whole), "iogrid.pkg"]

    refused(ready(), "publish", "does not run", RUNS="1")
    refused(ready(opens="iogrid.pkg: rejected"), "publish", "macOS would refuse it")
    one = ready()
    shutil.copy(one.out / "iogrid-signed.pkg", one.out / "iogrid.pkg")
    refused(one, "publish", "ticket is not behind it")
    print("passed: everybody gets this package, once it runs on a Mac")


def workflow():
    text = (ROOT / ".github/workflows/mac-release.yml").read_text()
    whole = yaml.safe_load(text)
    # YAML reads "on" as a yes.
    assert list(whole[True]) == ["workflow_dispatch"], "a run that nobody has started by hand"
    assert whole["permissions"] == {"contents": "read"}
    jobs = whole["jobs"]
    asks = jobs["notarize"]
    assert "permissions" not in asks and "concurrency" not in asks
    assert "&& (github.ref == 'refs/heads/main' || startsWith(github.ref, 'refs/tags/provider-v'))" in asks["if"]
    with_key = [(name, step) for name, job in jobs.items() for step in job["steps"] if "secrets." in json.dumps(step)]
    assert [name for name, _ in with_key] == ["notarize"], "the key is in one step alone"
    ((_, step),) = with_key
    assert set(step) == {"name", "run", "env"} and step["run"] == 'exec installer/macos/signed.sh notarize "$VERSION"'
    assert "GH_TOKEN" not in step["env"]
    assert text.count("secrets.") == len([name for name in step["env"] if name.startswith("APP_STORE")]) == 3
    for step in (step for job in jobs.values() for step in job["steps"]):
        assert re.fullmatch("actions/[a-z-]+@[0-9a-f]{40}", step.get("uses", f"actions/none@{0:040}")), step
        assert "${{" not in step.get("run", ""), "an input in a script"
    last = jobs["publish"]
    assert last["needs"] == "notarize" and last["if"] == "inputs.step == 'publish'", "a trial ends before that"
    print("passed: mac-release.yml keeps the key to one step, and a trial publishes nothing")


def main():
    with tempfile.TemporaryDirectory() as name:
        folder, keys = Path(name), {}
        for whose in ("ours", "another"):
            key, certificate, der = (folder / f"{whose}.{end}" for end in ("key", "pem", "der"))
            openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", f"/CN={whose}", "-keyout", key, "-out", certificate)
            openssl("x509", "-in", certificate, "-outform", "DER", "-out", der)
            keys[whose] = (key, certificate, der.read_bytes())

        def new():
            return Release(Path(tempfile.mkdtemp(dir=folder)), keys)

        checks(new)
        notarizes(new)
        publishes(new)
    workflow()


main()
