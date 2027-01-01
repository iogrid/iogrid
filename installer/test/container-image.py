#!/usr/bin/env python3
"""What is in the image for Docker and Podman, and what is not (docs/adr/0034). Needs neither of them.

    container-image.py <image file> <the iogridd of the release> <version> <amd64|arm64>
"""

import hashlib
import io
import json
import os
import platform
import struct
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ACCOUNT = 10001
HOME = "var/lib/iogrid"
CAPABILITY = "SCHILY.xattr.security.capability"
NET_ADMIN = 1 << 12


def check(right, what):
    if not right:
        sys.exit(f"FAIL: {what}")


def read(image):
    """Its settings, its tags and its files, the later layer over the one before."""
    with tarfile.open(image, "r:gz") as tar:
        part = {it.name: tar.extractfile(it).read() for it in tar if it.isfile()}
    (manifest,) = json.loads(part["manifest.json"])
    settings = json.loads(part[manifest["Config"]])
    check(manifest["Config"] == f"{sha256(part[manifest['Config']])}.json", "the settings have another sum")
    sums = [f"sha256:{sha256(part[name])}" for name in manifest["Layers"]]
    check(settings["rootfs"]["diff_ids"] == sums, "a layer has another sum than the settings say")
    files = {}
    for name in manifest["Layers"]:
        with tarfile.open(fileobj=io.BytesIO(part[name])) as layer:
            for it in layer:
                files[it.name] = (it, layer.extractfile(it).read() if it.isfile() else b"")
    return settings, manifest["RepoTags"], files


def sha256(content):
    return hashlib.sha256(content).hexdigest()


def look(settings, tags, files, program, version, arch):
    name = (HERE.parent / "container/name").read_text().strip()
    check(tags == [f"{name}:latest"], f"its names are {tags}")
    for file, lines in {"README.md": [f" {name}\n", f" {name}`"], "container/compose.yaml": [f" image: {name}\n"]}.items():
        text = (HERE.parent / file).read_text()
        check(all(line in text for line in lines), f"installer/{file} names another image than {name}")
    config = settings["config"]
    check(config["Labels"]["org.opencontainers.image.version"] == version, "its label names another version")
    check((settings["os"], settings["architecture"]) == ("linux", arch), "it is for another computer")
    check(config["User"] == f"{ACCOUNT}:{ACCOUNT}", f"it runs as {config['User']}")
    check(config["Entrypoint"] + config["Cmd"] == ["/usr/bin/iogridd", "container"], "it starts something else")
    check(config["Healthcheck"]["Test"] == ["CMD", "/usr/bin/iogridd", "container", "--check"], "nobody asks how it is")
    check({"IOGRID_CONTAINER=1", f"IOGRID_STATE_DIR=/{HOME}"} < set(config["Env"]), f"its environment is {config['Env']}")

    check(files["usr/bin/iogridd"][1] == program, "the program is not the one of the release")
    for path, (it, content) in files.items():
        check(it.isfile() or it.isdir() or it.issym(), f"{path} is no file")
        check(not it.mode & 0o7000, f"{path} gives the rights of somebody else")
        check(it.issym() or not it.mode & 0o022, f"others can write {path}")
        check(content[:2] != b"#!", f"{path} is a script, and there is no shell")
        check((it.uid, it.gid) == ((ACCOUNT, ACCOUNT) if path == HOME else (0, 0)), f"{path} belongs to {it.uid}:{it.gid}")
        check(it.isdir() or path.rpartition("/")[2] not in ("sh", "bash", "busybox", "apk", "su", "sudo"), f"{path} has no business here")
        if it.issym():
            to = os.path.normpath(os.path.join("/", os.path.dirname(path), it.linkname))
            check(to[1:] in files, f"{path} leads to {to}, which is not there")
    check(files[HOME][0].mode == 0o700, "others can read the state")

    # Only our program may have a right, and it has to take that itself: one that it gets by itself would stop it
    # where the right is not given.
    marked = {path: it.pax_headers[CAPABILITY] for path, (it, _) in files.items() if CAPABILITY in it.pax_headers}
    check(list(marked) == ["usr/bin/iogridd"], f"these have rights of their own: {list(marked)}")
    mark = struct.unpack("<5I", marked["usr/bin/iogridd"].encode())
    check(mark == (0x02000000, NET_ADMIN, 0, 0, 0), f"its rights are {mark}")

    # What a scanner reads is what is there.
    listed = files["lib/apk/db/installed"][1].decode()
    check("\nP:curl\n" in listed and "P:busybox" not in listed, "the list of the packages is wrong")


def run(files, arch):
    """The tools find all that they need, with nothing of this computer."""
    if platform.machine() != {"amd64": "x86_64", "arm64": "aarch64"}[arch]:
        print(f"Its tools did not run: this computer is no {arch}")
        return
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        for path, (it, content) in files.items():
            place = root / path
            place.parent.mkdir(parents=True, exist_ok=True)
            if it.isfile():
                place.write_bytes(content)
                place.chmod(0o755)
            elif it.issym() and not it.linkname.startswith("/"):
                place.symlink_to(it.linkname)
        loader = next((root / "lib").glob("ld-musl-*"))
        environment = {"XTABLES_LIBDIR": str(root / "usr/lib/xtables")}
        for tool in (
            ["usr/bin/curl", "--version"],
            ["sbin/ip", "-V"],
            ["usr/sbin/iptables", "--version"],
            ["usr/sbin/iptables", "-m", "conntrack", "-j", "MASQUERADE", "--help"],
        ):
            command = [loader, "--library-path", f"{root}/lib:{root}/usr/lib", root / tool[0], *tool[1:]]
            done = subprocess.run(command, env=environment, capture_output=True, text=True)
            said = (done.stdout + done.stderr).strip()
            check(done.returncode == 0, f"{' '.join(tool)}: {said}")
            print(f"  {' '.join(tool)}: {said.splitlines()[0]}")


def main():
    image, program, version, arch = sys.argv[1:]
    settings, tags, files = read(image)
    look(settings, tags, files, Path(program).read_bytes(), version, arch)
    run(files, arch)
    size = sum(len(content) for _, content in files.values())
    print(f"{tags[0]} with {version} for {arch}: {len(files)} files, {size // 1_000_000} MB, as it has to be")


if __name__ == "__main__":
    main()
