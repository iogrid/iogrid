#!/usr/bin/env python3
"""Tests of images-to-build.py, and of what comes after it: the step that writes a new image into its manifest, and the reroll.

A repository is made for it, with an origin of its own. Its Dockerfiles, manifests, list of images, workflows and scripts
are ours; only the programs in it are made up, so nothing is fetched. Needs git and Go.
"""
import importlib.util
import json
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import unittest

import yaml

ROOT = pathlib.Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("images_to_build", ROOT / "scripts/images-to-build.py")
tool = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tool)

LIST = yaml.safe_load((ROOT / tool.LIST).read_text())
SERVICES = {image["service"] for image in LIST["coordinator-ci"]}

# It has nothing of the shared packages, and its Dockerfile copies its own folder alone.
ALONE = {"image-roller"}

# What the made-up programs import. Every other program also has shared/log.
SHARED, PB = "example.org/shared", "example.org/pb"
IMPORTS = {
    "identity-svc/cmd/identity-svc": [f"{SHARED}/db", f"{PB}/people"],
    "billing-svc/cmd/billing-svc": ["example.org/billing-svc/internal/store"],
    "billing-svc/internal/store": [f"{SHARED}/db"],
    "telemetry-svc/cmd/telemetry-svc": [f"{SHARED}/mail"],  # which has shared/db
    "gateway-bff/cmd/gateway-bff": [f"{PB}/people"],
    "antiabuse-svc/cmd/antiabuse-svc": ["example.org/antiabuse-svc/internal/rules"],
    "antiabuse-svc/cmd/transparency-report": ["example.org/antiabuse-svc/internal/rules", "example.org/antiabuse-svc/internal/report"],
    "antiabuse-svc/internal/rules": [],
    "antiabuse-svc/internal/report": [],
    "build-gateway/cmd/build-gateway": [],
    "build-gateway/cmd/program-gateway": [],
}
IMPORTS |= {f"{s}/cmd/{s}": [] for s in SERVICES if s != "antiabuse-svc-transparency-report" and f"{s}/cmd/{s}" not in IMPORTS}


def package(path, imports, embeds=""):
    name = "main" if "/cmd/" in path else path.rpartition("/")[2]
    text = f"package {name}\n\nimport (\n" + "".join(f'\t_ "{i}"\n' for i in imports) + ")\n"
    if embeds:
        text = text.replace("import (\n", 'import (\n\t"embed"\n') + f"\n//go:embed {embeds}\nvar files embed.FS\n"
    return text + ("\nfunc main() {}\n" if name == "main" else "")


def programs():
    """The made-up programs, as {file: text}."""
    files = {
        "coordinator/shared/go.mod": f"module {SHARED}\n\ngo 1.21\n",
        "coordinator/shared/log/log.go": "package log\n",
        "coordinator/shared/log/log_test.go": "package log\n",
        "coordinator/shared/db/db.go": "package db\n",
        "coordinator/shared/mail/mail.go": package("shared/mail", [f"{SHARED}/db"]),
        "coordinator/shared/old/old.go": "package old\n",
        "coordinator/internal/pb/go.mod": f"module {PB}\n\ngo 1.21\n",
        "coordinator/internal/pb/people/people.pb.go": "package people\n",
        "coordinator/services/billing-svc/internal/store/migrations/0001.sql": "select 1;\n",
        "coordinator/services/billing-svc/internal/store/migrations/0002.sql": "select 2;\n",
        "coordinator/services/billing-svc/internal/store/testdata/answer.json": "{}\n",
        "coordinator/services/billing-svc/README.md": "Billing.\n",
        "coordinator/charts/iogrid/values.yaml": "a: 1\n",
        "coordinator/cmd/stub/main.go": "package main\n",
        "coordinator/tests/all_test.go": "package tests\n",
        "coordinator/go.work": "go 1.21\n",
        "demo-device/kit.sh": "true\n",
        "demo-device/go.mod": "module example.org/demo-device\n\ngo 1.21\n",
        "demo-device/main.go": "package main\n",
    }
    for path, imports in IMPORTS.items():
        service = path.partition("/")[0]
        embeds = "migrations/*.sql" if path == "billing-svc/internal/store" else ""
        files[f"coordinator/services/{path}/{path.rpartition('/')[2]}.go"] = package(path, imports if service in ALONE else [f"{SHARED}/log", *imports], embeds)
        files[f"coordinator/services/{service}/go.mod"] = f"module example.org/{service}\n\ngo 1.21\n" if service in ALONE else (
            f"module example.org/{service}\n\ngo 1.21\n\nrequire (\n\t{SHARED} v0.0.0\n\t{PB} v0.0.0\n)\n\n"
            f"replace (\n\t{SHARED} => ../../shared\n\t{PB} => ../../internal/pb\n)\n"
        )
    for website in ("web", "admin"):
        files |= {f"{website}/package.json": "{}\n", f"{website}/src/page.tsx": "export {};\n"}
    return files


def image_of(service, commit):
    """A digest as the build would give: another one for each commit."""
    digest = subprocess.run(["sha256sum"], input=f"{service} {commit}", capture_output=True, text=True, check=True).stdout[:64]
    return f"harbor.openova.io/iogrid/{service}@sha256:{digest}"


class Repository:
    def __init__(self, folder):
        self.folder, self.tree, self.clones = folder, folder / "tree", 0
        ours = [tool.LIST, "scripts/images-to-build.py", "scripts/reroll-iogrid-deployments.sh"]
        for workflow, images in LIST.items():
            ours.append(f".github/workflows/{workflow}.yml")
            for image in images:
                ours += [image["manifest"], image.get("dockerfile", f"coordinator/services/{image['service']}/Dockerfile")]
                ours += filter(None, [image.get("also")])
        for name in ours:
            (self.tree / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(ROOT / name, self.tree / name)
        for name, text in programs().items():
            self.write(name, text)
        self.git("init", "-q", "--bare", str(folder / "origin.git"), at=folder)
        self.git("init", "-q")
        self.git("remote", "add", "origin", str(folder / "origin.git"))
        self.commit("start")

    def write(self, name, text):
        (self.tree / name).parent.mkdir(parents=True, exist_ok=True)
        (self.tree / name).write_text(text)

    def git(self, *command, at=None):
        return subprocess.run(["git", *command], cwd=at or self.tree, check=True, capture_output=True, text=True).stdout.strip()

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "-m", message)
        self.git("push", "-q", "origin", "HEAD:main")
        return self.git("rev-parse", "HEAD")

    def merge(self, *names, gone=(), texts=None):
        """A merge to main that changes these files. Those that are not there are new."""
        self.git("pull", "-q", "--rebase", "origin", "main")
        for name in names:
            mark = {".go": "//", ".mod": "//", ".sql": "--", ".tsx": "//"}.get(pathlib.Path(name).suffix, "#")
            old = (self.tree / name).read_text() if (self.tree / name).exists() else "package new\n" if name.endswith(".go") else ""
            self.write(name, f"{old}{mark} changed\n")
        for name in gone:
            (self.tree / name).unlink()
        for name, change in (texts or {}).items():
            self.write(name, change((self.tree / name).read_text()))
        return self.commit("a change")

    def asked(self, workflow="coordinator-ci", *more):
        """What images-to-build.py says at this commit: the images, and its reasons."""
        self.git("fetch", "-q", "origin", "main")
        done = subprocess.run(["python3", "scripts/images-to-build.py", workflow, *more], cwd=self.tree, capture_output=True, text=True)
        assert done.returncode == 0, done.stderr
        return json.loads(done.stdout), done.stderr

    def deploy(self, workflow, image, commit=None):
        """The real step of the workflow, for an image that was built from this commit."""
        commit = commit or self.git("rev-parse", "HEAD")
        jobs = yaml.safe_load((self.tree / f".github/workflows/{workflow}.yml").read_text())["jobs"]
        (step,) = [s for job in jobs.values() for s in job["steps"] if "git push origin HEAD:main" in s.get("run", "")]
        self.clones += 1
        clone = self.folder / f"deploy-{self.clones}"
        self.git("clone", "-q", str(self.folder / "origin.git"), str(clone), at=self.folder)
        (self.folder / "step.sh").write_text(step["run"])
        settings = {
            "IMAGE": image_of(image["service"], commit), "RESTARTED_AT": "2026-12-28T00:00:00Z", "SERVICE": image["service"],
            "COMMIT_SHA": commit, "GITHUB_SHA": commit, "MANIFEST": image["manifest"], "ALSO": image.get("also", ""),
        }  # fmt: skip
        done = subprocess.run(["bash", "-eo", "pipefail", str(self.folder / "step.sh")], cwd=clone, env=os.environ | settings, capture_output=True, text=True)
        assert done.returncode == 0, done.stdout + done.stderr

    def round(self, workflow="coordinator-ci", lost=()):
        """A round on main, whose builds of `lost` fail. Gives the services that it built."""
        images, _ = self.asked(workflow)
        for image in images:
            if image["service"] not in lost:
                self.deploy(workflow, image)
        return {image["service"] for image in images} - set(lost)

    def rolls(self, live):
        """What the real reroll would change in a cluster that runs these images."""
        self.git("fetch", "-q", "origin", "main")
        (self.folder / "live").write_text("".join(f"deploy/{name} c {image}\n" for name, image in live.items()))
        kubectl = self.folder / "bin/kubectl"
        kubectl.parent.mkdir(exist_ok=True)
        kubectl.write_text(f'#!/bin/sh\ncase "$*" in *"get deploy"*) cat "{self.folder}/live" ;; esac\n')
        kubectl.chmod(0o755)
        path = f"{kubectl.parent}:{os.environ['PATH']}"
        done = subprocess.run(["bash", "scripts/reroll-iogrid-deployments.sh"], cwd=self.tree, env=os.environ | {"PATH": path, "DRY_RUN": "1"}, capture_output=True, text=True)
        assert done.returncode == 0, done.stdout + done.stderr
        return dict(re.findall(r"^ROLL  (\S+): .* -> (\S+)$", done.stdout, re.M))


class Images(unittest.TestCase):
    maxDiff = None

    def setUp(self):
        hold = tempfile.TemporaryDirectory()
        self.addCleanup(hold.cleanup)
        config = pathlib.Path(hold.name) / "gitconfig"
        config.write_text("[user]\nname = t\nemail = t@example.org\n[init]\ndefaultBranch = main\n[advice]\ndetachedHead = false\n")
        os.environ |= {"GIT_CONFIG_GLOBAL": str(config), "GIT_CONFIG_SYSTEM": "/dev/null", "GOFLAGS": "", "GOTOOLCHAIN": "local"}
        self.r = Repository(pathlib.Path(hold.name))

    def expect(self, services, workflow="coordinator-ci", because=""):
        images, said = self.r.asked(workflow)
        self.assertEqual({image["service"] for image in images}, set(services), said)
        self.assertIn(because, said)

    def test_what_a_change_builds(self):
        """Made-up changes, one after the other, each compared with the same images."""
        self.assertEqual(self.r.round(), SERVICES)
        self.assertEqual((self.r.round("web-ci"), self.r.round("admin-ci")), ({"web"}, {"admin"}))
        self.expect([])

        c, s = "coordinator", "coordinator/services"
        store = f"{s}/billing-svc/internal/store"
        every = SERVICES
        sharing = SERVICES - ALONE
        for what, names, services in (
            ("its own program", [f"{s}/vpn-svc/cmd/vpn-svc/vpn-svc.go"], ["vpn-svc"]),
            ("a new file of its own", [f"{s}/billing-svc/internal/store/new.go"], ["billing-svc"]),
            ("a file that is compiled in", [f"{store}/migrations/0003.sql"], ["billing-svc"]),
            ("one of two programs of a module", [f"{s}/antiabuse-svc/internal/report/report.go"], ["antiabuse-svc-transparency-report"]),
            ("what both have", [f"{s}/antiabuse-svc/internal/rules/rules.go"], ["antiabuse-svc", "antiabuse-svc-transparency-report"]),
            ("the second program of an image", [f"{s}/build-gateway/cmd/program-gateway/program-gateway.go"], ["build-gateway"]),
            ("the program for the machines of demos", ["demo-device/main.go"], ["build-gateway"]),
            ("its Dockerfile", [f"{s}/payout-svc/Dockerfile"], ["payout-svc"]),
            ("the Dockerfile of the other", [f"{s}/antiabuse-svc/Dockerfile.transparency"], ["antiabuse-svc-transparency-report"]),
            ("its modules", [f"{s}/vpn-gateway/go.mod"], ["vpn-gateway"]),
            ("a shared package, also through another", [f"{c}/shared/db/db.go"], ["identity-svc", "billing-svc", "telemetry-svc"]),
            ("a shared package that few have", [f"{c}/shared/mail/mail.go"], ["telemetry-svc"]),
            ("messages between services", [f"{c}/internal/pb/people/people.pb.go"], ["identity-svc", "gateway-bff"]),
            ("a shared package that all have", [f"{c}/shared/log/log.go"], sharing),
            ("the modules of the shared packages", [f"{c}/shared/go.mod"], sharing),
            ("two changes", [f"{c}/shared/mail/mail.go", "demo-device/kit.sh"], ["telemetry-svc", "build-gateway"]),
            ("a shared package that no program has", [f"{c}/shared/old/old.go"], []),
            ("tests and what they read", [f"{c}/shared/log/log_test.go", f"{store}/testdata/answer.json", f"{s}/billing-svc/README.md"], []),
            ("beside the programs", [f"{c}/charts/iogrid/values.yaml", f"{c}/cmd/stub/main.go", f"{c}/tests/all_test.go", f"{c}/go.work"], []),
            ("elsewhere", ["docs/a.md", "infra/k8s/base/new.yaml", "web/src/page.tsx", "daemon/a.rs"], []),
            ("the workflow", [".github/workflows/coordinator-ci.yml"], every),
            ("the list of images", [tool.LIST], every),
            ("what chooses the images", ["scripts/images-to-build.py"], every),
            # Nobody has said where these belong.
            ("a new folder", [f"{c}/new/new.go"], every),
            ("a new service that is not in the list", [f"{s}/new-svc/cmd/new-svc/main.go"], every),
            ("an unknown file among the shared packages", [f"{c}/shared/settings.yaml"], sharing),
            ("an unknown file of a service", [f"{s}/vpn-svc/settings.yaml"], ["vpn-svc"]),
        ):
            with self.subTest(what):
                self.r.merge(*names)
                self.expect(services)
                self.r.git("revert", "--no-edit", "HEAD")
                self.r.git("push", "-q", "origin", "HEAD:main")
        with self.subTest("a compiled-in file that is gone"):
            self.r.merge(gone=[f"{store}/migrations/0002.sql"])
            self.expect(["billing-svc"])
        with self.subTest("a package that is gone, and its import"):
            self.r.merge(gone=[f"{c}/shared/db/db.go"], texts={
                f"{c}/shared/mail/mail.go": lambda text: "package mail\n",
                f"{s}/identity-svc/cmd/identity-svc/identity-svc.go": lambda text: text.replace(f'\t_ "{SHARED}/db"\n', ""),
                f"{store}/store.go": lambda text: text.replace(f'\t_ "{SHARED}/db"\n', ""),
            })  # fmt: skip
            self.expect(sharing, because="shared/db/db.go")  # nobody can say any more who had it
            self.r.round()
        with self.subTest("the websites have not changed in all this"):
            self.expect([], "web-ci")
            self.expect([], "admin-ci")
        with self.subTest("a website, and what only tests it"):
            self.r.merge("web/src/page.tsx", "admin/README.md", "scripts/built-app.mjs", "infra/k8s/base/admin/networkpolicy.yaml")
            self.expect(["web"], "web-ci")
            self.expect(["admin"], "admin-ci")
        with self.subTest("a pull request builds all"):
            self.assertEqual({image["service"] for image in self.r.asked("coordinator-ci", "--all")[0]}, every)

    def test_the_next_round_makes_up_for_one_that_was_cancelled_or_failed(self):
        self.r.round()
        identity, vpn = (f"coordinator/services/{s}/cmd/{s}/{s}.go" for s in ("identity-svc", "vpn-svc"))
        self.r.merge(identity)  # its round is cancelled before anything is built
        self.r.merge(vpn)
        self.assertEqual(self.r.round(lost=["vpn-svc"]), {"identity-svc"})
        self.r.merge("coordinator/tests/all_test.go")
        self.expect(["vpn-svc"])
        self.assertEqual(self.r.round(), {"vpn-svc"})
        self.expect([])

    def test_what_is_not_sure_is_built(self):
        self.expect(SERVICES, because="no commit on main says where")  # images from before the first commit here
        self.r.round()
        images = {image["service"]: image for image in LIST["coordinator-ci"]}

        def pin(name, image):
            self.r.merge(texts={name: lambda text: re.sub(r"(\s+image: ).*/iogrid/\S+", rf"\g<1>{image}", text)})

        pin(images["build-gateway"]["also"], image_of("build-gateway", "another"))
        self.expect(["build-gateway"], because="its manifests name 2 images")
        pin(images["vpn-svc"]["manifest"], "harbor.openova.io/iogrid/vpn-svc:latest")
        self.expect(["build-gateway", "vpn-svc"], because="no commit on main says where")
        self.r.round()
        self.expect([])

        # From a commit that main does not have.
        self.r.git("checkout", "-q", "-b", "side")
        self.r.write("docs/side.md", "a\n")
        self.r.git("add", "docs/side.md")
        self.r.git("commit", "-q", "-m", "side")
        side = self.r.git("rev-parse", "HEAD")
        self.r.git("checkout", "-q", "-")
        self.r.deploy("coordinator-ci", images["vpn-svc"], side)
        self.expect(["vpn-svc"], because="which is not before this commit")
        self.r.deploy("coordinator-ci", images["vpn-svc"], "0123456789abcdef0123456789abcdef01234567")
        self.expect(["vpn-svc"], because="git rev-parse --verify failed")
        self.r.round()

        # A program that Go cannot read, and a Dockerfile that this script cannot.
        self.r.merge(texts={"coordinator/services/vpn-svc/go.mod": lambda text: "nothing\n"})
        self.expect(["vpn-svc"], because="go list -deps failed")
        self.r.round()
        self.r.merge(texts={"coordinator/services/vpn-svc/Dockerfile": lambda text: text + "COPY coordinator/*/go.mod /mods/\n"})
        self.expect(SERVICES, because="cannot read: COPY coordinator/*/go.mod /mods/")

    def test_a_script_in_the_build_reads_all_that_is_copied(self):
        read = {"    go build": "    cat ../../shared/old/old.go && go build"}
        self.r.merge(texts={"coordinator/services/vpn-svc/Dockerfile": lambda text: text.replace(*read.popitem())})
        self.r.round()
        self.r.merge("coordinator/shared/old/old.go")
        self.expect(["vpn-svc"])

    def test_manifests_and_reroll_after_a_round_with_few_images(self):
        first = self.r.git("rev-parse", "HEAD")
        self.r.round()
        self.r.round("web-ci")
        self.r.round("admin-ci")
        images = [image for of in LIST.values() for image in of]
        live = {image["service"]: image_of(image["service"], first) for image in images}
        live["program-gateway"] = live["build-gateway"]
        self.assertEqual(self.r.rolls(live), {})

        second = self.r.merge("demo-device/main.go", "coordinator/shared/mail/mail.go", "admin/src/page.tsx")
        self.assertEqual(self.r.round(), {"build-gateway", "telemetry-svc"})
        self.assertEqual(self.r.round("admin-ci"), {"admin"})
        new = {name: image_of(name, second) for name in ("build-gateway", "telemetry-svc", "admin")}
        self.r.git("pull", "-q", "--rebase", "origin", "main")
        for image in images:
            for manifest in filter(None, (image["manifest"], image.get("also"))):
                text = (self.r.tree / manifest).read_text()
                self.assertIn(f"image: {new.get(image['service'], live[image['service']])}\n", text, manifest)
        new["program-gateway"] = new["build-gateway"]
        self.assertEqual(self.r.rolls(live), {name: image.partition("@")[2] for name, image in new.items()})
        self.assertEqual(self.r.rolls(live | new), {})


class Workflows(unittest.TestCase):
    def test_a_change_of_an_image_starts_its_workflow(self):
        for workflow, images in LIST.items():
            # YAML reads the word "on" as true.
            paths = yaml.safe_load((ROOT / f".github/workflows/{workflow}.yml").read_text())[True]["push"]["paths"]
            needs = {tool.LIST, "scripts/images-to-build.py", f".github/workflows/{workflow}.yml"}
            for image in images:
                image = {"dockerfile": f"coordinator/services/{image['service']}/Dockerfile"} | image
                needs |= {image["dockerfile"]} | {source for stage in tool.stages_of(image) for source in stage.sources()}
            missing = {n for n in needs if n not in paths and not tool.below(n, [p.removesuffix("/**") for p in paths if p.endswith("/**")])}
            self.assertEqual(missing, set(), workflow)


if __name__ == "__main__":
    unittest.main(verbosity=2)
