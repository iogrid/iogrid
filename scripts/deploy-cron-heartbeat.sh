#!/usr/bin/env bash
# deploy-cron-heartbeat.sh — emit a one-line freshness verdict for the iogrid
# image-reroll deploy cron, so a SILENTLY-DEAD deploy path can never again
# freeze prod unnoticed (the #799 residual).
#
# THE FAILURE IT GUARDS (#799): the image-reroll cron
# (`scripts/iogrid-image-reroll-cron.sh`, `5,20,35,50 * * * *`) is the ONLY
# merged-PR → prod path (CI has no cluster creds; iogrid has no own Flux
# Kustomization). It was found NEVER INSTALLED → coordinator prod silently froze
# at May-21 images for ~25 days. Nothing alerted. This heartbeat makes the
# freshness of that cron VISIBLE on the founder-facing dashboard.
#
# HOW IT'S SURFACED: the DoD-dashboard refresher
# (`/home/openova/bin/refresh-dod-dashboard.sh`, every 15 min — an INDEPENDENT
# cron, so it keeps running even if the reroll cron dies) calls this and appends
# the emitted line into `docs/ledger/TRACKER.md`, which is committed+pushed to
# main and is what the founder reads. A separate watchdog cron means a dead
# deploy cron is reported by a process that is NOT itself dead.
#
# CONTRACT: prints exactly ONE markdown line to stdout. Green needs a run that
# SUCCEEDED: a line "<time> [reroll-cron] reroll exit=0" younger than STALE. That
# the job fired is not enough: it also writes to its log when it skips, hangs
# behind an older run, or fails.
#   * log missing            → 🔴 NEVER INSTALLED  (the exact #799 failure)
#   * no such line, or older → 🔴 NOT DEPLOYING    (with the services that are not
#     done, all others were rolled; else with the last line of the log)
#   * younger                → ✓ healthy
#
# Usage:
#   bash scripts/deploy-cron-heartbeat.sh [LOG_PATH] [STALE_SECONDS]
# Defaults: LOG_PATH=/tmp/iogrid-image-reroll.log  STALE_SECONDS=4500 (75 min:
# the job runs every 15 min, and one full roll can take 42).
set -uo pipefail

LOG="${1:-${IOGRID_REROLL_LOG:-/tmp/iogrid-image-reroll.log}}"
STALE="${2:-${IOGRID_REROLL_STALE_SECONDS:-4500}}"

if [[ ! -e "$LOG" ]]; then
  printf '🔴 **DEPLOY CRON NEVER INSTALLED** — image-reroll log `%s` is missing; merged PRs are NOT reaching prod (this is the exact #799 freeze). Fix: `crontab -l` must contain the `iogrid-image-reroll-cron.sh` line (`5,20,35,50 * * * *`).\n' "$LOG"
  exit 0
fi

last="$(grep -aoE '^[0-9TZ:-]+ \[reroll-cron\] reroll exit=0;' "$LOG" | tail -n 1 | cut -d' ' -f1)"
good=0
[[ -z "$last" ]] || good="$(date -u -d "$last" +%s 2>/dev/null || date -u -j -f %Y-%m-%dT%H:%M:%SZ "$last" +%s 2>/dev/null || echo 0)"
age=$(( $(date +%s) - good ))

why="$(tail -n 2 "$LOG" | grep -aE '^(NOT DONE|FATAL): ' || tail -n 1 "$LOG")"
if (( age > STALE )); then
  printf '🔴 **DEPLOY CRON NOT DEPLOYING** — last successful image-reroll: %s; not every merged PR reaches prod. The log `%s` ends with: `%s`\n' "${last:-none in the log}" "$LOG" "$(tr -d '`' <<<"$why" | tail -n 1 | cut -c1-200)"
else
  printf '✓ deploy-cron healthy (last successful image-reroll %dm ago)\n' "$(( age / 60 ))"
fi
