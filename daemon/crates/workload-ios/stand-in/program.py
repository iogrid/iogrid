# The program of a customer in the tests, see `program`. What its image is called decides how it is:
# short    it ends by itself with the code 3
# greedy   it wants too much memory, and Linux ends it
# deaf     it does not hear that it has to end
# talks    it writes 3 MB
# It takes requests at $PORT, says what it was asked, and ends with its machine.
import http.server
import os
import signal
import sys
import threading
import time

image, machine = sys.argv[1], int(sys.argv[2])
BIG = bytes(range(251)) * 12000


def with_the_machine():
    while True:
        try:
            os.kill(machine, 0)
        except ProcessLookupError:
            os._exit(99)
        time.sleep(0.1)


threading.Thread(target=with_the_machine, daemon=True).start()
print("started, and", os.environ.get("GREETING", "nobody greets"), flush=True)
if "short" in image:
    sys.exit(3)
if "greedy" in image:
    open("greedy", "w").close()
    os.kill(os.getpid(), signal.SIGKILL)
if "deaf" in image:
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
if "talks" in image:
    sys.stdout.buffer.write(BIG)
    print("\nit has said all", flush=True)


class Answer(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def say(self, body):
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        self.say(BIG if self.path == "/big" else b"well")

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        self.say(f"{self.command} {self.path}\n".encode() + body)

    def log_message(self, *_):
        pass


class Server(http.server.ThreadingHTTPServer):
    request_queue_size = 64


Server(("127.0.0.1", int(os.environ["PORT"])), Answer).serve_forever()
