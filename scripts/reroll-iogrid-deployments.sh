#!/usr/bin/env bash
# reroll-iogrid-deployments.sh — re-roll iogrid Deployments, and the CronJobs
# with an image of ours, to the image digests currently pinned in gitops (the
# repo's `infra(<svc>): deploy …` markers), bypassing a stuck shared Flux `apps`
# Kustomization.
#
# WHY THIS EXISTS (#636): iogrid has no dedicated Flux Kustomization — every
# iogrid Deployment is reconciled by the shared `flux-system/apps`
# Kustomization. When `apps` goes `Ready=False` because an UNRELATED tenant
# is unhealthy (observed: `powerdns` OCIRepository ghcr pull DENIED), Flux
# stops applying iogrid manifest bumps, so prod silently freezes on stale
# images while git keeps advancing. This script applies the gitops-declared
# images directly to the cluster — namespace-scoped, so it cannot affect
# other tenants. It is a BRIDGE, not a fix: the durable fix is to repair the
# blocking tenant OR give iogrid its own Flux Kustomization (see #636).
#
# Safe + idempotent: it only `set image`s a workload whose live digest
# differs from the gitops-declared one. Re-running when everything is current
# is a no-op. It never starts a Job: a CronJob has the new image at its next run.
#
# Usage:
#   scripts/reroll-iogrid-deployments.sh            # apply
#   DRY_RUN=1 scripts/reroll-iogrid-deployments.sh  # show what would change
#
# To roll a change by hand in an order of its own, hold this script first, on
# whatever machine it runs (at most 2 hours, it ends by itself):
#   kubectl annotate ns iogrid iogrid.org/roll-hold=2026-12-29T09:00:00Z --overwrite
set -euo pipefail

NS="${NS:-iogrid}"

# resolve_gitops_img <svc> — read deploy-marker lines on stdin, echo the most
# recent harbor digest that belongs to EXACTLY <svc> (empty if none).
#
# #822: the old two-stage match (`infra.${svc}.* deploy ` then extract) had a
# PREFIX COLLISION — `${svc}` was an UNANCHORED substring, so antiabuse-svc's
# grep also matched the newer `infra(antiabuse-svc-transparency-report): deploy …`
# marker; `head -1` picked that line, then the harbor-path extraction
# (`…/antiabuse-svc@sha256:`) failed against the `…-transparency-report@sha256:`
# path → empty → "skip: no deploy marker found" → antiabuse-svc frozen stale.
# FIX: select only lines carrying the EXACTLY-anchored conventional-commit scope
# `infra(${svc}): ` (literal parens via grep -F forbid a longer sibling scope),
# then extract this svc's exact harbor path `.../iogrid/${svc}@sha256:` (the
# `@sha256:` boundary forbids a longer sibling image name), THEN `head -1`. So
# head -1 can only land on a digest this svc actually owns — no prefix-named
# sibling can steal the slot. Factored out so scripts/test-reroll-resolver.sh
# can exercise it against a crafted log without touching the real git history.
resolve_gitops_img() {
  local svc="$1"
  grep -F "infra(${svc}): " \
    | grep -oE "harbor.openova.io/iogrid/${svc}@sha256:[a-f0-9]+" \
    | head -1 || true
}

# Allow `source`-ing for tests without running the reroll body.
if [[ "${REROLL_LIB_ONLY:-0}" == "1" ]]; then
  return 0 2>/dev/null || exit 0
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# Services that ship via the `infra(<svc>): deploy …@sha256:… after CI …`
# auto-deploy markers on the default branch. This list MUST stay in sync with
# the set of services whose CI emits those markers — a marker-emitting service
# left off this list silently stays stale (the exact #636 failure). Audited
# 2026-06-03 against `git log | grep 'infra(<svc>): deploy'` ∩ live Deployments.
#
# `web` is NOT here although web-ci writes markers for it: the website is applied
# by its own Flux Kustomization from another repository. With both, this script
# and Flux replaced each other's image on every run (seen live on 2026-12-23).
SERVICES=(
  gateway-bff identity-svc billing-svc providers-svc vpn-svc
  workloads-svc vpn-gateway telemetry-svc proxy-gateway build-gateway antiabuse-svc
  admin demo-gateway payout-svc
)
# Programs in the image of another service: they follow its marker.
declare -A SAME_IMAGE=([program-gateway]=build-gateway)
FOLLOWERS=("${!SAME_IMAGE[@]}")
# With markers of their own. Nobody waits for them: they run months later.
CRONJOBS=(antiabuse-svc-transparency-report)

# read_live <kind> <path of its pods> — one line each: "<kind>/<name> <container> <image>".
read_live() {
  kubectl -n "$NS" get "$1" -o jsonpath="{range .items[*]}$1/{.metadata.name} {$2.containers[0].name} {$2.containers[0].image}{\"\n\"}{end}"
}

# held_until — the end of a hold that is on, else nothing. A hold that nobody can
# read, or that is too long, is none: a slip must not keep new images away.
held_until() {
  local until end now
  until="$(kubectl get ns "$NS" -o 'jsonpath={.metadata.annotations.iogrid\.org/roll-hold}' 2>/dev/null)" || return 0
  [[ "$until" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]] || return 0
  end="$(date -u -d "$until" +%s 2>/dev/null)" || return 0
  now="$(date -u +%s)"
  if ((end > now && end <= now + 7200)); then echo "$until"; fi
}
held="$(held_until)"
if [[ -n "$held" ]]; then
  echo "HELD until ${held}: somebody rolls by hand, nothing is changed here"
  exit 3
fi

# One reading for all. A cluster that cannot be read, or the wrong one, must not
# look like "nothing is installed, nothing to do".
live="$(read_live deploy .spec.template.spec)" \
  || { echo "FATAL: cannot read the deployments of ns/${NS}" >&2; exit 1; }
# Whole messages: a pull request that is merged as one commit has the markers of its images below its first line.
markers="$(git log origin/main --format=%B)"

changed=0
present=() # deployments: a CronJob has no rollout
unfinished=()
# The services do not wait for this one.
if jobs="$(read_live cronjob .spec.jobTemplate.spec.template.spec)"; then
  live+=$'\n'"$jobs"
else
  echo "warn  the cronjobs of ns/${NS} cannot be read"
  unfinished+=(cronjobs)
fi
for workload in "${SERVICES[@]/#/deploy/}" "${FOLLOWERS[@]/#/deploy/}" "${CRONJOBS[@]/#/cronjob/}"; do
  svc="${workload#*/}"
  # Latest gitops-declared digest = the most recent deploy marker for this svc.
  # `|| true`: under `set -euo pipefail` an empty grep (a service with no harbor
  # deploy marker yet, e.g. admin before its first harbor build) returns non-zero
  # and would abort the whole script — skipping every later service — instead of
  # falling through to the graceful "no deploy marker" skip below.
  # Latest gitops-declared digest for EXACTLY this svc (see resolve_gitops_img,
  # #822 — anchored scope + harbor path, no prefix-collision). The `|| true`
  # inside the function keeps an empty match (a service with no harbor deploy
  # marker yet, e.g. admin before its first harbor build) from aborting the
  # whole script under `set -euo pipefail`; it falls through to the graceful
  # "no deploy marker" skip below.
  gitops_img="$(resolve_gitops_img "${SAME_IMAGE[$svc]:-$svc}" <<<"$markers")"
  if [[ -z "$gitops_img" ]]; then
    echo "skip  ${svc}: no deploy marker found"
    continue
  fi

  read -r _ cn live_img <<<"$(grep "^${workload} " <<<"$live")" || true
  if [[ -z "$live_img" ]]; then
    echo "skip  ${svc}: ${workload} not found in ns/${NS}"
    continue
  fi

  if [[ "$live_img" == "$gitops_img" ]]; then
    [[ "$workload" == cronjob/* ]] || present+=("$svc")
    echo "ok    ${svc}: already at gitops digest"
    continue
  fi

  echo "ROLL  ${svc}: ${live_img##*@} -> ${gitops_img##*@}"
  changed=$((changed + 1))
  if [[ "${DRY_RUN:-0}" == "1" ]] || kubectl -n "$NS" set image "$workload" "${cn}=${gitops_img}"; then
    if [[ "$workload" != cronjob/* ]]; then
      present+=("$svc")
      # Reveal WHICH machine runs this reroll (an unknown host rolls the cluster). Annotation on the
      # Deployment object only -- never the pod template -- so it causes no roll. Nothing hardcoded; runtime only.
      [[ "${DRY_RUN:-0}" == "1" ]] || kubectl -n "$NS" annotate "$workload" "iogrid.org/rolled-from=$(id -un)@$(hostname), $(date -u +%FT%TZ)" --overwrite >/dev/null 2>&1 || true
    fi
  else
    echo "warn  ${svc}: the cluster refused the new image"
    unfinished+=("$svc")
  fi
done
(( ${#present[@]} + ${#unfinished[@]} > 0 )) || { echo "FATAL: ns/${NS} has none of our deployments" >&2; exit 1; }

if [[ "${DRY_RUN:-0}" == "1" ]]; then
  echo "DRY_RUN: ${changed} workload(s) would be rolled."
  exit 0
fi

if [[ "$changed" -eq 0 ]]; then
  echo "All iogrid workloads already at gitops digests — nothing to roll."
else
  echo "Rolled ${changed} workload(s). Waiting for rollouts…"
fi

# Also what an earlier run rolled: a Deployment names the new image from the
# first moment, whether its pods ever get ready or not.
for svc in "${present[@]}"; do
  kubectl -n "$NS" rollout status "deploy/${svc}" --timeout=180s 2>/dev/null || {
    echo "warn  ${svc}: rollout did not complete in 180s — check probes/logs"
    unfinished+=("$svc")
  }
done
if [[ ${#unfinished[@]} -gt 0 ]]; then
  echo "NOT DONE: ${unfinished[*]}"
  exit 1
fi
echo "Done. Verify: kubectl -n ${NS} get deploy"
