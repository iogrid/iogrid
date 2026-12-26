#!/usr/bin/env python3
"""The check of installer/macos/same.py with small programs of its own. Usage: same.py"""

import os
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

CHECK = Path(__file__).resolve().parent.parent / "macos/same.py"
ARM, INTEL = (0x100000C, 0), (0x1000007, 3)


def segment(name, start, size, section=None):
    body = struct.pack("<16sQQQQiiII", name, start, 0x4000 if size else 0, start, size, 1, 1, 1 if section else 0, 0)
    if section:
        body += struct.pack("<16s16sQQIIIIIIII", b"__text", name, start, 64, section, 2, 0, 0, 0, 0, 0, 0)
    return struct.pack("<II", 0x19, 8 + len(body)) + body


def program(cpu, text=b"\x90" * 64, links=b"names" * 5, signature=b"", pad=16):
    """One for a processor, with a signature or without."""
    first = 512
    end = first + len(text)
    tail = links
    if signature:
        tail += bytes(-(end + len(links)) % pad)
        at = end + len(tail)
        tail += signature
    commands = [segment(b"__TEXT", 0, end, first), segment(b"__LINKEDIT", end, len(tail))]
    if signature:
        commands.append(struct.pack("<4I", 0x1D, 16, at, len(signature)))
    joined = b"".join(commands)
    head = struct.pack("<8I", 0xFEEDFACF, *cpu, 2, len(commands), len(joined), 0x85, 0)
    return (head + joined).ljust(first, b"\0") + text + tail


def fat(*programs):
    offset, table, body = 4096, b"", b""
    for one in programs:
        body = body.ljust(offset - 4096, b"\0") + one
        table += struct.pack(">5I", *struct.unpack_from("<II", one, 4), offset, len(one), 12)
        offset = 4096 + (len(body) + 4095) // 4096 * 4096
    return (struct.pack(">II", 0xCAFEBABE, len(programs)) + table).ljust(4096, b"\0") + body


def lay_out(folder, iogridd, app, seal=False, info=b"<plist/>"):
    contents = folder / "iogridd.app/Contents"
    (contents / "MacOS").mkdir(parents=True)
    (folder / "iogridd").write_bytes(iogridd)
    (contents / "MacOS/iogridd-statusbar").write_bytes(app)
    (contents / "Info.plist").write_bytes(info)
    if seal:
        (contents / "_CodeSignature").mkdir()
        (contents / "_CodeSignature/CodeResources").write_bytes(b"sums")


def main():
    # As they are made: the linker signs for Apple's chip only.
    sent = fat(program(ARM, signature=b"linker"), program(INTEL))
    long = b"s" * 9000

    def signed(**change):
        return fat(program(ARM, signature=long, **change), program(INTEL, signature=long))

    good = signed()
    cases = {
        "signed": (True, good, {}),
        "another part of the code": (False, signed(text=b"\x90" * 63 + b"\xcc"), {}),
        "more in the last part": (False, signed(links=b"names" * 5 + b"!"), {}),
        "a longer gap before the signature": (False, signed(pad=64), {}),
        "something behind it": (False, good + b"!", {}),
        "something behind the signature": (False, fat(program(ARM, signature=long) + b"!", program(INTEL, signature=long)), {}),
        "something in the head": (False, good.replace(bytes(40) + b"\x90" * 64, b"!" * 40 + b"\x90" * 64, 1), {}),
        "without one processor": (False, fat(program(ARM, signature=long)), {}),
        "no program at all": (False, b"#!/bin/sh\n", {}),
        "another list of the app": (False, good, {"info": b"<plist></plist>"}),
    }
    with tempfile.TemporaryDirectory() as work:
        ours = Path(work, "sent")
        lay_out(ours, sent, sent)

        def check(what, wanted, folder):
            done = subprocess.run([sys.executable, CHECK, ours, folder], capture_output=True, text=True)
            said = done.stdout + done.stderr
            if (done.returncode == 0) != wanted or "Traceback" in said:
                sys.exit(f"FAILED: {what}: exit {done.returncode}\n{said}")

        for n, (what, (wanted, iogridd, more)) in enumerate(cases.items()):
            folder = Path(work, str(n))
            lay_out(folder, iogridd, good, seal=True, **more)
            check(what, wanted, folder)
        folder = Path(work, "0")
        (folder / "more").touch()
        check("a file more", False, folder)
        (folder / "more").unlink()
        check("without it", True, folder)
        os.replace(folder / "iogridd", Path(work, "kept"))
        check("a file less", False, folder)
        (folder / "iogridd").symlink_to(Path(work, "kept"))
        check("a link", False, folder)
    print("passed: only the programs that were sent come back, with a signature")


main()
