#!/usr/bin/env bash
# Builds the .deb and the .rpm for one processor. Needs nfpm and envsubst.
#
#   build.sh <version> <amd64|arm64> <iogridd file> <output folder>
set -euo pipefail

version=$1
arch=$2
bin=$(realpath "$3")
mkdir -p "$4"
out=$(realpath "$4")
cd "$(dirname "$0")"

case "$arch" in
    amd64) rpm_arch=x86_64 ;;
    arm64) rpm_arch=aarch64 ;;
    *) echo "no such processor: $arch" >&2; exit 2 ;;
esac
[ -x "$bin" ] || { echo "not a program: $bin" >&2; exit 2; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
sh ../install.sh user-unit >"$work/iogridd.service"
export IOGRID_VERSION=$version IOGRID_ARCH=$arch IOGRID_BIN=$bin IOGRID_UNIT=$work/iogridd.service
# nfpm does not fill in variables in every field itself.
envsubst <nfpm.yaml >"$work/nfpm.yaml"

nfpm pkg --config "$work/nfpm.yaml" --packager deb --target "$out/iogrid-linux-$arch.deb"
nfpm pkg --config "$work/nfpm.yaml" --packager rpm --target "$out/iogrid-linux-$rpm_arch.rpm"
