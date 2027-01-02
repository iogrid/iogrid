#!/usr/bin/env bash
# Writes into a finished program for Windows what Windows shows of it: its name and version, and for the switch of the VPN
# its picture, and that it is sharp on every screen. Needs Go. It changes the file, so it comes before any checksum.
#
#   resources.sh <version> <file>...
#
# What a program gets stands in resources/<its name>.json. Only an iogridd that leaves the VPN alone (beside_vpn.rs) has a
# version in its file: the VPN takes one without for an older one (vpn/computer/service_windows.go, vpn/iogrid-vpn.wxs).
set -euo pipefail

version=${1%%[-+]*} # Windows knows only numbers
shift
here=$(cd "$(dirname "$0")" && pwd)
for file in "$@"; do
    name=$(basename "$file" .exe)
    file=$(cd "$(dirname "$file")" && pwd)/$(basename "$file")
    (
        cd "$here/resources"
        GOWORK=off go run github.com/tc-hib/go-winres@v0.3.3 patch --no-backup \
            --in "${name%-windows-*}.json" --file-version "$version" --product-version "$version" "$file"
    )
    LC_ALL=C grep -qa 'P.r.o.d.u.c.t.V.e.r.s.i.o.n' "$file" || { echo "$file has no version" >&2; exit 1; }
done
