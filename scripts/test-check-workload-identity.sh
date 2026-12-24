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

expect() { # <pass|fail> <name> <text the output must contain> <manifests>...
  local out rc=pass want="$1" name="$2" text="$3" files=()
  shift 3
  for manifests in "$@"; do
    files+=("$(mktemp "$WORK/XXXX")")
    printf '%s\n' "$manifests" >"${files[-1]}"
  done
  out="$(python3 "$SCRIPTS/check-workload-identity.py" "${files[@]}" 2>&1)" || rc=fail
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

expect pass "the pods of infra/k8s" "9 callers and receivers, 0 wrong" "$good"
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
expect fail "no mount" "Deployment gateway-bff: no container has the volume with the token for billing-svc" \
  "$(change Deployment gateway-bff 'c["volumeMounts"].pop()')"
expect fail "another folder" "Deployment admin: the token for gateway-bff is in /run/tokens, not in /var/run/secrets/iogrid-workload" \
  "$(change Deployment admin 'c["volumeMounts"][-1]["mountPath"] = "/run/tokens"')"
expect fail "a subPath" "is a subPath, which is never replaced" \
  "$(change Deployment admin 'c["volumeMounts"][-1]["subPath"] = "gateway-bff"')"

expect fail "a token that a workload is not to have" "Deployment updates has a token for billing-svc, which it is not to have" \
  "$(change Deployment updates "p.setdefault('volumes', []).append($(volume "$(token billing-svc)"))")"
expect fail "a receiver too many" "Deployment admin has a token for identity-svc, which it is not to have" \
  "$(change Deployment admin "v.append($(token identity-svc))")"
expect fail "the account of another service" "Deployment admin runs under the service account web, which is not its own" \
  "$(change Deployment admin 'p["serviceAccountName"] = "web"')"
expect fail "another service under this account" "Deployment web runs under the service account web, which is not its own" \
  "$(change Deployment updates 'p["serviceAccountName"] = "web"')"
expect fail "the account of the whole namespace" "Deployment web runs under the service account default" \
  "$(change Deployment web 'p.pop("serviceAccountName")')"
expect fail "an account that does not exist" "there is no service account $job" \
  "$(change ServiceAccount "$job" 'o["metadata"]["name"] = "x"')"

shop='p["serviceAccountName"] = "shop-web"; docs.append({"kind": "ServiceAccount", "metadata": {"name": "shop-web"}})'
says='for d in docs:
  if d["kind"] == "Deployment" and d["metadata"]["name"] in ("gateway-bff", "identity-svc"):
    d["spec"]["template"]["spec"]["containers"][0]["env"].append({"name": "IOGRID_WORKLOAD_ACCOUNTS", "value": "web=shop-web"})'
expect fail "an account that the receiver does not know" "Deployment gateway-bff knows web by the service account web, but it has shop-web" \
  "$(change Deployment web "$shop")"
expect pass "an account that the receivers are told" ", 0 wrong" "$(change Deployment web "$shop
$says")"
expect fail "a receiver without its own token" "Deployment billing-svc has no token of its own, so it cannot read the keys of the cluster" \
  "$(change Deployment billing-svc 'p["automountServiceAccountToken"] = False')"
expect fail "nor from its account" "Deployment billing-svc has no token of its own" \
  "$(change Deployment billing-svc 'p.pop("automountServiceAccountToken"); [d.update(automountServiceAccountToken=False) for d in docs if d["kind"] == "ServiceAccount"]')"
expect fail "a caller that is in no file" "web is in no file" "$(change Deployment web 'docs.remove(o); o["x"] = 1')"
expect fail "no file at all" "usage:"

exit "$fail"
