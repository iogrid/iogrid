#!/usr/bin/env python3
"""Whether the signed package is the one that was ordered for this release.

    sealed.py <folder> <source> <the SHA-256 of iogrid-signed.pkg, from the log of the signing service>

<source> is the source of the release, at its tag. <folder> holds, as they lie in the release:

    iogrid-signed.pkg        the signed package
    iogrid-signed.json       what the signing service says of the order (its result.json)
    iogrid-signed.json.p7s   its seal: a signature of the same key that has signed the package
    iogrid-unsigned.pkg      the package that was sent
    programs.json            what the signing service said of the order for the two programs

Whoever can change a file of a release can change all of them, but he has not the key. signed.sh
has asked macOS before that the package is signed by our own account at Apple, so the certificate
in it is ours. It proves the seal, and what is sealed names this very package. The sum in the
argument comes from a log and not out of the release, so an older package of ours does not pass.
"""

import base64
import hashlib
import json
import re
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as xml
import zlib
from pathlib import Path

from order import script_of

# All that a person has written of the package, by the names that the signing service gives them.
# The places are those in installer/macos of the source.
WRITTEN = {
    "postinstall": "scripts/postinstall",
    "install.sh": "../install.sh",
    "io.iogrid.statusbar.plist": "launchagents/io.iogrid.statusbar.plist",
    "Welcome.html": "Resources/Welcome.html",
    "License.html": "Resources/License.html",
    "Conclusion.html": "Resources/Conclusion.html",
}


class Differs(Exception):
    pass


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def table_of(package):
    """The table of contents at the head of a package: as it lies there, and as XML."""
    if package[:4] != b"xar!":
        raise Differs("iogrid-signed.pkg is no package")
    head, size = int.from_bytes(package[4:6], "big"), int.from_bytes(package[8:16], "big")
    packed = package[head : head + size]
    return packed, xml.fromstring(zlib.decompress(packed))


def certificate_of(table):
    """The first one in the signature: that of the key. Behind it are Apple's own."""
    for one in table.findall("toc/signature"):
        for text in one.iter():
            if text.tag.endswith("X509Certificate"):
                return base64.b64decode(text.text)
    raise Differs("iogrid-signed.pkg has no certificate")


def check_seal(folder, certificate):
    with tempfile.TemporaryDirectory() as work:
        pem = Path(work, "certificate.pem")
        text = base64.encodebytes(certificate).decode()
        pem.write_text(f"-----BEGIN CERTIFICATE-----\n{text}-----END CERTIFICATE-----\n")
        # -noverify: whose certificate it is was asked before. The signature is checked all the same,
        # and -nointern takes no certificate that the seal brings along.
        words = ["openssl", "cms", "-verify", "-binary", "-inform", "DER", "-in", folder / "iogrid-signed.json.p7s"]
        words += ["-content", folder / "iogrid-signed.json", "-nointern", "-certfile", pem, "-noverify"]
        done = subprocess.run([*words, "-out", Path(work, "out")], capture_output=True, text=True)
    if done.returncode != 0:
        raise Differs(f"the seal does not belong to iogrid-signed.json: {done.stderr.strip()[-300:]}")


def main(folder, source, ordered):
    folder, macos = Path(folder), Path(source, "installer/macos")
    package = (folder / "iogrid-signed.pkg").read_bytes()
    if not re.fullmatch("[0-9a-f]{64}", ordered):
        raise Differs("say the SHA-256 that the log of the signing service has: 64 digits and small letters")
    if sha256(package) != ordered:
        raise Differs(f"iogrid-signed.pkg has the SHA-256 {sha256(package)}, and the log says {ordered}")
    packed, table = table_of(package)
    check_seal(folder, certificate_of(table))

    commit = subprocess.run(["git", "rev-parse", "HEAD"], cwd=macos, capture_output=True, text=True, check=True)
    files = {name: sha256((macos / path).read_bytes()) for name, path in WRITTEN.items()}
    files["Distribution.js"] = sha256(script_of(macos / "distribution.xml"))
    ours = {
        "commit": commit.stdout.strip(),
        "package_sha256": sha256((folder / "iogrid-unsigned.pkg").read_bytes()),
        "programs_sha256": sha256((folder / "programs.json").read_bytes()),
        "files": files,
        "table_sha256": sha256(packed),
    }
    told = json.loads((folder / "iogrid-signed.json").read_bytes())
    for name, value in ours.items():
        if told.get(name) != value:
            raise Differs(f"the signing service says of {name}: {told.get(name)}, and here it is {value}")
    print(f"sealed.py: signed for the commit {ours['commit']}, with the programs and texts of this release")


if __name__ == "__main__":
    try:
        main(*sys.argv[1:])
    except (Differs, OSError, ValueError, zlib.error, xml.ParseError) as why:
        sys.exit(f"sealed.py: {why}")
