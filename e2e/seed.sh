#!/usr/bin/env bash
# seed.sh — deploy a stripped-down iogrid service stack onto kind.
#
# This is NOT a copy of infra/k8s/base — that overlay assumes CNPG /
# Cilium / cert-manager CRDs which we skipped in bootstrap.sh. Instead
# we apply hand-rolled Deployments + Services with envs wired to the
# kind-local Postgres + NATS + MailHog.
#
# By default (BUILD_LOCAL=1) the images are built from this checkout with the
# services' own Dockerfiles and loaded into kind, so the flows test the code
# in front of you. BUILD_LOCAL=0 IMAGE_TAG=<tag> uses published
# ghcr.io/iogrid/<svc>:<tag> images instead.
#
# Exits non-zero when a service does not roll out.

set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
NS=${NAMESPACE:-iogrid}
BUILD_LOCAL=${BUILD_LOCAL:-1}

log() { printf '%s [seed] %s\n' "$(date -u +%FT%TZ)" "$*"; }

if [ "$BUILD_LOCAL" = "1" ]; then
  # A new tag per run: with a constant one, a second seed on the same cluster
  # applies unchanged Deployments and the old pods keep running.
  IMAGE_TAG="e2e-$(date +%s)-$$"
  log "BUILD_LOCAL=1 — building and loading local images"
  for svc in identity-svc providers-svc workloads-svc antiabuse-svc \
             billing-svc proxy-gateway gateway-bff; do
    log "  build $svc"
    (
      # Build context = repo root, as in coordinator-ci: the Dockerfiles
      # COPY coordinator/shared and coordinator/internal.
      cd "$HERE/.."
      docker build -f "coordinator/services/$svc/Dockerfile" \
        -t "ghcr.io/iogrid/$svc:$IMAGE_TAG" \
        --build-arg TARGETOS=linux --build-arg TARGETARCH=amd64 \
        . >/dev/null
    )
    kind load docker-image "ghcr.io/iogrid/$svc:$IMAGE_TAG" --name iogrid-e2e
  done
else
  IMAGE_TAG=${IMAGE_TAG:?BUILD_LOCAL=0 needs IMAGE_TAG=<published tag>}
fi

log "deploying services (image tag: $IMAGE_TAG)"
# Render the stack via envsubst so a single template handles tag swaps.
# NB: envsubst is part of gettext-base — pre-installed on ubuntu-latest.
for f in "$HERE"/manifests/services/*.yaml; do
  IMAGE_TAG="$IMAGE_TAG" envsubst < "$f" | kubectl -n "$NS" apply -f -
done

log "waiting for service rollouts (120s each, parallel)"
declare -A PIDS=()
for svc in identity-svc providers-svc workloads-svc antiabuse-svc \
           billing-svc proxy-gateway gateway-bff; do
  kubectl -n "$NS" rollout status "deployment/$svc" --timeout=120s &
  PIDS[$svc]=$!
done
FAILED=()
for svc in "${!PIDS[@]}"; do
  wait "${PIDS[$svc]}" || FAILED+=("$svc")
done

log "current pod state:"
kubectl -n "$NS" get pods -o wide

if [ "${#FAILED[@]}" -gt 0 ]; then
  log "ERROR: did not roll out: ${FAILED[*]}"
  exit 1
fi

log "seed complete"
