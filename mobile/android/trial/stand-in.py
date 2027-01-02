"""stand-in.py <folder>: our server for a phone that signs in with any address and any six digits, and gets the key in
<folder>/device.json. With the file <folder>/used its GRID is used up. Also our page for newer versions, with the files of
<folder>/latest. Only for a trial, inside the network of that phone."""
import http.server
import json
import pathlib
import ssl
import sys

folder = pathlib.Path(sys.argv[1])


class Server(http.server.BaseHTTPRequestHandler):
    def answer(self, status, body):
        body = body if isinstance(body, bytes) else json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def balance(self):
        is_used = (folder / "used").exists()
        return {"available": "0" if is_used else "1600000000", "price_per_gb": "1000000000"}

    def do_GET(self):
        if self.path.endswith("/regions"):
            return self.answer(200, (folder / "regions.json").read_bytes())
        if self.path.startswith("/latest/"):
            file = folder / "latest" / pathlib.Path(self.path).name
            return self.answer(200, file.read_bytes()) if file.is_file() else self.answer(404, b"")
        if self.path.startswith("/v1/vpn/sessions/"):
            balance = self.balance()
            return self.answer(200, {"balance": balance} | ({"ended": "balance_empty"} if balance["available"] == "0" else {}))
        if self.path == "/api/v1/vpn/balance":
            return self.answer(200, self.balance() | {"gift": "given"})
        self.answer(200, {"balance": self.balance()})

    def do_POST(self):
        asked = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
        if self.path == "/v1/auth/code":
            return self.answer(202, {})
        if self.path == "/v1/auth/code/use":
            return self.answer(200, {
                "access_token": "trial", "refresh_token": "trial", "access_token_expires_at": "2099-01-01T00:00:00Z",
                "user": {"primary_email": asked.get("email")},
            })
        if self.path == "/api/v1/vpn/devices":
            return self.answer(201, (folder / "device.json").read_bytes())
        self.answer(402, {"code": "balance_empty", "message": "Your GRID is used up.", "balance": self.balance()})

    def log_message(self, form, *what):
        print(form % what, flush=True)


server = http.server.ThreadingHTTPServer(("127.0.0.1", 8443), Server)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(folder / "stand-in.pem", folder / "stand-in.key")
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
