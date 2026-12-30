#!/usr/bin/env python3
"""releases.iogrid.org for a test: the redirects of infra/k8s/traefik/middlewares.yaml, and behind
them the files of a folder in the place of the releases of GitHub.

    repo-server.py <folder> <port>

The rules are read out of that file, so that a test fails when one of them is missing there.
"""
import http.server
import pathlib
import re
import sys

folder, port = pathlib.Path(sys.argv[1]), int(sys.argv[2])
rules = pathlib.Path(__file__).resolve().parents[2] / "infra/k8s/traefik/middlewares.yaml"
RULE = re.compile(r"regex: (\^https://releases\S+)\n\s+replacement: (\S+)")
RULES = [(re.compile(a), re.sub(r"\$\{(\d)\}", r"\\\1", b)) for a, b in RULE.findall(rules.read_text())]
GITHUB = "https://github.com/iogrid/iogrid/releases/download/provider-latest/"


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.startswith("/files/"):
            file = folder / pathlib.PurePosixPath(self.path).name
            if not file.is_file():
                return self.send_error(404)
            data = file.read_bytes()
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            return self.wfile.write(data)
        url = "https://releases.iogrid.org" + self.path
        for rule, target in RULES:
            to = rule.sub(target, url)
            if to != url and to.startswith(GITHUB):
                self.send_response(302)
                self.send_header("Location", "/files/" + to.removeprefix(GITHUB))
                self.send_header("Content-Length", "0")
                return self.end_headers()
        # As noop@internal of Traefik.
        return self.send_error(418)

    def log_message(self, *_):
        pass


http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
