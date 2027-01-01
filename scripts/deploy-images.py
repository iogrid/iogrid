#!/usr/bin/env python3
"""Writes new images into their manifests below infra/, one commit for each image. The cluster follows main.

    scripts/deploy-images.py [--to-main] <service> <digest> <commit> ...
    scripts/deploy-images.py < LIST.txt       the same three words, one line for each image

The service as in .github/images.yml, the digest that our registry has of the image, and the commit that it was built
from; the last two in any order. The commits stay on the branch that is checked out here: push it and open ONE pull
request for all images of a merge.

--to-main is how the workflows that build the images at GitHub do it: they bring their commit to main themselves.
"""

import os
import re
import subprocess
import sys
import time
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
REGISTRY = "harbor.openova.io/iogrid"
BOT = {"NAME": "github-actions[bot]", "EMAIL": "41898282+github-actions[bot]@users.noreply.github.com"}


def git(*command, check=True):
    return subprocess.run(["git", *command], cwd=ROOT, check=check).returncode == 0


def asked(words):
    """(image of the list, digest, commit) for each three words. Nothing is written before all of them are right."""
    lists = yaml.safe_load((ROOT / ".github/images.yml").read_text()).values()
    images = {image["service"]: image for images in lists for image in images}
    if not words or len(words) % 3:
        sys.exit("Give three words for each image: <service> <digest> <commit>")
    found = []
    for service, *rest in zip(words[::3], words[1::3], words[2::3]):
        commit, digest = sorted(rest, key=lambda word: word.startswith("sha256:"))
        if service not in images:
            sys.exit(f"{service} is not in .github/images.yml")
        if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest) or not re.fullmatch(r"[0-9a-f]{40}", commit):
            sys.exit(f"{service}: needs a digest (sha256: and 64 characters) and a whole commit (40), not {' '.join(rest)}")
        found.append((images[service], digest, commit))
    return found


def with_image(text, service, image, now):
    """The manifest with this image. Other images in it, as of a second container, stay."""
    # Every line with it: image-roller has two containers with its image, and an annotation that tells its pods which one it is.
    line = rf"(\s(?:iogrid\.org/)?image:\s+)(?:ghcr\.io|harbor\.openova\.io)/iogrid/{re.escape(service)}[:@]\S+"
    text, lines = re.subn(line, rf"\g<1>{image}", text)
    if not lines:
        sys.exit(f"{service}: a manifest of it has no line with its image")
    # Makes new pods also where the digest is the same as before. A CronJob has none.
    return re.sub(r'(kubectl\.kubernetes\.io/restartedAt:\s+")[^"]*', rf"\g<1>{now}", text, count=1)


def to_main():
    """Another image of the same merge may push at the same moment."""
    for attempt in range(1, 9):
        if git("push", "origin", "HEAD:main", check=False):
            return
        time.sleep(attempt * 2)
        git("pull", "--rebase", "origin", "main")
    sys.exit("The commits did not reach main")


def main(words):
    at_github = words[:1] == ["--to-main"]
    if at_github:
        if os.environ.get("GITHUB_ACTIONS") != "true":
            sys.exit("--to-main is for the workflows at GitHub. Without it the commits stay on this branch, for a pull request.")
        words = words[1:]
        os.environ |= {f"GIT_{who}_{what}": value for who in ("AUTHOR", "COMMITTER") for what, value in BOT.items()}
    now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    for entry, digest, commit in asked(words or sys.stdin.read().split()):
        service, image = entry["service"], f"{REGISTRY}/{entry['service']}@{digest}"
        manifests = [name for name in (entry["manifest"], entry.get("also")) if name]
        for name in manifests:
            (ROOT / name).write_text(with_image((ROOT / name).read_text(), service, image, now))
        if git("diff", "--quiet", "--", *manifests, check=False):
            print(f"{service}: its manifest names this image already")
            continue
        # scripts/images-to-build.py and scripts/reroll-iogrid-deployments.sh read this line.
        git("commit", "--quiet", "-m", f"infra({service}): deploy {image} after CI {commit}", "--", *manifests)
        print(f"{service}: {image}")
    if at_github:
        to_main()


if __name__ == "__main__":
    main(sys.argv[1:])
