#!/usr/bin/env python3
"""The check of installer/macos/same_package.py, and what the signing service wants of
distribution.xml. Usage: same_package.py"""

import plistlib
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as xml
from pathlib import Path

MACOS = Path(__file__).resolve().parent.parent / "macos"
DISTRIBUTION = (MACOS / "distribution.xml").read_text()
INFO = '<?xml version="1.0"?>\n<pkg-info identifier="org.iogrid.daemon" auth="root">\n  <payload numberOfFiles="9"/>\n</pkg-info>\n'


def anew(text):
    """The way the service does it: another order of attributes, no comment, no CDATA, other space."""
    root = xml.fromstring(text)
    for one in root.iter():
        for name in reversed(list(one.attrib)):
            one.set(name, one.attrib.pop(name))
        one.text = (one.text or "").strip()
        one.tail = "\n"
    return xml.tostring(root, encoding="unicode")


def lay_out(folder, package="iogrid", distribution=DISTRIBUTION, info=INFO, **others):
    files = {
        "Distribution": distribution,
        "Resources/Welcome.html": "<p>Welcome</p>",
        f"{package}-component.pkg/PackageInfo": info,
        f"{package}-component.pkg/Payload": "packed",
        f"{package}-component.pkg/Scripts": "packed too",
    }
    files.update({name.replace("__", "/"): text for name, text in others.items()})
    for name, text in files.items():
        if text is not None:
            (folder / name).parent.mkdir(parents=True, exist_ok=True)
            (folder / name).write_text(text)


def main():
    new = {"distribution": anew(DISTRIBUTION), "info": anew(INFO)}
    assert new["distribution"] != DISTRIBUTION and "<!--" not in new["distribution"]
    cases = [
        ("the same files", {}, True),
        ("two written anew", new, True),
        ("another limit in the script", {"distribution": DISTRIBUTION.replace("memory < 8", "memory < 1")}, False),
        ("another attribute", {"distribution": DISTRIBUTION.replace('rootVolumeOnly="true"', "")}, False),
        ("one more element", {"distribution": DISTRIBUTION.replace("<choices-outline>", "<script/><choices-outline>")}, False),
        ("another right", {"info": INFO.replace('auth="root"', 'auth="none"')}, False),
        ("no XML", {"info": "pkg-info"}, False),
        ("another payload", {"iogrid-component.pkg__Payload": "packed "}, False),
        ("a page with one more space", {"Resources__Welcome.html": "<p>Welcome</p> "}, False),
        ("a file more", {"Resources__more.html": ""}, False),
        ("a file less", {"iogrid-component.pkg__Scripts": None}, False),
    ]
    for what, change, good in cases:
        with tempfile.TemporaryDirectory() as folder:
            sent, back = Path(folder, "sent"), Path(folder, "back")
            lay_out(sent)
            lay_out(back, **change)
            done = subprocess.run([sys.executable, MACOS / "same_package.py", sent, back], capture_output=True, text=True)
            said = done.stdout + done.stderr
            assert (done.returncode == 0) == good and "Traceback" not in said, f"{what}: {said}"
    for package, change, good in (("iogrid-vpn", {}, True), ("iogrid-vpn", {"iogrid-vpn-component.pkg__Payload": "others"}, False), ("iogrid", {}, False)):
        with tempfile.TemporaryDirectory() as folder:
            sent, back = Path(folder, "sent"), Path(folder, "back")
            lay_out(sent, package)
            lay_out(back, package, **new, **change)
            done = subprocess.run([sys.executable, MACOS / "same_package.py", sent, back, "iogrid-vpn"], capture_output=True, text=True)
            assert (done.returncode == 0) == good and "Traceback" not in done.stderr, f"{package}, {change}: {done}"
    print("passed: it takes what the service writes anew, and nothing else that differs, in both packages")

    root = xml.fromstring(DISTRIBUTION, xml.XMLParser(target=xml.TreeBuilder(insert_comments=True)))
    for one in root.iter():
        assert one is root or not any(child.tag is xml.Comment for child in one), f"a comment inside of {one.tag}"
    app = plistlib.loads((MACOS / "app/Contents/Info.plist").read_bytes())
    assert [one.get("min") for one in root.iter("os-version")] == [app["LSMinimumSystemVersion"]]
    assert len(root.findall("script")) == 1
    print("passed: distribution.xml is as the service takes it")


main()
