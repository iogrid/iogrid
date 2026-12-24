#!/usr/bin/env python3
"""Fails if a file of this public repository holds a detail of a person or of an
internal machine. Three kinds are looked for in every tracked text file:

  mail     a mail address, but for the published ones of iogrid.org
  home     a path in somebody's home folder: /home/<name>/, /Users/<name>/ or C:\\Users\\<name>\\
  address  a public IP address: the one of a home, a phone or a server

Allowed: example domains, the documentation ranges, private ranges, the
well-known resolvers, example.com and the accounts of build images.

What has to stay is in personal-details-exceptions.txt, by file and kind with
the number of places. A finding is printed without its value: the logs are
public too.

It cannot see:
- the name of a person: a list of names here would publish them;
- in a file with an exception, one value put in the place of another: the
  number stays the same. Read the changes of these files yourself.

usage: check-no-personal-details.py [repository]     (default: this one)
Run the tests: scripts/test-check-no-personal-details.sh
"""
import ipaddress
import os
import re
import subprocess
import sys
from collections import defaultdict
from pathlib import Path

EXCEPTIONS = "scripts/personal-details-exceptions.txt"
# Text of others, copied in or generated: authors of packages, not our people.
NOT_OURS = re.compile(r"(^|/)(vendor/.*|package-lock\.json|pnpm-lock\.yaml|Cargo\.lock|go\.(work\.)?sum)$")

IN_URL = re.compile(r"(?<=://)[^\s/@]*@")  # <user>:<password>@<host>
# A "(" behind it: this@Activity.finish() is a call.
MAIL = re.compile(r"(?<![\w./%+-])[A-Za-z0-9._%+-]+@((?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,})\b(?!\()")
MAIL_OK = re.compile(
    r"(^|\.)(iogrid\.org|example\.(com|org|net)|example|test|invalid|local|users\.noreply\.github\.com"
    r"|png|jpe?g|svg|webp|service|socket|timer)$", re.I)  # icon@2x.png, wg-quick@wg0.service
HOME = re.compile(r"(?<![\w.}])[/\\](?:home|Users)[/\\]+([A-Za-z][\w.-]*)")  # not /Users/_name: an account of macOS
HOME_OK = {"runner", "nonroot", "node", "admin", "Shared", "Public", "linuxbrew", "ubuntu", "vscode", "app",
           "me", "you", "user", "username"}
V4 = re.compile(r"(?<![\w.§])(\d{1,3}(?:\.\d{1,3}){3})(?:/(\d{1,2}))?(?![\w-]|\.\d)")
V6 = re.compile(r"(?<![\w:.])([23][0-9a-f]{3}:[0-9a-f:]+)(?:/(\d{1,3}))?(?![\w:])", re.I)
NOBODYS = {ipaddress.ip_address(a) for a in (
    "93.184.215.14", "93.184.216.34",  # example.com: for a test that needs a public address
    "1.1.1.1", "1.0.0.1", "8.8.8.8", "8.8.4.4", "9.9.9.9", "149.112.112.112",
    "2606:4700:4700::1111", "2606:4700:4700::1001", "2001:4860:4860::8888", "2001:4860:4860::8844", "2620:fe::fe")}
DOCUMENTATION = [ipaddress.ip_network(n) for n in (
    "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "2001:db8::/32", "3fff::/20")]
HINT = {
    "mail": "use an address at example.org, or read it from a setting",
    "home": "use $HOME, <checkout> or a folder of the program",
    "address": "use 192.0.2.x, 198.51.100.x, 203.0.113.x or 2001:db8::x, or a host name",
}


def is_somebodys(text, prefix):
    """Whether this is the public address of one line or machine."""
    try:
        ip = ipaddress.ip_address(text)
    except ValueError:
        return False
    if ip in NOBODYS or not ip.is_global or ip.is_multicast or any(ip in n for n in DOCUMENTATION):
        return False
    # The first and the last address of a large range stand for the range, as 128.0.0.0/1 does. A home has a /56 or /64.
    in_range, rest = (16, 0xFFFF) if ip.version == 4 else (32, 2**96 - 1)
    return not (prefix and int(prefix) <= in_range) and int(ip) & rest not in (0, rest)


def findings(line):
    for m in MAIL.finditer(IN_URL.sub("", line)):
        if not MAIL_OK.search(m.group(1)) and m.group(0) != "git@github.com":
            yield "mail"
    for m in HOME.finditer(line):
        if m.group(1) not in HOME_OK:
            yield "home"
    for pattern in (V4, V6):
        for m in pattern.finditer(line):
            # Four single digits are a section of a standard, a version or the 1.2.3.4 of an example.
            if len(m.group(1)) > 7 and is_somebodys(m.group(1), m.group(2)):
                yield "address"


def exceptions(path):
    """<file> <kind> <number of places> | <reason>"""
    allowed = {}
    for no, line in enumerate(path.read_text().splitlines() if path.exists() else [], 1):
        if not line.strip() or line.startswith("#"):
            continue
        m = re.fullmatch(r"(\S+) (mail|home|address) (\d+) \| \S.*", line)
        if not m:
            sys.exit(f"::error::{EXCEPTIONS}:{no}: want '<file> <mail|home|address> <number> | <reason>'")
        allowed[m.group(1), m.group(2)] = int(m.group(3))
    return allowed


def main():
    sys.stdout.reconfigure(errors="backslashreplace")  # a file name can be any bytes
    root = Path(sys.argv[1] if len(sys.argv) > 1 else Path(__file__).parent.parent)
    names = subprocess.run(["git", "-C", root, "ls-files", "-z"], capture_output=True, check=True).stdout
    found, read = defaultdict(list), 0
    for name in os.fsdecode(names).split("\0"):
        file = root / name
        if not name or NOT_OURS.search(name) or not file.is_file():
            continue
        data = file.read_bytes()
        if b"\0" in data:
            continue
        read += 1
        for no, line in enumerate(data.decode(errors="replace").splitlines(), 1):
            for kind in findings(line):
                found[name, kind].append(no)
    if not read:
        sys.exit(f"::error::no tracked files in {root}")

    allowed = exceptions(root / EXCEPTIONS)
    bad = 0
    for (name, kind), lines in sorted(found.items()):
        most = allowed.get((name, kind), 0)
        if len(lines) <= most:
            continue
        bad += 1
        more = f", {EXCEPTIONS} allows {most}" if most else ""
        print(f"::error file={name},line={lines[0]}::{name}: {kind} in line {', '.join(map(str, lines))}{more}: {HINT[kind]}")
    for (name, kind), most in sorted(allowed.items()):
        if len(found.get((name, kind), [])) < most:
            print(f"::notice::{EXCEPTIONS}: {name} {kind} has {len(found.get((name, kind), []))} places now, not {most}")
    if bad:
        sys.exit(1)
    print(f"No personal details in {read} files, {len(allowed)} exceptions.")


if __name__ == "__main__":
    main()
