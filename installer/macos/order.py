#!/usr/bin/env python3
"""What the signing service has to know of an unsigned package: from which commit it is, and the
sums of what went into it. It signs nothing else.

    order.py <package> <folder of the scripts> <folder of the pages> <distribution.xml>
"""

import hashlib
import subprocess
import sys
import xml.etree.ElementTree as xml
from pathlib import Path


def script_of(distribution):
    """The text between <script> and </script> as XML reads it, so without the CDATA around it and
    with LF at the end of each line, and trimmed."""
    (script,) = xml.parse(distribution).getroot().iter("script")
    return script.text.strip().encode()


def main(package, scripts, pages, distribution):
    commit = subprocess.run(["git", "rev-parse", "HEAD"], capture_output=True, text=True, check=True).stdout
    print("commit", commit.strip())

    def line(name, data):
        print(hashlib.sha256(data).hexdigest(), "", name)

    line("iogrid.pkg", Path(package).read_bytes())
    for folder, name in ((scripts, "scripts"), (pages, "pages")):
        for file in sorted(Path(folder).iterdir()):
            line(f"{name}/{file.name}", file.read_bytes())
    line("Distribution.js", script_of(distribution))


if __name__ == "__main__":
    main(*sys.argv[1:])
