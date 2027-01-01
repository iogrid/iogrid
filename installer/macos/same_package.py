#!/usr/bin/env python3
"""Whether a signed package holds what was sent to be signed.

    same_package.py <folder with the package sent> <folder with the one that came back> [iogrid-vpn]

Both as "xar -xf" opens them, and no further: owners and rights are in these files too. The
signing service writes two of them anew, so that nothing hidden in them gets a signature. Of
these the elements, their order, attributes and texts count, but no comment and no space around
a text. Every other file has to be the same byte by byte. The third word is the name of the
package, when it is not iogrid.
"""

import stat
import sys
import xml.etree.ElementTree as xml
from pathlib import Path

from same import Differs, files


def meant(file):
    return [
        (one.tag, one.attrib, (one.text or "").strip(), (one.tail or "").strip(), len(one))
        for one in xml.parse(file).getroot().iter()
    ]


def main(sent, back, package="iogrid"):
    written_anew = {"Distribution", f"{package}-component.pkg/PackageInfo"}
    ours, theirs = files(sent), files(back)
    if missing := written_anew - ours.keys():
        raise Differs(f"{', '.join(sorted(missing))}: it is not in the package that was sent")
    for name in sorted(ours.keys() | theirs.keys()):
        kind = ours.get(name)
        if kind != theirs.get(name) or kind not in (stat.S_IFDIR, stat.S_IFREG):
            raise Differs(f"{name}: it is new, it is gone, or it is no file any more")
        if kind == stat.S_IFDIR:
            continue
        read = meant if name in written_anew else Path.read_bytes
        if read(Path(sent, name)) != read(Path(back, name)):
            raise Differs(f"{name}: it says something else, or is another file")
    print(f"same_package.py: the same {len(ours)} files and folders")


if __name__ == "__main__":
    try:
        main(*sys.argv[1:])
    except (Differs, xml.ParseError) as why:
        sys.exit(f"same_package.py: {why}")
