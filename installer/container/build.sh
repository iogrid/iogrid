#!/usr/bin/env bash
# Builds the image for Docker and Podman around the program of a release (docs/adr/0034), for one
# processor. Needs no Docker and no root: curl, tar and python3, on Linux with an Intel or AMD processor.
#
#   build.sh <version> <amd64|arm64> <iogridd file> <output folder>
#
# The program is the one of the release for Alpine, iogridd-linux-musl-<processor>, as it is. The
# tools beside it come from Alpine's packages, newest at the time, and Alpine's own program for
# packages checks its signature on each.
set -euo pipefail

version=$1
arch=$2
bin=$(realpath "$3")
mkdir -p "$4"
out=$(realpath "$4")
here=$(cd "$(dirname "$0")" && pwd)

alpine=https://dl-cdn.alpinelinux.org/alpine/v3.25
small="alpine-minirootfs-3.25.1-x86_64.tar.gz"
small_sum=b1382140c8e6c1b83d2aa7a1e2f1ea96d049110e9e75f79ea64af63ec0fa5a53

case "$arch" in
    amd64) machine=x86_64 ;;
    arm64) machine=aarch64 ;;
    *) echo "no such processor: $arch" >&2; exit 2 ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL --retry 3 -o "$work/$small" "$alpine/releases/x86_64/$small"
(cd "$work" && sha256sum --quiet -c <<<"$small_sum  $small")
mkdir "$work/alpine" "$work/root"
tar -xzf "$work/$small" -C "$work/alpine"
# Of this small Alpine only its program for packages runs, without a place of its own: with its own C library.
"$work/alpine/lib/ld-musl-x86_64.so.1" --library-path "$work/alpine/lib:$work/alpine/usr/lib" "$work/alpine/sbin/apk" \
    add --root "$work/root" --arch "$machine" --initdb --usermode --no-scripts --no-cache --quiet \
    --keys-dir "$work/alpine/usr/share/apk/keys/$machine" --repository "$alpine/main" \
    alpine-release ca-certificates-bundle curl iproute2-minimal iptables

file=$out/iogrid-container-$arch.tar.gz
python3 -I "$here/image.py" "$(cat "$here/name")" "$version" "$arch" "$bin" "$work/root" "$file"
(cd "$out" && sha256sum "${file##*/}" >"${file##*/}.sha256")
