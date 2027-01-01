#!/usr/bin/env python3
"""What the signing service has to know of an unsigned package: from which commit it is, and the
sums of what went into it. It signs nothing else.

    order.py <commit> <package> <folder of the scripts> <folder of the pages> <distribution.xml>
        [<version> <name>=<file>...]    what the package of vpn/ has besides
"""

import hashlib
import re
import sys
import xml.etree.ElementTree as xml
from pathlib import Path


def script_of(distribution):
    """The text between <script> and </script> as XML reads it, so without the CDATA around it and
    with LF at the end of each line, and trimmed."""
    (script,) = xml.parse(distribution).getroot().iter("script")
    return script.text.strip().encode()


def main(commit, package, scripts, pages, distribution, version="", *others):
    if not re.fullmatch("[0-9a-f]{40}", commit):
        sys.exit(f"order.py: '{commit}' is no commit")
    print("commit", commit)
    if version:
        print("version", version)

    def line(name, data):
        print(hashlib.sha256(data).hexdigest(), "", name)

    line(Path(package).name, Path(package).read_bytes())
    for folder, name in ((scripts, "scripts"), (pages, "pages")):
        for file in sorted(Path(folder).iterdir()):
            line(f"{name}/{file.name}", file.read_bytes())
    if "<script>" in Path(distribution).read_text(encoding="utf-8"):  # that of vpn/ has none
        line("Distribution.js", script_of(distribution))
    for other in others:
        name, _, file = other.partition("=")
        line(name, Path(file).read_bytes())


if __name__ == "__main__":
    main(*sys.argv[1:])
