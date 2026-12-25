#!/usr/bin/env bash
# test-workload-calls.sh — proves workload-calls.py is content only after a day in which
# every caller has shown itself, nothing else was counted and no count was lost.
# Runs it with a stand-in for kubectl: no cluster, no network. Needs PyYAML.
#
# Run: scripts/test-workload-calls.sh   (exit 0 = all pass)
set -euo pipefail

SCRIPTS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
export WORK KUBECONFIG=/dev/null
fail=0

mkdir "$WORK/bin"
cat >"$WORK/bin/kubectl" <<'STUB'
#!/usr/bin/env python3
# $WORK/pods: "<pod> <service> <start of the program, or ->". $WORK/<pod>: "<caller> <receiver> <result> <number>"
import http.server, json, os, sys
work = os.environ["WORK"]
lines = lambda name: [line.split() for line in open(f"{work}/{name}")]
assert sys.argv[1:3] == ["-n", os.environ.get("NS", "iogrid")], sys.argv
if sys.argv[3:5] == ["get", "pod"]:
    assert sys.argv[6] == "app.kubernetes.io/name in (billing-svc,build-gateway,gateway-bff,identity-svc,workloads-svc)", sys.argv
    if not os.path.exists(f"{work}/pods"):
        sys.exit("no cluster")
    print(json.dumps({"items": [{
        "metadata": {"name": pod, "labels": {"app.kubernetes.io/name": service}},
        "spec": {"containers": [{"name": "it"}, {"name": "beside"}]},
        "status": {"containerStatuses": [
            {"name": "beside", "state": {"running": {"startedAt": "x"}}},
            {"name": "it", "state": {"waiting": {}} if start == "-" else {"running": {"startedAt": start}}}]},
    } for pod, service, start in lines("pods")]}))
elif sys.argv[3] == "port-forward" and sys.argv[5] == ":8080":
    pod = sys.argv[4].removeprefix("pod/")
    if pod == "far-1":
        sys.exit("no such pod")
    page = "go_threads 9\n" + "".join(
        f'iogrid_workload_calls_total{{caller="{c}",receiver="{r}",result="{result}"}} {n}\n' for c, r, result, n in lines(pod))
    class Page(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200 if self.path == "/metrics" else 404)
            self.end_headers()
            self.wfile.write(page.encode())
        def log_message(self, *args): pass
    server = http.server.HTTPServer(("127.0.0.1", 0), Page)
    print(f"Forwarding from 127.0.0.1:{server.server_port} -> 8080", flush=True)
    server.serve_forever()
else:
    sys.exit(f"this changes something: {sys.argv}")
STUB
chmod +x "$WORK/bin/kubectl"
PATH="$WORK/bin:$PATH"
[[ "$(command -v kubectl)" == "$WORK/bin/kubectl" ]] || exit 1

pairs="$(python3 -c 'import sys, yaml
for r in yaml.safe_load(open(sys.argv[1]))["connections"]:
    if r.get("token") == "shown":
        print(r["from"], r["to"])' "$SCRIPTS/../infra/k8s/connections.yaml")"

count() { # <number>: each pair has called so often, and every other result is there with 0
  local caller receiver
  printf '%s\n' "bff-1 gateway-bff t1" "identity-1 identity-svc t1" "billing-1 billing-svc t1" "build-1 build-gateway t1" "work-1 workloads-svc t1" >"$WORK/pods"
  while read -r pod receiver _; do echo "unknown $receiver missing 0" >"$WORK/$pod"; done <"$WORK/pods"
  while read -r caller receiver; do
    echo "$caller $receiver ok $1" >>"$WORK/$(awk -v r="$receiver" '$2 == r {print $1}' "$WORK/pods")"
  done <<<"$pairs"
}

begin() { # [<hours ago>]
  rm -f "$WORK/file"
  python3 "$SCRIPTS/workload-calls.py" start "$WORK/file" >/dev/null
  python3 -c 'import datetime, json, sys
f = sys.argv[1]; d = json.load(open(f))
d["at"] = (datetime.datetime.fromisoformat(d["at"]) - datetime.timedelta(hours=float(sys.argv[2]))).isoformat()
json.dump(d, open(f, "w"))' "$WORK/file" "${1:-24}"
}

expect() { # <pass|fail> <name> <text the output must contain> [<more arguments of check>]
  local out rc=pass want="$1" name="$2" text="$3"
  shift 3
  out="$(python3 "$SCRIPTS/workload-calls.py" "${what:-check}" "$WORK/file" "$@" 2>&1)" || rc=fail
  if [[ "$rc" == "$want" && "$out" == *"$text"* ]]; then
    echo "PASS  $name"
  else
    echo "FAIL  $name (expected $want with '$text', got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

count 5; begin; count 6
expect pass "a day in which everybody has called" " callers and receivers, 0 wrong"
expect pass "it says how often" "web -> gateway-bff: 1 ok"
expect fail "two days are asked for" "\`start\` was 24.0 hours ago, not 48" --hours 48
begin 23.5
count 7
expect fail "half an hour too early" "\`start\` was 23.5 hours ago, not 24"
expect pass "less is asked for" ", 0 wrong" --hours 1

count 5; begin; count 6
sed -i 's/^antiabuse-svc-transparency-report gateway-bff ok 6/antiabuse-svc-transparency-report gateway-bff ok 5/' "$WORK/bff-1"
expect fail "a caller that was silent since then" "WRONG antiabuse-svc-transparency-report has not shown itself to gateway-bff"
sed -i '/^antiabuse-svc-transparency-report/d' "$WORK/bff-1"
expect fail "a caller that never called" " callers and receivers, 1 wrong"

count 0; begin; count 6
expect pass "calls since the first one" ", 0 wrong"
echo "unknown billing-svc missing 1" >>"$WORK/billing-1"
expect fail "one call without a token" "WRONG billing-svc: 1 calls of unknown are \`missing\`"
begin; count 7
echo "unknown billing-svc missing 1" >>"$WORK/billing-1"
expect pass "one that was there before the day" ", 0 wrong"
echo "web gateway-bff stale 2" >>"$WORK/bff-1"
expect fail "keys that were too old" "WRONG gateway-bff: 2 calls of web are \`stale\`"
count 7
echo "build-gateway identity-svc ok 1" >>"$WORK/identity-1"
expect fail "a pair that the table does not have" "WRONG identity-svc: 1 calls of build-gateway are \`ok\`, and the table has no such pair"

count 5; begin; count 6
sed -i 's/^bff-1 gateway-bff t1/bff-1 gateway-bff t2/' "$WORK/pods"
expect fail "a program that has started again" "WRONG gateway-bff: the pod bff-1 of \`start\` is gone or has started again"
count 6
cp "$WORK/bff-1" "$WORK/bff-2"
sed -i 's/^bff-1 /bff-2 /' "$WORK/pods"
expect fail "a rollout" "the pod bff-1 of \`start\` is gone"
count 6
echo "bff-2 gateway-bff t3" >>"$WORK/pods"
expect pass "a second pod" "web -> gateway-bff: 7 ok"
echo "unknown gateway-bff keys 3" >>"$WORK/bff-2"
expect fail "a second pod without the keys" "WRONG gateway-bff: 3 calls of unknown are \`keys\`"

count 6
echo "web gateway-bff ok 1e+06" >"$WORK/bff-1"
expect fail "large numbers" "web -> gateway-bff: 999995 ok"
count 6
: >"$WORK/work-1"
expect fail "an image that does not count" "the pod work-1 does not count who calls"
count 6
sed -i '/^build-1/s/t1/-/' "$WORK/pods"
expect fail "a program that does not run" "build-gateway has no pod that runs"
count 6
echo "far-1 gateway-bff t1" >>"$WORK/pods"
expect fail "a pod that does not answer" "no way to the pod far-1"
rm "$WORK/pods"
expect fail "no cluster" "the pods cannot be read"
count 6
what=start
expect fail "a second start" "is there already"
rm "$WORK/file"
expect pass "a first one" "5 pods read"

exit "$fail"
