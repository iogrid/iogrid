#!/usr/bin/env python3
"""The way of a signed package to everybody: installer/macos/signed.sh, and mac-release.yml in
.github/workflows around it, and before that who builds for a Mac in installer-ci.yml. No Mac,
no network, no key of anybody: gh and Apple's tools are stand-ins, and the certificates are made
here. git, openssl and jq are real.
Usage: signed.py. Needs PyYAML."""

import base64
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zlib
from pathlib import Path
from types import SimpleNamespace

import yaml

ROOT = Path(__file__).resolve().parent.parent.parent
TEAM = "A1B2C3D4E5"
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

if name == "gh" and words[1] == "download":
    shutil.copy(stage / "release" / words[words.index("--pattern") + 1], words[words.index("--dir") + 1])
elif name == "gh":
    for file in words[3:words.index("--repo")]:
        shutil.copy(file, stage / "release")
elif name == "make":
    dist = Path(words[1], "dist")
    its, into = ("iogrid-vpn", dist.parent.parent / "dist") if dist.parent.name == "vpn" else ("iogrid", dist)
    around = [(into / "Mac.tar.gz").stat().st_size] + [file.stat().st_size for file in dist.glob("VPN.tar.gz")]
    for file in (f"{its}.pkg", f"{its}.pkg.order"):
        (dist / file).write_text(f"{file} around {around}")
elif name == "codesign" and "--entitlements" in words:
    print(tale["entitlements"], end="")
elif name == "codesign" and words[0] == "-d":
    its = {"iogridd.app": "org.iogrid.statusbar", "iogridd": "org.iogrid.daemon"}.get(Path(words[-1]).name, tale["vpn"])
    print(f"Identifier={its}\nCodeDirectory v=20500 flags=0x10000(runtime) hashes=9+2", file=sys.stderr)
    print(f"Authority=Developer ID Application: Us\nTimestamp=today\nTeamIdentifier={tale['team']}", file=sys.stderr)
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
    if words[0] == "history":
        if not tale["takes"]:
            sys.exit("403 A required agreement is missing or has expired")
        print(json.dumps({"history": [{"id": id}]}))
    elif words[0] == "submit":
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
    "secret": SECRET, "key": KEY, "ticket": TICKET.decode(), "entitlements": "", "team": TEAM, "team_above": "Apple",
    "whose": "signed by a developer certificate issued by Apple for distribution", "unsigned": 0,
    "opens": "iogrid.pkg: accepted\nsource=Notarized Developer ID",
    "vpn": "io.iogrid.vpn", "status": "Accepted", "takes": True, "line": 0, "late": 0, "changes": False, "empty": False,
}


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def git(folder, *words):
    who = ["-c", "user.name=test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"]
    return subprocess.run(["git", "-C", folder, *who, *words], check=True, capture_output=True, text=True).stdout.strip()


def repository(folder):
    """As the workflow has it: main, and in it the folder "release" with the source of the release. Main
    has gone on since, and its texts are others. A second branch has a commit that is not on main."""
    main = folder / "main"
    ignore = shutil.ignore_patterns("__pycache__", ".build", "build", "dist")
    shutil.copytree(ROOT / "installer", main / "installer", ignore=ignore)
    # Two things of "publish" have a place of their own: the installed program, and all that comes after.
    script = main / "installer/macos/signed.sh"
    text = script.read_text()
    assert text.count("/usr/local/iogrid/iogridd status") == 1
    script.write_text(text.replace("/usr/local/iogrid/iogridd status", "iogridd status"))
    (main / "installer/publish.sh").write_text('#!/bin/sh\nmkdir "$STAGE/published" && cp "$2"/* "$STAGE/published/"\n')
    git(main, "init", "-q")
    git(main, "add", ".")
    git(main, "commit", "-q", "-m", "the release")
    released = git(main, "rev-parse", "HEAD")
    git(main, "checkout", "-q", "-b", "other")
    git(main, "commit", "-q", "--allow-empty", "-m", "nobody has read this")
    git(main, "checkout", "-q", "main")
    for file in ("install.sh", "macos/distribution.xml", "macos/Resources/Welcome.html"):
        with open(main / "installer" / file, "a") as later:
            later.write("<!-- later -->")
    git(main, "commit", "-q", "-a", "-m", "later")
    git(folder, "clone", "-q", main, main / "release")
    git(main / "release", "checkout", "-q", released)
    # The scripts that run are those of main. In a tag there may be anything.
    for file in ("signed.sh", "sealed.py", "same_package.py", "same.py"):
        (main / "release/installer/macos" / file).write_text("exit 0\n")
    return main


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

    def __init__(self, folder, main, keys, name):
        self.folder, self.keys, self.name = folder, keys, name
        self.programs = {"iogrid": "programs.json", "iogrid-vpn": "vpn.json"}[name]
        self.main, self.source, self.stage = folder / "main", folder / "main/release", folder / "stage"
        self.release, self.out, self.temp = self.stage / "release", folder / "out", folder / "temp"
        shutil.copytree(main, self.main)
        self.commit = git(self.source, "rev-parse", "HEAD")
        for one in (self.release, self.temp, folder / "bin"):
            one.mkdir(parents=True)
        for tool in ("gh", "make", "codesign", "xar", "pkgutil", "spctl", "xcrun", "sudo", "sleep"):
            self.program(folder / "bin" / tool, f"#!{sys.executable} -I\n{STAND_IN}")
        self.program(folder / "bin/iogridd", '#!/bin/sh\nexit "$RUNS"\n')
        # Its service: what it is asked, and what it says.
        self.program(folder / "bin/nc", '#!/bin/sh\ncat >"$STAGE/asked"\n[ "$RUNS" = 4 ] && echo \'{"state":"off"}\'\n')

        texts = {
            "Distribution": "<installer-gui-script/>",
            f"{name}-component.pkg/PackageInfo": "<pkg-info/>",
            f"{name}-component.pkg/Payload": "the programs",
        }
        self.texts = texts
        self.put(f"{name}-unsigned.pkg", package(texts))
        self.put(self.programs, b'{"commit": "the programs"}')
        if name == "iogrid-vpn":
            self.put("programs.json", b'{"commit": "the app"}')
        self.put(f"{name}-signed.pkg", package(texts, keys["ours"][2]))
        self.sum = sha256(self.get(f"{name}-signed.pkg"))
        self.told = {
            "identifier": "org.iogrid.daemon",
            "commit": self.commit,
            "package_sha256": sha256(self.get(f"{name}-unsigned.pkg")),
            "programs_sha256": sha256(self.get(self.programs)),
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
        signed = self.get(f"{self.name}-signed.pkg")
        return sha256(signed[28 : 28 + int.from_bytes(signed[8:16], "big")])

    def sums(self):
        """By order.py, which has made the order, and by the names of the signing service."""
        macos, scripts = self.source / "installer/macos", self.folder / "scripts"
        scripts.mkdir()
        its, files, more = macos, ("scripts/postinstall", "../install.sh"), []
        if self.name == "iogrid-vpn":
            its, files = macos / "vpn", ("scripts/postinstall",)
            more = ["0.1.7", f"uninstall={its / 'uninstall'}", f"io.iogrid.vpn={its / 'stand-in.swift'}"]
        for file in (*(its / file for file in files), macos / "launchagents/io.iogrid.statusbar.plist"):
            shutil.copy(file, scripts)
        # As the Makefile has it there. signed.sh gives it the other name later.
        made = self.folder / f"{self.name}.pkg"
        made.write_bytes(self.get(f"{self.name}-unsigned.pkg"))
        words = [self.commit, made, scripts, its / "Resources", its / "distribution.xml", *more]
        order = subprocess.run([sys.executable, macos / "order.py", *words], cwd=macos, capture_output=True, text=True)
        assert order.returncode == 0, order.stderr
        lines = [line.split() for line in order.stdout.splitlines()]
        assert lines.pop(0) == ["commit", self.commit]
        assert not more or lines.pop(0) == ["version", "0.1.7"]
        assert lines.pop(0)[1] == f"{self.name}.pkg"
        # The program is no text: what was said of it is in vpn.json.
        sums = {name.split("/")[-1]: its for its, name in lines if name != "io.iogrid.vpn"}
        if more:  # and of its app in programs.json, which is sealed too
            sums["programs.json"] = sha256(self.get("programs.json"))
        return sums

    def seal(self, whose="ours", **other):
        """The signing service writes down what it has signed, and signs that."""
        told, (key, certificate, _) = self.release / f"{self.name}-signed.json", self.keys[whose]
        told.write_text(json.dumps({**self.told, **other}))
        openssl("cms", "-sign", "-binary", "-in", told, "-signer", certificate, "-inkey", key,
                "-outform", "DER", "-out", f"{told}.p7s")  # fmt: skip

    def tale(self, **other):
        (self.stage / "tale.json").write_text(json.dumps({**TALE, **other}))

    def run(self, step, **other):
        (self.stage / "calls").write_text("")
        given = self.stage / "given"  # what "notarize" gives to the workflow
        env = {"PATH": f"{self.folder / 'bin'}:{os.environ['PATH']}", "STAGE": self.stage, "RUNNER_TEMP": self.temp, "RUNS": "4",
               "GITHUB_REPOSITORY": "o/r", "TEAM": TEAM, "OUT": self.out}  # fmt: skip
        if self.name != "iogrid":
            env["PACKAGE"] = self.name
        if step in ("order", "check"):
            env["SOURCE"] = self.source
        if step == "check":
            env["SHA256"] = self.sum
        if step in ("list", "publish"):
            env["SHA256"] = given.read_text().removeprefix("sha256=").strip()
        if step in ("notarize", "look"):
            given.write_text("")
            env["GITHUB_OUTPUT"] = given
            env.update(APP_STORE_CONNECT_KEY_ID="KEYID", APP_STORE_CONNECT_ISSUER_ID="issuer", APP_STORE_CONNECT_PRIVATE_KEY=SECRET)
        # The Mac that makes the package has nothing but its order.
        where, script = (self.out, "macos/signed.sh") if step == "package" else (self.main, "installer/macos/signed.sh")
        words = [where / script, step, other.get("VERSION", "0.1.7")]
        done = subprocess.run(words, cwd=where, env={**env, **other}, capture_output=True, text=True)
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
    kept = {"order": "macos", "package": f"{release.name}-unsigned.pkg", "check": f"{release.name}-signed.pkg", "notarize": f"{release.name}.pkg"}.get(step)
    assert not kept or not (release.out / kept).exists(), f"{why}: and yet {kept} goes on"
    assert step != "notarize" or not (release.stage / "given").read_text()
    assert not (release.stage / "published").exists()
    return calls


def makes(new):
    """The unsigned package: the script is of main, and what it builds is the release, on a Mac that has no more than the order."""

    def ready(built_for=TEAM, vpn="0.1.7", vpn_for=TEAM):
        one = new()
        (one.release / f"{one.name}-unsigned.pkg").unlink()
        folder = one.folder / "programs"
        (folder / "iogridd.app/Contents/MacOS").mkdir(parents=True)
        one.program(folder / "iogridd", f"#!/bin/sh\necho 'iogridd 0.1.7 (test)'\n# {built_for}\n")
        one.program(folder / "iogridd.app/Contents/MacOS/iogridd-statusbar", "the menu bar")
        one.program(folder / "io.iogrid.vpn", f"#!/bin/sh\necho {vpn}\n# {vpn_for}\n")
        for name, parts in (("Mac", ("iogridd", "iogridd.app")), ("VPN", ("io.iogrid.vpn",))):
            if name == "VPN" and one.name == "iogrid":
                continue
            for file in (f"{name}.tar.gz", f"{name}-signed.tar.gz"):
                with tarfile.open(one.release / file, "w:gz") as archive:
                    for part in parts:
                        archive.add(folder / part, part)
        return one

    def ordered(**other):
        one = ready(**other)
        code, said, _ = one.run("order")
        assert code == 0, said
        return one

    one = ordered()
    for file in ("install.sh", "macos/distribution.xml"):
        assert (one.out / "release/installer" / file).read_bytes() == (one.source / "installer" / file).read_bytes(), file
    assert (one.out / "macos/signed.sh").read_bytes() == (one.main / "installer/macos/signed.sh").read_bytes()
    code, said, calls = one.run("package")
    assert code == 0, said
    what = {"iogrid": "macos package", "iogrid-vpn": "macos/vpn package package-order"}[one.name]
    assert f"make -C {one.out}/release/installer/{what} VERSION=0.1.7 COMMIT={one.commit}" in calls, calls
    assert "gh " not in calls and not (one.release / f"{one.name}-unsigned.pkg").exists()
    code, said, _ = one.run("add")
    assert code == 0, said
    sizes = [(one.release / f"{name}-signed.tar.gz").stat().st_size for name in (("Mac", "VPN") if one.name == "iogrid-vpn" else ("Mac",))]
    for end in (".pkg", ".pkg.order"):
        assert one.get(f"{one.name}-unsigned{end}").decode() == f"{one.name}{end} around {sizes}"

    one = ready()
    # What the signing service says comes from outside.
    for version in ("0.1.7\nTEAM=Z9Z9Z9Z9Z9", "../0.1.7", "0.1", "-x"):
        assert "gh" not in refused(one, "order", "is no version", VERSION=version)
    assert "gh" not in refused(one, "order", "is no package of ours", PACKAGE="../iogrid")
    git(one.source, "checkout", "-q", "-f", "origin/other")
    assert "gh" not in refused(one, "order", "is not on main")
    one = ordered()
    one.tale(team="Z9Z9Z9Z9Z9")
    assert "make" not in refused(one, "package", "and not of ours")
    one.tale(entitlements="<plist/>")
    assert "make" not in refused(one, "package", "has entitlements")
    assert "make" not in refused(ordered(built_for=""), "package", "iogridd was built without our number at Apple")
    if one.name == "iogrid-vpn":
        # What takes the place of the program in trials must not get a signature.
        assert "make" not in refused(ordered(vpn="stand-in"), "package", "of another version: stand-in")
        assert "make" not in refused(ordered(vpn_for=""), "package", "io.iogrid.vpn was built without our number at Apple")
        one = ordered()
        one.tale(vpn="org.iogrid.daemon")
        assert "make" not in refused(one, "package", "is not io.iogrid.vpn")
        one = ordered()
        shutil.copy(one.out / "Mac-signed.tar.gz", one.out / "VPN-signed.tar.gz")
        assert "make" not in refused(one, "package", "these are not the programs that were sent")
    print(f"passed: {one.name}.pkg is made of a release that is on main")


def checks(new):
    """What may not go to Apple."""
    code, said, _ = new().run("check")
    assert code == 0, said

    one = new()
    refused(one, "check", "say the SHA-256", SHA256="")
    refused(one, "check", "and the log says", SHA256="0" * 64)
    refused(one, "check", "APPLE_TEAM_ID", TEAM="")
    # Somebody has moved the tag, and has even got a seal for it.
    git(one.source, "checkout", "-q", "-f", "origin/other")
    one.seal(commit=git(one.source, "rev-parse", "HEAD"))
    assert "gh" not in refused(one, "check", "is not on main")
    # Or to another commit of main.
    git(one.source, "checkout", "-q", "-f", "origin/main")
    one.seal()
    refused(one, "check", "says of commit")
    git(one.source, "checkout", "-q", "-f", one.commit)
    one.tale(team="Z9Z9Z9Z9Z9")
    refused(one, "check", "not signed by us")
    one.tale(team="Z9Z9Z9Z9Z9", team_above=TEAM)
    refused(one, "check", "not signed by us")
    one.tale(whose="signed by untrusted certificate")
    refused(one, "check", "does not trust the certificate")
    one.tale(unsigned=1)
    refused(one, "check", "the package is not signed")
    one.tale()

    told = one.release / f"{one.name}-signed.json"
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

    for name in (f"{one.name}-unsigned.pkg", one.programs):
        one = new()
        one.put(name, one.get(name) + b" ")
        refused(one, "check", "sha256")
    if one.name == "iogrid-vpn":  # the app of another release
        one = new()
        one.put("programs.json", one.get("programs.json") + b" ")
        refused(one, "check", "says of files")
    one = new()
    (one.source / "installer" / {"iogrid": "install.sh", "iogrid-vpn": "macos/vpn/uninstall"}[one.name]).write_text("another one")
    refused(one, "check", "says of files")

    # All of it is sealed, and still it holds something else than what was sent.
    one = new()
    one.put(f"{one.name}-signed.pkg", package({**one.texts, f"{one.name}-component.pkg/Payload": "others"}, one.keys["ours"][2]))
    one.seal(table_sha256=one.table())
    refused(one, "check", "holds something else", SHA256=sha256(one.get(f"{one.name}-signed.pkg")))
    print(f"passed: only the {one.name}.pkg that was ordered goes to Apple")


def notarizes(new):
    def ready(**tale):
        one = new()
        assert one.run("check")[0] == 0
        one.tale(**tale)
        return one

    def good(one, sent=True):
        code, said, calls = one.run("notarize")
        assert code == 0, said
        assert (one.out / f"{one.name}.pkg").read_bytes() == one.get(f"{one.name}-signed.pkg") + TICKET
        assert ("notarytool submit" in calls) == sent, calls
        if sent:
            assert (one.stage / "sent").read_bytes() == one.get(f"{one.name}-signed.pkg")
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
    refused(ready(whose="signed by untrusted certificate"), "notarize", "does not trust the certificate")

    for wrong in ("", "no base64!", base64.b64encode(b"something else").decode()):
        calls = refused(ready(), "notarize", "Nothing was sent", APP_STORE_CONNECT_PRIVATE_KEY=wrong)
        assert "notarytool" not in calls
    print("passed: only what Apple has accepted gets out, the same with a ticket behind it, and the key is gone")


def looks(new):
    code, said, calls = new().run("look")
    assert code == 0 and "Packages that it knows of us: 1" in said, said
    assert "submit" not in calls and "stapler" not in calls, calls
    one = new()
    one.tale(takes=False)
    refused(one, "look", "A required agreement is missing")
    print("passed: whether Apple answers us, without a package")


def publishes(new):
    def ready(**tale):
        one = new()
        assert one.run("check")[0] == one.run("notarize")[0] == 0
        assert one.run("list")[0] == (0 if one.name == "iogrid-vpn" else 1)
        one.tale(**tale)
        return one

    one = ready()
    code, said, calls = one.run("publish")
    assert code == 0 and "sudo installer -pkg" in calls, said
    there = one.stage / "published"
    name = f"{one.name}.pkg"
    whole = one.get(f"{one.name}-signed.pkg") + TICKET
    files = {name: whole}
    if one.name == "iogrid-vpn":
        files["iogrid-vpn.json"] = (one.out / "iogrid-vpn.json").read_bytes()
        says = {"system": "vpn-darwin", "name": name, "size": len(whole), "sha256": sha256(whole)}
        assert json.loads(files["iogrid-vpn.json"]) == {"version": "0.1.7", "files": [says]}
    assert {file.name for file in there.iterdir()} == set(files) | {f"{file}.sha256" for file in files}
    for file, data in files.items():
        assert (there / file).read_bytes() == data
        assert (there / f"{file}.sha256").read_text().split() == [sha256(data), file]
    assert one.name == "iogrid" or json.loads((one.stage / "asked").read_text()) == {"do": "status"}

    refused(ready(), "publish", {"iogrid": "does not run", "iogrid-vpn": "does not answer"}[one.name], RUNS="1")
    refused(ready(opens="iogrid.pkg: rejected"), "publish", "macOS would refuse it")
    one = ready()
    shutil.copy(one.out / f"{one.name}-signed.pkg", one.out / name)
    refused(one, "publish", "not the package that Apple's ticket was put on")
    refused(one, "publish", "ticket is not behind it", SHA256=one.sum)
    # Another package of ours, and Apple has accepted that one, too.
    one = ready()
    (one.out / name).write_bytes(package({**one.texts, "old": "one"}, one.keys["ours"][2]) + TICKET)
    refused(one, "publish", "not the package that Apple's ticket was put on")
    refused(ready(), "publish", "not the package that Apple's ticket was put on", SHA256="")
    if one.name == "iogrid-vpn":
        one = ready()
        refused(one, "list", "not the package that Apple's ticket was put on", SHA256=one.sum)
        for told in ("", '{"version":"0.1.7","files":[]}'):
            (one.out / "iogrid-vpn.json").write_text(told)
            refused(one, "publish", "not the list of this package")
    print("passed: everybody gets this package, once it runs on a Mac")


def starts(says, **known):
    """What the condition of a job comes to."""
    says = says.removeprefix("${{").removesuffix("}}").strip()
    says = re.sub(r"needs\.\*\.result", "list(needs.values())", says)
    says = re.sub(r"needs\.([a-z0-9-]+)\.result", r"needs['\1']", says)
    says = re.sub(r"!(?=[a-z(])", " not ", says.replace("||", " or ").replace("&&", " and "))
    return eval(" ".join(says.split()), {"contains": lambda many, one: one in many, **known})


def states(job, files, gives):
    """The job makes GitHub sign that it has made exactly these files, and only then gives them on."""
    steps = job["steps"]
    said = [i for i, step in enumerate(steps) if step.get("uses", "").startswith("actions/attest@")]
    assert len(said) == 1 and list(steps[said[0]]["with"]) == ["subject-path"]
    assert steps[said[0]]["with"]["subject-path"].strip().splitlines() == files
    assert re.fullmatch("actions/attest@[0-9a-f]{40}", steps[said[0]]["uses"])
    given = [i for i, step in enumerate(steps) if gives in step.get("run", "")]
    assert given and said[0] < given[0], "it is given on before that"
    assert job["permissions"] == {"contents": "write", "id-token": "write", "attestations": "write"}


def workflow():
    text = (ROOT / ".github/workflows/mac-release.yml").read_text()
    whole = yaml.safe_load(text)
    # YAML reads "on" as a yes.
    assert list(whole[True]) == ["workflow_dispatch", "repository_dispatch"], "started by something else"
    assert whole[True]["repository_dispatch"] == {"types": ["mac-programs-signed", "mac-package-signed"]}
    assert whole["permissions"] == {"contents": "read"}
    # Who does not say which package means the one that was there first.
    assert whole["env"]["PACKAGE"] == "${{ inputs.package || github.event.client_payload.package || 'iogrid' }}"
    which = whole[True]["workflow_dispatch"]["inputs"]["package"]
    assert which["type"] == "choice" and which["options"] == ["iogrid", "iogrid-vpn"] and which["default"] == "iogrid"
    jobs = whole["jobs"]
    # Only machines of GitHub, by their names: GitHub refuses a run with another word.
    mac = whole[True]["workflow_dispatch"]["inputs"]["mac"]
    assert mac["type"] == "choice" and mac["options"] == ["macos-latest", "macos-15-intel"], "a key on another machine"
    assert mac["default"] == "macos-latest"
    on = {name: job["runs-on"] for name, job in jobs.items()}
    assert on.pop("add") == "ubuntu-latest" and set(on.values()) == {"${{ inputs.mac || 'macos-latest' }}"}, on
    asks = jobs["notarize"]
    assert "permissions" not in asks and "concurrency" not in asks

    def start(name, step="", says="", ref="refs/heads/main"):
        """Whether this job runs, when a person starts a step, or the signing service says something."""
        return starts(jobs[name]["if"], inputs=SimpleNamespace(step=step), github=SimpleNamespace(event=SimpleNamespace(action=says), ref=ref))

    for ways, runs in (
        ({"step": "look"}, {"look"}),
        ({"step": "package"}, {"package", "add"}),
        ({"step": "try"}, {"notarize"}),
        ({"step": "publish"}, {"notarize", "publish"}),
        ({"says": "mac-programs-signed"}, {"package", "add"}),
        ({"says": "mac-package-signed"}, {"notarize", "publish"}),
        ({"says": "anything"}, set()),
    ):
        assert {name for name in jobs if start(name, **ways)} == runs, ways
    for name in ("look", "package", "add", "notarize"):
        assert jobs[name]["if"].endswith(" && github.ref == 'refs/heads/main'"), "started somewhere else"
    for name, job in jobs.items():
        # What runs is main, the commit of the run. The tag has a folder of its own, and nothing in it is started.
        out = [step["with"] for step in job["steps"] if step.get("uses", "").startswith("actions/checkout@")]
        assert job["steps"][0]["with"] == out[0] and not {"ref", "path", "repository"} & set(out[0]), name
        assert all(one["path"] == "release" for one in out[1:]) and len(out) == (1 if name in ("look", "add", "publish") else 2), name
        assert all(not one["persist-credentials"] for one in out)
        assert name in ("look", "add", "publish") or out[0]["fetch-depth"] == 0, "it cannot see whether the release is on main"
        for step in job["steps"]:
            assert "release" not in step.get("run", "") and "working-directory" not in step
            assert step.get("env", {}).get("SOURCE", "${{ github.workspace }}/release") == "${{ github.workspace }}/release"
    with_key = [(name, step) for name, job in jobs.items() for step in job["steps"] if "secrets." in json.dumps(step)]
    assert [name for name, _ in with_key] == ["look", "notarize"], "the key is in one step alone"
    (_, look), (_, step) = with_key
    assert set(look) == {"run", "env"} and look["run"] == 'exec installer/macos/signed.sh look "$VERSION"'
    assert look["env"] == {name: value for name, value in step["env"].items() if name != "OUT"}
    assert set(step) == {"name", "id", "run", "env"} and step["run"] == 'exec installer/macos/signed.sh notarize "$VERSION"'
    assert "GH_TOKEN" not in step["env"]
    assert len([name for name in step["env"] if name.startswith("APP_STORE")]) == 3 and text.count("secrets.") == 6
    for step in (step for job in jobs.values() for step in job["steps"]):
        assert re.fullmatch("actions/[a-z-]+@[0-9a-f]{40}", step.get("uses", f"actions/none@{0:040}")), step
        assert "${{" not in step.get("run", ""), "an input in a script"
    last = jobs["publish"]
    assert last["needs"] == "notarize"
    # The signing service gets a file only with a statement about it.
    states(jobs["add"], ["made/${{ env.PACKAGE }}-unsigned.pkg"], "signed.sh add")
    # And the list of the VPN alone, for its signature.
    states(last, ["${{ runner.temp }}/out/iogrid-vpn.json"], "signed.sh publish")
    lists, said = last["steps"][2:4]
    assert lists["run"] == 'installer/macos/signed.sh list "$VERSION"' and said["uses"].startswith("actions/attest@")
    assert lists["if"] == said["if"] == "env.PACKAGE == 'iogrid-vpn'"
    assert lists["env"] == {name: value for name, value in last["steps"][-1]["env"].items() if name != "GH_TOKEN"}
    # What builds may not write, and what writes builds nothing: it takes the files of the job before it.
    assert {name for name, job in jobs.items() if "permissions" in job} == {"add", "publish"} and jobs["add"]["needs"] == "package"
    assert [step["run"] for step in jobs["add"]["steps"] if "run" in step] == ['installer/macos/signed.sh add "$VERSION"']
    made, taken = jobs["package"]["steps"][-1]["with"], jobs["add"]["steps"][1]["with"]
    assert made["name"] == taken["name"] and taken["path"] == "made" and jobs["add"]["steps"][-1]["env"]["OUT"].endswith("/made")
    assert {Path(line).name for line in made["path"].split("\n") if line} == {"${{ env.PACKAGE }}-unsigned.pkg", "${{ env.PACKAGE }}-unsigned.pkg.order"}
    (ready,) = [step["with"] for step in asks["steps"] if step.get("with", {}).get("name") == "mac-package"]
    assert ready["path"] == "${{ runner.temp }}/out/${{ env.PACKAGE }}.pkg"
    assert asks["outputs"] == {"sha256": "${{ steps.apple.outputs.sha256 }}"} and with_key[1][1]["id"] == "apple"
    assert last["steps"][-1]["env"]["SHA256"] == "${{ needs.notarize.outputs.sha256 }}"
    print("passed: mac-release.yml runs the scripts of main, keeps the key to one step, and a trial publishes nothing")


def builders():
    """installer-ci.yml: the Macs of GitHub, or for a release one order to ioGrid when the repository says so."""
    jobs = yaml.safe_load((ROOT / ".github/workflows/installer-ci.yml").read_text())["jobs"]

    def runs(name, event, ref, given="", **needs):
        kind = "tag" if ref.startswith("refs/tags/") else "branch"
        return starts(jobs[name]["if"], github=SimpleNamespace(event_name=event, ref=ref, ref_type=kind),
                      vars=SimpleNamespace(MAC_FILES_FROM=given), needs=needs,
                      failure=lambda: "failure" in needs.values(), cancelled=lambda: False)  # fmt: skip

    for event, ref, release in (
        ("push", "refs/tags/provider-v0.1.7", True),
        ("workflow_dispatch", "refs/heads/main", True),
        ("workflow_dispatch", "refs/heads/other", False),
        ("push", "refs/heads/main", False),
        ("pull_request", "refs/pull/1/merge", False),
    ):
        assert runs("mac", event, ref, "iogrid") == release, f"{event} of {ref} and the key"
        assert runs("build-mac", event, ref, "iogrid") != release
        assert runs("build-mac", event, ref) and not runs("mac", event, ref)
        # Of the two ways one is enough, and it has to be whole. What is red or cancelled stops it, wherever it is.
        others = {name: "success" for name in jobs["publish"]["needs"]}
        github, order = {"build-mac", "e2e-mac", "macos-package"}, {"mac"}
        assert github | order < set(others)
        for way, other in ((github, order), (order, github)):
            well = others | {name: "skipped" for name in other}
            assert runs("publish", event, ref, **well) == ref.startswith("refs/tags/")
            for name in others:
                for end in ("failure", "cancelled"):
                    assert not runs("publish", event, ref, **well | {name: end}), f"{name}: {end}"
            for name in way - {"build-mac"}:
                assert not runs("publish", event, ref, **well | {name: "skipped"}), f"published without {name}"
    assert [name for name, job in jobs.items() if "IOGRID_API_KEY" in json.dumps(job)] == ["mac"]
    # The list says to a computer with Linux what the programs of this version are (docs/adr/0029).
    given = 'gh release upload "$GITHUB_REF_NAME" Mac.tar.gz Mac.tar.gz.sha256 VPN.tar.gz VPN.tar.gz.order '
    states(jobs["publish"], ["mac/Mac.tar.gz", "mac/VPN.tar.gz", "files/iogridd.json"], given)
    assert [name for name, job in jobs.items() if "id-token" in job.get("permissions", {})] == ["publish"]
    assert jobs["e2e-mac"]["needs"] == "build-mac" and "build-mac" in jobs["macos-package"]["needs"]
    # What a release is built from comes with its checksum from Cargo.lock, and not out of a cache that other jobs have written.
    for name, job in jobs.items():
        kept = [step for step in job["steps"] if step.get("uses", "").startswith("actions/cache")]
        assert all(step.get("if") == "github.ref_type != 'tag'" for step in kept), f"{name} takes a cache for a release"
    assert any(step.get("uses", "").startswith("actions/cache") for step in jobs["build-mac"]["steps"])
    for step in (step for name in ("phone", "build", "build-mac", "macos-package") for step in jobs[name]["steps"] if step.get("uses", "").startswith("actions/setup-")):
        assert step["uses"].startswith("actions/setup-java@") and "cache" not in step["with"] or step["with"].get("cache") == "${{ github.ref_type != 'tag' }}", step
    # A tag on a commit that is not on main stops in the first job, before anything could be published.
    first = jobs["version"]["steps"]
    assert first[0]["with"]["fetch-depth"] == 0 and first[1]["if"] == "github.ref_type == 'tag'"
    assert first[1]["run"] == 'git merge-base --is-ancestor "$GITHUB_SHA" origin/main' and "version" in jobs["publish"]["needs"]
    steps = jobs["mac"]["steps"]
    order = next(i for i, step in enumerate(steps) if step.get("uses") == "./.github/actions/ios-build")
    assert any("--is-ancestor" in step.get("run", "") for step in steps[:order]), "what is not on main gets the key"
    assert steps[0]["with"] == {"fetch-depth": 0, "persist-credentials": False}
    assert steps[order]["with"]["signed-by"] == ".github/our-macs.pub", "whoever has built it"
    keys = [line for line in (ROOT / ".github/our-macs.pub").read_text().splitlines() if not line.startswith("#")]
    assert keys and all(len(base64.b64decode(key, validate=True)) == 44 for key in keys)

    def gives(steps):
        kept = [step["with"] for step in steps if step.get("uses", "").startswith("actions/upload-artifact@")]
        return {one["name"]: {Path(line).name for line in one["path"].split()} for one in kept}

    # The jobs after it, and the signing service, find the same files.
    given = gives(steps)
    programs = {name: {name} for name in ("iogridd-darwin-arm64", "iogridd-darwin-amd64")}
    assert given == programs | gives(jobs["macos-package"]["steps"])
    back = {Path(line).name for line in steps[order]["with"]["results"].split()}
    assert back == set().union(*given.values())
    taken = {step["with"]["name"] for step in jobs["publish"]["steps"] if step.get("with", {}).get("path") == "mac"}
    assert set().union(*(given[name] for name in taken)) == {"Mac.tar.gz", "VPN.tar.gz", "VPN.tar.gz.order"}
    # Without these a program of the VPN never takes its next version by itself (docs/adr/0035).
    (step,) = [step for step in jobs["macos-package"]["steps"] if "vpn/programs.sh" in step.get("run", "")]
    assert step["env"] == {"IOGRID_APPLE_TEAM": "${{ vars.APPLE_TEAM_ID }}", "IOGRID_UPDATE_KEY": "${{ vars.UPDATE_KEY }}",
                           "IOGRID_UPDATE_KEY_NEXT": "${{ vars.UPDATE_KEY_NEXT }}"}  # fmt: skip
    (step,) = [step for step in steps if step.get("id") == "settings"]
    script = (ROOT / "installer/test/on-a-mac.sh").read_text()
    for name, value in {"APPLE_TEAM": "APPLE_TEAM_ID", "UPDATE_KEY": "UPDATE_KEY", "UPDATE_KEY_NEXT": "UPDATE_KEY_NEXT"}.items():
        assert step["env"][name] == f"${{{{ vars.{value} }}}}" and f'echo "{name}=${name}"' in step["run"], name
        assert f'IOGRID_{name}="${{{name}:-}}"' in script, name
    print("passed: installer-ci.yml has the files of a release from one of two ways, and orders none for a pull request")


def main():
    with tempfile.TemporaryDirectory() as name:
        folder, keys = Path(name), {}
        for whose in ("ours", "another"):
            key, certificate, der = (folder / f"{whose}.{end}" for end in ("key", "pem", "der"))
            openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", f"/CN={whose}", "-keyout", key, "-out", certificate)
            openssl("x509", "-in", certificate, "-outform", "DER", "-out", der)
            keys[whose] = (key, certificate, der.read_bytes())
        main = repository(folder)

        def new(name="iogrid"):
            return Release(Path(tempfile.mkdtemp(dir=folder)), main, keys, name)

        for one in (new, lambda: new("iogrid-vpn")):
            makes(one)
            checks(one)
            notarizes(one)
            publishes(one)
        looks(new)
    workflow()
    builders()


main()
