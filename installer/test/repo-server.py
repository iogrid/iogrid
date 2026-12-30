#!/usr/bin/env python3
"""releases.iogrid.org for a test: the redirects of infra/k8s/traefik/middlewares.yaml, and behind
them folders in the place of the releases of GitHub.

    repo-server.py <port> <public key> <folder of a release>...

For each caller the first folder is the newest release (/latest/), until he asks for /now/<number of
another>. The rules are read out of that file, so that a test fails when one is missing there.
"""
import http.server
import pathlib
import re
import sys

port, key = int(sys.argv[1]), pathlib.Path(sys.argv[2])
folders = [pathlib.Path(folder) for folder in sys.argv[3:]]
latest = {}
versions = {}
for folder in folders:
    name = re.search(r"^Filename: v([^/]+)/", (folder / "Packages").read_text(), re.MULTILINE)[1]
    versions.setdefault(name, folder)
rules = pathlib.Path(__file__).resolve().parents[2] / "infra/k8s/traefik/middlewares.yaml"
RULE = re.compile(r"regex: (\^https://releases\S+)\n\s+replacement: (\S+)")
RULES = [(re.compile(a), re.sub(r"\$\{(\d)\}", r"\\\1", b)) for a, b in RULE.findall(rules.read_text())]
RELEASE = re.compile(r"https://github\.com/iogrid/iogrid/releases/download/provider-(latest|v[^/]+)/([^/]+)")
KEY = "https://raw.githubusercontent.com/iogrid/iogrid/main/installer/linux/iogrid.asc"


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        caller = self.client_address[0]
        if self.path.startswith("/now/"):
            latest[caller] = folders[int(self.path.removeprefix("/now/"))]
            return self.say(b"")
        if self.path == "/key":
            return self.say(key.read_bytes())
        if self.path.startswith("/files/"):
            _, _, release, name = self.path.split("/")
            folder = latest.get(caller, folders[0]) if release == "latest" else versions.get(release[1:])
            if folder is None or not (folder / name).is_file():
                return self.send_error(404)
            return self.say((folder / name).read_bytes())
        url = "https://releases.iogrid.org" + self.path
        for rule, target in RULES:
            if not rule.match(url):
                continue
            to = rule.sub(target, url)
            if to == KEY:
                return self.lead("/key")
            if found := RELEASE.fullmatch(to):
                return self.lead(f"/files/{found[1]}/{found[2]}")
        # As noop@internal of Traefik.
        return self.send_error(418)

    def say(self, data):
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def lead(self, to):
        self.send_response(302)
        self.send_header("Location", to)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def log_message(self, *_):
        pass


if __name__ == "__main__":
    http.server.ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()
