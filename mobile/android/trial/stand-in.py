"""stand-in.py <folder>: our server as a phone sees it whose free part is used up, and our page for newer versions with the files of
<folder>/latest. Only for a trial, inside the network of that phone."""
import http.server
import json
import pathlib
import ssl
import sys

folder = pathlib.Path(sys.argv[1])
FREE = 2_147_483_648


class Server(http.server.BaseHTTPRequestHandler):
    def answer(self, status, body):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.endswith("/regions"):
            return self.answer(200, (folder / "regions.json").read_bytes())
        if self.path.startswith("/latest/"):
            file = folder / "latest" / pathlib.Path(self.path).name
            return self.answer(200, file.read_bytes()) if file.is_file() else self.answer(404, b"")
        self.answer(200, json.dumps({"used_bytes": FREE, "free_bytes": FREE, "paid_until": None, "stopped": None}).encode())

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        self.answer(429, b'{"error":"quota_exceeded"}')

    def log_message(self, form, *what):
        print(form % what, flush=True)


server = http.server.ThreadingHTTPServer(("127.0.0.1", 8443), Server)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(folder / "stand-in.pem", folder / "stand-in.key")
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
