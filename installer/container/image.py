#!/usr/bin/env python3
"""Writes the image for Docker and Podman. build.sh calls it. The same input gives the same file.

    image.py <name> <version> <amd64|arm64> <program file> <folder with Alpine's packages> <output file>

The name says which of the two it is.
"""

import gzip
import hashlib
import io
import json
import struct
import sys
import tarfile
from pathlib import Path

ACCOUNT = 10001
# In the number of its ELF header.
PROCESSORS = {"amd64": 62, "arm64": 183}
# They come with iptables and curl for scripts that nobody here runs, and for apk.
WITHOUT = {"busybox", "busybox-binsh", "ssl_client", "alpine-keys"}
# The right to manage a network, which the program MAY have and does not get by itself (docs/adr/0034).
# struct vfs_cap_data of Linux, version 2: what it may have, low and high half, each beside what is inherited.
NET_ADMIN = 1 << 12
MAY = struct.pack("<5I", 0x02000000, NET_ADMIN, 0, 0, 0)
SECOND = 1_000_000_000
REPOSITORY = Path(__file__).resolve().parents[2]
# By the last part of the name, which is also the name of the account and of its folder.
KINDS = {
    "iogrid": {
        "title": "ioGrid",
        "program": "iogridd",
        "environment": ["IOGRID_STATE_DIR=/var/lib/iogrid", "IOGRID_CONTAINER=1"],
        "ports": {"51820/udp": {}},
        "licences": [],
    },
    "iogrid-vpn": {
        "title": "ioGrid VPN",
        "program": "iogrid-vpn",
        "environment": ["IOGRID_VPN_SOCKET=/var/lib/iogrid-vpn/iogrid-vpn.sock", "IOGRID_VPN_CONTAINER=1"],
        "ports": {},
        # Whoever gives the program to people gives them these too.
        "licences": ["vpn/THIRD_PARTY.md", "vpn/licenses/*.txt"],
    },
}


def packages(root):
    """What stays: (path, where it is) for each file, and the list of the packages without the rest."""
    files, records, folder = [], [], ""
    database = "lib/apk/db/installed"
    for record in (root / database).read_text().strip().split("\n\n"):
        lines = record.split("\n")
        name = next(line[2:] for line in lines if line.startswith("P:"))
        if name in WITHOUT:
            continue
        records.append(record)
        for line in lines:
            if line.startswith("F:"):
                folder = line[2:]
            elif line.startswith("R:"):
                path = f"{folder}/{line[2:]}"
                source = root / path
                # Without a shell no script runs.
                if source.is_symlink() or source.read_bytes()[:2] != b"#!":
                    files.append((path, source))
    there = {path for path, _ in files}
    # Links to what does not stay.
    files = [(path, it) for path, it in files if not it.is_symlink() or target(path, it) in there]
    return files, {database: ("\n\n".join(records) + "\n\n").encode()}


def target(path, link):
    parts = [] if str(link.readlink()).startswith("/") else path.split("/")[:-1]
    for part in link.readlink().parts:
        if part == "..":
            parts.pop()
        elif part != "/":
            parts.append(part)
    return "/".join(parts)


class Layer:
    def __init__(self):
        self.file = io.BytesIO()
        self.tar = tarfile.open(fileobj=self.file, mode="w", format=tarfile.PAX_FORMAT)
        self.folders = set()

    def add(self, path, kind=tarfile.REGTYPE, mode=0o644, content=b"", link="", account=0, pax=None):
        parent = path.rpartition("/")[0]
        if parent and parent not in self.folders:
            self.add(parent, tarfile.DIRTYPE, 0o755)
        if kind == tarfile.DIRTYPE:
            self.folders.add(path)
        it = tarfile.TarInfo(path)
        it.type, it.mode, it.size, it.linkname = kind, mode, len(content), link
        it.uid = it.gid = account
        it.pax_headers = pax or {}
        self.tar.addfile(it, io.BytesIO(content))

    def done(self):
        self.tar.close()
        return self.file.getvalue()


def tools(root):
    layer = Layer()
    files, written = packages(root)
    for path, source in sorted(files):
        if source.is_symlink():
            layer.add(path, tarfile.SYMTYPE, 0o777, link=str(source.readlink()))
        else:
            mode = 0o755 if source.stat().st_mode & 0o100 else 0o644
            layer.add(path, mode=mode, content=source.read_bytes())
    for path, content in written.items():
        layer.add(path, content=content)
    return layer.done()


def ours(kind, program):
    layer = Layer()
    it = KINDS[kind]
    layer.add("etc/group", content=f"root:x:0:\n{kind}:x:{ACCOUNT}:\n".encode())
    who = f"root:x:0:0:root:/:/sbin/nologin\n{kind}:x:{ACCOUNT}:{ACCOUNT}:{it['title']}:/var/lib/{kind}:/sbin/nologin\n"
    layer.add("etc/passwd", content=who.encode())
    may = {"SCHILY.xattr.security.capability": MAY.decode("ascii")}
    layer.add(f"usr/bin/{it['program']}", mode=0o755, content=program, pax=may)
    for file in sorted(file for pattern in it["licences"] for file in REPOSITORY.glob(pattern)):
        layer.add(f"usr/share/doc/{kind}/{file.relative_to(REPOSITORY / 'vpn')}", content=file.read_bytes())
    # A new volume takes its owner from here.
    layer.add(f"var/lib/{kind}", tarfile.DIRTYPE, 0o700, account=ACCOUNT)
    return layer.done()


def config(kind, version, arch, layers):
    it = KINDS[kind]
    return {
        "architecture": arch,
        "os": "linux",
        "created": "1970-01-01T00:00:00Z",
        "config": {
            "User": f"{ACCOUNT}:{ACCOUNT}",
            "Env": ["PATH=/usr/sbin:/usr/bin:/sbin:/bin", f"HOME=/var/lib/{kind}", *it["environment"]],
            "Entrypoint": [f"/usr/bin/{it['program']}"],
            "Cmd": ["container"],
            "WorkingDir": "/",
            "ExposedPorts": it["ports"],
            "StopSignal": "SIGTERM",
            "Healthcheck": {
                "Test": ["CMD", f"/usr/bin/{it['program']}", "container", "--check"],
                "Interval": 30 * SECOND,
                "Timeout": 10 * SECOND,
                "StartPeriod": 60 * SECOND,
                "Retries": 3,
            },
            "Labels": {
                "org.opencontainers.image.title": it["title"],
                "org.opencontainers.image.version": version,
                "org.opencontainers.image.url": "https://iogrid.org",
                "org.opencontainers.image.source": "https://github.com/iogrid/iogrid",
            },
        },
        "rootfs": {"type": "layers", "diff_ids": [f"sha256:{sha256(layer)}" for layer in layers]},
        "history": [
            {"created": "1970-01-01T00:00:00Z", "created_by": "Alpine's packages"},
            {"created": "1970-01-01T00:00:00Z", "created_by": f"{it['program']} {version} of the release"},
        ],
    }


def sha256(content):
    return hashlib.sha256(content).hexdigest()


def main():
    name, version, arch, program, root, output = sys.argv[1:]
    kind = name.rpartition("/")[2]
    program = Path(program).read_bytes()
    if program[:4] != b"\x7fELF" or struct.unpack_from("<H", program, 18)[0] != PROCESSORS[arch]:
        sys.exit(f"this is no program for Linux on {arch}")
    layers = [tools(Path(root)), ours(kind, program)]
    settings = json.dumps(config(kind, version, arch, layers)).encode()
    # The format of "docker save". Podman drops the health check of an image in the one of OCI.
    image = Layer()
    for layer in layers:
        image.add(f"{sha256(layer)}.tar", content=layer)
    image.add(f"{sha256(settings)}.json", content=settings)
    manifest = {
        "Config": f"{sha256(settings)}.json",
        "RepoTags": [f"{name}:latest"],
        "Layers": [f"{sha256(layer)}.tar" for layer in layers],
    }
    image.add("manifest.json", content=json.dumps([manifest]).encode())
    with open(output, "wb") as file, gzip.GzipFile("", "wb", fileobj=file, mtime=0) as packed:
        packed.write(image.done())


if __name__ == "__main__":
    main()
