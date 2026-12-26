#!/usr/bin/env bash
# test-workload-patch.sh — proves workload-patch.py gives a running workload its tokens and
# leaves its own image, size and settings as they are, there and back.
# Lets kubectl put the patches together (--local): no cluster, no network. Needs PyYAML.
#
# Run: scripts/test-workload-patch.sh   (exit 0 = all pass)
set -euo pipefail

SCRIPTS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BASE="$SCRIPTS/../infra/k8s/base"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
export KUBECONFIG=/dev/null
fail=0

say() { # <what> <0 = as wanted>
  if [[ "$2" == 0 ]]; then echo "PASS  $1"; else echo "FAIL  $1"; fail=1; fi
}

# $WORK/new.yaml: the manifest, with what an installation has of its own.
# $WORK/old.yaml: the same without the volume, as it runs before.
running() { # <manifest>
  python3 - "$1" "$WORK" <<'EOF'
import copy, sys, yaml
o = yaml.safe_load(open(sys.argv[1]))
outer = o["spec"]["jobTemplate"]["spec"] if o["kind"] == "CronJob" else o["spec"]
if o["kind"] != "CronJob":
    outer["replicas"] = 7
p = outer["template"]["spec"]
c = p["containers"][0]
c["image"] = "registry.example/own@sha256:" + "a" * 64
c["env"] += [{"name": "ITS_OWN", "value": "mail.example"}]
c["env"][0] = {"name": c["env"][0]["name"], "value": "its own"}
c["volumeMounts"] += [{"name": "its-own", "mountPath": "/own"}]
p["containers"] += [{"name": "beside", "image": "registry.example/beside", "volumeMounts": [{"name": "tmp", "mountPath": "/tmp"}]}]
p["volumes"] += [{"name": "its-own", "emptyDir": {}}]
yaml.safe_dump(o, open(sys.argv[2] + "/new.yaml", "w"))
o = copy.deepcopy(o)
p = (o["spec"].get("jobTemplate") or o)["spec"]["template"]["spec"]
p["volumes"] = [v for v in p["volumes"] if v["name"] != "workload"]
p["containers"][0]["volumeMounts"] = [m for m in p["containers"][0]["volumeMounts"] if m["name"] != "workload"]
if o["kind"] == "CronJob":  # it had that of antiabuse-svc
    p.update(serviceAccountName="antiabuse-svc", automountServiceAccountToken=True)
yaml.safe_dump(o, open(sys.argv[2] + "/old.yaml", "w"))
EOF
}

same() { # <file> <file> [<python for the pod `p` of the second>]: the order of the volumes and mounts is no difference
  python3 - "$@" <<'EOF'
import sys, yaml
def read(path, change=""):
    o = yaml.safe_load(open(path))
    p = (o["spec"].get("jobTemplate") or o)["spec"]["template"]["spec"]
    exec(change)
    p["volumes"].sort(key=lambda v: v["name"])
    for c in p["containers"]:
        c["volumeMounts"].sort(key=lambda m: m["mountPath"])
    o.pop("status", None)
    return o
sys.exit(read(sys.argv[1]) != read(sys.argv[2], *sys.argv[3:]))
EOF
}

patched() { # <running> <result> [--back]
  python3 "$SCRIPTS/workload-patch.py" "${@:3}" "$manifest" >"$WORK/patch.yaml" &&
    kubectl patch --local -f "$1" --patch-file "$WORK/patch.yaml" -o yaml >"$2"
}

for manifest in "$BASE"/{web,admin,gateway-bff,build-gateway,workloads-svc}/deployment.yaml "$BASE/antiabuse-svc/cronjob-transparency.yaml"; do
  name="${manifest#"$BASE/"}"
  running "$manifest"
  ! same "$WORK/old.yaml" "$WORK/new.yaml" || { echo "FAIL  $name: nothing to do"; fail=1; }
  rc=0; { patched "$WORK/old.yaml" "$WORK/there.yaml" && same "$WORK/there.yaml" "$WORK/new.yaml"; } || rc=1
  say "$name: the tokens come, and nothing of its own goes" $rc
  rc=0; { patched "$WORK/there.yaml" "$WORK/again.yaml" && same "$WORK/again.yaml" "$WORK/new.yaml"; } || rc=1
  say "$name: a second time changes nothing" $rc
  account=""
  [[ "$manifest" != *cronjob* ]] || account='p.update(serviceAccountName="antiabuse-svc-transparency-report", automountServiceAccountToken=False)'
  rc=0; { patched "$WORK/there.yaml" "$WORK/back.yaml" --back && same "$WORK/back.yaml" "$WORK/old.yaml" "$account"; } || rc=1
  say "$name: back, as it was${account:+, but the account}" $rc
done

manifest="$BASE/web/deployment.yaml"
running "$manifest"
sed 's/serviceAccountName: web$/serviceAccountName: shop-web/' "$WORK/new.yaml" >"$WORK/there.yaml"
rc=0; { patched "$WORK/there.yaml" "$WORK/back.yaml" --back && same "$WORK/back.yaml" "$WORK/old.yaml" 'p["serviceAccountName"] = "shop-web"'; } || rc=1
say "back, where the installation has kept its own account: it stays" $rc

manifest="$BASE/identity-svc/deployment.yaml"
rc=0; python3 "$SCRIPTS/workload-patch.py" "$manifest" >"$WORK/out" 2>&1 && rc=1; grep -q "no volume with a token" "$WORK/out" || rc=1
say "a workload that shows itself to nobody" $rc
printf '%s\n---\n%s\n' "$(cat "$BASE/web/deployment.yaml")" "$(cat "$BASE/admin/deployment.yaml")" >"$WORK/two.yaml"
rc=0; python3 "$SCRIPTS/workload-patch.py" "$WORK/two.yaml" >"$WORK/out" 2>&1 && rc=1; grep -q "2 objects, not one" "$WORK/out" || rc=1
say "two workloads in one file" $rc

exit "$fail"
