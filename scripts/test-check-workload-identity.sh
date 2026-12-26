#!/usr/bin/env bash
# test-check-workload-identity.sh — proves check-workload-identity.py passes the pods of
# infra/k8s and catches each way in which a service could not show who it is, or
# another one could pass for it.
# No cluster, no network. Needs PyYAML.
#
# Run: scripts/test-check-workload-identity.sh   (exit 0 = all pass)
set -euo pipefail

SCRIPTS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BASE="$SCRIPTS/../infra/k8s/base"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
fail=0

check="$SCRIPTS/check-workload-identity.py"
expect() { # <pass|fail> <name> <text the output must contain> <manifests>...
  local out rc=pass want="$1" name="$2" text="$3" files=()
  shift 3
  for manifests in "$@"; do
    files+=("$(mktemp "$WORK/XXXX")")
    printf '%s\n' "$manifests" >"${files[-1]}"
  done
  out="$(python3 "$check" "${files[@]}" 2>&1)" || rc=fail
  if [[ "$rc" == "$want" && "$out" == *"$text"* ]]; then
    echo "PASS  $name"
  else
    echo "FAIL  $name (expected $want with '$text', got $rc)"
    printf '%s\n' "$out" | sed 's/^/        /'
    fail=1
  fi
}

good="$(for f in "$BASE"/*/deployment.yaml "$BASE"/*/cronjob*.yaml "$BASE"/*/serviceaccount.yaml; do echo ---; cat "$f"; done)"

change() { # <kind> <name> <Python that changes the pod `p` or the object `o`>: prints $good with it
  python3 -c 'import sys, yaml
kind, name, how = sys.argv[1:]
docs = [d for d in yaml.safe_load_all(sys.stdin) if d]
[o] = [d for d in docs if (d["kind"], d["metadata"]["name"]) == (kind, name)]
before = yaml.safe_dump(o)
spec = o.get("spec") or {}
spec = spec.get("jobTemplate", {}).get("spec") or spec
p = (spec.get("template") or {}).get("spec") or {}
v = next((v["projected"]["sources"] for v in p.get("volumes") or () if v["name"] == "workload"), None)
c = (p.get("containers") or [None])[0]
exec(how)
assert yaml.safe_dump(o) != before, "this changes nothing"
print(yaml.safe_dump_all(docs))' "$@" <<<"$good"
}

token() { printf '{"serviceAccountToken": {"audience": "iogrid/%s", "path": "%s", "expirationSeconds": 600}}' "$1" "${2:-$1}"; }
volume() { printf '{"name": "workload", "projected": {"sources": [%s]}}' "$1"; }
job=antiabuse-svc-transparency-report

expect pass "the pods of infra/k8s" "11 callers and receivers, 0 wrong" "$good"
expect pass "in two files" ", 0 wrong" "$good" "$(cat "$BASE/billing-svc/deployment.yaml")"

expect fail "a caller without the volume" "Deployment web has no token for gateway-bff" \
  "$(change Deployment web 'p["volumes"] = [x for x in p["volumes"] if x["name"] != "workload"]')"
expect fail "a receiver that was left out" "Deployment build-gateway has no token for billing-svc" "$(change Deployment build-gateway 'v.pop(0)')"
expect fail "the audience of another receiver" "Deployment admin has no token for gateway-bff" \
  "$(change Deployment admin 'v[0]["serviceAccountToken"]["audience"] = "iogrid/identity-svc"')"
expect fail "a token that names no receiver" "CronJob $job has no token for gateway-bff" \
  "$(change CronJob "$job" 'v[0]["serviceAccountToken"].pop("audience")')"
expect fail "another file than the program reads" "Deployment web: the token for identity-svc is in the file token" \
  "$(change Deployment web 'v[1]["serviceAccountToken"]["path"] = "token"')"
expect fail "an hour" "Deployment workloads-svc: the token for build-gateway is good for more than 600 seconds" \
  "$(change Deployment workloads-svc 'v[0]["serviceAccountToken"]["expirationSeconds"] = 3600')"
expect fail "the hour that nobody wrote" "is good for more than 600 seconds" \
  "$(change Deployment workloads-svc 'v[0]["serviceAccountToken"].pop("expirationSeconds")')"
expect fail "no mount" "Deployment gateway-bff: its program, the first container, has no volume with the token for billing-svc" \
  "$(change Deployment gateway-bff 'c["volumeMounts"].pop()')"
expect fail "a mount in another container only" "Deployment gateway-bff: its program, the first container, has no volume" \
  "$(change Deployment gateway-bff 'p["containers"].append({"name": "other", "volumeMounts": [c["volumeMounts"].pop()]})')"
expect fail "a program that looks elsewhere" "Deployment admin looks for its tokens in /run/tokens, not in /var/run/secrets/iogrid-workload" \
  "$(change Deployment admin 'c.setdefault("env", []).append({"name": "IOGRID_WORKLOAD_DIR", "value": "/run/tokens"})')"
expect fail "a program that looks where a ConfigMap says" "Deployment admin looks for its tokens in what something else holds" \
  "$(change Deployment admin 'c.setdefault("env", []).append({"name": "IOGRID_WORKLOAD_DIR", "valueFrom": {"configMapKeyRef": {"name": "x", "key": "y"}}})')"
expect fail "a ConfigMap that says it for all" "ConfigMap x sets IOGRID_WORKLOAD_DIR" \
  "$good"$'\n---\n{kind: ConfigMap, metadata: {name: x, namespace: iogrid}, data: {IOGRID_WORKLOAD_DIR: /run/tokens}}'
expect fail "another folder" "Deployment admin: the token for gateway-bff is in /run/tokens, not in /var/run/secrets/iogrid-workload" \
  "$(change Deployment admin 'c["volumeMounts"][-1]["mountPath"] = "/run/tokens"')"
expect fail "a subPath" "is a subPath, which is never replaced" \
  "$(change Deployment admin 'c["volumeMounts"][-1]["subPath"] = "gateway-bff"')"

expect fail "a token that a workload is not to have" "Deployment antiabuse-svc has a token for billing-svc, which it is not to have" \
  "$(change Deployment antiabuse-svc "p.setdefault('volumes', []).append($(volume "$(token billing-svc)"))")"
expect fail "a receiver too many" "Deployment admin has a token for billing-svc, which it is not to have" \
  "$(change Deployment admin "v.append($(token billing-svc))")"
expect fail "the account of another service" "Deployment admin runs under the service account web, which is not its own" \
  "$(change Deployment admin 'p["serviceAccountName"] = "web"')"
expect fail "another service under this account" "Deployment web runs under the service account web, which is not its own" \
  "$(change Deployment antiabuse-svc 'p["serviceAccountName"] = "web"')"
expect fail "the account of the whole namespace" "Deployment web runs under the service account default" \
  "$(change Deployment web 'p.pop("serviceAccountName")')"
expect fail "an account that does not exist" "there is no service account $job" \
  "$(change ServiceAccount "$job" 'o["metadata"]["name"] = "x"')"
expect fail "an account in another namespace" "there is no service account web in its namespace iogrid" \
  "$(change ServiceAccount web 'o["metadata"]["namespace"] = "shop"')"
expect fail "a caller and its account in another namespace" "Deployment web is in the namespace shop, but Deployment gateway-bff, which it calls, in iogrid" \
  "$(change Deployment web 'o["metadata"]["namespace"] = "shop"; docs.append({"kind": "ServiceAccount", "metadata": {"name": "web", "namespace": "shop"}})')"

shop='p["serviceAccountName"] = "shop-web"; docs.append({"kind": "ServiceAccount", "metadata": {"name": "shop-web", "namespace": "iogrid"}})'
says='for d in docs:
  if d["kind"] == "Deployment" and d["metadata"]["name"] in ("gateway-bff", "identity-svc"):
    d["spec"]["template"]["spec"]["containers"][0]["env"].append({"name": "IOGRID_WORKLOAD_ACCOUNTS", "value": "web=shop-web"})'
expect fail "an account that the receiver does not know" "Deployment gateway-bff knows web by the service account web, but it has shop-web" \
  "$(change Deployment web "$shop")"
expect pass "an account that the receivers are told" ", 0 wrong" "$(change Deployment web "$shop
$says")"
for setting in "web=shop gateway-bff=shop" "gateway-bff=web"; do
  expect fail "a receiver that is told one account for two callers: $setting" "Deployment identity-svc knows gateway-bff and web by one service account" \
    "$(change Deployment identity-svc "c['env'].append({'name': 'IOGRID_WORKLOAD_ACCOUNTS', 'value': '$setting'})")"
done
expect fail "a receiver without its own token" "Deployment billing-svc has no token of its own, so it cannot read the keys of the cluster" \
  "$(change Deployment billing-svc 'p["automountServiceAccountToken"] = False')"
expect fail "nor from its account" "Deployment billing-svc has no token of its own" \
  "$(change Deployment billing-svc 'p.pop("automountServiceAccountToken"); [d.update(automountServiceAccountToken=False) for d in docs if d["kind"] == "ServiceAccount"]')"
expect fail "a caller that is in no file" "web is in no file" "$(change Deployment web 'docs.remove(o); o["x"] = 1')"
expect fail "no file at all" "usage:"

# The programs: a copy of the files that the check reads, with one line changed.
program() { # <file> <sed command>
  local file
  rm -rf "$WORK/tree"
  for file in scripts/check-workload-identity.py scripts/check-network-policies.py scripts/check-public-routes.py infra/k8s/connections.yaml \
    coordinator/shared/workload/workload.go web/src/lib/workload.ts admin/src/lib/workload.ts; do
    mkdir -p "$WORK/tree/$(dirname "$file")"
    cp "$SCRIPTS/../$file" "$WORK/tree/$file"
  done
  sed -i -E "$2" "$WORK/tree/$1"
  ! cmp -s "$WORK/tree/$1" "$SCRIPTS/../$1" || { echo "'$2' changes nothing in $1" >&2; exit 1; }
  check="$WORK/tree/scripts/check-workload-identity.py"
}
go=coordinator/shared/workload/workload.go
program "$go" '1s|^|// |'
expect pass "a copy of the programs" ", 0 wrong" "$good"
program "$go" 's|X-Iogrid-Workload|X-Iogrid-Caller|'
expect fail "another header at the receivers" "web/src/lib/workload.ts does not send X-Iogrid-Caller" "$good"
program admin/src/lib/workload.ts 's|"x-iogrid-workload": token|"x-iogrid-caller": token|'
expect fail "another header from admin" "admin/src/lib/workload.ts does not send X-Iogrid-Workload" "$good"
program web/src/lib/workload.ts 's|/iogrid-workload"|/other"|'
expect fail "another folder in web" "web/src/lib/workload.ts does not read /var/run/secrets/iogrid-workload" "$good"
program "$go" '/^var callers/s|, Web||'
expect fail "a caller that the receivers do not know" "are not those with" "$good"

exit "$fail"
