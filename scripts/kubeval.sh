#!/usr/bin/env bash
# kubeval.sh — validates manifests strictly against the schemas of the Kubernetes
# version that prod runs. The schemas are in this repository, so a check asks no server
# for them.
#
# Usage: scripts/kubeval.sh <manifest>...
#        scripts/kubeval.sh --fetch <manifest>...   first get the schemas that are missing
#
# A kind without a schema fails: --fetch gets it, or SKIP names it, for the kinds of
# operators. Those the server-side dry-run validates (server-dry-run.sh).
# A new Kubernetes version: change KUBERNETES, run --fetch, remove the old folder.
#
# Needs yq v4. kubeval itself is pinned by its checksum and kept in KUBEVAL_DIR (default
# ~/.cache/iogrid-tests); Linux on amd64 only. Tests: scripts/test-kubeval.sh
set -euo pipefail

KUBERNETES=1.34.4
SKIP=Cluster,Certificate,ClusterIssuer,Gateway,HTTPRoute,TLSRoute,ReferenceGrant,GitRepository,Kustomization,PrometheusRule,ServiceMonitor,PodMonitor,CiliumNetworkPolicy,SealedSecret,IngressRoute,IngressRouteTCP,Middleware,ServersTransport
# github.com/yannh/kubernetes-json-schema, a commit of 2026-12-17
SOURCE=https://raw.githubusercontent.com/yannh/kubernetes-json-schema/d1c4696e4196b30341bd6831f1eaead0585ce936
VERSION=0.16.1
SHA256=2d6f9bda1423b93787fa05d9e8dfce2fc1190fefbcd9d0936b9635f3f78ba790

SCHEMAS="${KUBEVAL_SCHEMAS:-"$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/infra/k8s/schemas"}"
SET="v$KUBERNETES-standalone-strict"

fetch=
if [ "${1:-}" = --fetch ]; then
  fetch=1
  shift
fi
[ $# -gt 0 ] || { echo "usage: $0 [--fetch] <manifest>..." >&2; exit 2; }

# The kinds of the manifests, and the name that kubeval gives to the file of each:
# <kind>-<first part of the group>-<version>.json, without the group for the core.
kinds="$(yq -N 'select(. != null) | (.apiVersion // "-") + " " + (.kind // "-")' "$@" | sort -u)"
[ -n "$kinds" ] || { echo "::error::no object in $*" >&2; exit 1; }
missing=0
while read -r api kind; do
  [[ ",$SKIP," != *",$kind,"* ]] || continue
  group="${api%/*}"
  [ "$group" != "$api" ] || group=
  file="$kind${group:+-${group%%.*}}-${api##*/}.json"
  file="$SET/${file,,}"
  if [ ! -s "$SCHEMAS/$file" ] && [ -n "$fetch" ]; then
    mkdir -p "$SCHEMAS/$SET"
    curl -fsSL --retry 3 --retry-all-errors --retry-delay 5 --remove-on-error \
      -o "$SCHEMAS/$file" "$SOURCE/$file" && echo "got $file"
  fi
  if [ ! -s "$SCHEMAS/$file" ]; then
    echo "::error::no schema for $kind of $api: $file; run scripts/kubeval.sh --fetch, or name the kind in its SKIP" >&2
    missing=1
  fi
done <<<"$kinds"
[ "$missing" -eq 0 ] || exit 1

DIR="${KUBEVAL_DIR:-"$HOME/.cache/iogrid-tests"}"
KUBEVAL="$DIR/kubeval-$VERSION"
if [ ! -x "$KUBEVAL" ]; then
  mkdir -p "$DIR"
  work="$(mktemp -d "$DIR/kubeval.XXXXXX")"
  trap 'rm -rf "$work"' EXIT
  curl -fsSL --retry 3 --retry-all-errors --retry-delay 5 -o "$work/kubeval.tar.gz" \
    "https://github.com/instrumenta/kubeval/releases/download/v$VERSION/kubeval-linux-amd64.tar.gz"
  echo "$SHA256  $work/kubeval.tar.gz" | sha256sum -c --quiet
  tar -xzf "$work/kubeval.tar.gz" -C "$work" kubeval
  mv "$work/kubeval" "$KUBEVAL"
fi

"$KUBEVAL" -v "$KUBERNETES" --strict --skip-kinds "$SKIP" --schema-location "file://$SCHEMAS" "$@"
