#!/usr/bin/env python3
"""Tries the VPN exit of iogridd on a real Linux kernel: its firewall rules and
its tunnel device.

    sudo python3 exit-rules-net.py <test program of iogrid-routing>

daemon-other-systems.yml builds the program and runs this. It needs root, and works in
network namespaces of its own; the network and the firewall of the machine stay
as they are:

    customer --- home --- router --- web
                          (and another device of the home)

The rules are the daemon's: two tests of the program, which `cargo test` leaves
out, open the exit in `home` and do here what the daemon does. Every case says
PASS, or FAIL and why. The exit code is 1 if one has failed.
"""

import contextlib
import os
import queue
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time

TESTS = "tun_forward::imp::exit_tests::"
WEB, OUTSIDE = "93.184.216.34", "93.184.215.14"  # as in the daemon's tests
HOME, DEVICE = "192.168.1.9", "192.168.1.20"
CUSTOMER, TUNNEL = "10.66.42.3", "10.66.0.1"
TCP, UDP = socket.SOCK_STREAM, socket.SOCK_DGRAM
NAME = {TCP: "TCP", UDP: "UDP"}
OURS = range(61001, 65536)
SKIPPED = 77


def sh(line, may_fail=False):
    done = subprocess.run(line.split(), capture_output=True, text=True)
    if done.returncode and not may_fail:
        raise RuntimeError(f"{line}: {done.stderr.strip() or done.stdout.strip()}")
    return done.stdout


def check(what, got, wanted):
    if got != wanted:
        raise AssertionError(f"{what}: {got!r} instead of {wanted!r}")


def socket_in(namespace, kind, address):
    """A socket belongs to the namespace of the thread that makes it."""
    with open(f"/run/netns/{namespace}") as entry:
        os.setns(entry.fileno(), os.CLONE_NEWNET)
    s = socket.socket(socket.AF_INET, kind)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(address)
    return s


class Service:
    """Answers with its name, and notes who has asked."""

    def __init__(self, name, namespace, address, tcp=(), udp=()):
        self.name, self.seen, self.udp = name.encode(), [], {}
        for port in tcp:
            s = socket_in(namespace, TCP, (address, port))
            s.listen()
            threading.Thread(target=self.accept, args=(s,), daemon=True).start()
        for port in udp:
            s = self.udp[port] = socket_in(namespace, UDP, (address, port))
            threading.Thread(target=self.receive, args=(s,), daemon=True).start()

    def accept(self, s):
        while True:
            connection, peer = s.accept()
            self.seen.append(peer)
            with connection, contextlib.suppress(OSError):
                connection.sendall(self.name)

    def receive(self, s):
        while True:
            _, peer = s.recvfrom(2000)
            self.seen.append(peer)
            s.sendto(self.name, peer)


def ask(kind, port, to=WEB, source=0, by=("customer", CUSTOMER)):
    """Whose answer comes, if one comes."""
    with socket_in(by[0], kind, (by[1], source)) as s:
        s.settimeout(2)
        try:
            s.connect((to, port))
            if kind == UDP:
                s.send(b"question")
            answer = s.recv(100).decode()
            if kind == TCP:
                s.recv(100)  # the other side closes first, and this port is free again
            return answer
        except OSError:
            return None


class Exit:
    """A test of the program, in the namespace of the home."""

    def __init__(self, program, test, path, last):
        self.lines, self.last = queue.Queue(), last
        self.process = subprocess.Popen(
            ["ip", "netns", "exec", "home", "env", f"PATH={path}", program]
            + ["--ignored", "--exact", TESTS + test, "--nocapture", "--test-threads=1"],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        )
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        for line in self.process.stdout:
            self.last.append(line)
            if "exit: " in line:
                self.lines.put(line.split("exit: ", 1)[1].strip())
        self.lines.put(None)

    def says(self):
        said = self.lines.get(timeout=120)
        if said is None:
            raise RuntimeError("the program has ended: " + "".join(self.last[-15:]))
        return said

    def do(self, command):
        self.process.stdin.write(command + "\n")
        self.process.stdin.flush()
        return self.says()

    def ended(self):
        if self.process.wait(timeout=60):
            raise AssertionError("the test failed: " + "".join(self.last[-15:]))


def build_network():
    sh("mount -t tmpfs tmpfs /run")
    for namespace in ("customer", "home", "router", "web"):
        sh(f"ip netns add {namespace}")
        sh(f"ip -n {namespace} link set lo up")
    for one, at, other, there in (
        ("c0", "customer", "tun", "home"), ("lan", "home", "r0", "router"), ("w0", "router", "x0", "web"),
    ):
        sh(f"ip link add {one} netns {at} type veth peer name {other} netns {there}")
    for namespace, device, address in (
        ("customer", "c0", CUSTOMER + "/16"), ("home", "tun", TUNNEL + "/16"), ("home", "lan", HOME + "/24"),
        ("router", "r0", "192.168.1.1/24"), ("router", "r0", DEVICE + "/24"), ("router", "w0", OUTSIDE + "/24"),
        ("web", "x0", "93.184.215.1/24"), ("web", "lo", WEB + "/32"),
    ):
        sh(f"ip -n {namespace} addr add {address} dev {device}")
        sh(f"ip -n {namespace} link set {device} up")
    sh(f"ip -n customer route add default via {TUNNEL}")
    sh("ip -n home route add default via 192.168.1.1")
    sh("ip -n router route add default via 93.184.215.1")
    for namespace in ("home", "router"):
        sh(f"ip netns exec {namespace} sysctl -qw net.ipv4.ip_forward=1")
    router = "ip netns exec router iptables"
    sh(f"{router} -t nat -A POSTROUTING -o w0 -j MASQUERADE")
    sh(f"{router} -P FORWARD DROP")
    sh(f"{router} -A FORWARD -i r0 -o w0 -j ACCEPT")
    sh(f"{router} -A FORWARD -i w0 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT")


def try_all(variant, program):
    failed, last = [], []  # `last`: what the program has printed

    @contextlib.contextmanager
    def case(name):
        computer.seen.clear()
        device.seen.clear()
        try:
            yield
            print(f"PASS  [{variant}] {name}", flush=True)
        except Exception as e:  # the next cases are worth trying too
            failed.append(name)
            print(f"FAIL  [{variant}] {name}\n      {type(e).__name__}: {e}")
            print("      The program's last lines:\n" + "".join(last[-10:]))
            print("      The rules in the home:\n" + sh(f"{home} {real}-save", may_fail=True), flush=True)

    real = shutil.which(f"iptables-{variant}")
    home = "ip netns exec home"
    build_network()
    if not real or subprocess.run([*home.split(), real, "-t", "nat", "-S"], capture_output=True).returncode:
        print(f"SKIPPED  [{variant}] this machine has no iptables-{variant} that works", flush=True)
        return SKIPPED

    # The daemon calls `iptables`. This one is the wanted variant, can be broken
    # for a while, and notes the state of the daemon's own device at each call.
    tools = tempfile.mkdtemp()
    broken, calls = f"{tools}/broken", f"{tools}/calls"
    with open(f"{tools}/iptables", "w") as f:
        f.write(
            "#!/bin/sh\n"
            f"[ -e {broken} ] && echo 'turned off for this case' >&2 && exit 4\n"
            f"echo \"$(ip -o link show iogrid-tun0 2>/dev/null)\" \"$*\" >> {calls}\n"
            f'exec {real} "$@"\n'
        )
    os.chmod(f.name, 0o755)
    path = f"{tools}:{os.environ['PATH']}"

    def iptables(rule):
        return sh(f"{home} {real} {rule}")

    def rules():
        listed = [iptables(f"-t {table} -S") for table in ("mangle", "nat", "filter")]
        return [line for line in "".join(listed).splitlines() if not line.startswith("-P ")]

    web = Service("the web", "web", WEB, tcp=(80, 81, 7001), udp=(53, 7002))
    computer = Service("the home computer", "home", "0.0.0.0", tcp=(22, 8080), udp=(53,))
    device = Service("the other device", "router", DEVICE, tcp=(81,))

    def reaches_the_web(kind, port, source=0):
        what = f"{NAME[kind]} from port {source or 'any'} to port {port} of the web"
        check(what, ask(kind, port, source=source), "the web")
        address, port = web.seen[-1]
        check(what + ": it comes from the home", address, OUTSIDE)
        if port not in OURS:
            raise AssertionError(f"{what}: it comes from port {port}")
        check(what + ": seen inside the home", computer.seen + device.seen, [])

    exit_ = Exit(program, "the_rules_on_a_real_kernel", path, last)
    with case("the exit opens"):
        check("the exit", exit_.says(), "open")
    at_first = rules()

    with case("customers reach the internet, from the ports 61001 to 65535"):
        for source in (0, 22, 53, 51820):
            reaches_the_web(TCP, 7001, source)
            reaches_the_web(UDP, 7002, source)
        sh(f"ip netns exec customer ping -c 1 -W 3 {WEB}")

    with case("only answers come in on these ports"):
        sh(f"{home} sysctl -qw net.netfilter.nf_conntrack_udp_timeout=1")
        sh(f"{home} sysctl -qw net.netfilter.nf_conntrack_udp_timeout_stream=1")
        reaches_the_web(UDP, 7002)
        port = web.seen[-1][1]
        time.sleep(4)  # nothing is an answer any more

        def dropped():
            listed = iptables("-t mangle -v -S IOGRID-VPN")
            return int(re.search(r" -p udp .* -c (\d+) ", listed)[1])

        before = dropped()
        with socket_in("home", UDP, ("0.0.0.0", port)) as own, contextlib.suppress(TimeoutError):
            own.settimeout(2)
            web.udp[7002].sendto(b"no answer", (OUTSIDE, port))
            raise AssertionError(f"a service of the home computer got {own.recvfrom(100)}")
        check("packets that the rule has dropped", dropped() - before, 1)

    with case("the home computer does not answer customers"):
        for address in (TUNNEL, HOME):
            check(f"TCP to port 22 of {address}", ask(TCP, 22, to=address), None)
            check(f"UDP to port 53 of {address}", ask(UDP, 53, to=address), None)
        check("seen by the home computer", computer.seen, [])

    # What owners do: all DNS to a server at home, a proxy, a port passed on.
    redirects = (
        "PREROUTING {} -p udp --dport 53 -j REDIRECT",
        "PREROUTING {} -p tcp --dport 80 -j REDIRECT --to-ports 8080",
        "PREROUTING {} -p tcp --dport 81 -j DNAT --to-destination " + DEVICE + ":81",
    )
    with case("REDIRECT and DNAT rules of the owner do not apply to customers"):
        for rule in redirects:
            iptables("-t nat -A " + rule.format(""))
        for kind, port in ((UDP, 53), (TCP, 80), (TCP, 81)):
            reaches_the_web(kind, port)
        check("the exit after a look", exit_.do("look"), "open")
        neighbour = ask(TCP, 80, to=HOME, by=("router", DEVICE))
        check("for the home they still do", neighbour, "the home computer")

    with case("the same rules in front of ours: no way into the home, and put behind at the next look"):
        for rule in redirects:
            iptables("-t nat -D " + rule.format(""))
            iptables("-t nat -I " + rule.format("1"))
        for kind, port in ((UDP, 53), (TCP, 80), (TCP, 81)):
            check(f"{NAME[kind]} port {port} before the look", ask(kind, port), None)
        check("seen inside the home", computer.seen + device.seen, [])
        check("the exit after a look", exit_.do("look"), "open")
        for kind, port in ((UDP, 53), (TCP, 80), (TCP, 81)):
            reaches_the_web(kind, port)
    for rule in redirects:
        sh(f"{home} {real} -t nat -D " + rule.format(""), may_fail=True)

    with case("another masquerade in front of ours: no connection goes on, and put behind at the next look"):
        iptables("-t nat -I POSTROUTING 1 -o lan -j MASQUERADE")
        for kind, port in ((TCP, 7001), (UDP, 7002)):
            check(f"{NAME[kind]} from port 1022 before the look", ask(kind, port, source=1022), None)
        check("the exit after a look", exit_.do("look"), "open")
        reaches_the_web(TCP, 7001, 1023)
        reaches_the_web(UDP, 7002, 1023)
        iptables("-t nat -D POSTROUTING -o lan -j MASQUERADE")

    def flush():
        if variant == "nft":
            sh(f"{home} nft flush ruleset")
            return
        for table in ("mangle", "nat", "filter"):
            iptables(f"-t {table} -F")
            iptables(f"-t {table} -X")

    with case("all rules removed (nft flush ruleset, iptables -F): set again at the next look"):
        flush()
        check("rules of ours", [rule for rule in rules() if "IOGRID" in rule], [])
        check("the exit after a look", exit_.do("look"), "open")
        check("the rules", rules(), at_first)
        reaches_the_web(TCP, 7001, 22)
        reaches_the_web(UDP, 7002, 22)

    with case("rules that cannot be set: the exit closes, and opens when they stand again"):
        flush()
        open(broken, "w").close()
        check("the exit after a look", exit_.do("look"), "closed")
        check("the exit after another", exit_.do("look"), "closed")
        os.remove(broken)
        check("the exit when it works again", exit_.do("look"), "open")
        check("the rules", rules(), at_first)
        reaches_the_web(TCP, 7001, 22)
    with contextlib.suppress(FileNotFoundError):
        os.remove(broken)

    with case("at the end our rules are gone, the owner's are there, and the tunnel is down"):
        owners = "-A FORWARD -i br0 -j ACCEPT"
        iptables("-t filter " + owners)
        check("the exit", exit_.do("end"), "ended")
        exit_.ended()
        left = rules()
        check("rules of ours", [rule for rule in left if "IOGRID" in rule], [])
        check("the owner's", [rule for rule in left if rule == owners], [owners])
        if ",UP" in sh("ip -n home -o link show tun"):
            raise AssertionError("the tunnel's interface is up")
    exit_.process.kill()

    with case("the daemon's own tunnel device: a customer's packet goes out and its answer comes back"):
        sh("ip -n home link del tun")
        open(calls, "w").close()
        web.seen.clear()
        real_exit = Exit(program, "a_tunnel_device_on_a_real_kernel", path, last)
        check("the test", real_exit.says(), "answered")
        address, port = web.seen[-1]
        check("it comes from the home", address, OUTSIDE)
        if port not in OURS:
            raise AssertionError(f"it comes from port {port}")
        check("the test", real_exit.says(), "ended")
        real_exit.ended()
        check("packets that went out before and after the end", len(web.seen), 1)
        check("rules of ours", [rule for rule in rules() if "IOGRID" in rule], [])

    with case("the rules are there before the tunnel's interface is up"):
        with open(calls) as f:
            setting = [line for line in f if " -I " in line]
        check("chains called", len(setting), 5)
        check("with the interface up", [line for line in setting if ",UP" in line or "iogrid-tun0" not in line], [])

    return 1 if failed else 0


def main():
    if len(sys.argv) == 4 and sys.argv[1] == "--inside":
        sys.exit(try_all(sys.argv[2], sys.argv[3]))
    if len(sys.argv) != 2 or os.geteuid() != 0:
        sys.exit(__doc__)
    program = os.path.abspath(sys.argv[1])
    ended = {}
    for variant in ("nft", "legacy"):
        inside = [sys.executable, os.path.abspath(__file__), "--inside", variant, program]
        ended[variant] = subprocess.run(["unshare", "-nm", "--propagation", "private", *inside]).returncode
    print("ended with", ended)
    # Every machine this is for has the first one; it must have run.
    sys.exit(0 if ended["nft"] == 0 and ended["legacy"] in (0, SKIPPED) else 1)


if __name__ == "__main__":
    main()
