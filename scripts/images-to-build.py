#!/usr/bin/env python3
"""Which images a round on main builds: those of .github/images.yml that something changed for.

    scripts/images-to-build.py <workflow> [--all]

An image is compared with the commit that the image in its manifest on main is from, not with the merge before: a round
that was cancelled or has failed left its images unbuilt, and the next round makes up for it. What goes into an image say
its Dockerfile and `go list -deps`. Whatever is not sure is built.

Prints the images as one line of JSON, for the matrix of the workflow, and the reason for each to standard error. Needs the
whole history, a fresh origin/main, and Go where the image has a Go program. --all is for a pull request: nothing is
pushed there, and each image shows that it can be built.
"""

import json
import os
import posixpath
import re
import subprocess
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
LIST = ".github/images.yml"
# Lies beside the programs and is in no image. A new folder there is not among these, so it builds every image.
IN_NO_IMAGE = ("coordinator/charts/", "coordinator/cmd/", "coordinator/tests/", "coordinator/README.md", "coordinator/go.work")


class NotSure(Exception):
    pass


def run(*command, folder=ROOT, **settings):
    done = subprocess.run(command, cwd=folder, env=os.environ | settings, capture_output=True, text=True)
    if done.returncode:
        raise NotSure(f"{' '.join(command[:3])} failed: {' '.join(done.stderr.split())[-300:]}")
    return done.stdout


def below(path, folders):
    return any(folder in (".", path) or path.startswith(folder + "/") for folder in folders)


class Stage:
    """One FROM of a Dockerfile."""

    def __init__(self):
        self.copies = []  # (what of the repository, where to)
        self.programs = []  # (folder in the image, package)
        self.only_go = True  # nothing but `go build` reads what is copied here

    def sources(self):
        return [source for source, _ in self.copies]

    def in_repository(self, folder):
        for source, to in self.copies:
            if below(folder, [to]):
                return posixpath.normpath(posixpath.join(source, posixpath.relpath(folder, to)))
        raise NotSure(f"{folder} of the Dockerfile is not copied from the repository")


def stages_of(image):
    text = re.sub(r"^\s*#.*\n", "", (ROOT / image["dockerfile"]).read_text(), flags=re.M).replace("\\\n", " ")
    stages, folder = [], "/"
    for line in text.splitlines():
        word, _, rest = line.strip().partition(" ")
        word, rest = word.upper(), rest.strip()
        if word == "FROM":
            stages.append(Stage())
            folder = "/"
        elif word == "WORKDIR":
            folder = posixpath.join(folder, rest)
        elif word in ("COPY", "ADD") and "--from=" not in rest:
            if "<<" in rest or "[" in rest or "*" in rest or "?" in rest:
                raise NotSure(f"cannot read: {word} {rest}")
            *sources, to = [part for part in rest.split() if not part.startswith("--")]
            for source in sources:
                source = posixpath.normpath(posixpath.join(image.get("context", "."), source.lstrip("/")))
                stages[-1].copies.append((source, posixpath.normpath(posixpath.join(folder, to))))
        elif word == "RUN":
            build = re.fullmatch(r"(?:--mount=\S+\s+|[A-Z0-9_]+=\S+\s+)*go build ([^;&|]*)", rest)
            packages = [part for part in build[1].split() if part.startswith("./")] if build and "-tags" not in text else []
            stages[-1].programs += [(folder, package) for package in packages]
            stages[-1].only_go &= bool(packages)
    return [stage for stage in stages if stage.copies]


class Programs:
    """What `go build` takes for the programs of one stage."""

    def __init__(self, stage):
        self.sources = stage.sources()
        self.folders, self.embedded = set(), set()
        for folder in sorted({folder for folder, _ in stage.programs}):
            packages = [package for of, package in stage.programs if of == folder]
            told = run(
                *("go", "list", "-deps", "-f", "{{.Dir}}\t{{range .EmbedFiles}}{{.}}\t{{end}}", *packages),
                folder=ROOT / stage.in_repository(folder),
                **{"GOWORK": "off", "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": "amd64"},
            )
            for line in told.splitlines():
                package, *files = line.split("\t")
                if Path(package).is_relative_to(ROOT):
                    package = Path(package).relative_to(ROOT).as_posix()
                    self.folders.add(package)
                    self.embedded |= {posixpath.join(package, file) for file in files if file}

    def take(self, path):
        folder, name = posixpath.split(path)
        if path in self.embedded or name in ("go.mod", "go.sum"):
            return True
        if name.endswith("_test.go"):
            return False
        # Go does not look at these. One that is gone may have been embedded: not sure.
        if (name.endswith(".md") or "testdata" in folder.split("/")) and (ROOT / path).exists():
            return False
        # The package that the file is in. A program that has lost a package has another change, in what imported it.
        while below(folder, self.sources):
            if any(not file.name.endswith("_test.go") for file in (ROOT / folder).glob("*.go")):
                return folder in self.folders
            folder = posixpath.dirname(folder)
        return True


def from_commit(image):
    """The commit that the image in the manifest on main is from: the workflow says it when it writes the image there."""
    named = set()
    for manifest in filter(None, (image["manifest"], image.get("also"))):
        named |= set(re.findall(rf"^\s*image:\s+(\S+/{image['service']}[:@]\S+)$", run("git", "show", f"origin/main:{manifest}"), re.M))
    if len(named) != 1:
        raise NotSure(f"its manifests name {len(named)} images")
    ref = named.pop()
    says = f"deploy {ref} after CI "
    # Any line: a pull request that is merged as one commit has the lines of its commits below its own, or a number behind its only one.
    message = run("git", "log", "-1", "--format=%B", "--fixed-strings", f"--grep={says}", "origin/main")
    commit = re.search(re.escape(says) + r"([0-9a-f]{12,40})(?: \(#\d+\))?\s*$", message, re.M)
    if not commit:
        raise NotSure(f"no commit on main says where {ref[-12:]} is from")
    commit = run("git", "rev-parse", "--verify", f"{commit[1]}^{{commit}}").strip()
    if run("git", "merge-base", commit, "HEAD").strip() != commit:
        raise NotSure(f"its image is from {commit[:9]}, which is not before this commit")
    return commit


def reason(image, images, workflow):
    """Why this image is built, or None."""
    commit = from_commit(image)
    changed = run("git", "diff", "--name-only", "--no-renames", "-z", commit, "HEAD").split("\0")[:-1]
    stages = {other["service"]: stages_of(other) for other in images}
    in_some_image = [source for of in stages.values() for stage in of for source in stage.sources()]
    dockerfiles = {other["dockerfile"] for other in images}
    since = f"changed since {commit[:9]}"
    for path in changed:
        if path in (LIST, f".github/workflows/{workflow}.yml", "scripts/images-to-build.py", ".dockerignore", image["dockerfile"]):
            return f"{path} {since}"
        among_programs = below(path, ["coordinator"]) and not path.startswith(IN_NO_IMAGE)
        if "context" not in image and among_programs and not below(path, in_some_image):
            return f"{path} {since}, and nobody has said which image it is for"
    for stage in stages[image["service"]]:
        mine = [path for path in changed if below(path, stage.sources()) and path not in dockerfiles]
        if mine and stage.only_go:
            programs = Programs(stage)
            mine = [path for path in mine if programs.take(path)]
        if mine:
            return f"{mine[0]} {since}"
    return None


def main(workflow, everything):
    images = yaml.safe_load((ROOT / LIST).read_text())[workflow]
    for image in images:
        image.setdefault("dockerfile", f"coordinator/services/{image['service']}/Dockerfile")
    build = []
    for image in images:
        try:
            why = "all are asked for" if everything else reason(image, images, workflow)
        except NotSure as doubt:
            why = f"not sure: {doubt}"
        print(f"{image['service']}: {f'built, {why}' if why else 'as it is'}", file=sys.stderr)
        if why:
            build.append(image)
    # A pull request pushes nothing, and the machine of ours that plays its workflows (with `act`) gives them no Docker.
    if everything and os.environ.get("ACT"):
        build = []
    if not everything and build and os.environ.get("IMAGES_BUILT_AT") == "own":
        print(f"::notice::For our own machine, not built here: {' '.join(image['service'] for image in build)}", file=sys.stderr)
        build = []
    print(json.dumps(build))


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2:] == ["--all"])
