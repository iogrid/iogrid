#!/usr/bin/env python3
"""plain-tar.py <file.tar.gz> <how many>: fails when the archive has anything but so many plain files and folders.

The signing service takes nothing else. `tar -t` does not show the rest: a Mac stores a program that has holes as a
sparse file, with an entry of its own before it, and still lists it under its name (0.1.17)."""
import sys
import zlib

path, want = sys.argv[1], int(sys.argv[2])
worker = zlib.decompressobj(31)
with open(path, "rb") as f:
    data = worker.decompress(f.read())
if not worker.eof or worker.unused_data:
    sys.exit(f"{path}: not one whole gzip file")
at, seen = 0, 0
while at < len(data) and data[at:at + 512].strip(b"\0"):
    head = data[at:at + 512]
    kind, name = head[156:157].decode("latin-1"), head[:100].rstrip(b"\0").decode("latin-1")
    size = int(head[124:136].strip(b" \0") or b"0", 8)
    print(f"{kind} {size:>10} {name}")
    if kind not in ("0", "5") or head[257:263] != b"ustar\0":
        sys.exit(f"{path}: {name!r} is no plain entry (kind {kind!r}, format {head[257:265]!r})")
    seen += 1
    at += 512 + (size + 511) // 512 * 512
if data[at:].strip(b"\0"):
    sys.exit(f"{path}: something stands behind its end")
if seen != want:
    sys.exit(f"{path}: {seen} entries, want {want}")
