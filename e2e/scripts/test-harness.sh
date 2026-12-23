#!/usr/bin/env bash
# test-harness.sh — proves that repeated runs on ONE cluster test the current
# code: every `make seed` deploys new images, and a flow does not accept log
# lines of an earlier run. Needs no cluster: docker, kind and kubectl are
# stand-ins. Run: bash e2e/scripts/test-harness.sh

set -euo pipefail
E2E="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
export TMP PATH="$TMP/bin:$PATH"
FAILED=0
result() { # <name> <0 = ok>
  if [ "$2" -eq 0 ]; then echo "ok    $1"; else echo "FAIL  $1"; FAILED=1; fi
}

mkdir "$TMP/bin"
cat >"$TMP/bin/docker" <<'STUB'
#!/usr/bin/env bash
grep -oE 'ghcr\.io/iogrid/[^ ]+' <<<"$*" >>"$TMP/built"
STUB
cat >"$TMP/bin/kind" <<'STUB'
#!/usr/bin/env bash
grep -oE 'ghcr\.io/iogrid/[^ ]+' <<<"$*" >>"$TMP/loaded"
STUB
# `logs` prints the lines of $TMP/log ("<timestamp> <line>") from --since-time on.
cat >"$TMP/bin/kubectl" <<'STUB'
#!/usr/bin/env bash
case " $* " in
  *" apply "*) grep -oE 'ghcr\.io/iogrid/[^ ]+' >>"$TMP/applied" ;;
  *" logs "*)
    since="$(grep -oE 'since-time=[^ ]+' <<<"$*" | cut -d= -f2)"
    while read -r at line; do [[ "$at" < "$since" ]] || echo "$line"; done <"$TMP/log"
    ;;
esac
STUB
chmod +x "$TMP"/bin/*

# --- seed.sh -----------------------------------------------------------------
for run in 1 2; do
  rm -f "$TMP/built" "$TMP/loaded" "$TMP/applied"
  BUILD_LOCAL=1 bash "$E2E/seed.sh" >"$TMP/seed.log" 2>&1 || cat "$TMP/seed.log"
  sort "$TMP/applied" >"$TMP/applied-$run"
  rc=0
  [ "$(wc -l <"$TMP/applied-$run")" -eq 7 ] || rc=1
  sort "$TMP/built" | cmp -s - "$TMP/applied-$run" || rc=1
  sort "$TMP/loaded" | cmp -s - "$TMP/applied-$run" || rc=1
  result "seed $run deploys the seven images it built and loaded" "$rc"
done
rc=0; [ -z "$(comm -12 "$TMP/applied-1" "$TMP/applied-2")" ] || rc=1
result "a second seed deploys new images, so the pods restart" "$rc"

# --- wait_for_log ------------------------------------------------------------
sleep() { :; }   # the flows below need not wait
export -f sleep
flow() {
  bash -c '. "$1"; wait_for_log proxy-gateway ".msg == \"proxy_audit\""' - "$E2E/smoke/_lib.sh"
}
echo "$(date -u -d '-1 minute' +%FT%TZ) {\"msg\":\"proxy_audit\",\"run\":\"earlier\"}" >"$TMP/log"
rc=1; flow >/dev/null || rc=0
result "an audit line of an earlier run does not count" "$rc"

echo "$(date -u -d '+1 minute' +%FT%TZ) {\"msg\":\"proxy_audit\",\"run\":\"this\"}" >>"$TMP/log"
rc=1; [ "$(flow)" != '{"msg":"proxy_audit","run":"this"}' ] || rc=0
result "an audit line of this run is found" "$rc"

exit "$FAILED"
