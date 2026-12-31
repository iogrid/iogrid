#!/usr/bin/env bash
# test-reroll-cron.sh — proves when the image roll rolls, when it does not, and
# that its heartbeat is green only after a run that succeeded. Runs the real
# scripts with stand-ins for curl and kubectl, which refuses every other command,
# among them one that starts a Job: no cluster, no network.
#
# Run: scripts/test-reroll-cron.sh   (exit 0 = all pass)
set -uo pipefail

SCRIPTS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)" || exit 1
: "${WORK:?}"
trap 'rm -rf "${WORK:?}"' EXIT
export HOME="$WORK" KUBECONFIG=/dev/null GIT_CONFIG_GLOBAL="$WORK/gitconfig"
git config --file "$GIT_CONFIG_GLOBAL" user.name t
git config --file "$GIT_CONFIG_GLOBAL" user.email t@example.org
git config --file "$GIT_CONFIG_GLOBAL" init.defaultBranch main

mkdir "$WORK/bin"
cat >"$WORK/bin/curl" <<'STUB'
#!/usr/bin/env bash
printf %s "${EDGE:-200}"
STUB
cat >"$WORK/bin/kubectl" <<'STUB'
#!/usr/bin/env bash
case "$*" in
"get ns iogrid -o jsonpath="*) [ "${HOLD:-}" != unreadable ] || exit 1; printf %s "${HOLD:-}" ;;
*"get deploy -o jsonpath="*)
  [ "${READ:-ok}" = ok ] || exit 1
  for d in ${HAVE-gateway-bff}; do echo "deploy/$d c harbor.openova.io/iogrid/$d@sha256:${LIVE:-bbbb}"; done ;;
*"get cronjob -o jsonpath="*)
  [ "${READ_JOBS:-ok}" = ok ] || exit 1
  for d in ${HAVE_JOBS-report}; do echo "cronjob/antiabuse-svc-transparency-$d job harbor.openova.io/iogrid/antiabuse-svc-transparency-$d@sha256:${LIVE_JOBS:-bbbb}"; done ;;
*"set image deploy/${REFUSED:-none} "* | *"set image cronjob/${REFUSED:-none} "*) exit 1 ;;
*"set image cronjob/antiabuse-svc-transparency-report job=harbor.openova.io/iogrid/antiabuse-svc-transparency-report@sha256:bbbb") echo "SET IMAGE" ;;
*"set image deploy/"*) echo "SET IMAGE" ;;
*"rollout status deploy/antiabuse-svc-transparency-"*) exit 1 ;; # those are CronJobs
*"rollout status deploy/"*) [ "${READY:-ok}" = ok ] ;;
*) exit 9 ;;
esac
STUB
chmod +x "$WORK/bin/curl" "$WORK/bin/kubectl"
PATH="$WORK/bin:$PATH"
[[ "$(command -v kubectl)" == "$WORK/bin/kubectl" ]] || exit 1

git init -q "$WORK/src"
mkdir "$WORK/src/scripts"
cp "$SCRIPTS/reroll-iogrid-deployments.sh" "$WORK/src/scripts/"
git -C "$WORK/src" add scripts
for s in admin gateway-bff antiabuse-svc-transparency-report; do
  git -C "$WORK/src" commit -q --allow-empty -m "infra($s): deploy harbor.openova.io/iogrid/$s@sha256:bbbb after CI x"
done

LOG="$WORK/log"
fail=0
expect() { # <rolls|keeps> <green|red> <name> [NAME=value ...]
  local rolls=keeps light=red want="$1 $2" name="$3"
  shift 3
  env IOGRID_REROLL_CLONE="$WORK/clone" IOGRID_REROLL_REMOTE="$WORK/src" IOGRID_REROLL_LOCK="$WORK/lock" "$@" \
    bash "$SCRIPTS/iogrid-image-reroll-cron.sh" >"$LOG" 2>&1
  if grep -q "^SET IMAGE" "$LOG"; then rolls=rolls; fi
  if bash "$SCRIPTS/deploy-cron-heartbeat.sh" "$LOG" | grep -q "^✓"; then light=green; fi
  if [[ "$rolls $light" == "$want" ]]; then
    echo "PASS  $name"
  else
    echo "FAIL  $name: expected $want, got $rolls $light"
    sed 's/^/        /' "$LOG"
    fail=1
  fi
}

expect keeps green "everything is current"
expect rolls green "a new image waits" LIVE=aaaa
expect rolls green "a service behind the edge is off, a new image waits" LIVE=aaaa EDGE=503
expect keeps red "nothing answers at the edge" LIVE=aaaa EDGE=000
expect keeps red "the cluster cannot be read" LIVE=aaaa READ=no
expect keeps red "none of our deployments is there" HAVE="other one"
grep -q "FATAL: ns/iogrid has none" <<<"$(bash "$SCRIPTS/deploy-cron-heartbeat.sh" "$LOG")" || { echo "FAIL  the heartbeat does not say why"; fail=1; }
expect keeps red "the cluster refuses the image" LIVE=aaaa REFUSED=gateway-bff
expect rolls red "it refuses one, the next is rolled all the same" LIVE=aaaa REFUSED=gateway-bff HAVE="gateway-bff admin"
grep -q "NOT DONE: gateway-bff\`" <<<"$(bash "$SCRIPTS/deploy-cron-heartbeat.sh" "$LOG")" || { echo "FAIL  the heartbeat does not name the service"; fail=1; }
expect rolls green "a CronJob gets its new image, and no Job is started" LIVE_JOBS=aaaa
expect keeps green "an installation without the CronJob" HAVE_JOBS=
expect keeps red "the cluster refuses the image of the CronJob" LIVE_JOBS=aaaa REFUSED=antiabuse-svc-transparency-report
expect rolls red "the CronJobs cannot be read, the services are rolled all the same" LIVE=aaaa READ_JOBS=no
grep -q "NOT DONE: cronjobs\`" <<<"$(bash "$SCRIPTS/deploy-cron-heartbeat.sh" "$LOG")" || { echo "FAIL  the heartbeat does not name the CronJobs"; fail=1; }
expect rolls red "the new pods never get ready" LIVE=aaaa READY=no
expect keeps red "the pods of an earlier run never got ready" READY=no
for i in $(seq 200); do git -C "$WORK/src" commit -q --allow-empty -m "c$i"; done
expect rolls green "the newest image is 200 commits old" LIVE=aaaa
in_minutes() { date -u -d "$1 minutes" +%Y-%m-%dT%H:%M:%SZ; }
expect keeps red "somebody holds it for half an hour" LIVE=aaaa HOLD="$(in_minutes 30)"
grep -q "^HELD until" "$LOG" || { echo "FAIL  the log does not say that it is held"; fail=1; }
expect rolls green "the hold is over" LIVE=aaaa HOLD="$(in_minutes -1)"
expect rolls green "a hold of three hours is a slip" LIVE=aaaa HOLD="$(in_minutes 180)"
expect rolls green "a hold that is no time" LIVE=aaaa HOLD=yes
expect rolls green "a hold that cannot be read" LIVE=aaaa HOLD=unreadable
exec 8>"$WORK/lock"
flock 8
expect keeps red "an earlier run hangs" LIVE=aaaa
exec 8>&-
mv "$WORK/src" "$WORK/gone"
expect keeps red "the list of images cannot be fetched"
rm -rf "${WORK:?}/clone"
expect keeps red "the first clone fails"

light() { # <green|red> <name> <text of the log>
  local got=red
  printf '%s' "$3" >"$LOG"
  if bash "$SCRIPTS/deploy-cron-heartbeat.sh" "$LOG" | grep -q "^✓"; then got=green; fi
  if [[ "$got" == "$1" ]]; then echo "PASS  $2"; else echo "FAIL  $2: expected $1, got $got"; fail=1; fi
}
ago() { date -u -d "$1 minutes ago" +%Y-%m-%dT%H:%M:%SZ; }
light red "an empty log" ""
light green "one slow answer after a good run" "$(ago 20) [reroll-cron] reroll exit=0; edge after=200
$(ago 5) [reroll-cron] SKIP: edge https://x does not answer
"
light red "the last good run is too old" "$(ago 90) [reroll-cron] reroll exit=0; edge after=200
$(ago 5) [reroll-cron] another reroll run holds the lock — skipping this tick
"
rm "$LOG"
if bash "$SCRIPTS/deploy-cron-heartbeat.sh" "$LOG" | grep -q "NEVER INSTALLED"; then
  echo "PASS  no log"
else
  echo "FAIL  no log"
  fail=1
fi

exit "$fail"
