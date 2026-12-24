#!/usr/bin/env bash
# Render check of the function test of bp-iogrid (templates/tests/function-test.yaml, templates/function-test-access.yaml). The contract is
# docs/RUNBOOKS.md section 4.5; scripts/check-function-test.py checks it. Here also: the pod runs the
# script of files/function-test.js with the files and addresses it reads, and reaches what it tests.
# Needs helm, yq, jq and python3 with PyYAML (the checker).
set -euo pipefail

CHART="$(cd "${1:-$(dirname "$0")/..}" && pwd)"
CHECK="$(cd "$CHART/../../.." && pwd)/scripts/check-function-test.py"
CI="$CHART/ci/render-values.yaml"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $1" >&2; exit 1; }

python3 "$CHECK" --self-test > "$TMP/self-test.txt" || { cat "$TMP/self-test.txt" >&2; fail "check-function-test.py --self-test failed"; }

echo "[function-test] Case 1: the complete render carries the test"
helm template grid "$CHART" -n default -f "$CI" > "$TMP/on.yaml"
python3 "$CHECK" --chart bp-iogrid --release grid < "$TMP/on.yaml"
yq 'select(.kind == "Pod")' "$TMP/on.yaml" > "$TMP/pod.yaml"
yq '.spec.containers[0].args[1]' "$TMP/pod.yaml" > "$TMP/script.js"
[ "$(cat "$TMP/script.js")" = "$(cat "$CHART/files/function-test.js")" ] || fail "the pod runs another script than files/function-test.js"
[ "$(yq '.spec.containers[0].env[] | .name + "=" + .value' "$TMP/pod.yaml" | tr '\n' ' ')" = "RELEASE=grid EVENTS=grid-events:4222 EVENTS_USER=iogrid " ] || fail "the script does not get the release and the event server"
class="$(yq '.spec.volumes[] | select(.name == "files") | .csi.volumeAttributes.secretProviderClass' "$TMP/pod.yaml")"
[ "$(CLASS="$class" yq 'select(.kind == "SecretProviderClass" and .metadata.name == strenv(CLASS)) | .spec.parameters.objects' "$TMP/on.yaml" | grep -o 'objectName: [a-z-]*' | tr '\n' ' ')" = "objectName: service-token objectName: events-password " ] \
  || fail "the test does not get exactly the service token and the password of the event server"
# The script plays a caller from outside: with the same mark that every public route writes.
mark="$(yq -N 'select(.kind == "HTTPRoute") | .spec.rules[].filters[].requestHeaderModifier.set[] | .name + "=" + .value' "$TMP/on.yaml" | sort -u | tr '[:upper:]' '[:lower:]')"
[ "$mark" = "x-iogrid-from-outside=1" ] || fail "the public routes write another mark: $mark"
grep -qF "headers[\"${mark%=*}\"] = \"${mark#*=}\"" "$TMP/script.js" || fail "the script does not send the mark of the public routes"
[ "$(grep -c 'outside: true' "$TMP/script.js")" = 5 ] || fail "the script does not call all five services that take the token as from outside"
# Whoever runs the test for an Organization may start a pod and nothing else, so everything the pod needs belongs to the release.
[ "$(yq -N 'select(.metadata.annotations."helm.sh/hook" != null) | .kind + " " + .metadata.name + " " + .metadata.annotations."helm.sh/hook"' "$TMP/on.yaml" | grep -v secrets-birth | tr '\n' ',')" = "Pod grid-function-test test," ] \
  || fail "something else than the pod is a hook of the test"
for needed in "ServiceAccount grid-function-test" "NetworkPolicy grid-function-test" "NetworkPolicy grid-function-test-in" "SecretProviderClass $class"; do
  [ "$(NEEDED="$needed" yq -N 'select((.kind + " " + .metadata.name) == strenv(NEEDED)) | .metadata.annotations."helm.sh/hook" // "of the release"' "$TMP/on.yaml")" = "of the release" ] || fail "$needed is no object of the release"
done
[ "$(yq '.metadata.labels."app.kubernetes.io/component"' "$TMP/pod.yaml")" = "function-test" ] || fail "a Service would select the test Pod"
# Every service the script waits for exists, and both policies name it.
grep -o 'const names = .*' "$TMP/script.js" | grep -oE '"[a-z-]+"' | tr -d '"' > "$TMP/names"
printf 'web\nadmin\nevents\n' >> "$TMP/names"
[ "$(wc -l < "$TMP/names")" = 11 ] || fail "the script waits for other services than expected"
while read -r name; do
  [ "$(yq "select(.kind == \"Service\" and .metadata.name == \"grid-$name\") | .metadata.name" "$TMP/on.yaml")" = "grid-$name" ] || fail "no Service grid-$name"
done < "$TMP/names"
for policy in grid-function-test grid-function-test-in; do
  yq -o=json -I=0 "select(.kind == \"NetworkPolicy\" and .metadata.name == \"$policy\")" "$TMP/on.yaml" | jq -r '.. | objects | select(has("operator")) | .values[]' | sort > "$TMP/reached"
  diff <(sort "$TMP/names") "$TMP/reached" > /dev/null || fail "$policy names other workloads than the script calls"
done

echo "[function-test] Case 2: an existing event server"
helm template grid "$CHART" -n default -f "$CI" --set events.install=false --set events.host=events.other.svc --set events.namespace=other --set events.podLabels.app=events \
  --set events.username=grid --set events.credential=events > "$TMP/other.yaml"
python3 "$CHECK" --chart bp-iogrid --release grid < "$TMP/other.yaml"
[ "$(yq 'select(.kind == "NetworkPolicy" and .metadata.name == "grid-function-test") | .spec.egress[-1].to[0].namespaceSelector.matchLabels."kubernetes.io/metadata.name"' "$TMP/other.yaml")" = other ] \
  || fail "the test cannot reach the existing event server"

echo "[function-test] Case 3: nothing bound, no test"
helm template grid "$CHART" -n default > "$TMP/off.yaml"
python3 "$CHECK" --chart bp-iogrid --release grid --absent < "$TMP/off.yaml"

echo "function-test-render: all cases passed"
